package risk

import (
	"testing"
	"time"

	"zerodha-trading/data"
)

func TestOptionsBuyingManager_SLMaxTradesAndRestartRecovery(t *testing.T) {
	cfg := OptionsBuyingConfig{
		IndexSymbol:       "NIFTY 50",
		BaseLotSize:       65,
		SpotSLPoints:      25.0,
		MaxOptionSLPct:    30.0,
		GannTargetLevel:   2,
		GannPartialPct:    50.0,
		TimeStopMinutes:   30,
		MaxTradesPerDay:   2,
		AutoSquareOffTime: "15:15:00",
	}
	mgr := NewOptionsBuyingManager(cfg, 1000000.0)

	t1 := time.Date(2026, 12, 3, 9, 30, 0, 0, data.ISTLocation)
	if ok, _ := mgr.CanOpenNewTrade(); !ok {
		t.Fatalf("expected trade 1 allowed")
	}
	pos := mgr.OpenPosition("ORD-1", "NIFTY26D0825800CE", "NFO", "2026-12-08", "CE", "CE_SETUP_A", 130, 65, 100.0, 25800.0, t1)
	if pos.OptionSL != 70.0 || pos.SpotSL != 25775.0 {
		t.Fatalf("unexpected SL levels: optSL=%.2f spotSL=%.2f", pos.OptionSL, pos.SpotSL)
	}

	// Option SL must trigger even if spot quote temporarily drops to 0
	act, qty, _ := mgr.EvaluateTick(0, 69.5, t1.Add(2*time.Minute))
	if act != "EXIT_OPTION_SL" || qty != 130 {
		t.Fatalf("expected EXIT_OPTION_SL/130 when spot=0 and prem<=70, got %s/%d", act, qty)
	}
	mgr.ClosePosition(69.5)

	// Trade 2: Spot SL
	mgr.OpenPosition("ORD-2", "NIFTY26D0825800PE", "NFO", "2026-12-08", "PE", "PE_BREAKDOWN", 65, 65, 100.0, 25800.0, t1.Add(5*time.Minute))
	act, qty, _ = mgr.EvaluateTick(25825.5, 95.0, t1.Add(7*time.Minute))
	if act != "EXIT_SPOT_SL" || qty != 65 {
		t.Fatalf("expected EXIT_SPOT_SL/65 for PE when spot>=25825, got %s/%d", act, qty)
	}
	mgr.ClosePosition(80.0)

	// MaxTradesPerDay=2 reached -> blocked
	if ok, _ := mgr.CanOpenNewTrade(); ok {
		t.Fatalf("expected CanOpenNewTrade=false after 2 trades")
	}

	// Same-day restart must preserve tradesToday=2
	if reset := mgr.ResetDailyStateIfNewDay("2026-12-03"); reset {
		t.Fatalf("expected same-day ResetDailyStateIfNewDay to return false")
	}
	if ok, _ := mgr.CanOpenNewTrade(); ok {
		t.Fatalf("expected tradesToday=2 preserved across same-day restart")
	}

	// RecoverFromDB restores open position & tradesToday on fresh manager
	mgr2 := NewOptionsBuyingManager(cfg, 1000000.0)
	mgr2.RecoverFromDB("2026-12-03", 2, &OptionsBuyingPosition{
		TradeID:      99,
		OrderID:      "RECOVERED-99",
		IndexSymbol:  "NIFTY 50",
		OptionSymbol: "NIFTY26D0825800CE",
		Exchange:     "NFO",
		OptionType:   "CE",
		Quantity:     65,
		RemainingQty: 65,
		LotSize:      65,
		EntryPremium: 120.0,
		CreatedAt:    t1,
	})
	if ok, _ := mgr2.CanOpenNewTrade(); ok {
		t.Fatalf("expected recovered position to block new trade")
	}
	act, qty, _ = mgr2.EvaluateTick(0, 80.0, t1.Add(10*time.Minute))
	if act != "EXIT_OPTION_SL" || qty != 65 {
		t.Fatalf("expected OptionSL=84.0 to protect recovered trade, got %s/%d", act, qty)
	}

	// Next day resets cleanly when no position active
	mgr2.ClosePosition(80.0)
	if reset := mgr2.ResetDailyStateIfNewDay("2026-12-04"); !reset {
		t.Fatalf("expected next-day ResetDailyStateIfNewDay to return true")
	}
	if ok, _ := mgr2.CanOpenNewTrade(); !ok {
		t.Fatalf("expected trade allowed on new day")
	}
}
