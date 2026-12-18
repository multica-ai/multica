package substratebridge

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"time"
)

// Config is the bridge's process configuration. Values arrive from flags
// and environment (cmd/substrate-runtime); nothing secret is carried here —
// the daemon token is a per-run item and rides the claim + WS handshake.
type Config struct {
	// Workspace is the workspace the bridge serves. One bridge serves one
	// workspace: registration, claiming and actor naming are all scoped to it.
	Workspace string

	// ProfileID is the substrate runtime profile this bridge registers and
	// claims for. The profile must exist, be enabled, and belong to the
	// bridge's owner (the creator fence).
	ProfileID string

	// DaemonID uniquely identifies this bridge process instance. The same
	// (profile_id, daemon_id) re-registers idempotently; a different
	// daemon_id on a profile with an active bridge is refused by the server
	// (409, single-active-bridge fence).
	DaemonID string

	// ServerURL is the Multica server base URL.
	ServerURL string

	// OwnerToken authenticates daemon API calls (runtime-owner credential).
	OwnerToken string

	// AteURL is the base URL of the AteAPI endpoint the bridge uses for the
	// substrate control plane. In production this is the PoC substrate
	// control plane address; in tests it points at a FakeAte.
	AteURL string

	// AteAtespace is the atespace actors, templates and snapshots are
	// created in. The PoC uses one atespace per deployment; the bridge
	// holds its name.
	AteAtespace string

	// ActorImage is the OCI image reference the template compiler pins.
	// M2 accepts a mutable tag for early bring-up, but the compiler digests
	// whatever it is given: resolving the tag to a digest is M4's job, at
	// which point the template carries the digest.
	ActorImage string

	// ActorIdleTTL suspends an actor after it has been idle (no run in
	// flight) for this long. Zero disables idle suspension; runs still
	// suspend their actor at the turn boundary regardless.
	ActorIdleTTL time.Duration

	// ResumeTimeout bounds ResumeActor. The wakeup probe makes the platform
	// call return only after the actor answers its probe; a longer-than-
	// configured wait means the substrate plane is failing to boot the
	// actor, which the bridge reports as runtime_offline so the platform's
	// existing retry path decides whether to retry.
	ResumeTimeout time.Duration

	// RunTimeout bounds a single prompt turn (session/prompt → response).
	// The server-side sweeper remains the backstop for total task age.
	RunTimeout time.Duration

	// MaxConcurrentRuns bounds actors with an in-flight run. The bridge
	// claims at most one task at a time when a run is in flight; the
	// semaphore is the second line of defense.
	MaxConcurrentRuns int

	// ClaimInterval is the delay between empty claims. It mirrors the local
	// daemon's poll loop rather than hammering the claim endpoint.
	ClaimInterval time.Duration

	// CancelPollInterval is how often an in-flight run checks the task
	// status for cancellation. The propagation budget (5s) is measured
	// from observing the cancelled status to signalling the shim, so this
	// interval decides worst-case detection latency, not propagation.
	CancelPollInterval time.Duration

	// ActorCPUMillicores and ActorMemoryBytes are the template resource
	// request. Zero applies documented defaults (2000m / 4GiB).
	ActorCPUMillicores int64
	ActorMemoryBytes   int64

	// WorkerSelector constrains which substrate workers may host actors
	// from this bridge's templates. Empty lets the substrate plane pick.
	WorkerSelector map[string]string

	// EgressAllowHosts is the golden egress baseline baked into templates:
	// HTTPS host patterns the actor may connect to. Empty means the PoC
	// baseline (allow all HTTPS) — documented and tightened in M4/M5.
	EgressAllowHosts []string

	// ShimCommand and ShimArgs are the actor container launch line for the
	// shim binary the M4 image provides.
	ShimCommand []string
	ShimArgs    []string

	// WSURLTemplate is the base URL the bridge dials to reach an actor's
	// shim WebSocket, with "{actor}" replaced by the actor name. The M5
	// substrate wiring replaces this with the real gateway route; the
	// template keeps the bridge honest about dialing a per-actor address.
	WSURLTemplate string

	// DialCredKey is the per-profile bridge secret used to derive the dial
	// credential every revision provisions (contract.md §1, B1). It is
	// provisioned out of band (Vault KV v2) and surfaced to the process as
	// SUBSTRATE_DIALCRED_KEY; 64 hex chars (32 bytes of entropy).
	DialCredKey string

	// DialCredEpoch is the generation marker of the dial-credential secret.
	// It enters the revision digest (renderFingerprint), so rotating the
	// secret (new key + bumped epoch in one Vault write) re-issues revisions
	// instead of invalidating stored ones in place (round-3 sign-off §2).
	// Surfaced as SUBSTRATE_DIALCRED_EPOCH; a positive integer.
	DialCredEpoch int64
}

// Defaults for optional fields.
const (
	defaultResumeTimeout      = 2 * time.Minute
	defaultRunTimeout         = 2 * time.Hour
	defaultClaimInterval      = 5 * time.Second
	defaultCancelPollInterval = 2 * time.Second
	defaultMaxConcurrentRuns  = 2
)

