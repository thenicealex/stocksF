package ui

import (
	"context"
	"errors"
	"strings"
	"testing"

	"stocksf/internal/update"
)

func TestSettingsSoftwareUpdateCheckAndInstallReplace(t *testing.T) {
	a, _, tt := newSettingsTester(t)
	a.SetAppMeta("0.5.0", update.DefaultBundleID)
	settle(tt)

	if !tt.HasText("Software Update") || !tt.HasText("Version 0.5.0") || !tt.HasText("Check for Updates") {
		t.Fatalf("expected Software Update card on General tab; texts=%v", tt.Texts())
	}

	a.updateCheckFn = func(ctx context.Context, current string) (update.CheckResult, error) {
		if current != "0.5.0" {
			t.Errorf("expected current version 0.5.0, got %q", current)
		}
		return update.CheckResult{
			CurrentVersion: current,
			Available:      true,
			Latest: &update.Release{
				Version: "0.6.0",
				TagName: "v0.6.0",
				DMGName: "stocksf-0.6.0-universal.dmg",
				DMGSize: 12 * 1024 * 1024,
			},
		}, nil
	}

	quitCalled := false
	a.quitFn = func() { quitCalled = true }
	a.updateInstallFn = func(ctx context.Context, rel update.Release, onProgress func(update.Progress)) (update.InstallOutcome, error) {
		if rel.Version != "0.6.0" {
			t.Errorf("expected release 0.6.0, got %q", rel.Version)
		}
		onProgress(update.Progress{Phase: "downloading", Downloaded: 6 * 1024 * 1024, Total: 12 * 1024 * 1024, Percent: 50})
		onProgress(update.Progress{Phase: "verifying", Percent: 100})
		onProgress(update.Progress{Phase: "installing", Percent: 100})
		return update.InstallOutcome{Mode: update.InstallReplaced, AppPath: "/Applications/stocksF.app"}, nil
	}

	// 1. Click Check for Updates -> shows Install v0.6.0.
	mustClick(t, tt, "Software update action")
	if a.sw.updateState != updAvailable {
		t.Fatalf("expected updAvailable, got %d (%q)", a.sw.updateState, a.sw.updateText)
	}
	if !tt.HasText("Install v0.6.0") {
		t.Fatalf("expected Install v0.6.0 button; texts=%v", tt.Texts())
	}

	// 2. Click Install v0.6.0 -> downloads, replaces, and triggers quit for relaunch.
	mustClick(t, tt, "Software update action")
	if !quitCalled {
		t.Fatal("expected quitFn to be called after atomic bundle replacement")
	}
	if a.sw.updateState != updRestarting {
		t.Fatalf("expected updRestarting, got %d (%q)", a.sw.updateState, a.sw.updateText)
	}
}

func TestSettingsSoftwareUpdateFallbackOpenedDMG(t *testing.T) {
	a, _, tt := newSettingsTester(t)
	a.SetAppMeta("0.5.0", update.DefaultBundleID)
	a.sw.updateState = updAvailable
	a.sw.updateRelease = &update.Release{Version: "0.6.0", DMGName: "stocksf-0.6.0.dmg"}
	settle(tt)

	quitCalled := false
	a.quitFn = func() { quitCalled = true }
	a.updateInstallFn = func(ctx context.Context, rel update.Release, onProgress func(update.Progress)) (update.InstallOutcome, error) {
		return update.InstallOutcome{Mode: update.InstallOpenedDMG, DMGPath: "/tmp/stocksf-0.6.0.dmg"}, nil
	}

	mustClick(t, tt, "Software update action")
	if quitCalled {
		t.Fatal("opened_dmg fallback must not quit the running app")
	}
	if a.sw.updateState != updOpenedDMG || !strings.Contains(a.sw.updateText, "Finder") {
		t.Fatalf("expected opened_dmg status, got state=%d text=%q", a.sw.updateState, a.sw.updateText)
	}
}

func TestSettingsSoftwareUpdateUpToDateAndError(t *testing.T) {
	a, _, tt := newSettingsTester(t)
	a.SetAppMeta("0.5.0", update.DefaultBundleID)
	a.updateCheckFn = func(ctx context.Context, current string) (update.CheckResult, error) {
		return update.CheckResult{CurrentVersion: current, Available: false}, nil
	}
	mustClick(t, tt, "Software update action")
	if a.sw.updateState != updUpToDate || !strings.Contains(a.sw.updateText, "Up to date") {
		t.Fatalf("expected up-to-date state, got %d (%q)", a.sw.updateState, a.sw.updateText)
	}

	a.updateCheckFn = func(ctx context.Context, current string) (update.CheckResult, error) {
		return update.CheckResult{}, errors.New("network unreachable")
	}
	mustClick(t, tt, "Software update action")
	if a.sw.updateState != updError || !a.sw.updateFailed || !strings.Contains(a.sw.updateText, "network unreachable") {
		t.Fatalf("expected error state, got %d failed=%v text=%q", a.sw.updateState, a.sw.updateFailed, a.sw.updateText)
	}
}
