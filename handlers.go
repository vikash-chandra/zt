package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"zerodha-trading/auth"
	"zerodha-trading/config"
	"zerodha-trading/data"
	"zerodha-trading/risk"
	"zerodha-trading/scanner"
	"zerodha-trading/selection"
	"zerodha-trading/strategy"
)

// handleDashboard serves the main HTML file
func (tb *TradingBot) handleDashboard(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(dashboardHTML)
}

// handleLogin serves the AWS-style sign-in page
func (tb *TradingBot) handleLogin(w http.ResponseWriter, r *http.Request) {
	// If already authenticated with a valid JWT, redirect straight to dashboard
	if cookie, err := r.Cookie("vridhi_jwt"); err == nil && cookie.Value != "" {
		if _, err := auth.ValidateJWT(cookie.Value, tb.cfg.JWTSecret); err == nil {
			http.Redirect(w, r, "/zt", http.StatusFound)
			return
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(loginHTML)
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type loginResponse struct {
	Success        bool   `json:"success"`
	Token          string `json:"token,omitempty"`
	UserID         int64  `json:"user_id,omitempty"`
	Username       string `json:"username,omitempty"`
	Role           string `json:"role,omitempty"`
	FullName       string `json:"full_name,omitempty"`
	ExpiresInHours int    `json:"expires_in_hours,omitempty"`
	Error          string `json:"error,omitempty"`
}

// handleAuthLogin authenticates user credentials, sets HttpOnly cookie, and returns JWT
func (tb *TradingBot) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		_ = json.NewEncoder(w).Encode(loginResponse{Success: false, Error: "Method not allowed"})
		return
	}

	ip := r.Header.Get("X-Forwarded-For")
	if ip == "" {
		ip = r.RemoteAddr
	}
	if idx := strings.Index(ip, ":"); idx != -1 {
		ip = ip[:idx]
	}

	// Brute force rate limit check
	if tb.loginLimiter != nil && !tb.loginLimiter.IsAllowed(ip) {
		tb.logger.Warn("Login rate limit exceeded", map[string]interface{}{"ip": ip})
		w.WriteHeader(http.StatusTooManyRequests)
		_ = json.NewEncoder(w).Encode(loginResponse{
			Success: false,
			Error:   "Too many failed login attempts. Please wait 5 minutes before trying again.",
		})
		return
	}

	var req loginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(loginResponse{Success: false, Error: "Invalid request payload"})
		return
	}

	username := strings.TrimSpace(req.Username)
	if username == "" || req.Password == "" {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(loginResponse{Success: false, Error: "Username and password are required"})
		return
	}

	user, err := tb.db.GetUserByUsername(r.Context(), username)
	if err != nil || user == nil {
		auth.DummyHashComparison(req.Password)
		if tb.loginLimiter != nil {
			tb.loginLimiter.RecordFailure(ip)
		}
		tb.logger.Warn("Failed login attempt: user not found", map[string]interface{}{"username": username, "ip": ip})
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(loginResponse{Success: false, Error: "Invalid username or password"})
		return
	}

	if !auth.CheckPassword(user.PasswordHash, req.Password) {
		if tb.loginLimiter != nil {
			tb.loginLimiter.RecordFailure(ip)
		}
		tb.logger.Warn("Failed login attempt: invalid password", map[string]interface{}{"username": username, "ip": ip})
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(loginResponse{Success: false, Error: "Invalid username or password"})
		return
	}

	// Login successful - reset limiter
	if tb.loginLimiter != nil {
		tb.loginLimiter.Reset(ip)
	}

	tokenStr, err := auth.GenerateJWT(user, tb.cfg.JWTSecret, tb.cfg.JWTExpiryHours)
	if err != nil {
		tb.logger.Error("Failed to generate JWT", map[string]interface{}{"error": err.Error(), "user": username})
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(loginResponse{Success: false, Error: "Failed to generate security token"})
		return
	}

	// Set secure HttpOnly cookie for seamless browser navigation
	http.SetCookie(w, &http.Cookie{
		Name:     "vridhi_jwt",
		Value:    tokenStr,
		Path:     "/",
		Expires:  time.Now().Add(time.Duration(tb.cfg.JWTExpiryHours) * time.Hour),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})

	tb.recordAudit(r, "USER_LOGIN", "/api/auth/login", map[string]interface{}{
		"user_id":  user.ID,
		"username": user.Username,
		"role":     user.Role,
	})

	tb.logger.Info("User logged in successfully", map[string]interface{}{
		"user_id":  user.ID,
		"username": user.Username,
		"role":     user.Role,
		"ip":       ip,
	})

	_ = json.NewEncoder(w).Encode(loginResponse{
		Success:        true,
		Token:          tokenStr,
		UserID:         user.ID,
		Username:       user.Username,
		Role:           user.Role,
		FullName:       user.FullName,
		ExpiresInHours: tb.cfg.JWTExpiryHours,
	})
}

// handleAuthLogout clears the session cookie and records audit
func (tb *TradingBot) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	tb.recordAudit(r, "USER_LOGOUT", "/api/auth/logout", nil)

	http.SetCookie(w, &http.Cookie{
		Name:     "vridhi_jwt",
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})

	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"message": "Signed out successfully",
	})
}

// handleAuthMe returns the current authenticated user identity
func (tb *TradingBot) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "Not authenticated",
		})
		return
	}

	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"success":   true,
		"user_id":   claims.UserID,
		"username":  claims.Username,
		"role":      claims.Role,
		"full_name": claims.FullName,
		"expires":   claims.ExpiresAt.Time,
	})
}

// handleGetAuditLogs returns recent audit trail events (admin-only)
func (tb *TradingBot) handleGetAuditLogs(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	limit := 50
	if l := r.URL.Query().Get("limit"); l != "" {
		if parsed, err := strconv.Atoi(l); err == nil && parsed > 0 {
			limit = parsed
		}
	}

	logs, err := tb.db.GetRecentAuditLogs(r.Context(), limit)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": false, "error": err.Error()})
		return
	}

	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"count":   len(logs),
		"logs":    logs,
	})
}

// recordAudit asynchronously logs a state-mutating action with user attribution
func (tb *TradingBot) recordAudit(r *http.Request, action, endpoint string, details interface{}) {
	if tb == nil || tb.db == nil {
		return
	}
	userID := auth.GetUserID(r.Context())
	username := auth.GetUsername(r.Context())

	var detailsStr string
	if details != nil {
		if b, err := json.Marshal(details); err == nil {
			detailsStr = string(b)
		}
	}

	ip := r.Header.Get("X-Forwarded-For")
	if ip == "" {
		ip = r.RemoteAddr
	}
	if idx := strings.Index(ip, ":"); idx != -1 {
		ip = ip[:idx]
	}

	logEntry := &data.AuditLog{
		UserID:    userID,
		Username:  username,
		Action:    action,
		Endpoint:  endpoint,
		Details:   detailsStr,
		IPAddress: ip,
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := tb.db.InsertAuditLog(ctx, logEntry); err != nil {
			tb.logger.Error("Failed to persist audit log", map[string]interface{}{
				"error":    err.Error(),
				"action":   action,
				"username": username,
			})
		}
	}()
}

// handleVridhiLogo serves the official branding image C:\Users\admin\zt\branding\vridhi_logo.jpg
func (tb *TradingBot) handleVridhiLogo(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(vridhiLogoBytes)
}

// handleVridhiFavicon serves the square app squircle favicon C:\Users\admin\zt\branding\vridhi_favicon.jpg
func (tb *TradingBot) handleVridhiFavicon(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(vridhiFaviconBytes)
}

// handleVridhiMobileLogo serves the square app squircle mobile logo C:\Users\admin\zt\branding\vridhi_mobile_logo.jpg
func (tb *TradingBot) handleVridhiMobileLogo(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(vridhiMobileLogoBytes)
}

// handleRootRedirect redirects requests from / to /zt
func (tb *TradingBot) handleRootRedirect(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/" {
		http.Redirect(w, r, "/zt", http.StatusMovedPermanently)
		return
	}
	http.NotFound(w, r)
}

// handleWatchlist handles query to resolve active watchlist symbols and state
func (tb *TradingBot) handleWatchlist(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	nowIST := time.Now().In(data.ISTLocation)
	calendarTodayStr := nowIST.Format("2006-01-02")
	dateParam := r.URL.Query().Get("date")
	targetDate := calendarTodayStr
	if dateParam != "" {
		targetDate = dateParam
	}

	wlCopy := make(map[string]int64)
	symbolStrats := make(map[string][]string)
	isHistorical := targetDate != calendarTodayStr

	targetDateTime, parseErr := time.ParseInLocation("2006-01-02", targetDate, data.ISTLocation)
	if parseErr != nil {
		targetDateTime = nowIST
	}

	// Determine if automated stock selection has completed for today:
	// - Historical dates: always treated as completed
	// - Active in-memory selection (e.g. scheduled run or manual recalculation): completed
	// - Today before stock_select_time (default 09:25:00 IST): awaiting selection (Phase A - show full F&O universe)
	// - Today at/after stock_select_time: completed if valid automated records exist in DB
	autoDone := false
	if isHistorical {
		autoDone = true
	} else if tb.isAutoSelectionDone() {
		autoDone = true
	} else {
		selectH, selectM, selectS, errSelect := data.ParseTimeHMS(tb.cfg.StockSelectTime)
		if errSelect != nil {
			selectH, selectM, selectS = 9, 25, 0
		}
		selectBoundary := time.Date(nowIST.Year(), nowIST.Month(), nowIST.Day(), selectH, selectM, selectS, 0, data.ISTLocation)

		if !nowIST.Before(selectBoundary) {
			if dbItemsCheck, errCheck := tb.db.GetDailyWatchlist(tb.ctx, targetDate); errCheck == nil && len(dbItemsCheck) > 0 {
				for _, it := range dbItemsCheck {
					cleaned := strings.TrimSpace(it.Selectors)
					if !strings.HasPrefix(cleaned, "MANUAL") && cleaned != "IFP" && cleaned != "" {
						autoDone = true
						tb.setAutoSelectionDone(true)
						break
					}
				}
			}
		}
	}

	var foStocksMaster map[string]int64
	if tb.securityMaster != nil {
		foStocksMaster, _ = tb.securityMaster.GetFOStocks(tb.ctx)
	}
	if len(foStocksMaster) == 0 && tb.db != nil {
		// Fallback to PostgreSQL metadata_cache fo:stocks
		if cached, err := tb.db.GetMetadataCache(tb.ctx, "fo:stocks", time.Time{}); err == nil && cached != "" {
			var cachedStocks map[string]int64
			if err := json.Unmarshal([]byte(cached), &cachedStocks); err == nil && len(cachedStocks) > 0 {
				foStocksMaster = cachedStocks
			}
		}
	}

	configsCopy := make(map[string]selection.StockSelectionStrategyConfig)
	tb.stockSelectionConfigsMutex.RLock()
	for k, v := range tb.stockSelectionConfigs {
		configsCopy[k] = v
	}
	tb.stockSelectionConfigsMutex.RUnlock()
	if len(configsCopy) == 0 {
		configsCopy = selection.DefaultStockSelectionConfigs()
	}

	isManualStock := make(map[string]string)
	candidatesMap := make(map[string][]string)

	// 1. Fetch saved daily watchlist for target date from database
	dbItems, errItems := tb.db.GetDailyWatchlist(tb.ctx, targetDate)
	if errItems == nil && len(dbItems) > 0 {
		for _, item := range dbItems {
			if !tb.IsStockExcluded(item.Symbol) {
				if isHistorical || autoDone || strings.HasPrefix(item.Selectors, "MANUAL") || strings.TrimSpace(item.Selectors) == "IFP" {
					wlCopy[item.Symbol] = item.Token
				}
			}

			if item.Selectors != "" {
				parts := strings.Split(item.Selectors, ",")
				for _, part := range parts {
					subParts := strings.Split(part, ":")
					if len(subParts) >= 2 {
						if subParts[0] == "MANUAL" {
							if isManualStock[item.Symbol] == "" {
								isManualStock[item.Symbol] = subParts[1]
							}
						} else if subParts[0] == "PROV" {
							sel := subParts[1]
							if strings.HasPrefix(sel, "MANUAL:") {
								if isManualStock[item.Symbol] == "" {
									isManualStock[item.Symbol] = strings.TrimPrefix(sel, "MANUAL:")
								}
							} else if isHistorical || autoDone {
								candidatesMap[item.Symbol] = append(candidatesMap[item.Symbol], sel)
							}
						} else if isHistorical || autoDone {
							candidatesMap[item.Symbol] = append(candidatesMap[item.Symbol], subParts[1])
						}
					} else if len(subParts) == 1 && subParts[0] != "" {
						if isHistorical || autoDone {
							candidatesMap[item.Symbol] = append(candidatesMap[item.Symbol], subParts[0])
						}
					}
				}
			}
		}
	}

	// 2. Fetch manual watchlist for the requested date (or today)
	manualList, mErr := tb.db.GetDailyManualWatchlist(tb.ctx, targetDateTime)
	if mErr == nil && len(manualList) > 0 {
		for _, mItem := range manualList {
			parts := strings.Split(mItem, ":")
			sym := strings.TrimSpace(parts[0])
			if sym != "" && !tb.IsStockExcluded(sym) {
				assigned := "NEWS"
				if len(parts) > 1 && parts[1] != "" {
					assigned = parts[1]
				}
				if isManualStock[sym] == "" {
					isManualStock[sym] = assigned
				}
				if _, ok := wlCopy[sym]; !ok {
					tok := tb.resolveSymbolToken(tb.ctx, sym)
					if tok > 0 {
						wlCopy[sym] = tok
						if !isHistorical {
							tb.watchlistMutex.Lock()
							tb.watchlist[sym] = tok
							tb.watchlistMutex.Unlock()
							if tb.ticker != nil {
								tb.ticker.Subscribe([]int64{tok})
							}
						}
					}
				}
				if !isHistorical {
					tb.watchlistSelectorMapMutex.Lock()
					if tb.watchlistSelectorMap[sym] == "" {
						tb.watchlistSelectorMap[sym] = "MANUAL:" + assigned
					}
					tb.watchlistSelectorMapMutex.Unlock()
				}
			}
		}
	}

	foStocksSet := make(map[string]bool)
	if !isHistorical && autoDone {
		// Phase B: When automated selection has run, merge in-memory strategy watchlists so ONLY the candidate stocks considered to take trade show
		tb.watchlistMutex.RLock()
		for k, v := range tb.watchlist {
			if !tb.IsStockExcluded(k) {
				wlCopy[k] = v
			}
		}
		for _, stratMap := range tb.strategyWatchlists {
			for k, v := range stratMap {
				if !tb.IsStockExcluded(k) {
					wlCopy[k] = v
				}
			}
		}
		tb.watchlistMutex.RUnlock()

		tb.symbolProvenanceMutex.RLock()
		for sym, provs := range tb.symbolProvenance {
			for _, prov := range provs {
				if strings.HasPrefix(prov, "MANUAL:") {
					if isManualStock[sym] == "" {
						isManualStock[sym] = strings.TrimPrefix(prov, "MANUAL:")
					}
				} else {
					candidatesMap[sym] = append(candidatesMap[sym], prov)
				}
			}
		}
		tb.symbolProvenanceMutex.RUnlock()

		tb.watchlistSelectorMapMutex.RLock()
		for sym, assigned := range tb.watchlistSelectorMap {
			if strings.HasPrefix(assigned, "MANUAL:") {
				if isManualStock[sym] == "" {
					isManualStock[sym] = strings.TrimPrefix(assigned, "MANUAL:")
				}
			}
		}
		tb.watchlistSelectorMapMutex.RUnlock()
	} else if !isHistorical && !autoDone {
		// Phase A: After date change before automated stock selection runs at configured time,
		// show ALL FO universe stocks tagged as FO, plus any manually added stocks.
		if foStocksMaster != nil {
			for sym, tok := range foStocksMaster {
				if !tb.IsStockExcluded(sym) {
					if _, exists := wlCopy[sym]; !exists {
						wlCopy[sym] = tok
					}
					candidatesMap[sym] = append(candidatesMap[sym], "FO")
				}
			}
		}
	}

	// Selected sectors constituent mapping
	var secMap map[string][]string
	sectors, _ := tb.db.GetSelectedSectors(tb.ctx, targetDate)
	if len(sectors) > 0 {
		if dbSectors, err := tb.db.GetSectorConstituentsMap(tb.ctx); err == nil && len(dbSectors) > 0 {
			secMap = dbSectors
		}
		if len(secMap) == 0 {
			secMap = selection.DefaultSectorConstituents
		}
		for _, secRec := range sectors {
			if consts, ok := secMap[secRec.Sector]; ok {
				for _, sym := range consts {
					if _, inWl := wlCopy[sym]; inWl {
						candidatesMap[sym] = append(candidatesMap[sym], "SECTOR")
					}
				}
			}
		}
	}

	// Query symbols with institutional footprints for the target date
	hasIFPMap := make(map[string]bool)
	if tb.db != nil {
		if fpSyms, errFP := tb.db.GetFootprintSymbolsForDate(tb.ctx, targetDate); errFP == nil && len(fpSyms) > 0 {
			for s := range fpSyms {
				hasIFPMap[s] = true
			}
		}
	}

	// Assign badges to each symbol:
	// - Manual stock has its ONE designated manual tag (e.g. NEWS, RESULT, HIN, PDH_PDL)
	// - Automated stock has SEC, FO, SEC+FO, or its single winning breakout scanner tag
	for sym := range wlCopy {
		// Check if stock belongs to an active selected sector
		hasSEC := false
		for _, secRec := range sectors {
			if consts, ok := secMap[secRec.Sector]; ok {
				for _, s := range consts {
					if s == sym {
						hasSEC = true
						break
					}
				}
			}
			if hasSEC {
				break
			}
		}
		if !hasSEC {
			for _, c := range candidatesMap[sym] {
				normC := selection.NormalizeSelectorName(c)
				if normC == "SECTOR" || normC == "SECTORAL" || normC == "SEC" {
					hasSEC = true
					break
				}
			}
		}

		// Check if stock belongs to top F&O momentum selection or F&O universe
		hasFO := foStocksSet[sym] || (foStocksMaster != nil && foStocksMaster[sym] > 0)
		if !hasFO {
			for _, c := range candidatesMap[sym] {
				normC := selection.NormalizeSelectorName(c)
				if normC == "FO" || normC == "SECURITIES_FO" {
					hasFO = true
					break
				}
			}
		}

		var badges []string
		badgeSet := make(map[string]bool)
		addBadge := func(b string) {
			formatted := formatSelectorBadge(b)
			if formatted != "" && !badgeSet[formatted] {
				badgeSet[formatted] = true
				badges = append(badges, formatted)
			}
		}

		// 1. Manual selection tag ALWAYS comes FIRST if manual stock (e.g. NEWS, RESULT, HIN, PDH_PDL)
		var manualTag string
		if manualSel, isMan := isManualStock[sym]; isMan && manualSel != "" {
			manualTag = formatSelectorBadge(manualSel)
		} else {
			tb.watchlistSelectorMapMutex.RLock()
			assigned := tb.watchlistSelectorMap[sym]
			tb.watchlistSelectorMapMutex.RUnlock()
			if strings.HasPrefix(assigned, "MANUAL:") {
				manualTag = formatSelectorBadge(strings.TrimPrefix(assigned, "MANUAL:"))
			}
		}

		if manualTag != "" {
			addBadge(manualTag)
		}

		// 2. Automated scanner candidate tag (SECTOR, QUANT, 52WH, etc.)
		var bestTag string
		bestRank := 999
		for _, c := range candidatesMap[sym] {
			normC := selection.NormalizeSelectorName(c)
			if normC == "" || normC == "MANUAL" || strings.HasPrefix(c, "MANUAL:") {
				continue
			}
			rank := 999
			if cfg, exists := configsCopy[normC]; exists && cfg.PriorityRank > 0 {
				rank = cfg.PriorityRank
			}
			if rank < bestRank {
				bestRank = rank
				bestTag = formatSelectorBadge(normC)
			}
		}
		if bestTag != "" && bestTag != manualTag {
			addBadge(bestTag)
		}

		// 3. SEC badge if sector
		if hasSEC && bestTag != "SEC" && manualTag != "SEC" {
			addBadge("SEC")
		}

		// 4. FO badge:
		// For automated stocks without manual override, add FO if in F&O segment.
		// For manual stocks, if user specifically tagged FO, it already has FO.
		if manualTag == "" {
			if hasFO && bestTag != "FO" && len(badges) < 3 {
				addBadge("FO")
			}
			if len(badges) == 0 {
				addBadge("FO")
			}
		} else {
			if len(badges) == 0 {
				addBadge("FO")
			}
		}

		// 5. IFP badge: Add IFP tag if stock has confirmed Institutional Footprints today
		if hasIFPMap[sym] || tb.HasSymbolIFP(sym) {
			addBadge("IFP")
		}

		symbolStrats[sym] = badges
	}

	var openPositions interface{} = nil
	if tb.riskMgr != nil {
		openPositions = tb.riskMgr.GetOpenPositions()
	}

	// Filter out manually excluded stocks from watchlist response
	tb.excludedStocksMutex.RLock()
	for sym := range wlCopy {
		if tb.excludedStocks[sym] {
			delete(wlCopy, sym)
			delete(symbolStrats, sym)
		}
	}
	tb.excludedStocksMutex.RUnlock()

	selMapCopy := make(map[string]string)
	tb.watchlistSelectorMapMutex.RLock()
	for k, v := range tb.watchlistSelectorMap {
		if _, exists := wlCopy[k]; exists {
			selMapCopy[k] = strings.TrimPrefix(v, "MANUAL:")
		}
	}
	tb.watchlistSelectorMapMutex.RUnlock()

	for sym := range wlCopy {
		if selMapCopy[sym] == "" {
			if m, ok := isManualStock[sym]; ok && m != "" {
				selMapCopy[sym] = m
			} else if strats, ok := symbolStrats[sym]; ok && len(strats) > 0 {
				selMapCopy[sym] = strats[0]
			}
		}
	}

	var totalTrades int
	var totalPnL float64
	var totalTxValue float64
	if isHistorical {
		totalTrades, totalPnL, totalTxValue, _ = tb.db.GetTradingMetricsForDate(tb.ctx, targetDate)
	} else {
		totalTrades, totalPnL, totalTxValue, _ = tb.db.GetTradingMetrics(tb.ctx)
	}

	var pctOnAccount float64 = 0.0
	if tb.cfg.InitialCapital > 0 {
		pctOnAccount = (totalPnL / tb.cfg.InitialCapital) * 100.0
	}

	var pctOnMargin float64 = 0.0
	if totalTxValue > 0 {
		marginUtilized := totalTxValue / 5.0
		pctOnMargin = (totalPnL / marginUtilized) * 100.0
	}

	var advances, declines, neutrals int
	var globalBias string
	if isHistorical {
		adv, dec, neu, bias, errB := tb.db.GetMarketBreadthForDate(tb.ctx, targetDate)
		if errB == nil && bias != "" {
			advances = adv
			declines = dec
			neutrals = neu
			globalBias = bias
		}
	} else {
		adv, dec, neu, bias, errB := tb.db.GetMarketBreadthForDate(tb.ctx, calendarTodayStr)
		if errB == nil && bias != "" {
			advances = adv
			declines = dec
			neutrals = neu
			globalBias = bias
		}
	}
	if globalBias == "" || (advances == 0 && declines == 0) {
		adv, dec, neu, bias, errB := tb.db.GetLatestMarketBreadth(tb.ctx)
		if errB == nil && bias != "" {
			if advances == 0 && declines == 0 {
				advances = adv
				declines = dec
				neutrals = neu
			}
			if globalBias == "" {
				globalBias = bias
			}
		}
		if globalBias == "" {
			globalBias = tb.globalBias
		}
	}

	ticks, loss := tb.ticker.GetMetrics()
	connected := tb.ticker.IsConnected()

	sectors, errSec := tb.db.GetSelectedSectors(tb.ctx, targetDate)
	if errSec != nil {
		sectors = []data.SelectedSectorRecord{}
	}

	if isHistorical {
		openPositions = []interface{}{}
	}

	// Build live quotes (LTP, PDC, absolute change, % change) for watchlist symbols
	quotes := make(map[string]map[string]interface{}, len(wlCopy))
	for sym, token := range wlCopy {
		var ltp float64
		if tb.ticker != nil {
			if tick := tb.ticker.GetLatestTick(token); tick != nil && tick.LTP > 0 {
				ltp = tick.LTP
			}
		}

		pdc := tb.getQuickPreviousDayClose(token, data.ISTLocation)

		// Fallback for LTP if market is closed or ticker has no tick yet
		if ltp <= 0 && tb.db != nil {
			if lastCandles, errC := tb.db.GetLastNCandles("candles_5m", token, 1); errC == nil && len(lastCandles) > 0 {
				ltp = lastCandles[0].Close
			}
		}

		var chg, chgPct float64
		if pdc > 0 && ltp > 0 {
			chg = ltp - pdc
			chgPct = (chg / pdc) * 100.0
		}

		quotes[sym] = map[string]interface{}{
			"ltp":        ltp,
			"pdc":        pdc,
			"change":     chg,
			"change_pct": chgPct,
		}
	}

	response := map[string]interface{}{
		"watchlist":               wlCopy,
		"watchlist_strategies":    symbolStrats,
		"watchlist_selectors":     selMapCopy,
		"stock_selection_configs": configsCopy,
		"selected_sectors":        sectors,
		"global_bias":             globalBias,
		"advances":                advances,
		"declines":                declines,
		"neutrals":                neutrals,
		"stock_select_time":       tb.cfg.StockSelectTime,
		"evg_stock_select_time":   tb.cfg.EVGStockSelectTime,
		"is_auto_selected":        autoDone,
		"total_trades":            totalTrades,
		"total_pnl":               totalPnL,
		"pct_on_account":          pctOnAccount,
		"pct_on_margin":           pctOnMargin,
		"initial_capital":         tb.cfg.InitialCapital,
		"auto_square_off_time":    tb.cfg.AutoSquareOffTime,
		"ticker_ticks":            ticks,
		"ticker_loss":             loss,
		"ticker_connected":        connected,
		"open_positions":          openPositions,
		"quotes":                  quotes,
	}

	json.NewEncoder(w).Encode(response)
}

