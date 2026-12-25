package scanner

import (
	"context"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"zerodha-trading/data"

	"go.uber.org/zap"
)

type QuantScanner struct {
	db           *data.Database
	secMaster    *data.SecurityMaster
	brokerClient data.BrokerClient
	news         *NewsAggregator
	logger       *zap.Logger
	momentumDays int
	newsEnabled  bool
}

func NewQuantScanner(
	db *data.Database,
	secMaster *data.SecurityMaster,
	brokerClient data.BrokerClient,
	logger *zap.Logger,
	momentumDays int,
	newsEnabled bool,
) *QuantScanner {
	if momentumDays <= 0 {
		momentumDays = 3
	}
	return &QuantScanner{
		db:           db,
		secMaster:    secMaster,
		brokerClient: brokerClient,
		news:         NewNewsAggregator(),
		logger:       logger,
		momentumDays: momentumDays,
		newsEnabled:  newsEnabled,
	}
}

// RunScan executes high-speed daily quant scan across NIFTY 500 & F&O stocks universe
func (s *QuantScanner) RunScan(ctx context.Context) ([]ScanResult, error) {
	s.logger.Info("Starting Quant Stock Scanner across NIFTY 500 & F&O stocks universe...", zap.Int("momentum_days", s.momentumDays))

	// Fetch F&O stock set to categorize segments (F&O vs Cash)
	foStocksMap, _ := s.secMaster.GetFOStocks(ctx)
	if foStocksMap == nil {
		foStocksMap = make(map[string]int64)
	}

	// Fetch NIFTY 500 & F&O stocks combined universe from SecurityMaster
	allStocks, err := s.secMaster.GetNifty500AndFOStocks(ctx)
	if err != nil || len(allStocks) == 0 {
		allStocks = foStocksMap
	}
	if allStocks == nil {
		allStocks = make(map[string]int64)
	}
	// Always include Benchmarks & Commodities (NIFTY 50, GOLD, CRUDEOIL) for Option/Futures trade evaluation
	allStocks["NIFTY 50"] = 256265
	allStocks["GOLD"] = 53491975
	allStocks["CRUDEOIL"] = 53493767

	// Load pre-stored daily candles across all tokens in one fast SQL query
	var dailyCandlesMap map[int64][]data.Candle
	if s.db != nil {
		dailyCandlesMap, _ = s.db.GetAllRecentDailyCandlesMap(ctx, 4000)
	}

	nowIST := data.NowIST()
	liveQuotes := s.fetchLiveDailyQuotes(allStocks, nowIST)

	s.logger.Info("Scanning NIFTY 500 & F&O stocks universe, Indices & Commodities",
		zap.Int("total_symbols", len(allStocks)),
		zap.Int("live_quotes", len(liveQuotes)))

	var results []ScanResult
	var mu sync.Mutex
	var wg sync.WaitGroup

	semaphore := make(chan struct{}, 50) // 50 concurrent workers for high-speed in-memory analysis

	todayScanDate := data.NowIST().Format("2006-01-02")
	if !data.IsTradingDay(data.NowIST()) {
		todayScanDate = data.GetEffectiveTradingDate(data.NowIST())
	}

	// Load cluster configuration from database settings
	var clusterCfg ClusterConfig
	if s.db != nil {
		sysMap, _ := s.db.GetSystemConfigsByCategory(ctx, "QUANT_SCANNER")
		clusterCfg = ClusterConfigFromMap(sysMap)

		// Clean previous stale records for today to prevent outdated or disqualified symbols from persisting
		_ = s.db.DeleteScannerResultsByDate(ctx, todayScanDate)
	} else {
		clusterCfg = DefaultClusterConfig()
	}

	for symbol, token := range allStocks {
		wg.Add(1)
		semaphore <- struct{}{}

		go func(sym string, tok int64) {
			defer wg.Done()
			defer func() { <-semaphore }()

			res, ok := s.analyzeStock(ctx, sym, tok, foStocksMap, dailyCandlesMap, liveQuotes, clusterCfg)
			if ok {
				mu.Lock()
				results = append(results, res)
				mu.Unlock()

				if s.db != nil {
					_ = s.db.SaveScannerResults(ctx, []data.DBScanResult{res.ToDBScanResult(todayScanDate, res.CreatedAt)})
				}
			}
		}(symbol, token)
	}

	wg.Wait()

	// Sort candidates descending by ConfidenceScore
	sort.Slice(results, func(i, j int) bool {
		return results[i].ConfidenceScore > results[j].ConfidenceScore
	})

	s.logger.Info("Quant Stock Scanner completed", zap.Int("total_candidates_found", len(results)))
	return results, nil
}

