package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	kiteconnect "github.com/zerodha/gokiteconnect/v4"
	"github.com/zerodha/gokiteconnect/v4/models"
	"go.uber.org/zap"

	"zerodha-trading/auth"
	"zerodha-trading/config"
	"zerodha-trading/data"
	"zerodha-trading/execution"
	"zerodha-trading/monitoring"
	"zerodha-trading/risk"
	"zerodha-trading/scanner"
	"zerodha-trading/selection"
	"zerodha-trading/strategy"
)

//go:embed index.html
var dashboardHTML []byte

//go:embed branding/vridhi_logo.jpg
var vridhiLogoBytes []byte

//go:embed branding/vridhi_favicon.jpg
var vridhiFaviconBytes []byte

//go:embed branding/vridhi_mobile_logo.jpg
var vridhiMobileLogoBytes []byte

//go:embed login.html
var loginHTML []byte

// applySystemConfigsToSettings overrides runtime configuration fields from persistent database system configs
func applySystemConfigsToSettings(cfg *config.Settings, sysConfigs map[string]map[string]string, logger *monitoring.Logger) {
	if sysConfigs == nil || cfg == nil {
		return
	}

	// 1. EQUITY_STRATEGY
	if eq, ok := sysConfigs["EQUITY_STRATEGY"]; ok {
		if val, exists := eq["active_strategies"]; exists && val != "" {
			cfg.ActiveStrategies = val
		}
		if val, exists := eq["enable_live_trading"]; exists {
			cfg.LiveTrading = strings.ToLower(val) == "true"
		}
		if val, exists := eq["risk_per_trade_inr"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.RiskPerTrade = v
				cfg.MaxCapitalPerTrade = v
			}
		}
		if val, exists := eq["capital_inr"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.InitialCapital = v
			}
		}
		if val, exists := eq["max_open_positions"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v > 0 {
				cfg.MaxOpenPositions = v
			}
		}
		if val, exists := eq["max_daily_loss_amount"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil {
				cfg.MaxDailyLossAmount = v
			}
		}
		if val, exists := eq["max_trades_per_day"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v > 0 {
				cfg.MaxTradesPerDay = v
			}
		}
		if val, exists := eq["max_holding_time_min"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v > 0 {
				cfg.MaxHoldingTimeMin = v
			}
		}
		if val, exists := eq["max_order_retries"]; exists {
			if v, err := strconv.Atoi(val); err == nil {
				cfg.MaxOrderRetries = config.ClampOrderRetries(v)
			}
		}
		if val, exists := eq["max_loss_streaks"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v > 0 {
				cfg.MaxLossStreaks = v
			}
		}
		if val, exists := eq["default_order_type"]; exists && val != "" {
			cfg.DefaultOrderType = strings.ToUpper(val)
		}
		if val, exists := eq["limit_buffer_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v >= 0 {
				cfg.LimitBufferPct = v
			}
		}
		if val, exists := eq["entry_limit_mode"]; exists && val != "" {
			cfg.EntryLimitMode = strings.ToUpper(strings.TrimSpace(val))
		}
		if val, exists := eq["entry_limit_anchor"]; exists && val != "" {
			cfg.EntryLimitAnchor = strings.ToUpper(strings.TrimSpace(val))
		}
		if val, exists := eq["entry_limit_offset_ticks"]; exists {
			if v, err := strconv.Atoi(val); err == nil {
				cfg.EntryLimitOffsetTicks = v
			}
		}
		if val, exists := eq["entry_limit_max_chase_ticks"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v >= 0 {
				cfg.EntryLimitMaxChaseTicks = v
			}
		}
		if val, exists := eq["entry_limit_timeout_sec"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v > 0 {
				cfg.EntryLimitTimeoutSec = v
			}
		}
		if val, exists := eq["entry_cancel_on_next_candle"]; exists {
			cfg.EntryCancelOnNextCandle = strings.ToLower(val) == "true"
		}
		if val, exists := eq["risk_reward_type"]; exists && val != "" {
			cfg.RiskRewardType = strings.ToUpper(val)
		}
		if val, exists := eq["risk_reward_ratio"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.RiskRewardRatio = v
			}
		}
		if val, exists := eq["sl_buffer_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil {
				cfg.SLBufferPct = v
				cfg.VBSLBufferPct = v
			}
		}
		if val, exists := eq["lv_sl_buffer_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil {
				cfg.SLBufferPct = v
			}
		}
		if val, exists := eq["lv_candle_timeframe"]; exists && val != "" {
			cfg.LVCandleTimeframe = data.NormalizeCandleTimeframe(val)
		}
		if val, exists := eq["lv_trade_end_time"]; exists && val != "" {
			cfg.LVTradeEndTime = data.NormalizeTimeHHMMSS(val)
		}
		if val, exists := eq["lv_min_candles_to_ignore"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v >= 0 {
				cfg.LVMinCandlesToIgnore = v
			}
		}
		if val, exists := eq["lv_use_broker_sl"]; exists {
			cfg.LVUseBrokerSL = strings.ToLower(val) == "true"
		}
		if val, exists := eq["vb_candle_timeframe"]; exists && val != "" {
			cfg.VBCandleTimeframe = data.NormalizeCandleTimeframe(val)
		}
		if val, exists := eq["vb_trade_end_time"]; exists && val != "" {
			cfg.VBTradeEndTime = data.NormalizeTimeHHMMSS(val)
		}
		if val, exists := eq["vb_min_candles_to_ignore"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v >= 0 {
				cfg.VBMinCandlesToIgnore = v
			}
		}
		if val, exists := eq["vb_sl_buffer_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil {
				cfg.VBSLBufferPct = v
			}
		}
		if val, exists := eq["vb_use_broker_sl"]; exists {
			cfg.VBUseBrokerSL = strings.ToLower(val) == "true"
		}
		if val, exists := eq["vb_sector_max_buy_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil {
				cfg.SectorMaxBuyPct = v
			}
		}
		if val, exists := eq["vb_sector_max_sell_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil {
				cfg.SectorMaxSellPct = v
			}
		}
		if val, exists := eq["vb_stock_max_buy_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil {
				cfg.StockMaxBuyPct = v
			}
		}
		if val, exists := eq["vb_stock_max_sell_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil {
				cfg.StockMaxSellPct = v
			}
		}
		if val, exists := eq["vb_master_max_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.VBMasterMaxPct = v
			}
		}
		if val, exists := eq["vb_sl_min_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.VBSLMinPct = v
			}
		} else if val, exists := eq["vb_confirm_min_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.VBSLMinPct = v
			}
		}
		if val, exists := eq["vb_sl_max_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.VBSLMaxPct = v
			}
		} else if val, exists := eq["vb_confirm_max_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.VBSLMaxPct = v
			}
		}
		if val, exists := eq["vb_master_max_wick_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.VBMasterMaxWickPct = v
			}
		}
		if val, exists := eq["vb_min_gap_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v >= 0 {
				cfg.VBMinGapPct = v
			}
		}
		if val, exists := eq["vb_stock_max_day_change_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.VBStockMaxDayChangePct = v
			}
		}
		if val, exists := eq["fb_gap_up_min_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v >= 0 {
				cfg.FBGapUpMinPct = v
			}
		}
		if val, exists := eq["fb_gap_up_max_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.FBGapUpMaxPct = v
			}
		}
		if val, exists := eq["fb_gap_down_min_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v >= 0 {
				cfg.FBGapDownMinPct = v
			}
		}
		if val, exists := eq["fb_gap_down_max_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.FBGapDownMaxPct = v
			}
		}
		if val, exists := eq["fb_max_confirmation_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.FBMaxConfirmationPct = v
			}
		}
		if val, exists := eq["fb_master_max_wick_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.FBMasterMaxWickPct = v
			}
		}
		if val, exists := eq["fb_trade_end_time"]; exists && val != "" {
			cfg.FBTradeEndTime = data.NormalizeTimeHHMMSS(val)
		}
		if val, exists := eq["fb_sl_buffer_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v >= 0 {
				cfg.FBSLBufferPct = v
			}
		}
		if val, exists := eq["fb_candle_timeframe"]; exists && val != "" {
			cfg.FBCandleTimeframe = data.NormalizeCandleTimeframe(val)
		}
		if val, exists := eq["fb_use_broker_sl"]; exists {
			cfg.FBUseBrokerSL = strings.ToLower(val) == "true"
		}
		if val, exists := eq["vbt_fake_master_max_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.VBTFakeMasterMaxPct = v
			}
		}
		if val, exists := eq["vbt_master_max_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.VBTMasterMaxPct = v
			}
		}
		if val, exists := eq["vbt_sl_min_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.VBTSLMinPct = v
			}
		}
		if val, exists := eq["vbt_sl_max_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.VBTSLMaxPct = v
			}
		}
		if val, exists := eq["vbt_master_max_wick_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.VBTMasterMaxWickPct = v
			}
		}
		if val, exists := eq["vbt_trade_end_time"]; exists && val != "" {
			cfg.VBTTradeEndTime = data.NormalizeTimeHHMMSS(val)
		}
		if val, exists := eq["vbt_sl_buffer_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v >= 0 {
				cfg.VBTSLBufferPct = v
			}
		}
		if val, exists := eq["vbt_candle_timeframe"]; exists && val != "" {
			cfg.VBTCandleTimeframe = data.NormalizeCandleTimeframe(val)
		}
		if val, exists := eq["vbt_use_broker_sl"]; exists {
			cfg.VBTUseBrokerSL = strings.ToLower(val) == "true"
		}
		if val, exists := eq["es5_max_trades_per_stock"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v > 0 {
				cfg.ES5MaxTradesPerStock = v
			}
		}
		if val, exists := eq["es5_rally_candles"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v > 0 {
				cfg.ES5RallyCandles = v
			}
		}
		if val, exists := eq["es5_min_rebound_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v >= 0 {
				cfg.ES5MinReboundPct = v
			}
		}
		if val, exists := eq["es5_master_max_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.ES5MasterMaxPct = v
			}
		}
		if val, exists := eq["es5_max_inside_candles"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v >= 0 {
				cfg.ES5MaxInsideCandles = v
			}
		}
		if val, exists := eq["es5_confirm_max_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.ES5ConfirmMaxPct = v
			}
		}
		if val, exists := eq["es5_confirm_master_multiplier"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.ES5ConfirmMasterMultiplier = v
			}
		}
		if val, exists := eq["es5_confirm_master_min_size_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.ES5ConfirmMasterMinSizePct = v
			}
		}
		if val, exists := eq["es5_trade_end_time"]; exists && val != "" {
			cfg.ES5TradeEndTime = data.NormalizeTimeHHMMSS(val)
		}
		if val, exists := eq["es5_sl_buffer_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v >= 0 {
				cfg.ES5SLBufferPct = v
			}
		}
		if val, exists := eq["es5_ema_touch_buffer_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v >= 0 {
				cfg.ES5EMATouchBufferPct = v
			}
		}
		if val, exists := eq["es5_candle_timeframe"]; exists && val != "" {
			cfg.ES5CandleTimeframe = data.NormalizeCandleTimeframe(val)
		}
		if val, exists := eq["es5_max_entry_distance_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.ES5MaxEntryDistancePct = v
			}
		}
		if val, exists := eq["es5_max_setup_wait_candles"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v > 0 {
				cfg.ES5MaxSetupWaitCandles = v
			}
		}
		if val, exists := eq["es5_min_pdh_pdl_retrace_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v >= 0 {
				cfg.ES5MinPDHPDLRetracePct = v
			}
		}
		if val, exists := eq["es5_arc_bounce_tolerance_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v >= 0 {
				cfg.ES5ArcBounceTolerancePct = v
			}
		}
		if val, exists := eq["es5_breakout_buffer_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v >= 0 {
				cfg.ES5BreakoutBufferPct = v
			}
		}
		if val, exists := eq["es5_breakout_buffer_ticks"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v >= 0 {
				cfg.ES5BreakoutBufferTicks = v
			}
		}
		if val, exists := eq["es5_sl_use_master_candle"]; exists {
			cfg.ES5SLUseMasterCandle = strings.ToLower(val) == "true"
		}
		if val, exists := eq["vb_breakout_buffer_ticks"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v >= 0 {
				cfg.VBBreakoutBufferTicks = v
			}
		}
		if val, exists := eq["vbt_breakout_buffer_ticks"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v >= 0 {
				cfg.VBTBreakoutBufferTicks = v
			}
		}
		if val, exists := eq["fb_breakout_buffer_ticks"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v >= 0 {
				cfg.FBBreakoutBufferTicks = v
			}
		}
		if val, exists := eq["lv_breakout_buffer_ticks"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v >= 0 {
				cfg.LVBreakoutBufferTicks = v
			}
		}
		if val, exists := eq["es5_limit_timeout_sec"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v > 0 {
				cfg.ES5LimitTimeoutSec = v
			}
		}
		if val, exists := eq["vb_limit_timeout_sec"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v > 0 {
				cfg.VBLimitTimeoutSec = v
			}
		}
		if val, exists := eq["vbt_limit_timeout_sec"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v > 0 {
				cfg.VBTLimitTimeoutSec = v
			}
		}
		if val, exists := eq["fb_limit_timeout_sec"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v > 0 {
				cfg.FBLimitTimeoutSec = v
			}
		}
		if val, exists := eq["lv_limit_timeout_sec"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v > 0 {
				cfg.LVLimitTimeoutSec = v
			}
		}
		if val, exists := eq["es5_cancel_on_next_candle"]; exists {
			cfg.ES5CancelOnNextCandle = strings.ToLower(val) == "true"
		}
		if val, exists := eq["vb_cancel_on_next_candle"]; exists {
			cfg.VBCancelOnNextCandle = strings.ToLower(val) == "true"
		}
		if val, exists := eq["vbt_cancel_on_next_candle"]; exists {
			cfg.VBTCancelOnNextCandle = strings.ToLower(val) == "true"
		}
		if val, exists := eq["fb_cancel_on_next_candle"]; exists {
			cfg.FBCancelOnNextCandle = strings.ToLower(val) == "true"
		}
		if val, exists := eq["lv_cancel_on_next_candle"]; exists {
			cfg.LVCancelOnNextCandle = strings.ToLower(val) == "true"
		}
		if val, exists := eq["es5_use_broker_sl"]; exists {
			cfg.ES5UseBrokerSL = strings.ToLower(val) == "true"
		}
		if val, exists := eq["auto_square_off_time"]; exists && val != "" {
			cfg.AutoSquareOffTime = data.NormalizeTimeHHMMSS(val)
		}
		if val, exists := eq["market_trend_alignment_enabled"]; exists {
			cfg.MarketTrendAlignmentEnabled = strings.ToLower(val) == "true"
		}
		if val, exists := eq["market_trend_nifty_ema_period"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v > 0 {
				cfg.MarketTrendNiftyEMAPeriod = v
			}
		}
		if val, exists := eq["vb_enforce_market_trend"]; exists {
			cfg.VBEnforceMarketTrend = strings.ToLower(val) == "true"
		}
		if val, exists := eq["lv_enforce_market_trend"]; exists {
			cfg.LVEnforceMarketTrend = strings.ToLower(val) == "true"
		}
		if val, exists := eq["es5_enforce_market_trend"]; exists {
			cfg.ES5EnforceMarketTrend = strings.ToLower(val) == "true"
		}
		if val, exists := eq["vbt_enforce_market_trend"]; exists {
			cfg.VBTEnforceMarketTrend = strings.ToLower(val) == "true"
		}
		if val, exists := eq["fb_enforce_market_trend"]; exists {
			cfg.FBEnforceMarketTrend = strings.ToLower(val) == "true"
		}
	}

	// 2. SELECTION
	if sel, ok := sysConfigs["SELECTION"]; ok {
		if val, exists := sel["pre_selection_strategy"]; exists && val != "" {
			cfg.ActiveSelectors = val
		}
		if val, exists := sel["stock_select_time"]; exists && val != "" {
			cfg.StockSelectTime = data.NormalizeTimeHHMMSS(val)
		}
		if val, exists := sel["evg_stock_select_time"]; exists && val != "" {
			cfg.EVGStockSelectTime = data.NormalizeTimeHHMMSS(val)
		}
		if val, exists := sel["strategy_watchlist_size"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v > 0 {
				cfg.StrategyWatchlistSize = v
			}
		}
		if val, exists := sel["watchlist_max_pct_change"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.WatchlistMaxPctChange = v
			}
		}
		if val, exists := sel["sector_scanner_enabled"]; exists {
			cfg.SectorScannerEnabled = strings.ToLower(val) == "true"
		}
		if val, exists := sel["sector_scanner_top_n"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v > 0 {
				cfg.SectorScannerTopN = v
			}
		}
		if val, exists := sel["sector_scanner_weight"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.SectorScannerWeight = v
			}
		}
	}

	// 3. QUANT_SCANNER
	if sc, ok := sysConfigs["QUANT_SCANNER"]; ok {
		if val, exists := sc["enabled"]; exists {
			cfg.Scanner.Enabled = strings.ToLower(val) == "true"
		}
		if val, exists := sc["execution_time"]; exists && val != "" {
			cfg.Scanner.ExecutionTime = data.NormalizeTimeHHMMSS(val)
		}
		if val, exists := sc["momentum_days"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v > 0 {
				cfg.Scanner.MomentumDays = v
			}
		}
		if val, exists := sc["news_enabled"]; exists {
			cfg.Scanner.NewsEnabled = strings.ToLower(val) == "true"
		}
		if val, exists := sc["cluster_daily_enabled"]; exists {
			cfg.Scanner.ClusterDailyEnabled = strings.ToLower(val) == "true"
		}
		if val, exists := sc["cluster_weekly_enabled"]; exists {
			cfg.Scanner.ClusterWeeklyEnabled = strings.ToLower(val) == "true"
		}
		if val, exists := sc["cluster_ema_fast"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v > 0 {
				cfg.Scanner.ClusterEMAFast = v
			}
		}
		if val, exists := sc["cluster_ema_mid"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v > 0 {
				cfg.Scanner.ClusterEMAMid = v
			}
		}
		if val, exists := sc["cluster_ema_slow"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v > 0 {
				cfg.Scanner.ClusterEMASlow = v
			}
		}
		if val, exists := sc["cluster_max_spread_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v >= 0 {
				cfg.Scanner.ClusterMaxSpreadPct = v
			}
		}
	}

	// 4. SYSTEM
	if sys, ok := sysConfigs["SYSTEM"]; ok {
		if val, exists := sys["morning_broad_agg_start"]; exists && val != "" {
			cfg.MorningBroadAggStart = data.NormalizeTimeHHMMSS(val)
		}
		if val, exists := sys["morning_broad_agg_end"]; exists && val != "" {
			cfg.MorningBroadAggEnd = data.NormalizeTimeHHMMSS(val)
		}
		if val, exists := sys["broad_subscribe"]; exists {
			cfg.BroadSubscribe = strings.ToLower(val) == "true"
		}
		if val, exists := sys["restart_allowed_before"]; exists && val != "" {
			cfg.RestartAllowedBefore = data.NormalizeTimeHHMMSS(val)
		}
		if val, exists := sys["restart_allowed_after"]; exists && val != "" {
			cfg.RestartAllowedAfter = data.NormalizeTimeHHMMSS(val)
		}
		if val, exists := sys["candle_market_close_time"]; exists && val != "" {
			data.SetCandleMarketCloseTime(val)
		}
	}

	// 5. OPTIONS
	if opt, ok := sysConfigs["OPTIONS"]; ok {
		if val, exists := opt["options_max_trades_per_day"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v > 0 {
				cfg.Options.MaxTradesPerDay = v
			}
		}
	}

	// 6. MANUAL_TRADING
	if man, ok := sysConfigs["MANUAL_TRADING"]; ok {
		if val, exists := man["manual_trade_sync_enabled"]; exists {
			cfg.ManualTradeSyncEnabled = strings.ToLower(val) == "true"
		}
		if val, exists := man["manual_trade_poll_minutes"]; exists {
			if v, err := strconv.Atoi(val); err == nil && v > 0 {
				cfg.ManualTradePollMinutes = v
			}
		}
		if val, exists := man["manual_trade_attached_rr_strategy"]; exists && val != "" {
			cfg.ManualTradeAttachedRRStrategy = strings.ToUpper(val)
		}
		if val, exists := man["manual_trade_rr_ratio"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.ManualTradeRRRatio = v
			}
		}
		if val, exists := man["manual_trade_partial_exit_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.ManualTradePartialExitPct = v
			}
		}
		if val, exists := man["manual_trade_default_sl_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 {
				cfg.ManualTradeDefaultSLPct = v
			}
		}
		if val, exists := man["manual_trade_move_sl_to_cost"]; exists {
			cfg.ManualTradeMoveSLToCost = strings.ToLower(val) == "true"
		}
		if val, exists := man["manual_trade_cost_buffer_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil {
				cfg.ManualTradeCostBufferPct = v
			}
		}
		if val, exists := man["manual_trade_use_broker_sl"]; exists {
			cfg.ManualTradeUseBrokerSL = strings.ToLower(val) == "true"
		}
	}

	// 8. BROKERAGE_CHARGES
	if bc, ok := sysConfigs["BROKERAGE_CHARGES"]; ok {
		if val, exists := bc["equity_intraday_brokerage_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v >= 0 {
				cfg.Charges.EquityIntradayBrokeragePct = v
			}
		}
		if val, exists := bc["equity_intraday_brokerage_max"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v >= 0 {
				cfg.Charges.EquityIntradayBrokerageMax = v
			}
		}
		if val, exists := bc["equity_intraday_stt_sell_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v >= 0 {
				cfg.Charges.EquityIntradaySTTSellPct = v
			}
		}
		if val, exists := bc["equity_intraday_exchange_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v >= 0 {
				cfg.Charges.EquityIntradayExchangePct = v
			}
		}
		if val, exists := bc["equity_intraday_stamp_buy_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v >= 0 {
				cfg.Charges.EquityIntradayStampBuyPct = v
			}
		}
		if val, exists := bc["options_brokerage_flat_per_order"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v >= 0 {
				cfg.Charges.OptionsBrokerageFlatPerOrder = v
			}
		}
		if val, exists := bc["options_stt_sell_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v >= 0 {
				cfg.Charges.OptionsSTTSellPct = v
			}
		}
		if val, exists := bc["options_exchange_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v >= 0 {
				cfg.Charges.OptionsExchangePct = v
			}
		}
		if val, exists := bc["options_stamp_buy_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v >= 0 {
				cfg.Charges.OptionsStampBuyPct = v
			}
		}
		if val, exists := bc["sebi_turnover_per_crore"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v >= 0 {
				cfg.Charges.SEBITurnoverPerCrore = v
			}
		}
		if val, exists := bc["gst_rate_pct"]; exists {
			if v, err := strconv.ParseFloat(val, 64); err == nil && v >= 0 {
				cfg.Charges.GSTRatePct = v
			}
		}
		if val, exists := bc["calculate_charges_enabled"]; exists {
			cfg.Charges.CalculateChargesEnabled = strings.ToLower(val) == "true"
		}
	}

	logger.Info("Applied persistent database system configs to runtime settings", nil)
}

// TradingBot is the main orchestrator
// PrevDayLevels stores cached previous day high, low, close for a token
type PrevDayLevels struct {
	High  float64
	Low   float64
	Close float64
	Date  time.Time
}

type TradingBot struct {
	cfg                                *config.Settings
	logger                             *monitoring.Logger
	db                                 *data.Database
	ticker                             *data.RobustKiteTicker
	candleAgg                          *data.CandleAggregator
	candleAgg1m                        *data.CandleAggregator
	securityMaster                     *data.SecurityMaster
	activeStrategies                   []strategy.Strategy
	riskMgr                            *risk.RiskManager
	rrCalculator                       risk.RiskRewardCalculator
	execMgr                            *execution.ExecutionManager
	statusTracker                      *execution.StatusTracker
	resilientExec                      *execution.ResilientExecutor
	kiteClient                         data.BrokerClient
	globalBias                         string
	watchlist                          map[string]int64
	watchlistMutex                     sync.RWMutex
	broadSubscriptionTokens            map[int64]bool
	broadTokensMutex                   sync.RWMutex
	watchlistLeverage                  map[string]float64
	leverageMutex                      sync.RWMutex
	tickSizes                          map[string]float64
	tickSizesMutex                     sync.RWMutex
	activeSelectors                    map[string]selection.Selector
	strategySelectorMap                map[string]string           // strategy name -> selector name
	strategyWatchlists                 map[string]map[string]int64 // strategy name -> symbol -> token
	watchlistDirections                map[string]string           // symbol -> predicted_direction ("BULLISH BREAKOUT", "BEARISH BREAKDOWN")
	watchlistDirectionsMutex           sync.RWMutex
	stockSelectionConfigs              map[string]selection.StockSelectionStrategyConfig
	stockSelectionConfigsMutex         sync.RWMutex
	strategyRRMap                      map[string]string // Trading Strategy -> Attached RR Strategy
	strategyRRMapMutex                 sync.RWMutex
	strategyMultiSelMap                map[string][]string // Trading Strategy -> Attached Selection Strategies
	strategyMultiSelMapMutex           sync.RWMutex
	strategyRequireIFPMap              map[string]bool // Trading Strategy -> Mandatory IFP validation required
	strategyRequireIFPMapMutex         sync.RWMutex
	strategyEnforceMarketTrendMap      map[string]bool // Trading Strategy -> Enforce NIFTY Market Trend Alignment
	strategyEnforceMarketTrendMapMutex sync.RWMutex
	strategyEnabledMap                 map[string]bool // Trading Strategy -> Enable / Disable Strategy
	strategyEnabledMapMutex            sync.RWMutex
	strategyPaperModeMap               map[string]bool // Trading Strategy -> Enable / Disable Paper Trading Mode
	strategyPaperModeMapMutex          sync.RWMutex
	nifty5mRollingCandles              []data.Candle
	nifty5mRollingMutex                sync.RWMutex
	latestNiftyLTP                     float64
	latestNiftyLTPMutex                sync.RWMutex
	watchlistSelectorMap               map[string]string // Symbol -> Assigned Selection Strategy
	watchlistSelectorMapMutex          sync.RWMutex
	symbolProvenance                   map[string][]string // Symbol -> list of actual selection strategies that selected it
	symbolProvenanceMutex              sync.RWMutex
	excludedStocks                     map[string]bool
	excludedStocksMutex                sync.RWMutex
	running                            bool
	optionsPosMgr                      *risk.OptionsPositionManager
	optionsPosMgrs                     map[string]*risk.OptionsPositionManager
	optIndexConfigs                    map[string]*data.OptionsIndexConfig
	optIndexConfigsMutex               sync.RWMutex
	oiMu                               sync.RWMutex
	oiDeltaBuffer                      *data.OIDeltaBuffer
	oiEngines                          map[string]*strategy.OIBreakoutEngine
	oiBuyManagers                      map[string]*risk.OptionsBuyingManager
	sysConfigs                         map[string]map[string]string
	sysConfigsMutex                    sync.RWMutex
	auditAnalyzer                      *strategy.AuditAnalyzer
	tracer                             *strategy.EventTracer
	scanner                            *scanner.QuantScanner
	footprintScanner                   *scanner.FootprintScanner
	volumeSurgeScanner                 *scanner.VolumeSurgeScanner
	foAnalyzer                         *scanner.FOAnalyzer
	proQuantEngine                     *strategy.ProQuantEngine
	positionalCache                    *strategy.PositionalStateCache
	ifpMu                              sync.RWMutex
	foLastFetch                        map[string]time.Time
	futLastFetch                       time.Time
	futBaselineOI                      map[string]int64
	futBaselineDate                    string
	volQuoteCache                      map[string]data.Quote
	volQuoteFetch                      time.Time
	lastVolBaselineDate                string
	lastQuantSync                      time.Time
	isScannerRunning                   int32
	isRecalculatingWatchlist           int32
	seeder                             *data.HistoricalSeeder
	autoSelectionDoneToday             bool
	autoSelectionMutex                 sync.RWMutex
	volSpikeMu                         sync.RWMutex
	volSpikeAutoSelectEnabled          bool
	volSpikeMinMultiplier              float64
	volSpikeLookbackDays               int
	volSpikeExcludeExhaustion          bool
	lastNiftyHistSync                  time.Time
	manualSyncMutex                    sync.Mutex
	prevDayLevelsCache                 map[int64]PrevDayLevels
	prevDayLevelsCacheMutex            sync.RWMutex
	manualWatchlistCache               []string
	manualWatchlistMap                 map[string]string
	manualWatchlistCacheDate           string
	manualWatchlistCacheMutex          sync.RWMutex
	loginLimiter                       *auth.LoginRateLimiter
	ctx                                context.Context
	cancel                             context.CancelFunc
	wg                                 sync.WaitGroup
}

