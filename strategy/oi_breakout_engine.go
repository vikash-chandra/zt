package strategy

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"zerodha-trading/data"
)

// OIFilterProvider evaluates 3-minute ChangeInDifference OI confirmation without lookahead.
type OIFilterProvider interface {
	EvaluateOIFilter(symbol string, strike float64, asOf time.Time, direction string, threshold int64, lookbackCount, spikeBars int) (bool, string, int64, int64)
}

// ThreeStrikeOIFilterProvider evaluates the IndexOI 3-Strike ChangeInDifference Cond 1/2/3 rules.
type ThreeStrikeOIFilterProvider interface {
	OIFilterProvider
	EvaluateThreeStrikeOIFilter(symbol string, lowerStrike, upperStrike, strikeStep float64, asOf time.Time, direction string) (bool, string, int64, int64)
}

// OIBreakoutConfig holds all configurable parameters for the OI Breakout Options Buying strategy.
type OIBreakoutConfig struct {
	Symbol                   string
	StrikeStep               float64
	ShiftBuffer              float64
	OIThreshold              int64
	OILookbackCount          int
	OISpikeBars              int
	PEBreakdownMin           float64
	SupportTouchBuffer       float64
	SupportMaxPullback       float64
	SupportMinRetraceCandles int
	SupportMaxCloseAbove     float64
	ResistanceMaxBreakout    float64
	ResistanceRetestWindow   int
	ResistanceMinBodyPct     float64
	ReentryCooldownCandles   int
	TradeStartTime           string
	LastNewTradeTime         string
	InvertOptionType         bool // Buy CE on Put setup, PE on Call setup
}

// DefaultOIBreakoutConfig returns defaults matching the strategy specification.
func DefaultOIBreakoutConfig(symbol string) OIBreakoutConfig {
	if symbol == "" {
		symbol = "NIFTY 50"
	}
	return OIBreakoutConfig{
		Symbol:                   symbol,
		StrikeStep:               100.0,
		ShiftBuffer:              30.0,
		OIThreshold:              1500000,
		OILookbackCount:          3,
		OISpikeBars:              2,
		PEBreakdownMin:           5.0,
		SupportTouchBuffer:       5.0,
		SupportMaxPullback:       50.0,
		SupportMinRetraceCandles: 20,
		SupportMaxCloseAbove:     20.0,
		ResistanceMaxBreakout:    30.0,
		ResistanceRetestWindow:   5,
		ResistanceMinBodyPct:     0.60,
		ReentryCooldownCandles:   5,
		TradeStartTime:           "09:21:00",
		LastNewTradeTime:         "14:45:00",
	}
}

// OIBreakoutSignal represents a confirmed entry signal generated at a 1m candle close,
// to be executed at the open of the next 1m candle.
type OIBreakoutSignal struct {
	Symbol           string    `json:"symbol"`
	Direction        string    `json:"direction"`   // "BULLISH" or "BEARISH"
	OptionType       string    `json:"option_type"` // "CE" or "PE"
	SetupName        string    `json:"setup_name"`  // "PE_BREAKDOWN", "SUPPORT_TRADE", "RESISTANCE_TRADE"
	TargetStrike     float64   `json:"target_strike"`
	LowerStrike      float64   `json:"lower_strike"`
	UpperStrike      float64   `json:"upper_strike"`
	SignalCandleTime time.Time `json:"signal_candle_time"`
	SpotClose        float64   `json:"spot_close"`
	OIReason         string    `json:"oi_reason"`
	OISumOrSpike     int64     `json:"oi_sum_or_spike"`
	OILatestDelta    int64     `json:"oi_latest_delta"`
}

// OIBreakoutStateSnapshot is a read-only view of the engine state for UI/telemetry.
type OIBreakoutStateSnapshot struct {
	Symbol             string  `json:"symbol"`
	Initialized        bool    `json:"initialized"`
	LowerStrike        float64 `json:"lower_strike"`
	UpperStrike        float64 `json:"upper_strike"`
	MarketDirection    string  `json:"market_direction"`
	SupportState       string  `json:"support_state"`
	SupportCandles     int     `json:"support_candles"`
	SupportMinLow      float64 `json:"support_min_low"`
	ResistanceState    string  `json:"resistance_state"`
	ResistanceCandles  int     `json:"resistance_candles"`
	ResistanceTouched  bool    `json:"resistance_touched"`
	CallRetraceState   string  `json:"call_retrace_state"`
	CallRetraceCount   int     `json:"call_retrace_count"`
	PutRetraceState    string  `json:"put_retrace_state"`
	PutRetraceCount    int     `json:"put_retrace_count"`
	CooldownRemaining  int     `json:"cooldown_remaining"`
	HasPendingSignal   bool    `json:"has_pending_signal"`
	PendingSetupName   string  `json:"pending_setup_name,omitempty"`
}

// OIBreakoutAuditEvent captures every setup evaluation, state transition, OI filter rejection, and signal taken.
type OIBreakoutAuditEvent struct {
	EventTime     time.Time `json:"event_time"`
	Symbol        string    `json:"symbol"`
	SetupName     string    `json:"setup_name"`     // PE_BREAKDOWN, SUPPORT_TRADE, RESISTANCE_TRADE, SYSTEM, BOX_SHIFT
	Decision      string    `json:"decision"`       // SIGNAL_TAKEN, SKIPPED_OI_FILTER, STATE_TRANSITION, SKIPPED_GUARD, BOX_SHIFT
	SpotPrice     float64   `json:"spot_price"`
	LowerStrike   float64   `json:"lower_strike"`
	UpperStrike   float64   `json:"upper_strike"`
	TargetStrike  float64   `json:"target_strike"`
	OISumOrSpike  int64     `json:"oi_sum_or_spike"`
	OILatestDelta int64     `json:"oi_latest_delta"`
	OIThreshold   int64     `json:"oi_threshold"`
	Reason        string    `json:"reason"`
}

