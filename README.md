# stocksF

A native, lightweight macOS menu bar market tracker. Stocks, indices,
commodities, forex and crypto live in the menu bar, with an anchored popover
for the watchlist, history charts and a multi-currency converter.

Pure Go, `CGO_ENABLED=0`, and MyGo v0.11.1's native `ui` rendering pipeline
(Metal). No WebView, HTML, CSS, JavaScript, CGO or third-party GUI toolkit.

<p align="center">
  <img src="docs/images/menu_bar.png" alt="stocksF in macOS menu bar" width="586" />
</p>

<p align="center">
  <img src="docs/images/dark.png" alt="stocksF popover (Dark)" width="360" />
  &nbsp;&nbsp;&nbsp;
  <img src="docs/images/light.png" alt="stocksF popover (Light)" width="360" />
</p>

## Run

```sh
go tool mygo dev          # builds the dev .app bundle and launches it
make release              # universal macOS .app (arm64 + amd64) & .dmg via scripts/release.sh
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 go test -race ./...
go tool mygo vet .
```

`mygo.json` declares `LSUIElement = true`, and `main.go` sets
`mygo.ActivationPolicyAccessory`, so the app has no Dock icon and keeps
running when the popover closes. Quit from the popover footer or the tray's
right-click menu.

## Features

**v0.5 — standalone settings, crypto perpetuals & polish**

- **Standalone Settings window** (`⌘,` or tray right-click ▸ `Settings`): a
  single-instance `660×470` floating-sidebar dual-pane window in the Obsidian
  Liquid Glass style with `General` (launch at login, live hotkey recorder,
  refresh interval, smart power), `Menu Bar` (live preview, tray format, ticker
  rotation, `Green Up` / `Red Up` color convention), `Network` (system / custom
  / direct proxy with a latency `Test` probe, WebSocket streaming toggle) and
  `Data` (price alerts management, disk cache summary/clear, JSON backup) tabs.
  Every change saves instantly; the window hides on close and never dismisses on
  focus loss. The tray's right-click menu is streamlined to `Refresh Now`,
  `Settings` and `Quit stocksF`.
- **Theme switcher & color convention**: Mini Sliding Capsule (`Auto` / `Light`
  / `Dark`) in the popover header synced across native windows, plus `Green Up`
  / `Red Up` (CN/JP) financial color semantics.
- **Crypto perpetual futures (`.P`)**: tracks perpetual contracts such as
  `BTCUSDT.P`, `ETHUSDT.P`, `SOLUSDT.P`, `BNBUSDT.P`, `XRPUSDT.P`, and
  `DOGEUSDT.P` with live Binance Futures WebSocket streaming and automatic
  Binance Futures → OKX Futures REST fallback.
- **CI/CD & release readiness**: GitHub Actions CI (`ci.yml` running `gofmt`,
  `mygo vet`, and `-race` tests on `macos-latest`) and tag-triggered universal
  `.dmg` GitHub Releases (`release.yml` with `mygo.json` version verification
  and `SHA256SUMS.txt`).

**v0.4 — real-time efficiency, layout balance & universal packaging**

- **Hybrid Binance WebSocket + smart polling**: streams live `*USDT` crypto
  updates over Binance's public WebSocket mirror (`data-stream.binance.vision`,
  proxy-aware with RFC 6455 Ping/Pong heartbeat and exponential reconnect),
  falling back seamlessly to REST polling if blocked. The REST poller slows
  down closed markets (`SessionClosed`), pauses while the Mac sleeps via
  `mygo.Power`, and triggers an immediate lightweight refresh on wake or
  flyout open if quotes are older than the interval.
- **Layout balance & precision**: expanded right-aligned watchlist sparklines
  beside compact status indicators (pinned dot + active alert bell badge) with
  a non-shifting `.Absolute()` hover action overlay; 4dp/4-sig-fig FX unit
  rates in the Converter (`1 USD = 6.6722 CNY`); symbol/name label
  deduplication (`Detail: ANT`); expanded `3M`, `1Y`, and `YTD` chart tabs
  backed by cached 1-year daily history; semantic directional/amber tray status
  icons; and configurable Tray Display Format (`Standard`, `Compact`,
  `Price Only`).
- **Keyboard-first workflow & backup**: configurable macOS global toggle hotkey
  (default `⌘⇧M`, recorded live in Settings), in-flyout `↑`/`↓` row selection,
  `⌘F` / `/` search focus, `⌘C` copy formatted quote, `⌘R` refresh, `⌘,` open
  Settings, `Enter` to open Yahoo Finance / TradingView, `Esc` layered
  dismissal, and JSON backup Export/Import in Settings ▸ Data.
- **macOS universal packaging**: custom minimalist app icon (`icon.png` /
  `icon.icns`), monochrome template menu bar icon, `Makefile`, and
  `scripts/release.sh` building and verifying a universal (`arm64` + `x86_64`)
  `.app` and `.dmg`.

**v0.3 — data reliability, proxy resilience & visual craftsmanship**

