# Zerodha Trading Bot Workspace Memory & Rules

This file provides rules, architectural overview, and coding guidelines for the Zerodha Trading Bot codebase, customized for the Antigravity agent.

## Project Overview
A production-grade Go algorithmic trading bot interfacing with the Zerodha Kite Connect API. It processes real-time market data ticks, aggregates them into 1-minute and 5-minute candles, generates signals using technical indicators (VWAP, ATR, RSI), and executes trades with rigorous pre-trade and post-trade risk management.

### Directory Structure & Layers
- [main.go](main.go): Main entry point and lifecycle orchestrator running 4 concurrent loops.
- [config/settings.go](config/settings.go): Configuration manager loading settings from `.env`.
- [data/](data): Handles WebSocket/mock ticker, instrument master (SecurityMaster), 1-minute and 5-minute candle aggregation, and TimescaleDB storage.
- [strategy/](strategy): Computes technical indicators and generates buy/sell/hold signals.
- [selection/](selection): Handles modular stock selection algorithms and selectors.
- [execution/](execution): Handles order execution, status polling/tracking, and resilient API call retries.
- [risk/](risk): Enforces risk management, tracks open positions, runs pluggable risk-reward calculators, and implements the circuit breaker.
- [monitoring/](monitoring): Structured JSON logging (via Zap) and Prometheus metric exporting.

---

## Coding Guidelines

### 1. Concurrency & Safety
- **State Protection**: Always use `sync.RWMutex` or `sync.Mutex` when accessing shared fields in strategy engines, ticker states, risk managers, or order/position maps. Do not allow race conditions.
- **Mandatory Go Race Detector (`-race`)**: Concurrency safety MUST be validated using the Go race detector (`powershell -ExecutionPolicy Bypass -File .\myaws.ps1 race`). Zero data race warnings or collisions are permitted in production.
- **Context Cancellation**: Ensure all goroutines monitor `ctx.Done()` to exit gracefully upon shutdown.

### 2. Error Handling & Wrapping
- **Wrap Errors**: Wrap errors using the `%w` verb when propagating them up (e.g., `fmt.Errorf("failed to perform action: %w", err)`).
- **Log Errors**: Use the zap logger to log error contexts rather than printing directly to stdout/stderr.

### 3. Database Operations
- **TimescaleDB Compatibility**: The `candles_1m` and `candles_5m` tables are structured for time-series data. Query with time bounds when fetching history to ensure quick execution. Both tables contain a `color` VARCHAR column (`GREEN`, `RED`, or `DOJI`).
- **Resource Cleanup**: Always close `sql.Rows` handles immediately after scanning.
- **On Conflict Handling**: When upserting candles, handle conflicts on `(token, time)` using `ON CONFLICT DO UPDATE`.
- **Decoupled Queries Pattern (Repository)**: All raw database SQL queries MUST be isolated within the `data` package (specifically encapsulated in methods on `data.Database` in [queries.go](data/queries.go)). Domain logic, handlers, schedulers, and executors MUST NOT execute raw query strings directly or manage database connection contexts; instead, they must invoke helper methods on the `*data.Database` (or `*Database` in package `data`) instances.
- **Unified Database Migrations**: All database tables, columns, indexes, and schema modifications MUST be declared and initialized inside the main application schema setup in [data/database.go](data/database.go) to ensure they are created automatically on bot startup. Do NOT rely on standalone scripts or tools (e.g. `pre-selection/main.go`) to initialize their own tables, as this causes failures on remote or fresh instances (such as AWS) when run by the automated scheduler.
- **Mandatory Query Optimization & Anti-N+1 Rules**:
  - **No DML in Sequential Loops**: NEVER execute database queries or DML statements (`INSERT`, `UPDATE`, `UPSERT`) inside a loop over collections/slices. Always batch writes into a single bulk query using PostgreSQL array unnesting (`UNNEST($1::text[], $2::text[], ...)`) or a single transaction (`tx, err := d.conn.BeginTx(...)`).
  - **In-Memory Caching for Hot Paths**: Strategy engines, reconciliation loops (`ReconcileStrategyWatchlists`), tick processing, and API handlers must NEVER query PostgreSQL repeatedly for daily reference data (e.g. `daily_manual_watchlist`, `metadata_cache:fo:stocks`, previous day levels). Always use thread-safe in-memory caching with invalidation hooks on updates.
  - **Hypertable Time-Bounding**: Queries against `candles_1m` and `candles_5m` must always include explicit `time` range bounds and `token` to trigger TimescaleDB chunk pruning, avoiding full table scans.
  - **Sub-100ms Latency Budget**: Every database repository method and calling HTTP endpoint must be optimized to execute in under 100ms (bulk writes under 20ms).


### 4. Logging Standards
- **Structured Fields**: Use Uber's `zap` structured logging. Avoid unstructured logging. Provide context keys (e.g., `zap.String("symbol", s)`, `zap.Error(err)`).

### 5. Environment Configuration Rules
- **Keep Env Files in Sync**: Whenever you add, modify, or delete environment variables in `.env`, you must immediately make matching changes to:
  1. `.env.example` (to keep the template in sync).
  2. `config/settings.go` (to expose the config property in Go).
  3. `docker-compose.yml` (under the `environment` section of the `app` service, to ensure the variable is forwarded into the running Docker container).
- **Keep Documentation and Frontend Dynamic**: When any parameter or environment configuration changes inside `.env`, ensure matching default value updates are propagated to `README.md` (Risk Framework table), and verify that any corresponding frontend files (such as `index.html`) display these configurations dynamically rather than using hardcoded labels.

---

## Developer Commands

- **Build**: `go build -o trading-bot`
- **Run**: `./trading-bot`
- **Dev / Hot reload**: `go run .`
- **Run Tests**: `go test ./...`
- **Run Race Detector**: `powershell -ExecutionPolicy Bypass -File .\myaws.ps1 race` (or `go test -race ./strategy/... ./execution/... ./risk/... ./selection/... ./data/... ./config/... ./scanner/... .` in Linux/Docker environment)
- **Format Code**: `go fmt ./...`
- **Lint Code**: `golangci-lint run ./...`
- **Infrastructure**: `docker-compose up -d`
- **Seeding Historical Data**: `go run scripts/seed/main.go`

### 6. Backtesting & Report Rules
- **Timezone Normalization**: Historical database timestamps may differ between seeded UTC-named times (Hour >= 9) and live UTC times (Hour < 9). Always normalize them accordingly (e.g. converting UTC times to local time using `t.In(loc)` if Hour < 9, or constructing a local time directly if Hour >= 9) to prevent 5.5-hour timezone offsets in backtests and frontend display API endpoints (like `/api/candles`).
- **Volume Normalization**: Live candle data can contain cumulative tick volumes instead of interval volumes. Always check if database volumes are monotonically increasing and normalize them (`current - prev`) before running strategy simulations.
- **Dynamic Report Pathing**: Always write generated reports (e.g., `backtest_report.md`) to the dynamically provided current active conversation's artifact folder instead of any hardcoded conversation ID folders.

### 7. Position & Order Re-attachment (AWS & Startup Recovery)
- **No Emergency Startup Square-offs**: Open MIS positions are never squared off on startup before 3:15 PM. The bot must recover them.
- **State Reconstruction**: Active positions on Zerodha are matched against completed entry orders today to reconstruct local in-memory states (`EntryPrice`, `Side`, `Quantity`, `Strategy`).
- **Stop-Loss Recovery**: Active stop-loss orders (`SL`/`SL-M`) are reconciled on startup: if already active on Zerodha, they are recovered and tracked; if missing, they are recalculated (1.5% default fallback) and placed.
- **Database Position Persistence**: All open positions and their active broker SL order IDs must be synced with the `positions` database table (created with unique indexes on `order_id` in `database.go`) on entry, update, and close.
- **Trigger State Recovery**: On startup, today's completed trades must be scanned from the `trades` database table and loaded into the strategy engines' `triggeredTrades` memory maps to prevent duplicate entries for previously traded symbols after a reboot.
- **API Cache Protection**: Historical candles fetched during morning catch-up API fallbacks are saved in the database `candles_5m` table to protect Kite Connect API limits on subsequent restarts.

### 8. Live Streaming & Subscription Robustness
- **Dynamic Subscription Re-connection Recovery**: The `RobustKiteTicker` must maintain a synchronized internal cache of all active subscriptions (`subscribedTokens`). Upon WebSocket auto-reconnection, the `OnConnect` callback must re-subscribe to the *entire cached list* (initial + dynamic additions) to prevent losing dynamic watchlist or manual additions.
- **Tick-by-Tick Volume Aggregation**: Raw Zerodha WebSocket ticks report cumulative daily volume (`VolumeTraded`). The `CandleAggregator` must track the last seen cumulative volume for each token and compute the tick-by-tick interval volume (`current - prev`). Increment candle volume and VWAP sums using this interval volume to prevent severe volume inflation and VWAP distortion.
- **Catch-up Candle Validation**: When catch-up queries run, calculate the expected number of 5m candles since 09:15 AM IST (capped at 15:30 PM IST). Only bypass the Zerodha `/historical` API fallback if the local DB contains **at least** the expected candle count, ensuring the strategies do not run with incomplete morning data due to connection drops.

### 9. Broker API Decoupling (Pure Domain Model Isolation)
- **Zero Direct SDK Dependencies**: No core logic package (e.g. `execution`, `selection`, `strategy`, `risk`), server file (`handlers.go`), database script (`queries.go`, `database.go`), or entry point file (`main.go`, `scheduler.go`) should directly import `"github.com/zerodha/gokiteconnect/v4"`.
- **Use BrokerClient & Generic Models**: All files must use the `data.BrokerClient` interface and its vendor-agnostic models defined in [data/broker_models.go](data/broker_models.go).
- **Isolate Adaptations**: All vendor-specific calls, parameter structures, and mappings to/from Zerodha SDK models MUST reside strictly inside `data/broker.go` within `ZerodhaBrokerAdapter`.

### 10. Remote Dual-Server Deployment & Connection Rules (AWS & VPS)
- **Zero SCP for Source Code**: Always push local changes to GitHub (`origin/main`) first, then run `git pull` on remote servers. Do not copy source files directly using `scp`.
- **Server Targets & SSH Key Isolation**:
  - **Primary AWS Instance**: `3.7.29.3`, user `ubuntu`, key [`up-trade-vikash.pem`](up-trade-vikash.pem) (Fingerprint: `2048 SHA256:Ogkm0vEgVk1aJ4One3WfKuf4IgxF0ORtqBTQbWV+xRw`), CLI [`.\\myaws.ps1`](myaws.ps1).
  - **Secondary VPS Instance**: `160.250.204.29`, user `root`, key [`vps-vikash.pem`](vps-vikash.pem), CLI [`.\\myvps.ps1`](myvps.ps1).
  - The keys are isolated and non-interchangeable. Both are excluded from git via `.gitignore`.
