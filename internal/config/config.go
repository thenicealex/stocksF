// Package config persists the market tracker's user preferences as a small
// JSON file under os.UserConfigDir(). It knows nothing about the UI or the
// network, so it can be tested without either.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

const (
	configDir  = "stocksF"
	configFile = "config.json"

	defaultRefreshSeconds  = 60
	minRefreshSeconds      = 5
	maxRefreshSeconds      = 3600
	defaultRotationSeconds = 5
	minRotationSeconds     = 2
	maxRotationSeconds     = 60
)

// Alert directions.
const (
	AlertAbove = "above"
	AlertBelow = "below"
)

// Alert is a one-shot price threshold. Armed flips to false as soon as the
// threshold is crossed, so a background poll never spams notifications.
type Alert struct {
	Symbol    string  `json:"symbol"`
	Direction string  `json:"direction"` // AlertAbove or AlertBelow
	Target    float64 `json:"target"`
	Armed     bool    `json:"armed"`
}

// Config is the whole persisted preference set.
type Config struct {
	Watchlist      []string `json:"watchlist"`
	Pinned         string   `json:"pinned"`
	FromCurrency   string   `json:"fromCurrency"`
	ToCurrency     string   `json:"toCurrency"`
	RefreshSeconds int      `json:"refreshSeconds"`

	// v0.2: tray rotation, price alerts and macOS login integration.
	RotateTray      bool    `json:"rotateTray"`
	RotationSeconds int     `json:"rotationSeconds"`
	LaunchAtLogin   bool    `json:"launchAtLogin"`
	Alerts          []Alert `json:"alerts,omitempty"`

	// v0.3: proxy routing. "system" reads env proxies then macOS
	// scutil --proxy, "custom" uses ProxyURL, "direct" bypasses all.
	ProxyMode string `json:"proxyMode"`
	ProxyURL  string `json:"proxyUrl,omitempty"`

	// v0.4: menu bar display format and optional global toggle hotkey.
	TrayFormat   string `json:"trayFormat"`
	GlobalHotkey string `json:"globalHotkey"`

	// v0.5: standalone settings window preferences.
	ColorConvention string `json:"colorConvention,omitempty"`
	ThemeMode       string `json:"themeMode,omitempty"`
	SmartPower      *bool  `json:"smartPower,omitempty"`
	WSEnabled       *bool  `json:"wsEnabled,omitempty"`
}

// Theme modes for the Mini Sliding Capsule switcher.
const (
	ThemeAuto  = "auto"
	ThemeLight = "light"
	ThemeDark  = "dark"
)

// NormalizeThemeMode maps any raw theme string onto "auto", "light", or "dark".
func NormalizeThemeMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case ThemeLight:
		return ThemeLight
	case ThemeDark:
		return ThemeDark
	default:
		return ThemeAuto
	}
}

// Color conventions for financial up/down semantics.
const (
	ColorGreenUp = "green_up"
	ColorRedUp   = "red_up"
)

func boolPtr(v bool) *bool { return &v }

// SmartPowerEnabled reports whether closed-market polling slowdown and macOS
// sleep/wake pause are enabled (defaults to true when unset).
func (c Config) SmartPowerEnabled() bool {
	if c.SmartPower == nil {
		return true
	}
	return *c.SmartPower
}

// SetSmartPower sets the SmartPower preference.
func (c *Config) SetSmartPower(v bool) { c.SmartPower = boolPtr(v) }

// WSEnabledOrDefault reports whether Binance crypto WebSocket streaming is
// enabled (defaults to true when unset).
func (c Config) WSEnabledOrDefault() bool {
	if c.WSEnabled == nil {
		return true
	}
	return *c.WSEnabled
}

// SetWSEnabled sets the WSEnabled preference.
func (c *Config) SetWSEnabled(v bool) { c.WSEnabled = boolPtr(v) }

// RedUp reports whether the red-up / green-down (CN/JP) convention is active.
func (c Config) RedUp() bool { return c.ColorConvention == ColorRedUp }

