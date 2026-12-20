package market

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"stocksf/internal/config"
)

// BuildTransport builds the transport used for every market request.
//
// A GUI-launched macOS app does NOT inherit shell proxy environment
// variables: scutil --proxy can report an enabled HTTP/HTTPS/SOCKS proxy
// while HTTP_PROXY/HTTPS_PROXY are unset. Go's default transport only
// consults the environment, so every request would go direct and Yahoo
// would answer with the mainland-China geoblock page (HTTP 403). "system"
// therefore prefers env proxies (so launchd/CLI overrides still win) and
// falls back to the macOS system settings read through scutil.
//
// The returned string is a short human-readable state for the diagnostics
// panel: "env: …", "system: 127.0.0.1:7890", "custom: …" or "direct".
func BuildTransport(mode, customURL string) (*http.Transport, string, error) {
	return buildTransport(context.Background(), mode, customURL, readSCUtilProxy)
}

// scutilTimeout keeps a missing/broken scutil from hanging startup.
const scutilTimeout = 2 * time.Second

// readSCUtilProxy is deliberately separate from the parser so unit tests
// can feed captured scutil output without spawning a process. It is a
// no-op off macOS: the market package must build and test on any platform.
func readSCUtilProxy(ctx context.Context) (string, error) {
	if runtime.GOOS != "darwin" {
		return "", errors.New("scutil is only available on macOS")
	}
	ctx, cancel := context.WithTimeout(ctx, scutilTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "scutil", "--proxy").Output()
	if err != nil {
		return "", fmt.Errorf("scutil --proxy: %w", err)
	}
	return string(out), nil
}

// systemProxy is the parsed subset of `scutil --proxy` we care about.
type systemProxy struct {
	http          proxyEndpoint
	https         proxyEndpoint
	socks         proxyEndpoint
	exceptions    []string
	excludeSimple bool
	pac           bool
	pacURL        string
}

type proxyEndpoint struct {
	enabled bool
	host    string
	port    string
	scheme  string // "http" or "socks5"
}

// parseSCUtil parses the text output of `scutil --proxy`. It is pure: no
// process is spawned, no environment is read. macOS omits HTTPSPort on
// some setups when HTTPSProxy shares the HTTP proxy's port, so that case
// is repaired here rather than producing an unusable proxy URL.
func parseSCUtil(raw string) systemProxy {
	var s systemProxy
	s.http.scheme, s.https.scheme, s.socks.scheme = "http", "http", "socks5"
	inExceptions := false
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if inExceptions {
			if line == "}" {
				inExceptions = false
				continue
			}
			if _, value, ok := splitSCUtilLine(line); ok {
				s.exceptions = append(s.exceptions, value)
			}
			continue
		}
		key, value, ok := splitSCUtilLine(line)
		if !ok {
			continue
		}
		switch key {
		case "ExceptionsList":
			inExceptions = strings.Contains(value, "<array>")
		case "ExcludeSimpleHostnames":
			s.excludeSimple = value == "1"
		case "ProxyAutoConfigEnable":
			s.pac = value == "1"
		case "ProxyAutoConfigURLString":
			s.pacURL = value
		case "HTTPEnable":
			s.http.enabled = value == "1"
		case "HTTPProxy":
			s.http.host = value
		case "HTTPPort":
			s.http.port = value
		case "HTTPSEnable":
			s.https.enabled = value == "1"
		case "HTTPSProxy":
			s.https.host = value
		case "HTTPSPort":
			s.https.port = value
		case "SOCKSEnable":
			s.socks.enabled = value == "1"
		case "SOCKSProxy":
			s.socks.host = value
		case "SOCKSPort":
			s.socks.port = value
		}
	}
	// scutil on macOS 27 reports HTTPSEnable/HTTPSProxy but no HTTPSPort
	// when both protocols share one port. Reuse the other protocol's port
	// only when the donor is enabled and shares the same host.
	if s.https.port == "" && s.http.enabled && s.http.host != "" && strings.EqualFold(s.http.host, s.https.host) {
		s.https.port = s.http.port
	}
	if s.http.port == "" && s.https.enabled && s.https.host != "" && strings.EqualFold(s.https.host, s.http.host) {
		s.http.port = s.https.port
	}
	return s
}

func splitSCUtilLine(line string) (string, string, bool) {
	i := strings.Index(line, " : ")
	if i < 0 {
		return "", "", false
	}
	key := strings.TrimSpace(line[:i])
	value := strings.TrimSpace(line[i+3:])
	if key == "" {
		return "", "", false
	}
	return key, value, true
}

func (s systemProxy) anyEnabled() bool {
	return s.usable(s.http) || s.usable(s.https) || s.usable(s.socks)
}