// handleCandles serves start-of-day candles for chart indicators
func (tb *TradingBot) handleCandles(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	symbol := strings.TrimSpace(strings.ToUpper(getSymbolQueryParam(r)))
	if symbol == "" {
		http.Error(w, `{"error":"symbol parameter required"}`, http.StatusBadRequest)
		return
	}
	symbol = normalizeSymbolAlias(symbol)

	dateStr := r.URL.Query().Get("date")
	nowIST := data.NowIST()
	todayStr := data.GetEffectiveTradingDate(nowIST)
	calendarTodayStr := nowIST.Format("2006-01-02")
	if dateStr == todayStr || dateStr == calendarTodayStr {
		dateStr = ""
	}
	tf := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("timeframe")))
	if tf == "" {
		tf = strings.ToLower(strings.TrimSpace(r.URL.Query().Get("tf")))
	}
	beforeStr := strings.TrimSpace(r.URL.Query().Get("before"))
	limitStr := strings.TrimSpace(r.URL.Query().Get("limit"))
	limit := 150
	if limitStr != "" {
		if pl, err := strconv.Atoi(limitStr); err == nil && pl > 0 {
			if pl > 2000 {
				pl = 2000
			}
			limit = pl
		}
	}

	var beforeTime time.Time
	if beforeStr != "" {
		if sec, err := strconv.ParseInt(beforeStr, 10, 64); err == nil {
			beforeTime = time.Unix(sec, 0).In(data.ISTLocation)
		} else if pt, err := time.ParseInLocation("2006-01-02 15:04:05", beforeStr, data.ISTLocation); err == nil {
			beforeTime = pt
		} else if pt, err := time.ParseInLocation("2006-01-02", beforeStr, data.ISTLocation); err == nil {
			beforeTime = pt
		}
	}

	tableName := "candles_5m"
	kiteInterval := "5minute"
	is1d := tf == "1d" || tf == "day" || tf == "daily" || tf == "1day" || tf == "d"
	is1m := tf == "1m" || tf == "1min" || tf == "1minute" || tf == "1"

	if is1d {
		tableName = "candles_1d"
		kiteInterval = "day"
		if limit < 200 && limitStr == "" {
			limit = 200
		}
	} else if is1m {
		tableName = "candles_1m"
		kiteInterval = "minute"
	}

	tb.watchlistMutex.RLock()
	token, exists := tb.watchlist[symbol]
	tb.watchlistMutex.RUnlock()

	if !exists || token <= 0 {
		token = tb.resolveSymbolToken(tb.ctx, symbol)
	}

	if token <= 0 {
		http.Error(w, `{"error":"symbol not found on Zerodha or database cache"}`, http.StatusNotFound)
		return
	}

	var dayStart time.Time
	if dateStr != "" {
		parsedDate, err := time.ParseInLocation("2006-01-02", dateStr, data.ISTLocation)
		if err == nil {
			dayStart = time.Date(parsedDate.Year(), parsedDate.Month(), parsedDate.Day(), 0, 0, 0, 0, data.ISTLocation).UTC()
		}
	}

	if dayStart.IsZero() {
		effDateStr := data.GetEffectiveTradingDate(time.Now())
		parsedDate, _ := time.ParseInLocation("2006-01-02", effDateStr, data.ISTLocation)
		dayStart = time.Date(parsedDate.Year(), parsedDate.Month(), parsedDate.Day(), 0, 0, 0, 0, data.ISTLocation).UTC()
	}

	type APICandle struct {
		Time      int64   `json:"time"`
		Open      float64 `json:"open"`
		High      float64 `json:"high"`
		Low       float64 `json:"low"`
		Close     float64 `json:"close"`
		Volume    int64   `json:"volume"`
		VWAP      float64 `json:"vwap"`
		Color     string  `json:"color"`
		PctChange float64 `json:"pct_change"`
		EMAFast   float64 `json:"ema_fast"`
		EMASlow   float64 `json:"ema_slow"`
		EMA89     float64 `json:"ema_89"`
		EMA200    float64 `json:"ema_200"`
		EMA300    float64 `json:"ema_300"`
		PDH       float64 `json:"pdh"`
		PDL       float64 `json:"pdl"`
		PDC       float64 `json:"pdc"`
	}

	// 1. Time range & market hours check
	locTime := dayStart.In(data.ISTLocation)
	now := time.Now().In(data.ISTLocation)
	isToday := locTime.Year() == now.Year() && locTime.Month() == now.Month() && locTime.Day() == now.Day()

	var candles []data.CandleRecord
	var err error

	// 2. Fetch candles based on pagination (before) or target date/initial range
	if !beforeTime.IsZero() {
		candles, err = tb.db.GetCandlesBefore(tb.ctx, tableName, token, beforeTime, limit)
		if (err != nil || len(candles) == 0) && tb.kiteClient != nil {
			histEnd := beforeTime.Add(-time.Second)
			var histStart time.Time
			if is1d {
				histStart = histEnd.AddDate(0, 0, -limit*2)
			} else if is1m {
				histStart = histEnd.AddDate(0, 0, -4)
			} else {
				histStart = histEnd.AddDate(0, 0, -7)
			}
			if apiCandles, apiErr := tb.kiteClient.GetHistoricalData(int(token), kiteInterval, histStart, histEnd, false, false); apiErr == nil && len(apiCandles) > 0 {
				_ = tb.db.SaveHistoricalCandles(tb.ctx, token, apiCandles, tableName)
				if reQueried, qErr := tb.db.GetCandlesBefore(tb.ctx, tableName, token, beforeTime, limit); qErr == nil && len(reQueried) > 0 {
					candles = reQueried
				}
			}
		}
	} else if is1d {
		if dateStr != "" && !isToday {
			targetEnd := time.Date(locTime.Year(), locTime.Month(), locTime.Day(), 23, 59, 59, 0, data.ISTLocation)
			candles, err = tb.db.GetCandlesBefore(tb.ctx, "candles_1d", token, targetEnd, limit)
			if (err != nil || len(candles) < 500) && tb.kiteClient != nil {
				histStart := targetEnd.AddDate(-7, 0, 0)
				histEnd := targetEnd
				if apiCandles, apiErr := tb.kiteClient.GetHistoricalData(int(token), "day", histStart, histEnd, false, false); apiErr == nil && len(apiCandles) > 0 {
					_ = tb.db.SaveHistoricalCandles(tb.ctx, token, apiCandles, "candles_1d")
					if reQueried, qErr := tb.db.GetCandlesBefore(tb.ctx, "candles_1d", token, targetEnd, limit); qErr == nil && len(reQueried) > 0 {
						candles = reQueried
					}
				}
			}
		} else {
			candles, err = tb.db.GetRecentDailyCandles(tb.ctx, token, limit)
			if (err != nil || len(candles) < 500) && tb.kiteClient != nil {
				histStart := now.AddDate(-7, 0, 0)
				histEnd := now
				if apiCandles, apiErr := tb.kiteClient.GetHistoricalData(int(token), "day", histStart, histEnd, false, false); apiErr == nil && len(apiCandles) > 0 {
					_ = tb.db.SaveHistoricalCandles(tb.ctx, token, apiCandles, "candles_1d")
					if reQueried, qErr := tb.db.GetRecentDailyCandles(tb.ctx, token, limit); qErr == nil && len(reQueried) > 0 {
						candles = reQueried
					}
				}
			}
		}
	} else if dateStr != "" {
		// Target date multi-day continuity fetch: target date + previous trading day
		targetDayEnd := time.Date(locTime.Year(), locTime.Month(), locTime.Day(), 23, 59, 59, 0, data.ISTLocation)
		max2DayLimit := 150
		expectedMinCount := 75
		if is1m {
			max2DayLimit = 750
			expectedMinCount = 375
		}

		candles, err = tb.db.GetCandlesBefore(tb.ctx, tableName, token, targetDayEnd.Add(time.Second), max2DayLimit)

		if (err != nil || len(candles) < expectedMinCount) && tb.kiteClient != nil {
			// Fall back to Zerodha API if database has insufficient candles for 2-day continuity
			startTime := targetDayEnd.AddDate(0, 0, -4)
			endTime := targetDayEnd
			if endTime.After(now) {
				endTime = now
			}
			if !startTime.After(now) {
				apiCandles, apiErr := tb.kiteClient.GetHistoricalData(int(token), kiteInterval, startTime, endTime, false, false)
				if apiErr == nil && len(apiCandles) > 0 {
					_ = tb.db.SaveHistoricalCandles(tb.ctx, token, apiCandles, tableName)
					if reQueried, qErr := tb.db.GetCandlesBefore(tb.ctx, tableName, token, targetDayEnd.Add(time.Second), max2DayLimit); qErr == nil && len(reQueried) > 0 {
						candles = reQueried
					}
				}
			}
		}

		// Fallback: If target date has 0 candles in DB & Zerodha API, fetch the most recent available candles from DB
		if len(candles) == 0 {
			recentCandles, qErr := tb.db.GetLastNCandles(tableName, token, max2DayLimit)
			if qErr == nil && len(recentCandles) > 0 {
				converted := make([]data.CandleRecord, 0, len(recentCandles))
				for _, rc := range recentCandles {
					converted = append(converted, data.CandleRecord{
						Time:   data.NormalizeToIST(rc.Time),
						Open:   rc.Open,
						High:   rc.High,
						Low:    rc.Low,
						Close:  rc.Close,
						Volume: rc.Volume,
					})
				}
				candles = converted
			}
		}

		// Scope candles to Target Date + Previous Trading Day for 2-day continuity (matching options SuperTrend chart)
		if len(candles) > 0 {
			var uniqueDates []string
			seenDateMap := make(map[string]bool)
			for _, c := range candles {
				dStr := data.NormalizeToIST(c.Time).Format("2006-01-02")
				if !seenDateMap[dStr] {
					seenDateMap[dStr] = true
					uniqueDates = append(uniqueDates, dStr)
				}
			}

			targetDateStr := locTime.Format("2006-01-02")
			allowedDates := make(map[string]bool)
			allowedDates[targetDateStr] = true
			for idx, dStr := range uniqueDates {
				if dStr == targetDateStr {
					if idx > 0 {
						allowedDates[uniqueDates[idx-1]] = true // Include previous trading day for 2-day continuity
					}
					break
				}
			}
			// If target date is not in candles (or fallback to latest), pick the last 2 available unique dates
			if len(allowedDates) <= 1 && len(uniqueDates) >= 2 {
				allowedDates[uniqueDates[len(uniqueDates)-1]] = true
				allowedDates[uniqueDates[len(uniqueDates)-2]] = true
			}

			if len(allowedDates) > 0 {
				filtered := make([]data.CandleRecord, 0, len(candles))
				for _, c := range candles {
					dStr := data.NormalizeToIST(c.Time).Format("2006-01-02")
					if allowedDates[dStr] {
						filtered = append(filtered, c)
					}
				}
				if len(filtered) > 0 {
					candles = filtered
				}
			}
		}
	} else {
		// Default intraday chart load (no date filter): load full recent candles (up to limit or 500)
		defaultLimit := limit
		if defaultLimit < 500 {
			defaultLimit = 500
		}
		recentCandles, qErr := tb.db.GetLastNCandles(tableName, token, defaultLimit)
		if qErr == nil && len(recentCandles) > 0 {
			converted := make([]data.CandleRecord, 0, len(recentCandles))
			for _, rc := range recentCandles {
				converted = append(converted, data.CandleRecord{
					Time:   data.NormalizeToIST(rc.Time),
					Open:   rc.Open,
					High:   rc.High,
					Low:    rc.Low,
					Close:  rc.Close,
					Volume: rc.Volume,
				})
			}
			candles = converted
		} else if tb.kiteClient != nil {
			startTime := now.AddDate(0, 0, -7)
			if apiCandles, apiErr := tb.kiteClient.GetHistoricalData(int(token), kiteInterval, startTime, now, false, false); apiErr == nil && len(apiCandles) > 0 {
				_ = tb.db.SaveHistoricalCandles(tb.ctx, token, apiCandles, tableName)
				if rec, qErr2 := tb.db.GetLastNCandles(tableName, token, defaultLimit); qErr2 == nil && len(rec) > 0 {
					converted := make([]data.CandleRecord, 0, len(rec))
					for _, rc := range rec {
						converted = append(converted, data.CandleRecord{
							Time:   data.NormalizeToIST(rc.Time),
							Open:   rc.Open,
							High:   rc.High,
							Low:    rc.Low,
							Close:  rc.Close,
							Volume: rc.Volume,
						})
					}
					candles = converted
				}
			}
		}
	}

	// 4. Compute Fast & Slow EMAs and resolve dynamic date-aware PDH/PDL over historical context + target candles
	var priorCandles []data.CandleRecord

	if is1d {
		if len(candles) > 0 {
			priorCandles, _ = tb.db.GetCandlesBefore(tb.ctx, "candles_1d", token, candles[0].Time, 1500)
			if len(priorCandles) < 500 && tb.kiteClient != nil {
				histEnd := now
				histStart := histEnd.AddDate(-7, 0, 0)
				if apiCandles, apiErr := tb.kiteClient.GetHistoricalData(int(token), "day", histStart, histEnd, false, false); apiErr == nil && len(apiCandles) > 0 {
					_ = tb.db.SaveHistoricalCandles(tb.ctx, token, apiCandles, "candles_1d")
					if rePrior, qErr := tb.db.GetCandlesBefore(tb.ctx, "candles_1d", token, candles[0].Time, 1500); qErr == nil && len(rePrior) > 0 {
						priorCandles = rePrior
					}
				}
			}
		}
	} else if !beforeTime.IsZero() {
		if len(candles) > 0 {
			priorLimit := 100
			if is1m {
				priorLimit = 400
			}
			priorCandles, _ = tb.db.GetCandlesBefore(tb.ctx, tableName, token, candles[0].Time, priorLimit)
		}
	} else {
		priorLimit := 100
		if is1m {
			priorLimit = 400
		}
		if len(candles) > 0 {
			priorCandles, _ = tb.db.GetCandlesBefore(tb.ctx, tableName, token, candles[0].Time, priorLimit)
		}
		if len(priorCandles) == 0 && tb.kiteClient != nil && len(candles) > 0 {
			histStart := candles[0].Time.AddDate(0, 0, -4)
			histEnd := candles[0].Time.Add(-1 * time.Minute)
			if apiPrior, apiErr := tb.kiteClient.GetHistoricalData(int(token), kiteInterval, histStart, histEnd, false, false); apiErr == nil && len(apiPrior) > 0 {
				_ = tb.db.SaveHistoricalCandles(tb.ctx, token, apiPrior, tableName)
				if reQueried, qErr := tb.db.GetCandlesBefore(tb.ctx, tableName, token, candles[0].Time, priorLimit); qErr == nil && len(reQueried) > 0 {
					priorCandles = reQueried
				}
			}
		}
	}

	historyCloses := make([]float64, len(priorCandles))
	for i, pc := range priorCandles {
		historyCloses[i] = pc.Close
	}

	targetCloses := make([]float64, len(candles))
	for i, c := range candles {
		targetCloses[i] = c.Close
	}
	allCloses := append(historyCloses, targetCloses...)
	allCandlesCombined := append(priorCandles, candles...)

	// Custom EMA periods from query params
	pFast := tb.cfg.EMAFastPeriod
	if q := r.URL.Query().Get("ema_fast"); q != "" {
		if v, err := strconv.Atoi(q); err == nil && v > 0 {
			pFast = v
		}
	}
	pSlow := tb.cfg.EMASlowPeriod
	if q := r.URL.Query().Get("ema_slow"); q != "" {
		if v, err := strconv.Atoi(q); err == nil && v > 0 {
			pSlow = v
		}
	}
	p89 := 89
	if q := r.URL.Query().Get("ema_89"); q != "" {
		if v, err := strconv.Atoi(q); err == nil && v > 0 {
			p89 = v
		}
	}
	p200 := 200
	if q := r.URL.Query().Get("ema_200"); q != "" {
		if v, err := strconv.Atoi(q); err == nil && v > 0 {
			p200 = v
		}
	}
	p300 := 300
	if q := r.URL.Query().Get("ema_300"); q != "" {
		if v, err := strconv.Atoi(q); err == nil && v > 0 {
			p300 = v
		}
	}

	ind := strategy.NewIndicators(tb.logger.Logger, 20, 14, 10)
	allFastEMAs := ind.CalculateEMA(allCloses, pFast)
	allSlowEMAs := ind.CalculateEMA(allCloses, pSlow)
	allEMA89 := ind.CalculateEMA(allCloses, p89)
	allEMA200 := ind.CalculateEMA(allCloses, p200)
	allEMA300 := ind.CalculateEMA(allCloses, p300)

	offset := len(historyCloses)
	list := make([]APICandle, 0, len(candles))
	datePDHPDL := make(map[string][3]float64)

	for i, c := range candles {
		color := "DOJI"
		if c.Close > c.Open {
			color = "GREEN"
		} else if c.Close < c.Open {
			color = "RED"
		}

		vwap := (c.Open + c.High + c.Low + c.Close) / 4.0

		var fastVal, slowVal, ema89Val, ema200Val, ema300Val float64
		idx := offset + i
		if idx < len(allFastEMAs) {
			fastVal = allFastEMAs[idx]
		}
		if idx < len(allSlowEMAs) {
			slowVal = allSlowEMAs[idx]
		}
		if idx < len(allEMA89) {
			ema89Val = allEMA89[idx]
		}
		if idx < len(allEMA200) {
			ema200Val = allEMA200[idx]
		}
		if idx < len(allEMA300) {
			ema300Val = allEMA300[idx]
		}

		pctChange := 0.0
		if c.Open > 0 {
			pctChange = (c.Close - c.Open) / c.Open * 100.0
		}

		var cPDH, cPDL, cPDC float64
		if is1d {
			globalIdx := len(priorCandles) + i
			if globalIdx > 0 && globalIdx < len(allCandlesCombined) {
				prevC := allCandlesCombined[globalIdx-1]
				cPDH = prevC.High
				cPDL = prevC.Low
				cPDC = prevC.Close
			}
		} else {
			cDateStr := data.NormalizeToIST(c.Time).Format("2006-01-02")
			levels, exists := datePDHPDL[cDateStr]
			if !exists {
				levels = tb.resolveDayPDHPDL(token, symbol, cDateStr, allCandlesCombined)
				datePDHPDL[cDateStr] = levels
			}
			cPDH = levels[0]
			cPDL = levels[1]
			cPDC = levels[2]
		}

		list = append(list, APICandle{
			Time:      data.NormalizeToIST(c.Time).Unix(),
			Open:      c.Open,
			High:      c.High,
			Low:       c.Low,
			Close:     c.Close,
			Volume:    c.Volume,
			VWAP:      vwap,
			Color:     color,
			PctChange: pctChange,
			EMAFast:   fastVal,
			EMASlow:   slowVal,
			EMA89:     ema89Val,
			EMA200:    ema200Val,
			EMA300:    ema300Val,
			PDH:       cPDH,
			PDL:       cPDL,
			PDC:       cPDC,
		})
	}

	json.NewEncoder(w).Encode(list)
}

// resolveDayPDHPDL returns the Previous Day High, Low, and Close for a specific date of a token/symbol,
// leveraging in-memory candles, TimescaleDB previous day OHLC queries, and Zerodha fallback.
func (tb *TradingBot) resolveDayPDHPDL(token int64, symbol string, dateStr string, allKnownCandles []data.CandleRecord) [3]float64 {
	if dateStr == "" {
		return [3]float64{0, 0, 0}
	}

	// 1. If in-memory candles contain the full prior trading day, compute directly
	var prevDateStr string
	for i := len(allKnownCandles) - 1; i >= 0; i-- {
		dStr := data.NormalizeToIST(allKnownCandles[i].Time).Format("2006-01-02")
		if dStr < dateStr {
			if prevDateStr == "" || dStr > prevDateStr {
				prevDateStr = dStr
			}
		}
	}
	if prevDateStr != "" {
		maxH := 0.0
		minL := 9999999.0
		closeVal := 0.0
		count := 0
		for _, c := range allKnownCandles {
			if data.NormalizeToIST(c.Time).Format("2006-01-02") == prevDateStr {
				if c.High > maxH {
					maxH = c.High
				}
				if c.Low < minL && c.Low > 0 {
					minL = c.Low
				}
				closeVal = c.Close
				count++
			}
		}
		if count >= 20 && maxH > 0 && minL < 9999999 {
			return [3]float64{maxH, minL, closeVal}
		}
	}

	// 2. Resolve via database
	targetDate, parseErr := time.ParseInLocation("2006-01-02", dateStr, data.ISTLocation)
	if parseErr != nil {
		return [3]float64{0, 0, 0}
	}
	dayStartUTC := time.Date(targetDate.Year(), targetDate.Month(), targetDate.Day(), 0, 0, 0, 0, data.ISTLocation).UTC()

	nowIST := time.Now().In(data.ISTLocation)
	todayStr := nowIST.Format("2006-01-02")
	if dateStr == todayStr {
		if rHigh, rLow, rClose, rErr := tb.getQuickPreviousDayLevels(token, symbol, data.ISTLocation); rErr == nil && rHigh > 0 && rLow > 0 {
			return [3]float64{rHigh, rLow, rClose}
		}
	}

	if lastTime, qErr := tb.db.GetLastCandleTimeBefore(tb.ctx, token, dayStartUTC); qErr == nil && !lastTime.IsZero() {
		lastTimeIST := lastTime.In(data.ISTLocation)
		prevDayStart := time.Date(lastTimeIST.Year(), lastTimeIST.Month(), lastTimeIST.Day(), 0, 0, 0, 0, data.ISTLocation).UTC()
		prevDayEnd := time.Date(lastTimeIST.Year(), lastTimeIST.Month(), lastTimeIST.Day(), 23, 59, 59, 0, data.ISTLocation).UTC()
		if h, l, c, ohlcErr := tb.db.GetPreviousDayOHLC(tb.ctx, token, prevDayStart, prevDayEnd); ohlcErr == nil && h > 0 && l > 0 {
			return [3]float64{h, l, c}
		}
	}

	// 3. Check candles_1d table
	if dailyCandles, dErr := tb.db.GetCandlesBefore(tb.ctx, "candles_1d", token, dayStartUTC, 1); dErr == nil && len(dailyCandles) > 0 && dailyCandles[0].High > 0 {
		return [3]float64{dailyCandles[0].High, dailyCandles[0].Low, dailyCandles[0].Close}
	}

	// 4. Fallback to any candles found in memory for prevDateStr
	if prevDateStr != "" {
		maxH := 0.0
		minL := 9999999.0
		closeVal := 0.0
		count := 0
		for _, c := range allKnownCandles {
			if data.NormalizeToIST(c.Time).Format("2006-01-02") == prevDateStr {
				if c.High > maxH {
					maxH = c.High
				}
				if c.Low < minL && c.Low > 0 {
					minL = c.Low
				}
				closeVal = c.Close
				count++
			}
		}
		if count > 0 && maxH > 0 && minL < 9999999 {
			return [3]float64{maxH, minL, closeVal}
		}
	}

	return [3]float64{0, 0, 0}
}

// handleTrades returns filled orders today to mark entry/exits on chart
func (tb *TradingBot) handleTrades(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	symbol := r.URL.Query().Get("symbol")
	if symbol == "" {
		http.Error(w, `{"error":"symbol parameter required"}`, http.StatusBadRequest)
		return
	}

	now := time.Now().In(data.ISTLocation)
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, data.ISTLocation).UTC()

	trades, err := tb.db.GetTradesForSymbolToday(tb.ctx, symbol, todayStart)
	if err != nil {
		http.Error(w, fmt.Sprintf(`{"error":"database query failed: %s"}`, err.Error()), http.StatusInternalServerError)
		return
	}

	type APITrade struct {
		Time            int64   `json:"time"`
		TransactionType string  `json:"transaction_type"`
		Price           float64 `json:"price"`
		Quantity        int     `json:"quantity"`
	}

	list := make([]APITrade, 0)
	for _, t := range trades {
		list = append(list, APITrade{
			Time:            data.NormalizeToIST(t.Time).Unix(),
			TransactionType: t.TransactionType,
			Price:           t.Price,
			Quantity:        t.Quantity,
		})
	}

	json.NewEncoder(w).Encode(list)
}

// handleTradesAll returns full trades history
func (tb *TradingBot) handleTradesAll(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	history, err := tb.db.GetAllTradesHistory(tb.ctx)
	if err != nil {
		http.Error(w, fmt.Sprintf(`{"error":"database query failed: %s"}`, err.Error()), http.StatusInternalServerError)
		return
	}

	type TradeRecord struct {
		ID              int     `json:"id"`
		Symbol          string  `json:"symbol"`
		EntryPrice      float64 `json:"entry_price"`
		ExitPrice       float64 `json:"exit_price"`
		Quantity        int     `json:"quantity"`
		PnL             float64 `json:"pnl"`
		Charges         float64 `json:"charges"`
		GrossPnL        float64 `json:"gross_pnl"`
		NetPnL          float64 `json:"net_pnl"`
		Side            string  `json:"side"`
		TimeHeldMinutes int     `json:"time_held_minutes"`
		EntryTime       int64   `json:"entry_time"`
		ExitTime        int64   `json:"exit_time"`
		CreatedAt       int64   `json:"created_at"`
		Strategy        string  `json:"strategy"`
		Status          string  `json:"status"`
		ExpiryDate      string  `json:"expiry_date"`
	}

	normalizeUnix := func(t time.Time) int64 {
		if t.IsZero() {
			return 0
		}
		return data.NormalizeToIST(t).Unix()
	}

	list := make([]TradeRecord, 0)
	for _, t := range history {
		createdUnix := normalizeUnix(t.CreatedAt)

		var exitUnix int64 = 0
		if !t.ExitTime.IsZero() && t.Status != "LIVE" {
			exitUnix = normalizeUnix(t.ExitTime)
		}

		entryTime := t.EntryTime
		if entryTime.IsZero() {
			entryTime = t.CreatedAt
		}
		entryUnix := normalizeUnix(entryTime)

		list = append(list, TradeRecord{
			ID:              t.ID,
			Symbol:          t.Symbol,
			EntryPrice:      t.EntryPrice,
			ExitPrice:       t.ExitPrice,
			Quantity:        t.Quantity,
			PnL:             t.PnL,
			Charges:         t.Charges,
			GrossPnL:        t.GrossPnL,
			NetPnL:          t.NetPnL,
			Side:            t.Side,
			TimeHeldMinutes: t.TimeHeldMinutes,
			EntryTime:       entryUnix,
			ExitTime:        exitUnix,
			CreatedAt:       createdUnix,
			Strategy:        t.Strategy,
			Status:          t.Status,
			ExpiryDate:      t.ExpiryDate,
		})
	}

	json.NewEncoder(w).Encode(list)
}

// handleOrdersRejected returns the list of rejected orders with reasons
func (tb *TradingBot) handleOrdersRejected(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	dateStr := strings.TrimSpace(r.URL.Query().Get("date"))
	if tb.db == nil {
		json.NewEncoder(w).Encode([]data.RejectedOrderRecord{})
		return
	}

	rejected, err := tb.db.GetRejectedOrders(r.Context(), dateStr)
	if err != nil {
		tb.logger.Error("Failed to fetch rejected orders", map[string]interface{}{"error": err.Error()})
		http.Error(w, fmt.Sprintf(`{"error":"failed to query rejected orders: %s"}`, err.Error()), http.StatusInternalServerError)
		return
	}

	json.NewEncoder(w).Encode(rejected)
}

// handleDailyManualWatchlist handles getting and setting manual stock selections
func (tb *TradingBot) handleDailyManualWatchlist(w http.ResponseWriter, r *http.Request) {
	nowInLoc := time.Now().In(data.ISTLocation)

	if r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "application/json")
		targetDate := nowInLoc
		if dParam := r.URL.Query().Get("date"); dParam != "" {
			if pDate, pErr := time.ParseInLocation("2006-01-02", dParam, data.ISTLocation); pErr == nil {
				targetDate = pDate
			}
		}
		symbols, err := tb.db.GetDailyManualWatchlist(tb.ctx, targetDate)
		if err != nil {
			http.Error(w, fmt.Sprintf("Failed to get manual watchlist: %v", err), http.StatusInternalServerError)
			return
		}
		if len(symbols) == 0 {
			if items, dErr := tb.db.GetDailyWatchlist(tb.ctx, targetDate.Format("2006-01-02")); dErr == nil {
				for _, it := range items {
					if strings.Contains(it.Selectors, "MANUAL") {
						sel := selection.SelectorPDHPDL
						for _, part := range strings.Split(it.Selectors, ",") {
							if strings.HasPrefix(part, "MANUAL:") {
								sel = selection.NormalizeSelectorName(strings.TrimPrefix(part, "MANUAL:"))
								break
							}
						}
						symbols = append(symbols, fmt.Sprintf("%s:%s", it.Symbol, sel))
					}
				}
			}
		}
		var symStr string
		for i, s := range symbols {
			if i > 0 {
				symStr += ","
			}
			symStr += s
		}
		response := map[string]interface{}{
			"date":    targetDate.Format("2006-01-02"),
			"symbols": symStr,
		}
		json.NewEncoder(w).Encode(response)
		return
	}

	if r.Method == http.MethodPost {
		var req struct {
			Date    string `json:"date"`    // optional, YYYY-MM-DD
			Symbols string `json:"symbols"` // comma-separated symbols (e.g. SBIN,TCS)
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "Invalid JSON request body", http.StatusBadRequest)
			return
		}

		var err error
		var targetDate time.Time
		if req.Date == "" {
			targetDate = nowInLoc
		} else {
			parsedDate, pErr := time.ParseInLocation("2006-01-02", req.Date, data.ISTLocation)
			if pErr != nil {
				http.Error(w, "Invalid date format. Expected YYYY-MM-DD", http.StatusBadRequest)
				return
			}
			targetDate = parsedDate
		}

		todayDayStart := time.Date(nowInLoc.Year(), nowInLoc.Month(), nowInLoc.Day(), 0, 0, 0, 0, data.ISTLocation)
		targetDayStart := time.Date(targetDate.Year(), targetDate.Month(), targetDate.Day(), 0, 0, 0, 0, data.ISTLocation)

		if targetDayStart.Before(todayDayStart) {
			http.Error(w, "Cannot set manual stocks for past dates", http.StatusBadRequest)
			return
		}

		targetStr := targetDate.Format("2006-01-02")

		// 1. Parse incoming symbols with any delimiter: comma, space, newline, carriage return, tab, semicolon
		var rawParts []string
		var current string
		for i := 0; i < len(req.Symbols); i++ {
			c := req.Symbols[i]
			if c == ',' || c == ';' || c == '\n' || c == '\r' || c == '\t' || c == ' ' {
				if len(current) > 0 {
					rawParts = append(rawParts, current)
					current = ""
				}
			} else {
				if c >= 'a' && c <= 'z' {
					c = c - 'a' + 'A'
				}
				current += string(c)
			}
		}
		if len(current) > 0 {
			rawParts = append(rawParts, current)
		}

		// 2. Validate each symbol against SecurityMaster / DB / NSE token resolver
		var validItems []string
		var invalidSymbols []string
		var validNames []string

		for _, rawItem := range rawParts {
			parts := strings.Split(rawItem, ":")
			sym := normalizeSymbolAlias(strings.TrimSpace(strings.ToUpper(parts[0])))
			assignedSel := selection.SelectorPDHPDL
			if len(parts) > 1 && parts[1] != "" {
				if validSel, ok := selection.ValidateSelectorMethod(parts[1]); ok {
					assignedSel = validSel
				} else {
					assignedSel = selection.NormalizeSelectorName(parts[1])
				}
			}
			if sym == "" {
				continue
			}

			token := tb.resolveSymbolToken(tb.ctx, sym)
			if token <= 0 {
				invalidSymbols = append(invalidSymbols, sym)
				continue
			}

			validItemStr := fmt.Sprintf("%s:%s", sym, assignedSel)
			validItems = append(validItems, validItemStr)
			validNames = append(validNames, sym)
		}

		// If user entered symbols but all were invalid, reject with error
		if len(rawParts) > 0 && len(validItems) == 0 && len(invalidSymbols) > 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]interface{}{
				"status":  "error",
				"success": false,
				"error":   fmt.Sprintf("Invalid stock symbol(s): %s. Not found on NSE master.", strings.Join(invalidSymbols, ", ")),
				"message": fmt.Sprintf("Invalid stock symbol(s): %s. Not found on NSE master.", strings.Join(invalidSymbols, ", ")),
			})
			return
		}

		// 3. Merge with existing manual stocks from DB so adding a new stock never erases previous ones
		existingManual, _ := tb.db.GetDailyManualWatchlist(tb.ctx, targetDate)
		mergedManualMap := make(map[string]string)
		for _, item := range existingManual {
			parts := strings.Split(item, ":")
			sym := normalizeSymbolAlias(strings.TrimSpace(strings.ToUpper(parts[0])))
			sel := selection.SelectorPDHPDL
			if len(parts) > 1 && parts[1] != "" {
				sel = selection.NormalizeSelectorName(parts[1])
			}
			if sym != "" {
				mergedManualMap[sym] = sel
			}
		}

		isClearReq := len(rawParts) == 0 || (len(rawParts) == 1 && (rawParts[0] == "CLEAR" || rawParts[0] == "CALCULATE"))
		if isClearReq {
			mergedManualMap = make(map[string]string)
		} else {
			for _, item := range validItems {
				parts := strings.Split(item, ":")
				sym := normalizeSymbolAlias(strings.TrimSpace(strings.ToUpper(parts[0])))
				sel := selection.SelectorPDHPDL
				hasExplicitSel := false
				if len(parts) > 1 && parts[1] != "" {
					sel = selection.NormalizeSelectorName(parts[1])
					hasExplicitSel = true
				}
				if sym != "" {
					// Rule: Do not change the Attached Selection Strategy for existing manually added stocks!
					// It can only be modified manually in Watchlist & Logs.
					if existingSel, exists := mergedManualMap[sym]; exists && existingSel != "" && !hasExplicitSel {
						// Keep existing selection strategy
					} else {
						mergedManualMap[sym] = sel
					}
				}
			}
		}

		var finalSymbolsList []string
		var wItems []data.DailyWatchlistItem
		for sym, sel := range mergedManualMap {
			token := tb.resolveSymbolToken(tb.ctx, sym)
			if token > 0 {
				finalSymbolsList = append(finalSymbolsList, fmt.Sprintf("%s:%s", sym, sel))
				wItems = append(wItems, data.DailyWatchlistItem{
					Date:      targetStr,
					Symbol:    sym,
					Token:     token,
					Selectors: "MANUAL:" + sel,
				})
			}
		}
		sort.Strings(finalSymbolsList)
		finalSymbolsCleaned := strings.Join(finalSymbolsList, ",")

		if finalSymbolsCleaned == "" {
			err = tb.db.DeleteDailyManualWatchlist(tb.ctx, targetDate)
		} else {
			err = tb.db.SaveDailyManualWatchlist(tb.ctx, targetDate, finalSymbolsCleaned)
		}

		if err != nil {
			http.Error(w, fmt.Sprintf("Failed to save daily manual watchlist: %v", err), http.StatusInternalServerError)
			return
		}
		tb.InvalidateManualWatchlistCache()

		// 4. Persist manual items into daily_watchlists table without deleting any other stocks
		if len(wItems) > 0 {
			existingDBItems, _ := tb.db.GetDailyWatchlist(tb.ctx, targetStr)
			existingSelMap := make(map[string]string)
			for _, ex := range existingDBItems {
				existingSelMap[ex.Symbol] = ex.Selectors
			}

			for i := range wItems {
				sym := wItems[i].Symbol
				if exSel, ok := existingSelMap[sym]; ok && exSel != "" {
					var kept []string
					for _, part := range strings.Split(exSel, ",") {
						part = strings.TrimSpace(part)
						if !strings.HasPrefix(part, "MANUAL:") && part != "MANUAL" {
							kept = append(kept, part)
						}
					}
					kept = append(kept, wItems[i].Selectors)
					wItems[i].Selectors = strings.Join(kept, ",")
				}
			}

			if saveErr := tb.db.UpsertDailyWatchlistItems(tb.ctx, wItems); saveErr != nil {
				tb.logger.Error("Failed to persist manual watchlist to daily_watchlists table", map[string]interface{}{"error": saveErr.Error()})
			}
		}

		// 5. Register & subscribe validated manual watchlist symbols in-memory ONLY if targetDate is today
		isTargetToday := targetDayStart.Equal(todayDayStart)
		if isTargetToday && len(wItems) > 0 {
			for _, wItem := range wItems {
				sym := wItem.Symbol
				assignedSel := selection.SelectorPDHPDL
				for _, part := range strings.Split(wItem.Selectors, ",") {
					if strings.HasPrefix(part, "MANUAL:") {
						assignedSel = selection.NormalizeSelectorName(strings.TrimPrefix(part, "MANUAL:"))
						break
					}
				}

				tb.watchlistSelectorMapMutex.Lock()
				tb.watchlistSelectorMap[sym] = "MANUAL:" + assignedSel
				tb.watchlistSelectorMapMutex.Unlock()

				tb.symbolProvenanceMutex.Lock()
				var newProvs []string
				for _, p := range tb.symbolProvenance[sym] {
					if !strings.HasPrefix(p, "MANUAL") {
						newProvs = append(newProvs, p)
					}
				}
				newProvs = append(newProvs, "MANUAL", "MANUAL:"+assignedSel, assignedSel)

				tb.symbolProvenance[sym] = newProvs
				tb.symbolProvenanceMutex.Unlock()

				tb.watchlistDirectionsMutex.Lock()
				delete(tb.watchlistDirections, sym)
				tb.watchlistDirectionsMutex.Unlock()

				tb.ClearStockExclusion(sym)
				token := wItem.Token
				if token > 0 {
					tb.watchlistMutex.Lock()
					tb.watchlist[sym] = token
					tb.watchlistMutex.Unlock()

					if tb.ticker != nil {
						tb.ticker.Subscribe([]int64{token})
					}
					go tb.catchUpHistoricalCandles(sym, token)
				}
			}
			// Strictly reconcile strategy watchlists according to each strategy's attached_stock_selections and bind PDH/PDL levels
			tb.ReconcileStrategyWatchlists()
		}

		var responseMsg string
		if isTargetToday {
			responseMsg = fmt.Sprintf("Daily manual watchlist for %s updated with %d stocks: %s", targetStr, len(wItems), finalSymbolsCleaned)
		} else {
			responseMsg = fmt.Sprintf("Scheduled %d stock(s) for future date %s: %s (will automatically load on that day)", len(wItems), targetStr, finalSymbolsCleaned)
		}
		if len(invalidSymbols) > 0 {
			responseMsg = fmt.Sprintf("Saved valid stocks (%s). Ignored invalid symbol(s): %s", strings.Join(validNames, ", "), strings.Join(invalidSymbols, ", "))
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"status":  "success",
			"success": true,
			"message": responseMsg,
			"symbols": finalSymbolsCleaned,
		})
		return
	}

	http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
}

