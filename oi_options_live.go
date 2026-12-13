package main

import (
	"context"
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

	nowIST := data.NowIST()
	todayStr := nowIST.Format("2006-01-02")
	startOfDay := time.Date(nowIST.Year(), nowIST.Month(), nowIST.Day(), 0, 0, 0, 0, data.ISTLocation)

	for _, spec := range data.GetAllSupportedIndices() {
		idxCfg := tb.GetIndexConfig(spec.Name)
		engCfg, riskCfg := tb.buildOIOptionsConfigs(spec, idxCfg)
		eng := strategy.NewOIBreakoutEngine(engCfg)
		eng.SetAuditHandler(tb.recordOIAuditEvent)
		mgr := risk.NewOptionsBuyingManager(riskCfg, initBal)

		if tb.db != nil {
			tradesToday, _ := tb.db.GetOptionsTodayTradesCountByStrategy(tb.ctx, startOfDay, spec.CleanPrefix, "OPTIONS_OI_BREAKOUT")
			var recoveredPos *risk.OptionsBuyingPosition
			if tID, sym, qty, entryPrem, entryTime, expDate, err := tb.db.GetActiveOptionsTradeByStrategy(tb.ctx, spec.CleanPrefix, "OPTIONS_OI_BREAKOUT"); err == nil && tID > 0 {
				optType := "CE"
				if strings.Contains(sym, "PE") {
					optType = "PE"
				}
				exch := "NFO"
				if strings.HasPrefix(sym, "SENSEX") {
					exch = "BFO"
				}
				recoveredPos = &risk.OptionsBuyingPosition{
					TradeID:      tID,
					OrderID:      fmt.Sprintf("RECOVERED-%d", tID),
					IndexSymbol:  spec.Name,
					OptionSymbol: sym,
					Exchange:     exch,
					ExpiryDate:   expDate,
					OptionType:   optType,
					Quantity:     qty,
					RemainingQty: qty,
					LotSize:      spec.BaseLotSize,
					EntryPremium: entryPrem,
					CreatedAt:    data.NormalizeToIST(entryTime),
				}
				eng.SetInPosition(true)
			}
			mgr.RecoverFromDB(todayStr, tradesToday, recoveredPos)
			if prior1m, err := tb.db.GetLastNCandles("candles_1m", spec.SpotToken, 420); err == nil && len(prior1m) > 0 {
				eng.Seed1mCandles(prior1m)
			}
		}

		tb.oiEngines[spec.Name] = eng
		tb.oiBuyManagers[spec.Name] = mgr
	}
}

