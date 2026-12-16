package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/config"
	"stocksf/internal/market"
)

// Segment choices of the Settings window. They are deliberately a subset of
// what the engine accepts: the window offers the three cadences that matter.
var (
	settingsIntervalChoices = []int{30, 60, 300}
	settingsRotationChoices = []int{5, 10, 30}
)

func indexOfInt(list []int, v int) int {
	for i, x := range list {
		if x == v {
			return i
		}
	}
	return -1
}

// syncSettingsFields derives segmented/toggle backing values from the
// persisted config so the window always reflects the source of truth.
func (a *App) syncSettingsFields() {
	if a.store == nil {
		return
	}
	cfg := a.store.Config()
	a.sw.intervalSeg = indexOfInt(settingsIntervalChoices, cfg.RefreshSeconds)
	a.sw.rotationSeg = indexOfInt(settingsRotationChoices, cfg.RotationSeconds)
	a.smartPower = cfg.SmartPowerEnabled()
	a.wsEnabled = cfg.WSEnabledOrDefault()
	a.colorIdx = 0
	if cfg.RedUp() {
		a.colorIdx = 1
	}
}

// ---- General -------------------------------------------------------------

func (a *App) settingsIntervalChanged() {
	idx := a.sw.intervalSeg
	if idx < 0 || idx >= len(settingsIntervalChoices) {
		return
	}
	secs := settingsIntervalChoices[idx]
	a.refreshIdx = refreshIndex(secs)
	if a.store != nil {
		_ = a.store.Update(func(c *config.Config) { c.RefreshSeconds = secs })
	}
	if a.engine != nil {
		a.engine.SetInterval(time.Duration(secs) * time.Second)
	}
	a.settingsStatus = fmt.Sprintf("Refresh every %s", refreshLabel(secs))
}

func refreshLabel(secs int) string {
	if secs >= 60 && secs%60 == 0 {
		return fmt.Sprintf("%dm", secs/60)
	}
	return fmt.Sprintf("%ds", secs)
}

func (a *App) smartPowerChanged() {
	v := a.smartPower
	if a.store != nil {
		_ = a.store.Update(func(c *config.Config) { c.SetSmartPower(v) })
	}
	if a.engine != nil {
		a.engine.SetSmartPower(v)
	}
	if v {
		a.settingsStatus = "Smart power saving on"
	} else {
		a.settingsStatus = "Smart power saving off"
	}
}

// ---- Global hotkey recorder ------------------------------------------------

var hotkeyKeyNames = map[mui.Key]string{
	mui.KeyA: "A", mui.KeyB: "B", mui.KeyC: "C", mui.KeyD: "D", mui.KeyE: "E",
	mui.KeyF: "F", mui.KeyG: "G", mui.KeyH: "H", mui.KeyI: "I", mui.KeyJ: "J",
	mui.KeyK: "K", mui.KeyL: "L", mui.KeyM: "M", mui.KeyN: "N", mui.KeyO: "O",
	mui.KeyP: "P", mui.KeyQ: "Q", mui.KeyR: "R", mui.KeyS: "S", mui.KeyT: "T",
	mui.KeyU: "U", mui.KeyV: "V", mui.KeyW: "W", mui.KeyX: "X", mui.KeyY: "Y",
	mui.KeyZ: "Z",
	mui.Key0: "0", mui.Key1: "1", mui.Key2: "2", mui.Key3: "3", mui.Key4: "4",
	mui.Key5: "5", mui.Key6: "6", mui.Key7: "7", mui.Key8: "8", mui.Key9: "9",
	mui.KeyF1: "F1", mui.KeyF2: "F2", mui.KeyF3: "F3", mui.KeyF4: "F4",
	mui.KeyF5: "F5", mui.KeyF6: "F6", mui.KeyF7: "F7", mui.KeyF8: "F8",
	mui.KeyF9: "F9", mui.KeyF10: "F10", mui.KeyF11: "F11", mui.KeyF12: "F12",
	mui.KeySpace: "Space", mui.KeyEnter: "Enter", mui.KeyTab: "Tab",
	mui.KeyUp: "Up", mui.KeyDown: "Down", mui.KeyLeft: "Left", mui.KeyRight: "Right",
	mui.KeyHome: "Home", mui.KeyEnd: "End", mui.KeyPageUp: "PageUp", mui.KeyPageDown: "PageDown",
	mui.KeyMinus: "-", mui.KeyEqual: "=", mui.KeyComma: ",", mui.KeyPeriod: ".",
	mui.KeySlash: "/", mui.KeySemicolon: ";", mui.KeyQuote: "'",
	mui.KeyBracketLeft: "[", mui.KeyBracketRight: "]", mui.KeyBackslash: "\\",
	mui.KeyBackquote: "`",
}

