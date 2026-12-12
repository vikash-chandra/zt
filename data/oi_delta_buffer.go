package data

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// StrikeOIDeltaBar represents a single interval-aligned (e.g. 3m) OI snapshot for one strike,
// matching the IndexOI tab's Difference (PutOIChange - CallOIChange) and ChangeInDifference (diff[t] - diff[t-1]).
type StrikeOIDeltaBar struct {
	Symbol             string    `json:"symbol"`
	StrikePrice        float64   `json:"strike_price"`
	BarTime            time.Time `json:"bar_time"`
	CallOI             int64     `json:"call_oi"`
	PutOI              int64     `json:"put_oi"`
	CallOIChange       int64     `json:"call_oi_change"`
	PutOIChange        int64     `json:"put_oi_change"`
	Difference         int64     `json:"difference"`           // PutOIChange - CallOIChange
	ChangeInDifference int64     `json:"change_in_difference"` // diff[t] - diff[t-1]
	Completed          bool      `json:"completed"`
}

// OIDeltaBuffer maintains thread-safe interval-aligned (default 3m) OI delta bars per symbol and strike.
type OIDeltaBuffer struct {
	mu          sync.RWMutex
	intervalMin int
	bars        map[string]map[float64][]StrikeOIDeltaBar
}

// NewOIDeltaBuffer creates a new OIDeltaBuffer with the given sampling interval in minutes (default 3).
func NewOIDeltaBuffer(intervalMin int) *OIDeltaBuffer {
	if intervalMin <= 0 {
		intervalMin = 3
	}
	return &OIDeltaBuffer{
		intervalMin: intervalMin,
		bars:        make(map[string]map[float64][]StrikeOIDeltaBar),
	}
}

// ResetDay clears all buffered bars for a symbol (or all symbols if empty).
func (b *OIDeltaBuffer) ResetDay(symbol string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if symbol == "" {
		b.bars = make(map[string]map[float64][]StrikeOIDeltaBar)
		return
	}
	delete(b.bars, strings.ToUpper(strings.TrimSpace(symbol)))
}

