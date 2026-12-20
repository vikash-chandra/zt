package strategy

import (
	"fmt"
	"math"
	"sort"
	"sync"
	"time"

	"zerodha-trading/data"

	"go.uber.org/zap"
)

// VandeBharatEngine implements the refined Previous Day High/Low Breakout strategy
type VandeBharatEngine struct {
	logger               *zap.Logger
	mu                   sync.RWMutex
	pdHighs              map[string]float64
	pdLows               map[string]float64
	pdCloses             map[string]float64 // Yesterday's Close Price
	masterCandles        map[string]*data.Candle
	secondCandles        map[string]*data.Candle // 2nd candle of day (09:20 AM IST) for SL anchor (Rule 1 & 2)
	confirmationCandles  map[string]*data.Candle // Confirmation candle if Candle 2 broke Master High/Low (Rule 1)
	breakoutTriggerLevel map[string]float64      // Level to break: Candle 2 High (Rule 1) or Master High (Rule 2)
	slAnchorPrices       map[string]float64      // SL Anchor price: Candle 2 Low for BUY, Candle 2 High for SELL
	firstCandles         map[string]*data.Candle // 1st candle of day (09:15 AM IST)
	triggeredTrades      map[string]bool
	rearmAfterTime       map[string]time.Time
	rearmedFromCancel    map[string]bool
	rollingCandles       map[string][]data.Candle
	masterMaxPct         float64 // Master Candle Max Range (%) - also bounds entry price move from PDH/PDL
	slMinPct             float64 // 2nd Candle (SL) Min Range (%)
	slMaxPct             float64 // 2nd Candle (SL) Max Range (%)
	masterMaxWickPct     float64
	minGapPct            float64 // Min opening gap % from Yesterday's Close (default: 0% or configured)
	tradeEndTime         string  // Entry cutoff time (default: "11:00:00")
	breakoutBufferTicks  int     // Breakout buffer in ticks (default: 1 tick = ₹0.05)
	MinCandlesToIgnore   int
	candleTimeFrame      string
	tracer               *EventTracer
}

// NewVandeBharatEngine creates a new instance of VandeBharatEngine
func NewVandeBharatEngine(logger *zap.Logger, masterMaxPct, slMinPct, slMaxPct, masterMaxWickPct, minGapPct float64) *VandeBharatEngine {
	if minGapPct < 0 {
		minGapPct = 0.0
	}
	if slMinPct <= 0 {
		slMinPct = 0.05
	}
	if slMaxPct <= 0 {
		slMaxPct = 1.0
	}
	if masterMaxPct <= 0 {
		masterMaxPct = 3.0
	}
	if masterMaxWickPct <= 0 {
		masterMaxWickPct = 60.0
	}
	return &VandeBharatEngine{
		logger:               logger,
		pdHighs:              make(map[string]float64),
		pdLows:               make(map[string]float64),
		pdCloses:             make(map[string]float64),
		masterCandles:        make(map[string]*data.Candle),
		secondCandles:        make(map[string]*data.Candle),
		confirmationCandles:  make(map[string]*data.Candle),
		breakoutTriggerLevel: make(map[string]float64),
		slAnchorPrices:       make(map[string]float64),
		firstCandles:         make(map[string]*data.Candle),
		triggeredTrades:      make(map[string]bool),
		rearmAfterTime:       make(map[string]time.Time),
		rearmedFromCancel:    make(map[string]bool),
		rollingCandles:       make(map[string][]data.Candle),
		masterMaxPct:         masterMaxPct,
		slMinPct:             slMinPct,
		slMaxPct:             slMaxPct,
		masterMaxWickPct:     masterMaxWickPct,
		minGapPct:            minGapPct,
		tradeEndTime:         "11:00:00",
		breakoutBufferTicks:  1,
		MinCandlesToIgnore:   0,
		candleTimeFrame:      "5m",
	}
}

// Name returns the strategy name
func (e *VandeBharatEngine) Name() string {
	return "VANDE_BHARAT"
}

// TradeEndTime returns the configured trade entry cutoff time (IST)
func (e *VandeBharatEngine) TradeEndTime() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.tradeEndTime == "" {
		return "11:00:00"
	}
	return e.tradeEndTime
}

// SetTradeEndTime updates the trade entry cutoff time (IST)
func (e *VandeBharatEngine) SetTradeEndTime(t string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if t != "" {
		e.tradeEndTime = data.NormalizeTimeHHMMSS(t)
	}
}

// BreakoutBufferTicks returns the configured minimum breakout buffer in ticks
func (e *VandeBharatEngine) BreakoutBufferTicks() int {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.breakoutBufferTicks
}

// SetBreakoutBufferTicks updates the minimum breakout buffer in ticks
func (e *VandeBharatEngine) SetBreakoutBufferTicks(ticks int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if ticks >= 0 {
		e.breakoutBufferTicks = ticks
	}
}

// SetEventTracer attaches an EventTracer for real-time lifecycle telemetry
func (e *VandeBharatEngine) SetEventTracer(tracer *EventTracer) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.tracer = tracer
}