func (s *QuantScanner) analyzeStock(ctx context.Context, symbol string, token int64, foStocksMap map[string]int64, dailyCandlesMap map[int64][]data.Candle, liveQuotes map[string]data.Quote, clusterCfg ClusterConfig) (ScanResult, bool) {
	isMacro := (symbol == "NIFTY 50" || symbol == "GOLD" || symbol == "CRUDEOIL" || token == 256265 || token == 53491975 || token == 53493767)

	segment := "CASH"
	cleanSym := strings.TrimSpace(strings.ToUpper(symbol))
	if cleanSym == "NIFTY 50" || cleanSym == "BANKNIFTY" || cleanSym == "FINNIFTY" || cleanSym == "NIFTY" {
		segment = "INDEX"
	} else if cleanSym == "GOLD" || cleanSym == "CRUDEOIL" {
		segment = "COMMODITY"
	} else if _, isFO := foStocksMap[cleanSym]; isFO {
		segment = "F&O"
	}

	var candles []data.Candle

	// Load stored daily candles from bulk map or DB (up to 2,500 candles ~7 years)
	if dailyCandlesMap != nil {
		if raw, ok := dailyCandlesMap[token]; ok && len(raw) > 0 {
			candles = make([]data.Candle, len(raw))
			copy(candles, raw)
		}
	}
	if len(candles) == 0 && s.db != nil {
		candles, _ = s.db.GetRecentDailyCandlesByToken(ctx, token, 4000)
	}

	// 2. If DB has fewer than 250 daily candles, seed multi-year daily history (2012-present in 2000-day chunks) from Zerodha API for accurate ATH/52W levels
	if len(candles) < 250 && s.brokerClient != nil {
		endTime := time.Now()
		minStart := time.Date(2012, 1, 1, 0, 0, 0, 0, data.ISTLocation)
		var fetched []data.Candle
		chunkEnd := endTime
		for chunkEnd.After(minStart) {
			time.Sleep(100 * time.Millisecond) // Rate limiting buffer for API historical calls
			chunkStart := chunkEnd.AddDate(-5, 0, 0)
			if chunkStart.Before(minStart) {
				chunkStart = minStart
			}
			hist, err := s.brokerClient.GetHistoricalData(int(token), "day", chunkStart, chunkEnd, false, false)
			if err != nil {
				s.logger.Warn("Failed to fetch daily candles chunk from Zerodha API",
					zap.String("symbol", symbol),
					zap.Int64("token", token),
					zap.Time("chunk_start", chunkStart),
					zap.Time("chunk_end", chunkEnd),
					zap.Error(err),
				)
				if len(fetched) == 0 {
					// Fallback to 1-year fetch if multi-year chunk fails
					hist, err = s.brokerClient.GetHistoricalData(int(token), "day", endTime.AddDate(-1, 0, 0), endTime, false, false)
				} else {
					break
				}
			}
			if err == nil && len(hist) > 0 {
				var chunkCandles []data.Candle
				for _, h := range hist {
					chunkCandles = append(chunkCandles, data.Candle{
						Token:  token,
						Time:   data.NormalizeToIST(h.Date),
						Open:   h.Open,
						High:   h.High,
						Low:    h.Low,
						Close:  h.Close,
						Volume: int64(h.Volume),
					})
				}
				fetched = append(chunkCandles, fetched...)
			}
			chunkEnd = chunkStart.AddDate(0, 0, -1)
		}
		if len(fetched) > 0 {
			candles = fetched
			if s.db != nil {
				_ = s.db.UpsertDailyCandles(ctx, candles)
			}
		}
	}

	// 3. Intraday Live Market Hours: Append today's building daily candle up to current time
	nowIST := data.NowIST()
	todayStr := nowIST.Format("2006-01-02")

	hasTodayCandle := false
	if len(candles) > 0 {
		lastCandleDate := data.NormalizeToIST(candles[len(candles)-1].Time).Format("2006-01-02")
		if lastCandleDate == todayStr {
			hasTodayCandle = true
		}
	}

	// Prefer live Zerodha day OHLCV quote for today's candle (available across all 500 stocks during & after market hours)
	if q, hasLive := liveQuotes[strings.ToUpper(strings.TrimSpace(symbol))]; hasLive && q.LastPrice > 0 {
		liveOpen := q.OHLC.Open
		if liveOpen <= 0 {
			liveOpen = q.LastPrice
		}
		liveHigh := q.OHLC.High
		if liveHigh < q.LastPrice {
			liveHigh = q.LastPrice
		}
		liveLow := q.OHLC.Low
		if liveLow <= 0 || q.LastPrice < liveLow {
			liveLow = q.LastPrice
		}
		liveDaily := data.Candle{
			Token:  token,
			Time:   time.Date(nowIST.Year(), nowIST.Month(), nowIST.Day(), 0, 0, 0, 0, data.ISTLocation),
			Open:   liveOpen,
			High:   liveHigh,
			Low:    liveLow,
			Close:  q.LastPrice,
			Volume: q.VolumeTraded,
		}
		if hasTodayCandle && len(candles) > 0 {
			// Only overwrite an existing today's daily candle during live market hours;
			// post-market GetQuote LastPrice reflects 15:40-16:00 closing-session trades rather than NSE's official weighted close.
			if data.IsMarketOpen(nowIST) && (liveDaily.Volume >= candles[len(candles)-1].Volume || liveDaily.Close != candles[len(candles)-1].Close) {
				candles[len(candles)-1] = liveDaily
			}
		} else {
			candles = append(candles, liveDaily)
			hasTodayCandle = true
		}
	}

	if !hasTodayCandle && s.db != nil {
		if c5m, err := s.db.GetRecentCandlesByToken(ctx, token, 100); err == nil && len(c5m) > 0 {
			todayDaily := buildTodayLiveDailyCandle(c5m, todayStr)
			if !todayDaily.Time.IsZero() {
				candles = append(candles, todayDaily)
			}
		}
	}

	// 4. Fallback: If daily history is missing (e.g., unseeded candles_1d & expired broker token), aggregate DB 5m candles into daily candles
	if len(candles) < 3 && s.db != nil {
		if c5m, err := s.db.GetRecentCandlesByToken(ctx, token, 1000); err == nil && len(c5m) > 0 {
			candles = aggregate5mToDaily(c5m)
		}
	}

	if len(candles) < 2 {
		return ScanResult{}, false
	}

	// Ensure strict chronological sort (oldest to newest)
	sort.Slice(candles, func(i, j int) bool {
		return candles[i].Time.Before(candles[j].Time)
	})

	// 4. Breakout / Breakdown Identification on Daily Candles
	latest := candles[len(candles)-1]
	prevCandles := candles[:len(candles)-1]

	// Current Price
	currentPrice := latest.Close
	if currentPrice <= 0 {
		currentPrice = latest.Open
	}

	// Prior extremes (excluding latest) for breakout detection
	priorWeeklyHigh, priorWeeklyLow := getHighLow(prevCandles, 5)
	priorMonthlyHigh, priorMonthlyLow := getHighLow(prevCandles, 20)
	oneYearCutoff := latest.Time.AddDate(-1, 0, 0)
	priorYearlyHigh, priorYearlyLow := getHighLowCalendarDays(prevCandles, oneYearCutoff)
	priorAllTimeHigh, priorAllTimeLow := getHighLow(prevCandles, len(prevCandles))

	// Displayed extremes (including today's latest candle, matching Zerodha/NSE 52W & ATH values)
	weeklyHigh, weeklyLow := getHighLow(candles, 5)
	monthlyHigh, monthlyLow := getHighLow(candles, 20)
	yearlyHigh, yearlyLow := getHighLowCalendarDays(candles, oneYearCutoff)
	allTimeHigh, allTimeLow := getHighLow(candles, len(candles))

	// Distance to 52W High (%)
	distanceToHighPct := 0.0
	if yearlyHigh > 0 {
		if currentPrice >= yearlyHigh {
			distanceToHighPct = 0.0
		} else {
			distanceToHighPct = math.Round(((yearlyHigh-currentPrice)/yearlyHigh)*100.0*100.0) / 100.0
		}
	}

	breakout := NoBreakout
	direction := "NEUTRAL"

	pct1D := calculatePctChange(candles, 1)
	pct3D := calculatePctChange(candles, s.momentumDays)
	rangePct := calculateRangePctChange(candles, s.momentumDays)

	if len(prevCandles) >= 1 {
		// All-Time High Breakout (requires full multi-year history ≥ 200 candles and breaking prior ATH)
		if priorAllTimeHigh > 0 && len(prevCandles) >= 200 && (latest.Close >= priorAllTimeHigh || latest.High >= priorAllTimeHigh) {
			breakout = AllTimeHighBreak
			direction = "BULLISH"
		} else if priorAllTimeLow > 0 && len(prevCandles) >= 200 && (latest.Close <= priorAllTimeLow || latest.Low <= priorAllTimeLow) {
			breakout = AllTimeLowBreak
			direction = "BEARISH"
		} else if priorYearlyHigh > 0 && len(prevCandles) >= 20 && (latest.Close >= priorYearlyHigh || latest.High >= priorYearlyHigh) {
			breakout = YearlyHighBreak
			direction = "BULLISH"
		} else if priorYearlyLow > 0 && len(prevCandles) >= 20 && (latest.Close <= priorYearlyLow || latest.Low <= priorYearlyLow) {
			breakout = YearlyLowBreak
			direction = "BEARISH"
		} else if priorMonthlyHigh > 0 && len(prevCandles) >= 5 && (latest.Close >= priorMonthlyHigh || latest.High >= priorMonthlyHigh) {
			breakout = MonthlyHighBreak
			direction = "BULLISH"
		} else if priorMonthlyLow > 0 && len(prevCandles) >= 5 && (latest.Close <= priorMonthlyLow || latest.Low <= priorMonthlyLow) {
			breakout = MonthlyLowBreak
			direction = "BEARISH"
		} else if priorWeeklyHigh > 0 && (latest.Close >= priorWeeklyHigh || latest.High >= priorWeeklyHigh) {
			breakout = WeeklyHighBreak
			direction = "BULLISH"
		} else if priorWeeklyLow > 0 && (latest.Close <= priorWeeklyLow || latest.Low <= priorWeeklyLow) {
			breakout = WeeklyLowBreak
			direction = "BEARISH"
		} else {
			if pct1D > 0 && pct3D > 0 {
				direction = "BULLISH"
			} else if pct1D < 0 && pct3D < 0 {
				direction = "BEARISH"
			}
		}
	}

	// 5. Multi-Timeframe Cluster Detection (EMA 10/20/89 & Triple SuperTrend Area Radius)
	isDailyCluster := false
	isWeeklyCluster := false
	var clusterCenter, clusterRadius, clusterSpread float64
	var ema10, ema20, ema89 float64

	if len(candles) >= 10 {
		isD, dMetrics := EvaluateCluster(candles, clusterCfg, "DAILY")
		ema10 = dMetrics.EMA10
		ema20 = dMetrics.EMA20
		ema89 = dMetrics.EMA89
		clusterCenter = dMetrics.CenterPrice
		clusterRadius = dMetrics.Radius
		clusterSpread = dMetrics.SpreadPoints
		if isD && clusterCfg.DailyClusterEnabled {
			isDailyCluster = true
		}
	}

	if clusterCfg.WeeklyClusterEnabled && len(candles) >= 15 {
		weeklyCandles := AggregateDailyToWeekly(candles)
		if len(weeklyCandles) >= 10 {
			isW, wMetrics := EvaluateCluster(weeklyCandles, clusterCfg, "WEEKLY")
			if isW {
				isWeeklyCluster = true
				if !isDailyCluster {
					clusterCenter = wMetrics.CenterPrice
					clusterRadius = wMetrics.Radius
					clusterSpread = wMetrics.SpreadPoints
				}
			}
		}
	}

	if breakout == NoBreakout {
		if isDailyCluster && isWeeklyCluster {
			breakout = AllClusterBreak
			if currentPrice >= clusterCenter {
				direction = "BULLISH"
			} else {
				direction = "BEARISH"
			}
		} else if isDailyCluster {
			breakout = DailyClusterBreak
			if currentPrice >= clusterCenter {
				direction = "BULLISH"
			} else {
				direction = "BEARISH"
			}
		} else if isWeeklyCluster {
			breakout = WeeklyClusterBreak
			if currentPrice >= clusterCenter {
				direction = "BULLISH"
			} else {
				direction = "BEARISH"
			}
		}
	}

	// Calculate Volume Metrics
	vol1D := latest.Volume
	volADV := calculateADV(prevCandles, 20)
	volMult := 1.0
	if volADV > 0 {
		volMult = math.Round((float64(vol1D)/float64(volADV))*100.0) / 100.0
	}

	// Compute Dow Theory Structural Trend, Positional Strategy Zone, Action Timing & Swing Doji before inclusion gate
	dowRes := EvaluateDowStructure(candles, vol1D, volADV)

	hasCluster := isDailyCluster || isWeeklyCluster
	hasStrongMomentum := (direction == "BULLISH" && pct3D >= 1.5) || (direction == "BEARISH" && pct3D <= -1.5) || volMult >= 1.8
	if !isMacro && breakout == NoBreakout && !hasStrongMomentum && !hasCluster && !dowRes.IsSwingDoji && distanceToHighPct > 1.5 {
		return ScanResult{}, false
	}

	// 2. Fetch News & Sentiment if enabled
	newsSummary := "No news collected"
	newsSentiment := "NEUTRAL"
	var newsItems []NewsItem

	if s.newsEnabled {
		newsQuery := symbol
		if symbol == "NIFTY 50" {
			newsQuery = "Nifty 50"
		}
		newsItems, newsSummary, newsSentiment = s.news.FetchNewsForStock(newsQuery)
	}

	// 3. Compute Quant Decision & Confidence Score
	quantDir, confScore, recAct := computeQuantDecision(symbol, breakout, direction, pct3D, newsSentiment, volMult, isMacro, distanceToHighPct)

	s.logger.Info("Stock analysis completed",
		zap.String("symbol", symbol),
		zap.Float64("current_price", currentPrice),
		zap.Float64("yearly_high", yearlyHigh),
		zap.Float64("monthly_high", monthlyHigh),
		zap.Float64("weekly_high", weeklyHigh),
		zap.Bool("is_daily_cluster", isDailyCluster),
		zap.Bool("is_weekly_cluster", isWeeklyCluster),
		zap.String("dow_trend", dowRes.DowTrend),
		zap.String("positional_zone", dowRes.PositionalZone),
		zap.String("action_timing", dowRes.ActionTiming),
		zap.Int("total_candles", len(candles)),
		zap.Float64("confidence_score", confScore),
	)

	return ScanResult{
		Symbol:            symbol,
		Segment:           segment,
		Token:             token,
		BreakoutType:      breakout,
		Direction:         direction,
		MomentumDays:      s.momentumDays,
		PctChange1D:       pct1D,
		PctChange3D:       pct3D,
		RangePctChange:    rangePct,
		CurrentPrice:      math.Round(currentPrice*100) / 100,
		DistanceToHighPct: distanceToHighPct,
		YearlyHigh:        math.Round(yearlyHigh*100) / 100,
		YearlyLow:         math.Round(yearlyLow*100) / 100,
		MonthlyHigh:       math.Round(monthlyHigh*100) / 100,
		MonthlyLow:        math.Round(monthlyLow*100) / 100,
		WeeklyHigh:        math.Round(weeklyHigh*100) / 100,
		WeeklyLow:         math.Round(weeklyLow*100) / 100,
		AllTimeHigh:       math.Round(allTimeHigh*100) / 100,
		AllTimeLow:        math.Round(allTimeLow*100) / 100,
		IsDailyCluster:    isDailyCluster,
		IsWeeklyCluster:   isWeeklyCluster,
		ClusterCenter:     math.Round(clusterCenter*100) / 100,
		ClusterRadius:     math.Round(clusterRadius*100) / 100,
		ClusterSpread:     math.Round(clusterSpread*100) / 100,
		EMA10:             ema10,
		EMA20:             ema20,
		EMA89:             ema89,
		Volume1D:          vol1D,
		VolumeADV:         volADV,
		VolumeMultiplier:  volMult,
		DowTrend:          dowRes.DowTrend,
		PositionalZone:    dowRes.PositionalZone,
		ActionTiming:      dowRes.ActionTiming,
		SelectionReason:   dowRes.SelectionReason,
		SupportZone:       dowRes.SupportZone,
		ResistanceZone:    dowRes.ResistanceZone,
		TriggerPrice:      dowRes.TriggerPrice,
		StopLoss:          dowRes.StopLoss,
		TargetPrice:       dowRes.TargetPrice,
		TradeAction:       dowRes.TradeAction,
		IsSwingDoji:       dowRes.IsSwingDoji,
		SwingDojiType:     dowRes.SwingDojiType,
		CandleWickPct:     dowRes.CandleWickPct,
		UpperWickPct:      dowRes.UpperWickPct,
		LowerWickPct:      dowRes.LowerWickPct,
		DojiDescription:   dowRes.DojiDescription,
		ConfidenceScore:   confScore,
		QuantDirection:    quantDir,
		RecommendedAct:    recAct,
		NewsSummary:       newsSummary,
		NewsSentiment:     newsSentiment,
		NewsItems:         newsItems,
		CreatedAt:         data.NowIST(),
	}, true
}

