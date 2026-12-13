package strategy

import (
	"testing"
	"time"

	"zerodha-trading/data"
)

type mockOIProvider struct {
	pass   bool
	reason string
	sum    int64
	latest int64
}

func (m *mockOIProvider) EvaluateOIFilter(symbol string, strike float64, asOf time.Time, direction string, threshold int64, lookbackCount, spikeBars int) (bool, string, int64, int64) {
	return m.pass, m.reason, m.sum, m.latest
}

func (m *mockOIProvider) EvaluateThreeStrikeOIFilter(symbol string, lowerStrike, upperStrike, strikeStep float64, asOf time.Time, direction string) (bool, string, int64, int64) {
	return m.pass, m.reason, m.sum, m.latest
}

func TestOIBreakoutEngine_MarketDirectionAndStrikes(t *testing.T) {
	day := time.Date(2026, 12, 11, 9, 15, 0, 0, data.ISTLocation)

	// 1. User Ex 1: open 25831, prev close 25770 (<= 25800-30) -> BULLISH, box 25800-25900
	dir, lo, hi := ComputeMarketDirectionAndStrikes([]data.Candle{
		{Time: day.Add(-time.Minute), Open: 25772, High: 25775, Low: 25768, Close: 25770},
		{Time: day, Open: 25831, High: 25835, Low: 25825, Close: 25831},
	}, 25831, 100)
	if dir != "BULLISH" || lo != 25800 || hi != 25900 {
		t.Fatalf("Ex 1: expected BULLISH 25800-25900, got %s %.0f-%.0f", dir, lo, hi)
	}

	// 2. User Ex 2: open 25891, prev close 25931 (>= 25900+30) -> BEARISH, box 25800-25900
	dir, lo, hi = ComputeMarketDirectionAndStrikes([]data.Candle{
		{Time: day.Add(-time.Minute), Open: 25935, High: 25938, Low: 25930, Close: 25931},
		{Time: day, Open: 25891, High: 25895, Low: 25885, Close: 25891},
	}, 25891, 100)
	if dir != "BEARISH" || lo != 25800 || hi != 25900 {
		t.Fatalf("Ex 2: expected BEARISH 25800-25900, got %s %.0f-%.0f", dir, lo, hi)
	}

	// 3. User Ex 3: 10:00 AM at 25891, 10 min before at 25811 -> BULLISH, box 25800-25900
	dir, lo, hi = ComputeMarketDirectionAndStrikes([]data.Candle{
		{Time: day.Add(35 * time.Minute), Open: 25812, High: 25820, Low: 25810, Close: 25811},
		{Time: day.Add(45 * time.Minute), Open: 25885, High: 25895, Low: 25880, Close: 25891},
	}, 25891, 100)
	if dir != "BULLISH" || lo != 25800 || hi != 25900 {
		t.Fatalf("Ex 3: expected BULLISH 25800-25900, got %s %.0f-%.0f", dir, lo, hi)
	}

	// 4. Exact-100 tie-breaking: spot=25800 BULLISH -> 25800-25900; BEARISH -> 25700-25800
	dirB, loB, hiB := ComputeMarketDirectionAndStrikes([]data.Candle{
		{Time: day, Open: 25765, High: 25795, Low: 25765, Close: 25790},
	}, 25800, 100)
	if dirB != "BULLISH" || loB != 25800 || hiB != 25900 {
		t.Fatalf("Exact 100 Bullish: expected 25800-25900, got %s %.0f-%.0f", dirB, loB, hiB)
	}
	dirS, loS, hiS := ComputeMarketDirectionAndStrikes([]data.Candle{
		{Time: day, Open: 25835, High: 25835, Low: 25805, Close: 25810},
	}, 25800, 100)
	if dirS != "BEARISH" || loS != 25700 || hiS != 25800 {
		t.Fatalf("Exact 100 Bearish: expected 25700-25800, got %s %.0f-%.0f", dirS, loS, hiS)
	}

	// 5. 420-candle window boundary: touch 425 candles ago ignored; touch 10 candles ago used
	var candles []data.Candle
	candles = append(candles, data.Candle{Time: day, Open: 25940, High: 25945, Low: 25935, Close: 25935}) // Bearish touch >420 ago
	for i := 1; i <= 425; i++ {
		c := data.Candle{Time: day.Add(time.Duration(i) * time.Minute), Open: 25850, High: 25860, Low: 25840, Close: 25850}
		if i == 415 {
			c = data.Candle{Time: day.Add(time.Duration(i) * time.Minute), Open: 25765, High: 25775, Low: 25760, Close: 25770} // Bullish touch inside 420
		}
		candles = append(candles, c)
	}
	dir420, _, _ := ComputeMarketDirectionAndStrikes(candles, 25850, 100)
	if dir420 != "BULLISH" {
		t.Fatalf("expected 420-candle window to pick recent BULLISH touch, got %s", dir420)
	}
}

