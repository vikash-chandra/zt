package risk

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"zerodha-trading/data"
	"zerodha-trading/strategy"
)

// TestOptionsPositionManagerReversalAndSLRecovery verifies basic reversal and post-SL guard recovery
func TestOptionsPositionManagerReversalAndSLRecovery(t *testing.T) {
	logger := zap.NewNop()
	mgr := NewOptionsPositionManager(nil, logger, 65, 3, 50.0, 1000000.0)

	// 1. Initial Signal: BULLISH -> Action = OPEN_INITIAL, Qty = 65 (1x)
	action, qty := mgr.EvaluateSignal("BULLISH")
	if action != "OPEN_INITIAL" || qty != 65 {
		t.Fatalf("expected OPEN_INITIAL with qty 65, got %s qty %d", action, qty)
	}

	mgr.OnTradeOpened("order-1", "NIFTY26AUG24000PE", "PE", 65, 100.0)
	status := mgr.GetStatus()
	if status["sl_price"].(float64) != 150.10 {
		t.Fatalf("expected 50%% SL price 150.10 (with 2 buffer ticks), got %v", status["sl_price"])
	}

	// 2. Trend Reversal: BULLISH -> BEARISH -> Action = REVERSAL, Qty = 130 (2x)
	action, qty = mgr.EvaluateSignal("BEARISH")
	if action != "REVERSAL" || qty != 130 {
		t.Fatalf("expected REVERSAL with qty 130 (2x multiplier), got %s qty %d", action, qty)
	}

	// Close old trade and open new BEARISH trade
	mgr.OnTradeClosed(80.0)
	mgr.OnTradeOpened("order-2", "NIFTY26AUG24600CE", "CE", 130, 120.0)

	// 3. Option Premium Rises to 180.10 (Breaches SL Price 180.10) -> CheckTick = true
	isBreached := mgr.CheckTick(180.10)
	if !isBreached {
		t.Fatalf("expected CheckTick to return true when premium breaches SL (180.10 >= 180.10)")
	}

	// Execute OnSLHit
	mgr.OnSLHit(180.10)

	// 4. Verify SL Hit State: Multiplier reset to 1, awaitingReversal = true, sl_stopped_trend = BEARISH
	status = mgr.GetStatus()
	if status["multiplier"].(int) != 1 {
		t.Fatalf("expected multiplier reset to 1 after SL hit, got %v", status["multiplier"])
	}
	if !status["awaiting_reversal"].(bool) {
		t.Fatalf("expected awaiting_reversal to be true after SL hit")
	}

	// 5. Test Post-SL Guard: Re-entry signal in SAME trend (BEARISH) -> IGNORED!
	action, _ = mgr.EvaluateSignal("BEARISH")
	if action != "IGNORE" {
		t.Fatalf("expected signal in same trend post-SL to be IGNORED, got %s", action)
	}

	// 6. Test Post-SL Guard: Trend Complete Reversal (BEARISH -> BULLISH) -> Clears Guard & Opens Trade at 1x (65 Qty)!
	action, qty = mgr.EvaluateSignal("BULLISH")
	if action != "OPEN_INITIAL" || qty != 65 {
		t.Fatalf("expected OPEN_INITIAL with 65 qty on complete trend reversal, got %s qty %d", action, qty)
	}
}

// TestOptionsPositionManager_SLCombinations tests various 50% SL hit scenarios, premium updates, and boundary conditions
func TestOptionsPositionManager_SLCombinations(t *testing.T) {
	logger := zap.NewNop()
	mgr := NewOptionsPositionManager(nil, logger, 65, 3, 50.0, 1000000.0)

	// Case 1: PE Option Selling with Entry Premium 120.0 (50% SL = 180.0 + 2*0.05 = 180.10)
	mgr.EvaluateSignal("BULLISH")
	mgr.OnTradeOpened("order-101", "NIFTY24000PE", "PE", 65, 120.0)

	// Ticks moving under SL: 120 -> 135 -> 150 -> 180.05 -> CheckTick = false
	ticksNonBreach := []float64{120.0, 135.0, 150.0, 180.05}
	for _, p := range ticksNonBreach {
		if mgr.CheckTick(p) {
			t.Fatalf("expected premium %.2f to not breach 180.10 SL", p)
		}
	}

	// Boundary tick: 180.10 -> CheckTick = true
	if !mgr.CheckTick(180.10) {
		t.Fatalf("expected premium 180.10 to trigger SL breach")
	}

	// Execute SL Hit
	realizedLoss := mgr.OnSLHit(180.10)
	expectedLoss := (120.0 - 180.10) * 65.0 // -3906.50
	if math.Abs(realizedLoss-expectedLoss) > 0.001 {
		t.Fatalf("expected PnL %.2f, got %.2f", expectedLoss, realizedLoss)
	}

	// Case 2: Extreme Gap-Up SL Hit (Entry premium 100.0, SL 150.0, Fill at 250.0)
	mgr.EvaluateSignal("BEARISH") // Clear guard
	mgr.OnTradeOpened("order-102", "NIFTY24500CE", "CE", 65, 100.0)

	if !mgr.CheckTick(250.0) {
		t.Fatalf("expected extreme gap-up tick 250.0 to trigger SL breach")
	}
	gapLoss := mgr.OnSLHit(250.0)
	expectedGapLoss := (100.0 - 250.0) * 65.0 // -9750.0
	if gapLoss != expectedGapLoss {
		t.Fatalf("expected gap loss %.2f, got %.2f", expectedGapLoss, gapLoss)
	}
}