// hotkeyAccelerator converts a raw key press into a canonical accelerator.
// A global shortcut needs Cmd, Ctrl or Alt so a typo never hijacks ordinary
// typing system-wide; Shift alone is not enough.
func hotkeyAccelerator(mods mui.Modifiers, key mui.Key) (string, bool) {
	name, ok := hotkeyKeyNames[key]
	if !ok || mods&(mui.Super|mui.Ctrl|mui.Alt) == 0 {
		return "", false
	}
	parts := make([]string, 0, 5)
	if mods&mui.Super != 0 {
		parts = append(parts, "Cmd")
	}
	if mods&mui.Ctrl != 0 {
		parts = append(parts, "Ctrl")
	}
	if mods&mui.Alt != 0 {
		parts = append(parts, "Alt")
	}
	if mods&mui.Shift != 0 {
		parts = append(parts, "Shift")
	}
	parts = append(parts, name)
	return config.NormalizeHotkey(strings.Join(parts, "+"))
}

// hotkeyGlyphs renders an accelerator with macOS modifier glyphs, e.g.
// "Cmd+Shift+M" becomes "⌘⇧M".
func hotkeyGlyphs(accel string) string {
	if strings.TrimSpace(accel) == "" {
		return ""
	}
	parts := strings.Split(accel, "+")
	if strings.HasSuffix(accel, "++") && len(parts) >= 2 {
		parts = append(parts[:len(parts)-2], "+")
	}
	var b strings.Builder
	for i, p := range parts {
		if i == len(parts)-1 {
			b.WriteString(p)
			continue
		}
		switch strings.ToLower(p) {
		case "cmd", "cmdorctrl", "commandorcontrol", "command", "super", "meta":
			b.WriteString("⌘")
		case "ctrl", "control":
			b.WriteString("⌃")
		case "alt", "option":
			b.WriteString("⌥")
		case "shift":
			b.WriteString("⇧")
		}
	}
	return b.String()
}

func (a *App) beginRecording() {
	a.sw.recording = true
	a.sw.hotkeyErr = ""
	a.sw.captureText = ""
	a.invalidateSettings()
}

func (a *App) cancelRecording() {
	if !a.sw.recording {
		return
	}
	a.sw.recording = false
	a.sw.captureText = ""
	a.invalidateSettings()
}

// handleRecordKey consumes a raw key press while the recorder is armed. It
// reports whether the key was taken.
func (a *App) handleRecordKey(mods mui.Modifiers, key mui.Key) bool {
	if !a.sw.recording {
		return false
	}
	if key == mui.KeyEscape && mods == 0 {
		a.cancelRecording()
		return true
	}
	accel, ok := hotkeyAccelerator(mods, key)
	if !ok {
		a.sw.hotkeyErr = "Use ⌘, ⌃ or ⌥ with a key"
		a.invalidateSettings()
		return true
	}
	a.applyRecordedHotkey(accel)
	return true
}

// applyRecordedHotkey saves and re-registers a recorded shortcut. A
// registration failure (for example a system conflict) leaves the previous
// shortcut in place and reports the error inline.
func (a *App) applyRecordedHotkey(accel string) {
	previous := ""
	if a.store != nil {
		previous = a.store.Config().GlobalHotkey
	}
	a.hotkeyText = accel
	a.applyHotkeySettings()
	current := ""
	if a.store != nil {
		current = a.store.Config().GlobalHotkey
	}
	a.sw.recording = false
	a.sw.captureText = ""
	if current != accel {
		a.hotkeyText = previous
		a.sw.hotkeyErr = strings.TrimPrefix(a.settingsStatus, "Hotkey error: ")
		if a.sw.hotkeyErr == "" {
			a.sw.hotkeyErr = "Could not register this shortcut"
		}
	} else {
		a.sw.hotkeyErr = ""
	}
	a.invalidateSettings()
}

func (a *App) clearHotkey() {
	a.sw.recording = false
	a.sw.hotkeyErr = ""
	a.disableHotkey()
	a.invalidateSettings()
}

// ---- Menu bar ---------------------------------------------------------------

func (a *App) settingsTrayFormatChanged() {
	a.trayFormatChanged()
	a.invalidatePanel()
	a.syncLinuxTrayMenu()
}

func (a *App) settingsRotationChanged() {
	idx := a.sw.rotationSeg
	if idx < 0 || idx >= len(settingsRotationChoices) {
		return
	}
	secs := settingsRotationChoices[idx]
	if a.store != nil {
		_ = a.store.Update(func(c *config.Config) { c.RotationSeconds = secs })
	}
	if a.isReady() {
		a.stopRotation()
		a.startRotation()
	}
	a.settingsStatus = fmt.Sprintf("Rotate every %ds", secs)
}