// SetAlertArmed toggles the armed state of an existing price alert.
// It reports whether anything changed.
func (c *Config) SetAlertArmed(symbol string, armed bool) bool {
	sym := strings.ToUpper(strings.TrimSpace(symbol))
	for i := range c.Alerts {
		if c.Alerts[i].Symbol == sym {
			if c.Alerts[i].Armed == armed {
				return false
			}
			c.Alerts[i].Armed = armed
			return true
		}
	}
	return false
}

// Proxy modes.
const (
	ProxySystem = "system"
	ProxyCustom = "custom"
	ProxyDirect = "direct"
)

// Tray display formats.
const (
	TrayStandard  = "standard"
	TrayCompact   = "compact"
	TrayPriceOnly = "price"
)

// DefaultGlobalHotkey toggles the flyout from any macOS workspace. An empty
// GlobalHotkey disables global shortcut registration.
const DefaultGlobalHotkey = "CmdOrCtrl+Shift+M"

const (
	maxImportBytes      = 1 << 20 // 1 MiB cap for imported backup files
	MaxWatchlistSymbols = 100
	MaxSymbolLength     = 24
)

// ValidSymbol reports whether sym is a safe, bounded market ticker symbol.
func ValidSymbol(sym string) bool {
	if len(sym) == 0 || len(sym) > MaxSymbolLength {
		return false
	}
	for i := 0; i < len(sym); i++ {
		c := sym[i]
		ok := (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') ||
			c == '.' || c == '-' || c == '_' || c == '=' || c == '^' || c == '/'
		if !ok {
			return false
		}
	}
	return true
}

// RedactProxyURL masks any embedded proxy password using url.URL.Redacted().
func RedactProxyURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return u.Redacted()
}

// StripProxyCredentials removes username and password from a proxy URL before
// exporting a shareable backup file.
func StripProxyCredentials(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	u.User = nil
	return u.String()
}

// HasProxyCredentials reports whether raw is a valid proxy URL containing
// embedded username or password credentials.
func HasProxyCredentials(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.User != nil
}

// Default seeds all five asset classes on first launch.
func Default() Config {
	return Config{
		Watchlist:       []string{"AAPL", "NVDA", "^GSPC", "GC=F", "USDCNY=X", "BTCUSDT"},
		Pinned:          "AAPL",
		FromCurrency:    "USD",
		ToCurrency:      "CNY",
		RefreshSeconds:  defaultRefreshSeconds,
		RotateTray:      false,
		RotationSeconds: defaultRotationSeconds,
		LaunchAtLogin:   false,
		ProxyMode:       ProxySystem,
		TrayFormat:      TrayStandard,
		GlobalHotkey:    DefaultGlobalHotkey,
		ColorConvention: ColorGreenUp,
		ThemeMode:       ThemeAuto,
		SmartPower:      boolPtr(true),
		WSEnabled:       boolPtr(true),
	}
}

// knownCurrencies keeps bad hand-edited values out of the converter.
var knownCurrencies = map[string]bool{
	"USD": true, "CNY": true, "HKD": true, "EUR": true,
	"JPY": true, "GBP": true, "SGD": true, "CAD": true, "AUD": true,
	"BTC": true, "ETH": true, "SOL": true, "USDT": true, "USDC": true,
}

