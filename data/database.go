package data

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "github.com/lib/pq"
	"go.uber.org/zap"
	"golang.org/x/crypto/bcrypt"
)

// Database wraps database connections
type Database struct {
	conn       *sql.DB
	logger     *zap.Logger
	tokenCache sync.Map
}

// NewDatabase creates database connection
func NewDatabase(host string, port int, user, password, dbname, sslmode string, logger *zap.Logger) (*Database, error) {
	dsn := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=%s",
		host, port, user, password, dbname, sslmode)

	conn, err := sql.Open("postgres", dsn)
	if err != nil {
		return nil, err
	}

	if err := conn.Ping(); err != nil {
		return nil, err
	}

	conn.SetMaxOpenConns(50)
	conn.SetMaxIdleConns(10)
	conn.SetConnMaxLifetime(10 * time.Minute)
	conn.SetConnMaxIdleTime(2 * time.Minute)

	_, _ = conn.Exec("SET timezone = 'Asia/Kolkata';")
	_, _ = conn.Exec("ALTER DATABASE zerodha_trading SET timezone TO 'Asia/Kolkata';")

	logger.Info("Database connected with Asia/Kolkata IST timezone", zap.String("host", host))

	return &Database{conn: conn, logger: logger}, nil
}

// NewDatabaseFromConn wraps an existing sql.DB connection (for testing)
func NewDatabaseFromConn(conn *sql.DB, logger *zap.Logger) *Database {
	return &Database{conn: conn, logger: logger}
}

// GetDB returns the underlying *sql.DB instance
func (d *Database) GetDB() *sql.DB {
	if d == nil {
		return nil
	}
	return d.conn
}

