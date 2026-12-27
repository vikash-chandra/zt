package config

import (
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

// Settings holds all configuration for the trading bot
type Settings struct {
	// Zerodha Kite API
	APIKey      string
	APISecret   string
	UserID      string
	AccessToken string
	RedirectURL string
	TokenPrefix string

	// Database
	DBHost     string
	DBPort     int
	DBUser     string
	DBPassword string
	DBName     string
	DBSSLMode  string

	// Trading Parameters
	InitialCapital          float64
	RiskPerTrade            float64
	MaxDailyLossAmount      float64
	MaxTradesPerDay         int
	MaxOpenPositions        int
	MaxLossStreaks          int
	MaxHoldingTimeMin       int
	SLBufferPct             float64
	VBSLBufferPct           float64
	LimitBufferPct          float64
	EntryLimitMode          string
	EntryLimitAnchor        string
	EntryLimitOffsetTicks   int
	EntryLimitMaxChaseTicks int
	EntryLimitTimeoutSec    int
	EntryCancelOnNextCandle bool
	WatchlistMaxPctChange   float64
	MaxCapitalPerTrade      float64

	LVTradeEndTime        string
	StockSelectTime       string
	EVGStockSelectTime    string
	AutoSquareOffTime     string
	StrategyWatchlistSize int
	SectorScannerEnabled  bool
	SectorScannerTopN     int
	SectorScannerWeight   float64

	// Market Hours
	MarketOpenTime  time.Time
	MarketCloseTime time.Time

	// Strategy
	ActiveStrategies            string
	ActiveSelectors             string
	StrategySelectorMap         string
	RiskRewardType              string
	RiskRewardRatio             float64
	SectorMaxBuyPct             float64
	SectorMaxSellPct            float64
	StockMaxBuyPct              float64
	StockMaxSellPct             float64
	VBMasterMaxPct              float64
	VBSLMinPct                  float64
	VBSLMaxPct                  float64
	VBMinGapPct                 float64
	VBConfirmMinPct             float64
	VBConfirmMaxPct             float64
	VBMasterMaxWickPct          float64
	VBStockMaxDayChangePct      float64
	VBTradeEndTime              string
	FBGapUpMinPct               float64
	FBGapUpMaxPct               float64
	FBGapDownMinPct             float64
	FBGapDownMaxPct             float64
	FBMaxConfirmationPct        float64
	FBMasterMaxWickPct          float64
	FBTradeEndTime              string
	FBSLBufferPct               float64
	FBCandleTimeframe           string
	FBUseBrokerSL               bool
	FBMinCandlesToIgnore        int
	VBTFakeMasterMaxPct         float64
	VBTMasterMaxPct             float64
	VBTSLMinPct                 float64
	VBTSLMaxPct                 float64
	VBTMasterMaxWickPct         float64
	VBTTradeEndTime             string
	VBTSLBufferPct              float64
	VBTCandleTimeframe          string
	VBTUseBrokerSL              bool
	VBTMinCandlesToIgnore       int
	ES5MaxTradesPerStock        int
	ES5RallyCandles             int
	ES5MinReboundPct            float64
	ES5MasterMaxPct             float64
	ES5MaxInsideCandles         int
	ES5ConfirmMaxPct            float64
	ES5ConfirmMasterMultiplier  float64
	ES5ConfirmMasterMinSizePct  float64
	ES5TradeEndTime             string
	ES5SLBufferPct              float64
	ES5CandleTimeframe          string
	ES5UseBrokerSL              bool
	ES5MinCandlesToIgnore       int
	ES5EMATouchBufferPct        float64
	ES5MasterMaxWickPct         float64
	ES5MaxEntryDistancePct      float64
	ES5MaxSetupWaitCandles      int
	ES5MinPDHPDLRetracePct      float64
	ES5ArcBounceTolerancePct    float64
	ES5BreakoutBufferPct        float64
	ES5BreakoutBufferTicks      int
	ES5SLUseMasterCandle        bool
	VBBreakoutBufferTicks       int
	VBTBreakoutBufferTicks      int
	FBBreakoutBufferTicks       int
	LVBreakoutBufferTicks       int
	ES5LimitTimeoutSec          int
	VBLimitTimeoutSec           int
	VBTLimitTimeoutSec          int
	FBLimitTimeoutSec           int
	LVLimitTimeoutSec           int
	ES5CancelOnNextCandle       bool
	VBCancelOnNextCandle        bool
	VBTCancelOnNextCandle       bool
	FBCancelOnNextCandle        bool
	LVCancelOnNextCandle        bool
	LVRequireIFPValidation      bool
	VBRequireIFPValidation      bool
	FBRequireIFPValidation      bool
	VBTRequireIFPValidation     bool
	ES5RequireIFPValidation     bool
	MarketTrendAlignmentEnabled bool
	MarketTrendNiftyEMAPeriod   int
	VBEnforceMarketTrend        bool
	LVEnforceMarketTrend        bool
	ES5EnforceMarketTrend       bool
	VBTEnforceMarketTrend       bool
	FBEnforceMarketTrend        bool
	CandleIntervalSec           int
	VWAPWindow                  int
	ATRPeriod                   int
	OBIWindow                   int
	DefaultOrderType            string
	MaxOrderRetries             int

	// EMA Indicators
	EMAFastPeriod        int
	EMASlowPeriod        int
	EMACandleInterval    string
	EMAEnabledForTrading bool

	// Monitoring
	LogLevel              string
	HealthCheckInterval   time.Duration
	MarginCheckInterval   time.Duration
	PositionCheckInterval time.Duration

	// Live Trading mode
	LiveTrading          bool
	SquareOffOnShutdown  bool
	LVUseBrokerSL        bool
	VBUseBrokerSL        bool
	LVMinCandlesToIgnore int
	VBMinCandlesToIgnore int
	LVCandleTimeframe    string
	VBCandleTimeframe    string
	AWSHostIP            string
	BroadSubscribe       bool
	MorningBroadAggStart string
	MorningBroadAggEnd   string

	// Restart Time Gate Controls
	RestartAllowedBefore string
	RestartAllowedAfter  string

	// Manual Trading Sync & Risk-Reward Configuration
	ManualTradeSyncEnabled        bool
	ManualTradePollMinutes        int
	ManualTradeAttachedRRStrategy string
	ManualTradeRRRatio            float64
	ManualTradePartialExitPct     float64
	ManualTradeDefaultSLPct       float64
	ManualTradeMoveSLToCost       bool
	ManualTradeCostBufferPct      float64
	ManualTradeUseBrokerSL        bool

	// Options Strategy Config
	Options OptionsConfig

	// Quant Stock Scanner Config
	Scanner ScannerConfig

	// Zerodha Brokerage & Tax Configuration
	Charges ChargesConfig

	// Enterprise Authentication & JWT Security
	JWTSecret      string
	JWTExpiryHours int
}

type ChargesConfig struct {
	EquityIntradayBrokeragePct   float64
	EquityIntradayBrokerageMax   float64
	EquityIntradaySTTSellPct     float64
	EquityIntradayExchangePct    float64
	EquityIntradayStampBuyPct    float64
	OptionsBrokerageFlatPerOrder float64
	OptionsSTTSellPct            float64
	OptionsExchangePct           float64
	OptionsStampBuyPct           float64
	SEBITurnoverPerCrore         float64
	GSTRatePct                   float64
	CalculateChargesEnabled      bool
}

type OptionsConfig struct {
	LiveTrading             bool
	PaperBalance            float64
	IndexSymbol             string
	BaseLotSize             int
	TargetEntryPremium      float64
	ExpiryType              string
	NextMonthDays           int
	SuperTrendST1Period     int
	SuperTrendST1Factor     float64
	SuperTrendST2Period     int
	SuperTrendST2Factor     float64
	SuperTrendST3Period     int
	SuperTrendST3Factor     float64
	OptionsSLPct            float64
	MaxQuantityMultiplier   int
	ExpiryCutoffTime        string
	MaxBidAskSpreadPct      float64
	TradeMode               string
	AutoSquareOffTime       string
	LastNewTradeTime        string
	SuperTrendCutoffTime    string
	TrailSLEnabled          bool
	TrailSLBufferPct        float64
	TrailSLBufferTicks      int
	SLBufferTicks           int
	MasterCandleBufferTicks int
	EnableIndexOI           bool
	LimitBufferPct          float64
	MaxTradesPerDay         int
	MaxOrderRetries         int
	StrikeCandidatePoolSize int
	ActiveIndices           []string
	LiveIndices             []string

	// OI Breakout Options Buying Strategy (1m Spot + 3m IndexOI) - strictly independent from SuperTrend
	OISymbols                []string
	OICandleTF               string
	OIIntervalMin            int
	OIStrikeStep             float64
	OIShiftBuffer            float64
	OIThreshold              int64
	OILookbackCount          int
	OISpikeBars              int
	OIPEBreakdownMin         float64
	OICEATouchBuffer         float64
	OICEAMaxPullback         float64
	OICEAMinRetraceCandles   int
	OICEAMaxCloseAbove       float64
	OICEBMaxBreakout         float64
	OICEBRetestWindow        int
	OICEBMinBodyPct          float64
	OIStrikeMode             string // "ATM" or "1_ITM"
	OIRollover0DTE           bool
	OIInvertOption           bool    // Buy CE on Put setup, PE on Call setup
	OISpotSLPoints           float64 // +/- 30 index points from entry spot
	OIGannTargetLevel        int     // 1..5 (0 = trail only, no fixed Gann exit)
	OIGannPartialPct         float64 // e.g. 50% partial book at Gann Level 1
	OISLPct                  float64 // Max option premium SL % safety cap
	OIMaxLossPerTrade        float64 // Max loss per trade in INR (default 1500.0)
	OITimeStopMin            int
	OIReentryCooldownCandles int
	OITradeStartTime         string
	OILastNewTradeTime       string
	OIAutoSquareOffTime      string
	OIBaseLotSize            int
	OIMaxTradesPerDay        int
	OIExpiryType             string
	OINextMonthDays          int
	OILimitBufferPct         float64
	OIMaxOrderRetries        int
}

type ScannerConfig struct {
	Enabled              bool
	ExecutionTime        string
	MomentumDays         int
	NewsEnabled          bool
	ClusterDailyEnabled  bool
	ClusterWeeklyEnabled bool
	ClusterEMAFast       int
	ClusterEMAMid        int
	ClusterEMASlow       int
	ClusterMaxSpreadPct  float64
}

// Load loads settings from environment variables
func Load() (*Settings, error) {
	// Load .env file if exists
	_ = godotenv.Load()

	return &Settings{
		// Zerodha
		APIKey:      os.Getenv("KITE_API_KEY"),
		APISecret:   os.Getenv("KITE_API_SECRET"),
		UserID:      os.Getenv("KITE_USER_ID"),
		AccessToken: os.Getenv("KITE_ACCESS_TOKEN"),
		RedirectURL: getEnvOrDefault("KITE_REDIRECT_URL", "http://localhost:8080/callback"),
		TokenPrefix: strings.TrimSpace(getEnvOrDefault("KITE_TOKEN_PREFIX", "vcj:vridhi-token:")),

		// Database
		DBHost:     getEnvOrDefault("DB_HOST", "localhost"),
		DBPort:     getEnvOrDefaultInt("DB_PORT", 5432),
		DBUser:     getEnvOrDefault("DB_USER", "postgres"),
		DBPassword: os.Getenv("DB_PASSWORD"),
		DBName:     getEnvOrDefault("DB_NAME", "zerodha_trading"),
		DBSSLMode:  getEnvOrDefault("DB_SSL_MODE", "disable"),

		// Trading
		InitialCapital:          getEnvOrDefaultFloat("INITIAL_CAPITAL", 100000.0),
		RiskPerTrade:            getEnvOrDefaultFloat("RISK_PER_TRADE", getEnvOrDefaultFloat("RISK_PER_TRADE_INR", 500.0)),
		MaxDailyLossAmount:      getEnvOrDefaultFloat("MAX_DAILY_LOSS_AMOUNT", 0),
		MaxTradesPerDay:         getEnvOrDefaultInt("MAX_TRADES_PER_DAY", 20),
		MaxOpenPositions:        getEnvOrDefaultInt("MAX_OPEN_POSITIONS", 3),
		MaxLossStreaks:          getEnvOrDefaultInt("MAX_LOSS_STREAKS", 3),
		MaxHoldingTimeMin:       getEnvOrDefaultInt("MAX_HOLDING_TIME_MIN", 30),
		SLBufferPct:             getEnvOrDefaultFloat("LV_SL_BUFFER_PCT", 0.1),
		VBSLBufferPct:           getEnvOrDefaultFloat("VB_SL_BUFFER_PCT", 0.1),
		LimitBufferPct:          getEnvOrDefaultFloat("EQUITY_LIMIT_BUFFER_PCT", 0.2),
		EntryLimitMode:          getEnvOrDefault("ENTRY_LIMIT_MODE", "DIRECT_LIMIT"),
		EntryLimitAnchor:        getEnvOrDefault("ENTRY_LIMIT_ANCHOR", "CONFIRMATION_CANDLE"),
		EntryLimitOffsetTicks:   getEnvOrDefaultInt("ENTRY_LIMIT_OFFSET_TICKS", -2),
		EntryLimitMaxChaseTicks: getEnvOrDefaultInt("ENTRY_LIMIT_MAX_CHASE_TICKS", 5),
		EntryLimitTimeoutSec:    getEnvOrDefaultInt("ENTRY_LIMIT_TIMEOUT_SEC", 60),
		EntryCancelOnNextCandle: getEnvOrDefaultBool("ENTRY_CANCEL_ON_NEXT_CANDLE", false),
		WatchlistMaxPctChange:   getEnvOrDefaultFloat("LV_WATCHLIST_MAX_PCT_CHANGE", 100.0),
		MaxCapitalPerTrade:      getEnvOrDefaultFloat("MAX_CAPITAL_PER_TRADE", 20000.0),
		LVTradeEndTime:          getEnvOrDefault("LV_TRADE_END_TIME", "10:45:00"),
		StockSelectTime:         getEnvOrDefault("STOCK_SELECT_TIME", "09:00:00"),
		EVGStockSelectTime:      getEnvOrDefault("EVG_STOCK_SELECT_TIME", "09:00:00"),
		AutoSquareOffTime:       getEnvOrDefault("AUTO_SQUARE_OFF_TIME", "15:20:00"),
		StrategyWatchlistSize:   getEnvOrDefaultInt("STRATEGY_WATCHLIST_SIZE", 10),
		SectorScannerEnabled:    getEnvOrDefaultBool("SECTOR_SCANNER_ENABLED", true),
		SectorScannerTopN:       getEnvOrDefaultInt("SECTOR_SCANNER_TOP_N", 3),
		SectorScannerWeight:     getEnvOrDefaultFloat("SECTOR_SCANNER_WEIGHT", 0.40),

		// Market hours (9:15 AM - 3:30 PM IST)
		MarketOpenTime:  time.Date(2020, 1, 1, 9, 15, 0, 0, time.UTC),
		MarketCloseTime: time.Date(2020, 1, 1, 15, 30, 0, 0, time.UTC),

		// Strategy
		ActiveStrategies:            getEnvOrDefault("ACTIVE_STRATEGIES", "LOW_VOLUME,VANDE_BHARAT,VANDE_BHARAT_TRAP,EMAS5_BREAKOUT"),
		ActiveSelectors:             getEnvOrDefault("ACTIVE_SELECTORS", "FO,SECTOR,PDH_PDL,52WH_52WL"),
		StrategySelectorMap:         getEnvOrDefault("STRATEGY_SELECTOR_MAP", "LOW_VOLUME:PDH_PDL,VANDE_BHARAT:FO,VANDE_BHARAT_TRAP:FO,EMAS5_BREAKOUT:FO"),
		RiskRewardType:              getEnvOrDefault("RISK_REWARD_TYPE", "DYNAMIC_TRAILING"),
		RiskRewardRatio:             getEnvOrDefaultFloat("RISK_REWARD_RATIO", 2.0),
		SectorMaxBuyPct:             getEnvOrDefaultFloat("VB_SECTOR_MAX_BUY_PCT", 2.5),
		SectorMaxSellPct:            getEnvOrDefaultFloat("VB_SECTOR_MAX_SELL_PCT", -3.0),
		StockMaxBuyPct:              getEnvOrDefaultFloat("VB_STOCK_MAX_BUY_PCT", 2.5),
		StockMaxSellPct:             getEnvOrDefaultFloat("VB_STOCK_MAX_SELL_PCT", -2.5),
		VBMasterMaxPct:              getEnvOrDefaultFloat("VB_MASTER_MAX_PCT", 1.8),
		VBSLMinPct:                  getEnvOrDefaultFloat("VB_SL_MIN_PCT", getEnvOrDefaultFloat("VB_CONFIRM_MIN_PCT", 0.5)),
		VBSLMaxPct:                  getEnvOrDefaultFloat("VB_SL_MAX_PCT", getEnvOrDefaultFloat("VB_CONFIRM_MAX_PCT", 1.0)),
		VBMinGapPct:                 getEnvOrDefaultFloat("VB_MIN_GAP_PCT", 2.0),
		VBConfirmMinPct:             getEnvOrDefaultFloat("VB_CONFIRM_MIN_PCT", 0.5),
		VBConfirmMaxPct:             getEnvOrDefaultFloat("VB_CONFIRM_MAX_PCT", 1.0),
		VBMasterMaxWickPct:          getEnvOrDefaultFloat("VB_MASTER_MAX_WICK_PCT", 40.0),
		VBStockMaxDayChangePct:      getEnvOrDefaultFloat("VB_STOCK_MAX_DAY_CHANGE_PCT", 3.0),
		VBTradeEndTime:              getEnvOrDefault("VB_TRADE_END_TIME", "11:00:00"),
		FBGapUpMinPct:               getEnvOrDefaultFloat("FB_GAP_UP_MIN_PCT", 4.0),
		FBGapUpMaxPct:               getEnvOrDefaultFloat("FB_GAP_UP_MAX_PCT", 8.0),
		FBGapDownMinPct:             getEnvOrDefaultFloat("FB_GAP_DOWN_MIN_PCT", 4.0),
		FBGapDownMaxPct:             getEnvOrDefaultFloat("FB_GAP_DOWN_MAX_PCT", 8.0),
		FBMaxConfirmationPct:        getEnvOrDefaultFloat("FB_MAX_CONFIRMATION_PCT", 1.0),
		FBMasterMaxWickPct:          getEnvOrDefaultFloat("FB_MASTER_MAX_WICK_PCT", 40.0),
		FBTradeEndTime:              getEnvOrDefault("FB_TRADE_END_TIME", "11:00:00"),
		FBSLBufferPct:               getEnvOrDefaultFloat("FB_SL_BUFFER_PCT", 0.1),
		FBCandleTimeframe:           getEnvOrDefault("FB_CANDLE_TIMEFRAME", "1m"),
		FBUseBrokerSL:               getEnvOrDefaultBool("FB_USE_BROKER_SL", false),
		FBMinCandlesToIgnore:        getEnvOrDefaultInt("FB_MIN_CANDLES_TO_IGNORE", 0),
		VBTFakeMasterMaxPct:         getEnvOrDefaultFloat("VBT_FAKE_MASTER_MAX_PCT", 3.0),
		VBTMasterMaxPct:             getEnvOrDefaultFloat("VBT_MASTER_MAX_PCT", 1.8),
		VBTSLMinPct:                 getEnvOrDefaultFloat("VBT_SL_MIN_PCT", 0.5),
		VBTSLMaxPct:                 getEnvOrDefaultFloat("VBT_SL_MAX_PCT", 1.0),
		VBTMasterMaxWickPct:         getEnvOrDefaultFloat("VBT_MASTER_MAX_WICK_PCT", 40.0),
		VBTTradeEndTime:             getEnvOrDefault("VBT_TRADE_END_TIME", "11:00:00"),
		VBTSLBufferPct:              getEnvOrDefaultFloat("VBT_SL_BUFFER_PCT", 0.1),
		VBTCandleTimeframe:          getEnvOrDefault("VBT_CANDLE_TIMEFRAME", "5m"),
		VBTUseBrokerSL:              getEnvOrDefaultBool("VBT_USE_BROKER_SL", false),
		VBTMinCandlesToIgnore:       getEnvOrDefaultInt("VBT_MIN_CANDLES_TO_IGNORE", 0),
		ES5MaxTradesPerStock:        getEnvOrDefaultInt("ES5_MAX_TRADES_PER_STOCK", 2),
		ES5RallyCandles:             getEnvOrDefaultInt("ES5_RALLY_CANDLES", 5),
		ES5MinReboundPct:            getEnvOrDefaultFloat("ES5_MIN_REBOUND_PCT", 0.5),
		ES5MasterMaxPct:             getEnvOrDefaultFloat("ES5_MASTER_MAX_PCT", 2.0),
		ES5MaxInsideCandles:         getEnvOrDefaultInt("ES5_MAX_INSIDE_CANDLES", 1),
		ES5ConfirmMaxPct:            getEnvOrDefaultFloat("ES5_CONFIRM_MAX_PCT", 1.0),
		ES5ConfirmMasterMultiplier:  getEnvOrDefaultFloat("ES5_CONFIRM_MASTER_MULTIPLIER", 1.5),
		ES5ConfirmMasterMinSizePct:  getEnvOrDefaultFloat("ES5_CONFIRM_MASTER_MIN_SIZE_PCT", 0.4),
		ES5TradeEndTime:             getEnvOrDefault("ES5_TRADE_END_TIME", "11:00:00"),
		ES5SLBufferPct:              getEnvOrDefaultFloat("ES5_SL_BUFFER_PCT", 0.1),
		ES5CandleTimeframe:          getEnvOrDefault("ES5_CANDLE_TIMEFRAME", "1m"),
		ES5UseBrokerSL:              getEnvOrDefaultBool("ES5_USE_BROKER_SL", false),
		ES5MinCandlesToIgnore:       getEnvOrDefaultInt("ES5_MIN_CANDLES_TO_IGNORE", 0),
		ES5EMATouchBufferPct:        getEnvOrDefaultFloat("ES5_EMA_TOUCH_BUFFER_PCT", 0.10),
		ES5MasterMaxWickPct:         getEnvOrDefaultFloat("ES5_MASTER_MAX_WICK_PCT", 40.0),
		ES5MaxEntryDistancePct:      getEnvOrDefaultFloat("ES5_MAX_ENTRY_DISTANCE_PCT", 0.35),
		ES5MaxSetupWaitCandles:      getEnvOrDefaultInt("ES5_MAX_SETUP_WAIT_CANDLES", 6),
		ES5MinPDHPDLRetracePct:      getEnvOrDefaultFloat("ES5_MIN_PDH_PDL_RETRACE_PCT", 0.5),
		ES5ArcBounceTolerancePct:    getEnvOrDefaultFloat("ES5_ARC_BOUNCE_TOLERANCE_PCT", 0.30),
		ES5BreakoutBufferPct:        getEnvOrDefaultFloat("ES5_BREAKOUT_BUFFER_PCT", 0.05),
		ES5BreakoutBufferTicks:      getEnvOrDefaultInt("ES5_BREAKOUT_BUFFER_TICKS", 1),
		ES5SLUseMasterCandle:        getEnvOrDefaultBool("ES5_SL_USE_MASTER_CANDLE", false),
		VBBreakoutBufferTicks:       getEnvOrDefaultInt("VB_BREAKOUT_BUFFER_TICKS", 1),
		VBTBreakoutBufferTicks:      getEnvOrDefaultInt("VBT_BREAKOUT_BUFFER_TICKS", 1),
		FBBreakoutBufferTicks:       getEnvOrDefaultInt("FB_BREAKOUT_BUFFER_TICKS", 1),
		LVBreakoutBufferTicks:       getEnvOrDefaultInt("LV_BREAKOUT_BUFFER_TICKS", 1),
		ES5LimitTimeoutSec:          getEnvOrDefaultInt("ES5_LIMIT_TIMEOUT_SEC", 60),
		VBLimitTimeoutSec:           getEnvOrDefaultInt("VB_LIMIT_TIMEOUT_SEC", 45),
		VBTLimitTimeoutSec:          getEnvOrDefaultInt("VBT_LIMIT_TIMEOUT_SEC", 45),
		FBLimitTimeoutSec:           getEnvOrDefaultInt("FB_LIMIT_TIMEOUT_SEC", 45),
		LVLimitTimeoutSec:           getEnvOrDefaultInt("LV_LIMIT_TIMEOUT_SEC", 30),
		ES5CancelOnNextCandle:       getEnvOrDefaultBool("ES5_CANCEL_ON_NEXT_CANDLE", false),
		VBCancelOnNextCandle:        getEnvOrDefaultBool("VB_CANCEL_ON_NEXT_CANDLE", false),
		VBTCancelOnNextCandle:       getEnvOrDefaultBool("VBT_CANCEL_ON_NEXT_CANDLE", false),
		FBCancelOnNextCandle:        getEnvOrDefaultBool("FB_CANCEL_ON_NEXT_CANDLE", false),
		LVCancelOnNextCandle:        getEnvOrDefaultBool("LV_CANCEL_ON_NEXT_CANDLE", false),
		LVRequireIFPValidation:      getEnvOrDefaultBool("LV_REQUIRE_IFP_VALIDATION", false),
		VBRequireIFPValidation:      getEnvOrDefaultBool("VB_REQUIRE_IFP_VALIDATION", false),
		FBRequireIFPValidation:      getEnvOrDefaultBool("FB_REQUIRE_IFP_VALIDATION", false),
		VBTRequireIFPValidation:     getEnvOrDefaultBool("VBT_REQUIRE_IFP_VALIDATION", false),
		ES5RequireIFPValidation:     getEnvOrDefaultBool("ES5_REQUIRE_IFP_VALIDATION", false),
		MarketTrendAlignmentEnabled: getEnvOrDefaultBool("MARKET_TREND_ALIGNMENT_ENABLED", false),
		MarketTrendNiftyEMAPeriod:   getEnvOrDefaultInt("MARKET_TREND_NIFTY_EMA_PERIOD", 20),
		VBEnforceMarketTrend:        getEnvOrDefaultBool("VB_ENFORCE_MARKET_TREND", false),
		LVEnforceMarketTrend:        getEnvOrDefaultBool("LV_ENFORCE_MARKET_TREND", false),
		ES5EnforceMarketTrend:       getEnvOrDefaultBool("ES5_ENFORCE_MARKET_TREND", false),
		VBTEnforceMarketTrend:       getEnvOrDefaultBool("VBT_ENFORCE_MARKET_TREND", false),
		FBEnforceMarketTrend:        getEnvOrDefaultBool("FB_ENFORCE_MARKET_TREND", false),
		CandleIntervalSec:           300, // 5 minutes
		VWAPWindow:                  50,  // 50 candles
		ATRPeriod:                   14,  // Standard ATR
		OBIWindow:                   5,   // 5 ticks
		DefaultOrderType:            getEnvOrDefault("DEFAULT_ORDER_TYPE", "MARKET"),
		MaxOrderRetries:             clampOrderRetries(getEnvOrDefaultInt("MAX_ORDER_RETRIES", 10)),

		// Monitoring
		LogLevel:              getEnvOrDefault("LOG_LEVEL", "info"),
		HealthCheckInterval:   10 * time.Second,
		MarginCheckInterval:   5 * time.Minute,
		PositionCheckInterval: 2 * time.Second,

		// Live Trading mode
		LiveTrading:          getEnvOrDefaultBool("LIVE_TRADING", false),
		SquareOffOnShutdown:  getEnvOrDefaultBool("SQUARE_OFF_ON_SHUTDOWN", true),
		LVUseBrokerSL:        getEnvOrDefaultBool("LV_USE_BROKER_SL", false),
		VBUseBrokerSL:        getEnvOrDefaultBool("VB_USE_BROKER_SL", false),
		LVMinCandlesToIgnore: getEnvOrDefaultInt("LV_MIN_CANDLES_TO_IGNORE", 3),
		VBMinCandlesToIgnore: getEnvOrDefaultInt("VB_MIN_CANDLES_TO_IGNORE", 2),
		LVCandleTimeframe:    getEnvOrDefault("LV_CANDLE_TIMEFRAME", "5m"),
		VBCandleTimeframe:    getEnvOrDefault("VB_CANDLE_TIMEFRAME", "5m"),
		AWSHostIP:            getEnvOrDefault("AWS_HOST_IP", "3.7.29.3"),
		BroadSubscribe:       getEnvOrDefaultBool("BROAD_SUBSCRIBE", true),
		MorningBroadAggStart: getEnvOrDefault("MORNING_BROAD_AGG_START", "09:15:00"),
		MorningBroadAggEnd:   getEnvOrDefault("MORNING_BROAD_AGG_END", "09:45:00"),

		EMAFastPeriod:        getEnvOrDefaultInt("EMA_FAST_PERIOD", 10),
		EMASlowPeriod:        getEnvOrDefaultInt("EMA_SLOW_PERIOD", 20),
		EMACandleInterval:    getEnvOrDefault("EMA_CANDLE_INTERVAL", "5minute"),
		EMAEnabledForTrading: getEnvOrDefaultBool("EMA_ENABLED_FOR_TRADING", false),

		RestartAllowedBefore: getEnvOrDefault("BOT_RESTART_ALLOWED_BEFORE", "09:15:00"),
		RestartAllowedAfter:  getEnvOrDefault("BOT_RESTART_ALLOWED_AFTER", "15:45:00"),

		// Manual Trading Sync & Strategy
		ManualTradeSyncEnabled:        getEnvOrDefaultBool("MANUAL_TRADE_SYNC_ENABLED", true),
		ManualTradePollMinutes:        getEnvOrDefaultInt("MANUAL_TRADE_POLL_MINUTES", 5),
		ManualTradeAttachedRRStrategy: getEnvOrDefault("MANUAL_TRADE_ATTACHED_RR_STRATEGY", "PARTIAL_BOOK_COST_SL"),
		ManualTradeRRRatio:            getEnvOrDefaultFloat("MANUAL_TRADE_RR_RATIO", 2.0),
		ManualTradePartialExitPct:     getEnvOrDefaultFloat("MANUAL_TRADE_PARTIAL_EXIT_PCT", 50.0),
		ManualTradeDefaultSLPct:       getEnvOrDefaultFloat("MANUAL_TRADE_DEFAULT_SL_PCT", 1.5),
		ManualTradeMoveSLToCost:       getEnvOrDefaultBool("MANUAL_TRADE_MOVE_SL_TO_COST", true),
		ManualTradeCostBufferPct:      getEnvOrDefaultFloat("MANUAL_TRADE_COST_BUFFER_PCT", 0.05),
		ManualTradeUseBrokerSL:        getEnvOrDefaultBool("MANUAL_TRADE_USE_BROKER_SL", true),

		Options: OptionsConfig{
			LiveTrading:              getEnvOrDefaultBool("OPTIONS_LIVE_TRADING", false),
			PaperBalance:             getEnvOrDefaultFloat("OPTIONS_PAPER_BALANCE", 1000000.0),
			IndexSymbol:              getEnvOrDefault("INDEX_SYMBOL", "NIFTY 50"),
			BaseLotSize:              getEnvOrDefaultInt("OPTIONS_BASE_LOT_SIZE", 65),
			TargetEntryPremium:       getEnvOrDefaultFloat("OPTIONS_TARGET_ENTRY_PREMIUM", 100.0),
			ExpiryType:               getEnvOrDefault("OPTIONS_EXPIRY_TYPE", "MONTHLY"),
			NextMonthDays:            getEnvOrDefaultInt("OPTIONS_NEXT_MONTH_DAYS", 7),
			SuperTrendST1Period:      getEnvOrDefaultInt("SUPERTREND_ST1_PERIOD", 10),
			SuperTrendST1Factor:      getEnvOrDefaultFloat("SUPERTREND_ST1_FACTOR", 4.0),
			SuperTrendST2Period:      getEnvOrDefaultInt("SUPERTREND_ST2_PERIOD", 7),
			SuperTrendST2Factor:      getEnvOrDefaultFloat("SUPERTREND_ST2_FACTOR", 3.0),
			SuperTrendST3Period:      getEnvOrDefaultInt("SUPERTREND_ST3_PERIOD", 7),
			SuperTrendST3Factor:      getEnvOrDefaultFloat("SUPERTREND_ST3_FACTOR", 2.0),
			OptionsSLPct:             getEnvOrDefaultFloat("OPTIONS_SL_PCT", 50.0),
			MaxQuantityMultiplier:    getEnvOrDefaultInt("MAX_QUANTITY_MULTIPLIER", 4),
			ExpiryCutoffTime:         getEnvOrDefault("EXPIRY_CUTOFF_TIME", "15:15:00"),
			MaxBidAskSpreadPct:       getEnvOrDefaultFloat("MAX_BID_ASK_SPREAD_PCT", 10.0),
			TradeMode:                getEnvOrDefault("OPTIONS_TRADE_MODE", "INTRADAY"),
			AutoSquareOffTime:        getEnvOrDefault("OPTIONS_AUTO_SQUARE_OFF_TIME", "15:13:00"),
			LastNewTradeTime:         getEnvOrDefault("OPTIONS_LAST_NEW_TRADE_TIME", "14:32:00"),
			SuperTrendCutoffTime:     getEnvOrDefault("SUPER_TREND_CUTOFF_TIME", "15:15:00"),
			TrailSLEnabled:           getEnvOrDefaultBool("OPTIONS_TRAIL_SL_ENABLED", true),
			TrailSLBufferPct:         getEnvOrDefaultFloat("OPTIONS_TRAIL_SL_BUFFER_PCT", 20.0),
			TrailSLBufferTicks:       getEnvOrDefaultInt("OPTIONS_TRAIL_SL_BUFFER_TICKS", 30),
			SLBufferTicks:            getEnvOrDefaultInt("OPTIONS_SL_BUFFER_TICKS", 2),
			MasterCandleBufferTicks:  getEnvOrDefaultInt("OPTIONS_MASTER_CANDLE_BUFFER_TICKS", 0),
			EnableIndexOI:            getEnvOrDefaultBool("OPTIONS_ENABLE_INDEX_OI", false),
			LimitBufferPct:           getEnvOrDefaultFloat("OPTIONS_LIMIT_BUFFER_PCT", 5.0),
			MaxTradesPerDay:          getEnvOrDefaultInt("OPTIONS_MAX_TRADES_PER_DAY", 10),
			StrikeCandidatePoolSize:  getEnvOrDefaultInt("OPTIONS_STRIKE_CANDIDATE_POOL_SIZE", 25),
			ActiveIndices:            parseActiveIndices(getEnvOrDefault("OPTIONS_ACTIVE_INDICES", "NIFTY 50,NIFTY BANK,BSE SENSEX,FINNIFTY,MIDCPNIFTY")),
			LiveIndices:              parseStringList(os.Getenv("OPTIONS_LIVE_INDICES")),
			OISymbols:                parseActiveIndices(getEnvOrDefault("OPT_OI_SYMBOLS", "NIFTY 50")),
			OICandleTF:               getEnvOrDefault("OPT_OI_CANDLE_TF", "1m"),
			OIIntervalMin:            getEnvOrDefaultInt("OPT_OI_INTERVAL_MIN", 3),
			OIStrikeStep:             getEnvOrDefaultFloat("OPT_OI_STRIKE_STEP", 100.0),
			OIShiftBuffer:            getEnvOrDefaultFloat("OPT_OI_SHIFT_BUFFER", 30.0),
			OIThreshold:              int64(getEnvOrDefaultInt("OPT_OI_THRESHOLD", 1500000)),
			OILookbackCount:          getEnvOrDefaultInt("OPT_OI_LOOKBACK_COUNT", 3),
			OISpikeBars:              getEnvOrDefaultInt("OPT_OI_SPIKE_BARS", 2),
			OIPEBreakdownMin:         getEnvOrDefaultFloat("OPT_OI_PE_BREAKDOWN_MIN", 5.0),
			OICEATouchBuffer:         getEnvOrDefaultFloat("OPT_OI_CE_A_TOUCH_BUFFER", 5.0),
			OICEAMaxPullback:         getEnvOrDefaultFloat("OPT_OI_CE_A_MAX_PULLBACK", 50.0),
			OICEAMinRetraceCandles:   getEnvOrDefaultInt("OPT_OI_CE_A_MIN_RETRACE_CANDLES", 20),
			OICEAMaxCloseAbove:       getEnvOrDefaultFloat("OPT_OI_CE_A_MAX_CLOSE_ABOVE", 20.0),
			OICEBMaxBreakout:         getEnvOrDefaultFloat("OPT_OI_CE_B_MAX_BREAKOUT", 30.0),
			OICEBRetestWindow:        getEnvOrDefaultInt("OPT_OI_CE_B_RETEST_WINDOW", 5),
			OICEBMinBodyPct:          getEnvOrDefaultFloat("OPT_OI_CE_B_MIN_BODY_PCT", 0.60),
			OIStrikeMode:             getEnvOrDefault("OPT_OI_STRIKE_MODE", "1_ITM"),
			OIRollover0DTE:           getEnvOrDefaultBool("OPT_OI_ROLLOVER_0DTE", true),
			OIInvertOption:           getEnvOrDefaultBool("OPT_OI_INVERT_OPTION", false),
			OISpotSLPoints:           getEnvOrDefaultFloat("OPT_OI_SPOT_SL_POINTS", 30.0),
			OIGannTargetLevel:        getEnvOrDefaultInt("OPT_OI_GANN_TARGET_LEVEL", 2),
			OIGannPartialPct:         getEnvOrDefaultFloat("OPT_OI_GANN_PARTIAL_PCT", 50.0),
			OISLPct:                  getEnvOrDefaultFloat("OPT_OI_SL_PCT", 30.0),
			OIMaxLossPerTrade:        getEnvOrDefaultFloat("OPT_OI_MAX_LOSS_PER_TRADE", 1500.0),
			OITimeStopMin:            getEnvOrDefaultInt("OPT_OI_TIME_STOP_MIN", 30),
			OIReentryCooldownCandles: getEnvOrDefaultInt("OPT_OI_REENTRY_COOLDOWN_CANDLES", 5),
			OITradeStartTime:         getEnvOrDefault("OPT_OI_TRADE_START_TIME", "09:21:00"),
			OILastNewTradeTime:       getEnvOrDefault("OPT_OI_LAST_NEW_TRADE_TIME", "14:45:00"),
			OIAutoSquareOffTime:      getEnvOrDefault("OPT_OI_AUTO_SQUARE_OFF_TIME", "15:15:00"),
			OIBaseLotSize:            getEnvOrDefaultInt("OPT_OI_BASE_LOT_SIZE", 0),
			OIMaxTradesPerDay:        getEnvOrDefaultInt("OPT_OI_MAX_TRADES_PER_DAY", 4),
			OIExpiryType:             getEnvOrDefault("OPT_OI_EXPIRY_TYPE", "WEEKLY"),
			OINextMonthDays:          getEnvOrDefaultInt("OPT_OI_NEXT_MONTH_DAYS", 7),
			OILimitBufferPct:         getEnvOrDefaultFloat("OPT_OI_LIMIT_BUFFER_PCT", 5.0),
			OIMaxOrderRetries:        clampOrderRetries(getEnvOrDefaultInt("OPT_OI_MAX_ORDER_RETRIES", 10)),
			MaxOrderRetries:          clampOrderRetries(getEnvOrDefaultInt("OPT_MAX_ORDER_RETRIES", 10)),
		},
		Scanner: ScannerConfig{
			Enabled:              getEnvOrDefaultBool("SCANNER_ENABLED", true),
			ExecutionTime:        getEnvOrDefault("SCANNER_EXECUTION_TIME", "15:45:00"),
			MomentumDays:         getEnvOrDefaultInt("SCANNER_MOMENTUM_DAYS", 3),
			NewsEnabled:          getEnvOrDefaultBool("SCANNER_NEWS_ENABLED", true),
			ClusterDailyEnabled:  getEnvOrDefaultBool("SCANNER_CLUSTER_DAILY_ENABLED", true),
			ClusterWeeklyEnabled: getEnvOrDefaultBool("SCANNER_CLUSTER_WEEKLY_ENABLED", true),
			ClusterEMAFast:       getEnvOrDefaultInt("SCANNER_CLUSTER_EMA_FAST", 10),
			ClusterEMAMid:        getEnvOrDefaultInt("SCANNER_CLUSTER_EMA_MID", 20),
			ClusterEMASlow:       getEnvOrDefaultInt("SCANNER_CLUSTER_EMA_SLOW", 89),
			ClusterMaxSpreadPct:  getEnvOrDefaultFloat("SCANNER_CLUSTER_MAX_SPREAD_PCT", 1.0),
		},
		Charges: ChargesConfig{
			EquityIntradayBrokeragePct:   getEnvOrDefaultFloat("BROKERAGE_EQUITY_INTRADAY_PCT", 0.03),
			EquityIntradayBrokerageMax:   getEnvOrDefaultFloat("BROKERAGE_EQUITY_INTRADAY_MAX_PER_ORDER", 20.0),
			EquityIntradaySTTSellPct:     getEnvOrDefaultFloat("STT_EQUITY_INTRADAY_SELL_PCT", 0.025),
			EquityIntradayExchangePct:    getEnvOrDefaultFloat("EXCHANGE_TXN_EQUITY_NSE_PCT", 0.00307),
			EquityIntradayStampBuyPct:    getEnvOrDefaultFloat("STAMP_DUTY_EQUITY_BUY_PCT", 0.003),
			OptionsBrokerageFlatPerOrder: getEnvOrDefaultFloat("BROKERAGE_OPTIONS_FLAT_PER_ORDER", 20.0),
			OptionsSTTSellPct:            getEnvOrDefaultFloat("STT_OPTIONS_SELL_PCT", 0.10),
			OptionsExchangePct:           getEnvOrDefaultFloat("EXCHANGE_TXN_OPTIONS_NSE_PCT", 0.03553),
			OptionsStampBuyPct:           getEnvOrDefaultFloat("STAMP_DUTY_OPTIONS_BUY_PCT", 0.003),
			SEBITurnoverPerCrore:         getEnvOrDefaultFloat("SEBI_TURNOVER_CHARGES_PER_CRORE", 10.0),
			GSTRatePct:                   getEnvOrDefaultFloat("GST_RATE_PCT", 18.0),
			CalculateChargesEnabled:      getEnvOrDefaultBool("CALCULATE_CHARGES_ENABLED", true),
		},
		JWTSecret:      getEnvOrDefault("JWT_SECRET", "vridhi_super_secret_jwt_signing_key_2026_change_in_production"),
		JWTExpiryHours: getEnvOrDefaultInt("JWT_EXPIRY_HOURS", 12),
	}, nil
}

// IsIndexLiveTrading returns whether a specific index is configured for real live broker trading
func (o *OptionsConfig) IsIndexLiveTrading(indexName string) bool {
	// If global live trading is explicitly disabled and LiveIndices is empty, return false
	if !o.LiveTrading && len(o.LiveIndices) == 0 {
		return false
	}
	// If global live trading is enabled and LiveIndices is empty, ALL active indices are live
	if o.LiveTrading && len(o.LiveIndices) == 0 {
		return true
	}
	target := strings.ToUpper(strings.TrimSpace(indexName))
	for _, liveIdx := range o.LiveIndices {
		l := strings.ToUpper(strings.TrimSpace(liveIdx))
		if l == "ALL" || l == "*" {
			return true
		}
		if l == "NONE" {
			return false
		}
		if l == target {
			return true
		}
		// Match prefixes/aliases (e.g. NIFTY, BANKNIFTY, SENSEX, FINNIFTY, MIDCPNIFTY)
		if (strings.Contains(target, "NIFTY 50") || target == "NIFTY") && (strings.Contains(l, "NIFTY 50") || l == "NIFTY") {
			return true
		}
		if (strings.Contains(target, "BANK") || target == "BANKNIFTY") && (strings.Contains(l, "BANK") || l == "BANKNIFTY") {
			return true
		}
		if strings.Contains(target, "SENSEX") && strings.Contains(l, "SENSEX") {
			return true
		}
		if strings.Contains(target, "FINNIFTY") && strings.Contains(l, "FINNIFTY") {
			return true
		}
		if strings.Contains(target, "MIDCP") && strings.Contains(l, "MIDCP") {
			return true
		}
	}
	return false
}

func getEnvOrDefault(key, defaultVal string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return defaultVal
}

func getEnvOrDefaultInt(key string, defaultVal int) int {
	if val := os.Getenv(key); val != "" {
		if intVal, err := strconv.Atoi(val); err == nil {
			return intVal
		}
	}
	return defaultVal
}

func getEnvOrDefaultFloat(key string, defaultVal float64) float64 {
	if val := os.Getenv(key); val != "" {
		if floatVal, err := strconv.ParseFloat(val, 64); err == nil {
			return floatVal
		}
	}
	return defaultVal
}

func getEnvOrDefaultBool(key string, defaultVal bool) bool {
	if val := os.Getenv(key); val != "" {
		if boolVal, err := strconv.ParseBool(val); err == nil {
			return boolVal
		}
	}
	return defaultVal
}

func parseActiveIndices(raw string) []string {
	var result []string
	if raw == "" {
		return []string{"NIFTY 50"}
	}
	for _, part := range strings.Split(raw, ",") {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			result = append(result, trimmed)
		}
	}
	if len(result) == 0 {
		return []string{"NIFTY 50"}
	}
	return result
}

