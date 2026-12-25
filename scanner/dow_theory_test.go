package scanner

import (
	"testing"
	"time"
	"zerodha-trading/data"
)

func TestDetectFractalPivots(t *testing.T) {
	// Create synthetic candles with clear high and low pivots
	baseTime := time.Date(2026, 8, 1, 9, 15, 0, 0, time.UTC)
	var candles []data.Candle

	// 10 candles with a peak at index 3 and a trough at index 7
	prices := []struct{ high, low, close float64 }{
		{100, 95, 98},
		{102, 97, 100},
		{105, 100, 103},
		{115, 104, 110}, // Swing High
		{106, 101, 102},
		{104, 98, 99},
		{99, 92, 94},
		{95, 85, 90}, // Swing Low
		{98, 89, 96},
		{102, 94, 100},
	}

	for i, p := range prices {
		candles = append(candles, data.Candle{
			Time:  baseTime.AddDate(0, 0, i),
			High:  p.high,
			Low:   p.low,
			Close: p.close,
		})
	}

	highs, lows := DetectFractalPivots(candles)
	if len(highs) == 0 {
		t.Fatalf("expected at least 1 swing high, got 0")
	}
	if highs[0].Price != 115 {
		t.Errorf("expected swing high price 115, got %f", highs[0].Price)
	}

	if len(lows) == 0 {
		t.Fatalf("expected at least 1 swing low, got 0")
	}
	if lows[0].Price != 85 {
		t.Errorf("expected swing low price 85, got %f", lows[0].Price)
	}
}

func TestEvaluateDowStructure_BreakoutBuy(t *testing.T) {
	baseTime := time.Date(2026, 8, 1, 9, 15, 0, 0, time.UTC)
	var candles []data.Candle

	// Trending candles with breakout on last candle
	for i := 0; i < 20; i++ {
		candles = append(candles, data.Candle{
			Time:   baseTime.AddDate(0, 0, i),
			Open:   100.0 + float64(i)*2.0,
			High:   102.0 + float64(i)*2.0,
			Low:    99.0 + float64(i)*2.0,
			Close:  101.0 + float64(i)*2.0,
			Volume: 10000,
		})
	}
	// Last candle breaks out strongly with volume
	candles = append(candles, data.Candle{
		Time:   baseTime.AddDate(0, 0, 20),
		Open:   142.0,
		High:   155.0,
		Low:    141.0,
		Close:  153.0,
		Volume: 35000, // 3.5x ADV
	})

	res := EvaluateDowStructure(candles, 35000, 10000)
	if res.PositionalZone != "BREAKOUT_BUY" {
		t.Errorf("expected PositionalZone BREAKOUT_BUY, got %s", res.PositionalZone)
	}
	if res.ActionTiming != "TODAY_ACTIONABLE" {
		t.Errorf("expected ActionTiming TODAY_ACTIONABLE, got %s", res.ActionTiming)
	}
	if res.SelectionReason == "" {
		t.Errorf("expected non-empty SelectionReason")
	}
}

func TestEvaluateDowStructure_PullbackBuy(t *testing.T) {
	baseTime := time.Date(2026, 8, 1, 9, 15, 0, 0, time.UTC)
	var candles []data.Candle

	// Generate uptrend
	for i := 0; i < 25; i++ {
		p := 100.0 + float64(i)*3.0
		candles = append(candles, data.Candle{
			Time:   baseTime.AddDate(0, 0, i),
			Open:   p,
			High:   p + 2.0,
			Low:    p - 1.0,
			Close:  p + 1.5,
			Volume: 10000,
		})
	}

	// Pullback into 20 EMA with green bounce
	ema20 := CalculateEMA(candles, 20)
	candles = append(candles, data.Candle{
		Time:   baseTime.AddDate(0, 0, 25),
		Open:   ema20 + 0.2,
		High:   ema20 + 2.0,
		Low:    ema20 - 0.5,
		Close:  ema20 + 1.8,
		Volume: 15000,
	})

	res := EvaluateDowStructure(candles, 15000, 10000)
	if res.DowTrend != "UPTREND_HH_HL" {
		t.Errorf("expected DowTrend UPTREND_HH_HL, got %s", res.DowTrend)
	}
	if res.PositionalZone != "PULLBACK_BUY" && res.PositionalZone != "BREAKOUT_BUY" {
		t.Errorf("expected PULLBACK_BUY or BREAKOUT_BUY, got %s", res.PositionalZone)
	}
}

