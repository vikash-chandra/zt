package strategy

import (
	"testing"
	"time"

	"go.uber.org/zap"
	"zerodha-trading/data"
)

func TestEquityStrategies_RearmAfterCancel(t *testing.T) {
	logger := zap.NewNop()
	day := time.Date(2026, 12, 11, 9, 15, 0, 0, data.ISTLocation)
	future := time.Now().Add(2 * time.Minute)
	past := time.Now().Add(-2 * time.Second)

	t.Run("LowVolumeEngine RearmAfterCancel", func(t *testing.T) {
		eng := NewLowVolumeEngine(logger)
		eng.SetPreviousDayHighLow("RELIANCE", 1320, 1280)
		// 1st candle closes above PDH (BUY bias), 2nd candle qualifies as low volume setup
		eng.OnCandleClose(&data.Candle{Time: day, Open: 1325, High: 1335, Low: 1322, Close: 1332, Volume: 100000}, "RELIANCE")
		eng.OnCandleClose(&data.Candle{Time: day.Add(5 * time.Minute), Open: 1332, High: 1336, Low: 1328, Close: 1331, Volume: 5000}, "RELIANCE")

		sig1 := eng.CheckBreakout("RELIANCE", 1336.5, "BUY")
		if sig1 == nil {
			t.Fatalf("expected initial LowVolume BUY signal")
		}
		// While triggered, cannot re-trigger
		if sigDup := eng.CheckBreakout("RELIANCE", 1337.0, "BUY"); sigDup != nil {
			t.Fatalf("expected duplicate trigger blocked before rearm")
		}
		// Rearm with future nextCandleStart -> blocked before next candle starts
		eng.RearmAfterCancel("RELIANCE", future)
		if sigEarly := eng.CheckBreakout("RELIANCE", 1337.0, "BUY"); sigEarly != nil {
			t.Fatalf("expected trigger blocked before nextCandleStart")
		}
		// Rearm with past nextCandleStart -> re-triggers on next candle breakout
		eng.RearmAfterCancel("RELIANCE", past)
		sig2 := eng.CheckBreakout("RELIANCE", 1337.0, "BUY")
		if sig2 == nil || sig2.Action != "BUY" {
			t.Fatalf("expected LowVolume BUY re-trigger after cancel, got %+v", sig2)
		}
	})

	t.Run("VandeBharatEngine RearmAfterCancel", func(t *testing.T) {
		eng := NewVandeBharatEngine(logger, 3.0, 0.05, 1.0, 60.0, 0.0)
		eng.SetPreviousDayLevels("TCS", 4000, 3900, 3950)
		// 09:15 Master candle closes > PDH (4000)
		eng.OnCandleClose(&data.Candle{Time: day, Open: 4005, High: 4040, Low: 4002, Close: 4035, Volume: 100000}, "TCS")
		// 09:20 Candle 2 breaks Master High (4040) & closes GREEN -> Confirmation candle (trigger 4050)
		eng.OnCandleClose(&data.Candle{Time: day.Add(5 * time.Minute), Open: 4035, High: 4050, Low: 4030, Close: 4046, Volume: 90000}, "TCS")

		sig1 := eng.CheckBreakout("TCS", 4051.0, "BUY")
		if sig1 == nil {
			t.Fatalf("expected initial VandeBharat BUY signal")
		}
		eng.RearmAfterCancel("TCS", future)
		if sigEarly := eng.CheckBreakout("TCS", 4052.0, "BUY"); sigEarly != nil {
			t.Fatalf("expected VandeBharat blocked before nextCandleStart")
		}
		eng.RearmAfterCancel("TCS", past)
		// Candle 3 closes after breaking trigger (would normally expire if not rearmedFromCancel)
		eng.OnCandleClose(&data.Candle{Time: day.Add(10 * time.Minute), Open: 4046, High: 4052, Low: 4040, Close: 4044, Volume: 80000}, "TCS")
		sig2 := eng.CheckBreakout("TCS", 4051.0, "BUY")
		if sig2 == nil || sig2.Action != "BUY" {
			t.Fatalf("expected VandeBharat BUY re-trigger on next candle after cancel, got %+v", sig2)
		}
	})

	t.Run("FakeBreakoutEngine RearmAfterCancel", func(t *testing.T) {
		eng := NewFakeBreakoutEngine(logger, 4.0, 8.0, 4.0, 8.0, 1.0, 40.0)
		eng.SetPDHPDL("INFY", 1500, 1450, 1470)
		// Gap up > 4% (open 1540 -> +4.76%), RED 1st candle
		eng.OnCandleClose(&data.Candle{Time: day, Open: 1540, High: 1545, Low: 1525, Close: 1528, Volume: 100000}, "INFY")
		// 2nd candle RED inside range (<= 1% range) -> confirmation
		eng.OnCandleClose(&data.Candle{Time: day.Add(5 * time.Minute), Open: 1528, High: 1532, Low: 1522, Close: 1524, Volume: 80000}, "INFY")

		sig1 := eng.CheckBreakout("INFY", 1521.5, "SELL")
		if sig1 == nil {
			t.Fatalf("expected initial FakeBreakout SELL signal")
		}
		eng.RearmAfterCancel("INFY", future)
		if sigEarly := eng.CheckBreakout("INFY", 1521.0, "SELL"); sigEarly != nil {
			t.Fatalf("expected FakeBreakout blocked before nextCandleStart")
		}
		eng.RearmAfterCancel("INFY", past)
		sig2 := eng.CheckBreakout("INFY", 1521.0, "SELL")
		if sig2 == nil || sig2.Action != "SELL" {
			t.Fatalf("expected FakeBreakout SELL re-trigger after cancel, got %+v", sig2)
		}
	})
}