func (e *VandeBharatEngine) emitEvent(symbol, stage, severity, direction, title, reason string, candle *data.Candle, trigger, sl, tgt float64, details map[string]interface{}) {
	if e.tracer == nil {
		return
	}
	var candleTime *time.Time
	var cOpen, cHigh, cLow, cClose float64
	var cVol int64
	if candle != nil {
		ct := data.NormalizeToIST(candle.Time)
		candleTime = &ct
		cOpen = candle.Open
		cHigh = candle.High
		cLow = candle.Low
		cClose = candle.Close
		cVol = candle.Volume
	}
	e.tracer.Emit(&data.StrategyEvent{
		EventTime:    time.Now().In(data.ISTLocation),
		Symbol:       symbol,
		Strategy:     e.Name(),
		Stage:        stage,
		Severity:     severity,
		Direction:    direction,
		Title:        title,
		Reason:       reason,
		TriggerPrice: trigger,
		SLPrice:      sl,
		TargetPrice:  tgt,
		CandleTime:   candleTime,
		CandleOpen:   cOpen,
		CandleHigh:   cHigh,
		CandleLow:    cLow,
		CandleClose:  cClose,
		CandleVolume: cVol,
		Details:      details,
	})
}

// CandleTimeFrame returns the configured candle interval (e.g. "1m", "5m")
func (e *VandeBharatEngine) CandleTimeFrame() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.candleTimeFrame == "" {
		return "5m"
	}
	return e.candleTimeFrame
}

// SetCandleTimeFrame sets the strategy candle interval (e.g. "1m", "5m")
func (e *VandeBharatEngine) SetCandleTimeFrame(tf string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if tf == "" {
		tf = "5m"
	}
	e.candleTimeFrame = tf
	e.logger.Info("Updated strategy candle timeframe",
		zap.String("strategy", "VANDE_BHARAT"),
		zap.String("timeframe", tf),
	)
}

// MasterMaxPct returns the configured master candle max percentage
func (e *VandeBharatEngine) MasterMaxPct() float64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.masterMaxPct
}

// SLMinPct returns the configured SL minimum percentage
func (e *VandeBharatEngine) SLMinPct() float64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.slMinPct
}

// SLMaxPct returns the configured SL maximum percentage
func (e *VandeBharatEngine) SLMaxPct() float64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.slMaxPct
}

// MasterMaxWickPct returns the configured master candle max wick percentage
func (e *VandeBharatEngine) MasterMaxWickPct() float64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.masterMaxWickPct
}

// MinGapPct returns the configured minimum gap percentage
func (e *VandeBharatEngine) MinGapPct() float64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.minGapPct
}

// UpdateRules dynamically updates the strategy rule thresholds in memory
func (e *VandeBharatEngine) UpdateRules(masterMaxPct, slMinPct, slMaxPct, masterMaxWickPct, minGapPct float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if masterMaxPct > 0 {
		e.masterMaxPct = masterMaxPct
	}
	if slMinPct > 0 {
		e.slMinPct = slMinPct
	}
	if slMaxPct > 0 {
		e.slMaxPct = slMaxPct
	}
	if masterMaxWickPct > 0 {
		e.masterMaxWickPct = masterMaxWickPct
	}
	if minGapPct >= 0 {
		e.minGapPct = minGapPct
	}
	e.logger.Info("Vande Bharat strategy rules dynamically updated",
		zap.Float64("master_max_pct", e.masterMaxPct),
		zap.Float64("sl_min_pct", e.slMinPct),
		zap.Float64("sl_max_pct", e.slMaxPct),
		zap.Float64("master_max_wick_pct", e.masterMaxWickPct),
		zap.Float64("min_gap_pct", e.minGapPct),
	)
}

// SetPreviousDayHighLow binds the reference PDH and PDL levels for a symbol
func (e *VandeBharatEngine) SetPreviousDayHighLow(symbol string, high float64, low float64) {
	e.SetPreviousDayLevels(symbol, high, low, (high+low)/2.0)
}

// SetPreviousDayLevels binds the reference PDH, PDL, and Yesterday's Close price for a symbol
func (e *VandeBharatEngine) SetPreviousDayLevels(symbol string, high float64, low float64, closeVal float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.pdHighs[symbol] = high
	e.pdLows[symbol] = low
	if closeVal > 0 {
		e.pdCloses[symbol] = closeVal
	} else {
		e.pdCloses[symbol] = (high + low) / 2.0
	}
	e.logger.Info("Vande Bharat reference levels configured",
		zap.String("symbol", symbol),
		zap.Float64("pdh", high),
		zap.Float64("pdl", low),
		zap.Float64("pd_close", e.pdCloses[symbol]),
	)
}