func TestOIBreakoutEngine_PutRules(t *testing.T) {
	day := time.Date(2026, 12, 11, 9, 15, 0, 0, data.ISTLocation)
	oiPass := &mockOIProvider{pass: true, reason: "3-Strike Cond1 Bearish", sum: -400000, latest: -150000}

	// 6. Put Direct Red Breakdown (no retracement required)
	t.Run("Put Direct Red Breakdown", func(t *testing.T) {
		eng := NewOIBreakoutEngine(DefaultOIBreakoutConfig("NIFTY 50"))
		eng.Seed1mCandles([]data.Candle{{Time: day.Add(-time.Minute), Open: 25935, High: 25935, Low: 25930, Close: 25931}})
		eng.On1mCandleClose(&data.Candle{Time: day.Add(6 * time.Minute), Open: 25820, High: 25825, Low: 25805, Close: 25810}, oiPass)
		sig := eng.On1mCandleClose(&data.Candle{Time: day.Add(7 * time.Minute), Open: 25808, High: 25810, Low: 25790, Close: 25792}, oiPass)
		if sig == nil || sig.OptionType != "PE" || sig.SetupName != "PE_BREAKDOWN" {
			t.Fatalf("expected PE_BREAKDOWN, got %+v", sig)
		}
	})

	// 7. Put Direct Breakdown rejected when candle is Green
	t.Run("Put Green Candle Rejected", func(t *testing.T) {
		eng := NewOIBreakoutEngine(DefaultOIBreakoutConfig("NIFTY 50"))
		eng.On1mCandleClose(&data.Candle{Time: day.Add(6 * time.Minute), Open: 25820, High: 25825, Low: 25805, Close: 25810}, oiPass)
		sig := eng.On1mCandleClose(&data.Candle{Time: day.Add(7 * time.Minute), Open: 25785, High: 25798, Low: 25782, Close: 25795}, oiPass)
		if sig != nil {
			t.Fatalf("expected green candle below lowerStrike to NOT trigger PE_BREAKDOWN, got %+v", sig)
		}
	})

	// 8. Put Retracement Rule 1 (close below -> touch lowerStrike -> Red close below within 10 candles)
	t.Run("Put Retracement Rule 1", func(t *testing.T) {
		eng := NewOIBreakoutEngine(DefaultOIBreakoutConfig("NIFTY 50"))
		oiFail := &mockOIProvider{pass: false, reason: "oi not ready"}
		eng.On1mCandleClose(&data.Candle{Time: day.Add(6 * time.Minute), Open: 25820, High: 25825, Low: 25805, Close: 25810}, oiFail)
		// Initial breakdown fails OI
		eng.On1mCandleClose(&data.Candle{Time: day.Add(7 * time.Minute), Open: 25805, High: 25806, Low: 25788, Close: 25790}, oiFail)
		// Pulls back up and touches 25800 (closes above 25800)
		eng.On1mCandleClose(&data.Candle{Time: day.Add(8 * time.Minute), Open: 25790, High: 25804, Low: 25789, Close: 25802}, oiPass)
		// Candle 1 after touch: Red close below 25800
		sig := eng.On1mCandleClose(&data.Candle{Time: day.Add(9 * time.Minute), Open: 25799, High: 25801, Low: 25785, Close: 25788}, oiPass)
		if sig == nil || sig.OptionType != "PE" || sig.SetupName != "PE_RETRACE_1" {
			t.Fatalf("expected PE_RETRACE_1, got %+v", sig)
		}
	})

	// 9. Put Retracement Rule 2 (stays <= 50 pts below, retests within 5-pt buffer, Red close below)
	t.Run("Put Retracement Rule 2 (5pt buffer)", func(t *testing.T) {
		eng := NewOIBreakoutEngine(DefaultOIBreakoutConfig("NIFTY 50"))
		oiFail := &mockOIProvider{pass: false, reason: "oi not ready"}
		eng.On1mCandleClose(&data.Candle{Time: day.Add(6 * time.Minute), Open: 25820, High: 25825, Low: 25805, Close: 25810}, oiFail)
		eng.On1mCandleClose(&data.Candle{Time: day.Add(7 * time.Minute), Open: 25805, High: 25806, Low: 25770, Close: 25775}, oiFail)
		// Comes back to 25796 (within 5 pts of 25800) and closes Red below 25800
		sig := eng.On1mCandleClose(&data.Candle{Time: day.Add(8 * time.Minute), Open: 25794, High: 25796, Low: 25780, Close: 25782}, oiPass)
		if sig == nil || sig.OptionType != "PE" || sig.SetupName != "PE_RETRACE_2" {
			t.Fatalf("expected PE_RETRACE_2, got %+v", sig)
		}
	})
}

