package data

import (
	"testing"
	"time"
)

func TestIsMarketHoursCandle_ConfigurableClose(t *testing.T) {
	defer SetCandleMarketCloseTime("15:45:00")

	// Default 15:45:00 should accept 15:30, 15:40, 15:44 and reject 15:45 and 09:14
	SetCandleMarketCloseTime("15:45:00")
	cases := []struct {
		hour, min int
		want      bool
	}{
		{9, 14, false},
		{9, 15, true},
		{15, 25, true},
		{15, 30, true},
		{15, 44, true},
		{15, 45, false},
	}
	for _, tc := range cases {
		ts := time.Date(2026, 12, 24, tc.hour, tc.min, 0, 0, ISTLocation)
		if got := IsMarketHoursCandle(ts); got != tc.want {
			t.Errorf("IsMarketHoursCandle(%02d:%02d) with close 15:45:00 = %v, want %v", tc.hour, tc.min, got, tc.want)
		}
	}

	// Custom 15:30:00 should reject 15:35
	SetCandleMarketCloseTime("15:30:00")
	ts1535 := time.Date(2026, 12, 24, 15, 35, 0, 0, ISTLocation)
	if IsMarketHoursCandle(ts1535) {
		t.Errorf("IsMarketHoursCandle(15:35) with close 15:30:00 should be false")
	}
}