- Root cause fixed: a GUI-launched `.app` has no `*_PROXY` env vars, so Go's
  default transport ignored the macOS system proxy and every Yahoo request
  went direct into a 403 mainland-China geoblock. `internal/market/proxy.go`
  now honors env proxies, then `scutil --proxy` (HTTP/HTTPS/SOCKS,
  `ExceptionsList`, `ExcludeSimpleHostnames`, PAC degradation), then a
  `custom` proxy URL, or `direct`. `⚙` in the footer edits this live.
- Multi-provider chain with browser-like headers, exponential retries,
  body-type validation (HTML geoblock / 451 / JS proof-of-work are provider
  failures, never data), query1→query2 host fallback, singleflight request
  dedup and an opt-in lazy Yahoo cookie/crumb manager:
  Yahoo v8/search → Stooq CSV for equities/indices; Yahoo `=X` →
  Frankfurter → ExchangeRate-API for FX; `data-api.binance.vision` →
  CoinGecko for crypto. Stooq currently serves a SHA-256 JS challenge, so
  it is detected and reported honestly rather than parsed.
- **No fabricated prices.** The last-known-good quotes and full chart series
  are persisted to `os.UserCacheDir()/stocksF/quotes.json`. Offline or
  rate-limited runs show that real data badged `Stale · <age> (disk cache)`;
  with no cache the UI shows an empty/error state. Degenerate chart ranges
  (`17:58 -> 17:58`) are prevented in the data layer too.
- Clickable `N errors` header opens an inline diagnostics panel with each
  failed symbol, provider, HTTP status / timeout reason and the active proxy
  state. `STOCKSF_DEBUG=1` logs the same per-symbol failures.
- Dark Mode uses an opaque window-level scrim, higher-contrast secondary ink
  and gridlines; watchlist rows rest clean (symbol/name, price, change,
  sparkline, pinned dot) and reveal Pin/↑/↓/Alert/× on hover; the scroll
  viewport is an exact whole number of rows, with a bottom fade only when
  there is more to scroll; a single-line footer holds interval, Rotate,
  Login, `⚙` and Quit. The converter formats fiat to 2 decimals and crypto
  to 4–6.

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
  diagnostics.go           Diagnostic type shown in the inline panel
  proxy.go                 env / scutil --proxy / custom / direct transports
  httpclient.go            shared proxy-aware client
  providers.go             QuoteProvider interface & daily history cache helpers
  provider_equity.go       Yahoo & Stooq equity/index/commodity providers
  provider_fx.go           Frankfurter & ExchangeRate FX providers
  provider_crypto.go       Binance spot/futures, OKX futures & CoinGecko providers
  chain.go                 ordered fallback, retries, singleflight dedup
  crumb.go                 opt-in lazy Yahoo cookie/crumb manager
  cache.go                 last-known-good snapshot on disk (os.UserCacheDir)
  fetch.go                 shared HTTP fetch helpers + quote normalization
  search.go                Yahoo autocomplete client + offline fallback
  ws.go                    Binance WebSocket stream lifecycle & ticker parsing
  ws_conn.go               RFC 6455 WebSocket client & proxy tunnel dialing
  engine.go                engine core, snapshot state, subscribers, cache wiring
  engine_proxy.go          live proxy transport switching & system proxy refresh
  engine_refresh.go        refresh loop, backoff, concurrent fetch orchestration
  engine_settings.go       smart power, WebSocket toggle, network latency probe
internal/update/           GitHub Releases checker, SHA-256 verifier & macOS installer
  semver.go                semantic version parsing & comparison
  checker.go               proxy-aware GitHub Releases latest lookup
  installer.go             SHA-256 DMG download, hdiutil/ditto swap & relaunch
internal/ui/               native tray, flyout, charts, converter, settings
  app.go                   Tray, NewFlyout, lifecycle, main-thread marshalling
  app_actions.go           selection, watchlist, filter, converter & view helpers
  view.go                  popover root layout, detail chart, shared badges
  view_topbar.go           header bar, search input, theme capsule, category filters
  view_watchlist.go        scrollable watchlist rows, sparklines, hover actions
  view_converter.go        multi-currency converter section & dropdowns
  charts.go                crosshair, tooltip, dashed reference, dark-aware colours
  theme.go                 scrim, secondary ink, grid ink, fade helpers
  motion.go                standardized spring and animation timing tokens
  icons.go                 SF Symbols + embedded SVG icon helpers
  diagnostics.go           clickable error counter + inline diagnostics panel
  settings.go              tray format, hotkey, proxy & config backup actions
  settings_window.go       standalone Settings window lifecycle & routing
  settings_sections.go     General, Menu Bar, Network, Data settings tabs
  settings_logic.go        settings controls, hotkey recorder, network test, backup
  settings_update.go       in-app update check, download progress, atomic install
  settings_widgets.go      settings sidebar, cards, rows & reusable controls
  search.go                debounced lookup + dropdown
  alerts.go                inline editor, one-shot evaluation, notifications
  tray.go                  rotation, flash/tint dot icon, login item, tray format
  format.go                price/percent/amount formatting (2dp fiat, 4-6dp crypto)
