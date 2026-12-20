package ui

import (
	"fmt"
	"math"
	"strings"
	"time"

	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/market"
)

// exchangeLabel never presents an offline/demo fixture as a real venue.
// A sample quote is stale data, not a NASDAQ or CBOE feed.
func exchangeLabel(q market.Quote) string {
	exchange := strings.TrimSpace(q.Exchange)
	lower := strings.ToLower(exchange)
	if strings.Contains(lower, "sample") || strings.Contains(lower, "demo") {
		return "Sample data"
	}
	return exchange
}

// actionButton renders a standardized Obsidian Liquid Glass capsule button
// (full capsule Radius = Height/2, zero solid wireframe border, top-lit rim).
func actionButton(c *mui.Context, ds DesignTokens, key, label, accessibleLabel, tooltip string, onClick func()) mui.Element {
	rad := ds.HeightSM / 2
	btn := mui.Button(c.Key(key), label).
		Height(ds.HeightSM).
		Radius(rad).
		Padding(0, 10).
		FontSize(ds.FontBody).
		TextColor(ds.TextPrimary).
		Border(0, mui.Transparent).
		OnClick(onClick)
	if accessibleLabel != "" {
		btn.Label(accessibleLabel)
	}
	if tooltip != "" {
		btn.Tooltip(tooltip)
	}
	hovered := btn.Hovered()
	if hovered {
		btn.Background(ds.BgControlHover).Shadow(0, 2, 6, 0, ds.ShadowSoft)
	} else {
		btn.Background(ds.BgControl)
	}
	btn.DrawOver(func(p *mui.Painter, r mui.Rect) {
		pt := tokens(p.Theme())
		top, bot := pt.RimTop.Alpha(0.75), pt.RimBottom
		if hovered {
			top = pt.RimTop
		}
		paintGlassRim(p, r, r.H/2, top, bot)
	})
	return btn
}

// glassSegmented renders a Scheme A segmented capsule: a visibly darker
// recessed track (BgWell) with a luminous blue-tinted active capsule thumb
// (BgPillActive + RimActiveTop highlight).
func glassSegmented(c *mui.Context, ds DesignTokens, key string, selected *int, labels []string, grow bool, onChange func()) mui.Element {
	parts := mui.SegmentedBase(c.Key(key), selected, len(labels))
	track := parts.Track.
		Height(ds.HeightSM).
		Radius(ds.HeightSM/2).
		Padding(2).
		Gap(2).
		AlignItems(mui.Stretch).
		Background(ds.BgWell).
		Border(0, mui.Transparent)
	if grow {
		track.Grow(1)
	}
	if onChange != nil {
		track.OnChange(onChange)
	}
	track.Children(func() {
		for i, label := range labels {
			active := i == *selected
			seg := parts.Segment(i).
				Radius((ds.HeightSM-4)/2).
				Padding(0, 7).
				AlignItems(mui.Center).
				Justify(mui.Center).
				Border(0, mui.Transparent)
			if grow {
				seg.Grow(1)
			}
			hovered := seg.Hovered()
			ink := ds.TextSecondary
			bgTarget := mui.Transparent
			switch {
			case active:
				ink = ds.TextPrimary
				bgTarget = ds.BgPillActive
				seg.Shadow(0, 1, 3, 0, ds.ShadowSoft).
					DrawOver(func(p *mui.Painter, r mui.Rect) {
						pt := tokens(p.Theme())
						paintGlassRim(p, r, r.H/2, pt.RimActiveTop, pt.RimBottom)
					})
			case hovered:
				ink = ds.TextPrimary
				bgTarget = ds.BgControl
			}
			seg.Background(seg.AnimateColor("segBg", bgTarget, MotionMicro))
			seg.Children(func() {
				txt := mui.Text(c, label).FontSize(ds.FontCaption).TextColor(ink).SingleLine().NoWrap()
				if active {
					txt.Bold()
				}
			})
		}
	})
	return track
}

// pctPill renders a full, non-truncating percentage change capsule with
// semantic emerald/rose fill and generous horizontal padding so "+4.68%" or
// "-12.34%" never clips into "...".
func pctPill(c *mui.Context, ds DesignTokens, key string, pct float64, ink mui.Color) {
	bg := ds.PillFlatFill
	switch {
	case pct > 0:
		bg = ds.UpFill
	case pct < 0:
		bg = ds.DownFill
	}
	mui.Box(c.Key(key)).
		Radius(ds.RadiusCapsule).
		Padding(1, 6).
		Background(bg).
		Shrink(0).
		AlignItems(mui.Center).
		Justify(mui.Center).
		Children(func() {
			mui.Text(c, formatPct(pct)).
				Font(FontMono).
				FontSize(ds.FontCaption).
				Bold().
				TextColor(ink).
				NoWrap()
		})
}

