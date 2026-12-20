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

type es5RearmSnapshot struct {
	master     *data.Candle
	masterIdx  int
	masterDir  string
	confirm    *data.Candle
	confirmIdx int
}

// EMAS5BreakoutEngine implements the EMA S5 Breakout Strategy
type EMAS5BreakoutEngine struct {
	logger                    *zap.Logger
	mu                        sync.RWMutex
	indicators                *Indicators
	pdHighs                   map[string]float64
	pdLows                    map[string]float64
	pdCloses                  map[string]float64
	rollingCandles            map[string][]data.Candle
	tradeCountsPerStock       map[string]int
	masterCandles             map[string]*data.Candle
	masterCandleIndices       map[string]int
	masterDirections          map[string]string // "BUY" or "SELL"
	insideCandleCounts        map[string]int
	confirmationCandles       map[string]*data.Candle
	confirmationCandleIndices map[string]int
	lastSetupCandles          map[string]*SetupCandle
	firstCandles              map[string]*data.Candle

	// Nested / Child Setup Concurrency (Parent confirmation preserved while inside candles form child setup)
	childMasterCandles             map[string]*data.Candle
	childMasterCandleIndices       map[string]int
	childInsideCandleCounts        map[string]int
	childConfirmationCandles       map[string]*data.Candle
	childConfirmationCandleIndices map[string]int
	lastTriggeredSetup             map[string]*es5RearmSnapshot
	rearmAfterTime                 map[string]time.Time

	// Configurable Parameters
	maxTradesPerStock   int     // Max trades per stock per day (default: 2)
	rallyCandlesCount   int     // Min oval sequence candles (default: 5)
	minReboundPct       float64 // Min oval rebound / drop move % (default: 0.5%)
	masterMaxPct        float64 // Master candle max range % (default: 2.0%)
	masterMaxWickPct    float64 // Master candle max total wick % (default: 40.0%)
	maxInsideCandles        int     // Max inside candles allowed before confirmation (default: 1)
	confirmMaxPct           float64 // Confirmation candle max range % (default: 1.0%)
	confirmMasterMultiplier float64 // Confirmation candle max size multiplier of Master candle size (default: 1.5)
	confirmMasterMinSizePct float64 // Min confirmation candle range % before size multiplier is enforced (default: 0.4%)
	emaTouchBufferPct       float64 // EMA touch buffer % (default: 0.1%)
	tradeEndTime        string  // Cutoff time (default: "11:00:00")
	slBufferPct         float64 // SL buffer % (default: 0.1%)
	maxEntryDistancePct float64 // Max entry distance % from trigger price (default: 0.35%)
	maxSetupWaitCandles int     // Max candles to wait for breakout after confirmation before expiry (default: 6)
	minPDHPDLRetracePct float64 // Min pre-retrace extension % beyond PDH (BUY) or PDL (SELL) before trace back (default: 0.5%)
	arcBounceTolerancePct float64 // Arc pullback / bounce tolerance % (default: 0.30%)
	breakoutBufferPct   float64 // Min breakout buffer % beyond Confirmation level (legacy fallback: 0.05%)
	breakoutBufferTicks int     // Min breakout buffer in ticks (e.g., 1 tick = ₹0.05)
	slUseMasterCandle   bool    // Calculate SL and quantity using Master candle instead of Confirmation candle (default: false)
	MinCandlesToIgnore  int     // Min initial candles to ignore (default: 0)
	candleTimeFrame     string  // Candle interval (default: "1m")
	tracer              *EventTracer
}

// NewEMAS5BreakoutEngine creates a new instance of EMAS5BreakoutEngine
func NewEMAS5BreakoutEngine(
	logger *zap.Logger,
	maxTradesPerStock int,
	rallyCandlesCount int,
	minReboundPct float64,
	masterMaxPct float64,
	maxInsideCandles int,
	confirmMaxPct float64,
) *EMAS5BreakoutEngine {
	if maxTradesPerStock <= 0 {
		maxTradesPerStock = 2
	}
	if rallyCandlesCount <= 0 {
		rallyCandlesCount = 5
	}
	if minReboundPct <= 0 {
		minReboundPct = 0.5
	}
	if masterMaxPct <= 0 {
		masterMaxPct = 2.0
	}
	if maxInsideCandles < 0 {
		maxInsideCandles = 1
	}
	if confirmMaxPct <= 0 {
		confirmMaxPct = 1.0
	}

	return &EMAS5BreakoutEngine{
		logger:                    logger,
		indicators:                &Indicators{logger: logger},
		pdHighs:                   make(map[string]float64),
		pdLows:                    make(map[string]float64),
		pdCloses:                  make(map[string]float64),
		rollingCandles:            make(map[string][]data.Candle),
		tradeCountsPerStock:       make(map[string]int),
		masterCandles:             make(map[string]*data.Candle),
		masterCandleIndices:       make(map[string]int),
		masterDirections:          make(map[string]string),
		insideCandleCounts:        make(map[string]int),
		confirmationCandles:            make(map[string]*data.Candle),
		confirmationCandleIndices:      make(map[string]int),
		lastSetupCandles:               make(map[string]*SetupCandle),
		firstCandles:                   make(map[string]*data.Candle),
		childMasterCandles:             make(map[string]*data.Candle),
		childMasterCandleIndices:       make(map[string]int),
		childInsideCandleCounts:        make(map[string]int),
		childConfirmationCandles:       make(map[string]*data.Candle),
		childConfirmationCandleIndices: make(map[string]int),
		lastTriggeredSetup:             make(map[string]*es5RearmSnapshot),
		rearmAfterTime:                 make(map[string]time.Time),
		maxTradesPerStock:              maxTradesPerStock,
		rallyCandlesCount:         rallyCandlesCount,
		minReboundPct:             minReboundPct,
		masterMaxPct:              masterMaxPct,
		masterMaxWickPct:          40.0,
		maxInsideCandles:          maxInsideCandles,
		confirmMaxPct:             confirmMaxPct,
		confirmMasterMultiplier:   1.5,
		confirmMasterMinSizePct:   0.4,
		emaTouchBufferPct:         0.10,
		tradeEndTime:              "11:00:00",
		slBufferPct:               0.1,
		maxEntryDistancePct:       0.35,
		maxSetupWaitCandles:       6,
		minPDHPDLRetracePct:       0.5,
		arcBounceTolerancePct:     0.30,
		breakoutBufferPct:         0.0,
		breakoutBufferTicks:       1,
		MinCandlesToIgnore:        0,
		candleTimeFrame:           "1m",
	}
}

// Name returns the strategy name
func (e *EMAS5BreakoutEngine) Name() string {
	return "EMAS5_BREAKOUT"
}

// TradeEndTime returns the configured trade entry cutoff time (IST)
func (e *EMAS5BreakoutEngine) TradeEndTime() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.tradeEndTime == "" {
		return "11:00:00"
	}
	return e.tradeEndTime
}

// SetTradeEndTime updates the trade entry cutoff time (IST)
func (e *EMAS5BreakoutEngine) SetTradeEndTime(t string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if t != "" {
		e.tradeEndTime = data.NormalizeTimeHHMMSS(t)
	}
}

// SetEventTracer attaches the event telemetry tracer
func (e *EMAS5BreakoutEngine) SetEventTracer(tracer *EventTracer) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.tracer = tracer
}

func (e *EMAS5BreakoutEngine) emitEvent(symbol, stage, severity, direction, title, reason string, candle *data.Candle, trigger, sl, tgt float64, details map[string]interface{}) {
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

// MaxEntryDistancePct returns the configured max entry distance percentage beyond confirmation level
func (e *EMAS5BreakoutEngine) MaxEntryDistancePct() float64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.maxEntryDistancePct <= 0 {
		return 0.35
	}
	return e.maxEntryDistancePct
}

// SetMaxEntryDistancePct updates the max entry distance percentage
func (e *EMAS5BreakoutEngine) SetMaxEntryDistancePct(pct float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if pct > 0 {
		e.maxEntryDistancePct = pct
	}
}

// MaxSetupWaitCandles returns the max candles to wait for breakout after confirmation before expiring
func (e *EMAS5BreakoutEngine) MaxSetupWaitCandles() int {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.maxSetupWaitCandles <= 0 {
		return 6
	}
	return e.maxSetupWaitCandles
}

// SetMaxSetupWaitCandles updates the max setup wait candles
func (e *EMAS5BreakoutEngine) SetMaxSetupWaitCandles(candles int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if candles > 0 {
		e.maxSetupWaitCandles = candles
	}
}

// MasterMaxWickPct returns the configured Master candle max wick percentage
func (e *EMAS5BreakoutEngine) MasterMaxWickPct() float64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.masterMaxWickPct <= 0 {
		return 40.0
	}
	return e.masterMaxWickPct
}

// SetMasterMaxWickPct updates the Master candle max wick percentage
func (e *EMAS5BreakoutEngine) SetMasterMaxWickPct(pct float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if pct > 0 {
		e.masterMaxWickPct = pct
	}
}

// EMATouchBufferPct returns the configured EMA touch buffer percentage
func (e *EMAS5BreakoutEngine) EMATouchBufferPct() float64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.emaTouchBufferPct < 0 {
		return 0.10
	}
	return e.emaTouchBufferPct
}

// SetEMATouchBufferPct updates the EMA touch buffer percentage
func (e *EMAS5BreakoutEngine) SetEMATouchBufferPct(pct float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if pct >= 0 {
		e.emaTouchBufferPct = pct
	}
}

// SLBufferPct returns the configured SL buffer percentage
func (e *EMAS5BreakoutEngine) SLBufferPct() float64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.slBufferPct < 0 {
		return 0.10
	}
	return e.slBufferPct
}

// SetSLBufferPct updates the SL buffer percentage
func (e *EMAS5BreakoutEngine) SetSLBufferPct(pct float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if pct >= 0 {
		e.slBufferPct = pct
	}
}

// MinPDHPDLRetracePct returns the configured minimum retracement % from PDH or PDL
func (e *EMAS5BreakoutEngine) MinPDHPDLRetracePct() float64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.minPDHPDLRetracePct
}

// SetMinPDHPDLRetracePct updates the minimum retracement % from PDH or PDL
func (e *EMAS5BreakoutEngine) SetMinPDHPDLRetracePct(pct float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if pct >= 0 {
		e.minPDHPDLRetracePct = pct
	}
}

// ArcBounceTolerancePct returns the configured arc pullback/bounce tolerance %
func (e *EMAS5BreakoutEngine) ArcBounceTolerancePct() float64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.arcBounceTolerancePct <= 0 {
		return 0.30
	}
	return e.arcBounceTolerancePct
}

// SetArcBounceTolerancePct updates the arc pullback/bounce tolerance %
func (e *EMAS5BreakoutEngine) SetArcBounceTolerancePct(pct float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if pct >= 0 {
		e.arcBounceTolerancePct = pct
	}
}

// BreakoutBufferPct returns the configured minimum breakout buffer percentage
func (e *EMAS5BreakoutEngine) BreakoutBufferPct() float64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.breakoutBufferPct
}

// SetBreakoutBufferPct updates the minimum breakout buffer percentage
func (e *EMAS5BreakoutEngine) SetBreakoutBufferPct(pct float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if pct >= 0 {
		e.breakoutBufferPct = pct
	}
}

// BreakoutBufferTicks returns the configured minimum breakout buffer in ticks
func (e *EMAS5BreakoutEngine) BreakoutBufferTicks() int {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.breakoutBufferTicks
}

// SetBreakoutBufferTicks updates the minimum breakout buffer in ticks
func (e *EMAS5BreakoutEngine) SetBreakoutBufferTicks(ticks int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if ticks >= 0 {
		e.breakoutBufferTicks = ticks
	}
}

func (e *EMAS5BreakoutEngine) calculateBuyTriggerPrice(confirmHigh float64) float64 {
	if e.breakoutBufferTicks > 0 {
		buffer := float64(e.breakoutBufferTicks) * 0.05
		return math.Round((confirmHigh+buffer)*100.0) / 100.0
	}
	if e.breakoutBufferPct <= 0 {
		return confirmHigh + 0.01
	}
	buffer := confirmHigh * (e.breakoutBufferPct / 100.0)
	if buffer < 0.05 {
		buffer = 0.05 // Minimum 1 tick (5 paise) for NSE equities
	}
	return math.Round((confirmHigh+buffer)*100.0) / 100.0
}

func (e *EMAS5BreakoutEngine) calculateSellTriggerPrice(confirmLow float64) float64 {
	if e.breakoutBufferTicks > 0 {
		buffer := float64(e.breakoutBufferTicks) * 0.05
		return math.Round((confirmLow-buffer)*100.0) / 100.0
	}
	if e.breakoutBufferPct <= 0 {
		return confirmLow - 0.01
	}
	buffer := confirmLow * (e.breakoutBufferPct / 100.0)
	if buffer < 0.05 {
		buffer = 0.05 // Minimum 1 tick (5 paise) for NSE equities
	}
	return math.Round((confirmLow-buffer)*100.0) / 100.0
}

// CandleTimeFrame returns the configured candle interval (e.g. "1m", "5m")
func (e *EMAS5BreakoutEngine) CandleTimeFrame() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.candleTimeFrame == "" {
		return "1m"
	}
	return e.candleTimeFrame
}

// SetCandleTimeFrame sets the strategy candle interval (e.g. "1m", "5m")
func (e *EMAS5BreakoutEngine) SetCandleTimeFrame(tf string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if tf == "" {
		tf = "1m"
	}
	e.candleTimeFrame = tf
}

// MaxTradesPerStock returns the configured max trades per stock limit
func (e *EMAS5BreakoutEngine) MaxTradesPerStock() int {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.maxTradesPerStock
}

// RallyCandlesCount returns the configured rally candles count
func (e *EMAS5BreakoutEngine) RallyCandlesCount() int {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.rallyCandlesCount
}

// MinReboundPct returns the configured min rebound percentage
func (e *EMAS5BreakoutEngine) MinReboundPct() float64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.minReboundPct
}

// MasterMaxPct returns the configured master candle max percentage
func (e *EMAS5BreakoutEngine) MasterMaxPct() float64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.masterMaxPct
}

// MaxInsideCandles returns the configured max inside candles allowed
func (e *EMAS5BreakoutEngine) MaxInsideCandles() int {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.maxInsideCandles
}

// ConfirmMaxPct returns the configured confirmation candle max percentage
func (e *EMAS5BreakoutEngine) ConfirmMaxPct() float64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.confirmMaxPct
}

