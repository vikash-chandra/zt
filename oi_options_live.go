package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"zerodha-trading/data"
	"zerodha-trading/execution"
	"zerodha-trading/risk"
	"zerodha-trading/selection"
	"zerodha-trading/strategy"
)

// initOIOptionsSubsystem initializes the 3m OI delta buffer, per-index state machines, and buying risk managers.
func (tb *TradingBot) initOIOptionsSubsystem() {
	tb.oiMu.Lock()
	defer tb.oiMu.Unlock()

	if tb.oiDeltaBuffer == nil {
		intervalMin := 3
		if tb.cfg != nil && tb.cfg.Options.OIIntervalMin > 0 {
			intervalMin = tb.cfg.Options.OIIntervalMin
		}
		tb.oiDeltaBuffer = data.NewOIDeltaBuffer(intervalMin)
	}
	if tb.oiEngines == nil {
		tb.oiEngines = make(map[string]*strategy.OIBreakoutEngine)
	}
	if tb.oiBuyManagers == nil {
		tb.oiBuyManagers = make(map[string]*risk.OptionsBuyingManager)
	}

	initBal := 1000000.0
	if tb.cfg != nil && tb.cfg.Options.PaperBalance > 0 {
		initBal = tb.cfg.Options.PaperBalance
	}

	for _, spec := range data.GetAllSupportedIndices() {
		idxCfg := tb.GetIndexConfig(spec.Name)
		engCfg, riskCfg := tb.buildOIOptionsConfigs(spec, idxCfg)
		tb.oiEngines[spec.Name] = strategy.NewOIBreakoutEngine(engCfg)
		tb.oiBuyManagers[spec.Name] = risk.NewOptionsBuyingManager(riskCfg, initBal)
	}
}

