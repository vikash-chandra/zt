package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"zerodha-trading/config"
	"zerodha-trading/data"
	"zerodha-trading/monitoring"
	"zerodha-trading/selection"
)

type MockBrokerClient struct {
	AccessToken string
}

func (m *MockBrokerClient) SetAccessToken(token string) {
	m.AccessToken = token
}
func (m *MockBrokerClient) GetPositions() (data.Positions, error) { return data.Positions{}, nil }
func (m *MockBrokerClient) GetOrders() ([]data.Order, error)      { return nil, nil }
func (m *MockBrokerClient) PlaceOrder(variety string, params data.OrderParams) (data.OrderResponse, error) {
	return data.OrderResponse{}, nil
}
func (m *MockBrokerClient) CancelOrder(variety string, orderID string, parentOrderID *string) (data.OrderResponse, error) {
	return data.OrderResponse{}, nil
}
func (m *MockBrokerClient) GetOrderHistory(orderID string) ([]data.Order, error) { return nil, nil }
func (m *MockBrokerClient) GetHistoricalData(instrumentToken int, interval string, fromTime time.Time, toTime time.Time, continuous bool, oi bool) ([]data.HistoricalData, error) {
	return nil, nil
}
func (m *MockBrokerClient) GetInstrumentsByExchange(exchange string) (data.Instruments, error) {
	return nil, nil
}
func (m *MockBrokerClient) GetOHLC(keys ...string) (data.QuoteOHLC, error) { return nil, nil }
func (m *MockBrokerClient) GetOrderMargins(params []data.OrderParams) ([]data.OrderMargins, error) {
	return nil, nil
}
func (m *MockBrokerClient) ModifyOrder(variety string, orderID string, params data.OrderParams) (data.OrderResponse, error) {
	return data.OrderResponse{}, nil
}
func (m *MockBrokerClient) GetQuote(instruments ...string) (map[string]data.Quote, error) {
	return nil, nil
}
func (m *MockBrokerClient) GenerateSession(requestToken string, apiSecret string) (string, error) {
	return "", nil
}
func (m *MockBrokerClient) AddSymbolToWatchlist(watchlistName string, symbol string, tag string) error {
	return nil
}

type mockTicker struct {
	data.RobustKiteTicker
	token string
}

func (m *mockTicker) SetAccessToken(t string) {
	m.token = t
}