// ConfirmMasterMultiplier returns the configured confirmation candle max multiplier of master candle size
func (e *EMAS5BreakoutEngine) ConfirmMasterMultiplier() float64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.confirmMasterMultiplier <= 0 {
		return 1.5
	}
	return e.confirmMasterMultiplier
}

// SetConfirmMasterMultiplier updates the confirmation candle max multiplier of master candle size
func (e *EMAS5BreakoutEngine) SetConfirmMasterMultiplier(mult float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if mult > 0 {
		e.confirmMasterMultiplier = mult
	}
}

func (e *EMAS5BreakoutEngine) confirmMasterMinSizePctLocked() float64 {
	if e.confirmMasterMinSizePct <= 0 {
		return 0.4
	}
	return e.confirmMasterMinSizePct
}

// ConfirmMasterMinSizePct returns the minimum confirmation candle range % before size multiplier is enforced
func (e *EMAS5BreakoutEngine) ConfirmMasterMinSizePct() float64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.confirmMasterMinSizePctLocked()
}

// SetConfirmMasterMinSizePct updates the minimum confirmation candle range % before size multiplier is enforced
func (e *EMAS5BreakoutEngine) SetConfirmMasterMinSizePct(val float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if val > 0 {
		e.confirmMasterMinSizePct = val
	}
}

// SetSLUseMasterCandle sets whether Stop-Loss and quantity are calculated using Master candle
func (e *EMAS5BreakoutEngine) SetSLUseMasterCandle(val bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.slUseMasterCandle = val
}

// SLUseMasterCandle returns whether Stop-Loss and quantity are calculated using Master candle
func (e *EMAS5BreakoutEngine) SLUseMasterCandle() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.slUseMasterCandle
}

// UpdateRules dynamically updates strategy rules from UI settings
func (e *EMAS5BreakoutEngine) UpdateRules(
	maxTradesPerStock int,
	rallyCandlesCount int,
	minReboundPct float64,
	masterMaxPct float64,
	maxInsideCandles int,
	confirmMaxPct float64,
	tradeEndTime string,
) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if maxTradesPerStock > 0 {
		e.maxTradesPerStock = maxTradesPerStock
	}
	if rallyCandlesCount > 0 {
		e.rallyCandlesCount = rallyCandlesCount
	}
	if minReboundPct >= 0 {
		e.minReboundPct = minReboundPct
	}
	if masterMaxPct > 0 {
		e.masterMaxPct = masterMaxPct
	}
	if maxInsideCandles >= 0 {
		e.maxInsideCandles = maxInsideCandles
	}
	if confirmMaxPct > 0 {
		e.confirmMaxPct = confirmMaxPct
	}
	if tradeEndTime != "" {
		e.tradeEndTime = tradeEndTime
	}

	e.logger.Info("EMAS5_BREAKOUT strategy rules dynamically updated",
		zap.Int("max_trades_per_stock", e.maxTradesPerStock),
		zap.Int("rally_candles_count", e.rallyCandlesCount),
		zap.Float64("min_rebound_pct", e.minReboundPct),
		zap.Float64("master_max_pct", e.masterMaxPct),
		zap.Int("max_inside_candles", e.maxInsideCandles),
		zap.Float64("confirm_max_pct", e.confirmMaxPct),
		zap.String("trade_end_time", e.tradeEndTime),
	)
}

// SetPreviousDayLevels sets PDH, PDL, and Yesterday's Close price for a symbol
func (e *EMAS5BreakoutEngine) SetPreviousDayLevels(symbol string, pdh, pdl, pdClose float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.pdHighs[symbol] = pdh
	e.pdLows[symbol] = pdl
	e.pdCloses[symbol] = pdClose
}