func (tb *TradingBot) buildOIOptionsConfigs(spec *data.IndexSpec, idxCfg *data.OptionsIndexConfig) (strategy.OIBreakoutConfig, risk.OptionsBuyingConfig) {
	engCfg := strategy.DefaultOIBreakoutConfig(spec.Name)
	riskCfg := risk.OptionsBuyingConfig{
		IndexSymbol:       spec.Name,
		BaseLotSize:       spec.BaseLotSize,
		SpotSLPoints:      25.0,
		MaxOptionSLPct:    30.0,
		GannTargetLevel:   2,
		GannPartialPct:    50.0,
		TimeStopMinutes:   30,
		MaxTradesPerDay:   4,
		AutoSquareOffTime: "15:15:00",
	}

	if tb.cfg != nil {
		o := tb.cfg.Options
		if o.OIStrikeStep > 0 {
			engCfg.StrikeStep = o.OIStrikeStep
		}
		if o.OIShiftBuffer > 0 {
			engCfg.ShiftBuffer = o.OIShiftBuffer
		}
		if o.OIThreshold > 0 {
			engCfg.OIThreshold = o.OIThreshold
		}
		if o.OILookbackCount > 0 {
			engCfg.OILookbackCount = o.OILookbackCount
		}
		if o.OISpikeBars > 0 {
			engCfg.OISpikeBars = o.OISpikeBars
		}
		if o.OIPEBreakdownMin > 0 {
			engCfg.PEBreakdownMin = o.OIPEBreakdownMin
		}
		if o.OICEATouchBuffer > 0 {
			engCfg.SupportTouchBuffer = o.OICEATouchBuffer
		}
		if o.OICEAMaxPullback > 0 {
			engCfg.SupportMaxPullback = o.OICEAMaxPullback
		}
		if o.OICEAMinRetraceCandles > 0 {
			engCfg.SupportMinRetraceCandles = o.OICEAMinRetraceCandles
		}
		if o.OICEAMaxCloseAbove > 0 {
			engCfg.SupportMaxCloseAbove = o.OICEAMaxCloseAbove
		}
		if o.OICEBMaxBreakout > 0 {
			engCfg.ResistanceMaxBreakout = o.OICEBMaxBreakout
		}
		if o.OICEBRetestWindow > 0 {
			engCfg.ResistanceRetestWindow = o.OICEBRetestWindow
		}
		if o.OICEBMinBodyPct > 0 {
			engCfg.ResistanceMinBodyPct = o.OICEBMinBodyPct
		}
		if o.OIReentryCooldownCandles >= 0 {
			engCfg.ReentryCooldownCandles = o.OIReentryCooldownCandles
		}
		if o.OITradeStartTime != "" {
			engCfg.TradeStartTime = o.OITradeStartTime
		}
		if o.LastNewTradeTime != "" {
			engCfg.LastNewTradeTime = o.LastNewTradeTime
		}
		if o.OISpotSLPoints > 0 {
			riskCfg.SpotSLPoints = o.OISpotSLPoints
		}
		if o.OISLPct > 0 {
			riskCfg.MaxOptionSLPct = o.OISLPct
		}
		if o.OIGannTargetLevel >= 0 {
			riskCfg.GannTargetLevel = o.OIGannTargetLevel
		}
		if o.OIGannPartialPct >= 0 {
			riskCfg.GannPartialPct = o.OIGannPartialPct
		}
		if o.OITimeStopMin >= 0 {
			riskCfg.TimeStopMinutes = o.OITimeStopMin
		}
		if o.AutoSquareOffTime != "" {
			riskCfg.AutoSquareOffTime = o.AutoSquareOffTime
		}
	}

	if idxCfg != nil {
		if idxCfg.OIStrikeStep > 0 {
			engCfg.StrikeStep = idxCfg.OIStrikeStep
		}
		if idxCfg.OIShiftBuffer > 0 {
			engCfg.ShiftBuffer = idxCfg.OIShiftBuffer
		}
		if idxCfg.OIThreshold > 0 {
			engCfg.OIThreshold = idxCfg.OIThreshold
		}
		if idxCfg.OILookbackCount > 0 {
			engCfg.OILookbackCount = idxCfg.OILookbackCount
		}
		if idxCfg.OISpikeBars > 0 {
			engCfg.OISpikeBars = idxCfg.OISpikeBars
		}
		if idxCfg.OIPEBreakdownMin > 0 {
			engCfg.PEBreakdownMin = idxCfg.OIPEBreakdownMin
		}
		if idxCfg.OICEATouchBuffer > 0 {
			engCfg.SupportTouchBuffer = idxCfg.OICEATouchBuffer
		}
		if idxCfg.OICEAMaxPullback > 0 {
			engCfg.SupportMaxPullback = idxCfg.OICEAMaxPullback
		}
		if idxCfg.OICEAMinRetraceCandles > 0 {
			engCfg.SupportMinRetraceCandles = idxCfg.OICEAMinRetraceCandles
		}
		if idxCfg.OICEAMaxCloseAbove > 0 {
			engCfg.SupportMaxCloseAbove = idxCfg.OICEAMaxCloseAbove
		}
		if idxCfg.OICEBMaxBreakout > 0 {
			engCfg.ResistanceMaxBreakout = idxCfg.OICEBMaxBreakout
		}
		if idxCfg.OICEBRetestWindow > 0 {
			engCfg.ResistanceRetestWindow = idxCfg.OICEBRetestWindow
		}
		if idxCfg.OICEBMinBodyPct > 0 {
			engCfg.ResistanceMinBodyPct = idxCfg.OICEBMinBodyPct
		}
		if idxCfg.OIReentryCooldownCandles >= 0 {
			engCfg.ReentryCooldownCandles = idxCfg.OIReentryCooldownCandles
		}
		if idxCfg.TradeStartTime != "" {
			engCfg.TradeStartTime = idxCfg.TradeStartTime
		}
		if idxCfg.LastNewTradeTime != "" {
			engCfg.LastNewTradeTime = idxCfg.LastNewTradeTime
		}
		if idxCfg.BaseLotSize > 0 {
			riskCfg.BaseLotSize = idxCfg.BaseLotSize
		}
		if idxCfg.OISpotSLPoints > 0 {
			riskCfg.SpotSLPoints = idxCfg.OISpotSLPoints
		}
		if idxCfg.OISLPct > 0 {
			riskCfg.MaxOptionSLPct = idxCfg.OISLPct
		}
		if idxCfg.OIGannTargetLevel >= 0 {
			riskCfg.GannTargetLevel = idxCfg.OIGannTargetLevel
		}
		if idxCfg.OIGannPartialPct >= 0 {
			riskCfg.GannPartialPct = idxCfg.OIGannPartialPct
		}
		if idxCfg.OITimeStopMin >= 0 {
			riskCfg.TimeStopMinutes = idxCfg.OITimeStopMin
		}
		if idxCfg.MaxTradesPerDay > 0 {
			riskCfg.MaxTradesPerDay = idxCfg.MaxTradesPerDay
		}
		if idxCfg.AutoSquareOffTime != "" {
			riskCfg.AutoSquareOffTime = idxCfg.AutoSquareOffTime
		}
	}

	return engCfg, riskCfg
}

