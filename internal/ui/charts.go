package ui

import (
	"fmt"
	"math"
	"time"

	mui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"

	"stocksf/internal/market"
)

// trendColor is legible on both light and dark surfaces. It is called from
// Draw callbacks with p.Theme(), so a system appearance flip needs no
// manual repaint hook.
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

// inverseColors is the tooltip's theme-turned-over pair. LightTheme and
// DarkTheme leave Inverse/InverseText zero, so fall back exactly as MyGo's
// own Tooltip does.
func inverseColors(t *mui.Theme) (fill, ink mui.Color) {
	fill, ink = t.Inverse, t.InverseText
	if fill == mui.Transparent {
		fill = t.Text
	}
	if ink == mui.Transparent {
		ink = t.Background
	}
	return fill, ink
}

// sessionColors maps the backend's coarse "positive"/"warning"/"muted"
// hint onto theme colors; the translucent pill adapts to Dark Mode.
func sessionColors(t *mui.Theme, s market.Session) (fg, bg mui.Color) {
	switch s.SessionColorKind() {
	case "positive":
		fg = t.Success
	case "warning":
		fg = t.Warning
	default:
		fg = t.TextMuted
	}
	if fg == mui.Transparent {
		if t.Dark {
			fg = mui.RGB(161, 161, 170)
		} else {
			fg = mui.RGB(113, 113, 122)
		}
	}
	alpha := float32(0.14)
	if t.Dark {
		alpha = 0.24
	}
	return fg, fg.Alpha(alpha)
}

func sessionLabel(s market.Session) string {
	if s == "" {
		return string(market.SessionClosed)
	}
	return string(s)
}

// flatTail reports whether the newest samples are effectively unchanged,
// which is common once a session closes. It gives the post-market line a
// caption instead of looking like a broken chart.
func flatTail(s market.Series) bool {
	n := len(s.Points)
	if n < 3 {
		return false
	}
	last := s.Points[n-1].Value
	if last <= 0 {
		return false
	}
	for _, p := range s.Points[n-3:] {
		if math.Abs(p.Value-last)/last > 0.0005 {
			return false
		}
	}
	return true
}

func flatContext(q market.Quote, s market.Series) string {
	if !flatTail(s) {
		return ""
	}
	ref := ""
	if q.ReferencePrice > 0 {
		ref = " · prev close " + formatPrice(q.ReferencePrice)
	}
	switch q.Session {
	case market.SessionAfter:
		return "Flat after-hours" + ref
	case market.SessionPre:
		return "Flat pre-market" + ref
	case market.SessionClosed:
		return "Market closed · flat tail" + ref
	default:
		return "Flat tail" + ref
	}
}

// sparkline is a crisp native line + area. Every color comes from the
// painter's theme; the Draw callback itself only paints.
func sparkline(c *mui.Context, key string, values []float64, changePct float64) {
	box := mui.Box(c.Key(key)).Size(48, 22)
	xs, ys := sparkPoints(values)
	if len(xs) < 2 {
		return
	}
	box.Draw(func(p *mui.Painter, r mui.Rect) {
		pt := p.Theme()
		col := trendColor(pt, changePct)
		inset := float32(2)
		inner := mui.Rect{X: r.X + inset, Y: r.Y + inset, W: r.W - 2*inset, H: r.H - 2*inset}
		p.FillPath(chart.Area(inner, xs, nil, ys, chart.CurveLinear), col.Alpha(0.15))
		p.StrokePath(chart.Line(inner, xs, ys, chart.CurveLinear), 1.5, col)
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

// periodDelta is the percentage change of a hovered sample from the
// period open, the same baseline the backend uses for q.ChangePct.
func periodDelta(q market.Quote, v float64) float64 {
	if q.OpenPrice <= 0 {
		return 0
	}
	return (v - q.OpenPrice) / q.OpenPrice * 100
}

// detailChart draws gridlines, a dashed previous-close reference, the area
// and the line, then lets chart.Select drive a keyboard/pointer crosshair.
func (a *App) detailChart(c *mui.Context, key string, t *mui.Theme, q market.Quote, s market.Series) {
	y := chart.NewLinear(s.Min, s.Max).Nice(4)
	y.Clamp = true // an out-of-range previous close stays inside the plot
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
	refAt := float32(-1)
	if q.ReferencePrice > 0 {
		refAt = max(0, min(1, y.At(q.ReferencePrice)))
	}

	describe := func(i int) string {
		p := s.Points[i]
		return p.Time.Local().Format("Jan 2 15:04") + " · " +
			formatPrice(p.Value) + " · " + formatPct(periodDelta(q, p.Value))
	}
	label := func(_ chart.Side, tick chart.Tick) {
		mui.Text(c, tick.Label).FontSize(9).TextColor(t.TextMuted).NoWrap()
	}

	chart.Plot(c.Key(key), chart.Axes{Left: yt, Bottom: xt, Label: label}, func(area mui.Element) {
		area.Draw(func(p *mui.Painter, r mui.Rect) {
			pt := p.Theme()
			line := trendColor(pt, q.ChangePct)
			for _, tick := range yt {
				gy := chart.Y(r, tick.At)
				p.Line(r.X, gy, r.X+r.W, gy, 1, pt.Border)
			}
			if refAt >= 0 {
				ry := chart.Y(r, refAt)
				edge := (&mui.Path{}).MoveTo(r.X, ry).LineTo(r.X+r.W, ry)
				p.StrokePath(edge.Cap(mui.ButtCap).Dash(0, 6, 4), 1.5, pt.TextMuted)
			}
			p.FillPath(chart.Area(r, xs, nil, ys, chart.CurveMonotone), line.Alpha(0.14))
			p.StrokePath(chart.Line(r, xs, ys, chart.CurveMonotone), 2, line)
		})

		chart.Select(c, area, &a.hoverIdx, xs, describe)
		if i := a.hoverIdx; i >= 0 && i < len(xs) {
			chart.RuleX(c, xs[i], 1).Background(t.TextMuted.Alpha(0.85))
			chart.Point(c, xs[i], ys[i], 9, 9).Radius(4.5).
				Background(t.Accent).Border(2, t.Surface)
			point := s.Points[i]
			fill, ink := inverseColors(t)
			stamp := point.Time.Local().Format("Jan 2 15:04")
			price := q.Currency + " " + formatPrice(point.Value)
			delta := formatPct(periodDelta(q, point.Value)) + " vs open"
			chart.Anchor(c, xs[i], ys[i], mui.Center, mui.End, func() {
				mui.Column(c.Key("hoverTooltip")).Width(132).Gap(1).
					Background(fill).Radius(5).Padding(5).Children(func() {
					mui.Text(c, stamp).FontSize(9).TextColor(ink).NoWrap()
					mui.Text(c, price).FontSize(9).Bold().TextColor(ink).NoWrap()
					mui.Text(c, delta).FontSize(9).TextColor(ink).NoWrap()
				})
			})
		}
	}).Height(120).GapX(6).GapY(4).Label("Price history")
}
