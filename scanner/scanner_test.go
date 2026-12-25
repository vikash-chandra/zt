package scanner

import (
	"testing"
	"time"

	"zerodha-trading/data"
)

func TestAnalyzeSentiment(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		expected string
	}{
		{
			name:     "Positive headline with profit and surge",
			text:     "Tata Motors Q1 profit surges 45% with strong order growth",
			expected: "POSITIVE",
		},
		{
			name:     "Negative headline with loss and downgrade",
			text:     "Company reports heavy net loss following analyst downgrade",
			expected: "NEGATIVE",
		},
		{
			name:     "Neutral headline without financial keywords",
			text:     "Board meeting scheduled for next week",
			expected: "NEUTRAL",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := analyzeSentiment(tt.text)
			if got != tt.expected {
				t.Errorf("analyzeSentiment(%q) = %v; want %v", tt.text, got, tt.expected)
			}
		})
	}
}

func TestComputeQuantDecision(t *testing.T) {
	tests := []struct {
		name          string
		breakout      BreakoutType
		direction     string
		pct3D         float64
		newsSentiment string
		expectedDir   QuantDirection
		minScore      float64
	}{
		{
			name:          "Monthly High Breakout + Strong Momentum + Positive News",
			breakout:      MonthlyHighBreak,
			direction:     "BULLISH",
			pct3D:         3.5,
			newsSentiment: "POSITIVE",
			expectedDir:   StrongBullish,
			minScore:      75.0,
		},
		{
			name:          "Monthly Low Breakdown + Strong Negative Momentum + Negative News",
			breakout:      MonthlyLowBreak,
			direction:     "BEARISH",
			pct3D:         -3.5,
			newsSentiment: "NEGATIVE",
			expectedDir:   StrongBearish,
			minScore:      0.0,
		},
		{
			name:          "No Breakout + Neutral Momentum",
			breakout:      NoBreakout,
			direction:     "NEUTRAL",
			pct3D:         0.0,
			newsSentiment: "NEUTRAL",
			expectedDir:   Neutral,
			minScore:      40.0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir, score, act := computeQuantDecision("TEST", tt.breakout, tt.direction, tt.pct3D, tt.newsSentiment, 1.0, false, 0.0)
			if dir != tt.expectedDir {
				t.Errorf("computeQuantDecision() dir = %v; want %v", dir, tt.expectedDir)
			}
			if score < tt.minScore && tt.expectedDir == StrongBullish {
				t.Errorf("computeQuantDecision() score = %v; expected >= %v", score, tt.minScore)
			}
			if act == "" {
				t.Errorf("computeQuantDecision() recommended action should not be empty")
			}
		})
	}
}

func TestGetHighLowAndPctChange(t *testing.T) {
	now := time.Now()
	candles := []data.Candle{
		{Open: 100, High: 105, Low: 95, Close: 100, Time: now.AddDate(0, 0, -4)},
		{Open: 100, High: 110, Low: 98, Close: 108, Time: now.AddDate(0, 0, -3)},
		{Open: 108, High: 115, Low: 106, Close: 112, Time: now.AddDate(0, 0, -2)},
		{Open: 112, High: 120, Low: 110, Close: 118, Time: now.AddDate(0, 0, -1)},
		{Open: 118, High: 125, Low: 116, Close: 122, Time: now},
	}

	high, low := getHighLow(candles[:4], 3)
	if high != 120 {
		t.Errorf("getHighLow high = %v; want 120", high)
	}
	if low != 98 {
		t.Errorf("getHighLow low = %v; want 98", low)
	}

	pct1D := calculatePctChange(candles, 1)
	if pct1D <= 0 {
		t.Errorf("calculatePctChange 1D = %v; expected positive gain", pct1D)
	}

	pct3D := calculatePctChange(candles, 3)
	if pct3D <= 0 {
		t.Errorf("calculatePctChange 3D = %v; expected positive gain", pct3D)
	}

	rangePct := calculateRangePctChange(candles, 3)
	if rangePct <= 0 {
		t.Errorf("calculateRangePctChange = %v; expected positive range %%", rangePct)
	}
}