func (tb *TradingBot) buildOIOptionsConfigs(spec *data.IndexSpec, idxCfg *data.OptionsIndexConfig) (strategy.OIBreakoutConfig, risk.OptionsBuyingConfig) {
	engCfg := strategy.DefaultOIBreakoutConfig(spec.Name)
	riskCfg := risk.OptionsBuyingConfig{
		IndexSymbol:       spec.Name,
		BaseLotSize:       spec.BaseLotSize,
		SpotSLPoints:      30.0,
		MaxOptionSLPct:    30.0,
		MaxLossPerTrade:   1500.0,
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
		if o.OILastNewTradeTime != "" {
			engCfg.LastNewTradeTime = o.OILastNewTradeTime
		}
		engCfg.InvertOptionType = o.OIInvertOption
		if o.OIBaseLotSize > 0 {
			riskCfg.BaseLotSize = o.OIBaseLotSize
		}
		if o.OIMaxTradesPerDay > 0 {
			riskCfg.MaxTradesPerDay = o.OIMaxTradesPerDay
		}
		if o.OISpotSLPoints > 0 {
			riskCfg.SpotSLPoints = o.OISpotSLPoints
		}
		if o.OIMaxLossPerTrade > 0 {
			riskCfg.MaxLossPerTrade = o.OIMaxLossPerTrade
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
		if o.OIAutoSquareOffTime != "" {
			riskCfg.AutoSquareOffTime = o.OIAutoSquareOffTime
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
		if idxCfg.OITradeStartTime != "" {
			engCfg.TradeStartTime = idxCfg.OITradeStartTime
		}
		if idxCfg.OILastNewTradeTime != "" {
			engCfg.LastNewTradeTime = idxCfg.OILastNewTradeTime
		}
		engCfg.InvertOptionType = idxCfg.OIInvertOption
		if idxCfg.OIBaseLotSize > 0 {
			riskCfg.BaseLotSize = idxCfg.OIBaseLotSize
		}
		if idxCfg.OISpotSLPoints > 0 {
			riskCfg.SpotSLPoints = idxCfg.OISpotSLPoints
		}
		if idxCfg.OIMaxLossPerTrade > 0 {
			riskCfg.MaxLossPerTrade = idxCfg.OIMaxLossPerTrade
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
		if idxCfg.OIMaxTradesPerDay > 0 {
			riskCfg.MaxTradesPerDay = idxCfg.OIMaxTradesPerDay
		}
		if idxCfg.OIAutoSquareOffTime != "" {
			riskCfg.AutoSquareOffTime = idxCfg.OIAutoSquareOffTime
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
	mgr := tb.oiBuyManagers[spec.Name]
	oiBuf := tb.oiDeltaBuffer
	tb.oiMu.RUnlock()
	if eng == nil || oiBuf == nil {
		return
	}

	// Trail Gann SL on 1m candle close (CE closes above Gann level / PE closes below Gann level)
	if mgr != nil {
		if pos := mgr.GetActivePosition(); pos != nil && !pos.ExitFailed {
			optLTP := pos.LatestPremium
			if tb.kiteClient != nil {
				optKey := pos.Exchange + ":" + pos.OptionSymbol
				if qMap, err := tb.kiteClient.GetQuote(optKey); err == nil {
					if q, ok := qMap[optKey]; ok && q.LastPrice > 0 {
						optLTP = q.LastPrice
					}
				}
			}
			act, exitQty, reason := mgr.EvaluateOn1mCandleClose(candle, optLTP)
			if act != "NONE" {
				optionsExec := execution.NewOptionsExecutor(tb.kiteClient, tb.logger.Logger, false)
				optionsExec.SetStrategy("OPTIONS_OI_BREAKOUT")
				tb.handleOIBuyManagerAction(spec, idxCfg, mgr, eng, optionsExec, pos, act, exitQty, reason, candle.Close, optLTP, data.NowIST())
			}
		}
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
	optionsExec.SetStrategy("OPTIONS_OI_BREAKOUT")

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
					mgr.ResetDailyStateIfNewDay(dayStr)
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
					if ok, blockReason := mgr.CanOpenNewTrade(); ok && spotLTP > 0 {
						strikeMode := idxCfg.OIStrikeMode
						if strikeMode == "" {
							strikeMode = "1_ITM"
						}
						expType := idxCfg.OIExpiryType
						if expType == "" {
							expType = "WEEKLY"
						}
						nextMonthDays := idxCfg.OINextMonthDays
						if nextMonthDays <= 0 {
							nextMonthDays = 7
						}
						sel, err := strikeSelector.SelectATMOrITMStrike(
							spec.Name, spotLTP, sig.OptionType, strikeMode,
							expType, nextMonthDays, idxCfg.OIRollover0DTE, tb.kiteClient,
						)
						if err == nil && sel != nil && sel.SelectedLTP > 0 {
							qty := idxCfg.OIBaseLotSize
							if qty <= 0 && tb.cfg != nil && tb.cfg.Options.OIBaseLotSize > 0 {
								qty = tb.cfg.Options.OIBaseLotSize
							}
							if qty <= 0 {
								qty = spec.BaseLotSize
							}
							limitBuf := idxCfg.OILimitBufferPct
							if limitBuf <= 0 && tb.cfg != nil && tb.cfg.Options.OILimitBufferPct > 0 {
								limitBuf = tb.cfg.Options.OILimitBufferPct
							}
							if limitBuf > 0 {
								optionsExec.SetLimitBufferPct(limitBuf)
							}
							retries := idxCfg.OIMaxOrderRetries
							if retries <= 0 && tb.cfg != nil {
								retries = tb.cfg.Options.OIMaxOrderRetries
							}
							optionsExec.SetMaxOrderRetries(retries)

							ordID, fillPrice, ordErr := optionsExec.ExecuteOptionOrder(sel.OptionSymbol, "BUY", qty, sel.SelectedLTP, sel.Exchange, idxCfg.OIIsLive)
							if ordErr == nil {
								pos := mgr.OpenPosition(ordID, sel.OptionSymbol, sel.Exchange, sel.ExpiryDate, sig.OptionType, sig.SetupName, qty, spec.BaseLotSize, fillPrice, spotLTP, nowIST)
								if tb.db != nil && pos != nil {
									if tid, err := tb.db.CreateLiveTrade(tb.ctx, sel.OptionSymbol, "BUY", qty, fillPrice, nowIST, sel.ExpiryDate, "OPTIONS_OI_BREAKOUT"); err == nil {
										pos.TradeID = tid
									}
								}
								if idxCfg.OIIsLive && pos != nil && pos.OptionSL > 0 {
									if slOrdID, slErr := optionsExec.PlaceOptionBuySLOrder(sel.OptionSymbol, qty, pos.OptionSL, sel.Exchange, true); slErr == nil && slOrdID != "" {
										mgr.SetSLOrderID(slOrdID)
									} else if slErr != nil {
										tb.logger.Error("[OI_BREAKOUT] Failed to place protective broker SL order", map[string]interface{}{"symbol": sel.OptionSymbol, "error": slErr.Error()})
									}
								}
								eng.SetInPosition(true)
								tb.recordOIAuditEvent(strategy.OIBreakoutAuditEvent{
									EventTime:     nowIST,
									Symbol:        spec.Name,
									SetupName:     sig.SetupName,
									Decision:      "TRADE_EXECUTED",
									SpotPrice:     spotLTP,
									LowerStrike:   sig.LowerStrike,
									UpperStrike:   sig.UpperStrike,
									TargetStrike:  sig.TargetStrike,
									OISumOrSpike:  sig.OISumOrSpike,
									OILatestDelta: sig.OILatestDelta,
									Reason:        fmt.Sprintf("Executed BUY %s x %d @ ₹%.2f (Spot ₹%.2f | Live=%v | %s)", sel.OptionSymbol, qty, fillPrice, spotLTP, idxCfg.OIIsLive, sig.OIReason),
								})
								tb.logger.Info("[OI_BREAKOUT] Entered Option Buy", map[string]interface{}{
									"index":   spec.Name,
									"symbol":  sel.OptionSymbol,
									"setup":   sig.SetupName,
									"qty":     qty,
									"premium": fillPrice,
									"spot":    spotLTP,
									"live":    idxCfg.OIIsLive,
								})
							} else {
								tb.recordOIAuditEvent(strategy.OIBreakoutAuditEvent{
									EventTime:    nowIST,
									Symbol:       spec.Name,
									SetupName:    sig.SetupName,
									Decision:     "TRADE_BLOCKED",
									SpotPrice:    spotLTP,
									LowerStrike:  sig.LowerStrike,
									UpperStrike:  sig.UpperStrike,
									TargetStrike: sig.TargetStrike,
									Reason:       fmt.Sprintf("Entry order failed for %s: %v", sel.OptionSymbol, ordErr),
								})
								tb.logger.Error("[OI_BREAKOUT] Entry order failed after max retries", map[string]interface{}{
									"index":   spec.Name,
									"symbol":  sel.OptionSymbol,
									"retries": optionsExec.GetMaxOrderRetries(),
									"error":   ordErr.Error(),
								})
							}
						} else {
							tb.recordOIAuditEvent(strategy.OIBreakoutAuditEvent{
								EventTime:    nowIST,
								Symbol:       spec.Name,
								SetupName:    sig.SetupName,
								Decision:     "TRADE_BLOCKED",
								SpotPrice:    spotLTP,
								LowerStrike:  sig.LowerStrike,
								UpperStrike:  sig.UpperStrike,
								TargetStrike: sig.TargetStrike,
								Reason:       fmt.Sprintf("Strike selection failed (%s %s): %v", strikeMode, sig.OptionType, err),
							})
						}
					} else {
						if spotLTP <= 0 {
							blockReason = "Spot LTP unavailable (0)"
						}
						tb.recordOIAuditEvent(strategy.OIBreakoutAuditEvent{
							EventTime:    nowIST,
							Symbol:       spec.Name,
							SetupName:    sig.SetupName,
							Decision:     "TRADE_BLOCKED",
							SpotPrice:    spotLTP,
							LowerStrike:  sig.LowerStrike,
							UpperStrike:  sig.UpperStrike,
							TargetStrike: sig.TargetStrike,
							Reason:       fmt.Sprintf("Signal skipped at execution: %s", blockReason),
						})
					}
				}

				// 2. Monitor active position with Spot ±25-pt SL & Gann Square-of-9 trailing
				pos := mgr.GetActivePosition()
				if pos == nil || pos.ExitFailed {
					continue
				}
				retries := idxCfg.OIMaxOrderRetries
				if retries <= 0 && tb.cfg != nil {
					retries = tb.cfg.Options.OIMaxOrderRetries
				}
				optionsExec.SetMaxOrderRetries(retries)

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
				if act != "NONE" {
					tb.handleOIBuyManagerAction(spec, idxCfg, mgr, eng, optionsExec, pos, act, exitQty, reason, spotLTP, optLTP, nowIST)
				}
			}
		}
	}
}

func (tb *TradingBot) handleOIBuyManagerAction(
	spec *data.IndexSpec,
	idxCfg *data.OptionsIndexConfig,
	mgr *risk.OptionsBuyingManager,
	eng *strategy.OIBreakoutEngine,
	optionsExec *execution.OptionsExecutor,
	pos *risk.OptionsBuyingPosition,
	act string,
	exitQty int,
	reason string,
	spotLTP, optLTP float64,
	nowIST time.Time,
) {
	switch act {
	case "TRAIL_GANN":
		if idxCfg != nil && idxCfg.OIIsLive && pos.SLOrderID != "" {
			if updated := mgr.GetActivePosition(); updated != nil && updated.OptionSL > 0 {
				_ = optionsExec.CancelOptionOrder(pos.SLOrderID)
				if slOrdID, slErr := optionsExec.PlaceOptionBuySLOrder(pos.OptionSymbol, updated.RemainingQty, updated.OptionSL, pos.Exchange, true); slErr == nil && slOrdID != "" {
					mgr.SetSLOrderID(slOrdID)
				}
			}
		}
		var loSt, hiSt float64
		if eng != nil {
			s := eng.GetStateSnapshot()
			loSt, hiSt = s.LowerStrike, s.UpperStrike
		}
		tb.recordOIAuditEvent(strategy.OIBreakoutAuditEvent{
			EventTime:   nowIST,
			Symbol:      spec.Name,
			SetupName:   pos.SetupName,
			Decision:    "TRAIL_GANN",
			SpotPrice:   spotLTP,
			LowerStrike: loSt,
			UpperStrike: hiSt,
			Reason:      reason,
		})
	case "PARTIAL_BOOK_GANN":
		if exitQty > 0 {
			if idxCfg != nil && idxCfg.OIIsLive && pos.SLOrderID != "" {
				_ = optionsExec.CancelOptionOrder(pos.SLOrderID)
				mgr.SetSLOrderID("")
			}
			_, fillPx, err := optionsExec.ExecuteOptionOrder(pos.OptionSymbol, "SELL", exitQty, optLTP, pos.Exchange, idxCfg != nil && idxCfg.OIIsLive)
			if err == nil && tb.db != nil {
				if pos.TradeID > 0 {
					if updated := mgr.GetActivePosition(); updated != nil {
						_ = tb.db.UpdateTradeQuantity(tb.ctx, pos.TradeID, updated.RemainingQty)
						if idxCfg != nil && idxCfg.OIIsLive && updated.OptionSL > 0 {
							if slOrdID, slErr := optionsExec.PlaceOptionBuySLOrder(pos.OptionSymbol, updated.RemainingQty, updated.OptionSL, pos.Exchange, true); slErr == nil && slOrdID != "" {
								mgr.SetSLOrderID(slOrdID)
							}
						}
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
			alreadyClosedByBrokerSL := false
			fillPx := optLTP
			isLive := idxCfg != nil && idxCfg.OIIsLive
			if isLive && pos.SLOrderID != "" && tb.kiteClient != nil {
				if hist, hErr := tb.kiteClient.GetOrderHistory(pos.SLOrderID); hErr == nil && len(hist) > 0 {
					latest := hist[len(hist)-1]
					if strings.ToUpper(latest.Status) == "COMPLETE" {
						alreadyClosedByBrokerSL = true
						if latest.AveragePrice > 0 {
							fillPx = latest.AveragePrice
						}
					}
				}
				if !alreadyClosedByBrokerSL {
					_ = optionsExec.CancelOptionOrder(pos.SLOrderID)
				}
			}
			var err error
			if !alreadyClosedByBrokerSL {
				_, fillPx, err = optionsExec.ExecuteOptionOrder(pos.OptionSymbol, "SELL", exitQty, optLTP, pos.Exchange, isLive)
			}
			if err == nil {
				pnl := mgr.ClosePosition(fillPx)
				if eng != nil {
					eng.SetInPosition(false)
				}
				if tb.db != nil && pos.TradeID > 0 {
					if cErr := tb.db.CloseLiveTrade(tb.ctx, pos.TradeID, fillPx, nowIST, pnl, act); cErr != nil {
						tb.logger.Error("[OI_BREAKOUT] Failed to close trade in DB", map[string]interface{}{"error": cErr.Error()})
					}
				}
				var loSt, hiSt float64
				if eng != nil {
					s := eng.GetStateSnapshot()
					loSt, hiSt = s.LowerStrike, s.UpperStrike
				}
				tb.recordOIAuditEvent(strategy.OIBreakoutAuditEvent{
					EventTime:   nowIST,
					Symbol:      spec.Name,
					SetupName:   pos.SetupName,
					Decision:    "TRADE_EXITED",
					SpotPrice:   spotLTP,
					LowerStrike: loSt,
					UpperStrike: hiSt,
					Reason:      fmt.Sprintf("Exited %s @ ₹%.2f | PnL ₹%.2f | Action=%s (%s)", pos.OptionSymbol, fillPx, pnl, act, reason),
				})
				tb.logger.Info("[OI_BREAKOUT] Exited Option Position", map[string]interface{}{
					"index":  spec.Name,
					"symbol": pos.OptionSymbol,
					"action": act,
					"reason": reason,
					"pnl":    pnl,
				})
			} else {
				mgr.MarkExitFailed(true)
				tb.logger.Error("[OI_BREAKOUT] Exit order failed after max retries; halting auto-retry for position", map[string]interface{}{
					"index":   spec.Name,
					"symbol":  pos.OptionSymbol,
					"action":  act,
					"retries": optionsExec.GetMaxOrderRetries(),
					"error":   err.Error(),
				})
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

	var lowerOIDeltas, upperOIDeltas, threeStrikeDeltas []data.StrikeOIDeltaBar
	if oiBuf != nil && engSnap.Initialized {
		now := data.NowIST()
		lowerOIDeltas = oiBuf.GetCompletedDeltas(spec.Name, engSnap.LowerStrike, now, 3)
		upperOIDeltas = oiBuf.GetCompletedDeltas(spec.Name, engSnap.UpperStrike, now, 3)
		threeStrikeDeltas = oiBuf.GetThreeStrikeCompletedDeltas(spec.Name, engSnap.LowerStrike, engSnap.UpperStrike, 0, now, 3)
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
		"lower_oi_bars":        lowerOIDeltas,
		"upper_oi_bars":        upperOIDeltas,
		"three_strike_oi_bars": threeStrikeDeltas,
		"trades":          trades,
		"total_trades":    len(trades),
		"total_pnl":       totalPnL,
		"win_rate":        fmt.Sprintf("%.2f", winRate),
	})
}

// recordOIAuditEvent persists an OI Breakout engine or execution decision asynchronously.
func (tb *TradingBot) recordOIAuditEvent(ev strategy.OIBreakoutAuditEvent) {
	if tb == nil || tb.db == nil {
		return
	}
	baseCtx := tb.ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	go func(e strategy.OIBreakoutAuditEvent) {
		ctx, cancel := context.WithTimeout(baseCtx, 3*time.Second)
		defer cancel()
		_ = tb.db.InsertOIBreakoutAuditLog(ctx, &data.OIBreakoutAuditLog{
			TradeDate:     data.NormalizeToIST(e.EventTime).Format("2006-01-02"),
			EventTime:     e.EventTime,
			Symbol:        e.Symbol,
			SetupName:     e.SetupName,
			Decision:      e.Decision,
			SpotPrice:     e.SpotPrice,
			LowerStrike:   e.LowerStrike,
			UpperStrike:   e.UpperStrike,
			TargetStrike:  e.TargetStrike,
			OISumOrSpike:  e.OISumOrSpike,
			OILatestDelta: e.OILatestDelta,
			OIThreshold:   e.OIThreshold,
			Reason:        e.Reason,
		})
	}(ev)
}

// handleOIOptionsAudit returns full OI Breakout (1m/3m) decision audit logs (taken, OI-rejected, aborted, executed, exited).
func (tb *TradingBot) handleOIOptionsAudit(w http.ResponseWriter, r *http.Request) {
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
	setupFilter := strings.TrimSpace(r.URL.Query().Get("setup"))
	decisionFilter := strings.TrimSpace(r.URL.Query().Get("decision"))

	var events []data.OIBreakoutAuditLog
	if tb.db != nil {
		if rows, err := tb.db.GetOIBreakoutAuditLogs(r.Context(), dateStr, spec.Name, setupFilter, decisionFilter, 250); err == nil {
			events = rows
		}
	}

	// Fallback to in-memory ring buffer if DB has no rows for today yet
	if len(events) == 0 && dateStr == data.NowIST().Format("2006-01-02") {
		tb.oiMu.RLock()
		eng := tb.oiEngines[spec.Name]
		tb.oiMu.RUnlock()
		if eng != nil {
			mem := eng.GetRecentAuditEvents()
			for i := len(mem) - 1; i >= 0; i-- {
				e := mem[i]
				if setupFilter != "" && e.SetupName != setupFilter {
					continue
				}
				if decisionFilter != "" && e.Decision != decisionFilter {
					continue
				}
				evIST := data.NormalizeToIST(e.EventTime)
				events = append(events, data.OIBreakoutAuditLog{
					TradeDate:     evIST.Format("2006-01-02"),
					EventTime:     evIST,
					EventTimeIST:  evIST.Format("15:04:05"),
					Symbol:        e.Symbol,
					SetupName:     e.SetupName,
					Decision:      e.Decision,
					SpotPrice:     e.SpotPrice,
					LowerStrike:   e.LowerStrike,
					UpperStrike:   e.UpperStrike,
					TargetStrike:  e.TargetStrike,
					OISumOrSpike:  e.OISumOrSpike,
					OILatestDelta: e.OILatestDelta,
					OIThreshold:   e.OIThreshold,
					Reason:        e.Reason,
				})
			}
		}
	}

	counts := map[string]int{
		"SIGNAL_TAKEN":      0,
		"SKIPPED_OI_FILTER": 0,
		"STATE_TRANSITION":  0,
		"TRADE_EXECUTED":    0,
		"TRADE_BLOCKED":     0,
		"TRADE_EXITED":      0,
		"SKIPPED_GUARD":     0,
	}
	for _, ev := range events {
		counts[ev.Decision]++
	}

	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"index_symbol": spec.Name,
		"date":         dateStr,
		"counts":       counts,
		"events":       events,
	})
}
