package ui

import (
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"stocksf/internal/config"
)

func trayFormatMode(idx int) string {
	switch idx {
	case 1:
		return config.TrayCompact
	case 2:
		return config.TrayPriceOnly
	default:
		return config.TrayStandard
	}
}

func trayFormatIndex(mode string) int {
	switch mode {
	case config.TrayCompact:
		return 1
	case config.TrayPriceOnly:
		return 2
	default:
		return 0
	}
}

func (a *App) trayFormatChanged() {
	mode := trayFormatMode(a.trayFormatIdx)
	if a.store != nil {
		_ = a.store.Update(func(c *config.Config) { c.TrayFormat = mode })
	}
	a.settingsStatus = "Tray format: " + mode
	a.updateTray()
}

func (a *App) applyHotkeySettings() {
	norm, ok := config.NormalizeHotkey(a.hotkeyText)
	if !ok {
		a.settingsStatus = "Invalid hotkey — use e.g. Cmd+Shift+M"
		return
	}
	if a.store == nil {
		a.settingsStatus = "Preferences unavailable"
		return
	}
	if err := a.applyGlobalHotkey(norm); err != nil {
		a.settingsStatus = "Hotkey error: " + shortError(err.Error())
		return
	}
	if err := a.store.Update(func(c *config.Config) { c.GlobalHotkey = norm }); err != nil {
		a.settingsStatus = "Could not save hotkey"
		return
	}
	a.hotkeyText = norm
	if norm == "" {
		a.settingsStatus = "Global hotkey disabled"
	} else {
		a.lastHotkey = norm
		a.settingsStatus = "Hotkey set: " + norm
	}
	a.syncLinuxTrayMenu()
}

func (a *App) disableHotkey() {
	a.hotkeyText = ""
	a.applyHotkeySettings()
}

func exportSuccessStatus(path string, strippedCreds bool) string {
	msg := "Exported " + filepath.Base(path)
	if strippedCreds {
		msg += " (proxy credentials omitted; re-enter after import)"
	}
	return msg
}

func (a *App) exportConfigTo(path string) {
	if a.store == nil {
		a.settingsStatus = "Preferences unavailable"
		return
	}
	stripped := config.HasProxyCredentials(a.store.Config().ProxyURL)
	if err := a.store.ExportFile(path); err != nil {
		a.settingsStatus = "Export failed: " + shortError(err.Error())
		return
	}
	a.settingsStatus = exportSuccessStatus(path, stripped)
}

func (a *App) importConfigFrom(path string) {
	if a.store == nil {
		a.settingsStatus = "Preferences unavailable"
		return
	}
	if err := a.store.ImportFile(path); err != nil {
		a.settingsStatus = "Import failed: " + shortError(err.Error())
		return
	}
	a.reloadFromStore()
	a.settingsStatus = fmt.Sprintf("Imported %d symbols from %s",
		len(a.store.Config().Watchlist), filepath.Base(path))
}

func (a *App) reloadFromStore() {
	if a.store == nil {
		return
	}
	cfg := a.store.Config()
	a.syncFromConfig(cfg)
	a.syncSnapshotOrder()
	a.applyNativeTheme(a.themeMode)
	a.trayCacheKey = ""
	a.ensureSelection()
	a.recompute()
	_ = a.applyGlobalHotkey(cfg.GlobalHotkey)
	if a.isReady() {
		a.stopRotation()
		a.startRotation()
	}
	if a.engine != nil {
		a.engine.SetSymbols(cfg.Watchlist)
		a.engine.SetInterval(time.Duration(cfg.RefreshSeconds) * time.Second)
		a.engine.SetSmartPower(cfg.SmartPowerEnabled())
		a.engine.SetWSEnabled(cfg.WSEnabledOrDefault())
		_ = a.engine.SetProxy(cfg.ProxyMode, cfg.ProxyURL)
		a.refreshNow()
	}
	a.updateTray()
	a.invalidatePanel()
	a.invalidateSettings()
	a.syncLinuxTrayMenu()
}

func (a *App) showErrorDialog(title, msg string) {
	if a.errorDialogFn != nil {
		a.errorDialogFn(title, msg)
		return
	}
	go mygo.Dialog.Error(title, msg)
}

func (a *App) finishExport(path string, stripped bool, saveErr error) {
	if saveErr != nil {
		a.settingsStatus = "Export failed: " + shortError(saveErr.Error())
		a.showErrorDialog("Export Failed", saveErr.Error())
	} else {
		a.settingsStatus = exportSuccessStatus(path, stripped)
	}
	a.invalidatePanel()
	a.invalidateSettings()
}