// ProcessCandle processes completed candles and drives the EMAS5 state machine
func (e *EMAS5BreakoutEngine) ProcessCandle(symbol string, candle data.Candle) {
	e.mu.Lock()
	defer e.mu.Unlock()

	// Determine IST timestamp and market session boundaries
	candleTimeIST := data.NormalizeToIST(candle.Time)
	candle.Time = candleTimeIST
	marketStartIST := time.Date(candleTimeIST.Year(), candleTimeIST.Month(), candleTimeIST.Day(), 9, 15, 0, 0, data.ISTLocation)

	// Deduplicate / update candle in rolling buffer
	existingIdx := -1
	for idx, c := range e.rollingCandles[symbol] {
		if data.NormalizeToIST(c.Time).Equal(candleTimeIST) {
			existingIdx = idx
			break
		}
	}

	if existingIdx != -1 {
		// Update existing candle in place with latest OHLCV
		e.rollingCandles[symbol][existingIdx] = candle
		if e.firstCandles[symbol] != nil && data.NormalizeToIST(e.firstCandles[symbol].Time).Equal(candleTimeIST) {
			cCopy := candle
			e.firstCandles[symbol] = &cCopy
		}
		if e.masterCandles[symbol] != nil && data.NormalizeToIST(e.masterCandles[symbol].Time).Equal(candleTimeIST) {
			mCopy := candle
			e.masterCandles[symbol] = &mCopy
		}
		if e.confirmationCandles[symbol] != nil && data.NormalizeToIST(e.confirmationCandles[symbol].Time).Equal(candleTimeIST) {
			confCopy := candle
			e.confirmationCandles[symbol] = &confCopy
		}
		if e.childMasterCandles[symbol] != nil && data.NormalizeToIST(e.childMasterCandles[symbol].Time).Equal(candleTimeIST) {
			childMCopy := candle
			e.childMasterCandles[symbol] = &childMCopy
		}
		if e.childConfirmationCandles[symbol] != nil && data.NormalizeToIST(e.childConfirmationCandles[symbol].Time).Equal(candleTimeIST) {
			childConfCopy := candle
			e.childConfirmationCandles[symbol] = &childConfCopy
		}
		return // Do not re-process already handled candle through EMAS5 state machine
	}

	// Append candle to rolling buffer (max 150 historical candles for full EMA convergence)
	candles := append(e.rollingCandles[symbol], candle)
	sort.SliceStable(candles, func(i, j int) bool {
		return candles[i].Time.Before(candles[j].Time)
	})
	if len(candles) > 150 {
		candles = candles[len(candles)-150:]
	}
	e.rollingCandles[symbol] = candles
	candleCount := len(candles)

	// If candle is a warm-up candle from a previous day (before 09:15 AM today):
	// It is safely stored in rollingCandles for full EMA convergence, but does NOT drive intraday state transitions.
	if candleTimeIST.Before(marketStartIST) {
		return
	}

	// Trade Cutoff Guard: If candle is at or after tradeEndTime, invalidate pending setup and reject new setups
	if e.tradeEndTime != "" {
		endH, endM, endS, errTime := data.ParseTimeHMS(e.tradeEndTime)
		if errTime == nil {
			endBoundary := time.Date(candleTimeIST.Year(), candleTimeIST.Month(), candleTimeIST.Day(), endH, endM, endS, 0, data.ISTLocation)
			if !candleTimeIST.Before(endBoundary) {
				e.resetSymbolSetup(symbol)
				return
			}
		}
	}

	// Anchor 09:15 AM first candle of today
	if candleTimeIST.Hour() == 9 && candleTimeIST.Minute() == 15 && e.firstCandles[symbol] == nil {
		cCopy := candle
		e.firstCandles[symbol] = &cCopy
	}

	// Respect max trades per stock constraint
	if e.tradeCountsPerStock[symbol] >= e.maxTradesPerStock {
		return
	}

	// Compute rolling EMA 10 and EMA 20
	closes := make([]float64, len(candles))
	for i, c := range candles {
		closes[i] = c.Close
	}
	ema10Series := e.indicators.CalculateEMA(closes, 10)
	ema20Series := e.indicators.CalculateEMA(closes, 20)

	if len(ema10Series) == 0 || len(ema20Series) == 0 {
		return
	}
	currentEMA10 := ema10Series[len(ema10Series)-1]
	currentEMA20 := ema20Series[len(ema20Series)-1]

	master := e.masterCandles[symbol]
	masterIdx := e.masterCandleIndices[symbol]
	masterDir := e.masterDirections[symbol]
	confirm := e.confirmationCandles[symbol]

	// -------------------------------------------------------------
	// State 1a: Active Setup Monitoring (Master Candle formed, awaiting Confirmation)
	// -------------------------------------------------------------
	if master != nil && confirm == nil {
		currIdx := candleCount - 1
		if currIdx <= masterIdx {
			return
		}

		if masterDir == "BUY" {
			// 1. Master Low Invalidation Guard / Liquidity Sweep Check:
			if candle.Low < master.Low {
				// Universal Master Re-Anchoring: Check if this candle independently qualifies as a NEW Master Candle!
				if isNewMaster, details := e.checkBuyMasterCandidate(symbol, candle, candles, currentEMA10, currentEMA20); isNewMaster {
					e.reanchorMaster(symbol, candle, candleCount-1, "BUY", details)
					return
				}

				// Otherwise, breached Master Low -> Invalidate
				e.logger.Info("Invalidated EMAS5 BUY setup: Candle broke Master Low",
					zap.String("symbol", symbol),
					zap.Float64("candle_low", candle.Low),
					zap.Float64("master_low", master.Low),
				)
				e.emitEvent(symbol, "SETUP_INVALIDATED", "DANGER", "BUY",
					"EMAS5 BUY Setup Invalidated: Master Low Pierced",
					fmt.Sprintf("Candle low ₹%.2f breached Master Low ₹%.2f", candle.Low, master.Low),
					&candle, 0, 0, 0,
					map[string]interface{}{"candle_low": candle.Low, "master_low": master.Low},
				)
				e.resetSymbolSetup(symbol)
				master = nil
				return
			}

			// 2. Breakout of Master High:
			if candle.High > master.High {
				// Confirmation Candle check:
				// Must hold above Master Low, close strictly GREEN, range <= confirmMaxPct, and size <= masterSize * multiplier!
				confirmRangePct := (candle.High - candle.Low) / candle.Close * 100.0
				masterSize := master.High - master.Low
				confirmSize := candle.High - candle.Low
				sizeMultiplierValid := true
				minSizeThreshold := e.confirmMasterMinSizePctLocked()
				if confirmRangePct > minSizeThreshold && e.confirmMasterMultiplier > 0 && masterSize > 0 {
					sizeMultiplierValid = confirmSize <= (masterSize*e.confirmMasterMultiplier + 1e-6)
				}
				if candle.Close > candle.Open && candle.Low >= master.Low && confirmRangePct <= e.confirmMaxPct && sizeMultiplierValid {
					cCopy := candle
					e.confirmationCandles[symbol] = &cCopy
					e.confirmationCandleIndices[symbol] = candleCount - 1
					setupCandle := &SetupCandle{
						Candle: candle,
						High:   candle.High,
						Low:    candle.Low,
						Volume: candle.Volume,
					}
					slAnchorLow := candle.Low
					slAnchorType := "CONFIRMATION_CANDLE"
					if e.slUseMasterCandle && master != nil {
						setupCandle = &SetupCandle{
							Candle: candle,
							High:   candle.High, // Entry Breakout Trigger
							Low:    master.Low,  // SL Anchor Low
							Volume: candle.Volume,
						}
						slAnchorLow = master.Low
						slAnchorType = "MASTER_CANDLE"
					}
					e.lastSetupCandles[symbol] = setupCandle
					e.logger.Info("Established Confirmation Candle (EMAS5_BREAKOUT BUY)",
						zap.String("symbol", symbol),
						zap.Float64("confirmation_high", candle.High),
						zap.Float64("confirmation_low", candle.Low),
						zap.Float64("sl_anchor_low", slAnchorLow),
						zap.String("sl_anchor_type", slAnchorType),
						zap.Float64("range_pct", confirmRangePct),
						zap.Float64("confirm_size", confirmSize),
						zap.Float64("master_size", masterSize),
						zap.Float64("size_multiplier", confirmSize/masterSize),
					)
					e.emitEvent(symbol, "CONFIRMATION_ARMED", "SUCCESS", "BUY",
						"EMAS5 BUY Confirmation Armed: Awaiting Breakout",
						fmt.Sprintf("Confirmation candle armed. Trigger High: ₹%.2f, SL Anchor Low: ₹%.2f (%s, Range %.2f%%, Size %.2f vs Master %.2f)", candle.High, slAnchorLow, slAnchorType, confirmRangePct, confirmSize, masterSize),
						&candle, candle.High, slAnchorLow, 0,
						map[string]interface{}{
							"trigger_high":    candle.High,
							"sl_anchor_low":   slAnchorLow,
							"sl_anchor_type":  slAnchorType,
							"range_pct":       confirmRangePct,
							"confirm_size":    confirmSize,
							"master_size":     masterSize,
							"size_multiplier": confirmSize / masterSize,
						},
					)
					return
				}

				// Broke Master High, but failed confirmation (e.g. range > confirmMaxPct, or confirm size > masterSize * multiplier):
				// Universal Master Re-Anchoring: Check if this candle independently qualifies as a NEW Master Candle!
				if isNewMaster, details := e.checkBuyMasterCandidate(symbol, candle, candles, currentEMA10, currentEMA20); isNewMaster {
					e.logger.Info("Confirmation candle failed confirmation criteria but qualified as NEW Master candle (Re-anchoring BUY Master)",
						zap.String("symbol", symbol),
						zap.Float64("confirm_size", confirmSize),
						zap.Float64("master_size", masterSize),
						zap.Float64("max_allowed_confirm_size", masterSize*e.confirmMasterMultiplier),
					)
					e.reanchorMaster(symbol, candle, candleCount-1, "BUY", details)
					return
				}

				// Otherwise, failed breakout confirmation rejection (closed RED/DOJI or range/multiplier exceeded and not a new master)
				failReason := "failed confirmation criteria"
				if !sizeMultiplierValid {
					failReason = fmt.Sprintf("Confirmation candle size ₹%.2f (range %.2f%% > min %.2f%%) exceeded max %.2fx of Master candle size ₹%.2f (max allowed ₹%.2f)", confirmSize, confirmRangePct, minSizeThreshold, e.confirmMasterMultiplier, masterSize, masterSize*e.confirmMasterMultiplier)
				}
				e.logger.Info("Invalidated EMAS5 BUY setup: Confirmation failed",
					zap.String("symbol", symbol),
					zap.Float64("open", candle.Open),
					zap.Float64("close", candle.Close),
					zap.Float64("range_pct", confirmRangePct),
					zap.Float64("confirm_size", confirmSize),
					zap.Float64("master_size", masterSize),
					zap.String("reason", failReason),
				)
				e.emitEvent(symbol, "CONFIRMATION_FAILED", "WARNING", "BUY",
					"EMAS5 BUY Confirmation Failed",
					fmt.Sprintf("Candle broke Master High ₹%.2f but %s", master.High, failReason),
					&candle, 0, 0, 0,
					map[string]interface{}{
						"open":                      candle.Open,
						"close":                     candle.Close,
						"master_high":               master.High,
						"master_low":                master.Low,
						"confirm_size":              confirmSize,
						"master_size":               masterSize,
						"confirm_master_multiplier": e.confirmMasterMultiplier,
						"max_allowed_confirm_size":  masterSize * e.confirmMasterMultiplier,
						"size_multiplier_exceeded":  !sizeMultiplierValid,
					},
				)
				e.resetSymbolSetup(symbol)
				return
			}

			// 3. Inside Candle Consolidation (candle.High <= master.High && candle.Low >= master.Low):
			// Universal Master Re-Anchoring: Check if candle independently qualifies as a NEW Master Candle!
			if isNewMaster, details := e.checkBuyMasterCandidate(symbol, candle, candles, currentEMA10, currentEMA20); isNewMaster {
				e.reanchorMaster(symbol, candle, candleCount-1, "BUY", details)
				return
			}

			// Inside candle consolidation count
			e.insideCandleCounts[symbol]++
			if e.insideCandleCounts[symbol] > e.maxInsideCandles {
				e.logger.Info("Invalidated EMAS5 BUY setup: Exceeded max inside candles limit",
					zap.String("symbol", symbol),
					zap.Int("inside_candles", e.insideCandleCounts[symbol]),
					zap.Int("max_allowed", e.maxInsideCandles),
				)
				e.emitEvent(symbol, "SETUP_INVALIDATED", "WARNING", "BUY",
					"EMAS5 BUY Setup Expired: Max Inside Candles Exceeded",
					fmt.Sprintf("Inside candles count (%d) exceeded max allowed (%d)", e.insideCandleCounts[symbol], e.maxInsideCandles),
					&candle, 0, 0, 0,
					map[string]interface{}{"inside_candles": e.insideCandleCounts[symbol], "max_allowed": e.maxInsideCandles},
				)
				e.resetSymbolSetup(symbol)
				return
			}
			return

		} else if masterDir == "SELL" {
			// 1. Master High Invalidation Guard / Liquidity Sweep Check:
			if candle.High > master.High {
				// Universal Master Re-Anchoring: Check if this candle independently qualifies as a NEW Master Candle!
				if isNewMaster, details := e.checkSellMasterCandidate(symbol, candle, candles, currentEMA10, currentEMA20); isNewMaster {
					e.reanchorMaster(symbol, candle, candleCount-1, "SELL", details)
					return
				}

				// Otherwise, breached Master High -> Invalidate
				e.logger.Info("Invalidated EMAS5 SELL setup: Candle broke Master High",
					zap.String("symbol", symbol),
					zap.Float64("candle_high", candle.High),
					zap.Float64("master_high", master.High),
				)
				e.emitEvent(symbol, "SETUP_INVALIDATED", "DANGER", "SELL",
					"EMAS5 SELL Setup Invalidated: Master High Pierced",
					fmt.Sprintf("Candle high ₹%.2f breached Master High ₹%.2f", candle.High, master.High),
					&candle, 0, 0, 0,
					map[string]interface{}{"candle_high": candle.High, "master_high": master.High},
				)
				e.resetSymbolSetup(symbol)
				master = nil
				return
			}

			// 2. Breakdown of Master Low:
			if candle.Low < master.Low {
				// Confirmation Candle check:
				// Must hold below Master High, close strictly RED, range <= confirmMaxPct, and size <= masterSize * multiplier!
				confirmRangePct := (candle.High - candle.Low) / candle.Close * 100.0
				masterSize := master.High - master.Low
				confirmSize := candle.High - candle.Low
				sizeMultiplierValid := true
				minSizeThreshold := e.confirmMasterMinSizePctLocked()
				if confirmRangePct > minSizeThreshold && e.confirmMasterMultiplier > 0 && masterSize > 0 {
					sizeMultiplierValid = confirmSize <= (masterSize*e.confirmMasterMultiplier + 1e-6)
				}
				if candle.Close < candle.Open && candle.High <= master.High && confirmRangePct <= e.confirmMaxPct && sizeMultiplierValid {
					cCopy := candle
					e.confirmationCandles[symbol] = &cCopy
					e.confirmationCandleIndices[symbol] = candleCount - 1
					setupCandle := &SetupCandle{
						Candle: candle,
						High:   candle.High,
						Low:    candle.Low,
						Volume: candle.Volume,
					}
					slAnchorHigh := candle.High
					slAnchorType := "CONFIRMATION_CANDLE"
					if e.slUseMasterCandle && master != nil {
						setupCandle = &SetupCandle{
							Candle: candle,
							High:   master.High, // SL Anchor High
							Low:    candle.Low,  // Entry Breakdown Trigger
							Volume: candle.Volume,
						}
						slAnchorHigh = master.High
						slAnchorType = "MASTER_CANDLE"
					}
					e.lastSetupCandles[symbol] = setupCandle
					e.logger.Info("Established Confirmation Candle (EMAS5_BREAKOUT SELL)",
						zap.String("symbol", symbol),
						zap.Float64("confirmation_high", candle.High),
						zap.Float64("confirmation_low", candle.Low),
						zap.Float64("sl_anchor_high", slAnchorHigh),
						zap.String("sl_anchor_type", slAnchorType),
						zap.Float64("range_pct", confirmRangePct),
						zap.Float64("confirm_size", confirmSize),
						zap.Float64("master_size", masterSize),
						zap.Float64("size_multiplier", confirmSize/masterSize),
					)
					e.emitEvent(symbol, "CONFIRMATION_ARMED", "SUCCESS", "SELL",
						"EMAS5 SELL Confirmation Armed: Awaiting Breakdown",
						fmt.Sprintf("Confirmation candle armed. Trigger Low: ₹%.2f, SL Anchor High: ₹%.2f (%s, Range %.2f%%, Size %.2f vs Master %.2f)", candle.Low, slAnchorHigh, slAnchorType, confirmRangePct, confirmSize, masterSize),
						&candle, candle.Low, slAnchorHigh, 0,
						map[string]interface{}{
							"trigger_low":     candle.Low,
							"sl_anchor_high":  slAnchorHigh,
							"sl_anchor_type":  slAnchorType,
							"range_pct":       confirmRangePct,
							"confirm_size":    confirmSize,
							"master_size":     masterSize,
							"size_multiplier": confirmSize / masterSize,
						},
					)
					return
				}

				// Broke Master Low, but failed confirmation (e.g. range > confirmMaxPct, or confirm size > masterSize * multiplier):
				// Universal Master Re-Anchoring: Check if this candle independently qualifies as a NEW Master Candle!
				if isNewMaster, details := e.checkSellMasterCandidate(symbol, candle, candles, currentEMA10, currentEMA20); isNewMaster {
					e.logger.Info("Confirmation candle failed confirmation criteria but qualified as NEW Master candle (Re-anchoring SELL Master)",
						zap.String("symbol", symbol),
						zap.Float64("confirm_size", confirmSize),
						zap.Float64("master_size", masterSize),
						zap.Float64("max_allowed_confirm_size", masterSize*e.confirmMasterMultiplier),
					)
					e.reanchorMaster(symbol, candle, candleCount-1, "SELL", details)
					return
				}

				// Otherwise, failed breakdown confirmation rejection (closed GREEN/DOJI or range/multiplier exceeded and not a new master)
				failReason := "failed confirmation criteria"
				if !sizeMultiplierValid {
					failReason = fmt.Sprintf("Confirmation candle size ₹%.2f (range %.2f%% > min %.2f%%) exceeded max %.2fx of Master candle size ₹%.2f (max allowed ₹%.2f)", confirmSize, confirmRangePct, minSizeThreshold, e.confirmMasterMultiplier, masterSize, masterSize*e.confirmMasterMultiplier)
				}
				e.logger.Info("Invalidated EMAS5 SELL setup: Confirmation failed",
					zap.String("symbol", symbol),
					zap.Float64("open", candle.Open),
					zap.Float64("close", candle.Close),
					zap.Float64("range_pct", confirmRangePct),
					zap.Float64("confirm_size", confirmSize),
					zap.Float64("master_size", masterSize),
					zap.String("reason", failReason),
				)
				e.emitEvent(symbol, "CONFIRMATION_FAILED", "WARNING", "SELL",
					"EMAS5 SELL Confirmation Failed",
					fmt.Sprintf("Candle broke Master Low ₹%.2f but %s", master.Low, failReason),
					&candle, 0, 0, 0,
					map[string]interface{}{
						"open":                      candle.Open,
						"close":                     candle.Close,
						"master_high":               master.High,
						"master_low":                master.Low,
						"confirm_size":              confirmSize,
						"master_size":               masterSize,
						"confirm_master_multiplier": e.confirmMasterMultiplier,
						"max_allowed_confirm_size":  masterSize * e.confirmMasterMultiplier,
						"size_multiplier_exceeded":  !sizeMultiplierValid,
					},
				)
				e.resetSymbolSetup(symbol)
				return
			}

			// 3. Inside Candle Consolidation (candle.Low >= master.Low && candle.High <= master.High):
			// Universal Master Re-Anchoring: Check if candle independently qualifies as a NEW Master Candle!
			if isNewMaster, details := e.checkSellMasterCandidate(symbol, candle, candles, currentEMA10, currentEMA20); isNewMaster {
				e.reanchorMaster(symbol, candle, candleCount-1, "SELL", details)
				return
			}

			// Inside candle consolidation count
			e.insideCandleCounts[symbol]++
			if e.insideCandleCounts[symbol] > e.maxInsideCandles {
				e.logger.Info("Invalidated EMAS5 SELL setup: Exceeded max inside candles limit",
					zap.String("symbol", symbol),
					zap.Int("inside_candles", e.insideCandleCounts[symbol]),
					zap.Int("max_allowed", e.maxInsideCandles),
				)
				e.emitEvent(symbol, "SETUP_INVALIDATED", "WARNING", "SELL",
					"EMAS5 SELL Setup Expired: Max Inside Candles Exceeded",
					fmt.Sprintf("Inside candles count (%d) exceeded max allowed (%d)", e.insideCandleCounts[symbol], e.maxInsideCandles),
					&candle, 0, 0, 0,
					map[string]interface{}{"inside_candles": e.insideCandleCounts[symbol], "max_allowed": e.maxInsideCandles},
				)
				e.resetSymbolSetup(symbol)
				return
			}
			return
		}
	}

	// -------------------------------------------------------------
	// State 1b: Active Breakout Pending (Confirmation Candle formed, awaiting trigger)
	// -------------------------------------------------------------
	if master != nil && confirm != nil {
		currIdx := candleCount - 1
		confirmIdx, hasConfirmIdx := e.confirmationCandleIndices[symbol]

		// 1. Stale Setup Expiry Guard: Invalidate or promote setup if breakout is not triggered within maxSetupWaitCandles
		if e.maxSetupWaitCandles > 0 && hasConfirmIdx && currIdx > confirmIdx && (currIdx-confirmIdx) >= e.maxSetupWaitCandles {
			if childConfirm := e.childConfirmationCandles[symbol]; childConfirm != nil {
				e.logger.Info("Promoting Child Setup to Parent Setup upon Parent Expiry (EMAS5_BREAKOUT)",
					zap.String("symbol", symbol),
					zap.Time("child_confirm_time", childConfirm.Time),
				)
				e.emitEvent(symbol, "SETUP_PROMOTED", "INFO", masterDir,
					"EMAS5 Child Setup Promoted to Parent",
					fmt.Sprintf("Parent setup expired after %d candles. Child setup promoted (Trigger ₹%.2f, SL ₹%.2f).",
						currIdx-confirmIdx, childConfirm.High, childConfirm.Low),
					childConfirm, childConfirm.High, childConfirm.Low, 0,
					map[string]interface{}{"promoted_trigger": childConfirm.High},
				)
				e.masterCandles[symbol] = e.childMasterCandles[symbol]
				e.masterCandleIndices[symbol] = e.childMasterCandleIndices[symbol]
				e.confirmationCandles[symbol] = e.childConfirmationCandles[symbol]
				e.confirmationCandleIndices[symbol] = e.childConfirmationCandleIndices[symbol]
				e.insideCandleCounts[symbol] = e.childInsideCandleCounts[symbol]
				e.clearChildSetup(symbol)
				master = e.masterCandles[symbol]
				confirm = e.confirmationCandles[symbol]
				confirmIdx = e.confirmationCandleIndices[symbol]
				if (currIdx - confirmIdx) >= e.maxSetupWaitCandles {
					e.resetSymbolSetup(symbol)
					master = nil
					confirm = nil
				}
			} else if childMaster := e.childMasterCandles[symbol]; childMaster != nil {
				e.logger.Info("Promoting Child Master to Parent Master upon Parent Expiry (EMAS5_BREAKOUT)",
					zap.String("symbol", symbol),
					zap.Time("child_master_time", childMaster.Time),
				)
				e.emitEvent(symbol, "SETUP_PROMOTED", "INFO", masterDir,
					"EMAS5 Child Master Promoted to Parent Master",
					fmt.Sprintf("Parent setup expired after %d candles. Child master promoted (Master High ₹%.2f, Low ₹%.2f). Awaiting confirmation.",
						currIdx-confirmIdx, childMaster.High, childMaster.Low),
					childMaster, childMaster.High, childMaster.Low, 0,
					map[string]interface{}{"promoted_master_high": childMaster.High},
				)
				e.masterCandles[symbol] = e.childMasterCandles[symbol]
				e.masterCandleIndices[symbol] = e.childMasterCandleIndices[symbol]
				delete(e.confirmationCandles, symbol)
				delete(e.confirmationCandleIndices, symbol)
				delete(e.lastSetupCandles, symbol)
				e.insideCandleCounts[symbol] = e.childInsideCandleCounts[symbol]
				e.clearChildSetup(symbol)
				master = e.masterCandles[symbol]
				confirm = nil
			} else {
				e.logger.Info("Invalidated EMAS5 pending breakout: Setup expired (exceeded max wait candles)",
					zap.String("symbol", symbol),
					zap.Int("candles_waited", currIdx-confirmIdx),
					zap.Int("max_wait_candles", e.maxSetupWaitCandles),
				)
				e.emitEvent(symbol, "SETUP_EXPIRED", "WARNING", masterDir,
					"Pending Breakout Expired",
					fmt.Sprintf("Pending breakout expired: not triggered within %d candles after confirmation (%d candles waited)", e.maxSetupWaitCandles, currIdx-confirmIdx),
					&candle, 0, 0, 0,
					map[string]interface{}{"candles_waited": currIdx - confirmIdx, "max_wait_candles": e.maxSetupWaitCandles},
				)
				e.resetSymbolSetup(symbol)
				master = nil
				confirm = nil
			}
		}

		// 2. Parent Support / Resistance Piercing Guard (Floor / Ceiling Breach)
		if master != nil && masterDir == "BUY" {
			// If a subsequent closed candle breaches Parent Master Low -> Invalidate entire structure
			if candle.Low < master.Low {
				reason := fmt.Sprintf("Candle Low ₹%.2f breached Master Low ₹%.2f before breakout", candle.Low, master.Low)
				e.logger.Info("Invalidated EMAS5 BUY pending breakout: Candle breached Master Low",
					zap.String("symbol", symbol),
					zap.Float64("candle_low", candle.Low),
					zap.Float64("master_low", master.Low),
				)
				e.emitEvent(symbol, "SETUP_INVALIDATED", "DANGER", "BUY",
					"Pending Breakout Invalidated",
					reason,
					&candle, 0, 0, 0,
					map[string]interface{}{"candle_low": candle.Low, "master_low": master.Low},
				)
				e.resetSymbolSetup(symbol)
				master = nil
				confirm = nil
				return
			}
		} else if master != nil && masterDir == "SELL" {
			// If a subsequent closed candle breaches Parent Master High -> Invalidate entire structure
			if candle.High > master.High {
				reason := fmt.Sprintf("Candle High ₹%.2f breached Master High ₹%.2f before breakdown", candle.High, master.High)
				e.logger.Info("Invalidated EMAS5 SELL pending breakdown: Candle breached Master High",
					zap.String("symbol", symbol),
					zap.Float64("candle_high", candle.High),
					zap.Float64("master_high", master.High),
				)
				e.emitEvent(symbol, "SETUP_INVALIDATED", "DANGER", "SELL",
					"Pending Breakdown Invalidated",
					reason,
					&candle, 0, 0, 0,
					map[string]interface{}{"candle_high": candle.High, "master_high": master.High},
				)
				e.resetSymbolSetup(symbol)
				master = nil
				confirm = nil
				return
			}
		}

		// 3. Nested Setup & Inside Candle Evaluation:
		// If Parent Setup remains armed, check for nested child setups or inside candle consolidation
		if master != nil && confirm != nil {
			if masterDir == "BUY" {
				// A. Check if trend reversed to fresh SELL Master candidate (opposite trend reversal)
				if isNewMaster, details := e.checkSellMasterCandidate(symbol, candle, candles, currentEMA10, currentEMA20); isNewMaster {
					e.supersedePendingSetup(symbol, candle, candleCount-1, "SELL", details)
					return
				}

				// B. Check if candle qualifies as fresh BUY Master candidate:
				if isNewMaster, details := e.checkBuyMasterCandidate(symbol, candle, candles, currentEMA10, currentEMA20); isNewMaster {
					// If candle expands outside Parent Confirmation High:
					if candle.High > confirm.High {
						e.supersedePendingSetup(symbol, candle, candleCount-1, "BUY", details)
						return
					}
					// Otherwise, candle is strictly INSIDE Parent range (High <= confirm.High && Low >= master.Low):
					// Establish/re-anchor Nested Child Master without touching Parent Confirmation!
					cCopy := candle
					e.childMasterCandles[symbol] = &cCopy
					e.childMasterCandleIndices[symbol] = candleCount - 1
					e.childInsideCandleCounts[symbol] = 0
					delete(e.childConfirmationCandles, symbol)
					delete(e.childConfirmationCandleIndices, symbol)
					e.logger.Info("Established Nested Child Master Candle (EMAS5_BREAKOUT BUY)",
						zap.String("symbol", symbol),
						zap.Float64("child_master_high", candle.High),
						zap.Float64("child_master_low", candle.Low),
						zap.Float64("parent_confirm_high", confirm.High),
						zap.Float64("parent_master_low", master.Low),
					)
					e.emitEvent(symbol, "NESTED_MASTER_FORMED", "INFO", "BUY",
						"EMAS5 Nested Child Master Formed",
						fmt.Sprintf("Child master formed inside parent range (High ₹%.2f, Low ₹%.2f). Parent confirmation (High ₹%.2f) preserved.",
							candle.High, candle.Low, confirm.High),
						&candle, candle.High, candle.Low, 0,
						map[string]interface{}{
							"child_master_high":   candle.High,
							"child_master_low":    candle.Low,
							"parent_confirm_high": confirm.High,
							"parent_master_low":   master.Low,
						},
					)
					return
				}

				// C. Candle is NOT a new master: evaluate interaction with active Child Setup:
				childMaster := e.childMasterCandles[symbol]
				childConfirm := e.childConfirmationCandles[symbol]

				if childMaster != nil && childConfirm == nil {
					// Child Master is active, awaiting Child Confirmation:
					// C1. If candle breaches Child Master Low (holding Parent Master Low):
					if candle.Low < childMaster.Low {
						e.logger.Info("Invalidated EMAS5 BUY nested child setup: Candle breached Child Master Low (Parent confirmation preserved)",
							zap.String("symbol", symbol),
							zap.Float64("candle_low", candle.Low),
							zap.Float64("child_master_low", childMaster.Low),
							zap.Float64("parent_master_low", master.Low),
						)
						e.emitEvent(symbol, "CHILD_SETUP_INVALIDATED", "WARNING", "BUY",
							"Nested Child Setup Invalidated",
							fmt.Sprintf("Candle low ₹%.2f breached Child Master Low ₹%.2f. Child setup dropped; Parent confirmation (Trigger ₹%.2f) remains active.",
								candle.Low, childMaster.Low, confirm.High),
							&candle, 0, 0, 0,
							map[string]interface{}{"candle_low": candle.Low, "child_master_low": childMaster.Low, "parent_confirm_high": confirm.High},
						)
						e.clearChildSetup(symbol)
						return
					}

					// C2. If candle breaks Child Master High -> test for Child Confirmation:
					if candle.High > childMaster.High {
						confirmRangePct := (candle.High - candle.Low) / candle.Close * 100.0
						masterSize := childMaster.High - childMaster.Low
						confirmSize := candle.High - candle.Low
						sizeMultiplierValid := true
						minSizeThreshold := e.confirmMasterMinSizePctLocked()
						if confirmRangePct > minSizeThreshold && e.confirmMasterMultiplier > 0 && masterSize > 0 {
							sizeMultiplierValid = confirmSize <= (masterSize*e.confirmMasterMultiplier + 1e-6)
						}
						// Must close GREEN, hold above childMaster.Low, range <= confirmMaxPct, and sizeMultiplierValid
						if candle.Close > candle.Open && candle.Low >= childMaster.Low && confirmRangePct <= e.confirmMaxPct && sizeMultiplierValid {
							cCopy := candle
							e.childConfirmationCandles[symbol] = &cCopy
							e.childConfirmationCandleIndices[symbol] = candleCount - 1
							childSLAnchorLow := candle.Low
							childSLType := "CONFIRMATION_CANDLE"
							if e.slUseMasterCandle && childMaster != nil {
								childSLAnchorLow = childMaster.Low
								childSLType = "MASTER_CANDLE"
							}
							e.logger.Info("Established Nested Child Confirmation Candle (EMAS5_BREAKOUT BUY)",
								zap.String("symbol", symbol),
								zap.Float64("child_confirmation_high", candle.High),
								zap.Float64("child_confirmation_low", candle.Low),
								zap.Float64("child_sl_anchor_low", childSLAnchorLow),
								zap.String("sl_anchor_type", childSLType),
								zap.Float64("parent_confirmation_high", confirm.High),
							)
							e.emitEvent(symbol, "CHILD_CONFIRMATION_ARMED", "SUCCESS", "BUY",
								"EMAS5 Child Confirmation Armed: Awaiting Dual Breakout",
								fmt.Sprintf("Child confirmation armed (Trigger ₹%.2f, SL ₹%.2f [%s]). Parent trigger (₹%.2f) also active.",
									candle.High, childSLAnchorLow, childSLType, confirm.High),
								&candle, candle.High, childSLAnchorLow, 0,
								map[string]interface{}{
									"child_trigger_high":  candle.High,
									"child_sl_low":        childSLAnchorLow,
									"sl_anchor_type":      childSLType,
									"parent_confirm_high": confirm.High,
								},
							)
							return
						}
						// Failed child confirmation criteria: drop child setup, parent remains armed
						e.clearChildSetup(symbol)
						return
					}

					// C3. Inside candle of Child Master:
					e.childInsideCandleCounts[symbol]++
					if e.childInsideCandleCounts[symbol] > e.maxInsideCandles {
						e.logger.Info("Nested child setup expired: Exceeded max inside candles limit (Parent confirmation preserved)",
							zap.String("symbol", symbol),
							zap.Int("child_inside_candles", e.childInsideCandleCounts[symbol]),
						)
						e.clearChildSetup(symbol)
					}
					return
				} else if childMaster != nil && childConfirm != nil {
					// Child Confirmation is armed:
					if candle.Low < childMaster.Low {
						e.logger.Info("Invalidated EMAS5 BUY nested child confirmation: Candle breached Child Master Low (Parent confirmation preserved)",
							zap.String("symbol", symbol),
							zap.Float64("candle_low", candle.Low),
							zap.Float64("child_master_low", childMaster.Low),
						)
						e.clearChildSetup(symbol)
						return
					}
					childConfirmIdx := e.childConfirmationCandleIndices[symbol]
					if e.maxSetupWaitCandles > 0 && currIdx > childConfirmIdx && (currIdx-childConfirmIdx) >= e.maxSetupWaitCandles {
						e.logger.Info("Nested child confirmation expired (Parent confirmation preserved)",
							zap.String("symbol", symbol),
							zap.Int("child_candles_waited", currIdx-childConfirmIdx),
						)
						e.clearChildSetup(symbol)
						return
					}
					return
				}

			} else if masterDir == "SELL" {
				// A. Check if trend reversed to fresh BUY Master candidate (opposite trend reversal)
				if isNewMaster, details := e.checkBuyMasterCandidate(symbol, candle, candles, currentEMA10, currentEMA20); isNewMaster {
					e.supersedePendingSetup(symbol, candle, candleCount-1, "BUY", details)
					return
				}

				// B. Check if candle qualifies as fresh SELL Master candidate:
				if isNewMaster, details := e.checkSellMasterCandidate(symbol, candle, candles, currentEMA10, currentEMA20); isNewMaster {
					// If candle expands outside Parent Confirmation Low:
					if candle.Low < confirm.Low {
						e.supersedePendingSetup(symbol, candle, candleCount-1, "SELL", details)
						return
					}
					// Otherwise, candle is strictly INSIDE Parent range (Low >= confirm.Low && High <= master.High):
					// Establish/re-anchor Nested Child Master without touching Parent Confirmation!
					cCopy := candle
					e.childMasterCandles[symbol] = &cCopy
					e.childMasterCandleIndices[symbol] = candleCount - 1
					e.childInsideCandleCounts[symbol] = 0
					delete(e.childConfirmationCandles, symbol)
					delete(e.childConfirmationCandleIndices, symbol)
					e.logger.Info("Established Nested Child Master Candle (EMAS5_BREAKOUT SELL)",
						zap.String("symbol", symbol),
						zap.Float64("child_master_high", candle.High),
						zap.Float64("child_master_low", candle.Low),
						zap.Float64("parent_confirm_low", confirm.Low),
						zap.Float64("parent_master_high", master.High),
					)
					e.emitEvent(symbol, "NESTED_MASTER_FORMED", "INFO", "SELL",
						"EMAS5 Nested Child Master Formed",
						fmt.Sprintf("Child master formed inside parent range (High ₹%.2f, Low ₹%.2f). Parent confirmation (Low ₹%.2f) preserved.",
							candle.High, candle.Low, confirm.Low),
						&candle, candle.Low, candle.High, 0,
						map[string]interface{}{
							"child_master_high":  candle.High,
							"child_master_low":   candle.Low,
							"parent_confirm_low": confirm.Low,
							"parent_master_high": master.High,
						},
					)
					return
				}

				// C. Candle is NOT a new master: evaluate interaction with active Child Setup:
				childMaster := e.childMasterCandles[symbol]
				childConfirm := e.childConfirmationCandles[symbol]

				if childMaster != nil && childConfirm == nil {
					// Child Master is active, awaiting Child Confirmation:
					// C1. If candle breaches Child Master High (holding Parent Master High):
					if candle.High > childMaster.High {
						e.logger.Info("Invalidated EMAS5 SELL nested child setup: Candle breached Child Master High (Parent confirmation preserved)",
							zap.String("symbol", symbol),
							zap.Float64("candle_high", candle.High),
							zap.Float64("child_master_high", childMaster.High),
							zap.Float64("parent_master_high", master.High),
						)
						e.emitEvent(symbol, "CHILD_SETUP_INVALIDATED", "WARNING", "SELL",
							"Nested Child Setup Invalidated",
							fmt.Sprintf("Candle high ₹%.2f breached Child Master High ₹%.2f. Child setup dropped; Parent confirmation (Trigger ₹%.2f) remains active.",
								candle.High, childMaster.High, confirm.Low),
							&candle, 0, 0, 0,
							map[string]interface{}{"candle_high": candle.High, "child_master_high": childMaster.High, "parent_confirm_low": confirm.Low},
						)
						e.clearChildSetup(symbol)
						return
					}

					// C2. If candle breaks Child Master Low -> test for Child Confirmation:
					if candle.Low < childMaster.Low {
						confirmRangePct := (candle.High - candle.Low) / candle.Close * 100.0
						masterSize := childMaster.High - childMaster.Low
						confirmSize := candle.High - candle.Low
						sizeMultiplierValid := true
						minSizeThreshold := e.confirmMasterMinSizePctLocked()
						if confirmRangePct > minSizeThreshold && e.confirmMasterMultiplier > 0 && masterSize > 0 {
							sizeMultiplierValid = confirmSize <= (masterSize*e.confirmMasterMultiplier + 1e-6)
						}
						// Must close RED, hold below childMaster.High, range <= confirmMaxPct, and sizeMultiplierValid
						if candle.Close < candle.Open && candle.High <= childMaster.High && confirmRangePct <= e.confirmMaxPct && sizeMultiplierValid {
							cCopy := candle
							e.childConfirmationCandles[symbol] = &cCopy
							e.childConfirmationCandleIndices[symbol] = candleCount - 1
							childSLAnchorHigh := candle.High
							childSLType := "CONFIRMATION_CANDLE"
							if e.slUseMasterCandle && childMaster != nil {
								childSLAnchorHigh = childMaster.High
								childSLType = "MASTER_CANDLE"
							}
							e.logger.Info("Established Nested Child Confirmation Candle (EMAS5_BREAKOUT SELL)",
								zap.String("symbol", symbol),
								zap.Float64("child_confirmation_high", candle.High),
								zap.Float64("child_confirmation_low", candle.Low),
								zap.Float64("child_sl_anchor_high", childSLAnchorHigh),
								zap.String("sl_anchor_type", childSLType),
								zap.Float64("parent_confirmation_low", confirm.Low),
							)
							e.emitEvent(symbol, "CHILD_CONFIRMATION_ARMED", "SUCCESS", "SELL",
								"EMAS5 Child Confirmation Armed: Awaiting Dual Breakdown",
								fmt.Sprintf("Child confirmation armed (Trigger ₹%.2f, SL ₹%.2f [%s]). Parent trigger (₹%.2f) also active.",
									candle.Low, childSLAnchorHigh, childSLType, confirm.Low),
								&candle, candle.Low, childSLAnchorHigh, 0,
								map[string]interface{}{
									"child_trigger_low":  candle.Low,
									"child_sl_high":      childSLAnchorHigh,
									"sl_anchor_type":     childSLType,
									"parent_confirm_low": confirm.Low,
								},
							)
							return
						}
						// Failed confirmation criteria: drop child setup, parent remains armed
						e.clearChildSetup(symbol)
						return
					}

					// C3. Inside candle of Child Master:
					e.childInsideCandleCounts[symbol]++
					if e.childInsideCandleCounts[symbol] > e.maxInsideCandles {
						e.logger.Info("Nested child setup expired: Exceeded max inside candles limit (Parent confirmation preserved)",
							zap.String("symbol", symbol),
							zap.Int("child_inside_candles", e.childInsideCandleCounts[symbol]),
						)
						e.clearChildSetup(symbol)
					}
					return
				} else if childMaster != nil && childConfirm != nil {
					// Child Confirmation is armed:
					if candle.High > childMaster.High {
						e.logger.Info("Invalidated EMAS5 SELL nested child confirmation: Candle breached Child Master High (Parent confirmation preserved)",
							zap.String("symbol", symbol),
							zap.Float64("candle_high", candle.High),
							zap.Float64("child_master_high", childMaster.High),
						)
						e.clearChildSetup(symbol)
						return
					}
					childConfirmIdx := e.childConfirmationCandleIndices[symbol]
					if e.maxSetupWaitCandles > 0 && currIdx > childConfirmIdx && (currIdx-childConfirmIdx) >= e.maxSetupWaitCandles {
						e.logger.Info("Nested child confirmation expired (Parent confirmation preserved)",
							zap.String("symbol", symbol),
							zap.Int("child_candles_waited", currIdx-childConfirmIdx),
						)
						e.clearChildSetup(symbol)
						return
					}
					return
				}
			}
		}
	}

	// -------------------------------------------------------------
	// State 2: Scan for New Master Candle Formation
	// -------------------------------------------------------------
	if master == nil {
		candidateDateStr := candleTimeIST.Format("2006-01-02")
		todayStartIdx := -1
		for i := range candles {
			t := data.NormalizeToIST(candles[i].Time)
			if t.Format("2006-01-02") == candidateDateStr && (t.Equal(marketStartIST) || t.After(marketStartIST)) {
				todayStartIdx = i
				break
			}
		}
		if todayStartIdx < 0 || (candleCount-1-todayStartIdx) < e.rallyCandlesCount {
			return // Need at least N rally candles completed in today's session before candidate candle
		}

		// -----------------------------
		// A. Test BUY Master Candidate
		// -----------------------------
		if candle.Close > candle.Open { // Must be GREEN
			isValid, details := e.checkBuyMasterCandidate(symbol, candle, candles, currentEMA10, currentEMA20)
			if isValid {
				e.reanchorMaster(symbol, candle, candleCount-1, "BUY", details)
				return
			}
		}

		// ------------------------------
		// B. Test SELL Master Candidate (Top to Bottom Oval Decay)
		// ------------------------------
		if candle.Close < candle.Open { // Must be RED
			isValid, details := e.checkSellMasterCandidate(symbol, candle, candles, currentEMA10, currentEMA20)
			if isValid {
				e.reanchorMaster(symbol, candle, candleCount-1, "SELL", details)
				return
			}
		}
	}
}

