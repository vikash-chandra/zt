package strategy

import (
	"testing"
	"time"

	"zerodha-trading/data"
)

func TestPositionalCandidateAndTrailingExit(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Kolkata")
	now := time.Date(2026, 8, 10, 15, 20, 0, 0, loc)
	candles := make([]data.Candle, 210)
	price := 100.0
	for i := 0; i < 210; i++ {
		price += 0.5
		vol := int64(10000)
		if i == 209 {
			price += 8.0 // Clear 20D breakout
			vol = 25000  // 2.5x volume spike
		}
		candles[i] = data.Candle{
			Time:   now.AddDate(0, 0, i-210),
			Open:   price - 1.0,
			High:   price + 1.0,
			Low:    price - 1.5,
			Close:  price,
			Volume: vol,
		}
	}

	cfg := DefaultProQuantConfig()
	cand := EvaluatePositionalCandidate("RELIANCE", candles, 58.5, cfg, now)
	if !cand.Qualified {
		t.Fatalf("expected RELIANCE to qualify, got reason: %s", cand.Reason)
	}

	tr := PositionalTrade{
		Symbol:       "RELIANCE",
		Side:         "BUY",
		EntryDate:    now,
		EntryPrice:   cand.Close,
		Quantity:     10,
		StopLoss:     cand.Close - 2.0*cand.ATR14,
		TrailingSL:   cand.Close - 2.0*cand.ATR14,
		HighestClose: cand.Close,
		Status:       "OPEN",
		PaperMode:    true,
	}

	// Price rallies +20 -> trailing SL ratchets up
	if closed := UpdatePositionalTrade(&tr, cand.Close+20.0, cand.ATR14, cand.EMA20, now.AddDate(0, 0, 2)); closed {
		t.Fatalf("expected trade to stay open on rally")
	}
	if tr.TrailingSL <= tr.StopLoss {
		t.Fatalf("expected TrailingSL (%v) > initial StopLoss (%v)", tr.TrailingSL, tr.StopLoss)
	}

	// Price drops below TrailingSL -> closes with delivery cost deducted
	if closed := UpdatePositionalTrade(&tr, tr.TrailingSL-1.0, cand.ATR14, cand.EMA20, now.AddDate(0, 0, 4)); !closed {
		t.Fatalf("expected trade to close when below TrailingSL")
	}
	if tr.Status != "CLOSED" {
		t.Fatalf("expected CLOSED status, got %s", tr.Status)
	}
}
