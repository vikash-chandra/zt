# Vridhi Trade - Algorithmic Intraday Trading Platform

Production-grade Go implementation of an algorithmic intraday trading system for Zerodha Kite Connect API.

## Architecture

### Components

- **Data Layer** (`data/`): WebSocket ticker, OHLCV candle aggregation, security master, time-series database
- **Strategy Layer** (`strategy/`): Technical indicators (VWAP, ATR, RSI), signal generation engine
- **Execution Layer** (`execution/`): Order placement, status tracking, resilient API wrapper
- **Risk Management** (`risk/`): Capital preservation, position tracking, circuit breakers
- **Monitoring** (`monitoring/`): Structured logging, Prometheus metrics

### Key Features

✅ **Resilient**: Automatic retry with exponential backoff, circuit breaker for cascading failures  
✅ **Real-time**: WebSocket ticker, 5-minute candle aggregation, sub-second latency  
✅ **Safe**: Dynamic SL with ATR, capital preservation, daily loss limits, margin monitoring  
✅ **Observable**: Prometheus metrics, structured logging (JSON), order tracking  
✅ **Web Dashboard**: Interactive real-time candlestick charts with execution trade markers and dynamic tooltips
✅ **Modular**: Clean separation of concerns, easy to extend strategies  
✅ **Nested Setup Concurrency**: Multi-tier parent-child setup hierarchy in EMA S5 preventing trigger premature invalidation during consolidation  

### Core Intraday Strategies
1. **Vande Bharat Momentum (`VANDE_BHARAT`)**: Multi-timeframe trend continuation off key moving averages and prior day extremes.
2. **Low Volume Pullback (`LOW_VOLUME`)**: High-probability mean-reversion scalping on ultra-low volume counter-trend pullbacks.
3. **EMA S5 Breakout (`EMAS5_BREAKOUT`)**: Arc/U-Shape and V-Shape geometric momentum turns around EMA 10/20 and PDH/PDL with concurrent parent-child setup hierarchy.
4. **Vande Bharat Trap (`VANDE_BHARAT_TRAP`)**: Reverse breakout strategy capturing liquidity sweeps outside PDH/PDL with false breakout confirmation.
5. **Fake Breakout (`FAKE_BREAKOUT`)**: Opening gap exhaustion trap identifying failed expansion at key levels.

### EMA S5 Nested Child Setup Concurrency Hierarchy
When an EMA S5 setup forms a Master and Confirmation candle (Parent Setup), subsequent consolidation candles can form their own internal Master or Confirmation candles (Child Setup). Rather than destroying the Parent Setup:
- **Child Setup Isolation**: Internal master candidates are categorized as Child Masters without erasing the Parent Confirmation.
- **Independent Invalidation**: If the Child Master extreme is breached without piercing the Parent floor/ceiling, only the Child Setup is dropped or re-anchored. The Parent Confirmation remains armed.
- **Dual Trigger Execution**: Both triggers are monitored concurrently; whichever level is breached first by live market LTP executes the trade.
- **Stale Promotion**: If the Parent Setup reaches its expiration window, any valid Child Setup is automatically promoted.

## Development & Multi-Machine Deployment