func getHighLow(candles []data.Candle, lookbackDays int) (float64, float64) {
	n := len(candles)
	if n == 0 {
		return 0.0, 0.0
	}
	if lookbackDays <= 0 || lookbackDays > n {
		lookbackDays = n
	}

	high := -1.0
	low := math.MaxFloat64

	startIdx := n - lookbackDays
	for i := startIdx; i < n; i++ {
		if candles[i].High > high {
			high = candles[i].High
		}
		if candles[i].Low < low {
			low = candles[i].Low
		}
	}
	if high < 0 || low == math.MaxFloat64 {
		return 0.0, 0.0
	}
	return high, low
}

// getHighLowCalendarDays computes the High and Low across all candles on or after cutoff.
// Falls back to the latest 252 trading-day rows if no candle timestamps match cutoff.
func getHighLowCalendarDays(candles []data.Candle, cutoff time.Time) (float64, float64) {
	if len(candles) == 0 {
		return 0.0, 0.0
	}
	high := -1.0
	low := math.MaxFloat64
	matched := 0
	for _, c := range candles {
		if !c.Time.Before(cutoff) {
			if c.High > high {
				high = c.High
			}
			if c.Low < low {
				low = c.Low
			}
			matched++
		}
	}
	if matched == 0 || high < 0 || low == math.MaxFloat64 {
		return getHighLow(candles, 252)
	}
	return high, low
}

