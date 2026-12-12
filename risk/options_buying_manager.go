package risk

import (
	"fmt"
	"math"
	"sync"
	"time"

	"zerodha-trading/data"
	"zerodha-trading/scanner"
)

// OptionsBuyingConfig configures risk management, ±30-pt Spot SL, ₹1000 Max Loss, and Gann Square-of-9 candle-close trailing.
type OptionsBuyingConfig struct {
	IndexSymbol       string
	BaseLotSize       int
	SpotSLPoints      float64 // Default 30.0 index points from EntrySpot
	MaxOptionSLPct    float64 // Worst-case option premium SL safety cap (e.g. 30%)
	MaxLossPerTrade   float64 // Max loss per trade in INR (default 1500.0)
	GannTargetLevel   int     // Full profit booking at Gann level k (1-indexed; 0 = trail only)
	GannPartialPct    float64 // Partial booking % at Gann Level 1 (e.g. 50.0)
	TimeStopMinutes   int     // Exit flat/negative trade after N minutes (0 = disabled)
	MaxTradesPerDay   int
	AutoSquareOffTime string // e.g. "15:15:00"
}

// OptionsBuyingPosition tracks an open option-buying position with spot & Gann level state.
type OptionsBuyingPosition struct {
	TradeID          int64                     `json:"trade_id"`
	OrderID          string                    `json:"order_id"`
	SLOrderID        string                    `json:"sl_order_id"`
	IndexSymbol      string                    `json:"index_symbol"`
	OptionSymbol     string                    `json:"option_symbol"`
	Exchange         string                    `json:"exchange"`
	ExpiryDate       string                    `json:"expiry_date"`
	OptionType       string                    `json:"option_type"` // "CE" or "PE"
	SetupName        string                    `json:"setup_name"`
	Quantity         int                       `json:"quantity"`
	RemainingQty     int                       `json:"remaining_qty"`
	LotSize          int                       `json:"lot_size"`
	EntryPremium     float64                   `json:"entry_premium"`
	LatestPremium    float64                   `json:"latest_premium"`
	HighestPremium   float64                   `json:"highest_premium"`
	OptionSL         float64                   `json:"option_sl"`
	EntrySpot        float64                   `json:"entry_spot"`
	LatestSpot       float64                   `json:"latest_spot"`
	SpotSL           float64                   `json:"spot_sl"`
	GannLevels       []scanner.GannLevelTarget `json:"gann_levels"`
	HighestGannIdx   int                       `json:"highest_gann_idx"` // -1 = none touched yet
	GannPremSnapshot []float64                 `json:"gann_prem_snapshot"`
	PartialBooked    bool                      `json:"partial_booked"`
	ExitFailed       bool                      `json:"exit_failed"`
	CreatedAt        time.Time                 `json:"created_at"`
}

// OptionsBuyingManager manages option-buying positions, ±25-pt Spot SL, and Gann level trailing.
type OptionsBuyingManager struct {
	mu             sync.RWMutex
	cfg            OptionsBuyingConfig
	activePosition *OptionsBuyingPosition
	tradesToday    int
	dailyPnL       float64
	paperBalance   float64
	currentDay     string
}

// NewOptionsBuyingManager creates a new OptionsBuyingManager.
func NewOptionsBuyingManager(cfg OptionsBuyingConfig, initialBalance float64) *OptionsBuyingManager {
	if cfg.SpotSLPoints <= 0 {
		cfg.SpotSLPoints = 30.0
	}
	if cfg.MaxOptionSLPct <= 0 {
		cfg.MaxOptionSLPct = 30.0
	}
	if cfg.MaxLossPerTrade <= 0 {
		cfg.MaxLossPerTrade = 1500.0
	}
	if cfg.MaxTradesPerDay <= 0 {
		cfg.MaxTradesPerDay = 4
	}
	if cfg.AutoSquareOffTime == "" {
		cfg.AutoSquareOffTime = "15:15:00"
	}
	if initialBalance <= 0 {
		initialBalance = 1000000.0
	}
	return &OptionsBuyingManager{
		cfg:          cfg,
		paperBalance: initialBalance,
	}
}

