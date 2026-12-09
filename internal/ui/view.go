package ui

import (
	"fmt"
	"runtime"
	"time"

	mui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"

	"stocksf/internal/market"
)

// view builds one frame of the flyout. It is pure with respect to app
// state: everything it does is read state or declare a widget/action.
func (a *App) view(c *mui.Context) {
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
		a.detailView(c, t)
		a.converterView(c, t)
		a.footerView(c, t)
	})
}

// ---- 1. top bar: status, category filter, symbol editor ----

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
			mui.TextInput(c.Key("symbol"), &a.symbolInput).
				Placeholder("Add / remove symbol, Enter").Label("Symbol").
				Grow(1).FontSize(11).OnSubmit(a.toggleSymbol)
		})
		mui.Text(c, a.symbolHintText()).FontSize(9).TextColor(t.TextMuted).SingleLine()
	})
}

// ---- 2. watchlist with inline native sparklines ----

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
		height := float32(30)
		if n := len(rows); n > 0 {
			// 30 DIPs per row, 2 DIPs between, and a little breathing room.
			height = float32(min(210, 32*n+4))
		}
		mui.Scroll(c.Key("watchlist")).Height(height).MaxHeight(210).Gap(2).Children(func() {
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
				mui.Row(c.Key(sym)).Height(30).Gap(6).Padding(0, 4).
					AlignItems(mui.Center).Background(face).Radius(5).
					OnClick(func() { a.selectSymbol(sym) }).Children(func() {
					mui.Column(c.Key("id:" + sym)).Gap(0).Width(94).Children(func() {
						mui.Text(c, sym).Font("monospace").FontSize(11).Bold().SingleLine()
						mui.Text(c, market.DisplayName(sym)).FontSize(8).
							TextColor(t.TextMuted).SingleLine().Ellipsis("…")
					})
					mui.Text(c, formatPrice(q.Price)).Font("monospace").FontSize(10).
						Width(62).TextAlign(mui.End).SingleLine()
					mui.Badge(c, formatPct(q.ChangePct)).TextColor(col)
					sparkline(c, "spark:"+sym, q.Sparkline, col)
					pinLabel := "Pin"
					if sym == pinned {
						pinLabel = "Pinned"
					}
					mui.Button(c.Key("pin:"+sym), pinLabel).Label("Pin "+sym).
						FontSize(9).Padding(1, 4).
						OnClick(func() { a.pin(sym) })
				})
			}
		})
	})
}

// sparkline is a crisp native line + area, drawn with ui.Painter and the
// chart primitives. All geometry is computed outside the Draw callback,
// which therefore stays pure painting.
func sparkline(c *mui.Context, key string, values []float64, color mui.Color) {
	box := mui.Box(c.Key(key)).Size(72, 26)
	xs, ys := sparkPoints(values)
	if len(xs) < 2 {
		return
	}
	box.Draw(func(p *mui.Painter, r mui.Rect) {
		inset := float32(2)
		inner := mui.Rect{X: r.X + inset, Y: r.Y + inset, W: r.W - 2*inset, H: r.H - 2*inset}
		p.FillPath(chart.Area(inner, xs, nil, ys, chart.CurveLinear), color.Alpha(0.15))
		p.StrokePath(chart.Line(inner, xs, ys, chart.CurveLinear), 1.5, color)
	})
}

// sparkPoints normalizes a sparkline onto 0..1 with a Linear scale.
func sparkPoints(values []float64) ([]float32, []float32) {
	if len(values) < 2 {
		return nil, nil
	}
	lo, hi := chart.Extent(values...)
	y := chart.NewLinear(lo, hi)
	xs := make([]float32, len(values))
	ys := make([]float32, len(values))
	for i, v := range values {
		xs[i] = float32(i) / float32(len(values)-1)
		ys[i] = y.At(v)
	}
	return xs, ys
}