// DefaultIdleTTL is the documented default actor idle TTL. It is applied
// by the process entrypoint (cmd/substrate-runtime) when the operator does
// not configure one; a zero value in Config disables the idle reaper (W6),
// so the default must NOT be substituted inside Validate.
const DefaultIdleTTL = 30 * time.Minute

// ErrEgressInvalid is returned when the egress policy cannot be derived
// from the bridge configuration (W2): the baseline is default-deny, and
// anything unparseable fails closed instead of silently widening access.
var ErrEgressInvalid = errors.New("substratebridge: egress policy is invalid")

// Validate checks the required fields and applies documented defaults to
// the optional ones. It returns the defaults so callers can log what was
// chosen; a zero-duration field means "unset", not "disabled", except for
// ActorIdleTTL where zero disables the idle reaper.
func (c *Config) Validate() error {
	if c.Workspace == "" {
		return errors.New("substratebridge: workspace is required")
	}
	if c.ProfileID == "" {
		return errors.New("substratebridge: profile_id is required")
	}
	if c.DaemonID == "" {
		return errors.New("substratebridge: daemon_id is required")
	}
	if c.ServerURL == "" {
		return errors.New("substratebridge: server_url is required")
	}
	if c.OwnerToken == "" {
		return errors.New("substratebridge: owner token is required")
	}
	if c.AteURL == "" {
		return errors.New("substratebridge: ate_url is required")
	}
	if c.AteAtespace == "" {
		return errors.New("substratebridge: ate_atespace is required")
	}
	if c.ActorImage == "" {
		return errors.New("substratebridge: actor image is required")
	}
	if c.WSURLTemplate == "" {
		return errors.New("substratebridge: ws_url_template is required")
	}
	// B1 (round-3 review): the dial credential is derived from the
	// per-profile bridge secret, so the secret is load-bearing config —
	// without it the bridge could only derive credentials it can never
	// verify. Absent or malformed → refuse to start (fail closed); there
	// is no partial-service window.
	if c.DialCredKey == "" {
		return errors.New("substratebridge: dialcred key is required (SUBSTRATE_DIALCRED_KEY)")
	}
	if !validDialCredentialFormat(c.DialCredKey) {
		return fmt.Errorf("substratebridge: dialcred key must be %d hex chars (%d bytes) (SUBSTRATE_DIALCRED_KEY), got %d chars", dialCredentialBytes*2, dialCredentialBytes, len(c.DialCredKey))
	}
	if c.DialCredEpoch <= 0 {
		return fmt.Errorf("substratebridge: dialcred epoch must be a positive integer (SUBSTRATE_DIALCRED_EPOCH), got %d", c.DialCredEpoch)
	}
	if c.ResumeTimeout == 0 {
		c.ResumeTimeout = defaultResumeTimeout
	}
	if c.RunTimeout == 0 {
		c.RunTimeout = defaultRunTimeout
	}
	if c.ClaimInterval == 0 {
		c.ClaimInterval = defaultClaimInterval
	}
	if c.CancelPollInterval == 0 {
		c.CancelPollInterval = defaultCancelPollInterval
	}
	if c.MaxConcurrentRuns == 0 {
		c.MaxConcurrentRuns = defaultMaxConcurrentRuns
	}
	// W6: zero keeps the idle reaper disabled. The documented default is
	// applied by the process entrypoint when the operator leaves the
	// value unset — never here, so an explicit zero stays disabled.
	_ = c.ActorIdleTTL
	if err := c.validateControlChannelTLS(); err != nil {
		return err
	}
	if _, err := c.effectiveEgressPatterns(); err != nil {
		return err
	}
	if c.CancelPollInterval > 5*time.Second {
		return fmt.Errorf("substratebridge: cancel_poll_interval %s exceeds the 5s propagation budget", c.CancelPollInterval)
	}
	return nil
}

// validateControlChannelTLS pins W3: every URL that carries the owner
// credential — the Multica server, the ATE control plane, and the actor
// WS endpoint — must be TLS, unless the host is loopback (the documented
// local/test allowance). Failure is config_invalid-class, so the bridge
// never boots with a control channel that could leak MULTICA_TOKEN in
// cleartext.
func (c *Config) validateControlChannelTLS() error {
	for _, check := range []struct {
		what string
		url  string
	}{
		{"server_url", c.ServerURL},
		{"ate_url", c.AteURL},
		{"ws_url_template", c.WSURLTemplate},
	} {
		if err := requireTLSScheme(check.url, check.what); err != nil {
			return err
		}
	}
	return nil
}

// requireTLSScheme enforces the https/wss scheme on a control-channel
// URL, allowing plain http/ws only for loopback hosts.
func requireTLSScheme(rawURL, what string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("substratebridge: %s is not a valid URL: %w", what, err)
	}
	switch u.Scheme {
	case "https", "wss":
		return nil
	case "http", "ws":
		if isLoopbackHost(u.Hostname()) {
			return nil
		}
		return fmt.Errorf("substratebridge: %s must use TLS (https/wss); plain %s is allowed only for loopback hosts, got %q", what, u.Scheme, rawURL)
	default:
		return fmt.Errorf("substratebridge: %s scheme %q is not supported (use https/wss)", what, u.Scheme)
	}
}

// isLoopbackHost reports whether the host is a loopback address or name.
func isLoopbackHost(host string) bool {
	switch host {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return true
	}
	return false
}