func TestOIBreakoutEngine_CallRulesAndLimits(t *testing.T) {
	day := time.Date(2026, 12, 11, 9, 15, 0, 0, data.ISTLocation)
	oiPass := &mockOIProvider{pass: true, reason: "3-Strike Cond2 Bullish", sum: 1300000, latest: 700000}

	// 10. Call direct breakout WITHOUT retracement is blocked (retracement mandatory)
	t.Run("Call Direct Breakout Blocked Without Retracement", func(t *testing.T) {
		eng := NewOIBreakoutEngine(DefaultOIBreakoutConfig("NIFTY 50"))
		eng.On1mCandleClose(&data.Candle{Time: day.Add(6 * time.Minute), Open: 25880, High: 25890, Low: 25875, Close: 25885}, oiPass)
		sig := eng.On1mCandleClose(&data.Candle{Time: day.Add(7 * time.Minute), Open: 25886, High: 25915, Low: 25885, Close: 25912}, oiPass)
		if sig != nil {
			t.Fatalf("expected direct Call breakout without retracement to be blocked, got %+v", sig)
		}
		if snap := eng.GetStateSnapshot(); snap.CallRetraceState == "IDLE" {
			t.Fatalf("expected Call Retrace Rule 2 to be armed after breakout, got IDLE")
		}
	})

	// 11. Call Retracement Rule 1 (touch 25900, pullback <= 50 pts, Green close above within 10 candles)
	t.Run("Call Retracement Rule 1", func(t *testing.T) {
		eng := NewOIBreakoutEngine(DefaultOIBreakoutConfig("NIFTY 50"))
		eng.On1mCandleClose(&data.Candle{Time: day.Add(6 * time.Minute), Open: 25880, High: 25890, Low: 25875, Close: 25885}, oiPass)
		// Touch 25900 and close <= 25900
		eng.On1mCandleClose(&data.Candle{Time: day.Add(7 * time.Minute), Open: 25888, High: 25901, Low: 25885, Close: 25892}, oiPass)
		// Pullback 35 pts below 25900 (25865 >= 25850)
		eng.On1mCandleClose(&data.Candle{Time: day.Add(8 * time.Minute), Open: 25885, High: 25886, Low: 25865, Close: 25875}, oiPass)
		// Green close above 25900
		sig := eng.On1mCandleClose(&data.Candle{Time: day.Add(9 * time.Minute), Open: 25888, High: 25915, Low: 25886, Close: 25910}, oiPass)
		if sig == nil || sig.OptionType != "CE" || sig.SetupName != "CE_RETRACE_1" {
			t.Fatalf("expected CE_RETRACE_1, got %+v", sig)
		}
	})

	// 12. Call Retracement Rule 2 (close above 25900 <= 50 pts, retest <= 25905, Green close above)
	t.Run("Call Retracement Rule 2 (5pt buffer)", func(t *testing.T) {
		eng := NewOIBreakoutEngine(DefaultOIBreakoutConfig("NIFTY 50"))
		eng.On1mCandleClose(&data.Candle{Time: day.Add(6 * time.Minute), Open: 25880, High: 25890, Low: 25875, Close: 25885}, oiPass)
		// Close above 25900 (25915 <= 25950) -> arms Rule 2
		eng.On1mCandleClose(&data.Candle{Time: day.Add(7 * time.Minute), Open: 25895, High: 25920, Low: 25892, Close: 25915}, oiPass)
		// Pullback to 25904 (<= 25905) and Green close above 25900
		sig := eng.On1mCandleClose(&data.Candle{Time: day.Add(8 * time.Minute), Open: 25906, High: 25922, Low: 25904, Close: 25918}, oiPass)
		if sig == nil || sig.OptionType != "CE" || sig.SetupName != "CE_RETRACE_2" {
			t.Fatalf("expected CE_RETRACE_2, got %+v", sig)
		}
	})

	// 13. Call Retrace Rule 1 aborted when pullback > 50 pts
	t.Run("Call Retrace >50pt Pullback Abort", func(t *testing.T) {
		eng := NewOIBreakoutEngine(DefaultOIBreakoutConfig("NIFTY 50"))
		eng.On1mCandleClose(&data.Candle{Time: day.Add(6 * time.Minute), Open: 25880, High: 25901, Low: 25875, Close: 25890}, oiPass)
		eng.On1mCandleClose(&data.Candle{Time: day.Add(7 * time.Minute), Open: 25885, High: 25886, Low: 25845, Close: 25860}, oiPass) // 55 pt pullback
		sig := eng.On1mCandleClose(&data.Candle{Time: day.Add(8 * time.Minute), Open: 25885, High: 25915, Low: 25885, Close: 25910}, oiPass)
		if sig != nil && sig.SetupName == "CE_RETRACE_1" {
			t.Fatalf("expected CE_RETRACE_1 aborted after >50 pt pullback, got %+v", sig)
		}
	})

	// 14. Call Retrace Rule 1 expires after 10 candles
	t.Run("Call Retrace 10-Candle Expiry", func(t *testing.T) {
		eng := NewOIBreakoutEngine(DefaultOIBreakoutConfig("NIFTY 50"))
		eng.On1mCandleClose(&data.Candle{Time: day.Add(6 * time.Minute), Open: 25880, High: 25901, Low: 25875, Close: 25890}, oiPass)
		for i := 1; i <= 10; i++ {
			eng.On1mCandleClose(&data.Candle{Time: day.Add(time.Duration(6+i) * time.Minute), Open: 25880, High: 25890, Low: 25875, Close: 25882}, oiPass)
		}
		if snap := eng.GetStateSnapshot(); snap.CallRetraceState != "IDLE" {
			t.Fatalf("expected CallRetraceState IDLE after 10 candles expiry, got %s", snap.CallRetraceState)
		}
	})

	// 15. Max 3 retracements cap
	t.Run("Max 3 Retracements Cap", func(t *testing.T) {
		eng := NewOIBreakoutEngine(DefaultOIBreakoutConfig("NIFTY 50"))
		eng.On1mCandleClose(&data.Candle{Time: day.Add(6 * time.Minute), Open: 25880, High: 25890, Low: 25875, Close: 25885}, oiPass)
		tMin := 7
		for r := 0; r < 4; r++ {
			eng.On1mCandleClose(&data.Candle{Time: day.Add(time.Duration(tMin) * time.Minute), Open: 25880, High: 25901, Low: 25875, Close: 25890}, oiPass)
			tMin++
			for i := 0; i < 10; i++ {
				eng.On1mCandleClose(&data.Candle{Time: day.Add(time.Duration(tMin) * time.Minute), Open: 25880, High: 25890, Low: 25875, Close: 25882}, oiPass)
				tMin++
			}
		}
		if snap := eng.GetStateSnapshot(); snap.CallRetraceCount != 3 {
			t.Fatalf("expected CallRetraceCount capped at 3, got %d", snap.CallRetraceCount)
		}
	})

	// 16. Audit Events & Seed1mCandles Replay Parity
	t.Run("Audit Decisions Emitted", func(t *testing.T) {
		eng := NewOIBreakoutEngine(DefaultOIBreakoutConfig("NIFTY 50"))
		var events []OIBreakoutAuditEvent
		eng.SetAuditHandler(func(ev OIBreakoutAuditEvent) { events = append(events, ev) })

		oiFail := &mockOIProvider{pass: false, reason: "3-Strike OI not met"}
		eng.On1mCandleClose(&data.Candle{Time: day, Open: 25850, High: 25860, Low: 25840, Close: 25855}, oiFail)                         // SKIPPED_GUARD
		eng.On1mCandleClose(&data.Candle{Time: day.Add(7 * time.Minute), Open: 25805, High: 25806, Low: 25788, Close: 25790}, oiFail)  // SKIPPED_OI_FILTER
		eng.On1mCandleClose(&data.Candle{Time: day.Add(8 * time.Minute), Open: 25792, High: 25804, Low: 25790, Close: 25802}, oiPass)  // STATE_TRANSITION
		sig := eng.On1mCandleClose(&data.Candle{Time: day.Add(9 * time.Minute), Open: 25799, High: 25801, Low: 25785, Close: 25788}, oiPass) // SIGNAL_TAKEN
		if sig == nil {
			t.Fatalf("expected signal on audit test")
		}
		decisions := map[string]bool{}
		for _, ev := range events {
			decisions[ev.Decision] = true
		}
		for _, want := range []string{"SKIPPED_GUARD", "SKIPPED_OI_FILTER", "STATE_TRANSITION", "SIGNAL_TAKEN"} {
			if !decisions[want] {
				t.Fatalf("expected audit decision %s, got %+v", want, decisions)
			}
		}
		for _, ev := range events {
			if ev.LowerStrike == 0 || ev.UpperStrike == 0 {
				t.Fatalf("expected LowerStrike/UpperStrike populated on every audit event, got %+v", ev)
			}
		}
	})

	// 17. InvertOptionType (Put setup -> CE, Call setup -> PE)
	t.Run("InvertOptionType Flips CE and PE", func(t *testing.T) {
		cfg := DefaultOIBreakoutConfig("NIFTY 50")
		cfg.InvertOptionType = true
		eng := NewOIBreakoutEngine(cfg)
		eng.On1mCandleClose(&data.Candle{Time: day.Add(6 * time.Minute), Open: 25820, High: 25825, Low: 25805, Close: 25810}, oiPass)
		sigPEInv := eng.On1mCandleClose(&data.Candle{Time: day.Add(7 * time.Minute), Open: 25808, High: 25810, Low: 25790, Close: 25792}, oiPass)
		if sigPEInv == nil || sigPEInv.OptionType != "CE" || sigPEInv.SetupName != "PE_BREAKDOWN_INV" {
			t.Fatalf("expected PE_BREAKDOWN_INV -> CE, got %+v", sigPEInv)
		}

		eng2 := NewOIBreakoutEngine(cfg)
		eng2.On1mCandleClose(&data.Candle{Time: day.Add(6 * time.Minute), Open: 25880, High: 25890, Low: 25875, Close: 25885}, oiPass)
		eng2.On1mCandleClose(&data.Candle{Time: day.Add(7 * time.Minute), Open: 25888, High: 25901, Low: 25885, Close: 25892}, oiPass)
		sigCEInv := eng2.On1mCandleClose(&data.Candle{Time: day.Add(8 * time.Minute), Open: 25890, High: 25915, Low: 25888, Close: 25910}, oiPass)
		if sigCEInv == nil || sigCEInv.OptionType != "PE" || sigCEInv.SetupName != "CE_RETRACE_1_INV" {
			t.Fatalf("expected CE_RETRACE_1_INV -> PE, got %+v", sigCEInv)
		}
	})
}
