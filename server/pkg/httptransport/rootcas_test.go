package httptransport

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeServerCA writes srv's self-signed certificate as a PEM bundle, the way
// a TLS-intercepting proxy publishes its CA through SSL_CERT_FILE.
func writeServerCA(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "proxy_cert.pem")
	data := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func sources(goos string, env map[string]string) rootCASources {
	return rootCASources{
		goos:       goos,
		getenv:     func(k string) string { return env[k] },
		readFile:   os.ReadFile,
		systemPool: x509.SystemCertPool,
	}
}

func get(t *testing.T, pool *x509.CertPool, url string) error {
	t.Helper()
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}
	defer tr.CloseIdleConnections()
	resp, err := (&http.Client{Transport: tr}).Get(url)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

func TestBuildRootCAsTrustsConfiguredBundle(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	bundle := writeServerCA(t, srv)

	// Without the bundle the system roots reject the server, which is the
	// failure users hit behind the Antigravity proxy.
	if err := get(t, nil, srv.URL); err == nil {
		t.Fatal("expected certificate error without an extra CA bundle")
	}

	cases := []struct {
		name string
		goos string
		env  map[string]string
	}{
		{"MULTICA_CA_BUNDLE on linux", "linux", map[string]string{caBundleEnv: bundle}},
		{"MULTICA_CA_BUNDLE on windows", "windows", map[string]string{caBundleEnv: bundle}},
		{"SSL_CERT_FILE on windows", "windows", map[string]string{"SSL_CERT_FILE": bundle}},
		{"SSL_CERT_FILE on darwin", "darwin", map[string]string{"SSL_CERT_FILE": bundle}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pool, warnings := buildRootCAs(sources(tc.goos, tc.env))
			if pool == nil {
				t.Fatalf("pool = nil, warnings = %v", warnings)
			}
			if len(warnings) != 0 {
				t.Fatalf("unexpected warnings: %v", warnings)
			}
			if err := get(t, pool, srv.URL); err != nil {
				t.Fatalf("request with extended pool failed: %v", err)
			}
		})
	}
}

func TestBuildRootCAsLeavesDefaultsWhenUnconfigured(t *testing.T) {
	cases := []struct {
		name string
		goos string
		env  map[string]string
	}{
		{"nothing set", "windows", nil},
		// Go reads SSL_CERT_FILE itself on linux, so it must not be added twice
		// or change behavior there.
		{"SSL_CERT_FILE on linux", "linux", map[string]string{"SSL_CERT_FILE": "/does/not/matter.pem"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := sources(tc.goos, tc.env)
			src.systemPool = func() (*x509.CertPool, error) {
				t.Fatal("system pool must not be loaded when no bundle is configured")
				return nil, nil
			}
			pool, warnings := buildRootCAs(src)
			if pool != nil || len(warnings) != 0 {
				t.Fatalf("got pool=%v warnings=%v, want nil, none", pool, warnings)
			}
		})
	}
}

func TestBuildRootCAsWarnsAndFallsBack(t *testing.T) {
	dir := t.TempDir()
	garbage := filepath.Join(dir, "garbage.pem")
	if err := os.WriteFile(garbage, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing.pem")

	cases := []struct {
		name    string
		env     map[string]string
		wantSub []string
	}{
		{"missing file", map[string]string{caBundleEnv: missing}, []string{caBundleEnv, "cannot read"}},
		{"bad PEM", map[string]string{"SSL_CERT_FILE": garbage}, []string{"SSL_CERT_FILE", "no PEM certificates"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pool, warnings := buildRootCAs(sources("windows", tc.env))
			if pool != nil {
				t.Fatal("pool should be nil so the client keeps default roots")
			}
			if len(warnings) != 1 {
				t.Fatalf("warnings = %v, want exactly one", warnings)
			}
			for _, sub := range tc.wantSub {
				if !strings.Contains(warnings[0], sub) {
					t.Fatalf("warning %q missing %q", warnings[0], sub)
				}
			}
		})
	}
}

func TestBuildRootCAsKeepsValidBundleWhenAnotherFails(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	bundle := writeServerCA(t, srv)

	pool, warnings := buildRootCAs(sources("windows", map[string]string{
		caBundleEnv:     filepath.Join(t.TempDir(), "missing.pem"),
		"SSL_CERT_FILE": bundle,
	}))
	if pool == nil {
		t.Fatal("valid SSL_CERT_FILE should still be applied")
	}
	if len(warnings) != 1 {
		t.Fatalf("warnings = %v, want one for the missing bundle", warnings)
	}
	if err := get(t, pool, srv.URL); err != nil {
		t.Fatalf("request failed: %v", err)
	}
}

func TestBuildRootCAsSystemPoolError(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()

	src := sources("windows", map[string]string{caBundleEnv: writeServerCA(t, srv)})
	src.systemPool = func() (*x509.CertPool, error) { return nil, errors.New("boom") }
	pool, warnings := buildRootCAs(src)
	if pool != nil {
		t.Fatal("must not replace system trust with a bundle-only pool")
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "boom") {
		t.Fatalf("warnings = %v", warnings)
	}
}

func TestApplyRootCAsKeepsExistingTLSSettings(t *testing.T) {
	// RootCAs is process-cached; this only checks the unconfigured path in
	// the test environment, which must leave the transport untouched.
	if RootCAs() != nil {
		t.Skip("extra CA bundle configured in the test environment")
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	tr := &http.Transport{TLSClientConfig: cfg}
	ApplyRootCAs(tr)
	if tr.TLSClientConfig != cfg {
		t.Fatal("ApplyRootCAs must be a no-op without an extra bundle")
	}
	if TLSClientConfig() != nil {
		t.Fatal("TLSClientConfig must be nil without an extra bundle")
	}
}