// colorChanged persists the Color Convention and re-skins every surface:
// flyout, chart, tray icons and the settings preview.
func (a *App) colorChanged() {
	conv := config.ColorGreenUp
	if a.colorIdx == 1 {
		conv = config.ColorRedUp
	}
	if a.store != nil {
		_ = a.store.Update(func(c *config.Config) { c.ColorConvention = conv })
	}
	setRedUp(conv == config.ColorRedUp)
	a.trayCacheKey = ""
	a.updateTray()
	a.invalidatePanel()
	a.invalidateSettings()
	a.settingsStatus = "Colors: " + map[bool]string{false: "green up", true: "red up"}[conv == config.ColorRedUp]
}

// trayPreviewParts splits the live ticker into the pieces the preview strip
// colors separately. It mirrors formatTrayTitleMode for every format.
func (a *App) trayPreviewParts() (sym, price, pct string, dir int, ok bool) {
	shown := a.traySymbol()
	q, has := a.snap.Quote(shown)
	if !has {
		return shown, "—", "—", 0, false
	}
	switch {
	case q.ChangePct > 0:
		dir = 1
	case q.ChangePct < 0:
		dir = -1
	}
	return q.Symbol, formatPrice(q.Price), formatPct(q.ChangePct), dir, true
}

// ---- Network ----------------------------------------------------------------

const proxyURLHint = "Use http://, https:// or socks5://host:port"

func (a *App) proxyModeChanged() {
	a.sw.proxyErr = ""
	if proxyMode(a.proxyIdx) == config.ProxyCustom && !validCustomProxyURL(a.proxyURLText) {
		// Wait for a valid URL before persisting Custom: a half-configured
		// proxy must never replace a working route.
		return
	}
	a.applyProxySettings()
	a.syncLinuxTrayMenu()
}

// commitProxyURL validates the Custom Proxy URL on Enter or blur and rebuilds
// the HTTP transport immediately when it is valid.
func (a *App) commitProxyURL() {
	if proxyMode(a.proxyIdx) != config.ProxyCustom {
		return
	}
	raw := strings.TrimSpace(a.proxyURLText)
	switch {
	case raw == "":
		a.sw.proxyErr = "Enter a proxy URL, e.g. http://127.0.0.1:7890"
		return
	case !validCustomProxyURL(raw):
		a.sw.proxyErr = "Invalid URL — " + proxyURLHint
		return
	}
	a.sw.proxyErr = ""
	a.proxyURLText = raw
	a.applyProxySettings()
	a.syncLinuxTrayMenu()
	a.invalidateSettings()
}

// proxyActiveLabel is the resolved route shown beside the Test button.
func (a *App) proxyActiveLabel() string {
	state := strings.TrimSpace(a.snap.ProxyState)
	switch proxyMode(a.proxyIdx) {
	case config.ProxyDirect:
		return "Direct connection"
	case config.ProxyCustom:
		if a.store != nil && a.store.Config().ProxyMode == config.ProxyCustom {
			endpoint := strings.TrimPrefix(state, "custom: ")
			if strings.TrimSpace(endpoint) == "" {
				endpoint = a.store.Config().ProxyURL
			}
			return "Active: " + shortError(config.RedactProxyURL(endpoint))
		}
		return "Enter a custom proxy URL"
	}
	if state == "" || state == "direct" {
		return "Active: system proxy"
	}
	return "Active: " + shortError(strings.TrimPrefix(state, "system: "))
}

func (a *App) wsEnabledChanged() {
	v := a.wsEnabled
	if a.store != nil {
		_ = a.store.Update(func(c *config.Config) { c.SetWSEnabled(v) })
	}
	if a.engine != nil {
		a.engine.SetWSEnabled(v)
	}
	if v {
		a.settingsStatus = "Crypto streaming on"
	} else {
		a.settingsStatus = "Crypto streaming off — using REST polling"
	}
}

// formatProbe renders per-provider latency, or the exact error, inline.
func formatProbe(res market.NetworkProbeResult) (string, bool) {
	part := func(name string, d time.Duration, err error) (string, bool) {
		if err != nil {
			msg := shortError(err.Error())
			if errors.Is(err, context.DeadlineExceeded) {
				msg = "timed out"
			}
			return name + ": " + msg, true
		}
		return fmt.Sprintf("%s %dms", name, d.Milliseconds()), false
	}
	y, yFail := part("Yahoo", res.YahooLatency, res.YahooErr)
	b, bFail := part("Binance", res.BinanceLatency, res.BinanceErr)
	return y + " · " + b, yFail || bFail
}

