package market

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"stocksf/internal/config"
)

// Captured 2026-12-11 output of `scutil --proxy` on macOS 27. Note that
// HTTPSPort is absent even though HTTPSProxy is set: macOS reuses HTTPPort.
const capturedSCUtil = `<dictionary> {
  ExceptionsList : <array> {
    0 : ::1
    1 : *.local
    2 : <local>
    3 : localhost
    4 : 127.0.0.1
    5 : 192.168.0.0/16
    6 : 10.0.0.0/8
    7 : 172.16.0.0/12
  }
  ExcludeSimpleHostnames : 0
  FTPPassive : 1
  HTTPEnable : 1
  HTTPPort : 7890
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSProxy : 127.0.0.1
  ProxyAutoConfigEnable : 0
  ProxyAutoDiscoveryEnable : 0
  SOCKSEnable : 1
  SOCKSPort : 7890
  SOCKSProxy : 127.0.0.1
}
`

func clearProxyEnv(t *testing.T) {
	t.Helper()
	for _, key := range append(append([]string(nil), envProxyNames...), "NO_PROXY", "no_proxy") {
		t.Setenv(key, "")
	}
}

func TestParseSCUtilCapturedOutput(t *testing.T) {
	s := parseSCUtil(capturedSCUtil)
	if !s.http.enabled || s.http.host != "127.0.0.1" || s.http.port != "7890" {
		t.Fatalf("HTTP endpoint = %+v", s.http)
	}
	if !s.https.enabled || s.https.host != "127.0.0.1" || s.https.port != "7890" {
		t.Fatalf("HTTPS endpoint (port must fall back to HTTPPort) = %+v", s.https)
	}
	if !s.socks.enabled || s.socks.host != "127.0.0.1" || s.socks.port != "7890" || s.socks.scheme != "socks5" {
		t.Fatalf("SOCKS endpoint = %+v", s.socks)
	}
	if s.pac || s.excludeSimple {
		t.Fatalf("unexpected PAC/simple-host flags: %+v", s)
	}
	if len(s.exceptions) != 8 || s.exceptions[1] != "*.local" || s.exceptions[5] != "192.168.0.0/16" {
		t.Fatalf("exceptions = %v", s.exceptions)
	}
	if !s.anyEnabled() || s.describe() != "http://127.0.0.1:7890" {
		t.Fatalf("describe = %q", s.describe())
	}
	req, _ := http.NewRequest(http.MethodGet, "https://query1.finance.yahoo.com/v8/finance/chart/AAPL", nil)
	if got := DescribeProxy(req, s.proxyFunc()); !strings.Contains(got, "http://127.0.0.1:7890") {
		t.Fatalf("DescribeProxy = %q", got)
	}
	local, _ := http.NewRequest(http.MethodGet, "http://localhost:8080/health", nil)
	if got := DescribeProxy(local, s.proxyFunc()); got != "direct" {
		t.Fatalf("localhost must bypass the proxy, got %q", got)
	}
}

func TestParseSCUtilPACAndSOCKSOnly(t *testing.T) {
	pac := parseSCUtil(`<dictionary> {
  ProxyAutoConfigEnable : 1
  ProxyAutoConfigURLString : http://example.com/proxy.pac
  HTTPEnable : 1
  HTTPPort : 8888
  HTTPProxy : proxy.internal
}`)
	if !pac.pac || pac.pacURL != "http://example.com/proxy.pac" {
		t.Fatalf("PAC not parsed: %+v", pac)
	}
	socks := parseSCUtil(`<dictionary> {
  SOCKSEnable : 1
  SOCKSPort : 1080
  SOCKSProxy : 127.0.0.1
  HTTPEnable : 0
  HTTPSEnable : 0
}`)
	if !socks.anyEnabled() || socks.describe() != "socks5://127.0.0.1:1080" {
		t.Fatalf("SOCKS-only settings = %+v (%s)", socks, socks.describe())
	}
	req, _ := http.NewRequest(http.MethodGet, "https://api.coingecko.com/api/v3/ping", nil)
	u, err := socks.proxyFunc()(req)
	if err != nil || u == nil || u.Scheme != "socks5" || u.Host != "127.0.0.1:1080" {
		t.Fatalf("SOCKS route = %v, %v", u, err)
	}
}

