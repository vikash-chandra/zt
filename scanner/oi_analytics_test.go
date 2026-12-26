package scanner

import (
	"testing"
	"time"

	"zerodha-trading/data"
)

func TestComputeOIPulseDiffPct(t *testing.T) {
	// Match IndexOI /oipulse sample: C = 193776, P = 236561 => D = +42785, D% = +18.09% => NEUTRAL
	diff, pct, sig := ComputeOIPulseDiffPct(193776, 236561)
	if diff != 42785 {
		t.Fatalf("expected diff 42785, got %d", diff)
	}
	if pct < 18.0 || pct > 18.2 {
		t.Fatalf("expected diffPct ~18.09, got %.2f", pct)
	}
	if sig != "NEUTRAL" {
		t.Fatalf("expected NEUTRAL, got %s", sig)
	}

	// Strong Bullish (>= +30%)
	_, pctBull, sigBull := ComputeOIPulseDiffPct(100000, 200000)
	if pctBull != 50.0 || sigBull != "BULLISH" {
		t.Fatalf("expected 50.0 BULLISH, got %.2f %s", pctBull, sigBull)
	}

	// Strong Bearish (<= -30%)
	_, pctBear, sigBear := ComputeOIPulseDiffPct(200000, 100000)
	if pctBear != -50.0 || sigBear != "BEARISH" {
		t.Fatalf("expected -50.0 BEARISH, got %.2f %s", pctBear, sigBear)
	}
}

func TestBuildThreeStrikeView_DiffAndChangeInDiff(t *testing.T) {
	loc := data.ISTLocation
	t1 := time.Date(2026, 11, 26, 15, 27, 0, 0, loc)
	t2 := time.Date(2026, 11, 26, 15, 30, 0, 0, loc)
	exp := time.Date(2026, 12, 1, 0, 0, 0, 0, loc)

	history := []data.FOStrikeOISnapshot{
		// Pre-market (08:24, 09:15) and post-market (20:19) rows must be filtered out
		{Symbol: "NIFTY 50", ExpiryDate: exp, StrikePrice: 25800, CallOI: 100, SpotPrice: 25800, SnapshotTime: time.Date(2026, 11, 26, 8, 24, 0, 0, loc)},
		{Symbol: "NIFTY 50", ExpiryDate: exp, StrikePrice: 25800, CallOI: 100, SpotPrice: 25800, SnapshotTime: time.Date(2026, 11, 26, 9, 15, 0, 0, loc)},
		{Symbol: "NIFTY 50", ExpiryDate: exp, StrikePrice: 25800, CallOI: 100, SpotPrice: 25800, SnapshotTime: time.Date(2026, 11, 26, 20, 19, 0, 0, loc)},

		{Symbol: "NIFTY 50", ExpiryDate: exp, StrikePrice: 25800, CallOI: 5000000, CallOIChange: -800000, PutOI: 7000000, PutOIChange: 1500000, SpotPrice: 25880, LotSize: 65, SnapshotTime: t1},
		{Symbol: "NIFTY 50", ExpiryDate: exp, StrikePrice: 25850, CallOI: 3000000, CallOIChange: 400000, PutOI: 5000000, PutOIChange: 1100000, SpotPrice: 25880, LotSize: 65, SnapshotTime: t1},
		{Symbol: "NIFTY 50", ExpiryDate: exp, StrikePrice: 25900, CallOI: 6000000, CallOIChange: 2500000, PutOI: 8000000, PutOIChange: 2800000, SpotPrice: 25880, LotSize: 65, SnapshotTime: t1},

		{Symbol: "NIFTY 50", ExpiryDate: exp, StrikePrice: 25800, CallOI: 4900000, CallOIChange: -879970, PutOI: 7100000, PutOIChange: 1544595, SpotPrice: 25884.5, LotSize: 65, SnapshotTime: t2},
		{Symbol: "NIFTY 50", ExpiryDate: exp, StrikePrice: 25850, CallOI: 2990000, CallOIChange: 393705, PutOI: 5010000, PutOIChange: 1100970, SpotPrice: 25884.5, LotSize: 65, SnapshotTime: t2},
		{Symbol: "NIFTY 50", ExpiryDate: exp, StrikePrice: 25900, CallOI: 6050000, CallOIChange: 2531750, PutOI: 8050000, PutOIChange: 2834715, SpotPrice: 25884.5, LotSize: 65, SnapshotTime: t2},
	}

	view := BuildThreeStrikeView("NIFTY 50", "2026-11-26", "", 25800, 3, history, []string{"2026-11-26"})
	if len(view.AvailableTimes) == 0 || view.AvailableTimes[0] != "09:16" {
		t.Fatalf("expected AvailableTimes to start at 09:16, got %v", view.AvailableTimes)
	}
	if view.TotalCallChg != 2045485 || view.TotalPutChg != 5480280 || view.TotalDiffPC != 3434795 {
		t.Fatalf("unexpected 3-strike totals: call=%d put=%d diff=%d", view.TotalCallChg, view.TotalPutChg, view.TotalDiffPC)
	}
	if len(view.IntradayRows) != 2 {
		t.Fatalf("expected 2 intraday rows, got %d", len(view.IntradayRows))
	}
	// Latest row first (15:30)
	latest := view.IntradayRows[0]
	if latest.Time != "15:30" || latest.Difference != 3434795 {
		t.Fatalf("unexpected latest row: %+v", latest)
	}
	// t1 diff = (1500000+1100000+2800000) - (-800000+400000+2500000) = 5400000 - 2100000 = 3300000
	// change_in_diff = 3434795 - 3300000 = 134795
	if latest.ChangeInDifference != 134795 {
		t.Fatalf("expected change_in_difference 134795, got %d", latest.ChangeInDifference)
	}
}