func (a *App) finishImport(path string, importErr error) {
	if importErr != nil {
		a.settingsStatus = "Import failed: " + shortError(importErr.Error())
		a.showErrorDialog("Import Failed", importErr.Error())
		a.invalidatePanel()
		a.invalidateSettings()
		return
	}
	a.reloadFromStore()
	a.settingsStatus = fmt.Sprintf("Imported %d symbols from %s",
		len(a.store.Config().Watchlist), filepath.Base(path))
	a.invalidatePanel()
	a.invalidateSettings()
}

func (a *App) exportConfigAction() {
	if a.exportPathFn != nil {
		path, err := a.exportPathFn()
		if err != nil {
			a.settingsStatus = "Export failed: " + shortError(err.Error())
			a.invalidateSettings()
			return
		}
		if strings.TrimSpace(path) != "" {
			a.exportConfigTo(path)
			a.invalidateSettings()
		}
		return
	}
	if !a.isReady() || a.store == nil {
		a.settingsStatus = "Export dialog unavailable headlessly"
		a.invalidateSettings()
		return
	}
	panel := a.dialogParent()
	go func() {
		var path string
		var err error
		if a.saveDialogFn != nil {
			path, err = a.saveDialogFn()
		} else {
			path, err = mygo.Dialog.Save(mygo.SaveDialogOptions{
				Parent:      panel,
				Title:       "Export stocksF Settings",
				DefaultPath: "stocksF-backup.json",
				ButtonLabel: "Export",
				Filters:     []mygo.FileFilter{{Name: "JSON Backup", Extensions: []string{"json"}}},
			})
		}
		if err != nil || strings.TrimSpace(path) == "" {
			return
		}
		stripped := config.HasProxyCredentials(a.store.Config().ProxyURL)
		saveErr := a.store.ExportFile(path)
		a.runOnMain(func() {
			a.finishExport(path, stripped, saveErr)
		})
	}()
}

func (a *App) importConfigAction() {
	if a.importPathFn != nil {
		path, err := a.importPathFn()
		if err != nil {
			a.settingsStatus = "Import failed: " + shortError(err.Error())
			a.invalidateSettings()
			return
		}
		if strings.TrimSpace(path) != "" {
			a.importConfigFrom(path)
			a.invalidateSettings()
		}
		return
	}
	if !a.isReady() || a.store == nil {
		a.settingsStatus = "Import dialog unavailable headlessly"
		a.invalidateSettings()
		return
	}
	panel := a.dialogParent()
	go func() {
		var paths []string
		var err error
		if a.openDialogFn != nil {
			paths, err = a.openDialogFn()
		} else {
			paths, err = mygo.Dialog.Open(mygo.OpenDialogOptions{
				Parent:      panel,
				Title:       "Import stocksF Settings",
				ButtonLabel: "Import",
				Filters:     []mygo.FileFilter{{Name: "JSON Backup", Extensions: []string{"json"}}},
			})
		}
		if err != nil || len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
			return
		}
		path := paths[0]
		importErr := a.store.ImportFile(path)
		a.runOnMain(func() {
			a.finishImport(path, importErr)
		})
	}()
}

func proxyMode(idx int) string {
	switch idx {
	case 1:
		return config.ProxyCustom
	case 2:
		return config.ProxyDirect
	default:
		return config.ProxySystem
	}
}

func proxyIndex(mode string) int {
	switch mode {
	case config.ProxyCustom:
		return 1
	case config.ProxyDirect:
		return 2
	default:
		return 0
	}
}

// validCustomProxyURL mirrors config.Normalize's acceptance rules so an
// invalid URL is rejected before it can be persisted as a broken mode.
func validCustomProxyURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
		return true
	default:
		return false
	}
}

// applyProxySettings is a handled action only: rendering never persists
// preferences or touches the engine. SetProxy is safe without a run loop,
// so no a.ready guard is needed; no native app state is involved.
func (a *App) applyProxySettings() {
	mode := proxyMode(a.proxyIdx)
	custom := strings.TrimSpace(a.proxyURLText)
	if mode == config.ProxyCustom && !validCustomProxyURL(custom) {
		a.settingsStatus = "Invalid proxy URL — use http://, https:// or socks5://"
		return
	}
	if mode != config.ProxyCustom {
		custom = ""
	}
	if a.store == nil {
		a.settingsStatus = "Preferences unavailable"
		return
	}
	if err := a.store.Update(func(c *config.Config) {
		c.ProxyMode, c.ProxyURL = mode, custom
	}); err != nil {
		a.settingsStatus = "Could not save proxy settings"
		return
	}

	cfg := a.store.Config()
	a.proxyIdx = proxyIndex(cfg.ProxyMode)
	a.proxyURLText = cfg.ProxyURL
	if a.engine != nil {
		if err := a.engine.SetProxy(cfg.ProxyMode, cfg.ProxyURL); err != nil {
			a.settingsStatus = "Proxy error: " + shortError(err.Error())
			return
		}
	}
	a.settingsStatus = "Proxy applied: " + cfg.ProxyMode
	a.syncLinuxTrayMenu()
}