func calculateADV(candles []data.Candle, days int) int64 {
	n := len(candles)
	if n == 0 {
		return 0
	}
	if n < days {
		days = n
	}
	var total int64
	for i := n - days; i < n; i++ {
		total += candles[i].Volume
	}
	return total / int64(days)
}

func calculatePctChange(candles []data.Candle, days int) float64 {
	if len(candles) <= days {
		return 0.0
	}
	latest := candles[len(candles)-1].Close
	prev := candles[len(candles)-1-days].Close
	if prev == 0 {
		return 0.0
	}
	return math.Round(((latest-prev)/prev)*100.0*100.0) / 100.0
}

func calculateRangePctChange(candles []data.Candle, days int) float64 {
	if len(candles) <= days {
		return 0.0
	}
	sub := candles[len(candles)-1-days:]
	minLow := math.MaxFloat64
	maxHigh := -1.0
	for _, c := range sub {
		if c.Low < minLow {
			minLow = c.Low
		}
		if c.High > maxHigh {
			maxHigh = c.High
		}
	}
	if minLow == 0 || minLow == math.MaxFloat64 {
		return 0.0
	}
	return math.Round(((maxHigh-minLow)/minLow)*100.0*100.0) / 100.0
}

func computeQuantDecision(
	symbol string,
	breakout BreakoutType,
	direction string,
	pct3D float64,
	newsSentiment string,
	volMultiplier float64,
	isMacro bool,
	distanceToHighPct float64,
) (QuantDirection, float64, string) {
	score := 50.0 // Base neutral score

	// Breakout score weighting (45%)
	switch breakout {
	case AllTimeHighBreak:
		score += 35.0
	case YearlyHighBreak:
		score += 25.0
	case MonthlyHighBreak:
		score += 18.0
	case WeeklyHighBreak:
		score += 10.0
	case AllClusterBreak:
		if direction == "BULLISH" {
			score += 30.0
		} else {
			score -= 30.0
		}
	case WeeklyClusterBreak:
		if direction == "BULLISH" {
			score += 24.0
		} else {
			score -= 24.0
		}
	case DailyClusterBreak:
		if direction == "BULLISH" {
			score += 18.0
		} else {
			score -= 18.0
		}
	case AllTimeLowBreak:
		score -= 35.0
	case YearlyLowBreak:
		score -= 25.0
	case MonthlyLowBreak:
		score -= 18.0
	case WeeklyLowBreak:
		score -= 10.0
	}

	// 52W High Proximity Bonus (within 1.0% of 52W High)
	if breakout == NoBreakout && distanceToHighPct <= 1.0 && distanceToHighPct >= 0 {
		score += 6.0
	}

	// Momentum score weighting (35%)
	score += pct3D * 3.5

	// News sentiment weighting (20%)
	if newsSentiment == "POSITIVE" {
		score += 10.0
	} else if newsSentiment == "NEGATIVE" {
		score -= 10.0
	}

	// Volume surge participation bonus/penalty
	if volMultiplier >= 1.5 {
		if direction == "BULLISH" {
			score += 5.0
		} else if direction == "BEARISH" {
			score -= 5.0
		}
	}

	if score > 100.0 {
		score = 98.5
	}
	if score < 0.0 {
		score = 5.0
	}

	score = math.Round(score*10.0) / 10.0

	// Decision threshold for Macro Indices & Commodities
	if isMacro {
		if symbol == "GOLD" {
			if score >= 60.0 {
				return Bullish, score, "BUY GOLD FUT / PE SELL"
			} else if score <= 40.0 {
				return Bearish, score, "SELL GOLD FUT / CE SELL"
			}
			return Neutral, score, "NO GOLD TRADE"
		}
		if symbol == "CRUDEOIL" {
			if score >= 60.0 {
				return Bullish, score, "BUY CRUDE FUT / PE SELL"
			} else if score <= 40.0 {
				return Bearish, score, "SELL CRUDE FUT / CE SELL"
			}
			return Neutral, score, "NO CRUDE TRADE"
		}
		// Default NIFTY 50 Index
		if score >= 60.0 {
			return Bullish, score, "SELL PE 300-OTM (BULLISH)"
		} else if score <= 40.0 {
			return Bearish, score, "SELL CE 300-OTM (BEARISH)"
		}
		return Neutral, score, "NO OPTION SELL (NEUTRAL)"
	}

	// Cluster specific recommended actions
	if breakout == AllClusterBreak {
		if direction == "BULLISH" {
			return StrongBullish, score, "BUY ON DUAL CLUSTER BREAKOUT"
		}
		return StrongBearish, score, "SELL ON DUAL CLUSTER BREAKDOWN"
	} else if breakout == WeeklyClusterBreak {
		if direction == "BULLISH" {
			return Bullish, score, "BUY ON WEEKLY CLUSTER BREAKOUT"
		}
		return Bearish, score, "SELL ON WEEKLY CLUSTER BREAKDOWN"
	} else if breakout == DailyClusterBreak {
		if direction == "BULLISH" {
			return Bullish, score, "BUY ON DAILY CLUSTER BREAKOUT"
		}
		return Bearish, score, "SELL ON DAILY CLUSTER BREAKDOWN"
	}

	if score >= 75.0 {
		return StrongBullish, score, "BUY_ON_DIP"
	} else if score >= 60.0 {
		return Bullish, score, "ACCUMULATE"
	} else if score <= 25.0 {
		return StrongBearish, score, "SHORT_ON_RALLY"
	} else if score <= 40.0 {
		return Bearish, score, "REDUCE_LONG"
	}

	return Neutral, score, "WATCHLIST_ONLY"
}

