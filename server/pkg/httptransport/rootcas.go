package httptransport

import (
	"crypto/tls"
	"crypto/x509"
	"log/slog"
	"net/http"
	"os"
	"runtime"
	"sync"
)

// Extra trust roots for clients that talk to the Multica API.
//
// Go verifies TLS against the platform trust store on Windows and macOS and
// never reads SSL_CERT_FILE there. Tools that put a TLS-intercepting proxy in
// front of their child processes (Antigravity CLI injects HTTPS_PROXY plus a
// per-session CA in SSL_CERT_FILE) therefore break the multica CLI while
// curl, git, Python and Node keep working (GH #4441). Importing the CA into
// the OS store does not help either: it changes every session.
//
// The pool below starts from the system roots and appends:
//   - MULTICA_CA_BUNDLE, on every platform — the explicit opt-in.
//   - SSL_CERT_FILE, only where Go ignores it (windows, darwin). On other
//     Unix systems Go already loads it as the system roots, so behavior there
//     is unchanged.
//
// Appending to SystemCertPool keeps system trust on Windows and macOS: since
// Go 1.18 the platform verifier runs first and the added roots are consulted
// in addition. Full verification (chain, hostname, EKU) stays on; there is
// deliberately no way to skip it.

// CABundleEnv names the PEM bundle of extra trust roots. The daemon forwards
// it into task environments so the CLI an agent runs trusts the same roots.
const CABundleEnv = "MULTICA_CA_BUNDLE"

// rootCASources carries the inputs of buildRootCAs so tests can drive it
// without touching the process environment or the real trust store.
type rootCASources struct {
	goos       string
	getenv     func(string) string
	readFile   func(string) ([]byte, error)
	systemPool func() (*x509.CertPool, error)
}

// buildRootCAs returns the system pool extended with the configured bundles,
// or nil when no extra certificate was added — nil leaves crypto/tls on its
// default roots, so an unconfigured client behaves exactly as before. A
// missing or unparsable bundle is reported in warnings and skipped rather
// than failing the client.
func buildRootCAs(src rootCASources) (*x509.CertPool, []string) {
	type bundle struct{ env, path string }
	var bundles []bundle
	if p := src.getenv(CABundleEnv); p != "" {
		bundles = append(bundles, bundle{CABundleEnv, p})
	}
	if src.goos == "windows" || src.goos == "darwin" {
		if p := src.getenv("SSL_CERT_FILE"); p != "" {
			bundles = append(bundles, bundle{"SSL_CERT_FILE", p})
		}
	}
	if len(bundles) == 0 {
		return nil, nil
	}

	var warnings []string
	pool, err := src.systemPool()
	if err != nil || pool == nil {
		// A fresh pool would replace system trust instead of extending it,
		// which breaks every endpoint the bundle does not cover. Keep the
		// default roots instead.
		msg := "cannot load system certificate pool"
		if err != nil {
			msg += ": " + err.Error()
		}
		return nil, []string{msg + "; ignoring extra CA bundles and using system roots"}
	}

	added := false
	for _, b := range bundles {
		data, err := src.readFile(b.path)
		if err != nil {
			warnings = append(warnings, b.env+": cannot read CA bundle "+b.path+": "+err.Error()+"; skipping it")
			continue
		}
		if !pool.AppendCertsFromPEM(data) {
			warnings = append(warnings, b.env+": no PEM certificates found in "+b.path+"; skipping it")
			continue
		}
		added = true
	}
	if !added {
		return nil, append(warnings, "no extra CA bundle loaded; using system roots")
	}
	return pool, warnings
}

var loadRootCAs = sync.OnceValue(func() *x509.CertPool {
	pool, warnings := buildRootCAs(rootCASources{
		goos:       runtime.GOOS,
		getenv:     os.Getenv,
		readFile:   os.ReadFile,
		systemPool: x509.SystemCertPool,
	})
	for _, w := range warnings {
		slog.Warn("tls: " + w)
	}
	return pool
})

// RootCAs returns the trust roots API clients should verify against, or nil
// when no extra CA bundle is configured (use the default roots). The
// environment is read once per process.
func RootCAs() *x509.CertPool { return loadRootCAs() }

// TLSClientConfig returns a client TLS config carrying RootCAs, or nil when
// no extra CA bundle is configured, so it can be assigned directly to
// http.Transport.TLSClientConfig or websocket.Dialer.TLSClientConfig.
func TLSClientConfig() *tls.Config {
	pool := RootCAs()
	if pool == nil {
		return nil
	}
	return &tls.Config{RootCAs: pool}
}

// ApplyRootCAs installs RootCAs on t, keeping any TLS settings it already
// has. It is a no-op when no extra CA bundle is configured.
func ApplyRootCAs(t *http.Transport) { applyRootCAs(t, RootCAs()) }

func applyRootCAs(t *http.Transport, pool *x509.CertPool) {
	if pool == nil {
		return
	}
	if t.TLSClientConfig == nil {
		t.TLSClientConfig = &tls.Config{}
	} else {
		t.TLSClientConfig = t.TLSClientConfig.Clone()
	}
	t.TLSClientConfig.RootCAs = pool
}