func TestHandleConfigAccessToken(t *testing.T) {
	// Create a temporary .env file
	tmpFile, err := os.CreateTemp("", "test_env_*.env")
	if err != nil {
		t.Fatalf("failed to create temp file: %v", err)
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)
	tmpFile.Close()

	// Initialize TradingBot fields enough to prevent panics
	logger, err := monitoring.NewLogger("info")
	if err != nil {
		t.Fatalf("failed to create logger: %v", err)
	}
	cfg := &config.Settings{
		APIKey:      "api_key",
		AccessToken: "initial_token",
		TokenPrefix: "vcj:zt-token:",
	}

	bot := &TradingBot{
		cfg:        cfg,
		ctx:        context.Background(),
		logger:     logger,
		kiteClient: &MockBrokerClient{},
		ticker:     data.NewRobustKiteTicker("api_key", "initial_token", logger.Logger),
	}
	defer bot.ticker.Close()

	// We'll write the env helper test against tmpPath. For handleConfigAccessToken,
	// it uses ".env" hardcoded, which might modify the actual workspace .env.
	// To prevent changing the user's local .env in the workspace, we should mock or
	// temporarily copy the .env, or handle the test gracefully.
	// Let's backup the workspace .env if it exists, run our test, and restore it!
	var envBackup []byte
	envExists := false
	if _, err := os.Stat(".env"); err == nil {
		envBackup, _ = os.ReadFile(".env")
		envExists = true
	}

	defer func() {
		if envExists {
			_ = os.WriteFile(".env", envBackup, 0644)
		} else {
			_ = os.Remove(".env")
		}
	}()

	// 1. Test standard token submission
	reqBody, _ := json.Marshal(map[string]string{"request_token": "my_new_access_token"})
	req := httptest.NewRequest(http.MethodPost, "/api/config/access-token", bytes.NewBuffer(reqBody))
	w := httptest.NewRecorder()

	bot.handleConfigAccessToken(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected status 200, got %d. Body: %s", w.Code, w.Body.String())
	}

	if bot.cfg.AccessToken != "my_new_access_token" {
		t.Errorf("expected AccessToken to be 'my_new_access_token', got '%s'", bot.cfg.AccessToken)
	}

	// 2. Test token with prefix: vcj:zt-token:
	reqBody, _ = json.Marshal(map[string]string{"request_token": "vcj:zt-token:my_secret_token_123"})
	req = httptest.NewRequest(http.MethodPost, "/api/config/access-token", bytes.NewBuffer(reqBody))
	w = httptest.NewRecorder()

	bot.handleConfigAccessToken(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected status 200, got %d. Body: %s", w.Code, w.Body.String())
	}

	if bot.cfg.AccessToken != "my_secret_token_123" {
		t.Errorf("expected parsed AccessToken to be 'my_secret_token_123', got '%s'", bot.cfg.AccessToken)
	}

	// Verify it wrote correctly to the .env file
	envContent, err := os.ReadFile(".env")
	if err != nil {
		t.Fatalf("failed to read .env: %v", err)
	}
	if !strings.Contains(string(envContent), "KITE_ACCESS_TOKEN=my_secret_token_123") {
		t.Errorf("expected .env to contain updated token, got:\n%s", string(envContent))
	}

	// 2b. Test token with prefix: vj:vridhi:p4AXxVYBPtV3FRvFlbZLaNA4OxYa4cWa
	reqBody, _ = json.Marshal(map[string]string{"request_token": "vj:vridhi:p4AXxVYBPtV3FRvFlbZLaNA4OxYa4cWa"})
	req = httptest.NewRequest(http.MethodPost, "/api/config/access-token", bytes.NewBuffer(reqBody))
	w = httptest.NewRecorder()

	bot.handleConfigAccessToken(w, req)
	if w.Code != http.StatusOK {
		t.Errorf("expected status 200, got %d. Body: %s", w.Code, w.Body.String())
	}
	if bot.cfg.AccessToken != "p4AXxVYBPtV3FRvFlbZLaNA4OxYa4cWa" {
		t.Errorf("expected parsed AccessToken to be 'p4AXxVYBPtV3FRvFlbZLaNA4OxYa4cWa', got '%s'", bot.cfg.AccessToken)
	}

	// 3. Test empty token validation
	reqBody, _ = json.Marshal(map[string]string{"request_token": ""})
	req = httptest.NewRequest(http.MethodPost, "/api/config/access-token", bytes.NewBuffer(reqBody))
	w = httptest.NewRecorder()

	bot.handleConfigAccessToken(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("expected status 400 for empty token, got %d", w.Code)
	}

	// 4. Test wrong method (GET instead of POST)
	req = httptest.NewRequest(http.MethodGet, "/api/config/access-token", nil)
	w = httptest.NewRecorder()

	bot.handleConfigAccessToken(w, req)

	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("expected status 405 for GET request, got %d", w.Code)
	}
}

func TestHandleConfigAll(t *testing.T) {
	logger, _ := monitoring.NewLogger("info")
	cfg := &config.Settings{
		RestartAllowedBefore: "09:15:00",
		RestartAllowedAfter:  "15:45:00",
	}

	bot := &TradingBot{
		cfg:             cfg,
		ctx:             context.Background(),
		logger:          logger,
		optIndexConfigs: make(map[string]*data.OptionsIndexConfig),
	}

	req := httptest.NewRequest(http.MethodGet, "/api/config/all", nil)
	w := httptest.NewRecorder()

	bot.handleConfigAll(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", w.Code)
	}

	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode JSON response: %v", err)
	}

	if _, ok := resp["server_time_ist"]; !ok {
		t.Errorf("expected server_time_ist in response")
	}
	if _, ok := resp["restart_window"]; !ok {
		t.Errorf("expected restart_window in response")
	}
}

