package httptransport

import (
	"errors"
	"net/http"
	"testing"
	"time"
)

func clearProxyEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"HTTP_PROXY", "http_proxy",
		"HTTPS_PROXY", "https_proxy",
		"ALL_PROXY", "all_proxy",
		"NO_PROXY", "no_proxy",
		SystemProxyEnv,
	} {
		t.Setenv(key, "")
	}
}

func stubSystemProxy(t *testing.T, fn func() (systemProxyConfig, error)) {
	t.Helper()
	origLoader := loadSystemProxyFn
	origNow := systemProxyNow
	origTTL := systemProxyTTL
	loadSystemProxyFn = fn
	systemProxyNow = time.Now
	systemProxyTTL = defaultSystemProxyTTL
	resetSystemProxyCacheForTest()
	t.Cleanup(func() {
		loadSystemProxyFn = origLoader
		systemProxyNow = origNow
		systemProxyTTL = origTTL
		resetSystemProxyCacheForTest()
	})
}

func requestFor(t *testing.T, raw string) *http.Request {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, raw, nil)
	if err != nil {
		t.Fatalf("new request %q: %v", raw, err)
	}
	return req
}

func mustProxy(t *testing.T, req *http.Request, want string) {
	t.Helper()
	got, err := Proxy(req)
	if err != nil {
		t.Fatalf("Proxy(%s) error: %v", req.URL, err)
	}
	if want == "" {
		if got != nil {
			t.Fatalf("Proxy(%s) = %s, want direct (nil)", req.URL, got)
		}
		return
	}
	if got == nil {
		t.Fatalf("Proxy(%s) = nil, want %s", req.URL, want)
	}
	if got.String() != want {
		t.Fatalf("Proxy(%s) = %s, want %s", req.URL, got, want)
	}
}

func TestParseScutilProxyOutput(t *testing.T) {
	sample := []byte(`<dictionary> {
  ExceptionsList : <array> {
    0 : 127.0.0.1
    1 : 192.168.0.0/16
    2 : localhost
    3 : *.local
    4 : <local>
  }
  FTPPassive : 1
  HTTPEnable : 1
  HTTPPort : 7897
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSPort : 7897
  HTTPSProxy : 127.0.0.1
  ProxyAutoConfigEnable : 0
  SOCKSEnable : 1
  SOCKSPort : 7897
  SOCKSProxy : 127.0.0.1
}
`)
	cfg, err := parseScutilProxyOutput(sample)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if cfg.HTTPProxy != "http://127.0.0.1:7897" {
		t.Errorf("HTTPProxy = %q", cfg.HTTPProxy)
	}
	if cfg.HTTPSProxy != "http://127.0.0.1:7897" {
		t.Errorf("HTTPSProxy = %q", cfg.HTTPSProxy)
	}
	if cfg.SOCKSProxy != "socks5://127.0.0.1:7897" {
		t.Errorf("SOCKSProxy = %q", cfg.SOCKSProxy)
	}
	if len(cfg.Exceptions) != 5 || cfg.Exceptions[3] != "*.local" || cfg.Exceptions[4] != "<local>" {
		t.Errorf("Exceptions = %#v", cfg.Exceptions)
	}

	t.Run("ipv6 host", func(t *testing.T) {
		cfg, err := parseScutilProxyOutput([]byte(`<dictionary> {
  HTTPEnable : 1
  HTTPPort : 7897
  HTTPProxy : ::1
}`))
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if cfg.HTTPProxy != "http://[::1]:7897" {
			t.Errorf("HTTPProxy = %q", cfg.HTTPProxy)
		}
		if cfg.HTTPSProxy != "" || cfg.SOCKSProxy != "" {
			t.Errorf("unexpected proxies: %+v", cfg)
		}
	})

	t.Run("disabled", func(t *testing.T) {
		cfg, err := parseScutilProxyOutput([]byte(`<dictionary> {
  HTTPEnable : 0
  HTTPPort : 7897
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 0
  SOCKSEnable : 0
}`))
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if !cfg.empty() {
			t.Errorf("expected empty config, got %+v", cfg)
		}
	})

	t.Run("pac only", func(t *testing.T) {
		cfg, err := parseScutilProxyOutput([]byte(`<dictionary> {
  ProxyAutoConfigEnable : 1
  ProxyAutoConfigURLString : http://127.0.0.1:7890/pac
}`))
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if !cfg.empty() {
			t.Errorf("expected empty config, got %+v", cfg)
		}
	})
}