- **Windows NTFS Permissions Guard (Run Once on Any New Workstation)**:
  On Windows, if SSH keys are cloned or permissions altered, enforce secure NTFS permissions immediately via:
  ```powershell
  icacls .\up-trade-vikash.pem /inheritance:r 2>$null; icacls .\up-trade-vikash.pem /remove:g Everyone "Authenticated Users" Users 2>$null; icacls .\up-trade-vikash.pem /grant:r "$($env:USERNAME):(R)" 2>$null
  icacls .\vps-vikash.pem /inheritance:r 2>$null; icacls .\vps-vikash.pem /remove:g Everyone "Authenticated Users" Users 2>$null; icacls .\vps-vikash.pem /grant:r "$($env:USERNAME):(R)" 2>$null
  ```
- **Mandatory `-n` Stdin Disconnect Guard**: All automated SSH commands from Windows PowerShell or background tasks MUST include the `-n` flag (e.g. `ssh -n -i ...`) to detach standard input, preventing SSH from hanging indefinitely waiting for stdin.
- **Mandatory Dual-Target Deployment**: After every commit and push, the agent MUST deploy changes to BOTH servers:
  1. **Deploy to AWS**: `powershell -ExecutionPolicy Bypass -File .\myaws.ps1 deploy` (or `ssh -n -i .\up-trade-vikash.pem ubuntu@3.7.29.3 "cd /home/ubuntu/zt && git pull && docker compose up -d --build app"`).
  2. **Mandatory Post-Commit Race Condition Guard on AWS**: Verify 100% data race freedom via `powershell -ExecutionPolicy Bypass -File .\myaws.ps1 race`.
  3. **Deploy to VPS**: `powershell -ExecutionPolicy Bypass -File .\myvps.ps1 deploy` (or `ssh -n -i .\vps-vikash.pem root@160.250.204.29 "cd /root/zt && git pull && docker compose up -d --build app"`).
  4. **Health Verifications**:
     - AWS: `powershell -ExecutionPolicy Bypass -File .\myaws.ps1 status`
     - VPS: `powershell -ExecutionPolicy Bypass -File .\myvps.ps1 status`
- **Network Health Script Guard**: Remote network checks in `check-network.sh` MUST use `curl -4 -s https://api.ipify.org` (never plain `ipify.org` which produces 302 HTTP redirects).

### 11. High-Water Mark Multi-Stage Trailing SL & Peak Profit Retention
- **Multi-Stage SL Trailing**: The `RiskManager` evaluates peak high/low (`HighestPrice`) on every incoming tick using Peak Profit Retention (`Peak Profit = max(0, HighestPrice - EntryPrice)` for BUY, and `Peak Profit = max(0, EntryPrice - LowestPrice)` for SELL):
  - Stage 1 (>= 1:1.4 R:R): SL trails to lock 15% of peak profit (Breakeven + fee buffer, risk-free).
  - Stage 2 (>= 1:1.5 R:R): SL trails to lock 35% of peak profit (Locks early gains).
  - Stage 3 (>= 1:1.8 R:R): SL trails to lock 55% of peak profit (Secures majority of profit with healthy breathing room).
  - Stage 4 (>= 1:2.0 R:R / Target 1): Books 60% partial quantity and trails remaining SL to lock 70% of peak profit.
  - Stage 5 (>= 1:2.5 R:R / Trend Runner): SL dynamically trails at max(80% peak profit lock, Peak - 1.0% step offset).
- **Safety Invariants**:
  - Non-inversion ceiling guard: Trailed SL is strictly capped at least 2 ticks below current price (BUY) or 2 ticks above current price (SELL).
  - Monotonic ratchet: Trailed SL never retreats backward.
- **45-Minute Time-Decay Guard**: Positions held > 45 minutes with >= 1:0.2 R:R profit automatically trail SL to lock 25% of peak profit to prevent mid-day decay from eroding profits.
- **Live Broker SL Synchronization**: When `action == "SL_TRAILED"`, `engine.go` updates the broker-side SL order on Zerodha exchange (`replaceBrokerSLOnPartialExit`) with the new trailed trigger price.

### 12. Options Paper Trade Seeding & Multi-Day Date Matching Rules
- **Exact Holding Duration Calculation**: When inserting simulated or backtested option paper trades into the `trades` database table, always calculate and store the exact holding duration in `time_held_minutes` (`int(exitTime.Sub(entryTime).Minutes())`) rather than hardcoding static 45-minute fallbacks.
- **Entry & Exit Date Range Matching**: When filtering trades by date in UI handlers (`fetchOptionsTradesLog`), compute `entryTime = exitTime - (time_held_minutes * 60)` so that overnight trades match both their Entry Date and Exit Date.
- **Timezone Normalization**: When serving trades via `/api/trades/all`, format timestamps using explicit IST time location (`time.Date(..., loc)`) if `Hour >= 9` to prevent +5.5 hour double-offset shifts (e.g. converting 14:05 IST to 19:35 IST).

### 13. SuperTrend Parameter Synchronization & Chart Marker Rules
- **Strict Parameter Propagation Across 5 Files**: Whenever any SuperTrend parameter (e.g. `SUPERTREND_ST1_FACTOR`) or environment variable in `.env` changes:
  1. `.env`: Update target value.
  2. `.env.example`: Update template value immediately.
  3. `config/settings.go`: Update default fallback value in Go struct.
  4. `docker-compose.yml`: Forward the environment variable under `app` service (`- SUPERTREND_ST1_FACTOR=${SUPERTREND_ST1_FACTOR:-4.0}`).
  5. `README.md`: Update Risk Framework documentation table and strategy description.
- **Dynamic Frontend Legends**: No static text labels like `ST1 (10, 4)` in HTML (`index.html`). Chart header legends and series titles must load dynamically from `/api/options/state` (`st1_params`).
- **Single-Candle Reversal Trade Markers**:
  - When a 5-minute candle closes confirming a trend reversal across all 3 SuperTrends, trade execution happens at **candle close confirmation time** (e.g. 14:30:00 IST).
  - Both the Exit of the old position (`EXIT_PROFIT` / `EXIT_SL`) AND the Entry of the new position (`SELL_PE` / `SELL_CE`) MUST be recorded in PostgreSQL with the **exact same `created_at` timestamp** (`14:30:00 IST`).
  - Chart signal markers MUST be built strictly from executed trade records when trades exist in DB to prevent offset duplicate arrows on consecutive candles.

### 14. Database Repository Layer Mandatory IST Normalization Guard
- **Automatic Normalization on DB Write & Read**: All candle SQL persistence methods (`InsertCandle`) and candle query methods (`GetLastNCandles`) in [`data/queries.go`](data/queries.go) MUST pass timestamps through `data.NormalizeToIST(t)` prior to executing SQL statements and prior to returning scanned candle structs to callers. This guarantees that unnormalized UTC/wall-clock timestamp variations can never enter PostgreSQL or pollute UI chart time scales.

### 15. Standardized IST Wall-Clock Time Anchoring (`NormalizeToIST`)
- **Wall-Clock Anchoring**: `data.NormalizeToIST(t)` MUST anchor wall-clock time components (`Year`, `Month`, `Day`, `Hour`, `Minute`, `Second`) directly into `Asia/Kolkata` location using `time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), ISTLocation)`. This prevents double-offset shifts (+5.5 hours) when timestamps scanned from PostgreSQL or Zerodha historical API have explicit UTC timezone attributes.
- **Trade Marker Unix Timestamp Alignment**: In `handlers.go` (`handleOptionsSuperTrends`), trade entry times computed via `NormalizeToIST(tr.CreatedAt).Add(-time.Duration(tr.TimeHeldMinutes)*time.Minute)` and 5m candle timestamps `NormalizeToIST(last.Time)` MUST use identical `flooredUnix = (t.Unix() / 300) * 300` calculations to ensure 100% exact alignment between chart candles and signal markers (`SELL PE`, `SELL CE`, `EXIT`).

### 16. Multi-Day Continuity Chart Scoping & LightweightCharts Marker De-duplication
- **Multi-Day Continuity Scoping**: `/api/options/supertrends?date=YYYY-MM-DD` MUST return **Previous Trading Day + Target Date** (e.g. Friday 31/07 + Monday 03/08, 150 candles) when `date` query parameter is provided. This ensures that the UI chart canvas provides seamless technical indicator continuity across day boundaries while displaying all entry/exit signal markers for both days.
- **Multi-Signal Marker Combination**: In `index.html` (`renderOptionsSuperTrendChart`), when a single candle contains both `EXIT` and `ENTRY` signals (e.g. reversal candles with `"ENTRY_SELL_CE,EXIT_PROFIT"`), they MUST be combined into a single marker object (e.g. `EXIT & SELL CE`) to prevent LightweightCharts from discarding duplicate timestamp markers.
- **Simulation Trade State Synchronization**: In paper trading/backtest scripts (e.g. `scripts/run_options_paper_trades/main.go`), when an initial trade is opened, `posMgr.OnTradeOpened(...)` MUST be invoked to sync in-memory position state. Otherwise, `EvaluateSignal()` will falsely see `activePosition == nil` on subsequent candles, triggering unwanted mid-day trade exits.

### 18. Dynamic In-Memory WebSocket Reconnection Guard
- **Immediate Reconnection on Token Update**: Whenever `SetAccessToken(token)` is invoked (such as when exchanging a request token via UI handler `handleConfigAccessToken`), the ticker manager (`RobustKiteTicker`) MUST close the old WebSocket instance (`oldTicker.Close()`), re-instantiate `ticker.New(apiKey, token)`, and trigger an immediate background reconnection (`Connect(ctx, subscribedTokens)`). Never rely solely on mutating internal string fields without re-establishing the live WebSocket ticker client.

### 19. Zerodha ISO Timestamp & Database Insertion Formatting Guard
- **Explicit Offset Formatting**: Raw ISO timestamp strings returned by the Zerodha historical REST API (`2026-08-04T09:15:00+0530`) MUST be formatted with space separator and colon in offset (`2026-08-04 09:15:00+05:30`) or parsed via `time.Parse` prior to executing raw PostgreSQL SQL insert statements. This guarantees that `psql` CLI and raw database queries parse timezone offsets cleanly without silent row rejection.

### 20. 100% Real Live Zerodha NFO Market Quotes for Option Trading (Paper & Live)
- **Zero Static Price Fallbacks**: All option trade entry prices, exit prices, 50% SL tracking, and P&L calculations MUST fetch real-time Zerodha market quotes (`tb.kiteClient.GetQuote("NFO:" + symbol)`). Hardcoded or static fallback values (`120.0`, `65.0`) MUST NOT be used in paper or live mode.

