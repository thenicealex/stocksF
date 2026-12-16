package market

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"stocksf/internal/config"
)

// proxySwitch lets SetProxy install a freshly built transport while the
// engine's *http.Client stays stable (search and the UI hold that pointer).
// http.Transport is concurrency-safe; the switch only guards the pointer.
type proxySwitch struct {
	mu      sync.RWMutex
	current http.RoundTripper
}

func (s *proxySwitch) RoundTrip(req *http.Request) (*http.Response, error) {
	s.mu.RLock()
	rt := s.current
	s.mu.RUnlock()
	if rt == nil {
		rt = http.DefaultTransport
	}
	return rt.RoundTrip(req)
}

func (s *proxySwitch) swap(tr http.RoundTripper) {
	s.mu.Lock()
	previous := s.current
	s.current = tr
	s.mu.Unlock()
	if closer, ok := previous.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

func normalizeMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case config.ProxyCustom:
		return config.ProxyCustom
	case config.ProxyDirect:
		return config.ProxyDirect
	default:
		return config.ProxySystem
	}
}

// SetProxy rebuilds the transport in place, updates ProxyState and clears
// the escalating backoff so the next refresh immediately uses the new route.
func (e *Engine) SetProxy(mode, customURL string) error {
	tr, state, err := BuildTransport(mode, customURL)
	if err != nil {
		return err
	}
	e.mu.Lock()
	if e.switcher != nil {
		e.switcher.swap(tr)
	} else {
		e.client = &http.Client{Transport: tr, Timeout: clientTimeout}
		if !e.customFetcher {
			e.fetcher = NewChain(e.client)
		}
	}
	e.proxyState = state
	e.proxyMode = normalizeMode(mode)
	e.proxyCustom = customURL
	e.snap.ProxyState = state
	e.backoffUntil = time.Time{}
	e.consecutiveThrottles = 0
	fetcher := e.fetcher
	e.enqueuePublishLocked(true)
	e.mu.Unlock()
	if rs, ok := fetcher.(interface{ ResetSession() }); ok {
		rs.ResetSession()
	}
	e.signalWS()
	e.drainPublications()
	return nil
}

// refreshSystemProxy re-probes system proxy settings (env + macOS scutil) when
// running in ProxySystem mode, swapping the transport if the active route changed
// (e.g. user toggled VPN/Clash or woke from sleep).
func (e *Engine) refreshSystemProxy() {
	e.mu.RLock()
	mode := e.proxyMode
	prevState := e.proxyState
	custom := e.customFetcher
	e.mu.RUnlock()
	if mode != config.ProxySystem || custom {
		return
	}
	tr, state, err := BuildTransport(config.ProxySystem, "")
	if err != nil || state == prevState {
		return
	}
	e.mu.Lock()
	if e.proxyMode != config.ProxySystem {
		e.mu.Unlock()
		return
	}
	if e.switcher != nil {
		e.switcher.swap(tr)
	}
	e.proxyState = state
	e.snap.ProxyState = state
	e.backoffUntil = time.Time{}
	e.consecutiveThrottles = 0
	fetcher := e.fetcher
	e.enqueuePublishLocked(true)
	e.mu.Unlock()
	if rs, ok := fetcher.(interface{ ResetSession() }); ok {
		rs.ResetSession()
	}
	e.signalWS()
	e.drainPublications()
}

// ProxyState is the human-readable route shown in the diagnostics panel.
func (e *Engine) ProxyState() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.proxyState == "" {
		return "direct"
	}
	return e.proxyState
}

// HTTPClient exposes the engine's proxy-aware client so symbol search uses
// exactly the same route as quotes. The pointer stays stable across
// SetProxy calls.
func (e *Engine) HTTPClient() *http.Client {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.client
}