func TestProxyExceptionMatching(t *testing.T) {
	exceptions := []string{"::1", "*.local", "<local>", "localhost", "127.0.0.1",
		"192.168.0.0/16", "10.0.0.0/8", "172.16.0.0/12", "169.254/16", "internal.example.com"}
	cases := []struct {
		host          string
		excludeSimple bool
		want          bool
	}{
		{"localhost", false, true},
		{"LOCALHOST.", false, true},
		{"127.0.0.1", false, true},
		{"127.9.9.9", false, true},
		{"::1", false, true},
		{"10.2.3.4", false, true},
		{"192.168.5.9", false, true},
		{"172.20.1.7", false, true},
		{"169.254.3.3", false, true},
		{"printer.local", false, true},
		{"deep.printer.local", false, true},
		{"internal.example.com", false, true},
		{"api.internal.example.com", false, true},
		{"printer", false, true}, // <local>
		{"printer", true, true},
		{"query1.finance.yahoo.com", false, false},
		{"api.coingecko.com", true, false},
		{"8.8.8.8", false, false},
	}
	for _, tc := range cases {
		if got := proxyException(tc.host, exceptions, tc.excludeSimple); got != tc.want {
			t.Errorf("proxyException(%q, excludeSimple=%v) = %v, want %v",
				tc.host, tc.excludeSimple, got, tc.want)
		}
	}
	if !proxyException("singlehost", nil, true) || proxyException("singlehost", nil, false) {
		t.Fatal("ExcludeSimpleHostnames must control simple hostnames")
	}
	if _, ok := parseCIDRException("10/8"); !ok {
		t.Fatal("abbreviated CIDR 10/8 must parse")
	}
	if _, ok := parseCIDRException("999.1.1.1/8"); ok {
		t.Fatal("invalid CIDR must be rejected")
	}
	if _, ok := parseCIDRException("fe80::/10"); !ok {
		t.Fatal("IPv6 CIDR fe80::/10 must parse")
	}
	if _, ok := parseCIDRException("fc00::/7"); !ok {
		t.Fatal("IPv6 CIDR fc00::/7 must parse")
	}
	if _, ok := parseCIDRException("fe80::/129"); ok {
		t.Fatal("invalid IPv6 CIDR fe80::/129 must be rejected")
	}

	v6Exceptions := []string{"fe80::/10", "fc00::/7"}
	if !proxyException("fe80::1", v6Exceptions, false) {
		t.Fatal("fe80::1 must match fe80::/10")
	}
	if !proxyException("fe80::1%en0", v6Exceptions, false) {
		t.Fatal("IPv6 link-local address with zone must match fe80::/10")
	}
	if !proxyException("[fd12:3456::1]", v6Exceptions, false) {
		t.Fatal("fd12:3456::1 must match fc00::/7")
	}
	if proxyException("2001:db8::1", v6Exceptions, false) {
		t.Fatal("2001:db8::1 must not match fe80::/10 or fc00::/7")
	}

	sys := parseSCUtil(`<dictionary> {
  ExceptionsList : <array> {
    0 : fe80::/10
  }
  HTTPSEnable : 1
  HTTPSProxy : 127.0.0.1
  HTTPSPort : 7890
}`)
	v6Req, _ := http.NewRequest(http.MethodGet, "https://[fe80::1]/health", nil)
	if got := DescribeProxy(v6Req, sys.proxyFunc()); got != "direct" {
		t.Fatalf("fe80::1 must bypass scutil proxy via IPv6 CIDR exception, got %q", got)
	}
}

