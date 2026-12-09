# stocksF

A native, lightweight macOS menu bar market tracker. Stocks, indices,
commodities, forex and crypto live in the menu bar, with an anchored popover
for the watchlist, history charts and a multi-currency converter.

Pure Go, `CGO_ENABLED=0`, and MyGo v0.11.1's native `ui` rendering pipeline
(Metal). No WebView, HTML, CSS, JavaScript, CGO or third-party GUI toolkit.

## Run

```sh
go tool mygo dev          # builds the dev .app bundle and launches it
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 go test -race ./...
go tool mygo vet .
```

`mygo.json` declares `LSUIElement = true`, and `main.go` sets
`mygo.ActivationPolicyAccessory`, so the app has no Dock icon and keeps
running when the popover closes. Quit from the popover footer or the tray's
right-click menu.

## Features

**v0.1 — MVP**

- Menu bar ticker: symbol + live price + signed % change, drawn with
  `MonospacedTitle` at a fixed 28-rune width so price ticks never jitter.
  Click the tray to toggle the anchored `NewFlyout` popover; pin any row.
- Anchored ~420px popover with auto-dismiss on focus loss / Esc: category
  filter tabs, manual refresh, last-updated status, inline symbol editor.
- Watchlist with native `Painter`/`chart` sparklines and colour-coded
  change badges. Clicking a row drives a native `1D`/`1W`/`1M` line chart
  with high/low bounds and time axis.
- Bidirectional converter across USD/CNY/HKD/EUR/JPY/GBP/BTC/ETH/USDT,
  powered only by quotes already in memory.
- Concurrent fetch engine with context timeouts, stale cache, rate-limit
  backoff, host fallback and clearly-labelled offline sample data.
- JSON preferences in `os.UserConfigDir()/stocksF/config.json`.

**v0.2 — polish & daily-driver**

- **Chart scrubbing**: `chart.Select` drives a vertical crosshair, a
  highlighted dot and a floating tooltip with exact timestamp, price and
  % delta from period open. A dashed previous-close reference line and
  `Regular` / `Pre-Market` / `After-Hours` / `Closed` session badges
  contextualize flat post-market lines.
- **Live symbol search**: debounced (~250 ms, non-blocking) Yahoo Finance
  `/v1/finance/search` autocomplete with a compact in-flyout dropdown
  showing ticker, full name, exchange and asset class. Click or Enter adds
  the symbol, teaches the catalog its name, persists config and fetches its
  first quote. Falls back to a deterministic local catalog on 429 / geo
  block / offline.
- **Watchlist management**: fixed-height smooth scrolling (15+ symbols never
  push the chart or converter off-screen), hover `×` remove, `↑`/`↓`
  reordering, and one-shot price alerts (`Above` / `Below`) with an inline
  editor and a removable badge.
- **Tray**: optional multi-ticker rotation (default 5s), a short-lived
  `▲`/`▼` flash and a pure-Go coloured dot icon tint on price updates.
- **macOS integration**: native `NewNotification(...).Show()` price alerts
  with an `osascript` fallback; `Launch at Login` via
  `mygo.App.SetOpenAtLogin` (SMAppService on macOS 13+, LaunchAgent plist
  below that). One-shot alerts auto-disarm so a poll never spams.
- **Appearance**: every custom-drawn fill, gridline, dashed line, tooltip,
  badge, scrollbar and tray icon derives its colours from `Theme.Dark` /
  `p.Theme()`, so macOS Dark/Light changes need no manual repaint.

## Layout

```
main.go                    wiring: config + engine + UI, run loop, no Dock icon
internal/config/           JSON preferences, alerts, ordering, rotation, login
internal/market/           feeds, snapshots, search, session, FX math
  types.go                 models, catalog, series normalization, Convert/Rate
  v02.go                   sessions, search mapping, local catalog, alert crossing
  search.go                Yahoo autocomplete client + offline fallback
  fetch.go                 Yahoo v8 chart + Binance klines, retries, demo data
  engine.go                goroutines, context timeouts, stale cache, subscribers
internal/ui/               native tray, flyout, charts, converter
  app.go                   Tray, NewFlyout, actions, main-thread marshalling
  view.go                  sections, watchlist, converter, footer
  charts.go                crosshair, tooltip, dashed reference, dark-aware colours
  search.go                debounced lookup + dropdown
  alerts.go                inline editor, one-shot evaluation, notifications
  tray.go                  rotation, flash/tint dot icon, login item
  format.go                price/percent/amount formatting
```