```

The UI layer only reads immutable `market.Snapshot` values and writes
preferences through `config.Store`. It never performs network I/O on the
main thread and never stores `ui.Context` / `ui.Element` in app state.

## Data sources (public, zero-auth)

| Asset class | Primary | Fallbacks |
|---|---|---|
| Stocks / indices / commodities | Yahoo v8 chart (query1→query2) | Stooq CSV (currently gated by a JS proof-of-work challenge) |
| Forex | Yahoo `=X` / Frankfurter `/v1/latest` + `/v1/{start}..` | `open.er-api.com/v6/latest/USD` (price only) |
| Crypto spot | `data-api.binance.vision` klines & WS | CoinGecko `market_chart` / `simple/price` |
| Crypto perpetuals (`.P`) | `fapi.binance.com` klines & WS | `okx.com` swap candles |
| Symbol search | Yahoo v1 search (query1→query2) | local catalog (`LocalSearch`) |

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
  "proxyMode": "system",
  "alerts": [
    { "symbol": "AAPL", "direction": "above", "target": 400, "armed": true }
  ]
}
```

Type a symbol and press Enter to add/remove it (aliases: `BTC`, `GOLD`,
`SPX`, `USD/CNY`), or pick a live search hit. `Pin` puts a row in the menu
bar; `Rotate` cycles the whole watchlist. Alerts are one-shot: firing
disarms them, so re-arm from the row's `Alert` action.

`proxyMode` is `system` (env proxies → macOS `scutil --proxy`), `custom`
(with `proxyUrl`, e.g. `http://127.0.0.1:7890`), or `direct`. Change it in
the footer `⚙` panel; `Normalize()` clears `proxyUrl` unless the mode is
`custom`. Disk cache lives at `~/Library/Caches/stocksF/quotes.json`.

## Tests

216 unit tests (config persistence / alerts / ordering / backup, classification,
series normalization, bidirectional FX + crypto conversion, concurrent
refresh, stale/offline fallback, response parsing, retry/host fallback,
session derivation, symbol search + offline fallback, escalating throttle
backoff, proxy parsing / exceptions / modes, provider chain + singleflight
dedup, crypto spot & perpetual futures feeds + WebSocket framing, disk-cache
round trips and stale badging, diagnostics, fiat/crypto formatting, and
headless `ui.NewTester` views covering crosshair, autocomplete, reorder,
alerts, rotation, login, diagnostics panel, standalone settings window, theme
switcher and dark theme). `go test -race ./...` and `go tool mygo vet .` are
clean.

Opt-in live smoke tests (skipped by default so the unit suite never needs
the network):

```sh
STOCKSF_LIVE=1 CGO_ENABLED=0 go test ./internal/market -run 'TestLive.*' -v
STOCKSF_DEBUG=1 go tool mygo dev   # logs per-symbol provider failures
```

### Verified on-device (2026-12-11)

- `go tool mygo dev` → `Errors: 0`, `ProxyState: system: http://127.0.0.1:7890`,
  7 live quotes, no stale badge.
- `proxyMode: custom` with `proxyUrl: http://127.0.0.1:7890` → `Errors: 0`,
  `ProxyState: custom: http://127.0.0.1:7890`.
- `proxyMode: direct` → 5/12 fail with Yahoo 403 / Stooq PoW in the
  diagnostics data; the UI shows real cached prices badged
  `Stale · 1m ago (disk cache)` and the tray shows `~`. No fabricated curve.
- `go tool mygo build -skip-dmg` → `build/darwin-arm64/stocksF.app` (12.3 MB);
  launched with `open` outside the terminal, `LSUIElement=true`,
  `background only=true` (no Dock icon), cache `Errors: 0`, 7 live quotes,
  no crash reports.

Yahoo's direct 403 is a mainland-China geoblock at the network layer —
browser headers or a crumb cannot fix it, only a different route can. Live
probes showed `/v1/test/getcrumb` is 403/429 and a crumb is not required
(`&crumb=bogus` still returns 200), so crumb handling is opt-in via
`STOCKSF_YAHOO_CRUMB=1`. The proxy upstream is occasionally flaky (TLS /
timeout windows), which the retries, provider fallbacks and escalating
backoff absorb; a manual Refresh always bypasses the backoff.

Not verifiable headlessly: real notification banners / the first permission
prompt, SMAppService registration, actual NSPopover material and hover
pixels, pointer-driven crosshair scrubbing, and menu-bar dark/light
transitions. An NSPopover is not exposed as an AX window, so the diagnostics
panel's click-to-open behavior was verified with `ui.NewTester`, not an
AppleScript click. Launch at Login should be enabled from a release build
rather than the ad-hoc-signed dev bundle, whose identifier is
`com.thenicealex.stocksf.dev`.
