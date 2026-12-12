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
	SupportState       string  `json:"support_state"`
	SupportCandles     int     `json:"support_candles"`
	SupportMinLow      float64 `json:"support_min_low"`
	ResistanceState    string  `json:"resistance_state"`
	ResistanceCandles  int     `json:"resistance_candles"`
	ResistanceTouched  bool    `json:"resistance_touched"`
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

	currentDay  string
	initialized bool
	lowerStrike float64
	upperStrike float64

	// Support Trade (Setup A: Rejection & Reclaim -> Buy CE)
	supportState      string // "IDLE" or "RETRACING"
	supportCandles    int
	supportMinLow     float64

	// Resistance Trade (Setup B: Breakout & Retest -> Buy CE)
	resistanceState   string // "IDLE" or "RETESTING"
	resistanceCandles int
	resistanceTouched bool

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
	e.supportState = "IDLE"
	e.supportCandles = 0
	e.supportMinLow = 0
	e.resistanceState = "IDLE"
	e.resistanceCandles = 0
	e.resistanceTouched = false
	e.cooldownRemaining = 0
	e.pendingSignal = nil
	e.lastGuardKey = ""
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
		SupportState:      e.supportState,
		SupportCandles:    e.supportCandles,
		SupportMinLow:     e.supportMinLow,
		ResistanceState:   e.resistanceState,
		ResistanceCandles: e.resistanceCandles,
		ResistanceTouched: e.resistanceTouched,
		CooldownRemaining: e.cooldownRemaining,
		HasPendingSignal:  e.pendingSignal != nil,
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

	// 1. Box Initialization on first 1m candle of the day
	if !e.initialized {
		e.lowerStrike = math.Floor(candle.Open/e.cfg.StrikeStep) * e.cfg.StrikeStep
		e.upperStrike = e.lowerStrike + e.cfg.StrikeStep
		e.initialized = true
	}

	if e.cooldownRemaining > 0 {
		e.cooldownRemaining--
	}

	// 2. Dynamic Range Shift (+/- SHIFT_BUFFER beyond active box)
	shifted := false
	prevLower, prevUpper := e.lowerStrike, e.upperStrike
	for candle.Close > e.upperStrike+e.cfg.ShiftBuffer {
		e.lowerStrike += e.cfg.StrikeStep
		e.upperStrike += e.cfg.StrikeStep
		shifted = true
	}
	for candle.Close < e.lowerStrike-e.cfg.ShiftBuffer {
		e.lowerStrike -= e.cfg.StrikeStep
		e.upperStrike -= e.cfg.StrikeStep
		shifted = true
	}
	if shifted {
		e.supportState = "IDLE"
		e.supportCandles = 0
		e.supportMinLow = 0
		e.resistanceState = "IDLE"
		e.resistanceCandles = 0
		e.resistanceTouched = false
		e.emitAuditLocked(OIBreakoutAuditEvent{
			EventTime: cTime.Add(1 * time.Minute),
			SetupName: "BOX_SHIFT",
			Decision:  "BOX_SHIFT",
			SpotPrice: candle.Close,
			Reason:    fmt.Sprintf("Box shifted from %.0f-%.0f to %.0f-%.0f (Spot %.2f crossed ±%.0f buffer)", prevLower, prevUpper, e.lowerStrike, e.upperStrike, candle.Close, e.cfg.ShiftBuffer),
		})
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
		if e.lastGuardKey != guardKey {
			e.lastGuardKey = guardKey
			e.emitAuditLocked(OIBreakoutAuditEvent{
				EventTime: closeTime,
				SetupName: "SYSTEM",
				Decision:  "SKIPPED_GUARD",
				SpotPrice: candle.Close,
				Reason:    guardReason,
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

	// 4. Setup 1: PE Breakdown Trade (Close <= LOWER_STRIKE - PE_BREAKDOWN_MIN + Bearish OI at LOWER_STRIKE)
	if candle.Close <= e.lowerStrike-e.cfg.PEBreakdownMin {
		ok, reason, sumOrSpike, latest := oiProvider.EvaluateOIFilter(
			e.cfg.Symbol, e.lowerStrike, closeTime, "BEARISH",
			e.cfg.OIThreshold, e.cfg.OILookbackCount, e.cfg.OISpikeBars,
		)
		if ok {
			sig := &OIBreakoutSignal{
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
				OISumOrSpike:     sumOrSpike,
				OILatestDelta:    latest,
			}
			e.pendingSignal = sig
			e.emitAuditLocked(OIBreakoutAuditEvent{
				EventTime:     closeTime,
				SetupName:     "PE_BREAKDOWN",
				Decision:      "SIGNAL_TAKEN",
				SpotPrice:     candle.Close,
				TargetStrike:  e.lowerStrike,
				OISumOrSpike:  sumOrSpike,
				OILatestDelta: latest,
				Reason:        fmt.Sprintf("PE Breakdown confirmed: Spot %.2f <= %.0f (-%.0f pts) & Bearish OI confirmed (%s)", candle.Close, e.lowerStrike-e.cfg.PEBreakdownMin, e.cfg.PEBreakdownMin, reason),
			})
			return sig
		}
		e.emitAuditLocked(OIBreakoutAuditEvent{
			EventTime:     closeTime,
			SetupName:     "PE_BREAKDOWN",
			Decision:      "SKIPPED_OI_FILTER",
			SpotPrice:     candle.Close,
			TargetStrike:  e.lowerStrike,
			OISumOrSpike:  sumOrSpike,
			OILatestDelta: latest,
			Reason:        fmt.Sprintf("PE Breakdown price triggered (Spot %.2f <= %.0f) but rejected by Bearish OI filter: %s", candle.Close, e.lowerStrike-e.cfg.PEBreakdownMin, reason),
		})
	}

	// 5. Setup 2: Support Trade (formerly Setup A — Touch UPPER_STRIKE, pullback <= 50 pts for >= 20 candles, reclaim <= +20 pts -> Buy CE)
	if e.supportState == "IDLE" {
		if candle.High >= e.upperStrike-e.cfg.SupportTouchBuffer && candle.Close <= e.upperStrike {
			e.supportState = "RETRACING"
			e.supportCandles = 0
			e.supportMinLow = candle.Low
			e.emitAuditLocked(OIBreakoutAuditEvent{
				EventTime:    closeTime,
				SetupName:    "SUPPORT_TRADE",
				Decision:     "STATE_TRANSITION",
				SpotPrice:    candle.Close,
				TargetStrike: e.upperStrike,
				Reason:       fmt.Sprintf("Support Trade armed (RETRACING): High %.2f touched %.0f zone & closed <= %.0f", candle.High, e.upperStrike-e.cfg.SupportTouchBuffer, e.upperStrike),
			})
		}
	} else if e.supportState == "RETRACING" {
		e.supportCandles++
		if candle.Low < e.supportMinLow {
			e.supportMinLow = candle.Low
		}
		pullback := e.upperStrike - e.supportMinLow
		if pullback > e.cfg.SupportMaxPullback {
			e.emitAuditLocked(OIBreakoutAuditEvent{
				EventTime:    closeTime,
				SetupName:    "SUPPORT_TRADE",
				Decision:     "STATE_TRANSITION",
				SpotPrice:    candle.Close,
				TargetStrike: e.upperStrike,
				Reason:       fmt.Sprintf("Support Trade aborted: pullback %.2f pts exceeded max %.0f pts (MinLow %.2f)", pullback, e.cfg.SupportMaxPullback, e.supportMinLow),
			})
			e.supportState = "IDLE"
			e.supportCandles = 0
			e.supportMinLow = 0
		} else if e.supportCandles < e.cfg.SupportMinRetraceCandles && candle.Close > e.upperStrike+e.cfg.SupportMaxCloseAbove {
			e.emitAuditLocked(OIBreakoutAuditEvent{
				EventTime:    closeTime,
				SetupName:    "SUPPORT_TRADE",
				Decision:     "STATE_TRANSITION",
				SpotPrice:    candle.Close,
				TargetStrike: e.upperStrike,
				Reason:       fmt.Sprintf("Support Trade aborted: early breakout after %d/%d candles (Close %.2f > %.0f)", e.supportCandles, e.cfg.SupportMinRetraceCandles, candle.Close, e.upperStrike+e.cfg.SupportMaxCloseAbove),
			})
			e.supportState = "IDLE"
			e.supportCandles = 0
			e.supportMinLow = 0
		} else if e.supportCandles >= e.cfg.SupportMinRetraceCandles &&
			candle.Close > e.upperStrike &&
			candle.Close <= e.upperStrike+e.cfg.SupportMaxCloseAbove {
			ok, reason, sumOrSpike, latest := oiProvider.EvaluateOIFilter(
				e.cfg.Symbol, e.upperStrike, closeTime, "BULLISH",
				e.cfg.OIThreshold, e.cfg.OILookbackCount, e.cfg.OISpikeBars,
			)
			if ok {
				sig := &OIBreakoutSignal{
					Symbol:           e.cfg.Symbol,
					Direction:        "BULLISH",
					OptionType:       "CE",
					SetupName:        "SUPPORT_TRADE",
					TargetStrike:     e.upperStrike,
					LowerStrike:      e.lowerStrike,
					UpperStrike:      e.upperStrike,
					SignalCandleTime: closeTime,
					SpotClose:        candle.Close,
					OIReason:         reason,
					OISumOrSpike:     sumOrSpike,
					OILatestDelta:    latest,
				}
				e.pendingSignal = sig
				e.emitAuditLocked(OIBreakoutAuditEvent{
					EventTime:     closeTime,
					SetupName:     "SUPPORT_TRADE",
					Decision:      "SIGNAL_TAKEN",
					SpotPrice:     candle.Close,
					TargetStrike:  e.upperStrike,
					OISumOrSpike:  sumOrSpike,
					OILatestDelta: latest,
					Reason:        fmt.Sprintf("Support Trade confirmed after %d candles (pullback %.2f pts, Close %.2f > %.0f): %s", e.supportCandles, pullback, candle.Close, e.upperStrike, reason),
				})
				e.supportState = "IDLE"
				e.supportCandles = 0
				e.supportMinLow = 0
				return sig
			}
			e.emitAuditLocked(OIBreakoutAuditEvent{
				EventTime:     closeTime,
				SetupName:     "SUPPORT_TRADE",
				Decision:      "SKIPPED_OI_FILTER",
				SpotPrice:     candle.Close,
				TargetStrike:  e.upperStrike,
				OISumOrSpike:  sumOrSpike,
				OILatestDelta: latest,
				Reason:        fmt.Sprintf("Support Trade reclaim triggered (%d candles, Close %.2f) but rejected by Bullish OI filter: %s", e.supportCandles, candle.Close, reason),
			})
		}
	}

	// 6. Setup 3: Resistance Trade (formerly Setup B — Cross UPPER_STRIKE <= +30 pts, retest within 5 candles, green candle >= 60% body -> Buy CE)
	if e.resistanceState == "IDLE" {
		if candle.Close > e.upperStrike && candle.Close <= e.upperStrike+e.cfg.ResistanceMaxBreakout {
			e.resistanceState = "RETESTING"
			e.resistanceCandles = 0
			e.resistanceTouched = false
			e.emitAuditLocked(OIBreakoutAuditEvent{
				EventTime:    closeTime,
				SetupName:    "RESISTANCE_TRADE",
				Decision:     "STATE_TRANSITION",
				SpotPrice:    candle.Close,
				TargetStrike: e.upperStrike,
				Reason:       fmt.Sprintf("Resistance Trade armed (RETESTING): Spot %.2f broke above %.0f (<= +%.0f pts)", candle.Close, e.upperStrike, e.cfg.ResistanceMaxBreakout),
			})
		}
	} else if e.resistanceState == "RETESTING" {
		e.resistanceCandles++
		if candle.High > e.upperStrike+e.cfg.ResistanceMaxBreakout {
			e.emitAuditLocked(OIBreakoutAuditEvent{
				EventTime:    closeTime,
				SetupName:    "RESISTANCE_TRADE",
				Decision:     "STATE_TRANSITION",
				SpotPrice:    candle.Close,
				TargetStrike: e.upperStrike,
				Reason:       fmt.Sprintf("Resistance Trade aborted: High %.2f overextended above %.0f (+%.0f pts)", candle.High, e.upperStrike+e.cfg.ResistanceMaxBreakout, e.cfg.ResistanceMaxBreakout),
			})
			e.resistanceState = "IDLE"
			e.resistanceCandles = 0
			e.resistanceTouched = false
		} else {
			if candle.Low <= e.upperStrike {
				e.resistanceTouched = true
			}
			rng := candle.High - candle.Low
			bodyPct := 0.0
			if rng > 0 {
				bodyPct = (candle.Close - candle.Open) / rng
			}
			isStrongGreen := candle.Close > candle.Open &&
				candle.Close > e.upperStrike &&
				rng > 0 &&
				bodyPct >= e.cfg.ResistanceMinBodyPct

			if e.resistanceTouched && isStrongGreen {
				ok, reason, sumOrSpike, latest := oiProvider.EvaluateOIFilter(
					e.cfg.Symbol, e.upperStrike, closeTime, "BULLISH",
					e.cfg.OIThreshold, e.cfg.OILookbackCount, e.cfg.OISpikeBars,
				)
				if ok {
					sig := &OIBreakoutSignal{
						Symbol:           e.cfg.Symbol,
						Direction:        "BULLISH",
						OptionType:       "CE",
						SetupName:        "RESISTANCE_TRADE",
						TargetStrike:     e.upperStrike,
						LowerStrike:      e.lowerStrike,
						UpperStrike:      e.upperStrike,
						SignalCandleTime: closeTime,
						SpotClose:        candle.Close,
						OIReason:         reason,
						OISumOrSpike:     sumOrSpike,
						OILatestDelta:    latest,
					}
					e.pendingSignal = sig
					e.emitAuditLocked(OIBreakoutAuditEvent{
						EventTime:     closeTime,
						SetupName:     "RESISTANCE_TRADE",
						Decision:      "SIGNAL_TAKEN",
						SpotPrice:     candle.Close,
						TargetStrike:  e.upperStrike,
						OISumOrSpike:  sumOrSpike,
						OILatestDelta: latest,
						Reason:        fmt.Sprintf("Resistance Trade confirmed on retest candle %d/%d (body %.0f%% >= %.0f%%, Close %.2f > %.0f): %s", e.resistanceCandles, e.cfg.ResistanceRetestWindow, bodyPct*100, e.cfg.ResistanceMinBodyPct*100, candle.Close, e.upperStrike, reason),
					})
					e.resistanceState = "IDLE"
					e.resistanceCandles = 0
					e.resistanceTouched = false
					return sig
				}
				e.emitAuditLocked(OIBreakoutAuditEvent{
					EventTime:     closeTime,
					SetupName:     "RESISTANCE_TRADE",
					Decision:      "SKIPPED_OI_FILTER",
					SpotPrice:     candle.Close,
					TargetStrike:  e.upperStrike,
					OISumOrSpike:  sumOrSpike,
					OILatestDelta: latest,
					Reason:        fmt.Sprintf("Resistance Trade retest triggered (body %.0f%%, Close %.2f) but rejected by Bullish OI filter: %s", bodyPct*100, candle.Close, reason),
				})
			} else if e.resistanceTouched && !isStrongGreen {
				e.emitAuditLocked(OIBreakoutAuditEvent{
					EventTime:    closeTime,
					SetupName:    "RESISTANCE_TRADE",
					Decision:     "STATE_TRANSITION",
					SpotPrice:    candle.Close,
					TargetStrike: e.upperStrike,
					Reason:       fmt.Sprintf("Resistance Trade retest touched %.0f (candle %d/%d) but candle weak/red (body %.0f%% < %.0f%% or Close <= %.0f)", e.upperStrike, e.resistanceCandles, e.cfg.ResistanceRetestWindow, bodyPct*100, e.cfg.ResistanceMinBodyPct*100, e.upperStrike),
				})
			}

			if e.resistanceCandles >= e.cfg.ResistanceRetestWindow {
				e.emitAuditLocked(OIBreakoutAuditEvent{
					EventTime:    closeTime,
					SetupName:    "RESISTANCE_TRADE",
					Decision:     "STATE_TRANSITION",
					SpotPrice:    candle.Close,
					TargetStrike: e.upperStrike,
					Reason:       fmt.Sprintf("Resistance Trade expired after %d retest candles without confirmed entry (touched=%v)", e.resistanceCandles, e.resistanceTouched),
				})
				e.resistanceState = "IDLE"
				e.resistanceCandles = 0
				e.resistanceTouched = false
			}
		}
	}

	return nil
}

// FormatSetupLabel returns a human-readable label for a setup name.
func FormatSetupLabel(setupName string) string {
	switch strings.ToUpper(strings.TrimSpace(setupName)) {
	case "PE_BREAKDOWN":
		return "PE Breakdown"
	case "SUPPORT_TRADE":
		return "Support Trade (Reclaim)"
	case "RESISTANCE_TRADE":
		return "Resistance Trade (Retest)"
	default:
		return fmt.Sprintf("OI Setup (%s)", setupName)
	}
}
