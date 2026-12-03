package risk

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
	"zerodha-trading/data"
	"zerodha-trading/strategy"

	"go.uber.org/zap"
)

// OptionsPosition holds live options trade properties
type OptionsPosition struct {
	TradeID      int64     `json:"trade_id"`
	OrderID      string    `json:"order_id"`
	SLOrderID    string    `json:"sl_order_id"`
	Symbol       string    `json:"symbol"`
	ExpiryDate   string    `json:"expiry_date"`
	Side         string    `json:"side"`        // "SELL" for option selling
	OptionType   string    `json:"option_type"` // "PE" or "CE"
	Quantity     int       `json:"quantity"`
	EntryPremium float64   `json:"entry_premium"`
	SLPrice           float64   `json:"sl_price"` // 1.5x Entry Premium (50% loss)
	LatestPrice       float64   `json:"latest_price"`
	LowestPrice       float64   `json:"lowest_price"` // Lowest premium reached (profit peak)
	CreatedAt         time.Time `json:"created_at"`
	Expiry            string    `json:"expiry"`
	DisableTrailingSL bool      `json:"disable_trailing_sl"`
}

// OptionsPendingBreakout tracks a pending breakout setup waiting for spot price trigger
type OptionsPendingBreakout struct {
	Pending      bool      `json:"pending"`
	Trend        string    `json:"trend"`         // "BULLISH" or "BEARISH"
	Action       string    `json:"action"`        // "OPEN_INITIAL" or "REVERSAL"
	TriggerPrice float64   `json:"trigger_price"` // Master High + Buffer (Bullish) or Master Low - Buffer (Bearish)
	MasterHigh   float64   `json:"master_high"`
	MasterLow    float64   `json:"master_low"`
	BufferTicks  int       `json:"buffer_ticks"`
	CandleTime   time.Time `json:"candle_time"`
	Multiplier   int       `json:"multiplier"`
}

// GetUpcomingOptionExpiry calculates the next Thursday weekly expiry date in IST
func GetUpcomingOptionExpiry(t time.Time) string {
	return data.GetUpcomingOptionExpiry(t)
}

// OptionsPositionManager handles options trade state, dynamic multipliers, 50% SL, and post-SL reversal guard
type OptionsPositionManager struct {
	mu                      sync.RWMutex
	logger                  *zap.Logger
	db                      *data.Database
	indexSymbol             string
	baseLotSize             int
	maxMultiplier           int
	multiplierOnReversal    bool
	slPct                   float64
	slBufferTicks           int
	masterCandleBufferTicks int
	trailSLEnabled          bool
	trailSLPct              float64
	trailSLBufferTicks      int
	maxTradesPerDay         int
	tradesToday             int
	lastResetDate           string
	multiplier              int
	lastTrend               string
	slStoppedTrend          string
	awaitingReversal        bool
	paperBalance            float64
	activePosition          *OptionsPosition
	pendingBreakout         OptionsPendingBreakout
	isExiting               bool
}

// NewOptionsPositionManager creates a new OptionsPositionManager for default NIFTY 50
func NewOptionsPositionManager(db *data.Database, logger *zap.Logger, baseLotSize, maxMultiplier int, slPct float64, initialBalance float64) *OptionsPositionManager {
	return NewIndexOptionsPositionManager(db, logger, "NIFTY 50", baseLotSize, maxMultiplier, slPct, initialBalance)
}

// NewIndexOptionsPositionManager creates a new OptionsPositionManager for a specific index
func NewIndexOptionsPositionManager(db *data.Database, logger *zap.Logger, indexSymbol string, baseLotSize, maxMultiplier int, slPct float64, initialBalance float64) *OptionsPositionManager {
	if indexSymbol == "" {
		indexSymbol = "NIFTY 50"
	}
	spec, _ := data.ResolveIndexSpec(indexSymbol)
	if baseLotSize <= 0 {
		baseLotSize = spec.BaseLotSize
	}
	return &OptionsPositionManager{
		db:                   db,
		logger:               logger,
		indexSymbol:          spec.Name,
		baseLotSize:          baseLotSize,
		maxMultiplier:        maxMultiplier,
		multiplierOnReversal: true,
		slPct:                slPct,
		slBufferTicks:        2,
		trailSLEnabled:       true,
		trailSLPct:           20.0,
		trailSLBufferTicks:   30,
		maxTradesPerDay:      10,
		tradesToday:          0,
		multiplier:           1,
		lastTrend:            "NEUTRAL",
		slStoppedTrend:       "",
		awaitingReversal:     false,
		paperBalance:         initialBalance,
	}
}

// NewIndexOptionsPositionManagerFromConfig creates a position manager initialized from database OptionsIndexConfig
func NewIndexOptionsPositionManagerFromConfig(db *data.Database, logger *zap.Logger, cfg *data.OptionsIndexConfig, initialBalance float64) *OptionsPositionManager {
	if cfg == nil {
		return NewIndexOptionsPositionManager(db, logger, "NIFTY 50", 65, 4, 50.0, initialBalance)
	}
	spec, _ := data.ResolveIndexSpec(cfg.IndexSymbol)
	baseLot := cfg.BaseLotSize
	if baseLot <= 0 {
		baseLot = spec.BaseLotSize
	}
	maxMult := cfg.MaxMultiplier
	if maxMult <= 0 {
		maxMult = 4
	}
	slPct := cfg.SLPct
	if slPct <= 0 {
		slPct = 50.0
	}
	trailPct := cfg.TrailSLPct
	if trailPct <= 0 {
		trailPct = 20.0
	}
	slBufferTicks := cfg.SLBufferTicks
	if slBufferTicks <= 0 {
		slBufferTicks = 2
	}
	trailSLBufferTicks := cfg.TrailSLBufferTicks
	if trailSLBufferTicks <= 0 {
		trailSLBufferTicks = 30
	}
	maxTrades := cfg.MaxTradesPerDay
	if maxTrades <= 0 {
		maxTrades = 10
	}
	masterBuf := cfg.MasterCandleBufferTicks
	if masterBuf < 0 {
		masterBuf = 0
	}
	return &OptionsPositionManager{
		db:                      db,
		logger:                  logger,
		indexSymbol:             spec.Name,
		baseLotSize:             baseLot,
		maxMultiplier:           maxMult,
		multiplierOnReversal:    cfg.MultiplierOnReversal,
		slPct:                   slPct,
		slBufferTicks:           slBufferTicks,
		masterCandleBufferTicks: masterBuf,
		trailSLEnabled:          cfg.TrailSLEnabled,
		trailSLPct:              trailPct,
		trailSLBufferTicks:      trailSLBufferTicks,
		maxTradesPerDay:         maxTrades,
		tradesToday:             0,
		multiplier:              1,
		lastTrend:               "NEUTRAL",
		slStoppedTrend:          "",
		awaitingReversal:        false,
		paperBalance:            initialBalance,
	}
}

// SetIndexSymbol updates the index symbol for this position manager
func (m *OptionsPositionManager) SetIndexSymbol(sym string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	spec, _ := data.ResolveIndexSpec(sym)
	m.indexSymbol = spec.Name
}

