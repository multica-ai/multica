package auth

import (
	"slices"
	"strings"
	"testing"

	"github.com/go-webauthn/webauthn/protocol"
)

func TestPasskeyRelyingPartyFollowsTheAppURL(t *testing.T) {
	for _, tc := range []struct {
		name        string
		appURL      string
		override    string
		trusted     []string
		wantRPID    string
		wantOrigins []string
	}{
		{
			name:        "an HTTPS domain is its own relying party",
			appURL:      "https://App.Example.test/",
			wantRPID:    "app.example.test",
			wantOrigins: []string{"https://app.example.test"},
		},
		{
			name:        "a port stays in the origin and out of the relying party ID",
			appURL:      "https://app.example.test:8443/some/path",
			wantRPID:    "app.example.test",
			wantOrigins: []string{"https://app.example.test:8443"},
		},
		{
			name:        "localhost may use plain HTTP",
			appURL:      "http://localhost:3000",
			wantRPID:    "localhost",
			wantOrigins: []string{"http://localhost:3000"},
		},
		{
			name:        "a parent domain can be the relying party",
			appURL:      "https://app.example.test",
			override:    " Example.test ",
			wantRPID:    "example.test",
			wantOrigins: []string{"https://app.example.test"},
		},
		{
			name:   "other origins count only when the relying party covers them",
			appURL: "https://app.example.test",
			trusted: []string{
				"https://app.example.test",        // the app URL again
				"https://eu.app.example.test",     // below the relying party
				"https://eu.app.example.test/",    // the same origin again
				"https://other.example.test",      // a sibling, not below it
				"https://app.example.test.evil",   // only looks alike
				"http://eu.app.example.test",      // not HTTPS
				"https://203.0.113.7",             // an address
				"http://localhost:5173",           // a dev origin of another host
				"multica://app.example.test",      // not a web origin
				"https://notapp.example.test",     // shares a suffix, not a label
				"https://Team.App.Example.test:8", // case and port
			},
			wantRPID: "app.example.test",
			wantOrigins: []string{
				"https://app.example.test",
				"https://eu.app.example.test",
				"https://team.app.example.test:8",
			},
		},
		{
			name:        "a parent relying party takes in sibling hosts",
			appURL:      "https://app.example.test",
			override:    "example.test",
			trusted:     []string{"https://other.example.test", "https://example.test", "https://elsewhere.test"},
			wantRPID:    "example.test",
			wantOrigins: []string{"https://app.example.test", "https://other.example.test", "https://example.test"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rp, err := NewPasskeyRelyingParty(tc.appURL, tc.override, tc.trusted)
			if err != nil {
				t.Fatal(err)
			}
			if rp.Config.RPID != tc.wantRPID {
				t.Errorf("relying party ID = %q, want %q", rp.Config.RPID, tc.wantRPID)
			}
			if !slices.Equal(rp.Config.RPOrigins, tc.wantOrigins) {
				t.Errorf("origins = %q, want %q", rp.Config.RPOrigins, tc.wantOrigins)
			}
			if got := rp.Config.AuthenticatorSelection.UserVerification; got != protocol.VerificationRequired {
				t.Errorf("user verification = %q, want it required", got)
			}
			if got := rp.Config.AuthenticatorSelection.ResidentKey; got != protocol.ResidentKeyRequirementRequired {
				t.Errorf("resident key = %q, want it required", got)
			}
			if !rp.Config.Timeouts.Login.Enforce || rp.Config.Timeouts.Login.Timeout != PasskeyCeremonyTTL ||
				!rp.Config.Timeouts.Registration.Enforce || rp.Config.Timeouts.Registration.Timeout != PasskeyCeremonyTTL {
				t.Errorf("timeouts = %+v, want both enforced at %s", rp.Config.Timeouts, PasskeyCeremonyTTL)
			}
		})
	}
}

func TestPasskeyRelyingPartyRefusesWhatBrowsersWould(t *testing.T) {
	for _, tc := range []struct {
		name     string
		appURL   string
		override string
		want     string
	}{
		{"no app URL", "", "", "no host"},
		{"plain HTTP on a domain", "http://app.example.test", "", "passkeys need HTTPS"},
		{"an IPv4 address", "https://203.0.113.7", "", "not an IP address"},
		{"an IPv6 address", "https://[2001:db8::1]:8443", "", "not an IP address"},
		{"the loopback address", "http://127.0.0.1:3000", "", "not an IP address"},
		{"a host that is not a URL", "app.example.test", "", "no host"},
		{"an override for another domain", "https://app.example.test", "elsewhere.test", "does not cover the app host"},
		{"an override below the app host", "https://example.test", "app.example.test", "does not cover the app host"},
		{"an override that only shares a suffix", "https://app.example.test", "ample.test", "does not cover the app host"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rp, err := NewPasskeyRelyingParty(tc.appURL, tc.override, nil)
			if err == nil {
				t.Fatalf("relying party %q was built, want an error", rp.Config.RPID)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want it to mention %q", err, tc.want)
			}
		})
	}
}
