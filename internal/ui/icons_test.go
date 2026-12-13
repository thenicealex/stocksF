package ui

import (
	"testing"

	mui "github.com/egoist/mygo/ui"
)

func TestIconRegistryCompleteAndValid(t *testing.T) {
	if len(iconRegistry) == 0 {
		t.Fatal("iconRegistry must not be empty")
	}
	for id, spec := range iconRegistry {
		if spec == nil {
			t.Fatalf("icon %q has nil spec", id)
		}
		if spec.sfName == "" {
			t.Errorf("icon %q has empty SF Symbol name", id)
		}
		if spec.svg == nil {
			t.Errorf("icon %q has nil parsed SVG fallback", id)
		}
	}

	// Verify RenderIcon renders cleanly in a headless frame for every icon.
	tt := mui.NewTester(func(c *mui.Context) {
		mui.Row(c).Children(func() {
			for id := range iconRegistry {
				RenderIcon(c, id, 14, mui.RGB(241, 245, 249))
			}
		})
	}, 400, 100)
	tt.Frame()
}

func TestTrayMenuHasTemplateIcons(t *testing.T) {
	a := New(testStore(t), nil)
	menu := a.buildTrayMenu()
	for _, id := range []string{"refresh", "settings", "quit"} {
		it := menu.ItemByID(id)
		if it == nil {
			t.Fatalf("missing tray menu item %q", id)
		}
		if it.Icon == nil {
			t.Errorf("tray menu item %q missing template icon", id)
		}
	}
}
