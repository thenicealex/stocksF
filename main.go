// stocksF is a native, lightweight macOS menu bar market tracker. It uses
// MyGo's pure-Go/Metal UI stack: no WebView, no HTML, no CGO.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"log"
	"time"

	"github.com/egoist/mygo"

	"stocksf/internal/config"
	"stocksf/internal/market"
	appui "stocksf/internal/ui"
)

//go:embed mygo.json
var mygoManifestJSON []byte

func loadAppMeta() (version, identifier string) {
	var m struct {
		Version    string `json:"version"`
		Identifier string `json:"identifier"`
	}
	if err := json.Unmarshal(mygoManifestJSON, &m); err != nil {
		return "dev", ""
	}
	return m.Version, m.Identifier
}

func main() {
	store, err := config.Open()
	if err != nil {
		log.Fatal("config: ", err)
	}
	cfg := store.Config()

	// Apply the persisted proxy route before the first request: a GUI
	// launched .app has no proxy env vars, so "system" falls back to
	// macOS scutil --proxy settings.
	engine, err := market.NewWithProxy(time.Duration(cfg.RefreshSeconds)*time.Second,
		cfg.ProxyMode, cfg.ProxyURL)
	if err != nil {
		log.Print("proxy: ", err, " (falling back to direct)")
		engine = market.New(time.Duration(cfg.RefreshSeconds)*time.Second, nil)
	}
	engine.SetSymbols(cfg.Watchlist)
	engine.SetSmartPower(cfg.SmartPowerEnabled())
	engine.SetWSEnabled(cfg.WSEnabledOrDefault())

	app := appui.New(store, engine)
	ver, bundleID := loadAppMeta()
	app.SetAppMeta(ver, bundleID)
	engine.Subscribe(app.OnQuotes)

	mygo.App.SetName("stocksF")
	// Apply persisted appearance before App.Run so windows start in the saved theme.
	switch cfg.ThemeMode {
	case config.ThemeLight:
		mygo.Theme.SetSource(mygo.ThemeLight)
	case config.ThemeDark:
		mygo.Theme.SetSource(mygo.ThemeDark)
	default:
		mygo.Theme.SetSource(mygo.ThemeSystem)
	}
	// No Dock icon: this is a menu bar agent, not a windowed app. The
	// packaged bundle also declares LSUIElement in mygo.json.
	mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)
	// Closing the flyout must not terminate the agent.
	mygo.App.OnWindowAllClosed(func() {})
	// Clicking a price-alert notification selects the symbol and reveals the flyout.
	mygo.App.OnNotificationClick(func(id string) { app.RevealNotification(id) })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Lifecycle-aware polling: pause background fetches and WebSocket while
	// sleeping, then trigger an immediate lightweight refresh on wake if stale.
	suspendOff := mygo.Power.OnSuspend(func() { engine.Suspend() })
	resumeOff := mygo.Power.OnResume(func() { engine.Resume(ctx) })

	mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) {
		app.BeginQuit()
	})
	mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
		suspendOff()
		resumeOff()
		cancel()
		app.Cleanup()
	})
	mygo.App.WhenReady(app.Ready)

	go func() {
		// Publish the last-known-good disk cache first so the popover shows
		// real (Stale-badged) prices immediately instead of an empty state.
		if err := engine.LoadCache(); err != nil {
			log.Print("cache: ", err)
		}
		engine.Run(ctx)
	}()
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
