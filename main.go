// stocksF is a native, lightweight macOS menu bar market tracker. It uses
// MyGo's pure-Go/Metal UI stack: no WebView, no HTML, no CGO.
package main

import (
	"context"
	"log"
	"time"

	"github.com/egoist/mygo"

	"stocksf/internal/config"
	"stocksf/internal/market"
	appui "stocksf/internal/ui"
)

func main() {
	store, err := config.Open()
	if err != nil {
		log.Fatal("config: ", err)
	}
	cfg := store.Config()

	engine := market.New(time.Duration(cfg.RefreshSeconds)*time.Second, nil)
	engine.SetSymbols(cfg.Watchlist)

	app := appui.New(store, engine)
	engine.Subscribe(app.OnQuotes)

	mygo.App.SetName("stocksF")
	// No Dock icon: this is a menu bar agent, not a windowed app. The
	// packaged bundle also declares LSUIElement in mygo.json.
	mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)
	// Closing the flyout must not terminate the agent.
	mygo.App.OnWindowAllClosed(func() {})
	// Clicking a price-alert notification reveals the flyout.
	mygo.App.OnNotificationClick(func(string) { app.Reveal() })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
		cancel()
		app.Cleanup()
	})
	mygo.App.WhenReady(app.Ready)

	go engine.Run(ctx)
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