var (
	lastTokenExchange  time.Time
	tokenExchangeMutex sync.Mutex
)

// extractRequestToken extracts the clean 32-char Zerodha request_token from a full redirect URL,
// a raw token, or a legacy colon-prefixed token string.
func extractRequestToken(raw, configuredPrefix string) string {
	token := strings.TrimSpace(raw)
	if token == "" {
		return ""
	}
	if strings.Contains(token, "request_token=") {
		parseTarget := token
		if !strings.HasPrefix(strings.ToLower(parseTarget), "http://") && !strings.HasPrefix(strings.ToLower(parseTarget), "https://") {
			parseTarget = "http://localhost/" + strings.TrimLeft(parseTarget, "/")
		}
		if u, err := url.Parse(parseTarget); err == nil {
			if rt := strings.TrimSpace(u.Query().Get("request_token")); rt != "" {
				return rt
			}
		}
	}
	prefix := strings.TrimSpace(configuredPrefix)
	if prefix != "" && strings.HasPrefix(token, prefix) {
		token = strings.TrimPrefix(token, prefix)
	}
	for _, p := range []string{"vj:vridhi:", "vj:zt-ut:", "vcj:vridhi-token:", "vcj:zt-token:"} {
		if strings.HasPrefix(token, p) {
			token = strings.TrimPrefix(token, p)
			break
		}
	}
	if idx := strings.LastIndex(token, ":"); idx != -1 && idx < len(token)-1 {
		potentialToken := strings.TrimSpace(token[idx+1:])
		if len(potentialToken) >= 16 && !strings.Contains(potentialToken, " ") {
			token = potentialToken
		}
	}
	return strings.TrimSpace(token)
}

// handleConfigAccessToken handles updating the KITE_ACCESS_TOKEN from the UI
func (tb *TradingBot) handleConfigAccessToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		RequestToken string `json:"request_token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON body", http.StatusBadRequest)
		return
	}

	requestToken := extractRequestToken(req.RequestToken, tb.cfg.TokenPrefix)

	if requestToken == "" {
		http.Error(w, "Request token cannot be empty", http.StatusBadRequest)
		return
	}

	// Enforce Rate Limits on Request Token Exchange (Frequency check: at most 1 request every 10 seconds globally)
	if tb.cfg.APIKey != "api_key" && tb.cfg.APIKey != "test_key" {
		tokenExchangeMutex.Lock()
		if !lastTokenExchange.IsZero() && time.Since(lastTokenExchange) < 10*time.Second {
			remaining := 10*time.Second - time.Since(lastTokenExchange)
			tokenExchangeMutex.Unlock()
			tb.logger.Warn("Request token exchange blocked: rate limit active", map[string]interface{}{
				"cooldown_remaining": fmt.Sprintf("%.1fs", remaining.Seconds()),
			})
			http.Error(w, fmt.Sprintf(`{"error":"Request token exchange is rate-limited. Please wait another %.1f seconds"}`, remaining.Seconds()), http.StatusTooManyRequests)
			return
		}
		lastTokenExchange = time.Now()
		tokenExchangeMutex.Unlock()
	}

	var rawToken string
	if tb.cfg.APIKey == "api_key" || tb.cfg.APIKey == "test_key" {
		// Mock token generation for unit testing
		rawToken = requestToken
	} else {
		if tb.cfg.APIKey == "" || tb.cfg.APISecret == "" {
			http.Error(w, `{"error":"API_KEY or API_SECRET is not configured in .env"}`, http.StatusBadRequest)
			return
		}

		tb.logger.Info("Exchanging request token dynamically via Zerodha API...", map[string]interface{}{"request_token": requestToken})

		// Exchange request token for access token using Zerodha API
		accessToken, err := tb.kiteClient.GenerateSession(requestToken, tb.cfg.APISecret)
		if err != nil {
			tb.logger.Error("Failed to generate session from request token", map[string]interface{}{"error": err.Error()})
			http.Error(w, fmt.Sprintf(`{"error":"Zerodha GenerateSession failed: %s"}`, err.Error()), http.StatusBadRequest)
			return
		}

		rawToken = accessToken
		tb.logger.Info("Successfully exchanged request token for access token", nil)
	}

	// 1. Update memory configuration
	tb.cfg.AccessToken = rawToken
	if tb.kiteClient != nil {
		tb.kiteClient.SetAccessToken(rawToken)
	}
	if tb.ticker != nil {
		tb.ticker.SetAccessToken(rawToken)
	}

	// 2. Save back to database metadata cache to persist across container restarts (using postgres volume)
	if tb.db != nil {
		if err := tb.db.SaveMetadataCache(tb.ctx, "config:kite_access_token", rawToken); err != nil {
			tb.logger.Error("Failed to save KITE_ACCESS_TOKEN to database cache", map[string]interface{}{"error": err.Error()})
		}
	}

	// 3. Save back to .env file to persist across restarts in non-docker environments
	if err := config.SaveAccessTokenToEnv(".env", rawToken); err != nil {
		tb.logger.Error("Failed to save KITE_ACCESS_TOKEN to .env", map[string]interface{}{"error": err.Error()})
		// Do not return error response to user, since the in-memory update worked
	}

	tb.logger.Info("Successfully updated KITE_ACCESS_TOKEN dynamically from UI", nil)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{
		"status":  "success",
		"message": "Access token updated successfully. Container self-restart triggered.",
	})

	// Trigger container restart by exiting the process. Docker/K8s will automatically restart it.
	go func() {
		tb.logger.Info("Initiating container self-restart in 1.5 seconds to apply the new access token...", nil)
		time.Sleep(1500 * time.Millisecond)
		os.Exit(0)
	}()
}

// handleConfigAll returns all database-driven configurations, server time, and restart permissions
func (tb *TradingBot) handleConfigAll(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	ctx := r.Context()

	// 1. Fetch options configs
	optConfigs, err := tb.db.GetAllOptionsIndexConfigs(ctx)
	if err != nil {
		tb.logger.Error("Failed to fetch options index configs", map[string]interface{}{"error": err.Error()})
		optConfigs = []data.OptionsIndexConfig{}
	}

	// 2. Fetch system configs
	sysConfigs, err := tb.db.GetAllSystemConfigs(ctx)
	if err != nil {
		tb.logger.Error("Failed to fetch system configs", map[string]interface{}{"error": err.Error()})
		sysConfigs = make(map[string]map[string]string)
	}
	if sysConfigs["UI_PREFS"] == nil {
		sysConfigs["UI_PREFS"] = make(map[string]string)
	}
	if sysConfigs["UI_PREFS"]["notifications_enabled"] == "" {
		sysConfigs["UI_PREFS"]["notifications_enabled"] = "true"
	}
	if sysConfigs["UI_PREFS"]["tab_tf_config_json"] == "" {
		sysConfigs["UI_PREFS"]["tab_tf_config_json"] = `{"left_panel":"5m","options-bot":"5m","options-bot:st":"5m","options-bot:oi":"1m","indexoi":"5m","expected-move":"5m","footprints":"5m","quant-scanner":"1D","dow-positional":"1D","daily":"5m","live-positions":"5m","analytics":"1D","selections":"1D","brokerage":"1D"}`
	}

	// 3. Time Gate calculation
	nowIST := time.Now().In(data.ISTLocation)
	currentSecOfDay := nowIST.Hour()*3600 + nowIST.Minute()*60 + nowIST.Second()
	allowedBefore := tb.cfg.RestartAllowedBefore
	if allowedBefore == "" {
		allowedBefore = "09:15:00"
	}
	allowedAfter := tb.cfg.RestartAllowedAfter
	if allowedAfter == "" {
		allowedAfter = "15:45:00"
	}
	beforeSec := data.ParseTimeToSeconds(allowedBefore)
	afterSec := data.ParseTimeToSeconds(allowedAfter)

	restartAllowed := currentSecOfDay < beforeSec || currentSecOfDay >= afterSec

	response := map[string]interface{}{
		"options_configs": optConfigs,
		"system_configs":  sysConfigs,
		"server_time_ist": nowIST.Format("2006-01-02 15:04:05 IST"),
		"current_hm":      nowIST.Format("15:04:05"),
		"restart_allowed": restartAllowed,
		"restart_window": map[string]string{
			"allowed_before": allowedBefore,
			"allowed_after":  allowedAfter,
		},
		"supported_indices": []map[string]string{
			{"name": "NIFTY 50", "clean": "NIFTY", "exchange": "NFO"},
			{"name": "NIFTY BANK", "clean": "BANKNIFTY", "exchange": "NFO"},
			{"name": "BSE SENSEX", "clean": "SENSEX", "exchange": "BFO"},
			{"name": "FINNIFTY", "clean": "FINNIFTY", "exchange": "NFO"},
			{"name": "MIDCPNIFTY", "clean": "MIDCPNIFTY", "exchange": "NFO"},
		},
	}

	json.NewEncoder(w).Encode(response)
}

// handleRecalculateWatchlist manually triggers market breadth and dynamic stock selection
func (tb *TradingBot) handleRecalculateWatchlist(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, `{"error":"Method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}

	if !atomic.CompareAndSwapInt32(&tb.isRecalculatingWatchlist, 0, 1) {
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"status":  "in_progress",
			"success": false,
			"message": "Watchlist recalculation is already in progress. Please wait a moment...",
		})
		return
	}
	defer atomic.StoreInt32(&tb.isRecalculatingWatchlist, 0)

	loc := data.ISTLocation
	_ = tb.logMarketBreadth(loc)
	if err := tb.selectWatchlist(loc, true); err != nil {
		tb.logger.Error("Manual watchlist recalculation failed", map[string]interface{}{"error": err.Error()})
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"status":  "error",
			"success": false,
			"error":   err.Error(),
		})
		return
	}

	tb.watchlistMutex.RLock()
	watchlistCount := len(tb.watchlist)
	tb.watchlistMutex.RUnlock()

	json.NewEncoder(w).Encode(map[string]interface{}{
		"status":  "success",
		"success": true,
		"message": fmt.Sprintf("Watchlist successfully recalculated! Global bias: %s, Selected tickers: %d", tb.globalBias, watchlistCount),
		"bias":    tb.globalBias,
		"count":   watchlistCount,
	})
}

// handleConfigSave receives updated configuration parameters and saves them in PostgreSQL
func (tb *TradingBot) handleConfigSave(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, `{"error":"Method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		OptionsConfigs []data.OptionsIndexConfig    `json:"options_configs"`
		SystemConfigs  map[string]map[string]string `json:"system_configs"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf(`{"error":"Invalid JSON: %s"}`, err.Error()), http.StatusBadRequest)
		return
	}

	ctx := r.Context()

	t0 := time.Now()

	// 1. Normalize and batch-save Options Index Configs
	for i := range req.OptionsConfigs {
		// Enforce BaseLotSize is a multiple of default lot size (e.g. 65 for NIFTY, 15 for BANKNIFTY, 20 for SENSEX, 120 for MIDCPNIFTY)
		spec, _ := data.ResolveIndexSpec(req.OptionsConfigs[i].IndexSymbol)
		defLot := spec.BaseLotSize
		if defLot <= 0 {
			defLot = 65
		}
		if req.OptionsConfigs[i].BaseLotSize < defLot {
			req.OptionsConfigs[i].BaseLotSize = defLot
		} else if req.OptionsConfigs[i].BaseLotSize%defLot != 0 {
			rem := req.OptionsConfigs[i].BaseLotSize % defLot
			req.OptionsConfigs[i].BaseLotSize = req.OptionsConfigs[i].BaseLotSize - rem
			if req.OptionsConfigs[i].BaseLotSize == 0 {
				req.OptionsConfigs[i].BaseLotSize = defLot
			}
		}

		req.OptionsConfigs[i].LastNewTradeTime = data.NormalizeTimeHHMMSS(req.OptionsConfigs[i].LastNewTradeTime)
		req.OptionsConfigs[i].AutoSquareOffTime = data.NormalizeTimeHHMMSS(req.OptionsConfigs[i].AutoSquareOffTime)
		req.OptionsConfigs[i].SuperTrendCutoffTime = data.NormalizeTimeHHMMSS(req.OptionsConfigs[i].SuperTrendCutoffTime)
		if req.OptionsConfigs[i].TradeStartTime != "" {
			req.OptionsConfigs[i].TradeStartTime = data.NormalizeTimeHHMMSS(req.OptionsConfigs[i].TradeStartTime)
		} else {
			req.OptionsConfigs[i].TradeStartTime = "09:20:00"
		}
	}

	if len(req.OptionsConfigs) > 0 && tb.db != nil {
		if err := tb.db.SaveOptionsIndexConfigsBatch(ctx, req.OptionsConfigs); err != nil {
			tb.logger.Error("Failed to batch save options index configs", map[string]interface{}{"error": err.Error()})
			http.Error(w, fmt.Sprintf(`{"error":"Failed to save options configs: %s"}`, err.Error()), http.StatusInternalServerError)
			return
		}
	}

	// Update in-memory optIndexConfigs and active OptionsPositionManager immediately
	for i := range req.OptionsConfigs {
		spec, _ := data.ResolveIndexSpec(req.OptionsConfigs[i].IndexSymbol)
		tb.optIndexConfigsMutex.Lock()
		if tb.optIndexConfigs == nil {
			tb.optIndexConfigs = make(map[string]*data.OptionsIndexConfig)
		}
		cfgCopy := req.OptionsConfigs[i]
		tb.optIndexConfigs[spec.Name] = &cfgCopy
		tb.optIndexConfigs[spec.CleanPrefix] = &cfgCopy
		tb.optIndexConfigsMutex.Unlock()

		if mgr := tb.GetOptionsPosManager(spec.Name); mgr != nil {
			mgr.UpdateConfig(&cfgCopy)
		}
		tb.syncOIOptionsConfig(&cfgCopy)
	}
	tOptDone := time.Now()

	// 2. Save System Configs (normalize times to HH:MM:SS, but preserve candle_timeframe e.g. 5m, 1m)
	var mergedConfigs map[string]map[string]string
	if len(req.SystemConfigs) > 0 {
		for _, kv := range req.SystemConfigs {
			for k, v := range kv {
				trimmed := strings.TrimSpace(v)
				if k == "tab_tf_config_json" && strings.HasPrefix(trimmed, "{") {
					var tfMap map[string]string
					if err := json.Unmarshal([]byte(trimmed), &tfMap); err == nil {
						for tk, tv := range tfMap {
							tfMap[tk] = data.NormalizeCandleTimeframe(tv)
						}
						if normBytes, err := json.Marshal(tfMap); err == nil {
							kv[k] = string(normBytes)
						}
					}
				} else if strings.Contains(k, "timeframe") && !strings.HasPrefix(trimmed, "{") {
					kv[k] = data.NormalizeCandleTimeframe(v)
				} else if data.IsClockTimeConfigKey(k) {
					kv[k] = data.NormalizeTimeHHMMSS(v)
				}
			}
		}
		if tb.db != nil {
			if err := tb.db.SaveSystemConfigsBatch(ctx, req.SystemConfigs); err != nil {
				tb.logger.Error("Failed to save system configs batch", map[string]interface{}{"error": err.Error()})
				http.Error(w, fmt.Sprintf(`{"error":"Failed to save system configs: %s"}`, err.Error()), http.StatusInternalServerError)
				return
			}
		}
		tb.sysConfigsMutex.Lock()
		if tb.sysConfigs == nil {
			tb.sysConfigs = make(map[string]map[string]string)
		}
		for cat, kv := range req.SystemConfigs {
			if tb.sysConfigs[cat] == nil {
				tb.sysConfigs[cat] = make(map[string]string)
			}
			for k, v := range kv {
				tb.sysConfigs[cat][k] = v
			}
		}
		mergedConfigs = make(map[string]map[string]string)
		for cat, kv := range tb.sysConfigs {
			mergedConfigs[cat] = make(map[string]string)
			for k, v := range kv {
				mergedConfigs[cat][k] = v
			}
		}
		tb.sysConfigsMutex.Unlock()
	}
	tSysDone := time.Now()

	// 3. Reload modular strategies and risk configurations immediately into memory (0 redundant DB queries)
	if len(mergedConfigs) > 0 {
		tb.loadModularStrategyConfigs(mergedConfigs)
	} else {
		tb.loadModularStrategyConfigs()
	}
	tReloadDone := time.Now()

	tb.logger.Info("handleConfigSave breakdown", map[string]interface{}{
		"options_batch_save_ms": tOptDone.Sub(t0).Milliseconds(),
		"system_batch_save_ms":  tSysDone.Sub(tOptDone).Milliseconds(),
		"in_memory_reload_ms":   tReloadDone.Sub(tSysDone).Milliseconds(),
		"total_duration_ms":     tReloadDone.Sub(t0).Milliseconds(),
		"indices_count":         len(req.OptionsConfigs),
		"categories":            len(req.SystemConfigs),
	})

	tb.recordAudit(r, "CONFIG_SAVE", "/api/config/save", map[string]interface{}{
		"indices_count": len(req.OptionsConfigs),
		"categories":    len(req.SystemConfigs),
	})

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"message": "Settings saved to database and applied in-memory successfully.",
	})
}