// view builds one frame of the flyout. It is pure with respect to app
// state: everything it does is read state or declare a widget/action.
// The single exception is drainSearch, which applies an already computed
// headless lookup on this (main) thread before anything reads the results.
func (a *App) view(c *mui.Context) {
	a.drainSearch()
	t := a.applyViewTheme(c)
	ds := tokens(t)
	svc := c.Services()

	// Keyboard-first workflow inside the open flyout.
	c.OnWindowShortcut(mui.Cmd, mui.KeyF, func() { a.symbolHandle.SelectAll(c) })
	c.OnWindowShortcut(0, mui.KeySlash, func() {
		if !a.anyTextInputFocused(c) {
			a.symbolHandle.SelectAll(c)
		}
	})
	c.OnWindowShortcut(mui.Cmd, mui.KeyC, func() {
		if !a.anyTextInputFocused(c) {
			a.copySelectedQuote(svc)
		}
	})
	c.OnWindowShortcut(mui.Cmd, mui.KeyR, func() { a.refreshNow() })
	c.OnWindowShortcut(mui.Cmd, mui.KeyComma, a.OpenSettings)
	c.OnWindowShortcut(0, mui.KeyDown, func() {
		if !a.anyTextInputFocused(c) {
			a.stepSelection(1)
		}
	})
	c.OnWindowShortcut(0, mui.KeyUp, func() {
		if !a.anyTextInputFocused(c) {
			a.stepSelection(-1)
		}
	})
	c.OnWindowShortcut(0, mui.KeyEscape, func() {
		switch {
		case a.alertSymbol != "":
			a.cancelAlertEditor()
		case a.diagnosticsOpen:
			a.diagnosticsOpen = false
		default:
			a.dismissFlyout()
		}
	})

	c.Root().Background(mui.Transparent)
	box := mui.Column(c).Fill().
		Background(ds.BgCanvas).
		Radius(ds.RadiusFlyout).
		DrawOver(func(p *mui.Painter, r mui.Rect) {
			pt := tokens(p.Theme())
			paintGlassRim(p, r, pt.RadiusFlyout, pt.RimTop, pt.RimBottom)
		})
	box.Padding(SpaceMD, SpaceLG).Gap(SpaceSM).Children(func() {
		a.topBar(c, t, ds)
		a.diagnosticsView(c, t)
		a.watchlistView(c, t, ds)
		a.alertEditorView(c, t)
		a.detailView(c, t, ds)
		a.converterView(c, t, ds)
		a.searchDropdown(c, t)
	})
}

// ---- 3. selected asset: deduplicated Detail hero + quiet emerald/rose chart ----

func (a *App) sessionBadgeView(c *mui.Context, t *mui.Theme, s market.Session) {
	ds := tokens(t)
	fg := ds.TextSecondary
	if s.SessionColorKind() == "positive" {
		fg = ds.Positive
	} else if s.SessionColorKind() == "warning" {
		fg = ds.Warning
	}
	mui.Box(c.Key("sessionBadge")).Label("Session " + sessionLabel(s)).Children(func() {
		mui.Text(c, sessionLabel(s)).FontSize(10).TextColor(fg).NoWrap()
	})
}