// GetIndexSymbol returns the active index symbol
func (m *OptionsPositionManager) GetIndexSymbol() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.indexSymbol == "" {
		return "NIFTY 50"
	}
	return m.indexSymbol
}

// UpdateConfig dynamically refreshes index configuration parameters from UI / DB settings
func (m *OptionsPositionManager) UpdateConfig(cfg *data.OptionsIndexConfig) {
	if cfg == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	spec, _ := data.ResolveIndexSpec(cfg.IndexSymbol)
	baseLot := cfg.BaseLotSize
	if baseLot <= 0 {
		baseLot = spec.BaseLotSize
	}
	m.baseLotSize = baseLot

	if cfg.MaxMultiplier > 0 {
		m.maxMultiplier = cfg.MaxMultiplier
	}
	m.multiplierOnReversal = cfg.MultiplierOnReversal
	if cfg.SLPct > 0 {
		m.slPct = cfg.SLPct
	}
	if cfg.SLBufferTicks >= 0 {
		m.slBufferTicks = cfg.SLBufferTicks
	}
	if cfg.MasterCandleBufferTicks >= 0 {
		m.masterCandleBufferTicks = cfg.MasterCandleBufferTicks
	}
	m.trailSLEnabled = cfg.TrailSLEnabled
	if cfg.TrailSLPct > 0 {
		m.trailSLPct = cfg.TrailSLPct
	}
	if cfg.TrailSLBufferTicks >= 0 {
		m.trailSLBufferTicks = cfg.TrailSLBufferTicks
	}
	if cfg.MaxTradesPerDay > 0 {
		m.maxTradesPerDay = cfg.MaxTradesPerDay
	}

	m.logger.Info("Options position manager config dynamically updated",
		zap.String("index", spec.Name),
		zap.Int("base_lot_size", m.baseLotSize),
		zap.Int("max_multiplier", m.maxMultiplier),
		zap.Float64("sl_pct", m.slPct),
		zap.Int("sl_buffer_ticks", m.slBufferTicks),
		zap.Int("master_candle_buffer_ticks", m.masterCandleBufferTicks),
		zap.Bool("trail_sl_enabled", m.trailSLEnabled),
		zap.Float64("trail_sl_pct", m.trailSLPct),
		zap.Int("trail_sl_buffer_ticks", m.trailSLBufferTicks),
		zap.Int("max_trades_per_day", m.maxTradesPerDay),
	)
}

func (m *OptionsPositionManager) BaseLotSize() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.baseLotSize
}

func (m *OptionsPositionManager) MaxMultiplier() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.maxMultiplier
}

func (m *OptionsPositionManager) MultiplierOnReversal() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.multiplierOnReversal
}

func (m *OptionsPositionManager) SLPct() float64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.slPct
}

func (m *OptionsPositionManager) SLBufferTicks() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.slBufferTicks
}

func (m *OptionsPositionManager) TrailSLEnabled() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.trailSLEnabled
}

func (m *OptionsPositionManager) TrailSLPct() float64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.trailSLPct
}

func (m *OptionsPositionManager) TrailSLBufferTicks() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.trailSLBufferTicks
}

func (m *OptionsPositionManager) MaxTradesPerDay() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.maxTradesPerDay
}

func (m *OptionsPositionManager) calculateSLPriceLocked(entryPremium float64, side ...string) float64 {
	slPct := m.slPct
	if slPct <= 0 {
		slPct = 50.0
	}
	tradeSide := "SELL"
	if len(side) > 0 && strings.TrimSpace(side[0]) != "" {
		tradeSide = strings.ToUpper(strings.TrimSpace(side[0]))
	} else if m.activePosition != nil && strings.TrimSpace(m.activePosition.Side) != "" {
		tradeSide = strings.ToUpper(strings.TrimSpace(m.activePosition.Side))
	}

	ticks := m.slBufferTicks
	if ticks < 0 {
		ticks = 2
	}
	tickBuffer := float64(ticks) * 0.05

	var sl float64
	if tradeSide == "BUY" {
		sl = entryPremium*(1.0-(slPct/100.0)) - tickBuffer
		if sl < 0.05 {
			sl = 0.05
		}
	} else {
		// SELL (default for option writing)
		sl = entryPremium*(1.0+(slPct/100.0)) + tickBuffer
	}
	return math.Round(sl*100.0) / 100.0
}

// CalculateSLPrice calculates the SL trigger price based on entry premium, direction, and configured slPct + buffer ticks
func (m *OptionsPositionManager) CalculateSLPrice(entryPremium float64, side ...string) float64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.calculateSLPriceLocked(entryPremium, side...)
}

