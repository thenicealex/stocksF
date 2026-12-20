package ui

import (
	"testing"

	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/market"
)

func TestOpenSettingsTabClampingAndNavigation(t *testing.T) {
	store := testStore(t)
	a := New(store, nil)
	a.sw.filter = "proxy"

	a.OpenSettingsTab(secNetwork)
	if a.sw.section != secNetwork {
		t.Fatalf("section = %d, want %d", a.sw.section, secNetwork)
	}
	if a.sw.filter != "" {
		t.Fatalf("filter = %q, want empty", a.sw.filter)
	}
	if a.sw.opens != 1 || a.sw.invalidates != 1 {
		t.Fatalf("opens=%d invalidates=%d, want 1/1", a.sw.opens, a.sw.invalidates)
	}

	a.OpenSettingsTab(-5)
	if a.sw.section != secGeneral {
		t.Fatalf("negative tab clamped to %d, want %d", a.sw.section, secGeneral)
	}

	a.OpenSettingsTab(99)
	if a.sw.section != secData {
		t.Fatalf("high tab clamped to %d, want %d", a.sw.section, secData)
	}
}

func TestProxyOnboardingCardShownOnEmptyWithErrors(t *testing.T) {
	store := testStore(t)
	a := New(store, nil)
	a.snap = market.Snapshot{
		Errors:     2,
		ProxyState: "system proxy (127.0.0.1:7890)",
	}
	tt := mui.NewTester(a.view, 420, 720)
	settle(tt)

	for _, want := range []string{
		"Unable to reach market feeds",
		"Proxy: system proxy (127.0.0.1:7890)",
		"Configure a proxy in Network Settings or retry.",
		"Network Settings",
		"Retry Now",
	} {
		if !tt.HasText(want) {
			t.Errorf("onboarding card missing %q; texts: %v", want, tt.Texts())
		}
	}

	if err := tt.Click("Network Settings"); err != nil {
		t.Fatalf("click Network Settings: %v; texts: %v", err, tt.Texts())
	}
	settle(tt)
	if a.sw.section != secNetwork {
		t.Fatalf("sw.section = %d, want secNetwork (%d)", a.sw.section, secNetwork)
	}
	if a.sw.opens != 1 {
		t.Fatalf("sw.opens = %d, want 1", a.sw.opens)
	}

	if err := tt.Click("Retry Now"); err != nil {
		t.Fatalf("click Retry Now: %v; texts: %v", err, tt.Texts())
	}
	settle(tt)
}

func TestProxyOnboardingCardHiddenWhenNoErrors(t *testing.T) {
	store := testStore(t)
	a := New(store, nil)
	a.snap = market.Snapshot{Errors: 0}
	tt := mui.NewTester(a.view, 420, 720)
	settle(tt)

	if tt.HasText("Unable to reach market feeds") {
		t.Errorf("onboarding error card should not appear when Errors == 0: %v", tt.Texts())
	}
	if tt.HasText("Configure proxy in Network Settings") || tt.HasText("Retry Now") {
		t.Errorf("Network Settings button should not appear when Errors == 0: %v", tt.Texts())
	}
	if !tt.HasText("No quotes yet — check Proxy in Network Settings") {
		t.Errorf("expected initial empty message when Errors == 0: %v", tt.Texts())
	}
}

func TestDiagnosticsNetworkSettingsButton(t *testing.T) {
	store := testStore(t)
	a := New(store, nil)
	a.snap = testSnapshot()
	a.snap.ProxyState = "direct"
	a.diagnosticsOpen = true
	a.recompute()

	tt := mui.NewTester(a.view, 420, 720)
	settle(tt)

	if !tt.HasText("Diagnostics") {
		t.Fatalf("diagnostics panel did not render: %v", tt.Texts())
	}
	if !tt.HasText("Network Settings") {
		t.Fatalf("diagnostics panel missing Network Settings button: %v", tt.Texts())
	}
	if err := tt.Click("Network Settings"); err != nil {
		t.Fatalf("click diagnostics Network Settings: %v; texts: %v", err, tt.Texts())
	}
	settle(tt)
	if a.sw.section != secNetwork {
		t.Fatalf("sw.section = %d, want secNetwork (%d)", a.sw.section, secNetwork)
	}
	if a.sw.opens != 1 {
		t.Fatalf("sw.opens = %d, want 1", a.sw.opens)
	}
}
