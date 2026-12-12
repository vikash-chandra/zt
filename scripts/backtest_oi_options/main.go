package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"math"
	"sort"
	"time"

	"zerodha-trading/config"
	"zerodha-trading/data"
	"zerodha-trading/risk"
	"zerodha-trading/strategy"

	"go.uber.org/zap"
)

type btTrade struct {
	Date         string
	IsExpiryDay  bool
	Setup        string
	OptionType   string
	Strike       float64
	EntryTime    time.Time
	ExitTime     time.Time
	EntrySpot    float64
	ExitSpot     float64
	EntryPrem    float64
	ExitPrem     float64
	Qty          int
	GrossPnL     float64
	Charges      float64
	NetPnL       float64
	Reason       string
}

func main() {
	symbolFlag := flag.String("symbol", "NIFTY 50", "Index symbol (NIFTY 50, NIFTY BANK, BSE SENSEX, FINNIFTY, MIDCPNIFTY)")
	fromFlag := flag.String("from", "", "Start date YYYY-MM-DD (default: 14 days ago)")
	toFlag := flag.String("to", "", "End date YYYY-MM-DD (default: today)")
	strikeMode := flag.String("strike-mode", "1_ITM", "ATM or 1_ITM")
	spotSL := flag.Float64("spot-sl", 30.0, "Initial Spot SL in index points")
	maxLoss := flag.Float64("max-loss", 1500.0, "Max loss per trade in INR")
	gannTarget := flag.Int("gann-target", 0, "Gann target level for full exit (0 = trail only)")
	slippage := flag.Float64("slippage", 0.75, "Slippage per unit on entry and exit (INR)")
	inverseMode := flag.Bool("inverse", false, "Invert option type (buy CE on Put formation, buy PE on Call formation)")
	flag.Parse()

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}
	db, err := data.NewDatabase(cfg.DBHost, cfg.DBPort, cfg.DBUser, cfg.DBPassword, cfg.DBName, cfg.DBSSLMode, zap.NewNop())
	if err != nil {
		log.Fatalf("Failed to connect to DB: %v", err)
	}
	defer db.Close()

	spec, _ := data.ResolveIndexSpec(*symbolFlag)
	nowIST := data.NowIST()
	toDate := nowIST.Format("2006-01-02")
	if *toFlag != "" {
		toDate = *toFlag
	}
	fromDate := nowIST.AddDate(0, 0, -21).Format("2006-01-02")
	if *fromFlag != "" {
		fromDate = *fromFlag
	}

	ctx := context.Background()
	engCfg := strategy.DefaultOIBreakoutConfig(spec.Name)
	eng := strategy.NewOIBreakoutEngine(engCfg)
	oiBuf := data.NewOIDeltaBuffer(cfg.Options.OIIntervalMin)

	deltaFactor := 0.50
	if *strikeMode == "1_ITM" {
		deltaFactor = 0.60
	}

	var allTrades []btTrade
	startT, _ := time.ParseInLocation("2006-01-02", fromDate, data.ISTLocation)
	endT, _ := time.ParseInLocation("2006-01-02", toDate, data.ISTLocation)

	for d := startT; !d.After(endT); d = d.AddDate(0, 0, 1) {
		if !data.IsTradingDay(d) {
			continue
		}
		dateStr := d.Format("2006-01-02")
		candles, err := db.GetCandlesForDateWithTable(ctx, "candles_1m", spec.SpotToken, d)
		if err != nil || len(candles) == 0 {
			continue
		}
		sort.Slice(candles, func(i, j int) bool { return candles[i].Time.Before(candles[j].Time) })

		snaps, err := db.GetFOStrikeOIHistoryByDate(ctx, spec.Name, dateStr)
		if err != nil || len(snaps) == 0 {
			continue
		}

		eng.ResetDailyState()
		if priorRecs, qErr := db.GetCandlesBefore(ctx, "candles_1m", spec.SpotToken, d, 420); qErr == nil && len(priorRecs) > 0 {
			prior1m := make([]data.Candle, 0, len(priorRecs))
			for _, rc := range priorRecs {
				prior1m = append(prior1m, data.Candle{
					Time:   data.NormalizeToIST(rc.Time),
					Open:   rc.Open,
					High:   rc.High,
					Low:    rc.Low,
					Close:  rc.Close,
					Volume: rc.Volume,
				})
			}
			eng.Seed1mCandles(prior1m)
		}
		oiBuf.ResetDay(spec.Name)
		oiBuf.IngestSnapshots(spec.Name, snaps, true)

		mgr := risk.NewOptionsBuyingManager(risk.OptionsBuyingConfig{
			IndexSymbol:     spec.Name,
			BaseLotSize:     spec.BaseLotSize,
			SpotSLPoints:    *spotSL,
			MaxOptionSLPct:  30.0,
			MaxLossPerTrade: *maxLoss,
			GannTargetLevel: *gannTarget,
			GannPartialPct:  50.0,
			TimeStopMinutes: 30,
			MaxTradesPerDay: 4,
		}, 1000000.0)

		isExp := d.Weekday() == spec.ExpiryWeekday
		var pendingEntry *strategy.OIBreakoutSignal

		for i := range candles {
			c := candles[i]
			cTime := data.NormalizeToIST(c.Time)

			// Execute pending signal at next 1m candle open (zero lookahead)
			if pendingEntry != nil {
				if ok, _ := mgr.CanOpenNewTrade(); ok {
					optType := pendingEntry.OptionType
					setupName := pendingEntry.SetupName
					if *inverseMode {
						if optType == "PE" {
							optType = "CE"
						} else {
							optType = "PE"
						}
						setupName = setupName + "_INV"
					}
					basePrem := 150.0
					if *strikeMode == "1_ITM" {
						basePrem = 195.0
					}
					entryPrem := basePrem + *slippage
					mgr.OpenPosition(
						fmt.Sprintf("BT-%s-%d", dateStr, i),
						fmt.Sprintf("%s%.0f%s", spec.CleanPrefix, pendingEntry.TargetStrike, optType),
						spec.OptionsExchange, dateStr, optType, setupName,
						spec.BaseLotSize, spec.BaseLotSize, entryPrem, c.Open, cTime,
					)
					eng.SetInPosition(true)
				}
				pendingEntry = nil
			}

			// Evaluate open position on current 1m candle
			if pos := mgr.GetActivePosition(); pos != nil {
				spotMove := c.Close - pos.EntrySpot
				if pos.OptionType == "PE" {
					spotMove = pos.EntrySpot - c.Close
				}
				estPrem := math.Max(1.0, pos.EntryPremium+spotMove*deltaFactor)
				act, exitQty, reason := mgr.EvaluateTick(c.Close, estPrem, cTime.Add(1*time.Minute))
				if act == "NONE" {
					spotC := data.Candle{Time: cTime, Open: c.Open, High: c.High, Low: c.Low, Close: c.Close, Volume: c.Volume}
					act, exitQty, reason = mgr.EvaluateOn1mCandleClose(&spotC, estPrem)
				}
				if act == "EXIT_SPOT_SL" || act == "EXIT_OPTION_SL" || act == "EXIT_GANN_TARGET" || act == "EXIT_TIME_STOP" || act == "EXIT_EOD" {
					exitPrem := math.Max(0.5, estPrem-*slippage)
					gross := (exitPrem - pos.EntryPremium) * float64(exitQty)
					ch := risk.CalculateOptionsCharges(risk.ChargesConfig{
						OptionsBrokerageFlatPerOrder: cfg.Charges.OptionsBrokerageFlatPerOrder,
						OptionsSTTSellPct:            cfg.Charges.OptionsSTTSellPct,
						OptionsExchangePct:           cfg.Charges.OptionsExchangePct,
						OptionsStampBuyPct:           cfg.Charges.OptionsStampBuyPct,
						SEBITurnoverPerCrore:         cfg.Charges.SEBITurnoverPerCrore,
						GSTRatePct:                   cfg.Charges.GSTRatePct,
					}, pos.EntryPremium, exitPrem, exitQty)
					mgr.ClosePosition(exitPrem)
					eng.SetInPosition(false)
					allTrades = append(allTrades, btTrade{
						Date:        dateStr,
						IsExpiryDay: isExp,
						Setup:       pos.SetupName,
						OptionType:  pos.OptionType,
						Strike:      pendingStrikeOrZero(pos.EntrySpot, spec.StrikeStep),
						EntryTime:   pos.CreatedAt,
						ExitTime:    cTime.Add(1 * time.Minute),
						EntrySpot:   pos.EntrySpot,
						ExitSpot:    c.Close,
						EntryPrem:   pos.EntryPremium,
						ExitPrem:    exitPrem,
						Qty:         exitQty,
						GrossPnL:    gross,
						Charges:     ch.TotalCharges,
						NetPnL:      gross - ch.TotalCharges,
						Reason:      reason,
					})
				}
			}

			// Evaluate 1m candle close
			cndl := &data.Candle{
				Token:  spec.SpotToken,
				Time:   c.Time,
				Open:   c.Open,
				High:   c.High,
				Low:    c.Low,
				Close:  c.Close,
				Volume: c.Volume,
			}
			if sig := eng.On1mCandleClose(cndl, oiBuf); sig != nil {
				pendingEntry = eng.ConsumePendingSignal()
			}
		}
	}

	printSummary(spec.Name, *strikeMode, allTrades)
}

