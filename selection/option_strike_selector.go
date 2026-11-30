package selection

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
	"zerodha-trading/data"
)

// OptionStrikeResult holds the selected strike details for an options trade
type OptionStrikeResult struct {
	IndexSymbol  string  `json:"index_symbol"`
	IndexSpot    float64 `json:"index_spot"`
	BaseStrike   float64 `json:"base_strike"`
	StrikeOffset float64 `json:"strike_offset"`
	OptionType   string  `json:"option_type"` // "PE" for Bullish, "CE" for Bearish
	TargetStrike float64 `json:"target_strike"`
	OptionSymbol string  `json:"option_symbol"`
	Exchange     string  `json:"exchange"` // "NFO" or "BFO"
	ExpiryDate   string  `json:"expiry_date"`
	SelectedLTP  float64 `json:"selected_ltp"`
}

// OptionStrikeSelector selects OTM option strikes (Base +/- offset) for Index options across NFO and BFO
type OptionStrikeSelector struct {
	secMaster *data.SecurityMaster
}

// NewOptionStrikeSelector creates a new OptionStrikeSelector
func NewOptionStrikeSelector(secMaster *data.SecurityMaster) *OptionStrikeSelector {
	return &OptionStrikeSelector{secMaster: secMaster}
}

// GetMonthlyExpiryDate returns the last Thursday of current month, or next month if <= rolloverDays remain
func GetMonthlyExpiryDate(t time.Time, rolloverDays int) time.Time {
	return GetMonthlyExpiryDateForIndex(t, rolloverDays, time.Thursday)
}

// GetMonthlyExpiryDateForIndex returns the last specific weekday of current month (or next month if <= rolloverDays remain)
func GetMonthlyExpiryDateForIndex(t time.Time, rolloverDays int, weekday time.Weekday) time.Time {
	t = t.In(data.ISTLocation)
	if rolloverDays <= 0 {
		rolloverDays = 7
	}

	calcLastWeekday := func(year int, month time.Month) time.Time {
		// Last day of target month
		lastDay := time.Date(year, month+1, 0, 15, 30, 0, 0, data.ISTLocation)
		for lastDay.Weekday() != weekday {
			lastDay = lastDay.AddDate(0, 0, -1)
		}
		return lastDay
	}

	currExpiry := calcLastWeekday(t.Year(), t.Month())
	daysRemaining := int(currExpiry.Sub(t).Hours() / 24)

	// If 7 days or fewer remain before monthly expiry, roll over to next month's expiry!
	if daysRemaining <= rolloverDays {
		nextMonth := t.AddDate(0, 1, 0)
		return calcLastWeekday(nextMonth.Year(), nextMonth.Month())
	}

	return currExpiry
}

// IsLastExpiryOfMonth returns true if t is the last occurrence of weekday in that calendar month
func IsLastExpiryOfMonth(t time.Time, weekday time.Weekday) bool {
	nextWeek := t.AddDate(0, 0, 7)
	return nextWeek.Month() != t.Month()
}

// FormatMonthlyOptionSymbol formats Zerodha monthly option symbol (e.g. NIFTY26AUG24800CE, SENSEX26AUG80000CE)
func FormatMonthlyOptionSymbol(cleanIndex string, expiryDate time.Time, strike float64, optType string) string {
	yearStr := expiryDate.Format("06")
	monthStr := strings.ToUpper(expiryDate.Format("Jan"))
	return fmt.Sprintf("%s%s%s%.0f%s", cleanIndex, yearStr, monthStr, strike, optType)
}