// supersedePendingSetup invalidates a pending confirmation setup and re-anchors to a new Master candle.
func (e *EMAS5BreakoutEngine) supersedePendingSetup(symbol string, candle data.Candle, idx int, dir string, details map[string]interface{}) {
	prevMaster := e.masterCandles[symbol]
	prevConfirm := e.confirmationCandles[symbol]
	prevDir := e.masterDirections[symbol]

	var prevMasterHigh, prevMasterLow, prevConfirmHigh, prevConfirmLow float64
	if prevMaster != nil {
		prevMasterHigh = prevMaster.High
		prevMasterLow = prevMaster.Low
	}
	if prevConfirm != nil {
		prevConfirmHigh = prevConfirm.High
		prevConfirmLow = prevConfirm.Low
	}

	e.logger.Info("Pending EMAS5 setup superseded by newly formed Master candle during waiting period",
		zap.String("symbol", symbol),
		zap.String("prev_direction", prevDir),
		zap.String("new_direction", dir),
		zap.Float64("new_master_high", candle.High),
		zap.Float64("new_master_low", candle.Low),
		zap.Float64("prev_confirm_high", prevConfirmHigh),
		zap.Float64("prev_confirm_low", prevConfirmLow),
	)

	e.emitEvent(symbol, "SETUP_SUPERSEDED", "INFO", dir,
		fmt.Sprintf("Pending %s Setup Superseded", prevDir),
		fmt.Sprintf("Fresh %s Master candle formed at %s (High ₹%.2f, Low ₹%.2f) while awaiting %s trigger. Re-anchoring setup.",
			dir, candle.Time.Format("15:04"), candle.High, candle.Low, prevDir),
		&candle, 0, 0, 0,
		map[string]interface{}{
			"prev_direction":    prevDir,
			"prev_master_high":  prevMasterHigh,
			"prev_master_low":   prevMasterLow,
			"prev_confirm_high": prevConfirmHigh,
			"prev_confirm_low":  prevConfirmLow,
			"new_direction":     dir,
			"new_master_high":   candle.High,
			"new_master_low":    candle.Low,
		},
	)

	delete(e.confirmationCandles, symbol)
	delete(e.confirmationCandleIndices, symbol)
	delete(e.lastSetupCandles, symbol)
	e.insideCandleCounts[symbol] = 0
	e.clearChildSetup(symbol)

	e.reanchorMaster(symbol, candle, idx, dir, details)
}

