package ui

import (
	"path/filepath"
	"testing"
	"time"

	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/config"
)

func advanceToRest(tt *mui.Tester, maxWait time.Duration) {
	step := 16 * time.Millisecond
	for elapsed := time.Duration(0); elapsed < maxWait && tt.FramePending(); elapsed += step {
		tt.Advance(step)
	}
}

func TestAnimationsSettleToZeroIdleFrames(t *testing.T) {
	a, _, tt := newHeadless(t)
	advanceToRest(tt, 2*time.Second)
	if tt.FramePending() {
		t.Fatal("flyout should have zero pending frames at rest")
	}

	// Rapidly toggle theme capsule slots and verify spring settles cleanly.
	for _, label := range []string{"Theme Dark", "Theme Light", "Theme Auto"} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %s: %v", label, err)
		}
		tt.Advance(32 * time.Millisecond)
	}
	advanceToRest(tt, 2*time.Second)
	if tt.FramePending() {
		t.Fatal("theme sliding capsule leaked pending frames after settling")
	}
	if a.refreshing.Load() {
		t.Fatal("refreshing should remain false when idle")
	}

	// Settings sidebar sliding indicator settles cleanly too.
	_, _, st := newSettingsTester(t)
	advanceToRest(st, 2*time.Second)
	mustClick(t, st, "Network section")
	mustClick(t, st, "Data section")
	advanceToRest(st, 2*time.Second)
	if st.FramePending() {
		t.Fatal("settings sidebar spring leaked pending frames after settling")
	}
}

func TestReduceMotionSnapsSpatialSprings(t *testing.T) {
	_, _, tt := newHeadless(t)
	tt.SetPreferences(mui.Preferences{ReduceMotion: true})
	advanceToRest(tt, time.Second)

	if err := tt.Click("Theme Dark"); err != nil {
		t.Fatalf("click Theme Dark: %v", err)
	}
	// NonMotion micro color fade (120ms) finishes quickly; spatial spring snaps immediately.
	advanceToRest(tt, 300*time.Millisecond)
	if tt.FramePending() {
		t.Fatal("ReduceMotion should settle immediately after micro color fade")
	}
}

func TestDetailChartCacheReusesPathsAcrossCrosshairScrub(t *testing.T) {
	a, _, tt := newHeadless(t)
	settle(tt)
	if a.chartCache.linePath == nil || a.chartCache.areaPath == nil {
		t.Fatal("expected Detail Chart paths to be cached after initial render")
	}
	firstLine := a.chartCache.linePath
	firstArea := a.chartCache.areaPath

	// Simulate rapid crosshair scrubbing across multiple points.
	for idx := 0; idx < 5 && idx < len(a.chartCache.xs); idx++ {
		a.hoverIdx = idx
		tt.Frame()
		if a.chartCache.linePath != firstLine || a.chartCache.areaPath != firstArea {
			t.Fatalf("crosshair scrub at idx=%d needlessly rebuilt chart geometry", idx)
		}
	}
}

func TestStoreUpdateAsyncCoalescesAndFlushes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	s, err := config.OpenAt(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{config.ThemeDark, config.ThemeLight, config.ThemeDark, config.ThemeAuto, config.ThemeDark} {
		m := mode
		s.UpdateAsync(func(c *config.Config) { c.ThemeMode = m })
	}
	if err := s.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	reloaded, err := config.OpenAt(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Config().ThemeMode; got != config.ThemeDark {
		t.Fatalf("reloaded ThemeMode = %q, want %q", got, config.ThemeDark)
	}
}

func TestChartBottomTickShiftPreventsEdgeOverflow(t *testing.T) {
	if dx := chartBottomTickShift(0.5); dx != 0 {
		t.Fatalf("middle tick should not shift, got %v", dx)
	}
	if dx := chartBottomTickShift(1.0); dx > -17.9 || dx < -18.1 {
		t.Fatalf("right-edge tick shift = %v, want ~-18", dx)
	}
	if dx := chartBottomTickShift(0.95); dx >= 0 {
		t.Fatalf("near-right tick should shift left, got %v", dx)
	}
	if dx := chartBottomTickShift(0.0); dx != 14 {
		t.Fatalf("left-edge tick shift = %v, want 14", dx)
	}
}

func TestSparkCacheInvalidatesOnInteriorPointChange(t *testing.T) {
	a, _, tt := newHeadless(t)
	settle(tt)

	flat := []float64{100, 100, 100, 100, 100}
	spiky := []float64{100, 150, 100, 50, 100}
	if sparkHash(flat) == sparkHash(spiky) {
		t.Fatal("sparkHash collided on distinct series sharing endpoints and midpoint")
	}

	q := a.snap.BySymbol["AAPL"]
	q.Sparkline = flat
	a.snap = withQuote(a.snap, q)
	tt.Frame()
	firstEntry := a.sparkCache["spark:AAPL"]
	if firstEntry == nil {
		t.Fatal("expected sparkCache entry for AAPL")
	}

	q.Sparkline = spiky
	a.snap = withQuote(a.snap, q)
	tt.Frame()
	secondEntry := a.sparkCache["spark:AAPL"]
	if secondEntry == nil || secondEntry == firstEntry {
		t.Fatal("sparkCache failed to invalidate when interior points changed")
	}
}
