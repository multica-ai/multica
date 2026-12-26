package httptransport

import (
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/http/httpproxy"
)

// System proxy support.
//
// Go's net/http only consults the HTTP_PROXY / HTTPS_PROXY / NO_PROXY
// environment variables. On macOS and Windows, desktop users configure a
// proxy (for example a desktop proxy client's "system proxy" toggle) through
// the OS, and those settings are invisible to Go binaries. The multica
// CLI/daemon then dials and resolves directly, which fails when the proxy is
// required to reach the server.
//
// Proxy is an http.Transport.Proxy / websocket.Dialer.Proxy compatible
// function that keeps the standard environment-variable behavior first
// (explicit env always wins), and otherwise reads the OS system proxy on
// macOS (scutil --proxy) and Windows (WinINet registry settings).
//
// It also:
//   - always bypasses loopback/local addresses so daemon-local API calls and
//     the OAuth browser callback never go through a proxy;
//   - honors the OS exception/bypass lists plus NO_PROXY;
//   - caches the system proxy snapshot briefly so toggling the proxy in the
//     desktop client is picked up without restarting the daemon;
//   - supports MULTICA_SYSTEM_PROXY=0/false/off as an escape hatch.

const SystemProxyEnv = "MULTICA_SYSTEM_PROXY"

const defaultSystemProxyTTL = 15 * time.Second

// systemProxyConfig is the OS-provided proxy snapshot. Proxy values are
// scheme-qualified URLs (http://host:port or socks5://host:port); Exceptions
// holds the raw OS bypass entries.
type systemProxyConfig struct {
	HTTPProxy  string
	HTTPSProxy string
	SOCKSProxy string
	Exceptions []string
}

func (c systemProxyConfig) empty() bool {
	return c.HTTPProxy == "" && c.HTTPSProxy == "" && c.SOCKSProxy == ""
}

// systemProxyResolver is the cached, parsed form of a systemProxyConfig.
type systemProxyResolver struct {
	proxyFunc   func(*url.URL) (*url.URL, error)
	bypassLocal bool
}

type cachedSystemProxy struct {
	loadedAt time.Time
	resolver systemProxyResolver
}

var (
	systemProxyMu     sync.Mutex
	systemProxyCache  *cachedSystemProxy
	systemProxyTTL    = defaultSystemProxyTTL
	systemProxyNow    = time.Now
	loadSystemProxyFn = loadSystemProxy
)

// Proxy returns the proxy URL for req, preferring explicit environment
// variables and falling back to the macOS/Windows system proxy settings.
// A nil URL means "connect directly".
func Proxy(req *http.Request) (*url.URL, error) {
	if req == nil || req.URL == nil {
		return nil, nil
	}
	host := req.URL.Hostname()
	if isLoopbackHost(host) {
		return nil, nil
	}
	lookupURL := proxyLookupURL(req.URL)

	// Explicit proxy environment variables always win, matching Go's
	// standard behavior (plus ALL_PROXY, which httpproxy does not read).
	env := httpproxy.FromEnvironment()
	if env.HTTPProxy == "" && env.HTTPSProxy == "" {
		if all := envFirst("all_proxy", "ALL_PROXY"); all != "" {
			env.HTTPProxy = all
			env.HTTPSProxy = all
		}
	}
	if env.HTTPProxy != "" || env.HTTPSProxy != "" {
		return env.ProxyFunc()(lookupURL)
	}

	if !systemProxyEnabled() {
		return nil, nil
	}
	resolver := currentSystemProxyResolver()
	if resolver.bypassLocal && isLocalHostname(host) {
		return nil, nil
	}
	if resolver.proxyFunc == nil {
		return nil, nil
	}
	return resolver.proxyFunc(lookupURL)
}

// InstallDefaultProxy points http.DefaultTransport at Proxy so code paths
// that build plain http.Client values (including the daemon's local probes
// and ancillary clients) also honor the system proxy.
func InstallDefaultProxy() {
	if transport, ok := http.DefaultTransport.(*http.Transport); ok {
		transport.Proxy = Proxy
	}
}

func systemProxyEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(SystemProxyEnv))) {
	case "0", "false", "off", "no", "disabled":
		return false
	default:
		return true
	}
}

func currentSystemProxyResolver() systemProxyResolver {
	systemProxyMu.Lock()
	defer systemProxyMu.Unlock()

	now := systemProxyNow()
	if systemProxyCache != nil && now.Sub(systemProxyCache.loadedAt) < systemProxyTTL {
		return systemProxyCache.resolver
	}
	cfg, err := loadSystemProxyFn()
	if err != nil {
		cfg = systemProxyConfig{}
	}
	resolver := buildSystemProxyResolver(cfg)
	systemProxyCache = &cachedSystemProxy{loadedAt: now, resolver: resolver}
	return resolver
}