// SelectStrikeByTargetPremium scans candidate strikes and selects the contract nearest to targetPremium
func (s *OptionStrikeSelector) SelectStrikeByTargetPremium(
	indexSymbol string, indexSpot float64, trend string, targetPremium float64,
	expiryType string, rolloverDays int, broker data.BrokerClient,
	candidatePoolSize ...int,
) (*OptionStrikeResult, error) {
	if indexSpot <= 0 {
		return nil, fmt.Errorf("invalid index spot price: %f", indexSpot)
	}

	poolSize := 25
	if len(candidatePoolSize) > 0 && candidatePoolSize[0] > 0 {
		poolSize = candidatePoolSize[0]
	}

	spec, _ := data.ResolveIndexSpec(indexSymbol)
	cleanIndex := spec.CleanPrefix
	optsExchange := spec.OptionsExchange
	strikeStep := spec.StrikeStep
	if strikeStep <= 0 {
		strikeStep = 100.0
	}

	if targetPremium <= 0 {
		targetPremium = spec.DefaultTargetPremium
		if targetPremium <= 0 {
			targetPremium = 100.0
		}
	}

	baseStrike := math.Round(indexSpot/strikeStep) * strikeStep
	var optionType string
	if trend == "BULLISH" {
		optionType = "PE"
	} else if trend == "BEARISH" {
		optionType = "CE"
	} else {
		return nil, fmt.Errorf("cannot select strike for NEUTRAL trend")
	}

	// 1. Primary: Resolve real Zerodha option contracts from SecurityMaster if available
	if s.secMaster != nil {
		contracts, err := s.secMaster.GetIndexOptionChain(context.Background(), spec.Name, optionType, expiryType, rolloverDays)
		if (err != nil || len(contracts) == 0) && strings.ToUpper(expiryType) == "WEEKLY" {
			contracts, err = s.secMaster.GetIndexOptionChain(context.Background(), spec.Name, optionType, "MONTHLY", rolloverDays)
		}
		if err == nil && len(contracts) > 0 {
			var candidates []data.Instrument
			for _, c := range contracts {
				if optionType == "PE" && c.Strike <= baseStrike {
					candidates = append(candidates, c)
				} else if optionType == "CE" && c.Strike >= baseStrike {
					candidates = append(candidates, c)
				}
			}

			// If exact OTM direction yields empty, take all contracts for this expiry
			if len(candidates) == 0 {
				candidates = contracts
			}

			// Sort by distance to baseStrike (ATM outwards)
			sort.Slice(candidates, func(i, j int) bool {
				diffI := math.Abs(candidates[i].Strike - baseStrike)
				diffJ := math.Abs(candidates[j].Strike - baseStrike)
				return diffI < diffJ
			})

			// Pool top candidate strikes
			if len(candidates) > poolSize {
				candidates = candidates[:poolSize]
			}

			// Default contract: 2nd or 3rd candidate
			bestContract := candidates[0]
			if len(candidates) > 2 {
				bestContract = candidates[2]
			}
			bestLTP := 0.0
			if broker == nil {
				bestLTP = targetPremium
			}
			minDiff := 999999.0

			// Query live quotes for candidate contracts if broker is available
			if broker != nil && len(candidates) > 0 {
				quoteSymbols := make([]string, len(candidates))
				for i, c := range candidates {
					quoteSymbols[i] = c.Exchange + ":" + c.TradingSymbol
				}
				quotes, err := broker.GetQuote(quoteSymbols...)
				if err == nil && len(quotes) > 0 {
					for _, c := range candidates {
						key := c.Exchange + ":" + c.TradingSymbol
						if q, ok := quotes[key]; ok {
							price := q.LastPrice
							if price <= 0 && q.OHLC.Close > 0 {
								price = q.OHLC.Close
							}
							if price <= 0 && len(q.Depth.Buy) > 0 && q.Depth.Buy[0].Price > 0 {
								price = q.Depth.Buy[0].Price
							} else if price <= 0 && len(q.Depth.Sell) > 0 && q.Depth.Sell[0].Price > 0 {
								price = q.Depth.Sell[0].Price
							}
							if price > 0 {
								diff := math.Abs(price - targetPremium)
								if diff < minDiff {
									minDiff = diff
									bestContract = c
									bestLTP = price
								}
							}
						}
					}
				}
			}

			if broker != nil && bestLTP <= 0 {
				return nil, fmt.Errorf("unable to fetch live market quote for option strikes of %s (bestLTP=0)", spec.Name)
			}

			cleanSymbol := strings.TrimPrefix(strings.TrimPrefix(bestContract.TradingSymbol, "NFO:"), "BFO:")
			return &OptionStrikeResult{
				IndexSymbol:  spec.Name,
				IndexSpot:    indexSpot,
				BaseStrike:   baseStrike,
				StrikeOffset: math.Abs(bestContract.Strike - baseStrike),
				OptionType:   optionType,
				TargetStrike: bestContract.Strike,
				OptionSymbol: cleanSymbol,
				Exchange:     bestContract.Exchange,
				ExpiryDate:   bestContract.Expiry.Format("2006-01-02"),
				SelectedLTP:  bestLTP,
			}, nil
		}
	}

	// 2. Secondary: Synthetic Fallback (for offline backtests or uninitialized broker dump)
	now := time.Now().In(data.ISTLocation)
	var expiryDate time.Time
	if strings.ToUpper(expiryType) == "MONTHLY" || spec.CleanPrefix == "MIDCPNIFTY" {
		expiryDate = GetMonthlyExpiryDateForIndex(now, rolloverDays, spec.ExpiryWeekday)
	} else {
		// Fallback to weekly expiry
		expiryDate = now
		targetWeekday := spec.ExpiryWeekday
		for expiryDate.Weekday() != targetWeekday {
			expiryDate = expiryDate.AddDate(0, 0, 1)
		}
		if expiryDate.Format("2006-01-02") == now.Format("2006-01-02") && (now.Hour() > 15 || (now.Hour() == 15 && now.Minute() >= 30)) {
			expiryDate = expiryDate.AddDate(0, 0, 7)
		}
	}

	// Generate candidate OTM strikes (Base +/- 1x..poolSize x strikeStep)
	var candidateSymbols []string
	candidateStrikes := make(map[string]float64)

	for multiplier := 1.0; multiplier <= float64(poolSize); multiplier += 1.0 {
		offset := multiplier * strikeStep
		var strike float64
		if optionType == "PE" {
			strike = baseStrike - offset
		} else {
			strike = baseStrike + offset
		}

		var sym string
		if strings.ToUpper(expiryType) == "MONTHLY" || IsLastExpiryOfMonth(expiryDate, spec.ExpiryWeekday) {
			sym = FormatMonthlyOptionSymbol(cleanIndex, expiryDate, strike, optionType)
		} else {
			yearStr := expiryDate.Format("06")
			m := expiryDate.Month()
			monthStr := fmt.Sprintf("%d", m)
			if m == time.October {
				monthStr = "O"
			} else if m == time.November {
				monthStr = "N"
			} else if m == time.December {
				monthStr = "D"
			}
			dayStr := expiryDate.Format("02")
			sym = fmt.Sprintf("%s%s%s%s%.0f%s", cleanIndex, yearStr, monthStr, dayStr, strike, optionType)
		}

		prefixedSym := optsExchange + ":" + sym
		candidateSymbols = append(candidateSymbols, prefixedSym)
		candidateStrikes[prefixedSym] = strike
	}

	// Default fallback: 3rd candidate
	defaultIdx := 2
	if defaultIdx >= len(candidateSymbols) {
		defaultIdx = 0
	}
	bestSymbol := candidateSymbols[defaultIdx]
	bestStrike := candidateStrikes[bestSymbol]
	bestLTP := targetPremium
	minDiff := 999999.0

	// Query live quotes for candidate contracts if broker is provided
	if broker != nil && len(candidateSymbols) > 0 {
		quotes, err := broker.GetQuote(candidateSymbols...)
		if err == nil && len(quotes) > 0 {
			for sym, q := range quotes {
				price := q.LastPrice
				if price <= 0 && q.OHLC.Close > 0 {
					price = q.OHLC.Close
				}
				if price <= 0 && len(q.Depth.Buy) > 0 && q.Depth.Buy[0].Price > 0 {
					price = q.Depth.Buy[0].Price
				} else if price <= 0 && len(q.Depth.Sell) > 0 && q.Depth.Sell[0].Price > 0 {
					price = q.Depth.Sell[0].Price
				}
				if price > 0 {
					diff := math.Abs(price - targetPremium)
					if diff < minDiff {
						minDiff = diff
						bestSymbol = sym
						bestStrike = candidateStrikes[sym]
						bestLTP = price
					}
				}
			}
		}
	}

	cleanSymbol := strings.TrimPrefix(strings.TrimPrefix(bestSymbol, "NFO:"), "BFO:")
	return &OptionStrikeResult{
		IndexSymbol:  spec.Name,
		IndexSpot:    indexSpot,
		BaseStrike:   baseStrike,
		StrikeOffset: math.Abs(bestStrike - baseStrike),
		OptionType:   optionType,
		TargetStrike: bestStrike,
		OptionSymbol: cleanSymbol,
		Exchange:     optsExchange,
		ExpiryDate:   expiryDate.Format("2006-01-02"),
		SelectedLTP:  bestLTP,
	}, nil
}