// UpdateConfig updates risk parameters safely.
func (m *OptionsBuyingManager) UpdateConfig(cfg OptionsBuyingConfig) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cfg.SpotSLPoints > 0 {
		m.cfg.SpotSLPoints = cfg.SpotSLPoints
	}
	if cfg.MaxOptionSLPct > 0 {
		m.cfg.MaxOptionSLPct = cfg.MaxOptionSLPct
	}
	if cfg.MaxLossPerTrade > 0 {
		m.cfg.MaxLossPerTrade = cfg.MaxLossPerTrade
	}
	if cfg.GannTargetLevel >= 0 {
		m.cfg.GannTargetLevel = cfg.GannTargetLevel
	}
	if cfg.GannPartialPct >= 0 {
		m.cfg.GannPartialPct = cfg.GannPartialPct
	}
	if cfg.TimeStopMinutes >= 0 {
		m.cfg.TimeStopMinutes = cfg.TimeStopMinutes
	}
	if cfg.MaxTradesPerDay > 0 {
		m.cfg.MaxTradesPerDay = cfg.MaxTradesPerDay
	}
	if cfg.AutoSquareOffTime != "" {
		m.cfg.AutoSquareOffTime = cfg.AutoSquareOffTime
	}
	if cfg.BaseLotSize > 0 {
		m.cfg.BaseLotSize = cfg.BaseLotSize
	}
}

// ResetDailyState resets daily counters when no position is open.
func (m *OptionsBuyingManager) ResetDailyState(dayStr string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.currentDay = dayStr
	m.tradesToday = 0
	m.dailyPnL = 0
}

// ResetDailyStateIfNewDay resets daily counters only if dayStr differs from currentDay and no position is active.
func (m *OptionsBuyingManager) ResetDailyStateIfNewDay(dayStr string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.currentDay == dayStr {
		return false
	}
	if m.activePosition != nil {
		m.currentDay = dayStr
		return false
	}
	m.currentDay = dayStr
	m.tradesToday = 0
	m.dailyPnL = 0
	return true
}

// RecoverFromDB restores today's trade count and any active OPTIONS_OI_BREAKOUT position on startup/pod restart.
func (m *OptionsBuyingManager) RecoverFromDB(dayStr string, tradesToday int, active *OptionsBuyingPosition) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.currentDay = dayStr
	if tradesToday > m.tradesToday {
		m.tradesToday = tradesToday
	}
	if active != nil && m.activePosition == nil {
		if active.SpotSL == 0 && active.EntrySpot > 0 {
			if active.OptionType == "CE" {
				active.SpotSL = active.EntrySpot - m.cfg.SpotSLPoints
			} else {
				active.SpotSL = active.EntrySpot + m.cfg.SpotSLPoints
			}
		}
		if active.OptionSL == 0 && active.EntryPremium > 0 {
			optSL := roundOptionTick(math.Max(0.05, active.EntryPremium*(1.0-m.cfg.MaxOptionSLPct/100.0)))
			if m.cfg.MaxLossPerTrade > 0 && active.Quantity > 0 {
				mlSL := roundOptionTick(math.Max(0.05, active.EntryPremium-(m.cfg.MaxLossPerTrade/float64(active.Quantity))))
				if mlSL > optSL {
					optSL = mlSL
				}
			}
			active.OptionSL = optSL
		}
		if active.LatestPremium == 0 {
			active.LatestPremium = active.EntryPremium
		}
		if active.HighestPremium == 0 {
			active.HighestPremium = active.EntryPremium
		}
		if active.RemainingQty == 0 {
			active.RemainingQty = active.Quantity
		}
		if len(active.GannLevels) == 0 && active.EntrySpot > 0 {
			gannResp := scanner.CalculateGannLevelsWithCount(m.cfg.IndexSymbol, "custom", active.EntrySpot, active.EntrySpot, 10)
			if active.OptionType == "CE" {
				active.GannLevels = gannResp.BuyTargets
			} else {
				active.GannLevels = gannResp.SellTargets
			}
			active.HighestGannIdx = -1
			active.GannPremSnapshot = make([]float64, len(active.GannLevels))
		}
		m.activePosition = active
	}
}

