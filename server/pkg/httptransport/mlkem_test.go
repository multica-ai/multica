package httptransport

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"
)

func TestGODEBUGWithMLKEMDisabled(t *testing.T) {
	cases := []struct {
		in, want string
		changed  bool
	}{
		{"", "tlsmlkem=0", true},
		{"  ", "tlsmlkem=0", true},
		{"http2client=0", "http2client=0,tlsmlkem=0", true},
		// An explicit tlsmlkem in the environment wins, in either direction.
		{"tlsmlkem=1", "tlsmlkem=1", false},
		{"http2client=0, tlsmlkem=0", "http2client=0, tlsmlkem=0", false},
		// A key that merely contains the name is a different setting.
		{"xtlsmlkem=1", "xtlsmlkem=1,tlsmlkem=0", true},
	}
	for _, c := range cases {
		got, changed := godebugWithMLKEMDisabled(c.in)
		if got != c.want || changed != c.changed {
			t.Errorf("godebugWithMLKEMDisabled(%q) = %q, %v; want %q, %v", c.in, got, changed, c.want, c.changed)
		}
	}
}

// TestDisableMLKEMDropsKeyShare proves the in-process switch reaches
// crypto/tls: a handshake after DisableMLKEM offers no ML-KEM group. It also
// guards against a Go release dropping the tlsmlkem setting, which would turn
// disable_tls_mlkem into a silent no-op.
func TestDisableMLKEMDropsKeyShare(t *testing.T) {
	var offered []tls.CurveID
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.TLS = &tls.Config{GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		offered = slices.Clone(hello.SupportedCurves)
		return nil, nil
	}}
	srv.StartTLS()
	defer srv.Close()

	handshake := func() {
		t.Helper()
		client := srv.Client()
		client.Transport.(*http.Transport).DisableKeepAlives = true
		resp, err := client.Get(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}

	t.Setenv("GODEBUG", "")
	handshake()
	if !slices.Contains(offered, tls.X25519MLKEM768) {
		t.Fatalf("default ClientHello offered %v, want X25519MLKEM768 (test no longer exercises the switch)", offered)
	}

	DisableMLKEM()
	handshake()
	for _, id := range offered {
		if id == tls.X25519MLKEM768 || id == tls.SecP256r1MLKEM768 || id == tls.SecP384r1MLKEM1024 {
			t.Fatalf("ClientHello after DisableMLKEM still offered %v", offered)
		}
	}
}

func TestEnvWithoutInjectedMLKEM(t *testing.T) {
	t.Cleanup(func() { inheritedGODEBUG = nil })
	env := []string{"PATH=/bin", "GODEBUG=http2client=0,tlsmlkem=0"}

	inheritedGODEBUG = nil
	if got := EnvWithoutInjectedMLKEM(env); !slices.Equal(got, env) {
		t.Errorf("without DisableMLKEM: got %v, want env unchanged", got)
	}

	t.Setenv("GODEBUG", "http2client=0")
	DisableMLKEM()
	got := EnvWithoutInjectedMLKEM([]string{"PATH=/bin", "GODEBUG=http2client=0,tlsmlkem=0"})
	if want := []string{"PATH=/bin", "GODEBUG=http2client=0"}; !slices.Equal(got, want) {
		t.Errorf("inherited GODEBUG: got %v, want %v", got, want)
	}

	inheritedGODEBUG = nil
	os.Unsetenv("GODEBUG")
	DisableMLKEM()
	got = EnvWithoutInjectedMLKEM([]string{"PATH=/bin", "GODEBUG=tlsmlkem=0"})
	if want := []string{"PATH=/bin"}; !slices.Equal(got, want) {
		t.Errorf("no inherited GODEBUG: got %v, want %v", got, want)
	}
}
