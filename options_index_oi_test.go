package main

import (
	"testing"
	"time"

	"zerodha-trading/data"
)

func TestResolve100PtStrikeBox(t *testing.T) {
	tests := []struct {
		name      string
		spot      float64
		trend     string
		wantLower float64
		wantUpper float64
	}{
		{
			name:      "mid-range bullish",
			spot:      24245.5,
			trend:     "BULLISH",
			wantLower: 24200,
			wantUpper: 24300,
		},
		{
			name:      "mid-range bearish",
			spot:      24289.0,
			trend:     "BEARISH",
			wantLower: 24200,
			wantUpper: 24300,
		},
		{
			name:      "exact 100 multiple bullish",
			spot:      24300.0,
			trend:     "BULLISH",
			wantLower: 24300,
			wantUpper: 24400,
		},
		{
			name:      "exact 100 multiple bearish",
			spot:      24300.0,
			trend:     "BEARISH",
			wantLower: 24200,
			wantUpper: 24300,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			low, high := resolve100PtStrikeBox(tc.spot, tc.trend, 100.0)
			if low != tc.wantLower || high != tc.wantUpper {
				t.Fatalf("resolve100PtStrikeBox(%.2f, %s) = (%.0f, %.0f), want (%.0f, %.0f)",
					tc.spot, tc.trend, low, high, tc.wantLower, tc.wantUpper)
			}
		})
	}
}

func TestIndexOIConfirmationWith100PtBox(t *testing.T) {
	buf := data.NewOIDeltaBuffer(3)
	loc := data.ISTLocation
	day := time.Date(2026, 12, 24, 9, 15, 0, 0, loc)

	// Seed 4 snapshots at 09:18, 09:21, 09:24, 09:27 so 3 completed 3m ChangeInDifference bars exist.
	// Strikes for NIFTY 50 box [24200, 24300] are 24200, 24250, 24300.
	// Make PutOIChange - CallOIChange increase by +200,000 per 3m bar across the 3 strikes (Bullish Cond 1: last 3 >= +1L).
	type snap struct {
		mins    int
		putChg  int64
		callChg int64
	}
	snaps := []snap{
		{mins: 3, putChg: 100000, callChg: 0},
		{mins: 6, putChg: 300000, callChg: 0},
		{mins: 9, putChg: 500000, callChg: 0},
		{mins: 12, putChg: 700000, callChg: 0},
	}

	var rows []data.FOStrikeOISnapshot
	for _, s := range snaps {
		ts := day.Add(time.Duration(s.mins) * time.Minute)
		for _, strike := range []float64{24200, 24250, 24300} {
			// Split across 3 strikes so sum per bar delta is +3 * (200k/3) ~ +200k (> +1L)
			rows = append(rows, data.FOStrikeOISnapshot{
				Symbol:       "NIFTY 50",
				StrikePrice:  strike,
				SnapshotTime: ts,
				PutOIChange:  s.putChg / 3,
				CallOIChange: s.callChg / 3,
			})
		}
	}
	buf.IngestSnapshots("NIFTY 50", rows, false)

	asOf := day.Add(15 * time.Minute) // 09:30 IST
	lower, upper := resolve100PtStrikeBox(24242.0, "BULLISH", 100.0)

	okBull, reasonBull, _, _ := buf.EvaluateThreeStrikeOIFilter("NIFTY 50", lower, upper, 0, asOf, "BULLISH")
	if !okBull {
		t.Fatalf("expected BULLISH 3-strike IndexOI confirmation to pass, got false (%s)", reasonBull)
	}

	okBear, _, _, _ := buf.EvaluateThreeStrikeOIFilter("NIFTY 50", lower, upper, 0, asOf, "BEARISH")
	if okBear {
		t.Fatalf("expected BEARISH 3-strike IndexOI confirmation to fail on bullish OI deltas")
	}
}