// Normalize repairs a config read from disk: trims symbols, removes
// duplicates, keeps the pinned symbol in the watchlist and clamps values.
func (c *Config) Normalize() {
	seen := make(map[string]bool, min(len(c.Watchlist), MaxWatchlistSymbols))
	list := make([]string, 0, min(len(c.Watchlist), MaxWatchlistSymbols))
	for _, raw := range c.Watchlist {
		sym := strings.ToUpper(strings.TrimSpace(raw))
		if !ValidSymbol(sym) || seen[sym] {
			continue
		}
		if len(list) >= MaxWatchlistSymbols {
			break
		}
		seen[sym] = true
		list = append(list, sym)
	}
	if len(list) == 0 {
		list = Default().Watchlist
		seen = map[string]bool{}
		for _, s := range list {
			seen[s] = true
		}
	}
	c.Watchlist = list

	c.Pinned = strings.ToUpper(strings.TrimSpace(c.Pinned))
	if !seen[c.Pinned] {
		c.Pinned = list[0]
	}
	c.FromCurrency = strings.ToUpper(strings.TrimSpace(c.FromCurrency))
	if !knownCurrencies[c.FromCurrency] {
		c.FromCurrency = "USD"
	}
	c.ToCurrency = strings.ToUpper(strings.TrimSpace(c.ToCurrency))
	if !knownCurrencies[c.ToCurrency] {
		c.ToCurrency = "CNY"
	}
	if c.RefreshSeconds < minRefreshSeconds || c.RefreshSeconds > maxRefreshSeconds {
		c.RefreshSeconds = defaultRefreshSeconds
	}
	if c.RotationSeconds < minRotationSeconds || c.RotationSeconds > maxRotationSeconds {
		c.RotationSeconds = defaultRotationSeconds
	}
	c.Alerts = normalizeAlerts(c.Alerts)
	c.ProxyMode = strings.ToLower(strings.TrimSpace(c.ProxyMode))
	if c.ProxyMode != ProxyCustom && c.ProxyMode != ProxyDirect {
		c.ProxyMode = ProxySystem
	}
	c.ProxyURL = strings.TrimSpace(c.ProxyURL)
	if c.ProxyMode != ProxyCustom {
		c.ProxyURL = ""
	} else if norm, ok := canonicalizeProxyURL(c.ProxyURL); ok {
		c.ProxyURL = norm
	} else {
		c.ProxyURL = ""
		c.ProxyMode = ProxySystem
	}
	switch strings.ToLower(strings.TrimSpace(c.TrayFormat)) {
	case TrayCompact:
		c.TrayFormat = TrayCompact
	case TrayPriceOnly, "price_only", "priceonly":
		c.TrayFormat = TrayPriceOnly
	default:
		c.TrayFormat = TrayStandard
	}
	if norm, ok := NormalizeHotkey(c.GlobalHotkey); ok {
		c.GlobalHotkey = norm
	} else {
		c.GlobalHotkey = ""
	}
	switch strings.ToLower(strings.TrimSpace(c.ColorConvention)) {
	case ColorRedUp, "red-up", "redup":
		c.ColorConvention = ColorRedUp
	default:
		c.ColorConvention = ColorGreenUp
	}
	c.ThemeMode = NormalizeThemeMode(c.ThemeMode)
	if c.SmartPower == nil {
		c.SmartPower = boolPtr(true)
	}
	if c.WSEnabled == nil {
		c.WSEnabled = boolPtr(true)
	}
}

var hotkeyNamedKeys = map[string]string{
	"plus": "+", "space": "Space", "tab": "Tab",
	"backspace": "Backspace", "delete": "Delete", "del": "Delete",
	"insert": "Insert", "ins": "Insert",
	"return": "Enter", "enter": "Enter",
	"up": "Up", "down": "Down", "left": "Left", "right": "Right",
	"home": "Home", "end": "End", "pageup": "PageUp", "pagedown": "PageDown",
	"escape": "Escape", "esc": "Escape",
}