// LoadStateFromDB restores options state from PostgreSQL database
func (m *OptionsPositionManager) LoadStateFromDB(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.db == nil {
		return nil
	}

	indexSym := m.indexSymbol
	if indexSym == "" {
		indexSym = "NIFTY 50"
	}

	spec, _ := data.ResolveIndexSpec(indexSym)
	now := time.Now().In(data.ISTLocation)
	startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, data.ISTLocation)
	if count, err := m.db.GetOptionsTodayTradesCountForIndex(ctx, startOfDay, spec.CleanPrefix); err == nil {
		m.tradesToday = count
	}

	st, err := m.db.GetOptionsBotStateForIndex(ctx, indexSym)
	if err != nil {
		return err
	}

	todayStr := now.Format("2006-01-02")
	isSameDayState := false
	if !st.UpdatedAt.IsZero() {
		isSameDayState = data.NormalizeToIST(st.UpdatedAt).Format("2006-01-02") == todayStr
	}

	if isSameDayState {
		m.multiplier = st.Multiplier
		if m.multiplier <= 0 {
			m.multiplier = 1
		}
		m.lastTrend = st.LastTrend
		m.slStoppedTrend = st.SLStoppedTrend
		m.awaitingReversal = st.AwaitingReversal
	} else {
		m.multiplier = 1
		m.lastTrend = "NEUTRAL"
		m.slStoppedTrend = ""
		m.awaitingReversal = false
	}
	m.lastResetDate = todayStr

	if st.PaperBalance > 0 {
		m.paperBalance = st.PaperBalance
	}

	if st.ActiveOrderID != "" && st.ActiveSymbol != "" {
		createdAt := st.ActiveCreatedAt
		if createdAt.IsZero() {
			createdAt = st.UpdatedAt
		}
		createdAt = data.NormalizeToIST(createdAt)
		now := time.Now().In(data.ISTLocation)
		if createdAt.Format("2006-01-02") != now.Format("2006-01-02") {
			m.logger.Info("Clearing stale yesterday option position on day change",
				zap.String("index", indexSym),
				zap.String("symbol", st.ActiveSymbol),
				zap.Time("created_at", createdAt),
				zap.Time("today", now),
			)
			st.ActiveOrderID = ""
			st.ActiveSymbol = ""
		} else {
			tradeID := st.ActiveTradeID
			if tradeID == 0 && m.db != nil && st.ActiveSymbol != "" {
				if tID, err := m.db.GetLatestOpenTradeID(ctx, st.ActiveSymbol, "OPTIONS_SUPERTREND"); err == nil && tID > 0 {
					tradeID = tID
				}
			}
			expDate := ""
			if tradeID > 0 && m.db != nil {
				if tExp, err := m.db.GetTradeExpiryDate(ctx, tradeID); err == nil && tExp != "" {
					expDate = tExp
				}
			}
			if expDate == "" && st.ActiveSymbol != "" {
				expDate = data.ParseOptionExpiryFromSymbol(st.ActiveSymbol)
			}
			slOrderID := st.ActiveSLOrderID
			if slOrderID == "" && m.db != nil && st.ActiveOrderID != "" {
				// Fallback: recover broker_sl_order_id from positions table
				if bSL, err := m.db.GetBrokerSLOrderID(ctx, st.ActiveOrderID); err == nil && bSL != "" {
					slOrderID = bSL
				}
			}
			m.activePosition = &OptionsPosition{
				TradeID:      tradeID,
				OrderID:      st.ActiveOrderID,
				SLOrderID:    slOrderID,
				Symbol:       st.ActiveSymbol,
				ExpiryDate:   expDate,
				Expiry:       expDate,
				Side:         st.ActiveSide,
				Quantity:     st.ActiveQty,
				EntryPremium: st.EntryPremium,
				SLPrice:           st.SLPrice,
				LatestPrice:       st.EntryPremium,
				LowestPrice:       st.EntryPremium,
				CreatedAt:         createdAt,
				DisableTrailingSL: st.DisableTrailingSL,
			}
		}
	}

	// Backup Recovery: If state was empty or missing, check today's LIVE trades in database
	if m.activePosition == nil && m.db != nil {
		spec, _ := data.ResolveIndexSpec(indexSym)
		if tID, sym, qty, entryPrem, entryTime, expDate, err := m.db.GetActiveOptionsTradeForIndex(ctx, spec.CleanPrefix); err == nil && tID > 0 {
			optType := "CE"
			if strings.Contains(sym, "PE") {
				optType = "PE"
			}
			if expDate == "" {
				expDate = data.ParseOptionExpiryFromSymbol(sym)
			}
			m.activePosition = &OptionsPosition{
				TradeID:      tID,
				OrderID:      fmt.Sprintf("PAPER-%d", entryTime.UnixNano()),
				Symbol:       sym,
				ExpiryDate:   expDate,
				Expiry:       expDate,
				Side:         "SELL",
				OptionType:   optType,
				Quantity:     qty,
				EntryPremium: entryPrem,
				SLPrice:      m.calculateSLPriceLocked(entryPrem),
				LatestPrice:  entryPrem,
				LowestPrice:  entryPrem,
				CreatedAt:    entryTime,
			}

			m.logger.Info("Recovered active option position from trades table on startup",
				zap.String("index", indexSym),
				zap.String("symbol", sym),
				zap.Int64("trade_id", tID),
			)
		}
	}

	if m.activePosition != nil {
		if strings.Contains(m.activePosition.Symbol, "PE") {
			m.lastTrend = "BULLISH"
			m.activePosition.OptionType = "PE"
		} else if strings.Contains(m.activePosition.Symbol, "CE") {
			m.lastTrend = "BEARISH"
			m.activePosition.OptionType = "CE"
		}
	}

	return nil
}

// SaveStateFromDB persists current options state to PostgreSQL database
func (m *OptionsPositionManager) SaveStateFromDB(ctx context.Context) error {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.db == nil {
		return nil
	}

	indexSym := m.indexSymbol
	if indexSym == "" {
		indexSym = "NIFTY 50"
	}

	st := &data.OptionsBotState{
		IndexSymbol:      indexSym,
		Multiplier:       m.multiplier,
		LastTrend:        m.lastTrend,
		SLStoppedTrend:   m.slStoppedTrend,
		AwaitingReversal: m.awaitingReversal,
		PaperBalance:     m.paperBalance,
	}

	if m.activePosition != nil {
		st.ActiveTradeID = m.activePosition.TradeID
		st.ActiveOrderID = m.activePosition.OrderID
		st.ActiveSLOrderID = m.activePosition.SLOrderID
		st.ActiveSymbol = m.activePosition.Symbol
		st.ActiveSide = m.activePosition.Side
		st.ActiveQty = m.activePosition.Quantity
		st.EntryPremium = m.activePosition.EntryPremium
		st.SLPrice = m.activePosition.SLPrice
		st.ActiveCreatedAt = m.activePosition.CreatedAt
		st.DisableTrailingSL = m.activePosition.DisableTrailingSL
	}

	return m.db.SaveOptionsBotStateForIndex(ctx, st)
}

// SaveState persists current options state to PostgreSQL database
func (m *OptionsPositionManager) SaveState(ctx context.Context) error {
	return m.SaveStateFromDB(ctx)
}

// LoadState restores state from PostgreSQL database or initialized state
func (m *OptionsPositionManager) LoadState(ctx context.Context) error {
	return m.LoadStateFromDB(ctx)
}

// TryBeginExit attempts to atomically claim the right to execute an exit (SL hit, reversal, or EOD square-off).
// Returns true if the caller was granted exit rights, or false if an exit is already in-progress.
func (m *OptionsPositionManager) TryBeginExit() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.isExiting || m.activePosition == nil {
		return false
	}
	m.isExiting = true
	return true
}

// EndExit releases the exit lock (e.g., if exit order failed or after position is closed)
func (m *OptionsPositionManager) EndExit() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.isExiting = false
}

// isActivePositionReversalLocked reports whether trend opposes the currently active option position.
// Caller must hold m.mu.
func (m *OptionsPositionManager) isActivePositionReversalLocked(trend string) bool {
	if m.activePosition == nil {
		return false
	}
	activeType := m.activePosition.OptionType
	if activeType == "" {
		if strings.Contains(m.activePosition.Symbol, "PE") {
			activeType = "PE"
		} else if strings.Contains(m.activePosition.Symbol, "CE") {
			activeType = "CE"
		}
	}
	if activeType == "PE" && trend == "BEARISH" {
		return true
	}
	if activeType == "CE" && trend == "BULLISH" {
		return true
	}
	if m.lastTrend != "NEUTRAL" && m.lastTrend != "" && trend != m.lastTrend {
		return true
	}
	return false
}

