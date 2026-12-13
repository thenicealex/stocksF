package market

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"stocksf/internal/config"
)

// A GUI app has no JavaScript-capable browser to lean on, so every request
// carries realistic macOS Chrome headers. Yahoo answers 429/403 to Go's
// default User-Agent and geoblocks without a finance.yahoo.com Referer.
const browserUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

func setBrowserHeaders(req *http.Request, yahoo bool) {
	req.Header.Set("User-Agent", browserUserAgent)
	req.Header.Set("Accept", "application/json,text/plain,*/*")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	if yahoo {
		req.Header.Set("Referer", "https://finance.yahoo.com/")
	}
}

var (
	defaultClientOnce sync.Once
	defaultClient     *http.Client
)

// DefaultHTTPClient is the process-wide proxy-aware client used whenever a
// caller passes nil. It is safe to share: http.Client and http.Transport
// are concurrency-safe, and nothing mutates it after construction.
func DefaultHTTPClient() *http.Client {
	defaultClientOnce.Do(func() {
		tr, _, err := BuildTransport(config.ProxySystem, "")
		if err != nil {
			tr = http.DefaultTransport.(*http.Transport).Clone()
		}
		defaultClient = &http.Client{Transport: tr, Timeout: 12 * time.Second}
	})
	return defaultClient
}

// httpResult is one bounded response body plus the headers needed for
// provider-level validation (an HTML geoblock page can arrive with 200).
type httpResult struct {
	Body        []byte
	ContentType string
}

// getResult performs one GET with browser headers and returns a bounded
// (4 MiB) body. Non-200 responses become *statusError so retryable() and
// the diagnostics panel can inspect status, Retry-After and the body.
func getResult(ctx context.Context, client *http.Client, rawURL string, yahoo bool) (httpResult, error) {
	if client == nil {
		client = DefaultHTTPClient()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return httpResult{}, err
	}
	setBrowserHeaders(req, yahoo)
	resp, err := client.Do(req)
	if err != nil {
		return httpResult{}, err
	}
	defer resp.Body.Close()
	// Read the bounded body before checking the status: Yahoo's 4xx bodies
	// carry a useful chart.error.description and 403 geoblock HTML.
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
	result := httpResult{Body: body, ContentType: resp.Header.Get("Content-Type")}
	if readErr != nil {
		return result, readErr
	}
	if resp.StatusCode != http.StatusOK {
		return result, &statusError{
			Code:       resp.StatusCode,
			Body:       string(body),
			RetryAfter: resp.Header.Get("Retry-After"),
		}
	}
	return result, nil
}

// htmlBlockError marks a 200 response whose body is an HTML geoblock or
// proof-of-work challenge instead of the JSON/CSV the provider expects.
// It is retryable (another host or proxy attempt may return real data) and
// never gets parsed as market data.
type htmlBlockError struct{ Reason string }

func (e *htmlBlockError) Error() string {
	if e.Reason == "" {
		return "HTML page instead of market data"
	}
	return e.Reason
}

func (e *htmlBlockError) Is(target error) bool {
	return target == ErrGeoBlocked
}

func looksLikeHTML(r httpResult) bool {
	ct := strings.ToLower(r.ContentType)
	if strings.Contains(ct, "text/html") || strings.Contains(ct, "application/xhtml") {
		return true
	}
	body := bytes.TrimSpace(r.Body)
	if len(body) == 0 {
		return false
	}
	if body[0] == '<' {
		return true
	}
	head := strings.ToLower(string(body[:min(len(body), 512)]))
	return strings.Contains(head, "<!doctype html") || strings.Contains(head, "<html") ||
		strings.Contains(head, "mainland china")
}

// rejectHTMLResult is the default body-type check for JSON providers.
func rejectHTMLResult(r httpResult) error {
	if looksLikeHTML(r) {
		return &htmlBlockError{Reason: "HTML geoblock/challenge page instead of JSON data"}
	}
	return nil
}

// providerBackoffs: short exponential pauses between whole host-chain
// attempts. The measured proxied upstream is occasionally flaky
// (SSL_ERROR_SYSCALL / curl 000), so one request is never enough.
var providerBackoffs = []time.Duration{150 * time.Millisecond, 300 * time.Millisecond, 600 * time.Millisecond}

// fetchWithRetry walks the URL chain once per attempt. Each attempt sleeps
// for the next backoff (respecting ctx), and every provider-level body check
// runs before a response is accepted. A non-retryable error stops the walk;
// transport errors and 403/429/451/5xx keep going.
func fetchWithRetry(ctx context.Context, client *http.Client, urls []string, yahoo bool,
	attempts int, backoffs []time.Duration, check func(httpResult) error) (httpResult, error) {
	if attempts < 1 {
		attempts = 1
	}
	if len(backoffs) == 0 {
		backoffs = []time.Duration{150 * time.Millisecond}
	}
	if check == nil {
		check = rejectHTMLResult
	}
	var last error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			wait := backoffs[min(attempt-1, len(backoffs)-1)]
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return httpResult{}, ctx.Err()
			}
		}
		allBlocked := len(urls) > 0
		for _, u := range urls {
			if err := ctx.Err(); err != nil {
				return httpResult{}, err
			}
			result, err := getResult(ctx, client, u, yahoo)
			if err == nil {
				err = check(result)
			}
			if err == nil {
				return result, nil
			}
			last = err
			if !retryable(err) {
				return httpResult{}, err
			}
			if !errors.Is(err, ErrRateLimited) && !errors.Is(err, ErrGeoBlocked) {
				allBlocked = false
			}
		}
		// When every host in the pool explicitly rejected us with a rate limit
		// or geo-block, repeating the same host pool immediately only worsens
		// throttling; fail over to the next provider right away.
		if allBlocked {
			break
		}
	}
	if last == nil {
		last = errors.New("no endpoint configured")
	}
	return httpResult{}, last
}
