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
	if it := menu.ItemByID("quit"); it == nil || it.Label != "Quit stocksF" {
		t.Fatalf("quit item = %+v", it)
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