// reanchorMaster establishes or re-anchors the active Master Candle for a symbol.
func (e *EMAS5BreakoutEngine) reanchorMaster(symbol string, candle data.Candle, idx int, dir string, details map[string]interface{}) {
	cCopy := candle
	isInitial := e.masterCandles[symbol] == nil
	e.masterCandles[symbol] = &cCopy
	e.masterCandleIndices[symbol] = idx
	e.masterDirections[symbol] = dir
	e.insideCandleCounts[symbol] = 0
	e.confirmationCandles[symbol] = nil
	delete(e.confirmationCandleIndices, symbol)
	delete(e.lastSetupCandles, symbol)
	e.clearChildSetup(symbol)

	stage := "MASTER_REANCHORED"
	actionName := "Re-anchored"
	if isInitial {
		stage = "MASTER_FORMED"
		actionName = "Established"
	}

	e.logger.Info(actionName+" Master Candle (EMAS5_BREAKOUT "+dir+")",
		zap.String("symbol", symbol),
		zap.Float64("master_high", candle.High),
		zap.Float64("master_low", candle.Low),
		zap.Any("details", details),
	)

	title := fmt.Sprintf("EMAS5 %s Master %s [%s]", dir, actionName, candle.Time.Format("15:04"))
	reason := fmt.Sprintf("Candle independently met all Master criteria. Master High ₹%.2f, Low ₹%.2f. Setup armed, awaiting confirmation.", candle.High, candle.Low)
	if isInitial {
		if dir == "BUY" {
			reason = fmt.Sprintf("Master candle formed (U-Shape rebound %.2f%% from low ₹%.2f, PDH retrace %.2f%%). Setup armed, awaiting confirmation.", details["rebound_pct"], details["lowest_low"], details["pdh_retrace_pct"])
		} else {
			reason = fmt.Sprintf("Master candle formed (Inverted U-Shape drop %.2f%% from high ₹%.2f, PDL retrace %.2f%%). Setup armed, awaiting confirmation.", details["drop_pct"], details["highest_high"], details["pdl_retrace_pct"])
		}
	}

	e.emitEvent(symbol, stage, "SUCCESS", dir,
		title,
		reason,
		&candle, candle.High, candle.Low, 0,
		details,
	)
}

// checkBuyMasterCandidate tests if a candle independently meets all BUY Master Candle criteria.
func (e *EMAS5BreakoutEngine) checkBuyMasterCandidate(symbol string, candle data.Candle, candles []data.Candle, currentEMA10, currentEMA20 float64) (bool, map[string]interface{}) {
	if candle.Close <= candle.Open { // Must be GREEN
		return false, nil
	}

	masterRangePct := (candle.High - candle.Low) / candle.Close * 100.0
	if masterRangePct > e.masterMaxPct {
		return false, nil
	}

	candleRange := candle.High - candle.Low
	bodySize := math.Abs(candle.Close - candle.Open)
	wickSize := candleRange - bodySize
	if candleRange > 0 {
		wickPct := (wickSize / candleRange) * 100.0
		if wickPct > e.masterMaxWickPct {
			return false, nil
		}
	}

	pdh := e.pdHighs[symbol]
	ema10Upper := currentEMA10 * (1.0 + e.emaTouchBufferPct/100.0)
	ema10Lower := currentEMA10 * (1.0 - e.emaTouchBufferPct/100.0)
	ema20Upper := currentEMA20 * (1.0 + e.emaTouchBufferPct/100.0)
	ema20Lower := currentEMA20 * (1.0 - e.emaTouchBufferPct/100.0)
	touchesEMA := (candle.Low <= ema10Upper && candle.High >= ema10Lower) ||
		(candle.Low <= ema20Upper && candle.High >= ema20Lower)

	touchesPDH := false
	if pdh > 0 {
		pdhUpper := pdh * (1.0 + e.emaTouchBufferPct/100.0)
		pdhLower := pdh * (1.0 - e.emaTouchBufferPct/100.0)
		touchesPDH = candle.Low <= pdhUpper && candle.High >= pdhLower
	}
	touchesAnyLevel := touchesEMA || touchesPDH
	if !touchesAnyLevel {
		return false, nil
	}

	closesAboveAll := candle.Close > currentEMA10 && candle.Close > currentEMA20
	if pdh > 0 && candle.Close <= pdh {
		closesAboveAll = false
	}
	if !closesAboveAll {
		return false, nil
	}

	isValid, lowestLow, candlesSinceLowest, reboundPct, pdhRetracePct := e.validateBuyUShape(candles, len(candles)-1, pdh, currentEMA10, currentEMA20)
	if !isValid {
		return false, nil
	}

	details := map[string]interface{}{
		"master_high":          candle.High,
		"master_low":           candle.Low,
		"range_pct":            masterRangePct,
		"rebound_pct":          reboundPct,
		"pdh_retrace_pct":      pdhRetracePct,
		"lowest_low":           lowestLow,
		"candles_since_lowest": candlesSinceLowest,
		"ema10":                currentEMA10,
		"ema20":                currentEMA20,
	}
	return true, details
}

// checkSellMasterCandidate tests if a candle independently meets all SELL Master Candle criteria.
func (e *EMAS5BreakoutEngine) checkSellMasterCandidate(symbol string, candle data.Candle, candles []data.Candle, currentEMA10, currentEMA20 float64) (bool, map[string]interface{}) {
	if candle.Close >= candle.Open { // Must be RED
		return false, nil
	}

	masterRangePct := (candle.High - candle.Low) / candle.Close * 100.0
	if masterRangePct > e.masterMaxPct {
		return false, nil
	}

	candleRange := candle.High - candle.Low
	bodySize := math.Abs(candle.Close - candle.Open)
	wickSize := candleRange - bodySize
	if candleRange > 0 {
		wickPct := (wickSize / candleRange) * 100.0
		if wickPct > e.masterMaxWickPct {
			return false, nil
		}
	}

	pdl := e.pdLows[symbol]
	ema10Upper := currentEMA10 * (1.0 + e.emaTouchBufferPct/100.0)
	ema10Lower := currentEMA10 * (1.0 - e.emaTouchBufferPct/100.0)
	ema20Upper := currentEMA20 * (1.0 + e.emaTouchBufferPct/100.0)
	ema20Lower := currentEMA20 * (1.0 - e.emaTouchBufferPct/100.0)
	touchesEMA := (candle.High >= ema10Lower && candle.Low <= ema10Upper) ||
		(candle.High >= ema20Lower && candle.Low <= ema20Upper)

	touchesPDL := false
	if pdl > 0 {
		pdlUpper := pdl * (1.0 + e.emaTouchBufferPct/100.0)
		pdlLower := pdl * (1.0 - e.emaTouchBufferPct/100.0)
		touchesPDL = candle.High >= pdlLower && candle.Low <= pdlUpper
	}
	touchesAnyLevel := touchesEMA || touchesPDL
	if !touchesAnyLevel {
		return false, nil
	}

	closesBelowAll := candle.Close < currentEMA10 && candle.Close < currentEMA20
	if pdl > 0 && candle.Close >= pdl {
		closesBelowAll = false
	}
	if !closesBelowAll {
		return false, nil
	}

	isValid, highestHigh, candlesSinceHighest, dropPct, pdlRetracePct := e.validateSellInvertedUShape(candles, len(candles)-1, pdl, currentEMA10, currentEMA20)
	if !isValid {
		return false, nil
	}

	details := map[string]interface{}{
		"master_high":           candle.High,
		"master_low":            candle.Low,
		"range_pct":             masterRangePct,
		"drop_pct":              dropPct,
		"pdl_retrace_pct":       pdlRetracePct,
		"highest_high":          highestHigh,
		"candles_since_highest": candlesSinceHighest,
		"ema10":                 currentEMA10,
		"ema20":                 currentEMA20,
	}
	return true, details
}

