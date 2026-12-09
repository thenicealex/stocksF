package ui

import (
	"fmt"
	"runtime"

	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/market"
)

// view builds one frame of the flyout. It is pure with respect to app
// state: everything it does is read state or declare a widget/action.
// The single exception is drainSearch, which applies an already computed
// headless lookup on this (main) thread before anything reads the results.
func (a *App) view(c *mui.Context) {
	a.drainSearch()
	t := c.Theme()
	c.Root().Background(mui.Transparent)
	box := mui.Column(c).Fill()
	switch {
	case c.Vibrancy(): // the popover's own material on macOS
	case runtime.GOOS == "windows":
		box.Background(t.Surface)
	default:
		box.Background(t.Surface).Radius(10).Border(1, t.Border)
	}
	box.Padding(10).Gap(6).Children(func() {
		a.topBar(c, t)
		a.watchlistView(c, t)
		a.alertEditorView(c, t)
		a.detailView(c, t)
		a.converterView(c, t)
		a.footerView(c, t)
	})
}

// ---- 1. top bar: status, category filter, live symbol search ----

func (a *App) topBar(c *mui.Context, t *mui.Theme) {
	mui.Column(c.Key("topbar")).Gap(5).Children(func() {
		mui.Row(c.Key("statusrow")).Gap(6).AlignItems(mui.Center).Children(func() {
			mui.Text(c, "stocksF").FontSize(14).Bold()
			mui.Spacer(c)
			mui.Text(c, a.statusText()).FontSize(9).TextColor(t.TextMuted).NoWrap()
			mui.Button(c.Key("refresh"), "Refresh").FontSize(10).Padding(2, 6).
				OnClick(a.refreshNow)
		})
		mui.Row(c.Key("tabs")).Gap(4).Wrap().Children(func() {
			for _, cat := range append([]market.Category{""}, market.Categories()...) {
				label := string(cat)
				if label == "" {
					label = "All"
				}
				cat := cat
				btn := mui.Button(c.Key("cat:"+label), label).FontSize(10).Padding(2, 5)
				if cat == a.filter {
					btn.Background(t.Accent).TextColor(t.AccentText)
				}
				btn.OnClick(func() { a.setFilter(cat) })
			}
		})
		mui.Row(c.Key("symbolrow")).Gap(6).AlignItems(mui.Center).Children(func() {
			input := mui.TextInput(c.Key("symbol"), &a.symbolInput).
				Placeholder("Search symbols, Enter to toggle").Label("Symbol").
				Grow(1).FontSize(11).
				OnChange(a.searchChanged).
				OnSubmit(a.submitSymbol)
			input.OnShortcut(0, mui.KeyDown, func() { a.moveSearchSel(1) })
			input.OnShortcut(0, mui.KeyUp, func() { a.moveSearchSel(-1) })
			input.OnShortcut(0, mui.KeyEscape, a.dismissSearch)
		})
		mui.Text(c, a.symbolHintText()).FontSize(9).TextColor(t.TextMuted).SingleLine()
		a.searchDropdown(c, t)
	})
}

// ---- 2. watchlist: fixed-height scroll, reorder, remove, alerts ----

