package risk

import (
	"testing"
	"time"

	"zerodha-trading/data"
)

func TestOptionsBuyingManager_SpotSL30_MaxLoss1000_AndGannCandleCloseTrailing(t *testing.T) {
	day := time.Date(2026, 12, 11, 9, 30, 0, 0, data.ISTLocation)

	t.Run("CE ±30-pt SpotSL & PE ±30-pt SpotSL", func(t *testing.T) {
		mgr := NewOptionsBuyingManager(OptionsBuyingConfig{
			IndexSymbol:     "NIFTY 50",
			BaseLotSize:     75,
			SpotSLPoints:    30,
			MaxLossPerTrade: 1000,
			MaxOptionSLPct:  50,
		}, 100000)

		ce := mgr.OpenPosition("O1", "NIFTY26DEC25800CE", "NFO", "2026-12-17", "CE", "CE_RETRACE_1", 75, 75, 150.0, 25850.0, day)
		if ce.SpotSL != 25820.0 {
			t.Fatalf("expected CE SpotSL 25820.0, got %.2f", ce.SpotSL)
		}
		if act, _, _ := mgr.EvaluateTick(25820.0, 145.0, day.Add(time.Minute)); act != "EXIT_SPOT_SL" {
			t.Fatalf("expected EXIT_SPOT_SL at 25820, got %s", act)
		}
		mgr.ClosePosition(145.0)

		pe := mgr.OpenPosition("O2", "NIFTY26DEC25900PE", "NFO", "2026-12-17", "PE", "PE_BREAKDOWN", 75, 75, 150.0, 25850.0, day.Add(5*time.Minute))
		if pe.SpotSL != 25880.0 {
			t.Fatalf("expected PE SpotSL 25880.0, got %.2f", pe.SpotSL)
		}
		if act, _, _ := mgr.EvaluateTick(25880.0, 145.0, day.Add(6*time.Minute)); act != "EXIT_SPOT_SL" {
			t.Fatalf("expected EXIT_SPOT_SL for PE at 25880, got %s", act)
		}
	})

	t.Run("MaxLoss 1000 OptionSL Calculation", func(t *testing.T) {
		mgr := NewOptionsBuyingManager(OptionsBuyingConfig{
			IndexSymbol:     "NIFTY 50",
			BaseLotSize:     50,
			SpotSLPoints:    30,
			MaxLossPerTrade: 1000,
			MaxOptionSLPct:  50,
		}, 100000)

		// qty = 50, maxLoss = 1000 -> 20 pts SL -> EntryPremium 120 -> OptionSL = 100
		pos := mgr.OpenPosition("O3", "NIFTY26DEC25800CE", "NFO", "2026-12-17", "CE", "CE_RETRACE_1", 50, 50, 120.0, 25850.0, day)
		if pos.OptionSL != 100.0 {
			t.Fatalf("expected OptionSL 100.0 (120 - 1000/50), got %.2f", pos.OptionSL)
		}
		if act, _, _ := mgr.EvaluateTick(25845.0, 100.0, day.Add(time.Minute)); act != "EXIT_OPTION_SL" {
			t.Fatalf("expected EXIT_OPTION_SL at 100.0, got %s", act)
		}
	})

	t.Run("Gann Candle-Close Trailing CE and PE (Intrabar Wick Ignored)", func(t *testing.T) {
		mgr := NewOptionsBuyingManager(OptionsBuyingConfig{
			IndexSymbol:     "NIFTY 50",
			BaseLotSize:     75,
			SpotSLPoints:    30,
			MaxLossPerTrade: 1000,
			GannTargetLevel: 0, // trail only
		}, 100000)

		ce := mgr.OpenPosition("O4", "NIFTY26DEC25800CE", "NFO", "2026-12-17", "CE", "CE_RETRACE_1", 75, 75, 150.0, 25850.0, day)
		if len(ce.GannLevels) < 2 {
			t.Fatalf("expected >= 2 Gann levels, got %d", len(ce.GannLevels))
		}
		g1 := ce.GannLevels[0].Price
		g2 := ce.GannLevels[1].Price

		// Intrabar tick above g1 must NOT trail Gann SL
		if act, _, _ := mgr.EvaluateTick(g1+2.0, 165.0, day.Add(30*time.Second)); act != "NONE" {
			t.Fatalf("intrabar tick must not trail Gann SL, got %s", act)
		}

		// 1m candle close above g1 -> SpotSL moves to EntrySpot (25850)
		act, _, _ := mgr.EvaluateOn1mCandleClose(&data.Candle{Time: day, Open: 25855, High: g1 + 5, Low: 25850, Close: g1 + 1.0}, 170.0)
		if act != "TRAIL_GANN" {
			t.Fatalf("expected TRAIL_GANN on 1m close above G1, got %s", act)
		}
		if mgr.GetActivePosition().SpotSL != 25850.0 {
			t.Fatalf("expected SpotSL trailed to EntrySpot 25850.0, got %.2f", mgr.GetActivePosition().SpotSL)
		}

		// 1m candle close above g2 -> SpotSL moves to previous Gann level g1
		act2, _, _ := mgr.EvaluateOn1mCandleClose(&data.Candle{Time: day.Add(time.Minute), Open: g1 + 1, High: g2 + 5, Low: g1, Close: g2 + 1.0}, 190.0)
		if act2 != "TRAIL_GANN" {
			t.Fatalf("expected TRAIL_GANN on 1m close above G2, got %s", act2)
		}
		if mgr.GetActivePosition().SpotSL != g1 {
			t.Fatalf("expected SpotSL trailed to previous Gann level %.2f, got %.2f", g1, mgr.GetActivePosition().SpotSL)
		}
		mgr.ClosePosition(190.0)

		// PE symmetric trailing
		pe := mgr.OpenPosition("O5", "NIFTY26DEC25900PE", "NFO", "2026-12-17", "PE", "PE_BREAKDOWN", 75, 75, 150.0, 25850.0, day.Add(5*time.Minute))
		pg1 := pe.GannLevels[0].Price
		pg2 := pe.GannLevels[1].Price

		actP1, _, _ := mgr.EvaluateOn1mCandleClose(&data.Candle{Time: day.Add(5 * time.Minute), Open: 25845, High: 25848, Low: pg1 - 5, Close: pg1 - 1.0}, 170.0)
		if actP1 != "TRAIL_GANN" || mgr.GetActivePosition().SpotSL != 25850.0 {
			t.Fatalf("expected PE TRAIL_GANN to EntrySpot 25850.0, got act=%s SpotSL=%.2f", actP1, mgr.GetActivePosition().SpotSL)
		}
		actP2, _, _ := mgr.EvaluateOn1mCandleClose(&data.Candle{Time: day.Add(6 * time.Minute), Open: pg1 - 1, High: pg1, Low: pg2 - 5, Close: pg2 - 1.0}, 190.0)
		if actP2 != "TRAIL_GANN" || mgr.GetActivePosition().SpotSL != pg1 {
			t.Fatalf("expected PE TRAIL_GANN to previous Gann level %.2f, got act=%s SpotSL=%.2f", pg1, actP2, mgr.GetActivePosition().SpotSL)
		}
	})
}
