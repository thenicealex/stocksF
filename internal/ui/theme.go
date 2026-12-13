package ui

import (
	"fmt"
	"math"
	"sync/atomic"

	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/config"
)

// resolveDarkMode computes the effective dark/light appearance from the
// persisted ThemeMode ("auto" | "light" | "dark") and live system dark flag.
func resolveDarkMode(themeMode string, systemIsDark bool) bool {
	switch config.NormalizeThemeMode(themeMode) {
	case config.ThemeDark:
		return true
	case config.ThemeLight:
		return false
	default:
		return systemIsDark
	}
}

// redUpConvention flips the semantic up/down colors (CN/JP style: red up,
// green down). It is process-wide so every surface (flyout, chart, tray
// icons, settings preview) swaps together without threading a flag around.
var redUpConvention atomic.Bool

func setRedUp(v bool) { redUpConvention.Store(v) }
func isRedUp() bool   { return redUpConvention.Load() }

// Scheme A: Obsidian Liquid Glass geometry & typography constants.
const (
	// Strict concentric corner radii
	RadiusFlyout  float32 = 22  // outer glass flyout shell
	RadiusCard    float32 = 14  // inner glass cards (Watchlist, Detail, Converter)
	RadiusRow     float32 = 10  // selected watchlist row & recessed modules
	RadiusSM      float32 = 6   // compact inline badges
	RadiusMD      float32 = 14  // grouped containers
	RadiusCapsule float32 = 999 // full capsules (Radius = Height / 2)
	RadiusPill    float32 = 999 // status pills & percentage badges

	// Control heights
	HeightSM float32 = 26 // compact capsule pills, header buttons, segments
	HeightMD float32 = 32 // search well, single-row converter modules

	// Spacing scale
	BorderHairline float32 = 1
	SpaceXS        float32 = 4
	SpaceSM        float32 = 6
	SpaceMD        float32 = 8
	SpaceLG        float32 = 10

	// Strict 4-step type scale
	FontTitle   float32 = 15 // brand header, detail headline price
	FontSection float32 = 12 // Watchlist, Detail, Converter headers
	FontBody    float32 = 11 // tickers, prices, inputs, selects, buttons
	FontCaption float32 = 9  // subtitles, pct pills, timestamps, axis ticks

	FontMono = "monospace"
)

// DesignTokens centralizes Scheme A: Obsidian Slate Glass (Dark Mode, hue ~222°,
// zero dead neutral greys) and Frosted Porcelain Glass (Light Mode).
type DesignTokens struct {
	Dark bool

	// Translucent luminance layering (alpha in 0.0..1.0)
	BgCanvas        mui.Color // native glass backdrop tint
	BgCard          mui.Color // Watchlist, Detail, Converter glass cards
	BgWell          mui.Color // visibly darker recessed wells (search, segments, converter)
	BgControl       mui.Color // resting slate glass capsule buttons
	BgControlHover  mui.Color // hovered glass controls
	BgPillActive    mui.Color // active blue-tinted luminous capsule (All, 1D)
	BgControlActive mui.Color // luminous cool-blue glass capsule (active nav item)
	RowSelectedTint mui.Color // subtle blue row selection tint (no grey bar)
	BgOverlay       mui.Color // frosted obsidian overlay for hover bar & search popup

	// Specular glass rims & highlights
	RimTop       mui.Color // top edge of 1px top-to-bottom linear gradient rim
	RimBottom    mui.Color // bottom edge of 1px top-to-bottom linear gradient rim
	RimActiveTop mui.Color // luminous blue top highlight for active segment thumb
	SheenTop     mui.Color // faint inner top sheen
	ShadowSoft   mui.Color // soft drop shadow under floating pills/overlays
	BorderSubtle mui.Color // whisper-quiet internal divider hairline
	BorderStrong mui.Color // subtle overlay hairline
	WellDivider  mui.Color // 1px vertical hairline inside converter recessed wells

	// Typography ink
	TextPrimary   mui.Color
	TextSecondary mui.Color
	TextMuted     mui.Color

	// Financial semantics (Emerald / Rose / Pin Blue)
	Positive     mui.Color // #34D399 Dark / #059669 Light
	Negative     mui.Color // #FB7185 Dark / #E11D48 Light
	PillUpFill   mui.Color // 14% emerald pill fill
	PillDownFill mui.Color // 14% rose pill fill
	PillFlatFill mui.Color // neutral flat pill fill

	// Convention-aware market direction colors: Up/Down follow the user's
	// Color Convention (Green Up or Red Up); Positive/Negative stay the
	// fixed success/danger semantics used for status and errors.
	Up         mui.Color
	Down       mui.Color
	UpFill     mui.Color
	DownFill   mui.Color
	Warning    mui.Color
	PinDot     mui.Color // #3B82F6 crisp blue pinned indicator
	Accent     mui.Color
	AccentText mui.Color
	GridLine   mui.Color // quiet 8% slate horizontal chart hairlines
	RefLine    mui.Color // subtle 24% slate dashed previous-close line

	// Geometry & type tokens
	RadiusFlyout  float32
	RadiusCard    float32
	RadiusRow     float32
	RadiusSM      float32
	RadiusMD      float32
	RadiusCapsule float32
	RadiusPill    float32
	HeightSM      float32
	HeightMD      float32

	FontTitle   float32
	FontSection float32
	FontBody    float32
	FontCaption float32
}