// validateBuyUShape validates that preceding candles form a genuine Bullish 'U'-Shape arc.
// Returns (isValid, lowestLow, candlesSinceLowest, reboundPct, pdhRetracePct).
func (e *EMAS5BreakoutEngine) validateBuyUShape(candles []data.Candle, candidateIdx int, pdh float64, currentEMA ...float64) (bool, float64, int, float64, float64) {
	if candidateIdx <= 0 || candidateIdx >= len(candles) {
		return false, 0, 0, 0, 0
	}

	var cEMA10, cEMA20 float64
	if len(currentEMA) >= 2 {
		cEMA10 = currentEMA[0]
		cEMA20 = currentEMA[1]
	} else if len(candles) > 0 && candidateIdx < len(candles) {
		closes := make([]float64, candidateIdx+1)
		for i := 0; i <= candidateIdx; i++ {
			closes[i] = candles[i].Close
		}
		if len(closes) >= 10 {
			e10 := e.indicators.CalculateEMA(closes, 10)
			if len(e10) > 0 {
				cEMA10 = e10[len(e10)-1]
			}
		}
		if len(closes) >= 20 {
			e20 := e.indicators.CalculateEMA(closes, 20)
			if len(e20) > 0 {
				cEMA20 = e20[len(e20)-1]
			}
		}
	}

	candidateTimeIST := data.NormalizeToIST(candles[candidateIdx].Time)
	candidateDateStr := candidateTimeIST.Format("2006-01-02")
	marketStartIST := time.Date(candidateTimeIST.Year(), candidateTimeIST.Month(), candidateTimeIST.Day(), 9, 15, 0, 0, data.ISTLocation)

	// Identify today's session start index in the rolling buffer
	todayStartIdx := -1
	for i := range candles {
		t := data.NormalizeToIST(candles[i].Time)
		if t.Format("2006-01-02") == candidateDateStr && (t.Equal(marketStartIST) || t.After(marketStartIST)) {
			todayStartIdx = i
			break
		}
	}

	if todayStartIdx < 0 || candidateIdx-todayStartIdx < e.rallyCandlesCount {
		return false, 0, 0, 0, 0
	}

	master := candles[candidateIdx]

	// 1. Scan preceding candles of the day to identify session lowest low
	sessionLowestLow := math.MaxFloat64
	sessionLowestIdx := -1
	for k := todayStartIdx; k < candidateIdx; k++ {
		if candles[k].Low < sessionLowestLow {
			sessionLowestLow = candles[k].Low
			sessionLowestIdx = k
		}
	}

	if sessionLowestIdx < todayStartIdx || sessionLowestLow <= 0 {
		return false, 0, 0, 0, 0
	}

	// 2. Detect intermediate peak (interHigh) and pullback trough (recentLow) formed after session lowest low
	interHigh := -math.MaxFloat64
	interHighIdx := -1
	if sessionLowestIdx < candidateIdx-2 {
		for k := sessionLowestIdx; k < candidateIdx; k++ {
			if candles[k].High > interHigh {
				interHigh = candles[k].High
				interHighIdx = k
			}
		}
	}

	recentLow := math.MaxFloat64
	recentLowIdx := -1
	if interHighIdx > sessionLowestIdx && interHighIdx < candidateIdx-1 {
		for k := interHighIdx; k < candidateIdx; k++ {
			if candles[k].Low < recentLow {
				recentLow = candles[k].Low
				recentLowIdx = k
			}
		}
	}

	arcTolerance := e.arcBounceTolerancePct
	if arcTolerance <= 0 {
		arcTolerance = 0.30
	}

	// Check if a distinct pullback U-shape occurred after the peak
	hasPullbackUShape := false
	if interHighIdx > sessionLowestIdx && recentLowIdx > interHighIdx && interHigh > 0 {
		pullbackDepthPct := (interHigh - recentLow) / interHigh * 100.0
		if pullbackDepthPct >= arcTolerance {
			hasPullbackUShape = true
		}
	}

	var troughLow float64
	var troughIdx int
	var peakHigh float64

	if hasPullbackUShape {
		// Pullback U-Shape Setup: Anchored directly to the swing pullback trough
		troughLow = recentLow
		troughIdx = recentLowIdx
		peakHigh = interHigh

		// Anti-V-Spike Guard: Pullback from peak to candidate master must take at least 2 candles
		candlesSinceTrough := candidateIdx - troughIdx
		if candidateIdx-interHighIdx < 2 || candlesSinceTrough < 1 {
			return false, troughLow, candlesSinceTrough, 0, 0
		}

		// Rebound Condition: Measured directly from the swing trough to Master Close
		reboundPct := (master.Close - troughLow) / troughLow * 100.0
		if reboundPct < e.minReboundPct {
			return false, troughLow, candlesSinceTrough, reboundPct, 0
		}

		// Healthy EMA / Level Retest Guard:
		// 1. Pullback must stay strictly above the session lowest low (troughLow > sessionLowestLow)
		// 2. Retest of EMA 10, EMA 20, or PDH
		isEMARetest := troughLow > sessionLowestLow
		if isEMARetest && (cEMA10 > 0 || cEMA20 > 0 || pdh > 0) {
			retestsLevel := false
			if cEMA10 > 0 {
				ema10Upper := cEMA10 * (1.0 + e.emaTouchBufferPct/100.0)
				if troughLow <= ema10Upper || master.Low <= ema10Upper {
					retestsLevel = true
				}
			}
			if cEMA20 > 0 {
				ema20Upper := cEMA20 * (1.0 + e.emaTouchBufferPct/100.0)
				if troughLow <= ema20Upper || master.Low <= ema20Upper {
					retestsLevel = true
				}
			}
			if pdh > 0 {
				pdhUpper := pdh * (1.0 + e.emaTouchBufferPct/100.0)
				if troughLow <= pdhUpper || master.Low <= pdhUpper {
					retestsLevel = true
				}
			}
			isEMARetest = retestsLevel
		}

		if !isEMARetest {
			if candidateIdx-interHighIdx < e.rallyCandlesCount {
				return false, troughLow, candlesSinceTrough, reboundPct, 0
			}
		}

		pdhRetracePct := 0.0
		if pdh > 0 && peakHigh > 0 {
			pdhRetracePct = (peakHigh - pdh) / pdh * 100.0
		}
		if e.minPDHPDLRetracePct > 0 && pdh > 0 {
			if pdhRetracePct < e.minPDHPDLRetracePct {
				return false, troughLow, candlesSinceTrough, reboundPct, pdhRetracePct
			}
		}

		return true, troughLow, candlesSinceTrough, reboundPct, pdhRetracePct
	}

	// Bottom-to-Top Oval Setup: Price curved up steadily from session lowest low
	troughLow = sessionLowestLow
	troughIdx = sessionLowestIdx

	candlesSinceTrough := candidateIdx - troughIdx
	if candlesSinceTrough < e.rallyCandlesCount {
		return false, 0, 0, 0, 0
	}

	// Anti-V-Spike Guard: At least 2 candles
	if candlesSinceTrough < 2 {
		return false, troughLow, candlesSinceTrough, 0, 0
	}

	reboundPct := (master.Close - troughLow) / troughLow * 100.0
	if reboundPct < e.minReboundPct {
		return false, 0, 0, 0, 0
	}

	// Scan candles before trough (or today's high) to find peak reached before the retrace
	peakHighBeforeTrough := -math.MaxFloat64
	searchEndIdx := troughIdx
	if troughIdx == todayStartIdx {
		searchEndIdx = candidateIdx - 1
	}
	for k := todayStartIdx; k <= searchEndIdx; k++ {
		if candles[k].High > peakHighBeforeTrough {
			peakHighBeforeTrough = candles[k].High
		}
	}

	pdhRetracePct := 0.0
	if pdh > 0 && peakHighBeforeTrough > -math.MaxFloat64 {
		pdhRetracePct = (peakHighBeforeTrough - pdh) / pdh * 100.0
	}
	if e.minPDHPDLRetracePct > 0 && pdh > 0 {
		if pdhRetracePct < e.minPDHPDLRetracePct {
			return false, troughLow, candlesSinceTrough, reboundPct, pdhRetracePct
		}
	}

	return true, troughLow, candlesSinceTrough, reboundPct, pdhRetracePct
}

// validateSellInvertedUShape validates that preceding candles form a genuine Bearish Inverted 'U'-Shape arc.
// Returns (isValid, peakHigh, candlesSincePeak, dropPct, pdlRetracePct).
func (e *EMAS5BreakoutEngine) validateSellInvertedUShape(candles []data.Candle, candidateIdx int, pdl float64, currentEMA ...float64) (bool, float64, int, float64, float64) {
	if candidateIdx <= 0 || candidateIdx >= len(candles) {
		return false, 0, 0, 0, 0
	}

	var cEMA10, cEMA20 float64
	if len(currentEMA) >= 2 {
		cEMA10 = currentEMA[0]
		cEMA20 = currentEMA[1]
	} else if len(candles) > 0 && candidateIdx < len(candles) {
		closes := make([]float64, candidateIdx+1)
		for i := 0; i <= candidateIdx; i++ {
			closes[i] = candles[i].Close
		}
		if len(closes) >= 10 {
			e10 := e.indicators.CalculateEMA(closes, 10)
			if len(e10) > 0 {
				cEMA10 = e10[len(e10)-1]
			}
		}
		if len(closes) >= 20 {
			e20 := e.indicators.CalculateEMA(closes, 20)
			if len(e20) > 0 {
				cEMA20 = e20[len(e20)-1]
			}
		}
	}

	candidateTimeIST := data.NormalizeToIST(candles[candidateIdx].Time)
	candidateDateStr := candidateTimeIST.Format("2006-01-02")
	marketStartIST := time.Date(candidateTimeIST.Year(), candidateTimeIST.Month(), candidateTimeIST.Day(), 9, 15, 0, 0, data.ISTLocation)

	// Identify today's session start index in the rolling buffer
	todayStartIdx := -1
	for i := range candles {
		t := data.NormalizeToIST(candles[i].Time)
		if t.Format("2006-01-02") == candidateDateStr && (t.Equal(marketStartIST) || t.After(marketStartIST)) {
			todayStartIdx = i
			break
		}
	}

	if todayStartIdx < 0 || candidateIdx-todayStartIdx < e.rallyCandlesCount {
		return false, 0, 0, 0, 0
	}

	master := candles[candidateIdx]

	// 1. Scan preceding candles of the day to identify session highest high
	sessionHighestHigh := -math.MaxFloat64
	sessionHighestIdx := -1
	for k := todayStartIdx; k < candidateIdx; k++ {
		if candles[k].High > sessionHighestHigh {
			sessionHighestHigh = candles[k].High
			sessionHighestIdx = k
		}
	}

	if sessionHighestIdx < todayStartIdx || sessionHighestHigh <= 0 {
		return false, 0, 0, 0, 0
	}

	// 2. Detect intermediate trough (interLow) and bounce peak (recentHigh) formed after session highest high
	interLow := math.MaxFloat64
	interLowIdx := -1
	if sessionHighestIdx < candidateIdx-2 {
		for k := sessionHighestIdx; k < candidateIdx; k++ {
			if candles[k].Low < interLow {
				interLow = candles[k].Low
				interLowIdx = k
			}
		}
	}

	recentHigh := -math.MaxFloat64
	recentHighIdx := -1
	if interLowIdx > sessionHighestIdx && interLowIdx < candidateIdx-1 {
		for k := interLowIdx; k < candidateIdx; k++ {
			if candles[k].High > recentHigh {
				recentHigh = candles[k].High
				recentHighIdx = k
			}
		}
	}

	arcTolerance := e.arcBounceTolerancePct
	if arcTolerance <= 0 {
		arcTolerance = 0.30
	}

	// Check if a distinct bounce Inverted U-shape occurred after the trough
	hasBounceInvertedUShape := false
	if interLowIdx > sessionHighestIdx && recentHighIdx > interLowIdx && interLow > 0 {
		bounceDepthPct := (recentHigh - interLow) / interLow * 100.0
		if bounceDepthPct >= arcTolerance {
			hasBounceInvertedUShape = true
		}
	}

	var peakHigh float64
	var peakIdx int
	var troughLow float64

	if hasBounceInvertedUShape {
		// Bounce Inverted U-Shape Setup: Anchored directly to the swing bounce peak
		peakHigh = recentHigh
		peakIdx = recentHighIdx
		troughLow = interLow

		// Anti-V-Spike Guard: Bounce from trough to candidate master must take at least 2 candles
		candlesSincePeak := candidateIdx - peakIdx
		if candidateIdx-interLowIdx < 2 || candlesSincePeak < 1 {
			return false, peakHigh, candlesSincePeak, 0, 0
		}

		// Drop Condition: Measured directly from the swing peak to Master Close
		dropPct := (peakHigh - master.Close) / peakHigh * 100.0
		if dropPct < e.minReboundPct {
			return false, peakHigh, candlesSincePeak, dropPct, 0
		}

		// Healthy EMA / Level Retest Guard:
		// 1. Bounce must stay strictly below session highest high (peakHigh < sessionHighestHigh)
		// 2. Retest of EMA 10, EMA 20, or PDL
		isEMARetest := peakHigh < sessionHighestHigh
		if isEMARetest && (cEMA10 > 0 || cEMA20 > 0 || pdl > 0) {
			retestsLevel := false
			if cEMA10 > 0 {
				ema10Lower := cEMA10 * (1.0 - e.emaTouchBufferPct/100.0)
				if peakHigh >= ema10Lower || master.High >= ema10Lower {
					retestsLevel = true
				}
			}
			if cEMA20 > 0 {
				ema20Lower := cEMA20 * (1.0 - e.emaTouchBufferPct/100.0)
				if peakHigh >= ema20Lower || master.High >= ema20Lower {
					retestsLevel = true
				}
			}
			if pdl > 0 {
				pdlLower := pdl * (1.0 - e.emaTouchBufferPct/100.0)
				if peakHigh >= pdlLower || master.High >= pdlLower {
					retestsLevel = true
				}
			}
			isEMARetest = retestsLevel
		}

		if !isEMARetest {
			if candidateIdx-interLowIdx < e.rallyCandlesCount {
				return false, peakHigh, candlesSincePeak, dropPct, 0
			}
		}

		pdlRetracePct := 0.0
		if pdl > 0 && troughLow < math.MaxFloat64 {
			pdlRetracePct = (pdl - troughLow) / pdl * 100.0
		}
		if e.minPDHPDLRetracePct > 0 && pdl > 0 {
			if pdlRetracePct < e.minPDHPDLRetracePct {
				return false, peakHigh, candlesSincePeak, dropPct, pdlRetracePct
			}
		}

		return true, peakHigh, candlesSincePeak, dropPct, pdlRetracePct
	}

	// Top-to-Bottom Inverted Oval Setup: Price decayed steadily from session highest high
	peakHigh = sessionHighestHigh
	peakIdx = sessionHighestIdx

	candlesSincePeak := candidateIdx - peakIdx
	if candlesSincePeak < e.rallyCandlesCount {
		return false, 0, 0, 0, 0
	}

	// Anti-V-Spike Guard: At least 2 candles
	if candlesSincePeak < 2 {
		return false, peakHigh, candlesSincePeak, 0, 0
	}

	dropPct := (peakHigh - master.Close) / peakHigh * 100.0
	if dropPct < e.minReboundPct {
		return false, 0, 0, 0, 0
	}

	// Scan candles before peak (or today's low) to find trough reached before the retrace
	troughLowBeforePeak := math.MaxFloat64
	searchEndIdx := peakIdx
	if peakIdx == todayStartIdx {
		searchEndIdx = candidateIdx - 1
	}
	for k := todayStartIdx; k <= searchEndIdx; k++ {
		if candles[k].Low < troughLowBeforePeak {
			troughLowBeforePeak = candles[k].Low
		}
	}

	pdlRetracePct := 0.0
	if pdl > 0 && troughLowBeforePeak < math.MaxFloat64 {
		pdlRetracePct = (pdl - troughLowBeforePeak) / pdl * 100.0
	}
	if e.minPDHPDLRetracePct > 0 && pdl > 0 {
		if pdlRetracePct < e.minPDHPDLRetracePct {
			return false, peakHigh, candlesSincePeak, dropPct, pdlRetracePct
		}
	}

	return true, peakHigh, candlesSincePeak, dropPct, pdlRetracePct
}