func (s systemProxy) usable(e proxyEndpoint) bool {
	if !e.enabled || e.host == "" {
		return false
	}
	if e.port == "" {
		return true // scheme default port
	}
	n, err := strconv.Atoi(e.port)
	return err == nil && n > 0 && n <= 65535
}

func endpointURL(e proxyEndpoint) *url.URL {
	if !e.enabled || e.host == "" {
		return nil
	}
	host := e.host
	if p, err := strconv.Atoi(e.port); err == nil && p > 0 && p <= 65535 {
		host = net.JoinHostPort(host, strconv.Itoa(p))
	}
	u := &url.URL{Scheme: e.scheme, Host: host}
	if _, err := url.Parse(u.String()); err != nil {
		return nil
	}
	return u
}

// describe reports the primary proxy, e.g. "127.0.0.1:7890".
func (s systemProxy) describe() string {
	for _, e := range []proxyEndpoint{s.https, s.http, s.socks} {
		if !s.usable(e) {
			continue
		}
		if u := endpointURL(e); u != nil {
			return u.Scheme + "://" + u.Host
		}
	}
	return "no usable proxy"
}

// proxyFunc builds a net/http Proxy function. HTTPS requests prefer the
// HTTPS proxy, HTTP requests the HTTP proxy; SOCKS is used when it is the
// only configured route. ExceptionsList entries (<local>, *.local, literal
// hosts and CIDR ranges) bypass the proxy entirely.
func (s systemProxy) proxyFunc() func(*http.Request) (*url.URL, error) {
	return func(req *http.Request) (*url.URL, error) {
		if req == nil || req.URL == nil {
			return nil, nil
		}
		host := req.URL.Hostname()
		if proxyException(host, s.exceptions, s.excludeSimple) {
			return nil, nil
		}
		var chain []proxyEndpoint
		if req.URL.Scheme == "https" {
			chain = []proxyEndpoint{s.https, s.http, s.socks}
		} else {
			chain = []proxyEndpoint{s.http, s.https, s.socks}
		}
		for _, e := range chain {
			if s.usable(e) {
				if u := endpointURL(e); u != nil {
					return u, nil
				}
			}
		}
		return nil, nil
	}
}

// proxyException implements macOS's proxy bypass rules. It is pure so it
// can be unit tested with captured ExceptionsList values. Loopback is
// always exempt (Go's ProxyFromEnvironment does the same).
func proxyException(host string, exceptions []string, excludeSimple bool) bool {
	h := strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]"))
	h = strings.TrimSuffix(h, ".")
	if h == "" || h == "localhost" || h == "::1" || strings.HasPrefix(h, "127.") {
		return true
	}
	if ip := net.ParseIP(stripIPv6Zone(h)); ip != nil && ip.IsLoopback() {
		return true
	}
	simple := !strings.Contains(h, ".") && !strings.Contains(h, ":")
	for _, raw := range exceptions {
		rule := strings.ToLower(strings.Trim(strings.TrimSpace(raw), "[]"))
		rule = strings.TrimSuffix(rule, ".")
		if rule == "" {
			continue
		}
		if rule == "<local>" {
			if simple {
				return true
			}
			continue
		}
		if strings.Contains(rule, "/") {
			if network, ok := parseCIDRException(rule); ok {
				if ip := net.ParseIP(stripIPv6Zone(h)); ip != nil && network.Contains(ip) {
					return true
				}
			}
			continue
		}
		if strings.HasPrefix(rule, "*") {
			if strings.HasSuffix(h, strings.TrimPrefix(rule, "*")) {
				return true
			}
			continue
		}
		if strings.HasPrefix(rule, ".") {
			if strings.HasSuffix(h, rule) {
				return true
			}
			continue
		}
		if h == rule || strings.HasSuffix(h, "."+rule) {
			return true
		}
	}
	return excludeSimple && simple
}

// parseCIDRException accepts standard IPv4/IPv6 CIDRs ("10.0.0.0/8",
// "fe80::/10", "fc00::/7") and abbreviated macOS IPv4 forms ("169.254/16",
// "10/8") by zero-padding missing octets.
func parseCIDRException(rule string) (*net.IPNet, bool) {
	rule = strings.TrimSpace(rule)
	if _, network, err := net.ParseCIDR(rule); err == nil {
		return network, true
	}
	parts := strings.SplitN(rule, "/", 2)
	if len(parts) != 2 {
		return nil, false
	}
	bits, err := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err != nil || bits < 0 || bits > 32 {
		return nil, false
	}
	octets := strings.Split(strings.TrimSpace(parts[0]), ".")
	if len(octets) == 0 || len(octets) > 4 {
		return nil, false
	}
	for _, o := range octets {
		if n, err := strconv.Atoi(o); err != nil || n < 0 || n > 255 {
			return nil, false
		}
	}
	for len(octets) < 4 {
		octets = append(octets, "0")
	}
	_, network, err := net.ParseCIDR(strings.Join(octets, ".") + "/" + strconv.Itoa(bits))
	if err != nil {
		return nil, false
	}
	return network, true
}