// TestOptionsPositionManager_MultiStageReversals tests compounding lot multipliers (1x -> 2x -> 3x -> capped at 3x -> day reset)
func TestOptionsPositionManager_MultiStageReversals(t *testing.T) {
	logger := zap.NewNop()
	mgr := NewOptionsPositionManager(nil, logger, 65, 3, 50.0, 1000000.0)

	// Stage 1: Initial Entry -> 1x (65 Qty)
	action, qty := mgr.EvaluateSignal("BULLISH")
	if action != "OPEN_INITIAL" || qty != 65 {
		t.Fatalf("Stage 1 expected OPEN_INITIAL qty 65, got %s %d", action, qty)
	}
	mgr.OnTradeOpened("t1", "NIFTY24000PE", "PE", 65, 120.0)

	// Stage 2: Reversal 1 -> 2x (130 Qty)
	action, qty = mgr.EvaluateSignal("BEARISH")
	if action != "REVERSAL" || qty != 130 {
		t.Fatalf("Stage 2 expected REVERSAL qty 130, got %s %d", action, qty)
	}
	mgr.OnTradeClosed(65.0)
	mgr.OnTradeOpened("t2", "NIFTY24500CE", "CE", 130, 120.0)

	// Stage 3: Reversal 2 -> 3x (195 Qty)
	action, qty = mgr.EvaluateSignal("BULLISH")
	if action != "REVERSAL" || qty != 195 {
		t.Fatalf("Stage 3 expected REVERSAL qty 195, got %s %d", action, qty)
	}
	mgr.OnTradeClosed(65.0)
	mgr.OnTradeOpened("t3", "NIFTY24000PE", "PE", 195, 120.0)

	// Stage 4: Reversal 3 -> Capped at MaxMultiplier=3 -> 3x (195 Qty)
	action, qty = mgr.EvaluateSignal("BEARISH")
	if action != "REVERSAL" || qty != 195 {
		t.Fatalf("Stage 4 expected capped REVERSAL qty 195, got %s %d", action, qty)
	}
	mgr.OnTradeClosed(65.0)
	mgr.OnTradeOpened("t4", "NIFTY24500CE", "CE", 195, 120.0)

	// Stage 5: Day Boundary Reset -> ResetDailyMultiplier() -> 1x (65 Qty)
	mgr.OnTradeClosed(65.0)
	mgr.ResetDailyMultiplier()

	action, qty = mgr.EvaluateSignal("BULLISH")
	if action != "OPEN_INITIAL" || qty != 65 {
		t.Fatalf("Stage 5 expected reset OPEN_INITIAL qty 65, got %s %d", action, qty)
	}
}

// TestOptionsPositionManager_AutoSquareOffAndEnvConfig tests parsing and verifying auto square-off times from config
func TestOptionsPositionManager_AutoSquareOffAndEnvConfig(t *testing.T) {
	testCases := []struct {
		envTime     string
		checkTime   string
		expectedEOD bool
	}{
		{"15:15", "2026-07-27 15:14:59", false},
		{"15:15", "2026-07-27 15:15:00", true},
		{"15:15", "2026-07-27 15:20:00", true},
		{"15:00", "2026-07-27 14:59:59", false},
		{"15:00", "2026-07-27 15:00:00", true},
		{"14:30", "2026-07-27 14:30:00", true},
	}

	loc, _ := time.LoadLocation("Asia/Kolkata")
	if loc == nil {
		loc = time.Local
	}

	for _, tc := range testCases {
		sqHour, sqMin := 15, 15
		if parts := strings.Split(tc.envTime, ":"); len(parts) == 2 {
			fmt.Sscanf(parts[0], "%d", &sqHour)
			fmt.Sscanf(parts[1], "%d", &sqMin)
		}

		tTime, err := time.ParseInLocation("2006-01-02 15:04:05", tc.checkTime, loc)
		if err != nil {
			t.Fatalf("failed to parse time: %v", err)
		}

		isEOD := (tTime.Hour() > sqHour) || (tTime.Hour() == sqHour && tTime.Minute() >= sqMin)
		if isEOD != tc.expectedEOD {
			t.Fatalf("for envTime %s checkTime %s: expected isEOD %v, got %v", tc.envTime, tc.checkTime, tc.expectedEOD, isEOD)
		}
	}
}

// TestMultiIndexOptionsPositionManagers tests concurrent independent position managers across indices
func TestMultiIndexOptionsPositionManagers(t *testing.T) {
	logger := zap.NewNop()

	niftyMgr := NewIndexOptionsPositionManager(nil, logger, "NIFTY 50", 65, 3, 50.0, 1000000.0)
	bankMgr := NewIndexOptionsPositionManager(nil, logger, "NIFTY BANK", 15, 3, 50.0, 1000000.0)
	sensexMgr := NewIndexOptionsPositionManager(nil, logger, "BSE SENSEX", 20, 3, 50.0, 1000000.0)

	// Verify Index Symbols & Base Lot Sizes
	if niftyMgr.GetIndexSymbol() != "NIFTY 50" || niftyMgr.baseLotSize != 65 {
		t.Fatalf("unexpected NIFTY spec: %s lot %d", niftyMgr.GetIndexSymbol(), niftyMgr.baseLotSize)
	}
	if bankMgr.GetIndexSymbol() != "NIFTY BANK" || bankMgr.baseLotSize != 15 {
		t.Fatalf("unexpected BANKNIFTY spec: %s lot %d", bankMgr.GetIndexSymbol(), bankMgr.baseLotSize)
	}
	if sensexMgr.GetIndexSymbol() != "BSE SENSEX" || sensexMgr.baseLotSize != 20 {
		t.Fatalf("unexpected SENSEX spec: %s lot %d", sensexMgr.GetIndexSymbol(), sensexMgr.baseLotSize)
	}

	// Open positions on all 3 concurrently
	niftyMgr.EvaluateSignal("BULLISH")
	niftyMgr.OnTradeOpened("ord-nifty", "NIFTY26AUG24500PE", "PE", 65, 100.0)

	bankMgr.EvaluateSignal("BEARISH")
	bankMgr.OnTradeOpened("ord-bank", "BANKNIFTY26AUG51500CE", "CE", 15, 250.0)

	sensexMgr.EvaluateSignal("BULLISH")
	sensexMgr.OnTradeOpened("ord-sensex", "SENSEX26AUG80500PE", "PE", 20, 240.0)

	// Verify independent positions
	if niftyMgr.GetActivePosition().Symbol != "NIFTY26AUG24500PE" {
		t.Fatalf("unexpected nifty symbol")
	}
	if bankMgr.GetActivePosition().Symbol != "BANKNIFTY26AUG51500CE" {
		t.Fatalf("unexpected bank symbol")
	}
	if sensexMgr.GetActivePosition().Symbol != "SENSEX26AUG80500PE" {
		t.Fatalf("unexpected sensex symbol")
	}

	// Close BankNifty trade - Nifty and Sensex must remain active!
	bankMgr.OnTradeClosed(180.0)
	if bankMgr.GetActivePosition() != nil {
		t.Fatalf("expected bank active position to be nil after close")
	}
	if niftyMgr.GetActivePosition() == nil || sensexMgr.GetActivePosition() == nil {
		t.Fatalf("nifty or sensex position was erroneously cleared")
	}
}