// EvaluateSignal evaluates a 5m candle close trend signal and determines trade actions
// Returns action: "OPEN_INITIAL", "REVERSAL", "REVERSAL_EXIT_ONLY", "IGNORE", "NONE"
func (m *OptionsPositionManager) EvaluateSignal(trend string) (string, int) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if trend == "NEUTRAL" {
		return "NONE", 0
	}

	// 1. Check daily trades limit for this options index.
	// If an opposing active position is still open when the cap is reached, allow squaring it off
	// on a genuine trend reversal without opening a new trade ("REVERSAL_EXIT_ONLY").
	if m.maxTradesPerDay > 0 && m.tradesToday >= m.maxTradesPerDay {
		if m.isActivePositionReversalLocked(trend) {
			m.logger.Info("Options max trades per day reached - squaring off opposing position on trend reversal without new entry",
				zap.String("index", m.indexSymbol),
				zap.String("old_trend", m.lastTrend),
				zap.String("new_trend", trend),
				zap.Int("trades_today", m.tradesToday),
				zap.Int("max_trades_per_day", m.maxTradesPerDay),
			)
			return "REVERSAL_EXIT_ONLY", 0
		}
		m.logger.Warn("Options max trades per day reached for index - trade skipped",
			zap.String("index", m.indexSymbol),
			zap.Int("trades_today", m.tradesToday),
			zap.Int("max_trades_per_day", m.maxTradesPerDay),
		)
		return "IGNORE", 0
	}

	// 2. Post-SL Reversal Guard: If stopped out by SL, block re-entry until a genuine opposite trend reversal occurs
	if m.awaitingReversal {
		// Only an explicit opposite trend clears the guard:
		// If stopped on BEARISH, we strictly require BULLISH.
		// If stopped on BULLISH, we strictly require BEARISH.
		isOpposite := (m.slStoppedTrend == "BEARISH" && trend == "BULLISH") ||
			(m.slStoppedTrend == "BULLISH" && trend == "BEARISH")
		if !isOpposite {
			m.logger.Info("Post-SL Reversal Guard Active: waiting for complete opposite trend",
				zap.String("current_trend", trend),
				zap.String("sl_stopped_trend", m.slStoppedTrend),
			)
			return "IGNORE", 0
		}
		// Trend has reversed to genuine opposite direction! Clear post-SL guard and enter opposite trade
		m.logger.Info("Trend complete reversal detected post-SL! Clearing cooldown guard.",
			zap.String("old_trend", m.slStoppedTrend),
			zap.String("new_trend", trend),
		)
		m.awaitingReversal = false
		m.slStoppedTrend = ""
		m.lastTrend = trend
		m.multiplier = 1
		qty := m.baseLotSize * 1
		return "OPEN_INITIAL", qty
	}

	// 3. Initial Entry: No active position
	if m.activePosition == nil {
		qty := m.baseLotSize * m.multiplier
		return "OPEN_INITIAL", qty
	}

	// 4. Trend Reversal: Active position exists and trend flips opposite (e.g. BULLISH -> BEARISH)
	if m.isActivePositionReversalLocked(trend) {
		nextMultiplier := m.multiplier
		if m.multiplierOnReversal && nextMultiplier < m.maxMultiplier {
			nextMultiplier++
		} else if !m.multiplierOnReversal {
			nextMultiplier = 1
		}
		m.logger.Info("Trend Reversal Evaluated",
			zap.String("old_trend", m.lastTrend),
			zap.String("new_trend", trend),
			zap.Int("next_multiplier", nextMultiplier),
			zap.Bool("multiplier_on_reversal", m.multiplierOnReversal),
		)
		qty := m.baseLotSize * nextMultiplier
		return "REVERSAL", qty
	}

	return "NONE", 0
}

// SetMaxTradesPerDay updates the daily maximum trades limit for this options manager
func (m *OptionsPositionManager) SetMaxTradesPerDay(maxTrades int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if maxTrades > 0 {
		m.maxTradesPerDay = maxTrades
	}
}

// GetTradesToday returns the number of trades taken today
func (m *OptionsPositionManager) GetTradesToday() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.tradesToday
}

func (m *OptionsPositionManager) resetDailyStateLocked(todayStr string) {
	m.multiplier = 1
	m.lastTrend = "NEUTRAL"
	m.awaitingReversal = false
	m.slStoppedTrend = ""
	m.tradesToday = 0
	m.pendingBreakout = OptionsPendingBreakout{}
	m.lastResetDate = todayStr
}

// ResetDailyState resets position manager state (lastTrend to NEUTRAL, multiplier to 1, tradesToday to 0) on a new trading day
func (m *OptionsPositionManager) ResetDailyState() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.resetDailyStateLocked(time.Now().In(data.ISTLocation).Format("2006-01-02"))
}

// ResetDailyStateIfNewDay resets daily counters only if now (in IST) is on a different calendar day than lastResetDate.
// Same-day pod restarts preserve tradesToday, awaitingReversal, slStoppedTrend, lastTrend, and multiplier.
func (m *OptionsPositionManager) ResetDailyStateIfNewDay(now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	todayStr := now.In(data.ISTLocation).Format("2006-01-02")
	if m.lastResetDate == todayStr {
		return false
	}
	if m.activePosition != nil {
		m.lastResetDate = todayStr
		return false
	}
	m.resetDailyStateLocked(todayStr)
	return true
}

// ResetDailyMultiplier resets lot multiplier back to 1 on a new trading day
func (m *OptionsPositionManager) ResetDailyMultiplier() {
	m.ResetDailyState()
}

// OnTradeOpened registers a new open options position and creates a LIVE trade row in database
func (m *OptionsPositionManager) OnTradeOpened(orderID, symbol, optionType string, qty int, entryPremium float64, opts ...interface{}) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.tradesToday++
	if m.lastResetDate == "" {
		m.lastResetDate = time.Now().In(data.ISTLocation).Format("2006-01-02")
	}

	createdTime := time.Now()
	expiryDate := ""

	for _, opt := range opts {
		switch v := opt.(type) {
		case string:
			expiryDate = v
		case time.Time:
			if !v.IsZero() {
				createdTime = v
			}
		}
	}

	if expiryDate == "" {
		expiryDate = GetUpcomingOptionExpiry(createdTime)
	}

	// Derive trend from optionType or symbol ("PE" -> "BULLISH", "CE" -> "BEARISH")
	newTrend := "NEUTRAL"
	cleanType := strings.ToUpper(optionType)
	cleanSym := strings.ToUpper(symbol)
	if strings.Contains(cleanType, "PE") || strings.Contains(cleanSym, "PE") {
		newTrend = "BULLISH"
	} else if strings.Contains(cleanType, "CE") || strings.Contains(cleanSym, "CE") {
		newTrend = "BEARISH"
	}

	if newTrend != "NEUTRAL" {
		if m.lastTrend != "NEUTRAL" && newTrend != m.lastTrend {
			if m.multiplierOnReversal && m.multiplier < m.maxMultiplier {
				m.multiplier++
			} else if !m.multiplierOnReversal {
				m.multiplier = 1
			}
		}
		m.lastTrend = newTrend
	}

	if m.awaitingReversal {
		m.awaitingReversal = false
		m.slStoppedTrend = ""
		m.multiplier = 1
	}

	// Calculate SL (Entry Premium * (1 + slPct/100) for Option Sellers)
	slPrice := m.calculateSLPriceLocked(entryPremium)

	var tradeID int64
	if m.db != nil {
		ctx := context.Background()
		tID, err := m.db.CreateLiveTrade(ctx, symbol, "SELL", qty, entryPremium, createdTime, expiryDate, "OPTIONS_SUPERTREND")
		if err == nil {
			tradeID = tID
		}
	}

	m.activePosition = &OptionsPosition{
		TradeID:      tradeID,
		OrderID:      orderID,
		Symbol:       symbol,
		ExpiryDate:   expiryDate,
		Side:         "SELL",
		OptionType:   optionType,
		Quantity:     qty,
		EntryPremium: entryPremium,
		SLPrice:      slPrice,
		LatestPrice:  entryPremium,
		LowestPrice:  entryPremium,
		CreatedAt:    createdTime,
		Expiry:       expiryDate,
	}

	m.logger.Info("Options Trade Registered",
		zap.Int64("trade_id", tradeID),
		zap.String("order_id", orderID),
		zap.String("symbol", symbol),
		zap.Int("qty", qty),
		zap.Float64("entry_premium", entryPremium),
		zap.Float64("sl_price", slPrice),
		zap.String("expiry", m.activePosition.Expiry),
		zap.Time("created_at", createdTime),
	)
}