// NormalizeHotkey validates and canonicalizes an Electron/MyGo accelerator
// (including macOS glyph forms such as "⌘⇧M"). An empty string or "off"/"none"
// disables the global shortcut and returns ("", true). Bare keys without a
// modifier are rejected so a typo never hijacks ordinary typing globally.
func NormalizeHotkey(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	switch strings.ToLower(s) {
	case "", "off", "none", "disabled":
		return "", true
	}
	replacer := strings.NewReplacer(
		"⌘", "Cmd+",
		"⇧", "Shift+",
		"⌥", "Alt+",
		"⌃", "Ctrl+",
	)
	s = replacer.Replace(s)

	rawParts := strings.Split(s, "+")
	if strings.HasSuffix(s, "++") && len(rawParts) >= 2 {
		rawParts = append(rawParts[:len(rawParts)-2], "+")
	}
	tokens := make([]string, 0, len(rawParts))
	for _, p := range rawParts {
		p = strings.TrimSpace(p)
		if p != "" {
			tokens = append(tokens, p)
		}
	}
	if len(tokens) < 2 {
		return "", false
	}

	var hasCmdOrCtrl, hasCmd, hasCtrl, hasAlt, hasShift bool
	for _, mod := range tokens[:len(tokens)-1] {
		switch strings.ToLower(mod) {
		case "cmdorctrl", "commandorcontrol":
			hasCmdOrCtrl = true
		case "cmd", "command", "super", "meta", "win":
			hasCmd = true
		case "ctrl", "control":
			hasCtrl = true
		case "alt", "option", "altgr":
			hasAlt = true
		case "shift":
			hasShift = true
		default:
			return "", false
		}
	}
	if !hasCmdOrCtrl && !hasCmd && !hasCtrl && !hasAlt && !hasShift {
		return "", false
	}

	keyRaw := tokens[len(tokens)-1]
	lowerKey := strings.ToLower(keyRaw)
	var key string
	switch {
	case len([]rune(keyRaw)) == 1:
		r := []rune(keyRaw)[0]
		if r <= ' ' || r == 0x7f {
			return "", false
		}
		key = strings.ToUpper(string(r))
	case hotkeyNamedKeys[lowerKey] != "":
		key = hotkeyNamedKeys[lowerKey]
	case strings.HasPrefix(lowerKey, "f"):
		n, err := strconv.Atoi(lowerKey[1:])
		if err != nil || n < 1 || n > 24 {
			return "", false
		}
		key = fmt.Sprintf("F%d", n)
	default:
		return "", false
	}

	out := make([]string, 0, 5)
	if hasCmdOrCtrl {
		out = append(out, "CmdOrCtrl")
	} else {
		if hasCmd {
			out = append(out, "Cmd")
		}
		if hasCtrl {
			out = append(out, "Ctrl")
		}
	}
	if hasAlt {
		out = append(out, "Alt")
	}
	if hasShift {
		out = append(out, "Shift")
	}
	out = append(out, key)
	return strings.Join(out, "+"), true
}

// canonicalizeProxyURL accepts explicit http/https/socks5/socks5h proxy URLs
// and scheme-less host:port values (canonicalized with http://), rejecting
// typos so a bad value can never silently disable networking for the whole app.
func canonicalizeProxyURL(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, " \t\r\n") {
		return "", false
	}
	u, err := url.Parse(raw)
	if (err != nil || u == nil || u.Host == "") && !strings.Contains(raw, "://") {
		if prefixed, pErr := url.Parse("http://" + raw); pErr == nil && prefixed.Host != "" && prefixed.Port() != "" {
			raw = "http://" + raw
			u, err = prefixed, nil
		}
	}
	if err != nil || u == nil || u.Host == "" {
		return "", false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return "", false
	}
	if p := u.Port(); p != "" {
		port, err := strconv.Atoi(p)
		if err != nil || port < 1 || port > 65535 {
			return "", false
		}
	}
	return raw, true
}

// validProxyURL accepts explicit http/https/socks5/socks5h proxy URLs and
// scheme-less host:port values with valid ports.
func validProxyURL(raw string) bool {
	_, ok := canonicalizeProxyURL(raw)
	return ok
}

