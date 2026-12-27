package strategy

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"zerodha-trading/data"

	"go.uber.org/zap"
)

// ProQuantConfig holds all configurable parameters for the Pro Quant Strategy suite.
type ProQuantConfig struct {
	Enabled                  bool    `json:"pq_enabled"`
	IntradayPaperMode        bool    `json:"pq_intraday_paper_mode"`
	PositionalPaperMode      bool    `json:"pq_positional_paper_mode"`
	OptionsPaperMode         bool    `json:"pq_options_paper_mode"`
	MaxDailyLossINR          float64 `json:"pq_max_daily_loss_inr"`
	MaxTradesPerDay          int     `json:"pq_max_trades_per_day"`
	MaxConsecLosses          int     `json:"pq_max_consec_losses"`
	UniverseSource           string  `json:"pq_universe_source"`
	MinVolumeMult            float64 `json:"pq_min_volume_mult"`
	MinDeliveryPct           float64 `json:"pq_min_delivery_pct"`
	MaxSpreadPct             float64 `json:"pq_max_spread_pct"`
	Timeframe                string  `json:"pq_timeframe"`
	ADXPeriod                int     `json:"pq_adx_period"`
	ADXTrendMin              float64 `json:"pq_adx_trend_min"`
	ADXRangeMax              float64 `json:"pq_adx_range_max"`
	EMAFast                  int     `json:"pq_ema_fast"`
	EMASlow                  int     `json:"pq_ema_slow"`
	RequireVWAPAlign         bool    `json:"pq_require_vwap_align"`
	EntryStart               string  `json:"pq_entry_start"`
	EntryEnd                 string  `json:"pq_entry_end"`
	SquareOffTime            string  `json:"pq_squareoff_time"`
	ATRPeriod                int     `json:"pq_atr_period"`
	SLATRMult                float64 `json:"pq_sl_atr_mult"`
	TargetATRMult            float64 `json:"pq_target_atr_mult"`
	EnableTrailingSL         bool    `json:"pq_enable_trailing_sl"`
	RiskPerTradePct          float64 `json:"pq_risk_per_trade_pct"`
	OptBuyEnabled            bool    `json:"pq_opt_buy_enabled"`
	OptBuyStrikeMode         string  `json:"pq_opt_buy_strike_mode"`
	OptBuySLPct              float64 `json:"pq_opt_buy_sl_pct"`
	OptSellEnabled           bool    `json:"pq_opt_sell_enabled"`
	OptSellDelta             float64 `json:"pq_opt_sell_delta"`
	OptSellLegSLPct          float64 `json:"pq_opt_sell_leg_sl_pct"`
	OptVIXMaxBuy             float64 `json:"pq_opt_vix_max_buy"`
	OptExitTime              string  `json:"pq_opt_exit_time"`
	MaxTickAgeSec            int     `json:"pq_max_tick_age_sec"`
	HistoricalCatchupEnabled bool    `json:"pq_historical_catchup_enabled"`
	SLFallbackPct            float64 `json:"pq_sl_fallback_pct"`
}

// DefaultProQuantConfig returns backtest-validated production defaults (starts in PaperMode).
func DefaultProQuantConfig() ProQuantConfig {
	return ProQuantConfig{
		Enabled:                  true,
		IntradayPaperMode:        true,
		PositionalPaperMode:      true,
		OptionsPaperMode:         true,
		MaxDailyLossINR:          5000.0,
		MaxTradesPerDay:          6,
		MaxConsecLosses:          3,
		UniverseSource:           "FO_TOP_LIQUID",
		MinVolumeMult:            1.5,
		MinDeliveryPct:           50.0,
		MaxSpreadPct:             0.15,
		Timeframe:                "15m",
		ADXPeriod:                14,
		ADXTrendMin:              25.0,
		ADXRangeMax:              20.0,
		EMAFast:                  9,
		EMASlow:                  21,
		RequireVWAPAlign:         true,
		EntryStart:               "09:45:00",
		EntryEnd:                 "13:30:00",
		SquareOffTime:            "15:15:00",
		ATRPeriod:                14,
		SLATRMult:                1.2,
		TargetATRMult:            2.4,
		EnableTrailingSL:         true,
		RiskPerTradePct:          1.0,
		OptBuyEnabled:            true,
		OptBuyStrikeMode:         "ATM",
		OptBuySLPct:              32.0,
		OptSellEnabled:           true,
		OptSellDelta:             0.18,
		OptSellLegSLPct:          25.0,
		OptVIXMaxBuy:             20.0,
		OptExitTime:              "15:10:00",
		MaxTickAgeSec:            10,
		HistoricalCatchupEnabled: true,
		SLFallbackPct:            1.5,
	}
}