// NewTradingBot creates a new bot instance
func NewTradingBot(cfg *config.Settings) (*TradingBot, error) {
	logger, db, err := initLoggerAndDatabase(cfg)
	if err != nil {
		return nil, err
	}

	ctx := context.Background()

	// Load persistent system configs and access token from database
	if db != nil {
		if sysConfigs, err := db.GetAllSystemConfigs(ctx); err == nil && len(sysConfigs) > 0 {
			applySystemConfigsToSettings(cfg, sysConfigs, logger)
		}

		cachedToken, err := db.GetMetadataCache(ctx, "config:kite_access_token", time.Time{})
		if err == nil && cachedToken != "" {
			cfg.AccessToken = cachedToken
			logger.Info("Loaded persistent KITE_ACCESS_TOKEN from database cache", nil)
		} else if cfg.AccessToken != "" {
			_ = db.SaveMetadataCache(ctx, "config:kite_access_token", cfg.AccessToken)
		}

		// Enforce 7-day data retention on startup for footprint events
		if n, err := db.AutoPruneFootprints(ctx, 7); err == nil && n > 0 {
			logger.Info(fmt.Sprintf("Auto-pruned %d footprint records older than 7 days", n), nil)
		}
	}

	// Create components
	ticker := data.NewRobustKiteTicker(cfg.APIKey, cfg.AccessToken, logger.Logger)
	candleAgg := data.NewCandleAggregator(db, logger.Logger, cfg.CandleIntervalSec, 100, "candles_5m")
	candleAgg1m := data.NewCandleAggregator(db, logger.Logger, 60, 100, "candles_1m")

	// Initialize Kite Connect API Client
	rawKiteClient := kiteconnect.New(cfg.APIKey)
	rawKiteClient.SetAccessToken(cfg.AccessToken)
	kiteClient := data.NewZerodhaBrokerAdapter(rawKiteClient)

	securityMaster := data.NewSecurityMaster(db, kiteClient, logger.Logger)

	// Modularized strategies, selectors and watchlist initialization
	activeStrategies, activeSelMap, stratSelMap, stratWatchlists := initStrategiesAndSelectors(cfg, db, logger, securityMaster)

	// Modularized risk manager and execution manager initialization
	riskMgr, rrCalculator, execMgr, statusTracker, resilientExec := initRiskAndExecution(cfg, db, logger, kiteClient)

	ctx, cancel := context.WithCancel(context.Background())

	logger.Info("Vridhi Trade platform initialized successfully", nil)

	// Load per-index configurations from database
	optIndexConfigs := make(map[string]*data.OptionsIndexConfig)
	if db != nil {
		if dbConfigs, err := db.GetAllOptionsIndexConfigs(ctx); err == nil && len(dbConfigs) > 0 {
			for i := range dbConfigs {
				c := dbConfigs[i]
				optIndexConfigs[c.IndexSymbol] = &c
				spec, _ := data.ResolveIndexSpec(c.IndexSymbol)
				optIndexConfigs[spec.CleanPrefix] = &c
			}
			logger.Info("Loaded per-index configurations from database", map[string]interface{}{"count": len(dbConfigs)})
		}
	}

	// Initialize 5m Triple SuperTrend Multi-Index Options Position Managers
	optionsPosMgrs := make(map[string]*risk.OptionsPositionManager)
	allSupportedIndices := []string{"NIFTY 50", "NIFTY BANK", "BSE SENSEX", "FINNIFTY", "MIDCPNIFTY"}
	for _, idxName := range allSupportedIndices {
		spec, _ := data.ResolveIndexSpec(idxName)
		idxCfg := optIndexConfigs[spec.Name]
		var mgr *risk.OptionsPositionManager
		if idxCfg != nil {
			mgr = risk.NewIndexOptionsPositionManagerFromConfig(db, logger.Logger, idxCfg, cfg.Options.PaperBalance)
		} else {
			lotSize := spec.BaseLotSize
			if lotSize <= 0 {
				lotSize = cfg.Options.BaseLotSize
			}
			mgr = risk.NewIndexOptionsPositionManager(
				db, logger.Logger, spec.Name, lotSize, cfg.Options.MaxQuantityMultiplier,
				cfg.Options.OptionsSLPct, cfg.Options.PaperBalance,
			)
		}
		if err := mgr.LoadState(ctx); err != nil {
			logger.Warn("Failed to load options state for index from DB", map[string]interface{}{"index": spec.Name, "error": err.Error()})
		}
		optionsPosMgrs[spec.Name] = mgr
		optionsPosMgrs[spec.CleanPrefix] = mgr
	}

	primarySpec, _ := data.ResolveIndexSpec(cfg.Options.IndexSymbol)
	optionsPosMgr := optionsPosMgrs[primarySpec.Name]
	if optionsPosMgr == nil {
		optionsPosMgr = optionsPosMgrs["NIFTY 50"]
	}

	// Initialize Quant Stock Scanner Engine
	quantScanner := scanner.NewQuantScanner(
		db, securityMaster, kiteClient, logger.Logger,
		cfg.Scanner.MomentumDays, cfg.Scanner.NewsEnabled,
	)

	// Initialize Real-Time Strategy Event Telemetry Tracer
	tracer := strategy.NewEventTracer(logger.Logger, db)
	for _, strat := range activeStrategies {
		strat.SetEventTracer(tracer)
	}

	bot := &TradingBot{
		cfg:                   cfg,
		logger:                logger,
		db:                    db,
		ticker:                ticker,
		candleAgg:             candleAgg,
		candleAgg1m:           candleAgg1m,
		securityMaster:        securityMaster,
		auditAnalyzer:         strategy.NewAuditAnalyzer(logger.Logger, db, securityMaster),
		tracer:                tracer,
		activeStrategies:      activeStrategies,
		riskMgr:               riskMgr,
		rrCalculator:          rrCalculator,
		execMgr:               execMgr,
		statusTracker:         statusTracker,
		resilientExec:         resilientExec,
		kiteClient:            kiteClient,
		activeSelectors:       activeSelMap,
		strategySelectorMap:   stratSelMap,
		strategyWatchlists:    stratWatchlists,
		watchlistLeverage:     make(map[string]float64),
		tickSizes:             make(map[string]float64),
		watchlistDirections:   make(map[string]string),
		stockSelectionConfigs: selection.DefaultStockSelectionConfigs(),
		strategyRRMap: map[string]string{
			"LOW_VOLUME":   "PARTIAL_BOOK_COST_SL",
			"VANDE_BHARAT": "DYNAMIC_TRAILING_SL",
		},
		strategyMultiSelMap: map[string][]string{
			"LOW_VOLUME":   {"FO"},
			"VANDE_BHARAT": {"FO", "SECTOR"},
		},
		strategyRequireIFPMap:         make(map[string]bool),
		strategyEnforceMarketTrendMap: make(map[string]bool),
		strategyEnabledMap:            make(map[string]bool),
		strategyPaperModeMap:          make(map[string]bool),
		nifty5mRollingCandles:         make([]data.Candle, 0),
		watchlistSelectorMap:          make(map[string]string),
		symbolProvenance:              make(map[string][]string),
		excludedStocks:                make(map[string]bool),
		broadSubscriptionTokens:       make(map[int64]bool),
		optionsPosMgr:                 optionsPosMgr,
		optionsPosMgrs:                optionsPosMgrs,
		optIndexConfigs:               optIndexConfigs,
		scanner:                       quantScanner,
		seeder:                        data.NewHistoricalSeeder(db, kiteClient, securityMaster, logger.Logger),
		prevDayLevelsCache:            make(map[int64]PrevDayLevels),
		manualWatchlistMap:            make(map[string]string),
		loginLimiter:                  auth.NewLoginRateLimiter(5, 5*time.Minute),
		running:                       false,
		ctx:                           ctx,
		cancel:                        cancel,
	}

	// Instantiate Institutional Footprint (IFP) Intelligence Suite Engines
	bot.volumeSurgeScanner = scanner.NewVolumeSurgeScanner(db, logger.Logger)
	bot.foAnalyzer = scanner.NewFOAnalyzer(db, logger.Logger)
	bot.proQuantEngine = strategy.NewProQuantEngine(logger.Logger, strategy.DefaultProQuantConfig())
	bot.positionalCache = strategy.NewPositionalStateCache()
	bot.initOIOptionsSubsystem()
	go func() {
		initCtx, initCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer initCancel()
		if _, err := db.EnsureVolumeBaselinesPopulated(initCtx); err != nil {
			logger.Warn("Failed to ensure volume baselines on startup", map[string]interface{}{"error": err.Error()})
		}
		_ = bot.volumeSurgeScanner.LoadBaselines(initCtx)
		bot.ifpMu.Lock()
		bot.lastVolBaselineDate = data.NowIST().Format("2006-01-02")
		bot.ifpMu.Unlock()
		bot.RefreshAllIFPFOIndices(initCtx, false)
		if recs, _, futErr := bot.FetchLiveFuturesBuildups(initCtx, false); futErr != nil {
			logger.Warn("Initial FetchLiveFuturesBuildups failed on startup", map[string]interface{}{"error": futErr.Error()})
		} else {
			logger.Info("Initial FetchLiveFuturesBuildups succeeded on startup", map[string]interface{}{"count": len(recs)})
		}
	}()

	// Instantiate Institutional Footprint Scanner with automated watchlist persistence
	bot.footprintScanner = scanner.NewFootprintScanner(db, kiteClient, logger.Logger, func(record *data.FootprintRecord) {
		if record == nil {
			return
		}
		logger.Info("Institutional Footprint Detected", map[string]interface{}{
			"symbol":  record.TradingSymbol,
			"price":   record.Price,
			"volume":  record.Volume,
			"cvd":     record.CVDValue,
			"trigger": record.TriggerReason,
		})

		// 1. Record confirmed Institutional Footprint (IFP) tag in symbolProvenance for mandatory multi-validation
		bot.symbolProvenanceMutex.Lock()
		found := false
		for _, p := range bot.symbolProvenance[record.TradingSymbol] {
			if strings.EqualFold(p, "IFP") {
				found = true
				break
			}
		}
		if !found {
			bot.symbolProvenance[record.TradingSymbol] = append(bot.symbolProvenance[record.TradingSymbol], "IFP")
		}
		bot.symbolProvenanceMutex.Unlock()

		// 2. If symbol is already an active candidate in watchlistSelectorMap, record IFP confirmation tag
		bot.watchlistSelectorMapMutex.Lock()
		if currSel, ok := bot.watchlistSelectorMap[record.TradingSymbol]; ok && currSel != "" {
			if !strings.Contains(currSel, "IFP") {
				bot.watchlistSelectorMap[record.TradingSymbol] = currSel + ",IFP"
			}
		}
		bot.watchlistSelectorMapMutex.Unlock()
	})

	// Register high-frequency tick listener with WebSocket ticker
	if ticker != nil {
		ticker.AddTickListener(func(tick models.Tick) {
			if bot.footprintScanner != nil {
				bot.footprintScanner.ProcessTick(tick)
			}
		})
	}

	bot.loadModularStrategyConfigs()

	// Load tick sizes in the background to avoid blocking the main startup sequence
	go bot.loadTickSizes()

	return bot, nil
}

// resolveSymbolSelectorAndShift returns the active selector name and price level shift % for a symbol
func (tb *TradingBot) resolveSymbolSelectorAndShift(symbol string) (string, float64) {
	tb.watchlistSelectorMapMutex.RLock()
	assignedSel, hasAssigned := tb.watchlistSelectorMap[symbol]
	tb.watchlistSelectorMapMutex.RUnlock()

	tb.stockSelectionConfigsMutex.RLock()
	defer tb.stockSelectionConfigsMutex.RUnlock()

	if hasAssigned && assignedSel != "" {
		normSel := selection.NormalizeSelectorName(assignedSel)
		cfg, exists := tb.stockSelectionConfigs[normSel]
		if exists && cfg.Enabled {
			return normSel, cfg.LevelShiftPct
		}
	}

	return selection.ResolveWinningSelector(symbol, []string{"PDH_PDL", "FO", "SECTOR"}, tb.stockSelectionConfigs)
}