// TestOptionsPositionManager_MultiplierOnReversalToggle verifies that disabling multiplier_on_reversal locks lot size to 1x
func TestOptionsPositionManager_MultiplierOnReversalToggle(t *testing.T) {
	logger := zap.NewNop()

	// 1. Config with MultiplierOnReversal = false
	cfgDisabled := &data.OptionsIndexConfig{
		IndexSymbol:          "NIFTY 50",
		BaseLotSize:          65,
		MaxMultiplier:        4,
		MultiplierOnReversal: false,
		SLPct:                50.0,
	}
	mgrDisabled := NewIndexOptionsPositionManagerFromConfig(nil, logger, cfgDisabled, 1000000.0)

	// Trade 1: 1x (65 Qty)
	action, qty := mgrDisabled.EvaluateSignal("BULLISH")
	if action != "OPEN_INITIAL" || qty != 65 {
		t.Fatalf("expected OPEN_INITIAL with 65 qty, got %s %d", action, qty)
	}
	mgrDisabled.OnTradeOpened("ord-1", "NIFTY24000PE", "PE", qty, 100.0)

	// Reversal 1: BULLISH -> BEARISH. Since multiplierOnReversal = false, QTY MUST REMAIN 65 (1x)!
	action, qty = mgrDisabled.EvaluateSignal("BEARISH")
	if action != "REVERSAL" || qty != 65 {
		t.Fatalf("expected REVERSAL with 65 qty (multiplier locked at 1x), got %s %d", action, qty)
	}
	mgrDisabled.OnTradeClosed(90.0)
	mgrDisabled.OnTradeOpened("ord-2", "NIFTY24600CE", "CE", qty, 110.0)

	// Reversal 2: BEARISH -> BULLISH. QTY MUST STILL REMAIN 65 (1x)!
	action, qty = mgrDisabled.EvaluateSignal("BULLISH")
	if action != "REVERSAL" || qty != 65 {
		t.Fatalf("expected REVERSAL with 65 qty (multiplier locked at 1x), got %s %d", action, qty)
	}

	// 2. Config with MultiplierOnReversal = true
	cfgEnabled := &data.OptionsIndexConfig{
		IndexSymbol:          "NIFTY 50",
		BaseLotSize:          65,
		MaxMultiplier:        3,
		MultiplierOnReversal: true,
		SLPct:                50.0,
	}
	mgrEnabled := NewIndexOptionsPositionManagerFromConfig(nil, logger, cfgEnabled, 1000000.0)

	// Trade 1: 1x (65 Qty)
	action, qty = mgrEnabled.EvaluateSignal("BULLISH")
	if action != "OPEN_INITIAL" || qty != 65 {
		t.Fatalf("expected OPEN_INITIAL with 65 qty, got %s %d", action, qty)
	}
	mgrEnabled.OnTradeOpened("ord-e1", "NIFTY24000PE", "PE", qty, 100.0)

	// Reversal 1: BULLISH -> BEARISH. Increments to 2x (130 Qty)
	action, qty = mgrEnabled.EvaluateSignal("BEARISH")
	if action != "REVERSAL" || qty != 130 {
		t.Fatalf("expected REVERSAL with 130 qty (2x), got %s %d", action, qty)
	}
	mgrEnabled.OnTradeClosed(90.0)
	mgrEnabled.OnTradeOpened("ord-e2", "NIFTY24600CE", "CE", qty, 110.0)

	// Reversal 2: BEARISH -> BULLISH. Increments to 3x (195 Qty, maxMultiplier cap)
	action, qty = mgrEnabled.EvaluateSignal("BULLISH")
	if action != "REVERSAL" || qty != 195 {
		t.Fatalf("expected REVERSAL with 195 qty (3x), got %s %d", action, qty)
	}
	mgrEnabled.OnTradeClosed(85.0)
	mgrEnabled.OnTradeOpened("ord-e3", "NIFTY24000PE", "PE", qty, 105.0)

	// Reversal 3: BULLISH -> BEARISH. Capped at 3x (195 Qty)
	action, qty = mgrEnabled.EvaluateSignal("BEARISH")
	if action != "REVERSAL" || qty != 195 {
		t.Fatalf("expected REVERSAL capped at 195 qty (3x max), got %s %d", action, qty)
	}
}