// syncOIOptionsConfig updates runtime OI engine & risk manager for an index after Settings save.
func (tb *TradingBot) syncOIOptionsConfig(idxCfg *data.OptionsIndexConfig) {
	if idxCfg == nil {
		return
	}
	spec, _ := data.ResolveIndexSpec(idxCfg.IndexSymbol)
	engCfg, riskCfg := tb.buildOIOptionsConfigs(spec, idxCfg)

	tb.oiMu.RLock()
	eng := tb.oiEngines[spec.Name]
	mgr := tb.oiBuyManagers[spec.Name]
	tb.oiMu.RUnlock()

	if eng != nil {
		eng.UpdateConfig(engCfg)
	}
	if mgr != nil {
		mgr.UpdateConfig(riskCfg)
	}
}

// onIndex1mCandleClose feeds completed 1m index candles into the OI Breakout state machine.
func (tb *TradingBot) onIndex1mCandleClose(candle *data.Candle) {
	if candle == nil {
		return
	}
	var spec *data.IndexSpec
	for _, s := range data.GetAllSupportedIndices() {
		if s.SpotToken == candle.Token {
			spec = s
			break
		}
	}
	if spec == nil {
		return
	}

	idxCfg := tb.GetIndexConfig(spec.Name)
	if idxCfg != nil && !idxCfg.OIIsActive {
		return
	}

	tb.oiMu.RLock()
	eng := tb.oiEngines[spec.Name]
	oiBuf := tb.oiDeltaBuffer
	tb.oiMu.RUnlock()
	if eng == nil || oiBuf == nil {
		return
	}

	if sig := eng.On1mCandleClose(candle, oiBuf); sig != nil {
		tb.logger.Info("[OI_BREAKOUT] Signal queued for next 1m open", map[string]interface{}{
			"symbol":        sig.Symbol,
			"setup":         sig.SetupName,
			"option_type":   sig.OptionType,
			"target_strike": sig.TargetStrike,
			"spot_close":    sig.SpotClose,
			"oi_reason":     sig.OIReason,
		})
	}
}

