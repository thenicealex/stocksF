package ui

import (
	"time"

	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/config"
)

// ---- 1. top bar: emerald status capsule, recessed category bar & search well ----

const (
	topBarStatusHeight float32 = 28
	topBarTabsHeight   float32 = 30
	topBarHintHeight   float32 = 16
	searchDropdownGap  float32 = 6
)

func (a *App) topBar(c *mui.Context, t *mui.Theme, ds DesignTokens) {
	mui.Column(c.Key("topbar")).Bind(&a.topBarHandle).Gap(SpaceMD).Children(func() {
		mui.Row(c.Key("statusrow")).Gap(SpaceSM).AlignItems(mui.Center).Children(func() {
			mui.Text(c, "stocksF").FontSize(16).Bold().TextColor(ds.TextPrimary).NoWrap()

			// Compact frameless status indicator directly beside the title:
			// glowing emerald/amber/muted dot + bare monospace timestamp ("22:19").
			statusLabel, statusKind := statusPillState(a.snap, time.Now())
			dotColor := ds.Positive
			statusInk := ds.TextSecondary
			switch statusKind {
			case "warning":
				dotColor = ds.Warning
				statusInk = ds.Warning
			case "muted":
				dotColor = ds.TextMuted
				statusInk = ds.TextMuted
			}
			pill := mui.Row(c.Key("statusPill")).
				Height(24).Radius(12).Padding(0, 6).Gap(4).
				AlignItems(mui.Center).
				Label("Status").Tooltip("Show provider diagnostics").
				OnClick(a.toggleDiagnostics)
			if pill.Hovered() {
				pill.Background(ds.BgControl.Alpha(0.55))
			} else {
				pill.Background(mui.Transparent)
			}
			pill.Children(func() {
				mui.Box(c.Key("statusDot")).Size(14, 14).Shrink(0).Draw(func(p *mui.Painter, r mui.Rect) {
					cx, cy := r.X+r.W/2, r.Y+r.H/2
					fillDot := func(rad float32, col mui.Color) {
						p.Fill(mui.Rect{X: cx - rad, Y: cy - rad, W: 2 * rad, H: 2 * rad}, col, rad)
					}
					if statusKind != "muted" {
						fillDot(6.4, dotColor.Alpha(0.08))
						fillDot(5.0, dotColor.Alpha(0.16))
					}
					fillDot(3.2, dotColor)
				})
				mui.Text(c, statusLabel).Font(FontMono).FontSize(11).
					TextColor(statusInk).SingleLine().NoWrap()
			})

			mui.Spacer(c)

			// Red clickable diagnostics pill appears only when errors > 0.
			if a.snap.Errors > 0 {
				mui.Row(c.Key("errors")).
					Height(topBarStatusHeight).Radius(14).Padding(0, 9).Gap(4).
					AlignItems(mui.Center).Shrink(0).
					Background(ds.PillDownFill).
					Label(a.errorsText()).Tooltip("Show provider diagnostics").
					OnClick(a.toggleDiagnostics).
					Children(func() {
						RenderIcon(c, IconWarning, 11.5, ds.Negative)
						mui.Text(c, a.errorsText()).Font(FontMono).FontSize(ds.FontCaption).
							TextColor(ds.Negative).SingleLine().NoWrap()
					})
			}

			// Scheme 2: Mini Sliding Capsule theme switcher (Auto | Light | Dark).
			a.themeCapsuleView(c, ds)

			// Circular 28x28 Refresh icon button with smooth rotation while polling.
			refBtn := mui.Row(c.Key("refresh")).
				Size(topBarStatusHeight, topBarStatusHeight).Radius(14).Shrink(0).
				AlignItems(mui.Center).Justify(mui.Center).
				Label("Refresh").Tooltip("Refresh quotes (⌘R)").
				Focusable().OnClick(a.refreshNow)
			refHover := refBtn.Hovered()
			refInk := ds.TextSecondary
			if refHover {
				refBtn.Background(ds.BgControlHover).Shadow(0, 2, 6, 0, ds.ShadowSoft)
				refInk = ds.TextPrimary
			} else {
				refBtn.Background(ds.BgControl)
			}
			refBtn.DrawOver(func(p *mui.Painter, r mui.Rect) {
				pt := tokens(p.Theme())
				paintGlassRim(p, r, r.H/2, pt.RimTop, pt.RimBottom)
			}).Children(func() {
				icon := RenderIcon(c, IconRefresh, 13.5, refInk)
				if a.refreshing.Load() {
					icon.Rotate(icon.Loop("refreshSpin", 850*time.Millisecond, mui.Linear) * 360)
				}
			})
		})

		mui.Row(c.Key("tabsRow")).AlignItems(mui.Center).Children(func() {
			seg := glassSegmented(c, ds, "tabs", &a.filterIdx,
				[]string{"All", "Stocks", "Indices", "Commodities", "Forex", "Crypto"},
				true, a.filterChanged)
			seg.Height(topBarTabsHeight).Radius(15).DrawOver(func(p *mui.Painter, r mui.Rect) {
				pt := tokens(p.Theme())
				paintGlassRim(p, r, r.H/2, pt.RimTop.Alpha(0.6), pt.RimBottom)
			})
		})

		// Recessed search well with crisp magnifying glass icon on the left.
		mui.Row(c.Key("symbolrow")).Height(ds.HeightMD).Radius(ds.RadiusRow).
			Padding(0, 10).Gap(6).AlignItems(mui.Center).
			Background(ds.BgWell).
			DrawOver(func(p *mui.Painter, r mui.Rect) {
				pt := tokens(p.Theme())
				paintGlassRim(p, r, pt.RadiusRow, pt.RimTop.Alpha(0.55), pt.RimBottom)
			}).Children(func() {
			mui.Row(c.Key("searchIcon")).Size(16, 16).Shrink(0).
				AlignItems(mui.Center).Justify(mui.Center).Children(func() {
				RenderIcon(c, IconSearch, 13, ds.TextMuted)
			})
			input := mui.TextInput(c.Key("symbol"), &a.symbolInput).
				Bind(&a.symbolHandle).
				Placeholder("Search symbol or alias (BTC, GOLD, USD/CNY)…").Label("Symbol").
				Grow(1).Height(26).
				Background(mui.Transparent).Border(0, mui.Transparent).
				TextColor(ds.TextPrimary).FontSize(ds.FontBody).
				OnChange(a.searchChanged).
				OnSubmit(a.submitSymbol)
			input.OnShortcut(0, mui.KeyDown, func() { a.moveSearchSel(1) })
			input.OnShortcut(0, mui.KeyUp, func() { a.moveSearchSel(-1) })
			if !a.searchDismissed && a.searchQuery != "" && len(a.searchResults) > 0 {
				input.OnShortcut(0, mui.KeyEscape, a.dismissSearch)
			}
			if a.symbolInput != "" {
				clrBtn := mui.Row(c.Key("clearSearch")).
					Size(20, 20).Radius(10).Shrink(0).
					AlignItems(mui.Center).Justify(mui.Center).
					Label("Clear search").Tooltip("Clear search").
					OnClick(func() {
						a.symbolInput = ""
						a.clearSearch()
						a.invalidatePanel()
					})
				clrInk := ds.TextMuted
				if clrBtn.Hovered() {
					clrInk = ds.TextPrimary
				}
				clrBtn.Children(func() {
					RenderIcon(c, IconClearCircle, 13.5, clrInk)
				})
			}
		})
		if hint := a.symbolHintText(); hint != "" {
			mui.Text(c, hint).FontSize(ds.FontCaption).TextColor(ds.TextSecondary).
				SingleLine().Ellipsis("…")
		}
	})
}

