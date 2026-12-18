package substratebridge

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// baseConfig returns a Config that passes Validate, for mutation in the
// round-4 validation tests. The dialcred secret pair is required config
// (B1, round-3 review): derivation needs it and the bridge refuses to
// start without it.
func baseConfig() Config {
	return Config{
		Workspace:     "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
		ProfileID:     "profile-1234",
		DaemonID:      "bridge-daemon-1",
		ServerURL:     "https://multica.example.com",
		OwnerToken:    "owner-token",
		AteURL:        "https://ate.example.com",
		AteAtespace:   "atespace",
		ActorImage:    "registry.example.com/multica-actor:v1",
		WSURLTemplate: "wss://gateway.example.com/actors/{actor}/ws",
		DialCredKey:   testCredHex,
		DialCredEpoch: 1,
	}
}

// TestValidateRequiresTLSOnControlChannel pins W3: every URL that carries
// the owner credential (server, ate, actor WS) must be TLS unless the host
// is loopback (the documented local/test allowance).
func TestValidateRequiresTLSOnControlChannel(t *testing.T) {
	cfg := baseConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("baseline config must validate: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{"plain http server URL", func(c *Config) { c.ServerURL = "http://server.example.com" }},
		{"plain http ate URL", func(c *Config) { c.AteURL = "http://ate.example.com" }},
		{"plain ws actor template", func(c *Config) { c.WSURLTemplate = "ws://gateway.example.com/actors/{actor}/ws" }},
	}
	for _, tc := range cases {
		cfg := baseConfig()
		tc.mutate(&cfg)
		err := cfg.Validate()
		if err == nil {
			t.Fatalf("%s: expected validation to reject a non-TLS control channel", tc.name)
		}
		if !strings.Contains(err.Error(), "tls") && !strings.Contains(err.Error(), "TLS") {
			t.Fatalf("%s: error must name the TLS requirement: %v", tc.name, err)
		}
	}
}

// TestValidateAllowsLoopbackPlainHTTP pins the loopback exception used by
// the in-process tests and local development.
func TestValidateAllowsLoopbackPlainHTTP(t *testing.T) {
	cfg := baseConfig()
	cfg.ServerURL = "http://127.0.0.1:18080"
	cfg.AteURL = "http://localhost:17080"
	cfg.WSURLTemplate = "ws://localhost:19090/ws/{actor}"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("loopback plain HTTP must validate: %v", err)
	}
}

// TestValidateEgressFailClosed pins W2: the egress allowlist is
// default-deny; the configured entries must be hostname patterns or the
// literal "*" opt-in, and anything unparseable fails closed instead of
// silently widening the policy.
func TestValidateEgressFailClosed(t *testing.T) {
	good := []string{"api.example.com", "*.example.org"}
	for _, pattern := range good {
		cfg := baseConfig()
		cfg.EgressAllowHosts = []string{pattern}
		if err := cfg.Validate(); err != nil {
			t.Fatalf("pattern %q must validate: %v", pattern, err)
		}
	}

	for _, pattern := range []string{"", "not a host", "http://api.example.com", "*.", "*.ex"} {
		cfg := baseConfig()
		cfg.EgressAllowHosts = []string{pattern}
		if err := cfg.Validate(); !errors.Is(err, ErrEgressInvalid) {
			t.Fatalf("pattern %q must fail with ErrEgressInvalid, got %v", pattern, err)
		}
	}

	// The explicit allow-all opt-in is accepted (documented escape hatch).
	cfg := baseConfig()
	cfg.EgressAllowHosts = []string{"*"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("the literal * must be accepted as explicit opt-in: %v", err)
	}
}

// TestEgressRulesDefaultDeny pins W2: with no configured allowlist the
// compiled policy contains only the Multica server host — not "*".
func TestEgressRulesDefaultDeny(t *testing.T) {
	cfg := baseConfig()
	rules := cfg.egressRules()
	if len(rules) != 1 || rules[0].HTTPS == nil {
		t.Fatalf("expected one HTTPS rule, got %+v", rules)
	}
	got := rules[0].HTTPS.HostPatterns
	want := []string{"multica.example.com"}
	if len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("default-deny baseline must be the server host only, got %v", got)
	}

	// Explicit opt-in.
	cfg.EgressAllowHosts = []string{"*"}
	got = cfg.egressRules()[0].HTTPS.HostPatterns
	if len(got) != 2 || got[0] != "multica.example.com" || got[1] != "*" {
		t.Fatalf("opt-in must add the * pattern, got %v", got)
	}
}

// TestActorIdleTTLZeroDisablesReaper pins W6 at the config level: zero
// stays zero after Validate.
func TestActorIdleTTLZeroDisablesReaper(t *testing.T) {
	cfg := baseConfig()
	cfg.ActorIdleTTL = 0
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if cfg.ActorIdleTTL != 0 {
		t.Fatalf("zero ActorIdleTTL must disable the reaper (W6), got %s", cfg.ActorIdleTTL)
	}

	cfg.ActorIdleTTL = 42 * time.Second
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if cfg.ActorIdleTTL != 42*time.Second {
		t.Fatalf("explicit TTL must be preserved, got %s", cfg.ActorIdleTTL)
	}
}

// TestValidateRequiresDialCredConfig pins B1 (round-3 review, sign-off
// §3): the per-profile bridge secret and its epoch are required config —
// derivation cannot proceed without them and the bridge refuses to start
// (fail closed), rather than serving revisions it cannot verify.
func TestValidateRequiresDialCredConfig(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*Config)
		wantSub string // substring the error must name (the env var)
	}{
		{
			name:    "missing dialcred key",
			mutate:  func(c *Config) { c.DialCredKey = "" },
			wantSub: "SUBSTRATE_DIALCRED_KEY",
		},
		{
			name:    "malformed dialcred key (not hex)",
			mutate:  func(c *Config) { c.DialCredKey = strings.Repeat("g", 64) },
			wantSub: "SUBSTRATE_DIALCRED_KEY",
		},
		{
			name:    "malformed dialcred key (wrong length)",
			mutate:  func(c *Config) { c.DialCredKey = "abc" },
			wantSub: "SUBSTRATE_DIALCRED_KEY",
		},
		{
			name:    "missing dialcred epoch",
			mutate:  func(c *Config) { c.DialCredEpoch = 0 },
			wantSub: "SUBSTRATE_DIALCRED_EPOCH",
		},
		{
			name:    "negative dialcred epoch",
			mutate:  func(c *Config) { c.DialCredEpoch = -1 },
			wantSub: "SUBSTRATE_DIALCRED_EPOCH",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := baseConfig()
			tc.mutate(&cfg)
			err := cfg.Validate()
			if err == nil {
				t.Fatal("Validate must fail closed without the dialcred secret pair")
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("error must name %s, got %q", tc.wantSub, err)
			}
		})
	}
}