func TestToDBScanResult_TimestampNormalization(t *testing.T) {
	sr := ScanResult{
		Symbol:          "RELIANCE",
		Segment:         "F&O",
		BreakoutType:    DailyClusterBreak,
		Direction:       "BULLISH",
		IsDailyCluster:  true,
		IsWeeklyCluster: false,
		ClusterSpread:   0.25,
		ClusterCenter:   2950.0,
		EMA10:           2940.5,
		EMA20:           2945.0,
		EMA89:           2948.2,
		DowTrend:        "UPTREND_HH_HL",
		PositionalZone:  "PULLBACK_BUY",
		ActionTiming:    "TODAY_ACTIONABLE",
		SelectionReason: "EMA 10/20/89 daily cluster confluence with volume expansion",
		SupportZone:     2930.0,
		ResistanceZone:  2980.0,
		TriggerPrice:    2960.0,
		StopLoss:        2925.0,
		TargetPrice:     3030.0,
		TradeAction:     "BUY",
		ConfidenceScore: 88.5,
		QuantDirection:  Bullish,
		RecommendedAct:  "STRONG_BUY",
		NewsSummary:     "Positive quarterly earnings surge",
		NewsSentiment:   "POSITIVE",
		CreatedAt:       time.Date(2026, 9, 5, 12, 46, 32, 0, time.UTC), // 12:46:32 UTC is 18:16:32 IST
	}

	dbRes := sr.ToDBScanResult("2026-09-05", sr.CreatedAt)

	// Check fields are preserved accurately
	if dbRes.Symbol != "RELIANCE" || dbRes.Segment != "F&O" || !dbRes.IsDailyCluster || dbRes.ClusterSpread != 0.25 {
		t.Errorf("ToDBScanResult failed to preserve core cluster fields")
	}
	if dbRes.EMA10 != 2940.5 || dbRes.EMA20 != 2945.0 || dbRes.EMA89 != 2948.2 {
		t.Errorf("ToDBScanResult failed to preserve EMA fields: got 10=%.1f, 20=%.1f, 89=%.1f", dbRes.EMA10, dbRes.EMA20, dbRes.EMA89)
	}
	if dbRes.DowTrend != "UPTREND_HH_HL" || dbRes.PositionalZone != "PULLBACK_BUY" || dbRes.ActionTiming != "TODAY_ACTIONABLE" {
		t.Errorf("ToDBScanResult failed to preserve Dow fields")
	}
	if dbRes.TriggerPrice != 2960.0 || dbRes.StopLoss != 2925.0 || dbRes.TargetPrice != 3030.0 || dbRes.TradeAction != "BUY" {
		t.Errorf("ToDBScanResult failed to preserve trigger fields: got trigger=%.1f, sl=%.1f, tgt=%.1f, act=%s", dbRes.TriggerPrice, dbRes.StopLoss, dbRes.TargetPrice, dbRes.TradeAction)
	}

	// Verify IST timestamp conversion (12:46 UTC -> 18:16 IST)
	if dbRes.CreatedAt.Location().String() != "Asia/Kolkata" && dbRes.CreatedAt.Location().String() != "IST" {
		t.Errorf("ToDBScanResult CreatedAt location = %v; want Asia/Kolkata", dbRes.CreatedAt.Location())
	}
	if dbRes.CreatedAt.Hour() != 18 || dbRes.CreatedAt.Minute() != 16 {
		t.Errorf("ToDBScanResult CreatedAt time = %02d:%02d; want 18:16 IST", dbRes.CreatedAt.Hour(), dbRes.CreatedAt.Minute())
	}
	if dbRes.ScanDate != "2026-09-05" {
		t.Errorf("ToDBScanResult ScanDate = %v; want 2026-09-05", dbRes.ScanDate)
	}
}

func TestGetHighLowCalendarDays(t *testing.T) {
	base := time.Date(2026, 12, 24, 0, 0, 0, 0, data.ISTLocation)
	candles := []data.Candle{
		// Older than 1 year (370 days ago) - should be excluded from 52W window
		{Time: base.AddDate(0, 0, -370), High: 2000.0, Low: 900.0},
		// Inside 1 year window
		{Time: base.AddDate(0, -6, 0), High: 1500.0, Low: 1050.0},
		// Latest candle making a new 52W High today
		{Time: base, High: 1611.8, Low: 1220.0},
	}

	h, l := getHighLowCalendarDays(candles, base.AddDate(-1, 0, 0))
	if h != 1611.8 {
		t.Errorf("expected 52W high 1611.8 (including latest, excluding 370d old), got %.2f", h)
	}
	if l != 1050.0 {
		t.Errorf("expected 52W low 1050.0 (excluding 370d old 900.0), got %.2f", l)
	}
}