// ---- 3. selected asset: native historical line chart ----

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
			mui.Segmented(c.Key("range"), &a.rangeIdx, "1D", "1W", "1M").FontSize(10)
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
		mui.Text(c, detailSummary(q, series)).FontSize(9).
			TextColor(t.TextMuted).SingleLine().Ellipsis("…")
		detailChart(c, "chart:"+kind, t, series, trendColor(t, q.ChangePct))
	})
}

func detailSummary(q market.Quote, s market.Series) string {
	first, last := s.Points[0].Time, s.Points[len(s.Points)-1].Time
	span := last.Sub(first)
	return fmt.Sprintf("%s %s  %s (%s)   H %s  L %s   %s → %s",
		q.Currency, formatPrice(q.Price),
		formatChange(q.Change), formatPct(q.ChangePct),
		formatPrice(s.Max), formatPrice(s.Min),
		historyTime(first, span), historyTime(last, span))
}

func historyTime(t time.Time, span time.Duration) string {
	if span > 48*time.Hour {
		return t.Local().Format("Jan 2")
	}
	return t.Local().Format("15:04")
}

// detailChart plots a native line chart with y-axis ticks from a Nice
// Linear scale and x-axis ticks from a Time scale, plus grid lines.
func detailChart(c *mui.Context, key string, t *mui.Theme, s market.Series, color mui.Color) {
	y := chart.NewLinear(s.Min, s.Max).Nice(4)
	y.Format = formatPrice
	yt := y.Ticks(4)

	first, last := s.Points[0].Time, s.Points[len(s.Points)-1].Time
	span := last.Sub(first)
	x := chart.NewTime(first, last)
	x.Format = func(at time.Time) string { return historyTime(at, span) }
	xt := x.Ticks(4)

	xs := make([]float32, len(s.Points))
	ys := make([]float32, len(s.Points))
	for i, p := range s.Points {
		xs[i], ys[i] = x.At(p.Time), y.At(p.Value)
	}
	label := func(_ chart.Side, tick chart.Tick) {
		mui.Text(c, tick.Label).FontSize(9).TextColor(t.TextMuted).NoWrap()
	}
	chart.Plot(c.Key(key), chart.Axes{Left: yt, Bottom: xt, Label: label}, func(area mui.Element) {
		area.Draw(func(p *mui.Painter, r mui.Rect) {
			for _, tick := range yt {
				gy := chart.Y(r, tick.At)
				p.Line(r.X, gy, r.X+r.W, gy, 1, t.Border)
			}
			p.FillPath(chart.Area(r, xs, nil, ys, chart.CurveMonotone), color.Alpha(0.14))
			p.StrokePath(chart.Line(r, xs, ys, chart.CurveMonotone), 2, color)
		})
	}).Height(120).GapX(6).GapY(4).Label("Price history")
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

// ---- footer: refresh cadence and quit ----

func (a *App) footerView(c *mui.Context, t *mui.Theme) {
	mui.Row(c.Key("footer")).Gap(6).AlignItems(mui.Center).Children(func() {
		mui.Text(c, "Every").FontSize(9).TextColor(t.TextMuted)
		mui.Segmented(c.Key("interval"), &a.refreshIdx, "30s", "60s", "5m").
			FontSize(9).OnChange(a.intervalChanged)
		mui.Spacer(c)
		mui.Text(c, "stocksF · menu bar market tracker").FontSize(8).TextColor(t.TextMuted)
		mui.Button(c.Key("quit"), "Quit").FontSize(10).Padding(2, 6).OnClick(a.quit)
	})
}

// trendColor is legible on both light and dark surfaces.
func trendColor(t *mui.Theme, v float64) mui.Color {
	switch {
	case v > 0 && t.Dark:
		return mui.RGB(74, 222, 128)
	case v > 0:
		return mui.RGB(22, 163, 74)
	case v < 0 && t.Dark:
		return mui.RGB(248, 113, 113)
	case v < 0:
		return mui.RGB(220, 38, 38)
	default:
		return t.TextMuted
	}
}