// SelectOTMStrike calculates target strike and resolves option trading symbol using default target premium
func (s *OptionStrikeSelector) SelectOTMStrike(indexSymbol string, indexSpot float64, trend string) (*OptionStrikeResult, error) {
	return s.SelectStrikeByTargetPremium(indexSymbol, indexSpot, trend, 100.0, "MONTHLY", 7, nil)
}

// SelectATMOrITMStrike selects an ATM or 1-ITM Call/Put contract for option buying.
// strikeMode: "ATM" or "1_ITM" (default "1_ITM").
// rollover0DTE: if true and today is expiry day, skips today's expiry and picks the next available expiry.
func (s *OptionStrikeSelector) SelectATMOrITMStrike(
	indexSymbol string,
	indexSpot float64,
	optionType string,
	strikeMode string,
	expiryType string,
	rolloverDays int,
	rollover0DTE bool,
	broker data.BrokerClient,
) (*OptionStrikeResult, error) {
	if indexSpot <= 0 {
		return nil, fmt.Errorf("invalid index spot price: %f", indexSpot)
	}
	spec, _ := data.ResolveIndexSpec(indexSymbol)
	step := spec.StrikeStep
	if step <= 0 {
		step = 50.0
	}

	atmStrike := math.Round(indexSpot/step) * step
	optType := strings.ToUpper(strings.TrimSpace(optionType))
	if optType != "CE" && optType != "PE" {
		optType = "CE"
	}

	targetStrike := atmStrike
	if strings.ToUpper(strings.TrimSpace(strikeMode)) == "1_ITM" {
		if optType == "CE" {
			targetStrike = atmStrike - step
		} else {
			targetStrike = atmStrike + step
		}
	}

	nowIST := data.NowIST()
	todayStr := nowIST.Format("2006-01-02")
	var expiryDate time.Time
	var optionSymbol string

	if s.secMaster != nil {
		chain, err := s.secMaster.GetIndexOptionChain(context.Background(), spec.Name, optType, expiryType, rolloverDays)
		if err == nil && len(chain) > 0 {
			// Group by expiry and pick nearest valid expiry (skipping today if rollover0DTE)
			var chosenExp time.Time
			for _, inst := range chain {
				if inst.Expiry.IsZero() {
					continue
				}
				expIST := data.NormalizeToIST(inst.Expiry)
				if rollover0DTE && expIST.Format("2006-01-02") == todayStr {
					continue
				}
				if chosenExp.IsZero() || expIST.Before(chosenExp) {
					chosenExp = expIST
				}
			}
			if !chosenExp.IsZero() {
				expiryDate = chosenExp
				bestDiff := 1e9
				chosenStrike := targetStrike
				for _, inst := range chain {
					expIST := data.NormalizeToIST(inst.Expiry)
					if expIST.Format("2006-01-02") != chosenExp.Format("2006-01-02") {
						continue
					}
					d := math.Abs(inst.Strike - targetStrike)
					if d < bestDiff {
						bestDiff = d
						optionSymbol = inst.TradingSymbol
						chosenStrike = inst.Strike
					}
				}
				targetStrike = chosenStrike
			}
		}
	}

	if optionSymbol == "" {
		if expiryDate.IsZero() {
			if strings.ToUpper(expiryType) == "MONTHLY" {
				expiryDate = GetMonthlyExpiryDateForIndex(nowIST, rolloverDays, spec.ExpiryWeekday)
			} else {
				expStr := data.GetUpcomingOptionExpiry(nowIST)
				if parsed, err := time.ParseInLocation("2006-01-02", expStr, data.ISTLocation); err == nil {
					expiryDate = parsed
				} else {
					expiryDate = nowIST
				}
			}
		}
		if strings.ToUpper(expiryType) == "MONTHLY" || IsLastExpiryOfMonth(expiryDate, spec.ExpiryWeekday) {
			optionSymbol = FormatMonthlyOptionSymbol(spec.CleanPrefix, expiryDate, targetStrike, optType)
		} else {
			yearStr := expiryDate.Format("06")
			m := expiryDate.Month()
			monthStr := fmt.Sprintf("%d", m)
			switch m {
			case time.October:
				monthStr = "O"
			case time.November:
				monthStr = "N"
			case time.December:
				monthStr = "D"
			}
			optionSymbol = fmt.Sprintf("%s%s%s%s%.0f%s", spec.CleanPrefix, yearStr, monthStr, expiryDate.Format("02"), targetStrike, optType)
		}
	}

	ltp := 0.0
	if broker != nil && optionSymbol != "" {
		key := spec.OptionsExchange + ":" + optionSymbol
		if quotes, err := broker.GetQuote(key); err == nil {
			if q, ok := quotes[key]; ok {
				if q.LastPrice > 0 {
					ltp = q.LastPrice
				} else if q.OHLC.Close > 0 {
					ltp = q.OHLC.Close
				}
			}
		}
	}

	return &OptionStrikeResult{
		IndexSymbol:  spec.Name,
		IndexSpot:    indexSpot,
		BaseStrike:   atmStrike,
		StrikeOffset: math.Abs(targetStrike - atmStrike),
		OptionType:   optType,
		TargetStrike: targetStrike,
		OptionSymbol: optionSymbol,
		Exchange:     spec.OptionsExchange,
		ExpiryDate:   expiryDate.Format("2006-01-02"),
		SelectedLTP:  ltp,
	}, nil
}
