package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync/atomic"
	"time"

	"zerodha-trading/data"
	"zerodha-trading/execution"
	"zerodha-trading/risk"
	"zerodha-trading/selection"
	"zerodha-trading/strategy"
)

// runDailyStrategyScheduler schedules strategy actions for the day
func (tb *TradingBot) runDailyStrategyScheduler(loc *time.Location) {
	defer tb.wg.Done()

	tb.logger.Info("Daily Strategy scheduler loop started", nil)

	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	breadthLogged := false
	marketOpenBreadthDone := false
	watchlistFiltered := false
	hardSquareOffDone := false
	broadEndDone := false
	morningScannerDone := false
	eodScannerDone := false
	intradayScanSlotsDone := map[int]bool{}
	lastIFPFOSync := time.Time{}
	lastIndexOIMinute := -1
	fiiDIISyncedToday := false
	preMarketSeederDone := false
	preMarketOIBaselineDone := false
	postMarketSeederDone := false
	marketOpenWarmUpDone := false
	lastManualSync := time.Time{}
	lastDay := time.Now().In(loc).Format("2006-01-02")

	for {
		select {
		case <-tb.ctx.Done():
			return
		case <-ticker.C:
			now := time.Now().In(loc)
			hour := now.Hour()
			minute := now.Minute()

			selectHour, selectMin, selectSec, err := data.ParseTimeHMS(tb.cfg.StockSelectTime)
			if err != nil {
				selectHour, selectMin, selectSec = 9, 0, 0
			}

			sqHour, sqMin, sqSec, err := data.ParseTimeHMS(tb.cfg.AutoSquareOffTime)
			if err != nil {
				sqHour, sqMin, sqSec = 15, 20, 0
			}

			selectBoundary := time.Date(now.Year(), now.Month(), now.Day(), selectHour, selectMin, selectSec, 0, loc)
			preMarketBreadthBoundary := time.Date(now.Year(), now.Month(), now.Day(), 9, 8, 0, 0, loc)
			marketOpenBreadthBoundary := time.Date(now.Year(), now.Month(), now.Day(), 9, 15, 5, 0, loc)
			sqBoundary := time.Date(now.Year(), now.Month(), now.Day(), sqHour, sqMin, sqSec, 0, loc)
			isTradingDay := data.IsTradingDay(now)

			// 0. Pre-Market Historical Candle Seeding Run (08:45:00 IST)
			preMarketSeedBoundary := time.Date(now.Year(), now.Month(), now.Day(), 8, 45, 0, 0, loc)
			if isTradingDay && !preMarketSeederDone && !now.Before(preMarketSeedBoundary) && now.Hour() < 15 {
				tb.triggerPreMarketSeeding("SCHEDULED_0845")
				preMarketSeederDone = true
			}

			// 1. Step 1: Pre-market breadth logging (09:08:00 IST after NSE price discovery completes)
			if isTradingDay && !breadthLogged && !now.Before(preMarketBreadthBoundary) && now.Before(marketOpenBreadthBoundary) {
				tb.logger.Info("[EQUITY] Triggering 09:08:00 pre-market breadth calculations...", nil)
				if err := tb.logMarketBreadth(loc); err != nil {
					tb.logger.Error("Failed to run pre-market breadth check", map[string]interface{}{"error": err.Error()})
				} else {
					breadthLogged = true
				}
			}

			// 1b. Market Open Breadth Live Update (09:15:05 IST)
			if isTradingDay && !marketOpenBreadthDone && !now.Before(marketOpenBreadthBoundary) && now.Hour() < 15 {
				tb.logger.Info("[EQUITY] Market open (09:15:05 IST) reached. Calculating live market breadth...", nil)
				if err := tb.logMarketBreadth(loc); err != nil {
					tb.logger.Error("Failed to run market open breadth check", map[string]interface{}{"error": err.Error()})
				} else {
					marketOpenBreadthDone = true
					breadthLogged = true
				}
			}

			// 2. Step 2: Dynamic Stock Selection Filter (exactly at stock selection time)
			if isTradingDay && !watchlistFiltered && !now.Before(selectBoundary) && now.Hour() < 15 {
				tb.logger.Info(fmt.Sprintf("[EQUITY] Triggering %02d:%02d:%02d dynamic watchlist filter...", selectHour, selectMin, selectSec), nil)
				if err := tb.selectWatchlist(loc, true); err != nil {
					tb.logger.Error("Failed to resolve dynamic watchlist selection", map[string]interface{}{"error": err.Error()})
				} else {
					watchlistFiltered = true
				}
			}

			// 2b. Scheduled Quant Stock Scanner Morning Run (09:05:00 IST)
			morningScanBoundary := time.Date(now.Year(), now.Month(), now.Day(), 9, 5, 0, 0, loc)
			if isTradingDay && !morningScannerDone && !now.Before(morningScanBoundary) && now.Hour() < 15 {
				tb.triggerScheduledQuantScan("MORNING")
				morningScannerDone = true
			}

			// 2b-oi. Pre-Market Settled OI Baseline Sync (09:10:00..09:14:55 IST) for exact real-time IndexOI & Futures match
			preMarketOIBoundary := time.Date(now.Year(), now.Month(), now.Day(), 9, 10, 0, 0, loc)
			preMarketOIEnd := time.Date(now.Year(), now.Month(), now.Day(), 9, 15, 0, 0, loc)
			if isTradingDay && !preMarketOIBaselineDone && !now.Before(preMarketOIBoundary) && now.Before(preMarketOIEnd) {
				preMarketOIBaselineDone = true
				go func() {
					tb.CollectIndexOIMinuteSnapshot(tb.ctx)
					_, _, _ = tb.FetchLiveFuturesBuildups(tb.ctx, true)
				}()
			}

			// 2c. Market Open Indicator Buffer Warm-Up Verification (09:15:00 IST)
			marketOpenBoundary := time.Date(now.Year(), now.Month(), now.Day(), 9, 15, 0, 0, loc)
			if isTradingDay && !marketOpenWarmUpDone && !now.Before(marketOpenBoundary) && now.Hour() < 15 {
				tb.logger.Info("[EQUITY] Market open (09:15:00 IST) reached. Ensuring all watchlist strategy indicator buffers are warmed up...", nil)
				tb.restoreManualWatchlist()

				tb.watchlistMutex.RLock()
				symbolsCopy := make(map[string]int64, len(tb.watchlist))
				for sym, tok := range tb.watchlist {
					symbolsCopy[sym] = tok
				}
				tb.watchlistMutex.RUnlock()

				for sym, tok := range symbolsCopy {
					go tb.catchUpHistoricalCandles(sym, tok)
				}
				marketOpenWarmUpDone = true
			}

			// 3. Step 3: Lean CandleAggregator Transition at MorningBroadAggEnd (default: 09:45:00 IST)
			broadEndH, broadEndM, broadEndS, errBroadEnd := data.ParseTimeHMS(tb.cfg.MorningBroadAggEnd)
			if errBroadEnd != nil {
				broadEndH, broadEndM, broadEndS = 9, 45, 0
			}
			broadEndBoundary := time.Date(now.Year(), now.Month(), now.Day(), broadEndH, broadEndM, broadEndS, 0, loc)
			if isTradingDay && !broadEndDone && !now.Before(broadEndBoundary) && now.Hour() < 15 {
				tb.logger.Info(fmt.Sprintf("[TICKER] Morning broad aggregation window ended at %02d:%02d:%02d IST. Evaluating WebSocket subscriptions...", broadEndH, broadEndM, broadEndS), nil)
				tb.trimToActiveWatchlistSubscriptions()
				broadEndDone = true
			}

			// 3b. Periodic Manual Trade Synchronization (Every N minutes, default 5m)
			pollMinutes := tb.cfg.ManualTradePollMinutes
			if pollMinutes <= 0 {
				pollMinutes = 5
			}
			isMarketHours := (hour > 9 || (hour == 9 && minute >= 15)) && (hour < 15 || (hour == 15 && minute <= 30))
			if isTradingDay && tb.cfg.ManualTradeSyncEnabled && isMarketHours && time.Since(lastManualSync) >= time.Duration(pollMinutes)*time.Minute {
				lastManualSync = time.Now()
				go func() {
					if count, err := tb.SyncManualTradesFromBroker(); err == nil && count > 0 {
						tb.logger.Info(fmt.Sprintf("[MANUAL_SYNC] Periodic polling registered %d new manual trade(s)", count), nil)
					}
				}()
			}

			// 4. Step 4: Hard Square-off Override (EOD)
			if isTradingDay && !hardSquareOffDone && !now.Before(sqBoundary) {
				tb.logger.Info(fmt.Sprintf("[EQUITY] Triggering %02d:%02d:%02d hard square-off override...", sqHour, sqMin, sqSec), nil)
				tb.hardSquareOff()
				hardSquareOffDone = true
			}

			// Check options specific EOD auto square-off
			optSqH, optSqM, optSqS, errOptSq := data.ParseTimeHMS(tb.cfg.Options.AutoSquareOffTime)
			if errOptSq != nil {
				optSqH, optSqM, optSqS = 15, 15, 0
			}
			optSqBoundary := time.Date(now.Year(), now.Month(), now.Day(), optSqH, optSqM, optSqS, 0, loc)
			if isTradingDay && !now.Before(optSqBoundary) {
				tb.hardSquareOffOptions()
			}

			// 4b. Post-Market Official F&O Candle Verification & Daily Sync (15:42:00 IST, after NSE close settlement)
			postMarketSeedBoundary := time.Date(now.Year(), now.Month(), now.Day(), 15, 42, 0, 0, loc)
			if isTradingDay && !postMarketSeederDone && !now.Before(postMarketSeedBoundary) {
				postMarketSeederDone = true
				go func() {
					if tb.seeder != nil {
						_, _ = tb.seeder.VerifyAndRepairFOCandles(tb.ctx, 14)
					}
					tb.triggerPreMarketSeeding("POST_MARKET_EOD")
				}()
			}

			// 5. Scheduled Quant Stock Scanner EOD Daily Market Close Run (15:46:00 IST, after F&O verification)
			eodScanBoundary := time.Date(now.Year(), now.Month(), now.Day(), 15, 46, 0, 0, loc)
			if isTradingDay && !eodScannerDone && !now.Before(eodScanBoundary) {
				tb.triggerScheduledQuantScan("EOD")
				eodScannerDone = true
			}

			// 5b. Intraday Quant Scanner refreshes (10:15, 12:15, 14:15 IST) so Dow Positional & Quant reflect live market prices
			if isTradingDay && (now.Hour() == 10 || now.Hour() == 12 || now.Hour() == 14) && now.Minute() >= 15 {
				if !intradayScanSlotsDone[now.Hour()] {
					intradayScanSlotsDone[now.Hour()] = true
					tb.triggerScheduledQuantScan(fmt.Sprintf("INTRADAY_%02d15", now.Hour()))
				}
			}

			// 5c. Live IFP F&O Strike OI, Futures Buildup & Volume Surge Collector every 5 minutes during market hours (09:15..15:30 IST)
			if isTradingDay && data.IsMarketOpen(now) && (lastIFPFOSync.IsZero() || now.Sub(lastIFPFOSync) >= 5*time.Minute) {
				lastIFPFOSync = now
				go func() {
					tb.RefreshAllIFPFOIndices(tb.ctx, true)
					_, _, _ = tb.FetchLiveFuturesBuildups(tb.ctx, true)
					tb.volSpikeMu.RLock()
					vsLookback := tb.volSpikeLookbackDays
					vsMinMult := tb.volSpikeMinMultiplier
					tb.volSpikeMu.RUnlock()
					if vsLookback <= 0 {
						vsLookback = 20
					}
					if vsMinMult <= 0 {
						vsMinMult = 2.0
					}
					if liveRecs, _, _, err := tb.FetchLiveVolumeSurges(tb.ctx, vsLookback, vsMinMult, ""); err == nil && len(liveRecs) > 0 {
						tb.AutoSelectVolumeSpikeStocks(liveRecs)
					}
				}()
			}

			// 5d. IndexOI 1-Minute Snapshot Collector (09:16..15:32 IST + 15:45 EOD settled close)
			if isTradingDay && (data.IsMarketOpen(now) || (now.Hour() == 15 && (now.Minute() == 30 || now.Minute() == 31 || (now.Minute() == 32 && now.Second() <= 15) || (now.Minute() == 45 && now.Second() <= 15)))) && (now.Hour() > 9 || (now.Hour() == 9 && now.Minute() >= 16)) && now.Minute() != lastIndexOIMinute {
				lastIndexOIMinute = now.Minute()
				go tb.CollectIndexOIMinuteSnapshot(tb.ctx)
			}

			// 5e. NSE EOD FII/DII Participant OI Sync (18:15 IST)
			fiiBoundary := time.Date(now.Year(), now.Month(), now.Day(), 18, 15, 0, 0, loc)
			if isTradingDay && !fiiDIISyncedToday && !now.Before(fiiBoundary) {
				fiiDIISyncedToday = true
				go func(d time.Time) {
					_, _ = tb.FetchNSEFIIDIIParticipants(tb.ctx, d)
				}(now)
			}

			// Reset daily state on date change (after midnight)
			currentDay := now.Format("2006-01-02")
			if currentDay != lastDay {
				tb.logger.Info(fmt.Sprintf("[SCHEDULER] Date changed from %s to %s. Resetting daily state...", lastDay, currentDay), nil)
				lastDay = currentDay
				breadthLogged = false
				marketOpenBreadthDone = false
				watchlistFiltered = false
				hardSquareOffDone = false
				broadEndDone = false
				morningScannerDone = false
				eodScannerDone = false
				intradayScanSlotsDone = map[int]bool{}
				preMarketSeederDone = false
				if tb.db != nil {
					go func() {
						_, _ = tb.db.AutoPruneFootprints(tb.ctx, 30)
						_, _ = tb.db.PruneOldAuditAndTelemetryLogs(tb.ctx, 30)
					}()
				}
				preMarketOIBaselineDone = false
				postMarketSeederDone = false
				marketOpenWarmUpDone = false
				fiiDIISyncedToday = false
				tb.setAutoSelectionDone(false)
				for _, strat := range tb.activeStrategies {
					strat.Reset()
				}
				tb.globalBias = ""

				// Reset watchlist to empty
				tb.watchlistMutex.Lock()
				tb.watchlist = make(map[string]int64)
				tb.watchlistMutex.Unlock()

				// Invalidate cache and automatically restore pre-scheduled manual stocks for the new date
				tb.InvalidateManualWatchlistCache()
				tb.restoreManualWatchlist()

				// Enforce 7-day data retention for footprint events (auto-prune old records)
				if tb.db != nil {
					if n, err := tb.db.AutoPruneFootprints(context.Background(), 7); err == nil && n > 0 {
						tb.logger.Info(fmt.Sprintf("[SCHEDULER] Auto-pruned %d footprint records older than 7 days", n), nil)
					}
				}
			}
		}
	}
}

