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

func TestOIBreakoutEngine_InitAndRangeShift(t *testing.T) {
	eng := NewOIBreakoutEngine(DefaultOIBreakoutConfig("NIFTY 50"))
	day := time.Date(2026, 11, 27, 9, 15, 0, 0, data.ISTLocation)

	// Open at 24112 -> LOWER = 24100, UPPER = 24200
	eng.On1mCandleClose(&data.Candle{Time: day, Open: 24112, High: 24130, Low: 24105, Close: 24125}, &mockOIProvider{})
	snap := eng.GetStateSnapshot()
	if snap.LowerStrike != 24100 || snap.UpperStrike != 24200 {
		t.Fatalf("expected 24100-24200 box, got %.0f-%.0f", snap.LowerStrike, snap.UpperStrike)
	}

	// Close at 24231 (> 24200 + 30) -> shift up to 24200-24300
	eng.On1mCandleClose(&data.Candle{Time: day.Add(10 * time.Minute), Open: 24210, High: 24235, Low: 24205, Close: 24231}, &mockOIProvider{})
	snap = eng.GetStateSnapshot()
	if snap.LowerStrike != 24200 || snap.UpperStrike != 24300 {
		t.Fatalf("expected upward shift to 24200-24300, got %.0f-%.0f", snap.LowerStrike, snap.UpperStrike)
	}

	// Close at 24169 (< 24200 - 30) -> shift down to 24100-24200
	eng.On1mCandleClose(&data.Candle{Time: day.Add(11 * time.Minute), Open: 24200, High: 24205, Low: 24165, Close: 24169}, &mockOIProvider{})
	snap = eng.GetStateSnapshot()
	if snap.LowerStrike != 24100 || snap.UpperStrike != 24200 {
		t.Fatalf("expected downward shift to 24100-24200, got %.0f-%.0f", snap.LowerStrike, snap.UpperStrike)
	}
}

func TestOIBreakoutEngine_PEBreakdown(t *testing.T) {
	eng := NewOIBreakoutEngine(DefaultOIBreakoutConfig("NIFTY 50"))
	day := time.Date(2026, 11, 27, 9, 15, 0, 0, data.ISTLocation)
	oi := &mockOIProvider{pass: true, reason: "3-bar bearish", sum: -1800000, latest: -700000}

	eng.On1mCandleClose(&data.Candle{Time: day, Open: 24150, High: 24160, Low: 24140, Close: 24145}, oi)

	// At 09:22, close at 24094 (<= 24100 - 5)
	sig := eng.On1mCandleClose(&data.Candle{Time: day.Add(7 * time.Minute), Open: 24102, High: 24105, Low: 24092, Close: 24094}, oi)
	if sig == nil || sig.OptionType != "PE" || sig.SetupName != "PE_BREAKDOWN" || sig.TargetStrike != 24100 {
		t.Fatalf("expected PE_BREAKDOWN at 24100, got %+v", sig)
	}
	if consumed := eng.ConsumePendingSignal(); consumed == nil || consumed.SetupName != "PE_BREAKDOWN" {
		t.Fatalf("expected pending signal to be consumable at next 1m open")
	}
}

func TestOIBreakoutEngine_SupportTrade_Reclaim(t *testing.T) {
	eng := NewOIBreakoutEngine(DefaultOIBreakoutConfig("NIFTY 50"))
	day := time.Date(2026, 11, 27, 9, 15, 0, 0, data.ISTLocation)
	oi := &mockOIProvider{pass: true, reason: "3-bar bullish", sum: 1800000, latest: 700000}

	// Init box 24100-24200
	eng.On1mCandleClose(&data.Candle{Time: day, Open: 24150, High: 24160, Low: 24140, Close: 24155}, oi)
	// T0 touch at 09:22 (within 5 pts of 24200, close <= 24200)
	eng.On1mCandleClose(&data.Candle{Time: day.Add(7 * time.Minute), Open: 24185, High: 24197, Low: 24180, Close: 24190}, oi)

	// 19 retracement candles staying >= 24150 (pullback <= 50)
	for i := 1; i <= 19; i++ {
		sig := eng.On1mCandleClose(&data.Candle{
			Time:  day.Add(time.Duration(7+i) * time.Minute),
			Open:  24170,
			High:  24185,
			Low:   24160,
			Close: 24175,
		}, oi)
		if sig != nil {
			t.Fatalf("did not expect signal before 20 retrace candles (at %d)", i)
		}
	}

	// 20th candle closes above 24200 by <= 20 pts (24212)
	sig := eng.On1mCandleClose(&data.Candle{
		Time:  day.Add(27 * time.Minute),
		Open:  24195,
		High:  24215,
		Low:   24192,
		Close: 24212,
	}, oi)
	if sig == nil || sig.OptionType != "CE" || sig.SetupName != "SUPPORT_TRADE" || sig.TargetStrike != 24200 {
		t.Fatalf("expected SUPPORT_TRADE CE at 24200, got %+v", sig)
	}
}

func TestOIBreakoutEngine_ResistanceTrade_Retest(t *testing.T) {
	eng := NewOIBreakoutEngine(DefaultOIBreakoutConfig("NIFTY 50"))
	day := time.Date(2026, 11, 27, 9, 15, 0, 0, data.ISTLocation)
	oi := &mockOIProvider{pass: true, reason: "single-bar bullish spike", sum: 1900000, latest: 1900000}

	// Init box 24100-24200
	eng.On1mCandleClose(&data.Candle{Time: day, Open: 24150, High: 24160, Low: 24140, Close: 24155}, oi)

	// Initial cross above 24200 by <= 30 pts (24215) at 09:22
	eng.On1mCandleClose(&data.Candle{Time: day.Add(7 * time.Minute), Open: 24195, High: 24220, Low: 24192, Close: 24215}, oi)

	// Candle 1: pulls back and touches 24200 (Low = 24198), forms strong green candle (body = 16 / range = 20 = 80% >= 60%)
	sig := eng.On1mCandleClose(&data.Candle{Time: day.Add(8 * time.Minute), Open: 24200, High: 24218, Low: 24198, Close: 24216}, oi)
	if sig == nil || sig.OptionType != "CE" || sig.SetupName != "RESISTANCE_TRADE" || sig.TargetStrike != 24200 {
		t.Fatalf("expected RESISTANCE_TRADE CE at 24200, got %+v", sig)
	}
}