func (a *App) detailView(c *mui.Context, t *mui.Theme, ds DesignTokens) {
	q, ok := a.snap.Quote(a.selected)
	if !ok && len(a.snap.Quotes) > 0 {
		q, ok = a.snap.Quotes[0], true
	}
	kind := rangeKey(a.rangeIdx)
	styleGlassCard(
		mui.Column(c.Key("detailSection")).Gap(SpaceSM).Padding(SpaceMD, SpaceLG),
		ds, ds.RadiusCard,
	).Children(func() {
		headerRow := mui.Row(c.Key("detailHeader")).Gap(SpaceSM).AlignItems(mui.Center)
		if ok {
			headerRow.Label("Detail: " + q.Symbol)
		}
		headerRow.Children(func() {
			heading := "Chart — select a watchlist row"
			if ok {
				heading = q.Symbol
			}
			mui.Text(c, heading).FontSize(13).Bold().TextColor(ds.TextPrimary).NoWrap()
			if ok {
				a.sessionBadgeView(c, t, q.Session)
				if ex := exchangeLabel(q); ex != "" {
					mui.Text(c, ex).FontSize(10).TextColor(ds.TextMuted).NoWrap()
				}
			}
			mui.Spacer(c)
			glassSegmented(c, ds, "range", &a.rangeIdx,
				[]string{"1D", "1W", "1M", "3M", "1Y", "YTD"},
				false, a.rangeChanged)
		})
		if !ok {
			if len(a.snap.Quotes) == 0 {
				mui.Text(c, "No quotes yet — check Proxy in Network Settings").
					FontSize(ds.FontBody).TextColor(ds.TextSecondary).SingleLine()
			} else {
				mui.Text(c, "Waiting for quotes…").FontSize(ds.FontBody).TextColor(ds.TextSecondary)
			}
			return
		}
		series, has := q.History[kind]
		if !has || !chartableHistory(series) {
			note := "No history for this range."
			if len(series.Points) > 0 && !series.Points[len(series.Points)-1].Time.IsZero() {
				note = "No history for this range · " +
					historyTime(series.Points[len(series.Points)-1].Time, 0)
			}
			mui.Text(c, note).FontSize(ds.FontBody).TextColor(ds.TextSecondary).SingleLine()
			return
		}

		// Single-line hero price bar matching mockup:
		// USD  121.64  +5.440 (+4.68%)   H 121.72 · L 117.74
		deltaCol := trendColor(t, q.ChangePct)
		mui.Column(c.Key("detailMetaBlock")).Gap(2).Children(func() {
			mui.Row(c.Key("detailPriceRow")).Gap(SpaceSM).AlignItems(mui.Center).Children(func() {
				mui.Text(c, q.Currency).FontSize(10).TextColor(ds.TextSecondary).NoWrap()
				mui.Text(c, formatPrice(q.Price)).
					Font(FontMono).FontSize(19).Bold().TextColor(ds.TextPrimary).NoWrap()
				mui.Text(c, fmt.Sprintf("%s (%s)", formatChange(q.Change), formatPct(q.ChangePct))).
					Font(FontMono).FontSize(10.5).Bold().TextColor(deltaCol).NoWrap()
				mui.Spacer(c)
				mui.Text(c, fmt.Sprintf("H %s · L %s", formatPrice(series.Max), formatPrice(series.Min))).
					Font(FontMono).FontSize(ds.FontCaption).TextColor(ds.TextSecondary).NoWrap()
			})
			a.perpMetaRow(c, ds, q, time.Now())
			if note := flatContext(q, series); note != "" {
				mui.Text(c, note).FontSize(ds.FontCaption).TextColor(ds.TextMuted).SingleLine()
			}
		})
		a.detailChart(c, "chart:"+kind, t, q, series)
	})
}

// perpMicroBadge renders a compact muted "PERP" tag next to perpetual tickers.
func perpMicroBadge(c *mui.Context, ds DesignTokens, key string) {
	mui.Row(c.Key(key)).Padding(1, 4).Radius(3).Shrink(0).
		AlignItems(mui.Center).Justify(mui.Center).
		Background(ds.BgControl).
		Children(func() {
			mui.Text(c, "PERP").FontSize(8.5).Bold().TextColor(ds.TextMuted).NoWrap()
		})
}

func fundingRateColor(ds DesignTokens, rate float64) mui.Color {
	if math.IsNaN(rate) || math.IsInf(rate, 0) {
		return ds.TextSecondary
	}
	if fmt.Sprintf("%.4f", math.Abs(rate*100)) == "0.0000" {
		return ds.TextSecondary
	}
	if rate > 0 {
		return ds.Positive
	}
	return ds.Negative
}

// perpMetaRow renders a compact, subtle metadata strip for perpetual futures
// showing Funding Rate (plus countdown when next settlement is in the future)
// and Mark Price. Non-perp quotes render nothing so layout height is unchanged.
func (a *App) perpMetaRow(c *mui.Context, ds DesignTokens, q market.Quote, now time.Time) {
	if !q.HasFunding && q.MarkPrice <= 0 {
		return
	}
	mui.Row(c.Key("detailPerpMeta")).Gap(SpaceSM).AlignItems(mui.Center).Children(func() {
		if q.HasFunding {
			fundingText := "Funding " + formatFundingRate(q.FundingRate)
			if cd := formatFundingCountdown(q.NextFundingAt, now); cd != "" {
				fundingText += " · " + cd
			}
			mui.Text(c, fundingText).
				Font(FontMono).FontSize(ds.FontCaption).TextColor(fundingRateColor(ds, q.FundingRate)).NoWrap()
		}
		if q.MarkPrice > 0 {
			if q.HasFunding {
				mui.Spacer(c)
			}
			mui.Text(c, "Mark "+formatPrice(q.MarkPrice)).
				Font(FontMono).FontSize(ds.FontCaption).TextColor(ds.TextSecondary).NoWrap()
		}
	})
}