func TestOptionsPositionManager_TrailSLWithOptionSuperTrend(t *testing.T) {
	logger := zap.NewNop()
	mgr := NewOptionsPositionManager(nil, logger, 65, 3, 50.0, 1000000.0)

	// Open Short PE Position at entry 100.0. Initial SL is 100*1.5 + 2*0.05 = 150.10 (50% + 2 ticks buffer)
	mgr.EvaluateSignal("BULLISH")
	mgr.OnTradeOpened("order-st-trail-1", "NIFTY26AUG24500PE", "PE", 65, 100.0)

	pos := mgr.GetActivePosition()
	if pos == nil || pos.SLPrice != 150.10 {
		t.Fatalf("expected initial SL price 150.10 (with 2 buffer ticks), got %v", pos)
	}

	stEngine := strategy.NewSuperTrendOptionsEngine(10, 7, 7, 4.0, 3.0, 2.0)

	// 1. Generate 20 candles with a falling trend (option premium falling in favour)
	baseTime := time.Date(2026, 8, 26, 9, 15, 0, 0, data.ISTLocation)
	var fallingCandles []data.Candle
	price := 120.0
	for i := 0; i < 20; i++ {
		price -= 2.0
		fallingCandles = append(fallingCandles, data.Candle{
			Time:  baseTime.Add(time.Duration(i*5) * time.Minute),
			Open:  price + 1.0,
			High:  price + 2.0,
			Low:   price - 1.0,
			Close: price,
		})
	}

	// Trail with 30 ticks buffer (₹1.50)
	newSL, trailed := mgr.TrailSLWithOptionSuperTrend(fallingCandles, 30, stEngine)
	if !trailed {
		t.Fatalf("expected SL to trail on falling option premium in favour")
	}
	if newSL >= 150.10 {
		t.Fatalf("expected new SL < 150.10, got %f", newSL)
	}
	firstTrailedSL := newSL
	if mgr.GetActivePosition().SLPrice != firstTrailedSL {
		t.Fatalf("expected active position SL to match trailed SL %f, got %f", firstTrailedSL, mgr.GetActivePosition().SLPrice)
	}

	// 2. Further drop in premium (price drops to 60.0) -> SuperTrend drops further
	for i := 20; i < 30; i++ {
		price -= 2.0
		fallingCandles = append(fallingCandles, data.Candle{
			Time:  baseTime.Add(time.Duration(i*5) * time.Minute),
			Open:  price + 1.0,
			High:  price + 2.0,
			Low:   price - 1.0,
			Close: price,
		})
	}

	newSL2, trailed2 := mgr.TrailSLWithOptionSuperTrend(fallingCandles, 30, stEngine)
	if !trailed2 || newSL2 >= firstTrailedSL {
		t.Fatalf("expected SL to ratchet further down (< %f), got %f (trailed=%v)", firstTrailedSL, newSL2, trailed2)
	}
	secondTrailedSL := newSL2

	// 3. Adverse Bounce: next 5 candles sharply rise (price jumps up to 90.0)
	var bouncingCandles = append([]data.Candle{}, fallingCandles...)
	for i := 30; i < 35; i++ {
		price += 6.0
		bouncingCandles = append(bouncingCandles, data.Candle{
			Time:  baseTime.Add(time.Duration(i*5) * time.Minute),
			Open:  price - 2.0,
			High:  price + 3.0,
			Low:   price - 3.0,
			Close: price,
		})
	}

	// On adverse bounce, candidate SL rises, so SL MUST REMAIN STRICTLY CONSTANT!
	newSL3, trailed3 := mgr.TrailSLWithOptionSuperTrend(bouncingCandles, 30, stEngine)
	if trailed3 {
		t.Fatalf("expected trailed=false on adverse price bounce, but got trailed=true with SL %f", newSL3)
	}
	if newSL3 != secondTrailedSL {
		t.Fatalf("expected SL to remain constant at %f, got %f", secondTrailedSL, newSL3)
	}
	if mgr.GetActivePosition().SLPrice != secondTrailedSL {
		t.Fatalf("expected active position SL to remain at %f, got %f", secondTrailedSL, mgr.GetActivePosition().SLPrice)
	}
}

func TestOptionsPositionManager_SLBufferTicks_And_TrailingTicks(t *testing.T) {
	logger := zap.NewNop()
	mgr := NewOptionsPositionManager(nil, logger, 65, 3, 50.0, 1000000.0)

	// Default buffers: slBufferTicks = 2 (₹0.10), trailSLBufferTicks = 30 (₹1.50)
	if mgr.SLBufferTicks() != 2 {
		t.Fatalf("expected default SLBufferTicks = 2, got %d", mgr.SLBufferTicks())
	}
	if mgr.TrailSLBufferTicks() != 30 {
		t.Fatalf("expected default TrailSLBufferTicks = 30, got %d", mgr.TrailSLBufferTicks())
	}

	// For SELL: entry 100.0, 50% SL -> 100 * 1.5 + 2*0.05 = 150.10
	slSell := mgr.CalculateSLPrice(100.0, "SELL")
	if slSell != 150.10 {
		t.Fatalf("expected SELL SL = 150.10, got %f", slSell)
	}

	// For BUY: entry 100.0, 50% SL -> 100 * 0.5 - 2*0.05 = 49.90
	slBuy := mgr.CalculateSLPrice(100.0, "BUY")
	if slBuy != 49.90 {
		t.Fatalf("expected BUY SL = 49.90, got %f", slBuy)
	}

	// Dynamic Update via OptionsIndexConfig
	mgr.UpdateConfig(&data.OptionsIndexConfig{
		IndexSymbol:        "NIFTY 50",
		SLPct:              30.0,
		SLBufferTicks:      4,  // 4 ticks = ₹0.20
		TrailSLBufferTicks: 40, // 40 ticks = ₹2.00
	})

	if mgr.SLBufferTicks() != 4 {
		t.Fatalf("expected updated SLBufferTicks = 4, got %d", mgr.SLBufferTicks())
	}
	if mgr.TrailSLBufferTicks() != 40 {
		t.Fatalf("expected updated TrailSLBufferTicks = 40, got %d", mgr.TrailSLBufferTicks())
	}

	// SELL: 100 * 1.30 + 4*0.05 = 130.20
	slSellUpdated := mgr.CalculateSLPrice(100.0, "SELL")
	if slSellUpdated != 130.20 {
		t.Fatalf("expected updated SELL SL = 130.20, got %f", slSellUpdated)
	}

	// BUY: 100 * 0.70 - 4*0.05 = 69.80
	slBuyUpdated := mgr.CalculateSLPrice(100.0, "BUY")
	if slBuyUpdated != 69.80 {
		t.Fatalf("expected updated BUY SL = 69.80, got %f", slBuyUpdated)
	}

	// Verify GetStatus contains new buffer fields
	st := mgr.GetStatus()
	if st["sl_buffer_ticks"] != 4 {
		t.Fatalf("expected status sl_buffer_ticks = 4, got %v", st["sl_buffer_ticks"])
	}
	if st["trail_sl_buffer_ticks"] != 40 {
		t.Fatalf("expected status trail_sl_buffer_ticks = 40, got %v", st["trail_sl_buffer_ticks"])
	}
}