// InitSchema creates necessary tables
func (d *Database) InitSchema() error {
	schema := `
	CREATE TABLE IF NOT EXISTS candles_5m (
		token BIGINT NOT NULL,
		time TIMESTAMPTZ NOT NULL,
		open DECIMAL(10, 4),
		high DECIMAL(10, 4),
		low DECIMAL(10, 4),
		close DECIMAL(10, 4),
		volume BIGINT,
		vwap DECIMAL(10, 4),
		bid DECIMAL(10, 4),
		ask DECIMAL(10, 4),
		tick_count INT,
		color VARCHAR(10),
		created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
		PRIMARY KEY (token, time)
	) WITH (OIDS=FALSE);

	CREATE INDEX IF NOT EXISTS idx_candles_5m_token_time ON candles_5m (token, time DESC);

	CREATE TABLE IF NOT EXISTS candles_1m (
		token BIGINT NOT NULL,
		time TIMESTAMPTZ NOT NULL,
		open DECIMAL(10, 4),
		high DECIMAL(10, 4),
		low DECIMAL(10, 4),
		close DECIMAL(10, 4),
		volume BIGINT,
		vwap DECIMAL(10, 4),
		bid DECIMAL(10, 4),
		ask DECIMAL(10, 4),
		tick_count INT,
		color VARCHAR(10),
		created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
		PRIMARY KEY (token, time)
	) WITH (OIDS=FALSE);

	CREATE INDEX IF NOT EXISTS idx_candles_1m_token_time ON candles_1m (token, time DESC);

	CREATE TABLE IF NOT EXISTS orders (
		order_id VARCHAR(50) PRIMARY KEY,
		symbol VARCHAR(64) NOT NULL,
		exchange VARCHAR(10) NOT NULL,
		quantity INT NOT NULL,
		transaction_type VARCHAR(10) NOT NULL,
		order_type VARCHAR(20) NOT NULL,
		product VARCHAR(10) NOT NULL,
		price DECIMAL(10, 4),
		trigger_price DECIMAL(10, 4),
		status VARCHAR(20) NOT NULL,
		filled_quantity INT DEFAULT 0,
		average_price DECIMAL(10, 4),
		placed_at TIMESTAMPTZ NOT NULL,
		updated_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
		strategy VARCHAR(50) DEFAULT 'LOW_VOLUME',
		status_message TEXT DEFAULT ''
	);

	CREATE TABLE IF NOT EXISTS positions (
		id SERIAL PRIMARY KEY,
		order_id VARCHAR(50) REFERENCES orders(order_id),
		symbol VARCHAR(64) NOT NULL,
		quantity INT NOT NULL,
		entry_price DECIMAL(10, 4) NOT NULL,
		current_price DECIMAL(10, 4),
		side VARCHAR(10) NOT NULL,
		sl_price DECIMAL(10, 4),
		created_at TIMESTAMPTZ NOT NULL,
		closed_at TIMESTAMPTZ,
		strategy VARCHAR(50) DEFAULT 'LOW_VOLUME'
	);

	CREATE TABLE IF NOT EXISTS trades (
		id SERIAL PRIMARY KEY,
		symbol VARCHAR(64) NOT NULL,
		entry_price DECIMAL(10, 4) NOT NULL,
		exit_price DECIMAL(10, 4) NOT NULL,
		quantity INT NOT NULL,
		pnl DECIMAL(15, 2) NOT NULL,
		side VARCHAR(10) NOT NULL,
		time_held_minutes INT,
		entry_time TIMESTAMPTZ,
		exit_time TIMESTAMPTZ,
		created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
		updated_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
		strategy VARCHAR(50) DEFAULT 'LOW_VOLUME',
		expiry_date DATE
	);
	ALTER TABLE trades ADD COLUMN IF NOT EXISTS expiry_date DATE;
	ALTER TABLE trades ADD COLUMN IF NOT EXISTS charges DECIMAL(15, 2) DEFAULT 0.0;
	ALTER TABLE trades ADD COLUMN IF NOT EXISTS gross_pnl DECIMAL(15, 2) DEFAULT 0.0;
	ALTER TABLE trades ADD COLUMN IF NOT EXISTS net_pnl DECIMAL(15, 2) DEFAULT 0.0;

	CREATE TABLE IF NOT EXISTS metadata_cache (
		key VARCHAR(100) PRIMARY KEY,
		value TEXT NOT NULL,
		updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS market_breadth_logs (
		id SERIAL PRIMARY KEY,
		time TIMESTAMP NOT NULL,
		advances INT,
		declines INT,
		neutrals INT,
		global_bias VARCHAR(20),
		details JSONB
	);

	CREATE TABLE IF NOT EXISTS daily_market_bias (
		date DATE PRIMARY KEY,
		bias VARCHAR(20) NOT NULL,
		updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS daily_manual_watchlist (
		date DATE PRIMARY KEY,
		symbols TEXT NOT NULL,
		updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS candles_1d (
		time TIMESTAMP NOT NULL,
		token BIGINT NOT NULL,
		open DOUBLE PRECISION NOT NULL,
		high DOUBLE PRECISION NOT NULL,
		low DOUBLE PRECISION NOT NULL,
		close DOUBLE PRECISION NOT NULL,
		volume BIGINT NOT NULL,
		color VARCHAR(10) NOT NULL,
		PRIMARY KEY (token, time)
	);

	CREATE TABLE IF NOT EXISTS options_index_configs (
		index_symbol VARCHAR(32) PRIMARY KEY,
		is_active BOOLEAN DEFAULT true,
		is_live BOOLEAN DEFAULT false,
		base_lot_size INT NOT NULL,
		max_multiplier INT DEFAULT 4,
		multiplier_on_reversal BOOLEAN DEFAULT true,
		target_entry_premium DOUBLE PRECISION DEFAULT 100.0,
		expiry_type VARCHAR(16) DEFAULT 'MONTHLY',
		next_month_days INT DEFAULT 3,
		sl_pct DOUBLE PRECISION DEFAULT 50.0,
		trail_sl_enabled BOOLEAN DEFAULT true,
		trail_sl_pct DOUBLE PRECISION DEFAULT 20.0,
		trail_sl_buffer_pct DOUBLE PRECISION DEFAULT 5.0,
		trail_sl_buffer_ticks INT DEFAULT 30,
		sl_buffer_ticks INT DEFAULT 2,
		master_candle_buffer_ticks INT DEFAULT 0,
		st1_period INT DEFAULT 10,
		st1_multiplier DOUBLE PRECISION DEFAULT 4.0,
		st2_period INT DEFAULT 7,
		st2_multiplier DOUBLE PRECISION DEFAULT 3.0,
		st3_period INT DEFAULT 7,
		st3_multiplier DOUBLE PRECISION DEFAULT 2.0,
		last_new_trade_time VARCHAR(16) DEFAULT '14:30:00',
		auto_square_off_time VARCHAR(16) DEFAULT '15:15:00',
		supertrend_cutoff_time VARCHAR(16) DEFAULT '15:15:00',
		max_trades_per_day INT DEFAULT 10,
		strike_candidate_pool_size INT DEFAULT 25,
		created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
		updated_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS app_system_configs (
		category VARCHAR(32) NOT NULL,
		config_key VARCHAR(64) NOT NULL,
		config_value TEXT NOT NULL,
		description TEXT,
		updated_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
		PRIMARY KEY (category, config_key)
	);

	CREATE TABLE IF NOT EXISTS pro_quant_positional_trades (
		id SERIAL PRIMARY KEY,
		symbol VARCHAR(32) NOT NULL,
		side VARCHAR(8) NOT NULL DEFAULT 'BUY',
		entry_date TIMESTAMPTZ NOT NULL,
		entry_price DOUBLE PRECISION NOT NULL,
		quantity INT NOT NULL,
		stop_loss DOUBLE PRECISION NOT NULL,
		trailing_sl DOUBLE PRECISION NOT NULL,
		highest_close DOUBLE PRECISION NOT NULL,
		current_price DOUBLE PRECISION NOT NULL,
		unrealized_pnl DOUBLE PRECISION NOT NULL DEFAULT 0,
		realized_pnl DOUBLE PRECISION NOT NULL DEFAULT 0,
		status VARCHAR(16) NOT NULL DEFAULT 'OPEN',
		exit_reason TEXT DEFAULT '',
		paper_mode BOOLEAN NOT NULL DEFAULT TRUE,
		updated_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS quant_scanner_results (
		id SERIAL PRIMARY KEY,
		scan_date DATE NOT NULL DEFAULT CURRENT_DATE,
		symbol VARCHAR(32) NOT NULL,
		breakout_type VARCHAR(32) NOT NULL,
		direction VARCHAR(32) NOT NULL,
		momentum_days INT NOT NULL,
		pct_change_1d DOUBLE PRECISION NOT NULL,
		pct_change_3d DOUBLE PRECISION NOT NULL,
		range_pct_change DOUBLE PRECISION NOT NULL,
		volume_1d BIGINT NOT NULL DEFAULT 0,
		volume_adv BIGINT NOT NULL DEFAULT 0,
		volume_multiplier DOUBLE PRECISION NOT NULL DEFAULT 1.0,
		confidence_score DOUBLE PRECISION NOT NULL,
		quant_direction VARCHAR(32) NOT NULL,
		recommended_action VARCHAR(64) DEFAULT '',
		news_summary TEXT,
		news_sentiment VARCHAR(16),
		trigger_price DOUBLE PRECISION DEFAULT 0,
		stop_loss DOUBLE PRECISION DEFAULT 0,
		target_price DOUBLE PRECISION DEFAULT 0,
		trade_action VARCHAR(16) DEFAULT '',
		created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
	ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS scan_date DATE NOT NULL DEFAULT CURRENT_DATE;
	ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS segment VARCHAR(16) DEFAULT 'FO';
	DROP INDEX IF EXISTS idx_quant_scanner_symbol_unique;
	ALTER TABLE quant_scanner_results DROP CONSTRAINT IF EXISTS quant_scanner_results_symbol_key;
	CREATE UNIQUE INDEX IF NOT EXISTS idx_quant_scanner_date_symbol_unique ON quant_scanner_results (scan_date, symbol);

	CREATE TABLE IF NOT EXISTS pre_selection_results (
		date DATE NOT NULL,
		ticker VARCHAR(20) NOT NULL,
		rule_set VARCHAR(20) NOT NULL DEFAULT 'STANDARD',
		predicted_direction VARCHAR(50) NOT NULL,
		imbalance_ratio DOUBLE PRECISION NOT NULL,
		indicative_gap_pct DOUBLE PRECISION NOT NULL,
		pre_open_vol_vs_adv DOUBLE PRECISION NOT NULL,
		probability_score DOUBLE PRECISION NOT NULL,
		reason TEXT NOT NULL,
		created_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP,
		PRIMARY KEY (date, ticker, rule_set)
	);

	CREATE TABLE IF NOT EXISTS sector_definitions (
		id SERIAL PRIMARY KEY,
		sector_name VARCHAR(50) NOT NULL UNIQUE,
		symbols TEXT NOT NULL,
		is_active BOOLEAN DEFAULT TRUE,
		created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
		updated_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS selected_sectors (
		date DATE NOT NULL,
		sector VARCHAR(50) NOT NULL,
		pct_change DOUBLE PRECISION NOT NULL,
		selected_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP,
		PRIMARY KEY (date, sector)
	);

	CREATE TABLE IF NOT EXISTS options_bot_state (
		index_symbol VARCHAR(50) PRIMARY KEY,
		multiplier INT NOT NULL DEFAULT 1,
		last_trend VARCHAR(20) NOT NULL DEFAULT 'NEUTRAL',
		sl_stopped_trend VARCHAR(20) NOT NULL DEFAULT '',
		awaiting_reversal BOOLEAN NOT NULL DEFAULT FALSE,
		active_trade_id BIGINT DEFAULT 0,
		active_order_id VARCHAR(50) DEFAULT '',
		active_sl_order_id VARCHAR(64) DEFAULT '',
		active_symbol VARCHAR(50) DEFAULT '',
		active_side VARCHAR(10) DEFAULT '',
		active_qty INT DEFAULT 0,
		entry_premium DOUBLE PRECISION DEFAULT 0,
		sl_price DOUBLE PRECISION DEFAULT 0,
		paper_balance DOUBLE PRECISION DEFAULT 1000000.0,
		active_created_at TIMESTAMPTZ,
		updated_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS daily_watchlists (
		date DATE NOT NULL,
		symbol VARCHAR(20) NOT NULL,
		token BIGINT NOT NULL,
		selectors TEXT NOT NULL,
		PRIMARY KEY (date, symbol)
	);

	CREATE TABLE IF NOT EXISTS stock_strategy_events (
		id SERIAL PRIMARY KEY,
		event_time TIMESTAMPTZ NOT NULL,
		symbol VARCHAR(32) NOT NULL,
		strategy VARCHAR(64) NOT NULL,
		stage VARCHAR(32) NOT NULL,
		severity VARCHAR(16) NOT NULL DEFAULT 'INFO',
		title VARCHAR(128) NOT NULL DEFAULT '',
		direction VARCHAR(16) NOT NULL DEFAULT 'NEUTRAL',
		trigger_price DECIMAL(10, 4),
		sl_price DECIMAL(10, 4),
		target_price DECIMAL(10, 4),
		executed_price DECIMAL(10, 4),
		executed_qty INT DEFAULT 0,
		candle_time TIMESTAMPTZ,
		candle_open DECIMAL(10, 4),
		candle_high DECIMAL(10, 4),
		candle_low DECIMAL(10, 4),
		candle_close DECIMAL(10, 4),
		candle_volume BIGINT DEFAULT 0,
		reason TEXT,
		details JSONB,
		created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP
	);
	CREATE INDEX IF NOT EXISTS idx_stock_strategy_events_sym_time ON stock_strategy_events (symbol, event_time DESC);
	CREATE INDEX IF NOT EXISTS idx_stock_strategy_events_time_sym ON stock_strategy_events (event_time, symbol);
	CREATE INDEX IF NOT EXISTS idx_stock_strategy_events_strat_time ON stock_strategy_events (strategy, event_time DESC);

	CREATE TABLE IF NOT EXISTS footprints (
		id BIGSERIAL PRIMARY KEY,
		instrument_token BIGINT NOT NULL,
		tradingsymbol VARCHAR(50) NOT NULL,
		timestamp TIMESTAMPTZ NOT NULL,
		price DECIMAL(12, 4) NOT NULL,
		volume BIGINT NOT NULL,
		cvd_value BIGINT NOT NULL,
		trigger_reason VARCHAR(100) NOT NULL,
		trade_value DECIMAL(16, 2) NOT NULL DEFAULT 0.0,
		side VARCHAR(10) NOT NULL DEFAULT '',
		multiplier DECIMAL(8, 2) NOT NULL DEFAULT 0.0,
		baseline_sma DECIMAL(12, 2) NOT NULL DEFAULT 0.0,
		vwap DECIMAL(12, 4) NOT NULL DEFAULT 0.0,
		vwap_diff_pct DECIMAL(6, 2) NOT NULL DEFAULT 0.0,
		day_high DECIMAL(12, 4) NOT NULL DEFAULT 0.0,
		day_low DECIMAL(12, 4) NOT NULL DEFAULT 0.0,
		day_range_pct DECIMAL(6, 2) NOT NULL DEFAULT 0.0,
		oi BIGINT NOT NULL DEFAULT 0,
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
	);
	CREATE INDEX IF NOT EXISTS idx_footprints_token_time ON footprints(instrument_token, timestamp DESC);
	CREATE INDEX IF NOT EXISTS idx_footprints_timestamp ON footprints(timestamp DESC);
	CREATE INDEX IF NOT EXISTS idx_footprints_symbol ON footprints(tradingsymbol);
	CREATE INDEX IF NOT EXISTS idx_footprints_created ON footprints(created_at DESC);

	CREATE TABLE IF NOT EXISTS users (
		id BIGSERIAL PRIMARY KEY,
		username VARCHAR(64) UNIQUE NOT NULL,
		password_hash VARCHAR(255) NOT NULL,
		role VARCHAR(32) NOT NULL DEFAULT 'user',
		full_name VARCHAR(128) DEFAULT '',
		is_active BOOLEAN NOT NULL DEFAULT TRUE,
		created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
	CREATE INDEX IF NOT EXISTS idx_users_username ON users (username);

	CREATE TABLE IF NOT EXISTS audit_logs (
		id BIGSERIAL PRIMARY KEY,
		user_id BIGINT,
		username VARCHAR(64) NOT NULL,
		action VARCHAR(64) NOT NULL,
		endpoint VARCHAR(128) NOT NULL,
		details JSONB,
		ip_address VARCHAR(45),
		created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
	CREATE INDEX IF NOT EXISTS idx_audit_logs_created ON audit_logs (created_at DESC);
	CREATE INDEX IF NOT EXISTS idx_audit_logs_user ON audit_logs (user_id);

	CREATE TABLE IF NOT EXISTS oi_breakout_audit_logs (
		id BIGSERIAL PRIMARY KEY,
		trade_date DATE NOT NULL,
		event_time TIMESTAMPTZ NOT NULL,
		symbol VARCHAR(32) NOT NULL,
		setup_name VARCHAR(32) NOT NULL,
		decision VARCHAR(32) NOT NULL,
		spot_price DOUBLE PRECISION NOT NULL DEFAULT 0,
		lower_strike DOUBLE PRECISION NOT NULL DEFAULT 0,
		upper_strike DOUBLE PRECISION NOT NULL DEFAULT 0,
		target_strike DOUBLE PRECISION NOT NULL DEFAULT 0,
		oi_sum_or_spike BIGINT NOT NULL DEFAULT 0,
		oi_latest_delta BIGINT NOT NULL DEFAULT 0,
		oi_threshold BIGINT NOT NULL DEFAULT 0,
		reason TEXT NOT NULL,
		details_json TEXT NOT NULL DEFAULT '{}',
		created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
	CREATE INDEX IF NOT EXISTS idx_oi_audit_date_sym_time ON oi_breakout_audit_logs (trade_date, symbol, event_time DESC);

	CREATE TABLE IF NOT EXISTS daily_volume_baselines (
		symbol VARCHAR(50) NOT NULL,
		date DATE NOT NULL,
		avg_vol_10d BIGINT NOT NULL DEFAULT 0,
		avg_vol_20d BIGINT NOT NULL DEFAULT 0,
		avg_vol_30d BIGINT NOT NULL DEFAULT 0,
		avg_vol_50d BIGINT NOT NULL DEFAULT 0,
		close_price DOUBLE PRECISION NOT NULL DEFAULT 0,
		created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
		PRIMARY KEY (symbol, date)
	);
	CREATE INDEX IF NOT EXISTS idx_daily_vol_baselines_sym_date ON daily_volume_baselines(symbol, date DESC);

	CREATE TABLE IF NOT EXISTS fo_strike_oi_snapshots (
		id BIGSERIAL PRIMARY KEY,
		symbol VARCHAR(50) NOT NULL,
		expiry_date DATE NOT NULL,
		strike_price DOUBLE PRECISION NOT NULL,
		call_oi BIGINT NOT NULL DEFAULT 0,
		call_oi_change BIGINT NOT NULL DEFAULT 0,
		put_oi BIGINT NOT NULL DEFAULT 0,
		put_oi_change BIGINT NOT NULL DEFAULT 0,
		call_ltp DOUBLE PRECISION NOT NULL DEFAULT 0,
		put_ltp DOUBLE PRECISION NOT NULL DEFAULT 0,
		atm_offset INT NOT NULL DEFAULT 0,
		snapshot_time TIMESTAMPTZ NOT NULL,
		created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP
	);
	ALTER TABLE fo_strike_oi_snapshots ADD COLUMN IF NOT EXISTS call_volume BIGINT NOT NULL DEFAULT 0;
	ALTER TABLE fo_strike_oi_snapshots ADD COLUMN IF NOT EXISTS put_volume BIGINT NOT NULL DEFAULT 0;
	ALTER TABLE fo_strike_oi_snapshots ADD COLUMN IF NOT EXISTS call_ltp_chg DOUBLE PRECISION NOT NULL DEFAULT 0;
	ALTER TABLE fo_strike_oi_snapshots ADD COLUMN IF NOT EXISTS put_ltp_chg DOUBLE PRECISION NOT NULL DEFAULT 0;
	ALTER TABLE fo_strike_oi_snapshots ADD COLUMN IF NOT EXISTS spot_price DOUBLE PRECISION NOT NULL DEFAULT 0;
	ALTER TABLE fo_strike_oi_snapshots ADD COLUMN IF NOT EXISTS futures_price DOUBLE PRECISION NOT NULL DEFAULT 0;
	ALTER TABLE fo_strike_oi_snapshots ADD COLUMN IF NOT EXISTS lot_size INT NOT NULL DEFAULT 1;
	CREATE INDEX IF NOT EXISTS idx_fo_strike_oi_sym_time ON fo_strike_oi_snapshots(symbol, snapshot_time DESC);
	CREATE INDEX IF NOT EXISTS idx_fo_strike_oi_snaptime ON fo_strike_oi_snapshots(snapshot_time DESC);

	CREATE TABLE IF NOT EXISTS oi_pulse_checkpoints (
		symbol VARCHAR(50) NOT NULL,
		trade_date DATE NOT NULL,
		checkpoint_time VARCHAR(10) NOT NULL,
		spot_price DOUBLE PRECISION NOT NULL DEFAULT 0,
		atm_strike DOUBLE PRECISION NOT NULL DEFAULT 0,
		call_oi_chg_contracts BIGINT NOT NULL DEFAULT 0,
		put_oi_chg_contracts BIGINT NOT NULL DEFAULT 0,
		diff_pc BIGINT NOT NULL DEFAULT 0,
		diff_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
		signal VARCHAR(20) NOT NULL DEFAULT 'NEUTRAL',
		spot_1h_later DOUBLE PRECISION NOT NULL DEFAULT 0,
		spot_1h_chg DOUBLE PRECISION NOT NULL DEFAULT 0,
		updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
		PRIMARY KEY (symbol, trade_date, checkpoint_time)
	);
	CREATE INDEX IF NOT EXISTS idx_oi_pulse_sym_date ON oi_pulse_checkpoints(symbol, trade_date DESC);

	CREATE TABLE IF NOT EXISTS index_structure_snapshots (
		index_name VARCHAR(32) NOT NULL,
		snapshot_time TIMESTAMPTZ NOT NULL,
		spot_price DOUBLE PRECISION NOT NULL DEFAULT 0,
		spot_change DOUBLE PRECISION NOT NULL DEFAULT 0,
		spot_change_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
		day_high DOUBLE PRECISION NOT NULL DEFAULT 0,
		day_low DOUBLE PRECISION NOT NULL DEFAULT 0,
		prev_close DOUBLE PRECISION NOT NULL DEFAULT 0,
		up_count INT NOT NULL DEFAULT 0,
		down_count INT NOT NULL DEFAULT 0,
		flat_count INT NOT NULL DEFAULT 0,
		regime VARCHAR(20) NOT NULL DEFAULT 'MIXED',
		held_minutes INT NOT NULL DEFAULT 0,
		constituents_json TEXT NOT NULL DEFAULT '[]',
		PRIMARY KEY (index_name, snapshot_time)
	);
	CREATE INDEX IF NOT EXISTS idx_index_structure_name_time ON index_structure_snapshots(index_name, snapshot_time DESC);

	CREATE TABLE IF NOT EXISTS fii_dii_oi_daily (
		trade_date DATE NOT NULL,
		participant VARCHAR(32) NOT NULL,
		index_futures_net BIGINT NOT NULL DEFAULT 0,
		index_futures_chg BIGINT NOT NULL DEFAULT 0,
		long_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
		index_calls_net BIGINT NOT NULL DEFAULT 0,
		index_puts_net BIGINT NOT NULL DEFAULT 0,
		updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
		PRIMARY KEY (trade_date, participant)
	);
	CREATE INDEX IF NOT EXISTS idx_fii_dii_oi_date ON fii_dii_oi_daily(trade_date DESC);

	CREATE TABLE IF NOT EXISTS futures_buildup_snapshots (
		symbol VARCHAR(50) NOT NULL,
		trade_date DATE NOT NULL,
		contract_symbol VARCHAR(64) NOT NULL DEFAULT '',
		spot_price DOUBLE PRECISION NOT NULL DEFAULT 0,
		futures_price DOUBLE PRECISION NOT NULL DEFAULT 0,
		basis_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
		total_oi BIGINT NOT NULL DEFAULT 0,
		oi_change_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
		price_change_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
		buildup_type VARCHAR(32) NOT NULL DEFAULT 'NEUTRAL',
		segment VARCHAR(16) NOT NULL DEFAULT 'STOCK',
		updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
		PRIMARY KEY (symbol, trade_date)
	);
	CREATE INDEX IF NOT EXISTS idx_futures_buildup_date ON futures_buildup_snapshots(trade_date DESC);
	`

	if _, err := d.conn.Exec(schema); err != nil {
		return err
	}

	// Ensure default administrator and standard user exist if users table is empty
	var userCount int
	if err := d.conn.QueryRow("SELECT COUNT(*) FROM users").Scan(&userCount); err == nil && userCount == 0 {
		adminHash, err1 := bcrypt.GenerateFromPassword([]byte("admin123"), 12)
		userHash, err2 := bcrypt.GenerateFromPassword([]byte("user123"), 12)
		if err1 == nil && err2 == nil {
			_, err = d.conn.Exec(`INSERT INTO users (username, password_hash, role, full_name) VALUES 
				($1, $2, 'admin', 'System Administrator'),
				($3, $4, 'user', 'Institutional Trader')
				ON CONFLICT (username) DO NOTHING`,
				"admin", string(adminHash), "user", string(userHash))
			if err == nil {
				d.logger.Info("Seeded default users into database",
					zap.String("admin_username", "admin"),
					zap.String("user_username", "user"))
			}
		}
	}

	// Migrations: ensure strategy columns exist for backward compatibility with active DB instances
	_, _ = d.conn.Exec("ALTER TABLE stock_strategy_events ADD COLUMN IF NOT EXISTS severity VARCHAR(16) DEFAULT 'INFO'")
	_, _ = d.conn.Exec("ALTER TABLE stock_strategy_events ADD COLUMN IF NOT EXISTS title VARCHAR(128) DEFAULT ''")
	_, _ = d.conn.Exec("CREATE INDEX IF NOT EXISTS idx_stock_strategy_events_strat_time ON stock_strategy_events (strategy, event_time DESC)")
	_, _ = d.conn.Exec("ALTER TABLE orders ADD COLUMN IF NOT EXISTS strategy VARCHAR(50) DEFAULT 'LOW_VOLUME'")
	_, _ = d.conn.Exec("ALTER TABLE orders ADD COLUMN IF NOT EXISTS status_message TEXT DEFAULT ''")
	_, _ = d.conn.Exec("ALTER TABLE positions ADD COLUMN IF NOT EXISTS strategy VARCHAR(50) DEFAULT 'LOW_VOLUME'")
	_, _ = d.conn.Exec("ALTER TABLE positions ADD COLUMN IF NOT EXISTS broker_sl_order_id VARCHAR(50) DEFAULT ''")
	_, _ = d.conn.Exec("CREATE UNIQUE INDEX IF NOT EXISTS idx_positions_order_id ON positions (order_id)")
	_, _ = d.conn.Exec("ALTER TABLE trades ADD COLUMN IF NOT EXISTS strategy VARCHAR(50) DEFAULT 'LOW_VOLUME'")
	_, _ = d.conn.Exec("ALTER TABLE trades ADD COLUMN IF NOT EXISTS entry_time TIMESTAMPTZ")
	_, _ = d.conn.Exec("ALTER TABLE trades ADD COLUMN IF NOT EXISTS exit_time TIMESTAMPTZ")
	_, _ = d.conn.Exec("ALTER TABLE trades ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP")
	_, _ = d.conn.Exec("ALTER TABLE trades ADD COLUMN IF NOT EXISTS status VARCHAR(32) DEFAULT 'CLOSED'")
	_, _ = d.conn.Exec("ALTER TABLE trades ALTER COLUMN exit_price DROP NOT NULL")
	_, _ = d.conn.Exec("ALTER TABLE options_bot_state ADD COLUMN IF NOT EXISTS active_created_at TIMESTAMPTZ")
	_, _ = d.conn.Exec("ALTER TABLE options_bot_state ADD COLUMN IF NOT EXISTS active_trade_id BIGINT DEFAULT 0")
	_, _ = d.conn.Exec("ALTER TABLE options_bot_state ADD COLUMN IF NOT EXISTS active_sl_order_id VARCHAR(64) DEFAULT ''")
	_, _ = d.conn.Exec("ALTER TABLE options_bot_state ADD COLUMN IF NOT EXISTS index_symbol VARCHAR(50) DEFAULT 'NIFTY 50'")
	_, _ = d.conn.Exec("ALTER TABLE options_bot_state ADD COLUMN IF NOT EXISTS disable_trailing_sl BOOLEAN DEFAULT FALSE")
	_, _ = d.conn.Exec("ALTER TABLE positions ADD COLUMN IF NOT EXISTS product VARCHAR(20) DEFAULT 'MIS'")
	_, _ = d.conn.Exec("ALTER TABLE positions ADD COLUMN IF NOT EXISTS exchange VARCHAR(20) DEFAULT 'NSE'")
	_, _ = d.conn.Exec("ALTER TABLE positions ADD COLUMN IF NOT EXISTS disable_trailing_sl BOOLEAN DEFAULT FALSE")
	_, _ = d.conn.Exec("ALTER TABLE options_bot_state DROP CONSTRAINT IF EXISTS single_row")
	_, _ = d.conn.Exec("ALTER TABLE options_bot_state DROP CONSTRAINT IF EXISTS options_bot_state_pkey")
	_, _ = d.conn.Exec("ALTER TABLE options_bot_state DROP COLUMN IF EXISTS id")
	_, _ = d.conn.Exec("DROP INDEX IF EXISTS idx_options_bot_state_index")
	_, _ = d.conn.Exec("CREATE UNIQUE INDEX IF NOT EXISTS idx_options_bot_state_index ON options_bot_state (index_symbol)")
	_, _ = d.conn.Exec("ALTER TABLE options_bot_state ADD CONSTRAINT pk_options_bot_state_index PRIMARY KEY (index_symbol)")
	_, _ = d.conn.Exec("ALTER TABLE daily_manual_watchlist ALTER COLUMN symbols TYPE TEXT")

	// TIMESTAMPTZ Migrations: convert legacy TIMESTAMP columns to TIMESTAMPTZ with explicit Asia/Kolkata timezone
	_, _ = d.conn.Exec("ALTER TABLE trades ALTER COLUMN entry_time TYPE TIMESTAMPTZ USING entry_time AT TIME ZONE 'Asia/Kolkata'")
	_, _ = d.conn.Exec("ALTER TABLE trades ALTER COLUMN exit_time TYPE TIMESTAMPTZ USING exit_time AT TIME ZONE 'Asia/Kolkata'")
	_, _ = d.conn.Exec("ALTER TABLE trades ALTER COLUMN created_at TYPE TIMESTAMPTZ USING created_at AT TIME ZONE 'Asia/Kolkata'")
	_, _ = d.conn.Exec("ALTER TABLE trades ALTER COLUMN updated_at TYPE TIMESTAMPTZ USING updated_at AT TIME ZONE 'Asia/Kolkata'")

	_, _ = d.conn.Exec("ALTER TABLE positions ALTER COLUMN created_at TYPE TIMESTAMPTZ USING created_at AT TIME ZONE 'Asia/Kolkata'")
	_, _ = d.conn.Exec("ALTER TABLE positions ALTER COLUMN closed_at TYPE TIMESTAMPTZ USING closed_at AT TIME ZONE 'Asia/Kolkata'")

	_, _ = d.conn.Exec("ALTER TABLE candles_5m ALTER COLUMN time TYPE TIMESTAMPTZ USING time AT TIME ZONE 'Asia/Kolkata'")
	_, _ = d.conn.Exec("ALTER TABLE candles_5m ALTER COLUMN created_at TYPE TIMESTAMPTZ USING created_at AT TIME ZONE 'Asia/Kolkata'")

	_, _ = d.conn.Exec("ALTER TABLE candles_1m ALTER COLUMN time TYPE TIMESTAMPTZ USING time AT TIME ZONE 'Asia/Kolkata'")
	_, _ = d.conn.Exec("ALTER TABLE candles_1m ALTER COLUMN created_at TYPE TIMESTAMPTZ USING created_at AT TIME ZONE 'Asia/Kolkata'")

	_, _ = d.conn.Exec("ALTER TABLE orders ALTER COLUMN placed_at TYPE TIMESTAMPTZ USING placed_at AT TIME ZONE 'Asia/Kolkata'")
	_, _ = d.conn.Exec("ALTER TABLE orders ALTER COLUMN updated_at TYPE TIMESTAMPTZ USING updated_at AT TIME ZONE 'Asia/Kolkata'")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS yearly_high DOUBLE PRECISION DEFAULT 0")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS yearly_low DOUBLE PRECISION DEFAULT 0")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS monthly_high DOUBLE PRECISION DEFAULT 0")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS monthly_low DOUBLE PRECISION DEFAULT 0")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS weekly_high DOUBLE PRECISION DEFAULT 0")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS weekly_low DOUBLE PRECISION DEFAULT 0")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS all_time_high DOUBLE PRECISION DEFAULT 0")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS all_time_low DOUBLE PRECISION DEFAULT 0")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS current_price DOUBLE PRECISION DEFAULT 0")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS distance_to_high_pct DOUBLE PRECISION DEFAULT 0")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS is_daily_cluster BOOLEAN DEFAULT FALSE")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS is_weekly_cluster BOOLEAN DEFAULT FALSE")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS cluster_spread DOUBLE PRECISION DEFAULT 0")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS cluster_center DOUBLE PRECISION DEFAULT 0")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS ema_10 DOUBLE PRECISION DEFAULT 0")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS ema_20 DOUBLE PRECISION DEFAULT 0")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS ema_89 DOUBLE PRECISION DEFAULT 0")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS dow_trend VARCHAR(32) DEFAULT ''")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS positional_zone VARCHAR(48) DEFAULT ''")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS action_timing VARCHAR(32) DEFAULT ''")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS selection_reason TEXT DEFAULT ''")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS support_zone DOUBLE PRECISION DEFAULT 0")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS resistance_zone DOUBLE PRECISION DEFAULT 0")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS trigger_price DOUBLE PRECISION DEFAULT 0")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS stop_loss DOUBLE PRECISION DEFAULT 0")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS target_price DOUBLE PRECISION DEFAULT 0")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS trade_action VARCHAR(16) DEFAULT ''")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS is_swing_doji BOOLEAN DEFAULT FALSE")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS swing_doji_type VARCHAR(32) DEFAULT 'NONE'")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS candle_wick_pct DOUBLE PRECISION DEFAULT 0")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS upper_wick_pct DOUBLE PRECISION DEFAULT 0")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS lower_wick_pct DOUBLE PRECISION DEFAULT 0")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ADD COLUMN IF NOT EXISTS doji_description TEXT DEFAULT ''")
	_, _ = d.conn.Exec("ALTER TABLE quant_scanner_results ALTER COLUMN created_at TYPE TIMESTAMPTZ USING created_at AT TIME ZONE 'Asia/Kolkata'")

	// Database Audit Optimization: High-performance composite indexes
	_, _ = d.conn.Exec("CREATE INDEX IF NOT EXISTS idx_quant_scanner_lookup ON quant_scanner_results (scan_date DESC, confidence_score DESC)")
	_, _ = d.conn.Exec("CREATE INDEX IF NOT EXISTS idx_quant_scanner_segment ON quant_scanner_results (scan_date, segment)")
	_, _ = d.conn.Exec("CREATE INDEX IF NOT EXISTS idx_candles_1d_token_time ON candles_1d (token, time DESC)")
	_, _ = d.conn.Exec("CREATE INDEX IF NOT EXISTS idx_trades_strategy_created ON trades (strategy, created_at DESC)")
	_, _ = d.conn.Exec("CREATE INDEX IF NOT EXISTS idx_trades_symbol ON trades (symbol)")
	_, _ = d.conn.Exec("CREATE INDEX IF NOT EXISTS idx_positions_order_id ON positions (order_id)")
	_, _ = d.conn.Exec("CREATE INDEX IF NOT EXISTS idx_options_bot_state_index ON options_bot_state (index_symbol)")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs DROP COLUMN IF EXISTS strike_offset_points")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ALTER COLUMN last_new_trade_time TYPE VARCHAR(16)")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ALTER COLUMN auto_square_off_time TYPE VARCHAR(16)")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ALTER COLUMN supertrend_cutoff_time TYPE VARCHAR(16)")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS trail_sl_buffer_pct DOUBLE PRECISION DEFAULT 5.0")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS trail_sl_buffer_ticks INT DEFAULT 30")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS sl_buffer_ticks INT DEFAULT 2")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS master_candle_buffer_ticks INT DEFAULT 0")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS max_trades_per_day INT DEFAULT 10")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS strike_candidate_pool_size INT DEFAULT 25")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS trade_start_time VARCHAR(16) DEFAULT '09:20:00'")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS limit_buffer_pct DOUBLE PRECISION DEFAULT 5.0")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_is_active BOOLEAN DEFAULT false")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_is_live BOOLEAN DEFAULT false")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_strike_mode VARCHAR(16) DEFAULT '1_ITM'")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_rollover_0dte BOOLEAN DEFAULT true")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_candle_tf VARCHAR(8) DEFAULT '1m'")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_interval_min INT DEFAULT 3")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_strike_step DOUBLE PRECISION DEFAULT 100.0")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_shift_buffer DOUBLE PRECISION DEFAULT 30.0")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_threshold BIGINT DEFAULT 1500000")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_lookback_count INT DEFAULT 3")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_spike_bars INT DEFAULT 2")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_pe_breakdown_min DOUBLE PRECISION DEFAULT 5.0")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_ce_a_touch_buffer DOUBLE PRECISION DEFAULT 5.0")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_ce_a_max_pullback DOUBLE PRECISION DEFAULT 50.0")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_ce_a_min_retrace_candles INT DEFAULT 20")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_ce_a_max_close_above DOUBLE PRECISION DEFAULT 20.0")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_ce_b_max_breakout DOUBLE PRECISION DEFAULT 30.0")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_ce_b_retest_window INT DEFAULT 5")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_ce_b_min_body_pct DOUBLE PRECISION DEFAULT 0.60")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_spot_sl_points DOUBLE PRECISION DEFAULT 30.0")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_max_loss_per_trade DOUBLE PRECISION DEFAULT 1500.0")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_invert_option BOOLEAN DEFAULT FALSE")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_gann_target_level INT DEFAULT 2")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_gann_partial_pct DOUBLE PRECISION DEFAULT 50.0")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_sl_pct DOUBLE PRECISION DEFAULT 30.0")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_time_stop_min INT DEFAULT 30")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_reentry_cooldown_candles INT DEFAULT 5")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS max_order_retries INT DEFAULT 10")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_base_lot_size INT DEFAULT 0")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_max_trades_per_day INT DEFAULT 4")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_expiry_type VARCHAR(16) DEFAULT 'WEEKLY'")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_next_month_days INT DEFAULT 7")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_trade_start_time VARCHAR(16) DEFAULT '09:18:00'")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_last_new_trade_time VARCHAR(16) DEFAULT '14:45:00'")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_auto_square_off_time VARCHAR(16) DEFAULT '15:15:00'")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_limit_buffer_pct DOUBLE PRECISION DEFAULT 5.0")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS oi_max_order_retries INT DEFAULT 10")
	_, _ = d.conn.Exec("ALTER TABLE options_index_configs ADD COLUMN IF NOT EXISTS enable_index_oi BOOLEAN DEFAULT FALSE")
	_, _ = d.conn.Exec("UPDATE options_index_configs SET oi_expiry_type = 'MONTHLY' WHERE index_symbol = 'MIDCPNIFTY' AND oi_expiry_type = 'WEEKLY'")
	_, _ = d.conn.Exec("UPDATE options_index_configs SET expiry_type = 'MONTHLY' WHERE index_symbol = 'MIDCPNIFTY' AND expiry_type = 'WEEKLY'")
	_, _ = d.conn.Exec("ALTER TABLE orders ALTER COLUMN symbol TYPE VARCHAR(64)")
	_, _ = d.conn.Exec("ALTER TABLE positions ALTER COLUMN symbol TYPE VARCHAR(64)")
	_, _ = d.conn.Exec("ALTER TABLE trades ALTER COLUMN symbol TYPE VARCHAR(64)")
	_, _ = d.conn.Exec("ALTER TABLE trades ALTER COLUMN status TYPE VARCHAR(128)")
	_, _ = d.conn.Exec("ALTER TABLE daily_watchlists ALTER COLUMN selectors TYPE TEXT")
	_, _ = d.conn.Exec(`
		CREATE TABLE IF NOT EXISTS footprints (
			id BIGSERIAL PRIMARY KEY,
			instrument_token BIGINT NOT NULL,
			tradingsymbol VARCHAR(50) NOT NULL,
			timestamp TIMESTAMPTZ NOT NULL,
			price DECIMAL(12, 4) NOT NULL,
			volume BIGINT NOT NULL,
			cvd_value BIGINT NOT NULL,
			trigger_reason VARCHAR(100) NOT NULL,
			trade_value DECIMAL(16, 2) NOT NULL DEFAULT 0.0,
			side VARCHAR(10) NOT NULL DEFAULT '',
			multiplier DECIMAL(8, 2) NOT NULL DEFAULT 0.0,
			baseline_sma DECIMAL(12, 2) NOT NULL DEFAULT 0.0,
			vwap DECIMAL(12, 4) NOT NULL DEFAULT 0.0,
			vwap_diff_pct DECIMAL(6, 2) NOT NULL DEFAULT 0.0,
			day_high DECIMAL(12, 4) NOT NULL DEFAULT 0.0,
			day_low DECIMAL(12, 4) NOT NULL DEFAULT 0.0,
			day_range_pct DECIMAL(6, 2) NOT NULL DEFAULT 0.0,
			oi BIGINT NOT NULL DEFAULT 0,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		CREATE INDEX IF NOT EXISTS idx_footprints_token_time ON footprints(instrument_token, timestamp DESC);
		CREATE INDEX IF NOT EXISTS idx_footprints_symbol ON footprints(tradingsymbol);
		CREATE INDEX IF NOT EXISTS idx_footprints_timestamp ON footprints(timestamp DESC);
		CREATE INDEX IF NOT EXISTS idx_footprints_created ON footprints(created_at DESC);
	`)
	_, _ = d.conn.Exec("ALTER TABLE footprints ADD COLUMN IF NOT EXISTS trade_value DECIMAL(16, 2) NOT NULL DEFAULT 0.0")
	_, _ = d.conn.Exec("ALTER TABLE footprints ADD COLUMN IF NOT EXISTS side VARCHAR(10) NOT NULL DEFAULT ''")
	_, _ = d.conn.Exec("ALTER TABLE footprints ADD COLUMN IF NOT EXISTS multiplier DECIMAL(8, 2) NOT NULL DEFAULT 0.0")
	_, _ = d.conn.Exec("ALTER TABLE footprints ADD COLUMN IF NOT EXISTS baseline_sma DECIMAL(12, 2) NOT NULL DEFAULT 0.0")
	_, _ = d.conn.Exec("ALTER TABLE footprints ADD COLUMN IF NOT EXISTS vwap DECIMAL(12, 4) NOT NULL DEFAULT 0.0")
	_, _ = d.conn.Exec("ALTER TABLE footprints ADD COLUMN IF NOT EXISTS vwap_diff_pct DECIMAL(6, 2) NOT NULL DEFAULT 0.0")
	_, _ = d.conn.Exec("ALTER TABLE footprints ADD COLUMN IF NOT EXISTS day_high DECIMAL(12, 4) NOT NULL DEFAULT 0.0")
	_, _ = d.conn.Exec("ALTER TABLE footprints ADD COLUMN IF NOT EXISTS day_low DECIMAL(12, 4) NOT NULL DEFAULT 0.0")
	_, _ = d.conn.Exec("ALTER TABLE footprints ADD COLUMN IF NOT EXISTS day_range_pct DECIMAL(6, 2) NOT NULL DEFAULT 0.0")
	_, _ = d.conn.Exec("ALTER TABLE footprints ADD COLUMN IF NOT EXISTS oi BIGINT NOT NULL DEFAULT 0")

	// Automatically populate / update candles_1d from candles_5m history
	_, _ = d.conn.Exec(`
		INSERT INTO candles_1d (time, token, open, high, low, close, volume, color)
		SELECT 
			DATE_TRUNC('day', time AT TIME ZONE 'Asia/Kolkata') as time,
			token,
			first(open, time) as open,
			MAX(high) as high,
			MIN(low) as low,
			last(close, time) as close,
			SUM(volume) as volume,
			'DOJI' as color
		FROM candles_5m
		GROUP BY token, DATE_TRUNC('day', time AT TIME ZONE 'Asia/Kolkata')
		ON CONFLICT (token, time) DO UPDATE SET
			open = EXCLUDED.open,
			high = EXCLUDED.high,
			low = EXCLUDED.low,
			close = EXCLUDED.close,
			volume = EXCLUDED.volume;
	`)

	// Seed default options index configs if table is empty
	var optCfgCount int
	if err := d.conn.QueryRow("SELECT COUNT(*) FROM options_index_configs").Scan(&optCfgCount); err == nil && optCfgCount == 0 {
		defaultOptConfigs := []struct {
			Symbol, ExpiryType, LastTrade, AutoSquare, STCutoff string
			BaseLot, MaxMult, NextMonthDays, ST1P, ST2P, ST3P   int
			TargetPrem, SLPct, TrailSLPct                       float64
			ST1M, ST2M, ST3M                                    float64
			IsActive, IsLive, MultOnRev, TrailSLEnabled         bool
		}{
			{"NIFTY 50", "MONTHLY", "14:30:00", "15:15:00", "15:15:00", 65, 4, 3, 10, 7, 7, 100.0, 50.0, 20.0, 4.0, 3.0, 2.0, true, false, true, true},
			{"NIFTY BANK", "MONTHLY", "14:30:00", "15:15:00", "15:15:00", 15, 4, 3, 10, 7, 7, 250.0, 50.0, 20.0, 4.0, 3.0, 2.0, true, false, true, true},
			{"BSE SENSEX", "MONTHLY", "14:30:00", "15:15:00", "15:15:00", 20, 4, 3, 10, 7, 7, 250.0, 50.0, 20.0, 4.0, 3.0, 2.0, true, false, true, true},
			{"FINNIFTY", "MONTHLY", "14:30:00", "15:15:00", "15:15:00", 65, 4, 3, 10, 7, 7, 100.0, 50.0, 20.0, 4.0, 3.0, 2.0, true, false, true, true},
			{"MIDCPNIFTY", "MONTHLY", "14:30:00", "15:15:00", "15:15:00", 120, 4, 3, 10, 7, 7, 80.0, 50.0, 20.0, 4.0, 3.0, 2.0, true, false, true, true},
		}

		for _, row := range defaultOptConfigs {
			_, _ = d.conn.Exec(`
				INSERT INTO options_index_configs (
					index_symbol, is_active, is_live, base_lot_size, max_multiplier, multiplier_on_reversal,
					target_entry_premium, expiry_type, next_month_days, sl_pct,
					trail_sl_enabled, trail_sl_pct, st1_period, st1_multiplier, st2_period, st2_multiplier,
					st3_period, st3_multiplier, last_new_trade_time, auto_square_off_time, supertrend_cutoff_time
				) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21)
				ON CONFLICT (index_symbol) DO NOTHING
			`, row.Symbol, row.IsActive, row.IsLive, row.BaseLot, row.MaxMult, row.MultOnRev,
				row.TargetPrem, row.ExpiryType, row.NextMonthDays, row.SLPct,
				row.TrailSLEnabled, row.TrailSLPct, row.ST1P, row.ST1M, row.ST2P, row.ST2M,
				row.ST3P, row.ST3M, row.LastTrade, row.AutoSquare, row.STCutoff)
		}
	}

	// Seed default system configs if table is empty
	defaultSysConfigs := []struct {
		Category, Key, Value, Description string
	}{
		// Legacy & General Equity Configs
		{"EQUITY_STRATEGY", "active_strategies", "LOW_VOLUME,VANDE_BHARAT,OPTIONS_SUPERTREND", "Active trading strategies"},
		{"EQUITY_STRATEGY", "enable_live_trading", "false", "Enable live broker execution for equity strategies"},
		{"EQUITY_STRATEGY", "risk_per_trade_inr", "500.0", "Risk per equity trade in INR"},
		{"EQUITY_STRATEGY", "capital_inr", "100000.0", "Total allocated capital in INR"},
		{"EQUITY_STRATEGY", "max_open_positions", "3", "Maximum concurrent open equity positions"},
		{"EQUITY_STRATEGY", "max_daily_loss_amount", "0.0", "Maximum daily loss cutoff in INR (0 = disabled)"},
		{"EQUITY_STRATEGY", "max_trades_per_day", "20", "Maximum trades executed per day"},
		{"EQUITY_STRATEGY", "max_holding_time_min", "30", "Maximum holding time in minutes before decay exit"},
		{"EQUITY_STRATEGY", "max_loss_streaks", "3", "Consecutive losses before pausing strategy"},
		{"EQUITY_STRATEGY", "default_order_type", "MARKET", "Default equity order type (MARKET or LIMIT)"},
		{"EQUITY_STRATEGY", "limit_buffer_pct", "0.5", "Aggressive limit order buffer percentage for equity"},
		{"EQUITY_STRATEGY", "entry_limit_mode", "DIRECT_LIMIT", "Execution entry mode (DIRECT_LIMIT, RETEST_BAND, or MARKET)"},
		{"EQUITY_STRATEGY", "entry_limit_anchor", "CONFIRMATION_CANDLE", "Entry limit anchor price (CONFIRMATION_CANDLE or LTP)"},
		{"EQUITY_STRATEGY", "entry_limit_offset_ticks", "-2", "Entry limit price offset in ticks relative to anchor (-ve for discount retest, +ve for breakout)"},
		{"EQUITY_STRATEGY", "entry_limit_max_chase_ticks", "5", "Max breakout chase ticks above candle before skipping trade in RETEST_BAND mode"},
		{"EQUITY_STRATEGY", "entry_limit_timeout_sec", "60", "Entry limit order timeout in seconds before cancellation if unfilled"},
		{"EQUITY_STRATEGY", "risk_reward_type", "STANDARD", "Stop loss mode (STANDARD for Setup Breakout, PERCENTAGE for fixed %)"},
		{"EQUITY_STRATEGY", "risk_reward_ratio", "2.0", "Target profit risk-reward multiplier"},
		{"EQUITY_STRATEGY", "target_profit_pct", "2.0", "Target profit percentage for equity"},
		{"EQUITY_STRATEGY", "stop_loss_pct", "1.5", "Fixed stop-loss percentage for equity"},
		{"EQUITY_STRATEGY", "sl_buffer_pct", "0.1", "Breakout stop-loss volatility buffer percentage"},
		{"EQUITY_STRATEGY", "trailing_stop_loss", "true", "Enable high-water mark multi-stage trailing SL"},
		{"EQUITY_STRATEGY", "auto_square_off_time", "15:20:00", "Market-close hard square-off time (IST)"},
		{"EQUITY_STRATEGY", "lv_trade_end_time", "10:45:00", "Low Volume strategy entry cutoff time (IST)"},
		{"EQUITY_STRATEGY", "lv_min_candles_to_ignore", "3", "Min initial candles to ignore for Low Volume"},
		{"EQUITY_STRATEGY", "lv_sl_buffer_pct", "0.1", "Low Volume strategy SL volatility buffer percentage"},
		{"EQUITY_STRATEGY", "lv_candle_timeframe", "5m", "Low Volume strategy candle timeframe (1m, 5m)"},
		{"EQUITY_STRATEGY", "lv_use_broker_sl", "false", "Place exchange-level broker SL order for Low Volume"},
		{"EQUITY_STRATEGY", "vb_trade_end_time", "11:00:00", "Vande Bharat strategy entry cutoff time (IST)"},
		{"EQUITY_STRATEGY", "vb_min_candles_to_ignore", "2", "Min initial candles to ignore for Vande Bharat"},
		{"EQUITY_STRATEGY", "vb_sl_buffer_pct", "0.1", "Vande Bharat strategy SL volatility buffer percentage"},
		{"EQUITY_STRATEGY", "vb_candle_timeframe", "5m", "Vande Bharat strategy candle timeframe (1m, 5m)"},
		{"EQUITY_STRATEGY", "vb_use_broker_sl", "false", "Place exchange-level broker SL order for Vande Bharat"},
		{"EQUITY_STRATEGY", "vb_sector_max_buy_pct", "2.5", "Vande Bharat max sector gain percentage for BUY"},
		{"EQUITY_STRATEGY", "vb_sector_max_sell_pct", "-3.0", "Vande Bharat max sector loss percentage for SELL"},
		{"EQUITY_STRATEGY", "vb_stock_max_buy_pct", "2.5", "Vande Bharat max stock gain percentage for BUY"},
		{"EQUITY_STRATEGY", "vb_stock_max_sell_pct", "-2.5", "Vande Bharat max stock loss percentage for SELL"},
		{"EQUITY_STRATEGY", "vb_master_max_pct", "1.8", "Vande Bharat max Master candle range and max day move percentage"},
		{"EQUITY_STRATEGY", "vb_sl_min_pct", "0.5", "Vande Bharat min 2nd candle (SL) range percentage"},
		{"EQUITY_STRATEGY", "vb_sl_max_pct", "1.0", "Vande Bharat max 2nd candle (SL) range percentage"},
		{"EQUITY_STRATEGY", "vb_min_gap_pct", "2.0", "Vande Bharat minimum opening gap percentage from Yesterday's Close"},
		{"EQUITY_STRATEGY", "vb_confirm_min_pct", "0.5", "Vande Bharat min Confirmation candle range percentage"},
		{"EQUITY_STRATEGY", "vb_confirm_max_pct", "1.0", "Vande Bharat max Confirmation candle range percentage"},
		{"EQUITY_STRATEGY", "vb_master_max_wick_pct", "40.0", "Vande Bharat max Master candle wick percentage"},
		{"EQUITY_STRATEGY", "vb_stock_max_day_change_pct", "1.8", "Vande Bharat max stock daily change percentage"},
		{"EQUITY_STRATEGY", "fb_trade_end_time", "11:00:00", "Fake Breakout strategy entry cutoff time (IST)"},
		{"EQUITY_STRATEGY", "fb_min_candles_to_ignore", "0", "Min initial candles to ignore for Fake Breakout"},
		{"EQUITY_STRATEGY", "fb_sl_buffer_pct", "0.1", "Fake Breakout strategy SL volatility buffer percentage"},
		{"EQUITY_STRATEGY", "fb_candle_timeframe", "1m", "Fake Breakout strategy candle timeframe (1m, 5m)"},
		{"EQUITY_STRATEGY", "fb_use_broker_sl", "false", "Place exchange-level broker SL order for Fake Breakout"},
		{"EQUITY_STRATEGY", "fb_gap_up_min_pct", "4.0", "Fake Breakout min opening gap up percentage for SELL"},
		{"EQUITY_STRATEGY", "fb_gap_up_max_pct", "8.0", "Fake Breakout max opening gap up percentage for SELL"},
		{"EQUITY_STRATEGY", "fb_gap_down_min_pct", "4.0", "Fake Breakout min opening gap down percentage for BUY"},
		{"EQUITY_STRATEGY", "fb_gap_down_max_pct", "8.0", "Fake Breakout max opening gap down percentage for BUY"},
		{"EQUITY_STRATEGY", "fb_max_confirmation_pct", "1.0", "Fake Breakout max Confirmation candle range percentage"},
		{"EQUITY_STRATEGY", "fb_master_max_wick_pct", "40.0", "Fake Breakout max Master candle wick percentage"},
		{"EQUITY_STRATEGY", "vbt_trade_end_time", "11:00:00", "Vande Bharat Trap strategy entry cutoff time (IST)"},
		{"EQUITY_STRATEGY", "vbt_min_candles_to_ignore", "0", "Min initial candles to ignore for Vande Bharat Trap"},
		{"EQUITY_STRATEGY", "vbt_sl_buffer_pct", "0.1", "Vande Bharat Trap strategy SL volatility buffer percentage"},
		{"EQUITY_STRATEGY", "vbt_candle_timeframe", "5m", "Vande Bharat Trap strategy candle timeframe (1m, 5m)"},
		{"EQUITY_STRATEGY", "vbt_use_broker_sl", "false", "Place exchange-level broker SL order for Vande Bharat Trap"},
		{"EQUITY_STRATEGY", "vbt_fake_master_max_pct", "3.0", "Vande Bharat Trap max 1st Fake Master candle range percentage"},
		{"EQUITY_STRATEGY", "vbt_master_max_pct", "1.8", "Vande Bharat Trap max Master candle range and max day move percentage"},
		{"EQUITY_STRATEGY", "vbt_sl_min_pct", "0.5", "Vande Bharat Trap min 2nd candle (SL) range percentage"},
		{"EQUITY_STRATEGY", "vbt_sl_max_pct", "1.0", "Vande Bharat Trap max 2nd candle (SL) range percentage"},
		{"EQUITY_STRATEGY", "vbt_master_max_wick_pct", "40.0", "Vande Bharat Trap max Master candle wick percentage"},
		{"EQUITY_STRATEGY", "es5_trade_end_time", "11:00:00", "EMA S5 Breakout strategy entry cutoff time (IST)"},
		{"EQUITY_STRATEGY", "es5_min_candles_to_ignore", "0", "Min initial candles to ignore for EMA S5 Breakout"},
		{"EQUITY_STRATEGY", "es5_sl_buffer_pct", "0.1", "EMA S5 Breakout strategy SL volatility buffer percentage"},
		{"EQUITY_STRATEGY", "es5_candle_timeframe", "1m", "EMA S5 Breakout strategy candle timeframe (1m, 5m)"},
		{"EQUITY_STRATEGY", "es5_use_broker_sl", "false", "Place exchange-level broker SL order for EMA S5 Breakout"},
		{"EQUITY_STRATEGY", "es5_max_trades_per_stock", "2", "EMA S5 Breakout max trades per stock per day"},
		{"EQUITY_STRATEGY", "es5_rally_candles", "5", "EMA S5 Breakout min consecutive rally candles"},
		{"EQUITY_STRATEGY", "es5_lh_buffer_pct", "0.2", "EMA S5 Breakout Lower High / Higher Low buffer percentage"},
		{"EQUITY_STRATEGY", "es5_min_rebound_pct", "0.5", "EMA S5 Breakout min oval rebound curve move percentage"},
		{"EQUITY_STRATEGY", "es5_master_max_pct", "2.0", "EMA S5 Breakout max Master candle range percentage"},
		{"EQUITY_STRATEGY", "es5_max_inside_candles", "1", "EMA S5 Breakout max inside candles allowed"},
		{"EQUITY_STRATEGY", "es5_confirm_max_pct", "1.0", "EMA S5 Breakout max Confirmation candle range percentage"},
		{"EQUITY_STRATEGY", "es5_confirm_master_multiplier", "1.5", "EMA S5 Breakout max Confirmation candle size multiplier of Master candle"},
		{"EQUITY_STRATEGY", "es5_confirm_master_min_size_pct", "0.4", "EMA S5 Breakout min Confirmation candle range percentage to enforce Master size multiplier"},
		{"EQUITY_STRATEGY", "es5_ema_touch_buffer_pct", "0.1", "EMA S5 Breakout strategy EMA touch buffer percentage"},
		{"EQUITY_STRATEGY", "es5_master_max_wick_pct", "40.0", "EMA S5 Breakout max Master candle wick percentage"},
		{"EQUITY_STRATEGY", "es5_max_entry_distance_pct", "0.35", "EMA S5 Breakout max entry distance percentage beyond trigger"},
		{"EQUITY_STRATEGY", "es5_max_setup_wait_candles", "6", "EMA S5 Breakout max setup wait candles before stale expiry"},
		{"EQUITY_STRATEGY", "es5_min_pdh_pdl_retrace_pct", "0.5", "EMA S5 Breakout min retracement percentage from PDH or PDL"},
		{"EQUITY_STRATEGY", "es5_arc_bounce_tolerance_pct", "0.30", "EMA S5 Breakout arc pullback/bounce tolerance percentage"},
		{"EQUITY_STRATEGY", "es5_breakout_buffer_pct", "0.05", "EMA S5 Breakout minimum breakout buffer percentage above/below confirmation level"},
		{"EQUITY_STRATEGY", "es5_breakout_buffer_ticks", "1", "EMA S5 Breakout minimum breakout buffer in ticks"},
		{"EQUITY_STRATEGY", "es5_sl_use_master_candle", "false", "Calculate EMA S5 SL and quantity using Master candle instead of Confirmation candle"},
		{"EQUITY_STRATEGY", "vb_breakout_buffer_ticks", "1", "Vande Bharat minimum breakout buffer in ticks"},
		{"EQUITY_STRATEGY", "vbt_breakout_buffer_ticks", "1", "Vande Bharat Trap minimum breakout buffer in ticks"},
		{"EQUITY_STRATEGY", "fb_breakout_buffer_ticks", "1", "Fake Breakout minimum breakout buffer in ticks"},
		{"EQUITY_STRATEGY", "lv_breakout_buffer_ticks", "1", "Low Volume minimum breakout buffer in ticks"},
		{"EQUITY_STRATEGY", "es5_limit_timeout_sec", "60", "EMA S5 Breakout limit order timeout in seconds before cancellation if unfilled"},
		{"EQUITY_STRATEGY", "vb_limit_timeout_sec", "45", "Vande Bharat limit order timeout in seconds before cancellation if unfilled"},
		{"EQUITY_STRATEGY", "vbt_limit_timeout_sec", "45", "Vande Bharat Trap limit order timeout in seconds before cancellation if unfilled"},
		{"EQUITY_STRATEGY", "fb_limit_timeout_sec", "45", "Fake Breakout limit order timeout in seconds before cancellation if unfilled"},
		{"EQUITY_STRATEGY", "lv_limit_timeout_sec", "30", "Low Volume limit order timeout in seconds before cancellation if unfilled"},
		{"EQUITY_STRATEGY", "lv_require_ifp_validation", "false", "Low Volume require mandatory Institutional Footprint validation"},
		{"EQUITY_STRATEGY", "vb_require_ifp_validation", "false", "Vande Bharat require mandatory Institutional Footprint validation"},
		{"EQUITY_STRATEGY", "fb_require_ifp_validation", "false", "Fake Breakout require mandatory Institutional Footprint validation"},
		{"EQUITY_STRATEGY", "vbt_require_ifp_validation", "false", "Vande Bharat Trap require mandatory Institutional Footprint validation"},
		{"EQUITY_STRATEGY", "es5_require_ifp_validation", "false", "EMA S5 Breakout require mandatory Institutional Footprint validation"},
		{"EQUITY_STRATEGY", "market_trend_alignment_enabled", "false", "Global Market Trend Alignment using NIFTY 50 EMA filter"},
		{"EQUITY_STRATEGY", "market_trend_nifty_ema_period", "20", "NIFTY 50 EMA period for Market Trend Alignment"},
		{"EQUITY_STRATEGY", "vb_enforce_market_trend", "false", "Vande Bharat enforce NIFTY 50 Market Trend Alignment"},
		{"EQUITY_STRATEGY", "lv_enforce_market_trend", "false", "Low Volume enforce NIFTY 50 Market Trend Alignment"},
		{"EQUITY_STRATEGY", "es5_enforce_market_trend", "false", "EMA S5 Breakout enforce NIFTY 50 Market Trend Alignment"},
		{"EQUITY_STRATEGY", "vbt_enforce_market_trend", "false", "Vande Bharat Trap enforce NIFTY 50 Market Trend Alignment"},
		{"EQUITY_STRATEGY", "fb_enforce_market_trend", "false", "Fake Breakout enforce NIFTY 50 Market Trend Alignment"},

		// Pillar 1: Trading Strategies Modular Configuration
		{"TRADING_STRATEGY", "lv_attached_rr_strategy", "PARTIAL_BOOK_COST_SL", "Attached Risk-Reward strategy for Low Volume"},
		{"TRADING_STRATEGY", "lv_attached_selection_strategies", "PDH_PDL,FO,SECTOR", "Attached Stock Selection strategies for Low Volume"},
		{"TRADING_STRATEGY", "vb_attached_rr_strategy", "DYNAMIC_TRAILING_SL", "Attached Risk-Reward strategy for Vande Bharat"},
		{"TRADING_STRATEGY", "vb_attached_selection_strategies", "FO,SECTOR,52WH_52WL", "Attached Stock Selection strategies for Vande Bharat"},
		{"TRADING_STRATEGY", "fb_attached_rr_strategy", "DYNAMIC_TRAILING_SL", "Attached Risk-Reward strategy for Fake Breakout"},
		{"TRADING_STRATEGY", "fb_attached_selection_strategies", "FO,SECTOR,PDH_PDL,52WH_52WL", "Attached Stock Selection strategies for Fake Breakout"},
		{"TRADING_STRATEGY", "vbt_attached_rr_strategy", "DYNAMIC_TRAILING_SL", "Attached Risk-Reward strategy for Vande Bharat Trap"},
		{"TRADING_STRATEGY", "vbt_attached_selection_strategies", "FO,SECTOR,PDH_PDL,52WH_52WL", "Attached Stock Selection strategies for Vande Bharat Trap"},
		{"TRADING_STRATEGY", "es5_attached_rr_strategy", "DYNAMIC_TRAILING_SL", "Attached Risk-Reward strategy for EMA S5 Breakout"},
		{"TRADING_STRATEGY", "es5_attached_selection_strategies", "FO,SECTOR,PDH_PDL,52WH_52WL", "Attached Stock Selection strategies for EMA S5 Breakout"},

		// Pillar 2: Modular Risk-Reward Strategies
		{"RR_STRATEGY", "PARTIAL_BOOK_COST_SL", `{"type":"PARTIAL_BOOK_COST_SL","risk_reward_ratio":2.0,"partial_exit_qty_pct":50.0,"move_sl_to_cost":true,"cost_sl_buffer_pct":0.05,"initial_sl_mode":"SETUP_BREAKOUT","fixed_sl_pct":1.5,"sl_buffer_pct":0.1}`, "Strategy 1 JSON Configuration"},
		{"RR_STRATEGY", "DYNAMIC_TRAILING_SL", `{"type":"DYNAMIC_TRAILING_SL","stage1_trigger_gain_pct":0.8,"stage1_trail_sl_pct":0.0,"stage2_trigger_gain_pct":1.0,"stage2_trail_sl_pct":2.0,"stage3_trigger_gain_pct":1.5,"stage3_trail_sl_pct":2.0,"stage4_trigger_gain_pct":1.8,"stage4_exit_pct":35.0,"stage4_trail_sl_pct":2.0,"stage5_trigger_gain_pct":2.0,"stage5_step_offset_pct":0.5,"time_decay_min":45,"time_decay_trigger_pct":0.2,"time_decay_trail_sl_pct":25.0,"initial_sl_mode":"SETUP_BREAKOUT","fixed_sl_pct":1.5,"sl_buffer_pct":0.1}`, "Strategy 2 JSON Configuration"},
		{"RR_STRATEGY", "partial_book_rr_ratio", "2.0", "Strategy 1 Risk-Reward Ratio (1:X)"},
		{"RR_STRATEGY", "partial_book_exit_pct", "50.0", "Strategy 1 Partial Exit Quantity Percentage (%)"},
		{"RR_STRATEGY", "partial_book_move_sl_cost", "true", "Strategy 1 Move SL to Entry Cost / Breakeven on target"},
		{"RR_STRATEGY", "partial_book_cost_buffer_pct", "0.05", "Strategy 1 Cost SL Buffer Percentage (%) to cover fees"},
		{"RR_STRATEGY", "partial_book_initial_sl_mode", "SETUP_BREAKOUT", "Strategy 1 Initial SL Mode (SETUP_BREAKOUT or PERCENTAGE)"},
		{"RR_STRATEGY", "partial_book_initial_sl_pct", "1.5", "Strategy 1 Fixed SL Percentage (%)"},
		{"RR_STRATEGY", "partial_book_sl_buffer_pct", "0.1", "Strategy 1 Setup SL Buffer Percentage (%)"},

		{"RR_STRATEGY", "trailing_sl_stage1_trigger_pct", "0.8", "Strategy 2 Stage 1 Trigger Risk-Reward Multiple (1:X)"},
		{"RR_STRATEGY", "trailing_sl_stage1_trail_pct", "0.0", "Strategy 2 Stage 1 Trailed SL: Lock % of Peak Profit (0 = Cost SL)"},
		{"RR_STRATEGY", "trailing_sl_stage2_trigger_pct", "1.0", "Strategy 2 Stage 2 Trigger Risk-Reward Multiple (1:X)"},
		{"RR_STRATEGY", "trailing_sl_stage2_trail_pct", "2.0", "Strategy 2 Stage 2 Trailed SL: Lock % of Peak Profit"},
		{"RR_STRATEGY", "trailing_sl_stage3_trigger_pct", "1.5", "Strategy 2 Stage 3 Trigger Risk-Reward Multiple (1:X)"},
		{"RR_STRATEGY", "trailing_sl_stage3_trail_pct", "2.0", "Strategy 2 Stage 3 Trailed SL: Lock % of Peak Profit"},
		{"RR_STRATEGY", "trailing_sl_stage4_trigger_pct", "1.8", "Strategy 2 Stage 4 Target 1 Trigger Risk-Reward Multiple (1:X)"},
		{"RR_STRATEGY", "trailing_sl_stage4_exit_pct", "35.0", "Strategy 2 Stage 4 Partial Exit Quantity Percentage (%)"},
		{"RR_STRATEGY", "trailing_sl_stage4_trail_pct", "2.0", "Strategy 2 Stage 4 Trailed SL: Lock % of Peak Profit"},
		{"RR_STRATEGY", "trailing_sl_stage5_trigger_pct", "2.0", "Strategy 2 Stage 5 Dynamic Peak Trigger Risk-Reward Multiple (1:X)"},
		{"RR_STRATEGY", "trailing_sl_step_offset_pct", "0.5", "Strategy 2 Peak High Step Trailing Offset (R)"},
		{"RR_STRATEGY", "trailing_sl_time_decay_min", "45", "Strategy 2 Time Decay Guard Minutes"},
		{"RR_STRATEGY", "trailing_sl_time_decay_trigger_pct", "0.2", "Strategy 2 Time Decay Minimum Profit Risk-Reward Multiple (1:X)"},
		{"RR_STRATEGY", "trailing_sl_time_decay_trail_pct", "25.0", "Strategy 2 Time Decay Trailed SL: Lock % of Peak Profit"},
		{"RR_STRATEGY", "trailing_sl_initial_sl_mode", "SETUP_BREAKOUT", "Strategy 2 Initial SL Mode (SETUP_BREAKOUT or PERCENTAGE)"},
		{"RR_STRATEGY", "trailing_sl_initial_sl_pct", "1.5", "Strategy 2 Fixed SL Percentage (%)"},
		{"RR_STRATEGY", "trailing_sl_sl_buffer_pct", "0.1", "Strategy 2 Setup SL Buffer Percentage (%)"},

		// Pillar 3: Re-Designed Stock Selection Strategies (Rankings & Level Shifts)
		{"STOCK_SELECTION_STRATEGIES", "pdh_pdl_enabled", "true", "PDH-PDL Breakout selection enabled"},
		{"STOCK_SELECTION_STRATEGIES", "pdh_pdl_rank", "1", "PDH-PDL Manual Priority Rank"},
		{"STOCK_SELECTION_STRATEGIES", "pdh_pdl_shift_pct", "0.0", "PDH-PDL Price Level Shift Buffer (%)"},
		{"STOCK_SELECTION_STRATEGIES", "pdh_pdl_size", "10", "PDH-PDL Target Watchlist Size"},

		{"STOCK_SELECTION_STRATEGIES", "ath_atl_enabled", "true", "ATH-ATL Breakout selection enabled"},
		{"STOCK_SELECTION_STRATEGIES", "ath_atl_rank", "2", "ATH-ATL Manual Priority Rank"},
		{"STOCK_SELECTION_STRATEGIES", "ath_atl_shift_pct", "0.0", "ATH-ATL Price Level Shift Buffer (%)"},
		{"STOCK_SELECTION_STRATEGIES", "ath_atl_size", "5", "ATH-ATL Target Watchlist Size"},

		{"STOCK_SELECTION_STRATEGIES", "52wh_52wl_enabled", "true", "52WH-52WL Breakout selection enabled"},
		{"STOCK_SELECTION_STRATEGIES", "52wh_52wl_rank", "3", "52WH-52WL Manual Priority Rank"},
		{"STOCK_SELECTION_STRATEGIES", "52wh_52wl_shift_pct", "0.0", "52WH-52WL Price Level Shift Buffer (%)"},
		{"STOCK_SELECTION_STRATEGIES", "52wh_52wl_size", "5", "52WH-52WL Target Watchlist Size"},

		{"STOCK_SELECTION_STRATEGIES", "news_enabled", "true", "News Momentum selection enabled"},
		{"STOCK_SELECTION_STRATEGIES", "news_rank", "4", "News Manual Priority Rank"},
		{"STOCK_SELECTION_STRATEGIES", "news_shift_pct", "0.0", "News Price Level Shift Buffer (%)"},
		{"STOCK_SELECTION_STRATEGIES", "news_size", "5", "News Target Watchlist Size"},

		{"STOCK_SELECTION_STRATEGIES", "high_impact_news_enabled", "true", "High Impact News selection enabled"},
		{"STOCK_SELECTION_STRATEGIES", "high_impact_news_rank", "5", "High Impact News Manual Priority Rank"},
		{"STOCK_SELECTION_STRATEGIES", "high_impact_news_shift_pct", "0.0", "High Impact News Price Level Shift Buffer (%)"},
		{"STOCK_SELECTION_STRATEGIES", "high_impact_news_size", "5", "High Impact News Target Watchlist Size"},

		{"STOCK_SELECTION_STRATEGIES", "result_enabled", "true", "Results selection enabled"},
		{"STOCK_SELECTION_STRATEGIES", "result_rank", "6", "Results Manual Priority Rank"},
		{"STOCK_SELECTION_STRATEGIES", "result_shift_pct", "0.0", "Results Price Level Shift Buffer (%)"},
		{"STOCK_SELECTION_STRATEGIES", "result_size", "5", "Results Target Watchlist Size"},

		{"STOCK_SELECTION_STRATEGIES", "fo_enabled", "true", "F&O Momentum selection enabled"},
		{"STOCK_SELECTION_STRATEGIES", "fo_rank", "7", "F&O Manual Priority Rank"},
		{"STOCK_SELECTION_STRATEGIES", "fo_shift_pct", "0.0", "F&O Price Level Shift Buffer (%)"},
		{"STOCK_SELECTION_STRATEGIES", "fo_size", "10", "F&O Target Watchlist Size"},

		{"STOCK_SELECTION_STRATEGIES", "sector_enabled", "true", "Sector Allocation selection enabled"},
		{"STOCK_SELECTION_STRATEGIES", "sector_rank", "8", "Sector Manual Priority Rank"},
		{"STOCK_SELECTION_STRATEGIES", "sector_shift_pct", "0.0", "Sector Price Level Shift Buffer (%)"},
		{"STOCK_SELECTION_STRATEGIES", "sector_size", "10", "Sector Target Watchlist Size"},

		{"STOCK_SELECTION_STRATEGIES", "quant_scanner_enabled", "true", "Quant Scanner selection enabled"},
		{"STOCK_SELECTION_STRATEGIES", "quant_scanner_rank", "9", "Quant Scanner Manual Priority Rank"},
		{"STOCK_SELECTION_STRATEGIES", "quant_scanner_shift_pct", "0.0", "Quant Scanner Price Level Shift Buffer (%)"},
		{"STOCK_SELECTION_STRATEGIES", "quant_scanner_size", "10", "Quant Scanner Target Watchlist Size"},

		{"STOCK_SELECTION_STRATEGIES", "pt_screener_enabled", "true", "PT Screener selection enabled"},
		{"STOCK_SELECTION_STRATEGIES", "pt_screener_rank", "10", "PT Screener Manual Priority Rank"},
		{"STOCK_SELECTION_STRATEGIES", "pt_screener_shift_pct", "0.0", "PT Screener Price Level Shift Buffer (%)"},
		{"STOCK_SELECTION_STRATEGIES", "pt_screener_size", "5", "PT Screener Target Watchlist Size"},

		{"STOCK_SELECTION_STRATEGIES", "pt_advance_enabled", "true", "PT Advance selection enabled"},
		{"STOCK_SELECTION_STRATEGIES", "pt_advance_rank", "11", "PT Advance Manual Priority Rank"},
		{"STOCK_SELECTION_STRATEGIES", "pt_advance_shift_pct", "0.0", "PT Advance Price Level Shift Buffer (%)"},
		{"STOCK_SELECTION_STRATEGIES", "pt_advance_size", "5", "PT Advance Target Watchlist Size"},

		{"STOCK_SELECTION_STRATEGIES", "others_enabled", "true", "Others selection enabled"},
		{"STOCK_SELECTION_STRATEGIES", "others_rank", "12", "Others Manual Priority Rank"},
		{"STOCK_SELECTION_STRATEGIES", "others_shift_pct", "0.0", "Others Price Level Shift Buffer (%)"},
		{"STOCK_SELECTION_STRATEGIES", "others_size", "5", "Others Target Watchlist Size"},

		{"STOCK_SELECTION_STRATEGIES", "ifp_enabled", "true", "Institutional Footprint selection enabled"},
		{"STOCK_SELECTION_STRATEGIES", "ifp_rank", "13", "Institutional Footprint Manual Priority Rank"},
		{"STOCK_SELECTION_STRATEGIES", "ifp_shift_pct", "0.0", "Institutional Footprint Price Level Shift Buffer (%)"},
		{"STOCK_SELECTION_STRATEGIES", "ifp_size", "10", "Institutional Footprint Target Watchlist Size"},

		// Legacy Selection & Scanner Configs
		{"SELECTION", "pre_selection_strategy", "FO", "Stock selection algorithm (FO, SECTORAL, COMBINED, MANUAL)"},
		{"SELECTION", "stock_select_time", "09:00:00", "Morning stock selection execution time (IST)"},
		{"SELECTION", "evg_stock_select_time", "09:00:00", "Pre-market stock selection execution time (IST)"},
		{"SELECTION", "manual_trading_enabled", "true", "Enable pre-market and morning manual stocks for live trade consideration"},
		{"SELECTION", "sector_scanner_enabled", "true", "Enable sector momentum scanner"},
		{"SELECTION", "sector_scanner_top_n", "3", "Number of top performing sectors to allocate"},
		{"SELECTION", "sector_scanner_weight", "0.40", "Weight of sector ranking in stock scoring"},
		{"SELECTION", "strategy_watchlist_size", "10", "Number of stocks selected in morning watchlist"},
		{"SELECTION", "watchlist_max_pct_change", "5.0", "Maximum open gap percentage to consider"},
		{"QUANT_SCANNER", "enabled", "true", "Enable automated daily quant stock scanner"},
		{"QUANT_SCANNER", "execution_time", "15:45:00", "Daily scanner execution time (IST)"},
		{"QUANT_SCANNER", "momentum_days", "20", "Momentum lookback days for technical scans"},
		{"QUANT_SCANNER", "news_enabled", "false", "Enable sentiment news filter"},
		{"QUANT_SCANNER", "cluster_ema_fast", "10", "Cluster Fast EMA Period"},
		{"QUANT_SCANNER", "cluster_ema_mid", "20", "Cluster Mid EMA Period"},
		{"QUANT_SCANNER", "cluster_ema_slow", "89", "Cluster Slow EMA Period"},
		{"QUANT_SCANNER", "cluster_max_spread_pct", "1.0", "Cluster Area Max Spread (%)"},
		{"QUANT_SCANNER", "cluster_daily_enabled", "true", "Enable Daily Cluster Detection"},
		{"QUANT_SCANNER", "cluster_weekly_enabled", "true", "Enable Weekly Cluster Detection"},
		{"SYSTEM", "restart_allowed_before", "09:15:00", "Pre-market cutoff for UI bot restarts (IST)"},
		{"SYSTEM", "restart_allowed_after", "15:45:00", "Post-market cutoff for UI bot restarts (IST)"},
		{"SYSTEM", "candle_market_close_time", "15:45:00", "Market candle recording & chart cutoff time (IST)"},
		{"SYSTEM", "morning_broad_agg_start", "09:15:00", "Start time for broad F&O tick aggregation (IST)"},
		{"SYSTEM", "morning_broad_agg_end", "09:45:00", "End time for broad F&O tick aggregation & lean transition (IST)"},
		{"SYSTEM", "broad_subscribe", "true", "Enable broad F&O morning tick aggregation"},

		// Manual Trading Sync & Strategy Configuration
		{"MANUAL_TRADING", "manual_trade_sync_enabled", "true", "Enable periodic manual trade polling from Zerodha"},
		{"MANUAL_TRADING", "manual_trade_poll_minutes", "5", "Periodic polling interval in minutes (1 - 60 min)"},
		{"MANUAL_TRADING", "manual_trade_attached_rr_strategy", "PARTIAL_BOOK_COST_SL", "Attached Risk-Reward Strategy (PARTIAL_BOOK_COST_SL or DYNAMIC_TRAILING_SL)"},
		{"MANUAL_TRADING", "manual_trade_rr_ratio", "2.0", "Target 1 Risk-to-Reward multiplier (1:X) for Strategy 1"},
		{"MANUAL_TRADING", "manual_trade_partial_exit_pct", "50.0", "Quantity percentage to book at Target 1"},
		{"MANUAL_TRADING", "manual_trade_default_sl_pct", "1.5", "Fallback Stop-Loss percentage if no SL order exists"},
		{"MANUAL_TRADING", "manual_trade_move_sl_to_cost", "true", "Move remaining SL to Entry Cost upon Target 1 hit"},
		{"MANUAL_TRADING", "manual_trade_cost_buffer_pct", "0.05", "Cost SL fee buffer percentage (%)"},
		{"MANUAL_TRADING", "manual_trade_use_broker_sl", "true", "Place and synchronize exchange broker SL orders"},

		// Zerodha Brokerage & Tax Calculation Configuration
		{"BROKERAGE_CHARGES", "equity_intraday_brokerage_pct", "0.03", "Equity Intraday Brokerage (%) - 0.03% or ₹20 whichever lower"},
		{"BROKERAGE_CHARGES", "equity_intraday_brokerage_max", "20.0", "Equity Intraday Brokerage Cap per order (₹)"},
		{"BROKERAGE_CHARGES", "equity_intraday_stt_sell_pct", "0.025", "Equity Intraday STT on Sell Turnover (%)"},
		{"BROKERAGE_CHARGES", "equity_intraday_exchange_pct", "0.00307", "Equity Intraday NSE Exchange Transaction Charge (%)"},
		{"BROKERAGE_CHARGES", "equity_intraday_stamp_buy_pct", "0.003", "Equity Intraday Stamp Duty on Buy Turnover (%)"},
		{"BROKERAGE_CHARGES", "options_brokerage_flat_per_order", "20.0", "Options Brokerage Flat per order (₹)"},
		{"BROKERAGE_CHARGES", "options_stt_sell_pct", "0.10", "Options STT on Sell Premium Turnover (%)"},
		{"BROKERAGE_CHARGES", "options_exchange_pct", "0.03553", "Options NSE Exchange Transaction Charge (%)"},
		{"BROKERAGE_CHARGES", "options_stamp_buy_pct", "0.003", "Options Stamp Duty on Buy Premium (%)"},
		{"BROKERAGE_CHARGES", "sebi_turnover_per_crore", "10.0", "SEBI Turnover Charges per crore (₹)"},
		{"BROKERAGE_CHARGES", "gst_rate_pct", "18.0", "GST on (Brokerage + Exchange + SEBI) (%)"},
		{"BROKERAGE_CHARGES", "calculate_charges_enabled", "true", "Enable Zerodha Brokerage & Tax Calculation and Audit"},

		// Institutional Footprint (IFP) Strategy & Scanner Configurations
		{"IFP_STRATEGY", "volume_lookback_days", "20", "Institutional volume surge baseline lookback days (10, 20, 30, 50)"},
		{"IFP_STRATEGY", "volume_surge_multiplier", "2.0", "Volume surge multiplier threshold (e.g. 2.0x, 3.0x, 5.0x)"},
		{"IFP_STRATEGY", "absorption_price_compression_pct", "0.15", "Iceberg absorption price compression percentage threshold (%)"},
		{"IFP_STRATEGY", "absorption_min_cvd_delta", "50000", "Iceberg absorption minimum Cumulative Volume Delta (CVD) threshold"},
		{"IFP_STRATEGY", "absorption_window_ticks", "30", "Consecutive rolling ticks evaluated for absorption price compression"},
		{"IFP_STRATEGY", "depth_imbalance_ratio", "2.5", "Top-5 Market Depth Bid/Ask volume skew ratio threshold"},
		{"IFP_STRATEGY", "block_retail_multiplier", "10.0", "Block trade multiplier over 50-tick retail baseline order size"},
		{"IFP_STRATEGY", "min_block_turnover_inr", "5000000", "Minimum block trade turnover in INR (e.g. ₹50,00,000)"},
		{"IFP_STRATEGY", "atm_strike_range", "5", "Options strike neighborhood depth (+/- strikes around ATM, e.g. 5)"},
		{"IFP_STRATEGY", "option_sell_pcr_bullish", "1.25", "Bullish Put writing dominance threshold for Option Selling (PCR >= 1.25)"},
		{"IFP_STRATEGY", "option_sell_pcr_bearish", "0.75", "Bearish Call writing dominance threshold for Option Selling (PCR <= 0.75)"},

		// Pro Quant Regime-Filtered Strategy Suite
		{"PRO_QUANT_STRATEGY", "pq_enabled", "true", "Enable Pro Quant strategy engine"},
		{"PRO_QUANT_STRATEGY", "pq_intraday_paper_mode", "true", "Run Pro Quant Intraday in Paper Mode (false = Live Zerodha)"},
		{"PRO_QUANT_STRATEGY", "pq_positional_paper_mode", "true", "Run Pro Quant Positional CNC in Paper Mode (false = Live Zerodha)"},
		{"PRO_QUANT_STRATEGY", "pq_options_paper_mode", "true", "Run Pro Quant Options Buy/Sell in Paper Mode (false = Live Zerodha)"},
		{"PRO_QUANT_STRATEGY", "pq_max_daily_loss_inr", "5000", "Daily max loss circuit breaker in INR"},
		{"PRO_QUANT_STRATEGY", "pq_max_trades_per_day", "6", "Max trades allowed per day across Pro Quant"},
		{"PRO_QUANT_STRATEGY", "pq_max_consec_losses", "3", "Stop trading for day after N consecutive losses"},
		{"PRO_QUANT_STRATEGY", "pq_universe_source", "FO_TOP_LIQUID", "Stock selection universe (FO_TOP_LIQUID, NIFTY50, MANUAL_WATCHLIST)"},
		{"PRO_QUANT_STRATEGY", "pq_min_volume_mult", "1.5", "Minimum volume spike multiplier vs 20-bar average"},
		{"PRO_QUANT_STRATEGY", "pq_min_delivery_pct", "50.0", "Minimum NSE delivery percentage for swing/cash selection"},
		{"PRO_QUANT_STRATEGY", "pq_max_spread_pct", "0.15", "Max bid-ask spread (%) allowed before rejecting entry"},
		{"PRO_QUANT_STRATEGY", "pq_timeframe", "15m", "Primary candle timeframe for regime & pullback evaluation"},
		{"PRO_QUANT_STRATEGY", "pq_adx_period", "14", "ADX lookback period"},
		{"PRO_QUANT_STRATEGY", "pq_adx_trend_min", "25.0", "Minimum ADX required to enter Trend Mode"},
		{"PRO_QUANT_STRATEGY", "pq_adx_range_max", "20.0", "Maximum ADX for Range-Bound Option Selling Mode"},
		{"PRO_QUANT_STRATEGY", "pq_ema_fast", "9", "Fast EMA period for pullback entries"},
		{"PRO_QUANT_STRATEGY", "pq_ema_slow", "21", "Slow EMA period for trend alignment"},
		{"PRO_QUANT_STRATEGY", "pq_require_vwap_align", "true", "Require Price > VWAP for Long and < VWAP for Short"},
		{"PRO_QUANT_STRATEGY", "pq_entry_start", "09:45:00", "Earliest entry time (IST)"},
		{"PRO_QUANT_STRATEGY", "pq_entry_end", "13:30:00", "Latest new entry cutoff time (IST)"},
		{"PRO_QUANT_STRATEGY", "pq_squareoff_time", "15:15:00", "Intraday auto square-off time (IST)"},
		{"PRO_QUANT_STRATEGY", "pq_atr_period", "14", "ATR period for SL and Target calculation"},
		{"PRO_QUANT_STRATEGY", "pq_sl_atr_mult", "1.2", "Stop-Loss distance in ATR multiples"},
		{"PRO_QUANT_STRATEGY", "pq_target_atr_mult", "2.4", "Target distance in ATR multiples"},
		{"PRO_QUANT_STRATEGY", "pq_enable_trailing_sl", "true", "Enable High-Water Mark multi-stage trailing SL"},
		{"PRO_QUANT_STRATEGY", "pq_risk_per_trade_pct", "1.0", "Account capital risk per trade (%)"},
		{"PRO_QUANT_STRATEGY", "pq_opt_buy_enabled", "true", "Enable Sniper Option Buying in strong Trend Mode"},
		{"PRO_QUANT_STRATEGY", "pq_opt_buy_strike_mode", "ATM", "Option buying strike selection (ATM or 1_ITM)"},
		{"PRO_QUANT_STRATEGY", "pq_opt_buy_sl_pct", "32.0", "Hard Option Buying Stop-Loss (% of premium)"},
		{"PRO_QUANT_STRATEGY", "pq_opt_sell_enabled", "true", "Enable Range-Bound Option Selling in Chop Mode"},
		{"PRO_QUANT_STRATEGY", "pq_opt_sell_delta", "0.18", "Target delta for OTM Short Strangle / Condor"},
		{"PRO_QUANT_STRATEGY", "pq_opt_sell_leg_sl_pct", "25.0", "Hard per-leg Stop-Loss (%) for Option Selling"},
		{"PRO_QUANT_STRATEGY", "pq_opt_vix_max_buy", "20.0", "Max India VIX allowed for naked option buying"},
		{"PRO_QUANT_STRATEGY", "pq_opt_exit_time", "15:10:00", "Options hard exit time (IST)"},
		{"PRO_QUANT_STRATEGY", "pq_max_tick_age_sec", "10", "Stale tick protection: max age in seconds before blocking entries"},
		{"PRO_QUANT_STRATEGY", "pq_historical_catchup_enabled", "true", "Auto-fetch missing candles from Zerodha API on gap/restart"},
		{"PRO_QUANT_STRATEGY", "pq_sl_fallback_pct", "1.5", "Fallback SL (%) if broker SL order recovery finds no active SL"},
	}

	for _, row := range defaultSysConfigs {
		_, _ = d.conn.Exec(`
			INSERT INTO app_system_configs (category, config_key, config_value, description)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (category, config_key) DO UPDATE SET
				description = EXCLUDED.description
		`, row.Category, row.Key, row.Value, row.Description)
	}

	// Legacy migration block removed: allow decimal values (< 1.0, e.g. 0.001%, 0.1%) configured by user.

	// Seed default sector definitions if table is empty
	var sectorCount int
	err := d.conn.QueryRow("SELECT COUNT(*) FROM sector_definitions").Scan(&sectorCount)
	if err == nil && sectorCount == 0 {
		defaultSectors := []struct {
			Name, Symbols string
		}{
			{"BANK", "HDFCBANK,ICICIBANK,KOTAKBANK,SBIN,AXISBANK,INDUSINDBK,AUBANK,FEDERALBNK,PNB,BANKBARODA"},
			{"IT", "TCS,INFY,WIPRO,HCLTECH,TECHM,LTIM,COFORGE,MPHASIS,PERSISTENT"},
			{"AUTO", "MARUTI,TATAMOTORS,M&M,BAJAJ-AUTO,HEROMOTOCO,TVSMOTOR,EICHERMOT,ASHOKLEY,BALKRISIND"},
			{"PHARMA", "SUNPHARMA,CIPLA,DRREDDY,DIVISLAB,LUPIN,AUROPHARMA,BIOCON,TORNTPHARM,IPCALAB"},
			{"METAL", "TATASTEEL,JINDALSTEL,HINDALCO,JSWSTEEL,SAIL,NATIONALUM,NMDC,VEDL"},
			{"FMCG", "HINDUNILVR,ITC,NESTLEIND,BRITANNIA,TATACONSUM,DABUR,MARICO,GODREJCP,COLPAL"},
			{"ENERGY", "RELIANCE,ONGC,NTPC,POWERGRID,BPCL,IOC,GAIL,ADANIENT,ADANIPORTS"},
			{"REALTY", "DLF,GODREJPROP,OBEROIRLTY"},
			{"MEDIA", "ZEEL,SUNTV,PVRINOX"},
		}
		for _, s := range defaultSectors {
			_, _ = d.conn.Exec(`
				INSERT INTO sector_definitions (sector_name, symbols, is_active)
				VALUES ($1, $2, true)
				ON CONFLICT (sector_name) DO NOTHING
			`, s.Name, s.Symbols)
		}
	}

	// Auto Data Pruning: Retain only necessary active data (14-day window for scanner & 1m candles)
	_, _ = d.conn.Exec("DELETE FROM quant_scanner_results WHERE scan_date < CURRENT_DATE - INTERVAL '14 days'")
	_, _ = d.conn.Exec("DELETE FROM candles_1m WHERE time < NOW() - INTERVAL '14 days'")
	_, _ = d.conn.Exec("DELETE FROM trades WHERE quantity <= 0")
	_ = d.CleanupDuplicateLiveTrades(context.Background())

	return nil
}