// OIBreakoutEngine implements the lookahead-free 1m spot + 3m OI state machine for a single symbol.
type OIBreakoutEngine struct {
	mu  sync.RWMutex
	cfg OIBreakoutConfig

	currentDay      string
	initialized     bool
	lowerStrike     float64
	upperStrike     float64
	marketDirection string // "BULLISH" or "BEARISH"
	recent1mCandles []data.Candle
	prevSpotClose   float64

	// Legacy fields kept in sync with snapshot for UI compatibility
	supportState      string // "IDLE" or "RETRACING"
	supportCandles    int
	supportMinLow     float64
	resistanceState   string // "IDLE" or "RETESTING"
	resistanceCandles int
	resistanceTouched bool

	// Call Retracement (Mandatory: Rule 1 touch+pullback<=50+10c reclaim; Rule 2 close above<=50+5pt retest)
	callR1Active     bool
	callR1Candles    int
	callR1MinLow     float64
	callR2Active     bool
	callR2MaxHigh    float64
	callRetraceCount int

	// Put Retracement (Optional: Direct Red breakdown OR Rule 1 / Rule 2)
	putBelowArmed   bool
	putR1Active     bool
	putR1Candles    int
	putR2Active        bool
	putR2MinLow        float64
	putRetraceCount    int
	prevRetraceSummary string

	inPosition        bool
	cooldownRemaining int
	pendingSignal     *OIBreakoutSignal

	lastGuardKey string
	auditHandler func(OIBreakoutAuditEvent)
	recentAudit  []OIBreakoutAuditEvent
}

// NewOIBreakoutEngine creates a new state machine for the configured symbol.
func NewOIBreakoutEngine(cfg OIBreakoutConfig) *OIBreakoutEngine {
	def := DefaultOIBreakoutConfig(cfg.Symbol)
	if cfg.StrikeStep <= 0 {
		cfg.StrikeStep = def.StrikeStep
	}
	if cfg.ShiftBuffer <= 0 {
		cfg.ShiftBuffer = def.ShiftBuffer
	}
	if cfg.OIThreshold <= 0 {
		cfg.OIThreshold = def.OIThreshold
	}
	if cfg.OILookbackCount <= 0 {
		cfg.OILookbackCount = def.OILookbackCount
	}
	if cfg.OISpikeBars <= 0 {
		cfg.OISpikeBars = def.OISpikeBars
	}
	if cfg.PEBreakdownMin <= 0 {
		cfg.PEBreakdownMin = def.PEBreakdownMin
	}
	if cfg.SupportTouchBuffer <= 0 {
		cfg.SupportTouchBuffer = def.SupportTouchBuffer
	}
	if cfg.SupportMaxPullback <= 0 {
		cfg.SupportMaxPullback = def.SupportMaxPullback
	}
	if cfg.SupportMinRetraceCandles <= 0 {
		cfg.SupportMinRetraceCandles = def.SupportMinRetraceCandles
	}
	if cfg.SupportMaxCloseAbove <= 0 {
		cfg.SupportMaxCloseAbove = def.SupportMaxCloseAbove
	}
	if cfg.ResistanceMaxBreakout <= 0 {
		cfg.ResistanceMaxBreakout = def.ResistanceMaxBreakout
	}
	if cfg.ResistanceRetestWindow <= 0 {
		cfg.ResistanceRetestWindow = def.ResistanceRetestWindow
	}
	if cfg.ResistanceMinBodyPct <= 0 {
		cfg.ResistanceMinBodyPct = def.ResistanceMinBodyPct
	}
	if cfg.TradeStartTime == "" {
		cfg.TradeStartTime = def.TradeStartTime
	}
	if cfg.LastNewTradeTime == "" {
		cfg.LastNewTradeTime = def.LastNewTradeTime
	}

	return &OIBreakoutEngine{
		cfg:             cfg,
		supportState:    "IDLE",
		resistanceState: "IDLE",
	}
}

// UpdateConfig updates the engine's configuration parameters safely at runtime.
func (e *OIBreakoutEngine) UpdateConfig(cfg OIBreakoutConfig) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if cfg.StrikeStep > 0 {
		e.cfg.StrikeStep = cfg.StrikeStep
	}
	if cfg.ShiftBuffer > 0 {
		e.cfg.ShiftBuffer = cfg.ShiftBuffer
	}
	if cfg.OIThreshold > 0 {
		e.cfg.OIThreshold = cfg.OIThreshold
	}
	if cfg.OILookbackCount > 0 {
		e.cfg.OILookbackCount = cfg.OILookbackCount
	}
	if cfg.OISpikeBars > 0 {
		e.cfg.OISpikeBars = cfg.OISpikeBars
	}
	if cfg.PEBreakdownMin > 0 {
		e.cfg.PEBreakdownMin = cfg.PEBreakdownMin
	}
	if cfg.SupportTouchBuffer > 0 {
		e.cfg.SupportTouchBuffer = cfg.SupportTouchBuffer
	}
	if cfg.SupportMaxPullback > 0 {
		e.cfg.SupportMaxPullback = cfg.SupportMaxPullback
	}
	if cfg.SupportMinRetraceCandles > 0 {
		e.cfg.SupportMinRetraceCandles = cfg.SupportMinRetraceCandles
	}
	if cfg.SupportMaxCloseAbove > 0 {
		e.cfg.SupportMaxCloseAbove = cfg.SupportMaxCloseAbove
	}
	if cfg.ResistanceMaxBreakout > 0 {
		e.cfg.ResistanceMaxBreakout = cfg.ResistanceMaxBreakout
	}
	if cfg.ResistanceRetestWindow > 0 {
		e.cfg.ResistanceRetestWindow = cfg.ResistanceRetestWindow
	}
	if cfg.ResistanceMinBodyPct > 0 {
		e.cfg.ResistanceMinBodyPct = cfg.ResistanceMinBodyPct
	}
	if cfg.ReentryCooldownCandles >= 0 {
		e.cfg.ReentryCooldownCandles = cfg.ReentryCooldownCandles
	}
	if cfg.TradeStartTime != "" {
		e.cfg.TradeStartTime = cfg.TradeStartTime
	}
	if cfg.LastNewTradeTime != "" {
		e.cfg.LastNewTradeTime = cfg.LastNewTradeTime
	}
	e.cfg.InvertOptionType = cfg.InvertOptionType
}