func stripIPv6Zone(host string) string {
	if strings.Contains(host, ":") {
		if i := strings.IndexByte(host, '%'); i >= 0 {
			return host[:i]
		}
	}
	return host
}

// envProxyNames lists all proxy URL environment variables (used by tests).
var (
	envHTTPSProxyNames = []string{"HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"}
	envHTTPProxyNames  = []string{"HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"}
	envAllProxyNames   = []string{"ALL_PROXY", "all_proxy"}
	envProxyNames      = []string{
		"HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy",
		"HTTP_PROXY", "http_proxy",
	}
)

func firstEnvProxy(keys []string) (string, *url.URL) {
	for _, key := range keys {
		v := strings.TrimSpace(os.Getenv(key))
		if v == "" {
			continue
		}
		u, err := parseProxyURL(v)
		if err != nil || u.Host == "" {
			continue
		}
		return key, u
	}
	return "", nil
}

func firstEnvValue(keys ...string) string {
	for _, key := range keys {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	return ""
}

// envHTTPSProxyState reports whether an environment proxy applies to HTTPS/WSS
// requests (HTTPS_PROXY/https_proxy/ALL_PROXY/all_proxy). A bare HTTP_PROXY
// does not apply to HTTPS and must not bypass macOS scutil settings.
func envHTTPSProxyState() string {
	if key, u := firstEnvProxy(envHTTPSProxyNames); u != nil {
		return "env: " + key + " " + u.Redacted()
	}
	return ""
}

func envProxyFunc() func(*http.Request) (*url.URL, error) {
	return func(req *http.Request) (*url.URL, error) {
		u, _, err := resolveEnvProxy(req)
		return u, err
	}
}

func resolveEnvProxy(req *http.Request) (*url.URL, bool, error) {
	if req == nil || req.URL == nil {
		return nil, false, nil
	}
	var keys []string
	switch strings.ToLower(req.URL.Scheme) {
	case "https", "wss":
		keys = envHTTPSProxyNames
	case "http", "ws":
		keys = envHTTPProxyNames
	default:
		keys = envAllProxyNames
	}
	_, proxyURL := firstEnvProxy(keys)
	if proxyURL == nil {
		return nil, false, nil
	}
	host := strings.ToLower(strings.Trim(strings.TrimSpace(req.URL.Hostname()), "[]"))
	host = strings.TrimSuffix(host, ".")
	if host == "" || host == "localhost" || host == "::1" || strings.HasPrefix(host, "127.") {
		return nil, true, nil
	}
	if ip := net.ParseIP(stripIPv6Zone(host)); ip != nil && ip.IsLoopback() {
		return nil, true, nil
	}
	if noProxyMatch(req.URL, firstEnvValue("NO_PROXY", "no_proxy")) {
		return nil, true, nil
	}
	return proxyURL, true, nil
}

func noProxyMatch(reqURL *url.URL, noProxy string) bool {
	if reqURL == nil || strings.TrimSpace(noProxy) == "" {
		return false
	}
	host := strings.ToLower(strings.Trim(strings.TrimSpace(reqURL.Hostname()), "[]"))
	host = strings.TrimSuffix(host, ".")
	if host == "" {
		return false
	}
	port := reqURL.Port()
	if port == "" {
		switch strings.ToLower(reqURL.Scheme) {
		case "http", "ws":
			port = "80"
		case "https", "wss":
			port = "443"
		}
	}
	hostNoZone := stripIPv6Zone(host)
	reqIP := net.ParseIP(hostNoZone)

	for _, raw := range strings.Split(noProxy, ",") {
		rule := strings.ToLower(strings.TrimSpace(raw))
		if rule == "" {
			continue
		}
		if rule == "*" {
			return true
		}
		if strings.Contains(rule, "/") {
			if network, ok := parseCIDRException(rule); ok && reqIP != nil && network.Contains(reqIP) {
				return true
			}
			continue
		}
		ruleHost := rule
		rulePort := ""
		if h, p, err := net.SplitHostPort(rule); err == nil {
			ruleHost = h
			rulePort = p
		}
		ruleHost = strings.TrimSuffix(strings.Trim(ruleHost, "[]"), ".")
		if ruleHost == "" {
			continue
		}
		if rulePort != "" && port != rulePort {
			continue
		}
		if reqIP != nil {
			if ruleIP := net.ParseIP(stripIPv6Zone(ruleHost)); ruleIP != nil && reqIP.Equal(ruleIP) {
				return true
			}
			continue
		}
		if strings.HasPrefix(ruleHost, "*.") {
			trimmed := strings.TrimPrefix(ruleHost, "*.")
			if trimmed != "" && (host == trimmed || strings.HasSuffix(host, "."+trimmed)) {
				return true
			}
			continue
		}
		if strings.HasPrefix(ruleHost, "*") {
			suffix := strings.TrimPrefix(ruleHost, "*")
			if suffix != "" && strings.HasSuffix(host, suffix) {
				return true
			}
			continue
		}
		trimmed := strings.TrimPrefix(ruleHost, ".")
		if trimmed != "" && (host == trimmed || strings.HasSuffix(host, "."+trimmed)) {
			return true
		}
	}
	return false
}

// parseProxyURL tolerates scheme-less "host:port" values from the settings
// field while still rejecting typos that would silently disable network.
// url.Parse("127.0.0.1:7890") parses as scheme "127.0.0.1" + opaque
// "7890" with no Host, so a missing Host is retried with an http:// prefix.
func parseProxyURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("empty proxy URL")
	}
	u, parseErr := url.Parse(raw)
	if (parseErr != nil || u == nil || u.Host == "") && !strings.Contains(raw, "://") {
		if prefixed, pErr := url.Parse("http://" + raw); pErr == nil && prefixed.Host != "" {
			u, parseErr = prefixed, nil
		}
	}
	if parseErr != nil {
		return nil, fmt.Errorf("invalid proxy URL: %w", parseErr)
	}
	if u == nil || u.Host == "" {
		return nil, errors.New("proxy URL has no host")
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
		return u, nil
	default:
		return nil, fmt.Errorf("unsupported proxy scheme %q", u.Scheme)
	}
}