### 21. Instant Candle Close Execution Sync
- **Immediate Candle Sync at Candle Close**: The options evaluation loop (`runOptionsBotLoop`) MUST sync NIFTY 50 5-minute candles from Zerodha API immediately at candle close (`Second() < 10` on 5m boundaries) so that SuperTrend reversals are evaluated and executed within 5 seconds at the start of the next candle (e.g., at `12:30:05 IST`).

### 22. Dynamic Holding Duration Calculation
- **Exact Duration Persistence**: When persisting closed option trades to the `trades` database table, `time_held_minutes` MUST be calculated dynamically (`int(nowIST.Sub(optPos.CreatedAt).Minutes())`) to ensure exact alignment between Entry Time and Exit Time in UI trade logs.

### 18. Dynamic In-Memory WebSocket Reconnection Guard
- **Immediate Reconnection on Token Update**: Whenever `SetAccessToken(token)` is invoked (such as when exchanging a request token via UI handler `handleConfigAccessToken`), the ticker manager (`RobustKiteTicker`) MUST close the old WebSocket instance (`oldTicker.Close()`), re-instantiate `ticker.New(apiKey, token)`, and trigger an immediate background reconnection (`Connect(ctx, subscribedTokens)`). Never rely solely on mutating internal string fields without re-establishing the live WebSocket ticker client.

### 19. Zerodha ISO Timestamp & Database Insertion Formatting Guard
- **Explicit Offset Formatting**: Raw ISO timestamp strings returned by the Zerodha historical REST API (`2026-08-04T09:15:00+0530`) MUST be formatted with space separator and colon in offset (`2026-08-04 09:15:00+05:30`) or parsed via `time.Parse` prior to executing raw PostgreSQL SQL insert statements. This guarantees that `psql` CLI and raw database queries parse timezone offsets cleanly without silent row rejection.

### 20. 100% Real Live Zerodha NFO Market Quotes for Option Trading (Paper & Live)
- **Zero Static Price Fallbacks**: All option trade entry prices, exit prices, 50% SL tracking, and P&L calculations MUST fetch real-time Zerodha market quotes (`tb.kiteClient.GetQuote("NFO:" + symbol)`). Hardcoded or static fallback values (`120.0`, `65.0`) MUST NOT be used in paper or live mode.

### 21. Instant Candle Close Execution Sync
- **Immediate Candle Sync at Candle Close**: The options evaluation loop (`runOptionsBotLoop`) MUST sync NIFTY 50 5-minute candles from Zerodha API immediately at candle close (`Second() < 10` on 5m boundaries) so that SuperTrend reversals are evaluated and executed within 5 seconds at the start of the next candle (e.g., at `12:30:05 IST`).

### 22. Dynamic Holding Duration Calculation
- **Exact Duration Persistence**: When persisting closed option trades to the `trades` database table, `time_held_minutes` MUST be calculated dynamically (`int(nowIST.Sub(optPos.CreatedAt).Minutes())`) to ensure exact alignment between Entry Time and Exit Time in UI trade logs.

### 23. Mandatory Post-Edit Time & Timezone Empirical Verification Guard
- **Mandatory Centralized Time Utility**: Any code written or modified that handles timestamps, candle times, trade logs, or API responses MUST use `data.NormalizeToIST(t)` or `t.In(data.ISTLocation)`.
- **Mandatory Post-Edit Verification**: After writing or modifying ANY code that reads, writes, formats, or serves time or timestamps (in `handlers.go`, `main.go`, `queries.go`, `database.go`, or `index.html`), the agent MUST run empirical runtime verification (e.g. querying API endpoints via script or inspecting DB rows) to validate that timestamps display 100% accurately in IST (`Asia/Kolkata`) without any 5.5-hour UTC shifts or wall-clock offsets before declaring completion.

### 24. Intraday Expected Move & Option Delta Sensitivity Rules
- **Pure Engine Isolation (`data/expected_move.go`)**: `CalculateExpectedMove` calculates VIX daily expected move ($\text{VIX} / \sqrt{365}$), intraday decay target ($\sqrt{H_{\text{remaining}} / 6.25}$), ATM Straddle market maker bounds ($0.85 \times \text{Straddle}$), and Black-Scholes Delta ($\Delta$) & Theta ($\Theta$) projected option premiums.
- **Strict Real Market & DB Data Sourcing (Zero Static Price Assumptions)**: Spot price, India VIX index, ATM Straddle quotes, and Option LTP MUST be fetched live from Zerodha API (`tb.kiteClient.GetQuote`), or if unquoted, queried from PostgreSQL database table `candles_5m`. Hardcoded or assumed static numbers (`24570.0`, `14.50`, `205.0`, `30.0`) must never be substituted.
- **Isolated Console Tab**: The Expected Move suite resides in its dedicated UI tab pane (`#console-expected-move-content`) under the button **`🎯 Expected Move`**, decoupled from the 5m SuperTrend chart pane.

### 25. Completed Closed Candle Strategy Evaluation Mandate
- **Strict Completed Candle Filtering**: The options SuperTrend strategy evaluation loop (`runOptionsBotLoop`) MUST filter candle datasets to include **ONLY fully completed closed 5-minute candles** (`cTime <= nowFloored - 5m`). Incomplete mid-candles currently forming in real-time MUST be excluded prior to invoking `CalculateTripleSuperTrend` to prevent false mid-candle entries or signals.

### 26. Strict Trade-Only Options Chart Signal Markers
- **Trade Activity Marker Filtering**: SuperTrend option chart signal markers MUST ONLY be rendered on candles where an actual trade entry or exit occurred (or combined single-candle reversal `EXIT & SELL PE/CE`). Raw indicator arrows MUST NOT be rendered on candles where no trade was taken.

### 27. Database PostgreSQL Server Clock Timestamp Recording (`NOW()`)
- **PostgreSQL IST Server Clock**: All trade entry, exit, and position database operations MUST record timestamps using PostgreSQL server clock (`NOW() AT TIME ZONE 'Asia/Kolkata'`).
- **Database Connection Timezone Configuration**: Database initialization (`InitDB` in `data/database.go`) MUST execute `SET timezone = 'Asia/Kolkata';` and `ALTER DATABASE zerodha_trading SET timezone TO 'Asia/Kolkata';`.
- **Docker Compose Timezone Enforcment**: `docker-compose.yml` MUST set `TZ: Asia/Kolkata` and `PGTZ: Asia/Kolkata` under environment for `postgres` service to guarantee that PostgreSQL runs natively in Indian Standard Time (`+05:30`).

### 28. Permanent 1-Day Daily Candle Stock Scanner Architecture
- **Daily Candle Storage (`candles_1d`)**: Stock scanner range lookback calculations (52W High/Low, Monthly High/Low, Weekly High/Low) MUST evaluate 1-day daily candles (`candles_1d` table in PostgreSQL), populated via 252 daily candles fetched from Zerodha REST API (`interval = "day"`), supplemented by `buildTodayLiveDailyCandle` during live market hours and `aggregate5mToDaily` fallback off-hours.
- **Lookback Window History Sufficiency Guard**: `getHighLow(candles, lookback)` MUST verify that `len(candles)` meets minimum history bounds (`>= 200` for ATH/ATL, `>= 150` for 52W High/Low, `>= 15` for Monthly, `>= 4` for Weekly). If history is shorter, `getHighLow` returns `0.0, 0.0` so that short-history stocks (e.g. 15 daily candles) are NEVER falsely flagged as All-Time High or 52-Week High breakouts.

### 29. SuperTrend Current Session Candle Flip & Ignored Candles Rules
- **No Yesterday Trend Carryover**: On a new trading day, `optionsPosMgr.ResetDailyState()` resets `lastTrend = "NEUTRAL"`. Yesterday's candles are used ONLY for indicator line calculation. No trade is taken at 09:15:01 AM market open on carried-over trends.
- **Current Session Candle Close Flip Entry**: Initial trade entry (`OPEN_INITIAL`) requires a completed 5-minute candle of the current session to close confirming an explicit trend flip above/below SuperTrend (`trend != lastTrend`, e.g. at 09:20 AM IST after the 09:15-09:20 candle closes).
- **Equity Ignored Candles Enforcement**: `LV_MIN_CANDLES_TO_IGNORE` (3 candles = 09:30 AM start) and `VB_MIN_CANDLES_TO_IGNORE` (2 candles = 09:25 AM start) are strictly checked before evaluating breakout trades for Low Volume and Vande Bharat equity strategies.

### 30. Vande Bharat Momentum Strategy 4 Core Rules
- **Rule 1 (Confirmation Breakout Setup)**:
  - **Master Candle (09:15 AM IST)**: 1st candle of the day closing above PDH (for BUY) or below PDL (for SELL) with $\ge 2.0\%$ gap from Yesterday's Close, Range $\le \text{MasterMaxPct}$ (default $\le 1.8\%$), and Total Wicks $\le \text{MasterMaxWickPct}$ (default $\le 40\%$).
  - **Candle 2 Confirmation**: The 2nd candle (09:20 AM IST) range must be in $[0.5\%, 1.0\%]$. If Candle 2 breaks Master High (BUY) or Master Low (SELL), Candle 2 becomes the **Confirmation Candle**.
  - **SL Anchor**: Stop-Loss is fixed at **Candle 2 Low - 0.1% buffer** (for BUY) or **Candle 2 High + 0.1% buffer** (for SELL).
  - **Trigger Level**: Trade triggers when live price breaks **Confirmation High** (BUY) or **Confirmation Low** (SELL).
- **Rule 2 (Master Direct Breakout Setup - Inside Candle 2 Fallback)**:
  - If Candle 2 range is in $[0.5\%, 1.0\%]$ but does NOT break Master High (BUY) or Master Low (SELL), Candle 2 serves **only as the SL Anchor**.
  - **SL Anchor**: Stop-Loss is fixed at **Candle 2 Low - 0.1% buffer** (for BUY) or **Candle 2 High + 0.1% buffer** (for SELL).
  - **Trigger Level**: Trade triggers when live price breaks **Master High** (BUY) or **Master Low** (SELL) directly.
- **Rule 3 (Waiting Period & Breakout Candle Execution Guard)**:
  - After Candle 2, the bot waits while price consolidates. Intermediate candles must stay strictly inside Master Low (for BUY) or Master High (for SELL).
  - When a breakout candle breaches the trigger level (Confirmation High/Low or Master High/Low) before `VBTradeEndTime` (default `11:00:00 IST`), trade MUST be initiated in that breakout candle.
  - **Expiration on Close**: If that breakout candle closes without trade execution, the setup **expires immediately** to prevent late entries.
