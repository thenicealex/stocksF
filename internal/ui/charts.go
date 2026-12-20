package ui

import (
	"fmt"
	"math"
	"strings"
	"time"

	mui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"

	"stocksf/internal/config"
	"stocksf/internal/market"
)

// trendColor is legible on both light and dark surfaces. It is called from
// Draw callbacks with p.Theme(), so a system appearance flip needs no
// manual repaint hook.
func trendColor(t *mui.Theme, v float64) mui.Color {
	ds := tokens(t)
	switch {
	case v > 0:
		return ds.Up
	case v < 0:
		return ds.Down
	default:
		return ds.TextMuted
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

// sparkCacheEntry caches normalized points and built screen-space paths for
// one watchlist sparkline so hovering, scrolling, or crosshair scrubbing never
// reallocates or re-tessellates unchanged curves.
type sparkCacheEntry struct {
	n        int
	hash     uint64
	xs, ys   []float32
	rect     mui.Rect
	areaPath *mui.Path
	linePath *mui.Path
}

// sparkHash computes a zero-allocation 64-bit FNV-1a hash over all float64
// points in values so sparkCache never collides on series that share endpoints
// and midpoint.
func sparkHash(values []float64) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64)
	for _, v := range values {
		bits := math.Float64bits(v)
		h ^= bits & 0xff
		h *= prime64
		h ^= (bits >> 8) & 0xff
		h *= prime64
		h ^= (bits >> 16) & 0xff
		h *= prime64
		h ^= (bits >> 24) & 0xff
		h *= prime64
		h ^= (bits >> 32) & 0xff
		h *= prime64
		h ^= (bits >> 40) & 0xff
		h *= prime64
		h ^= (bits >> 48) & 0xff
		h *= prime64
		h ^= (bits >> 56) & 0xff
		h *= prime64
	}
	return h
}

// detailChartCache caches the Detail Chart's axis ticks, normalized points,
// and monotone cubic Bezier paths across crosshair scrub frames.
type detailChartCache struct {
	symbol      string
	rangeIdx    int
	n           int
	firstAt     int64
	lastAt      int64
	lastVal     float64
	refPrice    float64
	alertTarget float64
	alertDir    string
	alertArmed  bool
	xs, ys      []float32
	yt, xt      []chart.Tick
	refAt       float32
	alertAt     float32
	rect        mui.Rect
	areaPath    *mui.Path
	linePath    *mui.Path
}

const maxSparkCacheEntries = 64

// sparkline renders a widened (~118px) inline curve with a 1.6px semantic
// emerald/rose stroke and soft vertical gradient fade, reusing cached geometry.
func (a *App) sparkline(c *mui.Context, key string, values []float64, changePct float64) {
	box := mui.Box(c.Key(key)).Size(118, 24)
	n := len(values)
	if n < 2 {
		return
	}
	if a.sparkCache == nil {
		a.sparkCache = make(map[string]*sparkCacheEntry, 12)
	}
	h := sparkHash(values)
	entry := a.sparkCache[key]
	if entry == nil || entry.n != n || entry.hash != h {
		if entry == nil && len(a.sparkCache) >= maxSparkCacheEntries {
			for k := range a.sparkCache {
				sym := strings.TrimPrefix(k, "spark:")
				if _, active := a.snap.BySymbol[sym]; !active {
					delete(a.sparkCache, k)
				}
			}
			if len(a.sparkCache) >= maxSparkCacheEntries {
				clear(a.sparkCache)
			}
		}
		xs, ys := sparkPoints(values)
		entry = &sparkCacheEntry{
			n: n, hash: h,
			xs: xs, ys: ys,
		}
		a.sparkCache[key] = entry
	}
	if len(entry.xs) < 2 {
		return
	}
	box.Draw(func(p *mui.Painter, r mui.Rect) {
		pt := p.Theme()
		col := trendColor(pt, changePct)
		inset := float32(2)
		inner := mui.Rect{X: r.X + inset, Y: r.Y + inset, W: r.W - 2*inset, H: r.H - 2*inset}
		if entry.areaPath == nil || entry.rect != inner {
			entry.rect = inner
			entry.areaPath = chart.Area(inner, entry.xs, nil, entry.ys, chart.CurveLinear)
			entry.linePath = chart.Line(inner, entry.xs, entry.ys, chart.CurveLinear)
		}
		p.FillPathGradient(entry.areaPath, mui.LinearGradient{
			Angle: 180,
			From:  col.Alpha(0.18),
			To:    col.Alpha(0),
			Stops: []mui.GradientStop{
				{Color: col.Alpha(0.18), At: 0},
				{Color: col.Alpha(0.03), At: 0.78},
				{Color: col.Alpha(0), At: 1},
			},
		})
		p.StrokePath(entry.linePath, 1.6, col)
	})
}