// triggerScheduledQuantScan runs an automated Quant Stock Scan in background
func (tb *TradingBot) triggerScheduledQuantScan(phase string) {
	if tb.scanner == nil {
		return
	}
	if atomic.LoadInt32(&tb.isScannerRunning) == 1 {
		return
	}
	atomic.StoreInt32(&tb.isScannerRunning, 1)

	go func() {
		defer atomic.StoreInt32(&tb.isScannerRunning, 0)
		if phase == "EOD" && tb.seeder != nil {
			tb.logger.Info("[QUANT_SCANNER] Ensuring post-market daily candles are fully synced before running EOD scan...", nil)
			_ = tb.seeder.SeedUniverseDailyCandles(context.Background())
		}
		tb.logger.Info(fmt.Sprintf("[QUANT_SCANNER] Starting scheduled %s quant stock scan across NIFTY 500 & F&O stocks...", phase), nil)
		results, err := tb.scanner.RunScan(context.Background())
		if err != nil {
			tb.logger.Error(fmt.Sprintf("[QUANT_SCANNER] Scheduled %s scan failed", phase), map[string]interface{}{"error": err.Error()})
			return
		}
		tb.ifpMu.Lock()
		tb.lastQuantSync = data.NowIST()
		tb.ifpMu.Unlock()
		tb.logger.Info(fmt.Sprintf("[QUANT_SCANNER] Scheduled %s scan completed successfully with %d candidates", phase, len(results)), nil)
	}()
}