// ProQuantVerdict captures a transparent decision-graph output for UI, audit, and execution.
type ProQuantVerdict struct {
	Timestamp  time.Time `json:"timestamp"`
	Symbol     string    `json:"symbol"`
	Regime     string    `json:"regime"`     // TREND_MODE, RANGE_SELL_MODE, NEUTRAL_CHOP, STALE_DATA, CIRCUIT_BREAKER, OUTSIDE_WINDOW
	Action     string    `json:"action"`     // BUY_PULLBACK, SELL_PULLBACK, OPT_BUY_ATM, OPT_SELL_STRANGLE, NO_TRADE
	ADX        float64   `json:"adx"`
	ATR        float64   `json:"atr"`
	VWAP       float64   `json:"vwap"`
	EMAFast    float64   `json:"ema_fast"`
	EMASlow    float64   `json:"ema_slow"`
	EntryPrice float64   `json:"entry_price"`
	StopLoss   float64   `json:"stop_loss"`
	Target     float64   `json:"target"`
	Reason     string    `json:"reason"`
	PaperMode  bool      `json:"paper_mode"`
}

// ProQuantEngine implements the regime-filtered Pro Quant strategies with live-market resilience guards.
type ProQuantEngine struct {
	logger         *zap.Logger
	ind            *Indicators
	mu             sync.RWMutex
	cfg            ProQuantConfig
	lastTickTime   map[string]time.Time
	triggeredToday map[string]bool
	inFlightOrder  map[string]bool
	dailyTrades    int
	dailyPnLINR    float64
	consecLosses   int
	verdictHistory []ProQuantVerdict
}

// NewProQuantEngine creates a new ProQuantEngine with validated defaults.
func NewProQuantEngine(logger *zap.Logger, cfg ProQuantConfig) *ProQuantEngine {
	if logger == nil {
		logger = zap.NewNop()
	}
	atrPeriod := cfg.ATRPeriod
	if atrPeriod <= 0 {
		atrPeriod = 14
	}
	return &ProQuantEngine{
		logger:         logger,
		ind:            NewIndicators(logger, 20, atrPeriod, 20),
		cfg:            cfg,
		lastTickTime:   make(map[string]time.Time),
		triggeredToday: make(map[string]bool),
		inFlightOrder:  make(map[string]bool),
		verdictHistory: make([]ProQuantVerdict, 0, 100),
	}
}

func (e *ProQuantEngine) Name() string {
	return "PRO_QUANT"
}

func (e *ProQuantEngine) GetConfig() ProQuantConfig {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.cfg
}

func (e *ProQuantEngine) UpdateConfig(cfg ProQuantConfig) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cfg = cfg
	if cfg.ATRPeriod > 0 {
		e.ind = NewIndicators(e.logger, 20, cfg.ATRPeriod, 20)
	}
}

// RecordTick records the latest WebSocket tick wall-clock time for staleness protection.
func (e *ProQuantEngine) RecordTick(symbol string, tickTime time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.lastTickTime[symbol] = tickTime
}

// IsTickFresh returns true if the symbol received a tick within MaxTickAgeSec.
func (e *ProQuantEngine) IsTickFresh(symbol string, now time.Time) bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	maxAge := e.cfg.MaxTickAgeSec
	if maxAge <= 0 {
		return true
	}
	last, ok := e.lastTickTime[symbol]
	if !ok {
		return false
	}
	return now.Sub(last) <= time.Duration(maxAge)*time.Second
}

// CheckSpreadGuard rejects illiquid quotes where bid-ask spread exceeds MaxSpreadPct.
func (e *ProQuantEngine) CheckSpreadGuard(bid, ask float64) bool {
	e.mu.RLock()
	maxSpread := e.cfg.MaxSpreadPct
	e.mu.RUnlock()
	if bid <= 0 || ask <= 0 || ask < bid {
		return false
	}
	if maxSpread <= 0 {
		return true
	}
	mid := (bid + ask) / 2.0
	spreadPct := (ask - bid) / mid * 100.0
	return spreadPct <= maxSpread
}

// AcquireOrderLock prevents concurrent duplicate orders for the same symbol.
func (e *ProQuantEngine) AcquireOrderLock(symbol string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.inFlightOrder[symbol] || e.triggeredToday[symbol] {
		return false
	}
	e.inFlightOrder[symbol] = true
	return true
}

func (e *ProQuantEngine) ReleaseOrderLock(symbol string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.inFlightOrder, symbol)
}

func (e *ProQuantEngine) MarkTriggered(symbol string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.triggeredToday[symbol] = true
	e.dailyTrades++
	delete(e.inFlightOrder, symbol)
}