// SetSLOrderID records the broker-side SL order ID for active options position
func (m *OptionsPositionManager) SetSLOrderID(slOrderID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.activePosition != nil {
		m.activePosition.SLOrderID = slOrderID
	}
}

// UpdateLTP dynamically updates the current price (LTP) of the active options position
func (m *OptionsPositionManager) UpdateLTP(ltp float64) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.activePosition != nil && ltp > 0 {
		m.activePosition.LatestPrice = ltp
		if ltp < m.activePosition.LowestPrice || m.activePosition.LowestPrice == 0 {
			m.activePosition.LowestPrice = ltp
		}
	}
}

// FetchRealLTPFromBroker queries Zerodha API directly via GetQuote for the active option symbol's real market LTP
func (m *OptionsPositionManager) FetchRealLTPFromBroker(broker data.BrokerClient) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.activePosition == nil || broker == nil {
		return false
	}

	sym := m.activePosition.Symbol
	var strike float64
	var optType string
	if len(sym) >= 2 {
		optType = sym[len(sym)-2:]
	}
	var numStr string
	for _, ch := range sym {
		if ch >= '0' && ch <= '9' {
			numStr += string(ch)
		}
	}
	if len(numStr) > 0 {
		fmt.Sscanf(numStr, "%f", &strike)
	}

	keysToTry := []string{"NFO:" + sym}
	if strike > 0 && (optType == "PE" || optType == "CE") {
		keysToTry = append(keysToTry,
			fmt.Sprintf("NFO:NIFTY26806%.0f%s", strike, optType),
			fmt.Sprintf("NFO:NIFTY26AUG%.0f%s", strike, optType),
			fmt.Sprintf("NFO:NIFTY26813%.0f%s", strike, optType),
		)
	}

	quotes, err := broker.GetQuote(keysToTry...)
	if err == nil && len(quotes) > 0 {
		for _, key := range keysToTry {
			if q, ok := quotes[key]; ok && q.LastPrice > 0 {
				m.activePosition.LatestPrice = q.LastPrice
				if q.LastPrice < m.activePosition.LowestPrice || m.activePosition.LowestPrice == 0 {
					m.activePosition.LowestPrice = q.LastPrice
				}
				return true
			}
		}
	}
	return false
}

// TrailSLWithOptionSuperTrend evaluates option trailing SL on 5m candle close using SuperTrend on the option price chart.
// It computes SuperTrend on optionCandles, calculates candidate SL using bufferTicks above all SuperTrends (for SELL)
// or below all SuperTrends (for BUY).
// If the trade moves in our favour (candidateSL tighter than current SL), SL ratchets down (for SELL) or up (for BUY).
// If the move is adverse or flat, SL remains strictly constant (never loosens).
func (m *OptionsPositionManager) TrailSLWithOptionSuperTrend(
	optionCandles []data.Candle,
	bufferTicks int,
	stEngine *strategy.SuperTrendOptionsEngine,
) (float64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.activePosition == nil || stEngine == nil || len(optionCandles) == 0 {
		return 0, false
	}

	if m.activePosition.DisableTrailingSL {
		m.logger.Info("[TRAILING SL] Auto trailing SL is disabled for this active option trade; preserving current SL",
			zap.String("symbol", m.activePosition.Symbol),
			zap.Float64("current_sl", m.activePosition.SLPrice),
		)
		return m.activePosition.SLPrice, false
	}

	if bufferTicks <= 0 {
		if m.trailSLBufferTicks > 0 {
			bufferTicks = m.trailSLBufferTicks
		} else {
			bufferTicks = 30
		}
	}
	bufferOffset := float64(bufferTicks) * 0.05

	// Update latest price from last candle close
	lastCandle := optionCandles[len(optionCandles)-1]
	m.activePosition.LatestPrice = lastCandle.Close
	if lastCandle.Close < m.activePosition.LowestPrice || m.activePosition.LowestPrice == 0 {
		m.activePosition.LowestPrice = lastCandle.Close
	}

	envelope := stEngine.GetSuperTrendEnvelope(optionCandles)
	if !envelope.Valid {
		m.logger.Warn("[TRAILING SL] Insufficient option candles for SuperTrend trailing; keeping current SL",
			zap.String("symbol", m.activePosition.Symbol),
			zap.Int("candles_count", len(optionCandles)),
			zap.Float64("current_sl", m.activePosition.SLPrice),
		)
		return m.activePosition.SLPrice, false
	}

	var candidateSL float64
	isShort := strings.ToUpper(m.activePosition.Side) == "SELL"

	if isShort {
		// For SELL (Short PE / Short CE):
		// Profit is made when option premium falls.
		// SL is placed ABOVE all SuperTrends by bufferTicks (₹0.05 per tick):
		// candidateSL = HighestST + (bufferTicks * 0.05)
		candidateSL = math.Round((envelope.HighestST+bufferOffset)*100.0) / 100.0

		// Safety Invariant: Non-Inversion Ceiling Guard
		// For option sellers, Stop-Loss must strictly sit ABOVE current market price by at least 2 ticks (₹0.10).
		// If candidateSL <= current market price, it is invalid and rejected (preserves existing SL).
		minValidSL := math.Round((math.Max(lastCandle.Close, m.activePosition.LatestPrice)+0.10)*100.0) / 100.0
		if candidateSL <= minValidSL {
			m.logger.Warn("[TRAILING SL] Candidate SL inverted or below current market price; keeping current SL",
				zap.String("symbol", m.activePosition.Symbol),
				zap.Float64("candle_close", lastCandle.Close),
				zap.Float64("latest_price", m.activePosition.LatestPrice),
				zap.Float64("candidate_sl", candidateSL),
				zap.Float64("min_valid_sl", minValidSL),
				zap.Float64("current_sl", m.activePosition.SLPrice),
			)
			return m.activePosition.SLPrice, false
		}

		// Monotonic Trailing Guard with Minimum Step Threshold (prevents micro-modifications exhausting exchange 25-mod cap):
		minRatchetStep := math.Max(1.0, math.Round(m.activePosition.EntryPremium*0.005*100.0)/100.0)
		if m.activePosition.SLPrice-candidateSL >= minRatchetStep {
			oldSL := m.activePosition.SLPrice
			m.activePosition.SLPrice = candidateSL
			m.logger.Info("[OPTION SL TRAILED] Ratcheted SL down using Option Price Chart SuperTrend",
				zap.String("symbol", m.activePosition.Symbol),
				zap.Float64("candle_close", lastCandle.Close),
				zap.Float64("highest_st", envelope.HighestST),
				zap.Float64("st1", envelope.ST1Value),
				zap.Float64("st2", envelope.ST2Value),
				zap.Float64("st3", envelope.ST3Value),
				zap.Int("buffer_ticks", bufferTicks),
				zap.Float64("buffer_offset", bufferOffset),
				zap.Float64("old_sl", oldSL),
				zap.Float64("new_sl", candidateSL),
			)
			return candidateSL, true
		}
	} else {
		// For BUY (Long PE / Long CE):
		// Profit is made when option premium rises.
		// SL is placed BELOW all SuperTrends by bufferTicks (₹0.05 per tick):
		// candidateSL = LowestST - (bufferTicks * 0.05)
		candidateSL = math.Round((envelope.LowestST-bufferOffset)*100.0) / 100.0
		if candidateSL < 0.05 {
			candidateSL = 0.05
		}

		// Safety Invariant: Non-Inversion Floor Guard
		// For option buyers, Stop-Loss must strictly sit BELOW current market price by at least 2 ticks (₹0.10).
		maxValidSL := math.Round((math.Min(lastCandle.Close, m.activePosition.LatestPrice)-0.10)*100.0) / 100.0
		if candidateSL >= maxValidSL {
			m.logger.Warn("[TRAILING SL] Candidate SL inverted or above current market price; keeping current SL",
				zap.String("symbol", m.activePosition.Symbol),
				zap.Float64("candle_close", lastCandle.Close),
				zap.Float64("latest_price", m.activePosition.LatestPrice),
				zap.Float64("candidate_sl", candidateSL),
				zap.Float64("max_valid_sl", maxValidSL),
				zap.Float64("current_sl", m.activePosition.SLPrice),
			)
			return m.activePosition.SLPrice, false
		}

		// Monotonic Trailing Guard with Minimum Step Threshold (prevents micro-modifications exhausting exchange 25-mod cap):
		minRatchetStep := math.Max(1.0, math.Round(m.activePosition.EntryPremium*0.005*100.0)/100.0)
		if candidateSL-m.activePosition.SLPrice >= minRatchetStep {
			oldSL := m.activePosition.SLPrice
			m.activePosition.SLPrice = candidateSL
			m.logger.Info("[OPTION SL TRAILED] Ratcheted SL up using Option Price Chart SuperTrend",
				zap.String("symbol", m.activePosition.Symbol),
				zap.Float64("candle_close", lastCandle.Close),
				zap.Float64("lowest_st", envelope.LowestST),
				zap.Int("buffer_ticks", bufferTicks),
				zap.Float64("buffer_offset", bufferOffset),
				zap.Float64("old_sl", oldSL),
				zap.Float64("new_sl", candidateSL),
			)
			return candidateSL, true
		}
	}

	// Adverse move or flat: SL remains constant!
	return m.activePosition.SLPrice, false
}