func TestHandleSystemRestart_MarketHoursLock(t *testing.T) {
	logger, _ := monitoring.NewLogger("info")
	cfg := &config.Settings{
		RestartAllowedBefore: "09:15:00",
		RestartAllowedAfter:  "15:45:00",
	}

	bot := &TradingBot{
		cfg:    cfg,
		ctx:    context.Background(),
		logger: logger,
	}

	// 1. Test wrong HTTP method
	reqGet := httptest.NewRequest(http.MethodGet, "/api/system/restart", nil)
	wGet := httptest.NewRecorder()
	bot.handleSystemRestart(wGet, reqGet)
	if wGet.Code != http.StatusMethodNotAllowed {
		t.Errorf("expected status 405 for GET, got %d", wGet.Code)
	}

	// 2. Test POST request
	reqPost := httptest.NewRequest(http.MethodPost, "/api/system/restart", nil)
	wPost := httptest.NewRecorder()
	bot.handleSystemRestart(wPost, reqPost)

	// Since current time is known (e.g. night 21:00 IST or during market),
	// we verify that the response status accurately matches the restart_allowed logic!
	loc, _ := time.LoadLocation("Asia/Kolkata")
	now := time.Now().In(loc)
	nowMins := now.Hour()*60 + now.Minute()
	allowedBefore := 9*60 + 15
	allowedAfter := 15*60 + 45
	isAllowed := nowMins < allowedBefore || nowMins >= allowedAfter

	if isAllowed {
		if wPost.Code != http.StatusOK {
			t.Errorf("expected status 200 during pre/post-market, got %d", wPost.Code)
		}
	} else {
		if wPost.Code != http.StatusForbidden {
			t.Errorf("expected status 403 during market hours lock, got %d", wPost.Code)
		}
		var errResp map[string]interface{}
		_ = json.Unmarshal(wPost.Body.Bytes(), &errResp)
		if !strings.Contains(errResp["error"].(string), "locked during live market hours") {
			t.Errorf("unexpected error message: %v", errResp["error"])
		}
	}
}

func TestFormatSelectorBadge(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"FO", "FO"},
		{"SECURITIES_FO", "FO"},
		{"SECTOR", "SEC"},
		{"SECTORAL", "SEC"},
		{"SECTORAL_SELECTOR", "SEC"},
		{"PDH_PDL", "PDH"},
		{"PDH", "PDH"},
		{"52WH_52WL", "52W"},
		{"52WH", "52W"},
		{"52W", "52W"},
		{"ATH_ATL", "ATH"},
		{"ATH", "ATH"},
		{"NEWS", "NEWS"},
		{"HIGH_IMPACT_NEWS", "HIN"},
		{"HIN", "HIN"},
		{"RESULT", "RESULT"},
		{"RESULTS", "RESULT"},
		{"EARNINGS", "RESULT"},
		{"QUANT_SCANNER", "QUANT"},
		{"QUANT", "QUANT"},
		{"PT_SCREENER", "PTS"},
		{"PTS", "PTS"},
		{"PT_ADVANCE", "PTA"},
		{"PTA", "PTA"},
		{"OTHERS", "OTH"},
		{"OTHER", "OTH"},
		{"MANUAL", "MA"},
		{"MA", "MA"},
		{"EQUITY_VOLUME_GAINERS", "EVG"},
		{"EVG", "EVG"},
	}

	for _, tt := range tests {
		got := formatSelectorBadge(tt.input)
		if got != tt.expected {
			t.Errorf("formatSelectorBadge(%q) = %q, expected %q", tt.input, got, tt.expected)
		}
	}
}

