package data

import (
	"testing"
	"time"
)

func TestOIDeltaBuffer_EvaluateOIFilter_AndNoLookahead(t *testing.T) {
	buf := NewOIDeltaBuffer(3)
	day := time.Date(2026, 11, 27, 0, 0, 0, 0, ISTLocation)

	// Feed 3m snapshots at 09:18, 09:21, 09:24, 09:27, and a future 09:30
	// PutOIChange - CallOIChange progression:
	// 09:18 -> diff = 0 (first bar baseline, ChangeInDifference = 0)
	// 09:21 -> diff = +600,000 (ChangeInDifference = +600,000)
	// 09:24 -> diff = +1,200,000 (ChangeInDifference = +600,000)
	// 09:27 -> diff = +1,800,000 (ChangeInDifference = +600,000) -> 3-bar sum = +1,800,000 > +1,500,000 (all positive!)
	// 09:30 -> diff = +200,000 (ChangeInDifference = -1,600,000) -> Bearish spike in future!
	snaps := []FOStrikeOISnapshot{
		{Symbol: "NIFTY 50", StrikePrice: 24200, SnapshotTime: day.Add(9*time.Hour + 18*time.Minute), PutOIChange: 100000, CallOIChange: 100000},
		{Symbol: "NIFTY 50", StrikePrice: 24200, SnapshotTime: day.Add(9*time.Hour + 21*time.Minute), PutOIChange: 800000, CallOIChange: 200000},
		{Symbol: "NIFTY 50", StrikePrice: 24200, SnapshotTime: day.Add(9*time.Hour + 24*time.Minute), PutOIChange: 1500000, CallOIChange: 300000},
		{Symbol: "NIFTY 50", StrikePrice: 24200, SnapshotTime: day.Add(9*time.Hour + 27*time.Minute), PutOIChange: 2200000, CallOIChange: 400000},
		{Symbol: "NIFTY 50", StrikePrice: 24200, SnapshotTime: day.Add(9*time.Hour + 30*time.Minute), PutOIChange: 2200000, CallOIChange: 2000000},
	}

	added := buf.IngestSnapshots("NIFTY 50", snaps, false)
	if added != 5 {
		t.Fatalf("expected 5 bars ingested, got %d", added)
	}

	// Non-3m-aligned snapshot should be ignored when forceAlign=false
	ignored := buf.IngestSnapshots("NIFTY 50", []FOStrikeOISnapshot{
		{Symbol: "NIFTY 50", StrikePrice: 24200, SnapshotTime: day.Add(9*time.Hour + 28*time.Minute), PutOIChange: 9999999},
	}, false)
	if ignored != 0 {
		t.Fatalf("expected non-aligned snapshot to be ignored, got %d", ignored)
	}

	// As of 09:28:00, 09:30 bar MUST NOT be visible (no lookahead)
	asOf0928 := day.Add(9*time.Hour + 28*time.Minute)
	ok, _, sum, _ := buf.EvaluateOIFilter("NIFTY 50", 24200, asOf0928, "BULLISH", 1500000, 3, 2)
	if !ok || sum != 1800000 {
		t.Fatalf("expected 3-bar bullish pass with sum 1800000 at 09:28, got ok=%v sum=%d", ok, sum)
	}

	// Bearish at 09:28 should be false (09:30 bearish spike is in the future)
	okBear, _, _, _ := buf.EvaluateOIFilter("NIFTY 50", 24200, asOf0928, "BEARISH", 1500000, 3, 2)
	if okBear {
		t.Fatalf("expected bearish filter false at 09:28 (future 09:30 bar must not leak)")
	}

	// At 09:31:00, the 09:30 bearish single-bar spike (-1,600,000) IS visible
	asOf0931 := day.Add(9*time.Hour + 31*time.Minute)
	okBearAfter, _, val, _ := buf.EvaluateOIFilter("NIFTY 50", 24200, asOf0931, "BEARISH", 1500000, 3, 2)
	if !okBearAfter || val != -1600000 {
		t.Fatalf("expected single-bar bearish spike -1600000 at 09:31, got ok=%v val=%d", okBearAfter, val)
	}
}