// CheckTickEvaluates options 1-second WebSocket ticks for 50% SL hit
// Returns true if SL is breached
func (m *OptionsPositionManager) CheckTick(optionLTP float64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.activePosition == nil {
		return false
	}

	m.activePosition.LatestPrice = optionLTP
	if optionLTP < m.activePosition.LowestPrice || m.activePosition.LowestPrice == 0 {
		m.activePosition.LowestPrice = optionLTP
	}

	// 50% Premium SL breach check (Since we are SELLING options, price rising >= SLPrice is a loss!)
	if optionLTP >= m.activePosition.SLPrice {
		m.logger.Warn("50% Options Premium Stop-Loss BREACHED!",
			zap.String("symbol", m.activePosition.Symbol),
			zap.Float64("entry", m.activePosition.EntryPremium),
			zap.Float64("ltp", optionLTP),
			zap.Float64("sl", m.activePosition.SLPrice),
		)
		return true
	}

	return false
}

// OnSLHit handles Stop-Loss execution cleanup: resets multiplier to 1 & activates reversal guard
func (m *OptionsPositionManager) OnSLHit(exitPremium float64) float64 {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.activePosition == nil {
		return 0
	}

	// PnL for Option Selling = (EntryPremium - ExitPremium) * Quantity
	pnl := (m.activePosition.EntryPremium - exitPremium) * float64(m.activePosition.Quantity)
	m.paperBalance += pnl

	// Check if this was a Dynamic Trailed SL or the Original Hard SL cap
	origSLPrice := m.calculateSLPriceLocked(m.activePosition.EntryPremium)
	statusText := fmt.Sprintf("%.0f%% SL HIT", m.slPct)
	if m.activePosition.SLPrice < origSLPrice-0.05 {
		if pnl >= 0 {
			statusText = "TRAILING SL (PROFIT)"
		} else {
			statusText = "TRAILING SL HIT"
		}
	}

	tradeID := m.activePosition.TradeID
	if tradeID == 0 && m.db != nil && m.activePosition.Symbol != "" {
		if tID, err := m.db.GetLatestOpenTradeID(context.Background(), m.activePosition.Symbol, "OPTIONS_SUPERTREND"); err == nil && tID > 0 {
			tradeID = tID
		}
	}

	if m.db != nil && tradeID > 0 {
		ctx := context.Background()
		_ = m.db.CloseLiveTrade(ctx, tradeID, exitPremium, time.Now(), pnl, statusText)
	}

	m.logger.Info("Options SL Exited",
		zap.Int64("trade_id", tradeID),
		zap.String("symbol", m.activePosition.Symbol),
		zap.Float64("pnl", pnl),
		zap.String("status", statusText),
		zap.Int("reset_multiplier", 1),
	)

	// Reset multiplier to 1 and require a complete opposite trend reversal before re-entering
	m.multiplier = 1
	stoppedTrend := m.lastTrend
	if m.activePosition != nil {
		if strings.Contains(m.activePosition.Symbol, "CE") || m.activePosition.OptionType == "CE" {
			stoppedTrend = "BEARISH"
		} else if strings.Contains(m.activePosition.Symbol, "PE") || m.activePosition.OptionType == "PE" {
			stoppedTrend = "BULLISH"
		}
	}
	m.slStoppedTrend = stoppedTrend
	m.lastTrend = stoppedTrend
	m.awaitingReversal = true
	m.isExiting = false
	m.activePosition = nil

	return pnl
}

// OnTradeClosed handles normal profit exit or reversal squareoff
func (m *OptionsPositionManager) OnTradeClosed(exitPremium float64, statusText ...string) float64 {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.activePosition == nil {
		return 0
	}

	pnl := (m.activePosition.EntryPremium - exitPremium) * float64(m.activePosition.Quantity)
	m.paperBalance += pnl

	stText := "PROFIT EXIT"
	if len(statusText) > 0 && statusText[0] != "" {
		stText = statusText[0]
	}

	tradeID := m.activePosition.TradeID
	if tradeID == 0 && m.db != nil && m.activePosition.Symbol != "" {
		if tID, err := m.db.GetLatestOpenTradeID(context.Background(), m.activePosition.Symbol, "OPTIONS_SUPERTREND"); err == nil && tID > 0 {
			tradeID = tID
		}
	}

	if m.db != nil && tradeID > 0 {
		ctx := context.Background()
		_ = m.db.CloseLiveTrade(ctx, tradeID, exitPremium, time.Now(), pnl, stText)
	}

	m.logger.Info("Options Trade Closed",
		zap.Int64("trade_id", tradeID),
		zap.String("symbol", m.activePosition.Symbol),
		zap.Float64("pnl", pnl),
		zap.String("status", stText),
	)

	m.isExiting = false
	m.activePosition = nil
	return pnl
}