// tokens resolves the active Obsidian Slate / Frosted Porcelain DesignTokens.
func tokens(t *mui.Theme) DesignTokens {
	dark := t != nil && t.Dark
	ds := DesignTokens{
		Dark:          dark,
		RadiusFlyout:  RadiusFlyout,
		RadiusCard:    RadiusCard,
		RadiusRow:     RadiusRow,
		RadiusSM:      RadiusSM,
		RadiusMD:      RadiusMD,
		RadiusCapsule: RadiusCapsule,
		RadiusPill:    RadiusPill,
		HeightSM:      HeightSM,
		HeightMD:      HeightMD,
		FontTitle:     FontTitle,
		FontSection:   FontSection,
		FontBody:      FontBody,
		FontCaption:   FontCaption,
		PinDot:        mui.RGB(59, 130, 246), // #3B82F6
	}

	if dark {
		// Obsidian Slate (Hue ~222°, deep midnight navy glass)
		ds.BgCanvas = mui.RGBA(11, 16, 26, 0.80)
		ds.BgCard = mui.RGBA(20, 27, 42, 0.72)
		ds.BgWell = mui.RGBA(9, 13, 22, 0.72)
		ds.BgControl = mui.RGBA(28, 37, 56, 0.62)
		ds.BgControlHover = mui.RGBA(44, 58, 86, 0.74)
		ds.BgPillActive = mui.RGBA(56, 139, 253, 0.22)
		ds.RowSelectedTint = mui.RGBA(34, 52, 86, 0.56)
		ds.BgOverlay = mui.RGBA(14, 19, 30, 0.92)

		ds.RimTop = mui.RGBA(255, 255, 255, 0.14)
		ds.RimBottom = mui.RGBA(148, 163, 184, 0.05)
		ds.RimActiveTop = mui.RGBA(147, 197, 253, 0.36)
		ds.SheenTop = mui.RGBA(148, 163, 184, 0.05)
		ds.ShadowSoft = mui.RGBA(2, 6, 14, 0.34)
		ds.BorderSubtle = mui.RGBA(148, 163, 184, 0.12)
		ds.BorderStrong = mui.RGBA(148, 163, 184, 0.22)
		ds.WellDivider = mui.RGBA(148, 163, 184, 0.14)

		ds.TextPrimary = mui.RGB(241, 245, 249)   // #F1F5F9
		ds.TextSecondary = mui.RGB(142, 155, 174) // #8E9BAE
		ds.TextMuted = mui.RGB(90, 102, 122)      // #5A667A

		ds.Positive = mui.RGB(52, 211, 153)             // #34D399 Emerald
		ds.Negative = mui.RGB(251, 113, 133)            // #FB7185 Rose
		ds.PillUpFill = mui.RGBA(52, 211, 153, 0.14)    // Emerald pill fill
		ds.PillDownFill = mui.RGBA(251, 113, 133, 0.14) // Rose pill fill
		ds.PillFlatFill = mui.RGBA(148, 163, 184, 0.12)
		ds.Warning = mui.RGB(251, 191, 36)
		ds.GridLine = mui.RGBA(148, 163, 184, 0.08)
		ds.RefLine = mui.RGBA(148, 163, 184, 0.24)
	} else {
		// Frosted Porcelain Glass counterpart
		ds.BgCanvas = mui.RGBA(244, 247, 252, 0.62)
		ds.BgCard = mui.RGBA(255, 255, 255, 0.56)
		ds.BgWell = mui.RGBA(15, 23, 42, 0.06)
		ds.BgControl = mui.RGBA(255, 255, 255, 0.64)
		ds.BgControlHover = mui.RGBA(255, 255, 255, 0.86)
		ds.BgPillActive = mui.RGBA(37, 99, 235, 0.14)
		ds.RowSelectedTint = mui.RGBA(37, 99, 235, 0.10)
		ds.BgOverlay = mui.RGBA(248, 250, 253, 0.92)

		ds.RimTop = mui.RGBA(255, 255, 255, 0.85)
		ds.RimBottom = mui.RGBA(15, 23, 42, 0.08)
		ds.RimActiveTop = mui.RGBA(59, 130, 246, 0.28)
		ds.SheenTop = mui.RGBA(255, 255, 255, 0.26)
		ds.ShadowSoft = mui.RGBA(15, 23, 42, 0.10)
		ds.BorderSubtle = mui.RGBA(15, 23, 42, 0.09)
		ds.BorderStrong = mui.RGBA(15, 23, 42, 0.16)
		ds.WellDivider = mui.RGBA(15, 23, 42, 0.10)

		ds.TextPrimary = mui.RGB(15, 23, 42)    // #0F172A
		ds.TextSecondary = mui.RGB(71, 85, 105) // #475569
		ds.TextMuted = mui.RGB(148, 163, 184)   // #94A3B8

		ds.Positive = mui.RGB(5, 150, 105) // #059669
		ds.Negative = mui.RGB(225, 29, 72) // #E11D48
		ds.PillUpFill = mui.RGBA(5, 150, 105, 0.12)
		ds.PillDownFill = mui.RGBA(225, 29, 72, 0.12)
		ds.PillFlatFill = mui.RGBA(15, 23, 42, 0.07)
		ds.Warning = mui.RGB(217, 119, 6)
		ds.GridLine = mui.RGBA(15, 23, 42, 0.07)
		ds.RefLine = mui.RGBA(15, 23, 42, 0.22)
	}

	ds.BgControlActive = ds.BgPillActive
	ds.Up, ds.Down = ds.Positive, ds.Negative
	ds.UpFill, ds.DownFill = ds.PillUpFill, ds.PillDownFill
	if redUpConvention.Load() {
		ds.Up, ds.Down = ds.Negative, ds.Positive
		ds.UpFill, ds.DownFill = ds.PillDownFill, ds.PillUpFill
	}

	if t != nil {
		ds.Accent = t.Accent
		ds.AccentText = t.AccentText
	}
	if ds.Accent == mui.Transparent {
		ds.Accent = ds.PinDot
	}
	if ds.AccentText == mui.Transparent {
		ds.AccentText = mui.RGB(255, 255, 255)
	}
	return ds
}