func aggregate5mToDaily(c5m []data.Candle) []data.Candle {
	if len(c5m) == 0 {
		return nil
	}

	type dayAgg struct {
		date   time.Time
		open   float64
		high   float64
		low    float64
		close  float64
		volume int64
		token  int64
	}

	var days []*dayAgg
	dayMap := make(map[string]*dayAgg)

	for _, c := range c5m {
		dStr := data.NormalizeToIST(c.Time).Format("2006-01-02")
		agg, exists := dayMap[dStr]
		if !exists {
			agg = &dayAgg{
				date:   data.NormalizeToIST(c.Time),
				open:   c.Open,
				high:   c.High,
				low:    c.Low,
				close:  c.Close,
				volume: c.Volume,
				token:  c.Token,
			}
			dayMap[dStr] = agg
			days = append(days, agg)
		} else {
			if c.High > agg.high {
				agg.high = c.High
			}
			if c.Low < agg.low {
				agg.low = c.Low
			}
			agg.close = c.Close
			agg.volume += c.Volume
		}
	}

	var res []data.Candle
	for _, d := range days {
		res = append(res, data.Candle{
			Token:  d.token,
			Time:   d.date,
			Open:   d.open,
			High:   d.high,
			Low:    d.low,
			Close:  d.close,
			Volume: d.volume,
		})
	}
	// Sort chronologically ascending: oldest first, newest last
	sort.Slice(res, func(i, j int) bool {
		return res[i].Time.Before(res[j].Time)
	})
	return res
}