func (e *ProQuantEngine) RecordTradeOutcome(pnlINR float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.dailyPnLINR += pnlINR
	if pnlINR < 0 {
		e.consecLosses++
	} else if pnlINR > 0 {
		e.consecLosses = 0
	}
}

// RestoreDailyState reconstructs daily counters and triggered symbols after a system restart.
func (e *ProQuantEngine) RestoreDailyState(triggered []string, dailyTrades int, dailyPnL float64, consecLosses int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, s := range triggered {
		e.triggeredToday[s] = true
	}
	e.dailyTrades = dailyTrades
	e.dailyPnLINR = dailyPnL
	e.consecLosses = consecLosses
}

// ResetDailyState clears intraday counters at market open.
func (e *ProQuantEngine) ResetDailyState() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.triggeredToday = make(map[string]bool)
	e.inFlightOrder = make(map[string]bool)
	e.dailyTrades = 0
	e.dailyPnLINR = 0
	e.consecLosses = 0
}

func (e *ProQuantEngine) GetVerdictHistory() []ProQuantVerdict {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]ProQuantVerdict, len(e.verdictHistory))
	copy(out, e.verdictHistory)
	return out
}

func (e *ProQuantEngine) appendVerdict(v ProQuantVerdict) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.verdictHistory = append(e.verdictHistory, v)
	if len(e.verdictHistory) > 200 {
		e.verdictHistory = e.verdictHistory[len(e.verdictHistory)-200:]
	}
}

func parseHHMMSSMinutes(hhmmss string, fallback int) int {
	t, err := time.Parse("15:04:05", data.NormalizeTimeHHMMSS(hhmmss))
	if err != nil {
		return fallback
	}
	return t.Hour()*60 + t.Minute()
}