// themeCapsuleView renders the Scheme 2 Mini Sliding Capsule (Auto | Light | Dark)
// in the main flyout header, 28px tall with a floating glass thumb behind the
// active vector icon.
func (a *App) themeCapsuleView(c *mui.Context, ds DesignTokens) {
	trackBg := mui.RGBA(15, 23, 42, 0.08)
	if ds.Dark {
		trackBg = mui.RGBA(10, 13, 20, 0.58)
	}
	track := mui.Row(c.Key("themeCapsule")).
		Height(topBarStatusHeight).Width(82).Radius(14).Padding(3).Gap(2).
		AlignItems(mui.Center).Shrink(0).
		Background(trackBg).
		DrawOver(func(p *mui.Painter, r mui.Rect) {
			pt := tokens(p.Theme())
			paintGlassRim(p, r, r.H/2, pt.RimTop.Alpha(0.55), pt.RimBottom)
		})

	slots := []struct {
		mode    string
		label   string
		tooltip string
		icon    IconID
	}{
		{config.ThemeAuto, "Theme Auto", "Theme: Auto (follow system)", IconThemeAuto},
		{config.ThemeLight, "Theme Light", "Theme: Light", IconThemeLight},
		{config.ThemeDark, "Theme Dark", "Theme: Dark", IconThemeDark},
	}

	track.Children(func() {
		activeMode := config.NormalizeThemeMode(a.themeMode)
		activeIdx := 0
		for i, s := range slots {
			if s.mode == activeMode {
				activeIdx = i
				break
			}
		}

		// Dedicated paint-only sliding glass thumb driven by MotionSnappy spring.
		// Slot step = 24px slot width + 2px gap = 26px; zero layout thrashing.
		thumb := mui.Box(c.Key("themeThumb")).
			Absolute().Left(3).Top(3).Size(24, 22).Radius(11).PassThrough()
		thumbX := thumb.Spring("x", float32(activeIdx)*26, MotionSnappy)
		thumb.Translate(thumbX, 0)
		if ds.Dark {
			thumb.Background(mui.RGBA(56, 139, 253, 0.24)).
				DrawOver(func(p *mui.Painter, r mui.Rect) {
					paintGlassRim(p, r, r.H/2, mui.RGBA(147, 197, 253, 0.34), mui.RGBA(147, 197, 253, 0.06))
				})
		} else {
			thumb.Background(mui.RGBA(255, 255, 255, 0.88)).
				Shadow(0, 1, 3, 0, ds.ShadowSoft).
				DrawOver(func(p *mui.Painter, r mui.Rect) {
					pt := tokens(p.Theme())
					paintGlassRim(p, r, r.H/2, pt.RimTop, pt.RimBottom)
				})
		}

		for _, s := range slots {
			s := s
			active := activeMode == s.mode
			slot := mui.Row(c.Key("theme:"+s.mode)).
				Size(24, 22).Radius(11).Shrink(0).
				AlignItems(mui.Center).Justify(mui.Center).
				Label(s.label).Tooltip(s.tooltip).
				OnClick(func() { a.setThemeMode(s.mode) })
			hovered := slot.Hovered()
			inkTarget := mui.RGB(100, 116, 139) // #64748B inactive
			if active {
				inkTarget = ds.TextPrimary
			} else if hovered {
				inkTarget = ds.TextPrimary.Alpha(0.82)
			}
			ink := slot.AnimateColor("ink", inkTarget, MotionMicro)
			slot.Children(func() {
				RenderIcon(c, s.icon, 12.5, ink)
			})
		}
	})
}
