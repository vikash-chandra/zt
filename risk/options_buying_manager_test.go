package risk

import (
	"testing"
	"time"

	"zerodha-trading/data"
)

func TestOptionsBuyingManager_SpotSL_And_GannTrailing(t *testing.T) {
	mgr := NewOptionsBuyingManager(OptionsBuyingConfig{
		IndexSymbol:     "NIFTY 50",
		BaseLotSize:     65,
		SpotSLPoints:    25.0,
		MaxOptionSLPct:  30.0,
		GannTargetLevel: 2,
		GannPartialPct:  50.0,
		TimeStopMinutes: 30,
	}, 1000000.0)

	entryTime := time.Date(2026, 11, 27, 9, 30, 0, 0, data.ISTLocation)
	pos := mgr.OpenPosition("ORD1", "NIFTY26NOV24200CE", "NFO", "2026-11-27", "CE", "SUPPORT_TRADE", 130, 65, 150.0, 24210.0, entryTime)
	if pos.SpotSL != 24185.0 {
		t.Fatalf("expected initial SpotSL 24185.0 (24210-25), got %.2f", pos.SpotSL)
	}
	if len(pos.GannLevels) < 2 {
		t.Fatalf("expected >= 2 Gann levels, got %d", len(pos.GannLevels))
	}

	// Touch Gann Level 1 (R1) -> should partial book 65 qty and move SpotSL to EntrySpot (24210)
	r1 := pos.GannLevels[0].Price
	act, qty, _ := mgr.EvaluateTick(r1+1.0, 185.0, entryTime.Add(5*time.Minute))
	if act != "PARTIAL_BOOK_GANN" || qty != 65 {
		t.Fatalf("expected PARTIAL_BOOK_GANN of 65 qty at R1 (%.2f), got %s qty=%d", r1, act, qty)
	}
	active := mgr.GetActivePosition()
	if active.SpotSL != 24210.0 {
		t.Fatalf("expected SpotSL trailed to breakeven 24210.0, got %.2f", active.SpotSL)
	}

	// Touch Gann Level 2 (R2) -> should exit remaining 65 qty at EXIT_GANN_TARGET
	r2 := pos.GannLevels[1].Price
	act2, qty2, _ := mgr.EvaluateTick(r2+1.0, 220.0, entryTime.Add(10*time.Minute))
	if act2 != "EXIT_GANN_TARGET" || qty2 != 65 {
		t.Fatalf("expected EXIT_GANN_TARGET of 65 qty at R2 (%.2f), got %s qty=%d", r2, act2, qty2)
	}
}

func TestOptionsBuyingManager_InitialSpotSLHit(t *testing.T) {
	mgr := NewOptionsBuyingManager(OptionsBuyingConfig{
		IndexSymbol:     "NIFTY 50",
		BaseLotSize:     65,
		SpotSLPoints:    25.0,
		MaxOptionSLPct:  30.0,
		GannTargetLevel: 2,
	}, 1000000.0)

	entryTime := time.Date(2026, 11, 27, 9, 30, 0, 0, data.ISTLocation)
	mgr.OpenPosition("ORD2", "NIFTY26NOV24100PE", "NFO", "2026-11-27", "PE", "PE_BREAKDOWN", 65, 65, 140.0, 24090.0, entryTime)

	// PE SpotSL = 24090 + 25 = 24115
	act, qty, _ := mgr.EvaluateTick(24116.0, 125.0, entryTime.Add(2*time.Minute))
	if act != "EXIT_SPOT_SL" || qty != 65 {
		t.Fatalf("expected EXIT_SPOT_SL when spot >= 24115, got %s qty=%d", act, qty)
	}
}
