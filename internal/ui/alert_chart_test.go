package ui

import (
	"testing"

	"stocksf/internal/config"
	"stocksf/internal/market"
)

func TestRevealNotificationSelectsSymbolAndResetsFilter(t *testing.T) {
	a, _, tt := newHeadless(t)
	a.setFilter(market.CategoryCrypto)
	a.selectSymbol("BTCUSDT")
	a.focusedRow = "BTCUSDT"
	a.hoverIdx = 2

	a.RevealNotification("alert/NVDA")
	if a.filter != "" || a.filterIdx != 0 {
		t.Fatalf("expected filter reset to All, got filter=%q idx=%d", a.filter, a.filterIdx)
	}
	if a.selected != "NVDA" {
		t.Fatalf("selected = %q, want NVDA", a.selected)
	}
	if a.focusedRow != "NVDA" {
		t.Fatalf("focusedRow = %q, want NVDA", a.focusedRow)
	}
	if a.hoverIdx != -1 {
		t.Fatalf("hoverIdx = %d, want -1", a.hoverIdx)
	}

	// Case-insensitive prefix and surrounding whitespace normalize cleanly.
	a.setFilter(market.CategoryCrypto)
	a.RevealNotification("  ALERT/aapl  ")
	if a.filter != "" || a.selected != "AAPL" || a.focusedRow != "AAPL" {
		t.Fatalf("unexpected state after normalized id: filter=%q selected=%q focused=%q",
			a.filter, a.selected, a.focusedRow)
	}
	tt.Frame()
	if !tt.HasText("Detail: AAPL") {
		t.Fatalf("detail header did not follow RevealNotification: %v", tt.Texts())
	}

	// Symbols present in the persisted watchlist still resolve before any snapshot arrives.
	cold := New(testStore(t), nil)
	cold.setFilter(market.CategoryCrypto)
	cold.RevealNotification("alert/NVDA")
	if cold.filter != "" || cold.selected != "NVDA" || cold.focusedRow != "NVDA" {
		t.Fatalf("watchlist fallback failed: filter=%q selected=%q focused=%q",
			cold.filter, cold.selected, cold.focusedRow)
	}
}

func TestRevealNotificationUnknownOrEmptyPreservesSelection(t *testing.T) {
	a, _, _ := newHeadless(t)
	a.setFilter(market.CategoryCrypto)
	a.selectSymbol("BTCUSDT")
	a.focusedRow = "BTCUSDT"

	for _, id := range []string{"", "   ", "alert/", "alert/   ", "other/NVDA", "alert/UNKNOWN_XYZ"} {
		a.RevealNotification(id)
		if a.filter != market.CategoryCrypto || a.selected != "BTCUSDT" || a.focusedRow != "BTCUSDT" {
			t.Fatalf("RevealNotification(%q) mutated state: filter=%q selected=%q focused=%q",
				id, a.filter, a.selected, a.focusedRow)
		}
	}
}

func TestDetailChartAlertReferenceLine(t *testing.T) {
	a, store, tt := newHeadless(t)
	q, ok := a.snap.Quote("AAPL")
	if !ok {
		t.Fatal("AAPL missing from test snapshot")
	}
	s, has := q.History["1D"]
	if !has || !chartableHistory(s) {
		t.Fatal("AAPL 1D series not chartable")
	}

	// Baseline: no alert configured.
	tt.Frame()
	if a.chartCache.alertAt != -1 {
		t.Fatalf("baseline alertAt = %v, want -1", a.chartCache.alertAt)
	}
	baseTicks := append([]string(nil), func() []string {
		out := make([]string, len(a.chartCache.yt))
		for i, tk := range a.chartCache.yt {
			out[i] = tk.Label
		}
		return out
	}()...)

	// In-range armed AlertAbove populates alertAt in [0, 1].
	mid := (s.Min + s.Max) / 2
	if err := store.Update(func(c *config.Config) {
		c.SetAlert(config.Alert{Symbol: "AAPL", Direction: config.AlertAbove, Target: mid})
	}); err != nil {
		t.Fatalf("set above alert: %v", err)
	}
	tt.Frame()
	if a.chartCache.alertTarget != mid || a.chartCache.alertDir != config.AlertAbove || !a.chartCache.alertArmed {
		t.Fatalf("cache alert fields not updated: %+v", a.chartCache)
	}
	if a.chartCache.alertAt < 0 || a.chartCache.alertAt > 1 {
		t.Fatalf("in-range alertAt = %v, want in [0, 1]", a.chartCache.alertAt)
	}
	firstAlertAt := a.chartCache.alertAt

	// Updating target and direction invalidates cache and shifts alertAt.
	lower := s.Min + (s.Max-s.Min)*0.25
	if err := store.Update(func(c *config.Config) {
		c.SetAlert(config.Alert{Symbol: "AAPL", Direction: config.AlertBelow, Target: lower})
	}); err != nil {
		t.Fatalf("set below alert: %v", err)
	}
	tt.Frame()
	if a.chartCache.alertTarget != lower || a.chartCache.alertDir != config.AlertBelow || !a.chartCache.alertArmed {
		t.Fatalf("cache did not reflect updated alert: %+v", a.chartCache)
	}
	if a.chartCache.alertAt < 0 || a.chartCache.alertAt > 1 || a.chartCache.alertAt == firstAlertAt {
		t.Fatalf("updated alertAt = %v (prev %v), want distinct value in [0, 1]", a.chartCache.alertAt, firstAlertAt)
	}

	// Disarming updates alertArmed while keeping in-range alertAt.
	if err := store.Update(func(c *config.Config) { c.DisarmAlert("AAPL") }); err != nil {
		t.Fatalf("disarm alert: %v", err)
	}
	tt.Frame()
	if a.chartCache.alertArmed {
		t.Fatal("expected alertArmed = false after DisarmAlert")
	}
	if a.chartCache.alertAt < 0 || a.chartCache.alertAt > 1 {
		t.Fatalf("disarmed in-range alertAt = %v, want in [0, 1]", a.chartCache.alertAt)
	}

	// Out-of-range target sets alertAt == -1 without distorting the Y-axis domain.
	far := s.Max * 10
	if err := store.Update(func(c *config.Config) {
		c.SetAlert(config.Alert{Symbol: "AAPL", Direction: config.AlertAbove, Target: far})
	}); err != nil {
		t.Fatalf("set far alert: %v", err)
	}
	tt.Frame()
	if a.chartCache.alertAt != -1 {
		t.Fatalf("out-of-range alertAt = %v, want -1", a.chartCache.alertAt)
	}
	if len(a.chartCache.yt) != len(baseTicks) {
		t.Fatalf("Y-axis tick count changed for out-of-range alert: got %d want %d", len(a.chartCache.yt), len(baseTicks))
	}
	for i, tk := range a.chartCache.yt {
		if tk.Label != baseTicks[i] {
			t.Fatalf("Y-axis tick[%d] = %q, want %q (domain distorted)", i, tk.Label, baseTicks[i])
		}
	}

	// Removing the alert resets cache alert fields and alertAt == -1.
	if err := store.Update(func(c *config.Config) { c.RemoveAlert("AAPL") }); err != nil {
		t.Fatalf("remove alert: %v", err)
	}
	tt.Frame()
	if a.chartCache.alertAt != -1 || a.chartCache.alertTarget != 0 || a.chartCache.alertDir != "" || a.chartCache.alertArmed {
		t.Fatalf("removed alert left stale cache fields: %+v", a.chartCache)
	}
}