// SetSLOrderID stores the broker-side protective SL order ID on the active position.
func (m *OptionsBuyingManager) SetSLOrderID(slOrderID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.activePosition != nil {
		m.activePosition.SLOrderID = slOrderID
	}
}

// MarkExitFailed marks/unmarks whether exit order placement exhausted all retries.
func (m *OptionsBuyingManager) MarkExitFailed(failed bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.activePosition != nil {
		m.activePosition.ExitFailed = failed
	}
}

// CanOpenNewTrade checks daily trade limits and whether a position is already open.
func (m *OptionsBuyingManager) CanOpenNewTrade() (bool, string) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.activePosition != nil {
		return false, "active position already open"
	}
	if m.tradesToday >= m.cfg.MaxTradesPerDay {
		return false, fmt.Sprintf("max trades per day (%d) reached", m.cfg.MaxTradesPerDay)
	}
	return true, ""
}

// OpenPosition initializes a new option-buying position with ±25-pt Spot SL and Gann Square-of-9 targets.
func (m *OptionsBuyingManager) OpenPosition(
	orderID, optionSymbol, exchange, expiryDate, optionType, setupName string,
	qty, lotSize int, entryPremium, entrySpot float64, now time.Time,
) *OptionsBuyingPosition {
	m.mu.Lock()
	defer m.mu.Unlock()

	nowIST := data.NormalizeToIST(now)
	m.currentDay = nowIST.Format("2006-01-02")

	var spotSL float64
	if optionType == "CE" {
		spotSL = entrySpot - m.cfg.SpotSLPoints
	} else {
		spotSL = entrySpot + m.cfg.SpotSLPoints
	}

	optionSL := roundOptionTick(math.Max(0.05, entryPremium*(1.0-m.cfg.MaxOptionSLPct/100.0)))
	if m.cfg.MaxLossPerTrade > 0 && qty > 0 {
		maxLossSL := roundOptionTick(math.Max(0.05, entryPremium-(m.cfg.MaxLossPerTrade/float64(qty))))
		if maxLossSL > optionSL {
			optionSL = maxLossSL
		}
	}

	gannResp := scanner.CalculateGannLevelsWithCount(m.cfg.IndexSymbol, "custom", entrySpot, entrySpot, 10)
	var targets []scanner.GannLevelTarget
	if optionType == "CE" {
		targets = gannResp.BuyTargets
	} else {
		targets = gannResp.SellTargets
	}

	pos := &OptionsBuyingPosition{
		OrderID:          orderID,
		IndexSymbol:      m.cfg.IndexSymbol,
		OptionSymbol:     optionSymbol,
		Exchange:         exchange,
		ExpiryDate:       expiryDate,
		OptionType:       optionType,
		SetupName:        setupName,
		Quantity:         qty,
		RemainingQty:     qty,
		LotSize:          lotSize,
		EntryPremium:     entryPremium,
		LatestPremium:    entryPremium,
		HighestPremium:   entryPremium,
		OptionSL:         optionSL,
		EntrySpot:        entrySpot,
		LatestSpot:       entrySpot,
		SpotSL:           spotSL,
		GannLevels:       targets,
		HighestGannIdx:   -1,
		GannPremSnapshot: make([]float64, len(targets)),
		CreatedAt:        nowIST,
	}
	m.activePosition = pos
	m.tradesToday++
	return pos
}

// GetActivePosition returns a copy of the active position, or nil.
func (m *OptionsBuyingManager) GetActivePosition() *OptionsBuyingPosition {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.activePosition == nil {
		return nil
	}
	cp := *m.activePosition
	return &cp
}

