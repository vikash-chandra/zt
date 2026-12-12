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

func TestOIDeltaBuffer_ThreeStrikeCond123_BearishAndBullish(t *testing.T) {
	day := time.Date(2026, 12, 11, 0, 0, 0, 0, ISTLocation)

	makeThreeStrikeSnaps := func(diffs []int64) []FOStrikeOISnapshot {
		// Distribute diff across 25800, 25850, 25900 (PutOIChange - CallOIChange)
		var snaps []FOStrikeOISnapshot
		var cumDiff int64
		for i, d := range diffs {
			ts := day.Add(9*time.Hour + time.Duration(18+i*3)*time.Minute)
			if i > 0 {
				cumDiff += d
			} else {
				cumDiff = d
			}
			// PutOIChange on 25800 = cumDiff, 25850 = 0, 25900 = 0
			snaps = append(snaps,
				FOStrikeOISnapshot{Symbol: "NIFTY 50", StrikePrice: 25800, SnapshotTime: ts, PutOIChange: cumDiff, CallOIChange: 0},
				FOStrikeOISnapshot{Symbol: "NIFTY 50", StrikePrice: 25850, SnapshotTime: ts, PutOIChange: 0, CallOIChange: 0},
				FOStrikeOISnapshot{Symbol: "NIFTY 50", StrikePrice: 25900, SnapshotTime: ts, PutOIChange: 0, CallOIChange: 0},
			)
		}
		return snaps
	}

	cases := []struct {
		name      string
		diffs     []int64 // diffs[0] is baseline bar (ChangeInDiff=0), diffs[1..] are ChangeInDiff
		dir       string
		wantPass  bool
		wantSubst string
	}{
		{"Bearish Cond1 (3x -1.2L)", []int64{0, -120000, -150000, -110000}, "BEARISH", true, "Cond1"},
		{"Bearish Cond2 (2x -6.5L)", []int64{0, 200000, -650000, -700000}, "BEARISH", true, "Cond2"},
		{"Bearish Cond3 (1x -15.5L)", []int64{0, 300000, 100000, -1550000}, "BEARISH", true, "Cond3"},
		{"Bearish Reject (last -14.9L, prev +1L)", []int64{0, -200000, 100000, -1490000}, "BEARISH", false, "not met"},
		{"Bearish Reject (only 2x -2L)", []int64{0, 50000, -200000, -200000}, "BEARISH", false, "not met"},
		{"Bullish Cond1 (3x +1.2L)", []int64{0, 120000, 130000, 140000}, "BULLISH", true, "Cond1"},
		{"Bullish Cond2 (2x +6.5L)", []int64{0, -100000, 650000, 620000}, "BULLISH", true, "Cond2"},
		{"Bullish Cond3 (1x +16L)", []int64{0, -200000, -100000, 1600000}, "BULLISH", true, "Cond3"},
		{"Bullish Reject (last +5L, prev -1L)", []int64{0, 200000, -100000, 500000}, "BULLISH", false, "not met"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			buf := NewOIDeltaBuffer(3)
			buf.IngestSnapshots("NIFTY 50", makeThreeStrikeSnaps(tc.diffs), false)
			asOf := day.Add(9*time.Hour + time.Duration(18+(len(tc.diffs)-1)*3)*time.Minute + time.Minute)
			ok, reason, _, _ := buf.EvaluateThreeStrikeOIFilter("NIFTY 50", 25800, 25900, 50, asOf, tc.dir)
			if ok != tc.wantPass {
				t.Fatalf("got ok=%v (reason=%s), want %v", ok, reason, tc.wantPass)
			}
		})
	}
}