// loadModularStrategyConfigs loads and wires modular trading, risk-reward, and stock selection parameters
func (tb *TradingBot) loadModularStrategyConfigs(cachedConfigs ...map[string]map[string]string) {
	var sysConfigs map[string]map[string]string
	if len(cachedConfigs) > 0 && len(cachedConfigs[0]) > 0 {
		sysConfigs = cachedConfigs[0]
	} else if tb.db != nil {
		ctx := context.Background()
		var err error
		sysConfigs, err = tb.db.GetAllSystemConfigs(ctx)
		if err != nil && tb.logger != nil {
			tb.logger.Warn("Failed to load modular strategy configs from DB, using cached if available", map[string]interface{}{"error": err.Error()})
		}
	}
	if len(sysConfigs) == 0 {
		tb.sysConfigsMutex.RLock()
		sysConfigs = tb.sysConfigs
		tb.sysConfigsMutex.RUnlock()
	}
	if len(sysConfigs) == 0 {
		return
	}

	// 0. Synchronize all config.Settings fields from system configs
	tb.sysConfigsMutex.Lock()
	tb.sysConfigs = sysConfigs
	tb.sysConfigsMutex.Unlock()
	if tb.cfg != nil {
		applySystemConfigsToSettings(tb.cfg, sysConfigs, tb.logger)
	}
	if tb.proQuantEngine != nil {
		pqCfg := strategy.ParseProQuantConfig(sysConfigs["PRO_QUANT_STRATEGY"])
		tb.proQuantEngine.UpdateConfig(pqCfg)
		tb.SetStrategyPaperMode("PRO_QUANT", pqCfg.IntradayPaperMode)
	}

	// 1. Load Risk-Reward Configs
	rrCfgMap := sysConfigs["RR_STRATEGY"]
	partialCfg := risk.DefaultPartialBookCostSLConfig()
	dynamicCfg := risk.DefaultDynamicTrailingSLConfig()

	if rrCfgMap != nil {
		// Attempt JSON unmarshaling first
		if jsonStr, ok := rrCfgMap["PARTIAL_BOOK_COST_SL"]; ok && jsonStr != "" && strings.HasPrefix(strings.TrimSpace(jsonStr), "{") {
			_ = json.Unmarshal([]byte(jsonStr), &partialCfg)
		} else {
			if v, err := strconv.ParseFloat(rrCfgMap["partial_book_rr_ratio"], 64); err == nil && v > 0 {
				partialCfg.RiskRewardRatio = v
			}
			if v, err := strconv.ParseFloat(rrCfgMap["partial_book_exit_pct"], 64); err == nil && v > 0 {
				partialCfg.PartialExitPct = v
			}
			if v, ok := rrCfgMap["partial_book_move_sl_cost"]; ok {
				partialCfg.MoveSLToCost = strings.ToLower(v) == "true"
			}
			if v, err := strconv.ParseFloat(rrCfgMap["partial_book_cost_buffer_pct"], 64); err == nil {
				partialCfg.CostBufferPct = v
			}
			if v, ok := rrCfgMap["partial_book_initial_sl_mode"]; ok && v != "" {
				partialCfg.InitialSLMode = v
			}
			if v, err := strconv.ParseFloat(rrCfgMap["partial_book_initial_sl_pct"], 64); err == nil && v > 0 {
				partialCfg.InitialSLPct = v
			}
			if v, err := strconv.ParseFloat(rrCfgMap["partial_book_sl_buffer_pct"], 64); err == nil {
				partialCfg.SLBufferPct = v
			}
		}

		if jsonStr, ok := rrCfgMap["DYNAMIC_TRAILING_SL"]; ok && jsonStr != "" && strings.HasPrefix(strings.TrimSpace(jsonStr), "{") {
			_ = json.Unmarshal([]byte(jsonStr), &dynamicCfg)
		} else {
			if v, err := strconv.ParseFloat(rrCfgMap["trailing_sl_stage1_trigger_pct"], 64); err == nil && v > 0 {
				dynamicCfg.Stage1TriggerPct = v
			}
			if v, err := strconv.ParseFloat(rrCfgMap["trailing_sl_stage1_trail_pct"], 64); err == nil {
				dynamicCfg.Stage1TrailPct = v
			}
			if v, err := strconv.ParseFloat(rrCfgMap["trailing_sl_stage2_trigger_pct"], 64); err == nil && v > 0 {
				dynamicCfg.Stage2TriggerPct = v
			}
			if v, err := strconv.ParseFloat(rrCfgMap["trailing_sl_stage2_trail_pct"], 64); err == nil {
				dynamicCfg.Stage2TrailPct = v
			}
			if v, err := strconv.ParseFloat(rrCfgMap["trailing_sl_stage3_trigger_pct"], 64); err == nil && v > 0 {
				dynamicCfg.Stage3TriggerPct = v
			}
			if v, err := strconv.ParseFloat(rrCfgMap["trailing_sl_stage3_trail_pct"], 64); err == nil {
				dynamicCfg.Stage3TrailPct = v
			}
			if v, err := strconv.ParseFloat(rrCfgMap["trailing_sl_stage4_trigger_pct"], 64); err == nil && v > 0 {
				dynamicCfg.Stage4TriggerPct = v
			}
			if v, err := strconv.ParseFloat(rrCfgMap["trailing_sl_stage4_exit_pct"], 64); err == nil && v > 0 {
				dynamicCfg.Stage4ExitPct = v
			}
			if v, err := strconv.ParseFloat(rrCfgMap["trailing_sl_stage4_trail_pct"], 64); err == nil {
				dynamicCfg.Stage4TrailPct = v
			}
			if v, err := strconv.ParseFloat(rrCfgMap["trailing_sl_stage5_trigger_pct"], 64); err == nil && v > 0 {
				dynamicCfg.Stage5TriggerPct = v
			}
			if v, err := strconv.ParseFloat(rrCfgMap["trailing_sl_step_offset_pct"], 64); err == nil {
				dynamicCfg.StepTrailOffsetPct = v
			}
			if v, err := strconv.Atoi(rrCfgMap["trailing_sl_time_decay_min"]); err == nil && v > 0 {
				dynamicCfg.TimeDecayMin = v
			}
			if v, err := strconv.ParseFloat(rrCfgMap["trailing_sl_time_decay_trigger_pct"], 64); err == nil {
				dynamicCfg.TimeDecayTriggerPct = v
			}
			if v, err := strconv.ParseFloat(rrCfgMap["trailing_sl_time_decay_trail_pct"], 64); err == nil {
				dynamicCfg.TimeDecayTrailPct = v
			}
		}
	}

	rrStrategies := map[string]risk.RiskRewardStrategy{
		"PARTIAL_BOOK_COST_SL": risk.NewPartialBookCostSLStrategy(partialCfg),
		"DYNAMIC_TRAILING_SL":  risk.NewDynamicTrailingSLStrategy(dynamicCfg),
	}

	// 2. Load Trading Strategy RR Attachments & Stock Selections from DB
	stratRRMap := make(map[string]string)
	stratMultiSel := make(map[string][]string)
	stratRequireIFPMap := make(map[string]bool)
	stratEnforceMarketTrendMap := make(map[string]bool)
	stratEnabledMap := make(map[string]bool)
	stratPaperModeMap := make(map[string]bool)

	// Baseline defaults for all 5 strategies
	for _, sName := range []string{"LOW_VOLUME", "VANDE_BHARAT", "FAKE_BREAKOUT", "VANDE_BHARAT_TRAP", "EMAS5_BREAKOUT"} {
		stratEnabledMap[sName] = true
		stratPaperModeMap[sName] = true
	}

	// Set baseline IFP & Market Trend requirements from Settings struct
	if tb.cfg != nil {
		stratRequireIFPMap["LOW_VOLUME"] = tb.cfg.LVRequireIFPValidation
		stratRequireIFPMap["VANDE_BHARAT"] = tb.cfg.VBRequireIFPValidation
		stratRequireIFPMap["FAKE_BREAKOUT"] = tb.cfg.FBRequireIFPValidation
		stratRequireIFPMap["VANDE_BHARAT_TRAP"] = tb.cfg.VBTRequireIFPValidation
		stratRequireIFPMap["EMAS5_BREAKOUT"] = tb.cfg.ES5RequireIFPValidation

		globalTrend := tb.cfg.MarketTrendAlignmentEnabled
		stratEnforceMarketTrendMap["LOW_VOLUME"] = tb.cfg.LVEnforceMarketTrend && globalTrend
		stratEnforceMarketTrendMap["VANDE_BHARAT"] = tb.cfg.VBEnforceMarketTrend && globalTrend
		stratEnforceMarketTrendMap["FAKE_BREAKOUT"] = tb.cfg.FBEnforceMarketTrend && globalTrend
		stratEnforceMarketTrendMap["VANDE_BHARAT_TRAP"] = tb.cfg.VBTEnforceMarketTrend && globalTrend
		stratEnforceMarketTrendMap["EMAS5_BREAKOUT"] = tb.cfg.ES5EnforceMarketTrend && globalTrend
	}
	globalEnabled := false
	if tb.cfg != nil {
		globalEnabled = tb.cfg.MarketTrendAlignmentEnabled
	}

	// Fallback to EQUITY_STRATEGY system configs if present
	if eqCfgMap := sysConfigs["EQUITY_STRATEGY"]; eqCfgMap != nil {
		if v, ok := eqCfgMap["lv_require_ifp_validation"]; ok {
			stratRequireIFPMap["LOW_VOLUME"] = strings.ToLower(v) == "true"
		}
		if v, ok := eqCfgMap["vb_require_ifp_validation"]; ok {
			stratRequireIFPMap["VANDE_BHARAT"] = strings.ToLower(v) == "true"
		}
		if v, ok := eqCfgMap["fb_require_ifp_validation"]; ok {
			stratRequireIFPMap["FAKE_BREAKOUT"] = strings.ToLower(v) == "true"
		}
		if v, ok := eqCfgMap["vbt_require_ifp_validation"]; ok {
			stratRequireIFPMap["VANDE_BHARAT_TRAP"] = strings.ToLower(v) == "true"
		}
		if v, ok := eqCfgMap["es5_require_ifp_validation"]; ok {
			stratRequireIFPMap["EMAS5_BREAKOUT"] = strings.ToLower(v) == "true"
		}

		if v, ok := eqCfgMap["market_trend_alignment_enabled"]; ok {
			globalEnabled = strings.ToLower(v) == "true"
		}
		if v, ok := eqCfgMap["lv_enforce_market_trend"]; ok {
			stratEnforceMarketTrendMap["LOW_VOLUME"] = strings.ToLower(v) == "true" && globalEnabled
		} else {
			stratEnforceMarketTrendMap["LOW_VOLUME"] = globalEnabled
		}
		if v, ok := eqCfgMap["vb_enforce_market_trend"]; ok {
			stratEnforceMarketTrendMap["VANDE_BHARAT"] = strings.ToLower(v) == "true" && globalEnabled
		} else {
			stratEnforceMarketTrendMap["VANDE_BHARAT"] = globalEnabled
		}
		if v, ok := eqCfgMap["fb_enforce_market_trend"]; ok {
			stratEnforceMarketTrendMap["FAKE_BREAKOUT"] = strings.ToLower(v) == "true" && globalEnabled
		} else {
			stratEnforceMarketTrendMap["FAKE_BREAKOUT"] = globalEnabled
		}
		if v, ok := eqCfgMap["vbt_enforce_market_trend"]; ok {
			stratEnforceMarketTrendMap["VANDE_BHARAT_TRAP"] = strings.ToLower(v) == "true" && globalEnabled
		} else {
			stratEnforceMarketTrendMap["VANDE_BHARAT_TRAP"] = globalEnabled
		}
		if v, ok := eqCfgMap["es5_enforce_market_trend"]; ok {
			stratEnforceMarketTrendMap["EMAS5_BREAKOUT"] = strings.ToLower(v) == "true" && globalEnabled
		} else {
			stratEnforceMarketTrendMap["EMAS5_BREAKOUT"] = globalEnabled
		}
	}

	type TradingStrategyParsedConfig struct {
		Name                        string   `json:"name"`
		Enabled                     *bool    `json:"enabled"`
		PaperMode                   *bool    `json:"paper_mode"`
		CandleTimeFrame             string   `json:"candle_time_frame"`
		AttachedRiskReward          string   `json:"attached_risk_reward"`
		AttachedStockSelections     []string `json:"attached_stock_selections"`
		RequireIFPValidation        bool     `json:"require_ifp_validation"`
		EnforceMarketTrend          bool     `json:"enforce_market_trend"`
		EnforceMarketTrendAlignment bool     `json:"enforce_market_trend_alignment"`
		TradeEndTime                string   `json:"trade_end_time"`
		MinCandlesToIgnore          int      `json:"min_candles_to_ignore"`
		SLBufferPct                 float64  `json:"sl_buffer_pct"`
		UseBrokerSL                 bool     `json:"use_broker_sl"`
		SLMinPct                    float64  `json:"sl_min_pct"`
		SLMaxPct                    float64  `json:"sl_max_pct"`
		MinGapPct                   float64  `json:"min_gap_pct"`
		ConfirmMinPct               float64  `json:"confirm_min_pct"`
		ConfirmMaxPct               float64  `json:"confirm_max_pct"`
		ConfirmMasterMultiplier     float64  `json:"confirm_master_multiplier"`
		ConfirmMasterMinSizePct     float64  `json:"confirm_master_min_size_pct"`
		MasterMaxPct                float64  `json:"master_max_pct"`
		MasterMaxWickPct            float64  `json:"master_max_wick_pct"`
		StockMaxDayChangePct        float64  `json:"stock_max_day_change_pct"`
		GapUpMinPct                 float64  `json:"gap_up_min_pct"`
		GapUpMaxPct                 float64  `json:"gap_up_max_pct"`
		GapDownMinPct               float64  `json:"gap_down_min_pct"`
		GapDownMaxPct               float64  `json:"gap_down_max_pct"`
		MaxConfirmationPct          float64  `json:"max_confirmation_pct"`
		FakeMasterMaxPct            float64  `json:"fake_master_max_pct"`
		MaxTradesPerStock           int      `json:"max_trades_per_stock"`
		RallyCandles                int      `json:"rally_candles"`
		MinReboundPct               float64  `json:"min_rebound_pct"`
		MaxInsideCandles            int      `json:"max_inside_candles"`
		EMATouchBufferPct           float64  `json:"ema_touch_buffer_pct"`
		MaxEntryDistancePct         float64  `json:"max_entry_distance_pct"`
		MaxSetupWaitCandles         int      `json:"max_setup_wait_candles"`
		MinPDHPDLRetracePct         float64  `json:"min_pdh_pdl_retrace_pct"`
		BreakoutBufferPct           float64  `json:"min_breakout_buffer_pct"`
		BreakoutBufferTicks         int      `json:"min_breakout_buffer_ticks"`
		LimitTimeoutSec             int      `json:"limit_timeout_sec"`
		SLUseMasterCandle           bool     `json:"sl_use_master_candle"`
	}

	tStratMap := sysConfigs["TRADING_STRATEGY"]
	if tStratMap != nil {
		for stratName, rawVal := range tStratMap {
			if strings.HasPrefix(strings.TrimSpace(rawVal), "{") {
				var parsed TradingStrategyParsedConfig
				if err := json.Unmarshal([]byte(rawVal), &parsed); err == nil {
					if parsed.Enabled != nil {
						stratEnabledMap[stratName] = *parsed.Enabled
					}
					if parsed.PaperMode != nil {
						stratPaperModeMap[stratName] = *parsed.PaperMode
					}
					if parsed.CandleTimeFrame != "" {
						normTF := data.NormalizeCandleTimeframe(parsed.CandleTimeFrame)
						for _, s := range tb.activeStrategies {
							if s.Name() == stratName {
								s.SetCandleTimeFrame(normTF)
							}
						}
						if stratName == "LOW_VOLUME" {
							tb.cfg.LVCandleTimeframe = normTF
						} else if stratName == "VANDE_BHARAT" {
							tb.cfg.VBCandleTimeframe = normTF
						} else if stratName == "FAKE_BREAKOUT" {
							tb.cfg.FBCandleTimeframe = normTF
						} else if stratName == "VANDE_BHARAT_TRAP" {
							tb.cfg.VBTCandleTimeframe = normTF
						} else if stratName == "EMAS5_BREAKOUT" {
							tb.cfg.ES5CandleTimeframe = normTF
						}
					}
					if parsed.AttachedRiskReward != "" {
						stratRRMap[stratName] = parsed.AttachedRiskReward
					}
					if len(parsed.AttachedStockSelections) > 0 {
						var normSels []string
						for _, s := range parsed.AttachedStockSelections {
							if norm := selection.NormalizeSelectorName(s); norm != "" {
								normSels = append(normSels, norm)
							}
						}
						stratMultiSel[stratName] = normSels
					}
					stratRequireIFPMap[stratName] = parsed.RequireIFPValidation
					if parsed.EnforceMarketTrend || parsed.EnforceMarketTrendAlignment {
						prefix := ""
						switch stratName {
						case "LOW_VOLUME":
							prefix = "lv_"
						case "VANDE_BHARAT":
							prefix = "vb_"
						case "FAKE_BREAKOUT":
							prefix = "fb_"
						case "VANDE_BHARAT_TRAP":
							prefix = "vbt_"
						case "EMAS5_BREAKOUT":
							prefix = "es5_"
						}
						isExplicitlyDisabled := false
						if prefix != "" {
							if eqCfgMap := sysConfigs["EQUITY_STRATEGY"]; eqCfgMap != nil {
								if v, ok := eqCfgMap[prefix+"enforce_market_trend"]; ok && strings.ToLower(v) == "false" {
									isExplicitlyDisabled = true
								}
							}
						}
						if isExplicitlyDisabled {
							stratEnforceMarketTrendMap[stratName] = false
						} else {
							stratEnforceMarketTrendMap[stratName] = globalEnabled
						}
					} else {
						stratEnforceMarketTrendMap[stratName] = false
					}
					if parsed.SLBufferPct >= 0 {
						if stratName == "VANDE_BHARAT" {
							tb.cfg.VBSLBufferPct = parsed.SLBufferPct
						} else if stratName == "LOW_VOLUME" {
							tb.cfg.SLBufferPct = parsed.SLBufferPct
						} else if stratName == "FAKE_BREAKOUT" {
							tb.cfg.FBSLBufferPct = parsed.SLBufferPct
						} else if stratName == "VANDE_BHARAT_TRAP" {
							tb.cfg.VBTSLBufferPct = parsed.SLBufferPct
						} else if stratName == "EMAS5_BREAKOUT" {
							tb.cfg.ES5SLBufferPct = parsed.SLBufferPct
						}
					}
					if stratName == "VANDE_BHARAT" {
						tb.cfg.VBUseBrokerSL = parsed.UseBrokerSL
						if parsed.TradeEndTime != "" {
							tb.cfg.VBTradeEndTime = data.NormalizeTimeHHMMSS(parsed.TradeEndTime)
						}
						for _, s := range tb.activeStrategies {
							if vb, ok := s.(*strategy.VandeBharatEngine); ok {
								if parsed.TradeEndTime != "" {
									vb.SetTradeEndTime(parsed.TradeEndTime)
								}
								slMin := parsed.SLMinPct
								if slMin <= 0 {
									slMin = parsed.ConfirmMinPct
								}
								slMax := parsed.SLMaxPct
								if slMax <= 0 {
									slMax = parsed.ConfirmMaxPct
								}
								vb.UpdateRules(
									parsed.MasterMaxPct,
									slMin,
									slMax,
									parsed.MasterMaxWickPct,
									parsed.MinGapPct,
								)
								if parsed.MinCandlesToIgnore >= 0 {
									vb.MinCandlesToIgnore = parsed.MinCandlesToIgnore
								}
								if parsed.BreakoutBufferTicks > 0 {
									vb.SetBreakoutBufferTicks(parsed.BreakoutBufferTicks)
									tb.cfg.VBBreakoutBufferTicks = parsed.BreakoutBufferTicks
								}
								if parsed.LimitTimeoutSec > 0 {
									tb.cfg.VBLimitTimeoutSec = parsed.LimitTimeoutSec
								}
							}
						}
					} else if stratName == "LOW_VOLUME" {
						tb.cfg.LVUseBrokerSL = parsed.UseBrokerSL
						if parsed.TradeEndTime != "" {
							tb.cfg.LVTradeEndTime = data.NormalizeTimeHHMMSS(parsed.TradeEndTime)
						}
						for _, s := range tb.activeStrategies {
							if lv, ok := s.(*strategy.LowVolumeEngine); ok {
								if parsed.TradeEndTime != "" {
									lv.SetTradeEndTime(parsed.TradeEndTime)
								}
								if parsed.MinCandlesToIgnore >= 0 {
									lv.MinCandlesToIgnore = parsed.MinCandlesToIgnore
								}
								if parsed.BreakoutBufferTicks > 0 {
									lv.SetBreakoutBufferTicks(parsed.BreakoutBufferTicks)
									tb.cfg.LVBreakoutBufferTicks = parsed.BreakoutBufferTicks
								}
								if parsed.LimitTimeoutSec > 0 {
									tb.cfg.LVLimitTimeoutSec = parsed.LimitTimeoutSec
								}
							}
						}
					} else if stratName == "FAKE_BREAKOUT" {
						tb.cfg.FBUseBrokerSL = parsed.UseBrokerSL
						if parsed.TradeEndTime != "" {
							tb.cfg.FBTradeEndTime = data.NormalizeTimeHHMMSS(parsed.TradeEndTime)
						}
						for _, s := range tb.activeStrategies {
							if fb, ok := s.(*strategy.FakeBreakoutEngine); ok {
								if parsed.TradeEndTime != "" {
									fb.SetTradeEndTime(parsed.TradeEndTime)
								}
								gapUpMin := parsed.GapUpMinPct
								if gapUpMin < 0 {
									gapUpMin = 4.0
								}
								gapUpMax := parsed.GapUpMaxPct
								if gapUpMax <= 0 {
									gapUpMax = 8.0
								}
								gapDownMin := parsed.GapDownMinPct
								if gapDownMin < 0 {
									gapDownMin = 4.0
								}
								gapDownMax := parsed.GapDownMaxPct
								if gapDownMax <= 0 {
									gapDownMax = 8.0
								}
								maxConfirm := parsed.MaxConfirmationPct
								if maxConfirm <= 0 {
									maxConfirm = 1.0
								}
								masterWick := parsed.MasterMaxWickPct
								if masterWick <= 0 {
									masterWick = 40.0
								}
								fb.UpdateRules(
									gapUpMin,
									gapUpMax,
									gapDownMin,
									gapDownMax,
									maxConfirm,
									masterWick,
									parsed.TradeEndTime,
								)
								if parsed.MinCandlesToIgnore >= 0 {
									fb.MinCandlesToIgnore = parsed.MinCandlesToIgnore
								}
								if parsed.BreakoutBufferTicks > 0 {
									fb.SetBreakoutBufferTicks(parsed.BreakoutBufferTicks)
									tb.cfg.FBBreakoutBufferTicks = parsed.BreakoutBufferTicks
								}
								if parsed.LimitTimeoutSec > 0 {
									tb.cfg.FBLimitTimeoutSec = parsed.LimitTimeoutSec
								}
							}
						}
					} else if stratName == "VANDE_BHARAT_TRAP" {
						tb.cfg.VBTUseBrokerSL = parsed.UseBrokerSL
						if parsed.TradeEndTime != "" {
							tb.cfg.VBTTradeEndTime = data.NormalizeTimeHHMMSS(parsed.TradeEndTime)
						}
						for _, s := range tb.activeStrategies {
							if vbt, ok := s.(*strategy.VandeBharatTrapEngine); ok {
								if parsed.TradeEndTime != "" {
									vbt.SetTradeEndTime(parsed.TradeEndTime)
								}
								fakeMasterMax := parsed.FakeMasterMaxPct
								if fakeMasterMax <= 0 {
									fakeMasterMax = 3.0
								}
								masterMax := parsed.MasterMaxPct
								if masterMax <= 0 {
									masterMax = 1.8
								}
								slMin := parsed.SLMinPct
								if slMin <= 0 {
									slMin = 0.5
								}
								slMax := parsed.SLMaxPct
								if slMax <= 0 {
									slMax = 1.0
								}
								masterWick := parsed.MasterMaxWickPct
								if masterWick <= 0 {
									masterWick = 40.0
								}
								vbt.UpdateRules(
									fakeMasterMax,
									masterMax,
									slMin,
									slMax,
									masterWick,
								)
								if parsed.MinCandlesToIgnore >= 0 {
									vbt.MinCandlesToIgnore = parsed.MinCandlesToIgnore
								}
								if parsed.BreakoutBufferTicks > 0 {
									vbt.SetBreakoutBufferTicks(parsed.BreakoutBufferTicks)
									tb.cfg.VBTBreakoutBufferTicks = parsed.BreakoutBufferTicks
								}
								if parsed.LimitTimeoutSec > 0 {
									tb.cfg.VBTLimitTimeoutSec = parsed.LimitTimeoutSec
								}
							}
						}
					} else if stratName == "EMAS5_BREAKOUT" {
						tb.cfg.ES5UseBrokerSL = parsed.UseBrokerSL
						if parsed.TradeEndTime != "" {
							tb.cfg.ES5TradeEndTime = data.NormalizeTimeHHMMSS(parsed.TradeEndTime)
						}
						for _, s := range tb.activeStrategies {
							if es5, ok := s.(*strategy.EMAS5BreakoutEngine); ok {
								if parsed.TradeEndTime != "" {
									es5.SetTradeEndTime(parsed.TradeEndTime)
								}
								maxTrades := parsed.MaxTradesPerStock
								if maxTrades <= 0 {
									maxTrades = 2
								}
								rallyCandles := parsed.RallyCandles
								if rallyCandles <= 0 {
									rallyCandles = 5
								}
								minRebound := parsed.MinReboundPct
								if minRebound < 0 {
									minRebound = 0.5
								}
								masterMax := parsed.MasterMaxPct
								if masterMax <= 0 {
									masterMax = 2.0
								}
								maxInside := parsed.MaxInsideCandles
								if maxInside < 0 {
									maxInside = 1
								}
								confirmMax := parsed.ConfirmMaxPct
								if confirmMax <= 0 {
									confirmMax = 1.0
								}
								es5.UpdateRules(
									maxTrades,
									rallyCandles,
									minRebound,
									masterMax,
									maxInside,
									confirmMax,
									parsed.TradeEndTime,
								)
								if parsed.EMATouchBufferPct >= 0 {
									es5.SetEMATouchBufferPct(parsed.EMATouchBufferPct)
								}
								if parsed.SLBufferPct >= 0 {
									es5.SetSLBufferPct(parsed.SLBufferPct)
								}
								if parsed.MasterMaxWickPct > 0 {
									es5.SetMasterMaxWickPct(parsed.MasterMaxWickPct)
								}
								if parsed.MaxEntryDistancePct > 0 {
									es5.SetMaxEntryDistancePct(parsed.MaxEntryDistancePct)
								}
								if parsed.MaxSetupWaitCandles > 0 {
									es5.SetMaxSetupWaitCandles(parsed.MaxSetupWaitCandles)
								}
								if parsed.MinCandlesToIgnore >= 0 {
									es5.MinCandlesToIgnore = parsed.MinCandlesToIgnore
								}
								if parsed.MinPDHPDLRetracePct >= 0 {
									es5.SetMinPDHPDLRetracePct(parsed.MinPDHPDLRetracePct)
									tb.cfg.ES5MinPDHPDLRetracePct = parsed.MinPDHPDLRetracePct
								}
								if parsed.ConfirmMasterMultiplier > 0 {
									es5.SetConfirmMasterMultiplier(parsed.ConfirmMasterMultiplier)
									tb.cfg.ES5ConfirmMasterMultiplier = parsed.ConfirmMasterMultiplier
								}
								if parsed.ConfirmMasterMinSizePct > 0 {
									es5.SetConfirmMasterMinSizePct(parsed.ConfirmMasterMinSizePct)
									tb.cfg.ES5ConfirmMasterMinSizePct = parsed.ConfirmMasterMinSizePct
								}
								if parsed.BreakoutBufferPct > 0 {
									es5.SetBreakoutBufferPct(parsed.BreakoutBufferPct)
									tb.cfg.ES5BreakoutBufferPct = parsed.BreakoutBufferPct
								}
								if parsed.BreakoutBufferTicks > 0 {
									es5.SetBreakoutBufferTicks(parsed.BreakoutBufferTicks)
									tb.cfg.ES5BreakoutBufferTicks = parsed.BreakoutBufferTicks
								}
								if parsed.LimitTimeoutSec > 0 {
									tb.cfg.ES5LimitTimeoutSec = parsed.LimitTimeoutSec
								}
								es5.SetSLUseMasterCandle(parsed.SLUseMasterCandle)
								tb.cfg.ES5SLUseMasterCandle = parsed.SLUseMasterCandle
							}
						}
					}
				}
			}
		}

		if v := tStratMap["lv_attached_rr_strategy"]; v != "" && stratRRMap["LOW_VOLUME"] == "" {
			stratRRMap["LOW_VOLUME"] = v
		}
		if v := tStratMap["vb_attached_rr_strategy"]; v != "" && stratRRMap["VANDE_BHARAT"] == "" {
			stratRRMap["VANDE_BHARAT"] = v
		}
		if v := tStratMap["fb_attached_rr_strategy"]; v != "" && stratRRMap["FAKE_BREAKOUT"] == "" {
			stratRRMap["FAKE_BREAKOUT"] = v
		}
		if v := tStratMap["vbt_attached_rr_strategy"]; v != "" && stratRRMap["VANDE_BHARAT_TRAP"] == "" {
			stratRRMap["VANDE_BHARAT_TRAP"] = v
		}
		if v := tStratMap["es5_attached_rr_strategy"]; v != "" && stratRRMap["EMAS5_BREAKOUT"] == "" {
			stratRRMap["EMAS5_BREAKOUT"] = v
		}
		if v := tStratMap["es5_attached_selection_strategies"]; v != "" && len(stratMultiSel["EMAS5_BREAKOUT"]) == 0 {
			var sels []string
			for _, s := range strings.Split(v, ",") {
				if norm := selection.NormalizeSelectorName(s); norm != "" {
					sels = append(sels, norm)
				}
			}
			if len(sels) > 0 {
				stratMultiSel["EMAS5_BREAKOUT"] = sels
			}
		}
		if v := tStratMap["vbt_attached_selection_strategies"]; v != "" && len(stratMultiSel["VANDE_BHARAT_TRAP"]) == 0 {
			var sels []string
			for _, s := range strings.Split(v, ",") {
				if norm := selection.NormalizeSelectorName(s); norm != "" {
					sels = append(sels, norm)
				}
			}
			if len(sels) > 0 {
				stratMultiSel["VANDE_BHARAT_TRAP"] = sels
			}
		}
		if v := tStratMap["lv_attached_selection_strategies"]; v != "" && len(stratMultiSel["LOW_VOLUME"]) == 0 {
			var sels []string
			for _, s := range strings.Split(v, ",") {
				if norm := selection.NormalizeSelectorName(s); norm != "" {
					sels = append(sels, norm)
				}
			}
			if len(sels) > 0 {
				stratMultiSel["LOW_VOLUME"] = sels
			}
		}
		if v := tStratMap["vb_attached_selection_strategies"]; v != "" && len(stratMultiSel["VANDE_BHARAT"]) == 0 {
			var sels []string
			for _, s := range strings.Split(v, ",") {
				if norm := selection.NormalizeSelectorName(s); norm != "" {
					sels = append(sels, norm)
				}
			}
			if len(sels) > 0 {
				stratMultiSel["VANDE_BHARAT"] = sels
			}
		}
		if v := tStratMap["fb_attached_selection_strategies"]; v != "" && len(stratMultiSel["FAKE_BREAKOUT"]) == 0 {
			var sels []string
			for _, s := range strings.Split(v, ",") {
				if norm := selection.NormalizeSelectorName(s); norm != "" {
					sels = append(sels, norm)
				}
			}
			if len(sels) > 0 {
				stratMultiSel["FAKE_BREAKOUT"] = sels
			}
		}
		if v, ok := tStratMap["lv_require_ifp_validation"]; ok {
			stratRequireIFPMap["LOW_VOLUME"] = strings.ToLower(v) == "true"
		}
		if v, ok := tStratMap["vb_require_ifp_validation"]; ok {
			stratRequireIFPMap["VANDE_BHARAT"] = strings.ToLower(v) == "true"
		}
		if v, ok := tStratMap["fb_require_ifp_validation"]; ok {
			stratRequireIFPMap["FAKE_BREAKOUT"] = strings.ToLower(v) == "true"
		}
		if v, ok := tStratMap["vbt_require_ifp_validation"]; ok {
			stratRequireIFPMap["VANDE_BHARAT_TRAP"] = strings.ToLower(v) == "true"
		}
		if v, ok := tStratMap["es5_require_ifp_validation"]; ok {
			stratRequireIFPMap["EMAS5_BREAKOUT"] = strings.ToLower(v) == "true"
		}
	}

	eqCfgMap := sysConfigs["EQUITY_STRATEGY"]
	if eqCfgMap != nil {
		var mMax, slMin, slMax, mWick, minGap float64
		if v, err := strconv.ParseFloat(eqCfgMap["vb_master_max_pct"], 64); err == nil && v > 0 {
			mMax = v
			tb.cfg.VBMasterMaxPct = v
		}
		if v, err := strconv.ParseFloat(eqCfgMap["vb_sl_min_pct"], 64); err == nil && v > 0 {
			slMin = v
			tb.cfg.VBSLMinPct = v
		} else if v, err := strconv.ParseFloat(eqCfgMap["vb_confirm_min_pct"], 64); err == nil && v > 0 {
			slMin = v
			tb.cfg.VBSLMinPct = v
		}
		if v, err := strconv.ParseFloat(eqCfgMap["vb_sl_max_pct"], 64); err == nil && v > 0 {
			slMax = v
			tb.cfg.VBSLMaxPct = v
		} else if v, err := strconv.ParseFloat(eqCfgMap["vb_confirm_max_pct"], 64); err == nil && v > 0 {
			slMax = v
			tb.cfg.VBSLMaxPct = v
		}
		if v, err := strconv.ParseFloat(eqCfgMap["vb_master_max_wick_pct"], 64); err == nil && v > 0 {
			mWick = v
			tb.cfg.VBMasterMaxWickPct = v
		}
		hasMinGap := false
		if v, err := strconv.ParseFloat(eqCfgMap["vb_min_gap_pct"], 64); err == nil && v >= 0 {
			minGap = v
			hasMinGap = true
			tb.cfg.VBMinGapPct = v
		}
		if mMax > 0 || slMin > 0 || slMax > 0 || mWick > 0 || hasMinGap {
			for _, s := range tb.activeStrategies {
				if vb, ok := s.(*strategy.VandeBharatEngine); ok {
					vb.UpdateRules(mMax, slMin, slMax, mWick, minGap)
				}
			}
		}

		var fbGapUpMin, fbGapUpMax, fbGapDownMin, fbGapDownMax, fbMaxConfirm, fbMasterWick float64
		if v, err := strconv.ParseFloat(eqCfgMap["fb_gap_up_min_pct"], 64); err == nil && v > 0 {
			fbGapUpMin = v
			tb.cfg.FBGapUpMinPct = v
		}
		if v, err := strconv.ParseFloat(eqCfgMap["fb_gap_up_max_pct"], 64); err == nil && v > 0 {
			fbGapUpMax = v
			tb.cfg.FBGapUpMaxPct = v
		}
		if v, err := strconv.ParseFloat(eqCfgMap["fb_gap_down_min_pct"], 64); err == nil && v > 0 {
			fbGapDownMin = v
			tb.cfg.FBGapDownMinPct = v
		}
		if v, err := strconv.ParseFloat(eqCfgMap["fb_gap_down_max_pct"], 64); err == nil && v > 0 {
			fbGapDownMax = v
			tb.cfg.FBGapDownMaxPct = v
		}
		if v, err := strconv.ParseFloat(eqCfgMap["fb_max_confirmation_pct"], 64); err == nil && v > 0 {
			fbMaxConfirm = v
			tb.cfg.FBMaxConfirmationPct = v
		}
		if v, err := strconv.ParseFloat(eqCfgMap["fb_master_max_wick_pct"], 64); err == nil && v > 0 {
			fbMasterWick = v
			tb.cfg.FBMasterMaxWickPct = v
		}
		if v := eqCfgMap["fb_trade_end_time"]; v != "" {
			tb.cfg.FBTradeEndTime = v
		}
		if fbGapUpMin > 0 || fbGapUpMax > 0 || fbGapDownMin > 0 || fbGapDownMax > 0 || fbMaxConfirm > 0 || fbMasterWick > 0 || tb.cfg.FBTradeEndTime != "" {
			for _, s := range tb.activeStrategies {
				if fb, ok := s.(*strategy.FakeBreakoutEngine); ok {
					fb.UpdateRules(fbGapUpMin, fbGapUpMax, fbGapDownMin, fbGapDownMax, fbMaxConfirm, fbMasterWick, tb.cfg.FBTradeEndTime)
				}
			}
		}
		var vbtFakeMasterMax, vbtMasterMax, vbtSLMin, vbtSLMax, vbtMasterWick float64
		if v, err := strconv.ParseFloat(eqCfgMap["vbt_fake_master_max_pct"], 64); err == nil && v > 0 {
			vbtFakeMasterMax = v
			tb.cfg.VBTFakeMasterMaxPct = v
		}
		if v, err := strconv.ParseFloat(eqCfgMap["vbt_master_max_pct"], 64); err == nil && v > 0 {
			vbtMasterMax = v
			tb.cfg.VBTMasterMaxPct = v
		}
		if v, err := strconv.ParseFloat(eqCfgMap["vbt_sl_min_pct"], 64); err == nil && v > 0 {
			vbtSLMin = v
			tb.cfg.VBTSLMinPct = v
		}
		if v, err := strconv.ParseFloat(eqCfgMap["vbt_sl_max_pct"], 64); err == nil && v > 0 {
			vbtSLMax = v
			tb.cfg.VBTSLMaxPct = v
		}
		if v, err := strconv.ParseFloat(eqCfgMap["vbt_master_max_wick_pct"], 64); err == nil && v > 0 {
			vbtMasterWick = v
			tb.cfg.VBTMasterMaxWickPct = v
		}
		if vbtFakeMasterMax > 0 || vbtMasterMax > 0 || vbtSLMin > 0 || vbtSLMax > 0 || vbtMasterWick > 0 {
			for _, s := range tb.activeStrategies {
				if vbt, ok := s.(*strategy.VandeBharatTrapEngine); ok {
					vbt.UpdateRules(vbtFakeMasterMax, vbtMasterMax, vbtSLMin, vbtSLMax, vbtMasterWick)
				}
			}
		}

		var es5MaxTrades, es5RallyCandles, es5MaxInside int
		var es5MinRebound, es5MasterMax, es5ConfirmMax float64
		if v, err := strconv.Atoi(eqCfgMap["es5_max_trades_per_stock"]); err == nil && v > 0 {
			es5MaxTrades = v
			tb.cfg.ES5MaxTradesPerStock = v
		}
		if v, err := strconv.Atoi(eqCfgMap["es5_rally_candles"]); err == nil && v > 0 {
			es5RallyCandles = v
			tb.cfg.ES5RallyCandles = v
		}
		if v, err := strconv.ParseFloat(eqCfgMap["es5_min_rebound_pct"], 64); err == nil && v >= 0 {
			es5MinRebound = v
			tb.cfg.ES5MinReboundPct = v
		}
		if v, err := strconv.ParseFloat(eqCfgMap["es5_master_max_pct"], 64); err == nil && v > 0 {
			es5MasterMax = v
			tb.cfg.ES5MasterMaxPct = v
		}
		if v, err := strconv.Atoi(eqCfgMap["es5_max_inside_candles"]); err == nil && v >= 0 {
			es5MaxInside = v
			tb.cfg.ES5MaxInsideCandles = v
		}
		if v, err := strconv.ParseFloat(eqCfgMap["es5_confirm_max_pct"], 64); err == nil && v > 0 {
			es5ConfirmMax = v
			tb.cfg.ES5ConfirmMaxPct = v
		}
		if v, err := strconv.ParseFloat(eqCfgMap["es5_confirm_master_multiplier"], 64); err == nil && v > 0 {
			tb.cfg.ES5ConfirmMasterMultiplier = v
			for _, s := range tb.activeStrategies {
				if es5, ok := s.(*strategy.EMAS5BreakoutEngine); ok {
					es5.SetConfirmMasterMultiplier(v)
				}
			}
		}
		if v, err := strconv.ParseFloat(eqCfgMap["es5_confirm_master_min_size_pct"], 64); err == nil && v > 0 {
			tb.cfg.ES5ConfirmMasterMinSizePct = v
			for _, s := range tb.activeStrategies {
				if es5, ok := s.(*strategy.EMAS5BreakoutEngine); ok {
					es5.SetConfirmMasterMinSizePct(v)
				}
			}
		}
		if es5MaxTrades > 0 || es5RallyCandles > 0 || es5MinRebound > 0 || es5MasterMax > 0 || es5MaxInside > 0 || es5ConfirmMax > 0 || tb.cfg.ES5TradeEndTime != "" {
			for _, s := range tb.activeStrategies {
				if es5, ok := s.(*strategy.EMAS5BreakoutEngine); ok {
					es5.UpdateRules(es5MaxTrades, es5RallyCandles, es5MinRebound, es5MasterMax, es5MaxInside, es5ConfirmMax, tb.cfg.ES5TradeEndTime)
				}
			}
		}
		if v, err := strconv.ParseFloat(eqCfgMap["es5_ema_touch_buffer_pct"], 64); err == nil && v >= 0 {
			tb.cfg.ES5EMATouchBufferPct = v
			for _, s := range tb.activeStrategies {
				if es5, ok := s.(*strategy.EMAS5BreakoutEngine); ok {
					es5.SetEMATouchBufferPct(v)
				}
			}
		}
		if v, err := strconv.ParseFloat(eqCfgMap["es5_master_max_wick_pct"], 64); err == nil && v > 0 {
			tb.cfg.ES5MasterMaxWickPct = v
			for _, s := range tb.activeStrategies {
				if es5, ok := s.(*strategy.EMAS5BreakoutEngine); ok {
					es5.SetMasterMaxWickPct(v)
				}
			}
		}
		if v, err := strconv.ParseFloat(eqCfgMap["es5_max_entry_distance_pct"], 64); err == nil && v > 0 {
			tb.cfg.ES5MaxEntryDistancePct = v
			for _, s := range tb.activeStrategies {
				if es5, ok := s.(*strategy.EMAS5BreakoutEngine); ok {
					es5.SetMaxEntryDistancePct(v)
				}
			}
		}
		if v, err := strconv.Atoi(eqCfgMap["es5_max_setup_wait_candles"]); err == nil && v > 0 {
			tb.cfg.ES5MaxSetupWaitCandles = v
			for _, s := range tb.activeStrategies {
				if es5, ok := s.(*strategy.EMAS5BreakoutEngine); ok {
					es5.SetMaxSetupWaitCandles(v)
				}
			}
		}
		if v, err := strconv.ParseFloat(eqCfgMap["es5_min_pdh_pdl_retrace_pct"], 64); err == nil && v >= 0 {
			tb.cfg.ES5MinPDHPDLRetracePct = v
			for _, s := range tb.activeStrategies {
				if es5, ok := s.(*strategy.EMAS5BreakoutEngine); ok {
					es5.SetMinPDHPDLRetracePct(v)
				}
			}
		}
		if v, err := strconv.ParseFloat(eqCfgMap["es5_arc_bounce_tolerance_pct"], 64); err == nil && v >= 0 {
			tb.cfg.ES5ArcBounceTolerancePct = v
			for _, s := range tb.activeStrategies {
				if es5, ok := s.(*strategy.EMAS5BreakoutEngine); ok {
					es5.SetArcBounceTolerancePct(v)
				}
			}
		}
		if v, err := strconv.ParseFloat(eqCfgMap["es5_breakout_buffer_pct"], 64); err == nil && v >= 0 {
			tb.cfg.ES5BreakoutBufferPct = v
			for _, s := range tb.activeStrategies {
				if es5, ok := s.(*strategy.EMAS5BreakoutEngine); ok {
					es5.SetBreakoutBufferPct(v)
				}
			}
		}
		if v, err := strconv.Atoi(eqCfgMap["es5_breakout_buffer_ticks"]); err == nil && v >= 0 {
			tb.cfg.ES5BreakoutBufferTicks = v
			for _, s := range tb.activeStrategies {
				if es5, ok := s.(*strategy.EMAS5BreakoutEngine); ok {
					es5.SetBreakoutBufferTicks(v)
				}
			}
		}
		if v, err := strconv.Atoi(eqCfgMap["vb_breakout_buffer_ticks"]); err == nil && v >= 0 {
			tb.cfg.VBBreakoutBufferTicks = v
			for _, s := range tb.activeStrategies {
				if vb, ok := s.(*strategy.VandeBharatEngine); ok {
					vb.SetBreakoutBufferTicks(v)
				}
			}
		}
		if v, err := strconv.Atoi(eqCfgMap["vbt_breakout_buffer_ticks"]); err == nil && v >= 0 {
			tb.cfg.VBTBreakoutBufferTicks = v
			for _, s := range tb.activeStrategies {
				if vbt, ok := s.(*strategy.VandeBharatTrapEngine); ok {
					vbt.SetBreakoutBufferTicks(v)
				}
			}
		}
		if v, err := strconv.Atoi(eqCfgMap["fb_breakout_buffer_ticks"]); err == nil && v >= 0 {
			tb.cfg.FBBreakoutBufferTicks = v
			for _, s := range tb.activeStrategies {
				if fb, ok := s.(*strategy.FakeBreakoutEngine); ok {
					fb.SetBreakoutBufferTicks(v)
				}
			}
		}
		if v, err := strconv.Atoi(eqCfgMap["lv_breakout_buffer_ticks"]); err == nil && v >= 0 {
			tb.cfg.LVBreakoutBufferTicks = v
			for _, s := range tb.activeStrategies {
				if lv, ok := s.(*strategy.LowVolumeEngine); ok {
					lv.SetBreakoutBufferTicks(v)
				}
			}
		}
		if v, err := strconv.Atoi(eqCfgMap["es5_limit_timeout_sec"]); err == nil && v > 0 {
			tb.cfg.ES5LimitTimeoutSec = v
		}
		if v, err := strconv.Atoi(eqCfgMap["vb_limit_timeout_sec"]); err == nil && v > 0 {
			tb.cfg.VBLimitTimeoutSec = v
		}
		if v, err := strconv.Atoi(eqCfgMap["vbt_limit_timeout_sec"]); err == nil && v > 0 {
			tb.cfg.VBTLimitTimeoutSec = v
		}
		if v, err := strconv.Atoi(eqCfgMap["fb_limit_timeout_sec"]); err == nil && v > 0 {
			tb.cfg.FBLimitTimeoutSec = v
		}
		if v, err := strconv.Atoi(eqCfgMap["lv_limit_timeout_sec"]); err == nil && v > 0 {
			tb.cfg.LVLimitTimeoutSec = v
		}
		if v, ok := eqCfgMap["es5_cancel_on_next_candle"]; ok {
			tb.cfg.ES5CancelOnNextCandle = strings.ToLower(v) == "true"
		}
		if v, ok := eqCfgMap["vb_cancel_on_next_candle"]; ok {
			tb.cfg.VBCancelOnNextCandle = strings.ToLower(v) == "true"
		}
		if v, ok := eqCfgMap["vbt_cancel_on_next_candle"]; ok {
			tb.cfg.VBTCancelOnNextCandle = strings.ToLower(v) == "true"
		}
		if v, ok := eqCfgMap["fb_cancel_on_next_candle"]; ok {
			tb.cfg.FBCancelOnNextCandle = strings.ToLower(v) == "true"
		}
		if v, ok := eqCfgMap["lv_cancel_on_next_candle"]; ok {
			tb.cfg.LVCancelOnNextCandle = strings.ToLower(v) == "true"
		}
		if v, err := strconv.ParseFloat(eqCfgMap["es5_confirm_master_multiplier"], 64); err == nil && v > 0 {
			tb.cfg.ES5ConfirmMasterMultiplier = v
			for _, s := range tb.activeStrategies {
				if es5, ok := s.(*strategy.EMAS5BreakoutEngine); ok {
					es5.SetConfirmMasterMultiplier(v)
				}
			}
		}

		if v := eqCfgMap["lv_candle_timeframe"]; v != "" {
			v = data.NormalizeCandleTimeframe(v)
			tb.cfg.LVCandleTimeframe = v
			for _, s := range tb.activeStrategies {
				if s.Name() == "LOW_VOLUME" {
					s.SetCandleTimeFrame(v)
				}
			}
		}
		if v := eqCfgMap["vb_candle_timeframe"]; v != "" {
			v = data.NormalizeCandleTimeframe(v)
			tb.cfg.VBCandleTimeframe = v
			for _, s := range tb.activeStrategies {
				if s.Name() == "VANDE_BHARAT" {
					s.SetCandleTimeFrame(v)
				}
			}
		}
		if v := eqCfgMap["fb_candle_timeframe"]; v != "" {
			v = data.NormalizeCandleTimeframe(v)
			tb.cfg.FBCandleTimeframe = v
			for _, s := range tb.activeStrategies {
				if s.Name() == "FAKE_BREAKOUT" {
					s.SetCandleTimeFrame(v)
				}
			}
		}
		if v := eqCfgMap["vbt_candle_timeframe"]; v != "" {
			v = data.NormalizeCandleTimeframe(v)
			tb.cfg.VBTCandleTimeframe = v
			for _, s := range tb.activeStrategies {
				if s.Name() == "VANDE_BHARAT_TRAP" {
					s.SetCandleTimeFrame(v)
				}
			}
		}
		if v := eqCfgMap["es5_candle_timeframe"]; v != "" {
			v = data.NormalizeCandleTimeframe(v)
			tb.cfg.ES5CandleTimeframe = v
			for _, s := range tb.activeStrategies {
				if s.Name() == "EMAS5_BREAKOUT" {
					s.SetCandleTimeFrame(v)
				}
			}
		}
		if v := eqCfgMap["lv_trade_end_time"]; v != "" {
			tb.cfg.LVTradeEndTime = data.NormalizeTimeHHMMSS(v)
			for _, s := range tb.activeStrategies {
				if s.Name() == "LOW_VOLUME" {
					s.SetTradeEndTime(tb.cfg.LVTradeEndTime)
				}
			}
		}
		if v := eqCfgMap["vb_trade_end_time"]; v != "" {
			tb.cfg.VBTradeEndTime = data.NormalizeTimeHHMMSS(v)
			for _, s := range tb.activeStrategies {
				if s.Name() == "VANDE_BHARAT" {
					s.SetTradeEndTime(tb.cfg.VBTradeEndTime)
				}
			}
		}
		if v := eqCfgMap["vbt_trade_end_time"]; v != "" {
			tb.cfg.VBTTradeEndTime = data.NormalizeTimeHHMMSS(v)
			for _, s := range tb.activeStrategies {
				if s.Name() == "VANDE_BHARAT_TRAP" {
					s.SetTradeEndTime(tb.cfg.VBTTradeEndTime)
				}
			}
		}
		if v := eqCfgMap["es5_trade_end_time"]; v != "" {
			tb.cfg.ES5TradeEndTime = data.NormalizeTimeHHMMSS(v)
			for _, s := range tb.activeStrategies {
				if s.Name() == "EMAS5_BREAKOUT" {
					s.SetTradeEndTime(tb.cfg.ES5TradeEndTime)
				}
			}
		}
		if v, err := strconv.ParseFloat(eqCfgMap["risk_per_trade_inr"], 64); err == nil && v > 0 {
			tb.cfg.RiskPerTrade = v
			tb.cfg.MaxCapitalPerTrade = v
		}
		if v, err := strconv.ParseFloat(eqCfgMap["capital_inr"], 64); err == nil && v > 0 {
			tb.cfg.InitialCapital = v
		}
		if v, err := strconv.Atoi(eqCfgMap["max_trades_per_day"]); err == nil && v > 0 {
			tb.cfg.MaxTradesPerDay = v
			if tb.riskMgr != nil {
				tb.riskMgr.SetMaxTradesPerDay(v)
			}
		}
		if v, err := strconv.Atoi(eqCfgMap["max_holding_time_min"]); err == nil && v > 0 {
			tb.cfg.MaxHoldingTimeMin = v
			if tb.riskMgr != nil {
				tb.riskMgr.SetMaxHoldingTimeMin(v)
			}
		}
		if v, err := strconv.Atoi(eqCfgMap["max_order_retries"]); err == nil {
			clamped := config.ClampOrderRetries(v)
			tb.cfg.MaxOrderRetries = clamped
			if tb.execMgr != nil {
				tb.execMgr.SetMaxRetries(clamped)
			}
		}
		if v, err := strconv.ParseFloat(eqCfgMap["max_daily_loss_amount"], 64); err == nil && v >= 0 {
			tb.cfg.MaxDailyLossAmount = v
			if tb.riskMgr != nil {
				tb.riskMgr.SetMaxDailyLossAmount(v)
			}
		}
		if v, err := strconv.Atoi(eqCfgMap["max_loss_streaks"]); err == nil && v > 0 {
			tb.cfg.MaxLossStreaks = v
			if tb.riskMgr != nil {
				tb.riskMgr.SetMaxLossStreaks(v)
			}
		}
		if v, ok := eqCfgMap["enable_live_trading"]; ok {
			tb.cfg.LiveTrading = strings.ToLower(v) == "true"
			if tb.execMgr != nil {
				tb.execMgr.LiveTrading = tb.cfg.LiveTrading
			}
		}
		if v, ok := eqCfgMap["default_order_type"]; ok && v != "" {
			tb.cfg.DefaultOrderType = strings.ToUpper(v)
		}
		if v, err := strconv.ParseFloat(eqCfgMap["limit_buffer_pct"], 64); err == nil && v >= 0 {
			tb.cfg.LimitBufferPct = v
		}
		if v, ok := eqCfgMap["entry_limit_mode"]; ok && v != "" {
			tb.cfg.EntryLimitMode = strings.ToUpper(strings.TrimSpace(v))
		}
		if v, ok := eqCfgMap["entry_limit_anchor"]; ok && v != "" {
			tb.cfg.EntryLimitAnchor = strings.ToUpper(strings.TrimSpace(v))
		}
		if v, ok := eqCfgMap["entry_limit_offset_ticks"]; ok {
			if ticks, err := strconv.Atoi(v); err == nil {
				tb.cfg.EntryLimitOffsetTicks = ticks
			}
		}
		if v, ok := eqCfgMap["entry_limit_max_chase_ticks"]; ok {
			if ticks, err := strconv.Atoi(v); err == nil && ticks >= 0 {
				tb.cfg.EntryLimitMaxChaseTicks = ticks
			}
		}
		if v, ok := eqCfgMap["entry_limit_timeout_sec"]; ok {
			if sec, err := strconv.Atoi(v); err == nil && sec > 0 {
				tb.cfg.EntryLimitTimeoutSec = sec
			}
		}
		if v, ok := eqCfgMap["entry_cancel_on_next_candle"]; ok {
			tb.cfg.EntryCancelOnNextCandle = strings.ToLower(v) == "true"
		}
		if v, err := strconv.ParseFloat(eqCfgMap["sl_buffer_pct"], 64); err == nil && v >= 0 {
			tb.cfg.SLBufferPct = v
		}
		if v, err := strconv.ParseFloat(eqCfgMap["lv_sl_buffer_pct"], 64); err == nil && v >= 0 {
			tb.cfg.SLBufferPct = v
		}
		if v, err := strconv.ParseFloat(eqCfgMap["vb_sl_buffer_pct"], 64); err == nil && v >= 0 {
			tb.cfg.VBSLBufferPct = v
		}
		if v, err := strconv.ParseFloat(eqCfgMap["fb_sl_buffer_pct"], 64); err == nil && v >= 0 {
			tb.cfg.FBSLBufferPct = v
		}
		if v, err := strconv.ParseFloat(eqCfgMap["vbt_sl_buffer_pct"], 64); err == nil && v >= 0 {
			tb.cfg.VBTSLBufferPct = v
		}
		if v, err := strconv.ParseFloat(eqCfgMap["es5_sl_buffer_pct"], 64); err == nil && v >= 0 {
			tb.cfg.ES5SLBufferPct = v
			for _, s := range tb.activeStrategies {
				if es5, ok := s.(*strategy.EMAS5BreakoutEngine); ok {
					es5.SetSLBufferPct(v)
				}
			}
		}
		if v, ok := eqCfgMap["lv_use_broker_sl"]; ok {
			tb.cfg.LVUseBrokerSL = strings.ToLower(v) == "true"
		}
		if v, ok := eqCfgMap["vb_use_broker_sl"]; ok {
			tb.cfg.VBUseBrokerSL = strings.ToLower(v) == "true"
		}
		if v, ok := eqCfgMap["fb_use_broker_sl"]; ok {
			tb.cfg.FBUseBrokerSL = strings.ToLower(v) == "true"
		}
		if v, ok := eqCfgMap["vbt_use_broker_sl"]; ok {
			tb.cfg.VBTUseBrokerSL = strings.ToLower(v) == "true"
		}
		if v, ok := eqCfgMap["es5_use_broker_sl"]; ok {
			tb.cfg.ES5UseBrokerSL = strings.ToLower(v) == "true"
		}
		if v, ok := eqCfgMap["es5_sl_use_master_candle"]; ok {
			tb.cfg.ES5SLUseMasterCandle = strings.ToLower(v) == "true"
			for _, s := range tb.activeStrategies {
				if es5, ok := s.(*strategy.EMAS5BreakoutEngine); ok {
					es5.SetSLUseMasterCandle(tb.cfg.ES5SLUseMasterCandle)
				}
			}
		}
		if v := eqCfgMap["auto_square_off_time"]; v != "" {
			tb.cfg.AutoSquareOffTime = data.NormalizeTimeHHMMSS(v)
		}
		if v, ok := eqCfgMap["market_trend_alignment_enabled"]; ok {
			tb.cfg.MarketTrendAlignmentEnabled = strings.ToLower(v) == "true"
		}
		if v, ok := eqCfgMap["vb_enforce_market_trend"]; ok {
			tb.cfg.VBEnforceMarketTrend = strings.ToLower(v) == "true"
		}
		if v, ok := eqCfgMap["lv_enforce_market_trend"]; ok {
			tb.cfg.LVEnforceMarketTrend = strings.ToLower(v) == "true"
		}
		if v, ok := eqCfgMap["es5_enforce_market_trend"]; ok {
			tb.cfg.ES5EnforceMarketTrend = strings.ToLower(v) == "true"
		}
		if v, ok := eqCfgMap["vbt_enforce_market_trend"]; ok {
			tb.cfg.VBTEnforceMarketTrend = strings.ToLower(v) == "true"
		}
		if v, ok := eqCfgMap["fb_enforce_market_trend"]; ok {
			tb.cfg.FBEnforceMarketTrend = strings.ToLower(v) == "true"
		}
	}

	// 2b. Load Manual Trading Strategy Configs
	manualRRStrategy := "PARTIAL_BOOK_COST_SL"
	if tb.cfg.ManualTradeAttachedRRStrategy != "" {
		manualRRStrategy = tb.cfg.ManualTradeAttachedRRStrategy
	}
	if manCfgMap := sysConfigs["MANUAL_TRADING"]; manCfgMap != nil {
		if v, ok := manCfgMap["manual_trade_attached_rr_strategy"]; ok && v != "" {
			manualRRStrategy = strings.ToUpper(v)
			tb.cfg.ManualTradeAttachedRRStrategy = manualRRStrategy
		}
		if v, ok := manCfgMap["manual_trade_sync_enabled"]; ok {
			tb.cfg.ManualTradeSyncEnabled = strings.ToLower(v) == "true"
		}
		if v, err := strconv.Atoi(manCfgMap["manual_trade_poll_minutes"]); err == nil && v > 0 {
			tb.cfg.ManualTradePollMinutes = v
		}
		if v, err := strconv.ParseFloat(manCfgMap["manual_trade_rr_ratio"], 64); err == nil && v > 0 {
			tb.cfg.ManualTradeRRRatio = v
		}
		if v, err := strconv.ParseFloat(manCfgMap["manual_trade_partial_exit_pct"], 64); err == nil && v > 0 {
			tb.cfg.ManualTradePartialExitPct = v
		}
		if v, err := strconv.ParseFloat(manCfgMap["manual_trade_default_sl_pct"], 64); err == nil && v > 0 {
			tb.cfg.ManualTradeDefaultSLPct = v
		}
		if v, ok := manCfgMap["manual_trade_move_sl_to_cost"]; ok {
			tb.cfg.ManualTradeMoveSLToCost = strings.ToLower(v) == "true"
		}
		if v, err := strconv.ParseFloat(manCfgMap["manual_trade_cost_buffer_pct"], 64); err == nil {
			tb.cfg.ManualTradeCostBufferPct = v
		}
		if v, ok := manCfgMap["manual_trade_use_broker_sl"]; ok {
			tb.cfg.ManualTradeUseBrokerSL = strings.ToLower(v) == "true"
		}
	}

	// Safe fallback defaults strictly applied ONLY when a strategy is completely absent from database configurations
	if stratRRMap["LOW_VOLUME"] == "" {
		stratRRMap["LOW_VOLUME"] = "PARTIAL_BOOK_COST_SL"
	}
	if stratRRMap["VANDE_BHARAT"] == "" {
		stratRRMap["VANDE_BHARAT"] = "DYNAMIC_TRAILING_SL"
	}
	if stratRRMap["FAKE_BREAKOUT"] == "" {
		stratRRMap["FAKE_BREAKOUT"] = "DYNAMIC_TRAILING_SL"
	}
	if stratRRMap["VANDE_BHARAT_TRAP"] == "" {
		stratRRMap["VANDE_BHARAT_TRAP"] = "DYNAMIC_TRAILING_SL"
	}
	if stratRRMap["EMAS5_BREAKOUT"] == "" {
		stratRRMap["EMAS5_BREAKOUT"] = "PARTIAL_BOOK_COST_SL"
	}
	if manualRRStrategy != "" {
		stratRRMap["MANUAL"] = manualRRStrategy
	} else if stratRRMap["MANUAL"] == "" {
		stratRRMap["MANUAL"] = "PARTIAL_BOOK_COST_SL"
	}

	if len(stratMultiSel["LOW_VOLUME"]) == 0 {
		stratMultiSel["LOW_VOLUME"] = []string{"FO"}
	}
	if len(stratMultiSel["VANDE_BHARAT"]) == 0 {
		stratMultiSel["VANDE_BHARAT"] = []string{"FO", "SECTOR"}
	}
	if len(stratMultiSel["FAKE_BREAKOUT"]) == 0 {
		stratMultiSel["FAKE_BREAKOUT"] = []string{"FO", "SECTOR"}
	}
	if len(stratMultiSel["VANDE_BHARAT_TRAP"]) == 0 {
		stratMultiSel["VANDE_BHARAT_TRAP"] = []string{"FO", "SECTOR"}
	}
	if len(stratMultiSel["EMAS5_BREAKOUT"]) == 0 {
		stratMultiSel["EMAS5_BREAKOUT"] = []string{"FO", "SECTOR"}
	}

	tb.strategyRRMapMutex.Lock()
	tb.strategyRRMap = stratRRMap
	tb.strategyRRMapMutex.Unlock()

	tb.strategyMultiSelMapMutex.Lock()
	tb.strategyMultiSelMap = stratMultiSel
	tb.strategyMultiSelMapMutex.Unlock()

	tb.strategyRequireIFPMapMutex.Lock()
	tb.strategyRequireIFPMap = stratRequireIFPMap
	tb.strategyRequireIFPMapMutex.Unlock()

	tb.strategyEnforceMarketTrendMapMutex.Lock()
	tb.strategyEnforceMarketTrendMap = stratEnforceMarketTrendMap
	tb.strategyEnforceMarketTrendMapMutex.Unlock()

	tb.strategyEnabledMapMutex.Lock()
	tb.strategyEnabledMap = stratEnabledMap
	tb.strategyEnabledMapMutex.Unlock()

	tb.strategyPaperModeMapMutex.Lock()
	tb.strategyPaperModeMap = stratPaperModeMap
	tb.strategyPaperModeMapMutex.Unlock()

	if tb.riskMgr != nil {
		tb.riskMgr.SetRiskRewardStrategies(rrStrategies, stratRRMap)
	}

	// 3. Load Stock Selection Strategy Configs (Ranks & Level Shifts)
	selCfgMap := sysConfigs["STOCK_SELECTION_STRATEGIES"]
	if selCfgMap != nil {
		tb.stockSelectionConfigsMutex.Lock()
		for code, defCfg := range selection.DefaultStockSelectionConfigs() {
			cfg := defCfg

			// Check JSON unmarshaling by exact key code first
			if rawJSON, ok := selCfgMap[code]; ok && rawJSON != "" && strings.HasPrefix(strings.TrimSpace(rawJSON), "{") {
				_ = json.Unmarshal([]byte(rawJSON), &cfg)
			} else {
				prefix := strings.ToLower(code)
				if v, ok := selCfgMap[prefix+"_enabled"]; ok {
					cfg.Enabled = strings.ToLower(v) == "true"
				}
				if v, err := strconv.Atoi(selCfgMap[prefix+"_rank"]); err == nil && v > 0 {
					cfg.PriorityRank = v
				}
				if v, err := strconv.ParseFloat(selCfgMap[prefix+"_shift_pct"], 64); err == nil {
					cfg.LevelShiftPct = v
				}
				if v, err := strconv.Atoi(selCfgMap[prefix+"_size"]); err == nil && v > 0 {
					cfg.WatchlistSize = v
				}
			}
			tb.stockSelectionConfigs[code] = cfg
		}
		tb.stockSelectionConfigsMutex.Unlock()
	}

	// 4. Load SYSTEM Configs (Broad aggregation times & restart gates)
	if selGenMap := sysConfigs["SELECTION"]; selGenMap != nil {
		autoEn := true
		if v, ok := selGenMap["vol_spike_auto_select_enabled"]; ok && v != "" {
			autoEn = strings.ToLower(strings.TrimSpace(v)) != "false"
		}
		minMult := 2.0
		if v, ok := selGenMap["vol_spike_min_multiplier"]; ok && v != "" {
			if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && f >= 1.1 {
				minMult = f
			}
		}
		lookback := 20
		if v, ok := selGenMap["vol_spike_lookback_days"]; ok && v != "" {
			if d, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && d >= 5 && d <= 60 {
				lookback = d
			}
		}
		exclExh := true
		if v, ok := selGenMap["vol_spike_exclude_exhaustion"]; ok && v != "" {
			exclExh = strings.ToLower(strings.TrimSpace(v)) != "false"
		}
		tb.volSpikeMu.Lock()
		tb.volSpikeAutoSelectEnabled = autoEn
		tb.volSpikeMinMultiplier = minMult
		tb.volSpikeLookbackDays = lookback
		tb.volSpikeExcludeExhaustion = exclExh
		tb.volSpikeMu.Unlock()
	} else {
		tb.volSpikeMu.Lock()
		if tb.volSpikeMinMultiplier <= 0 {
			tb.volSpikeAutoSelectEnabled = true
			tb.volSpikeMinMultiplier = 2.0
			tb.volSpikeLookbackDays = 20
			tb.volSpikeExcludeExhaustion = true
		}
		tb.volSpikeMu.Unlock()
	}

	sysMap := sysConfigs["SYSTEM"]
	if sysMap != nil {
		if v, ok := sysMap["morning_broad_agg_start"]; ok && v != "" {
			tb.cfg.MorningBroadAggStart = data.NormalizeTimeHHMMSS(v)
		}
		if v, ok := sysMap["morning_broad_agg_end"]; ok && v != "" {
			tb.cfg.MorningBroadAggEnd = data.NormalizeTimeHHMMSS(v)
		}
		if v, ok := sysMap["broad_subscribe"]; ok {
			tb.cfg.BroadSubscribe = strings.ToLower(v) == "true"
		}
		if v, ok := sysMap["restart_allowed_before"]; ok && v != "" {
			tb.cfg.RestartAllowedBefore = data.NormalizeTimeHHMMSS(v)
		}
		if v, ok := sysMap["restart_allowed_after"]; ok && v != "" {
			tb.cfg.RestartAllowedAfter = data.NormalizeTimeHHMMSS(v)
		}
		if v, ok := sysMap["candle_market_close_time"]; ok && v != "" {
			data.SetCandleMarketCloseTime(v)
		}
	}

	// 5. Reconcile in-memory strategy watchlists based on latest attached selection configurations
	tb.ReconcileStrategyWatchlists()
}