func TestParseWindowsProxySettings(t *testing.T) {
	t.Run("bare host:port", func(t *testing.T) {
		cfg, err := parseWindowsProxySettings(true, "127.0.0.1:7897", "localhost;*.corp.example;<local>;172.16.0.0/12")
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if cfg.HTTPProxy != "http://127.0.0.1:7897" || cfg.HTTPSProxy != "http://127.0.0.1:7897" {
			t.Errorf("proxies = %+v", cfg)
		}
		if cfg.SOCKSProxy != "" {
			t.Errorf("SOCKSProxy = %q", cfg.SOCKSProxy)
		}
		if len(cfg.Exceptions) != 4 || cfg.Exceptions[2] != "<local>" {
			t.Errorf("Exceptions = %#v", cfg.Exceptions)
		}
	})

	t.Run("per protocol", func(t *testing.T) {
		cfg, err := parseWindowsProxySettings(true, "http=127.0.0.1:7897;https=127.0.0.2:7898;socks=127.0.0.3:7899", "")
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if cfg.HTTPProxy != "http://127.0.0.1:7897" ||
			cfg.HTTPSProxy != "http://127.0.0.2:7898" ||
			cfg.SOCKSProxy != "socks5://127.0.0.3:7899" {
			t.Errorf("proxies = %+v", cfg)
		}
	})

	t.Run("scheme prefixed", func(t *testing.T) {
		cfg, err := parseWindowsProxySettings(true, "http://127.0.0.1:7897", "")
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if cfg.HTTPProxy != "http://127.0.0.1:7897" || cfg.HTTPSProxy != "http://127.0.0.1:7897" {
			t.Errorf("proxies = %+v", cfg)
		}
	})

	t.Run("disabled", func(t *testing.T) {
		cfg, err := parseWindowsProxySettings(false, "127.0.0.1:7897", "")
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if !cfg.empty() {
			t.Errorf("expected empty config, got %+v", cfg)
		}
	})
}

func TestProxyEnvTakesPrecedence(t *testing.T) {
	clearProxyEnv(t)
	stubSystemProxy(t, func() (systemProxyConfig, error) {
		return systemProxyConfig{HTTPProxy: "http://127.0.0.1:18081", HTTPSProxy: "http://127.0.0.1:18081"}, nil
	})
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:18080")
	mustProxy(t, requestFor(t, "http://api.example.com/api/me"), "http://127.0.0.1:18080")
}

func TestProxyAllProxyEnv(t *testing.T) {
	clearProxyEnv(t)
	stubSystemProxy(t, func() (systemProxyConfig, error) {
		return systemProxyConfig{HTTPProxy: "http://127.0.0.1:18081", HTTPSProxy: "http://127.0.0.1:18081"}, nil
	})
	t.Setenv("ALL_PROXY", "socks5://127.0.0.1:18082")
	mustProxy(t, requestFor(t, "http://api.example.com/api/me"), "socks5://127.0.0.1:18082")
	mustProxy(t, requestFor(t, "https://example.com"), "socks5://127.0.0.1:18082")
}