// EvaluateCandleClose runs the deterministic Pro-Quant decision graph on closed candles.
func (e *ProQuantEngine) EvaluateCandleClose(symbol string, candles []data.Candle, vix float64, nowIST time.Time) ProQuantVerdict {
	e.mu.RLock()
	cfg := e.cfg
	alreadyTriggered := e.triggeredToday[symbol]
	dailyTrades := e.dailyTrades
	dailyPnL := e.dailyPnLINR
	consecLosses := e.consecLosses
	e.mu.RUnlock()

	v := ProQuantVerdict{
		Timestamp: nowIST,
		Symbol:    symbol,
		Action:    "NO_TRADE",
		PaperMode: cfg.IntradayPaperMode,
	}

	if !cfg.Enabled {
		v.Regime = "DISABLED"
		v.Reason = "Pro Quant strategy disabled in settings"
		return v
	}

	// 1. Data Warmup Gate
	minBars := cfg.ADXPeriod*2 + 2
	if minBars < 30 {
		minBars = 30
	}
	if len(candles) < minBars {
		v.Regime = "STALE_DATA"
		v.Reason = fmt.Sprintf("Insufficient candles (%d < %d) for ADX/EMA warmup", len(candles), minBars)
		return v
	}

	// 2. Daily Circuit Breaker Gate
	if alreadyTriggered {
		v.Regime = "CIRCUIT_BREAKER"
		v.Reason = "Symbol already traded today"
		return v
	}
	if cfg.MaxTradesPerDay > 0 && dailyTrades >= cfg.MaxTradesPerDay {
		v.Regime = "CIRCUIT_BREAKER"
		v.Reason = fmt.Sprintf("Max daily trades reached (%d/%d)", dailyTrades, cfg.MaxTradesPerDay)
		return v
	}
	if cfg.MaxDailyLossINR > 0 && dailyPnL <= -math.Abs(cfg.MaxDailyLossINR) {
		v.Regime = "CIRCUIT_BREAKER"
		v.Reason = fmt.Sprintf("Max daily loss hit (₹%.2f <= -₹%.2f)", dailyPnL, cfg.MaxDailyLossINR)
		return v
	}
	if cfg.MaxConsecLosses > 0 && consecLosses >= cfg.MaxConsecLosses {
		v.Regime = "CIRCUIT_BREAKER"
		v.Reason = fmt.Sprintf("Consecutive loss limit hit (%d/%d)", consecLosses, cfg.MaxConsecLosses)
		return v
	}

	// 3. Entry Time Window Gate (09:45 - 13:30 IST default)
	curMins := nowIST.Hour()*60 + nowIST.Minute()
	startMins := parseHHMMSSMinutes(cfg.EntryStart, 9*60+45)
	endMins := parseHHMMSSMinutes(cfg.EntryEnd, 13*60+30)
	if curMins < startMins || curMins > endMins {
		v.Regime = "OUTSIDE_WINDOW"
		v.Reason = fmt.Sprintf("Outside entry window (%s - %s IST)", cfg.EntryStart, cfg.EntryEnd)
		return v
	}

	// 4. Compute Indicators
	closes := make([]float64, len(candles))
	for i, c := range candles {
		closes[i] = c.Close
	}
	adxSeries := e.ind.CalculateADX(candles, cfg.ADXPeriod)
	atrSeries := e.ind.CalculateATR(candles)
	vwapSeries := e.ind.CalculateVWAP(candles)
	emaFastSeries := e.ind.CalculateEMA(closes, cfg.EMAFast)
	emaSlowSeries := e.ind.CalculateEMA(closes, cfg.EMASlow)

	lastIdx := len(candles) - 1
	last := candles[lastIdx]
	adx := adxSeries[lastIdx]
	atr := atrSeries[lastIdx]
	vwap := vwapSeries[lastIdx]
	emaFast := emaFastSeries[lastIdx]
	emaSlow := emaSlowSeries[lastIdx]

	v.ADX = adx
	v.ATR = atr
	v.VWAP = vwap
	v.EMAFast = emaFast
	v.EMASlow = emaSlow

	// 5. Regime Verdict
	if adx >= cfg.ADXTrendMin {
		v.Regime = "TREND_MODE"
		vwapBullOK := !cfg.RequireVWAPAlign || last.Close > vwap
		vwapBearOK := !cfg.RequireVWAPAlign || last.Close < vwap

		if emaFast > emaSlow && last.Low <= emaFast && last.Close > emaFast && last.Close > last.Open && vwapBullOK {
			v.Action = "BUY_PULLBACK"
			v.EntryPrice = last.Close
			v.StopLoss = last.Close - cfg.SLATRMult*atr
			v.Target = last.Close + cfg.TargetATRMult*atr
			v.Reason = fmt.Sprintf("ADX %.1f >= %.1f, EMA%d > EMA%d pullback bounce, VWAP aligned", adx, cfg.ADXTrendMin, cfg.EMAFast, cfg.EMASlow)
			e.appendVerdict(v)
			return v
		}
		if emaFast < emaSlow && last.High >= emaFast && last.Close < emaFast && last.Close < last.Open && vwapBearOK {
			v.Action = "SELL_PULLBACK"
			v.EntryPrice = last.Close
			v.StopLoss = last.Close + cfg.SLATRMult*atr
			v.Target = last.Close - cfg.TargetATRMult*atr
			v.Reason = fmt.Sprintf("ADX %.1f >= %.1f, EMA%d < EMA%d pullback rejection, VWAP aligned", adx, cfg.ADXTrendMin, cfg.EMAFast, cfg.EMASlow)
			e.appendVerdict(v)
			return v
		}
		v.Reason = fmt.Sprintf("Trending (ADX %.1f) but awaiting EMA%d pullback confirmation", adx, cfg.EMAFast)
		return v
	}

	if adx < cfg.ADXRangeMax && cfg.OptSellEnabled && (vix <= 0 || vix < cfg.OptVIXMaxBuy) {
		v.Regime = "RANGE_SELL_MODE"
		v.Action = "OPT_SELL_STRANGLE"
		v.PaperMode = cfg.OptionsPaperMode
		v.EntryPrice = last.Close
		v.Reason = fmt.Sprintf("Low ADX %.1f < %.1f (chop regime): deploy %.2f-delta strangle with %.0f%% leg SL", adx, cfg.ADXRangeMax, cfg.OptSellDelta, cfg.OptSellLegSLPct)
		e.appendVerdict(v)
		return v
	}

	v.Regime = "NEUTRAL_CHOP"
	v.Reason = fmt.Sprintf("ADX %.1f in neutral zone [%.1f, %.1f): staying flat", adx, cfg.ADXRangeMax, cfg.ADXTrendMin)
	return v
}