// isSymbolAllowedForStrategy dynamically checks whether a symbol's stock selection strategies
// (from manual assignment or provenance) match any of the configured attached_stock_selections for the given trading strategy.
func (tb *TradingBot) isSymbolAllowedForStrategy(symbol string, stratName string) bool {
	tb.strategyMultiSelMapMutex.RLock()
	attachedSels := tb.strategyMultiSelMap[stratName]
	tb.strategyMultiSelMapMutex.RUnlock()
	return tb.isSymbolAllowedWithAttached(symbol, attachedSels)
}

// isSymbolAllowedWithAttached checks whether a symbol's stock selection strategies
// match any of the given attached selectors.
func (tb *TradingBot) isSymbolAllowedWithAttached(symbol string, attachedSels []string) bool {
	if len(attachedSels) == 0 {
		return true
	}

	normalizedAttached := make([]string, 0, len(attachedSels))
	for _, att := range attachedSels {
		normAtt := selection.NormalizeSelectorName(att)
		if normAtt != "" {
			normalizedAttached = append(normalizedAttached, normAtt)
		}
	}
	if len(normalizedAttached) == 0 {
		return true
	}

	symbolSelectors := make(map[string]bool)

	tb.watchlistSelectorMapMutex.RLock()
	assignedMem := tb.watchlistSelectorMap[symbol]
	tb.watchlistSelectorMapMutex.RUnlock()
	if assignedMem != "" {
		normAssigned := selection.NormalizeSelectorName(assignedMem)
		if normAssigned != "" {
			symbolSelectors[normAssigned] = true
		}
	}

	tb.symbolProvenanceMutex.RLock()
	provs := tb.symbolProvenance[symbol]
	tb.symbolProvenanceMutex.RUnlock()
	for _, p := range provs {
		normP := selection.NormalizeSelectorName(p)
		if normP != "" {
			symbolSelectors[normP] = true
		}
	}

	if tb.db != nil {
		if sel, ok := tb.getManualStockSelector(symbol); ok && sel != "" {
			symbolSelectors[selection.NormalizeSelectorName(sel)] = true
		}
	}

	if len(symbolSelectors) == 0 {
		return false
	}

	for symSel := range symbolSelectors {
		for _, att := range normalizedAttached {
			if symSel == att || (att == "MANUAL" && tb.isManualStock(symbol)) {
				return true
			}
		}
	}

	return false
}

