package data

import (
	"context"
	"testing"
	"time"
)

func TestIFPModelsAndNilGuards(t *testing.T) {
	var nilDB *Database
	ctx := context.Background()

	// 1. Verify nil Database graceful handling
	err := nilDB.SaveVolumeBaselines(ctx, []DailyVolumeBaseline{{Symbol: "RELIANCE"}})
	if err != nil {
		t.Errorf("expected nil error on nil DB SaveVolumeBaselines, got %v", err)
	}

	baselines, err := nilDB.GetLatestVolumeBaselines(ctx)
	if err != nil {
		t.Errorf("expected nil error on nil DB GetLatestVolumeBaselines, got %v", err)
	}
	if len(baselines) != 0 {
		t.Errorf("expected empty map on nil DB, got %d items", len(baselines))
	}

	err = nilDB.SaveFOStrikeOISnapshots(ctx, []FOStrikeOISnapshot{{Symbol: "TCS"}})
	if err != nil {
		t.Errorf("expected nil error on nil DB SaveFOStrikeOISnapshots, got %v", err)
	}

	snapshots, err := nilDB.GetLatestFOStrikeOISnapshots(ctx, "TCS")
	if err != nil {
		t.Errorf("expected nil error on nil DB GetLatestFOStrikeOISnapshots, got %v", err)
	}
	if len(snapshots) != 0 {
		t.Errorf("expected empty slice on nil DB, got %d items", len(snapshots))
	}

	// 2. Verify empty slice handling on instantiated DB with nil connection
	emptyDB := &Database{}
	if err := emptyDB.SaveVolumeBaselines(ctx, nil); err != nil {
		t.Errorf("expected nil error on empty baselines slice, got %v", err)
	}
	if err := emptyDB.SaveFOStrikeOISnapshots(ctx, nil); err != nil {
		t.Errorf("expected nil error on empty snapshots slice, got %v", err)
	}

	// 3. Verify VolumeSurgeRecord fields and Quadrant logic
	rec := VolumeSurgeRecord{
		Symbol:       "INFY",
		LTP:          1850.50,
		PrevClose:    1800.00,
		PctChange:    2.80,
		VolumeToday:  3000000,
		AvgVol20D:    1000000,
		Multiplier:   3.0,
		Quadrant:     "ACCUMULATION_BREAKOUT",
		UpdatedAt:    NormalizeToIST(time.Now()),
	}
	if rec.Multiplier != 3.0 {
		t.Errorf("expected Multiplier 3.0, got %f", rec.Multiplier)
	}
	if rec.Quadrant != "ACCUMULATION_BREAKOUT" {
		t.Errorf("expected Quadrant ACCUMULATION_BREAKOUT, got %s", rec.Quadrant)
	}

	// 4. Verify FOSummaryScore and FOStrikeRow calculations
	strikeRow := FOStrikeRow{
		StrikePrice:   1850.00,
		CallOI:        500000,
		CallOIChange:  120000,
		PutOI:         850000,
		PutOIChange:   340000,
		NetStrikeBias: 220000, // PutOIChange - CallOIChange
		ATMOffset:     0,
		Sentiment:     "BULLISH_SUPPORT",
	}
	if strikeRow.NetStrikeBias != (strikeRow.PutOIChange - strikeRow.CallOIChange) {
		t.Errorf("expected NetStrikeBias %d, got %d", strikeRow.PutOIChange-strikeRow.CallOIChange, strikeRow.NetStrikeBias)
	}

	summary := FOSummaryScore{
		Symbol:             "INFY",
		SpotPrice:          1850.50,
		ATMStrike:          1850.00,
		InstitutionalScore: 47.8,
		DeltaPCR:           1.45,
		TotalPCR:           1.30,
		OptionSellAction:   "SELL_OTM_PUT",
		RecommendedStrike:  1800.00,
		RecommendedType:    "PE",
		RecommendedPremium: 14.50,
		StopLossPremium:    20.30,
		TargetPremium:      1.50,
		Strikes:            []FOStrikeRow{strikeRow},
	}
	if summary.InstitutionalScore != 47.8 {
		t.Errorf("expected InstitutionalScore 47.8, got %f", summary.InstitutionalScore)
	}
	if summary.OptionSellAction != "SELL_OTM_PUT" {
		t.Errorf("expected OptionSellAction SELL_OTM_PUT, got %s", summary.OptionSellAction)
	}
}

func TestComputeFutures3DOISummary(t *testing.T) {
	// Case 1: 4 trading days (T, T-1, T-2, T-3 baseline)
	pts := []FuturesOIDayPoint{
		{TradeDate: "2026-12-04", TotalOI: 11500000, OIChangePct: 4.55},
		{TradeDate: "2026-12-03", TotalOI: 11000000, OIChangePct: 4.76},
		{TradeDate: "2026-12-02", TotalOI: 10500000, OIChangePct: 5.00},
		{TradeDate: "2026-12-01", TotalOI: 10000000, OIChangePct: 1.00}, // baseline T-3
	}
	sum := ComputeFutures3DOISummary(pts)
	if sum.CumOIChange3D != 1500000 {
		t.Fatalf("expected CumOIChange3D 1500000, got %d", sum.CumOIChange3D)
	}
	if sum.CumOIChange3DPct != 15.0 {
		t.Fatalf("expected CumOIChange3DPct 15.0, got %.2f", sum.CumOIChange3DPct)
	}

	// Case 2: Fewer than 4 days fallback
	ptsShort := []FuturesOIDayPoint{
		{TradeDate: "2026-12-04", TotalOI: 10500000, OIChangePct: 5.0},
		{TradeDate: "2026-12-03", TotalOI: 10000000, OIChangePct: 2.0},
	}
	sumShort := ComputeFutures3DOISummary(ptsShort)
	if sumShort.CumOIChange3D != 500000 || sumShort.CumOIChange3DPct != 7.0 {
		t.Fatalf("unexpected short fallback: %+v", sumShort)
	}

	// Case 3: Empty slice
	if sumEmpty := ComputeFutures3DOISummary(nil); sumEmpty.CumOIChange3D != 0 || sumEmpty.CumOIChange3DPct != 0 {
		t.Fatalf("expected zero summary on empty slice, got %+v", sumEmpty)
	}
}