func TestDetectSwingDoji(t *testing.T) {
	// 1. Swing High with Gravestone/Shooting Star Doji (High wick rejection at recent high)
	highDojiCandle := data.Candle{
		Open:  199.5,
		High:  210.0, // Long upper wick (10 pts)
		Low:   199.0, // Small lower wick (0.5 pts)
		Close: 200.0, // Body = 0.5 pts, Range = 11.0 pts => Wick = 95.4%
	}
	recentHigh := 210.0
	recentLow := 170.0

	isDoji, dojiType, wickPct, upperPct, _, _ := DetectSwingDoji(highDojiCandle, recentHigh, recentLow)
	if !isDoji {
		t.Errorf("expected isDoji=true for Swing High Doji, got false")
	}
	if dojiType != "SWING_HIGH_DOJI" {
		t.Errorf("expected SWING_HIGH_DOJI, got %s", dojiType)
	}
	if wickPct < 80.0 {
		t.Errorf("expected wickPct > 80%%, got %.2f%%", wickPct)
	}
	if upperPct < 80.0 {
		t.Errorf("expected upperPct > 80%%, got %.2f%%", upperPct)
	}

	// 2. Swing Low with Dragonfly/Hammer Doji (Long lower wick rejection at recent low)
	lowDojiCandle := data.Candle{
		Open:  100.5,
		High:  101.0, // Small upper wick (0.5 pts)
		Low:   90.0,  // Long lower wick (10 pts)
		Close: 100.0, // Body = 0.5 pts, Range = 11.0 pts => Wick = 95.4%
	}
	recentHigh2 := 140.0
	recentLow2 := 90.0

	isDoji2, dojiType2, wickPct2, _, lowerPct2, _ := DetectSwingDoji(lowDojiCandle, recentHigh2, recentLow2)
	if !isDoji2 {
		t.Errorf("expected isDoji=true for Swing Low Doji, got false")
	}
	if dojiType2 != "SWING_LOW_DOJI" {
		t.Errorf("expected SWING_LOW_DOJI, got %s", dojiType2)
	}
	if lowerPct2 < 80.0 {
		t.Errorf("expected lowerPct > 80%%, got %.2f%%", lowerPct2)
	}
	if wickPct2 < 80.0 {
		t.Errorf("expected wickPct > 80%%, got %.2f%%", wickPct2)
	}

	// 3. Normal Trend Candle (Big body, small wicks) - should NOT trigger
	normalCandle := data.Candle{
		Open:  100.0,
		High:  110.0,
		Low:   99.0,
		Close: 109.0, // Body = 9 pts, Range = 11 pts => Wick = 18.2%
	}
	isDoji3, _, _, _, _, _ := DetectSwingDoji(normalCandle, 110.0, 90.0)
	if isDoji3 {
		t.Errorf("expected isDoji=false for normal candle, got true")
	}
}

func TestDetectSwingDoji_CIPLA_RealClose(t *testing.T) {
	// Real CIPLA 2026-12-04 daily candle (official close 1477.6, not post-market LTP 1470.0)
	cipla := data.Candle{
		Open:  1470.0,
		High:  1480.1,
		Low:   1448.0,
		Close: 1477.6,
	}
	_, _, wickPct, upperPct, lowerPct, _ := DetectSwingDoji(cipla, 1471.90, 1420.0)
	if wickPct != 76.3 {
		t.Errorf("expected wickPct 76.3%%, got %.1f%%", wickPct)
	}
	if upperPct != 7.8 {
		t.Errorf("expected upperPct 7.8%%, got %.1f%%", upperPct)
	}
	if lowerPct != 68.5 {
		t.Errorf("expected lowerPct 68.5%%, got %.1f%%", lowerPct)
	}
}

func TestDetectSwingDoji_EdgeCases(t *testing.T) {
	// 1. Bullish Hammer (dominant lower wick 80%, tiny upper wick 5%) near Swing High must NOT trigger SWING_HIGH_DOJI
	hammerAtHigh := data.Candle{
		Open:  1494.0,
		High:  1495.0,
		Low:   1475.0,
		Close: 1491.0, // Body=3 (15%), Upper=1 (5%), Lower=16 (80%), Wick=85%
	}
	isDoji, dojiType, _, _, _, _ := DetectSwingDoji(hammerAtHigh, 1495.0, 1400.0)
	if isDoji || dojiType != "NONE" {
		t.Errorf("hammer near swing high should not trigger SWING_HIGH_DOJI, got isDoji=%v type=%s", isDoji, dojiType)
	}

	// 2. Bearish Shooting Star (dominant upper wick 80%, tiny lower wick 5%) near Swing Low must NOT trigger SWING_LOW_DOJI
	starAtLow := data.Candle{
		Open:  1003.0,
		High:  1020.0,
		Low:   999.0,
		Close: 1000.0, // Body=3 (14.3%), Upper=17 (81%), Lower=1 (4.8%), Wick=85.7%
	}
	isDoji2, dojiType2, _, _, _, _ := DetectSwingDoji(starAtLow, 1100.0, 1000.0)
	if isDoji2 || dojiType2 != "NONE" {
		t.Errorf("shooting star near swing low should not trigger SWING_LOW_DOJI, got isDoji=%v type=%s", isDoji2, dojiType2)
	}

	// 3. Doji far above Swing High (>3% overshoot) must NOT trigger SWING_HIGH_DOJI
	farAbove := data.Candle{
		Open:  1060.0,
		High:  1065.0,
		Low:   1055.0,
		Close: 1060.5, // +6.5% above swingHigh=1000
	}
	isDoji3, dojiType3, _, _, _, _ := DetectSwingDoji(farAbove, 1000.0, 900.0)
	if isDoji3 || dojiType3 != "NONE" {
		t.Errorf("doji >3%% above swing high should not trigger, got isDoji=%v type=%s", isDoji3, dojiType3)
	}

	// 4. Tiny 1-tick flat candle (<0.2% range) must NOT trigger
	tinyCandle := data.Candle{
		Open:  1000.0,
		High:  1000.5,
		Low:   999.5,
		Close: 1000.1, // 0.1% range
	}
	isDoji4, _, _, _, _, _ := DetectSwingDoji(tinyCandle, 1000.0, 900.0)
	if isDoji4 {
		t.Errorf("tiny <0.2%% range candle should not trigger Swing Doji")
	}
}