// OnManualExternalExit handles external manual squareoff of an option trade.
// It clears the active position and arms the awaitingReversal guard with the current trend
// to strictly suppress any new trades in the same trend until confirmed opposite reversal.
func (m *OptionsPositionManager) OnManualExternalExit(exitPremium float64, trend string) float64 {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.activePosition == nil {
		return 0
	}

	pnl := (m.activePosition.EntryPremium - exitPremium) * float64(m.activePosition.Quantity)
	m.paperBalance += pnl

	tradeID := m.activePosition.TradeID
	if tradeID == 0 && m.db != nil && m.activePosition.Symbol != "" {
		if tID, err := m.db.GetLatestOpenTradeID(context.Background(), m.activePosition.Symbol, "OPTIONS_SUPERTREND"); err == nil && tID > 0 {
			tradeID = tID
		}
	}

	if m.db != nil && tradeID > 0 {
		ctx := context.Background()
		_ = m.db.CloseLiveTrade(ctx, tradeID, exitPremium, time.Now(), pnl, "MANUAL_EXTERNAL_EXIT")
	}

	stoppedTrend := trend
	if stoppedTrend == "" || stoppedTrend == "NEUTRAL" {
		stoppedTrend = m.lastTrend
	}
	if stoppedTrend == "" && m.activePosition != nil {
		if strings.Contains(m.activePosition.Symbol, "CE") || m.activePosition.OptionType == "CE" {
			stoppedTrend = "BEARISH"
		} else if strings.Contains(m.activePosition.Symbol, "PE") || m.activePosition.OptionType == "PE" {
			stoppedTrend = "BULLISH"
		}
	}

	m.slStoppedTrend = stoppedTrend
	m.lastTrend = stoppedTrend
	m.awaitingReversal = true
	m.pendingBreakout = OptionsPendingBreakout{}
	m.isExiting = false
	m.activePosition = nil

	m.logger.Info("Options Trade Manually Closed Externally - Armed reversal guard to prevent new trades until opposite trend reversal",
		zap.Int64("trade_id", tradeID),
		zap.String("stopped_trend", stoppedTrend),
		zap.Float64("pnl", pnl),
		zap.String("status", "MANUAL_EXTERNAL_EXIT"),
	)

	return pnl
}

// GetStatus returns thread-safe options manager status snapshot
func (m *OptionsPositionManager) GetStatus() map[string]interface{} {
	m.mu.RLock()
	defer m.mu.RUnlock()

	res := map[string]interface{}{
		"multiplier":                 m.multiplier,
		"base_lot_size":              m.baseLotSize,
		"last_trend":                 m.lastTrend,
		"sl_stopped_trend":           m.slStoppedTrend,
		"awaiting_reversal":          m.awaitingReversal,
		"paper_balance":              m.paperBalance,
		"trades_today":               m.tradesToday,
		"max_trades_per_day":         m.maxTradesPerDay,
		"sl_pct":                     m.slPct,
		"sl_buffer_ticks":            m.slBufferTicks,
		"master_candle_buffer_ticks": m.masterCandleBufferTicks,
		"trail_sl_enabled":           m.trailSLEnabled,
		"trail_sl_pct":               m.trailSLPct,
		"trail_sl_buffer_ticks":      m.trailSLBufferTicks,
		"has_active_trade":           m.activePosition != nil,
		"is_pending_breakout":        m.pendingBreakout.Pending,
	}

	if m.pendingBreakout.Pending {
		res["breakout_trend"] = m.pendingBreakout.Trend
		res["breakout_action"] = m.pendingBreakout.Action
		res["breakout_trigger_price"] = m.pendingBreakout.TriggerPrice
		res["master_candle_high"] = m.pendingBreakout.MasterHigh
		res["master_candle_low"] = m.pendingBreakout.MasterLow
		res["master_candle_buffer_ticks"] = m.pendingBreakout.BufferTicks
		res["master_candle_time"] = m.pendingBreakout.CandleTime.Format("15:04:05")
		res["breakout_multiplier"] = m.pendingBreakout.Multiplier
	}

	if m.activePosition != nil {
		pnl := (m.activePosition.EntryPremium - m.activePosition.LatestPrice) * float64(m.activePosition.Quantity)
		res["active_symbol"] = m.activePosition.Symbol
		res["active_side"] = m.activePosition.Side
		res["active_qty"] = m.activePosition.Quantity
		res["entry_premium"] = m.activePosition.EntryPremium
		res["latest_price"] = m.activePosition.LatestPrice
		res["sl_price"] = m.activePosition.SLPrice
		res["unrealized_pnl"] = fmt.Sprintf("%.2f", pnl)
		res["expiry_date"] = m.activePosition.ExpiryDate
		res["order_id"] = m.activePosition.OrderID
		res["sl_order_id"] = m.activePosition.SLOrderID
		res["disable_trailing_sl"] = m.activePosition.DisableTrailingSL
	}

	return res
}

// SetDisableTrailingSL sets whether auto trailing SL is disabled for the active trade
func (m *OptionsPositionManager) SetDisableTrailingSL(disabled bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.activePosition != nil {
		m.activePosition.DisableTrailingSL = disabled
	}
}

// IsTrailingSLDisabled returns true if trailing SL is disabled for the active trade
func (m *OptionsPositionManager) IsTrailingSLDisabled() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.activePosition != nil {
		return m.activePosition.DisableTrailingSL
	}
	return false
}

// SetActiveSLPrice directly updates the active position's SL price (e.g. from manual Kite SL modification)
func (m *OptionsPositionManager) SetActiveSLPrice(slPrice float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.activePosition != nil && slPrice > 0 {
		m.activePosition.SLPrice = slPrice
	}
}

// calculateBreakoutTrigger computes trigger price with tick buffer applied
func calculateBreakoutTrigger(trend string, masterHigh, masterLow float64, bufferTicks int) float64 {
	if bufferTicks < 0 {
		bufferTicks = 0
	}
	buf := float64(bufferTicks) * 0.05
	if trend == "BULLISH" {
		return math.Round((masterHigh+buf)*100.0) / 100.0
	}
	return math.Round((masterLow-buf)*100.0) / 100.0
}

