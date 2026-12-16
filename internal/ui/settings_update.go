package ui

import (
	"context"
	"fmt"
	"net/http"

	"github.com/egoist/mygo"

	"stocksf/internal/update"
)

// Software Update state machine values stored in settingsWindow.updateState.
const (
	updIdle = iota
	updChecking
	updUpToDate
	updAvailable
	updDownloading
	updInstalling
	updRestarting
	updOpenedDMG
	updError
)

func (a *App) displayVersion() string {
	if a.appVersion == "" {
		return "dev"
	}
	return a.appVersion
}

func (a *App) updateBusy() bool {
	switch a.sw.updateState {
	case updChecking, updDownloading, updInstalling, updRestarting:
		return true
	default:
		return false
	}
}

func (a *App) updateActionLabel() string {
	switch a.sw.updateState {
	case updChecking:
		return "Checking…"
	case updAvailable:
		if a.sw.updateRelease != nil && a.sw.updateRelease.Version != "" {
			return "Install v" + a.sw.updateRelease.Version
		}
		return "Install Update"
	case updDownloading:
		if a.sw.updateProgress >= 0 {
			return fmt.Sprintf("Downloading %d%%", a.sw.updateProgress)
		}
		return "Downloading…"
	case updInstalling:
		return "Installing…"
	case updRestarting:
		return "Restarting…"
	default:
		return "Check for Updates"
	}
}

func (a *App) updateActionIcon() IconID {
	if a.sw.updateState == updAvailable {
		return IconImport
	}
	return IconRefresh
}

func (a *App) triggerUpdateAction() {
	if a.updateBusy() {
		return
	}
	if a.sw.updateState == updAvailable && a.sw.updateRelease != nil {
		a.installUpdate()
		return
	}
	a.checkForUpdates()
}

// checkForUpdates queries GitHub Releases via the engine's proxy-aware HTTP
// client without blocking the main UI thread.
func (a *App) checkForUpdates() {
	if a.updateBusy() {
		return
	}
	curVer := a.displayVersion()
	fn := a.updateCheckFn
	if fn == nil {
		var client *http.Client
		if a.engine != nil {
			client = a.engine.HTTPClient()
		}
		checker := &update.Checker{Client: client}
		fn = checker.Check
	}

	a.sw.updateState = updChecking
	a.sw.updateFailed = false
	a.sw.updateProgress = -1
	a.sw.updateText = "Checking GitHub Releases…"
	a.invalidateSettings()

	finish := func(res update.CheckResult, err error) {
		if err != nil {
			a.sw.updateState = updError
			a.sw.updateFailed = true
			a.sw.updateText = "Update check failed: " + shortError(err.Error())
			a.invalidateSettings()
			return
		}
		if res.Available && res.Latest != nil {
			a.sw.updateState = updAvailable
			a.sw.updateRelease = res.Latest
			a.sw.updateFailed = false
			if res.Latest.DMGSize > 0 {
				a.sw.updateText = fmt.Sprintf("v%s available (%s) — click Install to update",
					res.Latest.Version, formatBytes(res.Latest.DMGSize))
			} else {
				a.sw.updateText = fmt.Sprintf("v%s available — click Install to update", res.Latest.Version)
			}
			a.invalidateSettings()
			return
		}
		a.sw.updateState = updUpToDate
		a.sw.updateRelease = res.Latest
		a.sw.updateFailed = false
		a.sw.updateText = fmt.Sprintf("Up to date (v%s)", curVer)
		a.invalidateSettings()
	}

	ctx := context.Background()
	if a.engine != nil {
		ctx = a.engine.Context()
	}
	if !a.isReady() {
		res, err := fn(ctx, curVer)
		finish(res, err)
		return
	}
	go func() {
		res, err := fn(ctx, curVer)
		if a.isReady() {
			mygo.RunOnMain(func() { finish(res, err) })
		}
	}()
}

// installUpdate downloads the verified DMG, verifies its SHA-256 checksum,
// atomically replaces the running .app bundle, and restarts stocksF.
func (a *App) installUpdate() {
	if a.updateBusy() || a.sw.updateRelease == nil {
		return
	}
	rel := *a.sw.updateRelease
	fn := a.updateInstallFn
	if fn == nil {
		var client *http.Client
		if a.engine != nil {
			client = a.engine.HTTPClient()
		}
		bundleID := a.appBundleID
		if bundleID == "" {
			bundleID = update.DefaultBundleID
		}
		fn = func(ctx context.Context, r update.Release, onProgress func(update.Progress)) (update.InstallOutcome, error) {
			dmgPath, err := update.DownloadAndVerify(ctx, r, update.DownloadOptions{
				Client:     client,
				OnProgress: onProgress,
			})
			if err != nil {
				return update.InstallOutcome{}, err
			}
			return update.InstallFromDMG(ctx, dmgPath, update.InstallOptions{
				ExpectedBundleID: bundleID,
				OnProgress:       onProgress,
			})
		}
	}

	a.sw.updateState = updDownloading
	a.sw.updateFailed = false
	a.sw.updateProgress = 0
	a.sw.updateText = fmt.Sprintf("Downloading v%s…", rel.Version)
	a.invalidateSettings()

	applyProgress := func(p update.Progress) {
		switch p.Phase {
		case "downloading":
			a.sw.updateState = updDownloading
			a.sw.updateProgress = p.Percent
			if p.Total > 0 {
				a.sw.updateText = fmt.Sprintf("Downloading v%s… %s / %s",
					rel.Version, formatBytes(p.Downloaded), formatBytes(p.Total))
			} else {
				a.sw.updateText = fmt.Sprintf("Downloading v%s… %s", rel.Version, formatBytes(p.Downloaded))
			}
		case "verifying":
			a.sw.updateState = updInstalling
			a.sw.updateProgress = 100
			a.sw.updateText = "Verifying SHA-256 checksum…"
		case "mounting":
			a.sw.updateState = updInstalling
			a.sw.updateText = "Mounting disk image…"
		case "installing":
			a.sw.updateState = updInstalling
			a.sw.updateText = "Replacing application bundle…"
		case "restarting":
			a.sw.updateState = updRestarting
			a.sw.updateText = "Restarting stocksF…"
		}
		a.invalidateSettings()
	}

	finish := func(out update.InstallOutcome, err error) {
		if err != nil {
			a.sw.updateState = updError
			a.sw.updateFailed = true
			a.sw.updateText = "Update failed: " + shortError(err.Error())
			a.invalidateSettings()
			return
		}
		if out.Mode == update.InstallOpenedDMG {
			a.sw.updateState = updOpenedDMG
			a.sw.updateFailed = false
			a.sw.updateText = "Verified DMG opened in Finder — drag stocksF to Applications"
			a.invalidateSettings()
			return
		}
		a.sw.updateState = updRestarting
		a.sw.updateFailed = false
		a.sw.updateText = "Update installed — restarting…"
		a.invalidateSettings()
		if a.quitFn != nil {
			a.quitFn()
		} else {
			a.quit()
		}
	}

	ctx := context.Background()
	if a.engine != nil {
		ctx = a.engine.Context()
	}
	if !a.isReady() {
		out, err := fn(ctx, rel, applyProgress)
		finish(out, err)
		return
	}
	go func() {
		out, err := fn(ctx, rel, func(p update.Progress) {
			if a.isReady() {
				mygo.RunOnMain(func() { applyProgress(p) })
			}
		})
		if a.isReady() {
			mygo.RunOnMain(func() { finish(out, err) })
		}
	}()
}