- **Rule 4 (Mirror Symmetry for SELL)**:
  - Master must close below PDL with $\ge 2.0\%$ downward gap, Range $\le 1.8\%$, Wicks $\le 40\%$.
  - Candle 2 range $\in [0.5\%, 1.0\%]$.
  - If Candle 2 breaks Master Low $\rightarrow$ Confirmation Candle (SL at Candle 2 High + 0.1%, trigger at Confirmation Low).
  - If Candle 2 is inside Master $\rightarrow$ SL at Candle 2 High + 0.1%, trigger at Master Low.
  - Same-breakout-candle execution requirement before `11:00:00 IST`. Entry move from PDH/PDL must be $\le 1.8\%$.

### 31. LOW VOLUME Strategy 1st Candle PDH/PDL Qualification Guard
- **BUY Setup Qualified**: Only if the 1st 5m candle of the day (09:15 AM IST) closes **above PDH** (`1st_Candle.Close > PDH`).
- **SELL Setup Qualified**: Only if the 1st 5m candle of the day (09:15 AM IST) closes **below PDL** (`1st_Candle.Close < PDL`).
- **Disqualification**: If the 1st 5m candle closes inside the previous day range (`PDL <= Close <= PDH`), no LOW VOLUME trades trigger for that stock today.
- **Lowest-Volume Setup Candle**: Lowest volume 5m candle since 09:15 AM IST acts as Setup Candle. BUY requires RED setup candle (`Close < Open`), SELL requires GREEN setup candle (`Close > Open`).
- **Execution Window**: Starts strictly after 3 ignored morning 5m candles (`09:30:01 AM IST`).

### 32. Pure Backend API Trade Status & Single Source of Truth Guard
- **Zero Client-Side Time Rules**: Frontend (`index.html`) MUST NOT contain client-side time checks or conditional status overrides (e.g. `if (dExitObj.getHours() === 15 ...)`).
- **Backend Persistence**: All trade status labels (`EOD SQUARE-OFF`, `PROFIT EXIT`, `REVERSAL EXIT`, `50% SL HIT`) MUST be determined by backend execution routines and persisted directly in PostgreSQL (`trades` table).
- **Direct API Display**: The UI renders `tr.status` directly from backend REST API responses (`/api/trades/all`).

### 33. Unbiased Setup-Driven Strategy Execution Guard
- **Setup-Driven Signal Checks**: Vande Bharat and Low Volume strategy breakout checks execute setup-driven signals based strictly on candle pattern confirmation without enforcing global market bias restrictions.

### 34. Centralized Time Module & Single Source of Truth (`data/time_utils.go`)
- **Centralized Time Functions**: All time manipulation, parsing, formatting, IST normalization (`data.NormalizeToIST`, `data.NowIST`, `data.FormatIST`, `data.FormatDate`, `data.GetEffectiveTradingDate`, `data.GetPreviousTradingDay`, `data.GetUpcomingOptionExpiry`), and trading calendar checks (`data.IsTradingDay`, `data.IsMarketOpen`) MUST strictly utilize `data/time_utils.go` on the backend and `window.ISTTime` on the frontend (`index.html`).
- **No Ad-Hoc Time Helpers**: Never create local ad-hoc time parsing functions or timezone conversions in subpackages (`risk`, `strategy`, `execution`, `selection`, etc.). Always import and invoke the centralized `data.*` time helpers.

### 35. High-Performance Algorithm & UI Responsiveness Standards
- **Single Linear Pass ($O(N)$) Technical Indicators**: All series-wide technical indicator computations (SuperTrends, ATR, TR, EMA) MUST be computed in a single forward pass across candles (`CalculateTripleSuperTrendSeries` in `strategy/supertrend_options_engine.go`). Never nest full-history indicator calculations inside loops ($O(N^2)$), as this causes 10–20 second UI stalls on multi-day historical data.
- **LightweightCharts DOM Canvas Instance Reuse**: Never destroy and recreate `createChart` canvas instances in the browser DOM on tab clicks or date changes. Retain persistent chart and series instances, updating series data via `series.setData(...)` and fitting content via `chart.timeScale().fitContent()`.
- **Fast $O(1)$ Key-Value Lookups**: Groupings and trade lookups (e.g. `groupTrades()`) MUST use JavaScript `Map` or hash maps rather than nested linear array searches ($O(N)$ inside loops).
- **Parallel Tab Resource Fetching**: UI tab switching must execute backend API calls in parallel using `Promise.allSettled()` rather than serial blocking `await` chains to guarantee instant sub-second response times.

### 36. Options 20% 5-Minute Candle Close Trailing Stop-Loss & Live NFO Resolution
- **Monotonic 20% Downward Ratchet**: On every 5-minute candle close, candidate Trailed SL is calculated as $\text{CurrentPremium} \times (1 + \text{OPTIONS\_TRAIL\_SL\_PCT}/100)$ (default 20% buffer above current premium). The SL tightens ($\text{New SL} = \text{Candidate SL}$) if candidate SL < current SL. If premium bounces adversely or stays flat, SL remains strictly constant—it NEVER increases or widens.
- **Continuous 1-Second Tick SL Breach**: If live tick LTP reaches or exceeds `SLPrice` (`CheckTick(ltp) == true`), position is closed immediately at market and multiplier resets to 1.
- **Live NFO Instrument Token Resolution**: `SecurityMaster.GetInstrumentToken` automatically resolves and caches active NFO option contract tokens (`ResolveNFOSymbol`) to enable real-time WebSocket tick streaming in addition to REST quote fallbacks.
- **Aggressive Limit Order Compliance**: Live option orders submit aggressive limit orders (5% below LTP for SELL, 5% above LTP for BUY) to guarantee instant fills while complying with exchange and Zerodha API protection policies.

### 37. Database-Driven Configuration Engine & UI Settings Safety Lock
- **PostgreSQL Configuration Storage**: All trading strategy parameters, per-index option settings (`options_index_configs`), equity risk parameters (`app_system_configs`), stock selection settings, and quant scanner triggers are persisted in PostgreSQL. They are loaded exclusively on bot boot and are edited dynamically through the dashboard Settings modal.
- **Strict Pre/Post-Market Bot Restart Lock**:
  - The UI Bot Restart endpoint (`POST /api/system/restart`) enforces a strict time safety gate.
  - Allowed **ONLY** before `09:15 AM IST` (`BOT_RESTART_ALLOWED_BEFORE`) and after `03:45 PM IST` (`BOT_RESTART_ALLOWED_AFTER`).
  - During live market hours (`09:15` to `15:45` IST), restart requests are **rejected immediately with HTTP 403 Forbidden** to protect active intraday positions and order lifecycles.
- **Zero Stale Env Overwrites**: `.env`, `.env.example`, and `docker-compose.yml` contain only system infrastructure credentials and database connectivity variables. All strategy parameters are managed directly via the UI Settings modal and PostgreSQL.

### 38. Pre-Market 09:00 AM Stock Trading, Manual Strategy Binding, & Force Recalculation
- **09:00:00 AM Pre-Market Consideration**: Manual stocks added via browser (`POST /api/watchlist/add`) or pre-configured in `daily_watchlists` with assigned strategies (`SYMBOL:STRATEGY`, e.g. `AMBER:NEWS`) are immediately registered, subscribed, and considered for trading starting from `09:00:00 AM IST`.
- **Cache-Bypassing Force Recalculation**: Scheduled stock selection (`09:00:00` / `09:25:00` IST) and user manual triggers (`POST /api/watchlist/recalculate`) execute with `force=true` to bypass cached database watchlist reconstruction and dynamically screen top gainers/losers and sector momentum across the entire market universe.
- **Manual Strategy Preservation**: Manual stock assignments (`MANUAL:NEWS`, `MANUAL:PDH_PDL`) are strictly preserved in `daily_watchlists` and highlighted with amber badges in the UI sidebar (`FO+SEC+NEWS` / `MA`).
- **Candle Gap Auto-Fill**: Catch-up historical candle sync checks `len(dbCandles) >= expectedCount` (`(now - 09:15) / 5 min`) to query missing candles from Zerodha and save them to `candles_5m`.

### 39. Single-Run Sector Selection Cleanup & Real-Time IST Timestamping
- **Active Sector Reset**: Whenever the Sector Scanner runs (`SectoralSelector.SelectStocks`), prior sector selections for today are cleared (`ClearSelectedSectors`) so that only the latest top $N$ active sectors (default: 2) are preserved in PostgreSQL `selected_sectors`.
- **Exact IST Timestamping**: Selected sectors are saved with exact `time.Now().In(data.ISTLocation)` timestamps and served via `/api/watchlist` to render live sector badges and `Selected at HH:MM:SS IST` in the UI widget.

### 40. Dynamic User-Managed Sector Baskets & Database-Driven Sectoral Selection
- **Zero Hardcoded Sector Maps in Backend Code**: Sector baskets and their constituent stock lists are stored in and dynamically loaded from the PostgreSQL `sector_definitions` table (`GetSectorDefinitions`, `GetSectorConstituentsMap`) rather than hardcoded in Go source code.
- **Full UI Sector Management Lifecycle**: Users can add new sector baskets (`POST /api/sectors`), edit constituent stock symbols, toggle sectors active/inactive, delete sectors (`DELETE /api/sectors`), or restore the default 9 sectoral categories (`POST /api/sectors/reset`) via the **"🏢 Sector Management"** tab in the Settings modal.
- **Dynamic Screening Execution**: `SectoralSelector.SelectStocks` loads active sectors from `sector_definitions` on every run, batches OHLC queries for all mapped stocks, computes live sector averages, filters by threshold, and saves top performing sectors to `selected_sectors`.

### 41. Strategy Session History Integrity, 09:15 AM Anchor, & Option A Setup Enforcement
- **Explicit 09:15 AM IST 1st Candle Anchoring**: All strategy engines (`LowVolumeEngine`, `VandeBharatEngine`, and any future intraday strategy engines) MUST anchor `firstCandles[symbol]` strictly by checking that the candle timestamp is `09:15 AM IST` (`candleTimeIST.Hour() == 9 && candleTimeIST.Minute() == 15`). Engines MUST NEVER rely on `len(candles) == 1` to designate the 1st candle of the day, as late additions or reconnects will corrupt the reference level.
- **Session History Completeness Guard**: In `CheckBreakout`, strategies MUST verify `firstCandle != nil` and `firstCandle.Time.In(data.ISTLocation).Hour() == 9 && firstCandle.Time.In(data.ISTLocation).Minute() == 15`. If the genuine 09:15 AM candle is missing from memory, the strategy MUST return `nil` to block trades on incomplete history.
- **Option A Strict Day's Lowest Volume Setup**: In `LowVolumeEngine` (and any volatility contraction strategies), the Setup Candle MUST be strictly the absolute lowest volume candle of the entire day from 09:15 AM onward. Breakout is permitted ONLY on the immediately subsequent 5m candle. If that candle closes without a breakout, the setup expires and no trade may be triggered on later, higher-volume candles unless a new record low volume candle forms.
- **Unconditional PostgreSQL Database Catch-Up Fallback**: When `catchUpHistoricalCandles` encounters Zerodha REST API rate limits (`HTTP 429 Too many requests`) or network errors, it MUST unconditionally fall back to loading all available 5m candles from the PostgreSQL `candles_5m` table into `strat.OnCandleClose(candle, symbol)` so in-memory strategy history is never left empty.