// IngestSnapshots ingests a batch of strike OI snapshots for a symbol.
// Only snapshots aligned to intervalMin (minute % intervalMin == 0) are recorded as interval bars
// unless forceAlign is true (which snaps to the nearest interval boundary).
func (b *OIDeltaBuffer) IngestSnapshots(symbol string, snapshots []FOStrikeOISnapshot, forceAlign bool) int {
	if len(snapshots) == 0 {
		return 0
	}
	sym := strings.ToUpper(strings.TrimSpace(symbol))
	if sym == "" {
		sym = strings.ToUpper(strings.TrimSpace(snapshots[0].Symbol))
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if b.bars[sym] == nil {
		b.bars[sym] = make(map[float64][]StrikeOIDeltaBar)
	}

	added := 0
	for _, s := range snapshots {
		ts := NormalizeToIST(s.SnapshotTime).Truncate(time.Minute)
		if ts.IsZero() {
			continue
		}
		if !forceAlign && ts.Minute()%b.intervalMin != 0 {
			continue
		}
		barTime := ts
		if forceAlign && ts.Minute()%b.intervalMin != 0 {
			alignedMin := (ts.Minute() / b.intervalMin) * b.intervalMin
			barTime = time.Date(ts.Year(), ts.Month(), ts.Day(), ts.Hour(), alignedMin, 0, 0, ISTLocation)
		}

		diff := s.PutOIChange - s.CallOIChange
		series := b.bars[sym][s.StrikePrice]

		// Deduplicate or update existing bar at same timestamp
		idx := -1
		for i := len(series) - 1; i >= 0; i-- {
			if series[i].BarTime.Equal(barTime) {
				idx = i
				break
			}
			if series[i].BarTime.Before(barTime) {
				break
			}
		}

		var chgInDiff int64
		if idx >= 0 {
			if idx > 0 && series[idx-1].BarTime.Format("2006-01-02") == barTime.Format("2006-01-02") {
				chgInDiff = diff - series[idx-1].Difference
			}
			series[idx] = StrikeOIDeltaBar{
				Symbol:             sym,
				StrikePrice:        s.StrikePrice,
				BarTime:            barTime,
				CallOI:             s.CallOI,
				PutOI:              s.PutOI,
				CallOIChange:       s.CallOIChange,
				PutOIChange:        s.PutOIChange,
				Difference:         diff,
				ChangeInDifference: chgInDiff,
				Completed:          true,
			}
			b.bars[sym][s.StrikePrice] = series
			continue
		}

		if len(series) > 0 {
			prev := series[len(series)-1]
			if prev.BarTime.Format("2006-01-02") == barTime.Format("2006-01-02") && prev.BarTime.Before(barTime) {
				chgInDiff = diff - prev.Difference
			}
		}

		bar := StrikeOIDeltaBar{
			Symbol:             sym,
			StrikePrice:        s.StrikePrice,
			BarTime:            barTime,
			CallOI:             s.CallOI,
			PutOI:              s.PutOI,
			CallOIChange:       s.CallOIChange,
			PutOIChange:        s.PutOIChange,
			Difference:         diff,
			ChangeInDifference: chgInDiff,
			Completed:          true,
		}
		series = append(series, bar)
		if len(series) > 1 && series[len(series)-1].BarTime.Before(series[len(series)-2].BarTime) {
			sort.Slice(series, func(i, j int) bool { return series[i].BarTime.Before(series[j].BarTime) })
			// Recompute ChangeInDifference after out-of-order insertion
			for i := range series {
				if i > 0 && series[i].BarTime.Format("2006-01-02") == series[i-1].BarTime.Format("2006-01-02") {
					series[i].ChangeInDifference = series[i].Difference - series[i-1].Difference
				} else {
					series[i].ChangeInDifference = 0
				}
			}
		}
		b.bars[sym][s.StrikePrice] = series
		added++
	}
	return added
}

// GetCompletedDeltas returns up to `count` most recent completed bars for `strike` with BarTime <= asOf (zero lookahead).
func (b *OIDeltaBuffer) GetCompletedDeltas(symbol string, strike float64, asOf time.Time, count int) []StrikeOIDeltaBar {
	sym := strings.ToUpper(strings.TrimSpace(symbol))
	asOfIST := NormalizeToIST(asOf)

	b.mu.RLock()
	defer b.mu.RUnlock()

	symMap := b.bars[sym]
	if symMap == nil {
		return nil
	}
	series := symMap[strike]
	if len(series) == 0 {
		return nil
	}

	var eligible []StrikeOIDeltaBar
	for _, bar := range series {
		if !bar.Completed {
			continue
		}
		if !bar.BarTime.After(asOfIST) {
			eligible = append(eligible, bar)
		}
	}
	if count > 0 && len(eligible) > count {
		eligible = eligible[len(eligible)-count:]
	}
	out := make([]StrikeOIDeltaBar, len(eligible))
	copy(out, eligible)
	return out
}

// EvaluateOIFilter checks the Bullish or Bearish 3m ChangeInDifference confirmation rule at `strike` as of `asOf`.
// Returns (passed, reason, sumLastN, latestBarDelta).
func (b *OIDeltaBuffer) EvaluateOIFilter(
	symbol string,
	strike float64,
	asOf time.Time,
	direction string,
	threshold int64,
	lookbackCount int,
	spikeBars int,
) (bool, string, int64, int64) {
	if lookbackCount <= 0 {
		lookbackCount = 3
	}
	if spikeBars <= 0 {
		spikeBars = 2
	}
	if threshold <= 0 {
		threshold = 1500000
	}

	need := lookbackCount
	if spikeBars > need {
		need = spikeBars
	}
	bars := b.GetCompletedDeltas(symbol, strike, asOf, need)
	if len(bars) == 0 {
		return false, "no completed 3m OI bars", 0, 0
	}

	latestDelta := bars[len(bars)-1].ChangeInDifference
	dir := strings.ToUpper(strings.TrimSpace(direction))

	// 1. Check single-bar spike in the last `spikeBars` snapshots
	startSpike := len(bars) - spikeBars
	if startSpike < 0 {
		startSpike = 0
	}
	for i := len(bars) - 1; i >= startSpike; i-- {
		d := bars[i].ChangeInDifference
		if dir == "BULLISH" && d > threshold {
			return true, fmt.Sprintf("single-bar bullish OI spike %+d > +%d at %s", d, threshold, bars[i].BarTime.Format("15:04")), d, latestDelta
		}
		if dir == "BEARISH" && d < -threshold {
			return true, fmt.Sprintf("single-bar bearish OI spike %+d < -%d at %s", d, threshold, bars[i].BarTime.Format("15:04")), d, latestDelta
		}
	}

	// 2. Check consecutive `lookbackCount` bars all same sign & sum beyond threshold
	if len(bars) < lookbackCount {
		return false, fmt.Sprintf("only %d/%d 3m OI bars available", len(bars), lookbackCount), 0, latestDelta
	}
	window := bars[len(bars)-lookbackCount:]
	var sum int64
	allPos := true
	allNeg := true
	for _, bar := range window {
		d := bar.ChangeInDifference
		sum += d
		if d <= 0 {
			allPos = false
		}
		if d >= 0 {
			allNeg = false
		}
	}

	if dir == "BULLISH" && allPos && sum > threshold {
		return true, fmt.Sprintf("3-bar bullish OI sum %+d > +%d (all positive)", sum, threshold), sum, latestDelta
	}
	if dir == "BEARISH" && allNeg && sum < -threshold {
		return true, fmt.Sprintf("3-bar bearish OI sum %+d < -%d (all negative)", sum, threshold), sum, latestDelta
	}

	return false, fmt.Sprintf("OI filter not met (%s: sum=%+d, latest=%+d, thresh=%d)", dir, sum, latestDelta, threshold), sum, latestDelta
}

func resolveThreeStrikesForBox(sym string, lowerStrike, upperStrike, strikeStep float64) []float64 {
	step := strikeStep
	if step <= 0 {
		u := strings.ToUpper(sym)
		if strings.Contains(u, "BANK") || strings.Contains(u, "SENSEX") {
			step = 100.0
		} else {
			step = 50.0
		}
	}
	if step >= 100.0 {
		return []float64{lowerStrike, upperStrike, upperStrike + step}
	}
	return []float64{lowerStrike, lowerStrike + step, upperStrike}
}

// GetThreeStrikeCompletedDeltas computes the IndexOI 3-Strike OI ChangeInDifference series
// for the 3-strike window anchored at [lowerStrike, upperStrike], up to `asOf` (zero lookahead).
func (b *OIDeltaBuffer) GetThreeStrikeCompletedDeltas(
	symbol string,
	lowerStrike, upperStrike, strikeStep float64,
	asOf time.Time,
	count int,
) []StrikeOIDeltaBar {
	sym := strings.ToUpper(strings.TrimSpace(symbol))
	asOfIST := NormalizeToIST(asOf)
	threeStrikes := resolveThreeStrikesForBox(sym, lowerStrike, upperStrike, strikeStep)

	b.mu.RLock()
	defer b.mu.RUnlock()

	symMap := b.bars[sym]
	if symMap == nil {
		return nil
	}

	// Collect all completed bar timestamps <= asOfIST across the 3 strikes
	tsSet := make(map[int64]time.Time)
	byStrikeTime := make(map[float64]map[int64]StrikeOIDeltaBar, len(threeStrikes))
	for _, st := range threeStrikes {
		m := make(map[int64]StrikeOIDeltaBar)
		for _, bar := range symMap[st] {
			if !bar.Completed || bar.BarTime.After(asOfIST) {
				continue
			}
			k := bar.BarTime.Unix()
			m[k] = bar
			tsSet[k] = bar.BarTime
		}
		byStrikeTime[st] = m
	}
	if len(tsSet) == 0 {
		return nil
	}

	times := make([]time.Time, 0, len(tsSet))
	for _, t := range tsSet {
		times = append(times, t)
	}
	sort.Slice(times, func(i, j int) bool { return times[i].Before(times[j]) })

	out := make([]StrikeOIDeltaBar, 0, len(times))
	var prevDiff int64
	prevDay := ""
	for _, t := range times {
		k := t.Unix()
		day := t.Format("2006-01-02")
		var sumCall, sumPut, sumCallChg, sumPutChg int64
		for _, st := range threeStrikes {
			if bar, ok := byStrikeTime[st][k]; ok {
				sumCall += bar.CallOI
				sumPut += bar.PutOI
				sumCallChg += bar.CallOIChange
				sumPutChg += bar.PutOIChange
			}
		}
		diff := sumPutChg - sumCallChg
		var chgInDiff int64
		if prevDay == day {
			chgInDiff = diff - prevDiff
		}
		prevDiff = diff
		prevDay = day

		out = append(out, StrikeOIDeltaBar{
			Symbol:             sym,
			StrikePrice:        lowerStrike,
			BarTime:            t,
			CallOI:             sumCall,
			PutOI:              sumPut,
			CallOIChange:       sumCallChg,
			PutOIChange:        sumPutChg,
			Difference:         diff,
			ChangeInDifference: chgInDiff,
			Completed:          true,
		})
	}

	if count > 0 && len(out) > count {
		out = out[len(out)-count:]
	}
	return out
}

// EvaluateThreeStrikeOIFilter evaluates the IndexOI 3-Strike OI ChangeInDifference last-3-column rules:
// Bearish: (1) last 3 all <= -1L, OR (2) last 2 <= -6L, OR (3) last 1 <= -15L.
// Bullish: (1) last 3 all >= +1L, OR (2) last 2 >= +6L, OR (3) last 1 >= +15L.
// Returns (passed, reason, sumLast3, latestDelta).
func (b *OIDeltaBuffer) EvaluateThreeStrikeOIFilter(
	symbol string,
	lowerStrike, upperStrike, strikeStep float64,
	asOf time.Time,
	direction string,
) (bool, string, int64, int64) {
	const (
		oneLakh     int64 = 100000
		sixLakh     int64 = 600000
		fifteenLakh int64 = 1500000
	)

	bars := b.GetThreeStrikeCompletedDeltas(symbol, lowerStrike, upperStrike, strikeStep, asOf, 3)
	if len(bars) == 0 {
		return false, "no completed 3m 3-Strike OI bars", 0, 0
	}

	latest := bars[len(bars)-1].ChangeInDifference
	var sum3 int64
	for _, bar := range bars {
		sum3 += bar.ChangeInDifference
	}
	dir := strings.ToUpper(strings.TrimSpace(direction))

	if dir == "BEARISH" {
		// Cond 3: Last 1 <= -15L
		if latest <= -fifteenLakh {
			return true, fmt.Sprintf("3-Strike Cond3 Bearish: last=%+d <= -15L (at %s)", latest, bars[len(bars)-1].BarTime.Format("15:04")), sum3, latest
		}
		// Cond 2: Last 2 <= -6L
		if len(bars) >= 2 {
			d1, d2 := bars[len(bars)-2].ChangeInDifference, latest
			if d1 <= -sixLakh && d2 <= -sixLakh {
				return true, fmt.Sprintf("3-Strike Cond2 Bearish: last2=[%+d, %+d] <= -6L", d1, d2), sum3, latest
			}
		}
		// Cond 1: Last 3 all <= -1L
		if len(bars) >= 3 {
			d0, d1, d2 := bars[0].ChangeInDifference, bars[1].ChangeInDifference, bars[2].ChangeInDifference
			if d0 <= -oneLakh && d1 <= -oneLakh && d2 <= -oneLakh {
				return true, fmt.Sprintf("3-Strike Cond1 Bearish: last3=[%+d, %+d, %+d] <= -1L", d0, d1, d2), sum3, latest
			}
		}
		return false, fmt.Sprintf("3-Strike Bearish OI filter not met (bars=%d, latest=%+d, sum3=%+d)", len(bars), latest, sum3), sum3, latest
	}

	if dir == "BULLISH" {
		// Cond 3: Last 1 >= +15L
		if latest >= fifteenLakh {
			return true, fmt.Sprintf("3-Strike Cond3 Bullish: last=%+d >= +15L (at %s)", latest, bars[len(bars)-1].BarTime.Format("15:04")), sum3, latest
		}
		// Cond 2: Last 2 >= +6L
		if len(bars) >= 2 {
			d1, d2 := bars[len(bars)-2].ChangeInDifference, latest
			if d1 >= sixLakh && d2 >= sixLakh {
				return true, fmt.Sprintf("3-Strike Cond2 Bullish: last2=[%+d, %+d] >= +6L", d1, d2), sum3, latest
			}
		}
		// Cond 1: Last 3 all >= +1L
		if len(bars) >= 3 {
			d0, d1, d2 := bars[0].ChangeInDifference, bars[1].ChangeInDifference, bars[2].ChangeInDifference
			if d0 >= oneLakh && d1 >= oneLakh && d2 >= oneLakh {
				return true, fmt.Sprintf("3-Strike Cond1 Bullish: last3=[%+d, %+d, %+d] >= +1L", d0, d1, d2), sum3, latest
			}
		}
		return false, fmt.Sprintf("3-Strike Bullish OI filter not met (bars=%d, latest=%+d, sum3=%+d)", len(bars), latest, sum3), sum3, latest
	}

	return false, fmt.Sprintf("unsupported direction %q", direction), sum3, latest
}