func TestBuildOIPulseView_NoFutureCheckpoints(t *testing.T) {
	loc := data.ISTLocation
	t1 := time.Date(2026, 11, 27, 9, 30, 0, 0, loc)
	t2 := time.Date(2026, 11, 27, 13, 15, 0, 0, loc)
	exp := time.Date(2026, 12, 1, 0, 0, 0, 0, loc)

	history := []data.FOStrikeOISnapshot{
		{Symbol: "NIFTY 50", ExpiryDate: exp, StrikePrice: 25650, CallOIChange: 65000, PutOIChange: 130000, SpotPrice: 25650, LotSize: 65, SnapshotTime: t1},
		{Symbol: "NIFTY 50", ExpiryDate: exp, StrikePrice: 25650, CallOIChange: 130000, PutOIChange: 65000, SpotPrice: 25670, LotSize: 65, SnapshotTime: t2},
	}

	pulse := BuildOIPulseView("NIFTY 50", "2026-11-27", history, []string{"2026-11-27"})
	if len(pulse.Checkpoints) == 0 {
		t.Fatalf("expected checkpoints up to 13:15")
	}
	lastCP := pulse.Checkpoints[len(pulse.Checkpoints)-1]
	if lastCP.CheckpointTime != "13:15" {
		t.Fatalf("expected last checkpoint 13:15, got %s", lastCP.CheckpointTime)
	}
}

func TestBuildOptionChainAView_StockWorksAfterHours(t *testing.T) {
	loc := data.ISTLocation
	afterHours := time.Date(2026, 12, 4, 21, 58, 0, 0, loc)
	exp := time.Date(2026, 12, 31, 0, 0, 0, 0, loc)
	snaps := []data.FOStrikeOISnapshot{
		{Symbol: "RELIANCE", ExpiryDate: exp, StrikePrice: 1500, CallOI: 100000, PutOI: 80000, CallLTP: 25, PutLTP: 20, SpotPrice: 1505, LotSize: 500, SnapshotTime: afterHours},
		{Symbol: "RELIANCE", ExpiryDate: exp, StrikePrice: 1520, CallOI: 120000, PutOI: 60000, CallLTP: 15, PutLTP: 30, SpotPrice: 1505, LotSize: 500, SnapshotTime: afterHours},
	}

	view := BuildOptionChainAView("RELIANCE", "2026-12-04", "", true, true, snaps, []string{"2026-12-04"})
	if len(view.Rows) != 2 {
		t.Fatalf("expected 2 stock option chain rows after hours, got %d", len(view.Rows))
	}
	if view.Rows[0].StrikePrice != 1520 {
		t.Fatalf("expected descending sort starting at 1520, got %.0f", view.Rows[0].StrikePrice)
	}
}