func (a *App) watchlistView(c *mui.Context, t *mui.Theme) {
	rows := a.visibleQuotes()
	pinned := a.pinned()
	mui.Column(c.Key("watchlistSection")).Gap(4).Children(func() {
		mui.Row(c.Key("watchlistHeader")).Gap(6).AlignItems(mui.Center).Children(func() {
			mui.Text(c, "Watchlist").FontSize(12).Bold()
			mui.Textf(c, "%d shown", len(rows)).FontSize(9).TextColor(t.TextMuted)
			mui.Spacer(c)
			mui.Text(c, "pin to tray →").FontSize(9).TextColor(t.TextMuted)
		})
		mui.Scroll(c.Key("watchlist")).
			Height(watchlistHeight).MaxHeight(watchlistHeight).Gap(2).
			ScrollbarAxes(false, true).
			ScrollbarStyle(mui.ScrollbarStyle{
				ThumbWidth: 6,
				Track:      mui.Transparent,
				Thumb:      t.TextMuted.Alpha(0.45),
				Hover:      t.Text.Alpha(0.6),
			}).Children(func() {
			if len(a.snap.Quotes) == 0 {
				mui.Text(c, "No quotes yet — waiting for the first refresh…").
					FontSize(11).TextColor(t.TextMuted)
				return
			}
			if len(rows) == 0 {
				mui.Text(c, "Nothing in this category — add a symbol above.").
					FontSize(11).TextColor(t.TextMuted)
				return
			}
			for _, q := range rows {
				sym := q.Symbol
				col := trendColor(t, q.ChangePct)
				face := mui.Transparent
				if sym == a.selected {
					face = t.Accent.Alpha(0.12)
				}
				row := mui.Row(c.Key(sym)).Height(30).Gap(3).Padding(0, 3).
					AlignItems(mui.Center).Background(face).Radius(5).
					OnClick(func() { a.selectSymbol(sym) })
				hovered := row.Hovered()
				row.Children(func() {
					mui.Column(c.Key("id:" + sym)).Gap(0).Width(82).Children(func() {
						mui.Text(c, sym).Font("monospace").FontSize(10).Bold().SingleLine()
						mui.Text(c, market.DisplayName(sym)).FontSize(8).
							TextColor(t.TextMuted).SingleLine().Ellipsis("…")
					})
					mui.Text(c, formatPrice(q.Price)).Font("monospace").FontSize(9).
						Width(54).TextAlign(mui.End).SingleLine()
					mui.Badge(c, formatPct(q.ChangePct)).TextColor(col)
					sparkline(c, "spark:"+sym, q.Sparkline, q.ChangePct)
					pinLabel := "Pin"
					if sym == pinned {
						pinLabel = "Pinned"
					}
					mui.Button(c.Key("pin:"+sym), pinLabel).Label("Pin "+sym).
						FontSize(9).Padding(1, 3).
						OnClick(func() { a.pin(sym) })
					mui.Button(c.Key("up:"+sym), "↑").Label("Move "+sym+" up").
						FontSize(9).Padding(0, 2).
						OnClick(func() { a.moveSymbol(sym, -1) })
					mui.Button(c.Key("down:"+sym), "↓").Label("Move "+sym+" down").
						FontSize(9).Padding(0, 2).
						OnClick(func() { a.moveSymbol(sym, 1) })
					mui.Button(c.Key("setalert:"+sym), "Alert").Label("Alert "+sym).
						FontSize(8).Padding(0, 2).
						OnClick(func() { a.openAlertEditor(sym) })
					if al, ok := a.alertRule(sym); ok {
						a.alertBadgeView(c, t, sym, al)
					}
					// A subtle × that only appears while the row is
					// hovered, so the compact row keeps its price area.
					if hovered {
						mui.Button(c.Key("remove:"+sym), "×").Label("Remove "+sym).
							FontSize(9).Padding(0, 2).
							OnClick(func() { a.removeSymbol(sym) })
					}
				})
			}
		})
	})
}

// ---- 3. selected asset: session badge + interactive native chart ----

func (a *App) sessionBadgeView(c *mui.Context, t *mui.Theme, s market.Session) {
	fg, bg := sessionColors(t, s)
	mui.Box(c.Key("sessionBadge")).Radius(999).Padding(1, 5).
		Background(bg).Label("Session " + sessionLabel(s)).Children(func() {
		mui.Text(c, sessionLabel(s)).FontSize(8).Bold().TextColor(fg).NoWrap()
	})
}

func (a *App) detailView(c *mui.Context, t *mui.Theme) {
	q, ok := a.snap.Quote(a.selected)
	if !ok && len(a.snap.Quotes) > 0 {
		q, ok = a.snap.Quotes[0], true
	}
	kind := rangeKey(a.rangeIdx)
	mui.Column(c.Key("detailSection")).Gap(4).Children(func() {
		mui.Row(c.Key("detailHeader")).Gap(6).AlignItems(mui.Center).Children(func() {
			heading := "Chart — select a watchlist row"
			if ok {
				heading = "Detail: " + q.Symbol + " · " + market.DisplayName(q.Symbol)
			}
			mui.Text(c, heading).FontSize(12).Bold().SingleLine().Ellipsis("…")
			mui.Spacer(c)
			if ok {
				a.sessionBadgeView(c, t, q.Session)
			}
			mui.Segmented(c.Key("range"), &a.rangeIdx, "1D", "1W", "1M").
				FontSize(10).OnChange(a.rangeChanged)
		})
		if !ok {
			mui.Text(c, "Waiting for quotes…").FontSize(10).TextColor(t.TextMuted)
			return
		}
		series, has := q.History[kind]
		if !has || len(series.Points) < 2 {
			mui.Text(c, "No history for this range.").FontSize(10).TextColor(t.TextMuted)
			return
		}
		mui.Row(c.Key("detailMeta")).Gap(6).AlignItems(mui.Center).Children(func() {
			if q.Exchange != "" {
				mui.Text(c, q.Exchange).FontSize(8).TextColor(t.TextMuted).
					Width(90).SingleLine().Ellipsis("…")
			}
			mui.Text(c, detailSummary(q, series)).FontSize(9).Grow(1).
				TextColor(t.TextMuted).SingleLine().Ellipsis("…")
		})
		if note := flatContext(q, series); note != "" {
			mui.Text(c, note).FontSize(8).TextColor(t.TextMuted).SingleLine()
		}
		a.detailChart(c, "chart:"+kind, t, q, series)
	})
}