// IsStrategyEnabled returns whether the given strategy is enabled for trading (live or paper)
func (tb *TradingBot) IsStrategyEnabled(stratName string) bool {
	tb.strategyEnabledMapMutex.RLock()
	defer tb.strategyEnabledMapMutex.RUnlock()
	if tb.strategyEnabledMap == nil {
		return true
	}
	if enabled, ok := tb.strategyEnabledMap[stratName]; ok {
		return enabled
	}
	return true
}

// SetStrategyEnabled dynamically configures whether a strategy is enabled
func (tb *TradingBot) SetStrategyEnabled(stratName string, enabled bool) {
	tb.strategyEnabledMapMutex.Lock()
	if tb.strategyEnabledMap == nil {
		tb.strategyEnabledMap = make(map[string]bool)
	}
	tb.strategyEnabledMap[stratName] = enabled
	tb.strategyEnabledMapMutex.Unlock()
}

// IsStrategyPaperMode returns whether paper trading is permitted for the given strategy
func (tb *TradingBot) IsStrategyPaperMode(stratName string) bool {
	tb.strategyPaperModeMapMutex.RLock()
	defer tb.strategyPaperModeMapMutex.RUnlock()
	if tb.strategyPaperModeMap == nil {
		return true
	}
	if paperMode, ok := tb.strategyPaperModeMap[stratName]; ok {
		return paperMode
	}
	return true
}

// SetStrategyPaperMode dynamically configures whether paper trading is permitted for a strategy
func (tb *TradingBot) SetStrategyPaperMode(stratName string, paperMode bool) {
	tb.strategyPaperModeMapMutex.Lock()
	if tb.strategyPaperModeMap == nil {
		tb.strategyPaperModeMap = make(map[string]bool)
	}
	tb.strategyPaperModeMap[stratName] = paperMode
	tb.strategyPaperModeMapMutex.Unlock()
}

// IsStrategyRequireIFP returns whether mandatory IFP validation is enabled for the given strategy
func (tb *TradingBot) IsStrategyRequireIFP(stratName string) bool {
	tb.strategyRequireIFPMapMutex.RLock()
	defer tb.strategyRequireIFPMapMutex.RUnlock()
	return tb.strategyRequireIFPMap[stratName]
}

// SetStrategyRequireIFP dynamically configures whether a strategy requires IFP validation
func (tb *TradingBot) SetStrategyRequireIFP(stratName string, require bool) {
	tb.strategyRequireIFPMapMutex.Lock()
	if tb.strategyRequireIFPMap == nil {
		tb.strategyRequireIFPMap = make(map[string]bool)
	}
	tb.strategyRequireIFPMap[stratName] = require
	tb.strategyRequireIFPMapMutex.Unlock()
}

// HasSymbolIFP checks whether the given symbol has confirmed Institutional Footprint (IFP) order flow today
func (tb *TradingBot) HasSymbolIFP(symbol string) bool {
	// 1. Check in-memory symbolProvenance
	tb.symbolProvenanceMutex.RLock()
	provs := tb.symbolProvenance[symbol]
	for _, p := range provs {
		if strings.EqualFold(p, "IFP") || strings.Contains(strings.ToUpper(p), "IFP") {
			tb.symbolProvenanceMutex.RUnlock()
			return true
		}
	}
	tb.symbolProvenanceMutex.RUnlock()

	// 2. Check in-memory watchlistSelectorMap
	tb.watchlistSelectorMapMutex.RLock()
	assignedSel := tb.watchlistSelectorMap[symbol]
	tb.watchlistSelectorMapMutex.RUnlock()
	if strings.Contains(strings.ToUpper(assignedSel), "IFP") {
		return true
	}

	// 3. Fallback: Check PostgreSQL institutional_footprints table for today
	if tb.db != nil {
		nowIST := time.Now().In(data.ISTLocation)
		hasFP, err := tb.db.HasSymbolFootprintToday(context.Background(), symbol, nowIST)
		if err == nil && hasFP {
			// Cache in-memory for subsequent high-frequency lookups
			tb.symbolProvenanceMutex.Lock()
			tb.symbolProvenance[symbol] = append(tb.symbolProvenance[symbol], "IFP")
			tb.symbolProvenanceMutex.Unlock()
			return true
		}
	}

	return false
}

// IsMarketTrendAlignmentEnabled checks whether a strategy has NIFTY Market Trend Alignment enforcement enabled
func (tb *TradingBot) IsMarketTrendAlignmentEnabled(stratName string) bool {
	tb.strategyEnforceMarketTrendMapMutex.RLock()
	defer tb.strategyEnforceMarketTrendMapMutex.RUnlock()
	return tb.strategyEnforceMarketTrendMap[stratName]
}

// updateNifty5mRollingCandles appends a completed NIFTY 50 5m candle to the rolling buffer.
// Keeps buffer at most 300 candles (a full trading day ≈ 75 candles, so 300 gives 4 days of warm-up).
func (tb *TradingBot) updateNifty5mRollingCandles(candle *data.Candle) {
	tb.nifty5mRollingMutex.Lock()
	defer tb.nifty5mRollingMutex.Unlock()
	tb.nifty5mRollingCandles = append(tb.nifty5mRollingCandles, *candle)
	if len(tb.nifty5mRollingCandles) > 300 {
		tb.nifty5mRollingCandles = tb.nifty5mRollingCandles[len(tb.nifty5mRollingCandles)-300:]
	}
}

// setLatestNiftyLTP updates the latest real-time tick LTP for NIFTY 50
func (tb *TradingBot) setLatestNiftyLTP(ltp float64) {
	if ltp <= 0 {
		return
	}
	tb.latestNiftyLTPMutex.Lock()
	tb.latestNiftyLTP = ltp
	tb.latestNiftyLTPMutex.Unlock()
}

// getLatestNiftyLTP returns the cached real-time tick LTP for NIFTY 50
func (tb *TradingBot) getLatestNiftyLTP() float64 {
	tb.latestNiftyLTPMutex.RLock()
	defer tb.latestNiftyLTPMutex.RUnlock()
	return tb.latestNiftyLTP
}

// getNiftyEMAValue computes the latest NIFTY 50 EMA value for the configured period.
// Returns (emaValue, lastClose, liveLTP, ok). ok=false if insufficient data.
func (tb *TradingBot) getNiftyEMAValue() (float64, float64, float64, bool) {
	period := tb.cfg.MarketTrendNiftyEMAPeriod
	if period <= 0 {
		period = 20
	}

	tb.nifty5mRollingMutex.RLock()
	candles := make([]data.Candle, len(tb.nifty5mRollingCandles))
	copy(candles, tb.nifty5mRollingCandles)
	tb.nifty5mRollingMutex.RUnlock()

	if len(candles) < period {
		return 0, 0, 0, false
	}

	closes := make([]float64, len(candles))
	for i, c := range candles {
		closes[i] = c.Close
	}

	ind := strategy.NewIndicators(nil, 0, 0, 0)
	emas := ind.CalculateEMA(closes, period)
	if len(emas) == 0 {
		return 0, 0, 0, false
	}

	latestEMA := emas[len(emas)-1]
	lastClose := candles[len(candles)-1].Close
	liveLTP := tb.getLatestNiftyLTP()

	return latestEMA, lastClose, liveLTP, true
}

// checkMarketTrendAlignment checks if the trade direction aligns with NIFTY 50 EMA trend.
// Returns (aligned, niftyLTP, niftyEMA, reason).
func (tb *TradingBot) checkMarketTrendAlignment(action string) (bool, float64, float64, string) {
	emaVal, lastClose, liveLTP, ok := tb.getNiftyEMAValue()
	if !ok {
		// Insufficient data; allow trade (fail-open to avoid blocking on startup)
		return true, 0, 0, ""
	}

	period := tb.cfg.MarketTrendNiftyEMAPeriod
	if period <= 0 {
		period = 20
	}

	reportingLTP := lastClose
	if liveLTP > 0 {
		reportingLTP = liveLTP
	}

	// Dual-Layer Trend Alignment Guard:
	// 1. Mandatory Completed 5m Candle Trend:
	//    A breakout entry MUST align with the completed 5m candle close vs EMA 20.
	//    Intra-candle wick dips cannot bypass this requirement.
	// 2. Real-Time Tick Agreement:
	//    The live tick must not violently cross to the opposite side of EMA 20.
	if action == "BUY" {
		if lastClose < emaVal {
			reason := fmt.Sprintf("Market Trend Alignment Mismatch: NIFTY 50 completed 5m candle close (₹%.2f) is BELOW %d EMA (₹%.2f) — BUY trades blocked", lastClose, period, emaVal)
			return false, reportingLTP, emaVal, reason
		}
		if liveLTP > 0 && liveLTP < emaVal {
			reason := fmt.Sprintf("Market Trend Alignment Mismatch: NIFTY 50 live tick (₹%.2f) dipped BELOW %d EMA (₹%.2f) — BUY trades blocked", liveLTP, period, emaVal)
			return false, reportingLTP, emaVal, reason
		}
	} else if action == "SELL" {
		if lastClose > emaVal {
			reason := fmt.Sprintf("Market Trend Alignment Mismatch: NIFTY 50 completed 5m candle close (₹%.2f) is ABOVE %d EMA (₹%.2f) — SELL trades blocked", lastClose, period, emaVal)
			return false, reportingLTP, emaVal, reason
		}
		if liveLTP > 0 && liveLTP > emaVal {
			reason := fmt.Sprintf("Market Trend Alignment Mismatch: NIFTY 50 live tick (₹%.2f) spiked ABOVE %d EMA (₹%.2f) — SELL trades blocked", liveLTP, period, emaVal)
			return false, reportingLTP, emaVal, reason
		}
	}

	return true, reportingLTP, emaVal, ""
}

// seedNifty5mRollingCandles bootstraps the NIFTY 50 rolling candle buffer from the database.
// Called during startup to ensure the EMA has enough warm-up data.
func (tb *TradingBot) seedNifty5mRollingCandles() {
	const niftyToken int64 = 256265
	period := tb.cfg.MarketTrendNiftyEMAPeriod
	if period <= 0 {
		period = 20
	}
	// Fetch enough candles for warm-up (at least 2x period, min 100)
	fetchCount := period * 3
	if fetchCount < 100 {
		fetchCount = 100
	}

	candles, err := tb.db.GetLastNCandles("candles_5m", niftyToken, fetchCount)
	if err != nil {
		tb.logger.Warn("Failed to seed NIFTY 50 5m rolling candles for Market Trend Alignment", map[string]interface{}{
			"error": err.Error(),
		})
		return
	}

	if len(candles) == 0 {
		return
	}

	tb.nifty5mRollingMutex.Lock()
	tb.nifty5mRollingCandles = candles
	tb.nifty5mRollingMutex.Unlock()

	// Compute and log initial EMA
	emaVal, lastClose, liveLTP, ok := tb.getNiftyEMAValue()
	if ok {
		reportingLTP := lastClose
		if liveLTP > 0 {
			reportingLTP = liveLTP
		}
		trend := "BULLISH"
		if reportingLTP < emaVal {
			trend = "BEARISH"
		}
		tb.logger.Info("NIFTY 50 Market Trend Alignment seeded", map[string]interface{}{
			"candles_loaded": len(candles),
			"ema_period":     period,
			"ema_value":      fmt.Sprintf("%.2f", emaVal),
			"nifty_ltp":      fmt.Sprintf("%.2f", reportingLTP),
			"trend":          trend,
		})
	}
}

// ReconcileStrategyWatchlists reconciles in-memory strategy watchlists with the latest attached selection configurations
func (tb *TradingBot) ReconcileStrategyWatchlists() {
	loc := data.ISTLocation

	tb.strategyMultiSelMapMutex.RLock()
	attachedMap := make(map[string][]string, len(tb.strategyMultiSelMap))
	for k, v := range tb.strategyMultiSelMap {
		attachedMap[k] = append([]string{}, v...)
	}
	tb.strategyMultiSelMapMutex.RUnlock()

	tb.watchlistMutex.RLock()
	wlCopy := make(map[string]int64, len(tb.watchlist))
	for k, v := range tb.watchlist {
		wlCopy[k] = v
	}
	tb.watchlistMutex.RUnlock()

	// Pre-resolve previous day levels once per unique symbol (avoiding redundant DB queries across strategies)
	type pdLevel struct {
		high, low, closeVal float64
	}
	levels := make(map[string]pdLevel, len(wlCopy))
	if tb.db != nil {
		for symbol, token := range wlCopy {
			if high, low, closeVal, err := tb.getQuickPreviousDayLevels(token, symbol, loc); err == nil && high > 0 && low > 0 {
				levels[symbol] = pdLevel{high: high, low: low, closeVal: closeVal}
			}
		}
	}

	newStratWatchlists := make(map[string]map[string]int64)

	for _, strat := range tb.activeStrategies {
		stratName := strat.Name()
		newStratWatchlists[stratName] = make(map[string]int64)
		wList := newStratWatchlists[stratName]
		attachedSels := attachedMap[stratName]

		for symbol, token := range wlCopy {
			if !tb.isSymbolAllowedWithAttached(symbol, attachedSels) {
				continue
			}

			wList[symbol] = token

			// Bind previous day levels if available
			if lvl, ok := levels[symbol]; ok {
				_, shiftPct := tb.resolveSymbolSelectorAndShift(symbol)
				shiftedHigh := selection.CalculateLevelShiftedHigh(lvl.high, shiftPct, 0.05)
				shiftedLow := selection.CalculateLevelShiftedLow(lvl.low, shiftPct, 0.05)

				if vbEngine, isVB := strat.(*strategy.VandeBharatEngine); isVB {
					vbEngine.SetPreviousDayLevels(symbol, shiftedHigh, shiftedLow, lvl.closeVal)
				} else if vbtEngine, isVBT := strat.(*strategy.VandeBharatTrapEngine); isVBT {
					vbtEngine.SetPreviousDayLevels(symbol, shiftedHigh, shiftedLow, lvl.closeVal)
				} else if es5Engine, isES5 := strat.(*strategy.EMAS5BreakoutEngine); isES5 {
					es5Engine.SetPreviousDayLevels(symbol, shiftedHigh, shiftedLow, lvl.closeVal)
				} else if lvEngine, isLV := strat.(*strategy.LowVolumeEngine); isLV {
					lvEngine.SetPreviousDayHighLow(symbol, shiftedHigh, shiftedLow)
				}
			}
		}
	}

	tb.watchlistMutex.Lock()
	if tb.strategyWatchlists == nil {
		tb.strategyWatchlists = make(map[string]map[string]int64)
	}
	for _, strat := range tb.activeStrategies {
		stratName := strat.Name()
		if sMap, ok := newStratWatchlists[stratName]; ok {
			tb.strategyWatchlists[stratName] = sMap
		} else {
			tb.strategyWatchlists[stratName] = make(map[string]int64)
		}
	}
	tb.watchlistMutex.Unlock()
}

// initLoggerAndDatabase initializes the logger, DB connection and schema migrations
func initLoggerAndDatabase(cfg *config.Settings) (*monitoring.Logger, *data.Database, error) {
	logger, err := monitoring.NewLogger(cfg.LogLevel)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create logger: %w", err)
	}

	db, err := data.NewDatabase(
		cfg.DBHost, cfg.DBPort, cfg.DBUser, cfg.DBPassword, cfg.DBName, cfg.DBSSLMode,
		logger.Logger,
	)
	if err != nil {
		logger.Error("Database connection failed", map[string]interface{}{"error": err.Error()})
		return nil, nil, err
	}

	if err := db.InitSchema(); err != nil {
		logger.Error("Schema initialization failed", map[string]interface{}{"error": err.Error()})
		return nil, nil, err
	}

	return logger, db, nil
}

// initRiskAndExecution initializes risk limits, risk managers and orders executor layers
func initRiskAndExecution(cfg *config.Settings, db *data.Database, logger *monitoring.Logger, kiteClient data.BrokerClient) (*risk.RiskManager, risk.RiskRewardCalculator, *execution.ExecutionManager, *execution.StatusTracker, *execution.ResilientExecutor) {
	ctx := context.Background()

	riskLimits := risk.RiskLimits{
		MaxTradesPerDay:    cfg.MaxTradesPerDay,
		MaxLossStreaks:     cfg.MaxLossStreaks,
		MaxHoldingTimeMin:  cfg.MaxHoldingTimeMin,
		MaxDailyLossAmount: cfg.MaxDailyLossAmount,
	}

	riskMgr := risk.NewRiskManager(db.WithContext(ctx), logger.Logger, cfg.InitialCapital, riskLimits)

	// Restore today's trade count and daily P&L from the database to prevent exceeding limits after restarts
	totalTrades, totalPnL, _, err := db.GetTradingMetrics(ctx)
	if err == nil {
		riskMgr.RestoreTradesToday(totalTrades, totalPnL)
		logger.Logger.Info("Restored RiskManager trades count and PnL on startup",
			zap.Int("trades_today", totalTrades),
			zap.Float64("daily_pnl", totalPnL),
		)
	} else {
		logger.Logger.Error("Failed to restore RiskManager trades count on startup", zap.Error(err))
	}

	resilientExec := execution.NewResilientExecutor(logger.Logger)
	resilientExec.SetMaxRetries(cfg.MaxOrderRetries)
	execMgr := execution.NewExecutionManager(db, logger.Logger, kiteClient, resilientExec, cfg.LiveTrading)
	execMgr.SetMaxRetries(cfg.MaxOrderRetries)
	statusTracker := execution.NewStatusTracker(execMgr, riskMgr, logger.Logger)
	rrCalculator := risk.InitializeRiskRewardCalculator(cfg.RiskRewardType)

	return riskMgr, rrCalculator, execMgr, statusTracker, resilientExec
}

// initStrategiesAndSelectors initializes active trading strategies and active selectors
func initStrategiesAndSelectors(cfg *config.Settings, db *data.Database, logger *monitoring.Logger, securityMaster *data.SecurityMaster) ([]strategy.Strategy, map[string]selection.Selector, map[string]string, map[string]map[string]int64) {
	var activeNames []string
	if cfg.ActiveStrategies != "" {
		activeNames = strings.Split(cfg.ActiveStrategies, ",")
		for i := range activeNames {
			activeNames[i] = strings.TrimSpace(activeNames[i])
		}
	}
	activeStrategies := strategy.InitializeActiveStrategies(activeNames, logger.Logger, cfg)

	var selectorNames []string
	if cfg.ActiveSelectors != "" {
		selectorNames = strings.Split(cfg.ActiveSelectors, ",")
		for i := range selectorNames {
			selectorNames[i] = strings.TrimSpace(selectorNames[i])
		}
	}
	activeSelMap := selection.InitializeSelectors(selectorNames, cfg, db)

	stratSelMap := make(map[string]string)
	if cfg.StrategySelectorMap != "" {
		pairs := strings.Split(cfg.StrategySelectorMap, ",")
		for _, pair := range pairs {
			kv := strings.Split(strings.TrimSpace(pair), ":")
			if len(kv) == 2 {
				stratName := strings.TrimSpace(kv[0])
				selName := strings.TrimSpace(kv[1])
				stratSelMap[stratName] = selName

				// If it's a composite selector, build and register it dynamically
				if strings.Contains(selName, "+") {
					parts := strings.Split(selName, "+")
					var subSelectors []selection.Selector
					for _, part := range parts {
						part = strings.TrimSpace(part)
						subSel, exists := activeSelMap[part]
						if !exists {
							switch part {
							case "SECURITIES_FO":
								subSel = selection.NewSecuritiesFOSelector()
							case "SECTORAL":
								subSel = selection.NewSectoralSelector(cfg, db)
							case "EQUITY_VOLUME_GAINERS":
								subSel = selection.NewEquityVolumeGainersSelector()
							}
						}
						if subSel != nil {
							subSelectors = append(subSelectors, subSel)
						}
					}
					if len(subSelectors) > 0 {
						activeSelMap[selName] = selection.NewCompositeSelector(subSelectors)
					}
				}
			}
		}
	}

	stratWatchlists := make(map[string]map[string]int64)
	for _, strat := range activeStrategies {
		stratWatchlists[strat.Name()] = make(map[string]int64)
	}

	return activeStrategies, activeSelMap, stratSelMap, stratWatchlists
}

// Run starts the main trading loop
func (tb *TradingBot) Run() error {
	tb.running = true
	tb.logger.InfoMarket("=== Vridhi Trade Automated Trading Platform Started ===", nil)

	// Startup checks
	if err := tb.startupChecks(); err != nil {
		return err
	}

	nowIST := time.Now().In(data.ISTLocation)

	tb.watchlistMutex.Lock()
	tb.watchlist = make(map[string]int64)
	tb.watchlistMutex.Unlock()

	// Connect to ticker with broad subscription if enabled
	instrumentTokens := make([]int64, 0)
	if tb.cfg.BroadSubscribe {
		tokens, err := tb.getBroadSubscriptionTokens()
		if err == nil && len(tokens) > 0 {
			instrumentTokens = tokens
			tb.logger.Info("Broad subscription enabled. Subscribing to all F&O and Nifty50 constituents.", map[string]interface{}{"count": len(tokens)})
		} else {
			tb.logger.Error("Failed to query broad subscription tokens", map[string]interface{}{"error": err})
		}
	}
	// Always include all supported index tokens (NIFTY 50, NIFTY BANK, BSE SENSEX, FINNIFTY, MIDCPNIFTY) for options bot live tick breakouts
	for _, spec := range data.GetAllSupportedIndices() {
		if spec.SpotToken > 0 {
			instrumentTokens = append(instrumentTokens, spec.SpotToken)
		}
	}

	// Reconcile and recover any active MIS positions and stop-loss orders on startup
	tb.reconcilePositions()

	// Populate triggered trades from database to prevent duplicate trades after restart
	tb.restoreTriggeredTrades()

	// Seed NIFTY 50 5m rolling candles for Market Trend Alignment
	tb.seedNifty5mRollingCandles()

	// Connect to ticker
	if err := tb.ticker.Connect(tb.ctx, instrumentTokens); err != nil {
		return fmt.Errorf("failed to connect ticker: %w", err)
	}

	time.Sleep(2 * time.Second) // Wait for connection

	// Start interactive web dashboard server on port 8080 (makes it responsive immediately on boot)
	go tb.startWebDashboard()

	// Store PDH/PDL for Nifty 50 stocks if not present
	tb.initializeNifty50PDH_PDL(data.ISTLocation)

	// Restore and activate all manually configured stocks for today from database on startup
	tb.restoreManualWatchlist()

	// Handle Catch-Up logic if bot started after GlobalTradeStartTime in background (prevents blocking main loops)
	go tb.handleCatchUpSequence(data.ISTLocation, nowIST)
	go tb.SyncIndexOIOnStartup()

	// Start main loops
	tb.wg.Add(5)
	tb.wg.Add(6)
	go tb.tickProcessingLoop()
	go tb.strategyLoop()
	go tb.orderManagementLoop()
	go tb.monitoringLoop()
	go tb.runOptionsBotLoop(data.ISTLocation)
	go tb.runOIOptionsBotLoop(data.ISTLocation)

	tb.wg.Add(1)
	go tb.runDailyStrategyScheduler(data.ISTLocation)

	// Wait for shutdown
	tb.waitForShutdown()

	return nil
}

