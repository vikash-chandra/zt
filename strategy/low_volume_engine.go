package strategy

import (
	"fmt"
	"sort"
	"sync"
	"time"

	"zerodha-trading/data"

	"go.uber.org/zap"
)

// LowVolumeEngine implements the LOW_VOLUME breakout strategy
type LowVolumeEngine struct {
	logger             *zap.Logger
	mu                 sync.RWMutex
	rollingCandles     map[string][]data.Candle // symbol -> 5m candles since 09:15 AM today
	setupCandles       map[string]*SetupCandle  // symbol -> active setup candle
	firstCandles       map[string]*data.Candle  // symbol -> 1st 5m candle of day (09:15 AM IST)
	pdHighs            map[string]float64       // symbol -> PDH reference level
	pdLows             map[string]float64       // symbol -> PDL reference level
	triggeredTrades     map[string]bool          // symbol -> whether a trade was triggered today
	rearmAfterTime      map[string]time.Time     // symbol -> earliest wall time allowed to re-trigger after cancel
	tradeEndTime        string                   // Entry cutoff time (default: "10:45:00")
	breakoutBufferTicks int                     // Breakout buffer in ticks (default: 1 tick = ₹0.05)
	MinCandlesToIgnore int
	candleTimeFrame    string
	tracer             *EventTracer
}

// NewLowVolumeEngine creates a new instance of LowVolumeEngine
func NewLowVolumeEngine(logger *zap.Logger) *LowVolumeEngine {
	return &LowVolumeEngine{
		logger:             logger,
		rollingCandles:     make(map[string][]data.Candle),
		setupCandles:       make(map[string]*SetupCandle),
		firstCandles:       make(map[string]*data.Candle),
		pdHighs:            make(map[string]float64),
		pdLows:             make(map[string]float64),
		triggeredTrades:     make(map[string]bool),
		rearmAfterTime:      make(map[string]time.Time),
		tradeEndTime:        "10:45:00",
		breakoutBufferTicks: 1,
		MinCandlesToIgnore: 0,
		candleTimeFrame:    "5m",
	}
}

// Name returns the strategy name
func (e *LowVolumeEngine) Name() string {
	return "LOW_VOLUME"
}

// TradeEndTime returns the configured trade entry cutoff time (IST)
func (e *LowVolumeEngine) TradeEndTime() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.tradeEndTime == "" {
		return "10:45:00"
	}
	return e.tradeEndTime
}

// SetTradeEndTime updates the trade entry cutoff time (IST)
func (e *LowVolumeEngine) SetTradeEndTime(t string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if t != "" {
		e.tradeEndTime = data.NormalizeTimeHHMMSS(t)
	}
}

// BreakoutBufferTicks returns the configured minimum breakout buffer in ticks
func (e *LowVolumeEngine) BreakoutBufferTicks() int {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.breakoutBufferTicks
}

// SetBreakoutBufferTicks updates the minimum breakout buffer in ticks
func (e *LowVolumeEngine) SetBreakoutBufferTicks(ticks int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if ticks >= 0 {
		e.breakoutBufferTicks = ticks
	}
}

// SetEventTracer attaches an EventTracer for real-time lifecycle telemetry
func (e *LowVolumeEngine) SetEventTracer(tracer *EventTracer) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.tracer = tracer
}

func (e *LowVolumeEngine) emitEvent(symbol, stage, severity, direction, title, reason string, candle *data.Candle, trigger, sl, tgt float64, details map[string]interface{}) {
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

// CandleTimeFrame returns the configured candle interval (e.g. "5m", "1m")
func (e *LowVolumeEngine) CandleTimeFrame() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.candleTimeFrame == "" {
		return "5m"
	}
	return e.candleTimeFrame
}

// SetCandleTimeFrame sets the strategy candle interval (e.g. "5m", "1m")
func (e *LowVolumeEngine) SetCandleTimeFrame(tf string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if tf == "" {
		tf = "5m"
	}
	e.candleTimeFrame = tf
	e.logger.Info("Updated strategy candle timeframe",
		zap.String("strategy", "LOW_VOLUME"),
		zap.String("timeframe", tf),
	)
}