func TestProxyUsesSystemSettings(t *testing.T) {
	clearProxyEnv(t)
	stubSystemProxy(t, func() (systemProxyConfig, error) {
		return systemProxyConfig{
			HTTPProxy:  "http://127.0.0.1:7897",
			HTTPSProxy: "http://127.0.0.1:7897",
			Exceptions: []string{
				"127.0.0.1", "192.168.0.0/16", "10.0.0.0/8", "172.16.0.0/12",
				"localhost", "*.local", "*.crashlytics.com", "<local>",
			},
		}, nil
	})

	mustProxy(t, requestFor(t, "http://api.example.com/api/me"), "http://127.0.0.1:7897")
	mustProxy(t, requestFor(t, "https://example.com/"), "http://127.0.0.1:7897")
	mustProxy(t, requestFor(t, "ws://api.example.com/ws"), "http://127.0.0.1:7897")
	mustProxy(t, requestFor(t, "wss://api.example.com/ws"), "http://127.0.0.1:7897")

	// Always bypass loopback and local addresses.
	mustProxy(t, requestFor(t, "http://127.0.0.1:8080/health"), "")
	mustProxy(t, requestFor(t, "http://localhost:3000/"), "")
	mustProxy(t, requestFor(t, "http://[::1]:3000/"), "")

	// OS exception list.
	mustProxy(t, requestFor(t, "http://10.1.2.3/"), "")
	mustProxy(t, requestFor(t, "http://foo.local/"), "")
	mustProxy(t, requestFor(t, "http://foo.crashlytics.com/"), "")
	mustProxy(t, requestFor(t, "http://intranet/"), "")
}

func TestProxySystemDisabled(t *testing.T) {
	clearProxyEnv(t)
	stubSystemProxy(t, func() (systemProxyConfig, error) {
		return systemProxyConfig{HTTPProxy: "http://127.0.0.1:7897", HTTPSProxy: "http://127.0.0.1:7897"}, nil
	})
	t.Setenv(SystemProxyEnv, "0")
	mustProxy(t, requestFor(t, "http://api.example.com/api/me"), "")
}

func TestProxyNoProxyWithSystemProxy(t *testing.T) {
	clearProxyEnv(t)
	stubSystemProxy(t, func() (systemProxyConfig, error) {
		return systemProxyConfig{HTTPProxy: "http://127.0.0.1:7897", HTTPSProxy: "http://127.0.0.1:7897"}, nil
	})
	t.Setenv("NO_PROXY", "api.example.com,.internal.example")
	mustProxy(t, requestFor(t, "http://api.example.com/"), "")
	mustProxy(t, requestFor(t, "http://api.internal.example/"), "")
	mustProxy(t, requestFor(t, "http://example.com/"), "http://127.0.0.1:7897")
}

func TestProxySocksFallback(t *testing.T) {
	clearProxyEnv(t)
	stubSystemProxy(t, func() (systemProxyConfig, error) {
		return systemProxyConfig{SOCKSProxy: "socks5://127.0.0.1:7897"}, nil
	})
	mustProxy(t, requestFor(t, "http://api.example.com/"), "socks5://127.0.0.1:7897")
	mustProxy(t, requestFor(t, "https://example.com/"), "socks5://127.0.0.1:7897")
}

func TestProxyCacheTTL(t *testing.T) {
	clearProxyEnv(t)
	now := time.Unix(1700000000, 0)
	loads := 0
	stubSystemProxy(t, func() (systemProxyConfig, error) {
		loads++
		return systemProxyConfig{HTTPProxy: "http://127.0.0.1:7897", HTTPSProxy: "http://127.0.0.1:7897"}, nil
	})
	systemProxyNow = func() time.Time { return now }
	systemProxyTTL = 15 * time.Second

	req := requestFor(t, "http://api.example.com/")
	mustProxy(t, req, "http://127.0.0.1:7897")
	now = now.Add(10 * time.Second)
	mustProxy(t, req, "http://127.0.0.1:7897")
	if loads != 1 {
		t.Fatalf("loads within TTL = %d, want 1", loads)
	}
	now = now.Add(10 * time.Second)
	mustProxy(t, req, "http://127.0.0.1:7897")
	if loads != 2 {
		t.Fatalf("loads after TTL = %d, want 2", loads)
	}
}

func TestProxyIgnoresLoaderErrors(t *testing.T) {
	clearProxyEnv(t)
	stubSystemProxy(t, func() (systemProxyConfig, error) {
		return systemProxyConfig{}, errTest
	})
	mustProxy(t, requestFor(t, "http://api.example.com/"), "")
}

var errTest = errors.New("system proxy unavailable")