// handleConfigRuntimeAudit compares PostgreSQL persisted configurations against in-memory runtime objects
func (tb *TradingBot) handleConfigRuntimeAudit(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	ctx := r.Context()

	// 1. Fetch options configs from DB (or in-memory cache if db is nil)
	var optConfigs []data.OptionsIndexConfig
	if tb.db != nil {
		var err error
		optConfigs, err = tb.db.GetAllOptionsIndexConfigs(ctx)
		if err != nil {
			tb.logger.Error("Failed to fetch options index configs for audit", map[string]interface{}{"error": err.Error()})
			optConfigs = []data.OptionsIndexConfig{}
		}
	} else {
		tb.optIndexConfigsMutex.RLock()
		seen := make(map[string]bool)
		for _, cfg := range tb.optIndexConfigs {
			if cfg != nil && !seen[cfg.IndexSymbol] {
				seen[cfg.IndexSymbol] = true
				optConfigs = append(optConfigs, *cfg)
			}
		}
		tb.optIndexConfigsMutex.RUnlock()
	}

	// 2. Fetch system configs from DB (or in-memory cache if db is nil)
	var sysConfigs map[string]map[string]string
	if tb.db != nil {
		var err error
		sysConfigs, err = tb.db.GetAllSystemConfigs(ctx)
		if err != nil {
			tb.logger.Error("Failed to fetch system configs for audit", map[string]interface{}{"error": err.Error()})
			sysConfigs = make(map[string]map[string]string)
		}
	} else {
		tb.sysConfigsMutex.RLock()
		sysConfigs = tb.sysConfigs
		tb.sysConfigsMutex.RUnlock()
	}
	if sysConfigs == nil {
		sysConfigs = make(map[string]map[string]string)
	}

	type AuditMismatch struct {
		Scope        string `json:"scope"`
		Key          string `json:"key"`
		DBValue      string `json:"db_value"`
		RuntimeValue string `json:"runtime_value"`
		Diff         string `json:"diff"`
	}

	type ScopeSummary struct {
		Synced int    `json:"synced"`
		Total  int    `json:"total"`
		Status string `json:"status"`
	}

	mismatches := make([]AuditMismatch, 0)
	scopeSummaries := make(map[string]*ScopeSummary)

	getScope := func(scope string) *ScopeSummary {
		if s, ok := scopeSummaries[scope]; ok {
			return s
		}
		s := &ScopeSummary{Status: "OK"}
		scopeSummaries[scope] = s
		return s
	}

	checkVal := func(scope, key, dbVal, rtVal string) {
		sum := getScope(scope)
		sum.Total++

		dbTrim := strings.TrimSpace(dbVal)
		rtTrim := strings.TrimSpace(rtVal)

		// 1. Exact string match
		if dbTrim == rtTrim {
			sum.Synced++
			return
		}

		// 2. Case-insensitive boolean match
		if strings.EqualFold(dbTrim, rtTrim) {
			sum.Synced++
			return
		}

		// 3. Normalized time match (e.g. "14:30" vs "14:30:00")
		if data.IsClockTimeConfigKey(key) {
			if data.NormalizeTimeHHMMSS(dbTrim) == data.NormalizeTimeHHMMSS(rtTrim) {
				sum.Synced++
				return
			}
		}

		// 4. Candle timeframe normalization (e.g. "5m" vs "5m")
		if strings.Contains(key, "timeframe") {
			if data.NormalizeCandleTimeframe(dbTrim) == data.NormalizeCandleTimeframe(rtTrim) {
				sum.Synced++
				return
			}
		}

		// 5. Numeric float tolerance match
		dbFloat, errDB := strconv.ParseFloat(dbTrim, 64)
		rtFloat, errRT := strconv.ParseFloat(rtTrim, 64)
		if errDB == nil && errRT == nil {
			if math.Abs(dbFloat-rtFloat) < 0.001 {
				sum.Synced++
				return
			}
		}

		// Mismatch detected!
		sum.Status = "MISMATCH"
		mismatches = append(mismatches, AuditMismatch{
			Scope:        scope,
			Key:          key,
			DBValue:      dbVal,
			RuntimeValue: rtVal,
			Diff:         fmt.Sprintf("DB [%s] != Runtime [%s]", dbVal, rtVal),
		})
	}

	// Scope 1: EQUITY_STRATEGY
	eqMap := sysConfigs["EQUITY_STRATEGY"]
	if eqMap != nil && tb.cfg != nil {
		if v, ok := eqMap["enable_live_trading"]; ok {
			checkVal("EQUITY_STRATEGY", "enable_live_trading", v, fmt.Sprintf("%t", tb.cfg.LiveTrading))
		}
		if v, ok := eqMap["risk_per_trade_inr"]; ok {
			checkVal("EQUITY_STRATEGY", "risk_per_trade_inr", v, fmt.Sprintf("%.2f", tb.cfg.RiskPerTrade))
		}
		if v, ok := eqMap["capital_inr"]; ok {
			checkVal("EQUITY_STRATEGY", "capital_inr", v, fmt.Sprintf("%.2f", tb.cfg.InitialCapital))
		}
		if v, ok := eqMap["max_trades_per_day"]; ok {
			checkVal("EQUITY_STRATEGY", "max_trades_per_day", v, fmt.Sprintf("%d", tb.cfg.MaxTradesPerDay))
		}
		if v, ok := eqMap["max_holding_time_min"]; ok {
			checkVal("EQUITY_STRATEGY", "max_holding_time_min", v, fmt.Sprintf("%d", tb.cfg.MaxHoldingTimeMin))
		}
		if v, ok := eqMap["max_daily_loss_amount"]; ok {
			checkVal("EQUITY_STRATEGY", "max_daily_loss_amount", v, fmt.Sprintf("%.2f", tb.cfg.MaxDailyLossAmount))
		}
		if v, ok := eqMap["max_loss_streaks"]; ok {
			checkVal("EQUITY_STRATEGY", "max_loss_streaks", v, fmt.Sprintf("%d", tb.cfg.MaxLossStreaks))
		}
		if v, ok := eqMap["limit_buffer_pct"]; ok {
			checkVal("EQUITY_STRATEGY", "limit_buffer_pct", v, fmt.Sprintf("%.2f", tb.cfg.LimitBufferPct))
		}
		if v, ok := eqMap["entry_limit_mode"]; ok {
			checkVal("EQUITY_STRATEGY", "entry_limit_mode", v, tb.cfg.EntryLimitMode)
		}
		if v, ok := eqMap["entry_limit_anchor"]; ok {
			checkVal("EQUITY_STRATEGY", "entry_limit_anchor", v, tb.cfg.EntryLimitAnchor)
		}
		if v, ok := eqMap["entry_limit_offset_ticks"]; ok {
			checkVal("EQUITY_STRATEGY", "entry_limit_offset_ticks", v, fmt.Sprintf("%d", tb.cfg.EntryLimitOffsetTicks))
		}
		if v, ok := eqMap["entry_limit_max_chase_ticks"]; ok {
			checkVal("EQUITY_STRATEGY", "entry_limit_max_chase_ticks", v, fmt.Sprintf("%d", tb.cfg.EntryLimitMaxChaseTicks))
		}
		if v, ok := eqMap["entry_limit_timeout_sec"]; ok {
			checkVal("EQUITY_STRATEGY", "entry_limit_timeout_sec", v, fmt.Sprintf("%d", tb.cfg.EntryLimitTimeoutSec))
		}
		if v, ok := eqMap["auto_square_off_time"]; ok {
			checkVal("EQUITY_STRATEGY", "auto_square_off_time", v, tb.cfg.AutoSquareOffTime)
		}
		if v, ok := eqMap["market_trend_alignment_enabled"]; ok && tb.cfg != nil {
			checkVal("EQUITY_STRATEGY", "market_trend_alignment_enabled", v, fmt.Sprintf("%t", tb.cfg.MarketTrendAlignmentEnabled))
		}
		if v, ok := eqMap["market_trend_nifty_ema_period"]; ok && tb.cfg != nil {
			checkVal("EQUITY_STRATEGY", "market_trend_nifty_ema_period", v, fmt.Sprintf("%d", tb.cfg.MarketTrendNiftyEMAPeriod))
		}
	}

	// Scope 2: RISK_MANAGER
	if tb.riskMgr != nil && eqMap != nil {
		if v, ok := eqMap["max_trades_per_day"]; ok {
			checkVal("RISK_MANAGER", "max_trades_per_day", v, fmt.Sprintf("%d", tb.riskMgr.MaxTradesPerDay()))
		}
		if v, ok := eqMap["max_loss_streaks"]; ok {
			checkVal("RISK_MANAGER", "max_loss_streaks", v, fmt.Sprintf("%d", tb.riskMgr.MaxLossStreaks()))
		}
		if v, ok := eqMap["max_holding_time_min"]; ok {
			checkVal("RISK_MANAGER", "max_holding_time_min", v, fmt.Sprintf("%d", tb.riskMgr.MaxHoldingTimeMin()))
		}
		if v, ok := eqMap["max_daily_loss_amount"]; ok {
			checkVal("RISK_MANAGER", "max_daily_loss_amount", v, fmt.Sprintf("%.2f", tb.riskMgr.MaxDailyLossAmount()))
		}
	}

	// Discover active strategy engines
	var es5Eng *strategy.EMAS5BreakoutEngine
	var vbEng *strategy.VandeBharatEngine
	var fbEng *strategy.FakeBreakoutEngine
	var vbtEng *strategy.VandeBharatTrapEngine
	var lvEng *strategy.LowVolumeEngine

	for _, s := range tb.activeStrategies {
		switch eng := s.(type) {
		case *strategy.EMAS5BreakoutEngine:
			es5Eng = eng
		case *strategy.VandeBharatEngine:
			vbEng = eng
		case *strategy.FakeBreakoutEngine:
			fbEng = eng
		case *strategy.VandeBharatTrapEngine:
			vbtEng = eng
		case *strategy.LowVolumeEngine:
			lvEng = eng
		}
	}

	// Scope 3: EMAS5_BREAKOUT
	if es5Eng != nil && eqMap != nil {
		if v, ok := eqMap["es5_max_trades_per_stock"]; ok {
			checkVal("EMAS5_BREAKOUT", "es5_max_trades_per_stock", v, fmt.Sprintf("%d", es5Eng.MaxTradesPerStock()))
		}
		if v, ok := eqMap["es5_rally_candles"]; ok {
			checkVal("EMAS5_BREAKOUT", "es5_rally_candles", v, fmt.Sprintf("%d", es5Eng.RallyCandlesCount()))
		}
		if v, ok := eqMap["es5_min_rebound_pct"]; ok {
			checkVal("EMAS5_BREAKOUT", "es5_min_rebound_pct", v, fmt.Sprintf("%.2f", es5Eng.MinReboundPct()))
		}
		if v, ok := eqMap["es5_master_max_pct"]; ok {
			checkVal("EMAS5_BREAKOUT", "es5_master_max_pct", v, fmt.Sprintf("%.2f", es5Eng.MasterMaxPct()))
		}
		if v, ok := eqMap["es5_max_inside_candles"]; ok {
			checkVal("EMAS5_BREAKOUT", "es5_max_inside_candles", v, fmt.Sprintf("%d", es5Eng.MaxInsideCandles()))
		}
		if v, ok := eqMap["es5_confirm_max_pct"]; ok {
			checkVal("EMAS5_BREAKOUT", "es5_confirm_max_pct", v, fmt.Sprintf("%.2f", es5Eng.ConfirmMaxPct()))
		}
		if v, ok := eqMap["es5_confirm_master_multiplier"]; ok {
			checkVal("EMAS5_BREAKOUT", "es5_confirm_master_multiplier", v, fmt.Sprintf("%.2f", es5Eng.ConfirmMasterMultiplier()))
		}
		if v, ok := eqMap["es5_trade_end_time"]; ok {
			checkVal("EMAS5_BREAKOUT", "es5_trade_end_time", v, es5Eng.TradeEndTime())
		}
		if v, ok := eqMap["es5_candle_timeframe"]; ok {
			checkVal("EMAS5_BREAKOUT", "es5_candle_timeframe", v, es5Eng.CandleTimeFrame())
		}
		if v, ok := eqMap["es5_sl_buffer_pct"]; ok {
			checkVal("EMAS5_BREAKOUT", "es5_sl_buffer_pct", v, fmt.Sprintf("%.2f", es5Eng.SLBufferPct()))
		}
		if v, ok := eqMap["es5_ema_touch_buffer_pct"]; ok {
			checkVal("EMAS5_BREAKOUT", "es5_ema_touch_buffer_pct", v, fmt.Sprintf("%.2f", es5Eng.EMATouchBufferPct()))
		}
		if v, ok := eqMap["es5_master_max_wick_pct"]; ok {
			checkVal("EMAS5_BREAKOUT", "es5_master_max_wick_pct", v, fmt.Sprintf("%.2f", es5Eng.MasterMaxWickPct()))
		}
		if v, ok := eqMap["es5_max_entry_distance_pct"]; ok {
			checkVal("EMAS5_BREAKOUT", "es5_max_entry_distance_pct", v, fmt.Sprintf("%.2f", es5Eng.MaxEntryDistancePct()))
		}
		if v, ok := eqMap["es5_max_setup_wait_candles"]; ok {
			checkVal("EMAS5_BREAKOUT", "es5_max_setup_wait_candles", v, fmt.Sprintf("%d", es5Eng.MaxSetupWaitCandles()))
		}
		if v, ok := eqMap["es5_min_candles_to_ignore"]; ok {
			checkVal("EMAS5_BREAKOUT", "es5_min_candles_to_ignore", v, fmt.Sprintf("%d", es5Eng.MinCandlesToIgnore))
		}
		if v, ok := eqMap["es5_min_pdh_pdl_retrace_pct"]; ok {
			checkVal("EMAS5_BREAKOUT", "es5_min_pdh_pdl_retrace_pct", v, fmt.Sprintf("%.2f", es5Eng.MinPDHPDLRetracePct()))
		}
		if v, ok := eqMap["es5_arc_bounce_tolerance_pct"]; ok {
			checkVal("EMAS5_BREAKOUT", "es5_arc_bounce_tolerance_pct", v, fmt.Sprintf("%.2f", es5Eng.ArcBounceTolerancePct()))
		}
		if v, ok := eqMap["es5_breakout_buffer_pct"]; ok {
			checkVal("EMAS5_BREAKOUT", "es5_breakout_buffer_pct", v, fmt.Sprintf("%.2f", es5Eng.BreakoutBufferPct()))
		}
		if v, ok := eqMap["es5_breakout_buffer_ticks"]; ok {
			checkVal("EMAS5_BREAKOUT", "es5_breakout_buffer_ticks", v, fmt.Sprintf("%d", es5Eng.BreakoutBufferTicks()))
		}
		if v, ok := eqMap["es5_limit_timeout_sec"]; ok && tb.cfg != nil {
			checkVal("EMAS5_BREAKOUT", "es5_limit_timeout_sec", v, fmt.Sprintf("%d", tb.cfg.ES5LimitTimeoutSec))
		}
		if v, ok := eqMap["es5_require_ifp_validation"]; ok {
			checkVal("EMAS5_BREAKOUT", "es5_require_ifp_validation", v, fmt.Sprintf("%t", tb.IsStrategyRequireIFP("EMAS5_BREAKOUT")))
		}
		if v, ok := eqMap["es5_use_broker_sl"]; ok && tb.cfg != nil {
			checkVal("EMAS5_BREAKOUT", "es5_use_broker_sl", v, fmt.Sprintf("%t", tb.cfg.ES5UseBrokerSL))
		}
		if v, ok := eqMap["es5_enforce_market_trend"]; ok && tb.cfg != nil {
			checkVal("EMAS5_BREAKOUT", "es5_enforce_market_trend", v, fmt.Sprintf("%t", tb.cfg.ES5EnforceMarketTrend))
		}
	}

	// Scope 4: VANDE_BHARAT
	if vbEng != nil && eqMap != nil {
		if v, ok := eqMap["vb_master_max_pct"]; ok {
			checkVal("VANDE_BHARAT", "vb_master_max_pct", v, fmt.Sprintf("%.2f", vbEng.MasterMaxPct()))
		}
		if v, ok := eqMap["vb_sl_min_pct"]; ok {
			checkVal("VANDE_BHARAT", "vb_sl_min_pct", v, fmt.Sprintf("%.2f", vbEng.SLMinPct()))
		} else if v, ok := eqMap["vb_confirm_min_pct"]; ok {
			checkVal("VANDE_BHARAT", "vb_confirm_min_pct", v, fmt.Sprintf("%.2f", vbEng.SLMinPct()))
		}
		if v, ok := eqMap["vb_sl_max_pct"]; ok {
			checkVal("VANDE_BHARAT", "vb_sl_max_pct", v, fmt.Sprintf("%.2f", vbEng.SLMaxPct()))
		} else if v, ok := eqMap["vb_confirm_max_pct"]; ok {
			checkVal("VANDE_BHARAT", "vb_confirm_max_pct", v, fmt.Sprintf("%.2f", vbEng.SLMaxPct()))
		}
		if v, ok := eqMap["vb_master_max_wick_pct"]; ok {
			checkVal("VANDE_BHARAT", "vb_master_max_wick_pct", v, fmt.Sprintf("%.2f", vbEng.MasterMaxWickPct()))
		}
		if v, ok := eqMap["vb_min_gap_pct"]; ok {
			checkVal("VANDE_BHARAT", "vb_min_gap_pct", v, fmt.Sprintf("%.2f", vbEng.MinGapPct()))
		}
		if v, ok := eqMap["vb_trade_end_time"]; ok {
			checkVal("VANDE_BHARAT", "vb_trade_end_time", v, vbEng.TradeEndTime())
		}
		if v, ok := eqMap["vb_candle_timeframe"]; ok {
			checkVal("VANDE_BHARAT", "vb_candle_timeframe", v, vbEng.CandleTimeFrame())
		}
		if v, ok := eqMap["vb_min_candles_to_ignore"]; ok {
			checkVal("VANDE_BHARAT", "vb_min_candles_to_ignore", v, fmt.Sprintf("%d", vbEng.MinCandlesToIgnore))
		}
		if v, ok := eqMap["vb_require_ifp_validation"]; ok {
			checkVal("VANDE_BHARAT", "vb_require_ifp_validation", v, fmt.Sprintf("%t", tb.IsStrategyRequireIFP("VANDE_BHARAT")))
		}
		if v, ok := eqMap["vb_use_broker_sl"]; ok && tb.cfg != nil {
			checkVal("VANDE_BHARAT", "vb_use_broker_sl", v, fmt.Sprintf("%t", tb.cfg.VBUseBrokerSL))
		}
		if v, ok := eqMap["vb_sl_buffer_pct"]; ok && tb.cfg != nil {
			checkVal("VANDE_BHARAT", "vb_sl_buffer_pct", v, fmt.Sprintf("%.2f", tb.cfg.VBSLBufferPct))
		}
		if v, ok := eqMap["vb_enforce_market_trend"]; ok && tb.cfg != nil {
			checkVal("VANDE_BHARAT", "vb_enforce_market_trend", v, fmt.Sprintf("%t", tb.cfg.VBEnforceMarketTrend))
		}
		if v, ok := eqMap["vb_breakout_buffer_ticks"]; ok {
			checkVal("VANDE_BHARAT", "vb_breakout_buffer_ticks", v, fmt.Sprintf("%d", vbEng.BreakoutBufferTicks()))
		}
		if v, ok := eqMap["vb_limit_timeout_sec"]; ok && tb.cfg != nil {
			checkVal("VANDE_BHARAT", "vb_limit_timeout_sec", v, fmt.Sprintf("%d", tb.cfg.VBLimitTimeoutSec))
		}
	}

	// Scope 5: FAKE_BREAKOUT
	if fbEng != nil && eqMap != nil {
		if v, ok := eqMap["fb_gap_up_min_pct"]; ok {
			checkVal("FAKE_BREAKOUT", "fb_gap_up_min_pct", v, fmt.Sprintf("%.2f", fbEng.GapUpMinPct()))
		}
		if v, ok := eqMap["fb_gap_up_max_pct"]; ok {
			checkVal("FAKE_BREAKOUT", "fb_gap_up_max_pct", v, fmt.Sprintf("%.2f", fbEng.GapUpMaxPct()))
		}
		if v, ok := eqMap["fb_gap_down_min_pct"]; ok {
			checkVal("FAKE_BREAKOUT", "fb_gap_down_min_pct", v, fmt.Sprintf("%.2f", fbEng.GapDownMinPct()))
		}
		if v, ok := eqMap["fb_gap_down_max_pct"]; ok {
			checkVal("FAKE_BREAKOUT", "fb_gap_down_max_pct", v, fmt.Sprintf("%.2f", fbEng.GapDownMaxPct()))
		}
		if v, ok := eqMap["fb_max_confirmation_pct"]; ok {
			checkVal("FAKE_BREAKOUT", "fb_max_confirmation_pct", v, fmt.Sprintf("%.2f", fbEng.MaxConfirmationPct()))
		}
		if v, ok := eqMap["fb_master_max_wick_pct"]; ok {
			checkVal("FAKE_BREAKOUT", "fb_master_max_wick_pct", v, fmt.Sprintf("%.2f", fbEng.MasterMaxWickPct()))
		}
		if v, ok := eqMap["fb_trade_end_time"]; ok {
			checkVal("FAKE_BREAKOUT", "fb_trade_end_time", v, fbEng.TradeEndTime())
		}
		if v, ok := eqMap["fb_candle_timeframe"]; ok {
			checkVal("FAKE_BREAKOUT", "fb_candle_timeframe", v, fbEng.CandleTimeFrame())
		}
		if v, ok := eqMap["fb_min_candles_to_ignore"]; ok {
			checkVal("FAKE_BREAKOUT", "fb_min_candles_to_ignore", v, fmt.Sprintf("%d", fbEng.MinCandlesToIgnore))
		}
		if v, ok := eqMap["fb_require_ifp_validation"]; ok {
			checkVal("FAKE_BREAKOUT", "fb_require_ifp_validation", v, fmt.Sprintf("%t", tb.IsStrategyRequireIFP("FAKE_BREAKOUT")))
		}
		if v, ok := eqMap["fb_use_broker_sl"]; ok && tb.cfg != nil {
			checkVal("FAKE_BREAKOUT", "fb_use_broker_sl", v, fmt.Sprintf("%t", tb.cfg.FBUseBrokerSL))
		}
		if v, ok := eqMap["fb_sl_buffer_pct"]; ok && tb.cfg != nil {
			checkVal("FAKE_BREAKOUT", "fb_sl_buffer_pct", v, fmt.Sprintf("%.2f", tb.cfg.FBSLBufferPct))
		}
		if v, ok := eqMap["fb_enforce_market_trend"]; ok && tb.cfg != nil {
			checkVal("FAKE_BREAKOUT", "fb_enforce_market_trend", v, fmt.Sprintf("%t", tb.cfg.FBEnforceMarketTrend))
		}
		if v, ok := eqMap["fb_breakout_buffer_ticks"]; ok {
			checkVal("FAKE_BREAKOUT", "fb_breakout_buffer_ticks", v, fmt.Sprintf("%d", fbEng.BreakoutBufferTicks()))
		}
		if v, ok := eqMap["fb_limit_timeout_sec"]; ok && tb.cfg != nil {
			checkVal("FAKE_BREAKOUT", "fb_limit_timeout_sec", v, fmt.Sprintf("%d", tb.cfg.FBLimitTimeoutSec))
		}
	}

	// Scope 6: VANDE_BHARAT_TRAP
	if vbtEng != nil && eqMap != nil {
		if v, ok := eqMap["vbt_fake_master_max_pct"]; ok {
			checkVal("VANDE_BHARAT_TRAP", "vbt_fake_master_max_pct", v, fmt.Sprintf("%.2f", vbtEng.FakeMasterMaxPct()))
		}
		if v, ok := eqMap["vbt_master_max_pct"]; ok {
			checkVal("VANDE_BHARAT_TRAP", "vbt_master_max_pct", v, fmt.Sprintf("%.2f", vbtEng.MasterMaxPct()))
		}
		if v, ok := eqMap["vbt_sl_min_pct"]; ok {
			checkVal("VANDE_BHARAT_TRAP", "vbt_sl_min_pct", v, fmt.Sprintf("%.2f", vbtEng.SLMinPct()))
		}
		if v, ok := eqMap["vbt_sl_max_pct"]; ok {
			checkVal("VANDE_BHARAT_TRAP", "vbt_sl_max_pct", v, fmt.Sprintf("%.2f", vbtEng.SLMaxPct()))
		}
		if v, ok := eqMap["vbt_master_max_wick_pct"]; ok {
			checkVal("VANDE_BHARAT_TRAP", "vbt_master_max_wick_pct", v, fmt.Sprintf("%.2f", vbtEng.MasterMaxWickPct()))
		}
		if v, ok := eqMap["vbt_trade_end_time"]; ok {
			checkVal("VANDE_BHARAT_TRAP", "vbt_trade_end_time", v, vbtEng.TradeEndTime())
		}
		if v, ok := eqMap["vbt_candle_timeframe"]; ok {
			checkVal("VANDE_BHARAT_TRAP", "vbt_candle_timeframe", v, vbtEng.CandleTimeFrame())
		}
		if v, ok := eqMap["vbt_min_candles_to_ignore"]; ok {
			checkVal("VANDE_BHARAT_TRAP", "vbt_min_candles_to_ignore", v, fmt.Sprintf("%d", vbtEng.MinCandlesToIgnore))
		}
		if v, ok := eqMap["vbt_require_ifp_validation"]; ok {
			checkVal("VANDE_BHARAT_TRAP", "vbt_require_ifp_validation", v, fmt.Sprintf("%t", tb.IsStrategyRequireIFP("VANDE_BHARAT_TRAP")))
		}
		if v, ok := eqMap["vbt_use_broker_sl"]; ok && tb.cfg != nil {
			checkVal("VANDE_BHARAT_TRAP", "vbt_use_broker_sl", v, fmt.Sprintf("%t", tb.cfg.VBTUseBrokerSL))
		}
		if v, ok := eqMap["vbt_sl_buffer_pct"]; ok && tb.cfg != nil {
			checkVal("VANDE_BHARAT_TRAP", "vbt_sl_buffer_pct", v, fmt.Sprintf("%.2f", tb.cfg.VBTSLBufferPct))
		}
		if v, ok := eqMap["vbt_enforce_market_trend"]; ok && tb.cfg != nil {
			checkVal("VANDE_BHARAT_TRAP", "vbt_enforce_market_trend", v, fmt.Sprintf("%t", tb.cfg.VBTEnforceMarketTrend))
		}
		if v, ok := eqMap["vbt_breakout_buffer_ticks"]; ok {
			checkVal("VANDE_BHARAT_TRAP", "vbt_breakout_buffer_ticks", v, fmt.Sprintf("%d", vbtEng.BreakoutBufferTicks()))
		}
		if v, ok := eqMap["vbt_limit_timeout_sec"]; ok && tb.cfg != nil {
			checkVal("VANDE_BHARAT_TRAP", "vbt_limit_timeout_sec", v, fmt.Sprintf("%d", tb.cfg.VBTLimitTimeoutSec))
		}
	}

	// Scope 7: LOW_VOLUME
	if lvEng != nil && eqMap != nil {
		if v, ok := eqMap["lv_trade_end_time"]; ok {
			checkVal("LOW_VOLUME", "lv_trade_end_time", v, lvEng.TradeEndTime())
		}
		if v, ok := eqMap["lv_candle_timeframe"]; ok {
			checkVal("LOW_VOLUME", "lv_candle_timeframe", v, lvEng.CandleTimeFrame())
		}
		if v, ok := eqMap["lv_min_candles_to_ignore"]; ok {
			checkVal("LOW_VOLUME", "lv_min_candles_to_ignore", v, fmt.Sprintf("%d", lvEng.MinCandlesToIgnore))
		}
		if v, ok := eqMap["lv_require_ifp_validation"]; ok {
			checkVal("LOW_VOLUME", "lv_require_ifp_validation", v, fmt.Sprintf("%t", tb.IsStrategyRequireIFP("LOW_VOLUME")))
		}
		if v, ok := eqMap["lv_use_broker_sl"]; ok && tb.cfg != nil {
			checkVal("LOW_VOLUME", "lv_use_broker_sl", v, fmt.Sprintf("%t", tb.cfg.LVUseBrokerSL))
		}
		if v, ok := eqMap["lv_sl_buffer_pct"]; ok && tb.cfg != nil {
			checkVal("LOW_VOLUME", "lv_sl_buffer_pct", v, fmt.Sprintf("%.2f", tb.cfg.SLBufferPct))
		}
		if v, ok := eqMap["lv_enforce_market_trend"]; ok && tb.cfg != nil {
			checkVal("LOW_VOLUME", "lv_enforce_market_trend", v, fmt.Sprintf("%t", tb.cfg.LVEnforceMarketTrend))
		}
		if v, ok := eqMap["lv_breakout_buffer_ticks"]; ok {
			checkVal("LOW_VOLUME", "lv_breakout_buffer_ticks", v, fmt.Sprintf("%d", lvEng.BreakoutBufferTicks()))
		}
		if v, ok := eqMap["lv_limit_timeout_sec"]; ok && tb.cfg != nil {
			checkVal("LOW_VOLUME", "lv_limit_timeout_sec", v, fmt.Sprintf("%d", tb.cfg.LVLimitTimeoutSec))
		}
	}

	// Scope 7B: TRADING_STRATEGY (Attached Risk-Reward & Stock Selections)
	if tStratMap := sysConfigs["TRADING_STRATEGY"]; tStratMap != nil {
		tb.strategyRRMapMutex.RLock()
		stratRR := tb.strategyRRMap
		tb.strategyRRMapMutex.RUnlock()

		tb.strategyMultiSelMapMutex.RLock()
		stratMultiSel := tb.strategyMultiSelMap
		tb.strategyMultiSelMapMutex.RUnlock()

		stratPrefixes := map[string]string{
			"LOW_VOLUME":        "lv",
			"VANDE_BHARAT":      "vb",
			"FAKE_BREAKOUT":     "fb",
			"VANDE_BHARAT_TRAP": "vbt",
			"EMAS5_BREAKOUT":    "es5",
		}

		for sName, pfx := range stratPrefixes {
			if v, ok := tStratMap[pfx+"_attached_rr_strategy"]; ok && v != "" {
				checkVal(sName, pfx+"_attached_rr_strategy", v, stratRR[sName])
			}
			if v, ok := tStratMap[pfx+"_attached_selection_strategies"]; ok && v != "" {
				normDB := make([]string, 0)
				for _, part := range strings.Split(v, ",") {
					if n := selection.NormalizeSelectorName(part); n != "" {
						normDB = append(normDB, n)
					}
				}
				rtSels := stratMultiSel[sName]
				checkVal(sName, pfx+"_attached_selection_strategies", strings.Join(normDB, ","), strings.Join(rtSels, ","))
			}
		}
	}

	// Scope 8: OPTIONS_CONFIG
	for _, optCfg := range optConfigs {
		spec, _ := data.ResolveIndexSpec(optCfg.IndexSymbol)
		mgr := tb.GetOptionsPosManager(spec.Name)
		if mgr == nil {
			continue
		}
		scopeName := "OPTIONS_" + spec.CleanPrefix
		checkVal(scopeName, "base_lot_size", fmt.Sprintf("%d", optCfg.BaseLotSize), fmt.Sprintf("%d", mgr.BaseLotSize()))
		checkVal(scopeName, "max_multiplier", fmt.Sprintf("%d", optCfg.MaxMultiplier), fmt.Sprintf("%d", mgr.MaxMultiplier()))
		checkVal(scopeName, "multiplier_on_reversal", fmt.Sprintf("%t", optCfg.MultiplierOnReversal), fmt.Sprintf("%t", mgr.MultiplierOnReversal()))
		checkVal(scopeName, "sl_pct", fmt.Sprintf("%.2f", optCfg.SLPct), fmt.Sprintf("%.2f", mgr.SLPct()))
		checkVal(scopeName, "trail_sl_enabled", fmt.Sprintf("%t", optCfg.TrailSLEnabled), fmt.Sprintf("%t", mgr.TrailSLEnabled()))
		checkVal(scopeName, "trail_sl_pct", fmt.Sprintf("%.2f", optCfg.TrailSLPct), fmt.Sprintf("%.2f", mgr.TrailSLPct()))
		checkVal(scopeName, "max_trades_per_day", fmt.Sprintf("%d", optCfg.MaxTradesPerDay), fmt.Sprintf("%d", mgr.MaxTradesPerDay()))
	}

	// Scope 9: QUANT_SCANNER
	if scMap := sysConfigs["QUANT_SCANNER"]; scMap != nil && tb.cfg != nil {
		if v, ok := scMap["enabled"]; ok {
			checkVal("QUANT_SCANNER", "enabled", v, fmt.Sprintf("%t", tb.cfg.Scanner.Enabled))
		}
		if v, ok := scMap["execution_time"]; ok {
			checkVal("QUANT_SCANNER", "execution_time", v, tb.cfg.Scanner.ExecutionTime)
		}
		if v, ok := scMap["momentum_days"]; ok {
			checkVal("QUANT_SCANNER", "momentum_days", v, fmt.Sprintf("%d", tb.cfg.Scanner.MomentumDays))
		}
		if v, ok := scMap["cluster_daily_enabled"]; ok {
			checkVal("QUANT_SCANNER", "cluster_daily_enabled", v, fmt.Sprintf("%t", tb.cfg.Scanner.ClusterDailyEnabled))
		}
		if v, ok := scMap["cluster_weekly_enabled"]; ok {
			checkVal("QUANT_SCANNER", "cluster_weekly_enabled", v, fmt.Sprintf("%t", tb.cfg.Scanner.ClusterWeeklyEnabled))
		}
		if v, ok := scMap["cluster_ema_fast"]; ok {
			checkVal("QUANT_SCANNER", "cluster_ema_fast", v, fmt.Sprintf("%d", tb.cfg.Scanner.ClusterEMAFast))
		}
		if v, ok := scMap["cluster_ema_mid"]; ok {
			checkVal("QUANT_SCANNER", "cluster_ema_mid", v, fmt.Sprintf("%d", tb.cfg.Scanner.ClusterEMAMid))
		}
		if v, ok := scMap["cluster_ema_slow"]; ok {
			checkVal("QUANT_SCANNER", "cluster_ema_slow", v, fmt.Sprintf("%d", tb.cfg.Scanner.ClusterEMASlow))
		}
	}

	// Scope 10: SELECTION
	if selMap := sysConfigs["SELECTION"]; selMap != nil && tb.cfg != nil {
		if v, ok := selMap["strategy_watchlist_size"]; ok {
			checkVal("SELECTION", "strategy_watchlist_size", v, fmt.Sprintf("%d", tb.cfg.StrategyWatchlistSize))
		}
		if v, ok := selMap["watchlist_max_pct_change"]; ok {
			checkVal("SELECTION", "watchlist_max_pct_change", v, fmt.Sprintf("%.2f", tb.cfg.WatchlistMaxPctChange))
		}
		if v, ok := selMap["sector_scanner_enabled"]; ok {
			checkVal("SELECTION", "sector_scanner_enabled", v, fmt.Sprintf("%t", tb.cfg.SectorScannerEnabled))
		}
		if v, ok := selMap["sector_scanner_top_n"]; ok {
			checkVal("SELECTION", "sector_scanner_top_n", v, fmt.Sprintf("%d", tb.cfg.SectorScannerTopN))
		}
		if v, ok := selMap["sector_scanner_weight"]; ok {
			checkVal("SELECTION", "sector_scanner_weight", v, fmt.Sprintf("%.2f", tb.cfg.SectorScannerWeight))
		}
	}

	totalAudited := 0
	totalSynced := 0
	for _, sum := range scopeSummaries {
		totalAudited += sum.Total
		totalSynced += sum.Synced
		if sum.Synced < sum.Total {
			sum.Status = "MISMATCH"
		} else {
			sum.Status = "OK"
		}
	}

	status := "PERFECT_SYNC"
	slippageDetected := len(mismatches) > 0
	if slippageDetected {
		status = "SLIPPAGE_DETECTED"
	}

	response := map[string]interface{}{
		"status":                   status,
		"slippage_detected":        slippageDetected,
		"total_audited_parameters": totalAudited,
		"synced_parameters":        totalSynced,
		"mismatches":               mismatches,
		"scopes":                   scopeSummaries,
		"server_time_ist":          time.Now().In(data.ISTLocation).Format("2006-01-02 15:04:05 IST"),
	}

	json.NewEncoder(w).Encode(response)
}