// Close closes database connection
func (d *Database) Close() error {
	return d.conn.Close()
}

// Exec executes a statement
func (d *Database) Exec(query string, args ...interface{}) (sql.Result, error) {
	return d.conn.Exec(query, args...)
}

// Query executes a query
func (d *Database) Query(query string, args ...interface{}) (*sql.Rows, error) {
	return d.conn.Query(query, args...)
}

// QueryContext executes a query with context
func (d *Database) QueryContext(ctx context.Context, query string, args ...interface{}) (*sql.Rows, error) {
	return d.conn.QueryContext(ctx, query, args...)
}

// QueryRow executes a query returning single row
func (d *Database) QueryRow(query string, args ...interface{}) *sql.Row {
	return d.conn.QueryRow(query, args...)
}

// WithContext returns context-aware connection
func (d *Database) WithContext(ctx context.Context) *sql.DB {
	return d.conn
}

// GetWatchlistFallback retrieves watchlist symbols and active tokens from cache
func (d *Database) GetWatchlistFallback(ctx context.Context) (map[string]int64, error) {
	wlCopy := make(map[string]int64)
	var cacheVal string
	err := d.conn.QueryRowContext(ctx,
		"SELECT value FROM metadata_cache WHERE key = 'fo:stocks'",
	).Scan(&cacheVal)
	if err != nil {
		return nil, err
	}

	var stocksMap map[string]int64
	if err := json.Unmarshal([]byte(cacheVal), &stocksMap); err != nil {
		return nil, err
	}

	// Get tokens that have candle data in the last 24 hours
	rows, err := d.conn.QueryContext(ctx,
		"SELECT DISTINCT token FROM candles_5m WHERE time >= NOW() - INTERVAL '24 hours'",
	)
	if err == nil {
		activeTokens := make(map[int64]bool)
		for rows.Next() {
			var tok int64
			if rows.Scan(&tok) == nil {
				activeTokens[tok] = true
			}
		}
		rows.Close()

		for sym, tok := range stocksMap {
			if activeTokens[tok] {
				wlCopy[sym] = tok
			}
		}
	}

	// Also add symbols from trades table
	tRows, err := d.conn.QueryContext(ctx,
		"SELECT DISTINCT symbol FROM trades",
	)
	if err == nil {
		for tRows.Next() {
			var sym string
			if tRows.Scan(&sym) == nil {
				if tok, exists := stocksMap[sym]; exists {
					wlCopy[sym] = tok
				}
			}
		}
		tRows.Close()
	}

	return wlCopy, nil
}