// ResetDailyState clears box and setup state for a new trading day.
func (e *OIBreakoutEngine) ResetDailyState() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.resetDailyLocked("")
}

func (e *OIBreakoutEngine) resetDailyLocked(day string) {
	e.currentDay = day
	e.initialized = false
	e.lowerStrike = 0
	e.upperStrike = 0
	e.marketDirection = ""
	e.prevSpotClose = 0
	e.resetRetracementsLocked()
	e.cooldownRemaining = 0
	e.pendingSignal = nil
	e.lastGuardKey = ""
}

func (e *OIBreakoutEngine) resetRetracementsLocked() {
	e.supportState = "IDLE"
	e.supportCandles = 0
	e.supportMinLow = 0
	e.resistanceState = "IDLE"
	e.resistanceCandles = 0
	e.resistanceTouched = false

	e.callR1Active = false
	e.callR1Candles = 0
	e.callR1MinLow = 0
	e.callR2Active = false
	e.callR2MaxHigh = 0
	e.callRetraceCount = 0

	e.putBelowArmed = false
	e.putR1Active = false
	e.putR1Candles = 0
	e.putR2Active = false
	e.putR2MinLow = 0
	e.putRetraceCount = 0
	e.prevRetraceSummary = ""
}

// Seed1mCandles pre-loads up to 420 historical 1m candles (e.g. previous trading day's close)
// so market direction and 100-pt strike selection work accurately from 09:15 AM.
func (e *OIBreakoutEngine) Seed1mCandles(candles []data.Candle) {
	if len(candles) == 0 {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	start := 0
	if len(candles) > 420 {
		start = len(candles) - 420
	}
	e.recent1mCandles = append([]data.Candle(nil), candles[start:]...)
	e.prevSpotClose = e.recent1mCandles[len(e.recent1mCandles)-1].Close
}

// ComputeMarketDirectionAndStrikes scans backward up to 420 1m candles from currentSpot to determine
// whether the last ±30-pt touch around nearest100 came from below (BULLISH) or above (BEARISH),
// and returns (direction, lowerStrike, upperStrike).
func ComputeMarketDirectionAndStrikes(candles []data.Candle, currentSpot, strikeStep float64) (string, float64, float64) {
	if strikeStep <= 0 {
		strikeStep = 100.0
	}
	nearest100 := math.Round(currentSpot/strikeStep) * strikeStep
	lowThresh := nearest100 - 30.0
	highThresh := nearest100 + 30.0

	direction := ""
	start := 0
	if len(candles) > 420 {
		start = len(candles) - 420
	}
	scanEnd := len(candles) - 1
	if len(candles) >= 2 {
		scanEnd = len(candles) - 2
	}
	for i := scanEnd; i >= start; i-- {
		c := candles[i]
		hitLow := c.Low <= lowThresh || c.Close <= lowThresh
		hitHigh := c.High >= highThresh || c.Close >= highThresh
		if hitLow && !hitHigh {
			direction = "BULLISH"
			break
		}
		if hitHigh && !hitLow {
			direction = "BEARISH"
			break
		}
		if hitLow && hitHigh {
			if c.Close >= c.Open {
				direction = "BULLISH"
			} else {
				direction = "BEARISH"
			}
			break
		}
	}
	if direction == "" {
		if len(candles) > start {
			if currentSpot >= candles[start].Open {
				direction = "BULLISH"
			} else {
				direction = "BEARISH"
			}
		} else {
			direction = "BULLISH"
		}
	}

	var lower, upper float64
	if math.Abs(math.Mod(currentSpot, strikeStep)) < 1e-6 {
		if direction == "BEARISH" {
			lower = currentSpot - strikeStep
			upper = currentSpot
		} else {
			lower = currentSpot
			upper = currentSpot + strikeStep
		}
	} else {
		lower = math.Floor(currentSpot/strikeStep) * strikeStep
		upper = lower + strikeStep
	}
	return direction, lower, upper
}

// SetAuditHandler registers a callback invoked asynchronously/inline whenever an audit event occurs.
func (e *OIBreakoutEngine) SetAuditHandler(fn func(OIBreakoutAuditEvent)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.auditHandler = fn
}

// GetRecentAuditEvents returns a copy of the most recent in-memory audit events (up to 200).
func (e *OIBreakoutEngine) GetRecentAuditEvents() []OIBreakoutAuditEvent {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]OIBreakoutAuditEvent, len(e.recentAudit))
	copy(out, e.recentAudit)
	return out
}

func (e *OIBreakoutEngine) emitAuditLocked(ev OIBreakoutAuditEvent) {
	if ev.Symbol == "" {
		ev.Symbol = e.cfg.Symbol
	}
	if ev.LowerStrike == 0 {
		ev.LowerStrike = e.lowerStrike
	}
	if ev.UpperStrike == 0 {
		ev.UpperStrike = e.upperStrike
	}
	if ev.OIThreshold == 0 {
		ev.OIThreshold = e.cfg.OIThreshold
	}
	e.recentAudit = append(e.recentAudit, ev)
	if len(e.recentAudit) > 200 {
		e.recentAudit = e.recentAudit[len(e.recentAudit)-200:]
	}
	if e.auditHandler != nil {
		e.auditHandler(ev)
	}
}

