package ui

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/config"
	"stocksf/internal/market"
)

type trayStatus uint8

const (
	trayStatusNone trayStatus = iota
	trayStatusFlat
	trayStatusUp
	trayStatusDown
	trayStatusStale
)

func trayStatusFor(q market.Quote, hasQuote bool, snap market.Snapshot, flashDir int) trayStatus {
	if !hasQuote {
		return trayStatusNone
	}
	if q.Stale || snap.Offline || snap.Cached ||
		(snap.WSReconnecting && q.Category == market.CategoryCrypto) {
		return trayStatusStale
	}
	switch {
	case flashDir > 0:
		return trayStatusUp
	case flashDir < 0:
		return trayStatusDown
	case q.ChangePct > 0:
		return trayStatusUp
	case q.ChangePct < 0:
		return trayStatusDown
	default:
		return trayStatusFlat
	}
}

// traySymbol is the ticker currently shown in the menu bar: the pinned
// symbol, or the rotation cursor over the watchlist.
func (a *App) traySymbol() string {
	pinned := a.pinned()
	if !a.rotateTray || a.store == nil {
		return pinned
	}
	list := a.store.Config().Watchlist
	if len(list) == 0 {
		return pinned
	}
	i := a.rotationIdx
	if i < 0 {
		i = 0
	}
	return list[i%len(list)]
}

func (a *App) rotationSeconds() int {
	if a.store == nil {
		return 5
	}
	secs := a.store.Config().RotationSeconds
	if secs < 2 || secs > 60 {
		secs = 5
	}
	return secs
}

// startRotation cycles the tray through the watchlist on a cancellable
// ticker. Ready owns it; Cleanup and the footer switch stop it.
func (a *App) startRotation() {
	if !a.isReady() || a.tray == nil || !a.rotateTray || a.rotationStop != nil {
		return
	}
	stop := make(chan struct{})
	a.rotationStop = stop
	interval := time.Duration(a.rotationSeconds()) * time.Second
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				mygo.RunOnMain(func() {
					if a.rotationStop != stop {
						return
					}
					a.rotationIdx++
					a.updateTray()
					a.invalidatePanel()
				})
			}
		}
	}()
}

func (a *App) stopRotation() {
	if a.rotationStop != nil {
		close(a.rotationStop)
		a.rotationStop = nil
	}
}

func (a *App) rotationChanged() {
	if a.store != nil {
		_ = a.store.Update(func(c *config.Config) { c.RotateTray = a.rotateTray })
	}
	if a.isReady() {
		a.stopRotation()
		a.startRotation()
	}
	a.updateTray()
	a.invalidatePanel()
	a.syncLinuxTrayMenu()
}

func (a *App) setOpenAtLogin(open bool) error {
	if a.setOpenAtLoginFn != nil {
		return a.setOpenAtLoginFn(open)
	}
	return mygo.App.SetOpenAtLogin(open)
}

// launchAtLoginChanged registers/unregisters the login item before persisting
// the switch. Everything run-loop-dependent is gated by a.ready.
func (a *App) launchAtLoginChanged() {
	value := a.launchAtLogin
	if a.isReady() {
		if err := a.setOpenAtLogin(value); err != nil {
			prev := !value
			if a.store != nil {
				prev = a.store.Config().LaunchAtLogin
			}
			a.launchAtLogin = prev
			a.settingsStatus = "Login item unavailable: " + shortError(err.Error())
			a.invalidateSettings()
			return
		}
	}
	if a.store != nil {
		if err := a.store.Update(func(c *config.Config) { c.LaunchAtLogin = value }); err != nil {
			a.settingsStatus = "Could not save login item preference"
			a.invalidateSettings()
			return
		}
	}
	if value {
		a.settingsStatus = "Starts at login"
	} else {
		a.settingsStatus = "Login item off"
	}
	a.invalidateSettings()
	a.invalidatePanel()
	a.syncLinuxTrayMenu()
}