// GetTradingMetrics returns count, total pnl and tx value of equity trades for the current day (Kolkata timezone, excluding options)
func (d *Database) GetTradingMetrics(ctx context.Context) (int, float64, float64, error) {
	var totalTrades int
	var totalPnL float64
	var totalTxValue float64

	var err error
	now := time.Now().In(ISTLocation)
	startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, ISTLocation)

	err = d.conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM trades WHERE created_at >= $1 AND COALESCE(strategy, '') != 'OPTIONS_SUPERTREND'", startOfDay).Scan(&totalTrades)
	if err != nil {
		return 0, 0, 0, err
	}
	err = d.conn.QueryRowContext(ctx, "SELECT COALESCE(SUM(pnl), 0) FROM trades WHERE created_at >= $1 AND COALESCE(strategy, '') != 'OPTIONS_SUPERTREND'", startOfDay).Scan(&totalPnL)
	if err != nil {
		return 0, 0, 0, err
	}
	err = d.conn.QueryRowContext(ctx, "SELECT COALESCE(SUM(entry_price * quantity), 0) FROM trades WHERE created_at >= $1 AND COALESCE(strategy, '') != 'OPTIONS_SUPERTREND'", startOfDay).Scan(&totalTxValue)
	if err != nil {
		return 0, 0, 0, err
	}

	return totalTrades, totalPnL, totalTxValue, nil
}