func TestBuildTransportModeSelection(t *testing.T) {
	clearProxyEnv(t)
	read := func(context.Context) (string, error) { return capturedSCUtil, nil }

	tr, state, err := buildTransport(context.Background(), config.ProxyDirect, "", read)
	if err != nil || tr.Proxy != nil || state != "direct" {
		t.Fatalf("direct mode = %q, proxySet=%v, err %v", state, tr.Proxy != nil, err)
	}

	tr, state, err = buildTransport(context.Background(), config.ProxyCustom, "http://127.0.0.1:7890", read)
	if err != nil || !strings.HasPrefix(state, "custom: ") {
		t.Fatalf("custom mode = %q, err %v", state, err)
	}
	req, _ := http.NewRequest(http.MethodGet, "https://query1.finance.yahoo.com/", nil)
	if got := DescribeProxy(req, tr.Proxy); !strings.Contains(got, "127.0.0.1:7890") {
		t.Fatalf("custom route = %q", got)
	}
	if _, _, err := buildTransport(context.Background(), config.ProxyCustom, "gopher://bad", read); err == nil {
		t.Fatal("an unsupported custom scheme must be rejected")
	}
	if _, _, err := buildTransport(context.Background(), config.ProxyCustom, "", read); err == nil {
		t.Fatal("an empty custom URL must be rejected")
	}
	schemeLess, state, err := buildTransport(context.Background(), config.ProxyCustom, "127.0.0.1:7890", read)
	if err != nil || !strings.Contains(state, "127.0.0.1:7890") {
		t.Fatalf("scheme-less custom URL should be accepted: %q, %v", state, err)
	}
	if got := DescribeProxy(req, schemeLess.Proxy); !strings.Contains(got, "127.0.0.1:7890") {
		t.Fatalf("scheme-less custom route = %q", got)
	}

	tr, state, err = buildTransport(context.Background(), config.ProxySystem, "", read)
	if err != nil || state != "system: http://127.0.0.1:7890" {
		t.Fatalf("system mode = %q, err %v", state, err)
	}
	if tr.MaxIdleConns != 100 || tr.IdleConnTimeout == 0 || tr.TLSHandshakeTimeout == 0 {
		t.Fatalf("transport not tuned: %+v", tr)
	}
	if !tr.ForceAttemptHTTP2 {
		t.Fatal("ForceAttemptHTTP2 must be preserved from DefaultTransport")
	}
	if got := DescribeProxy(req, tr.Proxy); !strings.Contains(got, "127.0.0.1:7890") {
		t.Fatalf("system route = %q", got)
	}

	pac := func(context.Context) (string, error) {
		return "<dictionary> {\n  ProxyAutoConfigEnable : 1\n}\n", nil
	}
	_, state, err = buildTransport(context.Background(), config.ProxySystem, "", pac)
	if err != nil || !strings.Contains(state, "PAC") {
		t.Fatalf("PAC must degrade gracefully, state = %q, err %v", state, err)
	}

	fail := func(context.Context) (string, error) { return "", errors.New("scutil missing") }
	_, state, err = buildTransport(context.Background(), config.ProxySystem, "", fail)
	if err != nil || !strings.Contains(state, "scutil unavailable") {
		t.Fatalf("scutil failure must not break startup: %q, %v", state, err)
	}

	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:9999")
	_, state, err = buildTransport(context.Background(), config.ProxySystem, "", fail)
	if err != nil || !strings.HasPrefix(state, "env: ") {
		t.Fatalf("env proxies must win over scutil: %q, %v", state, err)
	}
}

func TestDescribeProxyNilAndErrors(t *testing.T) {
	req, _ := http.NewRequest(http.MethodGet, "https://example.com", nil)
	if got := DescribeProxy(req, nil); got != "direct" {
		t.Fatalf("nil proxy = %q", got)
	}
	if got := DescribeProxy(nil, func(*http.Request) (*url.URL, error) { return nil, nil }); got != "direct" {
		t.Fatalf("nil request = %q", got)
	}
	bad := func(*http.Request) (*url.URL, error) { return nil, errors.New("boom") }
	if got := DescribeProxy(req, bad); !strings.Contains(got, "proxy error") {
		t.Fatalf("proxy error = %q", got)
	}
}