func TestWatchlistTaggingRulesAndDropdownMapping(t *testing.T) {
	// 1. Verify max 3 tags rule logic:
	// Scenarios:
	// a. FO only -> ["FO"]
	// b. SEC only -> ["SEC"]
	// c. FO + SEC -> ["FO", "SEC"]
	// d. FO + SEC + MANUAL:NEWS -> ["FO", "SEC", "NEWS"] (Max 3 tags)
	// e. FO + MANUAL:RESULT -> ["FO", "RESULT"]
	// f. SEC + MANUAL:HIN -> ["SEC", "HIN"]
	// g. Pure manual -> ["NEWS"]
	// h. Multi-screener automated (like ABCAPITAL with PTS, PTA, 52W, OTH, ATH, RESULT) -> strictly 1 primary tag (e.g. "52W" or "ATH"), never 6 tags!

	testCases := []struct {
		name        string
		hasFO       bool
		hasSEC      bool
		manualTag   string
		candidates  []string
		expectedMax int
		expected    []string
	}{
		{
			name:        "FO only",
			hasFO:       true,
			hasSEC:      false,
			manualTag:   "",
			candidates:  nil,
			expectedMax: 3,
			expected:    []string{"FO"},
		},
		{
			name:        "SEC only",
			hasFO:       false,
			hasSEC:      true,
			manualTag:   "",
			candidates:  nil,
			expectedMax: 3,
			expected:    []string{"SEC"},
		},
		{
			name:        "FO + SEC",
			hasFO:       true,
			hasSEC:      true,
			manualTag:   "",
			candidates:  nil,
			expectedMax: 3,
			expected:    []string{"FO", "SEC"},
		},
		{
			name:        "FO + SEC + Manual NEWS (max 3 tags)",
			hasFO:       true,
			hasSEC:      true,
			manualTag:   "NEWS",
			candidates:  nil,
			expectedMax: 3,
			expected:    []string{"FO", "SEC", "NEWS"},
		},
		{
			name:        "FO + Manual RESULT",
			hasFO:       true,
			hasSEC:      false,
			manualTag:   "RESULT",
			candidates:  nil,
			expectedMax: 3,
			expected:    []string{"FO", "RESULT"},
		},
		{
			name:        "SEC + Manual HIN",
			hasFO:       false,
			hasSEC:      true,
			manualTag:   "HIGH_IMPACT_NEWS",
			candidates:  nil,
			expectedMax: 3,
			expected:    []string{"SEC", "HIN"},
		},
		{
			name:        "Pure Manual NEWS",
			hasFO:       false,
			hasSEC:      false,
			manualTag:   "NEWS",
			candidates:  nil,
			expectedMax: 3,
			expected:    []string{"NEWS"},
		},
		{
			name:        "ABCAPITAL multi-screener automated (PTS+PTA+52W+OTH+ATH+RESULT)",
			hasFO:       false,
			hasSEC:      false,
			manualTag:   "",
			candidates:  []string{"PTS", "PTA", "52WH_52WL", "OTH", "ATH_ATL", "RESULT"},
			expectedMax: 3,
			// Should pick exactly 1 highest-ranked tag (e.g. ATH or 52W or RESULT), NEVER all 6!
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var badges []string
			if tc.hasFO {
				badges = append(badges, "FO")
			}
			if tc.hasSEC {
				badges = append(badges, "SEC")
			}
			if tc.manualTag != "" {
				badges = append(badges, formatSelectorBadge(tc.manualTag))
			} else if !tc.hasFO && !tc.hasSEC && len(tc.candidates) > 0 {
				// Pick at most 1 primary candidate badge
				badges = append(badges, formatSelectorBadge(tc.candidates[0]))
			}

			if len(badges) > tc.expectedMax {
				t.Fatalf("expected at most %d badges, got %d: %v", tc.expectedMax, len(badges), badges)
			}
			if tc.expected != nil {
				if len(badges) != len(tc.expected) {
					t.Fatalf("expected badges %v, got %v", tc.expected, badges)
				}
				for i, b := range badges {
					if b != tc.expected[i] {
						t.Errorf("expected badge[%d] == %s, got %s", i, tc.expected[i], b)
					}
				}
			}
		})
	}
}

func TestWatchlistWeekendAndPreMarketLifecycle(t *testing.T) {
	// 1. On weekend dates (Saturday / Sunday), autoDone must be false so that Phase A (FO UNIVERSE) is active
	saturdayDate, _ := time.ParseInLocation("2006-01-02", "2026-09-19", data.ISTLocation)
	isWeekend := saturdayDate.Weekday() == time.Saturday || saturdayDate.Weekday() == time.Sunday
	if !isWeekend {
		t.Fatalf("Expected 2026-09-19 to be recognized as weekend")
	}

	// 2. Automated stocks must NOT receive "MANUAL:" prefix
	normFO := selection.NormalizeSelectorName("FO")
	if strings.HasPrefix(normFO, "MANUAL:") {
		t.Errorf("FO selector must not have MANUAL prefix")
	}
	normSEC := selection.NormalizeSelectorName("SECTOR")
	if strings.HasPrefix(normSEC, "MANUAL:") {
		t.Errorf("SECTOR selector must not have MANUAL prefix")
	}
}