// roundRectPath builds a closed rounded-rectangle Path for gradient rim strokes.
func roundRectPath(r mui.Rect, rad float32) *mui.Path {
	if r.W <= 0 || r.H <= 0 {
		return &mui.Path{}
	}
	maxR := float32(math.Min(float64(r.W), float64(r.H))) / 2
	if rad > maxR {
		rad = maxR
	}
	if rad < 0 {
		rad = 0
	}
	x0, y0, x1, y1 := r.X, r.Y, r.X+r.W, r.Y+r.H
	p := &mui.Path{}
	p.MoveTo(x0+rad, y0)
	p.LineTo(x1-rad, y0)
	if rad > 0 {
		p.QuadTo(x1, y0, x1, y0+rad)
	}
	p.LineTo(x1, y1-rad)
	if rad > 0 {
		p.QuadTo(x1, y1, x1-rad, y1)
	}
	p.LineTo(x0+rad, y1)
	if rad > 0 {
		p.QuadTo(x0, y1, x0, y1-rad)
	}
	p.LineTo(x0, y0+rad)
	if rad > 0 {
		p.QuadTo(x0, y0, x0+rad, y0)
	}
	p.Close()
	return p
}

// paintGlassRim paints a delicate 1px top-to-bottom specular gradient rim.
func paintGlassRim(p *mui.Painter, r mui.Rect, rad float32, top, bottom mui.Color) {
	if r.W < 2 || r.H < 2 {
		return
	}
	inset := mui.Rect{X: r.X + 0.5, Y: r.Y + 0.5, W: r.W - 1, H: r.H - 1}
	rimRad := rad - 0.5
	if rimRad < 0 {
		rimRad = 0
	}
	p.StrokePathGradient(roundRectPath(inset, rimRad), 1, mui.LinearGradient{
		Angle: 180,
		From:  top,
		To:    bottom,
		Stops: []mui.GradientStop{
			{Color: top, At: 0},
			{Color: bottom, At: 1},
		},
	})
}