// runOIOptionsBotLoop executes queued OI Breakout signals and monitors ±25-pt Spot SL + Gann trailing every 1s.
func (tb *TradingBot) runOIOptionsBotLoop(loc *time.Location) {
	defer tb.wg.Done()
	tb.logger.Info("OI Breakout Options Buying loop started", nil)

	strikeSelector := selection.NewOptionStrikeSelector(tb.securityMaster)
	optionsExec := execution.NewOptionsExecutor(tb.kiteClient, tb.logger.Logger, false)

	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	lastSeenDay := time.Now().In(loc).Format("2006-01-02")

	for {
		select {
		case <-tb.ctx.Done():
			return
		case <-ticker.C:
			nowIST := time.Now().In(loc)
			dayStr := nowIST.Format("2006-01-02")
			if dayStr != lastSeenDay {
				lastSeenDay = dayStr
				tb.oiMu.RLock()
				for _, eng := range tb.oiEngines {
					eng.ResetDailyState()
				}
				for _, mgr := range tb.oiBuyManagers {
					if mgr.GetActivePosition() == nil {
						mgr.ResetDailyState(dayStr)
					}
				}
				if tb.oiDeltaBuffer != nil {
					tb.oiDeltaBuffer.ResetDay("")
				}
				tb.oiMu.RUnlock()
			}

			if !data.IsTradingDay(nowIST) || !data.IsMarketOpen(nowIST) {
				continue
			}

			for _, spec := range data.GetAllSupportedIndices() {
				idxCfg := tb.GetIndexConfig(spec.Name)
				if idxCfg == nil || !idxCfg.OIIsActive {
					continue
				}

				tb.oiMu.RLock()
				eng := tb.oiEngines[spec.Name]
				mgr := tb.oiBuyManagers[spec.Name]
				tb.oiMu.RUnlock()
				if eng == nil || mgr == nil {
					continue
				}

				// Fetch latest spot LTP
				spotLTP := 0.0
				if tb.kiteClient != nil {
					spotKey := spec.SpotExchange + ":" + spec.Name
					if qMap, err := tb.kiteClient.GetQuote(spotKey); err == nil {
						if q, ok := qMap[spotKey]; ok && q.LastPrice > 0 {
							spotLTP = q.LastPrice
						}
					}
				}

				// 1. Execute any pending signal from previous 1m candle close
				if sig := eng.ConsumePendingSignal(); sig != nil {
					if ok, _ := mgr.CanOpenNewTrade(); ok && spotLTP > 0 {
						strikeMode := idxCfg.OIStrikeMode
						if strikeMode == "" {
							strikeMode = "1_ITM"
						}
						expType := idxCfg.ExpiryType
						if expType == "" {
							expType = "WEEKLY"
						}
						sel, err := strikeSelector.SelectATMOrITMStrike(
							spec.Name, spotLTP, sig.OptionType, strikeMode,
							expType, idxCfg.NextMonthDays, idxCfg.OIRollover0DTE, tb.kiteClient,
						)
						if err == nil && sel != nil && sel.SelectedLTP > 0 {
							qty := idxCfg.BaseLotSize
							if qty <= 0 {
								qty = spec.BaseLotSize
							}
							if idxCfg.LimitBufferPct > 0 {
								optionsExec.SetLimitBufferPct(idxCfg.LimitBufferPct)
							}
							ordID, fillPrice, ordErr := optionsExec.ExecuteOptionOrder(sel.OptionSymbol, "BUY", qty, sel.SelectedLTP, sel.Exchange, idxCfg.OIIsLive)
							if ordErr == nil {
								pos := mgr.OpenPosition(ordID, sel.OptionSymbol, sel.Exchange, sel.ExpiryDate, sig.OptionType, sig.SetupName, qty, spec.BaseLotSize, fillPrice, spotLTP, nowIST)
								if tb.db != nil && pos != nil {
									if tid, err := tb.db.CreateLiveTrade(tb.ctx, sel.OptionSymbol, "BUY", qty, fillPrice, nowIST, sel.ExpiryDate, "OPTIONS_OI_BREAKOUT"); err == nil {
										pos.TradeID = tid
									}
								}
								eng.SetInPosition(true)
								tb.logger.Info("[OI_BREAKOUT] Entered Option Buy", map[string]interface{}{
									"index":   spec.Name,
									"symbol":  sel.OptionSymbol,
									"setup":   sig.SetupName,
									"qty":     qty,
									"premium": fillPrice,
									"spot":    spotLTP,
									"live":    idxCfg.OIIsLive,
								})
							}
						}
					}
				}

				// 2. Monitor active position with Spot ±25-pt SL & Gann Square-of-9 trailing
				pos := mgr.GetActivePosition()
				if pos == nil {
					continue
				}
				optLTP := pos.LatestPremium
				if tb.kiteClient != nil {
					optKey := pos.Exchange + ":" + pos.OptionSymbol
					if qMap, err := tb.kiteClient.GetQuote(optKey); err == nil {
						if q, ok := qMap[optKey]; ok && q.LastPrice > 0 {
							optLTP = q.LastPrice
						}
					}
				}

				act, exitQty, reason := mgr.EvaluateTick(spotLTP, optLTP, nowIST)
				switch act {
				case "PARTIAL_BOOK_GANN":
					if exitQty > 0 {
						_, fillPx, err := optionsExec.ExecuteOptionOrder(pos.OptionSymbol, "SELL", exitQty, optLTP, pos.Exchange, idxCfg.OIIsLive)
						if err == nil && tb.db != nil {
							if pos.TradeID > 0 {
								if updated := mgr.GetActivePosition(); updated != nil {
									_ = tb.db.UpdateTradeQuantity(tb.ctx, pos.TradeID, updated.RemainingQty)
								}
							}
							pnl := (fillPx - pos.EntryPremium) * float64(exitQty)
							if tid, err := tb.db.CreateLiveTrade(tb.ctx, pos.OptionSymbol, "BUY", exitQty, pos.EntryPremium, pos.CreatedAt, pos.ExpiryDate, "OPTIONS_OI_BREAKOUT"); err == nil {
								if cErr := tb.db.CloseLiveTrade(tb.ctx, tid, fillPx, nowIST, pnl, "PARTIAL_GANN"); cErr != nil {
									tb.logger.Error("[OI_BREAKOUT] Failed to close partial trade in DB", map[string]interface{}{"error": cErr.Error()})
								}
							}
						}
					}
				case "EXIT_SPOT_SL", "EXIT_OPTION_SL", "EXIT_GANN_TARGET", "EXIT_TIME_STOP", "EXIT_EOD":
					if exitQty > 0 {
						_, fillPx, err := optionsExec.ExecuteOptionOrder(pos.OptionSymbol, "SELL", exitQty, optLTP, pos.Exchange, idxCfg.OIIsLive)
						if err == nil {
							pnl := mgr.ClosePosition(fillPx)
							eng.SetInPosition(false)
							if tb.db != nil && pos.TradeID > 0 {
								if cErr := tb.db.CloseLiveTrade(tb.ctx, pos.TradeID, fillPx, nowIST, pnl, act); cErr != nil {
									tb.logger.Error("[OI_BREAKOUT] Failed to close trade in DB", map[string]interface{}{"error": cErr.Error()})
								}
							}
							tb.logger.Info("[OI_BREAKOUT] Exited Option Position", map[string]interface{}{
								"index":  spec.Name,
								"symbol": pos.OptionSymbol,
								"action": act,
								"reason": reason,
								"pnl":    pnl,
							})
						}
					}
				}
			}
		}
	}
}