// handleSystemRestart handles time-gated bot restart requests from the UI
func (tb *TradingBot) handleSystemRestart(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, `{"error":"Method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}

	nowIST := time.Now().In(data.ISTLocation)
	currentSecOfDay := nowIST.Hour()*3600 + nowIST.Minute()*60 + nowIST.Second()
	allowedBefore := tb.cfg.RestartAllowedBefore
	if allowedBefore == "" {
		allowedBefore = "09:15:00"
	}
	allowedAfter := tb.cfg.RestartAllowedAfter
	if allowedAfter == "" {
		allowedAfter = "15:45:00"
	}
	beforeSec := data.ParseTimeToSeconds(allowedBefore)
	afterSec := data.ParseTimeToSeconds(allowedAfter)

	// Strict Market Hours Restart Lock: Block restart between allowedBefore and allowedAfter
	if currentSecOfDay >= beforeSec && currentSecOfDay < afterSec {
		tb.logger.Warn("Bot restart rejected: locked during live market hours", map[string]interface{}{
			"current_time":   nowIST.Format("15:04:05"),
			"allowed_before": allowedBefore,
			"allowed_after":  allowedAfter,
		})
		w.WriteHeader(http.StatusForbidden)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   fmt.Sprintf("Bot restart is strictly locked during live market hours (%s - %s IST) to protect active trading positions.", allowedBefore, allowedAfter),
		})
		return
	}

	tb.logger.Info("Bot restart initiated from UI. Shutting down process for auto-restart...", map[string]interface{}{
		"current_time": nowIST.Format("15:04:05"),
	})

	tb.recordAudit(r, "SYSTEM_RESTART", "/api/system/restart", map[string]interface{}{
		"current_time": nowIST.Format("15:04:05"),
	})

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"status":  "restarting",
		"message": "Bot restart triggered. The system will reconnect in 3 seconds.",
	})

	go func() {
		time.Sleep(500 * time.Millisecond)
		os.Exit(0)
	}()
}

// normalizeTime normalizes timezones between UTC and IST
func normalizeTime(t time.Time) time.Time {
	return data.NormalizeToIST(t)
}

// handleDailyWatchlistsHistory returns all records from daily_watchlists table
func (tb *TradingBot) handleDailyWatchlistsHistory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	dateParam := r.URL.Query().Get("date")
	var rows *sql.Rows
	var err error

	if dateParam != "" {
		rows, err = tb.db.QueryContext(tb.ctx, `
			SELECT date::TEXT, symbol, token, selectors
			FROM daily_watchlists
			WHERE date = $1
			ORDER BY symbol ASC
		`, dateParam)
	} else {
		rows, err = tb.db.QueryContext(tb.ctx, `
			SELECT date::TEXT, symbol, token, selectors
			FROM daily_watchlists
			ORDER BY date DESC, symbol ASC
		`)
	}

	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	type Item struct {
		Date            string   `json:"date"`
		Symbol          string   `json:"symbol"`
		Token           int64    `json:"token"`
		PrimarySelector string   `json:"primary_selector"`
		ShiftPct        float64  `json:"shift_pct"`
		PriorityRank    int      `json:"priority_rank"`
		Selectors       []string `json:"selectors"`
	}

	list := make([]Item, 0)
	existingSymbols := make(map[string]bool)
	nowIST := time.Now().In(data.ISTLocation)
	todayStr := data.GetEffectiveTradingDate(nowIST)

	configsCopy := make(map[string]selection.StockSelectionStrategyConfig)
	tb.stockSelectionConfigsMutex.RLock()
	for k, v := range tb.stockSelectionConfigs {
		configsCopy[k] = v
	}
	tb.stockSelectionConfigsMutex.RUnlock()

	var foStocksUniverse map[string]int64
	if tb.securityMaster != nil {
		foStocksUniverse, _ = tb.securityMaster.GetFOStocks(tb.ctx)
	}

	footprintsByDate := make(map[string]map[string]bool)
	getFootprintsForDate := func(d string) map[string]bool {
		if fp, ok := footprintsByDate[d]; ok {
			return fp
		}
		if tb.db != nil {
			if fp, err := tb.db.GetFootprintSymbolsForDate(tb.ctx, d); err == nil {
				footprintsByDate[d] = fp
				return fp
			}
		}
		footprintsByDate[d] = make(map[string]bool)
		return footprintsByDate[d]
	}

	for rows.Next() {
		var date, symbol, selectorsStr string
		var token int64
		if err := rows.Scan(&date, &symbol, &token, &selectorsStr); err != nil {
			continue
		}
		isToday := (date == todayStr || date == nowIST.Format("2006-01-02"))
		if isToday && tb.IsStockExcluded(symbol) {
			continue
		}
		existingSymbols[symbol] = true

		var selectors []string
		primarySelector := ""

		// Check if user set a specific selector in memory strictly for today's active session
		var assignedMem string
		if isToday {
			tb.watchlistSelectorMapMutex.RLock()
			assignedMem = tb.watchlistSelectorMap[symbol]
			tb.watchlistSelectorMapMutex.RUnlock()
		}

		hasFO := false
		hasSEC := false
		var manualName string
		var provList []string

		if selectorsStr != "" {
			parts := strings.Split(selectorsStr, ",")
			for _, part := range parts {
				subParts := strings.Split(part, ":")
				if len(subParts) >= 2 {
					prefix := subParts[0]
					val := subParts[1]
					if prefix == "MANUAL" {
						if val != "" && val != "MA" {
							manualName = selection.NormalizeSelectorName(val)
						} else {
							manualName = "NEWS"
						}
					} else if prefix == "PROV" {
						normP := selection.NormalizeSelectorName(val)
						if strings.HasPrefix(val, "MANUAL:") {
							manualName = selection.NormalizeSelectorName(strings.TrimPrefix(val, "MANUAL:"))
						} else if normP == "FO" || normP == "SECURITIES_FO" {
							hasFO = true
						} else if normP == "SECTOR" || normP == "SECTORAL" || normP == "SEC" {
							hasSEC = true
						} else {
							provList = append(provList, normP)
						}
					} else {
						// stratName:selectorName
						normS := selection.NormalizeSelectorName(val)
						if strings.HasPrefix(val, "MANUAL:") {
							manualName = selection.NormalizeSelectorName(strings.TrimPrefix(val, "MANUAL:"))
						} else if normS == "FO" || normS == "SECURITIES_FO" {
							hasFO = true
						} else if normS == "SECTOR" || normS == "SECTORAL" || normS == "SEC" {
							hasSEC = true
						} else {
							provList = append(provList, normS)
						}
					}
				} else if len(subParts) == 1 && subParts[0] != "" {
					norm := selection.NormalizeSelectorName(subParts[0])
					if norm == "FO" || norm == "SECURITIES_FO" {
						hasFO = true
					} else if norm == "SECTOR" || norm == "SECTORAL" || norm == "SEC" {
						hasSEC = true
					} else if norm == "MANUAL" || norm == "MA" {
						manualName = "NEWS"
					} else {
						provList = append(provList, norm)
					}
				}
			}
		}

		// Check if stock is in F&O universe
		if foStocksUniverse != nil && foStocksUniverse[symbol] > 0 {
			hasFO = true
		}

		// Also check in-memory state strictly if today
		if isToday {
			tb.symbolProvenanceMutex.RLock()
			for _, p := range tb.symbolProvenance[symbol] {
				if strings.HasPrefix(p, "MANUAL:") {
					manualName = selection.NormalizeSelectorName(strings.TrimPrefix(p, "MANUAL:"))
				} else {
					normP := selection.NormalizeSelectorName(p)
					if normP == "FO" || normP == "SECURITIES_FO" {
						hasFO = true
					} else if normP == "SECTOR" || normP == "SECTORAL" || normP == "SEC" {
						hasSEC = true
					} else {
						provList = append(provList, normP)
					}
				}
			}
			tb.symbolProvenanceMutex.RUnlock()

			if strings.HasPrefix(assignedMem, "MANUAL:") {
				manualName = selection.NormalizeSelectorName(strings.TrimPrefix(assignedMem, "MANUAL:"))
			} else if assignedMem != "" {
				primarySelector = selection.NormalizeSelectorName(assignedMem)
			}
		}

		// Dropdown Primary Selector mapping (Attached Selection Strategy):
		// For manually added stocks: manualName is ALWAYS the immutable Attached Selection Strategy!
		if manualName != "" {
			primarySelector = manualName
		} else if primarySelector == "" {
			if len(provList) > 0 {
				bestSel := ""
				bestRank := 999
				for _, p := range provList {
					rank := 999
					if cfg, exists := configsCopy[p]; exists && cfg.PriorityRank > 0 {
						rank = cfg.PriorityRank
					}
					if rank < bestRank {
						bestRank = rank
						bestSel = p
					}
				}
				if bestSel != "" {
					primarySelector = bestSel
				}
			}

			if primarySelector == "" {
				if hasSEC {
					primarySelector = selection.SelectorSector
				} else if hasFO {
					primarySelector = selection.SelectorFO
				} else if foStocksUniverse != nil && foStocksUniverse[symbol] > 0 {
					primarySelector = selection.SelectorFO
				} else {
					primarySelector = selection.SelectorOthers
				}
			}
		}

		// Assemble Badges: For manual stocks, display only the explicit Attached Selection Strategy badge
		if manualName != "" {
			addUniqueSelectorBadge(&selectors, formatSelectorBadge(manualName))
		} else {
			addUniqueSelectorBadge(&selectors, formatSelectorBadge(primarySelector))
			if hasSEC && primarySelector != selection.SelectorSector {
				addUniqueSelectorBadge(&selectors, "SEC")
			}
			if hasFO && primarySelector != selection.SelectorFO {
				addUniqueSelectorBadge(&selectors, "FO")
			} else if foStocksUniverse != nil && foStocksUniverse[symbol] > 0 && primarySelector != selection.SelectorFO && len(selectors) < 3 {
				addUniqueSelectorBadge(&selectors, "FO")
			}
			if len(selectors) == 0 {
				addUniqueSelectorBadge(&selectors, "FO")
			}
		}

		if hasIFP := getFootprintsForDate(date)[symbol] || ((date == todayStr || date == nowIST.Format("2006-01-02")) && tb.HasSymbolIFP(symbol)); hasIFP {
			addUniqueSelectorBadge(&selectors, "IFP")
		}

		shiftPct := 0.0
		priorityRank := 1
		if cfg, exists := configsCopy[primarySelector]; exists {
			shiftPct = cfg.LevelShiftPct
			priorityRank = cfg.PriorityRank
		}

		list = append(list, Item{
			Date:            date,
			Symbol:          symbol,
			Token:           token,
			PrimarySelector: primarySelector,
			ShiftPct:        shiftPct,
			PriorityRank:    priorityRank,
			Selectors:       selectors,
		})
	}

	// If querying today (effective or calendar date), ensure all in-memory selected and manual watchlist stocks are represented
	calendarTodayStr := data.NowIST().Format("2006-01-02")
	if dateParam == "" || dateParam == todayStr || dateParam == calendarTodayStr {
		tb.watchlistMutex.RLock()
		wlCopy := make(map[string]int64, len(tb.watchlist))
		for sym, tok := range tb.watchlist {
			wlCopy[sym] = tok
		}
		tb.watchlistMutex.RUnlock()

		for sym, tok := range wlCopy {
			if !existingSymbols[sym] && !tb.IsStockExcluded(sym) {
				existingSymbols[sym] = true

				tb.watchlistSelectorMapMutex.RLock()
				assignedMem := tb.watchlistSelectorMap[sym]
				tb.watchlistSelectorMapMutex.RUnlock()

				isMan := tb.isManualStock(sym)
				var manualName string
				if isMan {
					if strings.HasPrefix(assignedMem, "MANUAL:") {
						manualName = selection.NormalizeSelectorName(strings.TrimPrefix(assignedMem, "MANUAL:"))
					} else if assignedMem != "" {
						manualName = selection.NormalizeSelectorName(assignedMem)
					} else {
						manualName = "NEWS"
					}
				}

				hasFO := false
				hasSEC := false
				var provList []string

				tb.symbolProvenanceMutex.RLock()
				for _, p := range tb.symbolProvenance[sym] {
					if strings.HasPrefix(p, "MANUAL:") {
						manualName = selection.NormalizeSelectorName(strings.TrimPrefix(p, "MANUAL:"))
					} else {
						normP := selection.NormalizeSelectorName(p)
						if normP == "FO" || normP == "SECURITIES_FO" {
							hasFO = true
						} else if normP == "SECTOR" || normP == "SECTORAL" || normP == "SEC" {
							hasSEC = true
						} else {
							provList = append(provList, normP)
						}
					}
				}
				tb.symbolProvenanceMutex.RUnlock()

				if foStocksUniverse != nil && foStocksUniverse[sym] > 0 {
					hasFO = true
				}

				var primSel string
				if !isMan && assignedMem != "" && !strings.HasPrefix(assignedMem, "MANUAL:") {
					primSel = selection.NormalizeSelectorName(assignedMem)
				} else if manualName != "" {
					primSel = manualName
				} else if len(provList) > 0 {
					bestSel := ""
					bestRank := 999
					for _, p := range provList {
						rank := 999
						if cfg, exists := configsCopy[p]; exists && cfg.PriorityRank > 0 {
							rank = cfg.PriorityRank
						}
						if rank < bestRank {
							bestRank = rank
							bestSel = p
						}
					}
					if bestSel != "" {
						primSel = bestSel
					}
				}

				if primSel == "" {
					if hasSEC {
						primSel = selection.SelectorSector
					} else if hasFO {
						primSel = selection.SelectorFO
					} else if foStocksUniverse != nil && foStocksUniverse[sym] > 0 {
						primSel = selection.SelectorFO
					} else {
						primSel = selection.SelectorOthers
					}
				}

				var selectors []string
				addUniqueSelectorBadge(&selectors, formatSelectorBadge(primSel))
				if hasSEC && primSel != selection.SelectorSector {
					addUniqueSelectorBadge(&selectors, "SEC")
				}
				if hasFO && primSel != selection.SelectorFO {
					addUniqueSelectorBadge(&selectors, "FO")
				} else if foStocksUniverse != nil && foStocksUniverse[sym] > 0 && primSel != selection.SelectorFO && len(selectors) < 3 {
					addUniqueSelectorBadge(&selectors, "FO")
				}
				if len(selectors) == 0 {
					addUniqueSelectorBadge(&selectors, "FO")
				}
				if hasIFP := getFootprintsForDate(todayStr)[sym] || tb.HasSymbolIFP(sym); hasIFP {
					addUniqueSelectorBadge(&selectors, "IFP")
				}

				shiftPct := 0.0
				priorityRank := 1
				if cfg, exists := configsCopy[primSel]; exists {
					shiftPct = cfg.LevelShiftPct
					priorityRank = cfg.PriorityRank
				}

				list = append(list, Item{
					Date:            todayStr,
					Symbol:          sym,
					Token:           tok,
					PrimarySelector: primSel,
					ShiftPct:        shiftPct,
					PriorityRank:    priorityRank,
					Selectors:       selectors,
				})
			}
		}
	}

	// If querying a future date, also check daily_manual_watchlist in case items were saved there
	if dateParam != "" && dateParam > todayStr {
		if pDate, pErr := time.ParseInLocation("2006-01-02", dateParam, data.ISTLocation); pErr == nil {
			if manualItems, mErr := tb.db.GetDailyManualWatchlist(tb.ctx, pDate); mErr == nil {
				for _, rawItem := range manualItems {
					parts := strings.Split(rawItem, ":")
					sym := normalizeSymbolAlias(strings.TrimSpace(strings.ToUpper(parts[0])))
					if sym == "" || existingSymbols[sym] {
						continue
					}
					assignedSel := selection.SelectorPDHPDL
					if len(parts) > 1 && parts[1] != "" {
						assignedSel = selection.NormalizeSelectorName(parts[1])
					}
					token := tb.resolveSymbolToken(tb.ctx, sym)
					existingSymbols[sym] = true

					shiftPct := 0.0
					priorityRank := 1
					if cfg, exists := configsCopy[assignedSel]; exists {
						shiftPct = cfg.LevelShiftPct
						priorityRank = cfg.PriorityRank
					}

					list = append(list, Item{
						Date:            dateParam,
						Symbol:          sym,
						Token:           token,
						PrimarySelector: assignedSel,
						ShiftPct:        shiftPct,
						PriorityRank:    priorityRank,
						Selectors:       []string{formatSelectorBadge(assignedSel)},
					})
				}
			}
		}
	}

	json.NewEncoder(w).Encode(list)
}

// handleActivePositions serves current active positions in a flat list
func (tb *TradingBot) handleActivePositions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	var openPositions interface{} = nil
	if tb.riskMgr != nil {
		openPositions = tb.riskMgr.GetOpenPositions()
	}

	// Convert map to slice for easier frontend consumption
	type PosDetail struct {
		OrderID           string    `json:"order_id"`
		Symbol            string    `json:"symbol"`
		Expiry            string    `json:"expiry"`
		ExpiryDate        string    `json:"expiry_date"`
		Quantity          int       `json:"quantity"`
		EntryPrice        float64   `json:"entry_price"`
		Side              string    `json:"side"`
		SLPrice           float64   `json:"sl_price"`
		TargetPrice       float64   `json:"target_price"`
		LatestPrice       float64   `json:"latest_price"`
		Strategy          string    `json:"strategy"`
		CreatedAt         time.Time `json:"created_at"`
		BrokerSLOrderID   string    `json:"broker_sl_order_id"`
		DisableTrailingSL bool      `json:"disable_trailing_sl"`
	}

	list := make([]PosDetail, 0)
	if openPositions != nil {
		posMap := openPositions.(map[string]*risk.Position)
		for _, pos := range posMap {
			if data.IsOptionSymbol(pos.Symbol) {
				continue // Skip option symbols here to avoid duplicates; option managers handle options
			}
			list = append(list, PosDetail{
				OrderID:           pos.OrderID,
				Symbol:            pos.Symbol,
				Expiry:            "INTRADAY",
				ExpiryDate:        "INTRADAY",
				Quantity:          pos.Quantity,
				EntryPrice:        pos.EntryPrice,
				Side:              pos.Side,
				SLPrice:           pos.SLPrice,
				TargetPrice:       pos.Target1Price,
				LatestPrice:       pos.LatestPrice,
				Strategy:          pos.Strategy,
				CreatedAt:         pos.CreatedAt,
				BrokerSLOrderID:   pos.BrokerSLOrderID,
				DisableTrailingSL: pos.DisableTrailingSL,
			})
		}
	}

	seenSymbols := make(map[string]bool)
	if tb.optionsPosMgrs != nil {
		for _, mgr := range tb.optionsPosMgrs {
			if mgr == nil {
				continue
			}
			optPos := mgr.GetActivePosition()
			if optPos != nil && !seenSymbols[optPos.Symbol] {
				seenSymbols[optPos.Symbol] = true
				exp := optPos.ExpiryDate
				if exp == "" {
					exp = optPos.Expiry
				}
				if exp == "" && optPos.Symbol != "" {
					exp = data.ParseOptionExpiryFromSymbol(optPos.Symbol)
				}
				if exp == "" {
					exp = risk.GetUpcomingOptionExpiry(optPos.CreatedAt)
				}
				optPos.ExpiryDate = exp
				optPos.Expiry = exp

				latestPrice := optPos.LatestPrice
				if tb.securityMaster != nil && tb.ticker != nil {
					if optToken, err := tb.securityMaster.GetInstrumentToken(optPos.Symbol); err == nil && optToken > 0 {
						if tick := tb.ticker.GetLatestTick(optToken); tick != nil && tick.LTP > 0 {
							latestPrice = tick.LTP
							optPos.LatestPrice = tick.LTP
						}
					}
				}
				if latestPrice <= 0 {
					latestPrice = optPos.EntryPremium
				}
				list = append(list, PosDetail{
					OrderID:           optPos.OrderID,
					Symbol:            optPos.Symbol,
					Expiry:            exp,
					ExpiryDate:        exp,
					Quantity:          optPos.Quantity,
					EntryPrice:        optPos.EntryPremium,
					Side:              optPos.Side,
					SLPrice:           optPos.SLPrice,
					TargetPrice:       0,
					LatestPrice:       latestPrice,
					Strategy:          "OPTIONS_SUPERTREND",
					CreatedAt:         optPos.CreatedAt,
					BrokerSLOrderID:   "",
					DisableTrailingSL: optPos.DisableTrailingSL,
				})
			}
		}
	} else if tb.optionsPosMgr != nil {
		if optPos := tb.optionsPosMgr.GetActivePosition(); optPos != nil {
			exp := optPos.ExpiryDate
			if exp == "" {
				exp = optPos.Expiry
			}
			if exp == "" && optPos.Symbol != "" {
				exp = data.ParseOptionExpiryFromSymbol(optPos.Symbol)
			}
			if exp == "" {
				exp = risk.GetUpcomingOptionExpiry(optPos.CreatedAt)
			}
			optPos.ExpiryDate = exp
			optPos.Expiry = exp

			latestPrice := optPos.LatestPrice
			if tb.securityMaster != nil && tb.ticker != nil {
				if optToken, err := tb.securityMaster.GetInstrumentToken(optPos.Symbol); err == nil && optToken > 0 {
					if tick := tb.ticker.GetLatestTick(optToken); tick != nil && tick.LTP > 0 {
						latestPrice = tick.LTP
						optPos.LatestPrice = tick.LTP
					}
				}
			}
			if latestPrice <= 0 {
				latestPrice = optPos.EntryPremium
			}
			list = append(list, PosDetail{
				OrderID:           optPos.OrderID,
				Symbol:            optPos.Symbol,
				Expiry:            exp,
				ExpiryDate:        exp,
				Quantity:          optPos.Quantity,
				EntryPrice:        optPos.EntryPremium,
				Side:              optPos.Side,
				SLPrice:           optPos.SLPrice,
				TargetPrice:       0,
				LatestPrice:       latestPrice,
				Strategy:          "OPTIONS_SUPERTREND",
				CreatedAt:         optPos.CreatedAt,
				BrokerSLOrderID:   "",
				DisableTrailingSL: optPos.DisableTrailingSL,
			})
		}
	}

	json.NewEncoder(w).Encode(list)
}

// handleOptionsState serves live Options Bot state & win rate performance metrics
func (tb *TradingBot) handleOptionsState(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	indexParam := r.URL.Query().Get("index")
	if indexParam == "" {
		indexParam = r.URL.Query().Get("symbol")
	}
	if indexParam == "" {
		indexParam = tb.cfg.Options.IndexSymbol
	}

	spec, _ := data.ResolveIndexSpec(indexParam)
	mgr := tb.GetOptionsPosManager(spec.Name)

	var status map[string]interface{}
	if mgr != nil {
		status = mgr.GetStatus()
	} else if tb.optionsPosMgr != nil {
		status = tb.optionsPosMgr.GetStatus()
	} else {
		status = map[string]interface{}{
			"multiplier":        1,
			"last_trend":        "NEUTRAL",
			"sl_stopped_trend":  "",
			"awaiting_reversal": false,
			"paper_balance":     1000000.0,
			"has_active_trade":  false,
		}
	}
	if _, ok := status["disable_trailing_sl"]; !ok {
		status["disable_trailing_sl"] = false
	}
	status["index"] = spec.Name
	status["clean_prefix"] = spec.CleanPrefix
	status["spot_token"] = spec.SpotToken
	status["options_exchange"] = spec.OptionsExchange
	status["base_lot_size"] = spec.BaseLotSize
	status["strike_step"] = spec.StrikeStep
	status["active_indices"] = tb.cfg.Options.ActiveIndices
	status["live_indices"] = tb.cfg.Options.LiveIndices
	status["global_live"] = tb.cfg.Options.LiveTrading
	status["supported_indices"] = data.GetAllSupportedIndices()
	status["live_trading"] = tb.isIndexLiveTrading(spec.Name)
	status["trade_mode"] = tb.cfg.Options.TradeMode
	status["auto_square_off_time"] = tb.cfg.Options.AutoSquareOffTime
	status["last_new_trade_time"] = tb.cfg.Options.LastNewTradeTime
	status["target_entry_premium"] = tb.cfg.Options.TargetEntryPremium
	status["expiry_type"] = tb.cfg.Options.ExpiryType
	status["next_month_days"] = tb.cfg.Options.NextMonthDays
	status["st1_params"] = fmt.Sprintf("(%d, %g)", tb.cfg.Options.SuperTrendST1Period, tb.cfg.Options.SuperTrendST1Factor)
	status["st2_params"] = fmt.Sprintf("(%d, %g)", tb.cfg.Options.SuperTrendST2Period, tb.cfg.Options.SuperTrendST2Factor)
	status["st3_params"] = fmt.Sprintf("(%d, %g)", tb.cfg.Options.SuperTrendST3Period, tb.cfg.Options.SuperTrendST3Factor)
	status["trail_sl_enabled"] = tb.cfg.Options.TrailSLEnabled
	status["trail_sl_buffer_pct"] = tb.cfg.Options.TrailSLBufferPct
	status["trail_sl_buffer_ticks"] = tb.cfg.Options.TrailSLBufferTicks
	status["sl_buffer_ticks"] = tb.cfg.Options.SLBufferTicks
	status["master_candle_buffer_ticks"] = tb.cfg.Options.MasterCandleBufferTicks
	status["enable_index_oi"] = tb.cfg.Options.EnableIndexOI
	if tb.db != nil {
		if dbCfg, err := tb.db.GetOptionsIndexConfig(tb.ctx, spec.Name); err == nil && dbCfg != nil {
			if dbCfg.TrailSLBufferTicks > 0 {
				status["trail_sl_buffer_ticks"] = dbCfg.TrailSLBufferTicks
			}
			if dbCfg.SLBufferTicks > 0 {
				status["sl_buffer_ticks"] = dbCfg.SLBufferTicks
			}
			if dbCfg.MasterCandleBufferTicks >= 0 {
				status["master_candle_buffer_ticks"] = dbCfg.MasterCandleBufferTicks
			}
			if dbCfg.TrailSLBufferPct > 0 {
				status["trail_sl_buffer_pct"] = dbCfg.TrailSLBufferPct
			}
			status["trail_sl_enabled"] = dbCfg.TrailSLEnabled
			if dbCfg.BaseLotSize > 0 {
				status["base_lot_size"] = dbCfg.BaseLotSize
			}
			status["live_trading"] = dbCfg.IsLive
			status["is_active"] = dbCfg.IsActive
			status["enable_index_oi"] = dbCfg.EnableIndexOI
			if dbCfg.TargetEntryPremium > 0 {
				status["target_entry_premium"] = dbCfg.TargetEntryPremium
			}
			if dbCfg.ExpiryType != "" {
				status["expiry_type"] = dbCfg.ExpiryType
			}
		}
	}

	// Dynamic Trend Fallback: If last_trend is NEUTRAL/empty, evaluate latest completed 5m candle from DB
	if currTrend, ok := status["last_trend"].(string); !ok || currTrend == "NEUTRAL" || currTrend == "" {
		if tb.db != nil && spec.SpotToken > 0 {
			if candles, err := tb.db.GetLastNCandles("candles_5m", spec.SpotToken, 100); err == nil && len(candles) >= 20 {
				cutoffSecOfDay := data.ParseTimeToSeconds(tb.cfg.Options.SuperTrendCutoffTime)
				nowIST := time.Now().In(data.ISTLocation)
				nowFloored := nowIST.Truncate(5 * time.Minute)
				var completedCandles []data.Candle
				for _, c := range candles {
					cIST := data.NormalizeToIST(c.Time)
					if cIST.Before(nowFloored) {
						cSecOfDay := cIST.Hour()*3600 + cIST.Minute()*60 + cIST.Second()
						if cSecOfDay <= cutoffSecOfDay {
							completedCandles = append(completedCandles, c)
						}
					}
				}
				if len(completedCandles) >= 20 {
					stEngine := strategy.NewSuperTrendOptionsEngine(
						tb.cfg.Options.SuperTrendST1Period, tb.cfg.Options.SuperTrendST2Period, tb.cfg.Options.SuperTrendST3Period,
						tb.cfg.Options.SuperTrendST1Factor, tb.cfg.Options.SuperTrendST2Factor, tb.cfg.Options.SuperTrendST3Factor,
					)
					res := stEngine.CalculateTripleSuperTrend(completedCandles)
					if res.Trend != "" && res.Trend != "NEUTRAL" {
						status["last_trend"] = res.Trend
					}
				}
			}
		}
	}

	// Query Win Rate & Options Trades Metrics from DB
	var totalTrades, winTrades int
	var totalPnL float64
	ctx := tb.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	cleanPrefix1 := spec.CleanPrefix + "%"
	cleanPrefix2 := cleanPrefix1
	if spec.CleanPrefix == "MIDCPNIFTY" {
		cleanPrefix2 = "MIDCP%"
	} else if strings.Contains(spec.Name, "NIFTY 50") || spec.Name == "NIFTY" {
		cleanPrefix2 = "NIFTY%"
	}

	_ = tb.db.WithContext(ctx).QueryRowContext(ctx, `
		SELECT COUNT(*), COALESCE(SUM(CASE WHEN pnl > 0 THEN 1 ELSE 0 END), 0), COALESCE(SUM(pnl), 0)
		FROM trades
		WHERE strategy = 'OPTIONS_SUPERTREND' AND (symbol LIKE $1 OR symbol LIKE $2 OR $1 = '')
	`, cleanPrefix1, cleanPrefix2).Scan(&totalTrades, &winTrades, &totalPnL)

	winRate := 0.0
	if totalTrades > 0 {
		winRate = (float64(winTrades) / float64(totalTrades)) * 100.0
	}
	status["total_options_trades"] = totalTrades
	status["win_trades"] = winTrades
	status["win_rate_pct"] = winRate
	status["total_options_pnl"] = totalPnL

	json.NewEncoder(w).Encode(status)
}

// handleOptionsIndices returns configured active indices and all supported index specs
func (tb *TradingBot) handleOptionsIndices(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	res := map[string]interface{}{
		"active_indices":    tb.cfg.Options.ActiveIndices,
		"live_indices":      tb.cfg.Options.LiveIndices,
		"global_live":       tb.cfg.Options.LiveTrading,
		"supported_indices": data.GetAllSupportedIndices(),
	}
	json.NewEncoder(w).Encode(res)
}

// handleOptionsReset clears active position state in memory and database
func (tb *TradingBot) handleOptionsReset(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	indexParam := r.URL.Query().Get("index")
	if indexParam == "" {
		indexParam = r.URL.Query().Get("symbol")
	}
	if indexParam != "" {
		spec, _ := data.ResolveIndexSpec(indexParam)
		mgr := tb.GetOptionsPosManager(spec.Name)
		if mgr != nil {
			mgr.ClearActivePosition(tb.ctx)
		}
		if tb.db != nil {
			_, _ = tb.db.WithContext(tb.ctx).ExecContext(tb.ctx, "DELETE FROM options_bot_state WHERE index_symbol = $1", spec.Name)
		}
	} else {
		if tb.optionsPosMgrs != nil {
			for _, mgr := range tb.optionsPosMgrs {
				if mgr != nil {
					mgr.ClearActivePosition(tb.ctx)
				}
			}
		} else if tb.optionsPosMgr != nil {
			tb.optionsPosMgr.ClearActivePosition(tb.ctx)
		}
		if tb.db != nil {
			_, _ = tb.db.WithContext(tb.ctx).ExecContext(tb.ctx, "TRUNCATE options_bot_state; DELETE FROM trades WHERE created_at >= '2026-08-07 00:00:00';")
		}
	}
	json.NewEncoder(w).Encode(map[string]interface{}{"status": "success", "message": "Options position state cleared"})
}

// handleOptionsTradeTrailingSL toggles or sets disable_trailing_sl for an active option trade
func (tb *TradingBot) handleOptionsTradeTrailingSL(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, `{"error":"Method not allowed","success":false}`, http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		Index             string `json:"index"`
		Symbol            string `json:"symbol"`
		DisableTrailingSL *bool  `json:"disable_trailing_sl"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	if req.Index == "" && req.Symbol != "" {
		req.Index = req.Symbol
	}
	if req.Index == "" {
		req.Index = "NIFTY 50"
	}

	spec, _ := data.ResolveIndexSpec(req.Index)
	mgr := tb.GetOptionsPosManager(spec.Name)
	if mgr == nil && tb.optionsPosMgr != nil {
		mgr = tb.optionsPosMgr
	}

	if mgr == nil {
		http.Error(w, `{"error":"Options position manager not found for index","success":false}`, http.StatusNotFound)
		return
	}

	optPos := mgr.GetActivePosition()
	if optPos == nil {
		http.Error(w, `{"error":"No active option trade found to configure trailing SL","success":false}`, http.StatusBadRequest)
		return
	}

	var newDisabled bool
	if req.DisableTrailingSL != nil {
		newDisabled = *req.DisableTrailingSL
	} else {
		newDisabled = !optPos.DisableTrailingSL
	}

	mgr.SetDisableTrailingSL(newDisabled)
	_ = mgr.SaveState(tb.ctx)
	if tb.db != nil {
		_ = tb.db.SaveOpenPositionExtended(tb.ctx, optPos.OrderID, optPos.Symbol, optPos.Quantity, optPos.EntryPremium, optPos.Side, optPos.SLPrice, "OPTIONS_SUPERTREND", optPos.SLOrderID, "NRML", spec.OptionsExchange, newDisabled)
	}

	tb.logger.Info("[OPTIONS TRAILING SL TOGGLED] Successfully updated per-trade trailing SL setting", map[string]interface{}{
		"index":               spec.Name,
		"symbol":              optPos.Symbol,
		"disable_trailing_sl": newDisabled,
		"sl_price":            optPos.SLPrice,
	})

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":             true,
		"index":               spec.Name,
		"symbol":              optPos.Symbol,
		"disable_trailing_sl": newDisabled,
		"trailing_sl_active":  !newDisabled,
		"sl_price":            optPos.SLPrice,
		"message":             fmt.Sprintf("Trailing SL for %s %s", optPos.Symbol, map[bool]string{true: "disabled (paused)", false: "enabled (active)"}[newDisabled]),
	})
}