// SetPreviousDayHighLow binds the reference PDH and PDL levels for a symbol
func (e *LowVolumeEngine) SetPreviousDayHighLow(symbol string, high float64, low float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.pdHighs[symbol] = high
	e.pdLows[symbol] = low
	e.logger.Info("Low Volume reference levels configured",
		zap.String("symbol", symbol),
		zap.Float64("pdh", high),
		zap.Float64("pdl", low),
	)
}

func (e *LowVolumeEngine) OnCandleClose(candle *data.Candle, symbol string) {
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
				e.setupCandles[symbol] = nil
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
	} else {
		// Append new candle and sort chronologically
		e.rollingCandles[symbol] = append(e.rollingCandles[symbol], candleCopy)
		sort.SliceStable(e.rollingCandles[symbol], func(i, j int) bool {
			return e.rollingCandles[symbol][i].Time.Before(e.rollingCandles[symbol][j].Time)
		})
	}
	candles := e.rollingCandles[symbol]

	if len(candles) == 0 {
		return
	}

	// Record 1st candle of the day (09:15 AM IST only)
	if candleTimeIST.Hour() == 9 && candleTimeIST.Minute() == 15 {
		if e.firstCandles[symbol] == nil || existingIdx != -1 {
			cCopy := candleCopy
			e.firstCandles[symbol] = &cCopy
		}
	}

	// Identify the Setup Candle: Find the candle with the absolute lowest volume since 09:15 AM
	var lowestVolIdx int = -1
	var lowestVol int64 = -1

	for idx, c := range candles {
		if lowestVol == -1 || c.Volume < lowestVol {
			lowestVol = c.Volume
			lowestVolIdx = idx
		}
	}

	if lowestVolIdx != -1 {
		setupCandle := candles[lowestVolIdx]

		// Counter-Color Validation:
		// BUY bias (1st candle close > PDH): Setup candle must be RED (Close < Open)
		// SELL bias (1st candle close < PDL): Setup candle must be GREEN (Close > Open)
		pdh, okHigh := e.pdHighs[symbol]
		pdl, okLow := e.pdLows[symbol]
		firstCandle := e.firstCandles[symbol]

		isColorMatch := true
		if okHigh && okLow && pdh > 0 && pdl > 0 && firstCandle != nil {
			if firstCandle.Close > pdh {
				isColorMatch = setupCandle.Close < setupCandle.Open
			} else if firstCandle.Close < pdl {
				isColorMatch = setupCandle.Close > setupCandle.Open
			}
		}

		if isColorMatch {
			e.setupCandles[symbol] = &SetupCandle{
				Candle: setupCandle,
				High:   setupCandle.High,
				Low:    setupCandle.Low,
				Volume: setupCandle.Volume,
			}
			e.logger.Info("Updated Setup Candle (LOW_VOLUME)",
				zap.String("symbol", symbol),
				zap.Float64("high", setupCandle.High),
				zap.Float64("low", setupCandle.Low),
				zap.Int64("volume", setupCandle.Volume),
				zap.Time("time", setupCandle.Time),
			)
		} else {
			e.setupCandles[symbol] = nil
		}
	}
}