// handleOIOptionsState returns live state, active 100-pt box, Setup A/B progress, 3m ChangeInDifference,
// active position, and day-wise OPTIONS_OI_BREAKOUT trades for the ⚡ Options Trade -> OI Breakout tab.
func (tb *TradingBot) handleOIOptionsState(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	indexParam := strings.TrimSpace(r.URL.Query().Get("index"))
	if indexParam == "" {
		indexParam = "NIFTY 50"
	}
	spec, _ := data.ResolveIndexSpec(indexParam)
	dateStr := strings.TrimSpace(r.URL.Query().Get("date"))
	if dateStr == "" {
		dateStr = data.NowIST().Format("2006-01-02")
	}

	idxCfg := tb.GetIndexConfig(spec.Name)
	tb.oiMu.RLock()
	eng := tb.oiEngines[spec.Name]
	mgr := tb.oiBuyManagers[spec.Name]
	oiBuf := tb.oiDeltaBuffer
	tb.oiMu.RUnlock()

	var engSnap strategy.OIBreakoutStateSnapshot
	if eng != nil {
		engSnap = eng.GetStateSnapshot()
	}

	var activePos *risk.OptionsBuyingPosition
	tradesToday := 0
	dailyPnL := 0.0
	paperBal := 1000000.0
	if mgr != nil {
		activePos = mgr.GetActivePosition()
		tradesToday, dailyPnL, paperBal = mgr.GetStats()
	}

	var lowerOIDeltas, upperOIDeltas []data.StrikeOIDeltaBar
	if oiBuf != nil && engSnap.Initialized {
		now := data.NowIST()
		lowerOIDeltas = oiBuf.GetCompletedDeltas(spec.Name, engSnap.LowerStrike, now, 3)
		upperOIDeltas = oiBuf.GetCompletedDeltas(spec.Name, engSnap.UpperStrike, now, 3)
	}

	// Fetch day-wise OPTIONS_OI_BREAKOUT trades from DB
	type oiTradeRow struct {
		Symbol          string  `json:"symbol"`
		Side            string  `json:"side"`
		Quantity        int     `json:"quantity"`
		EntryPrice      float64 `json:"entry_price"`
		ExitPrice       float64 `json:"exit_price"`
		PnL             float64 `json:"pnl"`
		Reason          string  `json:"reason"`
		TimeHeldMinutes int     `json:"time_held_minutes"`
		CreatedAt       string  `json:"created_at"`
	}
	var trades []oiTradeRow
	wins := 0
	totalPnL := 0.0
	if tb.db != nil {
		if allTrades, err := tb.db.GetHistoricalTradesByDate(r.Context(), dateStr, ""); err == nil {
			for _, tr := range allTrades {
				if tr.Strategy != "OPTIONS_OI_BREAKOUT" {
					continue
				}
				if !strings.HasPrefix(strings.ToUpper(tr.Symbol), spec.CleanPrefix) {
					continue
				}
				if tr.PnL > 0 {
					wins++
				}
				totalPnL += tr.PnL
				trades = append(trades, oiTradeRow{
					Symbol:          tr.Symbol,
					Side:            tr.Side,
					Quantity:        tr.Quantity,
					EntryPrice:      tr.EntryPrice,
					ExitPrice:       tr.ExitPrice,
					PnL:             tr.PnL,
					Reason:          tr.Status,
					TimeHeldMinutes: tr.TimeHeldMinutes,
					CreatedAt:       func() string { if tr.Status == "LIVE" { return "LIVE" }; return data.NormalizeToIST(tr.ExitTime).Format("15:04:05") }(),
				})
			}
		}
	}

	winRate := 0.0
	if len(trades) > 0 {
		winRate = float64(wins) / float64(len(trades)) * 100.0
	}

	isActive := false
	isLive := false
	strikeMode := "1_ITM"
	if idxCfg != nil {
		isActive = idxCfg.OIIsActive
		isLive = idxCfg.OIIsLive
		if idxCfg.OIStrikeMode != "" {
			strikeMode = idxCfg.OIStrikeMode
		}
	}

	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"index_symbol":    spec.Name,
		"date":            dateStr,
		"is_active":       isActive,
		"is_live":         isLive,
		"strike_mode":     strikeMode,
		"engine_state":    engSnap,
		"active_position": activePos,
		"trades_today":    tradesToday,
		"daily_pnl":       dailyPnL,
		"paper_balance":   paperBal,
		"lower_oi_bars":   lowerOIDeltas,
		"upper_oi_bars":   upperOIDeltas,
		"trades":          trades,
		"total_trades":    len(trades),
		"total_pnl":       totalPnL,
		"win_rate":        fmt.Sprintf("%.2f", winRate),
	})
}