// handleOptionsExpectedMove calculates analytical expected move bounds and contract sensitivity
// fetching strictly from Zerodha Server API or PostgreSQL Database (no static fallbacks)
func (tb *TradingBot) handleOptionsExpectedMove(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	symbol := r.URL.Query().Get("symbol")
	if symbol == "" {
		symbol = "NIFTY 50"
	}

	token, err := tb.securityMaster.GetInstrumentToken(symbol)
	if err != nil || token <= 0 {
		token = 256265 // NIFTY 50 token
	}

	// 1. Spot & VIX: fetch strictly from Zerodha API or PostgreSQL DB
	spot := 0.0
	vix := 0.0

	if tb.kiteClient != nil {
		if quotes, err := tb.kiteClient.GetQuote("NSE:INDIA VIX", "NSE:NIFTY 50"); err == nil {
			if q, ok := quotes["NSE:INDIA VIX"]; ok && q.LastPrice > 0 {
				vix = q.LastPrice
			}
			if q, ok := quotes["NSE:NIFTY 50"]; ok && q.LastPrice > 0 {
				spot = q.LastPrice
			}
		}
	}

	if spot <= 0 && tb.db != nil {
		candles, err := tb.db.GetLastNCandles("candles_5m", token, 1)
		if err == nil && len(candles) > 0 && candles[len(candles)-1].Close > 0 {
			spot = candles[len(candles)-1].Close
		}
	}

	if vix <= 0 && tb.db != nil {
		vixToken, err := tb.securityMaster.GetInstrumentToken("INDIA VIX")
		if err != nil || vixToken <= 0 {
			vixToken = 264969 // INDIA VIX token
		}
		vixCandles, err := tb.db.GetLastNCandles("candles_5m", vixToken, 1)
		if err == nil && len(vixCandles) > 0 && vixCandles[len(vixCandles)-1].Close > 0 {
			vix = vixCandles[len(vixCandles)-1].Close
		}
	}

	contractSym := r.URL.Query().Get("contract")
	contractLtp := 0.0
	isCall := true

	if tb.optionsPosMgr != nil {
		if optPos := tb.optionsPosMgr.GetActivePosition(); optPos != nil {
			if contractSym == "" {
				contractSym = optPos.Symbol
			}
			contractLtp = optPos.LatestPrice
		}
	}

	if strings.Contains(contractSym, "PE") {
		isCall = false
	}

	atmStrike := 0.0
	strike := 0.0
	if spot > 0 {
		atmStrike = math.Round(spot/50.0) * 50.0
		strike = atmStrike
	}

	// Extract strike from contract symbol if provided (e.g. NIFTY...24900CE)
	if contractSym != "" {
		if re := regexp.MustCompile(`(\d{5})(CE|PE)$`); re.MatchString(contractSym) {
			matches := re.FindStringSubmatch(contractSym)
			if len(matches) == 3 {
				if sVal, err := strconv.ParseFloat(matches[1], 64); err == nil && sVal > 0 {
					strike = sVal
				}
			}
		}
	}

	// Fetch live quote or DB price for target option contract
	if contractSym != "" && tb.kiteClient != nil {
		if quotes, err := tb.kiteClient.GetQuote("NFO:" + contractSym); err == nil {
			if q, ok := quotes["NFO:"+contractSym]; ok && q.LastPrice > 0 {
				contractLtp = q.LastPrice
			}
		}
	}

	if contractLtp <= 0 && contractSym != "" && tb.db != nil && tb.securityMaster != nil {
		if cToken, err := tb.securityMaster.GetInstrumentToken(contractSym); err == nil && cToken > 0 {
			if c, err := tb.db.GetLastNCandles("candles_5m", cToken, 1); err == nil && len(c) > 0 && c[0].Close > 0 {
				contractLtp = c[0].Close
			}
		}
	}

	// 2. Fetch ATM Straddle Price strictly from Zerodha API or PostgreSQL DB
	straddlePrice := 0.0
	if spot > 0 {
		straddlePrice = tb.fetchLiveOrDBATMStraddleQuote(spot, contractSym)
	}

	res := data.CalculateExpectedMove(spot, vix, straddlePrice, contractSym, contractLtp, strike, isCall, time.Now())
	json.NewEncoder(w).Encode(res)
}

// fetchLiveOrDBATMStraddleQuote queries Zerodha API or PostgreSQL database candles for ATM CE and PE contracts
func (tb *TradingBot) fetchLiveOrDBATMStraddleQuote(spot float64, referenceContract string) float64 {
	if spot <= 0 {
		return 0.0
	}

	atmStrike := math.Round(spot/50.0) * 50.0
	var atmCE, atmPE string

	if referenceContract != "" {
		re := regexp.MustCompile(`^(NIFTY\w*?)(\d{5})(CE|PE)$`)
		if matches := re.FindStringSubmatch(referenceContract); len(matches) >= 3 {
			prefix := matches[1]
			atmCE = fmt.Sprintf("%s%dCE", prefix, int(atmStrike))
			atmPE = fmt.Sprintf("%s%dPE", prefix, int(atmStrike))
		}
	}

	if (atmCE == "" || atmPE == "") && tb.kiteClient != nil {
		instruments, err := tb.kiteClient.GetInstrumentsByExchange("NFO")
		if err == nil {
			var earliestExpiry time.Time
			for _, inst := range instruments {
				if inst.Name == "NIFTY" && inst.Segment == "NFO-OPT" && inst.Strike == atmStrike {
					if earliestExpiry.IsZero() || inst.Expiry.Before(earliestExpiry) {
						if !inst.Expiry.Before(time.Now().AddDate(0, 0, -1)) {
							earliestExpiry = inst.Expiry
						}
					}
				}
			}

			if !earliestExpiry.IsZero() {
				for _, inst := range instruments {
					if inst.Name == "NIFTY" && inst.Segment == "NFO-OPT" && inst.Strike == atmStrike && inst.Expiry.Equal(earliestExpiry) {
						if inst.InstrumentType == "CE" {
							atmCE = inst.TradingSymbol
						} else if inst.InstrumentType == "PE" {
							atmPE = inst.TradingSymbol
						}
					}
				}
			}
		}
	}

	if atmCE == "" || atmPE == "" {
		return 0.0
	}

	ceLtp := 0.0
	peLtp := 0.0

	// 1. Query Zerodha Server API live quotes
	if tb.kiteClient != nil {
		if quotes, err := tb.kiteClient.GetQuote("NFO:"+atmCE, "NFO:"+atmPE); err == nil {
			if q, ok := quotes["NFO:"+atmCE]; ok && q.LastPrice > 0 {
				ceLtp = q.LastPrice
			}
			if q, ok := quotes["NFO:"+atmPE]; ok && q.LastPrice > 0 {
				peLtp = q.LastPrice
			}
		}
	}

	// 2. Query PostgreSQL Database candles if live quotes are unquoted
	if ceLtp <= 0 && tb.securityMaster != nil && tb.db != nil {
		if ceToken, err := tb.securityMaster.GetInstrumentToken(atmCE); err == nil && ceToken > 0 {
			if c, err := tb.db.GetLastNCandles("candles_5m", ceToken, 1); err == nil && len(c) > 0 && c[0].Close > 0 {
				ceLtp = c[0].Close
			}
		}
	}

	if peLtp <= 0 && tb.securityMaster != nil && tb.db != nil {
		if peToken, err := tb.securityMaster.GetInstrumentToken(atmPE); err == nil && peToken > 0 {
			if c, err := tb.db.GetLastNCandles("candles_5m", peToken, 1); err == nil && len(c) > 0 && c[0].Close > 0 {
				peLtp = c[0].Close
			}
		}
	}

	if ceLtp > 0 && peLtp > 0 {
		return ceLtp + peLtp
	} else if ceLtp > 0 {
		return ceLtp * 2.0
	} else if peLtp > 0 {
		return peLtp * 2.0
	}

	return 0.0
}

// ensureContractHistoricalData fetches 5m historical candles for an individual option contract from Zerodha API
func (tb *TradingBot) ensureContractHistoricalData(token int64, symbol string, dateParam string) {
	if tb.kiteClient == nil || token <= 0 {
		return
	}
	now := time.Now().In(data.ISTLocation)
	startDate := now.AddDate(0, 0, -5)
	endDate := now
	if dateParam != "" {
		if dt, err := time.ParseInLocation("2006-01-02", dateParam, data.ISTLocation); err == nil {
			startDate = dt.AddDate(0, 0, -3)
			if dt.Before(now) {
				endDate = time.Date(dt.Year(), dt.Month(), dt.Day(), 15, 35, 0, 0, data.ISTLocation)
			}
		}
	}

	tb.logger.Info("Syncing option contract 5m candles from Zerodha API...", map[string]interface{}{
		"symbol": symbol,
		"token":  token,
		"from":   startDate.Format("2006-01-02 15:04:05"),
		"to":     endDate.Format("2006-01-02 15:04:05"),
	})

	for attempt := 1; attempt <= 2; attempt++ {
		hist, err := tb.kiteClient.GetHistoricalData(int(token), "5minute", startDate, endDate, false, false)
		if err == nil && len(hist) > 0 {
			_ = tb.db.SaveHistoricalCandles(tb.ctx, token, hist, "candles_5m")
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// handleOptionsSuperTrends serves 5m historical candles with ST1, ST2, ST3 line values and signal markers
func (tb *TradingBot) handleOptionsSuperTrends(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	symbol := r.URL.Query().Get("index")
	if symbol == "" {
		symbol = r.URL.Query().Get("symbol")
	}
	if symbol == "" {
		symbol = "NIFTY 50"
	}

	isOptionContract := data.IsOptionSymbol(symbol)
	spec, isKnownIndex := data.ResolveIndexSpec(symbol)
	token := int64(0)
	if isOptionContract && tb.securityMaster != nil {
		if optTok, err := tb.securityMaster.GetInstrumentToken(symbol); err == nil && optTok > 0 {
			token = optTok
		}
	}
	if token <= 0 && !isKnownIndex && !isOptionContract {
		token = tb.resolveSymbolToken(tb.ctx, symbol)
	}
	if token <= 0 {
		token = spec.SpotToken
	}
	if token <= 0 {
		token = 256265
	}

	tfParam := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("timeframe")))
	if tfParam == "" {
		tfParam = strings.ToLower(strings.TrimSpace(r.URL.Query().Get("tf")))
	}
	tableName := "candles_5m"
	kiteInterval := "5minute"
	histTf := "5m"
	is1d := tfParam == "1d" || tfParam == "day" || tfParam == "daily" || tfParam == "1day" || tfParam == "d"
	is1m := tfParam == "1m" || tfParam == "1min" || tfParam == "1minute" || tfParam == "1"
	if is1d {
		tableName = "candles_1d"
		kiteInterval = "day"
		histTf = "1D"
	} else if is1m {
		tableName = "candles_1m"
		kiteInterval = "minute"
		histTf = "1m"
	}

	beforeStr := strings.TrimSpace(r.URL.Query().Get("before"))
	limitStr := strings.TrimSpace(r.URL.Query().Get("limit"))
	limit := 500
	if limitStr != "" {
		if pl, err := strconv.Atoi(limitStr); err == nil && pl > 0 {
			if pl > 2000 {
				pl = 2000
			}
			limit = pl
		}
	}

	var beforeTime time.Time
	if beforeStr != "" {
		if sec, err := strconv.ParseInt(beforeStr, 10, 64); err == nil {
			beforeTime = time.Unix(sec, 0).In(data.ISTLocation)
		} else if pt, err := time.ParseInLocation("2006-01-02 15:04:05", beforeStr, data.ISTLocation); err == nil {
			beforeTime = pt
		} else if pt, err := time.ParseInLocation("2006-01-02", beforeStr, data.ISTLocation); err == nil {
			beforeTime = pt
		}
	}

	nowIST := time.Now().In(data.ISTLocation)
	closeHHMM := data.GetCandleMarketCloseHHMM()
	nowHHMM := nowIST.Hour()*100 + nowIST.Minute()
	isMarketHours := nowHHMM >= 915 && nowHHMM <= closeHHMM

	var candles []data.Candle
	var err error

	if !beforeTime.IsZero() {
		// Fetch limit + 120 prior candles so SuperTrend ATR smoothing and EMAs warm up with 100% precision
		warmupLimit := limit + 120
		rawCandles, qErr := tb.db.GetCandlesBefore(tb.ctx, tableName, token, beforeTime, warmupLimit)
		if (qErr != nil || len(rawCandles) < limit) && tb.kiteClient != nil {
			histEnd := beforeTime.Add(-time.Second)
			histStart := histEnd.AddDate(0, 0, -10)
			if is1d {
				histStart = histEnd.AddDate(-2, 0, 0)
			}
			if apiCandles, apiErr := tb.kiteClient.GetHistoricalData(int(token), kiteInterval, histStart, histEnd, false, false); apiErr == nil && len(apiCandles) > 0 {
				_ = tb.db.SaveHistoricalCandles(tb.ctx, token, apiCandles, tableName)
				if reQueried, rErr := tb.db.GetCandlesBefore(tb.ctx, tableName, token, beforeTime, warmupLimit); rErr == nil && len(reQueried) > 0 {
					rawCandles = reQueried
				}
			}
		}
		candles = make([]data.Candle, 0, len(rawCandles))
		for _, rc := range rawCandles {
			candles = append(candles, data.Candle{
				Time:   data.NormalizeToIST(rc.Time),
				Open:   rc.Open,
				High:   rc.High,
				Low:    rc.Low,
				Close:  rc.Close,
				Volume: rc.Volume,
			})
		}
	} else {
		dateParam := strings.TrimSpace(r.URL.Query().Get("date"))
		todayStr := data.GetEffectiveTradingDate(time.Now())
		if dateParam != "" && dateParam != todayStr && !is1d {
			candles, err = tb.db.GetCandlesWithHistory(tb.ctx, token, dateParam, histTf, 150)
		} else {
			candles, err = tb.db.GetLastNCandles(tableName, token, limit)
		}
		if (err != nil || len(candles) == 0) && tb.kiteClient != nil {
			if isOptionContract && histTf == "5m" {
				tb.ensureContractHistoricalData(token, symbol, dateParam)
			} else if isKnownIndex && histTf == "5m" {
				tb.ensureOptionsHistoricalData(spec.Name)
			} else {
				histEnd := nowIST
				histStart := histEnd.AddDate(0, 0, -10)
				if is1d {
					histStart = histEnd.AddDate(-2, 0, 0)
				} else if is1m {
					histStart = histEnd.AddDate(0, 0, -3)
				}
				if apiCandles, apiErr := tb.kiteClient.GetHistoricalData(int(token), kiteInterval, histStart, histEnd, false, false); apiErr == nil && len(apiCandles) > 0 {
					_ = tb.db.SaveHistoricalCandles(tb.ctx, token, apiCandles, tableName)
				}
			}
			if dateParam != "" && dateParam != todayStr && !is1d {
				candles, _ = tb.db.GetCandlesWithHistory(tb.ctx, token, dateParam, histTf, 150)
			} else {
				candles, _ = tb.db.GetLastNCandles(tableName, token, limit)
			}
		} else if isMarketHours && histTf == "5m" && len(candles) > 0 && tb.kiteClient != nil {
			lastCandleTime := data.NormalizeToIST(candles[len(candles)-1].Time)
			if nowIST.Sub(lastCandleTime) > 6*time.Minute {
				if isOptionContract {
					go tb.ensureContractHistoricalData(token, symbol, dateParam)
				} else if isKnownIndex {
					go tb.ensureOptionsHistoricalData(spec.Name)
				}
			}
		}
	}

	st1Period := tb.cfg.Options.SuperTrendST1Period
	st1Multiplier := tb.cfg.Options.SuperTrendST1Factor
	st2Period := tb.cfg.Options.SuperTrendST2Period
	st2Multiplier := tb.cfg.Options.SuperTrendST2Factor
	st3Period := tb.cfg.Options.SuperTrendST3Period
	st3Multiplier := tb.cfg.Options.SuperTrendST3Factor
	stCutoffTime := tb.cfg.Options.SuperTrendCutoffTime
	if tb.db != nil && isKnownIndex && spec.Name != "" {
		if dbOptCfg, err := tb.db.GetOptionsIndexConfig(tb.ctx, spec.Name); err == nil && dbOptCfg != nil {
			if dbOptCfg.ST1Period > 0 {
				st1Period = dbOptCfg.ST1Period
			}
			if dbOptCfg.ST1Multiplier > 0 {
				st1Multiplier = dbOptCfg.ST1Multiplier
			}
			if dbOptCfg.ST2Period > 0 {
				st2Period = dbOptCfg.ST2Period
			}
			if dbOptCfg.ST2Multiplier > 0 {
				st2Multiplier = dbOptCfg.ST2Multiplier
			}
			if dbOptCfg.ST3Period > 0 {
				st3Period = dbOptCfg.ST3Period
			}
			if dbOptCfg.ST3Multiplier > 0 {
				st3Multiplier = dbOptCfg.ST3Multiplier
			}
			if dbOptCfg.SuperTrendCutoffTime != "" {
				stCutoffTime = dbOptCfg.SuperTrendCutoffTime
			}
		}
	}
	if st1Period <= 0 {
		st1Period = 10
	}
	if st1Multiplier <= 0 {
		st1Multiplier = 4.0
	}
	if st2Period <= 0 {
		st2Period = 7
	}
	if st2Multiplier <= 0 {
		st2Multiplier = 3.0
	}
	if st3Period <= 0 {
		st3Period = 7
	}
	if st3Multiplier <= 0 {
		st3Multiplier = 2.0
	}

	// Standardization: Clean, deduplicate and filter post-cutoff candles on 5m to ensure 100% parity across Graph, Audit, and Live Bot
	if histTf == "5m" {
		candles = data.CleanOptions5mCandles(candles, stCutoffTime)
	} else if len(candles) > 1 {
		sort.Slice(candles, func(i, j int) bool {
			return candles[i].Time.Before(candles[j].Time)
		})
	}

	dateStr := r.URL.Query().Get("date")
	nowIST = data.NowIST()
	todayStr := data.GetEffectiveTradingDate(nowIST)
	calendarTodayStr := nowIST.Format("2006-01-02")
	if dateStr == todayStr || dateStr == calendarTodayStr {
		dateStr = ""
	}

	// Auto fallback if dateStr specified but has 0 candles in DB
	if dateStr != "" && len(candles) > 0 {
		hasDate := false
		for _, c := range candles {
			if data.NormalizeToIST(c.Time).Format("2006-01-02") == dateStr {
				hasDate = true
				break
			}
		}
		if !hasDate {
			dateStr = data.NormalizeToIST(candles[len(candles)-1].Time).Format("2006-01-02")
		}
	}

	stEngine := strategy.NewSuperTrendOptionsEngine(
		st1Period, st2Period, st3Period,
		st1Multiplier, st2Multiplier, st3Multiplier,
	)

	// Dynamic custom EMA parameters
	pFast := tb.cfg.EMAFastPeriod
	if q := r.URL.Query().Get("ema_fast"); q != "" {
		if v, err := strconv.Atoi(q); err == nil && v > 0 {
			pFast = v
		}
	}
	pSlow := tb.cfg.EMASlowPeriod
	if q := r.URL.Query().Get("ema_slow"); q != "" {
		if v, err := strconv.Atoi(q); err == nil && v > 0 {
			pSlow = v
		}
	}
	p89 := 89
	if q := r.URL.Query().Get("ema_89"); q != "" {
		if v, err := strconv.Atoi(q); err == nil && v > 0 {
			p89 = v
		}
	}
	p200 := 200
	if q := r.URL.Query().Get("ema_200"); q != "" {
		if v, err := strconv.Atoi(q); err == nil && v > 0 {
			p200 = v
		}
	}
	p300 := 300
	if q := r.URL.Query().Get("ema_300"); q != "" {
		if v, err := strconv.Atoi(q); err == nil && v > 0 {
			p300 = v
		}
	}

	type IndicatorPoint struct {
		Time    int64   `json:"time"`
		Open    float64 `json:"open"`
		High    float64 `json:"high"`
		Low     float64 `json:"low"`
		Close   float64 `json:"close"`
		Volume  int64   `json:"volume"`
		ST1     float64 `json:"st1"`
		ST2     float64 `json:"st2"`
		ST3     float64 `json:"st3"`
		EMAFast float64 `json:"ema_fast,omitempty"`
		EMASlow float64 `json:"ema_slow,omitempty"`
		EMA89   float64 `json:"ema_89,omitempty"`
		EMA200  float64 `json:"ema_200,omitempty"`
		EMA300  float64 `json:"ema_300,omitempty"`
		Trend   string  `json:"trend"`
		Signal  string  `json:"signal"`
	}

	// Query executed options trades to mark actual trade entries and exits on chart candles
	optTrades, _ := tb.db.GetAllTradesHistory(r.Context())
	entryTradeMap := make(map[string]string) // "YYYY-MM-DD HH:MM" -> ENTRY signal
	exitTradeMap := make(map[string]string)  // "YYYY-MM-DD HH:MM" -> EXIT signal

	formatKey := func(t time.Time) string {
		tIST := data.NormalizeToIST(t)
		if histTf == "1m" {
			return tIST.Format("2006-01-02 15:04")
		}
		if histTf == "1D" {
			return tIST.Format("2006-01-02")
		}
		flooredMin := (tIST.Minute() / 5) * 5
		return fmt.Sprintf("%04d-%02d-%02d %02d:%02d", tIST.Year(), tIST.Month(), tIST.Day(), tIST.Hour(), flooredMin)
	}

	// Build candle key index & per-day last candle lookup so post-close exits (e.g. 15:43 EOD) map to the day's last candle
	candleKeySet := make(map[string]bool, len(candles))
	lastCandleKeyByDate := make(map[string]string)
	lastCandleTimeByDate := make(map[string]time.Time)
	for _, c := range candles {
		cIST := data.NormalizeToIST(c.Time)
		cKey := formatKey(cIST)
		cDate := cIST.Format("2006-01-02")
		candleKeySet[cKey] = true
		if prevT, ok := lastCandleTimeByDate[cDate]; !ok || cIST.After(prevT) {
			lastCandleTimeByDate[cDate] = cIST
			lastCandleKeyByDate[cDate] = cKey
		}
	}

	for _, tr := range optTrades {
		match := false
		if isOptionContract {
			match = strings.EqualFold(tr.Symbol, symbol)
		} else {
			matchPrefix := strings.HasPrefix(tr.Symbol, spec.CleanPrefix)
			if !matchPrefix && spec.CleanPrefix == "MIDCPNIFTY" {
				matchPrefix = strings.HasPrefix(tr.Symbol, "MIDCP")
			} else if !matchPrefix && (strings.Contains(spec.Name, "NIFTY 50") || spec.Name == "NIFTY") {
				matchPrefix = strings.HasPrefix(tr.Symbol, "NIFTY")
			}
			match = matchPrefix
		}
		if tr.Strategy == "OPTIONS_SUPERTREND" && match {
			entryTime := tr.EntryTime
			if entryTime.IsZero() {
				entryTime = tr.CreatedAt.Add(-time.Duration(tr.TimeHeldMinutes) * time.Minute)
			}
			entryTimeIST := data.NormalizeToIST(entryTime)
			if entryTimeIST.Hour() < 9 || (entryTimeIST.Hour() == 9 && entryTimeIST.Minute() < 15) {
				entryTimeIST = time.Date(entryTimeIST.Year(), entryTimeIST.Month(), entryTimeIST.Day(), 9, 15, 0, 0, data.ISTLocation)
			}
			entryKey := formatKey(entryTimeIST)

			if isOptionContract {
				if strings.ToUpper(tr.Side) == "BUY" {
					entryTradeMap[entryKey] = "ENTRY_BUY"
				} else {
					entryTradeMap[entryKey] = "ENTRY_SELL"
				}
			} else {
				if strings.Contains(tr.Symbol, "PE") {
					entryTradeMap[entryKey] = "ENTRY_SELL_PE"
				} else if strings.Contains(tr.Symbol, "CE") {
					entryTradeMap[entryKey] = "ENTRY_SELL_CE"
				}
			}

			// Only attach exit markers for completed/closed trades (never for LIVE active trades)
			if tr.Status != "LIVE" {
				exitTime := tr.ExitTime
				if exitTime.IsZero() {
					exitTime = tr.CreatedAt
				}
				if !exitTime.IsZero() {
					exitTimeIST := data.NormalizeToIST(exitTime)
					exitKey := formatKey(exitTimeIST)
					if !candleKeySet[exitKey] {
						exitDate := exitTimeIST.Format("2006-01-02")
						if lastT, hasDay := lastCandleTimeByDate[exitDate]; hasDay && exitTimeIST.After(lastT) {
							exitKey = lastCandleKeyByDate[exitDate]
						}
					}
					statusUpper := strings.ToUpper(tr.Status)
					if exitTimeIST.Hour() == 15 && exitTimeIST.Minute() >= 14 {
						exitTradeMap[exitKey] = "EXIT_EOD"
					} else if strings.Contains(statusUpper, "SL") || strings.Contains(statusUpper, "STOP") || (tr.EntryPrice > 0 && tr.ExitPrice >= tr.EntryPrice*1.45) {
						exitTradeMap[exitKey] = "EXIT_SL"
					} else if strings.Contains(statusUpper, "EOD") {
						exitTradeMap[exitKey] = "EXIT_EOD"
					} else if strings.Contains(statusUpper, "REVERSAL") {
						exitTradeMap[exitKey] = "EXIT_REVERSAL"
					} else if tr.PnL >= 0 {
						exitTradeMap[exitKey] = "EXIT_PROFIT"
					} else {
						exitTradeMap[exitKey] = "EXIT_REVERSAL"
					}
				}
			}
		}
	}

	// Also attach active live options trade entry marker if present for this index / contract
	if mgr := tb.GetOptionsPosManager(spec.Name); mgr != nil {
		if optPos := mgr.GetActivePosition(); optPos != nil {
			if !isOptionContract || strings.EqualFold(optPos.Symbol, symbol) {
				entryKey := formatKey(optPos.CreatedAt)
				if isOptionContract {
					if strings.ToUpper(optPos.Side) == "BUY" {
						entryTradeMap[entryKey] = "ENTRY_BUY"
					} else {
						entryTradeMap[entryKey] = "ENTRY_SELL"
					}
				} else {
					if strings.Contains(optPos.Symbol, "PE") {
						entryTradeMap[entryKey] = "ENTRY_SELL_PE"
					} else if strings.Contains(optPos.Symbol, "CE") {
						entryTradeMap[entryKey] = "ENTRY_SELL_CE"
					}
				}
			}
		}
	}

	series := stEngine.CalculateTripleSuperTrendSeries(candles)
	allCloses := make([]float64, len(candles))
	for i, c := range candles {
		allCloses[i] = c.Close
	}
	ind := strategy.NewIndicators(tb.logger.Logger, 20, 14, 10)
	emaFast := ind.CalculateEMA(allCloses, pFast)
	emaSlow := ind.CalculateEMA(allCloses, pSlow)
	ema89 := ind.CalculateEMA(allCloses, p89)
	ema200 := ind.CalculateEMA(allCloses, p200)
	ema300 := ind.CalculateEMA(allCloses, p300)

	var allPoints []IndicatorPoint
	for i, c := range candles {
		res := series[i]
		cKey := formatKey(c.Time)

		// Build signal markers strictly from executed trade records and active live positions (emit once per trade key)
		var sigParts []string
		if entrySig, exists := entryTradeMap[cKey]; exists {
			sigParts = append(sigParts, entrySig)
			delete(entryTradeMap, cKey)
		}
		if exitSig, exists := exitTradeMap[cKey]; exists {
			sigParts = append(sigParts, exitSig)
			delete(exitTradeMap, cKey)
		}

		sig := ""
		if len(sigParts) > 0 {
			sig = strings.Join(sigParts, ",")
		}

		var ef, es, e89, e200, e300 float64
		if i < len(emaFast) {
			ef = emaFast[i]
		}
		if i < len(emaSlow) {
			es = emaSlow[i]
		}
		if i < len(ema89) {
			e89 = ema89[i]
		}
		if i < len(ema200) {
			e200 = ema200[i]
		}
		if i < len(ema300) {
			e300 = ema300[i]
		}

		allPoints = append(allPoints, IndicatorPoint{
			Time:    c.Time.Unix(),
			Open:    c.Open,
			High:    c.High,
			Low:     c.Low,
			Close:   c.Close,
			Volume:  c.Volume,
			ST1:     res.ST1.Value,
			ST2:     res.ST2.Value,
			ST3:     res.ST3.Value,
			EMAFast: ef,
			EMASlow: es,
			EMA89:   e89,
			EMA200:  e200,
			EMA300:  e300,
			Trend:   res.Trend,
			Signal:  sig,
		})
	}

	// 1. If paginating backwards before a specific timestamp, return the points before that timestamp capped at limit
	if !beforeTime.IsZero() {
		var olderPoints []IndicatorPoint
		for _, pt := range allPoints {
			if pt.Time < beforeTime.Unix() {
				olderPoints = append(olderPoints, pt)
			}
		}
		if len(olderPoints) > limit {
			olderPoints = olderPoints[len(olderPoints)-limit:]
		}
		json.NewEncoder(w).Encode(olderPoints)
		return
	}

	// 2. If a specific target date was requested in the date picker, enforce 2-day continuity (Rule 16)
	if dateStr != "" {
		dateCandleCount := make(map[string]int)
		for _, pt := range allPoints {
			dStr := time.Unix(pt.Time, 0).In(data.ISTLocation).Format("2006-01-02")
			dateCandleCount[dStr]++
		}

		todayStr := data.GetEffectiveTradingDate(time.Now())
		var uniqueDates []string
		seenDateMap := make(map[string]bool)
		for _, pt := range allPoints {
			dStr := time.Unix(pt.Time, 0).In(data.ISTLocation).Format("2006-01-02")
			if !seenDateMap[dStr] {
				seenDateMap[dStr] = true
				// Include valid trading sessions (at least 5 candles) or today's live session
				if dateCandleCount[dStr] >= 5 || dStr == todayStr {
					uniqueDates = append(uniqueDates, dStr)
				}
			}
		}

		allowedDates := make(map[string]bool)
		targetDate := dateStr
		allowedDates[targetDate] = true
		for idx, dStr := range uniqueDates {
			if dStr == targetDate {
				if idx > 0 {
					allowedDates[uniqueDates[idx-1]] = true // Include previous trading day for multi-day continuity
				}
				break
			}
		}

		var list []IndicatorPoint
		for _, pt := range allPoints {
			candDate := time.Unix(pt.Time, 0).In(data.ISTLocation).Format("2006-01-02")
			if allowedDates[candDate] {
				list = append(list, pt)
			}
		}
		json.NewEncoder(w).Encode(list)
		return
	}

	// 3. Default graph (no specific date or before filter): Return all available points up to limit
	if len(allPoints) > limit {
		allPoints = allPoints[len(allPoints)-limit:]
	}
	json.NewEncoder(w).Encode(allPoints)
}

// handleOptionsMode GETs options bot mode configuration strictly loaded from .env environment settings
func (tb *TradingBot) handleOptionsMode(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	indexParam := r.URL.Query().Get("index")
	if indexParam == "" {
		indexParam = r.URL.Query().Get("symbol")
	}
	isLive := tb.cfg.Options.LiveTrading
	if indexParam != "" {
		isLive = tb.isIndexLiveTrading(indexParam)
	}

	resp := map[string]interface{}{
		"success":        true,
		"live_trading":   isLive,
		"global_live":    tb.cfg.Options.LiveTrading,
		"live_indices":   tb.cfg.Options.LiveIndices,
		"active_indices": tb.cfg.Options.ActiveIndices,
		"trade_mode":     tb.cfg.Options.TradeMode,
		"read_only":      true,
	}
	json.NewEncoder(w).Encode(resp)
}

// handleScannerResults returns stock scanner results from DB by date (or latest if unspecified)
func (tb *TradingBot) handleScannerResults(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	dateStr := r.URL.Query().Get("date")
	results, err := tb.db.GetScannerResultsByDate(r.Context(), dateStr)
	if err != nil {
		tb.logger.Error("Failed to fetch scanner results", map[string]interface{}{"error": err.Error()})
		http.Error(w, "Failed to fetch scanner results", http.StatusInternalServerError)
		return
	}
	if results == nil {
		results = []data.DBScanResult{}
	}
	if tsMap := tb.GetLastZerodhaTimestamps(r.Context()); len(tsMap) > 0 {
		if latest, ok := tsMap["quant_scanner_sync"]; ok && latest != "" {
			w.Header().Set("X-Last-Zerodha-Sync", latest)
		} else if latest, ok := tsMap["quant_scanner"]; ok && latest != "" {
			w.Header().Set("X-Last-Zerodha-Sync", latest)
		}
	}
	json.NewEncoder(w).Encode(results)
}

// handleScannerDates returns a list of distinct historical scan dates stored in PostgreSQL
func (tb *TradingBot) handleScannerDates(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	dates, err := tb.db.GetScannerDates(r.Context())
	if err != nil {
		tb.logger.Error("Failed to fetch scanner dates", map[string]interface{}{"error": err.Error()})
		http.Error(w, "Failed to fetch scanner dates", http.StatusInternalServerError)
		return
	}
	if dates == nil {
		dates = []string{}
	}
	json.NewEncoder(w).Encode(dates)
}

// handleScannerRun triggers an immediate manual scan run in background
func (tb *TradingBot) handleScannerRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")

	if tb.scanner == nil {
		http.Error(w, "Scanner engine not initialized", http.StatusInternalServerError)
		return
	}

	if atomic.LoadInt32(&tb.isScannerRunning) == 1 {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": true,
			"status":  "RUNNING",
			"message": "Live scan is currently in progress in background across all NSE Cash & F&O stocks...",
		})
		return
	}

	atomic.StoreInt32(&tb.isScannerRunning, 1)

	// Launch scan asynchronously in background goroutine
	go func() {
		defer atomic.StoreInt32(&tb.isScannerRunning, 0)
		tb.logger.Info("Starting background quant stock scan across all NSE Cash & F&O stocks...", nil)

		results, err := tb.scanner.RunScan(context.Background())
		if err != nil {
			tb.logger.Error("Background quant stock scan failed", map[string]interface{}{"error": err.Error()})
			return
		}
		tb.ifpMu.Lock()
		tb.lastQuantSync = data.NowIST()
		tb.ifpMu.Unlock()

		var dbResults []data.DBScanResult
		scanDate := data.NowIST().Format("2006-01-02")
		if !data.IsTradingDay(data.NowIST()) {
			scanDate = data.GetEffectiveTradingDate(data.NowIST())
		}
		for _, res := range results {
			dbResults = append(dbResults, res.ToDBScanResult(scanDate, res.CreatedAt))
		}

		if saveErr := tb.db.SaveScannerResults(context.Background(), dbResults); saveErr != nil {
			tb.logger.Error("Failed to save background scan results to database", map[string]interface{}{"error": saveErr.Error()})
		} else {
			tb.logger.Info("Background quant stock scan saved to database successfully", map[string]interface{}{"total": len(dbResults)})
		}
	}()

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"status":  "STARTED",
		"message": "Live scan started in background across all NSE Cash & F&O stocks. Results will update automatically.",
	})
}