func normalizeAlerts(in []Alert) []Alert {
	out := make([]Alert, 0, min(len(in), MaxWatchlistSymbols))
	seen := map[string]bool{}
	for _, a := range in {
		a.Symbol = strings.ToUpper(strings.TrimSpace(a.Symbol))
		a.Direction = strings.ToLower(strings.TrimSpace(a.Direction))
		if !ValidSymbol(a.Symbol) || (a.Direction != AlertAbove && a.Direction != AlertBelow) ||
			!validTarget(a.Target) {
			continue
		}
		if len(out) >= MaxWatchlistSymbols {
			break
		}
		if seen[a.Symbol] {
			continue
		}
		seen[a.Symbol] = true
		out = append(out, a)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func validTarget(v float64) bool {
	return v > 0 && !math.IsNaN(v) && !math.IsInf(v, 0)
}

// Add appends a symbol, reporting false when it was already there or invalid.
func (c *Config) Add(symbol string) bool {
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	if !ValidSymbol(symbol) || len(c.Watchlist) >= MaxWatchlistSymbols {
		return false
	}
	for _, s := range c.Watchlist {
		if s == symbol {
			return false
		}
	}
	c.Watchlist = append(c.Watchlist, symbol)
	return true
}

// Remove drops a symbol, reporting false when it was absent. The last
// symbol cannot be removed; a menu bar agent always has something to show.
func (c *Config) Remove(symbol string) bool {
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	if len(c.Watchlist) <= 1 {
		return false
	}
	for i, s := range c.Watchlist {
		if s == symbol {
			c.Watchlist = append(c.Watchlist[:i:i], c.Watchlist[i+1:]...)
			if c.Pinned == symbol {
				c.Pinned = c.Watchlist[0]
			}
			c.removeAlerts(symbol)
			return true
		}
	}
	return false
}

// NormalizeSymbol trims whitespace and upper-cases a market ticker symbol.
func NormalizeSymbol(symbol string) string {
	return strings.ToUpper(strings.TrimSpace(symbol))
}

// Contains reports whether symbol is currently in the watchlist.
func (c Config) Contains(symbol string) bool {
	symbol = NormalizeSymbol(symbol)
	if symbol == "" {
		return false
	}
	for _, s := range c.Watchlist {
		if s == symbol {
			return true
		}
	}
	return false
}

// ToggleResult adds a missing symbol or removes an existing one, reporting
// whether the watchlist changed via addition or removal. If both are false,
// the toggle was rejected (for example, removing the sole remaining symbol,
// an invalid symbol, or a full watchlist).
func (c *Config) ToggleResult(symbol string) (added, removed bool) {
	if c.Add(symbol) {
		return true, false
	}
	if c.Remove(symbol) {
		return false, true
	}
	return false, false
}

// Toggle adds a missing symbol or removes an existing one. It returns true
// when the symbol ended up in the watchlist.
func (c *Config) Toggle(symbol string) bool {
	added, removed := c.ToggleResult(symbol)
	if added {
		return true
	}
	if removed {
		return false
	}
	return c.Contains(symbol)
}

// MoveSymbol reorders the watchlist by delta positions (-1 up, +1 down).
// It reports whether anything moved. Ordering is persisted as-is.
func (c *Config) MoveSymbol(symbol string, delta int) bool {
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	if delta == 0 {
		return false
	}
	for i, s := range c.Watchlist {
		if s != symbol {
			continue
		}
		j := i + delta
		if j < 0 || j >= len(c.Watchlist) {
			return false
		}
		c.Watchlist[i], c.Watchlist[j] = c.Watchlist[j], c.Watchlist[i]
		return true
	}
	return false
}

// Alert returns the armed/disarmed rule for a symbol, if one exists.
func (c Config) Alert(symbol string) (Alert, bool) {
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	for _, a := range c.Alerts {
		if a.Symbol == symbol {
			return a, true
		}
	}
	return Alert{}, false
}

// SetAlert replaces any existing rule for the symbol with a fresh armed one.
func (c *Config) SetAlert(a Alert) {
	a.Symbol = strings.ToUpper(strings.TrimSpace(a.Symbol))
	a.Direction = strings.ToLower(strings.TrimSpace(a.Direction))
	if !ValidSymbol(a.Symbol) || (a.Direction != AlertAbove && a.Direction != AlertBelow) ||
		!validTarget(a.Target) {
		return
	}
	a.Armed = true
	kept := make([]Alert, 0, len(c.Alerts)+1)
	for _, old := range c.Alerts {
		if old.Symbol != a.Symbol {
			kept = append(kept, old)
		}
	}
	c.Alerts = append(kept, a)
}

// RemoveAlert drops the rule for a symbol.
func (c *Config) RemoveAlert(symbol string) bool {
	return c.removeAlerts(strings.ToUpper(strings.TrimSpace(symbol)))
}

func (c *Config) removeAlerts(symbol string) bool {
	kept := make([]Alert, 0, len(c.Alerts))
	removed := false
	for _, a := range c.Alerts {
		if a.Symbol == symbol {
			removed = true
			continue
		}
		kept = append(kept, a)
	}
	if len(kept) == 0 {
		kept = nil
	}
	c.Alerts = kept
	return removed
}

// DisarmAlert turns off a triggered one-shot rule, keeping it visible so
// the user can re-arm it. It reports whether a rule changed.
func (c *Config) DisarmAlert(symbol string) bool {
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	changed := false
	for i := range c.Alerts {
		if c.Alerts[i].Symbol == symbol && c.Alerts[i].Armed {
			c.Alerts[i].Armed = false
			changed = true
		}
	}
	return changed
}

// Store is a concurrency-safe JSON-backed preference store.
type Store struct {
	mu          sync.Mutex
	writeMu     sync.Mutex
	writeSeq    uint64 // monotonic revision of s.data, guarded by mu
	writtenSeq  uint64 // highest revision persisted to disk, guarded by writeMu
	writeActive bool
	writeDirty  bool
	writeDone   chan struct{}
	path        string
	data        Config
}

// Open reads (or seeds) the config in os.UserConfigDir().
func Open() (*Store, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	return OpenAt(filepath.Join(dir, configDir, configFile))
}

// OpenAt reads (or seeds) the config at an explicit path. Tests use it.
func OpenAt(path string) (*Store, error) {
	s := &Store{path: path}
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		s.data = Default()
		return s, s.Save()
	case err != nil:
		return nil, err
	}
	s.data = Default()
	if err := json.Unmarshal(b, &s.data); err != nil {
		// A corrupt file must never stop the menu bar agent from starting.
		_ = os.Rename(path, path+".broken")
		s.data = Default()
		return s, s.Save()
	}
	s.data.Normalize()
	return s, nil
}

func (s *Store) Path() string { return s.path }

// Config returns a deep copy, safe for the UI thread to hold.
func (s *Store) Config() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return clone(s.data)
}