func buildSystemProxyResolver(cfg systemProxyConfig) systemProxyResolver {
	exceptions, bypassLocal := normalizeProxyExceptions(cfg.Exceptions)
	// A no_proxy in the environment must keep working even when the proxy
	// itself comes from the OS rather than from HTTP_PROXY/HTTPS_PROXY.
	if envNoProxy := envFirst("no_proxy", "NO_PROXY"); envNoProxy != "" {
		if exceptions == "" {
			exceptions = envNoProxy
		} else {
			exceptions = exceptions + "," + envNoProxy
		}
	}

	httpProxy := cfg.HTTPProxy
	httpsProxy := cfg.HTTPSProxy
	// SOCKS-only configurations still serve HTTP and HTTPS requests.
	if httpProxy == "" && cfg.SOCKSProxy != "" {
		httpProxy = cfg.SOCKSProxy
	}
	if httpsProxy == "" && cfg.SOCKSProxy != "" {
		httpsProxy = cfg.SOCKSProxy
	}
	if httpProxy == "" && httpsProxy == "" {
		return systemProxyResolver{bypassLocal: bypassLocal}
	}

	parsed := (&httpproxy.Config{
		HTTPProxy:  httpProxy,
		HTTPSProxy: httpsProxy,
		NoProxy:    exceptions,
	}).ProxyFunc()
	return systemProxyResolver{proxyFunc: parsed, bypassLocal: bypassLocal}
}

// proxyLookupURL maps WebSocket schemes to their HTTP equivalents so the same
// resolver serves gorilla/websocket's dialer (which may pass either form).
func proxyLookupURL(u *url.URL) *url.URL {
	switch u.Scheme {
	case "ws":
		copy := *u
		copy.Scheme = "http"
		return &copy
	case "wss":
		copy := *u
		copy.Scheme = "https"
		return &copy
	default:
		return u
	}
}

func envFirst(names ...string) string {
	for _, name := range names {
		if v := os.Getenv(name); v != "" {
			return v
		}
	}
	return ""
}

func isLoopbackHost(host string) bool {
	host = strings.TrimSuffix(strings.TrimSpace(host), ".")
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

// isLocalHostname mirrors WinINet's <local> bypass entry: a single-label
// hostname such as "intranet" with no dot. IP literals are not hostnames.
func isLocalHostname(host string) bool {
	host = strings.TrimSuffix(strings.TrimSpace(host), ".")
	if host == "" {
		return false
	}
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
		return false
	}
	return !strings.Contains(host, ".")
}

// normalizeProxyExceptions turns OS bypass entries into the comma-separated
// form understood by httpproxy.Config.NoProxy. It reports whether a <local>
// entry (Windows) was present so single-label hosts can be bypassed too.
func normalizeProxyExceptions(entries []string) (noProxy string, bypassLocal bool) {
	var parts []string
	seen := make(map[string]struct{})
	add := func(raw string) {
		e := strings.ToLower(strings.TrimSpace(raw))
		if e == "" {
			return
		}
		if e == "<local>" {
			bypassLocal = true
			return
		}
		// WinINet / macOS lists often use "*.example.com"; x/net uses the
		// leading-dot form ".example.com" for subdomain wildcards.
		if strings.HasPrefix(e, "*.") {
			e = e[1:]
		}
		if _, ok := seen[e]; ok {
			return
		}
		seen[e] = struct{}{}
		parts = append(parts, e)
	}
	for _, entry := range entries {
		for _, piece := range strings.FieldsFunc(entry, func(r rune) bool {
			return r == ',' || r == ';' || r == '\n' || r == '\r'
		}) {
			add(piece)
		}
	}
	return strings.Join(parts, ","), bypassLocal
}

// --- macOS / Windows parsing helpers (platform-independent for tests) ---