// TestOptionsPositionManager_PostSLGuardStrictOppositeTrend verifies that post-SL guard strictly blocks same-trend re-entry
func TestOptionsPositionManager_PostSLGuardStrictOppositeTrend(t *testing.T) {
	logger := zap.NewNop()
	mgr := NewOptionsPositionManager(nil, logger, 65, 3, 50.0, 1000000.0)

	// 1. Open BEARISH (Short CE) trade
	action, _ := mgr.EvaluateSignal("BEARISH")
	if action != "OPEN_INITIAL" {
		t.Fatalf("expected OPEN_INITIAL for initial BEARISH signal, got %s", action)
	}
	mgr.OnTradeOpened("ord-101", "NIFTY26OCT23100CE", "CE", 65, 100.0)

	// 2. Trigger 50% SL hit
	mgr.CheckTick(150.0)
	mgr.OnSLHit(150.0)

	status := mgr.GetStatus()
	if !status["awaiting_reversal"].(bool) {
		t.Fatalf("expected awaiting_reversal to be true")
	}

	// 3. Same trend BEARISH signal MUST be ignored (never re-enter on same trend!)
	actionSame, _ := mgr.EvaluateSignal("BEARISH")
	if actionSame != "IGNORE" {
		t.Fatalf("expected IGNORE on same BEARISH trend after SL hit, got %s", actionSame)
	}

	// 4. NEUTRAL trend returns NONE
	actionNeutral, _ := mgr.EvaluateSignal("NEUTRAL")
	if actionNeutral != "NONE" {
		t.Fatalf("expected NONE on NEUTRAL trend, got %s", actionNeutral)
	}

	// 5. Still awaiting reversal
	actionSame2, _ := mgr.EvaluateSignal("BEARISH")
	if actionSame2 != "IGNORE" {
		t.Fatalf("expected still IGNORE on BEARISH trend, got %s", actionSame2)
	}

	// 6. Only genuine opposite BULLISH trend clears guard and triggers entry
	actionOpposite, qty := mgr.EvaluateSignal("BULLISH")
	if actionOpposite != "OPEN_INITIAL" || qty != 65 {
		t.Fatalf("expected OPEN_INITIAL with base lot 65 on BULLISH reversal, got %s / %d", actionOpposite, qty)
	}

	statusAfter := mgr.GetStatus()
	if statusAfter["awaiting_reversal"].(bool) {
		t.Fatalf("expected awaiting_reversal to be cleared to false")
	}
}