func parseStringList(raw string) []string {
	var result []string
	if raw == "" {
		return result
	}
	for _, part := range strings.Split(raw, ",") {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}

// SaveAccessTokenToEnv writes or updates the KITE_ACCESS_TOKEN inside the .env file
func SaveAccessTokenToEnv(filePath string, token string) error {
	content, err := os.ReadFile(filePath)
	if err != nil {
		// File does not exist, create new
		return os.WriteFile(filePath, []byte("KITE_ACCESS_TOKEN="+token+"\n"), 0644)
	}

	lines := strings.Split(string(content), "\n")
	found := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "KITE_ACCESS_TOKEN=") {
			lines[i] = "KITE_ACCESS_TOKEN=" + token
			found = true
			break
		}
	}

	if !found {
		lines = append(lines, "KITE_ACCESS_TOKEN="+token)
	}

	output := strings.Join(lines, "\n")
	return os.WriteFile(filePath, []byte(output), 0644)
}

// ClampOrderRetries enforces a strict 1..10 retry ceiling (defaulting <=0 to 10).
func ClampOrderRetries(n int) int {
	if n <= 0 {
		return 10
	}
	if n > 10 {
		return 10
	}
	return n
}

func clampOrderRetries(n int) int {
	return ClampOrderRetries(n)
}