// handleCatchUpSequence runs the catch-up sequence if the bot started late
func (tb *TradingBot) handleCatchUpSequence(loc *time.Location, nowIST time.Time) {
	// Skip catch-up if today is weekend (Saturday/Sunday)
	if nowIST.Weekday() == time.Saturday || nowIST.Weekday() == time.Sunday {
		return
	}

	selectHour, selectMin, errSelectTime := data.ParseTimeHM(tb.cfg.StockSelectTime)
	if errSelectTime != nil {
		selectHour, selectMin = 9, 0
	}
	selectBoundary := time.Date(nowIST.Year(), nowIST.Month(), nowIST.Day(), selectHour, selectMin, 0, 0, loc)

	calendarTodayStr := nowIST.Format("2006-01-02")
	dbItems, errDb := tb.db.GetDailyWatchlist(tb.ctx, calendarTodayStr)
	hasAutoSelected := false
	// Only consider existing automated selection valid if we are AT OR PAST selection time!
	if !nowIST.Before(selectBoundary) && errDb == nil && len(dbItems) > 0 {
		for _, item := range dbItems {
			if !strings.HasPrefix(item.Selectors, "MANUAL") {
				hasAutoSelected = true
				break
			}
		}
		if hasAutoSelected {
			// If today already has saved automated selection records, reconstruct state
			tb.setAutoSelectionDone(true)
			_ = tb.selectWatchlist(loc, false)
		} else {
			tb.setAutoSelectionDone(false)
		}
	} else {
		tb.setAutoSelectionDone(false)
	}

	// If automated selection hasn't run today and we are past selection time, run selection immediately
	if !hasAutoSelected && !nowIST.Before(selectBoundary) && nowIST.Hour() < 15 {
		tb.logger.Info("Bot started after selection time with no existing automated watchlist. Triggering immediate selection...", nil)
		_ = tb.logMarketBreadth(loc)
		if err := tb.selectWatchlist(loc, true); err != nil {
			tb.logger.Error("Failed to run immediate startup dynamic watchlist selection", map[string]interface{}{"error": err.Error()})
		}
	}

	// If started at or after 09:15 AM on a trading day, trigger catch-up sequence
	startBoundary := time.Date(nowIST.Year(), nowIST.Month(), nowIST.Day(), 9, 15, 0, 0, loc)
	if !nowIST.Before(startBoundary) {
		tb.logger.Info("Bot started during/after market hours. Initiating catch-up sequence...", nil)
		if err := tb.logMarketBreadth(loc); err != nil {
			tb.logger.Error("Failed to calculate catch-up market breadth", map[string]interface{}{"error": err.Error()})
		}
		if err := tb.selectWatchlist(loc, false); err != nil {
			tb.logger.Error("Failed to resolve catch-up dynamic watchlist", map[string]interface{}{"error": err.Error()})
		} else {
			// Catch up on historical 5-minute candles since 09:15 AM
			tb.watchlistMutex.RLock()
			watchlistCopy := make(map[string]int64)
			for sym, tok := range tb.watchlist {
				watchlistCopy[sym] = tok
			}
			tb.watchlistMutex.RUnlock()

			for sym, tok := range watchlistCopy {
				go tb.catchUpHistoricalCandles(sym, tok)
			}
		}
	}
	// Always ensure NIFTY 50 (Token 256265) 5m historical candles exist in DB for options bot UI & strategy
	go tb.ensureNifty50OptionsHistoricalData()
}

// strategyLoop processes completed candles and forwards them to strategy engines based on their configured timeframe
func (tb *TradingBot) strategyLoop() {
	defer tb.wg.Done()

	tb.logger.Info("Strategy loop started", nil)

	candles5mChan := tb.candleAgg.GetCompletedCandles()
	candles1mChan := tb.candleAgg1m.GetCompletedCandles()

	for {
		select {
		case <-tb.ctx.Done():
			return

		case candle := <-candles5mChan:
			if candle == nil {
				continue
			}

			// Map token to symbol
			var symbol string
			tb.watchlistMutex.RLock()
			for sym, tok := range tb.watchlist {
				if tok == candle.Token {
					symbol = sym
					break
				}
			}
			tb.watchlistMutex.RUnlock()

			// Check if token is any supported index token (NIFTY, BANKNIFTY, SENSEX, FINNIFTY, MIDCPNIFTY), persist completed 5m candle into DB
			isIndexToken := false
			for _, spec := range data.GetAllSupportedIndices() {
				if candle.Token == spec.SpotToken {
					isIndexToken = true
					break
				}
			}

			if (symbol == "" || tb.IsStockExcluded(symbol)) && !isIndexToken {
				continue
			}

			if isIndexToken {
				color := "DOJI"
				if candle.Close > candle.Open {
					color = "GREEN"
				} else if candle.Close < candle.Open {
					color = "RED"
				}
				_ = tb.db.InsertCandle("candles_5m", candle.Token, candle.Time, candle.Open, candle.High, candle.Low, candle.Close, candle.Volume, candle.VWAP, candle.Low, candle.High, 500, color)
				if candle.Token == 256265 {
					tb.updateNifty5mRollingCandles(candle)
				}
				continue
			}

			// Inform active strategies configured for 5m candles (or default)
			for _, strat := range tb.activeStrategies {
				if !tb.IsStrategyEnabled(strat.Name()) {
					continue
				}
				tf := data.NormalizeCandleTimeframe(strat.CandleTimeFrame())
				if tf == "5m" {
					strat.OnCandleClose(candle, symbol)
				}
			}
			if tb.proQuantEngine != nil {
				tb.proQuantEngine.RecordTick(symbol, data.NowIST())
				go tb.evaluateProQuantOnCandleClose(symbol, candle)
			}

		case candle := <-candles1mChan:
			if candle == nil {
				continue
			}

			// Map token to symbol
			var symbol string
			tb.watchlistMutex.RLock()
			for sym, tok := range tb.watchlist {
				if tok == candle.Token {
					symbol = sym
					break
				}
			}
			tb.watchlistMutex.RUnlock()

			// Check if token is any supported index token, persist completed 1m candle into DB
			isIndexToken := false
			for _, spec := range data.GetAllSupportedIndices() {
				if candle.Token == spec.SpotToken {
					isIndexToken = true
					break
				}
			}

			if (symbol == "" || tb.IsStockExcluded(symbol)) && !isIndexToken {
				continue
			}

			if isIndexToken {
				color := "DOJI"
				if candle.Close > candle.Open {
					color = "GREEN"
				} else if candle.Close < candle.Open {
					color = "RED"
				}
				_ = tb.db.InsertCandle("candles_1m", candle.Token, candle.Time, candle.Open, candle.High, candle.Low, candle.Close, candle.Volume, candle.VWAP, candle.Low, candle.High, 500, color)
				tb.onIndex1mCandleClose(candle)
				continue
			}

			// Inform active strategies configured for 1m candles
			for _, strat := range tb.activeStrategies {
				if !tb.IsStrategyEnabled(strat.Name()) {
					continue
				}
				tf := data.NormalizeCandleTimeframe(strat.CandleTimeFrame())
				if tf == "1m" {
					strat.OnCandleClose(candle, symbol)
				}
			}
		}
	}
}

// GetIndexConfig returns the stored OptionsIndexConfig for an index symbol
func (tb *TradingBot) GetIndexConfig(indexSymbol string) *data.OptionsIndexConfig {
	tb.optIndexConfigsMutex.RLock()
	defer tb.optIndexConfigsMutex.RUnlock()
	if tb.optIndexConfigs == nil {
		return nil
	}
	spec, _ := data.ResolveIndexSpec(indexSymbol)
	if cfg, ok := tb.optIndexConfigs[spec.Name]; ok {
		return cfg
	}
	if cfg, ok := tb.optIndexConfigs[spec.CleanPrefix]; ok {
		return cfg
	}
	return nil
}

// isIndexLiveTrading returns whether a specific index is configured for real live broker trading
func (tb *TradingBot) isIndexLiveTrading(indexSymbol string) bool {
	spec, _ := data.ResolveIndexSpec(indexSymbol)
	if idxCfg := tb.GetIndexConfig(spec.Name); idxCfg != nil {
		return idxCfg.IsLive
	}
	if tb.cfg != nil {
		return tb.cfg.Options.IsIndexLiveTrading(spec.Name)
	}
	return false
}

// runOptionsBotLoop runs the Triple SuperTrend Options strategy loop continuously
func (tb *TradingBot) runOptionsBotLoop(loc *time.Location) {
	defer tb.wg.Done()

	tb.logger.Info("Triple SuperTrend Options Bot loop started", nil)

	strikeSelector := selection.NewOptionStrikeSelector(tb.securityMaster)
	optionsExec := execution.NewOptionsExecutor(tb.kiteClient, tb.logger.Logger, tb.cfg.Options.LiveTrading)
	if tb.cfg.Options.LimitBufferPct > 0 {
		optionsExec.SetLimitBufferPct(tb.cfg.Options.LimitBufferPct)
	}
	if tb.cfg.Options.MaxOrderRetries > 0 {
		optionsExec.SetMaxOrderRetries(tb.cfg.Options.MaxOrderRetries)
	}

	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	// On startup, only reset daily state if we are on a new trading day (never wipe same-day state on pod restart)
	startupNowIST := time.Now().In(loc)
	for _, idxName := range []string{"NIFTY 50", "NIFTY BANK", "BSE SENSEX", "FINNIFTY", "MIDCPNIFTY"} {
		spec, _ := data.ResolveIndexSpec(idxName)
		if mgr := tb.GetOptionsPosManager(spec.Name); mgr != nil {
			if mgr.ResetDailyStateIfNewDay(startupNowIST) {
				_ = mgr.SaveState(tb.ctx)
			}
		}
	}

	lastSeenDay := time.Now().In(loc).Format("2006-01-02")
	lastIndexOIEvalCandle := make(map[string]time.Time)

	for {
		select {
		case <-tb.ctx.Done():
			tb.logger.Info("Options Bot loop shutting down...", nil)
			return
		case <-ticker.C:
			nowIST := time.Now().In(loc)
			dayStr := nowIST.Format("2006-01-02")

			isNewDay := lastSeenDay != dayStr
			if isNewDay {
				lastSeenDay = dayStr
			}

			// Skip evaluation on non-trading days (weekends and official market holidays)
			if !data.IsTradingDay(nowIST) {
				continue
			}

			// Sync historical 5m candles across active indices (throttled to once per 60 seconds)
			if time.Since(tb.lastNiftyHistSync) >= 60*time.Second && nowIST.Second() < 5 {
				tb.lastNiftyHistSync = time.Now()
				tb.ensureOptionsHistoricalData()
			}

			activeIndices := []string{"NIFTY 50", "NIFTY BANK", "BSE SENSEX", "FINNIFTY", "MIDCPNIFTY"}

			for _, idxName := range activeIndices {
				spec, _ := data.ResolveIndexSpec(idxName)
				mgr := tb.GetOptionsPosManager(spec.Name)
				if mgr == nil {
					continue
				}

				idxCfg := tb.GetIndexConfig(spec.Name)
				if idxCfg != nil && !idxCfg.IsActive {
					continue // Index disabled in settings
				}

				isIndexLive := tb.isIndexLiveTrading(spec.Name)

				// Per-index cutoff timings & risk params
				autoSquareTime := tb.cfg.Options.AutoSquareOffTime
				lastTradeTime := tb.cfg.Options.LastNewTradeTime
				stCutoffTime := tb.cfg.Options.SuperTrendCutoffTime
				targetPrem := tb.cfg.Options.TargetEntryPremium
				expiryType := tb.cfg.Options.ExpiryType
				nextMonthDays := tb.cfg.Options.NextMonthDays
				trailSLEnabled := tb.cfg.Options.TrailSLEnabled

				if idxCfg != nil {
					if idxCfg.AutoSquareOffTime != "" {
						autoSquareTime = idxCfg.AutoSquareOffTime
					}
					if idxCfg.LastNewTradeTime != "" {
						lastTradeTime = idxCfg.LastNewTradeTime
					}
					if idxCfg.SuperTrendCutoffTime != "" {
						stCutoffTime = idxCfg.SuperTrendCutoffTime
					}
					if idxCfg.TargetEntryPremium > 0 {
						targetPrem = idxCfg.TargetEntryPremium
					}
					if idxCfg.ExpiryType != "" {
						expiryType = idxCfg.ExpiryType
					}
					if idxCfg.NextMonthDays > 0 {
						nextMonthDays = idxCfg.NextMonthDays
					}
					trailSLEnabled = idxCfg.TrailSLEnabled
				}

				candidatePoolSize := tb.cfg.Options.StrikeCandidatePoolSize
				if idxCfg != nil && idxCfg.StrikeCandidatePoolSize > 0 {
					candidatePoolSize = idxCfg.StrikeCandidatePoolSize
				}
				if candidatePoolSize <= 0 {
					candidatePoolSize = 25
				}

				if targetPrem <= 0 {
					targetPrem = spec.DefaultTargetPremium
				}

				masterBufTicks := tb.cfg.Options.MasterCandleBufferTicks
				if idxCfg != nil && idxCfg.MasterCandleBufferTicks >= 0 {
					masterBufTicks = idxCfg.MasterCandleBufferTicks
				} else if mgr.MasterCandleBufferTicks() >= 0 {
					masterBufTicks = mgr.MasterCandleBufferTicks()
				}

				enableIndexOI := tb.cfg.Options.EnableIndexOI
				if idxCfg != nil {
					enableIndexOI = idxCfg.EnableIndexOI
				}

				nowSecOfDay := nowIST.Hour()*3600 + nowIST.Minute()*60 + nowIST.Second()
				sqSecOfDay := data.ParseTimeToSeconds(autoSquareTime)
				isEOD := nowSecOfDay >= sqSecOfDay

				lastSecOfDay := data.ParseTimeToSeconds(lastTradeTime)
				isPastLastNewTradeTime := nowSecOfDay >= lastSecOfDay
				isBeforeMarketOpen := (nowIST.Hour() < 9) || (nowIST.Hour() == 9 && nowIST.Minute() < 15)

				// Rule 1: Do NOT evaluate strategy or take trades before today's 1st 5m candle closes at 09:20 AM IST
				todayFirstCandleClose := time.Date(nowIST.Year(), nowIST.Month(), nowIST.Day(), 9, 20, 0, 0, loc)
				if nowIST.Before(todayFirstCandleClose) {
					continue
				}

				if isNewDay {
					mgr.ResetDailyState()
					_ = mgr.SaveState(tb.ctx)
				}

				// 1. If Position Active: Check 50% Stop-Loss & EOD Auto Square-Off
				status := mgr.GetStatus()
				activeSym, _ := status["active_symbol"].(string)
				hasActive := activeSym != ""

				if hasActive {
					activeQty, _ := status["active_qty"].(int)

					ltp := 0.0
					if tb.kiteClient != nil {
						quoteKey := spec.OptionsExchange + ":" + activeSym
						if quotes, err := tb.kiteClient.GetQuote(quoteKey); err == nil {
							if q, ok := quotes[quoteKey]; ok && q.LastPrice > 0 {
								ltp = q.LastPrice
							}
						}
					}

					// 0. Broker Position Reconciliation:
					// If this index is live trading, check if the position was closed externally on Zerodha Kite
					if isIndexLive && tb.kiteClient != nil {
						if livePos, pErr := tb.kiteClient.GetPositions(); pErr == nil {
							var brokerQty int
							for _, p := range livePos.Net {
								if p.TradingSymbol == activeSym {
									brokerQty = p.Quantity
									break
								}
							}
							if brokerQty == 0 {
								tb.logger.Warn("[OPTIONS MANUAL CLOSE DETECTED] Position for "+activeSym+" was closed externally on Zerodha. Cleared internal position state and armed reversal guard.", map[string]interface{}{
									"index":  spec.Name,
									"symbol": activeSym,
								})
								optPos := mgr.GetActivePosition()
								if optPos != nil {
									if optPos.SLOrderID != "" {
										_ = optionsExec.CancelOptionOrder(optPos.SLOrderID, isIndexLive)
									}
									exitPrem := ltp
									if exitPrem <= 0 {
										exitPrem = optPos.LatestPrice
									}
									if exitPrem <= 0 {
										exitPrem = optPos.EntryPremium
									}
									_ = mgr.OnManualExternalExit(exitPrem, "")
									if tb.db != nil {
										_ = tb.db.CloseOpenPosition(tb.ctx, optPos.OrderID, exitPrem)
									}
									_ = mgr.SaveState(tb.ctx)
								}
								hasActive = false
								continue
							}
						}
					}

					// If quote is available, evaluate SL hit. Never fall back to fictitious entryPrem for SL check.
					if ltp > 0 && mgr.CheckTick(ltp) {
						if !mgr.TryBeginExit() {
							continue
						}
						optPos := mgr.GetActivePosition()
						if optPos == nil {
							mgr.EndExit()
							continue
						}
						tb.logger.Warn("[SL-HIT] Option premium breached 50% SL!", map[string]interface{}{"index": spec.Name, "symbol": activeSym, "ltp": ltp, "is_live": isIndexLive})

						fillPrice := ltp
						alreadyExecuted := false

						// Check if broker-side SL order was already executed on Zerodha exchange
						if isIndexLive && optPos.SLOrderID != "" && tb.kiteClient != nil {
							if hist, err := tb.kiteClient.GetOrderHistory(optPos.SLOrderID); err == nil && len(hist) > 0 {
								last := hist[len(hist)-1]
								if last.Status == "COMPLETE" {
									alreadyExecuted = true
									if last.AveragePrice > 0 {
										fillPrice = last.AveragePrice
									}
									tb.logger.Info("[SL-HIT] Broker SL order was already executed on Zerodha exchange", map[string]interface{}{
										"order_id":   optPos.SLOrderID,
										"fill_price": fillPrice,
									})
								}
							}
						}

						if !alreadyExecuted {
							// Cancel broker-side SL first to avoid double fills
							if optPos.SLOrderID != "" {
								_ = optionsExec.CancelOptionOrder(optPos.SLOrderID, isIndexLive)
							}
							_, executedPrice, err := optionsExec.ExecuteOptionOrder(activeSym, "BUY", activeQty, ltp, spec.OptionsExchange, isIndexLive)
							if err != nil {
								tb.logger.Error("[SL-HIT] Failed to execute exit order on SL hit", map[string]interface{}{
									"symbol": activeSym,
									"error":  err.Error(),
								})
								mgr.EndExit()
								continue
							}
							fillPrice = executedPrice
						}

						_ = mgr.OnSLHit(fillPrice)
						if optPos != nil {
							_ = tb.db.CloseOpenPosition(tb.ctx, optPos.OrderID, fillPrice)
						}
						_ = mgr.SaveState(tb.ctx)
						hasActive = false
						continue
					}
				}

				// Check EOD cutoff before evaluating new signals or reversals
				if isEOD {
					continue
				}

				// 2. Query last 200 5m candles for this index
				candles, err := tb.db.GetLastNCandles("candles_5m", spec.SpotToken, 200)
				if err != nil || len(candles) < 20 {
					continue
				}

				// Strict Rule 25: Filter candles to include ONLY fully completed closed candles
				nowFloored := nowIST.Truncate(5 * time.Minute)
				var closedCandles []data.Candle
				for _, c := range candles {
					cIST := data.NormalizeToIST(c.Time)
					if cIST.Before(nowFloored) {
						closedCandles = append(closedCandles, c)
					}
				}

				// Standardization: Clean, deduplicate and filter post-cutoff candles to ensure 100% parity across Graph, Audit, and Live Bot
				completedCandles := data.CleanOptions5mCandles(closedCandles, stCutoffTime)

				if len(completedCandles) < 20 {
					continue
				}

				// Guard: Ensure completed candles actually contain candles from TODAY (at or after 09:15 AM IST).
				// This guarantees signals are evaluated against today's live market, not stale previous session data.
				today0915 := time.Date(nowIST.Year(), nowIST.Month(), nowIST.Day(), 9, 15, 0, 0, loc)
				lastCandleTime := data.NormalizeToIST(completedCandles[len(completedCandles)-1].Time)
				if lastCandleTime.Before(today0915) {
					continue
				}

				// Calculate 3 SuperTrends on completed candles
				stEngine := strategy.NewSuperTrendOptionsEngineFromConfig(idxCfg)
				res := stEngine.CalculateTripleSuperTrend(completedCandles)

				is5mBoundary := (nowIST.Minute()%5 == 0) && nowIST.Second() < 15
				if !isBeforeMarketOpen && !isEOD && is5mBoundary {
					action, qty := mgr.EvaluateSignal(res.Trend)

					// Evaluate Trailing Stop-Loss ONLY on 5m candle close boundaries (not on every second)
					if hasActive && action != "REVERSAL" && trailSLEnabled {
						optPos := mgr.GetActivePosition()
						if optPos != nil {
							currPrem := optPos.LatestPrice
							if tb.kiteClient != nil {
								quoteKey := spec.OptionsExchange + ":" + activeSym
								if quotes, err := tb.kiteClient.GetQuote(quoteKey); err == nil {
									if q, ok := quotes[quoteKey]; ok && q.LastPrice > 0 {
										currPrem = q.LastPrice
									}
								}
							}

							// 0. Auto-detect if the user manually modified their broker SL on Zerodha Kite
							if isIndexLive && optPos.SLOrderID != "" && tb.kiteClient != nil {
								if hist, hErr := tb.kiteClient.GetOrderHistory(optPos.SLOrderID); hErr == nil && len(hist) > 0 {
									latestOrder := hist[len(hist)-1]
									if (latestOrder.Status == "TRIGGER PENDING" || latestOrder.Status == "OPEN") && latestOrder.TriggerPrice > 0 {
										if math.Abs(latestOrder.TriggerPrice-optPos.SLPrice) >= 0.05 {
											tb.logger.Info("[OPTIONS MANUAL SL DETECTED] Broker SL order was modified externally on Zerodha Kite. Updating SL and pausing auto trailing.", map[string]interface{}{
												"symbol":        optPos.Symbol,
												"old_sl":        optPos.SLPrice,
												"new_manual_sl": latestOrder.TriggerPrice,
												"sl_order_id":   optPos.SLOrderID,
											})
											optPos.SLPrice = latestOrder.TriggerPrice
											optPos.DisableTrailingSL = true
											_ = mgr.SaveState(tb.ctx)
											if tb.db != nil {
												_ = tb.db.SaveOpenPositionExtended(tb.ctx, optPos.OrderID, optPos.Symbol, optPos.Quantity, optPos.EntryPremium, optPos.Side, optPos.SLPrice, "OPTIONS_SUPERTREND", optPos.SLOrderID, "NRML", spec.OptionsExchange, true)
											}
										}
									}
								}
							}

							if optPos.DisableTrailingSL {
								tb.logger.Info("[OPTIONS SL TRAILED] Auto trailing SL is disabled for this active option trade; preserving current SL", map[string]interface{}{
									"symbol":   optPos.Symbol,
									"sl_price": optPos.SLPrice,
								})
							} else {
								bufferTicks := 30
								if idxCfg != nil && idxCfg.TrailSLBufferTicks > 0 {
									bufferTicks = idxCfg.TrailSLBufferTicks
								} else if tb.cfg.Options.TrailSLBufferTicks > 0 {
									bufferTicks = tb.cfg.Options.TrailSLBufferTicks
								} else if mgr.TrailSLBufferTicks() > 0 {
									bufferTicks = mgr.TrailSLBufferTicks()
								}

								trailed := false
								newSL := 0.0

								// 1. Primary: Apply SuperTrend directly on Option Price Chart 5m candles
								var optCandles []data.Candle
								optToken, tokenErr := tb.securityMaster.GetInstrumentToken(activeSym)
								if tokenErr == nil && optToken > 0 {
									// Fetch 5m candles from Zerodha API if available
									if tb.kiteClient != nil {
										startTime := nowIST.AddDate(0, 0, -4)
										if apiCandles, apiErr := tb.kiteClient.GetHistoricalData(int(optToken), "5minute", startTime, nowIST, false, false); apiErr == nil && len(apiCandles) > 0 {
											for _, c := range apiCandles {
												cDateIST := time.Date(c.Date.Year(), c.Date.Month(), c.Date.Day(), c.Date.Hour(), c.Date.Minute(), c.Date.Second(), 0, data.ISTLocation)
												color := "DOJI"
												if c.Close > c.Open {
													color = "GREEN"
												} else if c.Close < c.Open {
													color = "RED"
												}
												vwap := (c.Open + c.High + c.Low + c.Close) / 4.0
												_ = tb.db.InsertCandle("candles_5m", optToken, cDateIST, c.Open, c.High, c.Low, c.Close, int64(c.Volume), vwap, c.Low, c.High, 500, color)
											}
										}
									}

									// Query candles from DB
									if tb.db != nil {
										if dbCandles, dbErr := tb.db.GetLastNCandles("candles_5m", optToken, 100); dbErr == nil && len(dbCandles) > 0 {
											// Filter to completed closed candles
											for _, c := range dbCandles {
												cIST := data.NormalizeToIST(c.Time)
												if cIST.Before(nowFloored) {
													optCandles = append(optCandles, c)
												}
											}
										}
									}
								}

								if len(optCandles) >= 10 {
									newSL, trailed = mgr.TrailSLWithOptionSuperTrend(optCandles, bufferTicks, stEngine)
								}

								if trailed {
									_ = mgr.SaveState(tb.ctx)
									if tb.db != nil {
										_ = tb.db.SaveOpenPositionExtended(tb.ctx, optPos.OrderID, optPos.Symbol, optPos.Quantity, optPos.EntryPremium, optPos.Side, newSL, "OPTIONS_SUPERTREND", optPos.SLOrderID, "NRML", spec.OptionsExchange, optPos.DisableTrailingSL)
									}
									if optPos.SLOrderID != "" {
										activeSLID, modErr := optionsExec.ModifyOptionSLOrder(optPos.SLOrderID, optPos.Symbol, optPos.Quantity, newSL, spec.OptionsExchange, isIndexLive)
										if modErr == nil && activeSLID != "" && activeSLID != optPos.SLOrderID {
											mgr.SetSLOrderID(activeSLID)
											if tb.db != nil {
												_ = tb.db.SaveOpenPositionExtended(tb.ctx, optPos.OrderID, optPos.Symbol, optPos.Quantity, optPos.EntryPremium, optPos.Side, newSL, "OPTIONS_SUPERTREND", activeSLID, "NRML", spec.OptionsExchange, optPos.DisableTrailingSL)
											}
											_ = mgr.SaveState(tb.ctx)
										}
									}
									tb.logger.Info("[OPTIONS SL TRAILED] Successfully ratcheted SL using Option Price Chart SuperTrend",
										map[string]interface{}{
											"index":           spec.Name,
											"symbol":          activeSym,
											"current_premium": currPrem,
											"new_sl":          newSL,
											"buffer_ticks":    bufferTicks,
											"buffer_offset":   float64(bufferTicks) * 0.05,
											"candles_count":   len(optCandles),
											"is_live":         isIndexLive,
										},
									)
								}
							}
						}
					}

					if (action == "REVERSAL" || action == "REVERSAL_EXIT_ONLY") && hasActive {
						activeQty, _ := status["active_qty"].(int)
						optPos := mgr.GetActivePosition()
						exitPrem := 0.0
						if optPos != nil {
							exitPrem = optPos.LatestPrice
							if exitPrem <= 0 {
								exitPrem = optPos.EntryPremium
							}
						}
						if tb.kiteClient != nil {
							quoteKey := spec.OptionsExchange + ":" + activeSym
							if quotes, err := tb.kiteClient.GetQuote(quoteKey); err == nil {
								if q, ok := quotes[quoteKey]; ok && q.LastPrice > 0 {
									exitPrem = q.LastPrice
								}
							}
						}
						if exitPrem > 0 && mgr.TryBeginExit() {
							// Cancel broker SL first to prevent double fills
							var fillPrice float64
							var executedByBrokerSL bool
							if isIndexLive && optPos != nil && optPos.SLOrderID != "" && tb.kiteClient != nil {
								_ = optionsExec.CancelOptionOrder(optPos.SLOrderID, isIndexLive)
								if hist, hErr := tb.kiteClient.GetOrderHistory(optPos.SLOrderID); hErr == nil && len(hist) > 0 {
									latest := hist[len(hist)-1]
									if latest.Status == "COMPLETE" {
										executedByBrokerSL = true
										fillPrice = latest.AveragePrice
									}
								}
							}
							if !executedByBrokerSL {
								_, fp, err := optionsExec.ExecuteOptionOrder(activeSym, "BUY", activeQty, exitPrem, spec.OptionsExchange, isIndexLive)
								if err != nil {
									mgr.EndExit()
									tb.logger.Error("[REVERSAL EXIT] Failed to execute reversal exit order", map[string]interface{}{"error": err.Error()})
									continue
								}
								fillPrice = fp
							}
							_ = mgr.OnTradeClosed(fillPrice, "REVERSAL EXIT")
							if optPos != nil {
								_ = tb.db.CloseOpenPosition(tb.ctx, optPos.OrderID, fillPrice)
							}
							_ = mgr.SaveState(tb.ctx)
							hasActive = false
							tb.logger.Info("[REVERSAL EXIT] Active option trade squared off on trend reversal", map[string]interface{}{"index": spec.Name, "symbol": activeSym, "exit_price": fillPrice, "is_live": isIndexLive})
						}
					}

					if !isPastLastNewTradeTime {
						lastCompletedCandle := completedCandles[len(completedCandles)-1]
						if enableIndexOI {
							if mgr.HasPendingBreakout() {
								mgr.CancelPendingBreakout("INDEX_OI_MODE")
							}
							if !hasActive && (action == "OPEN_INITIAL" || action == "REVERSAL") {
								if !lastIndexOIEvalCandle[spec.Name].Equal(lastCompletedCandle.Time) {
									lastIndexOIEvalCandle[spec.Name] = lastCompletedCandle.Time
									spotLTP := tb.getIndexSpotLTP(spec, completedCandles)
									if spotLTP > 0 {
										lowerStrike, upperStrike := resolve100PtStrikeBox(spotLTP, res.Trend, 100.0)
										oiPassed := false
										oiReason := "oiDeltaBuffer uninitialized"
										var oiSum3, oiLatest int64
										if tb.oiDeltaBuffer != nil {
											oiPassed, oiReason, oiSum3, oiLatest = tb.oiDeltaBuffer.EvaluateThreeStrikeOIFilter(
												spec.Name, lowerStrike, upperStrike, 0, nowIST, res.Trend,
											)
										}
										if oiPassed {
											entryQty := qty
											if entryQty <= 0 {
												entryQty = spec.BaseLotSize * mgr.GetMultiplier()
											}
											if tb.executeOptionsSuperTrendEntry(
												spec, mgr, strikeSelector, optionsExec,
												spotLTP, res.Trend, action, entryQty,
												targetPrem, expiryType, nextMonthDays, candidatePoolSize,
												isIndexLive, nowIST, "[INDEX_OI_CONFIRMED ENTRY]",
											) {
												hasActive = true
											}
										} else {
											tb.logger.Info("[INDEX_OI_FILTER_SKIP] 5m SuperTrend aligned but 3-Strike Change in OI condition not met", map[string]interface{}{
												"index":        spec.Name,
												"trend":        res.Trend,
												"action":       action,
												"spot_ltp":     spotLTP,
												"lower_strike": lowerStrike,
												"upper_strike": upperStrike,
												"oi_sum3":      oiSum3,
												"oi_latest":    oiLatest,
												"reason":       oiReason,
											})
										}
									}
								}
							}
						} else if action == "OPEN_INITIAL" || action == "REVERSAL" {
							lotMult := 1
							if spec.BaseLotSize > 0 && qty >= spec.BaseLotSize {
								lotMult = qty / spec.BaseLotSize
							}
							if lotMult <= 0 {
								lotMult = mgr.GetMultiplier()
							}
							mgr.SetPendingBreakout(res.Trend, action, lastCompletedCandle, masterBufTicks, lotMult)
							_ = mgr.SaveState(tb.ctx)
						} else if !hasActive && mgr.HasPendingBreakout() {
							if res.Trend == "BULLISH" || res.Trend == "BEARISH" {
								mgr.UpdateMasterCandle(lastCompletedCandle, masterBufTicks)
							} else {
								mgr.CancelPendingBreakout("NEUTRAL_TREND")
							}
						}
					} else {
						if action == "REVERSAL" {
							tb.logger.Info("[POST-CUTOFF REVERSAL] Reversal occurred after OPTIONS_LAST_NEW_TRADE_TIME cutoff. Active trade exited, new trade skipped.", map[string]interface{}{
								"index":  spec.Name,
								"time":   nowIST.Format("15:04:05"),
								"cutoff": lastTradeTime,
							})
						}
						mgr.CancelPendingBreakout("PAST_LAST_NEW_TRADE_TIME")
					}
				}

				// Startup recovery: Only auto-arm OPEN_INITIAL on startup if this index has NOT traded yet today
				// (GetTradesToday() == 0). Mid-day deployment restarts after an SL/manual/closed trade wait for a fresh 5m signal.
				if !enableIndexOI && !isBeforeMarketOpen && !isEOD && !isPastLastNewTradeTime && !hasActive && !mgr.HasPendingBreakout() && !mgr.IsAwaitingReversal() && mgr.GetTradesToday() == 0 {
					if res.Trend == "BULLISH" || res.Trend == "BEARISH" {
						lastCompletedCandle := completedCandles[len(completedCandles)-1]
						lotMult := mgr.GetMultiplier()
						mgr.SetPendingBreakout(res.Trend, "OPEN_INITIAL", lastCompletedCandle, masterBufTicks, lotMult)
						_ = mgr.SaveState(tb.ctx)
					}
				}

				// Real-time evaluation of pending Master Candle breakout on live spot price
				if !enableIndexOI && !isBeforeMarketOpen && !isEOD && !isPastLastNewTradeTime && !hasActive && mgr.HasPendingBreakout() {
					spotLTP := tb.getIndexSpotLTP(spec, completedCandles)

					if spotLTP > 0 {
						pb := mgr.GetPendingBreakout()
						if triggered, breakoutAct, breakoutQty := mgr.CheckBreakout(spotLTP); triggered {
							trend := pb.Trend
							if trend == "" {
								trend = res.Trend
							}
							if tb.executeOptionsSuperTrendEntry(
								spec, mgr, strikeSelector, optionsExec,
								spotLTP, trend, breakoutAct, breakoutQty,
								targetPrem, expiryType, nextMonthDays, candidatePoolSize,
								isIndexLive, nowIST, "[MASTER CANDLE BREAKOUT ENTRY]",
							) {
								hasActive = true
							}
						}
					}
				}
			}
		}
	}
}

