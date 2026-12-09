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
go tool mygo vet .
```

`mygo.json` declares `LSUIElement = true`, and `main.go` sets
`mygo.ActivationPolicyAccessory`, so the app has no Dock icon and keeps
running when the popover closes. Quit from the popover footer or the tray's
right-click menu.

## Layout

```
main.go                    wiring: config + engine + UI, run loop, no Dock icon
internal/config/           JSON preferences in os.UserConfigDir()/stocksF/config.json
internal/market/           concurrent feeds, snapshots, sparklines, FX math
  types.go                 models, symbol catalog, series normalization, Convert/Rate
  fetch.go                 Yahoo v8 chart + Binance klines, retries, offline demo data
  engine.go                goroutines, context timeouts, stale cache, subscribers
internal/ui/               native tray, flyout, charts, converter
  app.go                   Tray, NewFlyout, actions, main-thread marshalling
  view.go                  4 sections + native Painter/chart drawing
  format.go                price/percent/amount formatting
```

The UI layer only reads immutable `market.Snapshot` values and writes
preferences through `config.Store`. It never performs network I/O.

## Data sources (public, zero-auth)

| Asset class | Source | Example |
|---|---|---|
| Stocks | Yahoo Finance v8 chart | `AAPL`, `NVDA` |
| Indices | Yahoo Finance v8 chart | `^GSPC`, `^HSI` |
| Commodities | Yahoo Finance v8 chart | `GC=F`, `CL=F` |
| Forex | Yahoo Finance v8 chart | `USDCNY=X`, `EURUSD=X` |
| Crypto | Binance klines | `BTCUSDT`, `ETHUSDT` |

One `range=1mo&interval=1h` request per instrument supplies the quote, the
sparkline and the `1D`/`1W`/`1M` history. The engine caps concurrency at 6,
uses a 10s per-symbol and 25s per-refresh timeout, retries transient
403/429/5xx against a fallback host, backs off on rate limits, and keeps the
last good quote marked stale when a feed fails. If nothing has ever
succeeded, it shows clearly-labelled offline sample data rather than freezing.

The converter uses only quotes already in memory. `USDCNY=X`, `USDHKD=X`,
`USDJPY=X`, `EURUSD=X`, `GBPUSD=X`, `BTCUSDT` and `ETHUSDT` are fetched on
every refresh even when they are not on the watchlist, so USD/CNY/HKD/EUR/
JPY/GBP/BTC/ETH/USDT conversions work both ways.

## Preferences

`~/Library/Application Support/stocksF/config.json` (created on first launch):

```json
{
  "watchlist": ["AAPL", "NVDA", "^GSPC", "GC=F", "USDCNY=X", "BTCUSDT"],
  "pinned": "AAPL",
  "fromCurrency": "USD",
  "toCurrency": "CNY",
  "refreshSeconds": 60
}
```

Type a symbol and press Enter in the popover to add it (or remove it if it is
already there). Aliases work too: `BTC`, `GOLD`, `SPX`, `USD/CNY`. `Pin` puts
any row in the menu bar; the ticker is drawn with `MonospacedTitle` at a fixed
character count so price ticks never jitter the bar.

## Tests

44 unit tests (config persistence, classification, series normalization,
bidirectional FX/crypto conversion, concurrent refresh, stale/offline
fallback, response parsing, retry/host fallback, and headless `ui.NewTester`
views). `go test -race ./...` is clean.

`STOCKSF_LIVE=1 go test ./internal/market -run TestLiveEndpoints -v` is an
opt-in smoke test against the real feeds; it is skipped by default so the
unit suite never needs the network.