// TestOptionsPositionManager_MasterCandleBreakout tests master candle breakout setup, ratcheting, tick buffer, and execution
func TestOptionsPositionManager_MasterCandleBreakout(t *testing.T) {
	logger := zap.NewNop()
	mgr := NewOptionsPositionManager(nil, logger, 65, 4, 50.0, 1000000.0)

	// 1. Initial State: No pending breakout
	if mgr.HasPendingBreakout() {
		t.Fatalf("expected no pending breakout initially")
	}

	c1Time := time.Date(2026, 10, 18, 9, 20, 0, 0, data.ISTLocation)
	c1 := data.Candle{Time: c1Time, Open: 24800, High: 24850.0, Low: 24790.0, Close: 24840.0}

	// 2. Arm Bullish Pending Breakout with buffer = 2 ticks (₹0.10)
	mgr.SetPendingBreakout("BULLISH", "OPEN_INITIAL", c1, 2, 1)
	if !mgr.HasPendingBreakout() {
		t.Fatalf("expected pending breakout to be armed")
	}
	pb := mgr.GetPendingBreakout()
	expectedTrigger := 24850.0 + 0.10 // 24850.10
	if pb.TriggerPrice != expectedTrigger {
		t.Fatalf("expected trigger %f, got %f", expectedTrigger, pb.TriggerPrice)
	}

	// 3. Tick below trigger: No breakout
	triggered, _, _ := mgr.CheckBreakout(24850.05)
	if triggered {
		t.Fatalf("expected no breakout at 24850.05 (trigger is 24850.10)")
	}
	if !mgr.HasPendingBreakout() {
		t.Fatalf("expected pending breakout to remain active")
	}

	// 4. Next candle closes without breaking: Ratchet to c2
	c2Time := time.Date(2026, 10, 18, 9, 25, 0, 0, data.ISTLocation)
	c2 := data.Candle{Time: c2Time, Open: 24835, High: 24845.0, Low: 24810.0, Close: 24825.0}
	mgr.UpdateMasterCandle(c2, 2)

	pbRatcheted := mgr.GetPendingBreakout()
	expectedNewTrigger := 24845.0 + 0.10 // 24845.10
	if pbRatcheted.TriggerPrice != expectedNewTrigger {
		t.Fatalf("expected ratcheted trigger %f, got %f", expectedNewTrigger, pbRatcheted.TriggerPrice)
	}
	if pbRatcheted.MasterHigh != 24845.0 {
		t.Fatalf("expected master high 24845.0, got %f", pbRatcheted.MasterHigh)
	}

	// 5. Tick crosses ratcheted trigger: Breakout triggered!
	trig, act, qty := mgr.CheckBreakout(24845.15)
	if !trig || act != "OPEN_INITIAL" || qty != 65 {
		t.Fatalf("expected breakout triggered with OPEN_INITIAL and qty 65, got trig=%v, act=%s, qty=%d", trig, act, qty)
	}
	if mgr.HasPendingBreakout() {
		t.Fatalf("expected pending breakout to be consumed and cleared after trigger")
	}

	// 6. Test BEARISH Master Candle Breakout with 0 ticks buffer
	c3Time := time.Date(2026, 10, 18, 9, 30, 0, 0, data.ISTLocation)
	c3 := data.Candle{Time: c3Time, Open: 24820, High: 24830.0, Low: 24780.0, Close: 24785.0}
	mgr.SetPendingBreakout("BEARISH", "REVERSAL", c3, 0, 2)

	pbBear := mgr.GetPendingBreakout()
	if pbBear.TriggerPrice != 24780.0 {
		t.Fatalf("expected BEARISH trigger %f, got %f", 24780.0, pbBear.TriggerPrice)
	}

	// Tick above low: No breakout
	trigB, _, _ := mgr.CheckBreakout(24780.05)
	if trigB {
		t.Fatalf("expected no breakout above low")
	}

	// Tick at or below low: Trigger!
	trigB2, actB, qtyB := mgr.CheckBreakout(24779.95)
	if !trigB2 || actB != "REVERSAL" || qtyB != 130 {
		t.Fatalf("expected BEARISH reversal trigger with qty 130, got trig=%v, act=%s, qty=%d", trigB2, actB, qtyB)
	}

	// 7. Verify Status fields
	mgr.SetPendingBreakout("BULLISH", "OPEN_INITIAL", c1, 1, 1)
	st := mgr.GetStatus()
	if !st["is_pending_breakout"].(bool) {
		t.Fatalf("expected is_pending_breakout to be true in status")
	}
	if st["breakout_trend"] != "BULLISH" {
		t.Fatalf("expected breakout_trend BULLISH, got %v", st["breakout_trend"])
	}

	// 8. Cancel breakout
	mgr.CancelPendingBreakout("NEUTRAL_TREND")
	if mgr.HasPendingBreakout() {
		t.Fatalf("expected pending breakout to be cleared after cancellation")
	}
}

// TestOptionsBreakoutMultiplierSafety tests that passing total quantity or multiplier directly
// never causes double-multiplication (e.g. 20 * 20 = 400).
func TestOptionsBreakoutMultiplierSafety(t *testing.T) {
	logger := zap.NewNop()
	sensexMgr := NewIndexOptionsPositionManager(nil, logger, "BSE SENSEX", 20, 3, 50.0, 1000000.0)

	cTime := time.Date(2026, 10, 19, 11, 15, 0, 0, data.ISTLocation)
	c := data.Candle{Time: cTime, Open: 74450.0, High: 74480.0, Low: 74430.0, Close: 74470.0}

	// Case 1: Caller mistakenly passes qty=20 (baseLotSize * 1) as multiplier
	sensexMgr.SetPendingBreakout("BEARISH", "OPEN_INITIAL", c, 2, 20)
	pb := sensexMgr.GetPendingBreakout()
	if pb.Multiplier != 1 {
		t.Fatalf("expected normalized multiplier 1 when 20 was passed, got %d", pb.Multiplier)
	}
	trig, act, qty := sensexMgr.CheckBreakout(74429.0)
	if !trig || act != "OPEN_INITIAL" || qty != 20 {
		t.Fatalf("expected lotQty 20 (1 lot), got %d (act=%s, trig=%v)", qty, act, trig)
	}

	// Case 2: Caller passes multiplier=1 directly
	sensexMgr.SetPendingBreakout("BULLISH", "OPEN_INITIAL", c, 2, 1)
	pb2 := sensexMgr.GetPendingBreakout()
	if pb2.Multiplier != 1 {
		t.Fatalf("expected multiplier 1, got %d", pb2.Multiplier)
	}
	trig2, act2, qty2 := sensexMgr.CheckBreakout(74481.0)
	if !trig2 || act2 != "OPEN_INITIAL" || qty2 != 20 {
		t.Fatalf("expected lotQty 20 (1 lot), got %d (act=%s, trig=%v)", qty2, act2, trig2)
	}

	// Case 3: Reversal with 2 lots (qty=40 passed)
	sensexMgr.SetPendingBreakout("BEARISH", "REVERSAL", c, 2, 40)
	pb3 := sensexMgr.GetPendingBreakout()
	if pb3.Multiplier != 2 {
		t.Fatalf("expected normalized multiplier 2 when 40 was passed, got %d", pb3.Multiplier)
	}
	trig3, act3, qty3 := sensexMgr.CheckBreakout(74429.0)
	if !trig3 || act3 != "REVERSAL" || qty3 != 40 {
		t.Fatalf("expected lotQty 40 (2 lots), got %d (act=%s, trig=%v)", qty3, act3, trig3)
	}

	// Case 4: Verify getters
	if sensexMgr.GetMultiplier() != 1 {
		t.Fatalf("expected GetMultiplier 1, got %d", sensexMgr.GetMultiplier())
	}
	if sensexMgr.IsAwaitingReversal() {
		t.Fatalf("expected IsAwaitingReversal false")
	}
}