// Update mutates the config and writes it back atomically.
func (s *Store) Update(fn func(*Config)) error {
	s.mu.Lock()
	next := clone(s.data)
	fn(&next)
	next.Normalize()
	s.data = next
	s.writeSeq++
	seq := s.writeSeq
	snap := clone(s.data)
	s.mu.Unlock()
	return s.writeSnapshot(seq, snap)
}

// UpdateAsync mutates in-memory config immediately under a short lock and
// coalesces atomic disk writes onto a background goroutine so rapid UI clicks
// never stall the main render thread.
func (s *Store) UpdateAsync(fn func(*Config)) {
	s.mu.Lock()
	next := clone(s.data)
	fn(&next)
	next.Normalize()
	s.data = next
	s.writeSeq++
	s.writeDirty = true
	if s.writeActive {
		s.mu.Unlock()
		return
	}
	s.writeActive = true
	done := make(chan struct{})
	s.writeDone = done
	s.mu.Unlock()

	go func() {
		defer close(done)
		for {
			s.mu.Lock()
			if !s.writeDirty {
				s.writeActive = false
				s.mu.Unlock()
				return
			}
			s.writeDirty = false
			seq := s.writeSeq
			snap := clone(s.data)
			s.mu.Unlock()
			_ = s.writeSnapshot(seq, snap)
		}
	}()
}

// Flush waits for any pending UpdateAsync disk write to finish and ensures the
// latest in-memory config is durable on disk.
func (s *Store) Flush() error {
	s.mu.Lock()
	done := s.writeDone
	active := s.writeActive
	s.mu.Unlock()
	if active && done != nil {
		<-done
	}
	s.mu.Lock()
	seq := s.writeSeq
	snap := clone(s.data)
	s.mu.Unlock()
	if seq == 0 {
		return nil
	}
	return s.writeSnapshot(seq, snap)
}

// Save writes the current config atomically.
func (s *Store) Save() error {
	s.mu.Lock()
	s.writeSeq++
	seq := s.writeSeq
	snap := clone(s.data)
	s.mu.Unlock()
	return s.writeSnapshot(seq, snap)
}

