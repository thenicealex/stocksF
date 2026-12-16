package market

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// crumbManager lazily bootstraps Yahoo's cookie + crumb pair.
//
// Live probing on 2026-12-11 demonstrated that the crumb is NOT required
// on this setup: v8 chart and v1 search both return 200 through the system
// proxy even with &crumb=bogus, while fc.yahoo.com answers 404 and
// /v1/test/getcrumb answers 403/429. Crumb handling is therefore opt-in
// (STOCKSF_YAHOO_CRUMB=1) and only triggered by a 401/403/429 response.
// It never blocks the provider chain: a failed bootstrap is cached for a
// minute and the chain moves on to the next provider.
const crumbTTL = 6 * time.Hour

type crumbManager struct {
	enabled bool
	client  *http.Client // copy of the base client with a shared CookieJar

	mu       sync.Mutex
	crumb    string
	crumbAt  time.Time
	failedAt time.Time
}

var errCrumbUnavailable = errors.New("yahoo crumb bootstrap unavailable")

func newCrumbManager(base *http.Client) *crumbManager {
	return newCrumbManagerWith(base, os.Getenv("STOCKSF_YAHOO_CRUMB") != "")
}

func newCrumbManagerWith(base *http.Client, enabled bool) *crumbManager {
	if base == nil {
		base = DefaultHTTPClient()
	}
	jar, err := cookiejar.New(nil)
	client := *base // copy: never mutate the caller's client
	if err == nil {
		client.Jar = jar
	}
	return &crumbManager{enabled: enabled, client: &client}
}

func (m *crumbManager) Enabled() bool { return m != nil && m.enabled }

// Client returns an immutable *http.Client snapshot carrying the session's
// CookieJar. Callers can use it concurrently with Reset() without races.
func (m *crumbManager) Client() *http.Client {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	c := m.client
	m.mu.Unlock()
	return c
}

// Cached returns an already-bootstrapped crumb without any network call.
// Crumbs older than crumbTTL are expired so long-running sessions self-heal.
func (m *crumbManager) Cached() string {
	if m == nil || !m.enabled {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.crumb != "" && !m.crumbAt.IsZero() && time.Since(m.crumbAt) >= crumbTTL {
		m.crumb = ""
		m.crumbAt = time.Time{}
	}
	return m.crumb
}

// Invalidate drops a previously cached crumb after an upstream 401/403/429 so
// Ensure can bootstrap a fresh cookie+crumb pair.
func (m *crumbManager) Invalidate(bad string) {
	if m == nil || !m.enabled || bad == "" {
		return
	}
	m.mu.Lock()
	if m.crumb == bad {
		m.crumb = ""
		m.crumbAt = time.Time{}
	}
	m.mu.Unlock()
}

// Reset discards cached crumbs and swaps in a fresh *http.Client with a new
// CookieJar so switching proxies never carries stale exit-IP cookies onto the
// new route and concurrent callers holding a prior Client() snapshot stay race-free.
func (m *crumbManager) Reset() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.crumb = ""
	m.crumbAt = time.Time{}
	m.failedAt = time.Time{}
	if m.client != nil {
		next := *m.client
		if jar, err := cookiejar.New(nil); err == nil {
			next.Jar = jar
		}
		m.client = &next
	}
	m.mu.Unlock()
}

// Ensure bootstraps cookies from fc.yahoo.com then reads the crumb endpoint.
// The mutex serializes concurrent Yahoo failures; the bounded context
// guarantees it can never stall a refresh.
func (m *crumbManager) Ensure(ctx context.Context) (string, error) {
	if m == nil || !m.enabled {
		return "", errCrumbUnavailable
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.crumb != "" && (m.crumbAt.IsZero() || time.Since(m.crumbAt) < crumbTTL) {
		return m.crumb, nil
	}
	m.crumb = ""
	m.crumbAt = time.Time{}
	if !m.failedAt.IsZero() && time.Since(m.failedAt) < time.Minute {
		return "", errCrumbUnavailable
	}
	crumbCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	// Step 1: cookie bootstrap. A 404 from fc.yahoo.com still sets cookies
	// in the shared jar, so the status is deliberately ignored.
	bootstrap, err := http.NewRequestWithContext(crumbCtx, http.MethodGet, "https://fc.yahoo.com", nil)
	if err == nil {
		setBrowserHeaders(bootstrap, true)
		if resp, doErr := m.client.Do(bootstrap); doErr == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
		}
	}

	// Step 2: crumb. It is a short opaque token, never JSON or HTML.
	req, err := http.NewRequestWithContext(crumbCtx, http.MethodGet,
		"https://query1.finance.yahoo.com/v1/test/getcrumb", nil)
	if err != nil {
		return "", err
	}
	setBrowserHeaders(req, true)
	resp, err := m.client.Do(req)
	if err != nil {
		m.failedAt = time.Now()
		return "", errCrumbUnavailable
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		m.failedAt = time.Now()
		return "", errCrumbUnavailable
	}
	crumb := strings.TrimSpace(string(body))
	if resp.StatusCode != http.StatusOK || crumb == "" || len(crumb) > 128 ||
		strings.ContainsAny(crumb, "<> \t\n\r") || strings.HasPrefix(crumb, "{") {
		m.failedAt = time.Now()
		return "", fmt.Errorf("%w: HTTP %d", errCrumbUnavailable, resp.StatusCode)
	}
	m.crumb = crumb
	m.crumbAt = time.Now()
	m.failedAt = time.Time{}
	return crumb, nil
}

// crumbTriggered reports whether a Yahoo failure warrants a lazy crumb
// bootstrap. Only auth/rate-limit statuses do; transport resets don't.
func crumbTriggered(err error) bool {
	var se *statusError
	if !errors.As(err, &se) {
		return false
	}
	return se.Code == http.StatusUnauthorized || se.Code == http.StatusForbidden ||
		se.Code == http.StatusTooManyRequests
}

func appendCrumb(rawURL, crumb string) string {
	if crumb == "" {
		return rawURL
	}
	if strings.Contains(rawURL, "crumb=") {
		return rawURL
	}
	sep := "&"
	if !strings.Contains(rawURL, "?") {
		sep = "?"
	}
	return rawURL + sep + "crumb=" + url.QueryEscape(crumb)
}