// resolve100PtStrikeBox returns the surrounding [lower, upper] strike levels around spot for a given step (default 100),
// matching the OIBreakout 100-pt box selection rules (including exact multiples of step).
func resolve100PtStrikeBox(spot float64, trend string, step float64) (float64, float64) {
	if step <= 0 {
		step = 100.0
	}
	if math.Abs(math.Mod(spot, step)) < 1e-6 {
		if strings.EqualFold(trend, "BEARISH") {
			return spot - step, spot
		}
		return spot, spot + step
	}
	lower := math.Floor(spot/step) * step
	return lower, lower + step
}

func (tb *TradingBot) getIndexSpotLTP(spec *data.IndexSpec, fallbackCandles []data.Candle) float64 {
	spotLTP := 0.0
	if tb.ticker != nil {
		if tick := tb.ticker.GetLatestTick(spec.SpotToken); tick != nil && tick.LTP > 0 {
			spotLTP = tick.LTP
		} else {
			_ = tb.ticker.Subscribe([]int64{spec.SpotToken})
		}
	}
	if spotLTP <= 0 && tb.kiteClient != nil {
		quoteKey := spec.SpotQuoteKey()
		if quotes, err := tb.kiteClient.GetQuote(quoteKey); err == nil {
			if q, ok := quotes[quoteKey]; ok && q.LastPrice > 0 {
				spotLTP = q.LastPrice
			}
		}
	}
	if spotLTP <= 0 && len(fallbackCandles) > 0 {
		spotLTP = fallbackCandles[len(fallbackCandles)-1].Close
	}
	return spotLTP
}

func (tb *TradingBot) executeOptionsSuperTrendEntry(
	spec *data.IndexSpec,
	mgr *risk.OptionsPositionManager,
	strikeSelector *selection.OptionStrikeSelector,
	optionsExec *execution.OptionsExecutor,
	spotLTP float64,
	trend, action string,
	qty int,
	targetPrem float64,
	expiryType string,
	nextMonthDays, candidatePoolSize int,
	isIndexLive bool,
	nowIST time.Time,
	triggerLabel string,
) bool {
	strikeRes, err := strikeSelector.SelectStrikeByTargetPremium(
		spec.Name, spotLTP, trend,
		targetPrem, expiryType, nextMonthDays,
		tb.kiteClient, candidatePoolSize,
	)
	if err != nil {
		tb.logger.Error("Failed to select OTM strike on entry", map[string]interface{}{"index": spec.Name, "error": err.Error()})
		return false
	}

	realOptionPremium := strikeRes.SelectedLTP
	if tb.kiteClient != nil {
		quoteKey := strikeRes.Exchange + ":" + strikeRes.OptionSymbol
		if quotes, err := tb.kiteClient.GetQuote(quoteKey); err == nil && len(quotes) > 0 {
			if q, ok := quotes[quoteKey]; ok && q.LastPrice > 0 {
				realOptionPremium = q.LastPrice
				tb.logger.Info("Fetched 100% real live Zerodha option market price on entry", map[string]interface{}{"index": spec.Name, "quote_key": quoteKey, "live_price": realOptionPremium, "is_live": isIndexLive})
			}
		} else if isIndexLive {
			tb.logger.Error("Failed to fetch live Zerodha option market quote in LIVE mode - trade aborted", map[string]interface{}{"error": err, "quote_key": quoteKey})
			return false
		}
	} else if isIndexLive {
		tb.logger.Error("Zerodha Kite client uninitialized in LIVE mode - trade aborted", map[string]interface{}{"index": spec.Name, "symbol": strikeRes.OptionSymbol})
		return false
	}

	if realOptionPremium <= 0 {
		tb.logger.Warn("Option strike real market quote unavailable or zero - trade entry aborted", map[string]interface{}{"index": spec.Name, "symbol": strikeRes.OptionSymbol})
		return false
	}

	orderID, fillPrice, err := optionsExec.ExecuteOptionOrder(strikeRes.OptionSymbol, "SELL", qty, realOptionPremium, strikeRes.Exchange, isIndexLive)
	if err != nil {
		tb.logger.Error("Failed to execute option order on entry", map[string]interface{}{"error": err.Error(), "symbol": strikeRes.OptionSymbol})
		return false
	}

	mgr.OnTradeOpened(orderID, strikeRes.OptionSymbol, strikeRes.OptionType, qty, fillPrice, strikeRes.ExpiryDate, nowIST)
	slTriggerPrice := mgr.CalculateSLPrice(fillPrice)
	slOrderID, _ := optionsExec.PlaceOptionSLOrder(strikeRes.OptionSymbol, qty, slTriggerPrice, strikeRes.Exchange, isIndexLive)
	if slOrderID != "" {
		mgr.SetSLOrderID(slOrderID)
	}
	if tb.db != nil {
		_ = tb.db.SaveOpenPosition(tb.ctx, orderID, strikeRes.OptionSymbol, qty, fillPrice, "SELL", slTriggerPrice, "OPTIONS_SUPERTREND", slOrderID)
	}
	_ = mgr.SaveState(tb.ctx)
	tb.logger.Info(triggerLabel+" Entered options position", map[string]interface{}{
		"index":      spec.Name,
		"symbol":     strikeRes.OptionSymbol,
		"spot_ltp":   spotLTP,
		"fill_price": fillPrice,
		"qty":        qty,
		"action":     action,
		"is_live":    isIndexLive,
	})
	return true
}

// monitoringLoop handles health checks and P&L logging

// monitoringLoop handles health checks and P&L logging
func (tb *TradingBot) monitoringLoop() {
	defer tb.wg.Done()

	tb.logger.Info("Monitoring loop started", nil)

	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	lastMarginCheck := time.Now()
	lastPnLLog := time.Now()

	for {
		select {
		case <-tb.ctx.Done():
			return
		case <-ticker.C:
			now := time.Now()

			ticks, loss := tb.ticker.GetMetrics()
			tb.logger.Info("Ticker Health Status", map[string]interface{}{
				"ticks_received": ticks,
				"packet_loss":    loss,
				"connected":      tb.ticker.IsConnected(),
			})

			if now.Sub(lastMarginCheck) > 5*time.Minute {
				tb.resilientExec.HandleMarginChange(50000)
				lastMarginCheck = now
			}

			if now.Sub(lastPnLLog) > 15*time.Minute {
				metrics := tb.riskMgr.GetMetrics()
				tb.logger.Info("P&L Update", map[string]interface{}{
					"daily_pnl":    metrics["daily_pnl"].(float64),
					"trades":       metrics["trades_today"].(int),
					"drawdown_pct": metrics["drawdown_pct"].(float64),
				})

				lastPnLLog = now
			}

			metrics := tb.riskMgr.GetMetrics()
			if metrics["circuit_breaker_active"].(bool) {
				tb.logger.Warn("Equity Circuit Breaker Active: New equity orders paused for today", map[string]interface{}{
					"daily_pnl": metrics["daily_pnl"],
				})
			}
		}
	}
}

func (tb *TradingBot) startupChecks() error {
	tb.logger.Info("Running startup checks...", nil)

	now := time.Now()
	if now.Hour() < 9 || (now.Hour() == 9 && now.Minute() < 15) || now.Hour() > 15 {
		tb.logger.Warn("Market closed, but continuing anyway", map[string]interface{}{})
	}

	tb.logger.Info("✓ Startup checks passed", nil)
	return nil
}

func (tb *TradingBot) waitForShutdown() {
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	<-sigChan
	tb.logger.Info("Shutdown signal received", nil)

	tb.shutdown()
}

func (tb *TradingBot) shutdown() {
	tb.logger.Info("Initiating shutdown...", nil)
	tb.running = false
	tb.cancel()

	positions := tb.riskMgr.GetOpenPositions()
	for orderID, pos := range positions {
		if tb.execMgr.LiveTrading && tb.cfg.SquareOffOnShutdown {
			// Live trading safety square-off: place opposite market order
			var txnType string
			if pos.Side == "BUY" {
				txnType = "SELL"
			} else {
				txnType = "BUY"
			}

			orderReq := execution.OrderRequest{
				TradingSymbol:   pos.Symbol,
				Exchange:        "NSE",
				Quantity:        pos.Quantity,
				TransactionType: txnType,
				OrderType:       execution.OrderType(tb.cfg.DefaultOrderType),
				Product:         "MIS",
				Validity:        "DAY",
				Strategy:        pos.Strategy,
			}
			if orderReq.OrderType == execution.OrderTypeLimit {
				price := pos.LatestPrice
				if price == 0 {
					price = pos.EntryPrice
				}
				orderReq.Price = &price
			}

			_, err := tb.execMgr.PlaceOrder(orderReq)
			if err != nil {
				tb.logger.Error("Failed to square off position on shutdown", map[string]interface{}{"error": err.Error(), "symbol": pos.Symbol})
			} else {
				tb.logger.Info("Squared off live position on shutdown", map[string]interface{}{"symbol": pos.Symbol, "qty": pos.Quantity})
				tb.riskMgr.OnOrderClose(orderID, pos.LatestPrice, pos.Quantity)
				_ = tb.db.CloseOpenPosition(tb.ctx, orderID, pos.LatestPrice)
			}
		} else if !tb.execMgr.LiveTrading {
			tb.execMgr.CancelOrder(orderID)
			tb.riskMgr.OnOrderClose(orderID, pos.LatestPrice, pos.Quantity)
			_ = tb.db.CloseOpenPosition(tb.ctx, orderID, pos.LatestPrice)
		} else {
			// In live trading when SquareOffOnShutdown is false:
			// Preserve open position in DB and memory so startup recovery can re-attach cleanly (Rule 7)
			tb.logger.Info("Preserving live open position across shutdown for startup recovery", map[string]interface{}{
				"symbol":   pos.Symbol,
				"order_id": orderID,
				"qty":      pos.Quantity,
			})
		}
	}

	done := make(chan struct{})
	go func() {
		tb.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(30 * time.Second):
		tb.logger.Warn("Shutdown timeout exceeded", map[string]interface{}{})
	}

	if tb.tracer != nil {
		tb.tracer.Close()
	}
	tb.ticker.Close()
	tb.db.Close()

	metrics := tb.riskMgr.GetMetrics()
	tb.logger.Info("=== Bot Shutdown Complete ===", map[string]interface{}{
		"final_pnl":    metrics["daily_pnl"].(float64),
		"total_trades": metrics["closed_trades"].(int),
	})

	tb.logger.Sync()
}

func (tb *TradingBot) startWebDashboard() {
	mux := http.NewServeMux()

	mux.HandleFunc("/login", tb.handleLogin)
	mux.HandleFunc("/api/auth/login", tb.handleAuthLogin)
	mux.HandleFunc("/api/auth/logout", tb.handleAuthLogout)
	mux.HandleFunc("/api/auth/me", tb.handleAuthMe)
	mux.HandleFunc("/api/audit-logs", auth.RequireRole("admin")(tb.handleGetAuditLogs))

	mux.HandleFunc("/zt", tb.handleDashboard)
	mux.HandleFunc("/branding/vridhi_logo.jpg", tb.handleVridhiLogo)
	mux.HandleFunc("/branding/vridhi_favicon.jpg", tb.handleVridhiFavicon)
	mux.HandleFunc("/branding/vridhi_mobile_logo.jpg", tb.handleVridhiMobileLogo)
	mux.HandleFunc("/favicon.ico", tb.handleVridhiFavicon)
	mux.HandleFunc("/api/watchlist", tb.handleWatchlist)
	mux.HandleFunc("/api/candles", tb.handleCandles)
	mux.HandleFunc("/api/trades", tb.handleTrades)
	mux.HandleFunc("/api/trades/all", tb.handleTradesAll)
	mux.HandleFunc("/api/orders/rejected", tb.handleOrdersRejected)
	mux.HandleFunc("/api/manual-watchlist", tb.handleDailyManualWatchlist)
	mux.HandleFunc("/api/watchlist/recalculate", tb.handleRecalculateWatchlist)
	mux.HandleFunc("/api/daily-watchlists", tb.handleDailyWatchlistsHistory)
	mux.HandleFunc("/api/config/access-token", tb.handleConfigAccessToken)
	mux.HandleFunc("/api/config/all", tb.handleConfigAll)
	mux.HandleFunc("/api/config/save", tb.handleConfigSave)
	mux.HandleFunc("/api/config/runtime-audit", tb.handleConfigRuntimeAudit)
	mux.HandleFunc("/api/system/restart", auth.RequireRole("admin")(tb.handleSystemRestart))
	mux.HandleFunc("/api/positions", tb.handleActivePositions)
	mux.HandleFunc("/api/options/state", tb.handleOptionsState)
	mux.HandleFunc("/api/options/oi/state", tb.handleOIOptionsState)
	mux.HandleFunc("/api/options/oi/audit", tb.handleOIOptionsAudit)
	mux.HandleFunc("/api/options/indices", tb.handleOptionsIndices)
	mux.HandleFunc("/api/options/reset", tb.handleOptionsReset)
	mux.HandleFunc("/api/options/trade/trailing-sl", tb.handleOptionsTradeTrailingSL)
	mux.HandleFunc("/api/options/supertrends", tb.handleOptionsSuperTrends)
	mux.HandleFunc("/api/options/expected-move", tb.handleOptionsExpectedMove)
	mux.HandleFunc("/api/options/mode", tb.handleOptionsMode)
	mux.HandleFunc("/api/scanner/results", tb.handleScannerResults)
	mux.HandleFunc("/api/scanner/dates", tb.handleScannerDates)
	mux.HandleFunc("/api/scanner/run", tb.handleScannerRun)
	mux.HandleFunc("/api/pro-quant/verdicts", tb.handleProQuantVerdicts)
	mux.HandleFunc("/api/pro-quant/positional", tb.handleProQuantPositional)
	mux.HandleFunc("/api/pro-quant/positional/scan", tb.handleProQuantPositionalScan)
	mux.HandleFunc("/api/seeder/status", tb.handleSeederStatus)
	mux.HandleFunc("/api/seeder/run", tb.handleSeederRun)
	mux.HandleFunc("/api/seeder/verify-fo-candles", tb.handleSeederVerifyFOCandles)
	mux.HandleFunc("/api/daily-watchlist/update-strategy", tb.handleUpdateDailyWatchlistStrategy)
	mux.HandleFunc("/api/exclude-stock", tb.handleExcludeStock)
	mux.HandleFunc("/api/sectors", tb.handleSectors)
	mux.HandleFunc("/api/sectors/reset", tb.handleResetSectors)
	mux.HandleFunc("/api/strategy/stock-audit", tb.handleStockStrategyAudit)
	mux.HandleFunc("/api/strategy/events", tb.handleStrategyEvents)
	mux.HandleFunc("/api/manual-trades/sync", tb.handleManualTradesSync)
	mux.HandleFunc("/api/manual-trades/status", tb.handleManualTradesStatus)
	mux.HandleFunc("/api/footprints/recent", tb.handleFootprintsRecent)
	mux.HandleFunc("/api/footprints/recalculate", tb.handleFootprintsRecalculate)
	mux.HandleFunc("/api/ifp/volume-surge", tb.handleIFPVolumeSurge)
	mux.HandleFunc("/api/ifp/fo-matrix", tb.handleIFPFOMatrix)
	mux.HandleFunc("/api/ifp/fo-dates", tb.handleIFPFODates)
	mux.HandleFunc("/api/ifp/fo-all", tb.handleIFPFOAll)
	mux.HandleFunc("/api/ifp/futures-buildup", tb.handleIFPFuturesBuildup)
	mux.HandleFunc("/api/ifp/futures-buildup/history", tb.handleIFPFuturesBuildupHistory)
	mux.HandleFunc("/api/ifp/settings", tb.handleIFPSettings)
	mux.HandleFunc("/api/indexoi/three-strike", tb.handleIndexOIThreeStrike)
	mux.HandleFunc("/api/indexoi/chain", tb.handleIndexOIChain)
	mux.HandleFunc("/api/indexoi/pulse", tb.handleIndexOIPulse)
	mux.HandleFunc("/api/indexoi/structure", tb.handleIndexOIStructure)
	mux.HandleFunc("/api/indexoi/stocks/list", tb.handleIndexOIStocksList)
	mux.HandleFunc("/api/indexoi/stocks/chain", tb.handleIndexOIStocksChain)
	mux.HandleFunc("/api/indexoi/straddle", tb.handleIndexOIStraddle)
	mux.HandleFunc("/api/gann/levels", tb.handleGannLevels)
	mux.HandleFunc("/api/system/data-freshness", tb.handleSystemDataFreshness)
	mux.HandleFunc("/api/stock/events", tb.handleStockEventsTimeline)
	mux.HandleFunc("/", tb.handleRootRedirect)

	tb.logger.Info("Starting interactive web dashboard on port :8080...", nil)
	authMiddleware := auth.AuthMiddleware(tb.cfg.JWTSecret)
	srv := &http.Server{
		Addr:    ":8080",
		Handler: authMiddleware(mux),
	}

	// Handle graceful shutdown of the HTTP server
	go func() {
		<-tb.ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		tb.logger.Error("Web dashboard server failed", map[string]interface{}{"error": err.Error()})
	}
}

// triggerPreMarketSeeding runs the automated historical candle seeder in background
func (tb *TradingBot) triggerPreMarketSeeding(phase string) {
	if tb.seeder == nil {
		return
	}
	go func() {
		tb.logger.Info(fmt.Sprintf("[PRE_MARKET_SEEDER] Starting %s automated historical data seeding...", phase), nil)
		if err := tb.seeder.RunPreMarketSeeding(context.Background()); err != nil {
			tb.logger.Error(fmt.Sprintf("[PRE_MARKET_SEEDER] %s seeding error", phase), map[string]interface{}{"error": err.Error()})
		}
	}()
}

// initializeNifty50PDH_PDL fetches Nifty 50 constituents and ensures their previous day's candles are stored in DB.
func (tb *TradingBot) initializeNifty50PDH_PDL(loc *time.Location) {
	tb.logger.Info("Initializing Nifty 50 previous day high/low reference database...", nil)
	nifty50Map, err := tb.securityMaster.GetNifty50Constituents(tb.ctx)
	if err != nil {
		tb.logger.Error("Failed to fetch Nifty 50 constituents for startup PDH/PDL caching", map[string]interface{}{"error": err.Error()})
		return
	}

	countCached := 0
	countFetched := 0

	for symbol, token := range nifty50Map {
		_, _, _, _, err := tb.queryPreviousDayHighLow(token, loc)
		if err == nil {
			countCached++
			continue
		}

		// Not in database, fetch from Zerodha
		if err := tb.fetchAndStorePreviousDayCandles(token, symbol, loc); err != nil {
			tb.logger.Error("Failed to cache previous day candles for Nifty 50 stock on startup", map[string]interface{}{
				"symbol": symbol,
				"error":  err.Error(),
			})
		} else {
			countFetched++
		}
	}

	tb.logger.Info("Nifty 50 startup PDH/PDL caching complete", map[string]interface{}{
		"already_cached": countCached,
		"newly_fetched":  countFetched,
	})
}

func parseTimeHM(timeStr string) (int, int, error) {
	return data.ParseTimeHM(timeStr)
}

// getLeverage retrieves the cached leverage for a symbol, defaulting to 5.0
func (tb *TradingBot) getLeverage(symbol string) float64 {
	tb.leverageMutex.RLock()
	defer tb.leverageMutex.RUnlock()
	if lev, exists := tb.watchlistLeverage[symbol]; exists && lev > 0 {
		return lev
	}
	return 5.0
}

// loadTickSizes fetches the NSE instrument list from Zerodha and caches the tick sizes
func (tb *TradingBot) loadTickSizes() {
	tb.logger.Info("Loading NSE instrument tick sizes in background...", nil)
	instruments, err := tb.kiteClient.GetInstrumentsByExchange("NSE")
	if err != nil {
		tb.logger.Error("Failed to fetch NSE instruments for tick sizes, using static fallback map", map[string]interface{}{"error": err.Error()})
		return
	}

	tb.tickSizesMutex.Lock()
	defer tb.tickSizesMutex.Unlock()

	for _, inst := range instruments {
		if inst.Segment == "NSE" && inst.InstrumentType == "EQ" {
			tb.tickSizes[inst.TradingSymbol] = inst.TickSize
		}
	}
	tb.logger.Info("Successfully loaded background NSE tick size cache", map[string]interface{}{"count": len(tb.tickSizes)})
}

// getTickSize retrieves the tick size for a symbol, defaulting to 0.05
func (tb *TradingBot) getTickSize(symbol string) float64 {
	tb.tickSizesMutex.RLock()
	size, exists := tb.tickSizes[symbol]
	tb.tickSizesMutex.RUnlock()

	if exists && size > 0 {
		return size
	}
	return 0.05
}