func TestSystemProxyEnvAllProxyHTTPOnlyAndNoProxy(t *testing.T) {
	scutilCalled := false
	read := func(context.Context) (string, error) {
		scutilCalled = true
		return capturedSCUtil, nil
	}
	httpsReq, _ := http.NewRequest(http.MethodGet, "https://query1.finance.yahoo.com/v8/finance/chart/AAPL", nil)
	httpReq, _ := http.NewRequest(http.MethodGet, "http://example.com/status", nil)

	// 1. ALL_PROXY=socks5://... must apply to HTTPS/WSS and HTTP without invoking scutil.
	clearProxyEnv(t)
	t.Setenv("ALL_PROXY", "socks5://127.0.0.1:1080")
	scutilCalled = false
	tr, state, err := buildTransport(context.Background(), config.ProxySystem, "", read)
	if err != nil {
		t.Fatalf("ALL_PROXY buildTransport: %v", err)
	}
	if scutilCalled {
		t.Fatal("ALL_PROXY must short-circuit scutil")
	}
	if state != "env: ALL_PROXY socks5://127.0.0.1:1080" {
		t.Fatalf("unexpected state: %q", state)
	}
	if u, pErr := tr.Proxy(httpsReq); pErr != nil || u == nil || u.String() != "socks5://127.0.0.1:1080" {
		t.Fatalf("HTTPS via ALL_PROXY = %v, %v", u, pErr)
	}
	if u, pErr := tr.Proxy(httpReq); pErr != nil || u == nil || u.String() != "socks5://127.0.0.1:1080" {
		t.Fatalf("HTTP via ALL_PROXY = %v, %v", u, pErr)
	}

	// 2. NO_PROXY / no_proxy must bypass matching hosts, suffixes, ports, and CIDRs.
	t.Setenv("NO_PROXY", "query1.finance.yahoo.com, .coingecko.com, 10.0.0.0/8, fe80::/10, example.org:8443")
	if u, pErr := tr.Proxy(httpsReq); pErr != nil || u != nil {
		t.Fatalf("NO_PROXY exact host should go direct, got %v, %v", u, pErr)
	}
	cgReq, _ := http.NewRequest(http.MethodGet, "https://api.coingecko.com/api/v3/ping", nil)
	if u, pErr := tr.Proxy(cgReq); pErr != nil || u != nil {
		t.Fatalf("NO_PROXY domain suffix should go direct, got %v, %v", u, pErr)
	}
	v4Req, _ := http.NewRequest(http.MethodGet, "https://10.1.2.3/ping", nil)
	if u, pErr := tr.Proxy(v4Req); pErr != nil || u != nil {
		t.Fatalf("NO_PROXY IPv4 CIDR should go direct, got %v, %v", u, pErr)
	}
	v6Req, _ := http.NewRequest(http.MethodGet, "https://[fe80::1]/ping", nil)
	if u, pErr := tr.Proxy(v6Req); pErr != nil || u != nil {
		t.Fatalf("NO_PROXY IPv6 CIDR should go direct, got %v, %v", u, pErr)
	}
	portMatchReq, _ := http.NewRequest(http.MethodGet, "https://example.org:8443/ping", nil)
	if u, pErr := tr.Proxy(portMatchReq); pErr != nil || u != nil {
		t.Fatalf("NO_PROXY host:port should go direct, got %v, %v", u, pErr)
	}
	portMissReq, _ := http.NewRequest(http.MethodGet, "https://example.org/ping", nil)
	if u, pErr := tr.Proxy(portMissReq); pErr != nil || u == nil || u.String() != "socks5://127.0.0.1:1080" {
		t.Fatalf("NO_PROXY port mismatch should still proxy, got %v, %v", u, pErr)
	}

	// 3. HTTP_PROXY alone must NOT bypass macOS scutil for HTTPS.
	clearProxyEnv(t)
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:8888")
	scutilCalled = false
	tr, state, err = buildTransport(context.Background(), config.ProxySystem, "", read)
	if err != nil {
		t.Fatalf("HTTP_PROXY-only buildTransport: %v", err)
	}
	if !scutilCalled {
		t.Fatal("HTTP_PROXY alone must not bypass scutil")
	}
	if state != "system: http://127.0.0.1:7890" {
		t.Fatalf("HTTP_PROXY-only state = %q, want system scutil state", state)
	}
	if u, pErr := tr.Proxy(httpsReq); pErr != nil || u == nil || u.String() != "http://127.0.0.1:7890" {
		t.Fatalf("HTTPS with HTTP_PROXY-only must use scutil proxy, got %v, %v", u, pErr)
	}
	if u, pErr := tr.Proxy(httpReq); pErr != nil || u == nil || u.String() != "http://127.0.0.1:8888" {
		t.Fatalf("HTTP with HTTP_PROXY-only should honor HTTP_PROXY, got %v, %v", u, pErr)
	}
}

func TestParseSCUtilPortFallbackRequiresEnabledSameHost(t *testing.T) {
	// Donor protocol disabled -> must not copy stale port.
	disabledDonor := parseSCUtil(`<dictionary> {
  HTTPEnable : 0
  HTTPProxy : 127.0.0.1
  HTTPPort : 7890
  HTTPSEnable : 1
  HTTPSProxy : 127.0.0.1
}`)
	if disabledDonor.https.port != "" {
		t.Fatalf("HTTPS must not inherit port from disabled HTTP donor, got %q", disabledDonor.https.port)
	}

	// Donor protocol enabled on a different host -> must not copy port.
	diffHostDonor := parseSCUtil(`<dictionary> {
  HTTPEnable : 1
  HTTPProxy : proxy-a.local
  HTTPPort : 7890
  HTTPSEnable : 1
  HTTPSProxy : proxy-b.local
}`)
	if diffHostDonor.https.port != "" {
		t.Fatalf("HTTPS must not inherit port from different host, got %q", diffHostDonor.https.port)
	}

	// Donor protocol enabled on the same host (case-insensitive) -> copies port.
	sameHost := parseSCUtil(`<dictionary> {
  HTTPEnable : 1
  HTTPProxy : PROXY.LOCAL
  HTTPPort : 7890
  HTTPSEnable : 1
  HTTPSProxy : proxy.local
}`)
	if sameHost.https.port != "7890" {
		t.Fatalf("HTTPS should inherit port from enabled same-host HTTP donor, got %q", sameHost.https.port)
	}
}