// GetOptionsTradingMetrics returns count and total pnl of options trades for the current day
func (d *Database) GetOptionsTradingMetrics(ctx context.Context) (int, float64, error) {
	var totalTrades int
	var totalPnL float64

	now := time.Now().In(ISTLocation)
	startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, ISTLocation)

	err := d.conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM trades WHERE created_at >= $1 AND COALESCE(strategy, '') = 'OPTIONS_SUPERTREND'", startOfDay).Scan(&totalTrades)
	if err != nil {
		return 0, 0, err
	}
	err = d.conn.QueryRowContext(ctx, "SELECT COALESCE(SUM(pnl), 0) FROM trades WHERE created_at >= $1 AND COALESCE(strategy, '') = 'OPTIONS_SUPERTREND'", startOfDay).Scan(&totalPnL)
	if err != nil {
		return 0, 0, err
	}

	return totalTrades, totalPnL, nil
}

// GetLatestMarketBreadth gets last market breadth logs
func (d *Database) GetLatestMarketBreadth(ctx context.Context) (int, int, int, string, error) {
	var advances, declines, neutrals int
	var globalBias string
	err := d.conn.QueryRowContext(ctx,
		"SELECT advances, declines, neutrals, global_bias FROM market_breadth_logs ORDER BY time DESC LIMIT 1",
	).Scan(&advances, &declines, &neutrals, &globalBias)
	return advances, declines, neutrals, globalBias, err
}