// OnCandleClose processes completed candles (Strategy interface)
func (e *EMAS5BreakoutEngine) OnCandleClose(candle *data.Candle, symbol string) {
	if candle != nil {
		e.ProcessCandle(symbol, *candle)
	}
}

// WarmUpCandles loads historical candles into the rolling buffer for indicator convergence
// without driving intraday state transitions (master or confirmation candle formation).
func (e *EMAS5BreakoutEngine) WarmUpCandles(symbol string, newCandles []data.Candle) {
	e.mu.Lock()
	defer e.mu.Unlock()

	// Deduplicate existing and new candles by timestamp
	candleMap := make(map[int64]data.Candle)
	for _, c := range e.rollingCandles[symbol] {
		cNorm := c
		cNorm.Time = data.NormalizeToIST(c.Time)
		candleMap[cNorm.Time.Unix()] = cNorm
	}
	for _, c := range newCandles {
		cNorm := c
		cNorm.Time = data.NormalizeToIST(c.Time)
		candleMap[cNorm.Time.Unix()] = cNorm
	}

	merged := make([]data.Candle, 0, len(candleMap))
	for _, c := range candleMap {
		merged = append(merged, c)
	}
	sort.SliceStable(merged, func(i, j int) bool {
		return merged[i].Time.Before(merged[j].Time)
	})
	if len(merged) > 150 {
		merged = merged[len(merged)-150:]
	}
	e.rollingCandles[symbol] = merged
	e.logger.Info("Warmed up EMAS5 rolling buffer with historical candles",
		zap.String("symbol", symbol),
		zap.Int("new_candles", len(newCandles)),
		zap.Int("total_buffer_size", len(merged)),
	)
}

// CheckBreakout evaluates live ticks against active Confirmation Candle breakout levels (Child and Parent)
func (e *EMAS5BreakoutEngine) CheckBreakout(symbol string, ltp float64, bias string) *Signal {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.tradeCountsPerStock[symbol] >= e.maxTradesPerStock {
		return nil
	}
	if rearmAt, ok := e.rearmAfterTime[symbol]; ok && !rearmAt.IsZero() && time.Now().Before(rearmAt) {
		return nil
	}

	confirm := e.confirmationCandles[symbol]
	childConfirm := e.childConfirmationCandles[symbol]
	master := e.masterCandles[symbol]
	childMaster := e.childMasterCandles[symbol]
	masterDir := e.masterDirections[symbol]
	if (confirm == nil && childConfirm == nil) || masterDir == "" {
		return nil
	}

	if e.MinCandlesToIgnore > 0 {
		var targetTime time.Time
		if confirm != nil {
			targetTime = confirm.Time
		} else if childConfirm != nil {
			targetTime = childConfirm.Time
		}
		confirmTime := data.NormalizeToIST(targetTime)
		sessionDateStr := confirmTime.Format("2006-01-02")
		marketStart := time.Date(confirmTime.Year(), confirmTime.Month(), confirmTime.Day(), 9, 15, 0, 0, data.ISTLocation)
		todayCount := 0
		for _, c := range e.rollingCandles[symbol] {
			cTime := data.NormalizeToIST(c.Time)
			if cTime.Format("2006-01-02") == sessionDateStr && !cTime.Before(marketStart) {
				todayCount++
			}
		}
		if todayCount < e.MinCandlesToIgnore {
			return nil
		}
	}

	// 1. BUY Breakout Trigger
	if masterDir == "BUY" {
		maxAllowedDistPct := e.maxEntryDistancePct
		if maxAllowedDistPct <= 0 {
			maxAllowedDistPct = 0.35
		}

		// Check Child Confirmation trigger first if armed:
		if childConfirm != nil {
			childTrigger := e.calculateBuyTriggerPrice(childConfirm.High)
			if ltp >= childTrigger {
				maxAllowedEntryPrice := childConfirm.High * (1.0 + maxAllowedDistPct/100.0)
				if ltp <= maxAllowedEntryPrice {
					e.tradeCountsPerStock[symbol]++
					reason := fmt.Sprintf("EMAS5_BREAKOUT: Live tick ₹%.2f broke Child Confirmation High ₹%.2f with buffer (Trigger ₹%.2f, Trade %d/%d)",
						ltp, childConfirm.High, childTrigger, e.tradeCountsPerStock[symbol], e.maxTradesPerStock)

					slAnchorLow := childConfirm.Low
					slAnchorType := "CONFIRMATION_CANDLE"
					setupCandle := &SetupCandle{
						Candle: *childConfirm,
						High:   childConfirm.High,
						Low:    childConfirm.Low,
						Volume: childConfirm.Volume,
					}
					if e.slUseMasterCandle && childMaster != nil {
						slAnchorLow = childMaster.Low
						slAnchorType = "MASTER_CANDLE"
						setupCandle = &SetupCandle{
							Candle: *childConfirm,
							High:   childConfirm.High, // Entry Breakout High
							Low:    childMaster.Low,   // SL Anchor Low
							Volume: childConfirm.Volume,
						}
					}

					e.logger.Info("Triggered EMAS5_BREAKOUT BUY Trade on Child Setup",
						zap.String("symbol", symbol),
						zap.Float64("ltp", ltp),
						zap.Float64("child_confirmation_high", childConfirm.High),
						zap.Float64("trigger_price", childTrigger),
						zap.Float64("sl_anchor_low", slAnchorLow),
						zap.String("sl_anchor_type", slAnchorType),
						zap.Int("stock_trade_count", e.tradeCountsPerStock[symbol]),
					)
					e.emitEvent(symbol, "BREAKOUT_TRIGGER", "SUCCESS", "BUY",
						fmt.Sprintf("EMAS5 BUY Breakout Triggered at ₹%.2f (Child Setup)", ltp),
						fmt.Sprintf("Live tick ₹%.2f crossed Child Confirmation Trigger ₹%.2f (High ₹%.2f + Buffer, SL ₹%.2f [%s], Trade %d/%d). Firing entry order.", ltp, childTrigger, childConfirm.High, slAnchorLow, slAnchorType, e.tradeCountsPerStock[symbol], e.maxTradesPerStock),
						childConfirm, childTrigger, slAnchorLow, 0,
						map[string]interface{}{"ltp": ltp, "trigger_high": childTrigger, "confirmation_high": childConfirm.High, "sl_anchor_low": slAnchorLow, "sl_anchor_type": slAnchorType, "trade_count": e.tradeCountsPerStock[symbol], "tier": "CHILD"},
					)

					// Snapshot setup for potential next-candle re-arm before resetting
					e.lastTriggeredSetup[symbol] = &es5RearmSnapshot{
						master:     childMaster,
						masterIdx:  e.childMasterCandleIndices[symbol],
						masterDir:  masterDir,
						confirm:    childConfirm,
						confirmIdx: e.childConfirmationCandleIndices[symbol],
					}
					// Reset active setup state for symbol (invalidates remaining setups)
					e.resetSymbolSetup(symbol)

					// Preserve setup candle for risk management profile sizing & SL calculation
					e.lastSetupCandles[symbol] = setupCandle

					return &Signal{
						Symbol:       symbol,
						Action:       "BUY",
						Strength:     1.0,
						Reason:       reason,
						Candle:       childConfirm,
						StrategyName: e.Name(),
					}
				}
			}
		}

		// Check Parent Confirmation trigger:
		if confirm != nil {
			parentTrigger := e.calculateBuyTriggerPrice(confirm.High)
			if ltp >= parentTrigger {
				maxAllowedEntryPrice := confirm.High * (1.0 + maxAllowedDistPct/100.0)
				if ltp > maxAllowedEntryPrice {
					e.logger.Warn("[EMAS5_BREAKOUT] BUY entry skipped: LTP exceeds max entry distance beyond Confirmation High (Late breakout/startup chase guard)",
						zap.String("symbol", symbol),
						zap.Float64("ltp", ltp),
						zap.Float64("confirmation_high", confirm.High),
						zap.Float64("trigger_price", parentTrigger),
						zap.Float64("max_allowed_entry_price", maxAllowedEntryPrice),
						zap.Float64("max_entry_distance_pct", maxAllowedDistPct),
					)
					e.emitEvent(symbol, "TRADE_SKIPPED", "WARNING", "BUY",
						"EMAS5 BUY Skipped: Max Entry Distance Exceeded",
						fmt.Sprintf("Live tick ₹%.2f is %.2f%% above Confirmation High ₹%.2f (max allowed %.2f%%). Skipped late breakout.", ltp, (ltp-confirm.High)/confirm.High*100.0, confirm.High, maxAllowedDistPct),
						confirm, parentTrigger, 0, 0,
						map[string]interface{}{"ltp": ltp, "trigger_high": parentTrigger, "confirmation_high": confirm.High, "max_allowed_entry": maxAllowedEntryPrice},
					)
					return nil
				}

				slAnchorLow := confirm.Low
				slAnchorType := "CONFIRMATION_CANDLE"
				setupCandle := &SetupCandle{
					Candle: *confirm,
					High:   confirm.High,
					Low:    confirm.Low,
					Volume: confirm.Volume,
				}
				if e.slUseMasterCandle && master != nil {
					slAnchorLow = master.Low
					slAnchorType = "MASTER_CANDLE"
					setupCandle = &SetupCandle{
						Candle: *confirm,
						High:   confirm.High, // Entry Breakout High
						Low:    master.Low,   // SL Anchor Low
						Volume: confirm.Volume,
					}
				}

				e.tradeCountsPerStock[symbol]++
				reason := fmt.Sprintf("EMAS5_BREAKOUT: Live tick ₹%.2f broke Confirmation High ₹%.2f with buffer (Trigger ₹%.2f, Trade %d/%d)",
					ltp, confirm.High, parentTrigger, e.tradeCountsPerStock[symbol], e.maxTradesPerStock)

				e.logger.Info("Triggered EMAS5_BREAKOUT BUY Trade on Parent Setup",
					zap.String("symbol", symbol),
					zap.Float64("ltp", ltp),
					zap.Float64("confirmation_high", confirm.High),
					zap.Float64("trigger_price", parentTrigger),
					zap.Float64("sl_anchor_low", slAnchorLow),
					zap.String("sl_anchor_type", slAnchorType),
					zap.Int("stock_trade_count", e.tradeCountsPerStock[symbol]),
				)
				e.emitEvent(symbol, "BREAKOUT_TRIGGER", "SUCCESS", "BUY",
					fmt.Sprintf("EMAS5 BUY Breakout Triggered at ₹%.2f", ltp),
					fmt.Sprintf("Live tick ₹%.2f crossed Confirmation Trigger ₹%.2f (High ₹%.2f + Buffer, SL ₹%.2f [%s], Trade %d/%d). Firing entry order.", ltp, parentTrigger, confirm.High, slAnchorLow, slAnchorType, e.tradeCountsPerStock[symbol], e.maxTradesPerStock),
					confirm, parentTrigger, slAnchorLow, 0,
					map[string]interface{}{"ltp": ltp, "trigger_high": parentTrigger, "confirmation_high": confirm.High, "sl_anchor_low": slAnchorLow, "sl_anchor_type": slAnchorType, "trade_count": e.tradeCountsPerStock[symbol], "tier": "PARENT"},
				)

			// Snapshot setup for potential next-candle re-arm before resetting
			e.lastTriggeredSetup[symbol] = &es5RearmSnapshot{
				master:     master,
				masterIdx:  e.masterCandleIndices[symbol],
				masterDir:  masterDir,
				confirm:    confirm,
				confirmIdx: e.confirmationCandleIndices[symbol],
			}
			// Reset active setup state for symbol (invalidates remaining setups)
			e.resetSymbolSetup(symbol)

			// Preserve setup candle for risk management profile sizing & SL calculation
			e.lastSetupCandles[symbol] = setupCandle

			return &Signal{
				Symbol:       symbol,
				Action:       "BUY",
				Strength:     1.0,
				Reason:       reason,
				Candle:       confirm,
				StrategyName: e.Name(),
			}
		}
	}
}

	// 2. SELL Breakout Trigger
	if masterDir == "SELL" {
		maxAllowedDistPct := e.maxEntryDistancePct
		if maxAllowedDistPct <= 0 {
			maxAllowedDistPct = 0.35
		}

		// Check Child Confirmation breakdown trigger first if armed:
		if childConfirm != nil {
			childTrigger := e.calculateSellTriggerPrice(childConfirm.Low)
			if ltp <= childTrigger {
				minAllowedEntryPrice := childConfirm.Low * (1.0 - maxAllowedDistPct/100.0)
				if ltp >= minAllowedEntryPrice {
					e.tradeCountsPerStock[symbol]++
					reason := fmt.Sprintf("EMAS5_BREAKOUT: Live tick ₹%.2f broke Child Confirmation Low ₹%.2f with buffer (Trigger ₹%.2f, Trade %d/%d)",
						ltp, childConfirm.Low, childTrigger, e.tradeCountsPerStock[symbol], e.maxTradesPerStock)

					slAnchorHigh := childConfirm.High
					slAnchorType := "CONFIRMATION_CANDLE"
					setupCandle := &SetupCandle{
						Candle: *childConfirm,
						High:   childConfirm.High,
						Low:    childConfirm.Low,
						Volume: childConfirm.Volume,
					}
					if e.slUseMasterCandle && childMaster != nil {
						slAnchorHigh = childMaster.High
						slAnchorType = "MASTER_CANDLE"
						setupCandle = &SetupCandle{
							Candle: *childConfirm,
							High:   childMaster.High, // SL Anchor High
							Low:    childConfirm.Low, // Entry Breakdown Low
							Volume: childConfirm.Volume,
						}
					}

					e.logger.Info("Triggered EMAS5_BREAKOUT SELL Trade on Child Setup",
						zap.String("symbol", symbol),
						zap.Float64("ltp", ltp),
						zap.Float64("child_confirmation_low", childConfirm.Low),
						zap.Float64("trigger_price", childTrigger),
						zap.Float64("sl_anchor_high", slAnchorHigh),
						zap.String("sl_anchor_type", slAnchorType),
						zap.Int("stock_trade_count", e.tradeCountsPerStock[symbol]),
					)
					e.emitEvent(symbol, "BREAKOUT_TRIGGER", "SUCCESS", "SELL",
						fmt.Sprintf("EMAS5 SELL Breakdown Triggered at ₹%.2f (Child Setup)", ltp),
						fmt.Sprintf("Live tick ₹%.2f crossed Child Confirmation Trigger ₹%.2f (Low ₹%.2f - Buffer, SL ₹%.2f [%s], Trade %d/%d). Firing entry order.", ltp, childTrigger, childConfirm.Low, slAnchorHigh, slAnchorType, e.tradeCountsPerStock[symbol], e.maxTradesPerStock),
						childConfirm, childTrigger, slAnchorHigh, 0,
						map[string]interface{}{"ltp": ltp, "trigger_low": childTrigger, "confirmation_low": childConfirm.Low, "sl_anchor_high": slAnchorHigh, "sl_anchor_type": slAnchorType, "trade_count": e.tradeCountsPerStock[symbol], "tier": "CHILD"},
					)

					// Snapshot setup for potential next-candle re-arm before resetting
					e.lastTriggeredSetup[symbol] = &es5RearmSnapshot{
						master:     childMaster,
						masterIdx:  e.childMasterCandleIndices[symbol],
						masterDir:  masterDir,
						confirm:    childConfirm,
						confirmIdx: e.childConfirmationCandleIndices[symbol],
					}
					// Reset active setup state for symbol (invalidates remaining setups)
					e.resetSymbolSetup(symbol)

					// Preserve setup candle for risk management profile sizing & SL calculation
					e.lastSetupCandles[symbol] = setupCandle

					return &Signal{
						Symbol:       symbol,
						Action:       "SELL",
						Strength:     1.0,
						Reason:       reason,
						Candle:       childConfirm,
						StrategyName: e.Name(),
					}
				}
			}
		}

		// Check Parent Confirmation breakdown trigger:
		if confirm != nil {
			parentTrigger := e.calculateSellTriggerPrice(confirm.Low)
			if ltp <= parentTrigger {
				minAllowedEntryPrice := confirm.Low * (1.0 - maxAllowedDistPct/100.0)
				if ltp < minAllowedEntryPrice {
					e.logger.Warn("[EMAS5_BREAKOUT] SELL entry skipped: LTP falls below max entry distance under Confirmation Low (Late breakdown/startup chase guard)",
						zap.String("symbol", symbol),
						zap.Float64("ltp", ltp),
						zap.Float64("confirmation_low", confirm.Low),
						zap.Float64("trigger_price", parentTrigger),
						zap.Float64("min_allowed_entry_price", minAllowedEntryPrice),
						zap.Float64("max_entry_distance_pct", maxAllowedDistPct),
					)
					e.emitEvent(symbol, "TRADE_SKIPPED", "WARNING", "SELL",
						"EMAS5 SELL Skipped: Max Entry Distance Exceeded",
						fmt.Sprintf("Live tick ₹%.2f is %.2f%% below Confirmation Low ₹%.2f (max allowed %.2f%%). Skipped late breakdown.", ltp, (confirm.Low-ltp)/confirm.Low*100.0, confirm.Low, maxAllowedDistPct),
						confirm, parentTrigger, 0, 0,
						map[string]interface{}{"ltp": ltp, "trigger_low": parentTrigger, "confirmation_low": confirm.Low, "min_allowed_entry": minAllowedEntryPrice},
					)
					return nil
				}

				slAnchorHigh := confirm.High
				slAnchorType := "CONFIRMATION_CANDLE"
				setupCandle := &SetupCandle{
					Candle: *confirm,
					High:   confirm.High,
					Low:    confirm.Low,
					Volume: confirm.Volume,
				}
				if e.slUseMasterCandle && master != nil {
					slAnchorHigh = master.High
					slAnchorType = "MASTER_CANDLE"
					setupCandle = &SetupCandle{
						Candle: *confirm,
						High:   master.High, // SL Anchor High
						Low:    confirm.Low, // Entry Breakdown Low
						Volume: confirm.Volume,
					}
				}

				e.tradeCountsPerStock[symbol]++
				reason := fmt.Sprintf("EMAS5_BREAKOUT: Live tick ₹%.2f broke Confirmation Low ₹%.2f with buffer (Trigger ₹%.2f, Trade %d/%d)",
					ltp, confirm.Low, parentTrigger, e.tradeCountsPerStock[symbol], e.maxTradesPerStock)

				e.logger.Info("Triggered EMAS5_BREAKOUT SELL Trade on Parent Setup",
					zap.String("symbol", symbol),
					zap.Float64("ltp", ltp),
					zap.Float64("confirmation_low", confirm.Low),
					zap.Float64("trigger_price", parentTrigger),
					zap.Float64("sl_anchor_high", slAnchorHigh),
					zap.String("sl_anchor_type", slAnchorType),
					zap.Int("stock_trade_count", e.tradeCountsPerStock[symbol]),
				)
				e.emitEvent(symbol, "BREAKOUT_TRIGGER", "SUCCESS", "SELL",
					fmt.Sprintf("EMAS5 SELL Breakdown Triggered at ₹%.2f", ltp),
					fmt.Sprintf("Live tick ₹%.2f crossed Confirmation Trigger ₹%.2f (Low ₹%.2f - Buffer, SL ₹%.2f [%s], Trade %d/%d). Firing entry order.", ltp, parentTrigger, confirm.Low, slAnchorHigh, slAnchorType, e.tradeCountsPerStock[symbol], e.maxTradesPerStock),
					confirm, parentTrigger, slAnchorHigh, 0,
					map[string]interface{}{"ltp": ltp, "trigger_low": parentTrigger, "confirmation_low": confirm.Low, "sl_anchor_high": slAnchorHigh, "sl_anchor_type": slAnchorType, "trade_count": e.tradeCountsPerStock[symbol], "tier": "PARENT"},
				)

			// Snapshot setup for potential next-candle re-arm before resetting
			e.lastTriggeredSetup[symbol] = &es5RearmSnapshot{
				master:     master,
				masterIdx:  e.masterCandleIndices[symbol],
				masterDir:  masterDir,
				confirm:    confirm,
				confirmIdx: e.confirmationCandleIndices[symbol],
			}
			// Reset active setup state for symbol (invalidates remaining setups)
			e.resetSymbolSetup(symbol)

			// Preserve setup candle for risk management profile sizing & SL calculation
			e.lastSetupCandles[symbol] = setupCandle

			return &Signal{
				Symbol:       symbol,
				Action:       "SELL",
				Strength:     1.0,
				Reason:       reason,
				Candle:       confirm,
				StrategyName: e.Name(),
			}
		}
	}
}

	return nil
}