// buildTrayMenu constructs the status bar right-click context menu: a clean
// native menu with Refresh Now, Next Ticker, Settings… and Quit. Every
// preference lives in the standalone Settings window.
func (a *App) buildTrayMenu() *mygo.Menu {
	canCycle := a.store != nil && len(a.store.Config().Watchlist) >= 2
	return mygo.NewMenu([]*mygo.MenuItem{
		{
			ID:    "refresh",
			Label: "Refresh Now",
			Icon:  menuIconFor(IconRefresh),
			Click: func(*mygo.MenuItem, *mygo.Window) { a.refreshNow() },
		},
		{
			ID:       "nextTicker",
			Label:    "Next Ticker",
			Icon:     menuIconFor(IconChevronRight),
			Disabled: !canCycle,
			Click:    func(*mygo.MenuItem, *mygo.Window) { a.cyclePinnedSymbol(1) },
		},
		mygo.Separator(),
		{
			ID:          "settings",
			Label:       "Settings",
			Accelerator: "CmdOrCtrl+,",
			Icon:        menuIconFor(IconGeneral),
			Click:       func(*mygo.MenuItem, *mygo.Window) { a.OpenSettings() },
		},
		mygo.Separator(),
		{
			ID:          "quit",
			Label:       "Quit stocksF",
			Accelerator: "CmdOrCtrl+Q",
			Icon:        menuIconFor(IconPower),
			Click:       func(*mygo.MenuItem, *mygo.Window) { a.quit() },
		},
	})
}

func (a *App) syncLinuxTrayMenu() {
	if runtime.GOOS != "linux" || !a.isReady() || a.tray == nil {
		return
	}
	a.trayMenu = a.buildTrayMenu()
	a.tray.SetMenu(a.trayMenu)
}

func (a *App) flashDuration() time.Duration {
	if a.flashDelay > 0 {
		return a.flashDelay
	}
	return trayFlashTime
}

// flashOnQuotes compares the displayed ticker's price with the previous
// snapshot: a short-lived ▲/▼ in the fixed-width title, plus a green/red
// dot icon. Both are cleared by a cancellable timer.
func (a *App) flashOnQuotes(previous market.Snapshot) {
	if !a.hasTray() || !a.isReady() {
		return
	}
	shown := a.traySymbol()
	old, hadOld := previous.Quote(shown)
	now, hasNow := a.snap.Quote(shown)
	if !hadOld || !hasNow || old.Price <= 0 || old.Price == now.Price {
		return
	}
	dir := 1
	if now.Price < old.Price {
		dir = -1
	}
	a.flashDir = dir
	a.updateTray()
	if a.flashTimer != nil {
		a.flashTimer.Stop()
	}
	a.flashGen++
	gen := a.flashGen
	a.flashTimer = time.AfterFunc(a.flashDuration(), func() {
		if !a.isReady() {
			return
		}
		a.runOnMain(func() {
			if !a.hasTray() || !a.isReady() || gen != a.flashGen {
				return
			}
			a.flashDir = 0
			a.updateTray()
		})
	})
}

func (a *App) setTrayIcon(dir int) {
	if a.tray == nil {
		return
	}
	shown := a.traySymbol()
	q, hasQuote := a.snap.Quote(shown)
	a.setTrayIconFor(q, hasQuote, dir)
}

func (a *App) setTrayIconFor(q market.Quote, hasQuote bool, dir int) {
	if a.tray == nil {
		return
	}
	status := trayStatusFor(q, hasQuote, a.snap, dir)
	if status == trayStatusNone {
		_ = a.tray.SetIcon(trayTemplatePNG(), true)
		return
	}
	_ = a.tray.SetIcon(trayStatusIconPNG(status, a.tray.Dark()), false)
}