### 42. Whole-Day Manual Stock Trading Consideration & Lifecycle Watchlist Display
- **Whole-Day Trading Lifetime for Manual Stocks**: Any stock added manually for a date (whether added at `06:30 AM` pre-market, `09:20 AM` morning, or `13:01 PM` mid-day) MUST be considered for trade for the entire trading day (until auto square-off at `15:20 IST`), bypassing the restrictive 10:45 AM (`LVTradeEndTime`) and 11:00 AM (`VBTradeEndTime`) automated strategy cutoffs. Manual stocks remain active in memory, database (`daily_manual_watchlist` & `daily_watchlists`), and WebSocket streaming for the entire session unless explicitly deleted by the user.
- **Lifecycle Watchlist Display Progression**:
  - **Pre-Market (00:00 to 09:00 AM / StockSelectTime)**: `/api/watchlist` displays the full F&O universe (~185 stocks) that get subscribed at 09:15 AM, with any pre-market manual stocks highlighted and tagged with `MA` badges.
  - **Post-Stock Selection (09:00 AM onward)**: `/api/watchlist` dynamically transitions to show the merged list of **Auto-Selected Stocks + Manual Stocks** together for that date.
  - **Mid-Day Manual Additions**: When added mid-day (e.g. at 13:01 PM), the stock is appended to `daily_watchlists`, subscribed to live WebSocket ticks, synced with 09:15 AM historical candles, and evaluated for breakouts until market close.
  - **Historical Dates**: When queried with `?date=YYYY-MM-DD`, `/api/watchlist` returns the exact recorded stocks for that past date.

### 43. Configurable Strategy Candle Timeframe Architecture (1m & 5m)
- **Modular Timeframe Interface**: All strategy engines implementing `strategy.Strategy` provide `CandleTimeFrame() string` and `SetCandleTimeFrame(tf string)`.
- **Default Timeframe Invariants**:
  - `LowVolumeEngine`: Defaults to **`5m`** (5-Minute) candles.
  - `VandeBharatEngine`: Defaults to **`1m`** (1-Minute) candles.
- **UI Configuration Constraints**: The Settings modal provides strictly two timeframe choices (**`1m`** and **`5m`**) for each strategy card, persisting dynamically to PostgreSQL `app_system_configs` under `TRADING_STRATEGY` (JSON `candle_time_frame`) and `EQUITY_STRATEGY` (`lv_candle_timeframe`, `vb_candle_timeframe`).
- **Concurrent Dispatching**: `strategyLoop` concurrently consumes both `candles5mChan` (`candles_5m`) and `candles1mChan` (`candles_1m`), dispatching completed candles to active strategies matching their configured timeframe.
- **Multi-Interval Catch-Up**: `catchUpHistoricalCandles` inspects active strategies' timeframes and fetches/dispatches matching 1m candles (`candles_1m` / Zerodha `"minute"`) or 5m candles (`candles_5m` / Zerodha `"5minute"`).

### 44. Mandatory Risk Per Trade Position Sizing & Max Loss Calculation
- **Risk-Based Sizing Formula**:
  $$\text{Quantity} = \min\left( \left\lfloor \frac{\text{Risk Per Trade}}{R_{\text{distance}}} \right\rfloor, \left\lfloor \frac{\text{Capital Pool}}{\text{Margin Per Share}} \right\rfloor \right)$$
  Where $R_{\text{distance}} = |P_{\text{entry}} - P_{\text{SL}}|$ and $\text{Margin Per Share} = P_{\text{entry}} / \text{Leverage}$ (5x for MIS).
- **Max Loss Invariant**: $\text{Quantity} \times R_{\text{distance}} \le \text{Risk Per Trade}$. All strategy risk calculators (`PartialBookCostSLStrategy`, `DynamicTrailingSLStrategy`) MUST size trades according to the user's configured `RiskPerTrade` (`risk_per_trade_inr`, default ₹500.0) so that if the Stop-Loss is hit, the maximum realized loss will not exceed the risk budget.
### 45. Fake Breakout Strategy Architecture & Trap Reversal Rules
- **Core Concept**: Exploits opening gap exhaustion (4.0% to 8.0%) where opening retail momentum traps buyers or sellers, triggering an immediate fade reversal.
- **1. Opening Gap Constraints (09:15 AM IST)**:
  - **SELL Setup**: Opens above Yesterday's Close / PDH with Gap Up in $[\text{GapUpMinPct}, \text{GapUpMaxPct}]$ (Default: `4.0%` to `8.0%`, configurable in UI).
  - **BUY Setup**: Opens below Yesterday's Close / PDL with Gap Down in $[\text{GapDownMinPct}, \text{GapDownMaxPct}]$ (Default: `4.0%` to `8.0%`, configurable in UI).
- **2. Master Candle (09:15 AM IST)**:
  - **SELL Setup**: Must close **RED** (`Close < Open`) with Upper + Lower wicks $\le \text{MasterMaxWickPct}$ (Default: $\le 40.0\%$).
  - **BUY Setup**: Must close **GREEN** (`Close > Open`) with Upper + Lower wicks $\le \text{MasterMaxWickPct}$ (Default: $\le 40.0\%$).
- **3. Confirmation Candle (2nd Candle)**:
  - **SELL Setup**: Must close **RED** (`Close < Open`), break Master Low (`Low < Master.Low`), and range $\frac{\text{High} - \text{Low}}{\text{Close}} \times 100 \le \text{MaxConfirmationPct}$ (Default: $\le 1.0\%$).
  - **BUY Setup**: Must close **GREEN** (`Close > Open`), break Master High (`High > Master.High`), and range $\frac{\text{High} - \text{Low}}{\text{Close}} \times 100 \le \text{MaxConfirmationPct}$ (Default: $\le 1.0\%$).
- **4. Execution & Timing Rules**:
  - Entries are permitted strictly starting from the **3rd candle onward** (`candle_count >= 3`) until `FBTradeEndTime` (Default: `11:00:00 IST`). Manual stocks bypass this cutoff per Rule 42.
  - **SELL Trigger**: Live tick $\text{LTP} \le \text{Confirmation.Low}$. Stop-Loss is fixed at **2nd Candle High** ($\text{Confirmation.High} \times (1 + \text{SLBufferPct})$).
### 46. Vande Bharat Trap Strategy Architecture & Opposite-Color Trap Mechanics
- **Core Concept**: Captures high-probability trend continuation when the market establishes a false opening breakout (Fake Master) by closing outside the Previous Day range with an opposite candle body color (trapping counter-trend participants), and subsequently breaches the Fake Master extreme to form a genuine Vande Bharat Master candle.
- **1. Fake Master Candle (09:15 AM IST)**:
  - **BUY Setup**: 1st candle closes **above PDH** (`Close > PDH`), body must be **RED** (`Close < Open`), range $\frac{\text{High} - \text{Low}}{\text{Close}} \times 100 \le \text{FakeMasterMaxPct}$ (Default: $\le 3.0\%$).
  - **SELL Setup**: 1st candle closes **below PDL** (`Close < PDL`), body must be **GREEN** (`Close > Open`), range $\frac{\text{High} - \text{Low}}{\text{Close}} \times 100 \le \text{FakeMasterMaxPct}$ (Default: $\le 3.0\%$).
- **2. Genuine Master Formation**:
  - Once Fake Master is established, subsequent candles are monitored. When a candle breaks **Fake Master High** (for BUY) or **Fake Master Low** (for SELL), it is established as the **Vande Bharat Master Candle** (`MasterMaxPct` $\le 1.8\%$, `MasterMaxWickPct` $\le 40\%$).
- **3. 2nd Candle SL Anchor (Immediate Next Candle)**:
  - The single candle immediately following the Master candle is evaluated as the **2nd Candle SL Anchor**.
  - Its range % must lie strictly within $[\text{SLMinPct}, \text{SLMaxPct}]$ (Default: $[0.5\%, 1.0\%]$).
  - Low (for BUY) or High (for SELL) is locked as the Stop-Loss anchor. If outside the range band, setup is invalidated.
- **4. Inside Consolidation & Any-Color Confirmation**:
  - Intermediate candles must stay strictly inside $[\text{Master.Low}, \text{Master.High}]$.
  - The first candle breaking Day High (BUY) or Day Low (SELL) becomes the Confirmation candle (can be of **ANY COLOR**).
- **5. Live Breakout Trigger & Risk Controls**:
  - Live tick breaks Confirmation High (BUY) or Low (SELL) before `VBTTradeEndTime` (Default: `11:00:00 IST`). Manual stocks bypass cutoff.
  - Price move from PDH/PDL at entry time must be $\le \text{MasterMaxPct}$ ($\le 1.8\%$).
  - Sized via `RiskPerTrade` per Rule 44 with attached Risk-Reward engine and optional broker SL-M order.
### 47. EMA S5 Breakout Strategy Architecture & Sequential 'U'-Shape Explanation Rules
- **Core Concept**: Captures high-probability trend continuation using dynamic Exponential Moving Averages (**EMA 10** and **EMA 20**), sequential **'U'-Shape (BUY)** / **Inverted 'U'-Shape (SELL)** oval consolidation curves, and Previous Day High/Low (**PDH/PDL**) support/resistance levels.
- **1. Technical Indicator Rolling Buffer**:
  - Maintains a rolling window of **100 historical closed candles** per stock to ensure continuous, non-repainting, and mathematically accurate EMA 10 & EMA 20 computation.
