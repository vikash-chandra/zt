package strategy

import (
	"sync"
	"testing"
	"time"

	"zerodha-trading/data"

	"go.uber.org/zap"
)

func buildTrendingCandles(count int, bullish bool) []data.Candle {
	loc, _ := time.LoadLocation("Asia/Kolkata")
	baseTime := time.Date(2026, 8, 10, 9, 15, 0, 0, loc)
	candles := make([]data.Candle, count)
	price := 1000.0
	for i := 0; i < count; i++ {
		if bullish {
			price += 3.0
			candles[i] = data.Candle{
				Time:   baseTime.Add(time.Duration(i*15) * time.Minute),
				Open:   price - 1.5,
				High:   price + 2.0,
				Low:    price - 2.5,
				Close:  price + 1.0,
				Volume: 10000,
			}
		} else {
			price -= 3.0
			candles[i] = data.Candle{
				Time:   baseTime.Add(time.Duration(i*15) * time.Minute),
				Open:   price + 1.5,
				High:   price + 2.5,
				Low:    price - 2.0,
				Close:  price - 1.0,
				Volume: 10000,
			}
		}
	}
	return candles
}

func TestProQuantEngine_EdgeCases(t *testing.T) {
	cfg := DefaultProQuantConfig()
	eng := NewProQuantEngine(zap.NewNop(), cfg)
	loc, _ := time.LoadLocation("Asia/Kolkata")
	now := time.Date(2026, 8, 10, 11, 0, 0, 0, loc)

	// 1. Stale Tick Guard
	eng.RecordTick("RELIANCE", now.Add(-15*time.Second))
	if eng.IsTickFresh("RELIANCE", now) {
		t.Fatalf("expected stale tick (>10s) to be rejected")
	}
	eng.RecordTick("RELIANCE", now.Add(-3*time.Second))
	if !eng.IsTickFresh("RELIANCE", now) {
		t.Fatalf("expected fresh tick (3s) to be accepted")
	}

	// 2. Illiquid Spread Guard
	if eng.CheckSpreadGuard(100.0, 100.50) {
		t.Fatalf("expected 0.50%% spread to be rejected by 0.15%% max spread guard")
	}
	if !eng.CheckSpreadGuard(100.0, 100.05) {
		t.Fatalf("expected 0.05%% spread to pass")
	}

	// 3. Restart Recovery & Circuit Breaker
	eng.RestoreDailyState([]string{"TCS"}, 6, -5500, 3)
	candles := buildTrendingCandles(35, true)
	v := eng.EvaluateCandleClose("RELIANCE", candles, 14.0, now)
	if v.Regime != "CIRCUIT_BREAKER" {
		t.Fatalf("expected CIRCUIT_BREAKER after max daily trades/loss restore, got %s", v.Regime)
	}

	// 4. Outside Trading Window Guard
	eng.ResetDailyState()
	late := time.Date(2026, 8, 10, 14, 15, 0, 0, loc)
	vLate := eng.EvaluateCandleClose("RELIANCE", candles, 14.0, late)
	if vLate.Regime != "OUTSIDE_WINDOW" {
		t.Fatalf("expected OUTSIDE_WINDOW at 14:15 IST, got %s", vLate.Regime)
	}

	// 5. Concurrent Order Lock Race Safety
	var wg sync.WaitGroup
	acquired := 0
	var mu sync.Mutex
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if eng.AcquireOrderLock("INFY") {
				mu.Lock()
				acquired++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if acquired != 1 {
		t.Fatalf("expected exactly 1 goroutine to acquire lock, got %d", acquired)
	}
}
