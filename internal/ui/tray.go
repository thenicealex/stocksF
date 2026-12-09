package ui

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"time"

	"github.com/egoist/mygo"

	"stocksf/internal/config"
	"stocksf/internal/market"
)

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
	if !a.ready || !a.rotateTray || a.rotationStop != nil {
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
	if a.ready {
		a.stopRotation()
		a.startRotation()
	}
	a.updateTray()
	a.invalidatePanel()
}

// launchAtLoginChanged persists the switch and registers/unregisters the
// login item. Everything run-loop-dependent is gated by a.ready.
func (a *App) launchAtLoginChanged() {
	value := a.launchAtLogin
	if a.store != nil {
		_ = a.store.Update(func(c *config.Config) { c.LaunchAtLogin = value })
	}
	if !a.ready {
		return
	}
	if err := mygo.App.SetOpenAtLogin(value); err != nil {
		a.footerStatus = "Login item unavailable: " + shortError(err.Error())
	} else if value {
		a.footerStatus = "Starts at login"
	} else {
		a.footerStatus = "Login item off"
	}
	a.invalidatePanel()
}

// flashOnQuotes compares the displayed ticker's price with the previous
// snapshot: a short-lived ▲/▼ in the fixed-width title, plus a green/red
// dot icon. Both are cleared by a cancellable timer.
func (a *App) flashOnQuotes(previous market.Snapshot) {
	if a.tray == nil || !a.ready {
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
	a.flashTimer = time.AfterFunc(trayFlashTime, func() {
		mygo.RunOnMain(func() {
			if a.tray == nil || !a.ready {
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
	_ = a.tray.SetIcon(trayDotPNG(dir, a.tray.Dark()), false)
}

// trayDotPNG renders a 32x32 (16pt @2x) colored dot in pure Go. A colored
// icon is deliberately NOT a template icon, so macOS does not recolor it.
// dark reflects the menu bar only — never the chart's appearance.
func trayDotPNG(dir int, dark bool) []byte {
	var c color.RGBA
	switch {
	case dir > 0 && dark:
		c = color.RGBA{R: 74, G: 222, B: 128, A: 255}
	case dir > 0:
		c = color.RGBA{R: 22, G: 163, B: 74, A: 255}
	case dir < 0 && dark:
		c = color.RGBA{R: 248, G: 113, B: 113, A: 255}
	case dir < 0:
		c = color.RGBA{R: 220, G: 38, B: 38, A: 255}
	case dark:
		c = color.RGBA{R: 161, G: 161, B: 170, A: 255}
	default:
		c = color.RGBA{R: 113, G: 113, B: 122, A: 255}
	}
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			dx, dy := float64(x)-15.5, float64(y)-15.5
			if dx*dx+dy*dy <= 12*12 {
				img.SetRGBA(x, y, c)
			}
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}