// OnCandleClose processes incoming completed candles to detect Master & SL Anchor/Confirmation candles
func (e *VandeBharatEngine) OnCandleClose(candle *data.Candle, symbol string) {
	if candle == nil {
		return
	}
	candleTimeIST := data.NormalizeToIST(candle.Time)
	marketStart := time.Date(candleTimeIST.Year(), candleTimeIST.Month(), candleTimeIST.Day(), 9, 15, 0, 0, data.ISTLocation)
	if candleTimeIST.Before(marketStart) {
		return // Discard pre-market candles before 09:15 AM IST
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	// Trade Cutoff Guard: If candle is at or after tradeEndTime, invalidate pending setups and reject new setups
	if e.tradeEndTime != "" {
		endH, endM, endS, errTime := data.ParseTimeHMS(e.tradeEndTime)
		if errTime == nil {
			endBoundary := time.Date(candleTimeIST.Year(), candleTimeIST.Month(), candleTimeIST.Day(), endH, endM, endS, 0, data.ISTLocation)
			if !candleTimeIST.Before(endBoundary) {
				if e.masterCandles[symbol] != nil {
					dir := "BUY"
					if e.masterCandles[symbol].Close < e.pdLows[symbol] {
						dir = "SELL"
					}
					e.emitEvent(symbol, "SETUP_EXPIRED", "WARNING", dir,
						"Vande Bharat Cutoff Expired",
						fmt.Sprintf("Entry cutoff time %s IST reached without trade execution", e.tradeEndTime),
						candle, 0, 0, 0,
						map[string]interface{}{"cutoff_time": e.tradeEndTime},
					)
				}
				e.masterCandles[symbol] = nil
				e.secondCandles[symbol] = nil
				e.confirmationCandles[symbol] = nil
				delete(e.breakoutTriggerLevel, symbol)
				delete(e.slAnchorPrices, symbol)
				return
			}
		}
	}

	// Deduplicate / update candle in rollingCandles
	candleCopy := *candle
	candleCopy.Time = candleTimeIST

	existingIdx := -1
	for idx, c := range e.rollingCandles[symbol] {
		if data.NormalizeToIST(c.Time).Equal(candleTimeIST) {
			existingIdx = idx
			break
		}
	}

	if existingIdx != -1 {
		// Update existing candle in place with latest OHLCV
		e.rollingCandles[symbol][existingIdx] = candleCopy
		// If 1st candle, update firstCandles / masterCandles if formed
		if existingIdx == 0 && e.firstCandles[symbol] != nil {
			cCopy := candleCopy
			e.firstCandles[symbol] = &cCopy
			if e.masterCandles[symbol] != nil && data.NormalizeToIST(e.masterCandles[symbol].Time).Equal(candleTimeIST) {
				mCopy := candleCopy
				e.masterCandles[symbol] = &mCopy
			}
		}
		return // Do not re-advance state machine for already processed candle
	}

	e.rollingCandles[symbol] = append(e.rollingCandles[symbol], candleCopy)
	sort.SliceStable(e.rollingCandles[symbol], func(i, j int) bool {
		return e.rollingCandles[symbol][i].Time.Before(e.rollingCandles[symbol][j].Time)
	})
	candles := e.rollingCandles[symbol]
	candleCount := len(candles)

	pdh, okHigh := e.pdHighs[symbol]
	pdl, okLow := e.pdLows[symbol]
	if !okHigh || !okLow || pdh <= 0 || pdl <= 0 {
		return // Reference levels not set for this symbol
	}

	// 1. Record 1st candle of the day (09:15 AM IST only) - Master Candle
	if candleTimeIST.Hour() == 9 && candleTimeIST.Minute() == 15 && e.firstCandles[symbol] == nil {
		cCopy := *candle
		e.firstCandles[symbol] = &cCopy

		pdClose := e.pdCloses[symbol]
		if pdClose <= 0 {
			pdClose = (pdh + pdl) / 2.0
		}

		// Opening gap calculation relative to Yesterday's Close Price (pdClose)
		gapBuyPct := ((candle.Open - pdClose) / pdClose) * 100.0
		gapSellPct := ((pdClose - candle.Open) / pdClose) * 100.0

		hasValidBuyGap := e.minGapPct <= 0 || gapBuyPct >= e.minGapPct
		hasValidSellGap := e.minGapPct <= 0 || gapSellPct >= e.minGapPct

		isMasterBuy := candle.Close > pdh && candle.Close > candle.Open && hasValidBuyGap
		isMasterSell := candle.Close < pdl && candle.Close < candle.Open && hasValidSellGap

		if isMasterBuy || isMasterSell {
			candleRange := candle.High - candle.Low
			bodySize := math.Abs(candle.Close - candle.Open)
			wickSize := candleRange - bodySize

			allowedRange := (e.masterMaxPct / 100.0) * candle.Close

			maxWickRatio := e.masterMaxWickPct / 100.0
			if maxWickRatio <= 0 {
				maxWickRatio = 0.60
			}
			validWick := candleRange > 0 && (wickSize/candleRange) <= maxWickRatio+1e-5

			if candleRange <= allowedRange && validWick {
				cCopyMaster := *candle
				e.masterCandles[symbol] = &cCopyMaster
				direction := "BUY"
				refLevel := pdh
				gapUsed := gapBuyPct
				if isMasterSell {
					direction = "SELL"
					refLevel = pdl
					gapUsed = gapSellPct
				}
				e.logger.Info("Established Master Candle (1st candle 09:15 AM, VANDE_BHARAT)",
					zap.String("symbol", symbol),
					zap.String("direction", direction),
					zap.Float64("open", candle.Open),
					zap.Float64("close", candle.Close),
					zap.Float64("ref_level", refLevel),
					zap.Float64("pd_close", pdClose),
					zap.Float64("gap_pct", gapUsed),
					zap.Float64("range_pct", (candleRange/candle.Close)*100.0),
					zap.Float64("wick_pct", (wickSize/candleRange)*100.0),
				)
				e.emitEvent(symbol, "MASTER_FORMED", "SUCCESS", direction,
					fmt.Sprintf("Vande Bharat %s Master Formed [09:15]", direction),
					fmt.Sprintf("1st Candle 09:15 qualified. Range %.2f%% (<=%.2f%%), Gap %.2f%%. Awaiting confirmation.", (candleRange/candle.Close)*100.0, e.masterMaxPct, gapUsed),
					candle, candle.High, candle.Low, 0,
					map[string]interface{}{
						"range_pct": (candleRange / candle.Close) * 100.0,
						"gap_pct":   gapUsed,
						"wick_pct":  (wickSize / candleRange) * 100.0,
						"ref_level": refLevel,
						"pd_close":  pdClose,
					},
				)
			} else {
				e.logger.Warn("1st Candle (09:15 AM) failed Master criteria (range or max wick rule), no Master set today",
					zap.String("symbol", symbol),
					zap.Float64("range_pct", (candleRange/candle.Close)*100.0),
					zap.Float64("wick_pct", (wickSize/candleRange)*100.0),
				)
				e.emitEvent(symbol, "MASTER_REJECTED", "WARNING", "NEUTRAL",
					"Vande Bharat Master Candidate Rejected: Range/Wick Rule",
					fmt.Sprintf("1st candle range %.2f%% (max %.2f%%) or wick %.2f%% (max %.2f%%) violated criteria", (candleRange/candle.Close)*100.0, e.masterMaxPct, (wickSize/candleRange)*100.0, e.masterMaxWickPct),
					candle, 0, 0, 0,
					map[string]interface{}{
						"range_pct":     (candleRange / candle.Close) * 100.0,
						"max_range_pct": e.masterMaxPct,
						"wick_pct":      (wickSize / candleRange) * 100.0,
						"max_wick_pct":  e.masterMaxWickPct,
					},
				)
			}
		} else {
			if candle.Close > pdh && e.minGapPct > 0 && gapBuyPct < e.minGapPct {
				e.logger.Warn("1st Candle (09:15 AM) failed BUY gap-up criteria from Yesterday's Close",
					zap.String("symbol", symbol),
					zap.Float64("open", candle.Open),
					zap.Float64("pd_close", pdClose),
					zap.Float64("pdh", pdh),
					zap.Float64("gap_pct", gapBuyPct),
					zap.Float64("min_gap_pct", e.minGapPct),
				)
				e.emitEvent(symbol, "MASTER_REJECTED", "WARNING", "BUY",
					"Vande Bharat Master Rejected: Gap-Up Insufficient",
					fmt.Sprintf("Gap %.2f%% < min required %.2f%% from Yesterday's Close", gapBuyPct, e.minGapPct),
					candle, 0, 0, 0,
					map[string]interface{}{"gap_pct": gapBuyPct, "min_gap_pct": e.minGapPct, "pd_close": pdClose},
				)
			} else if candle.Close < pdl && e.minGapPct > 0 && gapSellPct < e.minGapPct {
				e.logger.Warn("1st Candle (09:15 AM) failed SELL gap-down criteria from Yesterday's Close",
					zap.String("symbol", symbol),
					zap.Float64("open", candle.Open),
					zap.Float64("pd_close", pdClose),
					zap.Float64("pdl", pdl),
					zap.Float64("gap_pct", gapSellPct),
					zap.Float64("min_gap_pct", e.minGapPct),
				)
				e.emitEvent(symbol, "MASTER_REJECTED", "WARNING", "SELL",
					"Vande Bharat Master Rejected: Gap-Down Insufficient",
					fmt.Sprintf("Gap %.2f%% < min required %.2f%% from Yesterday's Close", gapSellPct, e.minGapPct),
					candle, 0, 0, 0,
					map[string]interface{}{"gap_pct": gapSellPct, "min_gap_pct": e.minGapPct, "pd_close": pdClose},
				)
			} else if candle.Close > pdh && candle.Close <= candle.Open {
				e.logger.Warn("1st Candle (09:15 AM) closed above PDH but was not GREEN",
					zap.String("symbol", symbol),
					zap.Float64("open", candle.Open),
					zap.Float64("close", candle.Close),
					zap.Float64("pdh", pdh),
				)
				e.emitEvent(symbol, "MASTER_REJECTED", "WARNING", "BUY",
					"Vande Bharat Master Rejected: Candle Not Green",
					fmt.Sprintf("1st Candle closed above PDH (₹%.2f) but closed RED/DOJI (Open: ₹%.2f, Close: ₹%.2f)", pdh, candle.Open, candle.Close),
					candle, 0, 0, 0,
					map[string]interface{}{"open": candle.Open, "close": candle.Close, "pdh": pdh},
				)
			} else if candle.Close < pdl && candle.Close >= candle.Open {
				e.logger.Warn("1st Candle (09:15 AM) closed below PDL but was not RED",
					zap.String("symbol", symbol),
					zap.Float64("open", candle.Open),
					zap.Float64("close", candle.Close),
					zap.Float64("pdl", pdl),
				)
				e.emitEvent(symbol, "MASTER_REJECTED", "WARNING", "SELL",
					"Vande Bharat Master Rejected: Candle Not Red",
					fmt.Sprintf("1st Candle closed below PDL (₹%.2f) but closed GREEN/DOJI (Open: ₹%.2f, Close: ₹%.2f)", pdl, candle.Open, candle.Close),
					candle, 0, 0, 0,
					map[string]interface{}{"open": candle.Open, "close": candle.Close, "pdl": pdl},
				)
			}
		}
		return
	}

	// 2. Record 2nd candle of the day (09:20 AM IST) - SL Anchor & Confirmation Setup
	if candleCount == 2 && e.masterCandles[symbol] != nil {
		master := e.masterCandles[symbol]
		isBuySetup := master.Close > pdh

		secondRange := candle.High - candle.Low
		secondRangePct := (secondRange / candle.Close) * 100.0

		minSL := e.slMinPct
		if data.NormalizeCandleTimeframe(e.candleTimeFrame) == "1m" {
			if minSL <= 0 || minSL >= 0.30 {
				minSL = 0.05
			}
		} else {
			if minSL <= 0 {
				minSL = 0.50
			}
		}
		maxSL := e.slMaxPct
		if maxSL <= 0 {
			maxSL = 1.0
		}

		if secondRangePct < minSL || secondRangePct > maxSL {
			e.logger.Warn("2nd Candle failed SL range criteria (too wide or too narrow), setup invalidated",
				zap.String("symbol", symbol),
				zap.Float64("range_pct", secondRangePct),
				zap.Float64("min_sl_pct", minSL),
				zap.Float64("max_sl_pct", maxSL),
			)
			e.masterCandles[symbol] = nil
			return
		}

		// Store 2nd candle as SL Anchor
		cCopySecond := *candle
		e.secondCandles[symbol] = &cCopySecond

		if isBuySetup {
			// Invalidation: 2nd candle breached Master Low
			if candle.Low < master.Low {
				e.logger.Warn("2nd candle breached Master Low, BUY setup invalidated",
					zap.String("symbol", symbol),
					zap.Float64("master_low", master.Low),
					zap.Float64("candle_low", candle.Low),
				)
				e.masterCandles[symbol] = nil
				e.secondCandles[symbol] = nil
				return
			}

			// SL Anchor is locked to Candle 2 Low
			e.slAnchorPrices[symbol] = candle.Low

			// Rule 1: Candle 2 breaks Master High -> Candidate Confirmation Candle
			if candle.High > master.High {
				// Color Guard: Confirmation Candle must close GREEN (Close > Open) and strictly above Master Low!
				if candle.Close <= master.Low || candle.Close <= candle.Open {
					e.logger.Info("Invalidated VANDE_BHARAT BUY setup: Candle 2 broke Master High but closed RED/DOJI (Shooting Star Rejection)",
						zap.String("symbol", symbol),
						zap.Float64("open", candle.Open),
						zap.Float64("close", candle.Close),
						zap.Float64("master_high", master.High),
					)
					e.masterCandles[symbol] = nil
					e.secondCandles[symbol] = nil
					delete(e.breakoutTriggerLevel, symbol)
					delete(e.slAnchorPrices, symbol)
					return
				}

				cCopyConfirm := *candle
				e.confirmationCandles[symbol] = &cCopyConfirm
				e.breakoutTriggerLevel[symbol] = candle.High
				e.logger.Info("Rule 1: Candle 2 broke Master High & closed GREEN -> Confirmation Candle set (Trigger @ Candle 2 High)",
					zap.String("symbol", symbol),
					zap.Float64("confirmation_high", candle.High),
					zap.Float64("sl_anchor_low", candle.Low),
					zap.Float64("master_high", master.High),
				)
			} else {
				// Rule 2: Candle 2 did NOT break Master High -> Trigger @ Master High directly
				e.confirmationCandles[symbol] = nil
				e.breakoutTriggerLevel[symbol] = master.High
				e.logger.Info("Rule 2: Candle 2 inside Master range -> SL Anchor set (Trigger @ Master High)",
					zap.String("symbol", symbol),
					zap.Float64("master_high", master.High),
					zap.Float64("sl_anchor_low", candle.Low),
				)
			}
		} else {
			// SELL Setup (master.Close < pdl)
			// Invalidation: 2nd candle breached Master High
			if candle.High > master.High {
				e.logger.Warn("2nd candle breached Master High, SELL setup invalidated",
					zap.String("symbol", symbol),
					zap.Float64("master_high", master.High),
					zap.Float64("candle_high", candle.High),
				)
				e.masterCandles[symbol] = nil
				e.secondCandles[symbol] = nil
				return
			}

			// SL Anchor is locked to Candle 2 High
			e.slAnchorPrices[symbol] = candle.High

			// Rule 1: Candle 2 breaks Master Low -> Candidate Confirmation Candle
			if candle.Low < master.Low {
				// Color Guard: Confirmation Candle must close RED (Close < Open) and strictly below Master High!
				if candle.Close >= master.High || candle.Close >= candle.Open {
					e.logger.Info("Invalidated VANDE_BHARAT SELL setup: Candle 2 broke Master Low but closed GREEN/DOJI (Hammer Rejection)",
						zap.String("symbol", symbol),
						zap.Float64("open", candle.Open),
						zap.Float64("close", candle.Close),
						zap.Float64("master_low", master.Low),
					)
					e.masterCandles[symbol] = nil
					e.secondCandles[symbol] = nil
					delete(e.breakoutTriggerLevel, symbol)
					delete(e.slAnchorPrices, symbol)
					return
				}

				cCopyConfirm := *candle
				e.confirmationCandles[symbol] = &cCopyConfirm
				e.breakoutTriggerLevel[symbol] = candle.Low
				e.logger.Info("Rule 1: Candle 2 broke Master Low & closed RED -> Confirmation Candle set (Trigger @ Candle 2 Low)",
					zap.String("symbol", symbol),
					zap.Float64("confirmation_low", candle.Low),
					zap.Float64("sl_anchor_high", candle.High),
					zap.Float64("master_low", master.Low),
				)
			} else {
				// Rule 2: Candle 2 did NOT break Master Low -> Trigger @ Master Low directly
				e.confirmationCandles[symbol] = nil
				e.breakoutTriggerLevel[symbol] = master.Low
				e.logger.Info("Rule 2: Candle 2 inside Master range -> SL Anchor set (Trigger @ Master Low)",
					zap.String("symbol", symbol),
					zap.Float64("master_low", master.Low),
					zap.Float64("sl_anchor_high", candle.High),
				)
			}
		}
		return
	}

	// 3. Rule 3: Wait for Breakout Candle & Strict Same-Candle Execution Expiration Guard
	// We wait until price breaks the trigger level (Master High / Confirmation High for BUY, Master Low / Confirmation Low for SELL).
	// If a candle breaks the trigger level, but we did NOT execute the trade in that breakout candle, then we cancel the trade and expire the setup immediately!
	if candleCount >= 3 && e.masterCandles[symbol] != nil {
		master := e.masterCandles[symbol]
		isBuySetup := master.Close > pdh
		triggerLevel, hasTrigger := e.breakoutTriggerLevel[symbol]

		if hasTrigger {
			// Max consolidation limit: If more than 3 candles elapse after Candle 2 without a breakout, expire setup
			if candleCount > 5 {
				e.logger.Info("Vande Bharat setup expired: exceeded max consolidation window (3 candles after Candle 2)",
					zap.String("symbol", symbol),
					zap.Int("candle_count", candleCount),
				)
				e.emitEvent(symbol, "SETUP_EXPIRED", "WARNING", "NEUTRAL",
					"Setup Expired (Max Consolidation)",
					fmt.Sprintf("Price consolidated for %d candles without breaking trigger level ₹%.2f. Setup expired.", candleCount-2, triggerLevel),
					candle, triggerLevel, 0, 0,
					map[string]interface{}{"trigger_level": triggerLevel, "candle_count": candleCount},
				)
				e.masterCandles[symbol] = nil
				e.secondCandles[symbol] = nil
				e.confirmationCandles[symbol] = nil
				delete(e.breakoutTriggerLevel, symbol)
				delete(e.slAnchorPrices, symbol)
				return
			}

			if isBuySetup {
				// Opposite breach invalidation: Price drops below Master Low while waiting
				if candle.Low < master.Low {
					e.logger.Warn("Candle breached Master Low while waiting for breakout, BUY setup invalidated",
						zap.String("symbol", symbol),
						zap.Float64("master_low", master.Low),
						zap.Float64("candle_low", candle.Low),
					)
					e.emitEvent(symbol, "SETUP_INVALIDATED", "DANGER", "BUY",
						"Pending Breakout Invalidated",
						fmt.Sprintf("Candle Low ₹%.2f breached Master Low ₹%.2f before breakout", candle.Low, master.Low),
						candle, 0, 0, 0,
						map[string]interface{}{"candle_low": candle.Low, "master_low": master.Low},
					)
					e.masterCandles[symbol] = nil
					e.secondCandles[symbol] = nil
					e.confirmationCandles[symbol] = nil
					delete(e.breakoutTriggerLevel, symbol)
					delete(e.slAnchorPrices, symbol)
					return
				}

				// Check if this completed candle broke the trigger level (Breakout Candle)
				vbBuyBuffer := 0.0
				if e.breakoutBufferTicks > 0 {
					vbBuyBuffer = float64(e.breakoutBufferTicks) * 0.05
				}
				if candle.High >= triggerLevel+vbBuyBuffer || candle.Close >= triggerLevel+vbBuyBuffer {
					// If the breakout candle broke the trigger level, but trade was NOT executed in this candle:
					if !e.triggeredTrades[symbol] && !e.rearmedFromCancel[symbol] {
						e.logger.Info("Rule 3: Breakout candle broke trigger level but trade was not executed in the same candle -> Setup cancelled",
							zap.String("symbol", symbol),
							zap.Float64("trigger_level", triggerLevel),
							zap.Float64("candle_high", candle.High),
							zap.Time("candle_time", candleTimeIST),
						)
						e.emitEvent(symbol, "SETUP_EXPIRED", "WARNING", "BUY",
							"Setup Cancelled (Unfilled Breakout)",
							fmt.Sprintf("Breakout candle crossed trigger level ₹%.2f but trade was not executed in same candle", triggerLevel),
							candle, triggerLevel, 0, 0,
							map[string]interface{}{"trigger_level": triggerLevel, "candle_high": candle.High},
						)
						// Expire setup immediately
						e.masterCandles[symbol] = nil
						e.secondCandles[symbol] = nil
						e.confirmationCandles[symbol] = nil
						delete(e.breakoutTriggerLevel, symbol)
						delete(e.slAnchorPrices, symbol)
						return
					}
				}
			} else {
				// SELL Setup
				// Opposite breach invalidation: Price rises above Master High while waiting
				if candle.High > master.High {
					e.logger.Warn("Candle breached Master High while waiting for breakdown, SELL setup invalidated",
						zap.String("symbol", symbol),
						zap.Float64("master_high", master.High),
						zap.Float64("candle_high", candle.High),
					)
					e.emitEvent(symbol, "SETUP_INVALIDATED", "DANGER", "SELL",
						"Pending Breakdown Invalidated",
						fmt.Sprintf("Candle High ₹%.2f breached Master High ₹%.2f before breakdown", candle.High, master.High),
						candle, 0, 0, 0,
						map[string]interface{}{"candle_high": candle.High, "master_high": master.High},
					)
					e.masterCandles[symbol] = nil
					e.secondCandles[symbol] = nil
					e.confirmationCandles[symbol] = nil
					delete(e.breakoutTriggerLevel, symbol)
					delete(e.slAnchorPrices, symbol)
					return
				}

				// Check if this completed candle broke the trigger level (Breakdown Candle)
				vbSellBuffer := 0.0
				if e.breakoutBufferTicks > 0 {
					vbSellBuffer = float64(e.breakoutBufferTicks) * 0.05
				}
				if candle.Low <= triggerLevel-vbSellBuffer || candle.Close <= triggerLevel-vbSellBuffer {
					// If the breakdown candle broke the trigger level, but trade was NOT executed in this candle:
					if !e.triggeredTrades[symbol] && !e.rearmedFromCancel[symbol] {
						e.logger.Info("Rule 3: Breakdown candle broke trigger level but trade was not executed in the same candle -> Setup cancelled",
							zap.String("symbol", symbol),
							zap.Float64("trigger_level", triggerLevel),
							zap.Float64("candle_low", candle.Low),
							zap.Time("candle_time", candleTimeIST),
						)
						e.emitEvent(symbol, "SETUP_EXPIRED", "WARNING", "SELL",
							"Setup Cancelled (Unfilled Breakdown)",
							fmt.Sprintf("Breakdown candle crossed trigger level ₹%.2f but trade was not executed in same candle", triggerLevel),
							candle, triggerLevel, 0, 0,
							map[string]interface{}{"trigger_level": triggerLevel, "candle_low": candle.Low},
						)
						// Expire setup immediately
						e.masterCandles[symbol] = nil
						e.secondCandles[symbol] = nil
						e.confirmationCandles[symbol] = nil
						delete(e.breakoutTriggerLevel, symbol)
						delete(e.slAnchorPrices, symbol)
						return
					}
				}
			}
		}
	}
}

// CheckBreakout checks if live LTP triggers breakout entry during the active breakout candle window
func (e *VandeBharatEngine) CheckBreakout(symbol string, ltp float64, bias string) *Signal {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.triggeredTrades[symbol] {
		return nil
	}
	if rearmAt, ok := e.rearmAfterTime[symbol]; ok && !rearmAt.IsZero() && time.Now().Before(rearmAt) {
		return nil
	}

	candles := e.rollingCandles[symbol]
	minCandles := e.MinCandlesToIgnore
	if minCandles < 2 {
		minCandles = 2
	}
	// Breakout execution is valid once ignored morning candles are completed (at least Master and Candle 2)
	if len(candles) < minCandles {
		return nil
	}
	// Max consolidation limit: cannot execute after 3 candles past Candle 2
	if len(candles) > 5 {
		return nil
	}

	master := e.masterCandles[symbol]
	second := e.secondCandles[symbol]
	if master == nil || second == nil {
		return nil
	}

	triggerLevel, hasTrigger := e.breakoutTriggerLevel[symbol]
	slPrice, hasSL := e.slAnchorPrices[symbol]
	if !hasTrigger || !hasSL || triggerLevel <= 0 || slPrice <= 0 {
		return nil
	}

	pdh := e.pdHighs[symbol]
	pdl := e.pdLows[symbol]
	isMasterBuy := master.Close > pdh

	// Price move from PDH (for BUY) or PDL (for SELL) must be <= masterMaxPct
	maxAllowedMove := e.masterMaxPct
	if maxAllowedMove <= 0 {
		maxAllowedMove = 3.0
	}

	if isMasterBuy {
		moveFromPDH := ((ltp - pdh) / pdh) * 100.0
		if moveFromPDH > maxAllowedMove {
			e.logger.Warn("Vande Bharat BUY entry skipped: price move from PDH exceeds Master Max Range limit",
				zap.String("symbol", symbol),
				zap.Float64("move_from_pdh_pct", moveFromPDH),
				zap.Float64("max_allowed_move", maxAllowedMove),
				zap.Float64("ltp", ltp),
				zap.Float64("pdh", pdh),
			)
			e.emitEvent(symbol, "TRADE_SKIPPED", "WARNING", "BUY",
				"Vande Bharat BUY Skipped: Move from PDH Exceeded",
				fmt.Sprintf("Price move %.2f%% from PDH exceeds max allowed %.2f%%", moveFromPDH, maxAllowedMove),
				second, triggerLevel, 0, 0,
				map[string]interface{}{"move_from_pdh_pct": moveFromPDH, "max_allowed": maxAllowedMove, "ltp": ltp, "pdh": pdh},
			)
			return nil
		}

		// Check if LTP breaks the trigger level (Candle 2 High for Rule 1, or Master High for Rule 2)
		buyBuffer := 0.0
		if e.breakoutBufferTicks > 0 {
			buyBuffer = float64(e.breakoutBufferTicks) * 0.05
		}
		if ltp >= triggerLevel+buyBuffer {
			e.triggeredTrades[symbol] = true
			ruleDesc := "Master High"
			if e.confirmationCandles[symbol] != nil {
				ruleDesc = "Confirmation High (Candle 2)"
			}

			e.emitEvent(symbol, "BREAKOUT_TRIGGER", "SUCCESS", "BUY",
				fmt.Sprintf("Vande Bharat BUY Breakout Triggered at ₹%.2f", ltp),
				fmt.Sprintf("Price ₹%.2f broke %s ₹%.2f. Firing entry order.", ltp, ruleDesc, triggerLevel),
				second, triggerLevel, slPrice, 0,
				map[string]interface{}{"ltp": ltp, "trigger_level": triggerLevel, "sl_anchor": slPrice, "rule": ruleDesc},
			)

			return &Signal{
				Symbol:       symbol,
				Action:       "BUY",
				Strength:     1.0,
				Reason:       fmt.Sprintf("Price %.2f broke above Vande Bharat %s %.2f in 3rd Candle (SL: %.2f, Move: %.2f%% <= %.2f%%)", ltp, ruleDesc, triggerLevel, slPrice, moveFromPDH, maxAllowedMove),
				Candle:       second,
				StrategyName: e.Name(),
			}
		}
	} else {
		// SELL Setup (master.Close < pdl)
		moveFromPDL := ((pdl - ltp) / pdl) * 100.0
		if moveFromPDL > maxAllowedMove {
			e.logger.Warn("Vande Bharat SELL entry skipped: price move from PDL exceeds Master Max Range limit",
				zap.String("symbol", symbol),
				zap.Float64("move_from_pdl_pct", moveFromPDL),
				zap.Float64("max_allowed_move", maxAllowedMove),
				zap.Float64("ltp", ltp),
				zap.Float64("pdl", pdl),
			)
			e.emitEvent(symbol, "TRADE_SKIPPED", "WARNING", "SELL",
				"Vande Bharat SELL Skipped: Move from PDL Exceeded",
				fmt.Sprintf("Price move %.2f%% from PDL exceeds max allowed %.2f%%", moveFromPDL, maxAllowedMove),
				second, triggerLevel, 0, 0,
				map[string]interface{}{"move_from_pdl_pct": moveFromPDL, "max_allowed": maxAllowedMove, "ltp": ltp, "pdl": pdl},
			)
			return nil
		}

		// Check if LTP breaks the trigger level (Candle 2 Low for Rule 1, or Master Low for Rule 2)
		sellBuffer := 0.0
		if e.breakoutBufferTicks > 0 {
			sellBuffer = float64(e.breakoutBufferTicks) * 0.05
		}
		if ltp <= triggerLevel-sellBuffer {
			e.triggeredTrades[symbol] = true
			ruleDesc := "Master Low"
			if e.confirmationCandles[symbol] != nil {
				ruleDesc = "Confirmation Low (Candle 2)"
			}

			e.emitEvent(symbol, "BREAKOUT_TRIGGER", "SUCCESS", "SELL",
				fmt.Sprintf("Vande Bharat SELL Breakdown Triggered at ₹%.2f", ltp),
				fmt.Sprintf("Price ₹%.2f broke %s ₹%.2f. Firing entry order.", ltp, ruleDesc, triggerLevel),
				second, triggerLevel, slPrice, 0,
				map[string]interface{}{"ltp": ltp, "trigger_level": triggerLevel, "sl_anchor": slPrice, "rule": ruleDesc},
			)

			return &Signal{
				Symbol:       symbol,
				Action:       "SELL",
				Strength:     1.0,
				Reason:       fmt.Sprintf("Price %.2f broke below Vande Bharat %s %.2f in 3rd Candle (SL: %.2f, Move: %.2f%% <= %.2f%%)", ltp, ruleDesc, triggerLevel, slPrice, moveFromPDL, maxAllowedMove),
				Candle:       second,
				StrategyName: e.Name(),
			}
		}
	}

	return nil
}

// GetSetupCandle returns the risk anchor (trigger price and SL anchor price) to compute Stop-Loss and targets
func (e *VandeBharatEngine) GetSetupCandle(symbol string) *SetupCandle {
	e.mu.RLock()
	defer e.mu.RUnlock()

	second := e.secondCandles[symbol]
	master := e.masterCandles[symbol]
	if second == nil && master == nil {
		return nil
	}

	triggerLevel, hasTrigger := e.breakoutTriggerLevel[symbol]
	slPrice, hasSL := e.slAnchorPrices[symbol]

	refCandle := second
	if refCandle == nil {
		refCandle = master
	}

	if hasTrigger && hasSL {
		pdh := e.pdHighs[symbol]
		isBuy := (master != nil && master.Close > pdh)
		highVal := triggerLevel
		lowVal := slPrice
		if !isBuy {
			highVal = slPrice
			lowVal = triggerLevel
		}
		return &SetupCandle{
			Candle: *refCandle,
			High:   highVal,
			Low:    lowVal,
			Volume: refCandle.Volume,
		}
	}

	if second != nil {
		return &SetupCandle{
			Candle: *second,
			High:   second.High,
			Low:    second.Low,
			Volume: second.Volume,
		}
	}

	return &SetupCandle{
		Candle: *master,
		High:   master.High,
		Low:    master.Low,
		Volume: master.Volume,
	}
}

// Reset clears the strategy engine state for a new day
func (e *VandeBharatEngine) Reset() {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.rollingCandles = make(map[string][]data.Candle)
	e.pdHighs = make(map[string]float64)
	e.pdLows = make(map[string]float64)
	e.pdCloses = make(map[string]float64)
	e.masterCandles = make(map[string]*data.Candle)
	e.secondCandles = make(map[string]*data.Candle)
	e.confirmationCandles = make(map[string]*data.Candle)
	e.breakoutTriggerLevel = make(map[string]float64)
	e.slAnchorPrices = make(map[string]float64)
	e.firstCandles = make(map[string]*data.Candle)
	e.triggeredTrades = make(map[string]bool)
	e.rearmAfterTime = make(map[string]time.Time)
	e.rearmedFromCancel = make(map[string]bool)
	e.logger.Info("VANDE_BHARAT strategy engine state reset successfully")
}

// RearmAfterCancel clears the trigger lock after an unfilled entry order is cancelled at candle close,
// allowing the symbol to re-trigger from nextCandleStart onward if price breaks the trigger level again.
func (e *VandeBharatEngine) RearmAfterCancel(symbol string, nextCandleStart time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.triggeredTrades, symbol)
	e.rearmAfterTime[symbol] = nextCandleStart
	e.rearmedFromCancel[symbol] = true
}

// RestoreTriggeredTrade registers an already triggered trade for a symbol
func (e *VandeBharatEngine) RestoreTriggeredTrade(symbol string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.triggeredTrades[symbol] = true
	e.logger.Info("VANDE_BHARAT: Restored triggered trade state", zap.String("symbol", symbol))
}