// SetInPosition updates whether an active option position is open for this symbol.
// When transitioning from true -> false, starts the re-entry cooldown.
func (e *OIBreakoutEngine) SetInPosition(inPos bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.inPosition && !inPos {
		e.cooldownRemaining = e.cfg.ReentryCooldownCandles
		e.supportState = "IDLE"
		e.supportCandles = 0
		e.resistanceState = "IDLE"
		e.resistanceCandles = 0
		e.resistanceTouched = false
	}
	e.inPosition = inPos
}

// GetStateSnapshot returns a thread-safe copy of the current state machine snapshot.
func (e *OIBreakoutEngine) GetStateSnapshot() OIBreakoutStateSnapshot {
	e.mu.RLock()
	defer e.mu.RUnlock()
	snap := OIBreakoutStateSnapshot{
		Symbol:            e.cfg.Symbol,
		Initialized:       e.initialized,
		LowerStrike:       e.lowerStrike,
		UpperStrike:       e.upperStrike,
		MarketDirection:   e.marketDirection,
		SupportState:      e.supportState,
		SupportCandles:    e.supportCandles,
		SupportMinLow:     e.supportMinLow,
		ResistanceState:   e.resistanceState,
		ResistanceCandles: e.resistanceCandles,
		ResistanceTouched: e.resistanceTouched,
		CallRetraceCount:  e.callRetraceCount,
		PutRetraceCount:   e.putRetraceCount,
		CooldownRemaining: e.cooldownRemaining,
		HasPendingSignal:  e.pendingSignal != nil,
	}
	if e.callR1Active {
		snap.CallRetraceState = fmt.Sprintf("RULE1 (%d/10)", e.callR1Candles)
	} else if e.callR2Active {
		snap.CallRetraceState = "RULE2 (RETEST)"
	} else {
		snap.CallRetraceState = "IDLE"
	}
	if e.putR1Active {
		snap.PutRetraceState = fmt.Sprintf("RULE1 (%d/10)", e.putR1Candles)
	} else if e.putR2Active {
		snap.PutRetraceState = "RULE2 (RETEST)"
	} else {
		snap.PutRetraceState = "IDLE"
	}
	if e.pendingSignal != nil {
		snap.PendingSetupName = e.pendingSignal.SetupName
	}
	return snap
}

// ConsumePendingSignal returns and clears any pending signal queued from the previous 1m candle close,
// intended to be executed at the open of the next 1m candle (zero lookahead bias).
func (e *OIBreakoutEngine) ConsumePendingSignal() *OIBreakoutSignal {
	e.mu.Lock()
	defer e.mu.Unlock()
	sig := e.pendingSignal
	e.pendingSignal = nil
	return sig
}