- **2. Sequential 'U'-Shape (BUY Setup) Market Geometry**:
  1. **Starting Peak High (Left Rim Top)**: Identifies the morning high of the day (e.g. TCS 09:35 AM High ₹2335.00).
  2. **Trough Low (Bottom of the 'U')**: Identifies the lowest swing bottom formed *after* the Starting Peak (e.g. TCS 11:40 AM Low ₹2321.00). Distance from Trough to candidate must be $\ge \text{RallyCandlesCount}$ (Default: $\ge 5$ candles).
  3. **Master Candle (Right Rim Rising)**: Must be **GREEN** (`Close > Open`), achieve rebound $\ge \text{MinReboundPct}$ (Default: $\ge 0.40\%$) from Trough Low, touch dynamic **EMA 10, EMA 20, or PDH** (`Low <= Level * 1.001 && High >= Level * 0.999`), and close strictly above ALL 3 key levels (EMA 10, EMA 20, and PDH) with Range $\le \text{MasterMaxPct}$ ($\le 2.0\%$).
- **3. Sequential Inverted 'U'-Shape (SELL Setup) Market Geometry**:
  1. **Starting Trough Low (Left Rim Bottom)**: Identifies the morning low of the day.
  2. **Peak High (Top of Inverted 'U')**: Identifies the highest swing high formed *after* the Starting Trough (e.g. NBCC 09:15 AM High ₹89.28). Distance $\ge \text{RallyCandlesCount}$ ($\ge 5$ candles).
  3. **Master Candle (Right Rim Falling)**: Must be **RED** (`Close < Open`), achieve drop $\ge \text{MinReboundPct}$ (Default: $\ge 0.40\%$) from Peak High, touch dynamic **EMA 10, EMA 20, or PDL** (`High >= Level * 0.999 && Low <= Level * 1.001`), and close strictly below ALL 3 key levels (EMA 10, EMA 20, and PDL) with Range $\le 2.0\%$.
- **4. Inside Consolidation & Master Invalidation Guard**:
  - Allows maximum `MaxInsideCandles` (Default: `1`) inside candle between Master and Confirmation. A 2nd consecutive inside candle invalidates the setup.
  - Breaching Master Low (for BUY) or Master High (for SELL) immediately cancels the setup.
- **5. Confirmation Candle & Strict Color Guard**:
  - For BUY: Must break `Master.High` (`High > Master.High`) AND MUST close strictly above `Master.Low` (`Close > Master.Low`) with a **GREEN** body (`Close > Open`). If it closes RED/DOJI or below Master Low, it is rejected as a bull-trap and **invalidates the setup immediately**.
  - For SELL: Must break `Master.Low` (`Low < Master.Low`) AND MUST close strictly below `Master.High` (`Close < Master.High`) with a **RED** body (`Close < Open`). If it closes GREEN/DOJI or above Master High, it is rejected as a bear-trap and **invalidates the setup immediately**.
  - Confirmation Range % must be $\le \text{ConfirmMaxPct}$ (Default: $\le 1.0\%$).
- **6. Live Execution & 2-Trades-Per-Stock Constraint**:
  - **BUY Trigger**: Live tick $\text{LTP} \ge \text{Confirmation.High}$. Stop-Loss anchored at Confirmation Low ($\text{Confirmation.Low} \times 0.999$).
  - **SELL Trigger**: Live tick $\text{LTP} \le \text{Confirmation.Low}$. Stop-Loss anchored at Confirmation High ($\text{Confirmation.High} \times 1.001$).
  - Target 1: 1:2 Risk-Reward ($\text{Entry} \pm (\text{Risk} \times 2)$).
  - Maximum **`MaxTradesPerStock`** (Default: `2`, configurable via UI) trades permitted per symbol in a day.
  - Sized via `RiskPerTrade` per Rule 44 with attached Risk-Reward engine and optional broker SL-M order.
- **7. Timeframe**: Defaults to **`1m`** (configurable `1m` / `5m` via UI).
- **8. Standard Explanation Obligation**: In all explanations, responses, and backtest reports, ALWAYS explicitly cite: (a) Starting Peak/Trough, (b) Trough/Peak Extreme formed after, (c) Candle Distance count, (d) Rebound/Drop %, (e) Master & Confirmation timestamps, and (f) Live Trigger price.

### 48. Options & Equity Risk Decoupling & Independent Daily Caps Mandate
- **Complete Decoupling**: The Equity `RiskManager` MUST count strictly equity trades (`COALESCE(strategy, '') != 'OPTIONS_SUPERTREND'`) and never block equity trades based on paper/live options activity.
- **Independent Options Trade Limits**: The `OptionsPositionManager` tracks its own `tradesToday` and enforces `maxTradesPerDay` independently per index (`options_index_configs.max_trades_per_day`) and globally (`OPTIONS_MAX_TRADES_PER_DAY`).
- **Dynamic UI Configuration**: `Max Trades Per Day (Options)` is exposed in the Settings modal (`⚙️ Settings -> Option Indices -> Trading Mode & Sizing`) and persisted dynamically in PostgreSQL without requiring a bot restart.

### 49. Uniform Strategy Trade Cutoff Time Enforcement Mandate
- **Strict Strategy Cutoff Adherence**: All stocks—regardless of whether they originate from automated morning scanners (`FO`, `SECTOR`, `PDH_PDL`, `QUANT_SCANNER`) or from the manual watchlist (`isManual`)—MUST strictly obey each strategy's configured `Trade Cutoff Time (IST)` (`VBTradeEndTime`, `LVTradeEndTime`, `FBTradeEndTime`, `VBTTradeEndTime`, `ES5TradeEndTime`).
- **Zero Manual Bypass for Trade Cutoff**: Manual watchlist stocks do NOT bypass strategy cutoff times. After the configured trade cutoff time has elapsed, no new entries can be taken for that strategy.

### 50. Startup Position Strategy Recovery & Manual Trade Classification Mandate
- **Database Position Priority**: During startup position reconciliation (`reconcilePositions`), the bot MUST query `tb.db.GetPositionStrategy(ctx, orderID, symbol)` from the `positions` database table to preserve the exact originating strategy (e.g., `EMAS5_BREAKOUT`, `VANDE_BHARAT`, `LOW_VOLUME`, `FAKE_BREAKOUT`, `VANDE_BHARAT_TRAP`).
- **External / Manual Trade Classification (`MANUAL`)**: If an open position fetched from Zerodha does NOT exist in the database `positions` table and does not match any active strategy tag or watchlist, the bot MUST classify and store its strategy as **`MANUAL`**.
- **Accurate Closed Trade Logging**: When a `MANUAL` trade closes, `OnOrderClose` records `strategy = 'MANUAL'` in the `trades` database table so that manual trades are never mislabeled as automated strategies.

### 51. Multi-Layer Hard Cutoff & Stale Setup Expiry Guard Mandate
- **Inclusive Second-Exact Cutoff**: The bot's live tick loop (`engine.go`) evaluates `if !nowIST.Before(endBoundary) { continue }`, strictly rejecting any tick arriving at or after `HH:MM:SS.000` (e.g., `11:00:00.000`).
- **Candle Close Setup Invalidation**: On every completed candle close (`OnCandleClose` / `ProcessCandle`), all strategy engines check if `!candleTimeIST.Before(endBoundary)`. When the cutoff time is reached, all pending in-memory setups (Master, Second, Confirmation, and trigger levels) are cleared immediately to prevent stale afternoon triggers.
- **Stale Setup Expiry (`maxSetupWaitCandles`)**: In `EMAS5BreakoutEngine`, pending setups automatically expire and are reset if a breakout is not triggered within **6 candles** (30 mins on 5m, 6 mins on 1m) after Confirmation candle close (`currIdx - confirmIdx >= maxSetupWaitCandles`).
- **Max Entry Distance / Freshness Guard**: If price has already moved beyond $\pm 0.35\%$ of the trigger price (`LTP > Confirmation.High * 1.0035` or `LTP < Confirmation.Low * 0.9965`), entry is skipped to prevent chasing late breakouts on startup or after fast moves.

### 52. Mandatory Post-Trade Diagnostic & Strategy Analysis Standards
When performing root-cause analysis on why a strategy did or did not take a trade, or analyzing candlestick setups and indicators, the agent MUST strictly adhere to the following 5 golden rules:
1. **Full Historical Warm-up Buffer for Indicators**: NEVER calculate technical indicators (e.g. 10 EMA, 20 EMA, RSI, ATR) using only today's isolated intraday candle slice. ALWAYS include the preceding 150 historical candles from PostgreSQL to match the exact mathematical smoothed values computed by the live engine and UI charts.
2. **Startup & Scan Warm-up Log Disambiguation**: When reading server logs from startup or automated scanner execution (e.g. `09:25:05 IST`), ALWAYS check the underlying candle's explicit timestamp. Do NOT confuse historical warm-up replay logs (which process past days' candles within milliseconds to seed indicators) with live intraday candle formations.
3. **Strict Intraday Anchoring for Shape Geometries**: While EMAs use historical candles for smoothing, chart pattern geometries (such as EMA S5 'U'-Shape Trough / Lowest Low or Inverted 'U'-Shape Peak / Highest High) are strictly intraday (anchored starting from `09:15:00 IST` of the current trading date).
4. **Position Sizing Zero-Quantity Verification**: When analyzing why a breakout did not execute, ALWAYS verify the `Risk Per Trade` against the per-share Stop-Loss distance ($|\text{Trigger} - \text{SL}|$). If $\text{SL Distance} > \text{Risk Per Trade}$, $\lfloor \text{Risk} / \text{SL Distance} \rfloor = 0$, leading to immediate order skip.
5. **Complete 4-Stage Lifecycle Tracing**: Always trace the complete lifecycle in chronological order:
   - (a) **Master Candle**: Touch 1 of 3, Close above/below all 3, Range $\le 2\%$, Wicks $\le 40\%$, U-Shape arc.
   - (b) **Confirmation Candle**: Break Master extreme, Close above/below opposite Master extreme, correct body color.
   - (c) **Live Breakdown/Breakout Trigger**: Live tick LTP breaking Confirmation extreme within `maxEntryDistancePct` ($\le 0.35\%$).
   - (d) **Invalidation / Expiry / Hard Cutoff**: Opposite Master extreme breach, `maxSetupWaitCandles` expiry, or `Trade Cutoff Time` (`11:00:00 IST`).