func (a *App) registerHotkey(accel string) error {
	opts := mygo.GlobalShortcutOptions{Description: "Toggle stocksF flyout"}
	cb := func() { a.toggle() }
	if a.hotkeyRegisterFn != nil {
		return a.hotkeyRegisterFn(accel, opts, cb)
	}
	return mygo.GlobalShortcut.RegisterWith(accel, opts, cb)
}

func (a *App) unregisterHotkey(accel string) {
	if a.hotkeyUnregisterFn != nil {
		a.hotkeyUnregisterFn(accel)
		return
	}
	mygo.GlobalShortcut.Unregister(accel)
}

// applyGlobalHotkey registers or disables the macOS global toggle shortcut.
// Headless runs (a.ready == false) validate the accelerator without touching
// mygo.GlobalShortcut.
func (a *App) applyGlobalHotkey(raw string) error {
	norm, ok := config.NormalizeHotkey(raw)
	if !ok {
		return fmt.Errorf("invalid hotkey %q — use e.g. Cmd+Shift+M", raw)
	}
	if !a.isReady() {
		return nil
	}
	prev := a.registeredHotkey
	if prev == norm {
		return nil
	}
	if prev != "" {
		a.unregisterHotkey(prev)
		a.registeredHotkey = ""
	}
	if norm == "" {
		return nil
	}
	if err := a.registerHotkey(norm); err != nil {
		if prev != "" {
			if reErr := a.registerHotkey(prev); reErr == nil {
				a.registeredHotkey = prev
			}
		}
		return err
	}
	a.registeredHotkey = norm
	return nil
}

func (a *App) clearGlobalHotkey() {
	if a.isReady() && a.registeredHotkey != "" {
		a.unregisterHotkey(a.registeredHotkey)
	}
	a.registeredHotkey = ""
}

// trayDotPNG preserves compatibility with v0.2 callers/tests while delegating
// to the v0.4 anti-aliased semantic status renderer.
func trayDotPNG(dir int, dark bool) []byte {
	status := trayStatusFlat
	if dir > 0 {
		status = trayStatusUp
	} else if dir < 0 {
		status = trayStatusDown
	}
	return trayStatusIconPNG(status, dark)
}

// trayDirectionRGBA is the up/down status glyph color; it honors the user's
// Color Convention (Green Up by default, Red Up swaps them).
func trayDirectionRGBA(up, dark bool) color.RGBA {
	green := color.RGBA{R: 22, G: 163, B: 74, A: 255}
	red := color.RGBA{R: 220, G: 38, B: 38, A: 255}
	if dark {
		green = color.RGBA{R: 74, G: 222, B: 128, A: 255}
		red = color.RGBA{R: 248, G: 113, B: 113, A: 255}
	}
	if up != isRedUp() {
		return green
	}
	return red
}