// TestOptionsMaxTradesPerDay_SLAndOppositeSignalBlocked verifies that once maxTradesPerDay is reached
// (even after an SL hit and opposite trend reversal), no further entries are allowed across all indices.
func TestOptionsMaxTradesPerDay_SLAndOppositeSignalBlocked(t *testing.T) {
	logger := zap.NewNop()
	indices := []struct {
		name string
		lot  int
		sym  string
	}{
		{"NIFTY 50", 65, "NIFTY26D0825650PE"},
		{"NIFTY BANK", 30, "BANKNIFTY26DEC52000PE"},
		{"BSE SENSEX", 20, "SENSEX26D1175000PE"},
		{"FINNIFTY", 60, "FINNIFTY26DEC24000PE"},
		{"MIDCPNIFTY", 120, "MIDCPNIFTY26DEC12500PE"},
	}

	c := data.Candle{Time: time.Date(2026, 12, 3, 9, 25, 0, 0, data.ISTLocation), High: 25680, Low: 25620}

	for _, idx := range indices {
		t.Run(idx.name, func(t *testing.T) {
			mgr := NewIndexOptionsPositionManager(nil, logger, idx.name, idx.lot, 3, 50.0, 1000000.0)
			mgr.SetMaxTradesPerDay(1)

			action, qty := mgr.EvaluateSignal("BULLISH")
			if action != "OPEN_INITIAL" || qty != idx.lot {
				t.Fatalf("expected OPEN_INITIAL qty %d, got %s qty %d", idx.lot, action, qty)
			}

			mgr.OnTradeOpened("ord-1", idx.sym, "PE", idx.lot, 100.0)
			if mgr.GetTradesToday() != 1 {
				t.Fatalf("expected tradesToday=1, got %d", mgr.GetTradesToday())
			}

			// SL hit on Trade 1
			mgr.OnSLHit(150.10)

			// Same-trend signal must be IGNORED
			if act, q := mgr.EvaluateSignal("BULLISH"); act != "IGNORE" || q != 0 {
				t.Fatalf("expected IGNORE/0 for same trend after maxTradesPerDay reached, got %s/%d", act, q)
			}

			// Opposite-trend signal must ALSO be IGNORED (cap reached, no active position to exit)
			if act, q := mgr.EvaluateSignal("BEARISH"); act != "IGNORE" || q != 0 {
				t.Fatalf("expected IGNORE/0 for opposite trend after maxTradesPerDay reached, got %s/%d", act, q)
			}

			// Defense-in-depth: SetPendingBreakout must refuse to arm when cap is reached
			mgr.SetPendingBreakout("BEARISH", "OPEN_INITIAL", c, 2, 1)
			if pb := mgr.GetPendingBreakout(); pb.Trend != "" {
				t.Fatalf("expected pending breakout not to arm when maxTradesPerDay reached, got %+v", pb)
			}
		})
	}
}

// TestOptionsMaxTradesPerDay_ReversalExitOnlyWithoutNewEntry verifies that when maxTradesPerDay is reached
// while an active opposing position is still open, a SuperTrend reversal returns REVERSAL_EXIT_ONLY
// so the active trade is squared off without opening a new trade.
func TestOptionsMaxTradesPerDay_ReversalExitOnlyWithoutNewEntry(t *testing.T) {
	logger := zap.NewNop()

	// Case A: Active CE (BEARISH) -> BULLISH reversal at cap=1 -> REVERSAL_EXIT_ONLY
	mgrCE := NewIndexOptionsPositionManager(nil, logger, "NIFTY 50", 65, 3, 50.0, 1000000.0)
	mgrCE.SetMaxTradesPerDay(1)

	if act, qty := mgrCE.EvaluateSignal("BEARISH"); act != "OPEN_INITIAL" || qty != 65 {
		t.Fatalf("expected OPEN_INITIAL/65, got %s/%d", act, qty)
	}
	mgrCE.OnTradeOpened("ord-ce", "NIFTY26D0825850CE", "CE", 65, 110.0)

	// Same trend when cap is reached -> IGNORE (no new trade, no exit)
	if act, qty := mgrCE.EvaluateSignal("BEARISH"); act != "IGNORE" || qty != 0 {
		t.Fatalf("expected IGNORE/0 on continuing BEARISH at cap, got %s/%d", act, qty)
	}

	// Reversal to BULLISH while tradesToday==maxTradesPerDay -> REVERSAL_EXIT_ONLY
	if act, qty := mgrCE.EvaluateSignal("BULLISH"); act != "REVERSAL_EXIT_ONLY" || qty != 0 {
		t.Fatalf("expected REVERSAL_EXIT_ONLY/0, got %s/%d", act, qty)
	}

	// After squaring off active trade, subsequent signals must be IGNORED (no new trade)
	mgrCE.OnTradeClosed(95.0)
	if act, qty := mgrCE.EvaluateSignal("BULLISH"); act != "IGNORE" || qty != 0 {
		t.Fatalf("expected IGNORE/0 after reversal exit closed active position, got %s/%d", act, qty)
	}

	// Case B: Active PE (BULLISH) -> BEARISH reversal at cap=1 -> REVERSAL_EXIT_ONLY
	mgrPE := NewIndexOptionsPositionManager(nil, logger, "NIFTY BANK", 30, 3, 50.0, 1000000.0)
	mgrPE.SetMaxTradesPerDay(1)

	if act, qty := mgrPE.EvaluateSignal("BULLISH"); act != "OPEN_INITIAL" || qty != 30 {
		t.Fatalf("expected OPEN_INITIAL/30, got %s/%d", act, qty)
	}
	mgrPE.OnTradeOpened("ord-pe", "BANKNIFTY26DEC52000PE", "PE", 30, 200.0)

	if act, qty := mgrPE.EvaluateSignal("BEARISH"); act != "REVERSAL_EXIT_ONLY" || qty != 0 {
		t.Fatalf("expected REVERSAL_EXIT_ONLY/0 for PE->BEARISH, got %s/%d", act, qty)
	}
}