### 53. Mandatory Configuration Lifecycle & 8-Point Wiring Guard
Whenever any configuration parameter, setting, or rule variable is added, modified, or migrated (across Equity, Options, Risk, Scanner, Stock Selection, or System settings), it MUST be wired across **all 8 mandatory integration points** without omission:
1. **DB Schema & Default Seeds** ([`data/database.go`](data/database.go)): Ensure default values exist in `defaultSysConfigs` or `defaultOptConfigs` for automatic schema bootstrapping on fresh boots.
2. **DB Repository Queries** ([`data/queries.go`](data/queries.go)): Ensure queries (`GetAllSystemConfigs`, `UpsertSystemConfig`, `GetOptionsIndexConfigs`) scan, parse, and persist the variable correctly.
3. **Go Struct Definition** ([`config/settings.go`](config/settings.go)): Declare the corresponding field on `Settings`, `OptionsConfig`, or `ScannerConfig`.
4. **Environment Fallbacks & Loading** ([`config/settings.go`](config/settings.go)): Parse environment variable fallbacks in `Load()`.
5. **Docker Environment Sync** ([`docker-compose.yml`](docker-compose.yml)): Forward the environment variable under `services.app.environment`.
6. **Backend Sync & Engine Mutation** ([`main.go`](main.go)):
   - Synchronize `tb.cfg` in `applySystemConfigsToSettings()`.
   - Propagate to active in-memory strategy and risk engines (`UpdateRules`, `SetSLBufferPct`, `SetTradeEndTime`, etc.) in `loadModularStrategyConfigs()`.
7. **UI Dashboard Controls & Serialization** ([`index.html`](index.html)): Render the form input in `render...Settings()` and collect/serialize it in `collect...Settings()` to enable dynamic user modification.
8. **Automated Verification Assertion** ([`config_validation_test.go`](config_validation_test.go) & [`scripts/verify_configs/main.go`](scripts/verify_configs/main.go)): Add assertions ensuring the new variable is verified end-to-end.
- **Mandatory Verification Command**: After modifying any configuration code, the agent MUST run `go run scripts/verify_configs/main.go` and `go test -v -run "TestAllUIConfigurationsWiredAndApplied|TestOptionsIndexConfigWiring"` to ensure 100% wiring compliance before declaring completion.

### 54. Zero-Slippage Configuration, Real-Time Runtime Validation & Diagnostics API
- **Zero Restart Requirement**: Configuration changes made via the UI Settings modal (`POST /api/config/save`) MUST take effect instantaneously in-memory across `tb.cfg`, `tb.riskMgr`, all active strategy engines (`EMAS5BreakoutEngine`, `VandeBharatEngine`, `FakeBreakoutEngine`, `VandeBharatTrapEngine`, `LowVolumeEngine`), and all per-index options position managers (`OptionsPositionManager`). No process restart is required.
- **Zero Hardcoded Overrides**: Strategy engines, risk calculators, and options position managers MUST never override configured parameters with hardcoded code-level defaults.
- **Live Diagnostics API (`GET /api/config/runtime-audit`)**: Introspects and verifies 100% of PostgreSQL database configuration rows against running in-memory engine states across all scopes (`EQUITY_STRATEGY`, `EMAS5_BREAKOUT`, `VANDE_BHARAT`, `FAKE_BREAKOUT`, `VANDE_BHARAT_TRAP`, `LOW_VOLUME`, `RISK_MANAGER`, `OPTIONS_CONFIG`, `QUANT_SCANNER`, `SELECTION`). Returns `status: "PERFECT_SYNC"` and `slippage_detected: false` when synchronized.
- **Automated Post-Deployment Verification Mandate**: After every deployment, run:
  `go run scripts/verify_configs/main.go --live http://3.7.29.3:8080`
  to automatically execute Phase 1 (passive runtime audit), Phase 2 (active mutation & zero-restart propagation test with rollback), and Phase 3 (calculation integrity test), asserting exit code 0.

### 55. Real-Time Strategy Event Telemetry & Observability Architecture
- **Zero-Latency In-Memory Ingestion**: `EventTracer` emits lifecycle events via non-blocking buffered Go channels (`< 50ns`) directly from strategy evaluation, execution, and risk loops. No database locks, synchronous I/O, or disk access are ever permitted on the tick or candle close hot paths.
- **t3.micro Resource Guarding**: Strictly enforces an in-memory circular ring buffer capped at 1,500 events (~750 KB RAM) for sub-millisecond UI reads. Micro-batch worker flushes events to PostgreSQL in batches every 1.0s or 50 events. Hourly auto-pruning enforces rolling 3-day retention (< 25 MB on 30 GB SSD).
- **API Delta Streaming (`/api/strategy/events`)**: Supports `since_id` parameter to stream incremental deltas every 2.0s without re-fetching past records, keeping network payload < 1 KB.
- **Datadog/Grafana-Style Observability UI (`#console-telemetry-content`)**:
  - Filterable multi-dimensionally by Strategy, Stage, Severity, and Symbol keyword search.
  - Reverse-chronological timeline cards with severity color rails (SUCCESS green, DANGER red, WARNING yellow, INFO blue), exact IST millisecond timestamps, quantitative metrics chips (LTP, Trigger, SL, Range%, Vol Ratio, EMA5, Wick%, Order ID, Qty), narrative explanation boxes, and expandable raw telemetry JSON drawers.
  - Stock Modal (`#stock-audit-modal`) defaults to the stock's real-time telemetry stream, deprecating legacy 75-row static diagnostics.

### 56. Vande Bharat 1-Minute Timeframe & Daily Manual Watchlist Execution
- **1-Minute Timeframe Execution**:
  - In `1m` mode (`candle_time_frame == "1m"`), Candle 1 (09:15-09:16 AM IST) forms the Master candle, Candle 2 (09:16-09:17 AM IST) forms the SL Anchor / Confirmation candle, and live tick breakout execution begins immediately on Candle 3+ starting at `09:17:01 IST`.
  - **Dynamic 1-Minute MinSL Adaptation**: Because 1-minute candle ranges for liquid large-cap stocks typically lie between $0.05\%$ and $0.35\%$, the strategy engine dynamically adapts the minimum SL threshold (`minSL`) to **$0.05\%$** when `candleTimeFrame == "1m"` if unconfigured or default ($\ge 0.30\%$). In $5\text{m}$ mode, the standard $0.50\%$ threshold is strictly preserved.
- **Daily Manual Watchlist Integration & Directional Bias Immunity**:
  - Stocks entered via the Daily Watchlist tab (`daily_manual_watchlist`) before 09:15 AM are preserved across the 09:15 AM automated scheduler run, assigned provenance `MANUAL`, enrolled in active strategies (including `VANDE_BHARAT`), and subscribed to real-time WebSocket ticks.
  - Handpicked manual stocks are **exempt from automated directional bias** (`hasDir && !isManual`), allowing both BUY and SELL technical setups to trigger based purely on market price action relative to PDH/PDL.

### 57. Centralized Time Normalization (`data.NormalizeToIST`) & Database Configuration Supremacy
- **Single Centralized Time Authority (`data.NormalizeToIST`)**:
  - All candle processing (`OnCandleClose`), candle generation (`CandleAggregator`), setup checks, time cutoffs, and trade timestamps across ALL strategies (`LOW_VOLUME`, `VANDE_BHARAT`, `FAKE_BREAKOUT`, `VANDE_BHARAT_TRAP`, `EMAS5_BREAKOUT`, `OPTIONS_SUPERTREND`) MUST use the centralized `data.NormalizeToIST` utility from `data/time_utils.go`.
  - Individual strategy engines and loops MUST NOT implement disparate, ad-hoc timezone conversions (`.In(loc)`) or strip time offsets.
  - `NormalizeToIST(t)` natively handles already-normalized IST timestamps (`+05:30`), converts true live UTC timestamps during market hours (`03:45-10:00 UTC`) by adding $+5.5\text{h}$, anchors daily candle dates (`00:00:00 UTC`), and safely anchors wall-clock components for legacy seeded data.
  - `CandleAggregator` MUST generate all ticks and completed candles natively in `data.ISTLocation` (`time.Unix(tick.Timestamp, 0).In(ISTLocation)`).
- **Database As Single Source of Truth (Zero Hardcoded Default Shadowing)**:
  - All strategy parameters, trade end times, attached stock selections, attached risk-reward strategies, and portfolio risk sizing MUST load dynamically from the PostgreSQL `app_system_configs` table (`TRADING_STRATEGY`, `EQUITY_STRATEGY`, `STOCK_SELECTION_STRATEGIES`, `RR_STRATEGY`, `PORTFOLIO_RISK`).
  - Hardcoded Go defaults in maps (`stratMultiSel`, `stratRRMap`), struct fields, or `.env` MUST NEVER block, override, or shadow database configurations. Code defaults are strictly fallbacks for strategies that are completely absent from the database.
  - When analyzing executed or missed trades, the agent and tools MUST inspect the active PostgreSQL configuration (`app_system_configs`) rather than assuming static fallback code defaults.

### 58. Autonomous Execution & User Decision Protocol (Zero-Friction Autonomy)
- **Autonomous Execution by Default (NO User Approval Required)**:
  - The agent MUST execute the following routine tasks proactively and end-to-end without pausing to ask permission or waiting for user confirmation:
    1. Reading files, searching codebase, inspecting logs, diagnosing bug traces.
    2. Editing code to fix bugs, synchronize layers, add configuration options, update tests, or improve indicators.
    3. Executing terminal commands for building (`go build`), testing (`go test`), linting, running verification scripts.
    4. Git workflows (`git add`, `git commit`, `git push origin main`).
    5. Mandatory automated remote AWS deployments (`ssh ... git pull && docker compose up -d --build app`).
- **Mandatory User Confirmation Scenarios (Pause & Confirm ONLY Here)**:
  - The agent MUST pause and consult the user (using `ask_question` or direct clear text with options and rationale) ONLY when:
    1. **Major Architectural & Design Changes**: Altering system foundations (e.g. rewriting main concurrency loops, replacing database engine, refactoring core domain models, introducing heavy external frameworks).
    2. **Multiple Alternative Implementations with Significant Trade-offs**: When solving a requirement has 2 or more fundamentally distinct architectural approaches (e.g. Solution A vs Solution B) where choice affects latency, complexity, or strategy philosophy.
    3. **High Financial or Operational Risk**:
       - Modifying core risk management rules, capital allocation, position sizing formulas, or circuit breaker triggers (`MAX_DAILY_LOSS_AMOUNT`, `MAX_LOSS_STREAKS`).
       - Destructive database operations (dropping tables, truncating trade logs, or pruning historical data).
       - Modifying live order execution logic on real exchange accounts.

### 59. Elite Frontend UX/UI, Cross-Device (Mobile, Laptop, 4K Ultra-Wide) & Customer Experience Preservation
- **Zero-Regression & Customer Retention Mandate**:
  - Frontend edits MUST never break existing user workflows, dislodge active WebSocket event handlers, or introduce unexpected layout shifts.
  - Destructive user actions (square-off all, pause engine, exit position) MUST provide safety rails (confirmation modals or slide-to-confirm) to prevent mobile fat-finger mistakes.