// On1mCandleClose processes a completed 1-minute spot candle and evaluates range shifts and entry setups.
// If a setup + OI filter confirms, it queues a PendingSignal (returned as well for logging/inspection)
// to be executed at the open of the next 1m candle.
func (e *OIBreakoutEngine) On1mCandleClose(candle *data.Candle, oiProvider OIFilterProvider) *OIBreakoutSignal {
	if candle == nil || candle.Close <= 0 || candle.Open <= 0 {
		return nil
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	cTime := data.NormalizeToIST(candle.Time)
	dayStr := cTime.Format("2006-01-02")
	if e.currentDay != dayStr {
		e.resetDailyLocked(dayStr)
	}

	// Append to rolling 420-candle 1m lookback buffer
	e.recent1mCandles = append(e.recent1mCandles, *candle)
	if len(e.recent1mCandles) > 420 {
		e.recent1mCandles = e.recent1mCandles[len(e.recent1mCandles)-420:]
	}

	// 1 & 2. Common Ground: 420-candle backward market direction & 100-pt Strike Selection
	dir, candLower, candUpper := ComputeMarketDirectionAndStrikes(e.recent1mCandles, candle.Close, e.cfg.StrikeStep)
	e.marketDirection = dir
	if !e.initialized {
		e.lowerStrike = candLower
		e.upperStrike = candUpper
		e.initialized = true
	} else {
		// Keep active [lowerStrike, upperStrike] stable across breakouts/retracements;
		// shift only when spot moves beyond ±ShiftBuffer (or ±50 pts if retracement is active).
		shiftBuf := e.cfg.ShiftBuffer
		if (e.callR1Active || e.callR2Active || e.putR1Active || e.putR2Active) && shiftBuf < 50.0 {
			shiftBuf = 50.0
		}
		if candle.Close > e.upperStrike+shiftBuf || candle.Close < e.lowerStrike-shiftBuf {
			prevLower, prevUpper := e.lowerStrike, e.upperStrike
			if candLower != prevLower || candUpper != prevUpper {
				e.lowerStrike = candLower
				e.upperStrike = candUpper
				e.resetRetracementsLocked()
				e.emitAuditLocked(OIBreakoutAuditEvent{
					EventTime:    cTime.Add(1 * time.Minute),
					SetupName:    "BOX_SHIFT",
					Decision:     "BOX_SHIFT",
					SpotPrice:    candle.Close,
					LowerStrike:  candLower,
					UpperStrike:  candUpper,
					TargetStrike: candLower,
					Reason:       fmt.Sprintf("Box updated %.0f-%.0f -> %.0f-%.0f (Direction=%s, Spot=%.2f)", prevLower, prevUpper, candLower, candUpper, dir, candle.Close),
				})
			}
		}
	}

	prevClose := e.prevSpotClose
	e.prevSpotClose = candle.Close

	if e.cooldownRemaining > 0 {
		e.cooldownRemaining--
	}

	// Candle close timestamp = candle.Time + 1 minute (since Candle.Time is candle start)
	closeTime := cTime.Add(1 * time.Minute)

	// 3. Guard: skip setup evaluation if in position, cooling down, pending signal, or outside entry window
	if e.inPosition || e.cooldownRemaining > 0 || e.pendingSignal != nil {
		guardKey := "IN_POSITION"
		guardReason := "Skipped: active OI Breakout position is already open"
		if e.pendingSignal != nil {
			guardKey = "PENDING_SIGNAL"
			guardReason = fmt.Sprintf("Skipped: %s signal already queued for next 1m open", e.pendingSignal.SetupName)
		} else if e.cooldownRemaining > 0 {
			guardKey = "COOLDOWN"
			guardReason = fmt.Sprintf("Skipped: re-entry cooldown active (%d candles remaining)", e.cooldownRemaining)
		}
		levelBreak := e.initialized && (candle.Close > e.upperStrike || candle.Close < e.lowerStrike)
		if e.lastGuardKey != guardKey || levelBreak {
			e.lastGuardKey = guardKey
			e.emitAuditLocked(OIBreakoutAuditEvent{
				EventTime:    closeTime,
				SetupName:    "SYSTEM",
				Decision:     "SKIPPED_GUARD",
				SpotPrice:    candle.Close,
				LowerStrike:  e.lowerStrike,
				UpperStrike:  e.upperStrike,
				TargetStrike: e.upperStrike,
				Reason:       fmt.Sprintf("%s [Box %.0f-%.0f | Dir=%s]", guardReason, e.lowerStrike, e.upperStrike, e.marketDirection),
			})
		}
		return nil
	}

	secOfDay := closeTime.Hour()*3600 + closeTime.Minute()*60 + closeTime.Second()
	startSec := data.ParseTimeToSeconds(e.cfg.TradeStartTime)
	endSec := data.ParseTimeToSeconds(e.cfg.LastNewTradeTime)
	if secOfDay < startSec || secOfDay > endSec {
		if e.lastGuardKey != "OUTSIDE_WINDOW" {
			e.lastGuardKey = "OUTSIDE_WINDOW"
			e.emitAuditLocked(OIBreakoutAuditEvent{
				EventTime: closeTime,
				SetupName: "SYSTEM",
				Decision:  "SKIPPED_GUARD",
				SpotPrice: candle.Close,
				Reason:    fmt.Sprintf("Skipped: candle close %s outside trading window (%s - %s)", closeTime.Format("15:04:05"), e.cfg.TradeStartTime, e.cfg.LastNewTradeTime),
			})
		}
		return nil
	}
	e.lastGuardKey = ""

	if oiProvider == nil {
		return nil
	}

	triggerSignal := func(sig *OIBreakoutSignal, auditReason string) *OIBreakoutSignal {
		if e.cfg.InvertOptionType {
			if sig.OptionType == "PE" {
				sig.OptionType = "CE"
				sig.Direction = "BULLISH"
			} else {
				sig.OptionType = "PE"
				sig.Direction = "BEARISH"
			}
			sig.SetupName = sig.SetupName + "_INV"
			auditReason = "[INV -> " + sig.OptionType + "] " + auditReason
		}
		if e.prevRetraceSummary != "" {
			auditReason = fmt.Sprintf("%s | Prev Retrace: %s", auditReason, e.prevRetraceSummary)
		}
		e.pendingSignal = sig
		e.emitAuditLocked(OIBreakoutAuditEvent{
			EventTime:     closeTime,
			SetupName:     sig.SetupName,
			Decision:      "SIGNAL_TAKEN",
			SpotPrice:     candle.Close,
			LowerStrike:   e.lowerStrike,
			UpperStrike:   e.upperStrike,
			TargetStrike:  sig.TargetStrike,
			OISumOrSpike:  sig.OISumOrSpike,
			OILatestDelta: sig.OILatestDelta,
			Reason:        auditReason,
		})
		e.prevRetraceSummary = fmt.Sprintf("%s triggered@%s (Spot=%.2f, Box=%.0f-%.0f)", sig.SetupName, closeTime.Format("15:04"), candle.Close, e.lowerStrike, e.upperStrike)
		e.resetRetracementsLocked()
		return sig
	}

	// 4. Strategy 1: Change in Difference (Put: direct Red breakdown or Retrace 1/2; Call: mandatory Retrace 1/2)
	isRed := candle.Close < candle.Open
	isGreen := candle.Close > candle.Open

	evaluateOI := func(dir string, strike float64) (bool, string, int64, int64) {
		if ts, ok := oiProvider.(ThreeStrikeOIFilterProvider); ok {
			return ts.EvaluateThreeStrikeOIFilter(e.cfg.Symbol, e.lowerStrike, e.upperStrike, 0, closeTime, dir)
		}
		return oiProvider.EvaluateOIFilter(e.cfg.Symbol, strike, closeTime, dir, e.cfg.OIThreshold, e.cfg.OILookbackCount, e.cfg.OISpikeBars)
	}

	// --- PUT SIDE (BEARISH -> PE) ---
	crossedBelowLower := candle.Close < e.lowerStrike && (prevClose == 0 || prevClose >= e.lowerStrike || candle.Open >= e.lowerStrike)
	if !e.putR1Active && crossedBelowLower && isRed {
		ok, reason, sum3, latest := evaluateOI("BEARISH", e.lowerStrike)
		if ok {
			return triggerSignal(&OIBreakoutSignal{
				Symbol:           e.cfg.Symbol,
				Direction:        "BEARISH",
				OptionType:       "PE",
				SetupName:        "PE_BREAKDOWN",
				TargetStrike:     e.lowerStrike,
				LowerStrike:      e.lowerStrike,
				UpperStrike:      e.upperStrike,
				SignalCandleTime: closeTime,
				SpotClose:        candle.Close,
				OIReason:         reason,
				OISumOrSpike:     sum3,
				OILatestDelta:    latest,
			}, fmt.Sprintf("PE Direct Red Breakdown: Spot %.2f < %.0f & Bearish 3-Strike OI (%s)", candle.Close, e.lowerStrike, reason))
		}
		e.emitAuditLocked(OIBreakoutAuditEvent{
			EventTime:     closeTime,
			SetupName:     "PE_BREAKDOWN",
			Decision:      "SKIPPED_OI_FILTER",
			SpotPrice:     candle.Close,
			LowerStrike:   e.lowerStrike,
			UpperStrike:   e.upperStrike,
			TargetStrike:  e.lowerStrike,
			OISumOrSpike:  sum3,
			OILatestDelta: latest,
			Reason:        fmt.Sprintf("PE Red Breakdown (Spot %.2f < %.0f) rejected by 3-Strike OI: %s", candle.Close, e.lowerStrike, reason),
		})
	} else if crossedBelowLower && !isRed {
		e.emitAuditLocked(OIBreakoutAuditEvent{
			EventTime:    closeTime,
			SetupName:    "PE_BREAKDOWN",
			Decision:     "STATE_TRANSITION",
			SpotPrice:    candle.Close,
			LowerStrike:  e.lowerStrike,
			UpperStrike:  e.upperStrike,
			TargetStrike: e.lowerStrike,
			Reason:       fmt.Sprintf("Spot %.2f closed below %.0f but candle is not Red (O=%.2f, C=%.2f)", candle.Close, e.lowerStrike, candle.Open, candle.Close),
		})
	}

	// Put Retracement Rule 1 (touch lowerStrike -> close below within 10 candles, Red, max 3 retracements)
	if e.putR1Active {
		e.putR1Candles++
		if candle.Close < e.lowerStrike && isRed {
			ok, reason, sum3, latest := evaluateOI("BEARISH", e.lowerStrike)
			if ok {
				return triggerSignal(&OIBreakoutSignal{
					Symbol:           e.cfg.Symbol,
					Direction:        "BEARISH",
					OptionType:       "PE",
					SetupName:        "PE_RETRACE_1",
					TargetStrike:     e.lowerStrike,
					LowerStrike:      e.lowerStrike,
					UpperStrike:      e.upperStrike,
					SignalCandleTime: closeTime,
					SpotClose:        candle.Close,
					OIReason:         reason,
					OISumOrSpike:     sum3,
					OILatestDelta:    latest,
				}, fmt.Sprintf("PE Retrace Rule 1 (#%d, %d/10c): Spot %.2f < %.0f & Bearish OI (%s)", e.putRetraceCount, e.putR1Candles, candle.Close, e.lowerStrike, reason))
			}
			e.emitAuditLocked(OIBreakoutAuditEvent{
				EventTime:     closeTime,
				SetupName:     "PE_RETRACE_1",
				Decision:      "SKIPPED_OI_FILTER",
				SpotPrice:     candle.Close,
				LowerStrike:   e.lowerStrike,
				UpperStrike:   e.upperStrike,
				TargetStrike:  e.lowerStrike,
				OISumOrSpike:  sum3,
				OILatestDelta: latest,
				Reason:        fmt.Sprintf("PE Retrace Rule 1 (#%d) rejected by 3-Strike OI: %s", e.putRetraceCount, reason),
			})
		} else if e.putR1Candles >= 10 {
			e.putR1Active = false
			e.emitAuditLocked(OIBreakoutAuditEvent{
				EventTime:    closeTime,
				SetupName:    "PE_RETRACE_1",
				Decision:     "STATE_TRANSITION",
				SpotPrice:    candle.Close,
				TargetStrike: e.lowerStrike,
				Reason:       "PE Retrace Rule 1 expired after 10 candles without Red close below lower strike",
			})
		}
	} else if e.putBelowArmed && candle.High >= e.lowerStrike {
		if e.putRetraceCount < 3 {
			e.putRetraceCount++
			e.putR1Active = true
			e.putR1Candles = 0
			e.emitAuditLocked(OIBreakoutAuditEvent{
				EventTime:    closeTime,
				SetupName:    "PE_RETRACE_1",
				Decision:     "STATE_TRANSITION",
				SpotPrice:    candle.Close,
				TargetStrike: e.lowerStrike,
				Reason:       fmt.Sprintf("PE Retrace Rule 1 armed (#%d/3): High %.2f touched %.0f", e.putRetraceCount, candle.High, e.lowerStrike),
			})
			if candle.Close < e.lowerStrike && isRed {
				ok, reason, sum3, latest := evaluateOI("BEARISH", e.lowerStrike)
				if ok {
					return triggerSignal(&OIBreakoutSignal{
						Symbol:           e.cfg.Symbol,
						Direction:        "BEARISH",
						OptionType:       "PE",
						SetupName:        "PE_RETRACE_1",
						TargetStrike:     e.lowerStrike,
						LowerStrike:      e.lowerStrike,
						UpperStrike:      e.upperStrike,
						SignalCandleTime: closeTime,
						SpotClose:        candle.Close,
						OIReason:         reason,
						OISumOrSpike:     sum3,
						OILatestDelta:    latest,
					}, fmt.Sprintf("PE Retrace Rule 1 same-candle (#%d): Spot %.2f < %.0f & Bearish OI (%s)", e.putRetraceCount, candle.Close, e.lowerStrike, reason))
				}
			}
		}
	}

	// Put Retracement Rule 2 (excursion <= 50 pts below lowerStrike, retest within 5-pt buffer, Red close below)
	if e.putR2Active {
		if candle.Low < e.putR2MinLow {
			e.putR2MinLow = candle.Low
		}
		if e.lowerStrike-e.putR2MinLow > 50.0 {
			e.putR2Active = false
			e.emitAuditLocked(OIBreakoutAuditEvent{
				EventTime:    closeTime,
				SetupName:    "PE_RETRACE_2",
				Decision:     "STATE_TRANSITION",
				SpotPrice:    candle.Close,
				TargetStrike: e.lowerStrike,
				Reason:       fmt.Sprintf("PE Retrace Rule 2 aborted: excursion %.2f pts > 50 pts below %.0f", e.lowerStrike-e.putR2MinLow, e.lowerStrike),
			})
		} else if candle.High >= e.lowerStrike-5.0 && candle.Close < e.lowerStrike && isRed {
			ok, reason, sum3, latest := evaluateOI("BEARISH", e.lowerStrike)
			if ok {
				return triggerSignal(&OIBreakoutSignal{
					Symbol:           e.cfg.Symbol,
					Direction:        "BEARISH",
					OptionType:       "PE",
					SetupName:        "PE_RETRACE_2",
					TargetStrike:     e.lowerStrike,
					LowerStrike:      e.lowerStrike,
					UpperStrike:      e.upperStrike,
					SignalCandleTime: closeTime,
					SpotClose:        candle.Close,
					OIReason:         reason,
					OISumOrSpike:     sum3,
					OILatestDelta:    latest,
				}, fmt.Sprintf("PE Retrace Rule 2: 5pt buffer retest at %.2f & Red close %.2f < %.0f (%s)", candle.High, candle.Close, e.lowerStrike, reason))
			}
			e.emitAuditLocked(OIBreakoutAuditEvent{
				EventTime:     closeTime,
				SetupName:     "PE_RETRACE_2",
				Decision:      "SKIPPED_OI_FILTER",
				SpotPrice:     candle.Close,
				TargetStrike:  e.lowerStrike,
				OISumOrSpike:  sum3,
				OILatestDelta: latest,
				Reason:        fmt.Sprintf("PE Retrace Rule 2 buffer retest rejected by 3-Strike OI: %s", reason),
			})
		}
	}

	if candle.Close < e.lowerStrike {
		e.putBelowArmed = true
		if !e.putR2Active && e.lowerStrike-candle.Low <= 50.0 {
			e.putR2Active = true
			e.putR2MinLow = candle.Low
		}
	}

	// --- CALL SIDE (BULLISH -> CE, Retracement MANDATORY) ---
	// Call Retracement Rule 1 (touch upperStrike, pullback <= 50 pts, Green close above within 10 candles, max 3 retracements)
	if e.callR1Active {
		e.callR1Candles++
		if candle.Low < e.callR1MinLow {
			e.callR1MinLow = candle.Low
		}
		if e.upperStrike-e.callR1MinLow > 50.0 {
			e.callR1Active = false
			e.emitAuditLocked(OIBreakoutAuditEvent{
				EventTime:    closeTime,
				SetupName:    "CE_RETRACE_1",
				Decision:     "STATE_TRANSITION",
				SpotPrice:    candle.Close,
				TargetStrike: e.upperStrike,
				Reason:       fmt.Sprintf("CE Retrace Rule 1 aborted: pullback %.2f pts > 50 pts below %.0f", e.upperStrike-e.callR1MinLow, e.upperStrike),
			})
		} else if candle.Close > e.upperStrike && isGreen {
			ok, reason, sum3, latest := evaluateOI("BULLISH", e.upperStrike)
			if ok {
				return triggerSignal(&OIBreakoutSignal{
					Symbol:           e.cfg.Symbol,
					Direction:        "BULLISH",
					OptionType:       "CE",
					SetupName:        "CE_RETRACE_1",
					TargetStrike:     e.upperStrike,
					LowerStrike:      e.lowerStrike,
					UpperStrike:      e.upperStrike,
					SignalCandleTime: closeTime,
					SpotClose:        candle.Close,
					OIReason:         reason,
					OISumOrSpike:     sum3,
					OILatestDelta:    latest,
				}, fmt.Sprintf("CE Retrace Rule 1 (#%d, %d/10c): Green close %.2f > %.0f & Bullish 3-Strike OI (%s)", e.callRetraceCount, e.callR1Candles, candle.Close, e.upperStrike, reason))
			}
			e.emitAuditLocked(OIBreakoutAuditEvent{
				EventTime:     closeTime,
				SetupName:     "CE_RETRACE_1",
				Decision:      "SKIPPED_OI_FILTER",
				SpotPrice:     candle.Close,
				TargetStrike:  e.upperStrike,
				OISumOrSpike:  sum3,
				OILatestDelta: latest,
				Reason:        fmt.Sprintf("CE Retrace Rule 1 (#%d) rejected by 3-Strike OI: %s", e.callRetraceCount, reason),
			})
		} else if e.callR1Candles >= 10 {
			e.callR1Active = false
			e.emitAuditLocked(OIBreakoutAuditEvent{
				EventTime:    closeTime,
				SetupName:    "CE_RETRACE_1",
				Decision:     "STATE_TRANSITION",
				SpotPrice:    candle.Close,
				TargetStrike: e.upperStrike,
				Reason:       "CE Retrace Rule 1 expired after 10 candles without Green close above upper strike",
			})
		}
	} else if candle.High >= e.upperStrike && candle.Close <= e.upperStrike && e.callRetraceCount < 3 {
		e.callRetraceCount++
		e.callR1Active = true
		e.callR1Candles = 0
		e.callR1MinLow = candle.Low
		e.supportState = "RETRACING"
		prevInfo := ""
		if e.prevRetraceSummary != "" {
			prevInfo = " | Prev Retrace: " + e.prevRetraceSummary
		}
		e.emitAuditLocked(OIBreakoutAuditEvent{
			EventTime:    closeTime,
			SetupName:    "CE_RETRACE_1",
			Decision:     "STATE_TRANSITION",
			SpotPrice:    candle.Close,
			LowerStrike:  e.lowerStrike,
			UpperStrike:  e.upperStrike,
			TargetStrike: e.upperStrike,
			Reason:       fmt.Sprintf("CE Retrace Rule 1 armed (#%d/3): High %.2f touched %.0f & closed <= %.0f [Box %.0f-%.0f]%s", e.callRetraceCount, candle.High, e.upperStrike, e.upperStrike, e.lowerStrike, e.upperStrike, prevInfo),
		})
		e.prevRetraceSummary = fmt.Sprintf("CE_RETRACE_1 #%d armed@%s (Low=%.2f, Box=%.0f-%.0f)", e.callRetraceCount, closeTime.Format("15:04"), candle.Low, e.lowerStrike, e.upperStrike)
	}

	// Call Retracement Rule 2 (close above upperStrike <= 50 pts, pullback to upperStrike + 5 buffer, Green close above)
	if e.callR2Active {
		if candle.High > e.callR2MaxHigh {
			e.callR2MaxHigh = candle.High
		}
		if e.callR2MaxHigh-e.upperStrike > 50.0 {
			e.callR2Active = false
			e.resistanceState = "IDLE"
			e.emitAuditLocked(OIBreakoutAuditEvent{
				EventTime:    closeTime,
				SetupName:    "CE_RETRACE_2",
				Decision:     "STATE_TRANSITION",
				SpotPrice:    candle.Close,
				TargetStrike: e.upperStrike,
				Reason:       fmt.Sprintf("CE Retrace Rule 2 aborted: excursion %.2f pts > 50 pts above %.0f", e.callR2MaxHigh-e.upperStrike, e.upperStrike),
			})
		} else if candle.Low <= e.upperStrike+5.0 && candle.Close > e.upperStrike && isGreen {
			ok, reason, sum3, latest := evaluateOI("BULLISH", e.upperStrike)
			if ok {
				return triggerSignal(&OIBreakoutSignal{
					Symbol:           e.cfg.Symbol,
					Direction:        "BULLISH",
					OptionType:       "CE",
					SetupName:        "CE_RETRACE_2",
					TargetStrike:     e.upperStrike,
					LowerStrike:      e.lowerStrike,
					UpperStrike:      e.upperStrike,
					SignalCandleTime: closeTime,
					SpotClose:        candle.Close,
					OIReason:         reason,
					OISumOrSpike:     sum3,
					OILatestDelta:    latest,
				}, fmt.Sprintf("CE Retrace Rule 2: 5pt buffer retest at %.2f & Green close %.2f > %.0f (%s)", candle.Low, candle.Close, e.upperStrike, reason))
			}
			e.emitAuditLocked(OIBreakoutAuditEvent{
				EventTime:     closeTime,
				SetupName:     "CE_RETRACE_2",
				Decision:      "SKIPPED_OI_FILTER",
				SpotPrice:     candle.Close,
				TargetStrike:  e.upperStrike,
				OISumOrSpike:  sum3,
				OILatestDelta: latest,
				Reason:        fmt.Sprintf("CE Retrace Rule 2 buffer retest rejected by 3-Strike OI: %s", reason),
			})
		}
	} else if candle.Close > e.upperStrike && candle.High-e.upperStrike <= 50.0 && e.callRetraceCount < 3 {
		e.callRetraceCount++
		e.callR2Active = true
		e.callR2MaxHigh = candle.High
		e.resistanceState = "RETESTING"
		prevInfo := ""
		if e.prevRetraceSummary != "" {
			prevInfo = " | Prev Retrace: " + e.prevRetraceSummary
		}
		e.emitAuditLocked(OIBreakoutAuditEvent{
			EventTime:    closeTime,
			SetupName:    "CE_RETRACE_2",
			Decision:     "STATE_TRANSITION",
			SpotPrice:    candle.Close,
			LowerStrike:  e.lowerStrike,
			UpperStrike:  e.upperStrike,
			TargetStrike: e.upperStrike,
			Reason:       fmt.Sprintf("CE Retrace Rule 2 armed (#%d/3): Spot %.2f closed above %.0f (<= +50 pts) [Box %.0f-%.0f]; retracement mandatory (awaiting <= %.0f retest)%s", e.callRetraceCount, candle.Close, e.upperStrike, e.lowerStrike, e.upperStrike, e.upperStrike+5.0, prevInfo),
		})
		e.prevRetraceSummary = fmt.Sprintf("CE_RETRACE_2 #%d armed@%s (Close=%.2f, Box=%.0f-%.0f)", e.callRetraceCount, closeTime.Format("15:04"), candle.Close, e.lowerStrike, e.upperStrike)
	}

	return nil
}

// FormatSetupLabel returns a human-readable label for a setup name.
func FormatSetupLabel(setupName string) string {
	switch strings.ToUpper(strings.TrimSpace(setupName)) {
	case "PE_BREAKDOWN":
		return "PE Breakdown (Direct Red)"
	case "PE_RETRACE_1":
		return "PE Retrace Rule 1"
	case "PE_RETRACE_2":
		return "PE Retrace Rule 2 (5pt Buffer)"
	case "CE_RETRACE_1":
		return "CE Retrace Rule 1"
	case "CE_RETRACE_2":
		return "CE Retrace Rule 2 (5pt Buffer)"
	case "SUPPORT_TRADE":
		return "Support Trade (Reclaim)"
	case "RESISTANCE_TRADE":
		return "Resistance Trade (Retest)"
	default:
		return fmt.Sprintf("OI Setup (%s)", setupName)
	}
}
