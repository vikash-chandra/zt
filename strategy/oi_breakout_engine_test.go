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

	// 9. Put Retracement Rule 2 (stays <= 50 pts below, Green bounce into 5-pt buffer, Red close below)
	t.Run("Put Retracement Rule 2 (5pt buffer)", func(t *testing.T) {
		eng := NewOIBreakoutEngine(DefaultOIBreakoutConfig("NIFTY 50"))
		oiFail := &mockOIProvider{pass: false, reason: "oi not ready"}
		eng.On1mCandleClose(&data.Candle{Time: day.Add(6 * time.Minute), Open: 25820, High: 25825, Low: 25805, Close: 25810}, oiFail)
		eng.On1mCandleClose(&data.Candle{Time: day.Add(7 * time.Minute), Open: 25805, High: 25806, Low: 25770, Close: 25775}, oiFail)
		// Green bounce candle reaches 25796 (within 5 pts of 25800)
		eng.On1mCandleClose(&data.Candle{Time: day.Add(8 * time.Minute), Open: 25775, High: 25796, Low: 25774, Close: 25794}, oiFail)
		// Red close below 25800 triggers PE_RETRACE_1
		sig := eng.On1mCandleClose(&data.Candle{Time: day.Add(9 * time.Minute), Open: 25794, High: 25796, Low: 25780, Close: 25782}, oiPass)
		if sig == nil || sig.OptionType != "PE" || sig.SetupName != "PE_RETRACE_1" {
			t.Fatalf("expected PE_RETRACE_1 after bounce, got %+v", sig)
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

	// 12. Call Retracement Rule 2 (close above 25900 <= 50 pts, Red pullback to <= 25905, Green close above)
	t.Run("Call Retracement Rule 2 (5pt buffer)", func(t *testing.T) {
		eng := NewOIBreakoutEngine(DefaultOIBreakoutConfig("NIFTY 50"))
		eng.On1mCandleClose(&data.Candle{Time: day.Add(6 * time.Minute), Open: 25880, High: 25890, Low: 25875, Close: 25885}, oiPass)
		// Close above 25900 (25915 <= 25950) -> arms breakout awaiting pullback
		eng.On1mCandleClose(&data.Candle{Time: day.Add(7 * time.Minute), Open: 25895, High: 25920, Low: 25892, Close: 25915}, oiPass)
		// Continuation Green candle without pullback must NOT trigger prematurely
		if sigPrem := eng.On1mCandleClose(&data.Candle{Time: day.Add(8 * time.Minute), Open: 25915, High: 25925, Low: 25902, Close: 25922}, oiPass); sigPrem != nil {
			t.Fatalf("expected continuation candle without pullback to NOT trigger, got %+v", sigPrem)
		}
		// Red pullback candle touching 25904 (<= 25905)
		eng.On1mCandleClose(&data.Candle{Time: day.Add(9 * time.Minute), Open: 25922, High: 25922, Low: 25904, Close: 25906}, oiPass)
		// Green reclaim close above 25900
		sig := eng.On1mCandleClose(&data.Candle{Time: day.Add(10 * time.Minute), Open: 25906, High: 25922, Low: 25904, Close: 25918}, oiPass)
		if sig == nil || sig.OptionType != "CE" || sig.SetupName != "CE_RETRACE_1" {
			t.Fatalf("expected CE_RETRACE_1 after N pullback, got %+v", sig)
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
		oiFail := &mockOIProvider{pass: false, reason: "oi not met"}
		eng.On1mCandleClose(&data.Candle{Time: day.Add(6 * time.Minute), Open: 25880, High: 25890, Low: 25875, Close: 25885}, oiFail)
		tMin := 7
		for r := 0; r < 3; r++ {
			// Pullback touch at 25900 then Green reclaim above 25900 (OI fails so count increments up to 3)
			eng.On1mCandleClose(&data.Candle{Time: day.Add(time.Duration(tMin) * time.Minute), Open: 25880, High: 25901, Low: 25875, Close: 25890}, oiFail)
			tMin++
			eng.On1mCandleClose(&data.Candle{Time: day.Add(time.Duration(tMin) * time.Minute), Open: 25890, High: 25915, Low: 25888, Close: 25910}, oiFail)
			tMin++
		}
		if snap := eng.GetStateSnapshot(); snap.CallRetraceCount != 3 {
			t.Fatalf("expected CallRetraceCount capped at 3, got %d", snap.CallRetraceCount)
		}
		// 4th retracement must NOT generate a signal even if OI passes
		eng.On1mCandleClose(&data.Candle{Time: day.Add(time.Duration(tMin) * time.Minute), Open: 25910, High: 25912, Low: 25895, Close: 25898}, oiPass)
		sig4 := eng.On1mCandleClose(&data.Candle{Time: day.Add(time.Duration(tMin+1) * time.Minute), Open: 25898, High: 25918, Low: 25896, Close: 25915}, oiPass)
		if sig4 != nil {
			t.Fatalf("expected 4th retracement blocked by max 3 cap, got %+v", sig4)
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

	// 18. Exact 2026-12-11 N-Formation Sequence (09:31 breakout, 09:32 ignored, 09:40 #1, 09:43 Red ignored, 09:44 #2, 09:53 #3)
	t.Run("2026-12-11 Exact N-Formation 1-2-3 Sequence", func(t *testing.T) {
		eng := NewOIBreakoutEngine(DefaultOIBreakoutConfig("NIFTY 50"))
		oiFail := &mockOIProvider{pass: false, reason: "oi not met"}
		c := func(hh, mm int, o, h, l, cl float64) *data.Candle {
			return &data.Candle{Time: time.Date(2026, 12, 11, hh, mm, 0, 0, data.ISTLocation), Open: o, High: h, Low: l, Close: cl}
		}

		// Box 25600-25700
		eng.On1mCandleClose(c(9, 25, 25625.85, 25649.70, 25617.75, 25645.85), oiPass)
		// 09:31 breakout above 25700
		if sig := eng.On1mCandleClose(c(9, 31, 25695.95, 25714.40, 25693.90, 25708.55), oiPass); sig != nil {
			t.Fatalf("09:31 initial breakout must not trigger, got %+v", sig)
		}
		// 09:32 continuation Green candle must NOT trigger prematurely
		if sig := eng.On1mCandleClose(c(9, 32, 25707.75, 25724.75, 25701.80, 25716.15), oiPass); sig != nil {
			t.Fatalf("09:32 continuation candle must not trigger without pullback, got %+v", sig)
		}
		// 09:34-09:39 dip below 25700
		eng.On1mCandleClose(c(9, 34, 25717.65, 25719.05, 25691.75, 25692.15), oiFail)
		eng.On1mCandleClose(c(9, 39, 25689.45, 25700.95, 25689.25, 25697.70), oiFail)
		// 09:40 (close 09:41) -> Retracement #1! (If OI fails, advances to #2)
		if sig := eng.On1mCandleClose(c(9, 40, 25697.55, 25719.30, 25696.05, 25719.30), oiFail); sig != nil {
			t.Fatalf("expected nil when OI fails at #1")
		}
		if snap := eng.GetStateSnapshot(); snap.CallRetraceCount != 1 {
			t.Fatalf("expected CallRetraceCount=1 at 09:40, got %d", snap.CallRetraceCount)
		}
		// 09:43 Red candle touching 25702.75 (<= 25705) -> ignored for entry, arms #2 pullback
		if sig := eng.On1mCandleClose(c(9, 43, 25727.00, 25727.40, 25702.75, 25704.20), oiPass); sig != nil {
			t.Fatalf("09:43 Red candle must be ignored, got %+v", sig)
		}
		// 09:44 Green candle -> Retracement #2! (If OI fails, advances to #3)
		eng.On1mCandleClose(c(9, 44, 25703.75, 25718.10, 25698.75, 25711.85), oiFail)
		if snap := eng.GetStateSnapshot(); snap.CallRetraceCount != 2 {
			t.Fatalf("expected CallRetraceCount=2 at 09:44, got %d", snap.CallRetraceCount)
		}
		// 09:51-09:52 Red pullback -> 09:53 Green -> Retracement #3!
		eng.On1mCandleClose(c(9, 51, 25730.40, 25730.40, 25704.35, 25706.85), oiFail)
		eng.On1mCandleClose(c(9, 52, 25706.25, 25708.95, 25699.40, 25702.20), oiFail)
		sig3 := eng.On1mCandleClose(c(9, 53, 25701.95, 25720.75, 25701.75, 25715.55), oiPass)
		if sig3 == nil || sig3.SetupName != "CE_RETRACE_3" || sig3.OptionType != "CE" {
			t.Fatalf("expected CE_RETRACE_3 at 09:53, got %+v", sig3)
		}
	})
}

func TestOIBreakout_RuleBreakingAndConfig(t *testing.T) {
	baseDay := time.Date(2026, 12, 24, 9, 20, 0, 0, data.ISTLocation)
	mkCandle := func(minOffset int, o, h, l, c float64) *data.Candle {
		return &data.Candle{
			Time:  baseDay.Add(time.Duration(minOffset) * time.Minute),
			Open:  o,
			High:  h,
			Low:   l,
			Close: c,
		}
	}

	oiBear := &mockOIProvider{pass: true, reason: "3-Strike Cond3 Bearish: -16L", sum: -1600000, latest: -1600000}
	oiBull := &mockOIProvider{pass: true, reason: "3-Strike Cond3 Bullish: +18L", sum: 1800000, latest: 1800000}
	oiFail := &mockOIProvider{pass: false, reason: "OI neutral"}

	// 1. PE Direct Breakdown: Green candle closing below lowerStrike MUST NOT trigger PE_BREAKDOWN
	eng := NewOIBreakoutEngine(DefaultOIBreakoutConfig("NIFTY 50"))
	_ = eng.On1mCandleClose(mkCandle(1, 25820, 25835, 25805, 25810), oiBear)
	if sig := eng.On1mCandleClose(mkCandle(2, 25785, 25798, 25780, 25795), oiBear); sig != nil {
		t.Fatalf("expected nil on Green candle below lowerStrike, got %+v", sig)
	}

	// 2. PE Direct Breakdown: Red candle closing below lowerStrike with Bearish OI MUST trigger directly without retracement
	eng2 := NewOIBreakoutEngine(DefaultOIBreakoutConfig("NIFTY 50"))
	_ = eng2.On1mCandleClose(mkCandle(1, 25820, 25835, 25805, 25810), oiBear)
	sig2 := eng2.On1mCandleClose(mkCandle(2, 25805, 25808, 25790, 25792), oiBear)
	if sig2 == nil || sig2.OptionType != "PE" || sig2.SetupName != "PE_BREAKDOWN" {
		t.Fatalf("expected direct PE_BREAKDOWN, got %+v", sig2)
	}

	// 3. PE -N Retracement: >50pt excursion below lowerStrike aborts retracement
	eng3 := NewOIBreakoutEngine(DefaultOIBreakoutConfig("NIFTY 50"))
	_ = eng3.On1mCandleClose(mkCandle(1, 25820, 25835, 25805, 25810), oiFail)
	_ = eng3.On1mCandleClose(mkCandle(2, 25805, 25808, 25790, 25792), oiFail) // Arms putBelowArmed
	_ = eng3.On1mCandleClose(mkCandle(3, 25792, 25795, 25740, 25745), oiBear) // -60 pts below 25800 -> aborts
	_ = eng3.On1mCandleClose(mkCandle(4, 25745, 25802, 25745, 25798), oiBear) // Bounce
	if sig3 := eng3.On1mCandleClose(mkCandle(5, 25798, 25800, 25785, 25788), oiBear); sig3 != nil && sig3.SetupName == "PE_RETRACE_1" {
		t.Fatalf("expected PE_RETRACE_1 aborted after >50pt excursion, got %+v", sig3)
	}

	// 4. CE Direct Breakout MUST NOT trigger without +N retracement, even with strong Bullish OI
	eng4 := NewOIBreakoutEngine(DefaultOIBreakoutConfig("NIFTY 50"))
	_ = eng4.On1mCandleClose(mkCandle(1, 25860, 25885, 25855, 25880), oiBull) // Box 25800-25900
	if sig4 := eng4.On1mCandleClose(mkCandle(2, 25880, 25915, 25878, 25912), oiBull); sig4 != nil {
		t.Fatalf("expected nil on direct CE breakout (retracement mandatory), got %+v", sig4)
	}
	_ = eng4.On1mCandleClose(mkCandle(3, 25912, 25914, 25895, 25898), oiBull) // Pullback leg
	if sigRed := eng4.On1mCandleClose(mkCandle(4, 25910, 25912, 25901, 25904), oiBull); sigRed != nil {
		t.Fatalf("expected nil on Red candle close above upperStrike, got %+v", sigRed)
	}
	sigCE := eng4.On1mCandleClose(mkCandle(5, 25904, 25918, 25902, 25915), oiBull) // Green close > 25900
	if sigCE == nil || sigCE.OptionType != "CE" || sigCE.SetupName != "CE_RETRACE_1" {
		t.Fatalf("expected CE_RETRACE_1 after mandatory pullback + Green close, got %+v", sigCE)
	}

	// 5. Config Inversion & Time Window Guard
	invCfg := DefaultOIBreakoutConfig("NIFTY 50")
	invCfg.InvertOptionType = true
	invCfg.TradeStartTime = "09:30:00"
	eng5 := NewOIBreakoutEngine(invCfg)
	_ = eng5.On1mCandleClose(mkCandle(1, 25820, 25835, 25805, 25810), oiBear)
	if earlySig := eng5.On1mCandleClose(mkCandle(2, 25805, 25808, 25790, 25792), oiBear); earlySig != nil {
		t.Fatalf("expected nil before configured TradeStartTime 09:30:00, got %+v", earlySig)
	}
	sigInv := eng5.On1mCandleClose(mkCandle(12, 25805, 25808, 25790, 25792), oiBear)
	if sigInv == nil || sigInv.OptionType != "CE" || sigInv.SetupName != "PE_BREAKDOWN_INV" {
		t.Fatalf("expected inverted PE_BREAKDOWN_INV -> CE, got %+v", sigInv)
	}
}
