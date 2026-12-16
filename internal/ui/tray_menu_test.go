package ui

import (
	"testing"
)

// The tray's right-click menu is deliberately tiny: everything configurable
// lives in the standalone Settings window.
func TestTrayMenuIsRefreshSettingsQuitOnly(t *testing.T) {
	a := New(testStore(t), nil)
	menu := a.buildTrayMenu()

	if it := menu.ItemByID("refresh"); it == nil || it.Label != "Refresh Now" {
		t.Fatalf("refresh item = %+v", it)
	}
	set := menu.ItemByID("settings")
	if set == nil || set.Label != "Settings" || set.Accelerator != "CmdOrCtrl+," || len(set.Submenu) != 0 {
		t.Fatalf("settings item must be a plain Settings (⌘,) action: %+v", set)
	}
	if it := menu.ItemByID("quit"); it == nil || it.Label != "Quit stocksF" || it.Click == nil {
		t.Fatalf("quit item must have explicit Click handler: %+v", it)
	}
	for _, gone := range []string{
		"status", "trayFormat", "trayFormat:standard", "refreshInterval", "interval:60s",
		"proxy", "proxy:system", "proxy:setURL", "rotateTray", "launchAtLogin",
		"hotkey:set", "hotkey:enable", "exportConfig", "importConfig",
	} {
		if it := menu.ItemByID(gone); it != nil {
			t.Errorf("menu must not carry %q any more: %+v", gone, it)
		}
	}
}

func TestTraySettingsItemOpensSingleWindow(t *testing.T) {
	a := New(testStore(t), nil)
	menu := a.buildTrayMenu()
	item := menu.ItemByID("settings")
	item.Click(item, nil)
	item.Click(item, nil)
	if a.sw.opens != 2 {
		t.Fatalf("Settings… should route every click to OpenSettings, got %d", a.sw.opens)
	}
	if a.sw.win != nil || a.isReady() {
		t.Fatal("headless OpenSettings must not create a native window")
	}
}

func TestTrayQuitItemTriggersQuitAndAllowsSettingsClose(t *testing.T) {
	a := New(testStore(t), nil)
	quitCalls := 0
	a.quitFn = func() { quitCalls++ }

	menu := a.buildTrayMenu()
	item := menu.ItemByID("quit")
	if item == nil || item.Click == nil {
		t.Fatalf("quit menu item missing Click handler: %+v", item)
	}
	if item.Role != "" {
		t.Fatalf("quit menu item must not rely on native RoleQuit (breaks nested PopUpMenu tracking on macOS): %q", item.Role)
	}

	item.Click(item, nil)
	if quitCalls != 1 {
		t.Fatalf("quitFn called %d times, want 1", quitCalls)
	}
	if !a.sw.quitting {
		t.Fatal("clicking Quit must mark a.sw.quitting = true before windows close")
	}
}

func TestBeginQuitMarksSettingsWindowQuitting(t *testing.T) {
	a := New(testStore(t), nil)
	if a.sw.quitting {
		t.Fatal("sw.quitting should start false")
	}
	a.BeginQuit()
	if !a.sw.quitting {
		t.Fatal("BeginQuit must set sw.quitting = true so OnClose does not veto quit")
	}
}