// GetStats returns (tradesToday, dailyPnL, paperBalance).
func (m *OptionsBuyingManager) GetStats() (int, float64, float64) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.tradesToday, m.dailyPnL, m.paperBalance
}

// ClosePosition clears the active position and records realized PnL.
func (m *OptionsBuyingManager) ClosePosition(exitPremium float64) float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.activePosition == nil {
		return 0
	}
	pnl := (exitPremium - m.activePosition.EntryPremium) * float64(m.activePosition.RemainingQty)
	m.dailyPnL += pnl
	m.paperBalance += pnl
	m.activePosition = nil
	return pnl
}

// EvaluateTick checks Spot SL, Option SL, Gann Square-of-9 level touches/trailing, Time-Stop, and EOD square-off.
// Returns (action, qtyToExit, reason).
func (m *OptionsBuyingManager) EvaluateTick(spotPrice, optionPremium float64, now time.Time) (string, int, string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	pos := m.activePosition
	if pos == nil {
		return "NONE", 0, ""
	}

	nowIST := data.NormalizeToIST(now)
	if spotPrice > 0 {
		pos.LatestSpot = spotPrice
	}
	if optionPremium > 0 {
		pos.LatestPremium = optionPremium
		if optionPremium > pos.HighestPremium {
			pos.HighestPremium = optionPremium
		}
	}

	// 1. Hard EOD Square-off
	sqSec := data.ParseTimeToSeconds(m.cfg.AutoSquareOffTime)
	nowSec := nowIST.Hour()*3600 + nowIST.Minute()*60 + nowIST.Second()
	if nowSec >= sqSec {
		return "EXIT_EOD", pos.RemainingQty, fmt.Sprintf("EOD square-off at %s", nowIST.Format("15:04:05"))
	}

	// 2. Spot SL Check
	if pos.LatestSpot > 0 {
		if pos.OptionType == "CE" && pos.LatestSpot <= pos.SpotSL {
			return "EXIT_SPOT_SL", pos.RemainingQty, fmt.Sprintf("CE Spot SL hit (spot %.2f <= %.2f)", pos.LatestSpot, pos.SpotSL)
		}
		if pos.OptionType == "PE" && pos.LatestSpot >= pos.SpotSL {
			return "EXIT_SPOT_SL", pos.RemainingQty, fmt.Sprintf("PE Spot SL hit (spot %.2f >= %.2f)", pos.LatestSpot, pos.SpotSL)
		}
	}

	// 3. Option Premium SL Check (₹1,000 Max Loss / % safety cap)
	if pos.LatestPremium > 0 && pos.LatestPremium <= pos.OptionSL {
		return "EXIT_OPTION_SL", pos.RemainingQty, fmt.Sprintf("Option SL hit (prem %.2f <= %.2f)", pos.LatestPremium, pos.OptionSL)
	}

	// 4. Time-Stop if trade hasn't reached Gann Level 1 and is flat/negative after TimeStopMinutes
	if m.cfg.TimeStopMinutes > 0 && pos.HighestGannIdx < 0 {
		heldMin := nowIST.Sub(pos.CreatedAt).Minutes()
		if heldMin >= float64(m.cfg.TimeStopMinutes) && pos.LatestPremium <= pos.EntryPremium*1.05 {
			return "EXIT_TIME_STOP", pos.RemainingQty, fmt.Sprintf("Time-stop after %.0fm (<5%% gain)", heldMin)
		}
	}

	return "NONE", 0, ""
}