For complete end-to-end instructions on onboarding from a new development machine, implementing new features, testing with Go Race Detector, and deploying concurrently to AWS and VPS, refer to:
👉 **[DEVELOPMENT_AND_DEPLOYMENT.md](file:///c:/Users/admin/zt/DEVELOPMENT_AND_DEPLOYMENT.md)**

Quick deployment tools:
- **AWS Primary CLI**: `powershell -ExecutionPolicy Bypass -File .\myaws.ps1 deploy` (Host: `3.7.29.3`)
- **VPS Secondary CLI**: `powershell -ExecutionPolicy Bypass -File .\myvps.ps1 deploy` (Host: `160.250.204.29`)
- **Race Condition Verification**: `powershell -ExecutionPolicy Bypass -File .\myaws.ps1 race`
- **Agent Skill**: [`.agents/skills/dual-deploy/SKILL.md`](file:///c:/Users/admin/zt/.agents/skills/dual-deploy/SKILL.md)

## Prerequisites

- Go 1.24+
- PostgreSQL 13+ (for TimescaleDB and caching)
- Zerodha Kite Connect API credentials

## Setup

### 1. Environment Configuration

```bash
cp .env.example .env
```

Edit `.env`:

```env
# Zerodha Kite API
KITE_API_KEY=your_api_key
KITE_API_SECRET=your_api_secret
KITE_USER_ID=your_user_id
KITE_ACCESS_TOKEN=your_access_token

# Database
DB_HOST=localhost
DB_PORT=5432
DB_USER=postgres
DB_PASSWORD=your_password
DB_NAME=zerodha_trading
DB_SSL_MODE=disable


# Trading
INITIAL_CAPITAL=500000
MAX_TRADES_PER_DAY=20
MAX_LOSS_STREAKS=3
MAX_HOLDING_TIME_MIN=30
MAX_CAPITAL_PER_TRADE=20000.0
MAX_DAILY_LOSS_AMOUNT=10000.0

# Zerodha Brokerage & Tax Configuration
BROKERAGE_EQUITY_INTRADAY_PCT=0.03
BROKERAGE_EQUITY_INTRADAY_MAX_PER_ORDER=20.0
STT_EQUITY_INTRADAY_SELL_PCT=0.025
EXCHANGE_TXN_EQUITY_NSE_PCT=0.00307
STAMP_DUTY_EQUITY_BUY_PCT=0.003

BROKERAGE_OPTIONS_FLAT_PER_ORDER=20.0
STT_OPTIONS_SELL_PCT=0.10
EXCHANGE_TXN_OPTIONS_NSE_PCT=0.03553
STAMP_DUTY_OPTIONS_BUY_PCT=0.003

SEBI_TURNOVER_CHARGES_PER_CRORE=10.0
GST_RATE_PCT=18.0
CALCULATE_CHARGES_ENABLED=true

# Enterprise Authentication & JWT Security
JWT_SECRET=vridhi_super_secret_jwt_signing_key_2026_change_in_production
JWT_EXPIRY_HOURS=12

# Monitoring
LOG_LEVEL=info
```

### 2. Database Setup

```bash
# Create database and enable TimescaleDB
createdb zerodha_trading
psql zerodha_trading -c "CREATE EXTENSION IF NOT EXISTS timescaledb;"
```

### 3. Dependencies

```bash
go mod download
go mod tidy
```

### 4. Build & Run

```bash
go build -o trading-bot
./trading-bot
```

### 5. Seeding Historical Data

To seed 1 week of historical 1-minute and 5-minute candles for all Nifty 50 instruments into the database, run:

```bash
go run scripts/seed/main.go
```

* **Live Mode**: If a valid `KITE_ACCESS_TOKEN` is configured in `.env`, the script will query Zerodha's `/historical` API to load real historical candles.
* **Mock Mode**: If no access token is set, it automatically falls back to generating a high-fidelity procedural simulation.

## Interactive Web Dashboard

The application features an embedded, high-performance web dashboard to track trades, monitor watchlist tickers, and visualize live intraday charts.

### 🌐 Accessing the Dashboard

Once the application container starts, open your browser and navigate to:
👉 **`http://localhost:8080/zt`**

*(Note: Navigating to the root `http://localhost:8080/` automatically redirects you to `/zt` via a `301 Moved Permanently` header).*

### 📊 Key Dashboard UI Features

1. **Intraday Candlestick & Volume Chart**:
   - Renders 5-minute OHLCV candles using TradingView's high-performance **Lightweight Charts** library.
   - Restricts transaction volume to the bottom 20% overlay pane.
   - Automatically centers and fits visible candles on symbol load via `fitContent()`.

2. **Trade Markers**:
   - Buy entries are marked with a blue **Up Arrow** below the entry candle.
   - Sell entries are marked with a pink **Down Arrow** above the entry candle.
   - Exact entry and exit prices are displayed on the markers.

3. **Dynamic Watchlist Dropdown**:
   - The dropdown list automatically syncs with the trading engine. It displays only active, subscribed watchlist symbols.

4. **Return Metric Hover Tooltips**:
   - Hovering over the percentages in the **Daily Net P&L** card triggers tooltips detailing:
     - **Margin Return**: Return on leveraged capital locked.
       `Margin Return % = (Net P&L / (Total Trade Value / 5)) * 100`
     - **Account Growth**: Return on entire portfolio size.
       `Account Growth % = (Net P&L / INITIAL_CAPITAL) * 100`

### ⚙️ Manual Day Overrides & Pre-Market Controls (from 09:00 AM)

The dashboard features a **Daily Watchlist Selections** console tab where users can manage watchlist stocks, assign customized strategies, and control trade eligibility starting from **09:00:00 AM IST**.

1. **Pre-Market 09:00 AM Trading & Strategy Tagging**:
   - Users can input comma-separated stock symbols with optional strategy tags (e.g. `AMBER:NEWS, IDFCFIRSTB:PT_SCREENER, SBIN:PT_ADVANCE, INFY:OTHERS`).
   - Manual stocks are immediately registered on startup/input, subscribed for live WebSocket streaming, and preserved across restarts with distinctive amber badges (`FO+SEC+NEWS+PTS+PTA+OTH` / `MA`).
   - Configurable via `STOCK_SELECT_TIME` (default `09:00:00`) and UI Settings toggle **Consider Manual Stocks from 09:00 AM**.

2. **Dynamic Watchlist Recalculation**:
   - The UI includes a **`⚡ Recalculate Watchlist`** button that triggers `POST /api/watchlist/recalculate`.
   - Bypasses cached daily watchlist checks (`force=true`) to dynamically re-screen the entire F&O and Sector momentum universe, merging them seamlessly with active manual stocks.

3. **Active Selected Sectors & Live Timestamps**:
   - The UI sidebar and mobile drawer feature a real-time **Selected Sectors** widget displaying top gaining/declining sectors with exact execution timestamps (`Selected at HH:MM:SS IST`).
   - Automatically cleans previous selections for the day (`ClearSelectedSectors`) so only the top active sectors (default: 2) are displayed.

4. **Stock Trade Eligibility & Actions**:
   - Each stock in the Daily Watchlist Selections tab displays its current eligibility status (**`ELIGIBLE`** or **`EXCLUDED`**).
   - Users can **Delete** (exclude) or **Restore** stocks for trading directly from the table.
   - Clicking any stock row loads its complete candlestick, volume, EMA, and PDH/PDL technical chart data on the canvas.

5. **Toast Notification Engine**:
   - Modern non-blocking overlay toasts auto-dismiss in 2 seconds upon configuration updates or stock additions.

## Modular Strategy Architecture

The bot features a modular multi-strategy execution framework. Multiple strategies can run concurrently on incoming live tick feeds and candle closes, configurable dynamically via environment variables. Executed orders and completed trades are saved in the database with their originating strategy name (e.g. `LOW_VOLUME`, `VANDE_BHARAT`) for tracking and analysis.

### Active Strategies Configuration
Set the enabled strategies in your `.env` file using the `ACTIVE_STRATEGIES` key (comma-separated):
```env
ACTIVE_STRATEGIES=LOW_VOLUME,VANDE_BHARAT
```

---

## Strategy 1: Low-Volume Breakout (`LOW_VOLUME`)
## Strategy 1: Low Volume Breakout (`LOW_VOLUME`)

The **Low Volume Breakout** strategy exploits opening volume exhaustion and VWAP compression by identifying stocks breaking out from the session's absolute lowest volume candle. Supports configurable **5-Minute (Default)** or **1-Minute** timeframe via the UI.

### Step-by-Step Execution Rules
1. **Timeframe Selection**: Operates on **5-Minute (Default)** or **1-Minute** candles selectable directly via the UI Settings modal (`LV_CANDLE_TIMEFRAME`).
2. **1st Candle Qualification (09:15 AM IST)**:
   * **BUY Setup**: The 1st candle of the session MUST close strictly **above PDH** (`1st_Candle.Close > PDH`).
   * **SELL Setup**: The 1st candle of the session MUST close strictly **below PDL** (`1st_Candle.Close < PDL`).
   * **Disqualification Guard**: If the 1st candle closes inside previous day range (`PDL ≤ Close ≤ PDH`), the symbol is permanently disqualified for the day.
3. **Setup Candle Identification (Option A Lowest Volume)**:
   * Scans completed candles since 09:15 AM to find the completed candle with the **absolute lowest volume of the session**.
   * **BUY Setup Candle**: MUST be a **RED** candle (`Close < Open`).
   * **SELL Setup Candle**: MUST be a **GREEN** candle (`Close > Open`).
4. **Single Immediate Next-Candle Window**:
   * A breakout is **strictly valid ONLY during the single candle immediately following the lowest-volume setup candle**.
   * If price does not break out on that immediate next candle, the setup expires.
5. **Live Breakout Trigger**:
   * **BUY Trigger**: Live tick `LTP >= SetupCandle.High`.
   * **SELL Trigger**: Live tick `LTP <= SetupCandle.Low`.
6. **Stop-Loss & Target Sizing**:
   * **BUY SL**: `SetupCandle.Low * (1 - SL_BUFFER_PCT / 100)` (Default 0.1% buffer).
   * **SELL SL**: `SetupCandle.High * (1 + SL_BUFFER_PCT / 100)`.
   * **Target 1**: Set to 1:2 Risk-Reward attached.

### Concrete Walkthrough Example
```
Stock: TCS (Yesterday PDL = ₹2,302.30 | Timeframe: 5m)
• Step 1 (09:15 AM Qualification): 1st candle closes at ₹2,298.40 (< PDL ₹2,302.30) → Symbol qualified for SELL (Short).
• Step 2 (09:25–09:30 AM Setup Candle): 5m candle forms the lowest volume of the morning (54,229 volume) with Low = ₹2,275.40, High = ₹2,281.00 (GREEN candle).
• Step 3 (09:35 AM Immediate Breakout): Live tick drops to ₹2,275.00 on the immediate next candle → Bot executes SELL TCS at ₹2,276.40!
• Step 4 (Risk Placement): SL placed at ₹2,281.00 × 1.001 = ₹2,283.30. Target 1 (1:2 RR) set at ₹2,269.80.
• Step 5 (09:45 AM Target Exit): Price reaches ₹2,269.10 → Target 1 achieved with +₹7.30/share profit!
```

---

## Strategy 2: Refined Vande Bharat Setup (`VANDE_BHARAT`)

The **Refined Vande Bharat** strategy implements a high-performance institutional opening-momentum breakout model checking Previous Day High/Low references, Master candle formation, Candle 2 SL anchoring / Confirmation, and strict immediate 3rd-candle execution windows.

### Timeframe Execution Modes (`1m` & `5m`)
* **1-Minute Timeframe (`1m`)**:
  - **Candle 1 (09:15:00 – 09:16:00 IST)**: Closes at 09:16:00 $\rightarrow$ Master Candle established if Close > PDH (BUY) or Close < PDL (SELL).
  - **Candle 2 (09:16:00 – 09:17:00 IST)**: Closes at 09:17:00 $\rightarrow$ SL Anchor & Trigger Confirmation established. Minimum SL automatically adapts to **$0.05\%$** to match 1-minute volatility.
  - **Candle 3+ Execution (09:17:01 IST onwards)**: Live ticks breaking the trigger level fire entry orders immediately starting at 09:17 AM!
* **5-Minute Timeframe (`5m`, Default)**:
  - **Candle 1 (09:15:00 – 09:20:00 IST)**: Master Candle established at 09:20:00.
  - **Candle 2 (09:20:00 – 09:25:00 IST)**: Confirmation & SL Anchor established at 09:25:00 with standard $0.50\% - 1.00\%$ SL range.
  - **Candle 3+ Execution (09:25:01 IST onwards)**: Live ticks breaking trigger level fire entry orders starting at 09:25 AM.

### Daily Manual Watchlist Integration
* **Pre-Market Entry (< 09:15 AM)**: Handpicked stocks entered via the **Daily Watchlist tab** (`daily_manual_watchlist`) are preserved across the 09:15 AM automated scheduler, subscribed to live WebSocket ticks, and bound with calculated PDH/PDL levels.
* **Directional Bias Immunity**: Unlike automated screener stocks, manually selected stocks are **exempt from pre-selection directional bias**, allowing both BUY and SELL technical setups to execute cleanly without conflict.

### Step-by-Step Execution Rules (4 Core Rules)
1. **Rule 1 (Candle 2 Breaks Master High/Low — Confirmation Breakout)**:
   * When Master Candle forms:
   * **BUY**: If Candle 2 **breaks Master High** (`Candle2.High > Master.High`) and closes GREEN:
     - Candle 2 becomes the **Confirmation Candle** (and `Candle2.Low` is locked as the Stop-Loss anchor).
     - The trade is initiated when live price breaks **Confirmation High** (`LTP > Candle2.High`) in the 3rd candle.
   * **SELL**: If Candle 2 **breaks Master Low** (`Candle2.Low < Master.Low`) and closes RED:
     - Candle 2 becomes the **Confirmation Candle** (and `Candle2.High` is locked as the Stop-Loss anchor).
     - The trade is initiated when live price breaks **Confirmation Low** (`LTP < Candle2.Low`) in the 3rd candle.
2. **Rule 2 (Candle 2 Inside Master Range — Master High/Low Breakout Fallback)**:
   * When Master Candle forms:
   * **BUY**: If Candle 2 does **NOT break Master High** (`Candle2.High <= Master.High`):
     - Candle 2 serves as the SL Anchor (`SL = Candle2.Low`).
     - As soon as the next candle breaks **Master High** (`LTP > Master.High`), the trade is **immediately initiated on Master High breakout**!
   * **SELL**: If Candle 2 does **NOT break Master Low** (`Candle2.Low >= Master.Low`):
     - Candle 2 serves as the SL Anchor (`SL = Candle2.High`).
     - As soon as the next candle breaks **Master Low** (`LTP < Master.Low`), the trade is **immediately initiated on Master Low breakdown**!
3. **Rule 3 (Wait for Breakout & Strict Breakout-Candle Execution Guard)**:
   * The engine **waits** while price consolidates inside range for the Master/Confirmation level to break.
   * When the breakout candle breaks the trigger level, the trade MUST be initiated in that breakout candle.
   * If the breakout candle closes without trade execution, the setup is **cancelled and expired immediately** (no late entries on subsequent candles).
4. **Rule 4 (Vice-Versa for SELL / Breakdown)**:
   * Exact mirror symmetry applied to all SELL setups with SL anchored to Candle 2 High and breakdown triggered at Confirmation Low (Rule 1) or Master Low (Rule 2).

### Concrete Walkthrough Examples
```
Scenario A: 1-Minute Timeframe Execution (COFORGE | 1m Mode)
• Reference Levels: PDH = ₹1,850.00 | PDL = ₹1,800.00 | Close = ₹1,830.00
1. Candle 1 (09:15–09:16 AM Master): Opens at ₹1,855.00, closes GREEN at ₹1,865.00 (> PDH ₹1,850.00, High = ₹1,868.00, Low = ₹1,852.00) → Master BUY Established!
2. Candle 2 (09:16–09:17 AM SL Anchor): High = ₹1,870.00 (> Master High ₹1,868.00), Low = ₹1,864.00, Close = ₹1,869.00 GREEN (Range = 0.32% ≥ 0.05% adapted minSL) → Confirmation High set at ₹1,870.00, SL Anchor set at ₹1,864.00!
3. Candle 3 (09:17:05 AM Live Tick): Price breaks ₹1,870.00 → Bot fires BUY order at ₹1,870.50 with broker SL at ₹1,864.00!

Scenario B: 5-Minute Timeframe Execution (SBIN | 5m Mode)
• Reference Levels: PDH = ₹812.00 | PDL = ₹795.00 | Close = ₹800.00
1. Candle 1 (09:15–09:20 AM Master): Opens at ₹817.00, closes GREEN at ₹822.00 (> PDH ₹812.00, High = ₹824.00, Low = ₹815.00).
2. Candle 2 (09:20–09:25 AM Confirmation): High = ₹825.00 (> Master High ₹824.00), Low = ₹819.00 (Range = 0.73% in [0.5%, 1.0%]) → Confirmation High set at ₹825.00, SL Anchor at ₹819.00.
3. Candle 3 (09:25:15 AM Live Tick): Price breaks ₹825.00 → Bot fires BUY order at ₹825.20 with broker SL at ₹819.00!
```

---

## Strategy 3: Triple SuperTrend Multi-Index Options Selling Strategy (`OPTIONS_SUPERTREND`)

The **Triple SuperTrend Options Selling Strategy** executes autonomous Out-Of-The-Money (OTM) option selling based on 5-minute Triple SuperTrend trend direction across multiple configured indices dynamically via `OPTIONS_ACTIVE_INDICES` (e.g. `NIFTY 50`, `BANKNIFTY`, `SENSEX`, `FINNIFTY`, `MIDCPNIFTY`).

### Step-by-Step Execution Rules
1. **Multi-Index Dynamic Routing**: Operates concurrently on all active indices configured in `.env` (`OPTIONS_ACTIVE_INDICES=NIFTY 50,BANKNIFTY,SENSEX`):
   * **NIFTY 50**: Token `256265`, Spot `NSE`, Opts `NFO`, Base Lot `65`, Strike Step `50`, Expiry: Last Thursday.
   * **BANK NIFTY**: Token `260105`, Spot `NSE`, Opts `NFO`, Base Lot `15`, Strike Step `100`, Expiry: Last Thursday.
   * **BSE SENSEX**: Token `265`, Spot `BSE`, Opts `BFO`, Base Lot `20`, Strike Step `100`, Expiry: Last Friday.
   * **FINNIFTY**: Token `257801`, Spot `NSE`, Opts `NFO`, Base Lot `65`, Strike Step `50`, Expiry: Last Tuesday.
   * **MIDCPNIFTY**: Token `288009`, Spot `NSE`, Opts `NFO`, Base Lot `120`, Strike Step `25`, Expiry: Last Monday.
2. **Indicators & Non-Repainting Forward Evaluation**:
   * Calculates 3 SuperTrend lines on 5-minute index candles: `ST1 (10, 4.0)`, `ST2 (7, 3.0)`, `ST3 (7, 2.0)`.
   * Evaluated **ONLY on fully completed closed 5-minute candles** (`cTime <= nowFloored - 5m`), completely excluding live forming mid-candles.
3. **Directional Decisions & Master Candle Breakout**:
   * **`BULLISH`**: Completed Candle Close > All 3 SuperTrends $\rightarrow$ Establishes **Master Candle**. Trade triggers when live Index Spot breaches `MasterCandle.High + (MasterCandleBufferTicks * ₹0.05)` $\rightarrow$ Sell **`PE`** (Put Option) OTM below spot targeting entry premium.
   * **`BEARISH`**: Completed Candle Close < All 3 SuperTrends $\rightarrow$ Establishes **Master Candle**. Trade triggers when live Index Spot breaches `MasterCandle.Low - (MasterCandleBufferTicks * ₹0.05)` $\rightarrow$ Sell **`CE`** (Call Option) OTM above spot targeting entry premium.
   * **Master Candle Ratchet / Trailing**: If the next 5-minute candle closes without breaking the trigger, the new closed candle ratchets to become the new Master Candle (trigger updates to its High/Low ± tick buffer), continuing candle by candle as long as SuperTrend trend remains intact.
   * **Immediate Reversal Exit**: If an active position exists and SuperTrend flips opposite, the current position is exited **immediately** at candle close (`REVERSAL EXIT`). The reversal confirmation candle becomes the Master Candle for the opposite breakout.
4. **Strike Selection & Monthly Expiry Rollover**:
   * Scans live option chain to select strike closest to target premium (`argmin |LTP - TargetPremium|`, default ₹100.0 for NIFTY, ₹250.0 for BANKNIFTY/SENSEX).
   * Trades Monthly Expiry (`OPTIONS_EXPIRY_TYPE=MONTHLY`). When $\le 7$ days remain before expiry (`OPTIONS_NEXT_MONTH_DAYS=7`), automatically rolls over to Next Month's contract.
5. **Reversal Multiplier Scaling**:
   * Starts at 1x Lot. On each confirmed trend reversal across all 3 SuperTrends, multiplier increments: `1x → 2x → 3x → 4x` (capped at `OPTIONS_MAX_MULTIPLIER`).
6. **Direction-Aware SL Buffer & SuperTrend Tick Trailing Ratchet**:
   * **Initial SL with Buffer Ticks**:
     * SELL (Option Writing): `SL Trigger = Entry Premium * (1 + SLPct/100) + (SLBufferTicks * ₹0.05)` (Default 50% + 2 ticks = ₹0.10).
     * BUY (Option Buying): `SL Trigger = Entry Premium * (1 - SLPct/100) - (SLBufferTicks * ₹0.05)`.
     * *Purpose*: Protects against immediate market fills being stopped out by opening bid-ask spreads.
   * **SuperTrend Trailing SL (Option Price Chart)**:
     * Evaluated on completed 5m candle closes of the option contract using 3 SuperTrends (ST1, ST2, ST3).
     * SELL: `Candidate SL = HighestST + (TrailSLBufferTicks * ₹0.05)` (Default 30 ticks = ₹1.50).
     * BUY: `Candidate SL = LowestST - (TrailSLBufferTicks * ₹0.05)`.
     * *Fixed Ticks vs %*: Fixed 30 ticks (₹1.50) maintains consistent, dependable room as premium decays from ₹150 down to ₹15, preventing premature whipsaws that plague percentage-based buffers.
   * **Monotonic Ratchet**: SL trigger tightens down as premium drops, but remains strictly constant if premium bounces adversely.
7. **Timing Cutoffs**:
   * Last New Trade Time: `14:32:00 IST` (`OPTIONS_LAST_NEW_TRADE_TIME`).
   * Auto Square-Off Time: `15:13:00 IST` (`OPTIONS_AUTO_SQUARE_OFF_TIME`).

### Concrete Walkthrough Example
```
Instrument: NIFTY 50 (Spot: 24,750 | Base Lot: 65 | Target Premium: ₹100.00 | SL Buffer: 2 ticks | Trail: 30 ticks)
• Step 1 (09:20 AM Candle Close): ST1 (10, 4.0), ST2 (7, 3.0), ST3 (7, 2.0) all turn Green (BULLISH).
• Step 2 (Strike Selected): Scans chain → NIFTY 24600 PE trading at ₹98.50 is selected. Bot sells 65 qty (1x) at ₹98.50.
• Step 3 (Risk Anchors): Initial SL = ₹98.50 × 1.50 + (2 × ₹0.05) = ₹147.75 + ₹0.10 = ₹147.85.
• Step 4 (Mid-Day Decay & Trailing SL): Spot rallies; PE premium drops to ₹60.00.
  Option Chart SuperTrends: ST1 = ₹66.00, ST2 = ₹64.50, ST3 = ₹63.00 (Highest ST = ₹66.00).
  Candidate SL = ₹66.00 + (30 × ₹0.05) = ₹67.50.
  Since ₹67.50 < ₹147.85, SL ratchets down to ₹67.50! Broker SL order updated on Kite.
• Step 5 (11:15 AM Reversal to BEARISH): All 3 SuperTrends turn Red.
  Bot squares off PE at ₹45.00 (+₹3,477.50 profit) and sells 130 qty (2x) of 24800 CE at ₹115.00!
```

---

## Strategy 4: Fake Breakout Strategy (`FAKE_BREAKOUT`)

The **Fake Breakout Strategy** exploits opening gap exhaustion (4.0% to 8.0%) where aggressive retail traders get trapped on oversized opening gaps, triggering an immediate fade reversal.

### Step-by-Step Execution Rules
1. **Timeframe Selection**: Operates on **1-Minute (Default)** or **5-Minute** candles selectable directly via the UI (`FB_CANDLE_TIMEFRAME`).
2. **Opening Gap Constraints (09:15 AM IST)**:
   * **SELL Setup**: Opens above Yesterday's Close / PDH with Gap Up between **4.0% and 8.0%** (`4.0% <= GapUp <= 8.0%`, configurable via `FB_GAP_UP_MIN_PCT` and `FB_GAP_UP_MAX_PCT`).
   * **BUY Setup**: Opens below Yesterday's Close / PDL with Gap Down between **4.0% and 8.0%** (`4.0% <= GapDown <= 8.0%`, configurable via `FB_GAP_DOWN_MIN_PCT` and `FB_GAP_DOWN_MAX_PCT`).
3. **Master Candle (1st Candle 09:15 AM IST)**:
   * **SELL Setup**: Must close **RED** (`Close < Open`) with Upper + Lower wicks $\le 40\%$ (`FB_MASTER_MAX_WICK_PCT`).
   * **BUY Setup**: Must close **GREEN** (`Close > Open`) with Upper + Lower wicks $\le 40\%$ (`FB_MASTER_MAX_WICK_PCT`).
4. **Confirmation Candle (2nd Candle 09:16 AM)**:
   * **SELL Setup**: Must close **RED** (`Close < Open`), break Master Low (`Low < Master.Low`), and range $\le 1.0\%$ (`(High - Low) / Close * 100 <= 1.0%`).
   * **BUY Setup**: Must close **GREEN** (`Close > Open`), break Master High (`High > Master.High`), and range $\le 1.0\%$ (`(High - Low) / Close * 100 <= 1.0%`).
5. **Trade Execution (From 3rd Candle Onward)**:
   * Entries permitted strictly starting from the **3rd candle onward** (`candle_count >= 3`) until `FB_TRADE_END_TIME` (default `11:00:00 IST`).
   * **SELL Trigger**: Live tick `LTP <= Confirmation.Low`. Stop-Loss is fixed at **2nd Candle High** (`Confirmation.High * (1 + SLBufferPct)`).
   * **BUY Trigger**: Live tick `LTP >= Confirmation.High`. Stop-Loss is fixed at **2nd Candle Low** (`Confirmation.Low * (1 - SLBufferPct)`).

### Concrete Walkthrough Example
```
Stock: INFY (Yesterday Close = ₹1,500.00 | Timeframe: 1m)
• Step 1 (09:15 AM Master Candle): Opens at ₹1,575.00 (+5.0% Gap Up) and closes RED at ₹1,560.00 (High = ₹1,578.00, Low = ₹1,555.00, Wicks = 28% ≤ 40%).
• Step 2 (09:16 AM Confirmation Candle): Opens at ₹1,560.00, breaks Master Low (₹1,555.00), and closes RED at ₹1,550.00 (High = ₹1,562.00, Low = ₹1,548.00, Range = 0.90% ≤ 1.0%).
• Step 3 (Stop-Loss Locked): SL locked at 2nd Candle High = ₹1,562.00.
• Step 4 (09:17:15 AM 3rd Candle Entry): Live tick drops to ₹1,547.80 (breaks Confirmation Low ₹1,548.00) → Bot enters SELL INFY at ₹1,547.80 with SL at ₹1,562.00!
```

---

### Strategy 5: Vande Bharat Trap Strategy (`VANDE_BHARAT_TRAP`)

The **Vande Bharat Trap Strategy** capitalizes on opening false breakouts where the 1st candle breaks Previous Day High (PDH) or Low (PDL) but closes with an opposite body color (Fake Master), trapping counter-trend retail participants. When price subsequently breaches the Fake Master extreme, a genuine Vande Bharat Master candle is established, triggering high-probability momentum breakouts.

### Step-by-Step Execution Rules (5 Core Rules)
1. **Rule 1 (Fake Master Candle — 09:15 AM IST)**:
   * **BUY Trap**: 1st candle closes **above PDH** (`Close > PDH`), body must be **RED** (`Close < Open`), and range $\le 3.0\%$ (`VBT_FAKE_MASTER_MAX_PCT`).
   * **SELL Trap**: 1st candle closes **below PDL** (`Close < PDL`), body must be **GREEN** (`Close > Open`), and range $\le 3.0\%$ (`VBT_FAKE_MASTER_MAX_PCT`).
2. **Rule 2 (Genuine Master Formation)**:
   * A subsequent candle breaking **Fake Master High** (for BUY) or **Fake Master Low** (for SELL) establishes the **Genuine Vande Bharat Master Candle** (`MasterMaxPct` $\le 1.8\%$, `MasterMaxWickPct` $\le 40\%$).
3. **Rule 3 (2nd Candle SL Anchor & Confirmation / Master Fallback)**:
   * The single candle immediately following Genuine Master must have range between **0.5% and 1.0%** (`VBT_SL_MIN_PCT` to `VBT_SL_MAX_PCT`):
   * **Confirmation Breakout**: If Candle 2 breaks Master High/Low, Candle 2 becomes Confirmation with SL at Candle 2 Low (BUY) or High (SELL). Trigger price is **Confirmation High / Low**.
   * **Master Fallback**: If Candle 2 does NOT break Master High/Low, Candle 2 is only SL Anchor. Trigger price remains **Master High / Low** directly.
4. **Rule 4 (Wait for Breakout & Strict Breakout-Candle Execution Guard)**:
   * The engine **waits** while price consolidates inside range.
   * When a breakout candle breaks the trigger level, the trade MUST be initiated in that breakout candle.
   * If the breakout candle closes without trade execution, the setup is **cancelled and expired immediately at candle close** (no late entries on subsequent candles).
5. **Rule 5 (Mirror Symmetry for SELL)**:
   * Exact mirror symmetry applied to breakdown SELL setups with SL anchored at Candle 2 High and breakdown triggered at Confirmation Low or Master Low.

### Concrete Walkthrough Example
```
Stock: TCS (Yesterday Close = ₹3,450.00, PDH = ₹3,500.00, PDL = ₹3,400.00 | Timeframe: 5m)
• Step 1 (09:15 AM Fake Master): Opens at ₹3,520.00, High = ₹3,525.00, Low = ₹3,505.00, and closes RED at ₹3,508.00 (> PDH ₹3,500.00, Range = 0.57% ≤ 3.0%) → Fake Master BUY Setup Established!
• Step 2 (09:20 AM): Candle stays inside [₹3,505.00, ₹3,525.00].
• Step 3 (09:25 AM Genuine Master): Candle breaks Fake Master High (₹3,525.00) and closes at ₹3,532.00 (High = ₹3,535.00) → Genuine Master Candle Formed!
• Step 4 (09:30 AM 2nd Candle): High = ₹3,540.00 (> Master High ₹3,535.00), Low = ₹3,515.00 (Range = 0.70% in [0.5%, 1.0%]) → Candle 2 is Confirmation High (₹3,540.00), SL anchored at Low = ₹3,515.00!
• Step 5 (Breakout Execution): Live tick breaks ₹3,540.00 → Bot executes BUY TCS with SL anchored at ₹3,515.00! If breakout candle closes without trade, setup expires immediately.
```

---

## Strategy 6: EMA S5 Breakout Strategy (`EMAS5_BREAKOUT`)

The **EMA S5 Breakout Strategy** combines dynamic Exponential Moving Averages (**EMA 10** and **EMA 20**), sequential **'U'-Shape (BUY)** / **Inverted 'U'-Shape (SELL)** oval consolidation curves, configurable EMA Touch Buffer (0.1%), inside consolidation guards, and live breakout execution.

### Step-by-Step Execution Rules (9 Sequential Geometric & Mechanical Anchors)
1. **Timeframe Selection**: Operates on **1-Minute (Default)** or **5-Minute** candles selectable directly via the UI (`ES5_CANDLE_TIMEFRAME`).
2. **Anchor 1 — Starting Extreme (Left Rim Peak/Trough)**:
   * **BUY Setup ('U'-Shape)**: Identifies the Day Highest Peak formed before the pullback (e.g. 09:15 AM High).
   * **SELL Setup (Inverted 'U'-Shape)**: Identifies the Day Lowest Trough formed before the rally.
3. **Anchor 2 — Trough Low / Peak High (Bottom / Top of Oval Curve)**:
   * **BUY**: Identifies the lowest swing bottom formed *after* the Starting Peak.
   * **SELL**: Identifies the highest swing top formed *after* the Starting Trough.
401: 4. **Anchor 3 — Distance Guard (>= 5 Candles)**:
402:    * Distance between the swing extreme and candidate Master candle MUST be >= 5 completed candles (`ES5_RALLY_CANDLES`).
403: 5. **Anchor 4 — Min Bounce from Trough / Drop from Peak (>= 0.40%)**:
404:    * **BUY Rebound**: `(Candle.Close - TroughLow) / TroughLow * 100 >= 0.40%` (`ES5_MIN_REBOUND_PCT`). Set to 0.10% to allow Master candle right at trough pivot.
405:    * **SELL Drop**: `(PeakHigh - Candle.Close) / PeakHigh * 100 >= 0.40%`.
406: 6. **Anchor 4b — Min Morning Rally Above PDH / Drop Below PDL (>= 0.50%)**:
407:    * Master candle formation requires price to first expand beyond key previous day benchmark boundaries before the trace back curve begins.
408:    * **BUY Pre-Retrace Extension above PDH**: Before the trace back down to Trough Low happens, price must first go above PDH by at least `minRetracePct`:
409:      `Extension Above PDH % = ((PeakHighBeforeTrough - PDH) / PDH) * 100 >= minRetracePct` (Default: 0.50%, set to 0.20% for early setups, 0.0% to disable).
410:    * **SELL Pre-Retrace Extension below PDL**: Before the trace back up to Peak High happens, price must first drop below PDL by at least `minRetracePct`:
411:      `Extension Below PDL % = ((PDL - TroughLowBeforePeak) / PDL) * 100 >= minRetracePct` (Default: 0.50%, set to 0.0% to disable).
412:    * Setting `0.0%` completely disables the prior PDH/PDL expansion requirement, allowing pure dynamic EMA bounces anywhere on the chart.
413: 7. **Anchor 5 — Master Dynamic EMA / Level Touch, Range & Max Wick (%)**:
414:    * **BUY Master**: GREEN candle (`Close > Open`) whose Low comes within the configured **Touch Buffer** (Default 0.1%, `ES5_EMA_TOUCH_BUFFER_PCT`) of **at least ONE** of EMA 10, EMA 20, or PDH, and closes strictly **above ALL 3 levels** (EMA 10, EMA 20, and PDH) with Range <= 2.0% (`ES5_MASTER_MAX_PCT`), and total upper + lower wicks <= 40.0% (`ES5_MASTER_MAX_WICK_PCT`).
415:    * **SELL Master**: RED candle (`Close < Open`) whose High comes within Touch Buffer of **at least ONE** of EMA 10, EMA 20, or PDL, and closes strictly **below ALL 3 levels** (EMA 10, EMA 20, and PDL) with Range <= 2.0%, and total wicks <= 40.0%.
416: 8. **Anchor 6 — Universal Master Re-Anchoring & Extreme Invalidation Guard**:
417:    * **Universal Master Re-Anchoring**: If ANY subsequent closed candle independently satisfies all Master candle criteria (Green/Red, touches EMA 10/20 or PDH/PDL within buffer, closes above/below key levels, valid range & wick, valid U-Shape / Inverted U-Shape geometry), it **immediately re-anchors as the NEW Master candle** in that same bar (not mandatory to be an inside candle)! Re-anchoring immediately resets the inside consolidation counter to 0, ensuring setups seamlessly follow live price action without false timeouts.
418:    * **Master Extreme Invalidation**: If a subsequent candle breaches Master Low (for BUY) or Master High (for SELL) without independently qualifying as a Master candle, the setup is **immediately cancelled**.
419: 9. **Anchor 7 — Inside Consolidation & Confirmation Precedence**:
420:    * **Confirmation Precedence**: If a candle breaks Master High (BUY) or Master Low (SELL) with a valid confirmation body (Range <= confirmMaxPct, e.g. <= 1.0%), Confirmation takes precedence to arm the breakout trigger.
421:    * **Inside Consolidation Fallback**: Evaluated between Master and Confirmation candles. If a candle stays inside Master range without meeting Master criteria, it increments the inside counter (`insideCandleCounts++`). More than 1 inside candle (`ES5_MAX_INSIDE_CANDLES`) immediately invalidates the setup.
422: 10. **Anchor 8 — Strict Confirmation Candle Close, Color & Size Multiplier Guard**:
423:    * **BUY Confirmation**: Must break Master High (`High > Master.High`) AND MUST close strictly **ABOVE Master Low** (`Close > Master.Low`) with a **GREEN** body (`Close > Open`). Range <= 1.0% (`ES5_CONFIRM_MAX_PCT`) AND candle size <= 1.5x Master candle size (`ES5_CONFIRM_MASTER_MULTIPLIER`). If candle size > 1.5x Master size, it is disqualified as Confirmation and evaluated as a candidate **NEW Master Candle**!
424:    * **SELL Confirmation**: Must break Master Low (`Low < Master.Low`) AND MUST close strictly **BELOW Master High** (`Close < Master.High`) with a **RED** body (`Close < Open`). Range <= 1.0% AND candle size <= 1.5x Master candle size. If candle size > 1.5x Master size, it is disqualified as Confirmation and evaluated as a candidate **NEW Master Candle**!
11. **Anchor 9 — Active Breakout Waiting Window & Post-Confirmation Invalidation**:
     * **Live Breakout Trigger**: Evaluates sub-second real-time WebSocket ticks. Enters BUY at `LTP >= Confirmation.High` (SL at `Confirmation.Low * 0.999`, Target 1 at 1:2 RR) or SELL at `LTP <= Confirmation.Low` (SL at `Confirmation.High * 1.001`, Target 1 at 1:2 RR).
     * **Nested Child Setup Concurrency & Multi-Tier Triggers**: If subsequent inside candles form a nested Master or Confirmation candle (Child Setup) during the waiting window, the Parent Confirmation is strictly preserved. If the Child Master low is breached, only the child setup is dropped while the Parent Confirmation remains active. If Child Confirmation forms, both triggers remain active concurrently; whichever setup level is breached first by live market LTP takes the trade, and the other setup is cleared. If the Parent Setup expires while the Child Setup is fresh, the Child Setup is automatically promoted.
     * **Max Entry Distance / Freshness Guard**: Discards runaway triggers if price has moved too far beyond the trigger level (e.g. after mid-day server reboot) when `LTP > Confirmation.High * (1 + 0.35%)` for BUY or `LTP < Confirmation.Low * (1 - 0.35%)` for SELL (`ES5_MAX_ENTRY_DISTANCE_PCT`).
     * **Stale Setup Expiry Guard**: If breakout is not triggered within **6 candles** (30 min on 5m, 6 min on 1m) after Confirmation formation, the pending setup automatically expires and is reset (`maxSetupWaitCandles = 6`).
     * **Opposite Level Breach Invalidation**: If price drops below `Confirmation.Low` or `Master.Low` (for BUY) or rises above `Confirmation.High` or `Master.High` (for SELL) before triggering, the setup is **immediately cancelled**.
     * **Hard Timing Cutoff Invalidation**: No entries triggered at or after `11:00:00 IST` down to the exact second (`ES5_TRADE_END_TIME`). All pending in-memory setups are cleared on candle close at or after cutoff.
     * **Daily Trade Limit**: Enforces maximum **2 trades per stock per day** (`ES5_MAX_TRADES_PER_STOCK`).

### Concrete Walkthrough Examples

#### Example 1: 5-Minute Timeframe (`5m`) — APLAPOLLO on 28-Aug-2026
```
Stock: APLAPOLLO (28-Aug-2026 | Timeframe: 5m | EMA Touch Buffer: 0.1%)
• Step 1 (Starting Peak): 09:15 AM High = ₹2207.20.
• Step 2 (Trough Low): 09:15 AM Low = ₹2182.50 (Bottom of 'U'-Shape).
• Step 3 (Trade #1 Master Candle): 10:00 AM Master forms with Open: ₹2193.90, High: ₹2201.00, Low: ₹2193.40 (touches EMA 10 ₹2194.91 & EMA 20 ₹2194.69), Close: ₹2200.40 (+0.82% rebound from ₹2182.50 > 0.40% min).
• Step 4 (Confirmation): 10:05 AM Confirmation breaks Master High to ₹2205.00 and closes GREEN at ₹2204.60.
• Step 5 (Trade #1 Breakout Trigger): 10:10 AM live tick breaks Confirmation High at ₹2205.00! Initial SL: ₹2195.20, Target 1: ₹2224.59.
• Step 6 (Trade #2 Master Candle): 10:45 AM Master forms with Low: ₹2212.80 (within 0.1% buffer of EMA 10 ₹2210.70 limit ₹2212.91), Close: ₹2215.50 GREEN.
• Step 7 (Confirmation): 10:50 AM Confirmation closes GREEN at ₹2217.80 (High: ₹2219.00).
• Step 8 (Trade #2 Breakout Trigger): 11:00 AM live tick breaks Confirmation High at ₹2219.00!
```

#### Example 2: 1-Minute Timeframe (`1m`) — APLAPOLLO on 28-Aug-2026
```
Stock: APLAPOLLO (28-Aug-2026 | Timeframe: 1m | EMA Touch Buffer: 0.1%)
• Trade #1 (10:04 AM Trigger): Master at 10:02 AM (Close ₹2194.40 GREEN, touched EMA 10/20) → Confirmation at 10:03 AM (High ₹2199.00 GREEN) → Triggered at 10:04 AM at ₹2199.00!
• Trade #2 (10:16 AM Trigger): Master at 10:11 AM (Low ₹2202.00 was within 0.1% buffer of EMA 10 ₹2201.82, Close ₹2204.80 GREEN) → Confirmation at 10:12 AM (High ₹2208.30 GREEN) → Triggered at 10:16 AM at ₹2208.30! Surged to ₹2218.10!
```

---

## Stop-Loss & Target Management (All Strategies)
* **Risk Per Trade Position Sizing Formula**:
  The bot calculates the exact trade quantity dynamically according to user-configured **Risk Per Trade** (e.g. ₹500.0) and Stop-Loss distance (Risk Distance = abs(Entry Price - SL Price)):
  `Quantity = min(floor(Risk Per Trade / Risk Distance), floor(Capital Pool / Margin Per Share))`
  Where:
  * Margin Per Share = Entry Price / 5 (for 5x intraday MIS leverage).
  * Max Loss if SL Hit = Quantity * Risk Distance <= Risk Per Trade.
* **Risk Buffer**: The initial trade risk is buffered to prevent stops from triggering on market noise:
  * **Low Volume Breakout**: Uses a 0.1% buffer (configurable via UI `sl_buffer_pct`).
  * **Vande Bharat Breakout**: Uses a 0.1% buffer (configurable via UI `sl_buffer_pct`).
  * **Fake Breakout Trap**: Uses a 0.1% buffer (configurable via UI `sl_buffer_pct`).
  * **Vande Bharat Trap**: Uses a 0.1% buffer (configurable via UI `sl_buffer_pct`).
  * **EMA S5 Breakout**: Uses a 0.1% buffer (configurable via UI `es5_sl_buffer_pct`).
* **Stop-Loss (SL)**: Set at `Entry - Buffered Risk` (for Long) or `Entry + Buffered Risk` (for Short).
* **Target 1 (1:2 R:R)**: Set at `Entry + (Buffered Risk * RISK_REWARD_RATIO)` (for Long) or `Entry - (Buffered Risk * RISK_REWARD_RATIO)` (for Short).
* **Exit Scaling**:
  1. Once **Target 1** is hit, **50% of the position** is closed immediately at market price.
  2. The Stop-Loss for the remaining 50% of the position is moved to the **Entry Price** (breakeven cost-to-cost).
  3. If the remaining position is not stopped out, it is held until the market-close hard square-off override (configured by `AUTO_SQUARE_OFF_TIME`, default **03:20 PM IST**).
* **Partial Entry Fills**:
  If an entry order is cancelled (either due to candle window timeout or manually) and has a partial fill (`FilledQuantity > 0`):
  1. The bot does **not** close the trade; instead, it accepts the filled amount as the active position size.
  2. The position quantity in the Risk Manager is updated to the actual filled quantity.
  3. A broker-side Stop-Loss order is placed (or tracked internally) for the **updated quantity** at the precalculated SL price.
  4. The trade continues to execute normally.

---

## Analytical Suite: Intraday Expected Move & Option Delta Engine (`EXPECTED_MOVE`)

The application includes a real-time mathematical expected move and option sensitivity calculator available under the **`🎯 Expected Move`** dashboard tab and accessible via HTTP GET `/api/options/expected-move`.

### 1. Key Mathematical Models
* **India VIX Daily Volatility Range**:
  - `Daily % Move = India VIX / sqrt(365)`
  - `Daily Points = Spot Price * Daily % Move`
  - `Remaining Intraday Move = Daily Points * sqrt(Remaining Hours / 6.25)`
* **ATM Straddle Market Maker Bounds**:
  - `ATM Strike = Round(Spot / 50) * 50`
  - `Market Maker Expected Move = 0.85 * ATM Straddle Price (CE + PE)`
* **Option Sensitivity (Black-Scholes Delta & Theta)**:
  * **Delta**: Evaluated dynamically based on strike moneyness (0.50 ATM, 0.12 to 0.88 for OTM/ITM).
  * **Theta**: Time-decay loss per hour `-(LTP * 0.04) / Remaining Hours`.
  * **Premium Shift Table**: Instant projected contract prices for +50, +100, -50, and -100 point index shifts.

### 2. Strict Live Data Mandate
* All market inputs (NIFTY 50 Spot, India VIX Index, ATM Straddle Quotes, Option Contract LTP) are fetched **strictly from live Zerodha REST/WebSocket APIs** (`tb.kiteClient.GetQuote`), or if unquoted, queried directly from PostgreSQL database table `candles_5m`. Zero static price fallbacks or assumptions are permitted.

---

## Strategy 7: Options Multi-SuperTrend Reversal & Trailing Engine (`OPTIONS_SUPERTREND`)

The **Options Multi-SuperTrend Strategy** is a fully automated, non-directional intraday option-selling engine designed to capture systematic theta decay across major Indian benchmark indices (**NIFTY 50**, **BANKNIFTY**, **BSE SENSEX**, **FINNIFTY**, and **MIDCPNIFTY**). It pairs a non-repainting Triple SuperTrend trend-following model on 5-minute index candles with dynamic reversal lot scaling, live market buffer ticks, and a fixed-tick option price chart trailing stop-loss.

### 1. Multi-Timeframe Triple SuperTrend Trend Model
Evaluated strictly on **fully completed 5-minute candles** of the underlying index (e.g. NIFTY 50 spot):
* **ST1 (Fast Trend)**: Period 10, Multiplier 4.0 — Sensitive to rapid intraday momentum shifts.
* **ST2 (Medium Trend)**: Period 7, Multiplier 3.0 — Filters minor consolidation pullbacks.
* **ST3 (Slow Trend)**: Period 7, Multiplier 2.0 — Anchors the broader macro session trend.

#### Signal Rules:
* **BULLISH Signal**: When ST1, ST2, and ST3 **ALL confirm Green** (`Index Close > SuperTrend`) $\rightarrow$ Bot executes **SELL PE** (Short Out-of-the-Money Put Option).
* **BEARISH Signal**: When ST1, ST2, and ST3 **ALL confirm Red** (`Index Close < SuperTrend`) $\rightarrow$ Bot executes **SELL CE** (Short Out-of-the-Money Call Option).
* **Mixed / Neutral**: If the 3 SuperTrends disagree, no fresh entries are taken. Any existing position continues to be trailed.

#### Standardized 5m Candle Cleaning & Indicator Parity (`data.CleanOptions5mCandles`)
All consumers of 5-minute index candles (UI Chart Graph, Strategy Audit Analyzer, and Live Trading Engine) pass candles through `data.CleanOptions5mCandles`:
1. **Excludes Post-Cutoff Candles**: Automatically filters out post-cutoff EOD candles (such as 15:20, 15:25, 15:30 closing settlement ticks with zero volume or non-standard prices) that would otherwise distort the True Range (TR) and inflate the ATR.
2. **Floored Unix Deduplication**: Deduplicates candles by 5-minute floored Unix timestamps (`(tIST.Unix() / 300) * 300`).
3. **Exact Decimal Parity**: Guarantees that ST1, ST2, ST3, and Trend outputs match 100% between the chart visualizer, the strategy audit analyzer, and real-market live bot execution.

---

### 2. Trend Reversal & Position Square-Off Mechanics

When a 5-minute candle closes confirming an opposite trend across all 3 SuperTrends (e.g. flipping from BULLISH to BEARISH):

1. **Instant Square-Off**: The bot immediately covers the active short option position (`BUY` market order).
2. **SL Order Cancellation**: The broker exchange Stop-Loss (`SL-M`) order for the old position is immediately cancelled.
3. **P&L Persistence**: Realized P&L, exit price, and exact holding duration are saved in PostgreSQL (`trades` table) with exit reason `"REVERSAL EXIT"`.
4. **Strike Sourcing**: The bot scans the live option chain for the new opposite trend (e.g. Call options) to select the strike closest to the target premium (default ₹100.00).
5. **Reversal Multiplier Entry**: A fresh short position is opened in the new direction with scaled quantity, and a new Stop-Loss is attached.

---

### 3. Base Lot Size (Qty) & Dynamic Reversal Lot Scaling

The position size for every trade is governed by:
$$\text{Trade Quantity} = \text{Base Lot Size (Qty)} \times \text{Current Multiplier}$$

#### Configuration Walkthrough: Base Lot Size = 130 Qty (2 Lots of NIFTY 50)
For NIFTY 50 (where 1 lot = 65 Qty), setting **Base Lot Size = 130** means each baseline unit is **2 lots**. When **Multiplier on Reversal** is enabled with **Max Lot Multiplier Cap = 4x**:

| Trade Sequence | Market Action | Multiplier | Quantity Formula | Total Quantity | Total Lots (NIFTY) |
| :--- | :--- | :---: | :---: | :---: | :---: |
| **Trade 1** | Initial Triple ST Entry (e.g. SELL PE) | **$1\times$** | $130 \times 1$ | **130 Qty** | **2 Lots** |
| **Trade 2** | 1st Reversal (Triple ST flips to BEARISH $\rightarrow$ SELL CE) | **$2\times$** | $130 \times 2$ | **260 Qty** | **4 Lots** |
| **Trade 3** | 2nd Reversal (Triple ST flips to BULLISH $\rightarrow$ SELL PE) | **$3\times$** | $130 \times 3$ | **390 Qty** | **6 Lots** |
| **Trade 4** | 3rd Reversal (Triple ST flips to BEARISH $\rightarrow$ SELL CE) | **$4\times$ (Cap)** | $130 \times 4$ | **520 Qty** | **8 Lots** |
| **Trade 5+** | Any subsequent reversals | **$4\times$ (Capped)** | $130 \times 4$ | **520 Qty** | **8 Lots** |

#### Multiplier On vs Off:
* **Multiplier on Reversal = ON (Default)**: Scales lot sizes step-by-step ($130 \to 260 \to 390 \to 520\text{ Qty}$) on consecutive reversals to recover drawdown from whipsaws.
* **Multiplier on Reversal = OFF**: Disables scaling entirely. Every single reversal trades flat at baseline: strictly **130 Qty (2 lots)**.

#### Stop-Loss Hit Multiplier Reset & Cooldown Guard:
* If an active trade gets stopped out by Stop-Loss:
  1. The multiplier **immediately resets back to $1\times$** ($130$ Qty / 2 lots) to prevent aggressive compounding of losses.
  2. The bot enters cooldown (`awaitingReversal = true`): it will **NOT** re-enter in the same trend direction. It waits in cash until a complete opposite trend reversal confirms.

---

### 4. Stop-Loss (SL) Calculation & Trailing Mechanics

#### 1. Direction-Aware Initial Stop-Loss with Buffer Ticks:
To avoid accidental trigger on immediate post-fill bid-ask spread jumps, the initial SL incorporates direction-aware buffer ticks (`OPTIONS_SL_BUFFER_TICKS`, default 2 ticks = ₹0.10):
* **For SELL (Option Writing)**:
  $$\text{SL Trigger Price} = \text{Entry Premium} \times \left(1 + \frac{\text{SL\_PCT}}{100}\right) + (\text{SL\_BUFFER\_TICKS} \times 0.05)$$
  *Example:* Sold at ₹100.00 with 50% SL and 2 buffer ticks:
  $$\text{SL Price} = 100.00 \times 1.50 + (2 \times 0.05) = ₹150.10$$
* **For BUY (Option Buying)**:
  $$\text{SL Trigger Price} = \text{Entry Premium} \times \left(1 - \frac{\text{SL\_PCT}}{100}\right) - (\text{SL\_BUFFER\_TICKS} \times 0.05)$$

#### 2. 5-Minute Candle-Close Dynamic SuperTrend Trailing SL:
At the close of every 5-minute candle, the same 3 SuperTrends (ST1, ST2, ST3) are calculated directly on the **traded option contract's 5m candles**. A fixed tick buffer (`OPTIONS_TRAIL_SL_BUFFER_TICKS`, default 30 ticks = ₹1.50) is added above the highest SuperTrend:
$$\text{Candidate SL} = \max(\text{ST1}, \text{ST2}, \text{ST3}) + (\text{OPTIONS\_TRAIL\_SL\_BUFFER\_TICKS} \times 0.05)$$

* **Why Fixed Ticks Instead of Percentage?**
  As option premium decays through theta (e.g. from ₹150 down to ₹15), a percentage buffer shrinks drastically (5% of ₹15 is only ₹0.75, which is easily hit by normal bid-ask spread). A fixed 30-tick buffer (₹1.50) maintains consistent, dependable breathing room throughout the entire lifecycle of the trade.

#### 3. Non-Inversion Ceiling / Floor Guard:
In fast-moving markets or sudden candle spikes where candidate SL falls at or below current market price:
* **For SELL**:
  $$\text{minValidSL} = \max(\text{lastCandle.Close}, \text{activePosition.LatestPrice}) + 0.10$$
  $$\text{Trailed SL} = \max(\text{Candidate SL}, \text{minValidSL})$$
* *Safety Guarantee:* Trailed SL is mathematically guaranteed to stay at least 2 ticks above current market price, completely preventing exchange order rejections or instantaneous self-triggers.

#### 4. Monotonic Ratchet Invariant:
* Trailed SL only moves in the profitable direction (downward for short option).
* If premium bounces or moves sideways, $\text{Candidate SL} > \text{Current SL} \rightarrow$ **Rejected!** The SL strictly remains locked at its tightest historical level.

#### 5. Live Broker Exchange SL Synchronization:
* Whenever the SL ratchets tighter at candle close, the bot immediately invokes `ModifyOptionSLOrder` on Zerodha Kite exchange (`replaceBrokerSLOnPartialExit`) to synchronize the live broker-side `SL-M` trigger price.

#### 6. Continuous 1-Second WebSocket Tick Breach:
* Real-time WebSocket ticks are monitored continuously via `CheckTick(ltp)`.
* If $\text{Tick LTP} \ge \text{SL Trigger Price}$, the position is closed at market price instantly, multiplier resets to $1\times$, and cooldown activates.

---

## Risk Framework


| Parameter | Default Value | Description |
| :--- | :--- | :--- |
| `ACTIVE_STRATEGIES` | `LOW_VOLUME,VANDE_BHARAT,OPTIONS_SUPERTREND` | Comma-separated list of active strategies to execute |
| `LV_CANDLE_TIMEFRAME` | `5m` | Configurable candle timeframe for Low Volume Breakout (`1m` / `5m`) |
| `VB_CANDLE_TIMEFRAME` | `5m` | Configurable candle timeframe for Vande Bharat Momentum (`1m` / `5m`) |
| `FB_CANDLE_TIMEFRAME` | `1m` | Configurable candle timeframe for Fake Breakout (`1m` / `5m`) |
| `VBT_CANDLE_TIMEFRAME` | `5m` | Configurable candle timeframe for Vande Bharat Trap (`1m` / `5m`) |
| `ES5_CANDLE_TIMEFRAME` | `1m` | Configurable candle timeframe for EMA S5 Breakout (`1m` / `5m`) |
| `LV_TRADE_END_TIME` | `10:45:00` | Trade entry cutoff time (IST) for Low Volume Breakout |
| `VB_TRADE_END_TIME` | `11:00:00` | Trade entry cutoff time (IST) for Vande Bharat Momentum |
| `FB_TRADE_END_TIME` | `11:00:00` | Trade entry cutoff time (IST) for Fake Breakout Trap |
| `VBT_TRADE_END_TIME` | `11:00:00` | Trade entry cutoff time (IST) for Vande Bharat Trap |
| `ES5_TRADE_END_TIME` | `11:00:00` | Trade entry cutoff time (IST) for EMA S5 Breakout |
| `MARKET_TREND_ALIGNMENT_ENABLED` | `false` | Global market trend alignment filter enforcing trade direction with NIFTY 50 EMA |
| `MARKET_TREND_NIFTY_EMA_PERIOD` | `20` | NIFTY 50 EMA period used for market trend alignment (default: 20 EMA) |
| `VB_ENFORCE_MARKET_TREND` | `false` | Enforce market trend alignment for Vande Bharat Momentum |
| `LV_ENFORCE_MARKET_TREND` | `false` | Enforce market trend alignment for Low Volume Pullback |
| `ES5_ENFORCE_MARKET_TREND` | `false` | Enforce market trend alignment for EMA S5 Breakout |
| `VBT_ENFORCE_MARKET_TREND` | `false` | Enforce market trend alignment for Vande Bharat Trap |
| `FB_ENFORCE_MARKET_TREND` | `false` | Enforce market trend alignment for Fake Breakout |
| `ES5_RALLY_CANDLES` | `5` | Minimum candle count distance between swing extreme and Master candle (2 for V-shape, 5 for U-shape) |
| `ES5_MIN_REBOUND_PCT` | `0.45%` | Min bounce % from trough (BUY) or drop from peak (SELL) to Master close (set 0.10% for trough pivot) |
| `ES5_MIN_PDH_PDL_RETRACE_PCT` | `0.50%` | Min morning rally % above PDH (BUY) or drop below PDL (SELL) before pullback (0.0% to disable) |
| `ES5_ARC_BOUNCE_TOLERANCE_PCT` | `0.30%` | Arc pullback/bounce tolerance % to check secondary swing retest |
| `ES5_MASTER_MAX_PCT` | `2.0%` | Maximum range % for Master candle |
| `ES5_MASTER_MAX_WICK_PCT` | `40.0%` | Maximum upper + lower wick % for Master candle |
| `ES5_MAX_INSIDE_CANDLES` | `1` | Maximum inside candles allowed between Master and Confirmation |
| `ES5_CONFIRM_MAX_PCT` | `1.0%` | Maximum range % for Confirmation candle |
| `ES5_CONFIRM_MASTER_MULTIPLIER` | `1.5x` | Maximum confirmation candle size ratio of Master candle size before disqualification & new Master re-anchoring |
| `ES5_CONFIRM_MASTER_MIN_SIZE_PCT` | `0.4%` | Minimum confirmation candle range % required before enforcing Master size multiplier (exempts small candles <= 0.4%) |
| `ES5_EMA_TOUCH_BUFFER_PCT` | `0.1%` | Maximum allowable distance % from candle to dynamic EMA 10/20 |
| `ES5_MAX_ENTRY_DISTANCE_PCT` | `0.35%` | Max entry distance / freshness threshold beyond confirmation price |
| `ES5_BREAKOUT_BUFFER_PCT` | `0.05%` | Minimum breakout buffer % beyond Confirmation High/Low (min ₹0.05 / 1 tick) |
| `ES5_MAX_SETUP_WAIT_CANDLES` | `6` | Max candles to wait for breakout after confirmation before stale setup expiry |
| `ES5_MAX_TRADES_PER_STOCK` | `2` | Maximum daily executions per symbol for EMA S5 Breakout |
| `ES5_SL_USE_MASTER_CANDLE` | `false` | When true, calculates Stop-Loss and quantity sizing from the Master candle instead of the Confirmation candle |
| `VBT_FAKE_MASTER_MAX_PCT` | `3.0%` | Max range % for 1st Fake Master candle (09:15 AM) |
| `VBT_MASTER_MAX_PCT` | `1.8%` | Max range % for Master candle and price move from PDH/PDL |
| `VBT_SL_MIN_PCT` | `0.5%` | Min range % for 2nd candle (SL Anchor) |
| `VBT_SL_MAX_PCT` | `1.0%` | Max range % for 2nd candle (SL Anchor) |
| `VBT_MASTER_MAX_WICK_PCT` | `40.0%` | Max upper + lower wick % for Master candle |
| `RISK_PER_TRADE` | `₹500.0` | Maximum currency loss allocated per single trade (`Quantity = floor(Risk / SL_Distance)`) |
| `INITIAL_CAPITAL` | `₹1,00,000` | Base portfolio size |
| `MAX_OPEN_POSITIONS` | `3` | Maximum concurrent open positions active simultaneously in Equity |
| `MAX_TRADES_PER_DAY` | `20` | Maximum Equity executions allowed per session (Options excluded) |
| `OPTIONS_MAX_TRADES_PER_DAY`| `10` | Independent maximum daily Options trades allowed per index |
| `OPTIONS_ACTIVE_INDICES` | `NIFTY 50,BANKNIFTY,SENSEX,FINNIFTY,MIDCPNIFTY` | Comma-separated active indices to trade concurrently |
| `OPTIONS_LIVE_INDICES` | `(empty)` | Comma-separated indices for LIVE broker trading (unlisted run in PAPER mode, 'ALL' for all) |
| `BOT_RESTART_ALLOWED_BEFORE` | `09:15` | Pre-market cutoff time (IST) for UI bot restarts |
| `BOT_RESTART_ALLOWED_AFTER` | `15:45` | Post-market cutoff time (IST) for UI bot restarts (locked during market hours) |
| `SUPERTREND_ST1_FACTOR` | `4.0` | Multiplier for SuperTrend 1 (ST1: 10, 4.0) |
| `SUPERTREND_ST2_FACTOR` | `3.0` | Multiplier for SuperTrend 2 (ST2: 7, 3.0) |
| `SUPERTREND_ST3_FACTOR` | `2.0` | Multiplier for SuperTrend 3 (ST3: 7, 2.0) |
| `OPTIONS_BASE_LOT_SIZE` | `65` | Default base option lot size in quantity (1x Lot = 65 Qty) |
| `OPTIONS_MAX_QUANTITY_MULTIPLIER` | `4` | Maximum lot size multiplier cap for options trading |
| `OPTIONS_LAST_NEW_TRADE_TIME` | `14:30:00` | Cutoff time (IST) after which no new option trades are taken |
| `OPTIONS_AUTO_SQUARE_OFF_TIME` | `15:15:00` | EOD auto square-off cutoff time (IST) for options |
| `OPTIONS_SL_PCT` | `50.0` | Option stop-loss percentage (50% premium increase) |
| `OPTIONS_SL_BUFFER_TICKS` | `2` | Direction-aware live market SL buffer ticks (2 ticks = ₹0.10) |
| `OPTIONS_TRAIL_SL_BUFFER_TICKS` | `30` | SuperTrend option price chart trailing SL buffer ticks (30 ticks = ₹1.50) |
| `OPTIONS_MASTER_CANDLE_BUFFER_TICKS` | `0` | Spot price buffer ticks above High / below Low on Master Candle breakout (0 = exact High/Low, 1 tick = ₹0.05) |
| `OPTIONS_ENABLE_INDEX_OI` | `false` | Confirm 5m Option SuperTrend entries using 100-pt box & 3-Strike Change in OI instead of waiting for Master Candle breakout |
| `OPTIONS_LIVE_TRADING` | `false` | Enable live option execution on Zerodha exchange |
| `AUTO_SQUARE_OFF_TIME` | `15:15:00` | Dynamic market-close hard square-off time (IST) for equity |
| `ENTRY_LIMIT_MODE` | `DIRECT_LIMIT` | Execution entry mode (`DIRECT_LIMIT`, `RETEST_BAND`, or `MARKET`). Mutually exclusive active mode configured via UI |
| `ENTRY_LIMIT_ANCHOR` | `CONFIRMATION_CANDLE` | Base anchor price for equity limit entries (`CONFIRMATION_CANDLE` or `LTP`) |
| `ENTRY_LIMIT_OFFSET_TICKS` | `-2` | Price offset in ticks relative to anchor (-ve for discount retest, +ve for breakout) |
| `ENTRY_LIMIT_MAX_CHASE_TICKS` | `5` | Max allowable breakout chase ticks beyond candle boundary before skipping trade in `RETEST_BAND` mode |
| `ENTRY_LIMIT_TIMEOUT_SEC` | `60` | Pending entry limit order timeout in seconds before cancellation if unfilled |
| `MAX_CAPITAL_PER_TRADE` | `₹20,000` | Max cash allocation per trade setup |
| `MAX_DAILY_LOSS_AMOUNT` | `₹10,000` | Max portfolio loss limit (Circuit breaker) |
| `MAX_LOSS_STREAKS` | `3` | Stop trading after N consecutive losses |
| `MAX_HOLDING_TIME_MIN` | `30` | Max holding time minutes for MIS positions |
| `MANUAL_TRADE_SYNC_ENABLED` | `true` | Enable periodic background sync of manual trades from Zerodha |
| `MANUAL_TRADE_POLL_MINUTES` | `5` | Polling schedule interval (minutes) for manual trades sync |
| `MANUAL_TRADE_ATTACHED_RR_STRATEGY` | `PARTIAL_BOOK_COST_SL` | Attached risk-reward strategy for manual trades (`PARTIAL_BOOK_COST_SL` or `DYNAMIC_TRAILING_SL`) |
| `MANUAL_TRADE_RR_RATIO` | `2.0` | Target 1 Risk:Reward multiplier (1:X) for partial book |
| `MANUAL_TRADE_PARTIAL_EXIT_PCT` | `50.0` | Quantity percentage to book at Target 1 |
| `MANUAL_TRADE_DEFAULT_SL_PCT` | `1.5` | Fallback SL percentage if no active broker SL order exists |
| `MANUAL_TRADE_MOVE_SL_TO_COST` | `true` | Move SL to Cost (+ buffer) upon reaching Target 1 |
| `MANUAL_TRADE_COST_BUFFER_PCT` | `0.05` | Buffer percentage added to Entry Price when moving SL to cost |
| `STRATEGY_WATCHLIST_SIZE` | `10` | Target watchlist portfolio size per strategy |
| `WATCHLIST_MAX_PCT_CHANGE` | `100.0%` | Max percentage change to allow watchlist inclusion |

---

## 🎯 Universal Stock Selection Strategies (12 Modular Selectors)

The bot supports 12 modular stock selection strategies that can be attached to any trading strategy (`EMAS5_BREAKOUT`, `VANDE_BHARAT`, `VANDE_BHARAT_TRAP`, `LOW_VOLUME`, `FAKE_BREAKOUT`) via UI configuration. Every configured selector executes automated sourcing, startup state reconstruction, UI settings synchronization, and live tick evaluation.

| Selector Code | Display Name | Priority Rank | Default Size | Description & Sourcing Mechanism |
| :--- | :--- | :--- | :--- | :--- |
| `PDH_PDL` | PDH-PDL Breakout | 1 | 10 | Ranks F&O universe by proximity to / breakout of Previous Day High & Low levels. |
| `ATH_ATL` | ATH-ATL Breakout | 2 | 5 | Multi-year all-time high/low expansion candidates sourced from quant scanner / historical daily candles. |
| `52WH_52WL` | 52WH-52WL Breakout | 3 | 5 | Annual 52-week boundary breakout and expansion candidates from daily scanner. |
| `NEWS` | News Momentum | 4 | 5 | Corporate catalyst and regular sentiment news momentum candidates from database / daily watchlists. |
| `HIGH_IMPACT_NEWS` | High Impact News | 5 | 5 | Breaking macroeconomic and high-impact corporate news events. |
| `RESULT` | Results Calendar | 6 | 5 | Quarterly financial earnings announcements and earnings season momentum candidates. |
| `FO` | F&O Momentum | 7 | 10 | Top percentage gainers/losers across the active National Stock Exchange (NSE) F&O universe. |
| `SECTOR` | Sector Allocation | 8 | 10 | Top performing sector rotation allocation based on weighted constituent performance. |
| `QUANT_SCANNER` | Quant Scanner | 9 | 10 | Multi-factor quant scanner candidates (momentum, volume expansion, RSI, ATR). |
| `PT_SCREENER` | PT Screener | 10 | 5 | Price Action Trend screener universe candidates from pre-selection and database watchlists. |
| `PT_ADVANCE` | PT Advance | 11 | 5 | Advanced technical trend continuation candidates. |
| `OTHERS` | Others / Custom | 12 | 5 | Discretionary / custom momentum candidates. |

### Universal Routing Across All Scenarios
1. **Automated Schedulers (`runAutomatedStockSelection`)**: All 12 selectors have concrete `Selector` implementations via `selection.GetSelectorInstance()`. Newly scanned candidates and existing active watchlist candidates are merged without dropping non-FO/non-SECTOR stocks.
2. **Startup State Reconstruction (`reconstructStateFromWatchlistDB`)**: Today's `daily_watchlists` rows are reconstructed and cross-referenced with `strategyMultiSelMap` so all attached stocks are immediately enrolled and levels are bound.
3. **UI Settings Live Synchronization (`ReconcileStrategyWatchlists`)**: Saving `attached_stock_selections` in the UI immediately re-synchronizes in-memory watchlists and level bindings.
4. **Tick-by-Tick Evaluation Fallback Guard (`engine.go`)**: Real-time tick loop verifies symbol provenance against the strategy's attached selections to guarantee zero dropped trades.

---

## API Endpoints

### Monitoring

---

## 🎯 Quant Stock & News Scanner (`QUANT_SCANNER`)

The application includes a production-grade **Quant Stock & News Scanner** located in [`scanner/`](scanner) that scans all ~207 F&O constituent stocks concurrently to generate intraday/swing trading signals powered by technical breakouts and real-time news sentiment.

---

### 1. News RSS Aggregation & Recency Window

The news engine ([`scanner/news.go`](scanner/news.go)) collects financial news headlines dynamically without requiring paid third-party APIs:

* **Sources**:
  1. **Yahoo Finance RSS**: `https://finance.yahoo.com/rss/headline?s=<SYMBOL>.NS`
  2. **Google News RSS (Fallback/Augment)**: `https://news.google.com/rss/search?q=<SYMBOL>+stock+India&hl=en-IN&gl=IN&ceid=IN:en`
* **Item Cap & Recency**:
  - RSS feeds return items sorted by publication date (`pubDate`).
  - The engine limits context to the **top 5 most recent live headlines** per stock.
  - Depending on company news frequency, these 5 headlines represent news published over the **last 1 to 3 days (24 to 72 hours)**.

---

### 2. Headline Sentiment Analysis Engine

In [`scanner/news.go`](scanner/news.go#L129), `analyzeSentiment(text string)` classifies every headline by evaluating financial domain keywords:

* **Bullish Keywords (+1 point each)**:
  `profit`, `surge`, `gain`, `upgrade`, `order`, `rally`, `growth`, `record`, `expansion`, `bullish`, `jump`, `high`, `buy`, `outperform`, `revenue`, `dividend`, `acquisition`, `win`, `approval`
* **Bearish Keywords (-1 point each)**:
  `loss`, `fall`, `drop`, `downgrade`, `penalty`, `slump`, `decline`, `bearish`, `plunge`, `low`, `sell`, `underperform`, `investigation`, `strike`, `fraud`, `warning`, `cut`, `default`
* **Aggregate Classification**:
  - If $\text{Positive Headlines} > \text{Negative Headlines} \rightarrow$ Overall Sentiment = **`POSITIVE`**
  - If $\text{Negative Headlines} > \text{Positive Headlines} \rightarrow$ Overall Sentiment = **`NEGATIVE`**
  - Otherwise $\rightarrow$ Overall Sentiment = **`NEUTRAL`**

---

### 3. Quantitative Decision Engine & Scoring Model

In [`scanner/scanner.go`](scanner/scanner.go#L277), `computeQuantDecision()` calculates a **Quant Confidence Score (0.0 to 100.0)** starting from a base score of **50.0**:

$$\text{Confidence Score} = 50.0 + \text{Breakout Weight} + (\text{3-Day \% Change} \times 3.5) + \text{News Sentiment Weight} + \text{Volume Surge Bonus}$$

#### Mathematical Weighting Breakdown:

| Factor | Condition | Score Adjustment | Weight Contribution |
| :--- | :--- | :--- | :--- |
| **Technical Breakout** | `MONTHLY_HIGH_BREAK` ($\ge$ 20-Day High) | $+25.0$ pts | **40%** |
| | `WEEKLY_HIGH_BREAK` ($\ge$ 5-Day High) | $+15.0$ pts | |
| | `MONTHLY_LOW_BREAK` ($\le$ 20-Day Low) | $-25.0$ pts | |
| | `WEEKLY_LOW_BREAK` ($\le$ 5-Day Low) | $-15.0$ pts | |
| **Multi-Day Momentum** | 3-Day % Price Change (`pct3D`) | $\text{pct3D} \times 3.5$ pts | **30%** |
| **News Sentiment** | News Sentiment == `POSITIVE` | $+10.0$ pts | **20%** |
| | News Sentiment == `NEGATIVE` | $-10.0$ pts | |
| **Volume Surge Multiplier** | $\text{Volume 1D} / \text{20-Day ADV} \ge 1.5x$ | $+5.0$ pts (Bull) / $-5.0$ pts (Bear) | **10%** |

#### Macro Benchmarks & Commodities (Option / Futures Signals):

* **📌 NIFTY 50 Index**:
  - Score $\ge 60.0 \rightarrow$ **`SELL PE 300-OTM (BULLISH)`**
  - Score $\le 40.0 \rightarrow$ **`SELL CE 300-OTM (BEARISH)`**
  - Score $40.1 - 59.9 \rightarrow$ **`NO OPTION SELL (NEUTRAL)`**
* **🥇 GOLD Commodity (MCX)**:
  - Score $\ge 60.0 \rightarrow$ **`BUY GOLD FUT / PE SELL`**
  - Score $\le 40.0 \rightarrow$ **`SELL GOLD FUT / CE SELL`**
  - Score $40.1 - 59.9 \rightarrow$ **`NO GOLD TRADE`**
* **🛢️ CRUDE OIL Commodity (MCX)**:
  - Score $\ge 60.0 \rightarrow$ **`BUY CRUDE FUT / PE SELL`**
  - Score $\le 40.0 \rightarrow$ **`SELL CRUDE FUT / CE SELL`**
  - Score $40.1 - 59.9 \rightarrow$ **`NO CRUDE TRADE`**

#### Action Threshold Matrix:

| Confidence Score | Quant Direction | Recommended Action | Strategy Execution |
| :--- | :--- | :--- | :--- |
| **$\ge 75.0$** | **`STRONG_BULLISH`** | `BUY_ON_DIP` | High-priority Long entry |
| **$60.0 - 74.9$** | **`BULLISH`** | `ACCUMULATE` | Standard Long entry |
| **$40.1 - 59.9$** | **`NEUTRAL`** | `WATCHLIST_ONLY` | Hold on watchlist |
| **$25.1 - 40.0$** | **`BEARISH`** | `REDUCE_LONG` | Trim existing Long positions |
| **$\le 25.0$** | **`STRONG_BEARISH`** | `SHORT_ON_RALLY` | High-priority Short entry |

---

### 4. Code-Level Execution Flow (Step-by-Step)

```mermaid
sequenceDiagram
    autonumber
    participant Sched as Main Scheduler / API
    participant Scan as QuantScanner (scanner.go)
    participant Sec as SecurityMaster (data/)
    participant News as NewsAggregator (news.go)
    participant DB as TimescaleDB (queries.go)

    Sched->>Scan: RunScan(ctx)
    Scan->>Sec: GetFOStocks(ctx) [Fetch ~207 F&O Tokens]
    Sec-->>Scan: Map[symbol]token
    
    loop Concurrent Workers (Semaphore pool = 10)
        Scan->>Scan: analyzeStock(symbol, token)
        Scan->>DB: GetRecentCandlesByToken(token, 300)
        Scan->>Scan: Check 20D/5D High-Low Breakouts & 3D % Momentum
        Scan->>News: FetchNewsForStock(symbol)
        News->>News: fetchRSS() [Yahoo Finance + Google News]
        News->>News: analyzeSentiment() [Keyword Dictionary Match]
        News-->>Scan: Top 5 items, Summary, Overall Sentiment
        Scan->>Scan: computeQuantDecision(Breakout, Direction, 3D%, Sentiment)
    end

    Scan->>DB: SaveQuantScanResults(ctx, results)
    Sched-->>DB: Query /api/scanner/results
```

1. **Initialization ([`main.go`](main.go))**: `QuantScanner` is instantiated with `NewsAggregator`, `Database`, and `SecurityMaster`.
2. **Universe Fetching ([`scanner/scanner.go: RunScan`](scanner/scanner.go#L48))**: Retrieves all active F&O constituent tokens from `SecurityMaster.GetFOStocks()`.
3. **Parallel Stock Analysis ([`scanner/scanner.go: analyzeStock`](scanner/scanner.go#L89))**: Uses a worker pool of 10 concurrent goroutines to analyze daily candle history (60 days) and compute 20-day high/low breakouts, 3-day momentum, and range expansion.
4. **News Scraping & Parsing ([`scanner/news.go: fetchRSS`](scanner/news.go#L84))**: Performs HTTP GET requests to Yahoo/Google News RSS feeds, unmarshals XML into `RSSItem` structs, and extracts publication timestamps.
5. **Sentiment Scoring ([`scanner/news.go: analyzeSentiment`](scanner/news.go#L129))**: Evaluates each headline against positive/negative financial keyword lists and determines overall stock news sentiment.
6. **Quant Decision Synthesis ([`scanner/scanner.go: computeQuantDecision`](scanner/scanner.go#L244))**: Merges breakout type, price momentum %, and news sentiment into a final Quant Confidence Score and recommended action.
7. **Database Storage ([`data/queries.go: SaveQuantScanResults`](data/queries.go#L105))**: Upserts all scan results into the `quant_scan_results` table in TimescaleDB for persistent retrieval.
8. **REST & Web Dashboard Rendering ([`handlers.go`](handlers.go#L425), [`index.html`](index.html))**: Endpoints `/api/scanner/results` and `/api/scanner/run` expose results directly to the web UI dashboard scanner tab.

### API Endpoints

```http
GET  /api/scanner/results - Get latest F&O breakout & momentum scan results
POST /api/scanner/run     - Trigger an immediate manual scan run across all 207 F&O stocks
```

## Error Handling

| Error | Handling |
|-------|----------|
| HTTP 429 (Rate limit) | Exponential backoff |
| HTTP 401 (Auth failed) | Token refresh + retry |
| HTTP 5xx (Server error) | Retry with backoff |
| WebSocket disconnect | Auto-reconnect + fallback to polling |
| Margin call | Reduce position sizes |
| Circuit breaker | Stop trading immediately |

## Monitoring & Debugging

### Checking Logs

The application outputs structured JSON logs. You can view them using Docker:

* **Go App Logs**:
  ```bash
  docker-compose logs -f app
  ```
  *(Or stream and format them using `jq`: `docker-compose logs -f app | jq .`)*
* **All Services Logs (App + DB)**:
  ```bash
  docker-compose logs -f
  ```



### Database Queries

You can connect to the database via command line directly inside the running container:

```bash
docker exec -it zt-postgres-1 psql -U postgres -d zerodha_trading
```

To connect using external GUI clients (pgAdmin, DBeaver, TablePlus, etc.):
* **Host**: `localhost`
* **Port**: `5432`
* **Database Name**: `zerodha_trading`
* **Username**: `postgres`
* **Password**: `trading_password`

Useful SQL queries inside `psql`:

```sql
-- View instrument metadata cache (which replaced Redis)
SELECT key, updated_at, LEFT(value, 100) AS preview FROM metadata_cache;

-- Recent trades and P&L
SELECT * FROM trades ORDER BY created_at DESC LIMIT 10;

-- Candles for analysis
SELECT * FROM candles_5m WHERE token = 100000 ORDER BY time DESC LIMIT 50;

-- Open positions
SELECT * FROM positions WHERE closed_at IS NULL;
```

## Performance Tuning

### Latency Optimization

- Use PostgreSQL metadata table for instrument master caching
- Connection pooling (25 max conns)
- Async order processing

### Throughput

- 1000+ ticks/second processing
- Sub-100ms candle completion
- Parallel order status polling

## Compliance & Risk

⚠️ **IMPORTANT**: This is a high-frequency trading system. Ensure:

1. You have proper regulatory approval
2. Capital is from dedicated trading account
3. All trades are tracked for tax/audit
4. Broker margin requirements are met
5. Stop-losses are always in place

## Testing & Configuration Verification

### 1. Run Unit & Strategy Tests
```bash
go test ./...
```

Mock ticker runs on startup for testing without live data.

### 2. Configuration Lifecycle, Runtime Diagnostics & Zero-Slippage Validation
To verify that 100% of all UI and database configuration parameters are correctly wired, persist to PostgreSQL, and propagate in real-time to running in-memory strategy engines with zero slippage:

```bash
# Run standalone configuration audit tool (Local / Synthetic)
go run scripts/verify_configs/main.go

# Run automated live post-deployment audit tool (AWS / Localhost)
go run scripts/verify_configs/main.go --live http://3.7.29.3:8080

# Query live runtime diagnostics API directly
curl http://localhost:8080/api/config/runtime-audit

# Run E2E wiring and concurrency stress tests (30 workers, 0 race conditions)
go test -v -run "TestConfigE2EWiring|TestConfigConcurrencySafety|TestAllUIConfigurationsWiredAndApplied|TestOptionsIndexConfigWiring"
```


## Architecture Diagram

```
┌─────────────────────────────────────────┐
│         Zerodha Kite API                 │
│    (WebSocket + REST)                    │
└────────────┬────────────────────────────┘
             │
      ┌──────┴──────┐
      ▼             ▼
┌──────────┐  ┌──────────────┐
│  Ticker  │  │ REST Orders  │
└────┬─────┘  └──────┬───────┘
     │               │
     └───────┬───────┘
             ▼
     ┌───────────────┐
     │ Candle Agg    │ → PostgreSQL (TimescaleDB)
     │ (5-min OHLCV) │
     └───────┬───────┘
             │
             ▼
     ┌───────────────┐
     │ Strategy Eng  │
     │ (Indicators)  │
     └───────┬───────┘
             │ Signal
             ▼
     ┌────────────────┐
     │ Risk Manager   │
     │ Capital Protect│
     └───────┬────────┘
             │
             ▼
     ┌────────────────┐
     │ Execution Mgr  │
     │ Order Mgmt     │
     └─────┬──────────┘
           │
           └──→ PostgreSQL (orders, trades, cache)
```

## License

Proprietary. Use only with explicit permission.

## Support

For issues or questions, contact the development team.