// runNetworkProbe probes Yahoo and Binance without blocking the UI. In the
// running app the work happens on a goroutine and publishes via RunOnMain;
// headless tests inject probeFn and get a synchronous result.
func (a *App) runNetworkProbe() {
	if a.sw.probing {
		return
	}
	fn := a.probeFn
	if fn == nil && a.engine != nil {
		fn = a.engine.ProbeNetwork
	}
	if fn == nil {
		a.sw.probeText, a.sw.probeFailed = "Network engine unavailable", true
		return
	}
	a.sw.probing = true
	a.sw.probeFailed = false
	a.sw.probeText = "Testing…"
	finish := func(res market.NetworkProbeResult) {
		a.sw.probing = false
		a.sw.probeText, a.sw.probeFailed = formatProbe(res)
		a.invalidateSettings()
	}
	ctx := context.Background()
	if a.engine != nil {
		ctx = a.engine.Context()
	}
	if !a.isReady() {
		finish(fn(ctx))
		return
	}
	go func() {
		res := fn(ctx)
		if a.isReady() {
			mygo.RunOnMain(func() { finish(res) })
		}
	}()
}

// ---- Data -------------------------------------------------------------------

func formatBytes(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%d KB", (n+512)/1024)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
}

// cacheSummary is the disk cache size plus the last refresh time.
func (a *App) cacheSummary() string {
	size := int64(0)
	if a.engine != nil {
		size, _, _ = a.engine.CacheStats()
	}
	out := formatBytes(size)
	if !a.snap.Updated.IsZero() {
		out += " · refreshed " + formatTime(a.snap.Updated)
	}
	return out
}

func (a *App) clearCache() {
	if a.engine == nil {
		a.sw.cacheNote = "No cache to clear"
		return
	}
	if err := a.engine.ClearCache(); err != nil {
		a.sw.cacheNote = "Clear failed: " + shortError(err.Error())
		return
	}
	a.sw.cacheNote = "Cache cleared"
}

func (a *App) setAlertArmed(sym string, armed bool) {
	if a.store == nil {
		return
	}
	_ = a.store.Update(func(c *config.Config) { c.SetAlertArmed(sym, armed) })
	a.invalidatePanel()
}

// armedAlertCount feeds the sidebar status card.
func (a *App) armedAlertCount() int {
	if a.store == nil {
		return 0
	}
	n := 0
	for _, al := range a.store.Config().Alerts {
		if al.Armed {
			n++
		}
	}
	return n
}

// ---- Filter -----------------------------------------------------------------

// Sections of the Settings window.
const (
	secGeneral = iota
	secMenuBar
	secNetwork
	secData
)

var settingsSectionNames = []string{"General", "Menu Bar", "Network", "Data"}

type settingEntry struct {
	section  int
	title    string
	keywords string
}

var settingEntries = []settingEntry{
	{secGeneral, "Launch at Login", "startup autostart login item"},
	{secGeneral, "Global Hotkey", "shortcut keyboard toggle flyout record"},
	{secGeneral, "Refresh Interval", "polling cadence rest seconds"},
	{secGeneral, "Smart Power", "power saving battery sleep wake closed market"},
	{secGeneral, "Software Update", "version upgrade check download install release"},
	{secMenuBar, "Menu Bar Preview", "ticker live strip"},
	{secMenuBar, "Tray Format", "standard compact price only display"},
	{secMenuBar, "Rotate Pinned Tickers", "rotation cycle interval"},
	{secMenuBar, "Color Convention", "green up red up color theme direction"},
	{secNetwork, "Proxy Mode", "system custom direct route"},
	{secNetwork, "Custom Proxy URL", "http socks5 address host port"},
	{secNetwork, "Test Connection", "latency yahoo binance probe"},
	{secNetwork, "Crypto WebSocket Streaming", "binance live push realtime"},
	{secData, "Price Alerts", "notification above below target"},
	{secData, "Disk Cache", "clear cache storage size"},
	{secData, "Configuration Backup", "export import json restore"},
}

// settingsMatches returns the entries matching the sidebar filter.
func (a *App) settingsMatches() []settingEntry {
	q := strings.ToLower(strings.TrimSpace(a.sw.filter))
	if q == "" {
		return nil
	}
	var out []settingEntry
	for _, e := range settingEntries {
		if strings.Contains(strings.ToLower(e.title), q) ||
			strings.Contains(e.keywords, q) ||
			strings.Contains(strings.ToLower(settingsSectionNames[e.section]), q) {
			out = append(out, e)
		}
	}
	return out
}

// jumpToSetting opens the section of a filtered result and clears the filter.
func (a *App) jumpToSetting(section int) {
	a.cancelRecording()
	a.sw.proxyFocused = false
	a.sw.section = section
	a.sw.filter = ""
	a.settingsStatus = ""
	a.invalidateSettings()
}

func (a *App) selectSection(section int) {
	if a.sw.section != section {
		a.cancelRecording()
		if a.sw.section == secNetwork && a.sw.proxyFocused {
			a.commitProxyURL()
		}
		a.sw.proxyFocused = false
		a.settingsStatus = ""
	}
	a.sw.section = section
}