func pendingStrikeOrZero(spot, step float64) float64 {
	if step <= 0 {
		step = 100
	}
	return math.Round(spot/step) * step
}

func printSummary(sym, mode string, trades []btTrade) {
	fmt.Printf("\n=== OI Breakout Backtest Summary (%s | %s) ===\n", sym, mode)
	if len(trades) == 0 {
		fmt.Println("No trades triggered in selected date range.")
		return
	}
	var totalNet, normNet, expNet float64
	var wins, normCnt, expCnt int
	for _, tr := range trades {
		totalNet += tr.NetPnL
		if tr.NetPnL > 0 {
			wins++
		}
		if tr.IsExpiryDay {
			expNet += tr.NetPnL
			expCnt++
		} else {
			normNet += tr.NetPnL
			normCnt++
		}
		fmt.Printf("%s | %s (%s) | In:%s Out:%s | Spot %.1f->%.1f | Prem %.2f->%.2f | Net: ₹%.2f | %s\n",
			tr.Date, tr.Setup, tr.OptionType,
			tr.EntryTime.Format("15:04"), tr.ExitTime.Format("15:04"),
			tr.EntrySpot, tr.ExitSpot, tr.EntryPrem, tr.ExitPrem, tr.NetPnL, tr.Reason)
	}
	fmt.Printf("Total Trades: %d | Win Rate: %.2f%% | Total Net PnL: ₹%.2f\n", len(trades), float64(wins)/float64(len(trades))*100, totalNet)
	fmt.Printf("Normal Days: %d trades (Net ₹%.2f) | Expiry Days: %d trades (Net ₹%.2f)\n", normCnt, normNet, expCnt, expNet)
}