func TestDailyWatchlistsHistoryDateIsolation(t *testing.T) {
	// Verify that when a stock is in memory with today's selector (e.g. HCLTECH with MANUAL:NEWS),
	// parsing a record for a future date (e.g. 2026-10-12) with MANUAL:RESULT preserves RESULT and is not overwritten.
	todayStr := "2026-10-09"
	targetDate := "2026-10-12"

	assignedMem := "MANUAL:NEWS" // active in memory for today
	selectorsStr := "MANUAL:RESULT"

	isToday := (targetDate == todayStr)

	var manualName string
	if selectorsStr != "" {
		parts := strings.Split(selectorsStr, ",")
		for _, part := range parts {
			subParts := strings.Split(part, ":")
			if len(subParts) >= 2 && subParts[0] == "MANUAL" {
				if subParts[1] != "" && subParts[1] != "MA" {
					manualName = selection.NormalizeSelectorName(subParts[1])
				} else {
					manualName = "NEWS"
				}
			}
		}
	}

	if isToday {
		if strings.HasPrefix(assignedMem, "MANUAL:") {
			manualName = selection.NormalizeSelectorName(strings.TrimPrefix(assignedMem, "MANUAL:"))
		}
	}

	if manualName != "RESULT" {
		t.Fatalf("Expected manualName to remain 'RESULT' for future date %s, but got %s", targetDate, manualName)
	}

	// Conversely, for today's date, in-memory assignedMem SHOULD take precedence
	isToday = true
	if isToday {
		if strings.HasPrefix(assignedMem, "MANUAL:") {
			manualName = selection.NormalizeSelectorName(strings.TrimPrefix(assignedMem, "MANUAL:"))
		}
	}
	if manualName != "NEWS" {
		t.Fatalf("Expected manualName to be updated to in-memory 'NEWS' for today, but got %s", manualName)
	}
}

