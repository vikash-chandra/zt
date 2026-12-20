package main

import (
	"testing"
	"time"

	"zerodha-trading/config"
	"zerodha-trading/data"
)

func TestIsStrategyCancelOnNextCandle_AndCandleEnd(t *testing.T) {
	tb := &TradingBot{
		cfg: &config.Settings{
			ES5CancelOnNextCandle:   true,
			VBCancelOnNextCandle:    false,
			EntryCancelOnNextCandle: false,
		},
	}

	if !tb.isStrategyCancelOnNextCandle("EMAS5_BREAKOUT") {
		t.Fatalf("expected EMAS5_BREAKOUT CancelOnNextCandle=true")
	}
	if tb.isStrategyCancelOnNextCandle("VANDE_BHARAT") {
		t.Fatalf("expected VANDE_BHARAT CancelOnNextCandle=false")
	}

	// Global fallback enables all equity strategies
	tb.cfg.EntryCancelOnNextCandle = true
	for _, strat := range []string{"VANDE_BHARAT", "LOW_VOLUME", "EMAS5_BREAKOUT", "VANDE_BHARAT_TRAP", "FAKE_BREAKOUT"} {
		if !tb.isStrategyCancelOnNextCandle(strat) {
			t.Fatalf("expected %s CancelOnNextCandle=true via global fallback", strat)
		}
	}

	// Order placed at 10:11:15 inside 5m candle -> candleEnd must be 10:15:00
	placed := time.Date(2026, 12, 20, 10, 11, 15, 0, data.ISTLocation)
	candleEnd := placed.Truncate(5 * time.Minute).Add(5 * time.Minute)
	want := time.Date(2026, 12, 20, 10, 15, 0, 0, data.ISTLocation)
	if !candleEnd.Equal(want) {
		t.Fatalf("expected candleEnd %s, got %s", want, candleEnd)
	}
}
