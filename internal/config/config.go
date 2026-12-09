// Package config persists the market tracker's user preferences as a small
// JSON file under os.UserConfigDir(). It knows nothing about the UI or the
// network, so it can be tested without either.
package config

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	configDir  = "stocksF"
	configFile = "config.json"

	defaultRefreshSeconds  = 60
	minRefreshSeconds      = 15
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
	}
}

// knownCurrencies keeps bad hand-edited values out of the converter.
var knownCurrencies = map[string]bool{
	"USD": true, "CNY": true, "HKD": true, "EUR": true,
	"JPY": true, "GBP": true, "BTC": true, "ETH": true, "USDT": true,
}

// Normalize repairs a config read from disk: trims symbols, removes
// duplicates, keeps the pinned symbol in the watchlist and clamps values.
func (c *Config) Normalize() {
	seen := make(map[string]bool, len(c.Watchlist))
	list := make([]string, 0, len(c.Watchlist))
	for _, raw := range c.Watchlist {
		sym := strings.ToUpper(strings.TrimSpace(raw))
		if sym == "" || seen[sym] {
			continue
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
}

func normalizeAlerts(in []Alert) []Alert {
	out := make([]Alert, 0, len(in))
	seen := map[string]bool{}
	for _, a := range in {
		a.Symbol = strings.ToUpper(strings.TrimSpace(a.Symbol))
		a.Direction = strings.ToLower(strings.TrimSpace(a.Direction))
		if a.Symbol == "" || (a.Direction != AlertAbove && a.Direction != AlertBelow) ||
			!validTarget(a.Target) {
			continue
		}
		key := a.Symbol + "|" + a.Direction
		if seen[key] {
			continue
		}
		seen[key] = true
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

// Add appends a symbol, reporting false when it was already there.
func (c *Config) Add(symbol string) bool {
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	if symbol == "" {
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

// Toggle adds a missing symbol or removes an existing one. It returns true
// when the symbol ended up in the watchlist.
func (c *Config) Toggle(symbol string) bool {
	if c.Add(symbol) {
		return true
	}
	c.Remove(symbol)
	return false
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
	if a.Symbol == "" || (a.Direction != AlertAbove && a.Direction != AlertBelow) ||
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
	mu   sync.Mutex
	path string
	data Config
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
	defer s.mu.Unlock()
	next := clone(s.data)
	fn(&next)
	next.Normalize()
	s.data = next
	return s.saveLocked()
}

// Save writes the current config atomically.
func (s *Store) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked()
}

func (s *Store) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func clone(c Config) Config {
	out := c
	out.Watchlist = append([]string(nil), c.Watchlist...)
	out.Alerts = append([]Alert(nil), c.Alerts...)
	return out
}