// parseScutilProxyOutput parses `scutil --proxy` output, for example:
//
//	<dictionary> {
//	  ExceptionsList : <array> {
//	    0 : 127.0.0.1
//	    1 : *.local
//	  }
//	  HTTPEnable : 1
//	  HTTPPort : 7897
//	  HTTPProxy : 127.0.0.1
//	  HTTPSEnable : 1
//	  HTTPSPort : 7897
//	  HTTPSProxy : 127.0.0.1
//	  ProxyAutoConfigEnable : 0
//	  SOCKSEnable : 1
//	  SOCKSPort : 7897
//	  SOCKSProxy : 127.0.0.1
//	}
func parseScutilProxyOutput(output []byte) (systemProxyConfig, error) {
	values := make(map[string]string)
	var exceptions []string
	inExceptions := false

	for _, rawLine := range strings.Split(string(output), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if inExceptions {
			if line == "}" || line == "}," {
				inExceptions = false
				continue
			}
			if _, rest, ok := cutEntry(line); ok {
				if rest != "" {
					exceptions = append(exceptions, rest)
				}
			}
			continue
		}
		if strings.HasPrefix(line, "ExceptionsList") && strings.Contains(line, "<array>") {
			inExceptions = true
			continue
		}
		key, value, ok := cutEntry(line)
		if !ok {
			continue
		}
		values[key] = value
	}

	cfg := systemProxyConfig{Exceptions: exceptions}
	if values["HTTPEnable"] == "1" {
		if addr := joinHostPort(values["HTTPProxy"], values["HTTPPort"]); addr != "" {
			cfg.HTTPProxy = "http://" + addr
		}
	}
	if values["HTTPSEnable"] == "1" {
		if addr := joinHostPort(values["HTTPSProxy"], values["HTTPSPort"]); addr != "" {
			// The HTTPS proxy endpoint itself is normally a plain HTTP
			// CONNECT proxy; only the tunnelled traffic is TLS.
			cfg.HTTPSProxy = "http://" + addr
		}
	}
	if values["SOCKSEnable"] == "1" {
		if addr := joinHostPort(values["SOCKSProxy"], values["SOCKSPort"]); addr != "" {
			cfg.SOCKSProxy = "socks5://" + addr
		}
	}
	return cfg, nil
}

// cutEntry splits a "key : value" (or "index : value") line. The key never
// contains a colon, so splitting on the first colon is safe for IPv6 values.
func cutEntry(line string) (key, value string, ok bool) {
	idx := strings.Index(line, ":")
	if idx < 0 {
		return "", "", false
	}
	key = strings.TrimSpace(line[:idx])
	value = strings.TrimSpace(line[idx+1:])
	if key == "" {
		return "", "", false
	}
	return key, value, true
}

func joinHostPort(host, port string) string {
	host = strings.TrimSpace(host)
	port = strings.TrimSpace(strings.TrimSuffix(port, ","))
	if host == "" {
		return ""
	}
	if port == "" {
		return host
	}
	if _, _, err := net.SplitHostPort(host); err == nil {
		return host
	}
	return net.JoinHostPort(host, port)
}

// parseWindowsProxySettings interprets the WinINet Internet Settings values
// ProxyEnable, ProxyServer and ProxyOverride.
//
// ProxyServer is either a bare "host:port" (used for all protocols) or a
// per-protocol list such as:
//
//	http=127.0.0.1:7897;https=127.0.0.1:7897;socks=127.0.0.1:7897
func parseWindowsProxySettings(enabled bool, server, override string) (systemProxyConfig, error) {
	if !enabled {
		return systemProxyConfig{}, nil
	}
	server = strings.TrimSpace(server)
	if server == "" {
		return systemProxyConfig{}, nil
	}

	var httpProxy, httpsProxy, socksProxy string
	keyed := false
	for _, part := range strings.Split(server, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		key, value, hasKey := strings.Cut(part, "=")
		switch {
		case hasKey && isWindowsProxyKey(key):
			keyed = true
			value = strings.TrimSpace(value)
			switch strings.ToLower(strings.TrimSpace(key)) {
			case "http":
				httpProxy = normalizeProxyValue("http", value)
			case "https":
				httpsProxy = normalizeProxyValue("http", value)
			case "socks":
				socksProxy = normalizeProxyValue("socks5", value)
			}
		case !keyed && httpProxy == "" && httpsProxy == "" && socksProxy == "":
			// Bare "host:port" applies to every protocol.
			normalized := normalizeProxyValue("http", part)
			httpProxy = normalized
			httpsProxy = normalized
		}
	}

	// Some configurations specify only http=; HTTPS requests should still
	// use that proxy rather than silently bypassing it.
	if httpsProxy == "" && httpProxy != "" {
		httpsProxy = httpProxy
	}

	var exceptions []string
	if override != "" {
		for _, entry := range strings.Split(override, ";") {
			if entry = strings.TrimSpace(entry); entry != "" {
				exceptions = append(exceptions, entry)
			}
		}
	}
	return systemProxyConfig{
		HTTPProxy:  httpProxy,
		HTTPSProxy: httpsProxy,
		SOCKSProxy: socksProxy,
		Exceptions: exceptions,
	}, nil
}

func isWindowsProxyKey(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "http", "https", "socks":
		return true
	default:
		return false
	}
}

func normalizeProxyValue(defaultScheme, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.Contains(raw, "://") {
		return raw
	}
	return defaultScheme + "://" + raw
}

// resetSystemProxyCacheForTest clears the cached OS proxy snapshot.
func resetSystemProxyCacheForTest() {
	systemProxyMu.Lock()
	systemProxyCache = nil
	systemProxyMu.Unlock()
}