// CheckBreakout checks if the live LTP breaks the Setup Candle's bounds based on 1st candle PDH/PDL qualification
func (e *LowVolumeEngine) CheckBreakout(symbol string, ltp float64, bias string) *Signal {
	e.mu.Lock()
	defer e.mu.Unlock()

	// If already triggered a trade for this symbol today, do not trigger again
	if e.triggeredTrades[symbol] {
		return nil
	}
	if rearmAt, ok := e.rearmAfterTime[symbol]; ok && !rearmAt.IsZero() && time.Now().Before(rearmAt) {
		return nil
	}

	candles := e.rollingCandles[symbol]
	minCandles := e.MinCandlesToIgnore
	if minCandles < 1 {
		minCandles = 1
	}
	if len(candles) == 0 || len(candles) < minCandles {
		return nil
	}
	lastCandle := candles[len(candles)-1]

	setup := e.setupCandles[symbol]
	if setup == nil {
		return nil
	}

	// Only consider the setup candle if it is the immediately previous completed candle
	if !setup.Candle.Time.Equal(lastCandle.Time) {
		return nil
	}

	pdh, okHigh := e.pdHighs[symbol]
	pdl, okLow := e.pdLows[symbol]
	if !okHigh || !okLow || pdh <= 0 || pdl <= 0 {
		return nil // Reference levels not set for this symbol
	}

	firstCandle := e.firstCandles[symbol]
	if firstCandle == nil {
		return nil
	}
	fIST := firstCandle.Time.In(data.ISTLocation)
	if fIST.Hour() != 9 || fIST.Minute() != 15 {
		return nil
	}

	// 1st Candle Qualification Rules:
	// BUY allowed ONLY if 1st candle closed > PDH
	// SELL allowed ONLY if 1st candle closed < PDL
	isBuyQualified := firstCandle.Close > pdh
	isSellQualified := firstCandle.Close < pdl

	if !isBuyQualified && !isSellQualified {
		return nil // 1st candle closed between PDH and PDL, no trade allowed today
	}

	// Long Entry Setup: 1st candle > PDH, Setup Candle must be RED (Close < Open)
	if isBuyQualified && setup.Candle.Close < setup.Candle.Open {
		buyBuffer := 0.0
		if e.breakoutBufferTicks > 0 {
			buyBuffer = float64(e.breakoutBufferTicks) * 0.05
		}
		if ltp >= setup.High+buyBuffer {
			e.triggeredTrades[symbol] = true
			return &Signal{
				Symbol:       symbol,
				Action:       "BUY",
				Strength:     1.0,
				Reason:       fmt.Sprintf("Price %f broke above RED Setup Candle High %f (1st candle close %f > PDH %f)", ltp, setup.High, firstCandle.Close, pdh),
				Candle:       &setup.Candle,
				StrategyName: e.Name(),
			}
		}
	}

	// Short Entry Setup: 1st candle < PDL, Setup Candle must be GREEN (Close > Open)
	if isSellQualified && setup.Candle.Close > setup.Candle.Open {
		sellBuffer := 0.0
		if e.breakoutBufferTicks > 0 {
			sellBuffer = float64(e.breakoutBufferTicks) * 0.05
		}
		if ltp <= setup.Low-sellBuffer {
			e.triggeredTrades[symbol] = true
			return &Signal{
				Symbol:       symbol,
				Action:       "SELL",
				Strength:     1.0,
				Reason:       fmt.Sprintf("Price %f broke below GREEN Setup Candle Low %f (1st candle close %f < PDL %f)", ltp, setup.Low, firstCandle.Close, pdl),
				Candle:       &setup.Candle,
				StrategyName: e.Name(),
			}
		}
	}

	return nil
}

// GetSetupCandle returns the active setup candle for a stock
func (e *LowVolumeEngine) GetSetupCandle(symbol string) *SetupCandle {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.setupCandles[symbol]
}

// Reset clears the strategy engine state for a new day
func (e *LowVolumeEngine) Reset() {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.rollingCandles = make(map[string][]data.Candle)
	e.setupCandles = make(map[string]*SetupCandle)
	e.firstCandles = make(map[string]*data.Candle)
	e.pdHighs = make(map[string]float64)
	e.pdLows = make(map[string]float64)
	e.triggeredTrades = make(map[string]bool)
	e.rearmAfterTime = make(map[string]time.Time)
	e.logger.Info("LOW_VOLUME strategy engine state reset successfully")
}

// RearmAfterCancel clears the trigger lock after an unfilled entry order is cancelled at candle close,
// allowing the symbol to re-trigger from nextCandleStart onward if price breaks the setup level again.
func (e *LowVolumeEngine) RearmAfterCancel(symbol string, nextCandleStart time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.triggeredTrades, symbol)
	e.rearmAfterTime[symbol] = nextCandleStart
}

// RestoreTriggeredTrade registers an already triggered trade for a symbol
func (e *LowVolumeEngine) RestoreTriggeredTrade(symbol string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.triggeredTrades[symbol] = true
	e.logger.Info("LOW_VOLUME: Restored triggered trade state", zap.String("symbol", symbol))
}