// alertBellBadge renders a compact bell indicator on resting watchlist rows
// that have an armed price alert.
func alertBellBadge(c *mui.Context, t *mui.Theme, sym string, al config.Alert) {
	ds := tokens(t)
	col := ds.Up
	if al.Direction == config.AlertBelow {
		col = ds.Down
	}
	mui.Row(c.Key("bell:"+sym)).Size(14, 14).AlignItems(mui.Center).Justify(mui.Center).
		Label("Active alert " + sym).
		Tooltip("Price alert " + alertBadgeText(al)).
		Children(func() {
			RenderIcon(c, IconBellFill, 11, col)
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

// chartableHistory rejects an empty, single-point or zero-span series, so
// a degenerate "17:58 → 17:58" label can never render a fake curve.
func chartableHistory(s market.Series) bool {
	if len(s.Points) < 2 {
		return false
	}
	first, last := s.Points[0].Time, s.Points[len(s.Points)-1].Time
	return !first.IsZero() && !last.IsZero() && last.After(first)
}

func detailSummary(q market.Quote, s market.Series) string {
	head := fmt.Sprintf("%s %s  %s (%s)   H %s  L %s",
		q.Currency, formatPrice(q.Price),
		formatChange(q.Change), formatPct(q.ChangePct),
		formatPrice(s.Max), formatPrice(s.Min))
	if len(s.Points) == 0 {
		return head + "   No history"
	}
	if !chartableHistory(s) {
		last := s.Points[len(s.Points)-1].Time
		if last.IsZero() {
			return head + "   No history"
		}
		return head + "   " + historyTime(last, 0)
	}
	first, last := s.Points[0].Time, s.Points[len(s.Points)-1].Time
	span := last.Sub(first)
	firstLabel, lastLabel := historyTime(first, span), historyTime(last, span)
	if firstLabel == lastLabel {
		return head + "   " + firstLabel
	}
	return head + "   " + firstLabel + " → " + lastLabel
}

func historyTime(t time.Time, span time.Duration) string {
	if span > 180*24*time.Hour {
		return t.Local().Format("Jan '06")
	}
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

// detailRangeMeta formats the single muted metadata line beneath the price hero
// (e.g. "H 121.72 · L 117.74 · 22:30 → 22:19").
func detailRangeMeta(s market.Series) string {
	head := fmt.Sprintf("H %s · L %s", formatPrice(s.Max), formatPrice(s.Min))
	if len(s.Points) == 0 {
		return head + " · No history"
	}
	if !chartableHistory(s) {
		last := s.Points[len(s.Points)-1].Time
		if last.IsZero() {
			return head + " · No history"
		}
		return head + " · " + historyTime(last, 0)
	}
	first, last := s.Points[0].Time, s.Points[len(s.Points)-1].Time
	span := last.Sub(first)
	firstLabel, lastLabel := historyTime(first, span), historyTime(last, span)
	if firstLabel == lastLabel {
		return head + " · " + firstLabel
	}
	return head + " · " + firstLabel + " → " + lastLabel
}

// chartYDomain adds ~8% vertical padding above the max and below the min
// (including the previous-close reference price when present) so neither
// curve extrema nor the dashed reference line collide with the X-axis or
// top border.
func chartYDomain(minVal, maxVal, ref float64) (float64, float64) {
	lo, hi := minVal, maxVal
	if lo > hi {
		lo, hi = hi, lo
	}
	if ref > 0 {
		if ref < lo {
			lo = ref
		}
		if ref > hi {
			hi = ref
		}
	}
	span := hi - lo
	pad := span * 0.08
	if pad <= 0 {
		pad = math.Max(math.Abs(hi)*0.01, 0.01)
	}
	return lo - pad, hi + pad
}

// detailChart draws gridlines, a dashed previous-close reference, the area
// and the line, then lets chart.Select drive a keyboard/pointer crosshair.
// chartBottomTickShift keeps edge X-axis labels inside the plot bounds without
// dropping the latest date or shrinking the curve width. chart.Plot centers
// each bottom tick on its At coordinate; labels near 1.0 shift left to sit
// flush with the right edge, and labels near 0.0 shift right clear of the Y-axis.
func chartBottomTickShift(at float32) float32 {
	switch {
	case at > 0.86:
		t := min(float32(1), (at-0.86)/0.14)
		return -18 * t
	case at < 0.08:
		t := min(float32(1), (0.08-at)/0.08)
		return 14 * t
	default:
		return 0
	}
}

func (a *App) detailChart(c *mui.Context, key string, t *mui.Theme, q market.Quote, s market.Series) {
	ds := tokens(t)
	n := len(s.Points)
	first, last := s.Points[0].Time, s.Points[n-1].Time
	lastVal := s.Points[n-1].Value
	al, hasAlert := a.alertRule(q.Symbol)
	alertTarget := 0.0
	alertDir := ""
	alertArmed := false
	if hasAlert && al.Target > 0 {
		alertTarget = al.Target
		alertDir = al.Direction
		alertArmed = al.Armed
	}
	cc := &a.chartCache
	if cc.symbol != q.Symbol || cc.rangeIdx != a.rangeIdx || cc.n != n ||
		cc.firstAt != first.UnixNano() || cc.lastAt != last.UnixNano() ||
		cc.lastVal != lastVal || cc.refPrice != q.ReferencePrice ||
		cc.alertTarget != alertTarget || cc.alertDir != alertDir || cc.alertArmed != alertArmed {
		yLo, yHi := chartYDomain(s.Min, s.Max, q.ReferencePrice)
		y := chart.NewLinear(yLo, yHi).Nice(4)
		y.Clamp = true // an out-of-range previous close stays inside the plot
		y.Format = formatPrice
		yt := y.Ticks(4)

		span := last.Sub(first)
		x := chart.NewTime(first, last)
		x.Format = func(at time.Time) string { return historyTime(at, span) }
		xt := x.Ticks(4)

		xs := make([]float32, n)
		ys := make([]float32, n)
		for i, p := range s.Points {
			xs[i], ys[i] = x.At(p.Time), y.At(p.Value)
		}
		refAt := float32(-1)
		if q.ReferencePrice > 0 {
			refAt = max(0, min(1, y.At(q.ReferencePrice)))
		}
		alertAt := float32(-1)
		if alertTarget > 0 && alertTarget >= yLo && alertTarget <= yHi {
			alertAt = max(0, min(1, y.At(alertTarget)))
		}
		*cc = detailChartCache{
			symbol: q.Symbol, rangeIdx: a.rangeIdx, n: n,
			firstAt: first.UnixNano(), lastAt: last.UnixNano(),
			lastVal: lastVal, refPrice: q.ReferencePrice,
			alertTarget: alertTarget, alertDir: alertDir, alertArmed: alertArmed,
			xs: xs, ys: ys, yt: yt, xt: xt, refAt: refAt, alertAt: alertAt,
		}
	}
	xs, ys, yt, xt, refAt, alertAt := cc.xs, cc.ys, cc.yt, cc.xt, cc.refAt, cc.alertAt

	describe := func(i int) string {
		p := s.Points[i]
		return p.Time.Local().Format("Jan 2 15:04") + " · " +
			formatPrice(p.Value) + " · " + formatPct(periodDelta(q, p.Value))
	}
	label := func(side chart.Side, tick chart.Tick) {
		txt := mui.Text(c, tick.Label).Font(FontMono).FontSize(ds.FontCaption).TextColor(ds.TextSecondary).NoWrap()
		if side == chart.Bottom {
			if dx := chartBottomTickShift(tick.At); dx != 0 {
				txt.Translate(dx, 0)
			}
		}
	}

	chart.Plot(c.Key(key), chart.Axes{Left: yt, Bottom: xt, Label: label}, func(area mui.Element) {
		area.Draw(func(p *mui.Painter, r mui.Rect) {
			pt := p.Theme()
			pds := tokens(pt)
			line := trendColor(pt, q.ChangePct)
			for _, tick := range yt {
				gy := chart.Y(r, tick.At)
				p.Line(r.X, gy, r.X+r.W, gy, 1, pds.GridLine)
			}
			if refAt >= 0 {
				ry := chart.Y(r, refAt)
				edge := (&mui.Path{}).MoveTo(r.X, ry).LineTo(r.X+r.W, ry)
				p.StrokePath(edge.Cap(mui.ButtCap).Dash(0, 5, 4), 1, pds.RefLine)
			}
			if alertAt >= 0 {
				ay := chart.Y(r, alertAt)
				edge := (&mui.Path{}).MoveTo(r.X, ay).LineTo(r.X+r.W, ay)
				col := pds.TextMuted.Alpha(0.55)
				if alertArmed {
					switch alertDir {
					case config.AlertAbove:
						col = pds.Positive.Alpha(0.75)
					case config.AlertBelow:
						col = pds.Negative.Alpha(0.75)
					}
				}
				p.StrokePath(edge.Cap(mui.ButtCap).Dash(0, 3, 3), 1, col)
			}
			if cc.areaPath == nil || cc.rect != r {
				cc.rect = r
				cc.areaPath = chart.Area(r, xs, nil, ys, chart.CurveMonotone)
				cc.linePath = chart.Line(r, xs, ys, chart.CurveMonotone)
			}
			// Soft top-only gradient fading cleanly to 0% before the baseline
			// so emerald/rose never pools into a murky wash at the bottom axis.
			p.FillPathGradient(cc.areaPath, mui.LinearGradient{
				Angle: 180,
				From:  line.Alpha(0.18),
				To:    line.Alpha(0),
				Stops: []mui.GradientStop{
					{Color: line.Alpha(0.18), At: 0},
					{Color: line.Alpha(0.04), At: 0.60},
					{Color: line.Alpha(0), At: 0.90},
					{Color: line.Alpha(0), At: 1},
				},
			})
			p.StrokePath(cc.linePath, 2, line)
		})

		chart.Select(c, area, &a.hoverIdx, xs, describe)
		if i := a.hoverIdx; i >= 0 && i < len(xs) {
			chart.RuleX(c, xs[i], 1).Background(ds.TextSecondary.Alpha(0.75))
			chart.Point(c, xs[i], ys[i], 9, 9).Radius(4.5).
				Background(trendColor(t, q.ChangePct)).Border(2, ds.BgOverlay)
			point := s.Points[i]
			stamp := point.Time.Local().Format("Jan 2 15:04")
			price := q.Currency + " " + formatPrice(point.Value)
			delta := formatPct(periodDelta(q, point.Value)) + " vs open"
			chart.Anchor(c, xs[i], ys[i], mui.Center, mui.End, func() {
				mui.Column(c.Key("hoverTooltip")).Width(138).Gap(1).
					Background(ds.BgOverlay).Radius(ds.RadiusRow).Padding(SpaceSM).
					Shadow(0, 4, 14, 0, ds.ShadowSoft).
					DrawOver(func(p *mui.Painter, r mui.Rect) {
						pt := tokens(p.Theme())
						paintGlassRim(p, r, pt.RadiusRow, pt.RimTop, pt.RimBottom)
					}).Children(func() {
					mui.Text(c, stamp).Font(FontMono).FontSize(ds.FontCaption).TextColor(ds.TextSecondary).NoWrap()
					mui.Text(c, price).Font(FontMono).FontSize(ds.FontCaption).Bold().TextColor(ds.TextPrimary).NoWrap()
					mui.Text(c, delta).Font(FontMono).FontSize(ds.FontCaption).TextColor(trendColor(t, periodDelta(q, point.Value))).NoWrap()
				})
			})
		}
	}).Height(110).GapX(6).GapY(4).Margin(2, 4, 0, 0).Label("Price history")
}
