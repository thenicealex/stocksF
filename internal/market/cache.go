package market

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// CachePath is the last-known-good snapshot location:
// os.UserCacheDir()/stocksF/quotes.json (on macOS ~/Library/Caches).
func CachePath() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "stocksF", "quotes.json"), nil
}

// LoadSnapshot reads a snapshot written by SaveSnapshot. A corrupt or
// empty cache is an error: the engine then shows an honest empty state
// rather than fabricating demo prices. Series bounds are recomputed so a
// hand-edited or older cache can never produce an invalid chart.
func LoadSnapshot(path string) (Snapshot, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Snapshot{}, err
	}
	var s Snapshot
	if err := json.Unmarshal(b, &s); err != nil {
		return Snapshot{}, fmt.Errorf("decode quote cache: %w", err)
	}
	if len(s.BySymbol) == 0 && len(s.Quotes) == 0 {
		return Snapshot{}, errors.New("quote cache is empty")
	}
	if s.BySymbol == nil {
		s.BySymbol = make(map[string]Quote)
	}
	for symbol, q := range s.BySymbol {
		if q.History != nil {
			history := make(map[string]Series, len(q.History))
			for k, series := range q.History {
				history[k] = NewSeries(series.Points)
			}
			q.History = history
		}
		s.BySymbol[symbol] = q
	}
	for i := range s.Quotes {
		if s.Quotes[i].History != nil {
			history := make(map[string]Series, len(s.Quotes[i].History))
			for k, series := range s.Quotes[i].History {
				history[k] = NewSeries(series.Points)
			}
			s.Quotes[i].History = history
		}
	}
	return s, nil
}

// SaveSnapshot writes a snapshot atomically (mode 0600 via unique temp file +
// rename) so a crash or concurrent writers cannot corrupt the last-known-good
// prices.
func SaveSnapshot(path string, s Snapshot) (retErr error) {
	if path == "" {
		return errors.New("empty cache path")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(s)
	if err != nil {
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
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// CachePath returns the path this engine writes to. SetCachePath overrides
// it (tests use a temp dir; the app uses the default UserCacheDir path).
func (e *Engine) CachePath() string {
	e.mu.RLock()
	path := e.cachePath
	e.mu.RUnlock()
	if path != "" {
		return path
	}
	if p, err := CachePath(); err == nil {
		return p
	}
	return ""
}

// SetCachePath overrides the cache location for this engine.
func (e *Engine) SetCachePath(path string) {
	e.mu.Lock()
	e.cachePath = path
	e.mu.Unlock()
}

// LoadCache publishes the last-known-good snapshot immediately at startup.
// Every quote is badged Stale (the UI derives age from Updated) and the
// snapshot is marked Offline/Cached. No demo data is ever produced here.
func (e *Engine) LoadCache() error {
	return e.LoadCacheAt(e.CachePath())
}

// LoadCacheAt is LoadCache with an explicit path (headless tests).
func (e *Engine) LoadCacheAt(path string) error {
	e.cacheMu.Lock()
	s, err := LoadSnapshot(path)
	e.cacheMu.Unlock()
	if err != nil {
		return err
	}
	state := e.ProxyState()

	e.mu.Lock()
	by := make(map[string]Quote, len(s.BySymbol))
	for symbol, q := range s.BySymbol {
		q.Stale = true
		q.Err = ""
		by[symbol] = cloneQuote(q)
	}
	watchlist := append([]string(nil), e.watchlist...)
	e.mu.Unlock()

	quotes := make([]Quote, 0, len(watchlist))
	for _, symbol := range watchlist {
		if q, ok := by[symbol]; ok {
			quotes = append(quotes, cloneQuote(q))
		}
	}
	if len(quotes) == 0 {
		// startup ordering: the watchlist may not be set yet.
		for _, q := range s.Quotes {
			if q.Symbol == "" || q.Price <= 0 {
				continue
			}
			q.Stale = true
			q.Err = ""
			quotes = append(quotes, cloneQuote(q))
		}
	}
	updated := s.Updated
	if updated.IsZero() {
		updated = time.Now()
	}
	snap := Snapshot{
		Quotes:      quotes,
		BySymbol:    by,
		Updated:     updated,
		Errors:      0,
		Offline:     true,
		Cached:      true,
		ProxyState:  state,
		Diagnostics: nil,
	}

	e.mu.Lock()
	e.snap = snap.Clone()
	e.cached = len(by) > 0
	e.cachePath = path
	e.enqueuePublishLocked(false)
	e.mu.Unlock()
	e.drainPublications()
	return nil
}

// CacheStats returns the on-disk snapshot cache size and modification time.
func (e *Engine) CacheStats() (sizeBytes int64, modTime time.Time, ok bool) {
	path := e.CachePath()
	if path == "" {
		return 0, time.Time{}, false
	}
	e.cacheMu.Lock()
	info, err := os.Stat(path)
	e.cacheMu.Unlock()
	if err != nil {
		return 0, time.Time{}, false
	}
	return info.Size(), info.ModTime(), true
}

// ClearCache deletes the on-disk quote snapshot cache file if present.
func (e *Engine) ClearCache() error {
	path := e.CachePath()
	if path == "" {
		return nil
	}
	e.cacheMu.Lock()
	err := os.Remove(path)
	e.cacheMu.Unlock()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