// getBroadSubscriptionTokens retrieves all F&O stock tokens and Nifty 50 constituent tokens
func (tb *TradingBot) getBroadSubscriptionTokens() ([]int64, error) {
	tokensMap := make(map[int64]bool)

	// 1. Fetch active F&O stocks
	foStocks, err := tb.securityMaster.GetFOStocks(tb.ctx)
	if err != nil {
		tb.logger.Warn("Failed to fetch F&O stocks for broad subscription. Continuing with Nifty 50 only.", map[string]interface{}{"error": err.Error()})
	} else {
		for sym, token := range foStocks {
			if token > 0 {
				tokensMap[token] = true
				if tb.footprintScanner != nil {
					tb.footprintScanner.RegisterInstrument(token, sym)
				}
			}
		}
	}

	// 2. Fetch Nifty 50 constituents
	nifty50, err := tb.securityMaster.GetNifty50Constituents(tb.ctx)
	if err != nil {
		tb.logger.Warn("Failed to fetch Nifty 50 constituents for broad subscription.", map[string]interface{}{"error": err.Error()})
	} else {
		for sym, token := range nifty50 {
			if token > 0 {
				tokensMap[token] = true
				if tb.footprintScanner != nil {
					tb.footprintScanner.RegisterInstrument(token, sym)
				}
			}
		}
	}

	// 3. Add Nifty Index Tokens (99926009 & 256265)
	tokensMap[99926009] = true
	tokensMap[256265] = true

	// 4. Save to tb.broadSubscriptionTokens in memory
	tb.broadTokensMutex.Lock()
	for token := range tokensMap {
		tb.broadSubscriptionTokens[token] = true
	}
	tb.broadTokensMutex.Unlock()

	// 5. Convert to slice
	tokens := make([]int64, 0, len(tokensMap))
	for token := range tokensMap {
		tokens = append(tokens, token)
	}

	return tokens, nil
}

// isBroadSubscriptionToken checks if a token is part of the broad subscription watchlist
func (tb *TradingBot) isBroadSubscriptionToken(token int64) bool {
	tb.broadTokensMutex.RLock()
	defer tb.broadTokensMutex.RUnlock()
	return tb.broadSubscriptionTokens[token]
}

// getTodayManualWatchlist returns today's cached manual watchlist items (format: "SYMBOL:SELECTOR").
func (tb *TradingBot) getTodayManualWatchlist() []string {
	if tb.db == nil {
		return nil
	}
	todayStr := time.Now().In(data.ISTLocation).Format("2006-01-02")
	tb.manualWatchlistCacheMutex.RLock()
	if tb.manualWatchlistCacheDate == todayStr && tb.manualWatchlistCache != nil {
		res := make([]string, len(tb.manualWatchlistCache))
		copy(res, tb.manualWatchlistCache)
		tb.manualWatchlistCacheMutex.RUnlock()
		return res
	}
	tb.manualWatchlistCacheMutex.RUnlock()

	tb.manualWatchlistCacheMutex.Lock()
	defer tb.manualWatchlistCacheMutex.Unlock()
	// Double-check after acquiring write lock
	if tb.manualWatchlistCacheDate == todayStr && tb.manualWatchlistCache != nil {
		res := make([]string, len(tb.manualWatchlistCache))
		copy(res, tb.manualWatchlistCache)
		return res
	}

	todayDate, err := time.ParseInLocation("2006-01-02", todayStr, data.ISTLocation)
	if err != nil {
		todayDate = time.Now().In(data.ISTLocation)
	}
	list, err := tb.db.GetDailyManualWatchlist(tb.ctx, todayDate)
	if err != nil {
		list = []string{}
	}
	selMap := make(map[string]string, len(list))
	for _, item := range list {
		parts := strings.Split(item, ":")
		cleanSym := normalizeSymbolAlias(strings.TrimSpace(strings.ToUpper(parts[0])))
		sel := selection.SelectorNews
		if len(parts) > 1 && parts[1] != "" {
			sel = selection.NormalizeSelectorName(parts[1])
		}
		if cleanSym != "" && sel != "" {
			selMap[cleanSym] = sel
		}
	}
	tb.manualWatchlistCache = list
	tb.manualWatchlistMap = selMap
	tb.manualWatchlistCacheDate = todayStr

	res := make([]string, len(list))
	copy(res, list)
	return res
}

// getManualStockSelector returns the selector assigned to a manual stock if present in today's manual watchlist.
func (tb *TradingBot) getManualStockSelector(symbol string) (string, bool) {
	cleanSym := normalizeSymbolAlias(strings.TrimSpace(strings.ToUpper(symbol)))
	if cleanSym == "" {
		return "", false
	}
	todayStr := time.Now().In(data.ISTLocation).Format("2006-01-02")

	tb.manualWatchlistCacheMutex.RLock()
	if tb.manualWatchlistCacheDate == todayStr && tb.manualWatchlistMap != nil {
		sel, ok := tb.manualWatchlistMap[cleanSym]
		tb.manualWatchlistCacheMutex.RUnlock()
		return sel, ok
	}
	tb.manualWatchlistCacheMutex.RUnlock()

	// Populate cache
	_ = tb.getTodayManualWatchlist()

	tb.manualWatchlistCacheMutex.RLock()
	sel, ok := tb.manualWatchlistMap[cleanSym]
	tb.manualWatchlistCacheMutex.RUnlock()
	return sel, ok
}

// InvalidateManualWatchlistCache clears the in-memory manual watchlist cache.
func (tb *TradingBot) InvalidateManualWatchlistCache() {
	tb.manualWatchlistCacheMutex.Lock()
	tb.manualWatchlistCache = nil
	tb.manualWatchlistMap = make(map[string]string)
	tb.manualWatchlistCacheDate = ""
	tb.manualWatchlistCacheMutex.Unlock()
}

// isManualStock checks if a symbol was added as a manual stock for today
func (tb *TradingBot) isManualStock(symbol string) bool {
	cleanSymbol := normalizeSymbolAlias(strings.TrimSpace(strings.ToUpper(symbol)))
	if cleanSymbol == "" {
		return false
	}

	tb.watchlistSelectorMapMutex.RLock()
	assigned, exists := tb.watchlistSelectorMap[cleanSymbol]
	if !exists {
		assigned, exists = tb.watchlistSelectorMap[symbol]
	}
	tb.watchlistSelectorMapMutex.RUnlock()
	if exists {
		upAssigned := strings.ToUpper(assigned)
		if strings.HasPrefix(upAssigned, "MANUAL") || upAssigned == "MA" {
			return true
		}
	}

	tb.symbolProvenanceMutex.RLock()
	provs, pExists := tb.symbolProvenance[cleanSymbol]
	if !pExists {
		provs, pExists = tb.symbolProvenance[symbol]
	}
	tb.symbolProvenanceMutex.RUnlock()
	if pExists {
		for _, p := range provs {
			upP := strings.ToUpper(p)
			if strings.HasPrefix(upP, "MANUAL") || upP == "MA" {
				return true
			}
		}
	}

	if tb.db != nil {
		if _, ok := tb.getManualStockSelector(cleanSymbol); ok {
			return true
		}
	}
	return false
}

// restoreManualWatchlist loads today's manual stocks from the database and initializes them for trading upon bot startup/restart
func (tb *TradingBot) restoreManualWatchlist() {
	if tb.db == nil {
		return
	}
	nowIST := time.Now().In(data.ISTLocation)
	todayStr := nowIST.Format("2006-01-02")
	todayDate, err := time.ParseInLocation("2006-01-02", todayStr, data.ISTLocation)
	if err != nil {
		todayDate = nowIST
	}

	manualList, mErr := tb.db.GetDailyManualWatchlist(tb.ctx, todayDate)
	dbItems, dErr := tb.db.GetDailyWatchlist(tb.ctx, todayStr)

	symbolSelectorMap := make(map[string]string)
	if mErr == nil && len(manualList) > 0 {
		for _, rawItem := range manualList {
			parts := strings.Split(rawItem, ":")
			sym := normalizeSymbolAlias(strings.TrimSpace(strings.ToUpper(parts[0])))
			sel := selection.SelectorPDHPDL
			if len(parts) > 1 && parts[1] != "" {
				sel = selection.NormalizeSelectorName(parts[1])
			}
			if sym != "" {
				symbolSelectorMap[sym] = sel
			}
		}
	}
	if dErr == nil && len(dbItems) > 0 {
		for _, it := range dbItems {
			for _, part := range strings.Split(it.Selectors, ",") {
				if strings.HasPrefix(part, "MANUAL:") {
					assignedSel := selection.NormalizeSelectorName(strings.TrimPrefix(part, "MANUAL:"))
					if assignedSel != "" && assignedSel != "FO" && assignedSel != "SECTOR" {
						if _, ok := symbolSelectorMap[it.Symbol]; !ok {
							symbolSelectorMap[it.Symbol] = assignedSel
						}
					}
					break
				}
			}
		}
	}

	if len(symbolSelectorMap) == 0 {
		tb.logger.Info("No manual stocks configured in database for today", map[string]interface{}{"date": todayStr})
		return
	}

	tb.logger.Info("Restoring manual stocks from database on startup...", map[string]interface{}{
		"date":   todayStr,
		"count":  len(symbolSelectorMap),
		"stocks": symbolSelectorMap,
	})

	var tokensToSubscribe []int64
	var wItems []data.DailyWatchlistItem

	for sym, sel := range symbolSelectorMap {
		token := tb.resolveSymbolToken(tb.ctx, sym)
		if token <= 0 {
			tb.logger.Warn("Failed to resolve token for manual stock on startup", map[string]interface{}{"symbol": sym})
			continue
		}

		tb.watchlistSelectorMapMutex.Lock()
		tb.watchlistSelectorMap[sym] = "MANUAL:" + sel
		tb.watchlistSelectorMapMutex.Unlock()

		tb.symbolProvenanceMutex.Lock()
		newProvs := []string{"MANUAL", "MANUAL:" + sel, sel}

		tb.symbolProvenance[sym] = newProvs
		tb.symbolProvenanceMutex.Unlock()

		tb.watchlistMutex.Lock()
		tb.watchlist[sym] = token
		tb.watchlistMutex.Unlock()

		tokensToSubscribe = append(tokensToSubscribe, token)
		wItems = append(wItems, data.DailyWatchlistItem{
			Date:      todayStr,
			Symbol:    sym,
			Token:     token,
			Selectors: "MANUAL:" + sel,
		})

	}

	// Subscribe tokens on live WebSocket ticker
	if len(tokensToSubscribe) > 0 && tb.ticker != nil {
		tb.ticker.Subscribe(tokensToSubscribe)
	}

	// Ensure daily_watchlists table has these items so UI immediately displays them
	if len(wItems) > 0 {
		_ = tb.db.UpsertDailyWatchlistItems(tb.ctx, wItems)
	}

	// Strictly attach to strategy engines according to configured strategy selection rules and bind PDH/PDL levels FIRST
	tb.ReconcileStrategyWatchlists()

	// Warm up historical candle buffers and reference levels AFTER strategy engines have reference levels bound
	for sym := range symbolSelectorMap {
		tb.watchlistMutex.RLock()
		token := tb.watchlist[sym]
		tb.watchlistMutex.RUnlock()
		if token > 0 {
			go tb.catchUpHistoricalCandles(sym, token)
		}
	}

	tb.logger.Info("Successfully restored manual stocks on startup for trading", map[string]interface{}{
		"date":  todayStr,
		"count": len(tokensToSubscribe),
	})
}

// setAutoSelectionDone sets the autoSelectionDoneToday flag thread-safely
func (tb *TradingBot) setAutoSelectionDone(done bool) {
	tb.autoSelectionMutex.Lock()
	tb.autoSelectionDoneToday = done
	tb.autoSelectionMutex.Unlock()
}

// isAutoSelectionDone checks the autoSelectionDoneToday flag thread-safely
func (tb *TradingBot) isAutoSelectionDone() bool {
	tb.autoSelectionMutex.RLock()
	defer tb.autoSelectionMutex.RUnlock()
	return tb.autoSelectionDoneToday
}

// GetOptionsPosManager returns the position manager for a given index symbol or default
func (tb *TradingBot) GetOptionsPosManager(indexSym string) *risk.OptionsPositionManager {
	spec, _ := data.ResolveIndexSpec(indexSym)
	if tb.optionsPosMgrs != nil {
		if mgr, ok := tb.optionsPosMgrs[spec.Name]; ok && mgr != nil {
			return mgr
		}
		if mgr, ok := tb.optionsPosMgrs[spec.CleanPrefix]; ok && mgr != nil {
			return mgr
		}
	}
	return tb.optionsPosMgr
}

// ensureOptionsHistoricalData fetches historical 5m candles for specified or active indices up to current time
func (tb *TradingBot) ensureOptionsHistoricalData(indexNames ...string) {
	if tb.kiteClient == nil {
		return
	}

	targets := indexNames
	if len(targets) == 0 {
		targets = []string{"NIFTY 50", "NIFTY BANK", "BSE SENSEX", "FINNIFTY", "MIDCPNIFTY"}
	}

	now := time.Now().In(data.ISTLocation)
	startDate := now.AddDate(0, 0, -5)

	for _, idxName := range targets {
		time.Sleep(500 * time.Millisecond)
		spec, _ := data.ResolveIndexSpec(idxName)
		token := spec.SpotToken
		if token <= 0 {
			continue
		}

		tb.logger.Info("Syncing latest 5m historical candles from Zerodha API...", map[string]interface{}{"index": spec.Name, "token": token, "from": startDate.Format("2006-01-02 15:04:05"), "to": now.Format("2006-01-02 15:04:05")})

		var hist []data.HistoricalData
		var err error
		for attempt := 1; attempt <= 3; attempt++ {
			hist, err = tb.kiteClient.GetHistoricalData(int(token), "5minute", startDate, now, false, false)
			if err == nil && len(hist) > 0 {
				break
			}
			time.Sleep(1000 * time.Millisecond)
		}
		if err != nil || len(hist) == 0 {
			tb.logger.Error("Failed to fetch historical candles for index", map[string]interface{}{"index": spec.Name, "token": token, "error": fmt.Sprintf("%v", err)})
			continue
		}

		inserted := 0
		for _, c := range hist {
			color := "DOJI"
			if c.Close > c.Open {
				color = "GREEN"
			} else if c.Close < c.Open {
				color = "RED"
			}
			vwap := (c.Open + c.High + c.Low + c.Close) / 4.0
			cDateIST := time.Date(c.Date.Year(), c.Date.Month(), c.Date.Day(), c.Date.Hour(), c.Date.Minute(), c.Date.Second(), 0, data.ISTLocation)
			err := tb.db.InsertCandle("candles_5m", token, cDateIST, c.Open, c.High, c.Low, c.Close, int64(c.Volume), vwap, c.Low, c.High, 500, color)
			if err == nil {
				inserted++
			}
		}
		tb.logger.Info("Seeded/Updated 5m historical candles successfully into DB", map[string]interface{}{"index": spec.Name, "inserted": inserted, "total_fetched": len(hist)})
	}
}

// ensureNifty50OptionsHistoricalData wraps ensureOptionsHistoricalData for backwards compatibility
func (tb *TradingBot) ensureNifty50OptionsHistoricalData() {
	tb.ensureOptionsHistoricalData()
}

// ExcludeStock marks a symbol as manually excluded from trade consideration
func (tb *TradingBot) ExcludeStock(symbol string) {
	tb.excludedStocksMutex.Lock()
	defer tb.excludedStocksMutex.Unlock()
	if tb.excludedStocks == nil {
		tb.excludedStocks = make(map[string]bool)
	}
	tb.excludedStocks[symbol] = true
}

// IsStockExcluded checks if a symbol is manually excluded from trading
func (tb *TradingBot) IsStockExcluded(symbol string) bool {
	tb.excludedStocksMutex.RLock()
	defer tb.excludedStocksMutex.RUnlock()
	if tb.excludedStocks == nil {
		return false
	}
	return tb.excludedStocks[symbol]
}

// ClearStockExclusion removes exclusion for a symbol
func (tb *TradingBot) ClearStockExclusion(symbol string) {
	tb.excludedStocksMutex.Lock()
	defer tb.excludedStocksMutex.Unlock()
	if tb.excludedStocks != nil {
		delete(tb.excludedStocks, symbol)
	}
}

func main() {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to load config: %v\n", err)
		os.Exit(1)
	}

	bot, err := NewTradingBot(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to create bot: %v\n", err)
		os.Exit(1)
	}

	if err := bot.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "Bot error: %v\n", err)
		os.Exit(1)
	}
}

func aggregate5mTo15m(candles5m []data.Candle) []data.Candle {
	if len(candles5m) < 3 {
		return nil
	}
	var out []data.Candle
	var cur *data.Candle
	curBucket := int64(-1)
	for _, c := range candles5m {
		tIST := data.NormalizeToIST(c.Time)
		bucket := tIST.Unix() / 900
		if bucket != curBucket {
			if cur != nil {
				out = append(out, *cur)
			}
			cCopy := c
			cCopy.Time = time.Unix(bucket*900, 0).In(data.ISTLocation)
			cur = &cCopy
			curBucket = bucket
		} else if cur != nil {
			if c.High > cur.High {
				cur.High = c.High
			}
			if c.Low < cur.Low {
				cur.Low = c.Low
			}
			cur.Close = c.Close
			cur.Volume += c.Volume
			cur.VWAP = c.VWAP
		}
	}
	if cur != nil {
		out = append(out, *cur)
	}
	return out
}

func (tb *TradingBot) evaluateProQuantOnCandleClose(symbol string, candle *data.Candle) {
	if tb.proQuantEngine == nil || tb.db == nil || candle == nil {
		return
	}
	cfg := tb.proQuantEngine.GetConfig()
	if !cfg.Enabled {
		return
	}
	tIST := data.NormalizeToIST(candle.Time)
	if cfg.Timeframe == "15m" && tIST.Minute()%15 != 10 {
		return
	}
	if !tb.proQuantEngine.IsTickFresh(symbol, data.NowIST()) {
		return
	}

	raw5m, err := tb.db.GetLastNCandles("candles_5m", candle.Token, 150)
	if err != nil || len(raw5m) == 0 {
		return
	}
	evalCandles := raw5m
	if cfg.Timeframe == "15m" {
		evalCandles = aggregate5mTo15m(raw5m)
	}

	verdict := tb.proQuantEngine.EvaluateCandleClose(symbol, evalCandles, 0, data.NowIST())
	if verdict.Action == "NO_TRADE" {
		return
	}
	if !tb.proQuantEngine.AcquireOrderLock(symbol) {
		return
	}

	entryPrice := verdict.EntryPrice
	if tb.kiteClient != nil {
		if quotes, qErr := tb.kiteClient.GetQuote("NSE:" + symbol); qErr == nil {
			if q, ok := quotes["NSE:"+symbol]; ok {
				if q.LastPrice > 0 {
					entryPrice = q.LastPrice
				}
				if len(q.Depth.Buy) > 0 && len(q.Depth.Sell) > 0 {
					if !tb.proQuantEngine.CheckSpreadGuard(q.Depth.Buy[0].Price, q.Depth.Sell[0].Price) {
						tb.proQuantEngine.ReleaseOrderLock(symbol)
						tb.logger.Warn("ProQuant blocked illiquid spread", map[string]interface{}{"symbol": symbol})
						return
					}
				}
			}
		}
	}

	isPaper := cfg.IntradayPaperMode || tb.cfg == nil || !tb.cfg.LiveTrading
	tb.proQuantEngine.MarkTriggered(symbol)
	tb.logger.Info("ProQuant Signal Verdict", map[string]interface{}{
		"symbol":     symbol,
		"regime":     verdict.Regime,
		"action":     verdict.Action,
		"adx":        verdict.ADX,
		"entry":      entryPrice,
		"sl":         verdict.StopLoss,
		"target":     verdict.Target,
		"paper_mode": isPaper,
		"reason":     verdict.Reason,
	})
}

// RunProQuantPositionalScan scans top liquid NSE leaders on daily candles as of today, updates open CNC trailing SLs,
// and opens new Paper (or Live) Positional CNC trades for qualifying breakouts.
func (tb *TradingBot) RunProQuantPositionalScan(ctx context.Context) ([]strategy.PositionalCandidate, []data.ProQuantPositionalTradeRecord, error) {
	return tb.RunProQuantPositionalScanAsOf(ctx, data.NowIST(), true)
}

// RunProQuantPositionalScanAsOf evaluates top liquid NSE leaders as of targetDate (supports back-date inspection).
func (tb *TradingBot) RunProQuantPositionalScanAsOf(ctx context.Context, targetDate time.Time, allowTradeExecution bool) ([]strategy.PositionalCandidate, []data.ProQuantPositionalTradeRecord, error) {
	if tb.proQuantEngine == nil {
		return nil, nil, fmt.Errorf("proQuantEngine not initialized")
	}
	cfg := tb.proQuantEngine.GetConfig()
	nowIST := data.NormalizeToIST(targetDate)
	if nowIST.Hour() == 0 && nowIST.Minute() == 0 {
		nowIST = time.Date(nowIST.Year(), nowIST.Month(), nowIST.Day(), 15, 30, 0, 0, data.ISTLocation)
	}
	isPaper := cfg.PositionalPaperMode || tb.cfg == nil || !tb.cfg.LiveTrading

	universe := []string{
		"RELIANCE", "HDFCBANK", "ICICIBANK", "SBIN", "TCS",
		"INFY", "LT", "BHARTIARTL", "ITC", "AXISBANK",
		"KOTAKBANK", "SUNPHARMA", "MARUTI", "TITAN", "BAJFINANCE",
	}

	existingTrades, _ := tb.db.GetProQuantPositionalTrades(ctx, 100)
	openBySymbol := make(map[string]bool)
	for _, tr := range existingTrades {
		if tr.Status == "OPEN" {
			openBySymbol[tr.Symbol] = true
		}
	}

	candidates := make([]strategy.PositionalCandidate, 0, len(universe))
	dailyBySym := make(map[string][]data.Candle)
	for _, sym := range universe {
		if tb.kiteClient == nil || tb.securityMaster == nil {
			candidates = append(candidates, strategy.PositionalCandidate{
				Symbol:    sym,
				ScannedAt: nowIST,
				Reason:    "Zerodha client or SecurityMaster not initialized",
			})
			continue
		}
		token, tokErr := tb.securityMaster.GetInstrumentToken(sym)
		if tokErr != nil || token == 0 {
			candidates = append(candidates, strategy.PositionalCandidate{
				Symbol:    sym,
				ScannedAt: nowIST,
				Reason:    fmt.Sprintf("Token lookup failed: %v", tokErr),
			})
			continue
		}
		from := nowIST.AddDate(0, 0, -365)
		hist, err := tb.kiteClient.GetHistoricalData(int(token), "day", from, nowIST, false, false)
		if err != nil || len(hist) == 0 {
			errMsg := "no daily candles returned"
			if err != nil {
				errMsg = err.Error()
			}
			candidates = append(candidates, strategy.PositionalCandidate{
				Symbol:    sym,
				ScannedAt: nowIST,
				Reason:    fmt.Sprintf("Zerodha API error: %s", errMsg),
			})
			continue
		}
		daily := make([]data.Candle, 0, len(hist))
		for _, h := range hist {
			tIST := data.NormalizeToIST(h.Date)
			if tIST.After(nowIST) {
				continue
			}
			daily = append(daily, data.Candle{
				Token:  token,
				Time:   tIST,
				Open:   h.Open,
				High:   h.High,
				Low:    h.Low,
				Close:  h.Close,
				Volume: int64(h.Volume),
			})
		}
		dailyBySym[sym] = daily
		cand := strategy.EvaluatePositionalCandidate(sym, daily, 0, cfg, nowIST)
		candidates = append(candidates, cand)

		if allowTradeExecution && cand.Qualified && !openBySymbol[sym] {
			entryPrice := cand.Close
			if quotes, qErr := tb.kiteClient.GetQuote("NSE:" + sym); qErr == nil {
				if q, ok := quotes["NSE:"+sym]; ok && q.LastPrice > 0 {
					entryPrice = q.LastPrice
				}
			}
			sl := entryPrice - 2.0*cand.ATR14
			if sl <= 0 || sl >= entryPrice {
				sl = entryPrice * 0.96
			}
			riskAmt := 100000.0 * (cfg.RiskPerTradePct / 100.0)
			if tb.cfg != nil && tb.cfg.InitialCapital > 0 {
				riskAmt = tb.cfg.InitialCapital * (cfg.RiskPerTradePct / 100.0)
			}
			qty := int(riskAmt / (entryPrice - sl))
			if qty < 1 {
				qty = 1
			}
			rec := data.ProQuantPositionalTradeRecord{
				Symbol:       sym,
				Side:         "BUY",
				EntryDate:    nowIST,
				EntryPrice:   entryPrice,
				Quantity:     qty,
				StopLoss:     sl,
				TrailingSL:   sl,
				HighestClose: entryPrice,
				CurrentPrice: entryPrice,
				Status:       "OPEN",
				PaperMode:    isPaper,
				UpdatedAt:    nowIST,
			}
			if _, err := tb.db.UpsertProQuantPositionalTrade(ctx, rec); err == nil {
				openBySymbol[sym] = true
			}
		}
	}

	// Update OPEN positional trades with latest prices & trailing SL (only on live/today scans)
	for _, tr := range existingTrades {
		if !allowTradeExecution || tr.Status != "OPEN" {
			continue
		}
		latestPrice := tr.CurrentPrice
		if tb.kiteClient != nil {
			if quotes, qErr := tb.kiteClient.GetQuote("NSE:" + tr.Symbol); qErr == nil {
				if q, ok := quotes["NSE:"+tr.Symbol]; ok && q.LastPrice > 0 {
					latestPrice = q.LastPrice
				}
			}
		}
		var atr14, ema20 float64
		if daily, ok := dailyBySym[tr.Symbol]; ok && len(daily) > 20 {
			ind := strategy.NewIndicators(nil, 20, 14, 20)
			atrSeries := ind.CalculateATR(daily)
			closes := make([]float64, len(daily))
			for i, c := range daily {
				closes[i] = c.Close
			}
			ema20Series := ind.CalculateEMA(closes, 20)
			atr14 = atrSeries[len(atrSeries)-1]
			ema20 = ema20Series[len(ema20Series)-1]
		}
		st := strategy.PositionalTrade{
			ID:           tr.ID,
			Symbol:       tr.Symbol,
			Side:         tr.Side,
			EntryDate:    tr.EntryDate,
			EntryPrice:   tr.EntryPrice,
			Quantity:     tr.Quantity,
			StopLoss:     tr.StopLoss,
			TrailingSL:   tr.TrailingSL,
			HighestClose: tr.HighestClose,
			CurrentPrice: tr.CurrentPrice,
			Status:       tr.Status,
			PaperMode:    tr.PaperMode,
		}
		strategy.UpdatePositionalTrade(&st, latestPrice, atr14, ema20, nowIST)
		tr.TrailingSL = st.TrailingSL
		tr.HighestClose = st.HighestClose
		tr.CurrentPrice = st.CurrentPrice
		tr.UnrealizedPnL = st.UnrealizedPnL
		tr.RealizedPnL = st.RealizedPnL
		tr.Status = st.Status
		tr.ExitReason = st.ExitReason
		tr.UpdatedAt = nowIST
		_, _ = tb.db.UpsertProQuantPositionalTrade(ctx, tr)
	}

	if allowTradeExecution && tb.positionalCache != nil {
		tb.positionalCache.SetScanResult(candidates, nowIST)
	}
	updatedTrades, _ := tb.db.GetProQuantPositionalTrades(ctx, 100)
	return candidates, updatedTrades, nil
}
