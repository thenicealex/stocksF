package ui

import (
	"fmt"
	"strings"
	"time"

	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/market"
)

const maxDiagnosticRows = 8

// proxyStateLabel keeps an unreported or overlong engine state friendly.
func proxyStateLabel(state string) string {
	state = strings.TrimSpace(state)
	if state == "" {
		return "not reported"
	}
	return shortError(state)
}

// staleBadgeText is the explicit age/provenance label shown whenever the
// displayed prices came from disk or every live feed failed. It never
// claims that fabricated sample prices are real.
func staleBadgeText(s market.Snapshot) string {
	if !s.Offline && !s.Cached {
		return ""
	}
	age := ago(s.Updated, time.Now())
	switch {
	case s.Cached:
		return "Stale · " + age + " (disk cache)"
	case s.Offline:
		return "Stale · " + age + " (offline)"
	default:
		return ""
	}
}

// dataProvenance is the short cache/network line shared by both panels.
func dataProvenance(s market.Snapshot) string {
	age := ago(s.Updated, time.Now())
	switch {
	case s.Cached:
		return "Disk cache · " + age
	case s.Offline:
		return "Offline · " + age
	case len(s.Quotes) == 0:
		return "No quotes yet"
	default:
		return "Last refresh · " + age
	}
}

// compactAge renders a short relative age without "ago" for the compact
// header status pill (e.g. "now", "1m", "2h").
func compactAge(at, now time.Time) string {
	if at.IsZero() {
		return "—"
	}
	d := now.Sub(at)
	switch {
	case d < 45*time.Second:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// statusPillState returns the compact header pill text and status kind
// ("live", "warning", "muted") so the old full-width amber banner is folded
// into one clean top-right indicator.
func statusPillState(s market.Snapshot, now time.Time) (label string, kind string) {
	switch {
	case s.Cached:
		return "Cached · " + compactAge(s.Updated, now), "warning"
	case s.Offline:
		return "Offline · " + compactAge(s.Updated, now), "warning"
	case len(s.Quotes) == 0:
		return "Waiting…", "muted"
	default:
		if s.Updated.IsZero() {
			return "Live", "live"
		}
		return s.Updated.Local().Format("15:04"), "live"
	}
}

func (a *App) toggleDiagnostics() { a.diagnosticsOpen = !a.diagnosticsOpen }

// diagnosticsView is a compact inline panel directly below the top bar.
// The list is capped so a provider outage cannot push the chart and
// converter off the flyout.
func (a *App) diagnosticsView(c *mui.Context, t *mui.Theme) {
	if !a.diagnosticsOpen {
		return
	}
	ds := tokens(t)
	provenance := dataProvenance(a.snap)
	if stale := staleBadgeText(a.snap); stale != "" {
		provenance = stale
	}
	switch {
	case a.snap.WSConnected:
		provenance += " · Crypto WS: live"
	case a.snap.WSReconnecting:
		provenance += " · Crypto WS: reconnecting (REST fallback)"
	}
	shown := min(len(a.snap.Diagnostics), maxDiagnosticRows)

	styleGlassCard(mui.Column(c.Key("diagnostics")).Gap(SpaceXS).Padding(SpaceMD), ds, ds.RadiusCard).Children(func() {
		mui.Row(c.Key("diagnosticsHeader")).Gap(SpaceXS).AlignItems(mui.Center).Children(func() {
			mui.Text(c, "Diagnostics").FontSize(ds.FontSection).Bold().NoWrap()
			mui.Text(c, "Proxy: "+proxyStateLabel(a.snap.ProxyState)).FontSize(ds.FontCaption).
				TextColor(ds.TextSecondary).Grow(1).SingleLine().Ellipsis("…")
			mui.Button(c.Key("diagNetworkSettings"), "Network Settings").
				Tooltip("Open Network Settings").FontSize(ds.FontCaption).
				Height(20).Radius(ds.RadiusSM).Padding(0, 6).
				OnClick(func() { a.OpenSettingsTab(secNetwork) })
			mui.Button(c.Key("closeDiagnostics"), "×").Label("Close diagnostics").
				Tooltip("Close diagnostics (Esc)").FontSize(ds.FontCaption).
				Height(20).Radius(ds.RadiusSM).Padding(0, 5).
				OnClick(func() { a.diagnosticsOpen = false })
		})
		mui.Text(c, provenance).FontSize(ds.FontCaption).TextColor(ds.TextSecondary).SingleLine().Ellipsis("…")

		if shown == 0 {
			mui.Text(c, "All providers healthy").FontSize(ds.FontCaption).
				TextColor(ds.Positive).SingleLine()
			return
		}
		for i := 0; i < shown; i++ {
			d := a.snap.Diagnostics[i]
			mui.Row(c.Key(fmt.Sprintf("diagnostic:%d:%s:%s", i, d.Symbol, d.Provider))).
				Height(20).Gap(SpaceXS).AlignItems(mui.Center).Children(func() {
				mui.Text(c, d.Symbol).Font(FontMono).FontSize(ds.FontCaption).
					Width(76).SingleLine().Ellipsis("…")
				mui.Text(c, d.Provider).FontSize(ds.FontCaption).TextColor(ds.TextSecondary).
					Width(76).SingleLine().Ellipsis("…")
				mui.Text(c, d.ReasonLabel()).FontSize(ds.FontCaption).TextColor(ds.Negative).
					Grow(1).SingleLine().Ellipsis("…")
				mui.Text(c, ago(d.At, time.Now())).Font(FontMono).FontSize(ds.FontCaption).
					TextColor(ds.TextSecondary).SingleLine().NoWrap()
			})
		}
		if extra := len(a.snap.Diagnostics) - shown; extra > 0 {
			mui.Text(c, fmt.Sprintf("+%d more", extra)).FontSize(ds.FontCaption).
				TextColor(ds.TextSecondary).SingleLine()
		}
	})
}