// GetSetupCandle returns the active Confirmation Candle (or Master Candle if slUseMasterCandle is enabled)
func (e *EMAS5BreakoutEngine) GetSetupCandle(symbol string) *SetupCandle {
	e.mu.RLock()
	defer e.mu.RUnlock()

	setup := e.lastSetupCandles[symbol]
	if setup != nil {
		return setup
	}

	if e.slUseMasterCandle {
		masterDir := e.masterDirections[symbol]
		if childConfirm := e.childConfirmationCandles[symbol]; childConfirm != nil {
			childMaster := e.childMasterCandles[symbol]
			if childMaster != nil {
				if masterDir == "SELL" {
					return &SetupCandle{
						Candle: *childConfirm,
						High:   childMaster.High,
						Low:    childConfirm.Low,
						Volume: childConfirm.Volume,
					}
				} else if masterDir == "BUY" {
					return &SetupCandle{
						Candle: *childConfirm,
						High:   childConfirm.High,
						Low:    childMaster.Low,
						Volume: childConfirm.Volume,
					}
				}
			}
		}
		if confirm := e.confirmationCandles[symbol]; confirm != nil {
			master := e.masterCandles[symbol]
			if master != nil {
				if masterDir == "SELL" {
					return &SetupCandle{
						Candle: *confirm,
						High:   master.High,
						Low:    confirm.Low,
						Volume: confirm.Volume,
					}
				} else if masterDir == "BUY" {
					return &SetupCandle{
						Candle: *confirm,
						High:   confirm.High,
						Low:    master.Low,
						Volume: confirm.Volume,
					}
				}
			}
		}
	}

	if childConfirm := e.childConfirmationCandles[symbol]; childConfirm != nil {
		return &SetupCandle{
			Candle: *childConfirm,
			High:   childConfirm.High,
			Low:    childConfirm.Low,
			Volume: childConfirm.Volume,
		}
	}

	confirm := e.confirmationCandles[symbol]
	if confirm == nil {
		return nil
	}

	return &SetupCandle{
		Candle: *confirm,
		High:   confirm.High,
		Low:    confirm.Low,
		Volume: confirm.Volume,
	}
}

// clearChildSetup clears nested child setup state for a symbol
func (e *EMAS5BreakoutEngine) clearChildSetup(symbol string) {
	delete(e.childMasterCandles, symbol)
	delete(e.childMasterCandleIndices, symbol)
	delete(e.childInsideCandleCounts, symbol)
	delete(e.childConfirmationCandles, symbol)
	delete(e.childConfirmationCandleIndices, symbol)
}

// resetSymbolSetup resets active setup state for a symbol
func (e *EMAS5BreakoutEngine) resetSymbolSetup(symbol string) {
	e.masterCandles[symbol] = nil
	delete(e.masterCandleIndices, symbol)
	delete(e.masterDirections, symbol)
	delete(e.insideCandleCounts, symbol)
	delete(e.confirmationCandles, symbol)
	delete(e.confirmationCandleIndices, symbol)
	delete(e.lastSetupCandles, symbol)
	e.clearChildSetup(symbol)
}

// Reset resets all engine state (called on daily market open)
func (e *EMAS5BreakoutEngine) Reset() {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.rollingCandles = make(map[string][]data.Candle)
	e.tradeCountsPerStock = make(map[string]int)
	e.masterCandles = make(map[string]*data.Candle)
	e.masterCandleIndices = make(map[string]int)
	e.masterDirections = make(map[string]string)
	e.insideCandleCounts = make(map[string]int)
	e.confirmationCandles = make(map[string]*data.Candle)
	e.confirmationCandleIndices = make(map[string]int)
	e.lastSetupCandles = make(map[string]*SetupCandle)
	e.firstCandles = make(map[string]*data.Candle)
	e.pdHighs = make(map[string]float64)
	e.pdLows = make(map[string]float64)
	e.pdCloses = make(map[string]float64)

	e.childMasterCandles = make(map[string]*data.Candle)
	e.childMasterCandleIndices = make(map[string]int)
	e.childInsideCandleCounts = make(map[string]int)
	e.childConfirmationCandles = make(map[string]*data.Candle)
	e.childConfirmationCandleIndices = make(map[string]int)
	e.lastTriggeredSetup = make(map[string]*es5RearmSnapshot)
	e.rearmAfterTime = make(map[string]time.Time)

	e.logger.Info("EMAS5_BREAKOUT strategy engine state reset successfully")
}

// RearmAfterCancel restores the confirmation setup after an unfilled entry order is cancelled at candle close,
// allowing the symbol to re-trigger from nextCandleStart onward if price breaks the confirmation level again.
func (e *EMAS5BreakoutEngine) RearmAfterCancel(symbol string, nextCandleStart time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.tradeCountsPerStock[symbol] > 0 {
		e.tradeCountsPerStock[symbol]--
	}
	if snap := e.lastTriggeredSetup[symbol]; snap != nil {
		e.masterCandles[symbol] = snap.master
		e.masterCandleIndices[symbol] = snap.masterIdx
		e.masterDirections[symbol] = snap.masterDir
		e.confirmationCandles[symbol] = snap.confirm
		e.confirmationCandleIndices[symbol] = snap.confirmIdx
	}
	e.rearmAfterTime[symbol] = nextCandleStart
}

// RestoreTriggeredTrade restores completed trade state from database on bot restart
func (e *EMAS5BreakoutEngine) RestoreTriggeredTrade(symbol string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.tradeCountsPerStock[symbol]++
	e.logger.Info("EMAS5_BREAKOUT: Restored triggered trade state",
		zap.String("symbol", symbol),
		zap.Int("trade_count", e.tradeCountsPerStock[symbol]),
	)
}