// logMarketBreadth performs the pre-market Advance-Decline breadth calculation
func (tb *TradingBot) logMarketBreadth(loc *time.Location) error {
	nifty50Map, err := tb.securityMaster.GetNifty50Constituents(tb.ctx)
	if err != nil {
		return fmt.Errorf("failed to fetch Nifty 50 constituents: %w", err)
	}

	var keys []string
	for symbol := range nifty50Map {
		keys = append(keys, "NSE:"+symbol)
	}

	tb.logger.Info("[LOW_VOLUME] Fetching Nifty 50 OHLC snapshot...", map[string]interface{}{"stocks": len(keys)})
	var ohlcData map[string]data.OHLCQuote
	if tb.kiteClient != nil {
		for attempt := 1; attempt <= 3; attempt++ {
			ohlcData, err = tb.kiteClient.GetOHLC(keys...)
			if err == nil && len(ohlcData) > 0 {
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
	}
	if err != nil && len(ohlcData) == 0 {
		tb.logger.Warn("Failed to fetch Nifty 50 OHLC snapshot from Zerodha, defaulting global bias to BUY_ONLY", map[string]interface{}{"error": err.Error()})
		tb.globalBias = "BUY_ONLY"
		return nil
	}

	advances := 0
	declines := 0
	neutrals := 0

	type Detail struct {
		Symbol    string  `json:"symbol"`
		Open      float64 `json:"open"`
		LTP       float64 `json:"ltp"`
		PctChange float64 `json:"pct_change"`
		Category  string  `json:"category"`
	}
	var details []Detail

	nowTime := time.Now().In(loc)
	for key, entry := range ohlcData {
		open := entry.OHLC.Open
		ltp := entry.LastPrice
		symbol := key[4:] // remove "NSE:"

		if open == 0 && ltp == 0 {
			continue
		}

		referencePrice := entry.OHLC.Close
		if referencePrice == 0 {
			referencePrice = open
		}

		currentPrice := ltp
		// In pre-market (before 09:15), if LTP has not yet updated from previous close, use discovered open price
		if nowTime.Hour() == 9 && nowTime.Minute() < 15 && currentPrice == referencePrice && open > 0 {
			currentPrice = open
		}

		if referencePrice <= 0 {
			continue
		}

		pctChange := ((currentPrice - referencePrice) / referencePrice) * 100.0
		category := "NEUTRAL"
		if pctChange > 0.001 {
			category = "ADVANCE"
			advances++
		} else if pctChange < -0.001 {
			category = "DECLINE"
			declines++
		} else {
			neutrals++
		}

		details = append(details, Detail{
			Symbol:    symbol,
			Open:      open,
			LTP:       currentPrice,
			PctChange: pctChange,
			Category:  category,
		})
	}

	tb.globalBias = "SELL_ONLY"
	if advances >= declines {
		tb.globalBias = "BUY_ONLY"
	}
	if advances == 0 && declines == 0 && tb.globalBias == "" {
		tb.globalBias = "BUY_ONLY"
	}

	detailsJSON, err := json.Marshal(details)
	if err != nil {
		return fmt.Errorf("failed to marshal details JSON: %w", err)
	}

	err = tb.db.SaveMarketBreadthLog(tb.ctx, time.Now().In(loc), advances, declines, neutrals, tb.globalBias, string(detailsJSON))
	if err != nil {
		tb.logger.Error("Failed to save market breadth logs to database", map[string]interface{}{"error": err.Error()})
	}

	tb.logger.Info("[LOW_VOLUME] Daily global bias established", map[string]interface{}{
		"advances":    advances,
		"declines":    declines,
		"neutrals":    neutrals,
		"global_bias": tb.globalBias,
	})

	return nil
}

// selectWatchlist filters and aggregates the watchlist for all active strategies using their mapped selectors
func (tb *TradingBot) selectWatchlist(loc *time.Location, force bool) error {
	// Always refresh market breadth snapshot with up-to-the-minute data before selecting watchlist
	_ = tb.logMarketBreadth(loc)
	if tb.globalBias == "NO_TRADE" {
		tb.logger.Info("Global bias is NO_TRADE. Skipping watchlist dynamic selection.", map[string]interface{}{"bias": tb.globalBias})
		return nil
	}
	if tb.globalBias == "" {
		tb.globalBias = "BUY_ONLY"
	}

	nowIST := time.Now().In(loc)
	marketClose := time.Date(nowIST.Year(), nowIST.Month(), nowIST.Day(), 15, 30, 0, 0, loc)

	todayStr := nowIST.Format("2006-01-02")
	dbItems, errDb := tb.db.GetDailyWatchlist(tb.ctx, todayStr)

	shouldReconstruct := false
	if !force && errDb == nil && len(dbItems) > 0 {
		shouldReconstruct = true
	} else if !force && !nowIST.Before(marketClose) {
		shouldReconstruct = true
	}

	if shouldReconstruct {
		tb.logger.Info("Reconstructing daily watchlist state from database records...", map[string]interface{}{
			"count": len(dbItems),
		})

		tb.watchlistMutex.Lock()
		tb.watchlist = make(map[string]int64)
		for _, strat := range tb.activeStrategies {
			tb.strategyWatchlists[strat.Name()] = make(map[string]int64)
		}

		var selectedTokens []int64
		tokenSet := make(map[int64]bool)

		tb.symbolProvenanceMutex.Lock()
		tb.symbolProvenance = make(map[string][]string)
		tb.symbolProvenanceMutex.Unlock()

		tb.watchlistSelectorMapMutex.Lock()
		tb.watchlistSelectorMap = make(map[string]string)
		tb.watchlistSelectorMapMutex.Unlock()

		for _, item := range dbItems {
			tb.watchlist[item.Symbol] = item.Token
			if !tokenSet[item.Token] {
				tokenSet[item.Token] = true
				selectedTokens = append(selectedTokens, item.Token)
			}

			// Parse selectors, format: "LOW_VOLUME:FO,VANDE_BHARAT:SECTOR,MANUAL:NEWS"
			isManualItem := strings.Contains(item.Selectors, "MANUAL") || tb.isManualStock(item.Symbol)
			if isManualItem {
				manualSel := ""
				parts := strings.Split(item.Selectors, ",")
				for _, part := range parts {
					if strings.HasPrefix(part, "MANUAL:") {
						manualSel = selection.NormalizeSelectorName(strings.TrimPrefix(part, "MANUAL:"))
						break
					}
				}
				if manualSel == "" {
					if s, ok := tb.getManualStockSelector(item.Symbol); ok && s != "" {
						manualSel = selection.NormalizeSelectorName(s)
					}
				}
				if manualSel == "" {
					manualSel = selection.SelectorNews
				}

				tb.symbolProvenanceMutex.Lock()
				tb.symbolProvenance[item.Symbol] = []string{"MANUAL", "MANUAL:" + manualSel, manualSel}
				tb.symbolProvenanceMutex.Unlock()

				tb.watchlistSelectorMapMutex.Lock()
				tb.watchlistSelectorMap[item.Symbol] = "MANUAL:" + manualSel
				tb.watchlistSelectorMapMutex.Unlock()
				continue
			}

			if item.Selectors != "" {
				parts := strings.Split(item.Selectors, ",")
				for _, part := range parts {
					subParts := strings.Split(part, ":")
					if len(subParts) >= 2 {
						stratName := subParts[0]
						selName := subParts[1]
						normSel := selection.NormalizeSelectorName(selName)
						if stratName == "PROV" {
							tb.symbolProvenanceMutex.Lock()
							alreadyHas := false
							for _, p := range tb.symbolProvenance[item.Symbol] {
								if p == normSel {
									alreadyHas = true
									break
								}
							}
							if !alreadyHas {
								tb.symbolProvenance[item.Symbol] = append(tb.symbolProvenance[item.Symbol], normSel)
							}
							tb.symbolProvenanceMutex.Unlock()
						} else {
							if wList, ok := tb.strategyWatchlists[stratName]; ok {
								wList[item.Symbol] = item.Token
							}
							tb.symbolProvenanceMutex.Lock()
							alreadyHas := false
							for _, p := range tb.symbolProvenance[item.Symbol] {
								if p == normSel {
									alreadyHas = true
									break
								}
							}
							if !alreadyHas {
								tb.symbolProvenance[item.Symbol] = append(tb.symbolProvenance[item.Symbol], normSel)
							}
							tb.symbolProvenanceMutex.Unlock()
						}
					} else if len(subParts) == 1 && subParts[0] != "" {
						normSel := selection.NormalizeSelectorName(subParts[0])
						tb.symbolProvenanceMutex.Lock()
						tb.symbolProvenance[item.Symbol] = append(tb.symbolProvenance[item.Symbol], normSel)
						tb.symbolProvenanceMutex.Unlock()
					}
				}
			}

			tb.watchlistSelectorMapMutex.Lock()
			if tb.watchlistSelectorMap[item.Symbol] == "" {
				tb.symbolProvenanceMutex.RLock()
				provs := tb.symbolProvenance[item.Symbol]
				tb.symbolProvenanceMutex.RUnlock()
				for _, p := range provs {
					if strings.HasPrefix(p, "MANUAL:") {
						tb.watchlistSelectorMap[item.Symbol] = p
						break
					} else if p != "MANUAL" && tb.watchlistSelectorMap[item.Symbol] == "" {
						tb.watchlistSelectorMap[item.Symbol] = p
					}
				}
			}
			tb.watchlistSelectorMapMutex.Unlock()
		}

		// Cross-reference all symbols in tb.watchlist against active strategies' attached stock selections
		for _, strat := range tb.activeStrategies {
			stratName := strat.Name()
			tb.strategyMultiSelMapMutex.RLock()
			attachedSels := tb.strategyMultiSelMap[stratName]
			tb.strategyMultiSelMapMutex.RUnlock()

			wList := make(map[string]int64)
			tb.strategyWatchlists[stratName] = wList

			for sym, tok := range tb.watchlist {
				if tb.isSymbolAllowedWithAttached(sym, attachedSels) {
					wList[sym] = tok
				}
			}
		}

		// Enforce directional bias
		tb.watchlistDirectionsMutex.Lock()
		tb.watchlistDirections = make(map[string]string)
		for _, ruleSet := range []string{"STANDARD", "ADJUSTED"} {
			results, err := tb.db.GetPreSelectionResults(todayStr, ruleSet)
			if err == nil {
				for _, res := range results {
					tb.watchlistDirections[res.Ticker] = res.PredictedDirection
				}
			}
		}
		tb.watchlistDirectionsMutex.Unlock()

		// Cache leverage requirements for unified watchlist symbols
		var activeSymbols []string
		for symbol := range tb.watchlist {
			activeSymbols = append(activeSymbols, symbol)
		}
		tb.watchlistMutex.Unlock()

		tb.cacheWatchlistLeverage(activeSymbols)

		// Re-bind PDH/PDL for active strategies
		for _, strat := range tb.activeStrategies {
			if vbEngine, isVB := strat.(*strategy.VandeBharatEngine); isVB {
				tb.watchlistMutex.RLock()
				wList := tb.strategyWatchlists[strat.Name()]
				tb.watchlistMutex.RUnlock()

				for symbol, token := range wList {
					high, low, closeVal, err := tb.resolvePreviousDayHighLow(token, symbol, loc)
					if err != nil {
						tb.logger.Error("Failed to query previous day high/low for DB watchlist, using default fallback", map[string]interface{}{
							"symbol": symbol,
							"error":  err.Error(),
						})
						high, low, closeVal = 0.0, 0.0, 0.0
					}
					_, shiftPct := tb.resolveSymbolSelectorAndShift(symbol)
					shiftedHigh := selection.CalculateLevelShiftedHigh(high, shiftPct, 0.05)
					shiftedLow := selection.CalculateLevelShiftedLow(low, shiftPct, 0.05)
					vbEngine.SetPreviousDayLevels(symbol, shiftedHigh, shiftedLow, closeVal)
				}
			} else if vbtEngine, isVBT := strat.(*strategy.VandeBharatTrapEngine); isVBT {
				tb.watchlistMutex.RLock()
				wList := tb.strategyWatchlists[strat.Name()]
				tb.watchlistMutex.RUnlock()

				for symbol, token := range wList {
					high, low, closeVal, err := tb.resolvePreviousDayHighLow(token, symbol, loc)
					if err != nil {
						tb.logger.Error("Failed to query previous day high/low for DB watchlist, using default fallback", map[string]interface{}{
							"symbol": symbol,
							"error":  err.Error(),
						})
						high, low, closeVal = 0.0, 0.0, 0.0
					}
					_, shiftPct := tb.resolveSymbolSelectorAndShift(symbol)
					shiftedHigh := selection.CalculateLevelShiftedHigh(high, shiftPct, 0.05)
					shiftedLow := selection.CalculateLevelShiftedLow(low, shiftPct, 0.05)
					vbtEngine.SetPreviousDayLevels(symbol, shiftedHigh, shiftedLow, closeVal)
				}
			} else if es5Engine, isES5 := strat.(*strategy.EMAS5BreakoutEngine); isES5 {
				tb.watchlistMutex.RLock()
				wList := tb.strategyWatchlists[strat.Name()]
				tb.watchlistMutex.RUnlock()

				for symbol, token := range wList {
					high, low, closeVal, err := tb.resolvePreviousDayHighLow(token, symbol, loc)
					if err != nil {
						tb.logger.Error("Failed to query previous day high/low for DB watchlist, using default fallback", map[string]interface{}{
							"symbol": symbol,
							"error":  err.Error(),
						})
						high, low, closeVal = 0.0, 0.0, 0.0
					}
					_, shiftPct := tb.resolveSymbolSelectorAndShift(symbol)
					shiftedHigh := selection.CalculateLevelShiftedHigh(high, shiftPct, 0.05)
					shiftedLow := selection.CalculateLevelShiftedLow(low, shiftPct, 0.05)
					es5Engine.SetPreviousDayLevels(symbol, shiftedHigh, shiftedLow, closeVal)
				}
			} else if lvEngine, isLV := strat.(*strategy.LowVolumeEngine); isLV {
				tb.watchlistMutex.RLock()
				wList := tb.strategyWatchlists[strat.Name()]
				tb.watchlistMutex.RUnlock()

				for symbol, token := range wList {
					high, low, _, err := tb.resolvePreviousDayHighLow(token, symbol, loc)
					if err != nil {
						tb.logger.Error("Failed to query previous day high/low for DB watchlist, using default fallback", map[string]interface{}{
							"symbol": symbol,
							"error":  err.Error(),
						})
						high, low = 0.0, 0.0
					}
					_, shiftPct := tb.resolveSymbolSelectorAndShift(symbol)
					shiftedHigh := selection.CalculateLevelShiftedHigh(high, shiftPct, 0.05)
					shiftedLow := selection.CalculateLevelShiftedLow(low, shiftPct, 0.05)
					lvEngine.SetPreviousDayHighLow(symbol, shiftedHigh, shiftedLow)
				}
			}
		}

		// Re-subscribe websockets
		if tb.ticker != nil && len(selectedTokens) > 0 {
			go func() {
				// Wait for ticker connection
				for i := 0; i < 10; i++ {
					if tb.ticker.IsConnected() {
						break
					}
					time.Sleep(1 * time.Second)
				}
				tb.ticker.Subscribe(selectedTokens)
				tb.logger.Info("Subscribed ticker to saved database watchlist tokens", map[string]interface{}{
					"count": len(selectedTokens),
				})
			}()
		}

		// Trigger catchup sequence asynchronously
		go func() {
			symbolsCopy := make(map[string]int64)
			tb.watchlistMutex.RLock()
			for sym, tok := range tb.watchlist {
				symbolsCopy[sym] = tok
			}
			tb.watchlistMutex.RUnlock()

			for sym, tok := range symbolsCopy {
				tb.catchUpHistoricalCandles(sym, tok)
			}
		}()

		return nil
	}

	var selectedTokens []int64
	tokenSet := make(map[int64]bool)

	// 1. Live Automated Market Scanners strictly scan FO (F&O Momentum) and SECTOR (Sector Allocation).
	// All other tags (PDH_PDL, 52WH_52WL, ATH_ATL, NEWS, RESULT, PT_SCREENER, PT_ADVANCE) are
	// strategy acceptance filters and manual watchlist provenance tags, NOT automated market scrapers.
	automatedScannerUniverse := map[string]bool{
		selection.SelectorFO:     true,
		selection.SelectorSector: true,
	}

	neededSelectors := make(map[string]bool)
	tb.strategyMultiSelMapMutex.RLock()
	for _, strat := range tb.activeStrategies {
		if sels, ok := tb.strategyMultiSelMap[strat.Name()]; ok && len(sels) > 0 {
			for _, s := range sels {
				norm := selection.NormalizeSelectorName(s)
				if automatedScannerUniverse[norm] {
					neededSelectors[norm] = true
				}
			}
		}
	}
	tb.strategyMultiSelMapMutex.RUnlock()

	// If no active strategy specifically restricted automated scanners, run both FO and SECTOR
	if len(neededSelectors) == 0 {
		neededSelectors[selection.SelectorFO] = true
		neededSelectors[selection.SelectorSector] = true
	}

	// Honor explicit disable flags in stockSelectionConfigs if present
	tb.stockSelectionConfigsMutex.RLock()
	if foCfg, exists := tb.stockSelectionConfigs[selection.SelectorFO]; exists && !foCfg.Enabled {
		delete(neededSelectors, selection.SelectorFO)
	}
	if secCfg, exists := tb.stockSelectionConfigs[selection.SelectorSector]; exists && !secCfg.Enabled {
		delete(neededSelectors, selection.SelectorSector)
	}
	tb.stockSelectionConfigsMutex.RUnlock()

	// 2. Execute each unique Stock Selection Strategy independently and track provenance
	selectorResults := make(map[string]map[string]int64)
	symbolToProvenance := make(map[string][]string)
	symbolTokens := make(map[string]int64)

	for selCode := range neededSelectors {
		normCode := selection.NormalizeSelectorName(selCode)
		selInstance := selection.GetSelectorInstance(normCode, tb.cfg, tb.db, force)
		if selInstance == nil {
			tb.logger.Warn("No selector implementation found for code", map[string]interface{}{"selector": normCode})
			continue
		}

		targetSize := tb.cfg.StrategyWatchlistSize
		if targetSize <= 0 {
			targetSize = 10
		}
		tb.stockSelectionConfigsMutex.RLock()
		if selCfg, exists := tb.stockSelectionConfigs[normCode]; exists && selCfg.WatchlistSize > 0 {
			targetSize = selCfg.WatchlistSize
		}
		tb.stockSelectionConfigsMutex.RUnlock()

		tb.logger.Info("Running stock selection strategy", map[string]interface{}{
			"selector": normCode,
			"size":     targetSize,
			"bias":     tb.globalBias,
		})

		wList, err := selInstance.SelectStocks(tb.ctx, tb.logger.Logger, tb.kiteClient, tb.securityMaster, tb.globalBias, targetSize, tb.cfg.WatchlistMaxPctChange)
		if err != nil {
			tb.logger.Error("Failed to select stocks for selector", map[string]interface{}{
				"selector": normCode,
				"error":    err.Error(),
			})
			continue
		}

		selectorResults[normCode] = wList
		for sym, tok := range wList {
			symbolTokens[sym] = tok
			if tb.isManualStock(sym) {
				// Rule: Manually added stock - Attached Selection Strategy is strictly immutable!
				// Never pollute manual stock provenance with automated selectors.
				continue
			}
			alreadyIn := false
			for _, existing := range symbolToProvenance[sym] {
				if existing == normCode {
					alreadyIn = true
					break
				}
			}
			if !alreadyIn {
				symbolToProvenance[sym] = append(symbolToProvenance[sym], normCode)
			}
		}
	}

	// Filter out any manual stocks from symbolToProvenance before acquiring the lock to prevent deadlock
	for sym := range symbolToProvenance {
		if tb.isManualStock(sym) {
			delete(symbolToProvenance, sym)
		}
	}

	// Store in-memory provenance: retain only active MANUAL provenances, clear stale automated provenances
	tb.symbolProvenanceMutex.Lock()
	cleanProv := make(map[string][]string)
	if tb.symbolProvenance != nil {
		for sym, provs := range tb.symbolProvenance {
			var manProvs []string
			for _, p := range provs {
				if strings.HasPrefix(p, "MANUAL") {
					manProvs = append(manProvs, p)
				}
			}
			if len(manProvs) > 0 {
				cleanProv[sym] = manProvs
			}
		}
	}
	tb.symbolProvenance = cleanProv
	for sym, provs := range symbolToProvenance {
		if len(cleanProv[sym]) > 0 {
			continue
		}
		for _, p := range provs {
			alreadyIn := false
			for _, existing := range tb.symbolProvenance[sym] {
				if existing == p {
					alreadyIn = true
					break
				}
			}
			if !alreadyIn {
				tb.symbolProvenance[sym] = append(tb.symbolProvenance[sym], p)
			}
		}
	}
	tb.symbolProvenanceMutex.Unlock()

	// 3. Populate strategy-specific watchlists based on UI-configured attached_stock_selections
	newStratWatchlists := make(map[string]map[string]int64)
	newWatchlist := make(map[string]int64)

	for _, strat := range tb.activeStrategies {
		newStratWatchlists[strat.Name()] = make(map[string]int64)

		tb.strategyMultiSelMapMutex.RLock()
		attachedSels := tb.strategyMultiSelMap[strat.Name()]
		tb.strategyMultiSelMapMutex.RUnlock()

		if len(attachedSels) == 0 {
			// If no specific selector attached, route all automated stocks to this strategy (manual stocks routed strictly in step 4)
			for sym, tok := range symbolTokens {
				if !tb.isManualStock(sym) {
					newStratWatchlists[strat.Name()][sym] = tok
				}
			}
		} else {
			for _, s := range attachedSels {
				norm := selection.NormalizeSelectorName(s)
				if outMap, ok := selectorResults[norm]; ok {
					for sym, tok := range outMap {
						if !tb.isManualStock(sym) {
							newStratWatchlists[strat.Name()][sym] = tok
						}
					}
				}
			}
		}

		// Bind PDH & PDL values for this strategy
		wList := newStratWatchlists[strat.Name()]
		if vbEngine, isVB := strat.(*strategy.VandeBharatEngine); isVB {
			for symbol, token := range wList {
				high, low, closeVal, err := tb.resolvePreviousDayHighLow(token, symbol, loc)
				if err != nil {
					high, low, closeVal = 0.0, 0.0, 0.0
				}
				_, shiftPct := tb.resolveSymbolSelectorAndShift(symbol)
				shiftedHigh := selection.CalculateLevelShiftedHigh(high, shiftPct, 0.05)
				shiftedLow := selection.CalculateLevelShiftedLow(low, shiftPct, 0.05)
				vbEngine.SetPreviousDayLevels(symbol, shiftedHigh, shiftedLow, closeVal)
			}
		} else if vbtEngine, isVBT := strat.(*strategy.VandeBharatTrapEngine); isVBT {
			for symbol, token := range wList {
				high, low, closeVal, err := tb.resolvePreviousDayHighLow(token, symbol, loc)
				if err != nil {
					high, low, closeVal = 0.0, 0.0, 0.0
				}
				_, shiftPct := tb.resolveSymbolSelectorAndShift(symbol)
				shiftedHigh := selection.CalculateLevelShiftedHigh(high, shiftPct, 0.05)
				shiftedLow := selection.CalculateLevelShiftedLow(low, shiftPct, 0.05)
				vbtEngine.SetPreviousDayLevels(symbol, shiftedHigh, shiftedLow, closeVal)
			}
		} else if es5Engine, isES5 := strat.(*strategy.EMAS5BreakoutEngine); isES5 {
			for symbol, token := range wList {
				high, low, closeVal, err := tb.resolvePreviousDayHighLow(token, symbol, loc)
				if err != nil {
					high, low, closeVal = 0.0, 0.0, 0.0
				}
				_, shiftPct := tb.resolveSymbolSelectorAndShift(symbol)
				shiftedHigh := selection.CalculateLevelShiftedHigh(high, shiftPct, 0.05)
				shiftedLow := selection.CalculateLevelShiftedLow(low, shiftPct, 0.05)
				es5Engine.SetPreviousDayLevels(symbol, shiftedHigh, shiftedLow, closeVal)
			}
		} else if lvEngine, isLV := strat.(*strategy.LowVolumeEngine); isLV {
			for symbol, token := range wList {
				high, low, _, err := tb.resolvePreviousDayHighLow(token, symbol, loc)
				if err != nil {
					high, low = 0.0, 0.0
				}
				_, shiftPct := tb.resolveSymbolSelectorAndShift(symbol)
				shiftedHigh := selection.CalculateLevelShiftedHigh(high, shiftPct, 0.05)
				shiftedLow := selection.CalculateLevelShiftedLow(low, shiftPct, 0.05)
				lvEngine.SetPreviousDayHighLow(symbol, shiftedHigh, shiftedLow)
			}
		}

		for symbol, token := range wList {
			newWatchlist[symbol] = token
			if !tokenSet[token] {
				tokenSet[token] = true
				selectedTokens = append(selectedTokens, token)
			}
		}
	}

	tb.watchlistMutex.Lock()
	tb.strategyWatchlists = newStratWatchlists
	tb.watchlist = newWatchlist
	tb.watchlistMutex.Unlock()

	// 4. Merge manual watchlist symbols configured in database for today
	manualWatchlist, mErr := tb.db.GetDailyManualWatchlist(tb.ctx, time.Now().In(loc))
	if mErr == nil && len(manualWatchlist) > 0 {
		tb.logger.Info("Merging manual daily watchlist symbols into active strategy watchlists...", map[string]interface{}{"manual_symbols": manualWatchlist})
		for _, rawItem := range manualWatchlist {
			itemParts := strings.Split(rawItem, ":")
			symbol := strings.TrimSpace(itemParts[0])
			assignedSelector := ""
			if len(itemParts) > 1 && itemParts[1] != "" {
				assignedSelector = selection.NormalizeSelectorName(itemParts[1])
			}
			if assignedSelector == "" {
				tb.watchlistSelectorMapMutex.RLock()
				if mem, ok := tb.watchlistSelectorMap[symbol]; ok && strings.HasPrefix(mem, "MANUAL:") {
					assignedSelector = selection.NormalizeSelectorName(strings.TrimPrefix(mem, "MANUAL:"))
				}
				tb.watchlistSelectorMapMutex.RUnlock()
			}
			if assignedSelector == "" {
				assignedSelector = selection.SelectorNews
			}
			if symbol == "" {
				continue
			}

			tb.watchlistSelectorMapMutex.Lock()
			tb.watchlistSelectorMap[symbol] = "MANUAL:" + assignedSelector
			tb.watchlistSelectorMapMutex.Unlock()

			token, tErr := tb.securityMaster.GetInstrumentToken(symbol)
			if tErr != nil || token <= 0 {
				token, tErr = tb.db.ResolveSymbolToken(tb.ctx, symbol)
			}
			if tErr != nil || token <= 0 {
				token, tErr = tb.securityMaster.ResolveAndAddSymbol(tb.ctx, symbol)
			}
			if tErr == nil && token > 0 {
				tb.watchlistMutex.Lock()
				tb.watchlist[symbol] = token
				tb.watchlistMutex.Unlock()

				tb.symbolProvenanceMutex.Lock()
				tb.symbolProvenance[symbol] = []string{"MANUAL", "MANUAL:" + assignedSelector, assignedSelector}
				tb.symbolProvenanceMutex.Unlock()

				if !tokenSet[token] {
					tokenSet[token] = true
					selectedTokens = append(selectedTokens, token)
				}

				for _, strat := range tb.activeStrategies {
					stratName := strat.Name()
					if tb.isSymbolAllowedForStrategy(symbol, stratName) {
						tb.watchlistMutex.Lock()
						if tb.strategyWatchlists[stratName] == nil {
							tb.strategyWatchlists[stratName] = make(map[string]int64)
						}
						tb.strategyWatchlists[stratName][symbol] = token
						tb.watchlistMutex.Unlock()

						high, low, closeVal, _ := tb.resolvePreviousDayHighLow(token, symbol, loc)
						_, shiftPct := tb.resolveSymbolSelectorAndShift(symbol)
						shiftedHigh := selection.CalculateLevelShiftedHigh(high, shiftPct, 0.05)
						shiftedLow := selection.CalculateLevelShiftedLow(low, shiftPct, 0.05)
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
				}
			}
		}
	}

	// Populate directional bias for the selected watchlist symbols from database
	tb.watchlistDirectionsMutex.Lock()
	tb.watchlistDirections = make(map[string]string)
	todayStr = time.Now().In(loc).Format("2006-01-02")
	for _, ruleSet := range []string{"STANDARD", "ADJUSTED"} {
		results, err := tb.db.GetPreSelectionResults(todayStr, ruleSet)
		if err == nil {
			for _, res := range results {
				tb.watchlistDirections[res.Ticker] = res.PredictedDirection
			}
		}
	}
	// For manual stocks, remove any pre-selection directional bias constraint
	if len(manualWatchlist) > 0 {
		for _, rawItem := range manualWatchlist {
			sym := strings.TrimSpace(strings.Split(rawItem, ":")[0])
			if sym != "" {
				delete(tb.watchlistDirections, sym)
			}
		}
	}
	tb.watchlistDirectionsMutex.Unlock()

	// Cache leverage requirements for unified watchlist symbols
	var activeSymbols []string
	tb.watchlistMutex.RLock()
	for symbol := range tb.watchlist {
		activeSymbols = append(activeSymbols, symbol)
	}
	tb.watchlistMutex.RUnlock()
	tb.cacheWatchlistLeverage(activeSymbols)

	if tb.cfg.BroadSubscribe {
		var newTokens []int64
		for _, token := range selectedTokens {
			if !tb.isBroadSubscriptionToken(token) {
				newTokens = append(newTokens, token)
			}
		}
		if len(newTokens) > 0 {
			tb.logger.Info("Subscribing to new dynamic watchlist symbols not in broad subscription", map[string]interface{}{"count": len(newTokens)})
			_ = tb.ticker.Subscribe(newTokens)
		}
	} else {
		tb.logger.Info("Watchlist selection complete. Updating WebSocket ticker subscriptions...", map[string]interface{}{"count": len(selectedTokens)})
		if tb.ticker != nil && tb.ticker.IsConnected() {
			_ = tb.ticker.Subscribe(selectedTokens)
		} else if tb.ticker != nil {
			_ = tb.ticker.Connect(tb.ctx, selectedTokens)
		}
	}

	// Fetch historical candles since 09:15 AM to fill any gaps for the selected symbols
	go func() {
		tb.watchlistMutex.RLock()
		symbolsCopy := make(map[string]int64)
		for sym, tok := range tb.watchlist {
			symbolsCopy[sym] = tok
		}
		tb.watchlistMutex.RUnlock()

		for sym, tok := range symbolsCopy {
			tb.catchUpHistoricalCandles(sym, tok)
		}
	}()

	// Save newly selected watchlist to database for persistence with exact selector provenance
	configsCopy := make(map[string]selection.StockSelectionStrategyConfig)
	tb.stockSelectionConfigsMutex.RLock()
	for k, v := range tb.stockSelectionConfigs {
		configsCopy[k] = v
	}
	tb.stockSelectionConfigsMutex.RUnlock()

	tb.watchlistMutex.RLock()
	watchlistCopy := make(map[string]int64, len(tb.watchlist))
	for k, v := range tb.watchlist {
		watchlistCopy[k] = v
	}
	stratWatchlistsCopy := make(map[string]map[string]int64, len(tb.strategyWatchlists))
	for strat, wList := range tb.strategyWatchlists {
		stratCopy := make(map[string]int64, len(wList))
		for k, v := range wList {
			stratCopy[k] = v
		}
		stratWatchlistsCopy[strat] = stratCopy
	}
	tb.watchlistMutex.RUnlock()

	tb.symbolProvenanceMutex.RLock()
	provenanceCopy := make(map[string][]string, len(tb.symbolProvenance))
	for k, v := range tb.symbolProvenance {
		provenanceCopy[k] = append([]string{}, v...)
	}
	tb.symbolProvenanceMutex.RUnlock()

	dbItems = []data.DailyWatchlistItem{}
	for symbol, token := range watchlistCopy {
		var selectors []string
		actualSelectors := provenanceCopy[symbol]

		for stratName, wList := range stratWatchlistsCopy {
			if _, exists := wList[symbol]; exists {
				// Find which actual selector for this symbol is accepted by this strategy
				tb.strategyMultiSelMapMutex.RLock()
				stratAllowed := tb.strategyMultiSelMap[stratName]
				tb.strategyMultiSelMapMutex.RUnlock()

				var matchingSels []string
				for _, actual := range actualSelectors {
					normActual := selection.NormalizeSelectorName(actual)
					if normActual == "" || normActual == "MANUAL" {
						continue
					}
					for _, allowed := range stratAllowed {
						if selection.NormalizeSelectorName(allowed) == normActual {
							matchingSels = append(matchingSels, normActual)
							break
						}
					}
				}
				if len(matchingSels) > 0 {
					for _, sel := range matchingSels {
						selectors = append(selectors, fmt.Sprintf("%s:%s", stratName, sel))
					}
				}
			}
		}

		isManual := tb.isManualStock(symbol)
		if !isManual {
			for _, rawItem := range manualWatchlist {
				if strings.TrimSpace(strings.Split(rawItem, ":")[0]) == symbol {
					isManual = true
					break
				}
			}
		}

		if isManual {
			manualSel := ""
			for _, rawItem := range manualWatchlist {
				mParts := strings.Split(rawItem, ":")
				if strings.TrimSpace(mParts[0]) == symbol {
					if len(mParts) > 1 && mParts[1] != "" {
						manualSel = selection.NormalizeSelectorName(mParts[1])
					}
					break
				}
			}
			if manualSel == "" {
				tb.watchlistSelectorMapMutex.RLock()
				assignedMem := tb.watchlistSelectorMap[symbol]
				tb.watchlistSelectorMapMutex.RUnlock()
				if strings.HasPrefix(assignedMem, "MANUAL:") {
					manualSel = selection.NormalizeSelectorName(strings.TrimPrefix(assignedMem, "MANUAL:"))
				}
			}
			if manualSel == "" {
				manualSel = selection.SelectorNews
			}

			var manualSels []string
			manualSels = append(manualSels, fmt.Sprintf("MANUAL:%s", manualSel))
			// Also record strategy names that admitted this manual stock
			for stratName, wList := range stratWatchlistsCopy {
				if _, exists := wList[symbol]; exists {
					manualSels = append(manualSels, fmt.Sprintf("%s:%s", stratName, manualSel))
				}
			}
			selectors = manualSels
		} else {
			// Also record all underlying provenance selectors that selected this stock
			for _, actual := range actualSelectors {
				if !strings.HasPrefix(actual, "MANUAL") {
					selectors = append(selectors, fmt.Sprintf("PROV:%s", actual))
				}
			}
		}

		var uniqueSels []string
		selSet := make(map[string]bool)
		for _, s := range selectors {
			if s != "" && !selSet[s] {
				selSet[s] = true
				uniqueSels = append(uniqueSels, s)
			}
		}

		dbItems = append(dbItems, data.DailyWatchlistItem{
			Date:      todayStr,
			Symbol:    symbol,
			Token:     token,
			Selectors: strings.Join(uniqueSels, ","),
		})
	}
	if len(dbItems) > 0 {
		errSave := tb.db.SaveDailyWatchlist(tb.ctx, dbItems)
		if errSave != nil {
			tb.logger.Error("Failed to save daily watchlist to database", map[string]interface{}{"error": errSave.Error()})
		} else {
			tb.logger.Info("Successfully saved daily watchlist to database", map[string]interface{}{"count": len(dbItems)})
		}
	}

	tb.setAutoSelectionDone(true)

	return nil
}

var catchUpSem = make(chan struct{}, 1)

// catchUpHistoricalCandles warms up strategy indicator buffers with historical candles and fills intraday gaps
func (tb *TradingBot) catchUpHistoricalCandles(symbol string, token int64) {
	nowIST := time.Now().In(data.ISTLocation)

	// Ensure previous day reference levels are bound for this symbol across all active strategies
	if tb.db != nil {
		high, low, closeVal, err := tb.resolvePreviousDayHighLow(token, symbol, data.ISTLocation)
		if err == nil && high > 0 && low > 0 {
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
	}

	// Group active strategies by their configured timeframe
	stratsByTF := make(map[string][]strategy.Strategy)
	for _, strat := range tb.activeStrategies {
		tf := data.NormalizeCandleTimeframe(strat.CandleTimeFrame())
		if tf == "" {
			tf = "5m"
		}
		stratsByTF[tf] = append(stratsByTF[tf], strat)
	}

	for tf, targetStrats := range stratsByTF {
		tb.catchUpCandlesForTimeframe(symbol, token, tf, targetStrats, nowIST)
	}
}

func (tb *TradingBot) catchUpCandlesForTimeframe(symbol string, token int64, tf string, targetStrats []strategy.Strategy, nowIST time.Time) {
	tableName := "candles_5m"
	apiInterval := "5minute"
	intervalMin := 5
	if tf == "1m" {
		tableName = "candles_1m"
		apiInterval = "minute"
		intervalMin = 1
	}

	// Calculate expected number of completed candles since 09:15 AM IST
	marketOpenIST := time.Date(nowIST.Year(), nowIST.Month(), nowIST.Day(), 9, 15, 0, 0, data.ISTLocation)
	fromTimeIST := time.Date(nowIST.Year(), nowIST.Month(), nowIST.Day(), 9, 0, 0, 0, data.ISTLocation)
	marketCloseIST := time.Date(nowIST.Year(), nowIST.Month(), nowIST.Day(), 15, 30, 0, 0, data.ISTLocation)
	effectiveNow := nowIST
	if effectiveNow.After(marketCloseIST) {
		effectiveNow = marketCloseIST
	}
	expectedCount := int(effectiveNow.Sub(marketOpenIST).Minutes() / float64(intervalMin))
	if expectedCount < 1 {
		expectedCount = 1
	}

	nowFloored := data.NormalizeToIST(nowIST).Truncate(time.Duration(intervalMin) * time.Minute)

	// 1. Warm up strategy indicator rolling buffers with up to 100 historical candles before today
	priorCandles, _ := tb.db.GetHistoricalCandlesBeforeDateWithTable(tb.ctx, tableName, token, fromTimeIST, 100)
	if len(priorCandles) == 0 && tb.kiteClient != nil {
		histStart := nowIST.AddDate(0, 0, -5)
		histEnd := fromTimeIST.Add(-1 * time.Minute)
		if apiPrior, apiErr := tb.kiteClient.GetHistoricalData(int(token), apiInterval, histStart, histEnd, false, false); apiErr == nil && len(apiPrior) > 0 {
			_ = tb.db.SaveHistoricalCandles(tb.ctx, token, apiPrior, tableName)
			if reQueried, qErr := tb.db.GetHistoricalCandlesBeforeDateWithTable(tb.ctx, tableName, token, fromTimeIST, 100); qErr == nil && len(reQueried) > 0 {
				priorCandles = reQueried
			}
		}
	}
	if len(priorCandles) > 0 {
		convertedPrior := make([]data.Candle, 0, len(priorCandles))
		for _, c := range priorCandles {
			cTime := data.NormalizeToIST(c.Time)
			color := "DOJI"
			if c.Close > c.Open {
				color = "GREEN"
			} else if c.Close < c.Open {
				color = "RED"
			}
			candle := data.Candle{
				Token:     token,
				Time:      cTime,
				Open:      c.Open,
				High:      c.High,
				Low:       c.Low,
				Close:     c.Close,
				Volume:    c.Volume,
				VWAP:      (c.Open + c.High + c.Low + c.Close) / 4.0,
				Bid:       c.Low,
				Ask:       c.High,
				TickCount: int(c.Volume / 10),
				Color:     color,
			}
			convertedPrior = append(convertedPrior, candle)
		}
		for _, strat := range targetStrats {
			if warmUp, ok := strat.(strategy.WarmUpCapable); ok {
				warmUp.WarmUpCandles(symbol, convertedPrior)
			}
		}
	}

	// 2. If today is not a trading day (weekend/holiday) or market has not opened yet today (before 09:15 AM IST), indicator warm-up is complete
	if !data.IsTradingDay(nowIST) || nowIST.Before(marketOpenIST) {
		tb.logger.Info("Successfully warmed up strategy indicator buffer with prior historical candles", map[string]interface{}{
			"symbol":    symbol,
			"timeframe": tf,
			"count":     len(priorCandles),
		})
		return
	}

	dbCandles, dbErr := tb.db.GetCandlesForDayFromTable(tb.ctx, tableName, token, fromTimeIST)
	if dbErr == nil && len(dbCandles) >= expectedCount {
		tb.logger.Info("Successfully caught up candles from local database", map[string]interface{}{"symbol": symbol, "timeframe": tf, "count": len(dbCandles)})
		for _, c := range dbCandles {
			cTime := data.NormalizeToIST(c.Time)
			if !cTime.Before(nowFloored) {
				continue // Skip incomplete mid-candle currently forming in real-time
			}
			color := "DOJI"
			if c.Close > c.Open {
				color = "GREEN"
			} else if c.Close < c.Open {
				color = "RED"
			}

			candle := &data.Candle{
				Token:     token,
				Time:      cTime,
				Open:      c.Open,
				High:      c.High,
				Low:       c.Low,
				Close:     c.Close,
				Volume:    c.Volume,
				VWAP:      (c.Open + c.High + c.Low + c.Close) / 4.0,
				Bid:       c.Low,
				Ask:       c.High,
				TickCount: int(c.Volume / 10),
				Color:     color,
			}
			for _, strat := range targetStrats {
				strat.OnCandleClose(candle, symbol)
			}
		}
		return
	}

	var candles []data.HistoricalData
	maxRetries := 3
	for attempt := 1; attempt <= maxRetries; attempt++ {
		if attempt > 1 {
			time.Sleep(2 * time.Second)
		}

		func() {
			catchUpSem <- struct{}{}
			defer func() {
				time.Sleep(350 * time.Millisecond)
				<-catchUpSem
			}()
			var apiErr error
			candles, apiErr = tb.kiteClient.GetHistoricalData(int(token), apiInterval, fromTimeIST, nowIST, false, false)
			if apiErr != nil {
				tb.logger.Warn("Failed to fetch historical candles for catch-up from Kite", map[string]interface{}{"error": apiErr.Error(), "symbol": symbol, "timeframe": tf})
			}
		}()

		if len(candles) > 0 {
			tb.logger.Info("Successfully fetched catch-up candles from Zerodha API", map[string]interface{}{
				"symbol":    symbol,
				"timeframe": tf,
				"count":     len(candles),
				"attempt":   attempt,
			})
			break
		}
	}

	if len(candles) == 0 {
		if dbErr == nil && len(dbCandles) > 0 {
			tb.logger.Info("Kite API failed or rate-limited; falling back to available database candles", map[string]interface{}{"symbol": symbol, "timeframe": tf, "count": len(dbCandles)})
			for _, c := range dbCandles {
				cTime := data.NormalizeToIST(c.Time)
				if !cTime.Before(nowFloored) {
					continue // Skip incomplete mid-candle currently forming
				}
				color := "DOJI"
				if c.Close > c.Open {
					color = "GREEN"
				} else if c.Close < c.Open {
					color = "RED"
				}

				candle := &data.Candle{
					Token:     token,
					Time:      cTime,
					Open:      c.Open,
					High:      c.High,
					Low:       c.Low,
					Close:     c.Close,
					Volume:    c.Volume,
					VWAP:      (c.Open + c.High + c.Low + c.Close) / 4.0,
					Bid:       c.Low,
					Ask:       c.High,
					TickCount: int(c.Volume / 10),
					Color:     color,
				}
				for _, strat := range targetStrats {
					strat.OnCandleClose(candle, symbol)
				}
			}
			return
		}
		tb.logger.Warn("Exited catch-up retry loop with 0 candles. Relying on live WebSockets.", map[string]interface{}{"symbol": symbol, "timeframe": tf})
		return
	}

	// Filter out the currently forming incomplete candle prior to saving to database or feeding to strategies
	var completedCandles []data.HistoricalData
	for _, c := range candles {
		cTime := data.NormalizeToIST(c.Date)
		if cTime.Before(nowFloored) {
			completedCandles = append(completedCandles, c)
		}
	}

	// Persist caught-up completed candles to database to protect API limits on future restarts today
	if len(completedCandles) > 0 {
		if err := tb.db.SaveHistoricalCandles(tb.ctx, token, completedCandles, tableName); err != nil {
			tb.logger.Error("Failed to save catch-up historical candles to database", map[string]interface{}{"error": err.Error(), "symbol": symbol, "timeframe": tf})
		} else {
			tb.logger.Info("Saved catch-up historical candles to database", map[string]interface{}{"symbol": symbol, "timeframe": tf, "count": len(completedCandles)})
		}
	}

	for _, c := range completedCandles {
		cTime := data.NormalizeToIST(c.Date)
		color := "DOJI"
		if c.Close > c.Open {
			color = "GREEN"
		} else if c.Close < c.Open {
			color = "RED"
		}

		candle := &data.Candle{
			Token:     token,
			Time:      cTime,
			Open:      c.Open,
			High:      c.High,
			Low:       c.Low,
			Close:     c.Close,
			Volume:    int64(c.Volume),
			VWAP:      (c.Open + c.High + c.Low + c.Close) / 4.0,
			Bid:       c.Low,
			Ask:       c.High,
			TickCount: int(c.Volume / 10),
			Color:     color,
		}
		for _, strat := range targetStrats {
			strat.OnCandleClose(candle, symbol)
		}
	}
}

// hardSquareOff closes all active positions and cancels pending orders
func (tb *TradingBot) hardSquareOff() {
	tb.logger.Warn(fmt.Sprintf("[LOW_VOLUME] Executing %s hard square-off override...", tb.cfg.AutoSquareOffTime), nil)

	// Fetch actual live positions from Zerodha to ignore manually executed trades
	livePositions, err := tb.kiteClient.GetPositions()
	activeMap := make(map[string]data.Position)
	if err == nil {
		for _, p := range livePositions.Net {
			if p.Product == "MIS" {
				if data.IsOptionSymbol(p.TradingSymbol) {
					continue
				}
				activeMap[p.TradingSymbol] = p
			}
		}
	} else {
		tb.logger.Error("Failed to fetch live positions from Zerodha during EOD square-off", map[string]interface{}{"error": err.Error()})
	}

	positions := tb.riskMgr.GetOpenPositions()
	for orderID, pos := range positions {
		if err == nil {
			livePos, hasPos := activeMap[pos.Symbol]
			if !hasPos || livePos.Quantity == 0 {
				tb.logger.Info("Position already closed or unfilled on Zerodha. Cleaning up local state.", map[string]interface{}{
					"symbol":   pos.Symbol,
					"order_id": orderID,
				})
				// Cancel entry order if it was pending and unfilled on exchange
				tb.execMgr.CancelOrder(orderID)
				if pos.BrokerSLOrderID != "" {
					tb.execMgr.CancelOrder(pos.BrokerSLOrderID)
				}
				tb.riskMgr.OnOrderClose(orderID, pos.LatestPrice, pos.Quantity)
				_ = tb.db.CloseOpenPosition(tb.ctx, orderID, pos.LatestPrice)
				continue
			}

			// If quantity is different, adjust it
			absLiveQty := int(math.Abs(float64(livePos.Quantity)))
			if absLiveQty != pos.Quantity {
				tb.logger.Warn("Tracked position quantity differs from Zerodha net position. Adjusting quantity.", map[string]interface{}{
					"symbol":       pos.Symbol,
					"tracked_qty":  pos.Quantity,
					"live_net_qty": absLiveQty,
				})
				pos.Quantity = absLiveQty
			}
		}
		// Cancel the broker-side SL order first if it exists
		if pos.BrokerSLOrderID != "" {
			tb.logger.Info("Cancelling broker-side stop-loss order during hard square-off", map[string]interface{}{
				"symbol":      pos.Symbol,
				"sl_order_id": pos.BrokerSLOrderID,
			})
			tb.execMgr.CancelOrder(pos.BrokerSLOrderID)
		}

		// Get the current exit price estimate
		tick := tb.ticker.GetLatestTick(pos.Token)
		var exitPrice float64
		if tick != nil {
			exitPrice = tick.LTP
		} else {
			exitPrice = pos.LatestPrice
		}

		if tb.execMgr.LiveTrading {
			var txnType string
			if pos.Side == "BUY" {
				txnType = "SELL"
			} else {
				txnType = "BUY"
			}

			// Place a MARKET order to guarantee position exit on Zerodha
			orderReq := execution.OrderRequest{
				TradingSymbol:   pos.Symbol,
				Exchange:        "NSE",
				Quantity:        pos.Quantity,
				TransactionType: txnType,
				OrderType:       execution.OrderTypeMarket,
				Product:         "MIS",
				Validity:        "DAY",
				Strategy:        pos.Strategy,
			}

			tb.logger.Info("Placing live market square-off order", map[string]interface{}{
				"symbol":   pos.Symbol,
				"qty":      pos.Quantity,
				"txn_type": txnType,
			})

			exitOrderID, err := tb.execMgr.PlaceOrder(orderReq)
			if err != nil {
				tb.logger.Error("Failed to place live market square-off order, trying LIMIT order fallback", map[string]interface{}{
					"symbol": pos.Symbol,
					"error":  err.Error(),
				})

				// Calculate marketable limit price
				tickSize := tb.getTickSize(pos.Symbol)
				var limitPrice float64
				if txnType == "SELL" {
					limitPrice = math.Round((exitPrice*0.95)/tickSize) * tickSize
				} else {
					limitPrice = math.Round((exitPrice*1.05)/tickSize) * tickSize
				}

				orderReq.OrderType = "LIMIT"
				orderReq.Price = &limitPrice

				tb.logger.Info("Placing live LIMIT fallback square-off order", map[string]interface{}{
					"symbol": pos.Symbol,
					"qty":    pos.Quantity,
					"price":  limitPrice,
				})

				exitOrderID, err = tb.execMgr.PlaceOrder(orderReq)
				if err != nil {
					tb.logger.Error("Failed to place live LIMIT fallback square-off order as well", map[string]interface{}{
						"symbol": pos.Symbol,
						"error":  err.Error(),
					})
					continue // Skip local close to avoid inconsistent state with broker
				}
			}

			tb.statusTracker.StartTracking(exitOrderID)
			tb.riskMgr.OnOrderClose(orderID, exitPrice, pos.Quantity)
			_ = tb.db.CloseOpenPosition(tb.ctx, orderID, exitPrice)
		} else {
			// In paper/simulation trading, simulate immediate fill and close locally
			tb.logger.Info("Simulating hard square-off exit", map[string]interface{}{
				"symbol": pos.Symbol,
				"price":  exitPrice,
			})
			tb.execMgr.CancelOrder(orderID)
			tb.riskMgr.OnOrderClose(orderID, exitPrice, pos.Quantity)
			_ = tb.db.CloseOpenPosition(tb.ctx, orderID, exitPrice)
		}
	}

	tb.logger.Info("[LOW_VOLUME] Hard square-off complete. Exposure is zero.", nil)

	// In live trading, also cancel all open and trigger pending equity orders on Zerodha to ensure a clean slate
	// Note: DO NOT cancel options orders here (NFO/BFO), as options auto square-off runs at 15:14/15:15 IST
	if tb.execMgr.LiveTrading && tb.kiteClient != nil {
		if orders, err := tb.kiteClient.GetOrders(); err == nil {
			for _, o := range orders {
				if o.Product == "MIS" && o.Exchange != "NFO" && o.Exchange != "BFO" && (o.Status == "OPEN" || o.Status == "TRIGGER PENDING") {
					tb.logger.Info("[HARD_SQUARE_OFF] Cancelling pending equity order on Zerodha", map[string]interface{}{
						"symbol":   o.TradingSymbol,
						"order_id": o.OrderID,
						"status":   o.Status,
					})
					_ = tb.execMgr.CancelOrder(o.OrderID)
				}
			}
		}
	}

	// Also square off active options position if present
	tb.hardSquareOffOptions()
}

// hardSquareOffOptions closes active options position across all tracked indices at EOD cutoff time
func (tb *TradingBot) hardSquareOffOptions() {
	var managers []*risk.OptionsPositionManager
	seen := make(map[*risk.OptionsPositionManager]bool)

	if tb.optionsPosMgrs != nil {
		for _, mgr := range tb.optionsPosMgrs {
			if mgr != nil && !seen[mgr] {
				seen[mgr] = true
				managers = append(managers, mgr)
			}
		}
	}
	if tb.optionsPosMgr != nil && !seen[tb.optionsPosMgr] {
		managers = append(managers, tb.optionsPosMgr)
	}

	optionsExec := execution.NewOptionsExecutor(tb.kiteClient, tb.logger.Logger, tb.cfg.Options.LiveTrading)
	if tb.cfg.Options.LimitBufferPct > 0 {
		optionsExec.SetLimitBufferPct(tb.cfg.Options.LimitBufferPct)
	}

	loc := time.FixedZone("IST", 19800)
	nowIST := time.Now().In(loc)

	for _, mgr := range managers {
		optPos := mgr.GetActivePosition()
		if optPos == nil {
			continue
		}

		indexName := mgr.GetIndexSymbol()
		if indexName == "" {
			indexName = "NIFTY 50"
		}
		spec, _ := data.ResolveIndexSpec(indexName)
		isIndexLive := tb.isIndexLiveTrading(spec.Name)

		// Check square-off cutoff time for this specific index
		autoSquareTime := tb.cfg.Options.AutoSquareOffTime
		if idxCfg := tb.GetIndexConfig(spec.Name); idxCfg != nil && idxCfg.AutoSquareOffTime != "" {
			autoSquareTime = idxCfg.AutoSquareOffTime
		}
		sqH, sqM, sqS, errSq := data.ParseTimeHMS(autoSquareTime)
		if errSq == nil {
			cutoff := time.Date(nowIST.Year(), nowIST.Month(), nowIST.Day(), sqH, sqM, sqS, 0, loc)
			if nowIST.Before(cutoff) {
				// Index has not reached its EOD cutoff time yet
				continue
			}
		}

		exitPrice := optPos.LatestPrice
		if tb.kiteClient != nil {
			quoteKey := spec.OptionsExchange + ":" + optPos.Symbol
			if quotes, err := tb.kiteClient.GetQuote(quoteKey); err == nil {
				if q, ok := quotes[quoteKey]; ok && q.LastPrice > 0 {
					exitPrice = q.LastPrice
				}
			}
		}
		if exitPrice <= 0 {
			exitPrice = optPos.EntryPremium
		}

		if !mgr.TryBeginExit() {
			continue // Another routine is already executing exit or position already closed
		}

		tb.logger.Warn("[OPTIONS EOD AUTO SQUARE-OFF] Closing active option position for EOD", map[string]interface{}{
			"index":   spec.Name,
			"symbol":  optPos.Symbol,
			"qty":     optPos.Quantity,
			"entry":   optPos.EntryPremium,
			"exit":    exitPrice,
			"is_live": isIndexLive,
		})

		// Cancel broker SL order first if present to prevent double fills
		if optPos.SLOrderID != "" {
			_ = optionsExec.CancelOptionOrder(optPos.SLOrderID, isIndexLive)
		}

		// Execute aggressive limit order via OptionsExecutor to guarantee instant fill and avoid Zerodha market order rejections
		exitOrderID, fillPrice, errExec := optionsExec.ExecuteOptionOrder(optPos.Symbol, "BUY", optPos.Quantity, exitPrice, spec.OptionsExchange, isIndexLive)
		if errExec != nil && isIndexLive {
			tb.logger.Error("[OPTIONS EOD AUTO SQUARE-OFF] Permanent failure executing live options square-off", map[string]interface{}{
				"index":  spec.Name,
				"symbol": optPos.Symbol,
				"error":  errExec.Error(),
			})
			mgr.EndExit()
			continue // Prevent local database and broker position desync
		}

		if fillPrice <= 0 {
			fillPrice = exitPrice
		}

		pnl := mgr.OnTradeClosed(fillPrice, "EOD SQUARE-OFF")
		if tb.db != nil && optPos.OrderID != "" {
			_ = tb.db.CloseOpenPosition(tb.ctx, optPos.OrderID, fillPrice)
		}
		_ = mgr.SaveState(tb.ctx)
		tb.logger.Info("[OPTIONS EOD AUTO SQUARE-OFF] Options position square-off complete", map[string]interface{}{
			"index":      spec.Name,
			"symbol":     optPos.Symbol,
			"exit_order": exitOrderID,
			"exit_price": fillPrice,
			"pnl":        pnl,
			"is_live":    isIndexLive,
		})
	}
}

// queryPreviousDayHighLow retrieves high, low, and close of a stock for the previous trading day
func (tb *TradingBot) queryPreviousDayHighLow(token int64, loc *time.Location) (float64, float64, float64, time.Time, error) {
	// Find the most recent day where we have candles in DB prior to today
	nowIST := time.Now().In(loc)
	todayStart := time.Date(nowIST.Year(), nowIST.Month(), nowIST.Day(), 0, 0, 0, 0, loc).UTC()

	lastTime, err := tb.db.GetLastCandleTimeBefore(tb.ctx, token, todayStart)
	if err == nil && !lastTime.IsZero() {
		lastTimeIST := lastTime.In(loc)
		prevDayStart := time.Date(lastTimeIST.Year(), lastTimeIST.Month(), lastTimeIST.Day(), 0, 0, 0, 0, loc).UTC()
		prevDayEnd := time.Date(lastTimeIST.Year(), lastTimeIST.Month(), lastTimeIST.Day(), 23, 59, 59, 0, loc).UTC()

		high, low, closeVal, errOHLC := tb.db.GetPreviousDayOHLC(tb.ctx, token, prevDayStart, prevDayEnd)
		if errOHLC == nil && high > 0 && low > 0 {
			return high, low, closeVal, lastTimeIST, nil
		}
	}

	// Fast fallback: check candles_1d daily candles table
	high, low, closeVal, candleTime, errDaily := tb.db.GetPreviousDayOHLCFromDaily(tb.ctx, token, todayStart)
	if errDaily == nil && high > 0 && low > 0 {
		return high, low, closeVal, candleTime.In(loc), nil
	}

	return 0, 0, 0, time.Time{}, fmt.Errorf("no historical date found for token %d: %w", token, err)
}

// fetchAndStorePreviousDayCandles searches backwards for the last active trading day,
// fetches its 5-minute candles from Zerodha, and saves them to the DB.
func (tb *TradingBot) fetchAndStorePreviousDayCandles(token int64, symbol string, loc *time.Location) error {
	nowIST := time.Now().In(loc)
	// Start searching from yesterday
	d := nowIST.AddDate(0, 0, -1)

	// Go back up to 7 days to find the last valid trading session (to cover long holidays/weekends)
	for i := 0; i < 7; i++ {
		// Skip weekends and market holidays
		if !data.IsTradingDay(d) {
			d = d.AddDate(0, 0, -1)
			continue
		}

		startD := time.Date(d.Year(), d.Month(), d.Day(), 9, 15, 0, 0, loc)
		endD := time.Date(d.Year(), d.Month(), d.Day(), 15, 30, 0, 0, loc)

		tb.logger.Info("Attempting to fetch historical candles from Zerodha Kite for previous day resolution", map[string]interface{}{
			"symbol": symbol,
			"date":   d.Format("2006-01-02"),
		})

		candles, err := tb.kiteClient.GetHistoricalData(int(token), "5minute", startD, endD, false, false)
		if err != nil {
			errStr := strings.ToLower(err.Error())
			if strings.Contains(errStr, "invalid") || strings.Contains(errStr, "token") || strings.Contains(errStr, "403") || strings.Contains(errStr, "400") || strings.Contains(errStr, "permission") {
				return fmt.Errorf("zerodha historical API rejected token %d (%s): %w", token, symbol, err)
			}
			// If we hit an API rate limit or other connection error, go back
			d = d.AddDate(0, 0, -1)
			continue
		}

		if len(candles) > 0 {
			// Found the last active trading session!
			tb.logger.Info("Found previous trading day data on Zerodha. Storing to database...", map[string]interface{}{
				"symbol":        symbol,
				"date":          d.Format("2006-01-02"),
				"candles_count": len(candles),
			})

			// Save to database
			err = tb.db.SaveHistoricalCandles(tb.ctx, token, candles, "candles_5m")
			if err != nil {
				return fmt.Errorf("failed to save historical candles to database: %w", err)
			}
			return nil
		}

		// If no candles were returned, this was probably a market holiday. Go back one day.
		d = d.AddDate(0, 0, -1)
	}

	return fmt.Errorf("could not find any active historical trading candles on Zerodha in the last 7 days for token %d", token)
}

// resolvePreviousDayHighLow retrieves high, low, and close for a token, caching it in memory for the trading day
func (tb *TradingBot) resolvePreviousDayHighLow(token int64, symbol string, loc *time.Location) (float64, float64, float64, error) {
	nowIST := time.Now().In(loc)
	prevTradingDay := data.GetPreviousTradingDay(nowIST)
	expectedPrevDay := time.Date(prevTradingDay.Year(), prevTradingDay.Month(), prevTradingDay.Day(), 0, 0, 0, 0, loc)

	tb.prevDayLevelsCacheMutex.RLock()
	if tb.prevDayLevelsCache != nil {
		if cached, ok := tb.prevDayLevelsCache[token]; ok && cached.High > 0 && cached.Low > 0 && !cached.Date.Before(expectedPrevDay) {
			tb.prevDayLevelsCacheMutex.RUnlock()
			return cached.High, cached.Low, cached.Close, nil
		}
	}
	tb.prevDayLevelsCacheMutex.RUnlock()

	high, low, closeVal, lastDate, err := tb.queryPreviousDayHighLow(token, loc)

	// If data in DB is from the expected previous day, cache and return!
	if err == nil && high > 0 && low > 0 && closeVal > 0 && !lastDate.Before(expectedPrevDay) {
		tb.prevDayLevelsCacheMutex.Lock()
		if tb.prevDayLevelsCache == nil {
			tb.prevDayLevelsCache = make(map[int64]PrevDayLevels)
		}
		tb.prevDayLevelsCache[token] = PrevDayLevels{High: high, Low: low, Close: closeVal, Date: lastDate}
		tb.prevDayLevelsCacheMutex.Unlock()
		return high, low, closeVal, nil
	}

	// Not in database or stale, fetch from Zerodha
	tb.logger.Warn("Historical candles not found or stale in database. Fetching from Zerodha...", map[string]interface{}{
		"symbol": symbol,
	})

	if err := tb.fetchAndStorePreviousDayCandles(token, symbol, loc); err != nil {
		return 0, 0, 0, fmt.Errorf("failed to fetch and store previous day candles: %w", err)
	}

	// Re-query database now that we stored the candles
	high, low, closeVal, lastDate, err = tb.queryPreviousDayHighLow(token, loc)
	if err == nil && high > 0 && low > 0 {
		tb.prevDayLevelsCacheMutex.Lock()
		if tb.prevDayLevelsCache == nil {
			tb.prevDayLevelsCache = make(map[int64]PrevDayLevels)
		}
		tb.prevDayLevelsCache[token] = PrevDayLevels{High: high, Low: low, Close: closeVal, Date: lastDate}
		tb.prevDayLevelsCacheMutex.Unlock()
	}
	return high, low, closeVal, err
}

// getQuickPreviousDayClose retrieves the Previous Day Close for a token without blocking on external Zerodha network calls.
func (tb *TradingBot) getQuickPreviousDayClose(token int64, loc *time.Location) float64 {
	if loc == nil {
		loc = data.ISTLocation
	}
	nowIST := time.Now().In(loc)
	prevTradingDay := data.GetPreviousTradingDay(nowIST)
	expectedPrevDay := time.Date(prevTradingDay.Year(), prevTradingDay.Month(), prevTradingDay.Day(), 0, 0, 0, 0, loc)

	tb.prevDayLevelsCacheMutex.RLock()
	if tb.prevDayLevelsCache != nil {
		if cached, ok := tb.prevDayLevelsCache[token]; ok && cached.Close > 0 && !cached.Date.Before(expectedPrevDay) {
			tb.prevDayLevelsCacheMutex.RUnlock()
			return cached.Close
		}
	}
	tb.prevDayLevelsCacheMutex.RUnlock()

	// Quick non-blocking lookup in database
	high, low, closeVal, lastDate, err := tb.queryPreviousDayHighLow(token, loc)
	if err == nil && closeVal > 0 {
		tb.prevDayLevelsCacheMutex.Lock()
		if tb.prevDayLevelsCache == nil {
			tb.prevDayLevelsCache = make(map[int64]PrevDayLevels)
		}
		tb.prevDayLevelsCache[token] = PrevDayLevels{High: high, Low: low, Close: closeVal, Date: lastDate}
		tb.prevDayLevelsCacheMutex.Unlock()
		return closeVal
	}

	return 0
}

// getQuickPreviousDayLevels retrieves high, low, and close for a token from cache or DB without blocking on external Zerodha network calls.
func (tb *TradingBot) getQuickPreviousDayLevels(token int64, symbol string, loc *time.Location) (float64, float64, float64, error) {
	if loc == nil {
		loc = data.ISTLocation
	}
	nowIST := time.Now().In(loc)
	prevTradingDay := data.GetPreviousTradingDay(nowIST)
	expectedPrevDay := time.Date(prevTradingDay.Year(), prevTradingDay.Month(), prevTradingDay.Day(), 0, 0, 0, 0, loc)

	tb.prevDayLevelsCacheMutex.RLock()
	if tb.prevDayLevelsCache != nil {
		if cached, ok := tb.prevDayLevelsCache[token]; ok && cached.High > 0 && cached.Low > 0 && !cached.Date.Before(expectedPrevDay) {
			tb.prevDayLevelsCacheMutex.RUnlock()
			return cached.High, cached.Low, cached.Close, nil
		}
	}
	tb.prevDayLevelsCacheMutex.RUnlock()

	if tb.db == nil {
		return 0, 0, 0, fmt.Errorf("db is nil")
	}

	// Quick non-blocking lookup in database (candles_5m or candles_1d)
	high, low, closeVal, lastDate, err := tb.queryPreviousDayHighLow(token, loc)
	if err == nil && high > 0 && low > 0 && closeVal > 0 {
		tb.prevDayLevelsCacheMutex.Lock()
		if tb.prevDayLevelsCache == nil {
			tb.prevDayLevelsCache = make(map[int64]PrevDayLevels)
		}
		tb.prevDayLevelsCache[token] = PrevDayLevels{High: high, Low: low, Close: closeVal, Date: lastDate}
		tb.prevDayLevelsCacheMutex.Unlock()
		return high, low, closeVal, nil
	}

	// Stale or missing: trigger async background fetch without stalling caller
	go func() {
		if fetchErr := tb.fetchAndStorePreviousDayCandles(token, symbol, loc); fetchErr == nil {
			if h, l, c, dt, qErr := tb.queryPreviousDayHighLow(token, loc); qErr == nil && h > 0 && l > 0 {
				tb.prevDayLevelsCacheMutex.Lock()
				if tb.prevDayLevelsCache == nil {
					tb.prevDayLevelsCache = make(map[int64]PrevDayLevels)
				}
				tb.prevDayLevelsCache[token] = PrevDayLevels{High: h, Low: l, Close: c, Date: dt}
				tb.prevDayLevelsCacheMutex.Unlock()
			}
		}
	}()

	return high, low, closeVal, err
}

// cacheWatchlistLeverage queries dynamic order margins from Zerodha for the watchlist symbols and caches their leverage factor.
func (tb *TradingBot) cacheWatchlistLeverage(symbols []string) {
	if len(symbols) == 0 {
		return
	}

	params := make([]data.OrderParams, 0, len(symbols))
	symbolPrices := make(map[string]float64)

	for _, symbol := range symbols {
		price := 500.0 // default fallback price
		token, err := tb.securityMaster.GetInstrumentToken(symbol)
		if err == nil {
			high, low, _, _, err := tb.queryPreviousDayHighLow(token, data.ISTLocation)
			if err == nil && high > 0 {
				price = (high + low) / 2.0
			}
		}

		symbolPrices[symbol] = price

		params = append(params, data.OrderParams{
			Exchange:        "NSE",
			TradingSymbol:   symbol,
			TransactionType: "BUY",
			Product:         "MIS",
			OrderType:       "MARKET",
			Quantity:        1,
			Price:           price,
		})
	}

	tb.logger.Info("Batch querying order margins from Zerodha for leverage caching...", map[string]interface{}{
		"symbols_count": len(symbols),
	})

	margins, err := tb.kiteClient.GetOrderMargins(params)
	if err != nil {
		tb.logger.Error("Failed to batch fetch order margins, using default 5x leverage fallback", map[string]interface{}{"error": err.Error()})
		tb.leverageMutex.Lock()
		for _, symbol := range symbols {
			tb.watchlistLeverage[symbol] = 5.0
		}
		tb.leverageMutex.Unlock()
		return
	}

	tb.leverageMutex.Lock()
	defer tb.leverageMutex.Unlock()

	for i, m := range margins {
		symbol := symbols[i]
		price := symbolPrices[symbol]
		margin := m.Total

		if margin > 0 {
			leverage := price / margin
			if leverage > 0 {
				tb.watchlistLeverage[symbol] = leverage
				tb.logger.Info("Cached stock leverage factor", map[string]interface{}{
					"symbol":   symbol,
					"price":    price,
					"margin":   margin,
					"leverage": leverage,
				})
				continue
			}
		}
		tb.watchlistLeverage[symbol] = 5.0
	}
}

// trimToActiveWatchlistSubscriptions unsubscribes non-watchlist tokens at MorningBroadAggEnd (09:45 AM), keeping only active watchlist + index spot tokens + active options
func (tb *TradingBot) trimToActiveWatchlistSubscriptions() {
	tb.broadTokensMutex.RLock()
	allBroadTokens := make([]int64, 0, len(tb.broadSubscriptionTokens))
	for token := range tb.broadSubscriptionTokens {
		allBroadTokens = append(allBroadTokens, token)
	}
	tb.broadTokensMutex.RUnlock()

	activeTokensMap := make(map[int64]bool)

	// Keep all active watchlist symbols
	tb.watchlistMutex.RLock()
	for _, token := range tb.watchlist {
		activeTokensMap[token] = true
	}
	tb.watchlistMutex.RUnlock()

	// Keep all manual watchlist symbols from DB
	manualStocks := tb.getTodayManualWatchlist()
	for _, m := range manualStocks {
		parts := strings.Split(m, ":")
		sym := strings.TrimSpace(parts[0])
		if sym != "" {
			if tok, tErr := tb.db.ResolveSymbolToken(tb.ctx, sym); tErr == nil && tok > 0 {
				activeTokensMap[tok] = true
			}
		}
	}

	// Keep all supported index spot tokens
	for _, spec := range data.GetAllSupportedIndices() {
		activeTokensMap[spec.SpotToken] = true
	}

	// Keep all active options position tokens
	if tb.optionsPosMgrs != nil {
		for _, mgr := range tb.optionsPosMgrs {
			if mgr != nil {
				if optPos := mgr.GetActivePosition(); optPos != nil {
					if optToken, err := tb.securityMaster.GetInstrumentToken(optPos.Symbol); err == nil && optToken > 0 {
						activeTokensMap[optToken] = true
					}
				}
			}
		}
	} else if tb.optionsPosMgr != nil {
		if optPos := tb.optionsPosMgr.GetActivePosition(); optPos != nil {
			if optToken, err := tb.securityMaster.GetInstrumentToken(optPos.Symbol); err == nil && optToken > 0 {
				activeTokensMap[optToken] = true
			}
		}
	}

	if tb.footprintScanner != nil || tb.volumeSurgeScanner != nil {
		tb.logger.Info("[TICKER] Retaining broad F&O WebSocket subscriptions for live IFP Footprint & Volume Surge scanners", map[string]interface{}{
			"broad_tokens":     len(allBroadTokens),
			"watchlist_tokens": len(activeTokensMap),
		})
		return
	}

	var tokensToUnsubscribe []int64
	for _, token := range allBroadTokens {
		if !activeTokensMap[token] {
			tokensToUnsubscribe = append(tokensToUnsubscribe, token)
		}
	}

	if len(tokensToUnsubscribe) > 0 {
		if err := tb.ticker.Unsubscribe(tokensToUnsubscribe); err != nil {
			tb.logger.Warn("Failed to unsubscribe non-watchlist tokens", map[string]interface{}{"error": err.Error()})
		} else {
			tb.logger.Info("Successfully unsubscribed non-watchlist tokens to keep WebSocket stream lean", map[string]interface{}{
				"unsubscribed_count": len(tokensToUnsubscribe),
				"active_count":       len(activeTokensMap),
			})
		}
	}
}

// AutoSelectVolumeSpikeStocks promotes qualifying live 20D volume-spike stocks into the active trading
// watchlist with VOLUME_SPIKE provenance, subscribes their ticks, and reconciles attached strategy watchlists.
func (tb *TradingBot) AutoSelectVolumeSpikeStocks(records []data.VolumeSurgeRecord) int {
	if len(records) == 0 {
		return 0
	}

	tb.volSpikeMu.RLock()
	autoEnabled := tb.volSpikeAutoSelectEnabled
	minMult := tb.volSpikeMinMultiplier
	excludeExhaust := tb.volSpikeExcludeExhaustion
	tb.volSpikeMu.RUnlock()

	if minMult <= 0 {
		minMult = 2.0
	}
	if !autoEnabled {
		return 0
	}

	selEnabled := true
	maxSize := 10
	tb.stockSelectionConfigsMutex.RLock()
	if cfg, ok := tb.stockSelectionConfigs[selection.SelectorVolumeSpike]; ok {
		selEnabled = cfg.Enabled
		if cfg.WatchlistSize > 0 {
			maxSize = cfg.WatchlistSize
		}
	}
	tb.stockSelectionConfigsMutex.RUnlock()

	if !selEnabled {
		return 0
	}

	// Count existing VOLUME_SPIKE stocks so we respect the configured watchlist_size cap
	existingVolSpikeCount := 0
	tb.symbolProvenanceMutex.RLock()
	for _, provs := range tb.symbolProvenance {
		for _, p := range provs {
			if selection.NormalizeSelectorName(p) == selection.SelectorVolumeSpike {
				existingVolSpikeCount++
				break
			}
		}
	}
	tb.symbolProvenanceMutex.RUnlock()

	if existingVolSpikeCount >= maxSize {
		return 0
	}

	addedCount := 0
	var newTokens []int64
	var addedSymbols []string

	for _, rec := range records {
		if existingVolSpikeCount+addedCount >= maxSize {
			break
		}
		sym := strings.ToUpper(strings.TrimSpace(rec.Symbol))
		if sym == "" || rec.Multiplier < minMult {
			continue
		}
		if excludeExhaust && strings.EqualFold(rec.Quadrant, "EXHAUSTION_TRAP") {
			continue
		}
		if tb.isManualStock(sym) {
			continue
		}

		// Skip if already tagged with VOLUME_SPIKE provenance
		alreadyTagged := false
		tb.symbolProvenanceMutex.RLock()
		for _, p := range tb.symbolProvenance[sym] {
			if selection.NormalizeSelectorName(p) == selection.SelectorVolumeSpike {
				alreadyTagged = true
				break
			}
		}
		tb.symbolProvenanceMutex.RUnlock()
		if alreadyTagged {
			continue
		}

		// Resolve instrument token
		var tok int64
		tb.watchlistMutex.RLock()
		tok = tb.watchlist[sym]
		tb.watchlistMutex.RUnlock()
		if tok <= 0 && tb.securityMaster != nil {
			if t, err := tb.securityMaster.GetInstrumentToken(sym); err == nil && t > 0 {
				tok = t
			}
		}
		if tok <= 0 && tb.ctx != nil {
			tok = tb.resolveSymbolToken(tb.ctx, sym)
		}
		if tok <= 0 {
			continue
		}

		tb.symbolProvenanceMutex.Lock()
		if tb.symbolProvenance == nil {
			tb.symbolProvenance = make(map[string][]string)
		}
		tb.symbolProvenance[sym] = append(tb.symbolProvenance[sym], selection.SelectorVolumeSpike)
		tb.symbolProvenanceMutex.Unlock()

		tb.watchlistMutex.Lock()
		if tb.watchlist == nil {
			tb.watchlist = make(map[string]int64)
		}
		if _, exists := tb.watchlist[sym]; !exists {
			newTokens = append(newTokens, tok)
		}
		tb.watchlist[sym] = tok
		tb.watchlistMutex.Unlock()

		addedSymbols = append(addedSymbols, sym)
		addedCount++
	}

	if addedCount > 0 {
		if len(newTokens) > 0 && tb.ticker != nil {
			_ = tb.ticker.Subscribe(newTokens)
		}
		tb.ReconcileStrategyWatchlists()
		tb.logger.Info("[VOLUME_SPIKE] Auto-selected live volume spike stocks for trading", map[string]interface{}{
			"added_count":    addedCount,
			"symbols":        addedSymbols,
			"min_multiplier": minMult,
		})
	}

	return addedCount
}