// SaveMarketBreadthLog stores a breadth indicator snapshot
func (d *Database) SaveMarketBreadthLog(ctx context.Context, t time.Time, advances, declines, neutrals int, globalBias string, details string) error {
	_, err := d.conn.ExecContext(ctx, `
		INSERT INTO market_breadth_logs (time, advances, declines, neutrals, global_bias, details)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, t, advances, declines, neutrals, globalBias, details)
	return err
}

// InvalidateTokenCache clears the in-memory symbol token cache
func (d *Database) InvalidateTokenCache() {
	d.tokenCache.Range(func(key, value any) bool {
		d.tokenCache.Delete(key)
		return true
	})
}

// ResolveSymbolToken looks up token by symbol from metadata_cache across all registered registries
func (d *Database) ResolveSymbolToken(ctx context.Context, symbol string) (int64, error) {
	normSym := strings.ToUpper(strings.TrimSpace(symbol))
	if normSym == "" {
		return 0, fmt.Errorf("empty symbol")
	}

	if val, ok := d.tokenCache.Load(normSym); ok {
		if t, ok := val.(int64); ok && t > 0 {
			return t, nil
		}
	}

	var token sql.NullInt64
	err := d.conn.QueryRowContext(ctx, `
		SELECT COALESCE(
			(SELECT (value::jsonb->>$1)::bigint FROM metadata_cache WHERE key = 'fo:stocks' AND value::jsonb ? $1),
			(SELECT (value::jsonb->>$1)::bigint FROM metadata_cache WHERE key = 'nse:all_stocks' AND value::jsonb ? $1),
			(SELECT (value::jsonb->>$1)::bigint FROM metadata_cache WHERE key = 'nifty50:constituents' AND value::jsonb ? $1),
			(SELECT (value::jsonb->>$1)::bigint FROM metadata_cache WHERE key = 'nifty500_fo:stocks' AND value::jsonb ? $1)
		)
	`, normSym).Scan(&token)
	if err != nil {
		return 0, err
	}
	if !token.Valid || token.Int64 <= 0 {
		return 0, sql.ErrNoRows
	}

	d.tokenCache.Store(normSym, token.Int64)
	return token.Int64, nil
}

// CandleRecord matches basic candle format for frontend consumption
type CandleRecord struct {
	Time   time.Time
	Open   float64
	High   float64
	Low    float64
	Close  float64
	Volume int64
}

// normalizeCandleTime normalizes timezones between seeded UTC-named times and live UTC times.
func normalizeCandleTime(t time.Time) time.Time {
	return NormalizeToIST(t)
}

var candleMarketCloseHHMM atomic.Int32

func init() {
	candleMarketCloseHHMM.Store(1545)
}

// SetCandleMarketCloseTime updates the configurable market candle cutoff time (HH:MM or HH:MM:SS, default 15:45:00).
func SetCandleMarketCloseTime(hhmmss string) {
	sec := ParseTimeToSeconds(strings.TrimSpace(hhmmss))
	if sec <= 0 {
		return
	}
	h := sec / 3600
	m := (sec % 3600) / 60
	hhmm := int32(h*100 + m)
	if hhmm >= 915 && hhmm <= 2359 {
		candleMarketCloseHHMM.Store(hhmm)
	}
}

// GetCandleMarketCloseHHMM returns the configured market candle cutoff in HHMM integer format (default 1545).
func GetCandleMarketCloseHHMM() int {
	v := int(candleMarketCloseHHMM.Load())
	if v < 915 {
		return 1545
	}
	return v
}

// IsMarketHoursCandle returns true if the candle timestamp (in IST) is strictly within configured trading hours [09:15, closeHHMM)
func IsMarketHoursCandle(t time.Time) bool {
	tIST := normalizeCandleTime(t).In(ISTLocation)
	h, m := tIST.Hour(), tIST.Minute()
	timeNum := h*100 + m

	// Strictly ignore any candle before 09:15 AM (< 0915) and at/after configured candle close (default 15:45 IST)
	return timeNum >= 915 && timeNum < GetCandleMarketCloseHHMM()
}

// GetCandlesForDay gets candles for a token since start of day
func (d *Database) GetCandlesForDay(ctx context.Context, token int64, todayStart time.Time) ([]CandleRecord, error) {
	tLoc := todayStart.In(ISTLocation)
	startOfDay := time.Date(tLoc.Year(), tLoc.Month(), tLoc.Day(), 0, 0, 0, 0, ISTLocation).UTC()
	endOfDay := startOfDay.Add(24 * time.Hour)

	rows, err := d.conn.QueryContext(ctx,
		"SELECT time, open, high, low, close, volume FROM candles_5m WHERE token = $1 AND time >= $2 AND time < $3",
		token, startOfDay, endOfDay,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	// Use map to de-duplicate by normalized local time
	candleMap := make(map[int64]CandleRecord)
	for rows.Next() {
		var t time.Time
		var o, h, l, c float64
		var v int64
		if err := rows.Scan(&t, &o, &h, &l, &c, &v); err != nil {
			continue
		}
		if !IsMarketHoursCandle(t) {
			continue
		}
		normTime := normalizeCandleTime(t)
		normUnix := normTime.Unix()

		if existing, exists := candleMap[normUnix]; !exists || v >= existing.Volume {
			candleMap[normUnix] = CandleRecord{
				Time:   normTime,
				Open:   o,
				High:   h,
				Low:    l,
				Close:  c,
				Volume: v,
			}
		}
	}

	list := make([]CandleRecord, 0, len(candleMap))
	for _, c := range candleMap {
		list = append(list, c)
	}

	// Sort chronologically by normalized time
	sort.Slice(list, func(i, j int) bool {
		return list[i].Time.Before(list[j].Time)
	})

	return list, nil
}

// GetCandlesForDayFromTable gets candles for a token from a specified table (e.g. candles_1m, candles_5m) since start of day
func (d *Database) GetCandlesForDayFromTable(ctx context.Context, tableName string, token int64, todayStart time.Time) ([]CandleRecord, error) {
	if tableName != "candles_1m" && tableName != "candles_5m" {
		tableName = "candles_5m"
	}
	tLoc := todayStart.In(ISTLocation)
	startOfDay := time.Date(tLoc.Year(), tLoc.Month(), tLoc.Day(), 0, 0, 0, 0, ISTLocation).UTC()
	endOfDay := startOfDay.Add(24 * time.Hour)

	query := fmt.Sprintf("SELECT time, open, high, low, close, volume FROM %s WHERE token = $1 AND time >= $2 AND time < $3", tableName)
	rows, err := d.conn.QueryContext(ctx, query, token, startOfDay, endOfDay)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	// Use map to de-duplicate by normalized local time
	candleMap := make(map[int64]CandleRecord)
	for rows.Next() {
		var t time.Time
		var o, h, l, c float64
		var v int64
		if err := rows.Scan(&t, &o, &h, &l, &c, &v); err != nil {
			continue
		}
		if !IsMarketHoursCandle(t) {
			continue
		}
		normTime := normalizeCandleTime(t)
		normUnix := normTime.Unix()

		if existing, exists := candleMap[normUnix]; !exists || v >= existing.Volume {
			candleMap[normUnix] = CandleRecord{
				Time:   normTime,
				Open:   o,
				High:   h,
				Low:    l,
				Close:  c,
				Volume: v,
			}
		}
	}

	list := make([]CandleRecord, 0, len(candleMap))
	for _, c := range candleMap {
		list = append(list, c)
	}

	// Sort chronologically by normalized time
	sort.Slice(list, func(i, j int) bool {
		return list[i].Time.Before(list[j].Time)
	})

	return list, nil
}

// GetHistoricalCandlesBeforeDate gets up to maxCount candles for a token strictly prior to dayStart (ordered chronologically ASC)
func (d *Database) GetHistoricalCandlesBeforeDate(ctx context.Context, token int64, dayStart time.Time, maxCount int) ([]CandleRecord, error) {
	return d.GetHistoricalCandlesBeforeDateWithTable(ctx, "candles_5m", token, dayStart, maxCount)
}

// GetHistoricalCandlesBeforeDateWithTable gets prior candles from a specified table (e.g. candles_1m or candles_5m)
func (d *Database) GetHistoricalCandlesBeforeDateWithTable(ctx context.Context, tableName string, token int64, dayStart time.Time, maxCount int) ([]CandleRecord, error) {
	if tableName != "candles_1m" && tableName != "candles_5m" {
		tableName = "candles_5m"
	}
	query := fmt.Sprintf("SELECT time, open, high, low, close, volume FROM %s WHERE token = $1 AND time < $2 ORDER BY time DESC LIMIT $3", tableName)
	rows, err := d.conn.QueryContext(ctx, query, token, dayStart, maxCount)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var candles []CandleRecord
	for rows.Next() {
		var t time.Time
		var o, h, l, c float64
		var v int64
		if err := rows.Scan(&t, &o, &h, &l, &c, &v); err != nil {
			continue
		}
		if !IsMarketHoursCandle(t) {
			continue
		}
		normTime := normalizeCandleTime(t)
		candles = append(candles, CandleRecord{
			Time:   normTime,
			Open:   o,
			High:   h,
			Low:    l,
			Close:  c,
			Volume: v,
		})
	}

	// Reverse to chronological order (oldest first)
	for i, j := 0, len(candles)-1; i < j; i, j = i+1, j-1 {
		candles[i], candles[j] = candles[j], candles[i]
	}

	return candles, nil
}

// GetCandlesForDate gets candles for a token for a specific 24-hour day window from candles_5m
func (d *Database) GetCandlesForDate(ctx context.Context, token int64, dayStart time.Time) ([]CandleRecord, error) {
	return d.GetCandlesForDateWithTable(ctx, "candles_5m", token, dayStart)
}

// GetCandlesForDateWithTable gets candles for a token for a specific 24-hour day window from the given table (candles_1m or candles_5m)
func (d *Database) GetCandlesForDateWithTable(ctx context.Context, tableName string, token int64, dayStart time.Time) ([]CandleRecord, error) {
	if tableName != "candles_1m" && tableName != "candles_5m" {
		tableName = "candles_5m"
	}
	query := fmt.Sprintf("SELECT time, open, high, low, close, volume FROM %s WHERE token = $1 AND time >= $2 AND time < $2 + INTERVAL '24 hours'", tableName)
	rows, err := d.conn.QueryContext(ctx, query, token, dayStart)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	// Use map to de-duplicate by normalized local time
	candleMap := make(map[int64]CandleRecord)
	for rows.Next() {
		var t time.Time
		var o, h, l, c float64
		var v int64
		if err := rows.Scan(&t, &o, &h, &l, &c, &v); err != nil {
			continue
		}
		if !IsMarketHoursCandle(t) {
			continue
		}
		normTime := normalizeCandleTime(t)
		normUnix := normTime.Unix()

		if existing, exists := candleMap[normUnix]; !exists || v >= existing.Volume {
			candleMap[normUnix] = CandleRecord{
				Time:   normTime,
				Open:   o,
				High:   h,
				Low:    l,
				Close:  c,
				Volume: v,
			}
		}
	}

	list := make([]CandleRecord, 0, len(candleMap))
	for _, c := range candleMap {
		list = append(list, c)
	}

	// Sort chronologically by normalized time
	sort.Slice(list, func(i, j int) bool {
		return list[i].Time.Before(list[j].Time)
	})

	return list, nil
}

// TradeExecRecord matches executions today for markings on chart
type TradeExecRecord struct {
	Time            time.Time
	TransactionType string
	Price           float64
	Quantity        int
}

// GetTradesForSymbolToday gets complete orders for a symbol today
func (d *Database) GetTradesForSymbolToday(ctx context.Context, symbol string, todayStart time.Time) ([]TradeExecRecord, error) {
	rows, err := d.conn.QueryContext(ctx,
		"SELECT placed_at, transaction_type, COALESCE(average_price, 0.0), COALESCE(quantity, 0) FROM orders WHERE symbol = $1 AND status = 'COMPLETE' AND placed_at >= $2 ORDER BY placed_at ASC",
		symbol, todayStart,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []TradeExecRecord
	for rows.Next() {
		var t time.Time
		var trType string
		var price float64
		var qty int
		if err := rows.Scan(&t, &trType, &price, &qty); err != nil {
			continue
		}
		list = append(list, TradeExecRecord{
			Time:            t,
			TransactionType: trType,
			Price:           price,
			Quantity:        qty,
		})
	}
	return list, nil
}

// TradeHistoryRecord represents completed trades history
type TradeHistoryRecord struct {
	ID              int       `json:"id"`
	Symbol          string    `json:"symbol"`
	EntryPrice      float64   `json:"entry_price"`
	ExitPrice       float64   `json:"exit_price"`
	Quantity        int       `json:"quantity"`
	PnL             float64   `json:"pnl"`
	Charges         float64   `json:"charges"`
	GrossPnL        float64   `json:"gross_pnl"`
	NetPnL          float64   `json:"net_pnl"`
	Side            string    `json:"side"`
	TimeHeldMinutes int       `json:"time_held_minutes"`
	EntryTime       time.Time `json:"entry_time"`
	ExitTime        time.Time `json:"exit_time"`
	CreatedAt       time.Time `json:"created_at"`
	Strategy        string    `json:"strategy"`
	Status          string    `json:"status"`
	ExpiryDate      string    `json:"expiry_date"`
}

// GetAllTradesHistory loads all trades from database
func (d *Database) GetAllTradesHistory(ctx context.Context) ([]TradeHistoryRecord, error) {
	rows, err := d.conn.QueryContext(ctx,
		"SELECT id, symbol, entry_price, exit_price, quantity, pnl, COALESCE(charges, 0.0), COALESCE(gross_pnl, pnl), COALESCE(net_pnl, pnl - COALESCE(charges, 0.0)), side, COALESCE(time_held_minutes, 0), COALESCE(entry_time, created_at), exit_time, created_at, COALESCE(strategy, 'LOW_VOLUME'), COALESCE(status, 'CLOSED'), COALESCE(expiry_date::text, '') FROM trades ORDER BY created_at DESC",
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []TradeHistoryRecord
	for rows.Next() {
		var tr TradeHistoryRecord
		var exitPrice sql.NullFloat64
		var exitTime sql.NullTime
		err := rows.Scan(
			&tr.ID,
			&tr.Symbol,
			&tr.EntryPrice,
			&exitPrice,
			&tr.Quantity,
			&tr.PnL,
			&tr.Charges,
			&tr.GrossPnL,
			&tr.NetPnL,
			&tr.Side,
			&tr.TimeHeldMinutes,
			&tr.EntryTime,
			&exitTime,
			&tr.CreatedAt,
			&tr.Strategy,
			&tr.Status,
			&tr.ExpiryDate,
		)
		if err != nil {
			continue
		}
		if exitPrice.Valid {
			tr.ExitPrice = exitPrice.Float64
		} else {
			tr.ExitPrice = tr.EntryPrice
		}
		if exitTime.Valid {
			tr.ExitTime = NormalizeToIST(exitTime.Time)
		}
		tr.EntryTime = NormalizeToIST(tr.EntryTime)
		tr.CreatedAt = NormalizeToIST(tr.CreatedAt)
		list = append(list, tr)
	}
	return list, nil
}

// GetLastCandleTimeBefore finds the most recent candle time prior to today
func (d *Database) GetLastCandleTimeBefore(ctx context.Context, token int64, before time.Time) (time.Time, error) {
	var lastTime time.Time
	err := d.conn.QueryRowContext(ctx, `
		SELECT MAX(time) FROM candles_5m WHERE token = $1 AND time < $2
	`, token, before).Scan(&lastTime)
	if err != nil || lastTime.IsZero() {
		_ = d.conn.QueryRowContext(ctx, `
			SELECT MAX(time) FROM candles_1m WHERE token = $1 AND time < $2
		`, token, before).Scan(&lastTime)
	}
	if err != nil || lastTime.IsZero() {
		_ = d.conn.QueryRowContext(ctx, `
			SELECT MAX(time) FROM candles_1d WHERE token = $1 AND time < $2
		`, token, before).Scan(&lastTime)
	}
	return lastTime, err
}

// GetPreviousDayHighLow gets high/low for a token on a range
func (d *Database) GetPreviousDayHighLow(ctx context.Context, token int64, prevDayStart, prevDayEnd time.Time) (float64, float64, error) {
	var high, low float64
	err := d.conn.QueryRowContext(ctx, `
		SELECT COALESCE(MAX(high), 0), COALESCE(MIN(low), 0) FROM candles_5m
		WHERE token = $1 AND time >= $2 AND time <= $3
	`, token, prevDayStart, prevDayEnd).Scan(&high, &low)
	if err != nil || high == 0 || low == 0 {
		_ = d.conn.QueryRowContext(ctx, `
			SELECT COALESCE(MAX(high), 0), COALESCE(MIN(low), 0) FROM candles_1m
			WHERE token = $1 AND time >= $2 AND time <= $3
		`, token, prevDayStart, prevDayEnd).Scan(&high, &low)
	}
	if err != nil || high == 0 || low == 0 {
		_ = d.conn.QueryRowContext(ctx, `
			SELECT COALESCE(MAX(high), 0), COALESCE(MIN(low), 0) FROM candles_1d
			WHERE token = $1 AND time >= $2 AND time <= $3
		`, token, prevDayStart, prevDayEnd).Scan(&high, &low)
	}
	return high, low, err
}

// GetPreviousDayOHLC gets high, low, and close for a token on a range
func (d *Database) GetPreviousDayOHLC(ctx context.Context, token int64, prevDayStart, prevDayEnd time.Time) (float64, float64, float64, error) {
	var high, low, closeVal float64
	err := d.conn.QueryRowContext(ctx, `
		SELECT 
			COALESCE(MAX(high), 0), 
			COALESCE(MIN(low), 0),
			COALESCE((SELECT close FROM candles_5m WHERE token = $1 AND time >= $2 AND time <= $3 ORDER BY time DESC LIMIT 1), 0)
		FROM candles_5m
		WHERE token = $1 AND time >= $2 AND time <= $3
	`, token, prevDayStart, prevDayEnd).Scan(&high, &low, &closeVal)
	if err != nil || high == 0 || low == 0 {
		_ = d.conn.QueryRowContext(ctx, `
			SELECT 
				COALESCE(MAX(high), 0), 
				COALESCE(MIN(low), 0),
				COALESCE((SELECT close FROM candles_1m WHERE token = $1 AND time >= $2 AND time <= $3 ORDER BY time DESC LIMIT 1), 0)
			FROM candles_1m
			WHERE token = $1 AND time >= $2 AND time <= $3
		`, token, prevDayStart, prevDayEnd).Scan(&high, &low, &closeVal)
	}
	if err != nil || high == 0 || low == 0 {
		_ = d.conn.QueryRowContext(ctx, `
			SELECT 
				COALESCE(MAX(high), 0), 
				COALESCE(MIN(low), 0),
				COALESCE((SELECT close FROM candles_1d WHERE token = $1 AND time >= $2 AND time <= $3 ORDER BY time DESC LIMIT 1), 0)
			FROM candles_1d
			WHERE token = $1 AND time >= $2 AND time <= $3
		`, token, prevDayStart, prevDayEnd).Scan(&high, &low, &closeVal)
	}
	return high, low, closeVal, err
}

// GetDailyManualWatchlist fetches manual stock symbols configured for a given date
func (d *Database) GetDailyManualWatchlist(ctx context.Context, date time.Time) ([]string, error) {
	query := `SELECT symbols FROM daily_manual_watchlist WHERE date = $1`
	var symbolsStr string
	err := d.conn.QueryRowContext(ctx, query, date.Format("2006-01-02")).Scan(&symbolsStr)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	// Parse CSV and clean spaces
	var symbols []string
	var current string
	for i := 0; i < len(symbolsStr); i++ {
		c := symbolsStr[i]
		if c == ',' {
			if len(current) > 0 {
				symbols = append(symbols, current)
				current = ""
			}
		} else {
			if c != ' ' && c != '\t' && c != '\r' && c != '\n' {
				current += string(c)
			}
		}
	}
	if len(current) > 0 {
		symbols = append(symbols, current)
	}

	return symbols, nil
}

// SaveDailyManualWatchlist stores or updates the manual stock symbols configured for a given date
func (d *Database) SaveDailyManualWatchlist(ctx context.Context, date time.Time, symbols string) error {
	query := `
		INSERT INTO daily_manual_watchlist (date, symbols, updated_at)
		VALUES ($1, $2, CURRENT_TIMESTAMP)
		ON CONFLICT (date) DO UPDATE
		SET symbols = EXCLUDED.symbols, updated_at = CURRENT_TIMESTAMP
	`
	_, err := d.conn.ExecContext(ctx, query, date.Format("2006-01-02"), symbols)
	return err
}

// DeleteDailyManualWatchlist deletes the manual stock symbols configured for a given date
func (d *Database) DeleteDailyManualWatchlist(ctx context.Context, date time.Time) error {
	query := `DELETE FROM daily_manual_watchlist WHERE date = $1`
	_, err := d.conn.ExecContext(ctx, query, date.Format("2006-01-02"))
	return err
}

// RemoveSymbolFromDailyManualWatchlist removes a specific symbol from daily_manual_watchlist for a date
func (d *Database) RemoveSymbolFromDailyManualWatchlist(ctx context.Context, date time.Time, symbol string) error {
	symbols, err := d.GetDailyManualWatchlist(ctx, date)
	if err != nil || len(symbols) == 0 {
		return err
	}
	var remaining []string
	targetSym := strings.ToUpper(strings.TrimSpace(symbol))
	for _, item := range symbols {
		parts := strings.Split(item, ":")
		itemSym := strings.ToUpper(strings.TrimSpace(parts[0]))
		if itemSym != targetSym {
			remaining = append(remaining, item)
		}
	}
	if len(remaining) == 0 {
		return d.DeleteDailyManualWatchlist(ctx, date)
	}
	return d.SaveDailyManualWatchlist(ctx, date, strings.Join(remaining, ","))
}

// UpdateSymbolInDailyManualWatchlist updates or sets the selector tag for a symbol in daily_manual_watchlist
func (d *Database) UpdateSymbolInDailyManualWatchlist(ctx context.Context, date time.Time, symbol string, newSelector string) error {
	symbols, err := d.GetDailyManualWatchlist(ctx, date)
	if err != nil {
		return err
	}
	targetSym := strings.ToUpper(strings.TrimSpace(symbol))
	found := false
	var updated []string
	for _, item := range symbols {
		parts := strings.Split(item, ":")
		itemSym := strings.ToUpper(strings.TrimSpace(parts[0]))
		if itemSym == targetSym {
			updated = append(updated, fmt.Sprintf("%s:%s", targetSym, newSelector))
			found = true
		} else {
			updated = append(updated, item)
		}
	}
	if !found {
		updated = append(updated, fmt.Sprintf("%s:%s", targetSym, newSelector))
	}
	return d.SaveDailyManualWatchlist(ctx, date, strings.Join(updated, ","))
}

// SaveHistoricalCandles inserts historical candles into the specified database table
func (d *Database) SaveHistoricalCandles(ctx context.Context, token int64, candles []HistoricalData, tableName string) error {
	if tableName == "candles_1d" {
		query1d := `
			INSERT INTO candles_1d (time, token, open, high, low, close, volume, color)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			ON CONFLICT (token, time) DO UPDATE SET
				open = EXCLUDED.open,
				high = EXCLUDED.high,
				low = EXCLUDED.low,
				close = EXCLUDED.close,
				volume = EXCLUDED.volume,
				color = EXCLUDED.color
		`
		tx, err := d.conn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()

		stmt, err := tx.PrepareContext(ctx, query1d)
		if err != nil {
			return err
		}
		defer stmt.Close()

		for _, c := range candles {
			color := "DOJI"
			if c.Close > c.Open {
				color = "GREEN"
			} else if c.Close < c.Open {
				color = "RED"
			}
			localTime := NormalizeToIST(c.Date)
			dayTime := time.Date(localTime.Year(), localTime.Month(), localTime.Day(), 0, 0, 0, 0, ISTLocation)
			_, err = stmt.ExecContext(ctx, dayTime, token, c.Open, c.High, c.Low, c.Close, int64(c.Volume), color)
			if err != nil {
				return err
			}
		}
		return tx.Commit()
	}

	query := `
		INSERT INTO ` + tableName + ` (token, time, open, high, low, close, volume, vwap, bid, ask, tick_count, color)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		ON CONFLICT (token, time) DO UPDATE SET
			open = EXCLUDED.open,
			close = EXCLUDED.close,
			high = EXCLUDED.high,
			low = EXCLUDED.low,
			volume = EXCLUDED.volume,
			vwap = EXCLUDED.vwap,
			color = EXCLUDED.color
	`

	tx, err := d.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.PrepareContext(ctx, query)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, c := range candles {
		// Strictly ignore saving any candle before 09:15 AM and at/after 03:30 PM (15:30) IST
		if !IsMarketHoursCandle(c.Date) {
			continue
		}

		color := "DOJI"
		if c.Close > c.Open {
			color = "GREEN"
		} else if c.Close < c.Open {
			color = "RED"
		}
		vwap := (c.Open + c.High + c.Low + c.Close) / 4.0
		localTime := NormalizeToIST(c.Date)
		utcTime := localTime.UTC()

		// Bid, Ask, TickCount are not provided by historical data, we default them
		_, err = stmt.ExecContext(ctx, token, utcTime, c.Open, c.High, c.Low, c.Close, int64(c.Volume), vwap, c.Low, c.High, 100, color)
		if err != nil {
			return err
		}
	}

	return tx.Commit()
}