// ParseProQuantConfig parses a flat string map from app_system_configs into ProQuantConfig with safe defaults.
func ParseProQuantConfig(kv map[string]string) ProQuantConfig {
	cfg := DefaultProQuantConfig()
	if len(kv) == 0 {
		return cfg
	}
	parseBool := func(k string, cur bool) bool {
		if v, ok := kv[k]; ok && v != "" {
			return strings.EqualFold(strings.TrimSpace(v), "true")
		}
		return cur
	}
	parseInt := func(k string, cur int) int {
		if v, ok := kv[k]; ok && v != "" {
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
				return n
			}
		}
		return cur
	}
	parseFloat := func(k string, cur float64) float64 {
		if v, ok := kv[k]; ok && v != "" {
			if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && f >= 0 {
				return f
			}
		}
		return cur
	}
	parseStr := func(k, cur string) string {
		if v, ok := kv[k]; ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
		return cur
	}

	cfg.Enabled = parseBool("pq_enabled", cfg.Enabled)
	cfg.IntradayPaperMode = parseBool("pq_intraday_paper_mode", cfg.IntradayPaperMode)
	cfg.PositionalPaperMode = parseBool("pq_positional_paper_mode", cfg.PositionalPaperMode)
	cfg.OptionsPaperMode = parseBool("pq_options_paper_mode", cfg.OptionsPaperMode)
	cfg.MaxDailyLossINR = parseFloat("pq_max_daily_loss_inr", cfg.MaxDailyLossINR)
	cfg.MaxTradesPerDay = parseInt("pq_max_trades_per_day", cfg.MaxTradesPerDay)
	cfg.MaxConsecLosses = parseInt("pq_max_consec_losses", cfg.MaxConsecLosses)
	cfg.UniverseSource = parseStr("pq_universe_source", cfg.UniverseSource)
	cfg.MinVolumeMult = parseFloat("pq_min_volume_mult", cfg.MinVolumeMult)
	cfg.MinDeliveryPct = parseFloat("pq_min_delivery_pct", cfg.MinDeliveryPct)
	cfg.MaxSpreadPct = parseFloat("pq_max_spread_pct", cfg.MaxSpreadPct)
	cfg.Timeframe = parseStr("pq_timeframe", cfg.Timeframe)
	cfg.ADXPeriod = parseInt("pq_adx_period", cfg.ADXPeriod)
	cfg.ADXTrendMin = parseFloat("pq_adx_trend_min", cfg.ADXTrendMin)
	cfg.ADXRangeMax = parseFloat("pq_adx_range_max", cfg.ADXRangeMax)
	cfg.EMAFast = parseInt("pq_ema_fast", cfg.EMAFast)
	cfg.EMASlow = parseInt("pq_ema_slow", cfg.EMASlow)
	cfg.RequireVWAPAlign = parseBool("pq_require_vwap_align", cfg.RequireVWAPAlign)
	cfg.EntryStart = data.NormalizeTimeHHMMSS(parseStr("pq_entry_start", cfg.EntryStart))
	cfg.EntryEnd = data.NormalizeTimeHHMMSS(parseStr("pq_entry_end", cfg.EntryEnd))
	cfg.SquareOffTime = data.NormalizeTimeHHMMSS(parseStr("pq_squareoff_time", cfg.SquareOffTime))
	cfg.ATRPeriod = parseInt("pq_atr_period", cfg.ATRPeriod)
	cfg.SLATRMult = parseFloat("pq_sl_atr_mult", cfg.SLATRMult)
	cfg.TargetATRMult = parseFloat("pq_target_atr_mult", cfg.TargetATRMult)
	cfg.EnableTrailingSL = parseBool("pq_enable_trailing_sl", cfg.EnableTrailingSL)
	cfg.RiskPerTradePct = parseFloat("pq_risk_per_trade_pct", cfg.RiskPerTradePct)
	cfg.OptBuyEnabled = parseBool("pq_opt_buy_enabled", cfg.OptBuyEnabled)
	cfg.OptBuyStrikeMode = parseStr("pq_opt_buy_strike_mode", cfg.OptBuyStrikeMode)
	cfg.OptBuySLPct = parseFloat("pq_opt_buy_sl_pct", cfg.OptBuySLPct)
	cfg.OptSellEnabled = parseBool("pq_opt_sell_enabled", cfg.OptSellEnabled)
	cfg.OptSellDelta = parseFloat("pq_opt_sell_delta", cfg.OptSellDelta)
	cfg.OptSellLegSLPct = parseFloat("pq_opt_sell_leg_sl_pct", cfg.OptSellLegSLPct)
	cfg.OptVIXMaxBuy = parseFloat("pq_opt_vix_max_buy", cfg.OptVIXMaxBuy)
	cfg.OptExitTime = data.NormalizeTimeHHMMSS(parseStr("pq_opt_exit_time", cfg.OptExitTime))
	cfg.MaxTickAgeSec = parseInt("pq_max_tick_age_sec", cfg.MaxTickAgeSec)
	cfg.HistoricalCatchupEnabled = parseBool("pq_historical_catchup_enabled", cfg.HistoricalCatchupEnabled)
	cfg.SLFallbackPct = parseFloat("pq_sl_fallback_pct", cfg.SLFallbackPct)
	return cfg
}