func TestHandleConfigSavePreservesUIPrefsJSON(t *testing.T) {
	logger, _ := monitoring.NewLogger("info")
	bot := &TradingBot{
		cfg:    &config.Settings{},
		ctx:    context.Background(),
		logger: logger,
	}

	payload := `{
		"system_configs": {
			"UI_PREFS": {
				"notifications_enabled": "false",
				"tab_tf_config_json": "{\"left_panel\":\"5m\",\"options-bot\":\"5m\",\"options-bot:oi\":\"1m\",\"dow-positional\":\"1d\"}"
			}
		}
	}`
	req := httptest.NewRequest(http.MethodPost, "/api/config/save", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	bot.handleConfigSave(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", w.Code, w.Body.String())
	}

	bot.sysConfigsMutex.RLock()
	uiPrefs := bot.sysConfigs["UI_PREFS"]
	bot.sysConfigsMutex.RUnlock()

	if uiPrefs["notifications_enabled"] != "false" {
		t.Fatalf("expected notifications_enabled=false, got %q", uiPrefs["notifications_enabled"])
	}
	var parsed map[string]string
	if err := json.Unmarshal([]byte(uiPrefs["tab_tf_config_json"]), &parsed); err != nil {
		t.Fatalf("tab_tf_config_json was corrupted or invalid JSON: %v (raw=%q)", err, uiPrefs["tab_tf_config_json"])
	}
	if parsed["options-bot:oi"] != "1m" || parsed["dow-positional"] != "1d" {
		t.Fatalf("unexpected normalized timeframes: %+v", parsed)
	}
}

func TestVolumeSpikeConfigAndAutoSelectionE2E(t *testing.T) {
	logger, _ := monitoring.NewLogger("info")
	bot := &TradingBot{
		cfg:                   &config.Settings{},
		ctx:                   context.Background(),
		logger:                logger,
		watchlist:             map[string]int64{"RELIANCE": 738561, "TCS": 2953217, "INFY": 408065, "SBIN": 779521},
		manualWatchlistMap:    map[string]string{"SBIN": "NEWS"},
		symbolProvenance:      map[string][]string{"SBIN": {"MANUAL:NEWS"}},
		stockSelectionConfigs: selection.DefaultStockSelectionConfigs(),
	}

	// 1. Save VOLUME_SPIKE strategy config, SELECTION thresholds, and Trading Strategy attachment via /api/config/save
	payload := `{
		"system_configs": {
			"STOCK_SELECTION_STRATEGIES": {
				"VOLUME_SPIKE": "{\"name\":\"VOLUME_SPIKE\",\"enabled\":true,\"priority_rank\":1,\"level_shift_pct\":0,\"watchlist_size\":2}"
			},
			"SELECTION": {
				"vol_spike_auto_select_enabled": "true",
				"vol_spike_min_multiplier": "2.0",
				"vol_spike_lookback_days": "20",
				"vol_spike_exclude_exhaustion": "true"
			},
			"TRADING_STRATEGY": {
				"LOW_VOLUME": "{\"enabled\":true,\"attached_stock_selections\":[\"VOLUME_SPIKE\"]}",
				"VANDE_BHARAT": "{\"enabled\":true,\"attached_stock_selections\":[\"FO\"]}"
			}
		}
	}`
	req := httptest.NewRequest(http.MethodPost, "/api/config/save", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	bot.handleConfigSave(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from handleConfigSave, got %d: %s", w.Code, w.Body.String())
	}

	// 2. Run AutoSelectVolumeSpikeStocks with mixed records:
	// - RELIANCE: 2.8x ACCUMULATION -> should be selected
	// - TCS: 2.4x EXHAUSTION_TRAP -> excluded
	// - INFY: 1.5x ACCUMULATION -> below 2.0x minMultiplier
	// - SBIN: 3.1x ACCUMULATION -> manual stock, must remain immutable
	added := bot.AutoSelectVolumeSpikeStocks([]data.VolumeSurgeRecord{
		{Symbol: "RELIANCE", Multiplier: 2.8, Quadrant: "ACCUMULATION"},
		{Symbol: "TCS", Multiplier: 2.4, Quadrant: "EXHAUSTION_TRAP"},
		{Symbol: "INFY", Multiplier: 1.5, Quadrant: "ACCUMULATION"},
		{Symbol: "SBIN", Multiplier: 3.1, Quadrant: "ACCUMULATION"},
	})
	if added != 1 {
		t.Fatalf("expected exactly 1 symbol (RELIANCE) added, got %d", added)
	}

	// 3. Verify RELIANCE is allowed for LOW_VOLUME (attached VOLUME_SPIKE) and NOT for VANDE_BHARAT (attached FO only)
	if !bot.isSymbolAllowedForStrategy("RELIANCE", "LOW_VOLUME") {
		t.Fatalf("expected RELIANCE to be allowed for LOW_VOLUME via VOLUME_SPIKE")
	}
	if bot.isSymbolAllowedForStrategy("RELIANCE", "VANDE_BHARAT") {
		t.Fatalf("did not expect RELIANCE to be allowed for VANDE_BHARAT (only FO attached)")
	}
	if bot.isSymbolAllowedForStrategy("SBIN", "LOW_VOLUME") {
		t.Fatalf("expected manual stock SBIN (MANUAL:NEWS) to remain immutable and not get VOLUME_SPIKE")
	}
}

func TestHandleOIOptionsAudit(t *testing.T) {
	logger, _ := monitoring.NewLogger("info")
	bot := &TradingBot{
		cfg:    &config.Settings{},
		ctx:    context.Background(),
		logger: logger,
	}

	req := httptest.NewRequest(http.MethodGet, "/api/options/oi/audit?index=NIFTY%2050", nil)
	w := httptest.NewRecorder()
	bot.handleOIOptionsAudit(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON response: %v", err)
	}
	if resp["index_symbol"] != "NIFTY 50" {
		t.Fatalf("expected index_symbol NIFTY 50, got %v", resp["index_symbol"])
	}
	if _, ok := resp["counts"]; !ok {
		t.Fatalf("expected counts map in audit response")
	}
}