- **Desktop, Laptop & 4K Ultra-Wide Engineering ($\ge 1280\text{px}$)**:
  - High-density workspaces must eliminate wasted whitespace by utilizing screen width for side-by-side charts, telemetry feeds, and watchlists without forced tab toggles.
  - Table headers MUST be vertically sticky (`position: sticky; top: 0; z-index: 3;`) with solid backgrounds so columns remain identifiable when scrolling through large stock lists.
  - Keyboard shortcuts (`Esc`, `/` search focus, `F` fullscreen chart, `Ctrl+S` quick save) must be preserved and supported for professional trading workflows.
  - High-DPI & Retina crispness (`devicePixelRatio`) must be respected so canvas charts and indicator plots remain razor-sharp without blur.
- **Mobile Touch Ergonomics & Standards ($\le 768\text{px}$)**:
  - All clickable/interactive elements (buttons, nav tabs, row selectors, chart controls) MUST meet the Apple HIG / Google Material minimum hit area of **$44 \times 44\text{px}$**.
  - Form inputs on mobile ($\le 768\text{px}$) MUST specify `font-size: 16px !important;` to eliminate iOS Safari auto-zoom layout disruption.
  - Safe-area insets (`env(safe-area-inset-top)`, `env(safe-area-inset-bottom)`) MUST be accounted for on notched mobile devices.
- **Financial Table Density & Layout**:
  - High-density data tables MUST utilize `position: sticky; left: 0;` on the primary stock symbol column with an opaque background to preserve context during horizontal scrolling.
  - All numerical values, prices, P&L, percentages, and timestamps MUST use tabular numerals (`font-variant-numeric: tabular-nums;` or monospace) and be right-aligned for clean vertical comparison.
- **LightweightCharts Canvas Responsiveness**:
  - Charts MUST dynamically resize via `ResizeObserver` without canvas distortion across mobile screen orientations, window snapping, and desktop resizes.
  - Touch scrolling on mobile MUST allow horizontal candle panning (`horzTouchDrag: true`) while allowing natural vertical page scrolling (`vertTouchDrag: false`).
- **Universal Dual-Theme Synchronization**:
  - Every UI addition or modification MUST define explicit styles for BOTH dark theme (`:root`) and light theme (`html.light-theme`, `body.light-theme`). Unstyled elements or low-contrast text are strictly forbidden.

### 60. Mandatory Race Condition Verification on Deployments (`go test -race`)
- **Zero Data Race Toleration**: The trading bot executes concurrent tick processing, multiple strategy loops, WebSocket streaming, HTTP endpoints, and risk tracking. No data race is ever permitted in production.
- **Mandatory Pre/Post-Deploy Race Detector Verification**: On every new commit and deployment, the agent MUST run the Go race detector (`go test -race`) across all production packages:
  `powershell -ExecutionPolicy Bypass -File .\myaws.ps1 race`
  or directly via Docker:
  `ssh -n -i .\up-trade-vikash.pem -o StrictHostKeyChecking=no ubuntu@3.7.29.3 "docker run --rm -v /home/ubuntu/zt:/app -w /app golang:1.24-alpine sh -c 'apk add --no-cache gcc musl-dev > /dev/null 2>&1 && go test -race ./strategy/... ./execution/... ./risk/... ./selection/... ./data/... ./config/... ./scanner/... .'"`
- **Immediate Concurrency Remediation**: If any data race warning (`WARNING: DATA RACE`) or test failure is reported by `-race`, the agent must identify the conflicting read/write access, synchronize the state using `sync.RWMutex` / `sync.Mutex` or atomic operations, and re-run `-race` until 100% clean before declaring task completion.

### 61. Settings UI Architecture, Anti-Clutter Standards & Financial Calculation Testing
- **Header Sanctity (Zero Clutter in `.header-right`)**:
  - Never inject ad-hoc feature or settings buttons into the top header navigation (`.header-right`).
  - The top header is reserved exclusively for branding and the circular `UT` user avatar profile.
  - Never pollute the user profile popover dropdown with specific setting links. The dropdown menu must contain only top-level navigation items: `Settings` (which opens the Settings modal) and `Switch Theme`.
- **Settings Modal Containment**:
  - All configuration options belong inside the Settings Modal as a dedicated sidebar tab (`id="settings-tab-btn-..."`) with an accompanying pane (`id="settings-pane-..."`).
  - If a setting warrants a dashboard overview, add it as a horizontal console tab under the main charts (`id="tab-btn-..."` / `id="console-...-content"`), never as a header button.
- **Strict CSS Theming & Anti-Override Rule**:
  - NEVER use arbitrary hardcoded RGB or dark grey backgrounds (such as `rgba(30, 34, 45, 0.4)` or custom border colors).
  - ALWAYS use the native `.kite-section-card` class, which handles dark theme (`background: rgba(255, 255, 255, 0.02); border: 1px solid var(--border-color);`) and light theme (`background: #FFFFFF; border-color: #E2E8F0;`) automatically.
  - Format all financial figures, quantities, and currency amounts with `font-family: 'JetBrains Mono', monospace;`.
  - Format metrics into structured KPI mini-cards with crisp uppercase labels and semantic status colors (`var(--color-up)`, `var(--color-down)`, `var(--color-accent)`).
- **Exact Contract Note Calculation Precision Down to the Paisa**:
  - Mathematical calculations for brokerage, STT, exchange txn, stamp duty, SEBI, and GST must match official broker contract notes down to 2 decimal places.
  - Guard float rounding with IEEE 754 epsilon (`1e-9`) in `round2()` to eliminate float truncation artifacts.
  - For breakeven cost SL, use ceiling rounding (`math.Ceil`) on BUY orders to guarantee that 100% of roundtrip charges are covered at the tick boundary.
  - Calculations must remain pure and vendor-agnostic in `risk/charges.go` so risk-reward strategies can attach them dynamically.
- **Testing & Post-Deployment Client Cache Protocol**:
  - Run `go test ./...` and verify concurrency safety with `-race` (`powershell -ExecutionPolicy Bypass -File .\myaws.ps1 race`).
  - Verify remote container startup logs and curl endpoints.
  - Remind the user to perform a hard refresh (`Ctrl + F5` or `Cmd + Shift + R`) to prevent stale browser cache from masking HTML/JS updates.

### 62. Standardized Options 5m Candle Cleaning & SuperTrend Multi-Consumer Parity Guard
- **Mandatory Shared Sanitization (`data.CleanOptions5mCandles`)**:
  - SuperTrend is a recursive clamped filter whose True Range (TR) and ATR smoothing are sensitive to non-market settlement ticks and timestamp deduplication.
  - Raw 5m candle streams from historical APIs often contain post-cutoff candles (e.g. 15:20, 15:25, 15:30 closing settlement ticks with zero volume or non-standard prices) and unfloored timestamps.
  - ALL consumers of Options 5m candles MUST sanitize candles using `data.CleanOptions5mCandles(candles, cutoffTime)`:
    1. **UI Chart Graph** (`handlers.go` in `handleOptionsSuperTrends`).
    2. **Strategy Audit Analyzer** (`strategy/audit_analyzer.go` in `replayOptionsSuperTrend` and `AuditStock`).
    3. **Live Options Trading Bot** (`main.go` in `runOptionsBotLoop`).
  - `data.CleanOptions5mCandles` guarantees:
    - Exclusion of post-cutoff candles (`cSecOfDay > cutoffSecOfDay`, default `15:15:00`).
    - Deduplication by 5-minute floored Unix timestamps (`(tIST.Unix() / 300) * 300`).
    - Chronological sorting in ascending IST order.
- **Dynamic Configuration & Parameter Inheritance**:
  - All 3 consumers must resolve SuperTrend parameters (`st1_period`, `st1_multiplier`, `st2_period`, `st2_multiplier`, `st3_period`, `st3_multiplier`, `cutoff_time`) dynamically from `options_index_configs` via `GetOptionsIndexConfig(symbol)` to guarantee 100% mathematical parity across the UI graph, the audit analyzer, and real market live execution.





### 63. OI Breakout Options Buying Strategy (1m Spot + 3m IndexOI + Gann Square-of-9)
- **Architecture & Modules**:
  - **3m IndexOI Delta Buffer (`data/oi_delta_buffer.go`)**: Computes interval-aligned (`minute % 3 == 0`) `Difference = PutOIChange - CallOIChange` and `ChangeInDifference = diff[t] - diff[t-1]`, fed from `RefreshFOSnapshotForSymbol` in `ifp_live.go`. Enforces zero lookahead (`BarTime <= candleCloseTime`).
  - **State Machine (`strategy/oi_breakout_engine.go`)**: Multi-index 100-pt box (`LOWER_STRIKE` / `UPPER_STRIKE`), `±SHIFT_BUFFER` range shifting (resets pending setups), `PE_BREAKDOWN` (`Close <= LOWER - 5` + Bearish OI), `SUPPORT_TRADE` (touch `UPPER ±5`, pullback `<= 50` for `>= 20` 1m candles, reclaim `<= +20` + Bullish OI), `RESISTANCE_TRADE` (cross `UPPER <= +30`, retest within `5` candles, green candle `>= 60%` body + Bullish OI), next-1m-candle-open execution (`ConsumePendingSignal`), and re-entry cooldown.
  - **Risk & Gann Trailing (`risk/options_buying_manager.go`)**: Initial `±25`-pt index spot SL from `EntrySpot`, max option SL % safety cap, and Gann Square-of-9 level trailing/partial profit booking via `scanner.CalculateGannLevelsWithCount`.
  - **Runtime & UI (`oi_options_live.go`, `index.html`)**: Console tab renamed to `⚡ Options Trade` with `SuperTrend (5m)` and `OI Breakout (1m/3m)` sub-tabs; Settings → Option Indices split into common timing/sizing/expiry controls + strategy sub-tabs; `/api/options/oi/state` serves live state & trade log; `scripts/backtest_oi_options/main.go` provides historical 1m/3m backtesting.
- **Operational & Bug-Prevention Guards**:
  - **Strike Selection (`selection/option_strike_selector.go`)**: Never mutate `targetStrike` inside the option-chain matching loop; track `chosenStrike` separately.
  - **DB Trade Lifecycle (`data/queries.go`, `oi_options_live.go`)**: `trades.status` is `VARCHAR(128)`; pass concise status codes (`act` / `PARTIAL_GANN`) to `CloseLiveTrade` and log DB errors. On `PARTIAL_BOOK_GANN`, call `UpdateTradeQuantity(ctx, pos.TradeID, remainingQty)` so partial + final quantities match entry quantity.
  - **UI Notification Toggle (`index.html`)**: `#user-dropdown-menu` stores `zt_notifications_enabled` in `localStorage` and gates `fetchScannerNotificationAlerts()`, `renderScannerAlertStack()`, non-error `showNotification()` toasts, and `window.sendTradeNotification()`.
