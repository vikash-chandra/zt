package strategy

import (
	"fmt"
	"math"
	"sync"
	"time"

	"zerodha-trading/data"
)

// PositionalCandidate represents a stock evaluated for multi-day CNC / Delivery breakout.
type PositionalCandidate struct {
	Symbol         string    `json:"symbol"`
	Close          float64   `json:"close"`
	High20D        float64   `json:"high_20d"`
	EMA200         float64   `json:"ema_200"`
	EMA20          float64   `json:"ema_20"`
	ATR14          float64   `json:"atr_14"`
	VolumeRatio    float64   `json:"volume_ratio"`
	DeliveryPct    float64   `json:"delivery_pct"`
	SuggestedEntry float64   `json:"suggested_entry"`
	SuggestedSL    float64   `json:"suggested_sl"`
	TradeAction    string    `json:"trade_action"` // BUY_CNC, WATCH_BREAKOUT, SKIP
	Qualified      bool      `json:"qualified"`
	Reason         string    `json:"reason"`
	ScannedAt      time.Time `json:"scanned_at"`
}

// PositionalTrade represents a multi-day CNC (Delivery) Paper or Live position.
type PositionalTrade struct {
	ID            int64     `json:"id"`
	Symbol        string    `json:"symbol"`
	Side          string    `json:"side"`
	EntryDate     time.Time `json:"entry_date"`
	EntryPrice    float64   `json:"entry_price"`
	Quantity      int       `json:"quantity"`
	StopLoss      float64   `json:"stop_loss"`
	TrailingSL    float64   `json:"trailing_sl"`
	HighestClose  float64   `json:"highest_close"`
	CurrentPrice  float64   `json:"current_price"`
	UnrealizedPnL float64   `json:"unrealized_pnl"`
	RealizedPnL   float64   `json:"realized_pnl"`
	Status        string    `json:"status"` // OPEN, CLOSED
	ExitReason    string    `json:"exit_reason"`
	PaperMode     bool      `json:"paper_mode"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// PositionalStateCache holds the latest in-memory scan candidates safely.
type PositionalStateCache struct {
	mu         sync.RWMutex
	candidates []PositionalCandidate
	lastScan   time.Time
}

func NewPositionalStateCache() *PositionalStateCache {
	return &PositionalStateCache{
		candidates: make([]PositionalCandidate, 0),
	}
}

func (c *PositionalStateCache) SetScanResult(list []PositionalCandidate, ts time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.candidates = list
	c.lastScan = ts
}

func (c *PositionalStateCache) GetScanResult() ([]PositionalCandidate, time.Time) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]PositionalCandidate, len(c.candidates))
	copy(out, c.candidates)
	return out, c.lastScan
}

// EvaluatePositionalCandidate scores a single stock on daily candles for 20D Breakout + >200 EMA + Vol/Delivery filter.
func EvaluatePositionalCandidate(symbol string, daily []data.Candle, deliveryPct float64, cfg ProQuantConfig, nowIST time.Time) PositionalCandidate {
	cand := PositionalCandidate{
		Symbol:      symbol,
		DeliveryPct: deliveryPct,
		ScannedAt:   nowIST,
	}
	if len(daily) < 205 {
		cand.Reason = fmt.Sprintf("Insufficient daily history (%d < 205 bars)", len(daily))
		return cand
	}

	ind := NewIndicators(nil, 20, 14, 20)
	closes := make([]float64, len(daily))
	for i, c := range daily {
		closes[i] = c.Close
	}
	ema200 := ind.CalculateEMA(closes, 200)
	ema20 := ind.CalculateEMA(closes, 20)
	atr := ind.CalculateATR(daily)

	lastIdx := len(daily) - 1
	last := daily[lastIdx]
	cand.Close = last.Close
	cand.EMA200 = ema200[lastIdx]
	cand.EMA20 = ema20[lastIdx]
	cand.ATR14 = atr[lastIdx]

	high20 := 0.0
	volSum := 0.0
	for j := lastIdx - 20; j < lastIdx; j++ {
		if daily[j].High > high20 {
			high20 = daily[j].High
		}
		volSum += float64(daily[j].Volume)
	}
	cand.High20D = high20
	avgVol := volSum / 20.0
	if avgVol > 0 {
		cand.VolumeRatio = float64(last.Volume) / avgVol
	}

	if cand.Close <= cand.EMA200 {
		cand.TradeAction = "SKIP"
		cand.Reason = fmt.Sprintf("Below 200 EMA (%.2f <= %.2f)", cand.Close, cand.EMA200)
		return cand
	}
	if cand.Close <= cand.High20D {
		cand.TradeAction = "WATCH_BREAKOUT"
		cand.SuggestedEntry = math.Round(cand.High20D*20.0) / 20.0
		cand.SuggestedSL = math.Round((cand.High20D-2.0*cand.ATR14)*20.0) / 20.0
		cand.Reason = fmt.Sprintf("Uptrend (>200 EMA); watch breakout above ₹%.2f", cand.High20D)
		return cand
	}
	if cand.VolumeRatio < cfg.MinVolumeMult {
		cand.TradeAction = "WATCH_BREAKOUT"
		cand.SuggestedEntry = math.Round(cand.Close*20.0) / 20.0
		cand.SuggestedSL = math.Round((cand.Close-2.0*cand.ATR14)*20.0) / 20.0
		cand.Reason = fmt.Sprintf("Above 20D High, but low volume (%.2fx < %.2fx)", cand.VolumeRatio, cfg.MinVolumeMult)
		return cand
	}
	if deliveryPct > 0 && deliveryPct < cfg.MinDeliveryPct {
		cand.TradeAction = "SKIP"
		cand.Reason = fmt.Sprintf("Low delivery %% (%.1f%% < %.1f%%)", deliveryPct, cfg.MinDeliveryPct)
		return cand
	}

	cand.Qualified = true
	cand.TradeAction = "BUY_CNC"
	cand.SuggestedEntry = math.Round(cand.Close*20.0) / 20.0
	cand.SuggestedSL = math.Round((cand.Close-2.0*cand.ATR14)*20.0) / 20.0
	cand.Reason = fmt.Sprintf("QUALIFIED: 20D Breakout > 200 EMA, Vol %.2fx", cand.VolumeRatio)
	return cand
}

// UpdatePositionalTrade evaluates trailing SL (Chandelier 2.5*ATR or 20 EMA close) and updates PnL.
// Deducts ~0.30% Indian delivery statutory cost + slippage on exit.
func UpdatePositionalTrade(tr *PositionalTrade, latestPrice, atr14, ema20 float64, nowIST time.Time) (closed bool) {
	if tr == nil || tr.Status != "OPEN" || latestPrice <= 0 {
		return false
	}
	tr.CurrentPrice = latestPrice
	tr.UpdatedAt = nowIST
	if latestPrice > tr.HighestClose {
		tr.HighestClose = latestPrice
	}
	if atr14 > 0 {
		candTrail := tr.HighestClose - 2.5*atr14
		if candTrail > tr.TrailingSL {
			tr.TrailingSL = math.Round(candTrail*20.0) / 20.0
		}
	}

	grossPnL := (latestPrice - tr.EntryPrice) * float64(tr.Quantity)
	tr.UnrealizedPnL = math.Round(grossPnL*100.0) / 100.0

	exitReason := ""
	if latestPrice <= tr.TrailingSL {
		exitReason = "TRAILING_SL_HIT"
	} else if ema20 > 0 && latestPrice < ema20 && latestPrice > tr.EntryPrice*1.02 {
		exitReason = "EMA20_TRAIL_EXIT"
	}

	if exitReason != "" {
		turnover := (tr.EntryPrice + latestPrice) * float64(tr.Quantity)
		deliveryCost := turnover * 0.0015 // ~0.30% round-trip STT + stamp + brokerage + slippage
		tr.RealizedPnL = math.Round((grossPnL-deliveryCost)*100.0) / 100.0
		tr.UnrealizedPnL = 0
		tr.Status = "CLOSED"
		tr.ExitReason = exitReason
		return true
	}
	return false
}