// handleExcludeStock handles permanently deleting a stock from trade selection and database
func (tb *TradingBot) handleExcludeStock(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if r.Method != http.MethodPost && r.Method != http.MethodDelete && r.Method != http.MethodPut {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		Action string `json:"action"` // "delete"
		Symbol string `json:"symbol"`
		Date   string `json:"date"` // optional YYYY-MM-DD
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Symbol == "" {
		req.Symbol = r.URL.Query().Get("symbol")
		req.Action = r.URL.Query().Get("action")
		req.Date = r.URL.Query().Get("date")
	}

	symbol := normalizeSymbolAlias(strings.TrimSpace(strings.ToUpper(req.Symbol)))

	if symbol == "" {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]interface{}{"success": false, "error": "Symbol is required"})
		return
	}

	nowInLoc := time.Now().In(data.ISTLocation)
	effTodayStr := data.GetEffectiveTradingDate(nowInLoc)
	targetDateStr := req.Date
	if targetDateStr == "" {
		targetDateStr = effTodayStr
	}
	targetDate, _ := time.ParseInLocation("2006-01-02", targetDateStr, data.ISTLocation)

	if targetDateStr < effTodayStr {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "Cannot perform trade selection actions on previous day data",
		})
		return
	}

	isTargetToday := (targetDateStr == effTodayStr)

	if isTargetToday {
		// 1. Check if a trade is currently active for this symbol in RiskManager
		if tb.riskMgr != nil {
			positions := tb.riskMgr.GetOpenPositions()
			for _, pos := range positions {
				if pos.Symbol == symbol && pos.Quantity != 0 {
					w.WriteHeader(http.StatusBadRequest)
					json.NewEncoder(w).Encode(map[string]interface{}{
						"success": false,
						"error":   fmt.Sprintf("Cannot delete stock while a trade is currently active for %s", symbol),
					})
					return
				}
			}
		}

		// 2. Check if an options trade is active for this symbol
		if tb.optionsPosMgr != nil {
			if optPos := tb.optionsPosMgr.GetActivePosition(); optPos != nil {
				if strings.Contains(optPos.Symbol, symbol) {
					w.WriteHeader(http.StatusBadRequest)
					json.NewEncoder(w).Encode(map[string]interface{}{
						"success": false,
						"error":   fmt.Sprintf("Cannot delete stock while an options trade is active for %s", symbol),
					})
					return
				}
			}
		}

		// 3. Remove from active watchlist map across all strategy engines & unsubscribe ticker
		tb.watchlistMutex.Lock()
		token := tb.watchlist[symbol]
		delete(tb.watchlist, symbol)
		for stratName := range tb.strategyWatchlists {
			if tb.strategyWatchlists[stratName] != nil {
				delete(tb.strategyWatchlists[stratName], symbol)
			}
		}
		tb.watchlistMutex.Unlock()

		tb.watchlistSelectorMapMutex.Lock()
		delete(tb.watchlistSelectorMap, symbol)
		tb.watchlistSelectorMapMutex.Unlock()

		tb.symbolProvenanceMutex.Lock()
		delete(tb.symbolProvenance, symbol)
		tb.symbolProvenanceMutex.Unlock()

		tb.ExcludeStock(symbol)

		if token > 0 && tb.ticker != nil {
			tb.ticker.Unsubscribe([]int64{token})
		}
	}

	// 4. Permanently delete from PostgreSQL database tables (daily_watchlists & daily_manual_watchlist)
	if err := tb.db.DeleteDailyWatchlistStock(tb.ctx, targetDateStr, symbol); err != nil {
		tb.logger.Error("Failed to delete stock from daily_watchlists table", map[string]interface{}{"error": err.Error(), "symbol": symbol})
	}
	if err := tb.db.RemoveSymbolFromDailyManualWatchlist(tb.ctx, targetDate, symbol); err != nil {
		tb.logger.Error("Failed to remove stock from daily_manual_watchlist table", map[string]interface{}{"error": err.Error(), "symbol": symbol})
	}
	tb.InvalidateManualWatchlistCache()

	tb.logger.Info("Permanently deleted stock from trade selection and database", map[string]interface{}{"symbol": symbol, "date": targetDateStr})

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"message": fmt.Sprintf("Stock %s permanently deleted from watchlist and database", symbol),
		"symbol":  symbol,
	})
}

// handleUpdateDailyWatchlistStrategy handles changing the stock selection strategy on an individual stock
func (tb *TradingBot) handleUpdateDailyWatchlistStrategy(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost && r.Method != http.MethodPut {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		Date     string `json:"date"`     // optional YYYY-MM-DD
		Symbol   string `json:"symbol"`   // e.g. "TCS"
		Selector string `json:"selector"` // e.g. "52WH_52WL"
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON payload", http.StatusBadRequest)
		return
	}

	symbol := normalizeSymbolAlias(strings.TrimSpace(strings.ToUpper(req.Symbol)))
	if symbol == "" {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]interface{}{"success": false, "error": "Symbol is required"})
		return
	}

	nowInLoc := time.Now().In(data.ISTLocation)
	effTodayStr := data.GetEffectiveTradingDate(nowInLoc)
	targetDateStr := req.Date
	if targetDateStr == "" {
		targetDateStr = effTodayStr
	}
	targetDate, _ := time.ParseInLocation("2006-01-02", targetDateStr, data.ISTLocation)

	if targetDateStr < effTodayStr {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "Cannot modify selection strategy for previous day data",
		})
		return
	}

	normSelector := selection.SelectorFO
	if validSel, ok := selection.ValidateSelectorMethod(req.Selector); ok {
		normSelector = validSel
	} else if norm := selection.NormalizeSelectorName(req.Selector); norm != "" {
		normSelector = norm
	}

	// 1. Update in PostgreSQL daily_watchlists table (merging with existing non-manual selectors)
	existingDBItems, _ := tb.db.GetDailyWatchlist(tb.ctx, targetDateStr)
	var mergedSel string = "MANUAL:" + normSelector
	foundExisting := false
	for _, ex := range existingDBItems {
		if ex.Symbol == symbol {
			foundExisting = true
			if ex.Selectors != "" {
				var kept []string
				for _, part := range strings.Split(ex.Selectors, ",") {
					part = strings.TrimSpace(part)
					if !strings.HasPrefix(part, "MANUAL:") && part != "MANUAL" {
						kept = append(kept, part)
					}
				}
				kept = append(kept, "MANUAL:"+normSelector)
				mergedSel = strings.Join(kept, ",")
			}
			break
		}
	}
	if foundExisting {
		if err := tb.db.UpdateDailyWatchlistSelector(tb.ctx, targetDateStr, symbol, mergedSel); err != nil {
			tb.logger.Error("Failed to update daily_watchlists selector", map[string]interface{}{"error": err.Error()})
		}
	} else {
		token := tb.resolveSymbolToken(tb.ctx, symbol)
		_ = tb.db.UpsertDailyWatchlistItems(tb.ctx, []data.DailyWatchlistItem{{
			Date:      targetDateStr,
			Symbol:    symbol,
			Token:     token,
			Selectors: mergedSel,
		}})
	}

	// 2. Update in PostgreSQL daily_manual_watchlist table
	if err := tb.db.UpdateSymbolInDailyManualWatchlist(tb.ctx, targetDate, symbol, normSelector); err != nil {
		tb.logger.Error("Failed to update daily_manual_watchlist", map[string]interface{}{"error": err.Error()})
	}
	tb.InvalidateManualWatchlistCache()

	// 3. Update in-memory selector map & active engines ONLY if targetDate is today
	if targetDateStr == effTodayStr {
		tb.watchlistSelectorMapMutex.Lock()
		tb.watchlistSelectorMap[symbol] = "MANUAL:" + normSelector
		tb.watchlistSelectorMapMutex.Unlock()

		tb.symbolProvenanceMutex.Lock()
		var newProvs []string
		for _, p := range tb.symbolProvenance[symbol] {
			if !strings.HasPrefix(p, "MANUAL") {
				newProvs = append(newProvs, p)
			}
		}
		newProvs = append(newProvs, "MANUAL", "MANUAL:"+normSelector, normSelector)
		tb.symbolProvenance[symbol] = newProvs
		tb.symbolProvenanceMutex.Unlock()

		// 4. Update level shifted High/Low on active strategy engines
		token := tb.resolveSymbolToken(tb.ctx, symbol)
		if token > 0 {
			high, low, closeVal, _ := tb.getQuickPreviousDayLevels(token, symbol, data.ISTLocation)
			_, shiftPct := tb.resolveSymbolSelectorAndShift(symbol)
			shiftedHigh := selection.CalculateLevelShiftedHigh(high, shiftPct, 0.05)
			shiftedLow := selection.CalculateLevelShiftedLow(low, shiftPct, 0.05)
			tb.watchlistMutex.Lock()
			for _, strat := range tb.activeStrategies {
				if vbEngine, isVB := strat.(*strategy.VandeBharatEngine); isVB {
					vbEngine.SetPreviousDayLevels(symbol, shiftedHigh, shiftedLow, closeVal)
				} else if vbtEngine, isVBT := strat.(*strategy.VandeBharatTrapEngine); isVBT {
					vbtEngine.SetPreviousDayLevels(symbol, shiftedHigh, shiftedLow, closeVal)
				} else if es5Engine, isES5 := strat.(*strategy.EMAS5BreakoutEngine); isES5 {
					es5Engine.SetPreviousDayLevels(symbol, shiftedHigh, shiftedLow, closeVal)
				} else if lvEngine, isLV := strat.(*strategy.LowVolumeEngine); isLV {
					lvEngine.SetPreviousDayHighLow(symbol, shiftedHigh, shiftedLow)
				}
			}
			tb.watchlistMutex.Unlock()
		}

		// 5. Reconcile in-memory strategy watchlists dynamically
		tb.ReconcileStrategyWatchlists()
	}

	tb.logger.Info("Updated stock selection strategy", map[string]interface{}{
		"symbol":   symbol,
		"selector": normSelector,
		"date":     targetDateStr,
	})

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":  true,
		"message":  fmt.Sprintf("Selection strategy for %s updated to %s", symbol, normSelector),
		"symbol":   symbol,
		"selector": normSelector,
	})
}

// getSymbolQueryParam extracts the stock symbol from request query parameters.
// It gracefully handles unescaped ampersands (e.g. ?symbol=M&M or ?symbol=M&MFIN)
// where standard Go URL query parsing splits at '&' and sets symbol to "M".
func getSymbolQueryParam(r *http.Request) string {
	sym := strings.TrimSpace(r.URL.Query().Get("symbol"))
	if sym == "M" {
		raw := r.URL.RawQuery
		if strings.Contains(raw, "symbol=M&MFIN") || r.URL.Query().Has("MFIN") {
			return "M&MFIN"
		}
		if strings.Contains(raw, "symbol=M&M") || r.URL.Query().Has("M") {
			return "M&M"
		}
	}
	return sym
}

// normalizeSymbolAlias normalizes common symbol aliases to official NSE/BSE tradingsymbols
func normalizeSymbolAlias(symbol string) string {
	sym := strings.TrimSpace(strings.ToUpper(symbol))
	switch sym {
	case "SBI":
		return "SBIN"
	case "L&T":
		return "LT"
	case "BAJAJ AUTO":
		return "BAJAJ-AUTO"
	case "M&M", "MM":
		return "M&M"
	case "NIFTY":
		return "NIFTY 50"
	case "BANKNIFTY":
		return "NIFTY BANK"
	}
	return sym
}

// resolveSymbolToken resolves a symbol token from DB, security master, or Zerodha API
func (tb *TradingBot) resolveSymbolToken(ctx context.Context, symbol string) int64 {
	normSym := normalizeSymbolAlias(symbol)

	// Check if symbol is a supported Indian index (NIFTY 50, NIFTY BANK, BSE SENSEX, FINNIFTY, MIDCPNIFTY)
	if spec, ok := data.ResolveIndexSpec(normSym); ok {
		if strings.EqualFold(spec.Name, normSym) || strings.EqualFold(spec.CleanPrefix, normSym) || strings.EqualFold(spec.Name, symbol) || strings.EqualFold(spec.CleanPrefix, symbol) {
			return spec.SpotToken
		}
		for _, alias := range spec.Aliases {
			if strings.EqualFold(alias, normSym) || strings.EqualFold(alias, symbol) {
				return spec.SpotToken
			}
		}
	}

	token, err := tb.db.ResolveSymbolToken(ctx, normSym)
	if err == nil && token > 0 {
		return token
	}
	if normSym != symbol {
		token, err = tb.db.ResolveSymbolToken(ctx, symbol)
		if err == nil && token > 0 {
			return token
		}
	}

	if tb.securityMaster != nil {
		token, err = tb.securityMaster.GetInstrumentToken(normSym)
		if err == nil && token > 0 {
			return token
		}
		if normSym != symbol {
			token, err = tb.securityMaster.GetInstrumentToken(symbol)
			if err == nil && token > 0 {
				return token
			}
		}

		token, err = tb.securityMaster.ResolveAndAddSymbol(ctx, normSym)
		if err == nil && token > 0 {
			return token
		}
		if normSym != symbol {
			token, err = tb.securityMaster.ResolveAndAddSymbol(ctx, symbol)
			if err == nil && token > 0 {
				return token
			}
		}
	}
	return 0
}

// handleSectors handles GET, POST, DELETE for sector definitions
func (tb *TradingBot) handleSectors(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.Method {
	case http.MethodGet:
		sectors, err := tb.db.GetSectorDefinitions(r.Context())
		if err != nil {
			http.Error(w, fmt.Sprintf(`{"error":"failed to fetch sectors: %v"}`, err), http.StatusInternalServerError)
			return
		}
		if sectors == nil {
			sectors = make([]data.SectorDefinition, 0)
		}
		json.NewEncoder(w).Encode(sectors)

	case http.MethodPost:
		var req struct {
			SectorName string      `json:"sector_name"`
			Symbols    interface{} `json:"symbols"`
			IsActive   *bool       `json:"is_active"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, `{"error":"invalid request payload"}`, http.StatusBadRequest)
			return
		}

		cleanName := strings.TrimSpace(strings.ToUpper(req.SectorName))
		if cleanName == "" {
			http.Error(w, `{"error":"sector_name is required"}`, http.StatusBadRequest)
			return
		}

		var symList []string
		switch v := req.Symbols.(type) {
		case []interface{}:
			for _, item := range v {
				if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
					symList = append(symList, strings.TrimSpace(strings.ToUpper(s)))
				}
			}
		case []string:
			for _, s := range v {
				if strings.TrimSpace(s) != "" {
					symList = append(symList, strings.TrimSpace(strings.ToUpper(s)))
				}
			}
		case string:
			parts := strings.Split(v, ",")
			for _, p := range parts {
				s := strings.TrimSpace(strings.ToUpper(p))
				if s != "" {
					symList = append(symList, s)
				}
			}
		}

		isActive := true
		if req.IsActive != nil {
			isActive = *req.IsActive
		}

		if err := tb.db.SaveSectorDefinition(r.Context(), cleanName, symList, isActive); err != nil {
			http.Error(w, fmt.Sprintf(`{"error":"failed to save sector: %v"}`, err), http.StatusInternalServerError)
			return
		}

		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success":     true,
			"sector_name": cleanName,
			"symbols":     symList,
			"is_active":   isActive,
			"stock_count": len(symList),
		})

	case http.MethodDelete:
		sectorName := strings.TrimSpace(strings.ToUpper(r.URL.Query().Get("sector")))
		if sectorName == "" {
			var req struct {
				SectorName string `json:"sector_name"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err == nil {
				sectorName = strings.TrimSpace(strings.ToUpper(req.SectorName))
			}
		}
		if sectorName == "" {
			http.Error(w, `{"error":"sector parameter or sector_name is required"}`, http.StatusBadRequest)
			return
		}

		if err := tb.db.DeleteSectorDefinition(r.Context(), sectorName); err != nil {
			http.Error(w, fmt.Sprintf(`{"error":"failed to delete sector: %v"}`, err), http.StatusInternalServerError)
			return
		}

		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success":     true,
			"sector_name": sectorName,
			"message":     "Sector deleted successfully",
		})

	default:
		http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
	}
}

// handleResetSectors handles POST /api/sectors/reset to restore default 9 sectors
func (tb *TradingBot) handleResetSectors(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}

	if err := tb.db.ResetDefaultSectors(r.Context()); err != nil {
		http.Error(w, fmt.Sprintf(`{"error":"failed to reset default sectors: %v"}`, err), http.StatusInternalServerError)
		return
	}

	sectors, _ := tb.db.GetSectorDefinitions(r.Context())
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"message": "Sectors reset to default 9 categories",
		"sectors": sectors,
	})
}

// handleSeederStatus handles GET /api/seeder/status returning real-time progress of historical candle seeder
func (tb *TradingBot) handleSeederStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if tb.seeder == nil {
		json.NewEncoder(w).Encode(data.SeederStatus{})
		return
	}
	json.NewEncoder(w).Encode(tb.seeder.GetStatus())
}

// handleSeederRun handles POST /api/seeder/run to manually trigger background pre-market seeding
func (tb *TradingBot) handleSeederRun(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}
	if tb.seeder == nil {
		http.Error(w, `{"error":"seeder not initialized"}`, http.StatusBadRequest)
		return
	}
	tb.triggerPreMarketSeeding("MANUAL_UI")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"status":  "STARTED",
		"message": "Pre-market historical candle seeding started in background.",
	})
}

// handleSeederVerifyFOCandles handles POST /api/seeder/verify-fo-candles?days=30 to verify & repair all F&O stock candles
func (tb *TradingBot) handleSeederVerifyFOCandles(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}
	if tb.seeder == nil {
		http.Error(w, `{"error":"seeder not initialized"}`, http.StatusBadRequest)
		return
	}
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	if days <= 0 || days > 365 {
		days = 30
	}
	go func(d int) {
		_, _ = tb.seeder.VerifyAndRepairFOCandles(tb.ctx, d)
	}(days)

	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"status":  "STARTED",
		"days":    days,
		"message": fmt.Sprintf("F&O stock candle verification & repair started in background (last %d days).", days),
	})
}

func formatSelectorBadge(name string) string {
	norm := selection.NormalizeSelectorName(name)
	switch norm {
	case "FO", "SECURITIES_FO":
		return "FO"
	case "SECTOR", "SECTORAL", "SECTORAL_SELECTOR":
		return "SEC"
	case "PDH_PDL", "PDH":
		return "PDH"
	case "52WH_52WL", "52WH", "52W":
		return "52W"
	case "ATH_ATL", "ATH":
		return "ATH"
	case "NEWS":
		return "NEWS"
	case "HIGH_IMPACT_NEWS", "HIN":
		return "HIN"
	case "RESULT", "EARNINGS", "RESULTS", "RES":
		return "RESULT"
	case "QUANT_SCANNER", "QUANT":
		return "QUANT"
	case "PT_SCREENER", "PTS":
		return "PTS"
	case "PT_ADVANCE", "PTA":
		return "PTA"
	case "OTHERS", "OTHER", "MISC", "OTH":
		return "OTH"
	case "VOLUME_SPIKE", "VOL_SPIKE", "VOLUME_SURGE", "VOL_SURGE", "VOLSPIKE":
		return "VOLSPIKE"
	case "MANUAL", "MA":
		return "MA"
	case "EQUITY_VOLUME_GAINERS", "EVG":
		return "EVG"
	case "IFP", "INSTITUTIONAL_FOOTPRINT", "FOOTPRINT":
		return "IFP"
	default:
		return name
	}
}

func addUniqueBadge(symbolStrats map[string][]string, symbol string, badge string) {
	if badge == "" {
		return
	}
	for _, existing := range symbolStrats[symbol] {
		if existing == badge {
			return
		}
	}
	symbolStrats[symbol] = append(symbolStrats[symbol], badge)
}

func addUniqueSelectorBadge(selectors *[]string, badge string) {
	if selectors == nil || badge == "" {
		return
	}
	for _, existing := range *selectors {
		if existing == badge {
			return
		}
	}
	*selectors = append(*selectors, badge)
}