func buildTodayLiveDailyCandle(c5m []data.Candle, todayStr string) data.Candle {
	var todayCandles []data.Candle
	for _, c := range c5m {
		if data.NormalizeToIST(c.Time).Format("2006-01-02") == todayStr {
			todayCandles = append(todayCandles, c)
		}
	}
	if len(todayCandles) == 0 {
		return data.Candle{}
	}

	// Sort today's 5m candles chronologically
	sort.Slice(todayCandles, func(i, j int) bool {
		return todayCandles[i].Time.Before(todayCandles[j].Time)
	})

	first := todayCandles[0]
	last := todayCandles[len(todayCandles)-1]

	high := first.High
	low := first.Low
	var vol int64

	for _, c := range todayCandles {
		if c.High > high {
			high = c.High
		}
		if c.Low < low {
			low = c.Low
		}
		vol += c.Volume
	}

	return data.Candle{
		Token:  first.Token,
		Time:   data.NormalizeToIST(first.Time),
		Open:   first.Open,
		High:   high,
		Low:    low,
		Close:  last.Close,
		Volume: vol,
	}
}

// fetchLiveDailyQuotes retrieves current day Zerodha OHLCV quotes in batches for all scanner stocks
// during & after active trading hours so today's live candle is accurate without waiting for 5m DB seeding.
func (s *QuantScanner) fetchLiveDailyQuotes(allStocks map[string]int64, nowIST time.Time) map[string]data.Quote {
	out := make(map[string]data.Quote)
	if s.brokerClient == nil || len(allStocks) == 0 || !data.IsTradingDay(nowIST) {
		return out
	}
	if nowIST.Hour() < 9 || (nowIST.Hour() == 9 && nowIST.Minute() < 15) {
		return out
	}

	keys := make([]string, 0, len(allStocks))
	symByKey := make(map[string]string, len(allStocks))
	for sym := range allStocks {
		uSym := strings.ToUpper(strings.TrimSpace(sym))
		if uSym == "" || uSym == "GOLD" || uSym == "CRUDEOIL" {
			continue
		}
		key := "NSE:" + uSym
		if uSym == "NIFTY 50" {
			key = "NSE:NIFTY 50"
		}
		keys = append(keys, key)
		symByKey[key] = uSym
	}

	const chunkSize = 200
	for i := 0; i < len(keys); i += chunkSize {
		end := i + chunkSize
		if end > len(keys) {
			end = len(keys)
		}
		quotes, err := s.brokerClient.GetQuote(keys[i:end]...)
		if err != nil {
			continue
		}
		for k, q := range quotes {
			if uSym, ok := symByKey[k]; ok {
				out[uSym] = q
			}
		}
	}
	return out
}