func (s *Store) writeSnapshot(seq uint64, cfg Config) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if seq != 0 && seq <= s.writtenSeq {
		return nil
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if err := writeFileAtomic(s.path, b); err != nil {
		return err
	}
	if seq > s.writtenSeq {
		s.writtenSeq = seq
	}
	return nil
}

func writeFileAtomic(path string, data []byte) (retErr error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() {
		if retErr != nil {
			_ = os.Remove(tmp)
		}
	}()
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func clone(c Config) Config {
	out := c
	out.Watchlist = append([]string(nil), c.Watchlist...)
	out.Alerts = append([]Alert(nil), c.Alerts...)
	if c.SmartPower != nil {
		out.SmartPower = boolPtr(*c.SmartPower)
	}
	if c.WSEnabled != nil {
		out.WSEnabled = boolPtr(*c.WSEnabled)
	}
	return out
}

var recognizedImportKeys = map[string]bool{
	"watchlist":       true,
	"pinned":          true,
	"fromCurrency":    true,
	"toCurrency":      true,
	"refreshSeconds":  true,
	"rotateTray":      true,
	"rotationSeconds": true,
	"launchAtLogin":   true,
	"alerts":          true,
	"proxyMode":       true,
	"proxyUrl":        true,
	"trayFormat":      true,
	"globalHotkey":    true,
	"colorConvention": true,
	"themeMode":       true,
	"smartPower":      true,
	"wsEnabled":       true,
}

// ExportJSON serializes a normalized copy of c as formatted JSON suitable for
// backup and migration.
func (c Config) ExportJSON() ([]byte, error) {
	clean := clone(c)
	clean.Normalize()
	if clean.ProxyURL != "" {
		clean.ProxyURL = StripProxyCredentials(clean.ProxyURL)
	}
	b, err := json.MarshalIndent(clean, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// ParseImportJSON overlays a full or partial JSON backup onto base, validates
// that it contains recognized stocksF settings, and normalizes the result.
func ParseImportJSON(base Config, data []byte) (Config, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return Config{}, fmt.Errorf("invalid JSON backup: %w", err)
	}
	matched := 0
	for k := range raw {
		if recognizedImportKeys[k] {
			matched++
		}
	}
	if matched == 0 {
		return Config{}, errors.New("backup contains no recognized stocksF settings")
	}

	next := clone(base)
	if err := json.Unmarshal(data, &next); err != nil {
		return Config{}, fmt.Errorf("decode backup fields: %w", err)
	}
	// Reject an explicitly broken custom proxy URL rather than silently
	// downgrading it to an empty system proxy on import.
	if strings.EqualFold(strings.TrimSpace(next.ProxyMode), ProxyCustom) &&
		!validProxyURL(strings.TrimSpace(next.ProxyURL)) {
		return Config{}, errors.New("custom proxy mode in backup requires a valid http/https/socks5 proxyUrl")
	}
	next.Normalize()
	return next, nil
}

// ExportJSON serializes the store's current preferences as formatted JSON.
func (s *Store) ExportJSON() ([]byte, error) {
	return s.Config().ExportJSON()
}

// ExportFile writes the store's JSON backup atomically to path.
func (s *Store) ExportFile(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("empty export path")
	}
	b, err := s.ExportJSON()
	if err != nil {
		return err
	}
	return writeFileAtomic(path, b)
}

// ImportJSON merges and validates a JSON backup, then persists it atomically.
func (s *Store) ImportJSON(data []byte) error {
	s.mu.Lock()
	next, err := ParseImportJSON(s.data, data)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	s.data = next
	s.writeSeq++
	seq := s.writeSeq
	snap := clone(s.data)
	s.mu.Unlock()
	return s.writeSnapshot(seq, snap)
}

// ImportFile reads a JSON backup from path (bounded to 1 MiB) and applies it.
func (s *Store) ImportFile(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("empty import path")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxImportBytes+1))
	if err != nil {
		return err
	}
	if len(data) > maxImportBytes {
		return errors.New("backup file exceeds 1 MiB limit")
	}
	return s.ImportJSON(data)
}