// handleManualTradesSync handles on-demand manual trade polling from Zerodha
func (tb *TradingBot) handleManualTradesSync(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, `{"error":"Method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}

	count, err := tb.SyncManualTradesFromBroker()
	if err != nil {
		tb.logger.Error("Manual trades sync failed", map[string]interface{}{"error": err.Error()})
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   err.Error(),
		})
		return
	}

	openPositions := tb.riskMgr.GetOpenPositions()
	var manualPositions []*risk.Position
	for _, pos := range openPositions {
		if pos.Strategy == "MANUAL" {
			manualPositions = append(manualPositions, pos)
		}
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":          true,
		"synced_new_count": count,
		"total_manual_pos": len(manualPositions),
		"manual_positions": manualPositions,
		"message":          fmt.Sprintf("Manual trade sync complete! Found %d new trade(s), %d active manual position(s).", count, len(manualPositions)),
	})
}

// handleManualTradesStatus returns current manual trade synchronization settings and active manual positions
func (tb *TradingBot) handleManualTradesStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	openPositions := tb.riskMgr.GetOpenPositions()
	var manualPositions []*risk.Position
	for _, pos := range openPositions {
		if pos.Strategy == "MANUAL" {
			manualPositions = append(manualPositions, pos)
		}
	}

	response := map[string]interface{}{
		"sync_enabled":         tb.cfg.ManualTradeSyncEnabled,
		"poll_minutes":         tb.cfg.ManualTradePollMinutes,
		"attached_rr_strategy": tb.cfg.ManualTradeAttachedRRStrategy,
		"rr_ratio":             tb.cfg.ManualTradeRRRatio,
		"partial_exit_pct":     tb.cfg.ManualTradePartialExitPct,
		"default_sl_pct":       tb.cfg.ManualTradeDefaultSLPct,
		"move_sl_to_cost":      tb.cfg.ManualTradeMoveSLToCost,
		"cost_buffer_pct":      tb.cfg.ManualTradeCostBufferPct,
		"use_broker_sl":        tb.cfg.ManualTradeUseBrokerSL,
		"active_manual_count":  len(manualPositions),
		"active_manual_trades": manualPositions,
	}

	json.NewEncoder(w).Encode(response)
}

// handleStockStrategyAudit handles GET /api/strategy/stock-audit?symbol=...&date=...&strategy=...
func (tb *TradingBot) handleStockStrategyAudit(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if r.Method != http.MethodGet {
		http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}

	symbol := normalizeSymbolAlias(strings.TrimSpace(getSymbolQueryParam(r)))
	if symbol == "" {
		http.Error(w, `{"error":"symbol query parameter is required"}`, http.StatusBadRequest)
		return
	}

	dateStr := strings.TrimSpace(r.URL.Query().Get("date"))
	strategyFilter := strings.TrimSpace(r.URL.Query().Get("strategy"))
	if strategyFilter == "" {
		strategyFilter = "ALL"
	}
	timeframe := strings.TrimSpace(r.URL.Query().Get("timeframe"))

	analyzer := tb.auditAnalyzer
	if analyzer == nil {
		analyzer = strategy.NewAuditAnalyzer(tb.logger.Logger, tb.db, tb.securityMaster)
	}

	auditResp, err := analyzer.AuditStock(r.Context(), symbol, dateStr, strategyFilter, timeframe)
	if err != nil {
		tb.logger.Error("Failed to audit stock strategy", map[string]interface{}{"symbol": symbol, "error": err.Error()})
		http.Error(w, fmt.Sprintf(`{"error":"failed to audit stock: %v"}`, err), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(auditResp)
}

// handleStrategyEvents handles GET /api/strategy/events?symbol=...&strategy=...&stage=...&severity=...&date=...&search=...&limit=...&since_id=...
func (tb *TradingBot) handleStrategyEvents(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if r.Method != http.MethodGet {
		http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}

	symbol := normalizeSymbolAlias(strings.TrimSpace(getSymbolQueryParam(r)))
	if symbol == "" {
		symbol = "ALL"
	}

	strategyFilter := strings.TrimSpace(r.URL.Query().Get("strategy"))
	if strategyFilter == "" {
		strategyFilter = "ALL"
	}

	stage := strings.TrimSpace(r.URL.Query().Get("stage"))
	if stage == "" {
		stage = "ALL"
	}

	severity := strings.TrimSpace(r.URL.Query().Get("severity"))
	if severity == "" {
		severity = "ALL"
	}

	dateStr := strings.TrimSpace(r.URL.Query().Get("date"))
	if dateStr == "" {
		dateStr = time.Now().In(data.ISTLocation).Format("2006-01-02")
	}

	search := strings.TrimSpace(r.URL.Query().Get("search"))

	limit := 100
	if lStr := strings.TrimSpace(r.URL.Query().Get("limit")); lStr != "" {
		if l, err := strconv.Atoi(lStr); err == nil && l > 0 {
			limit = l
		}
	}

	sinceID := 0
	if sStr := strings.TrimSpace(r.URL.Query().Get("since_id")); sStr != "" {
		if s, err := strconv.Atoi(sStr); err == nil && s >= 0 {
			sinceID = s
		}
	}

	var events []data.StrategyEvent
	var err error

	if tb.tracer != nil {
		events, err = tb.tracer.QueryRecent(r.Context(), symbol, dateStr, strategyFilter, stage, severity, search, limit, sinceID)
	} else if tb.db != nil {
		events, err = tb.db.QueryStrategyEvents(r.Context(), symbol, dateStr, strategyFilter, stage, severity, search, limit, sinceID)
	}

	if err != nil {
		tb.logger.Error("Failed to query strategy events", map[string]interface{}{"error": err.Error(), "symbol": symbol, "strategy": strategyFilter})
		http.Error(w, fmt.Sprintf(`{"error":"failed to query events: %v"}`, err), http.StatusInternalServerError)
		return
	}

	if events == nil {
		events = []data.StrategyEvent{}
	}

	maxID := sinceID
	for _, ev := range events {
		if ev.ID > maxID {
			maxID = ev.ID
		}
	}

	response := map[string]interface{}{
		"events":    events,
		"count":     len(events),
		"max_id":    maxID,
		"since_id":  sinceID,
		"symbol":    symbol,
		"strategy":  strategyFilter,
		"stage":     stage,
		"severity":  severity,
		"date":      dateStr,
		"timestamp": time.Now().In(data.ISTLocation).Format(time.RFC3339),
	}

	json.NewEncoder(w).Encode(response)
}

// handleFootprintsRecent returns recent institutional footprints from database
func (tb *TradingBot) handleFootprintsRecent(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	limit := 2000
	if l := r.URL.Query().Get("limit"); l != "" {
		if val, err := strconv.Atoi(l); err == nil && val > 0 {
			if val > 10000 {
				val = 10000
			}
			limit = val
		}
	}

	symbol := strings.TrimSpace(r.URL.Query().Get("symbol"))
	dateParam := strings.TrimSpace(r.URL.Query().Get("date"))

	var records []data.FootprintRecord
	var err error
	if tb.db != nil {
		targetDate := dateParam
		if targetDate == "" {
			targetDate = data.NowIST().Format("2006-01-02")
		}
		records, err = tb.db.GetFootprintsByDate(r.Context(), targetDate, symbol, limit)
	}

	if err != nil {
		tb.logger.Error("Failed to fetch footprints", map[string]interface{}{"error": err.Error()})
		http.Error(w, fmt.Sprintf(`{"error":"failed to fetch footprints: %v"}`, err), http.StatusInternalServerError)
		return
	}

	totalValue := 0.0
	buyValue := 0.0
	sellValue := 0.0
	for _, rec := range records {
		totalValue += rec.TradeValue
		if rec.Side == "BUY" {
			buyValue += rec.TradeValue
		} else if rec.Side == "SELL" {
			sellValue += rec.TradeValue
		}
	}

	response := map[string]interface{}{
		"footprints":        records,
		"count":             len(records),
		"total_value":       totalValue,
		"buy_value":         buyValue,
		"sell_value":        sellValue,
		"date":              dateParam,
		"last_zerodha_data": tb.GetLastZerodhaTimestamps(r.Context()),
		"timestamp":         time.Now().In(data.ISTLocation).Format(time.RFC3339),
	}
	json.NewEncoder(w).Encode(response)
}

// handleFootprintsRecalculate triggers manual recalibration of footprint baselines and CVD
func (tb *TradingBot) handleFootprintsRecalculate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if tb.footprintScanner == nil {
		http.Error(w, `{"error":"footprint scanner not initialized"}`, http.StatusBadRequest)
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		if err := tb.footprintScanner.RecalculateFootprints(ctx); err != nil {
			tb.logger.Error("Footprint manual recalculation failed", map[string]interface{}{"error": err.Error()})
		}
	}()

	response := map[string]interface{}{
		"status":    "initiated",
		"message":   "Footprint recalculation started in background",
		"timestamp": time.Now().In(data.ISTLocation).Format(time.RFC3339),
	}
	json.NewEncoder(w).Encode(response)
}

// handleStockEventsTimeline returns 7-day chronological institutional block deals and order flow events
func (tb *TradingBot) handleStockEventsTimeline(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	symbol := strings.TrimSpace(r.URL.Query().Get("symbol"))
	days := 7
	if dStr := r.URL.Query().Get("days"); dStr != "" {
		if dVal, err := strconv.Atoi(dStr); err == nil && dVal > 0 {
			days = dVal
		}
	}
	limit := 1000
	if lStr := r.URL.Query().Get("limit"); lStr != "" {
		if lVal, err := strconv.Atoi(lStr); err == nil && lVal > 0 {
			if lVal > 5000 {
				lVal = 5000
			}
			limit = lVal
		}
	}

	var fromTime, toTime time.Time
	fromStr := strings.TrimSpace(r.URL.Query().Get("from"))
	if fromStr == "" {
		fromStr = strings.TrimSpace(r.URL.Query().Get("from_date"))
	}
	toStr := strings.TrimSpace(r.URL.Query().Get("to"))
	if toStr == "" {
		toStr = strings.TrimSpace(r.URL.Query().Get("to_date"))
	}

	if fromStr != "" {
		if t, err := time.ParseInLocation("2006-01-02", fromStr, data.ISTLocation); err == nil {
			fromTime = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, data.ISTLocation)
			if toStr == "" {
				toTime = time.Date(t.Year(), t.Month(), t.Day(), 23, 59, 59, 999999999, data.ISTLocation)
			}
		}
	}
	if toStr != "" {
		if t, err := time.ParseInLocation("2006-01-02", toStr, data.ISTLocation); err == nil {
			toTime = time.Date(t.Year(), t.Month(), t.Day(), 23, 59, 59, 999999999, data.ISTLocation)
			if fromStr == "" {
				fromTime = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, data.ISTLocation)
			}
		}
	}

	var records []data.FootprintRecord
	var err error
	if tb.db != nil {
		records, err = tb.db.GetFootprintsTimeline(r.Context(), symbol, fromTime, toTime, days, limit)
	}

	if err != nil {
		tb.logger.Error("Failed to fetch stock events timeline", map[string]interface{}{"error": err.Error(), "symbol": symbol})
		http.Error(w, fmt.Sprintf(`{"error":"failed to fetch stock events: %v"}`, err), http.StatusInternalServerError)
		return
	}

	totalValue := 0.0
	buyValue := 0.0
	sellValue := 0.0
	blockCount := 0
	absorptionCount := 0

	for _, rec := range records {
		totalValue += rec.TradeValue
		if rec.Side == "BUY" {
			buyValue += rec.TradeValue
		} else if rec.Side == "SELL" {
			sellValue += rec.TradeValue
		}

		if rec.TradeValue >= 5000000 || rec.Multiplier >= 3.0 || strings.Contains(rec.TriggerReason, "BLOCK") {
			blockCount++
		}
		if strings.Contains(rec.TriggerReason, "ABSORPTION") {
			absorptionCount++
		}
	}

	response := map[string]interface{}{
		"symbol":           symbol,
		"days":             days,
		"from_date":        fromStr,
		"to_date":          toStr,
		"count":            len(records),
		"total_value":      totalValue,
		"buy_value":        buyValue,
		"sell_value":       sellValue,
		"block_deals":      blockCount,
		"absorptions":      absorptionCount,
		"events":           records,
		"retention_policy": "7 days (auto-pruned)",
		"timestamp":        time.Now().In(data.ISTLocation).Format(time.RFC3339),
	}
	json.NewEncoder(w).Encode(response)
}

// ============================================================================
// 👣 INSTITUTIONAL FOOTPRINT (IFP) SUITE HANDLERS
// ============================================================================

// handleIFPVolumeSurge returns multi-day volume anomaly analysis and 4-quadrant rankings
func (tb *TradingBot) handleIFPVolumeSurge(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	lookback := 20
	if lbStr := r.URL.Query().Get("lookback"); lbStr != "" {
		if val, err := strconv.Atoi(lbStr); err == nil && (val == 10 || val == 20 || val == 30 || val == 50) {
			lookback = val
		}
	}

	minMultiplier := 2.0
	if mStr := r.URL.Query().Get("multiplier"); mStr != "" {
		if val, err := strconv.ParseFloat(mStr, 64); err == nil && val >= 0 {
			minMultiplier = val
		}
	}

	quadrantFilter := strings.TrimSpace(strings.ToUpper(r.URL.Query().Get("quadrant")))

	if tb.volumeSurgeScanner == nil {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"records": []data.VolumeSurgeRecord{},
			"count":   0,
			"status":  "scanner_not_initialized",
		})
		return
	}

	// 1. Gather all live prices & cumulative day volumes across F&O universe (and DB fallback)
	now := data.NowIST()
	todayStr := now.Format("2006-01-02")
	dateParam := strings.TrimSpace(r.URL.Query().Get("date"))

	var records []data.VolumeSurgeRecord
	var dataSource string
	var syncTime time.Time

	if dateParam == "" || dateParam == todayStr {
		if liveRecs, ts, src, err := tb.FetchLiveVolumeSurges(r.Context(), lookback, minMultiplier, quadrantFilter); err == nil && len(liveRecs) > 0 {
			records = liveRecs
			syncTime = ts
			dataSource = src
		}
	}

	// Unit test / warm cache fallback when live Zerodha quotes & ticks aren't running
	if len(records) == 0 && (dateParam == "" || dateParam == todayStr) && tb.volumeSurgeScanner != nil {
		records = tb.volumeSurgeScanner.GetCachedRecords(minMultiplier, quadrantFilter)
		if len(records) > 0 {
			dataSource = "IN_MEMORY_CACHE"
		}
	}

	// Fallback to database baselines & daily/intraday candles (historical dates or offline)
	if len(records) == 0 && tb.db != nil {
		dbRecords, err := tb.db.GetVolumeSurgesFromBaselinesForDate(r.Context(), dateParam, lookback, minMultiplier, quadrantFilter)
		if err == nil && len(dbRecords) > 0 {
			records = dbRecords
			dataSource = "DATABASE_BASELINE"
			syncTime = dbRecords[0].UpdatedAt
		}
	}
	if records == nil {
		records = []data.VolumeSurgeRecord{}
	}
	_ = dataSource
	_ = syncTime

	// 3. Filter by quadrant if requested and calculate counts
	var filtered []data.VolumeSurgeRecord
	quadrantCounts := map[string]int{
		"ACCUMULATION_BREAKOUT":  0,
		"DISTRIBUTION_BREAKDOWN": 0,
		"CHURN_ABSORPTION":       0,
		"EXHAUSTION_TRAP":        0,
		"NORMAL":                 0,
	}

	isLiveSession := (dateParam == "" || dateParam == todayStr) && data.IsMarketOpen(now)
	for _, rec := range records {
		quadrantCounts[rec.Quadrant]++
		if quadrantFilter != "" && rec.Quadrant != quadrantFilter {
			continue
		}
		effectiveMult := rec.Multiplier
		if isLiveSession && rec.ProjectedMultiplier > effectiveMult {
			effectiveMult = rec.ProjectedMultiplier
		}
		if minMultiplier > 0 && effectiveMult < minMultiplier {
			continue
		}
		filtered = append(filtered, rec)
	}

	if dateParam == "" {
		dateParam = todayStr
	}
	lastZerodhaTS := tb.GetLastZerodhaTimestamps(r.Context())
	if !syncTime.IsZero() {
		lastZerodhaTS["active_feed_sync"] = data.NormalizeToIST(syncTime).Format("2006-01-02 15:04:05 IST")
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"lookback_days":     lookback,
		"min_multiplier":    minMultiplier,
		"quadrant_filter":   quadrantFilter,
		"quadrant_counts":   quadrantCounts,
		"records":           filtered,
		"count":             len(filtered),
		"date":              dateParam,
		"data_source":       dataSource,
		"last_zerodha_data": lastZerodhaTS,
		"timestamp":         now.Format(time.RFC3339),
	})
}

// handleIFPFOMatrix returns strike cluster analysis (+- ATM), Institutional Score, and Option Selling Trade
func (tb *TradingBot) handleIFPFOMatrix(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	symbol := strings.TrimSpace(strings.ToUpper(r.URL.Query().Get("symbol")))
	if symbol == "" {
		symbol = "NIFTY 50"
	}

	targetDate := strings.TrimSpace(r.URL.Query().Get("date"))

	if tb.foAnalyzer == nil {
		http.Error(w, `{"error":"fo analyzer not initialized"}`, http.StatusBadRequest)
		return
	}

	now := time.Now().In(data.ISTLocation)
	todayStr := now.Format("2006-01-02")

	// If no specific historical date is requested or requested date is today, check fresh live cache / Zerodha NFO/BFO
	if targetDate == "" || targetDate == todayStr {
		if tb.kiteClient != nil && tb.securityMaster != nil {
			if liveSummary, err := tb.RefreshFOSnapshotForSymbol(r.Context(), symbol, false); err == nil && len(liveSummary.Strikes) > 0 {
				json.NewEncoder(w).Encode(liveSummary)
				return
			}
		}
		if summary, found := tb.foAnalyzer.GetSummary(symbol); found && len(summary.Strikes) > 0 {
			if summary.SnapshotDate == "" && !summary.UpdatedAt.IsZero() {
				summary.SnapshotDate = data.NormalizeToIST(summary.UpdatedAt).Format("2006-01-02")
			}
			json.NewEncoder(w).Encode(summary)
			return
		}
	}

	// Query snapshots from database
	if tb.db != nil {
		var snapshots []data.FOStrikeOISnapshot
		var err error
		if targetDate != "" && targetDate != todayStr {
			snapshots, err = tb.db.GetFOStrikeOISnapshotsByDate(r.Context(), symbol, targetDate)
		} else {
			snapshots, err = tb.db.GetLatestFOStrikeOISnapshots(r.Context(), symbol)
		}

		if err == nil && len(snapshots) > 0 {
			var rows []data.FOStrikeRow
			var spotPrice float64
			var atmStrike float64
			for _, s := range snapshots {
				rows = append(rows, scanner.CalculateStrikeMetrics(
					s.StrikePrice, s.ATMOffset, s.CallOI, s.CallOIChange, s.PutOI, s.PutOIChange, s.CallLTP, s.PutLTP,
				))
				if s.ATMOffset == 0 {
					atmStrike = s.StrikePrice
					spotPrice = s.StrikePrice
				}
			}
			expStr := snapshots[0].ExpiryDate.Format("2006-01-02")
			snapTime := snapshots[0].SnapshotTime
			summary := tb.foAnalyzer.BuildFOSummary(symbol, spotPrice, atmStrike, expStr, scanner.BuildupNeutral, rows, snapTime)
			summary.SnapshotDate = data.NormalizeToIST(snapTime).Format("2006-01-02")
			summary.LastZerodhaSync = data.NormalizeToIST(snapTime).Format("2006-01-02 15:04:05 IST")
			json.NewEncoder(w).Encode(summary)
			return
		}
	}

	// Empty fallback structure
	reasonMsg := "No active F&O strike chain data available yet for " + symbol
	if targetDate != "" {
		reasonMsg = fmt.Sprintf("No F&O strike chain data recorded for %s on %s", symbol, targetDate)
	}

	json.NewEncoder(w).Encode(data.FOSummaryScore{
		Symbol:             symbol,
		SpotPrice:          0.0,
		ATMStrike:          0.0,
		InstitutionalScore: 0.0,
		DeltaPCR:           1.0,
		TotalPCR:           1.0,
		OptionSellAction:   scanner.ActionNoTrade,
		Reason:             reasonMsg,
		Strikes:            []data.FOStrikeRow{},
		UpdatedAt:          now,
	})
}

// handleIFPFODates returns distinct trading dates for which F&O strike snapshots exist
func (tb *TradingBot) handleIFPFODates(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	symbol := strings.TrimSpace(strings.ToUpper(r.URL.Query().Get("symbol")))
	if tb.db == nil {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"dates":  []string{},
			"symbol": symbol,
		})
		return
	}

	dates, err := tb.db.GetAvailableFODates(r.Context(), symbol)
	if err != nil {
		dates = []string{}
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"dates":  dates,
		"symbol": symbol,
	})
}

// handleIFPFOAll returns all cached F&O strike summaries sorted by institutional score
func (tb *TradingBot) handleIFPFOAll(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if tb.foAnalyzer == nil {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"summaries": []data.FOSummaryScore{},
			"count":     0,
		})
		return
	}

	if tb.kiteClient != nil && tb.securityMaster != nil {
		tb.RefreshAllIFPFOIndices(r.Context(), false)
	}
	summaries := tb.foAnalyzer.GetAllSummaries()
	if len(summaries) == 0 && tb.db != nil {
		now := time.Now().In(data.ISTLocation)
		symbols, err := tb.db.GetAllLatestFOSnapshotSymbols(r.Context())
		if err == nil && len(symbols) > 0 {
			for _, sym := range symbols {
				snapshots, err := tb.db.GetLatestFOStrikeOISnapshots(r.Context(), sym)
				if err == nil && len(snapshots) > 0 {
					var rows []data.FOStrikeRow
					var spotPrice float64
					var atmStrike float64
					for _, s := range snapshots {
						rows = append(rows, scanner.CalculateStrikeMetrics(
							s.StrikePrice, s.ATMOffset, s.CallOI, s.CallOIChange, s.PutOI, s.PutOIChange, s.CallLTP, s.PutLTP,
						))
						if s.ATMOffset == 0 {
							atmStrike = s.StrikePrice
							spotPrice = s.StrikePrice
						}
					}
					expStr := snapshots[0].ExpiryDate.Format("2006-01-02")
					snapTime := snapshots[0].SnapshotTime
					sOut := tb.foAnalyzer.BuildFOSummary(sym, spotPrice, atmStrike, expStr, scanner.BuildupNeutral, rows, snapTime)
					sOut.SnapshotDate = data.NormalizeToIST(snapTime).Format("2006-01-02")
					sOut.LastZerodhaSync = data.NormalizeToIST(snapTime).Format("2006-01-02 15:04:05 IST")
					_ = sOut
					_ = now
				}
			}
			summaries = tb.foAnalyzer.GetAllSummaries()
		}
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"summaries":         summaries,
		"count":             len(summaries),
		"last_zerodha_data": tb.GetLastZerodhaTimestamps(r.Context()),
		"timestamp":         time.Now().In(data.ISTLocation).Format(time.RFC3339),
	})
}

// handleIFPFuturesBuildup returns all F&O futures contracts classified by buildup quadrants
func (tb *TradingBot) handleIFPFuturesBuildup(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	dateParam := strings.TrimSpace(r.URL.Query().Get("date"))

	if tb.foAnalyzer == nil && tb.db == nil {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"records": []data.FuturesBuildupRecord{},
			"count":   0,
		})
		return
	}

	var records []data.FuturesBuildupRecord
	dateParamNorm := strings.TrimSpace(dateParam)
	todayISTStr := data.NowIST().Format("2006-01-02")
	dataSource := "DATABASE_HISTORICAL"

	// For live/today view, fetch real-time NFO nearest-month futures quotes from Zerodha (60s TTL cache)
	if (dateParamNorm == "" || dateParamNorm == todayISTStr) && tb.kiteClient != nil && tb.securityMaster != nil {
		if liveRecs, _, err := tb.FetchLiveFuturesBuildups(r.Context(), r.URL.Query().Get("refresh") == "true"); err == nil && len(liveRecs) > 0 {
			records = liveRecs
			dataSource = "LIVE_ZERODHA_NFO"
		} else if err != nil && tb.logger != nil {
			tb.logger.Warn("Live FetchLiveFuturesBuildups failed, falling back to cache/DB", map[string]interface{}{"error": err.Error()})
		}
	}

	// Fallback to in-memory cache when offline / unit tests
	if len(records) == 0 && (dateParamNorm == "" || dateParamNorm == todayISTStr) && tb.foAnalyzer != nil {
		records = tb.foAnalyzer.GetFuturesBuildups()
		if len(records) > 0 {
			dataSource = "IN_MEMORY_CACHE"
		}
	}

	// If cache empty or specific historical date requested, fetch from DB (strictly scoped to candles_1d on that date)
	if len(records) == 0 && tb.db != nil {
		dbRecords, err := tb.db.GetFuturesBuildupRecords(r.Context(), dateParamNorm)
		if err == nil && len(dbRecords) > 0 {
			records = dbRecords
			if dateParam == "" && tb.foAnalyzer != nil {
				tb.foAnalyzer.SetFuturesBuildups(records)
			}
		} else if err != nil {
			tb.logger.Warn("Failed to query futures buildup records", map[string]interface{}{"date": dateParam, "error": err.Error()})
		}
	}

	effDate := strings.TrimSpace(dateParam)
	if effDate == "" {
		effDate = todayISTStr
		for _, rec := range records {
			if rec.ScanDate != "" {
				effDate = rec.ScanDate
				break
			}
		}
	}
	if tb.db != nil && len(records) > 0 {
		if cumMap, cErr := tb.db.GetFutures3DayCumulativeOI(r.Context(), effDate); cErr == nil && len(cumMap) > 0 {
			for i := range records {
				if sum, ok := cumMap[records[i].Symbol]; ok {
					records[i].CumOIChange3D = sum.CumOIChange3D
					records[i].CumOIChange3DPct = sum.CumOIChange3DPct
				}
			}
		}
	}

	counts := map[string]int{
		"LONG_BUILDUP":   0,
		"SHORT_BUILDUP":  0,
		"SHORT_COVERING": 0,
		"LONG_UNWINDING": 0,
		"NEUTRAL":        0,
	}
	scanDate := dateParam
	for _, rec := range records {
		counts[rec.BuildupType]++
		if scanDate == "" && rec.ScanDate != "" {
			scanDate = rec.ScanDate
		}
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"records":           records,
		"counts":            counts,
		"count":             len(records),
		"scan_date":         scanDate,
		"data_source":       dataSource,
		"last_zerodha_data": tb.GetLastZerodhaTimestamps(r.Context()),
		"timestamp":         time.Now().In(data.ISTLocation).Format(time.RFC3339),
	})
}

// handleIFPFuturesBuildupHistory serves GET /api/ifp/futures-buildup/history?symbol=CIPLA&date=YYYY-MM-DD&days=7
func (tb *TradingBot) handleIFPFuturesBuildupHistory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	sym := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("symbol")))
	dateParam := strings.TrimSpace(r.URL.Query().Get("date"))
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	if days <= 0 || days > 30 {
		days = 7
	}
	if sym == "" || tb.db == nil {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"symbol":  sym,
			"history": []data.FuturesOIDayPoint{},
		})
		return
	}

	hist, err := tb.db.GetFuturesOIDailyHistory(r.Context(), sym, dateParam, days)
	if err != nil {
		tb.logger.Warn("Failed to load futures OI daily history", map[string]interface{}{"symbol": sym, "error": err.Error()})
		hist = []data.FuturesOIDayPoint{}
	}

	sumWindow := func(n int) (int64, float64) {
		if len(hist) == 0 {
			return 0, 0
		}
		k := n
		if k > len(hist) {
			k = len(hist)
		}
		var delta int64
		var pct float64
		for i := 0; i < k; i++ {
			delta += hist[i].DailyOIChange
			pct += hist[i].OIChangePct
		}
		baseOI := hist[k-1].TotalOI - hist[k-1].DailyOIChange
		if baseOI > 0 {
			pct = math.Round((float64(delta)/float64(baseOI))*10000.0) / 100.0
		} else {
			pct = math.Round(pct*100.0) / 100.0
		}
		return delta, pct
	}

	c3, p3 := sumWindow(3)
	c5, p5 := sumWindow(5)
	c7, p7 := sumWindow(7)

	json.NewEncoder(w).Encode(map[string]interface{}{
		"symbol":     sym,
		"days":       days,
		"history":    hist,
		"cum_3d":     c3,
		"cum_3d_pct": p3,
		"cum_5d":     c5,
		"cum_5d_pct": p5,
		"cum_7d":     c7,
		"cum_7d_pct": p7,
	})
}

// handleIFPSettings retrieves or updates the IFP_STRATEGY configurations
func (tb *TradingBot) handleIFPSettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if r.Method == http.MethodPost {
		var payload map[string]string
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, fmt.Sprintf(`{"error":"invalid json payload: %v"}`, err), http.StatusBadRequest)
			return
		}

		if tb.db != nil {
			for k, v := range payload {
				if err := tb.db.SaveSystemConfigItem(r.Context(), "IFP_STRATEGY", k, v); err != nil {
					tb.logger.Error("Failed to update IFP_STRATEGY config", map[string]interface{}{"key": k, "error": err.Error()})
				}
			}
		}

		tb.sysConfigsMutex.Lock()
		if tb.sysConfigs == nil {
			tb.sysConfigs = make(map[string]map[string]string)
		}
		if tb.sysConfigs["IFP_STRATEGY"] == nil {
			tb.sysConfigs["IFP_STRATEGY"] = make(map[string]string)
		}
		for k, v := range payload {
			tb.sysConfigs["IFP_STRATEGY"][k] = v
		}
		tb.sysConfigsMutex.Unlock()

		json.NewEncoder(w).Encode(map[string]interface{}{
			"success":   true,
			"message":   "IFP settings updated successfully",
			"timestamp": time.Now().In(data.ISTLocation).Format(time.RFC3339),
		})
		return
	}

	// GET request: fetch from DB or memory
	configs := make(map[string]string)
	if tb.db != nil {
		if dbConfigs, err := tb.db.GetSystemConfigsByCategory(r.Context(), "IFP_STRATEGY"); err == nil {
			configs = dbConfigs
		}
	}
	if len(configs) == 0 {
		tb.sysConfigsMutex.RLock()
		if memConfigs, ok := tb.sysConfigs["IFP_STRATEGY"]; ok {
			for k, v := range memConfigs {
				configs[k] = v
			}
		}
		tb.sysConfigsMutex.RUnlock()
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"settings":  configs,
		"timestamp": time.Now().In(data.ISTLocation).Format(time.RFC3339),
	})
}

// handleSystemDataFreshness exposes the exact latest Zerodha data timestamps across all live & historical feeds.
func (tb *TradingBot) handleSystemDataFreshness(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	now := data.NowIST()
	json.NewEncoder(w).Encode(map[string]interface{}{
		"timestamps":             tb.GetLastZerodhaTimestamps(r.Context()),
		"server_time_ist":        now.Format("2006-01-02 15:04:05 IST"),
		"calendar_date_ist":      now.Format("2006-01-02"),
		"effective_trading_date": data.GetEffectiveTradingDate(now),
		"is_market_open":         data.IsMarketOpen(now),
	})
}

// handleProQuantVerdicts returns the live Pro Quant configuration and decision-graph verdict history.
func (tb *TradingBot) handleProQuantVerdicts(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if tb.proQuantEngine == nil {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"enabled":  false,
			"verdicts": []interface{}{},
		})
		return
	}
	json.NewEncoder(w).Encode(map[string]interface{}{
		"enabled":  true,
		"config":   tb.proQuantEngine.GetConfig(),
		"verdicts": tb.proQuantEngine.GetVerdictHistory(),
	})
}

// handleProQuantPositional returns cached positional scan candidates (or evaluates as-of ?date=YYYY-MM-DD) and CNC trades.
func (tb *TradingBot) handleProQuantPositional(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	dateParam := strings.TrimSpace(r.URL.Query().Get("date"))
	var candidates []strategy.PositionalCandidate
	var lastScan time.Time
	var trades []data.ProQuantPositionalTradeRecord

	if dateParam != "" {
		todayStr := data.NowIST().Format("2006-01-02")
		if dateParam != todayStr {
			if parsedDate, err := time.ParseInLocation("2006-01-02", dateParam, data.ISTLocation); err == nil {
				if cands, trs, scanErr := tb.RunProQuantPositionalScanAsOf(r.Context(), parsedDate, false); scanErr == nil {
					candidates = cands
					trades = trs
					lastScan = parsedDate
				}
			}
		}
	}

	if len(candidates) == 0 && tb.positionalCache != nil {
		candidates, lastScan = tb.positionalCache.GetScanResult()
	}
	if len(trades) == 0 && tb.db != nil {
		trades, _ = tb.db.GetProQuantPositionalTrades(r.Context(), 100)
	}
	paperMode := true
	if tb.proQuantEngine != nil {
		paperMode = tb.proQuantEngine.GetConfig().PositionalPaperMode
	}
	json.NewEncoder(w).Encode(map[string]interface{}{
		"paper_mode": paperMode,
		"date":       dateParam,
		"last_scan":  lastScan,
		"candidates": candidates,
		"trades":     trades,
	})
}

// handleProQuantPositionalScan triggers a live scan across top NSE leaders and updates/opens Paper or Live CNC trades.
func (tb *TradingBot) handleProQuantPositionalScan(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, `{"error":"Method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}
	candidates, trades, err := tb.RunProQuantPositionalScan(r.Context())
	if err != nil {
		http.Error(w, fmt.Sprintf(`{"error":"%s"}`, err.Error()), http.StatusInternalServerError)
		return
	}
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":    true,
		"candidates": candidates,
		"trades":     trades,
	})
}