// EvaluateOn1mCandleClose trails SpotSL & OptionSL by Gann Square-of-9 levels ONLY when a 1m spot candle
// closes above a Gann level (for CE) or closes below a Gann level (for PE), moving SL to the previous Gann level.
func (m *OptionsBuyingManager) EvaluateOn1mCandleClose(spotCandle *data.Candle, optionPremium float64) (string, int, string) {
	if spotCandle == nil || spotCandle.Close <= 0 {
		return "NONE", 0, ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	pos := m.activePosition
	if pos == nil || len(pos.GannLevels) == 0 {
		return "NONE", 0, ""
	}
	pos.LatestSpot = spotCandle.Close
	if optionPremium > 0 {
		pos.LatestPremium = optionPremium
		if optionPremium > pos.HighestPremium {
			pos.HighestPremium = optionPremium
		}
	}

	for idx := pos.HighestGannIdx + 1; idx < len(pos.GannLevels); idx++ {
		lvl := pos.GannLevels[idx]
		closedBeyond := false
		if pos.OptionType == "CE" && spotCandle.Close > lvl.Price {
			closedBeyond = true
		} else if pos.OptionType == "PE" && spotCandle.Close < lvl.Price {
			closedBeyond = true
		}
		if !closedBeyond {
			break
		}

		pos.HighestGannIdx = idx
		if idx < len(pos.GannPremSnapshot) {
			pos.GannPremSnapshot[idx] = pos.LatestPremium
		}

		if m.cfg.GannTargetLevel > 0 && (idx+1) >= m.cfg.GannTargetLevel {
			return "EXIT_GANN_TARGET", pos.RemainingQty, fmt.Sprintf("Gann %s (%.2f) candle-close target reached", lvl.Label, lvl.Price)
		}

		if idx == 0 {
			// Level 1 (~12-15 pts): record snapshot only; keep ±30-pt SpotSL to avoid premature breakeven whipsaws
			continue
		}

		if idx == 1 {
			if pos.OptionType == "CE" && pos.EntrySpot > pos.SpotSL {
				pos.SpotSL = pos.EntrySpot
			} else if pos.OptionType == "PE" && pos.EntrySpot < pos.SpotSL {
				pos.SpotSL = pos.EntrySpot
			}
			if pos.EntryPremium > pos.OptionSL && pos.EntryPremium < pos.LatestPremium {
				pos.OptionSL = roundOptionTick(pos.EntryPremium)
			}
			if !pos.PartialBooked && m.cfg.GannPartialPct > 0 && pos.LotSize > 0 && pos.RemainingQty >= pos.LotSize*2 {
				lots := pos.RemainingQty / pos.LotSize
				bookLots := int(math.Floor(float64(lots) * (m.cfg.GannPartialPct / 100.0)))
				if bookLots >= 1 && bookLots < lots {
					bookQty := bookLots * pos.LotSize
					pos.PartialBooked = true
					pos.RemainingQty -= bookQty
					pnl := (pos.LatestPremium - pos.EntryPremium) * float64(bookQty)
					m.dailyPnL += pnl
					m.paperBalance += pnl
					return "PARTIAL_BOOK_GANN", bookQty, fmt.Sprintf("Gann %s (%.2f) close partial book %d qty; SL->BE", lvl.Label, lvl.Price, bookQty)
				}
			}
			return "TRAIL_GANN", 0, fmt.Sprintf("Gann %s (%.2f) candle close; SpotSL->%.2f (Entry BE) OptSL->%.2f", lvl.Label, lvl.Price, pos.SpotSL, pos.OptionSL)
		}

		prevLvl := pos.GannLevels[idx-1]
		if pos.OptionType == "CE" && prevLvl.Price > pos.SpotSL {
			pos.SpotSL = prevLvl.Price
		} else if pos.OptionType == "PE" && prevLvl.Price < pos.SpotSL {
			pos.SpotSL = prevLvl.Price
		}
		prevPrem := pos.GannPremSnapshot[idx-1]
		if prevPrem > pos.OptionSL && prevPrem < pos.LatestPremium {
			pos.OptionSL = roundOptionTick(prevPrem)
		}
		return "TRAIL_GANN", 0, fmt.Sprintf("Gann %s (%.2f) candle close; SpotSL->%.2f (%s) OptSL->%.2f", lvl.Label, lvl.Price, pos.SpotSL, prevLvl.Label, pos.OptionSL)
	}

	return "NONE", 0, ""
}

func roundOptionTick(p float64) float64 {
	return math.Round(p*20.0) / 20.0
}
