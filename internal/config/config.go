// Package config persists the market tracker's user preferences as a small
// JSON file under os.UserConfigDir(). It knows nothing about the UI or the
// network, so it can be tested without either.
package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	configDir  = "stocksF"
	configFile = "config.json"

	defaultRefreshSeconds = 60
	minRefreshSeconds     = 15
	maxRefreshSeconds     = 3600
)

// Config is the whole persisted preference set.
type Config struct {
	Watchlist      []string `json:"watchlist"`
	Pinned         string   `json:"pinned"`
	FromCurrency   string   `json:"fromCurrency"`
	ToCurrency     string   `json:"toCurrency"`
	RefreshSeconds int      `json:"refreshSeconds"`
}

// Default seeds all five asset classes on first launch.
func Default() Config {
	return Config{
		Watchlist:      []string{"AAPL", "NVDA", "^GSPC", "GC=F", "USDCNY=X", "BTCUSDT"},
		Pinned:         "AAPL",
		FromCurrency:   "USD",
		ToCurrency:     "CNY",
		RefreshSeconds: defaultRefreshSeconds,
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
	return out
}