func TestBuildThreeStrikeView_IntervalAlignment(t *testing.T) {
	loc := data.ISTLocation
	exp := time.Date(2026, 12, 31, 0, 0, 0, 0, loc)
	var snaps []data.FOStrikeOISnapshot
	// Generate 1m snapshots from 09:16 to 09:24
	for m := 16; m <= 24; m++ {
		ts := time.Date(2026, 12, 24, 9, m, 0, 0, loc)
		for _, strike := range []float64{25200, 25250, 25300} {
			snaps = append(snaps, data.FOStrikeOISnapshot{
				Symbol:       "NIFTY",
				ExpiryDate:   exp,
				StrikePrice:  strike,
				CallOIChange: int64(m * 10000),
				PutOIChange:  int64(m * 12000),
				SpotPrice:    25260,
				SnapshotTime: ts,
			})
		}
	}

	// 3m interval MUST start at 09:18 (then 09:21, 09:24), NOT 09:16
	view3 := BuildThreeStrikeView("NIFTY", "2026-12-24", "", 25200, 3, snaps, []string{"2026-12-24"})
	if len(view3.IntradayRows) != 3 {
		t.Fatalf("3m: expected 3 intraday rows (09:18, 09:21, 09:24), got %d", len(view3.IntradayRows))
	}
	want3 := []string{"09:24", "09:21", "09:18"}
	for i, w := range want3 {
		if view3.IntradayRows[i].Time != w {
			t.Errorf("3m row[%d]: got %s, want %s", i, view3.IntradayRows[i].Time, w)
		}
	}

	// 1m interval MUST start at 09:16 (last in newest-first order)
	view1 := BuildThreeStrikeView("NIFTY", "2026-12-24", "", 25200, 1, snaps, []string{"2026-12-24"})
	if len(view1.IntradayRows) != 9 || view1.IntradayRows[len(view1.IntradayRows)-1].Time != "09:16" {
		t.Fatalf("1m: expected 9 rows ending/starting at 09:16, got %d (%v)", len(view1.IntradayRows), view1.IntradayRows[len(view1.IntradayRows)-1].Time)
	}

	// 5m interval MUST start at 09:20
	view5 := BuildThreeStrikeView("NIFTY", "2026-12-24", "", 25200, 5, snaps, []string{"2026-12-24"})
	if len(view5.IntradayRows) != 1 || view5.IntradayRows[0].Time != "09:20" {
		t.Fatalf("5m: expected 1 row at 09:20, got %+v", view5.IntradayRows)
	}
}

func TestBuildThreeStrikeView_NoDuplicateStrikes(t *testing.T) {
	loc := data.ISTLocation
	ts := time.Date(2026, 12, 24, 10, 0, 0, 0, loc)
	nearExp := time.Date(2026, 12, 31, 0, 0, 0, 0, loc)
	farExp := time.Date(2027, 1, 28, 0, 0, 0, 0, loc)

	// Simulate duplicate StrikePrice rows at the same timestamp (e.g. near + far expiry)
	snaps := []data.FOStrikeOISnapshot{
		{Symbol: "NIFTY", ExpiryDate: farExp, StrikePrice: 25200, CallOI: 1000, PutOI: 2000, SpotPrice: 25260, SnapshotTime: ts},
		{Symbol: "NIFTY", ExpiryDate: nearExp, StrikePrice: 25200, CallOI: 50000, PutOI: 70000, SpotPrice: 25260, SnapshotTime: ts},
		{Symbol: "NIFTY", ExpiryDate: nearExp, StrikePrice: 25250, CallOI: 40000, PutOI: 60000, SpotPrice: 25260, SnapshotTime: ts},
		{Symbol: "NIFTY", ExpiryDate: nearExp, StrikePrice: 25250, CallOI: 30000, PutOI: 50000, SpotPrice: 25260, SnapshotTime: ts},
		{Symbol: "NIFTY", ExpiryDate: nearExp, StrikePrice: 25300, CallOI: 80000, PutOI: 30000, SpotPrice: 25260, SnapshotTime: ts},
	}

	view := BuildThreeStrikeView("NIFTY", "2026-12-24", "", 25200, 3, snaps, []string{"2026-12-24"})
	if len(view.Ladder) != 3 {
		t.Fatalf("expected 3 unique strikes in Ladder, got %d: %+v", len(view.Ladder), view.Ladder)
	}
	seen := make(map[float64]bool)
	for _, row := range view.Ladder {
		if seen[row.StrikePrice] {
			t.Fatalf("duplicate strike %.0f found in Ladder", row.StrikePrice)
		}
		seen[row.StrikePrice] = true
		if row.StrikePrice == 25200 && row.NetOI != 20000 {
			t.Fatalf("expected nearest expiry 25200 NetOI=20000, got %d", row.NetOI)
		}
	}
}