// TestOptionsMaxTradesPerDay_MultiTradeReversalAndPostSLGuard verifies full lifecycle with maxTradesPerDay=3:
// SL hit -> post-SL guard blocks same-trend -> opposite trend opens 1x -> reversal opens 2x -> cap reached -> reversal exits without 4th trade.
func TestOptionsMaxTradesPerDay_MultiTradeReversalAndPostSLGuard(t *testing.T) {
	logger := zap.NewNop()
	mgr := NewIndexOptionsPositionManager(nil, logger, "NIFTY 50", 65, 3, 50.0, 1000000.0)
	mgr.UpdateConfig(&data.OptionsIndexConfig{
		BaseLotSize:             65,
		MaxMultiplier:           3,
		MultiplierOnReversal:    true,
		SLPct:                   50.0,
		SLBufferTicks:           2,
		MasterCandleBufferTicks: 2,
		TrailSLEnabled:          false,
		TrailSLPct:              15.0,
		TrailSLBufferTicks:      2,
		MaxTradesPerDay:         3,
	})

	// Trade 1: BULLISH PE
	act, qty := mgr.EvaluateSignal("BULLISH")
	if act != "OPEN_INITIAL" || qty != 65 {
		t.Fatalf("expected OPEN_INITIAL/65, got %s/%d", act, qty)
	}
	mgr.OnTradeOpened("t1", "NIFTY26D0825650PE", "PE", 65, 100.0)
	mgr.OnSLHit(150.10)

	// Same trend blocked by post-SL guard
	if act, _ = mgr.EvaluateSignal("BULLISH"); act != "IGNORE" {
		t.Fatalf("expected IGNORE during post-SL guard, got %s", act)
	}

	// Trade 2: Opposite BEARISH clears guard, opens 1x
	act, qty = mgr.EvaluateSignal("BEARISH")
	if act != "OPEN_INITIAL" || qty != 65 {
		t.Fatalf("expected OPEN_INITIAL/65 on opposite trend post-SL, got %s/%d", act, qty)
	}
	mgr.OnTradeOpened("t2", "NIFTY26D0825850CE", "CE", 65, 110.0)

	// Trade 3: Reversal to BULLISH -> REVERSAL with 2x (130)
	act, qty = mgr.EvaluateSignal("BULLISH")
	if act != "REVERSAL" || qty != 130 {
		t.Fatalf("expected REVERSAL/130, got %s/%d", act, qty)
	}
	mgr.OnTradeClosed(90.0)
	mgr.OnTradeOpened("t3", "NIFTY26D0825700PE", "PE", 130, 105.0)
	if mgr.GetTradesToday() != 3 {
		t.Fatalf("expected tradesToday=3, got %d", mgr.GetTradesToday())
	}

	// Reversal to BEARISH at cap=3 -> must exit Trade 3 cleanly via REVERSAL_EXIT_ONLY, not open Trade 4
	act, qty = mgr.EvaluateSignal("BEARISH")
	if act != "REVERSAL_EXIT_ONLY" || qty != 0 {
		t.Fatalf("expected REVERSAL_EXIT_ONLY/0 at cap=3, got %s/%d", act, qty)
	}
	mgr.OnTradeClosed(80.0)
	if act, qty = mgr.EvaluateSignal("BEARISH"); act != "IGNORE" || qty != 0 {
		t.Fatalf("expected IGNORE/0 after cap=3 exit, got %s/%d", act, qty)
	}
}

// TestOptionsResetDailyStateIfNewDay_PreservesSameDayRestart verifies that a pod/container restart
// on the same trading day does NOT wipe tradesToday or post-SL awaitingReversal state,
// while a new calendar day resets them cleanly.
func TestOptionsResetDailyStateIfNewDay_PreservesSameDayRestart(t *testing.T) {
	logger := zap.NewNop()
	mgr := NewIndexOptionsPositionManager(nil, logger, "NIFTY 50", 65, 3, 50.0, 1000000.0)
	mgr.SetMaxTradesPerDay(1)

	// Simulate Trade 1 opened & stopped out today
	mgr.EvaluateSignal("BULLISH")
	mgr.OnTradeOpened("t1", "NIFTY26D0825650PE", "PE", 65, 100.0)
	mgr.OnSLHit(150.10)

	// Same-day restart later in the morning (e.g. 09:50 IST): must NOT reset!
	sameDayNow := time.Now().In(data.ISTLocation)
	if reset := mgr.ResetDailyStateIfNewDay(sameDayNow); reset {
		t.Fatalf("expected ResetDailyStateIfNewDay to return false on same-day restart")
	}
	if mgr.GetTradesToday() != 1 {
		t.Fatalf("expected tradesToday=1 preserved on same-day restart, got %d", mgr.GetTradesToday())
	}
	if !mgr.IsAwaitingReversal() {
		t.Fatalf("expected awaitingReversal=true preserved on same-day restart")
	}

	// Next trading day: must reset!
	nextDay := sameDayNow.AddDate(0, 0, 1)
	if reset := mgr.ResetDailyStateIfNewDay(nextDay); !reset {
		t.Fatalf("expected ResetDailyStateIfNewDay to return true on next trading day")
	}
	if mgr.GetTradesToday() != 0 {
		t.Fatalf("expected tradesToday=0 after new-day reset, got %d", mgr.GetTradesToday())
	}
	if mgr.IsAwaitingReversal() {
		t.Fatalf("expected awaitingReversal=false after new-day reset")
	}
}