// ---- 4. multi-currency converter ----

func (a *App) converterView(c *mui.Context, t *mui.Theme) {
	codes := market.ConvertibleCurrencies()
	rate, rateErr := market.Rate(a.snap, a.fromCurrency, a.toCurrency)
	rateLine := "rate unavailable"
	if rateErr == nil && rate > 0 {
		rateLine = fmt.Sprintf("1 %s = %s %s", a.fromCurrency, formatAmount(rate), a.toCurrency)
	}
	mui.Column(c.Key("converterSection")).Gap(4).Children(func() {
		mui.Row(c.Key("converterHeader")).Gap(6).AlignItems(mui.Center).Children(func() {
			mui.Text(c, "Converter").FontSize(12).Bold()
			mui.Spacer(c)
			mui.Text(c, rateLine).FontSize(9).TextColor(t.TextMuted).SingleLine()
		})
		mui.Row(c.Key("converterCodes")).Gap(6).AlignItems(mui.Center).Children(func() {
			mui.Select(c.Key("from"), &a.fromCurrency, codes).FontSize(10).
				OnChange(a.currencyChanged)
			mui.Button(c.Key("swap"), "Swap").FontSize(10).Padding(2, 6).
				OnClick(a.swapCurrencies)
			mui.Select(c.Key("to"), &a.toCurrency, codes).FontSize(10).
				OnChange(a.currencyChanged)
		})
		mui.Row(c.Key("converterAmounts")).Gap(6).AlignItems(mui.Center).Children(func() {
			mui.TextInput(c.Key("amount"), &a.fromText).
				Placeholder("Amount").Label("From amount").
				Grow(1).FontSize(11).OnChange(a.amountEdited)
			mui.Text(c, "→").FontSize(11).TextColor(t.TextMuted)
			result := mui.TextInput(c.Key("result"), &a.toText).
				Label("To amount").Grow(1).FontSize(11).OnChange(a.resultEdited)
			if rateErr != nil {
				result.Placeholder("rate unavailable")
			}
		})
		mui.Text(c, "Edit either side · live FX + crypto rates only").
			FontSize(8).TextColor(t.TextMuted)
	})
}

// ---- 5. footer: cadence, rotation, login item, quit ----

func (a *App) footerView(c *mui.Context, t *mui.Theme) {
	mui.Column(c.Key("footer")).Gap(3).Children(func() {
		mui.Row(c.Key("footerRow")).Gap(4).AlignItems(mui.Center).Children(func() {
			mui.Text(c, "Every").FontSize(9).TextColor(t.TextMuted)
			mui.Segmented(c.Key("interval"), &a.refreshIdx, "30s", "60s", "5m").
				FontSize(9).OnChange(a.intervalChanged)
			mui.Switch(c.Key("rotate"), &a.rotateTray).
				Label("Rotate tray").OnChange(a.rotationChanged)
			mui.Text(c, "Rotate").FontSize(8).TextColor(t.TextMuted)
			mui.Switch(c.Key("login"), &a.launchAtLogin).
				Label("Launch at Login").OnChange(a.launchAtLoginChanged)
			mui.Text(c, "Login").FontSize(8).TextColor(t.TextMuted)
			mui.Spacer(c)
			mui.Text(c, "stocksF · menu bar market tracker").FontSize(8).TextColor(t.TextMuted)
			mui.Button(c.Key("quit"), "Quit").FontSize(10).Padding(2, 6).OnClick(a.quit)
		})
		if a.footerStatus != "" {
			mui.Text(c, a.footerStatus).FontSize(8).TextColor(t.Warning).SingleLine()
		}
	})
}