// trayStatusIconPNG renders a crisp 32x32 (16pt @2x) semantic status glyph in
// pure Go with 4x4 subpixel anti-aliasing: green upward arrow, red downward
// arrow, amber stale/reconnecting dot, or subtle neutral dot.
func trayStatusIconPNG(status trayStatus, dark bool) []byte {
	var c color.RGBA
	switch status {
	case trayStatusUp:
		c = trayDirectionRGBA(true, dark)
	case trayStatusDown:
		c = trayDirectionRGBA(false, dark)
	case trayStatusStale:
		if dark {
			c = color.RGBA{R: 251, G: 191, B: 36, A: 255}
		} else {
			c = color.RGBA{R: 217, G: 119, B: 6, A: 255}
		}
	default:
		if dark {
			c = color.RGBA{R: 161, G: 161, B: 170, A: 255}
		} else {
			c = color.RGBA{R: 113, G: 113, B: 122, A: 255}
		}
	}

	const size = 32
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	inside := func(px, py float64) bool {
		switch status {
		case trayStatusUp:
			// Crisp upward directional vector triangle centered in 32x32.
			return pointInTriangle(px, py, 16, 7.5, 6.5, 23.5, 25.5, 23.5)
		case trayStatusDown:
			// Crisp downward directional vector triangle centered in 32x32.
			return pointInTriangle(px, py, 16, 24.5, 6.5, 8.5, 25.5, 8.5)
		case trayStatusStale:
			// Amber status ring + core dot so stale/reconnecting stands out cleanly.
			dx, dy := px-16, py-16
			d := math.Hypot(dx, dy)
			return d <= 5.2 || (d >= 8.2 && d <= 10.6)
		default:
			dx, dy := px-16, py-16
			return dx*dx+dy*dy <= 5.8*5.8
		}
	}

	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			hits := 0
			for sy := 0; sy < 4; sy++ {
				py := float64(y) + (float64(sy)+0.5)/4.0
				for sx := 0; sx < 4; sx++ {
					px := float64(x) + (float64(sx)+0.5)/4.0
					if inside(px, py) {
						hits++
					}
				}
			}
			if hits > 0 {
				a := uint8((int(c.A)*hits + 8) / 16)
				img.SetNRGBA(x, y, color.NRGBA{R: c.R, G: c.G, B: c.B, A: a})
			}
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

// trayTemplatePNG renders the embedded vector chart glyph at 2x Retina
// (~14pt optical height inside an 18pt menu bar slot) as a monochrome template
// image so macOS tints it cleanly on both light and dark wallpapers.
func trayTemplatePNG() []byte {
	const (
		slotPt = 16
		scale  = 2
	)
	img := mui.Render(func(c *mui.Context) {
		c.Root().Background(mui.Transparent)
		mui.Row(c.Key("trayTpl")).Size(slotPt, slotPt).
			AlignItems(mui.Center).Justify(mui.Center).
			Background(mui.Transparent).Children(func() {
			mui.Icon(c, iconSVG(IconTrayChart)).Size(14, 14).TextColor(mui.RGB(0, 0, 0))
		})
	}, slotPt, slotPt, scale)
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func pointInTriangle(px, py, ax, ay, bx, by, cx, cy float64) bool {
	sign := func(x1, y1, x2, y2, x3, y3 float64) float64 {
		return (x1-x3)*(y2-y3) - (x2-x3)*(y1-y3)
	}
	d1 := sign(px, py, ax, ay, bx, by)
	d2 := sign(px, py, bx, by, cx, cy)
	d3 := sign(px, py, cx, cy, ax, ay)
	hasNeg := d1 < 0 || d2 < 0 || d3 < 0
	hasPos := d1 > 0 || d2 > 0 || d3 > 0
	return !(hasNeg && hasPos)
}

// trayTickerSpec describes one rendered macOS menu bar ticker frame.
type trayTickerSpec struct {
	Symbol   string
	Price    string
	Pct      string
	Status   trayStatus
	PctDir   int // +1 positive, -1 negative, 0 flat/none
	Mode     string
	Dark     bool
	Stale    bool
	HasQuote bool
	RedUp    bool
}

func trayTickerSpecFor(shown string, q market.Quote, hasQuote bool, snap market.Snapshot, dir int, mode string, dark bool) trayTickerSpec {
	sym := strings.TrimSpace(shown)
	if sym == "" {
		sym = "—"
	}
	spec := trayTickerSpec{
		Symbol:   sym,
		Price:    "—",
		Pct:      "—",
		Status:   trayStatusFor(q, hasQuote, snap, dir),
		Mode:     mode,
		Dark:     dark,
		HasQuote: hasQuote,
		RedUp:    isRedUp(),
	}
	if hasQuote {
		spec.Symbol = q.Symbol
		spec.Price = formatPrice(q.Price)
		spec.Pct = formatPct(q.ChangePct)
		spec.Stale = q.Stale
		switch {
		case q.ChangePct > 0:
			spec.PctDir = 1
		case q.ChangePct < 0:
			spec.PctDir = -1
		}
	}
	return spec
}

func (s trayTickerSpec) cacheKey() string {
	return fmt.Sprintf("%s|%s|%s|%d|%d|%s|%t|%t|%t|%t",
		s.Symbol, s.Price, s.Pct, s.Status, s.PctDir, s.Mode, s.Dark, s.Stale, s.HasQuote, s.RedUp)
}

// renderTrayTickerPNG renders a crisp Retina (@2x, 18pt tall) multi-color
// macOS menu bar ticker matching the Scheme A Liquid Glass design:
// glowing emerald/rose/amber status dot + crisp white/dark symbol & tabular
// monospace price + semantic emerald/rose tabular percentage on a transparent
// canvas so it blends natively with macOS's menu bar and hover pill.
func renderTrayTickerPNG(spec trayTickerSpec) []byte {
	const (
		canvasW = 320
		canvasH = 18
		scale   = 2
	)

	var textInk, mutedInk, upInk, downInk, staleInk mui.Color
	if spec.Dark {
		textInk = mui.RGB(248, 250, 252)  // #F8FAFC crisp white
		mutedInk = mui.RGB(148, 163, 184) // #94A3B8 slate muted
		upInk = mui.RGB(52, 211, 153)     // #34D399 emerald
		downInk = mui.RGB(251, 113, 133)  // #FB7185 rose
		staleInk = mui.RGB(251, 191, 36)  // #FBBF24 amber
	} else {
		textInk = mui.RGB(15, 23, 42)     // #0F172A deep obsidian ink
		mutedInk = mui.RGB(100, 116, 139) // #64748B slate
		upInk = mui.RGB(5, 150, 105)      // #059669 deep emerald
		downInk = mui.RGB(225, 29, 72)    // #E11D48 deep rose
		staleInk = mui.RGB(217, 119, 6)   // #D97706 deep amber
	}
	if spec.RedUp {
		upInk, downInk = downInk, upInk
	}

	dotColor := mutedInk
	switch spec.Status {
	case trayStatusUp:
		dotColor = upInk
	case trayStatusDown:
		dotColor = downInk
	case trayStatusStale:
		dotColor = staleInk
	}

	pctColor := mutedInk
	if spec.HasQuote {
		switch {
		case spec.PctDir > 0:
			pctColor = upInk
		case spec.PctDir < 0:
			pctColor = downInk
		}
	}

	img := mui.Render(func(c *mui.Context) {
		c.Root().Background(mui.Transparent)
		mui.Row(c.Key("trayTicker")).
			Height(canvasH).
			Padding(0, 4).
			Gap(6).
			AlignItems(mui.Center).
			Background(mui.Transparent).
			Children(func() {
				// Glowing status dot (3.4pt core + soft concentric radial halo)
				mui.Box(c.Key("dot")).Size(14, canvasH).Shrink(0).Draw(func(p *mui.Painter, r mui.Rect) {
					cx, cy := r.X+r.W/2, r.Y+r.H/2
					fillDot := func(rad float32, col mui.Color) {
						p.Fill(mui.Rect{X: cx - rad, Y: cy - rad, W: 2 * rad, H: 2 * rad}, col, rad)
					}
					// Soft outer radial glow
					fillDot(7.0, dotColor.Alpha(0.06))
					fillDot(5.8, dotColor.Alpha(0.11))
					fillDot(4.7, dotColor.Alpha(0.18))
					// Crisp core circle
					fillDot(3.4, dotColor)
				})

				switch spec.Mode {
				case config.TrayPriceOnly:
					priceText := spec.Price
					if spec.Stale {
						priceText = "~" + priceText
					}
					mui.Text(c, priceText).
						Font(FontMono).FontSize(13).
						TextColor(textInk).SingleLine().NoWrap()
				case config.TrayCompact:
					mui.Text(c, spec.Symbol).
						FontSize(13).Bold().
						TextColor(textInk).SingleLine().NoWrap()
					priceText := spec.Price
					if spec.Stale {
						priceText = "~" + priceText
					}
					mui.Text(c, priceText).
						Font(FontMono).FontSize(13).
						TextColor(textInk).SingleLine().NoWrap()
				default:
					mui.Text(c, spec.Symbol).
						FontSize(13).Bold().
						TextColor(textInk).SingleLine().NoWrap()
					priceText := spec.Price
					if spec.Stale {
						priceText = "~" + priceText
					}
					mui.Text(c, priceText).
						Font(FontMono).FontSize(13).
						TextColor(textInk).SingleLine().NoWrap()
					mui.Text(c, spec.Pct).
						Font(FontMono).FontSize(13).
						TextColor(pctColor).SingleLine().NoWrap()
				}
			})
	}, canvasW, canvasH, scale)

	cropped := cropHorizontalRGBA(img, 4)
	var buf bytes.Buffer
	_ = png.Encode(&buf, cropped)
	return buf.Bytes()
}

// cropHorizontalRGBA trims empty transparent columns on the left and right of
// img while preserving full vertical height and adding padPx transparent pixels
// on each horizontal side.
func cropHorizontalRGBA(img *image.RGBA, padPx int) *image.RGBA {
	b := img.Bounds()
	minX, maxX := b.Max.X, b.Min.X-1
	for y := b.Min.Y; y < b.Max.Y; y++ {
		row := img.Pix[(y-b.Min.Y)*img.Stride:]
		for x := b.Min.X; x < b.Max.X; x++ {
			if row[(x-b.Min.X)*4+3] > 0 {
				if x < minX {
					minX = x
				}
				if x > maxX {
					maxX = x
				}
			}
		}
	}
	if maxX < minX {
		return img
	}
	x0 := max(b.Min.X, minX-padPx)
	x1 := min(b.Max.X, maxX+1+padPx)
	w, h := x1-x0, b.Dy()
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		srcOff := y*img.Stride + (x0-b.Min.X)*4
		dstOff := y * out.Stride
		copy(out.Pix[dstOff:dstOff+w*4], img.Pix[srcOff:srcOff+w*4])
	}
	return out
}

// formatTrayTitle keeps a fixed character count so monospaced ticks never
// jitter the menu bar horizontally.
func formatTrayTitle(q market.Quote) string { return formatTrayTitleFlash(q, 0) }

// formatTrayTitleFlash replaces the first separator with a one-rune
// ▲/▼ marker on a price move, or ~ for a stale/offline-sample quote, so
// the rune count never changes and a sample price is never mistaken for a
// live tick.
func formatTrayTitleFlash(q market.Quote, dir int) string {
	sep := " "
	switch {
	case dir > 0:
		sep = "▲"
	case dir < 0:
		sep = "▼"
	case q.Stale:
		sep = "~"
	}
	return pad(q.Symbol, traySymbolWidth) + sep +
		pad(formatPrice(q.Price), trayPriceWidth) + " " +
		pad(formatPct(q.ChangePct), trayPctWidth)
}

// formatTrayPlaceholder is the same width as a real tick, for the moments
// before the pinned quote arrives.
func formatTrayPlaceholder(sym string) string {
	return pad(sym, traySymbolWidth) + " " +
		pad("—", trayPriceWidth) + " " + pad("—", trayPctWidth)
}

// formatTrayTitleMode formats the menu bar ticker according to the user's
// chosen display format: Standard ("ANT 116.20 -1.92%"), Compact ("ANT 116.20"),
// or Price Only ("116.20").
func formatTrayTitleMode(q market.Quote, dir int, mode string) string {
	sep := " "
	prefix := ""
	switch {
	case dir > 0:
		sep, prefix = "▲", "▲"
	case dir < 0:
		sep, prefix = "▼", "▼"
	case q.Stale:
		sep, prefix = "~", "~"
	}
	switch mode {
	case config.TrayCompact:
		return q.Symbol + sep + formatPrice(q.Price)
	case config.TrayPriceOnly:
		return prefix + formatPrice(q.Price)
	default:
		return formatTrayTitleFlash(q, dir)
	}
}

func formatTrayPlaceholderMode(sym, mode string) string {
	switch mode {
	case config.TrayCompact:
		return sym + " —"
	case config.TrayPriceOnly:
		return "—"
	default:
		return formatTrayPlaceholder(sym)
	}
}

func trayTitleWidth() int { return traySymbolWidth + 1 + trayPriceWidth + 1 + trayPctWidth }

func pad(s string, n int) string {
	r := []rune(s)
	if len(r) >= n {
		return string(r[:n])
	}
	return s + repeat(" ", n-len(r))
}

func repeat(s string, n int) string {
	out := ""
	for i := 0; i < n; i++ {
		out += s
	}
	return out
}

const maxTrayTooltipRows = 6

// formatTrayTooltip builds a multi-line hover summary of up to 6 watchlist
// quotes, flagging offline/cached provenance and the currently pinned symbol.
func formatTrayTooltip(snap market.Snapshot, watchlist []string, pinned string) string {
	var ordered []market.Quote
	if len(watchlist) > 0 {
		bySym := make(map[string]market.Quote, len(snap.BySymbol)+len(snap.Quotes))
		for _, q := range snap.Quotes {
			if q.Symbol != "" {
				bySym[q.Symbol] = q
			}
		}
		for sym, q := range snap.BySymbol {
			bySym[sym] = q
		}
		for _, sym := range watchlist {
			q, ok := bySym[sym]
			if !ok || q.Price <= 0 {
				continue
			}
			if q.Symbol == "" {
				q.Symbol = sym
			}
			ordered = append(ordered, q)
		}
	} else {
		for _, q := range snap.Quotes {
			if q.Price <= 0 {
				continue
			}
			ordered = append(ordered, q)
		}
	}
	if len(ordered) == 0 {
		return "stocksF — market tracker"
	}

	header := "stocksF"
	switch {
	case snap.Offline:
		header = "stocksF · Offline"
	case snap.Cached:
		header = "stocksF · Cached"
	}

	pinnedNorm := config.NormalizeSymbol(pinned)
	limit := len(ordered)
	if limit > maxTrayTooltipRows {
		limit = maxTrayTooltipRows
	}
	lines := make([]string, 0, limit+2)
	lines = append(lines, header)
	for _, q := range ordered[:limit] {
		prefix := "  "
		if pinned != "" && (q.Symbol == pinned || (pinnedNorm != "" && config.NormalizeSymbol(q.Symbol) == pinnedNorm)) {
			prefix = "★ "
		}
		lines = append(lines, fmt.Sprintf("%s%s %s %s",
			prefix, q.Symbol, formatPrice(q.Price), formatPct(q.ChangePct)))
	}
	if len(ordered) > maxTrayTooltipRows {
		lines = append(lines, fmt.Sprintf("+%d more", len(ordered)-maxTrayTooltipRows))
	}
	return strings.Join(lines, "\n")
}

func (a *App) trayTooltip() string {
	var watchlist []string
	if a.store != nil {
		watchlist = a.store.Config().Watchlist
	}
	return formatTrayTooltip(a.snap, watchlist, a.pinned())
}

// cyclePinnedSymbol advances the pinned tray ticker by delta steps around the
// configured watchlist, wrapping modulo len(watchlist).
func (a *App) cyclePinnedSymbol(delta int) {
	if a.store == nil {
		return
	}
	list := a.store.Config().Watchlist
	if len(list) < 2 {
		return
	}
	cur := a.pinned()
	curNorm := config.NormalizeSymbol(cur)
	idx := 0
	for i, sym := range list {
		if sym == cur || (curNorm != "" && config.NormalizeSymbol(sym) == curNorm) {
			idx = i
			break
		}
	}
	n := len(list)
	next := ((idx+delta)%n + n) % n
	a.pin(list[next])
}