The UI layer only reads immutable `market.Snapshot` values and writes
preferences through `config.Store`. It never performs network I/O on the
main thread and never stores `ui.Context` / `ui.Element` in app state.

## Data sources (public, zero-auth)

| Asset class | Source | Example |
|---|---|---|
| Stocks | Yahoo Finance v8 chart | `AAPL`, `NVDA` |
| Indices | Yahoo Finance v8 chart | `^GSPC`, `^HSI` |
| Commodities | Yahoo Finance v8 chart | `GC=F`, `CL=F` |
| Forex | Yahoo Finance v8 chart | `USDCNY=X`, `EURUSD=X` |
| Crypto | Binance klines | `BTCUSDT`, `ETHUSDT` |
| Symbol search | Yahoo Finance v1 search | `q=nvidia&quotesCount=8&newsCount=0` |

One `range=1mo&interval=1h` request per instrument supplies the quote, the
sparkline and the `1D`/`1W`/`1M` history. The engine caps concurrency at 6,
uses a 10s per-symbol and 25s per-refresh timeout, retries transient
403/429/5xx against a fallback host, escalates its pause on sustained
429/403 blocks (30s → 60s → 120s → 240s → 5min) so a geo-blocked agent
stays idle, and keeps the last good quote marked stale when a feed fails.
The manual Refresh button always bypasses the automatic backoff. Set
`STOCKSF_DEBUG=1` to log which feed failed on each refresh.
`currentTradingPeriod` from chart meta supplies the session windows; there
is no `marketState` field in v8 chart, so sessions are derived from the clock.

The converter uses only quotes already in memory. `USDCNY=X`, `USDHKD=X`,
`USDJPY=X`, `EURUSD=X`, `GBPUSD=X`, `BTCUSDT` and `ETHUSDT` are fetched on
every refresh even when they are not on the watchlist.

## Preferences

`~/Library/Application Support/stocksF/config.json` (created on first launch):

```json
{
  "watchlist": ["AAPL", "NVDA", "^GSPC", "GC=F", "USDCNY=X", "BTCUSDT"],
  "pinned": "AAPL",
  "fromCurrency": "USD",
  "toCurrency": "CNY",
  "refreshSeconds": 60,
  "rotateTray": false,
  "rotationSeconds": 5,
  "launchAtLogin": false,
  "alerts": [
    { "symbol": "AAPL", "direction": "above", "target": 400, "armed": true }
  ]
}
```

Type a symbol and press Enter to add/remove it (aliases: `BTC`, `GOLD`,
`SPX`, `USD/CNY`), or pick a live search hit. `Pin` puts a row in the menu
bar; `Rotate` cycles the whole watchlist. Alerts are one-shot: firing
disarms them, so re-arm from the row's `Alert` action.

## Tests

78 unit tests (config persistence / alerts / ordering, classification,
series normalization, bidirectional FX + crypto conversion, concurrent
refresh, stale/offline fallback, response parsing, retry/host fallback,
session derivation, symbol search + offline fallback, escalating throttle
backoff, and headless `ui.NewTester` views covering crosshair,
autocomplete, reorder, alerts, rotation and login plumbing).
`go test -race ./...` and `go tool mygo vet .` are clean.

Opt-in live smoke tests (skipped by default so the unit suite never needs
the network):

```sh
STOCKSF_LIVE=1 go test ./internal/market -run 'TestLiveEndpoints|TestLiveSearch|TestLiveEngine' -v
```

Not verifiable headlessly: real notification banners / the first permission
prompt, SMAppService registration (requires a packaged `.app`), tray icon
rendering and flash timing, pointer-driven crosshair scrubbing, and
menu-bar dark/light transitions. Those were checked with `go tool mygo dev`
on-device. Launch at Login should be enabled from a release build rather
than the ad-hoc-signed dev bundle, whose identifier is
`com.example.stocksf.dev`.