func buildTransport(ctx context.Context, mode, customURL string, scutil func(context.Context) (string, error)) (*http.Transport, string, error) {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConns = 100
	tr.MaxIdleConnsPerHost = 10
	tr.IdleConnTimeout = 90 * time.Second
	tr.TLSHandshakeTimeout = 10 * time.Second
	tr.ExpectContinueTimeout = 1 * time.Second
	tr.ResponseHeaderTimeout = 20 * time.Second
	// Clone preserves DefaultTransport's ForceAttemptHTTP2 = true, so a
	// configured proxy does not silently disable HTTP/2.

	switch strings.ToLower(strings.TrimSpace(mode)) {
	case config.ProxyDirect:
		tr.Proxy = nil
		return tr, "direct", nil
	case config.ProxyCustom:
		u, err := parseProxyURL(customURL)
		if err != nil {
			return nil, "", err
		}
		tr.Proxy = http.ProxyURL(u)
		return tr, "custom: " + u.Redacted(), nil
	default: // config.ProxySystem and unknown values (config.Normalize maps them here)
		if state := envHTTPSProxyState(); state != "" {
			tr.Proxy = envProxyFunc()
			return tr, state, nil
		}
		out, err := scutil(ctx)
		if err != nil {
			// No settings available: fall back to whatever the environment
			// says at request time (usually direct) rather than failing.
			tr.Proxy = envProxyFunc()
			return tr, "direct (scutil unavailable: " + err.Error() + ")", nil
		}
		settings := parseSCUtil(out)
		if settings.pac {
			// Go has no PAC engine. Degrade gracefully instead of guessing:
			// report it in the state string and use env/direct.
			state := "system: PAC enabled (unsupported); env/direct fallback"
			if settings.pacURL != "" {
				state += " " + settings.pacURL
			}
			tr.Proxy = envProxyFunc()
			return tr, state, nil
		}
		if !settings.anyEnabled() {
			tr.Proxy = envProxyFunc()
			return tr, "direct", nil
		}
		sysProxy := settings.proxyFunc()
		tr.Proxy = func(req *http.Request) (*url.URL, error) {
			if u, handled, err := resolveEnvProxy(req); handled || err != nil {
				return u, err
			}
			return sysProxy(req)
		}
		return tr, "system: " + settings.describe(), nil
	}
}

// DescribeProxy renders the route one request would take. It is used by the
// diagnostics panel and tests; a nil proxy or a bypassed host is "direct".
func DescribeProxy(req *http.Request, proxy func(*http.Request) (*url.URL, error)) string {
	if req == nil || req.URL == nil || proxy == nil {
		return "direct"
	}
	u, err := proxy(req)
	if err != nil {
		return "proxy error: " + err.Error()
	}
	if u == nil {
		return "direct"
	}
	return req.URL.Scheme + "://" + req.URL.Host + " → " + u.Redacted()
}