// SetPendingBreakout arms the Master Candle breakout trigger
func (m *OptionsPositionManager) SetPendingBreakout(trend, action string, master data.Candle, bufferTicks, multiplier int) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.maxTradesPerDay > 0 && m.tradesToday >= m.maxTradesPerDay {
		m.pendingBreakout = OptionsPendingBreakout{}
		return
	}
	if trend != "BULLISH" && trend != "BEARISH" {
		return
	}
	if m.baseLotSize <= 0 {
		m.baseLotSize = 65
	}
	if bufferTicks < 0 {
		bufferTicks = m.masterCandleBufferTicks
	}
	// Guard: If caller passed total quantity (e.g. 20, 65, 130) instead of a lot multiplier (1..5),
	// normalize by baseLotSize so multiplier is always the clean lot count
	if m.baseLotSize > 0 && multiplier >= m.baseLotSize && multiplier%m.baseLotSize == 0 {
		multiplier = multiplier / m.baseLotSize
	}
	if multiplier <= 0 {
		multiplier = m.multiplier
	}
	if multiplier <= 0 {
		multiplier = 1
	}
	if m.maxMultiplier > 0 && multiplier > m.maxMultiplier {
		multiplier = m.maxMultiplier
	}

	trigger := calculateBreakoutTrigger(trend, master.High, master.Low, bufferTicks)
	m.pendingBreakout = OptionsPendingBreakout{
		Pending:      true,
		Trend:        trend,
		Action:       action,
		TriggerPrice: trigger,
		MasterHigh:   master.High,
		MasterLow:    master.Low,
		BufferTicks:  bufferTicks,
		CandleTime:   master.Time,
		Multiplier:   multiplier,
	}
	m.logger.Info("Options Pending Breakout Armed",
		zap.String("index", m.indexSymbol),
		zap.String("trend", trend),
		zap.String("action", action),
		zap.Float64("trigger_price", trigger),
		zap.Float64("master_high", master.High),
		zap.Float64("master_low", master.Low),
		zap.Int("buffer_ticks", bufferTicks),
		zap.Time("master_time", master.Time),
		zap.Int("multiplier", multiplier),
	)
}

// UpdateMasterCandle ratchets the Master Candle to a newly closed candle if breakout was not yet triggered
func (m *OptionsPositionManager) UpdateMasterCandle(newMaster data.Candle, bufferTicks int) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.pendingBreakout.Pending {
		return
	}
	if bufferTicks < 0 {
		bufferTicks = m.masterCandleBufferTicks
	}
	oldTrigger := m.pendingBreakout.TriggerPrice
	newTrigger := calculateBreakoutTrigger(m.pendingBreakout.Trend, newMaster.High, newMaster.Low, bufferTicks)
	m.pendingBreakout.TriggerPrice = newTrigger
	m.pendingBreakout.MasterHigh = newMaster.High
	m.pendingBreakout.MasterLow = newMaster.Low
	m.pendingBreakout.BufferTicks = bufferTicks
	m.pendingBreakout.CandleTime = newMaster.Time

	m.logger.Info("Options Master Candle Ratcheted",
		zap.String("index", m.indexSymbol),
		zap.String("trend", m.pendingBreakout.Trend),
		zap.Float64("old_trigger", oldTrigger),
		zap.Float64("new_trigger", newTrigger),
		zap.Float64("new_master_high", newMaster.High),
		zap.Float64("new_master_low", newMaster.Low),
		zap.Int("buffer_ticks", bufferTicks),
		zap.Time("new_master_time", newMaster.Time),
	)
}

// CheckBreakout checks if live index spot LTP breaches the pending Master Candle trigger
func (m *OptionsPositionManager) CheckBreakout(spotLTP float64) (triggered bool, action string, qty int) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.pendingBreakout.Pending || spotLTP <= 0 {
		return false, "NONE", 0
	}

	isBreakout := false
	if m.pendingBreakout.Trend == "BULLISH" && spotLTP >= m.pendingBreakout.TriggerPrice {
		isBreakout = true
	} else if m.pendingBreakout.Trend == "BEARISH" && spotLTP <= m.pendingBreakout.TriggerPrice {
		isBreakout = true
	}

	if !isBreakout {
		return false, "NONE", 0
	}

	act := m.pendingBreakout.Action
	mult := m.pendingBreakout.Multiplier
	if mult <= 0 {
		mult = 1
	}
	if m.maxMultiplier > 0 && mult > m.maxMultiplier {
		mult = m.maxMultiplier
	}
	lotQty := m.baseLotSize * mult

	m.logger.Info("Options Master Candle Breakout Triggered!",
		zap.String("index", m.indexSymbol),
		zap.String("trend", m.pendingBreakout.Trend),
		zap.Float64("spot_ltp", spotLTP),
		zap.Float64("trigger_price", m.pendingBreakout.TriggerPrice),
		zap.Float64("master_high", m.pendingBreakout.MasterHigh),
		zap.Float64("master_low", m.pendingBreakout.MasterLow),
		zap.Int("buffer_ticks", m.pendingBreakout.BufferTicks),
		zap.String("action", act),
		zap.Int("qty", lotQty),
	)

	// Reset pending breakout on trigger
	m.pendingBreakout = OptionsPendingBreakout{}

	return true, act, lotQty
}

// CancelPendingBreakout cancels any pending breakout
func (m *OptionsPositionManager) CancelPendingBreakout(reason string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pendingBreakout.Pending {
		m.logger.Info("Options Pending Breakout Cancelled",
			zap.String("index", m.indexSymbol),
			zap.String("reason", reason),
		)
		m.pendingBreakout = OptionsPendingBreakout{}
	}
}

// HasPendingBreakout reports if there is an armed breakout waiting
func (m *OptionsPositionManager) HasPendingBreakout() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.pendingBreakout.Pending
}

// GetPendingBreakout returns a copy of pending breakout details
func (m *OptionsPositionManager) GetPendingBreakout() OptionsPendingBreakout {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.pendingBreakout
}

// IsAwaitingReversal reports whether the post-SL reversal guard is active
func (m *OptionsPositionManager) IsAwaitingReversal() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.awaitingReversal
}

// GetMultiplier returns the current trade lot multiplier
func (m *OptionsPositionManager) GetMultiplier() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.multiplier <= 0 {
		return 1
	}
	return m.multiplier
}

// MasterCandleBufferTicks returns the configured master candle buffer ticks
func (m *OptionsPositionManager) MasterCandleBufferTicks() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.masterCandleBufferTicks
}

// SetMasterCandleBufferTicks updates the master candle buffer ticks
func (m *OptionsPositionManager) SetMasterCandleBufferTicks(ticks int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ticks < 0 {
		ticks = 0
	}
	m.masterCandleBufferTicks = ticks
}

// GetActivePosition returns a copy of the active options position if present
func (m *OptionsPositionManager) GetActivePosition() *OptionsPosition {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.activePosition == nil {
		return nil
	}
	cpy := *m.activePosition
	return &cpy
}

// ClearActivePosition forces in-memory active position reset and truncates DB state
func (m *OptionsPositionManager) ClearActivePosition(ctx context.Context) {
	m.mu.Lock()
	m.activePosition = nil
	m.pendingBreakout = OptionsPendingBreakout{}
	m.mu.Unlock()

	if m.db != nil {
		_, _ = m.db.WithContext(ctx).ExecContext(ctx, "TRUNCATE options_bot_state")
	}
}