// paintGlassSheen paints a faint top inner specular sheen clipped to r.
func paintGlassSheen(p *mui.Painter, r mui.Rect, rad float32, top mui.Color) {
	if r.W < 4 || r.H < 8 {
		return
	}
	sheenH := float32(math.Min(float64(r.H)*0.28, 16))
	p.Clip(r, rad, func() {
		p.FillGradient(mui.Rect{X: r.X, Y: r.Y, W: r.W, H: sheenH}, mui.LinearGradient{
			Angle: 180,
			From:  top,
			To:    top.Alpha(0),
			Stops: []mui.GradientStop{
				{Color: top, At: 0},
				{Color: top.Alpha(0), At: 1},
			},
		}, 0)
	})
}

// styleGlassCard styles an elevated Obsidian / Porcelain glass card with inner
// top sheen and a 1px top-to-bottom specular linear gradient rim.
func styleGlassCard(el mui.Element, ds DesignTokens, radius float32) mui.Element {
	return el.Background(ds.BgCard).Radius(radius).DrawOver(func(p *mui.Painter, r mui.Rect) {
		pt := tokens(p.Theme())
		paintGlassSheen(p, r, radius, pt.SheenTop)
		paintGlassRim(p, r, radius, pt.RimTop, pt.RimBottom)
	})
}

// secondaryInk returns the secondary text color from tokens.
func secondaryInk(t *mui.Theme) mui.Color {
	return tokens(t).TextSecondary
}

// flyoutSurface returns the adaptive Obsidian / Porcelain canvas tint.
func flyoutSurface(t *mui.Theme) mui.Color {
	return tokens(t).BgCanvas
}

// flyoutBackgroundHex returns the opaque fallback hex (#0C1018 in Dark Mode,
// #F4F7FC in Light Mode).
func flyoutBackgroundHex(dark bool) string {
	c := mui.RGB(244, 247, 252)
	if dark {
		c = mui.RGB(12, 16, 24) // #0C1018
	}
	return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
}

// fadeSurface returns the scroll-fade base color matching the glass card.
func fadeSurface(t *mui.Theme) mui.Color {
	ds := tokens(t)
	if ds.Dark {
		return mui.RGBA(22, 28, 42, 0.90)
	}
	return mui.RGBA(250, 252, 255, 0.90)
}

// gridInk returns the quiet horizontal chart gridline color.
func gridInk(t *mui.Theme) mui.Color {
	return tokens(t).GridLine
}
