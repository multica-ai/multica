package substratebridge

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"net/url"
	"strconv"
	"strings"
	"sync"
)

// Stable agent configuration, extracted from the claimed task payload.
// Everything in this struct is non-secret and stable for the lifetime of an
// agent configuration: the digest of this struct (plus the bridge-config
// render fingerprint, see DigestFor) names the ActorTemplate revision
//, and it is baked into the template as literal env.
//
// Per-run items — the daemon token, run env, the agent's custom environment
// and custom CLI args, checkout spec, skills manifest, remote-MCP config —
// are deliberately absent: they ride the WS handshake (contract.md §2) and
// must never change the revision a run resolves to. The agent's custom
// environment is per-run on purpose: it is arbitrary user configuration and
// may contain credentials, so it must not be mounted into an immutable,
// created-once revision (W5: a rotated key must not remain recoverable from
// historical revisions). Custom args are per-run for the same reason (W2):
// credential-shaped args (e.g. --api-key=…) would otherwise persist for the
// atespace lifetime and survive rotation.
type StableConfig struct {
	// Instructions is the agent's system-prompt-level instruction text.
	Instructions string `json:"instructions,omitempty"`
	// Model is the per-issue model selection (owner decision: the per-run
	// model selection folds into the revision the actor is created from;
	// a model change recompiles the revision and rebuilds the actor).
	Model string `json:"model,omitempty"`
	// ThinkingLevel and ServiceTier are the remaining agent-level model
	// config knobs carried as stable config.
	ThinkingLevel string `json:"thinking_level,omitempty"`
	ServiceTier   string `json:"service_tier,omitempty"`
	// SkillRefs are the agent's skill references, part of stable config
	// (their contents are materialized per-run over the WS handshake).
	SkillRefs []string `json:"skill_refs,omitempty"`
}

// reservedEnvPrefix is the namespace the bridge owns inside the actor. Agent
// configuration must not inject into it.
const reservedEnvPrefix = "MULTICA_"

// env values are capped by the proto (EnvVar.value maxLength 32768). A
// larger value cannot be carried in a template; it is rejected rather than
// truncated.
const maxEnvValueBytes = 32 << 10

// CanonicalStableConfig renders the canonical JSON form of the stable
// config for digesting. It is the single source of truth for both the
// digest and the MULTICA_AGENT_CONFIG_JSON value.
func CanonicalStableConfig(c StableConfig) string {
	// json.Marshal of a struct emits fields in declaration order and sorts
	// map keys; normalizing slices to non-nil keeps the digest identical
	// for "absent" and "empty".
	if c.SkillRefs == nil {
		c.SkillRefs = []string{}
	}
	b, err := json.Marshal(c)
	if err != nil {
		// Struct fields are all marshalable; this is unreachable.
		return ""
	}
	return string(b)
}

// DigestStableConfig returns the hex digest of the stable config alone.
// Revision identity is DigestFor (this digest plus the render fingerprint).
func DigestStableConfig(c StableConfig) string {
	sum := sha256.Sum256([]byte(CanonicalStableConfig(c)))
	return hex.EncodeToString(sum[:])[:16]
}

// revisionName derives the ActorTemplate resource name for a digest.
// Deterministic per (profile, digest): the same stable config compiled by
// the same bridge profile always resolves to the same revision, so actors
// can be compared against it for reuse (actor.go).
//
// The digest truncation is widened to 200 bits (50 hex chars) and the
// profile slug is given 8 hex (32 bits) — a W5-name rebalance: a
// name-grinding attacker sharing the victim's profile must now find a
// 200-bit prefix collision (~2^200) to slip attacker-authored config past
// the reuse check, and the stored revision is additionally verified
// against the local render on every resolve (resolveExisting). Since
// round-4 W2 the render fingerprint also binds the profile ID, so two
// profiles with the same stable config cannot share a revision name even
// if their 8-hex slugs collide. Total length stays within the 63-char
// DNS-label cap (62 chars).
func revisionName(profileID, digest string) string {
	return fmt.Sprintf("mt-%s-%s", slugID(profileID, 8), digest[:revisionDigestHex])
}

// slugID returns n hex characters of the FNV-1a hash of s — readable,
// deterministic and DNS1123-safe.
func slugID(s string, n int) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(s))
	full := hex.EncodeToString(h.Sum(nil))
	return full[:n]
}

// TemplateCompiler turns stable configuration into immutable
// ActorTemplate revisions, cached by digest. Revision creation happens
// once per digest for the life of the bridge process: concurrent claims
// of the same configuration share one creation (singleflight), and a
// create that loses a race to another bridge is treated as a successful
// resolve (templates are immutable; ErrAlreadyExists means the same
// content exists under the same name — the digest is in the name).
type TemplateCompiler struct {
	ate      AteAPI
	atespace string
	cfg      *Config

	mu       sync.Mutex
	resolved map[string]string // digest -> template name
}

// NewTemplateCompiler builds a compiler over the given AteAPI.
func NewTemplateCompiler(ate AteAPI, atespace string, cfg *Config) *TemplateCompiler {
	return &TemplateCompiler{ate: ate, atespace: atespace, cfg: cfg, resolved: map[string]string{}}
}

// CompiledTemplate is the result of resolving a revision: the digest, the
// template resource name, the compiled template spec (returned for the
// golden tests and for resolve-time comparison), and the revision-scoped
// dial credential read back from the stored revision (contract.md §1, S1).
type CompiledTemplate struct {
	Digest       string
	TemplateName string
	Template     *ActorTemplate
	// DialCredential is the credential provisioned out-of-band in the
	// template env (MULTICA_ACP_DIAL_CRED). It is derived from the
	// per-profile bridge secret (contract.md §1, B1) — identical on every
	// compile of the same revision.
	DialCredential string
}

// ErrReservedEnvName is returned when agent configuration tries to inject
// into the MULTICA_* namespace the bridge owns.
var ErrReservedEnvName = errors.New("substratebridge: agent env name uses the reserved MULTICA_ namespace")

// ErrEnvTooLarge is returned when an env value exceeds the proto's 32KiB
// cap and cannot be carried (now on the WS handshake run_env, W5).
var ErrEnvTooLarge = errors.New("substratebridge: env value exceeds the template limit")

// ErrDialCredConfig is returned when the per-profile bridge secret is
// missing or malformed (B1, sign-off §3): the bridge cannot derive dial
// credentials, which is a configuration failure (contract.md §1), not a
// plane failure. Config.Validate() is the primary gate — the process
// refuses to start — this sentinel covers direct compiler use.
var ErrDialCredConfig = errors.New("substratebridge: dial credential secret is not configured")

// validateCustomArgs validates the agent's custom CLI args for the
// per-run carriage (W2): each argument must fit the same per-value cap as
// run env values, since the shim receives them on the handshake and the
// bridge refuses unbounded payloads. No namespace rule applies — args are
// values, not env names.
func validateCustomArgs(args []string) error {
	for _, arg := range args {
		if len(arg) > maxEnvValueBytes {
			return fmt.Errorf("%w: custom arg %q (%d bytes)", ErrEnvTooLarge, truncateForMessage(arg), len(arg))
		}
	}
	return nil
}

func truncateForMessage(s string) string {
	if len(s) <= 32 {
		return s
	}
	return s[:32] + "…"
}

// validateRunEnv validates the agent's custom environment for the per-run
// carriage (W5): reserved names fail closed, values must fit the proto cap.
// The env never enters a template revision, so an invalid entry fails the
// run before any substrate call.
func validateRunEnv(env map[string]string) error {
	for name, value := range env {
		if strings.EqualFold(name[:min(len(name), len(reservedEnvPrefix))], reservedEnvPrefix) {
			return fmt.Errorf("%w: %s", ErrReservedEnvName, name)
		}
		if len(value) > maxEnvValueBytes {
			return fmt.Errorf("%w: %s (%d bytes)", ErrEnvTooLarge, name, len(value))
		}
	}
	return nil
}

// Compile validates the stable config and resolves it to a revision,
// creating the ActorTemplate when this bridge has not seen the digest
// before. It never mutates an existing revision. The revision digest
// covers the stable config AND the cfg-derived render fields (W9), so a
// bridge-config change (image, resources, egress baseline, shim command)
// produces a new revision instead of silently reusing the stale one.
func (tc *TemplateCompiler) Compile(ctx context.Context, c StableConfig) (*CompiledTemplate, error) {
	// Fail closed before any substrate call when the rendered config would
	// exceed the template env cap (W9): MULTICA_AGENT_CONFIG_JSON is one
	// EnvVar value, so the full canonical stable config (instructions and
	// skill refs included) must fit the 32KiB proto cap. Oversized
	// config is a user-configuration problem, not a plane problem, and
	// must classify as agent_error.config_invalid, not substrate_create.
	if n := len(CanonicalStableConfig(c)); n > maxEnvValueBytes {
		return nil, fmt.Errorf("%w: rendered agent config is %d bytes (cap %d)", ErrEnvTooLarge, n, maxEnvValueBytes)
	}
	// W2 (round 4): the egress policy must be derivable before any
	// substrate call — the Multica server host is the default-deny
	// baseline, and an invalid configured pattern fails closed as
	// config_invalid instead of widening or silently dropping the rule.
	if _, err := tc.cfg.effectiveEgressPatterns(); err != nil {
		return nil, err
	}
	digest := DigestFor(tc.cfg, c)
	name := revisionName(tc.cfg.ProfileID, digest)

	tc.mu.Lock()
	_, cached := tc.resolved[digest]
	tc.mu.Unlock()

	if !cached {
		// B1 (round-3 review, sign-off §1): the dial credential is derived
		// from the per-profile bridge secret, not minted. The same (key,
		// epoch, profile, digest) yields the same credential for every
		// compiler process, so a create race is harmless — both sides derive
		// the same value — and the verify-on-reuse gate compares the stored
		// credential against the derivation on every resolve (no exemption,
		// no first-mint-wins adoption).
		cred, err := tc.deriveDialCredential(digest)
		if err != nil {
			return nil, err
		}
		// Create-once: another bridge may have created the revision first.
		// The name is derived from the digest truncation, so ErrAlreadyExists
		// is expected to mean the same content — but that is only as strong as
		// the digest prefix (W5): a truncation collision must not hand the run
		// a revision compiled from different config. Verify-on-reuse below
		// compares the stored revision against this local render — now
		// including the derived credential — and fails closed with
		// config_invalid on mismatch. Derivation makes the credential itself
		// a verified surface, closing round-3 B1.
		create := tc.compile(c, digest, name, cred)
		if _, err := tc.ate.CreateActorTemplate(ctx, &CreateActorTemplateRequest{
			Atespace:      tc.atespace,
			ActorTemplate: create,
		}); err != nil && !errors.Is(err, ErrAlreadyExists) {
			return nil, fmt.Errorf("create actor template %s: %w", name, err)
		}

		tc.mu.Lock()
		tc.resolved[digest] = name
		tc.mu.Unlock()
	}

	// Resolve (and verify) on every path — cached, fresh, or after a lost
	// create race: the expected render carries the locally derived
	// credential, so the comparison covers it like any other env value
	// (B1: no credential exemption, no first-mint-wins adoption).
	cred, err := tc.deriveDialCredential(digest)
	if err != nil {
		return nil, err
	}
	return tc.resolveExisting(ctx, digest, name, tc.compile(c, digest, name, cred))
}

// DigestFor returns the revision identity digest for (cfg, c): the
// canonical stable config plus a fingerprint of the cfg-derived render
// fields (image, shim command, resources, egress baseline, snapshot and
// probe shape). Both halves participate so that neither a config change
// nor a bridge-config change silently reuses a stale revision (W9).
// The truncation is 50 hex chars (200 bits, W5): this digest prefixes
// the revision name (full 50 hex) and the actor name (its first 46 hex,
// see actorDigestHex), so a name-grinding collision on the revision must
// cost ~2^200.
func DigestFor(cfg *Config, c StableConfig) string {
	fp, err := json.Marshal(renderFingerprint(cfg, c))
	if err != nil {
		// Fields are all marshalable; this is unreachable.
		return DigestStableConfig(c)
	}
	sum := sha256.Sum256([]byte(CanonicalStableConfig(c) + "\x1f" + string(fp)))
	return hex.EncodeToString(sum[:])[:revisionDigestHex]
}

// revisionDigestHex is the hex truncation of the revision identity digest
// that enters resource names (W5): 50 hex chars = 200 bits. Names are
// slug-prefixed for readability; the digest is the identity.
const revisionDigestHex = 50

// actorDigestHex is the hex truncation of the revision digest carried in
// the actor NAME (46 hex = 184 bits, W5 round-2 rebalance): the actor
// pins to its revision by the full revision name, so the actor-name
// digest is only a uniqueness partition — 2^92 to grind — while the
// revision name keeps the full 200 bits. The freed bytes go back to the
// per-issue slug (12 hex = 48 bits, the pre-W5 balance) so two distinct
// issues sharing a config digest do not collide on the actor name and
// silently resume each other's session, volume and run token.
const actorDigestHex = 46

// renderFingerprint captures every cfg-derived byte that shapes the
// rendered template. Env names are listed (values are either constants or
// part of the stable config, already digested).
func renderFingerprint(cfg *Config, c StableConfig) map[string]any {
	probe := fmt.Sprintf("%s:%d", "healthz", acpPort())
	egress := cfg.egressRules()
	worker := cfg.WorkerSelector
	if len(worker) == 0 {
		worker = map[string]string{}
	}
	return map[string]any{
		"image":            cfg.ActorImage,
		"command":          cfg.shimCommand(),
		"args":             cfg.shimArgs(),
		"worker_selector":  worker,
		"probe":            probe,
		"mounts":           []string{dataVolume().Name},
		"volumes":          []string{dataVolume().Name},
		"snapshot":         "SNAPSHOT_FIDELITY_VOLUMES",
		"resources_cpu":    cfg.actorCPUMillicores(),
		"resources_memory": cfg.actorMemoryBytes(),
		"egress":           egress,
		"dialcred_epoch":   cfg.DialCredEpoch,
		"profile_id":       cfg.ProfileID,
		"env_names":        []string{"MULTICA_AGENT_CONFIG_JSON", "MULTICA_ACP_WS_PORT", dialCredentialEnvName},
	}
}

// RedactedTemplate returns a deep copy of the template spec with the dial
// credential env value masked, so operator-facing output (the -check log)
// never carries the derived credential (round-4 review W1). Masking lives
// next to dialCredentialEnvName so the env name has one source of truth:
// a rename of the env var changes the masking with it, and the package
// tests pin the redaction end to end.
func RedactedTemplate(t *ActorTemplate) *ActorTemplate {
	out := *t
	containers := make([]*Container, len(t.Containers))
	for i, c := range t.Containers {
		cc := *c
		env := make([]*EnvVar, len(c.Env))
		for j, e := range c.Env {
			ee := *e
			if e.Name == dialCredentialEnvName {
				ee.Value = "[redacted]"
			}
			env[j] = &ee
		}
		cc.Env = env
		containers[i] = &cc
	}
	out.Containers = containers
	return &out
}

// dialCredDomain separates this HMAC from any other use the per-profile
// secret may grow (round-3 sign-off §1: domain separation).
const dialCredDomain = "multica/substratebridge/dialcred/v1"

// deriveDialCredential derives the revision's dial credential from the
// per-profile bridge secret (contract.md §1, B1): the credential is
// derived, not minted —
//
//	cred = hex(HMAC-SHA256(key, dialCredDomain + "\x1f" + epoch + "\x1f" +
//		profileID + "\x1f" + revisionDigest))
//
// with key and epoch provisioned out of band (SUBSTRATE_DIALCRED_KEY,
// SUBSTRATE_DIALCRED_EPOCH). Derivation is deterministic: the same (key,
// epoch, profile, digest) yields the same credential on every resolve, so
// the bridge verifies the stored revision's credential against its own
// derivation — there is no first-mint-wins adoption left to trust (the
// round-3 B1 hole: a revision planted under the digest-derived name could
// carry the planter's credential into the victim's actor). profileID is
// bound into the message so the digest cannot be paired with another
// profile's secret by accident.
func (tc *TemplateCompiler) deriveDialCredential(digest string) (string, error) {
	raw, err := hex.DecodeString(tc.cfg.DialCredKey)
	if err != nil || len(raw) == 0 {
		return "", fmt.Errorf("%w: dialcred key is not valid hex: %v", ErrDialCredConfig, err)
	}
	mac := hmac.New(sha256.New, raw)
	msg := dialCredDomain + "\x1f" + strconv.FormatInt(tc.cfg.DialCredEpoch, 10) + "\x1f" + tc.cfg.ProfileID + "\x1f" + digest
	mac.Write([]byte(msg))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// resolveExisting re-reads the revision from the substrate plane, verifies
// it against the locally rendered expectation (W5 verify-on-reuse), and
// returns it together with the stored dial credential, so the caller
// always holds a revision whose stored content matches the config it was
// resolved from and the credential the shim will find provisioned. A
// mismatch — a stored revision under the digest-derived name that was not
// compiled from the local render — fails closed with ErrRevisionMismatch
// (config_invalid) before any actor can reference it. This is the trust
// boundary that keeps a name-grinding attacker from booting their config
// on the victim's actor: the run never resumes against an unverified
// revision. A stored revision without a provisioned dial credential (a
// pre-S1 revision, or one whose credential was stripped) fails closed the
// same way: there is no compatibility window for the query carrier, and
// such a revision can never be dialed. A stored credential that is not
// exactly 64 hex chars (the wire format mintDialCredential produces — a
// production mirror of the test helper isHexCredential) fails closed too
// (round-3 review S1): the read-back must never adopt a low-entropy or
// malformed value that would gate dials with a guessable Bearer secret.
func (tc *TemplateCompiler) resolveExisting(ctx context.Context, digest, name string, expected *ActorTemplate) (*CompiledTemplate, error) {
	tpl, err := tc.ate.GetActorTemplate(ctx, &GetActorTemplateRequest{
		ObjectRef: ObjectRef{Atespace: tc.atespace, Name: name},
	})
	if err != nil {
		return nil, fmt.Errorf("read actor template %s: %w", name, err)
	}
	if err := verifyRevision(tpl, expected); err != nil {
		return nil, fmt.Errorf("verify actor template %s: %w: %v", name, ErrRevisionMismatch, err)
	}
	cred, ok := containerEnvValue(tpl.Containers[0], dialCredentialEnvName)
	if !ok || cred == "" {
		return nil, fmt.Errorf("verify actor template %s: %w: %s is not provisioned in the stored revision", name, ErrRevisionMismatch, dialCredentialEnvName)
	}
	if !validDialCredentialFormat(cred) {
		return nil, fmt.Errorf("verify actor template %s: %w: %s must be %d hex chars (%d bytes), got %d chars", name, ErrRevisionMismatch, dialCredentialEnvName, dialCredentialBytes*2, dialCredentialBytes, len(cred))
	}
	return &CompiledTemplate{Digest: digest, TemplateName: name, Template: tpl, DialCredential: cred}, nil
}

// validDialCredentialFormat reports whether s is exactly 64 hex chars —
// the wire format for the per-profile bridge secret (SUBSTRATE_DIALCRED_KEY)
// and for the credential it derives (a production mirror of the test helper
// isHexCredential). Config.Validate enforces it for the key; the stored
// credential's shape is enforced by the verify-on-reuse comparison (a value
// of any other shape cannot equal the derived 64-hex credential).
func validDialCredentialFormat(s string) bool {
	if len(s) != dialCredentialBytes*2 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// ErrRevisionMismatch is returned when a stored revision under a
// digest-derived name does not match the local render (W5
// verify-on-reuse). It classifies as agent_error.config_invalid: the run
// fails closed and never boots or resumes against the mismatched
// revision.
var ErrRevisionMismatch = errors.New("substratebridge: stored revision does not match the rendered template")

// verifyRevision compares the stored revision against the local render on
// every render surface the digest covers (W5): container name, image,
// command and args, env names and values — including the dial credential,
// whose expected value is the bridge's own derivation (contract.md §1,
// B1: derived, not minted, so the stored value is compared like any other
// env value) — mounts, volumes, snapshot policy, worker selector,
// wakeup probe, resources and egress policy — and reports the first
// difference. The digest covers the full render; the 200-bit prefix
// bounds the collision cost, and this check closes the gap a truncated
// name can never close (W5).
//
// A stored revision keeping only a subset of surfaces equal (say, image,
// config, resources and egress) could otherwise swap the container
// command and still pass the backstop — a revision whose container boots
// an attacker-controlled command instead of the pinned shim. Comparing
// every digest-covered surface makes the backstop at least as wide as
// the digest: a collision must render EVERY surface byte-identical, and
// within one profile the stored render equals the local render, so no
// false-positive reuse failures occur.
func verifyRevision(stored, expected *ActorTemplate) error {
	if stored == nil {
		return fmt.Errorf("stored revision is missing")
	}
	if err := storedAnomaly(stored); err != nil {
		return fmt.Errorf("stored revision anomaly: %s", err)
	}
	if len(stored.Containers) != len(expected.Containers) {
		return fmt.Errorf("container count: got %d, want %d", len(stored.Containers), len(expected.Containers))
	}
	s, want := stored.Containers[0], expected.Containers[0]
	if s.Name != want.Name {
		return fmt.Errorf("container name: got %q, want %q", s.Name, want.Name)
	}
	if s.Image != want.Image {
		return fmt.Errorf("container image: got %q, want %q", s.Image, want.Image)
	}
	if !equalStrings(s.Command, want.Command) {
		return fmt.Errorf("container command: got %v, want %v", s.Command, want.Command)
	}
	if !equalStrings(s.Args, want.Args) {
		return fmt.Errorf("container args: got %v, want %v", s.Args, want.Args)
	}
	if !equalEnv(s, want) {
		return fmt.Errorf("container env: stored %s, want %s", envSummary(s.Env), envSummary(want.Env))
	}
	if !equalVolumes(s.Mounts, want.Mounts) {
		return fmt.Errorf("container mounts: got %s, want %s", volumeSummary(s.Mounts), volumeSummary(want.Mounts))
	}
	if !equalVolumes(stored.Volumes, expected.Volumes) {
		return fmt.Errorf("volumes: got %s, want %s", volumeSummary(stored.Volumes), volumeSummary(expected.Volumes))
	}
	if !equalSnapshotConfig(stored.SnapshotConfig, expected.SnapshotConfig) {
		return fmt.Errorf("snapshot config: stored %q, want %q", snapshotFidelity(stored.SnapshotConfig), snapshotFidelity(expected.SnapshotConfig))
	}
	if !equalWorkerSelector(stored.WorkerSelector, expected.WorkerSelector) {
		return fmt.Errorf("worker selector: stored %v, want %v", stored.WorkerSelector, expected.WorkerSelector)
	}
	if !equalProbe(s.WakeupProbe, want.WakeupProbe) {
		return fmt.Errorf("wakeup probe: stored %v, want %v", s.WakeupProbe, want.WakeupProbe)
	}
	gotCfg, ok := containerEnvValue(s, "MULTICA_AGENT_CONFIG_JSON")
	if !ok {
		return fmt.Errorf("MULTICA_AGENT_CONFIG_JSON: not set in the stored revision")
	}
	wantCfg, _ := containerEnvValue(want, "MULTICA_AGENT_CONFIG_JSON")
	if gotCfg != wantCfg {
		return fmt.Errorf("MULTICA_AGENT_CONFIG_JSON: stored %d bytes, want %d bytes", len(gotCfg), len(wantCfg))
	}
	if got, wantRes := stored.Resources, expected.Resources; got == nil || wantRes == nil || got.CpuMillicores != wantRes.CpuMillicores || got.MemoryBytes != wantRes.MemoryBytes {
		return fmt.Errorf("resources: got %+v, want %+v", got, wantRes)
	}
	if !equalEgressPolicy(stored.GoldenEgressPolicy, expected.GoldenEgressPolicy) {
		return fmt.Errorf("egress policy: stored %s, want %s", egressPatterns(stored.GoldenEgressPolicy), egressPatterns(expected.GoldenEgressPolicy))
	}
	return nil
}

// storedAnomaly reports the first structural anomaly in the stored
// revision (round-5 review W1/W2) so the verify-on-reuse check is total:
// a nil container (stored as JSON `containers:[null]`, which unmarshals
// without error) or nil env entry would panic the comparison — the daemon
// crashes or retries into the same panic instead of failing closed — and
// a duplicated env name makes the stored render ambiguous: envMap keeps
// only the last value while the credential adoption reads the first
// entry, so a stored revision carrying two MULTICA_ACP_DIAL_CRED values
// (attacker-chosen first, derived last) would otherwise pass verification
// and dial the actor with the attacker's secret. Any anomaly fails closed
// with ErrRevisionMismatch (config_invalid), the designed terminal
// outcome for an untrusted stored revision.
func storedAnomaly(stored *ActorTemplate) error {
	for i, c := range stored.Containers {
		if c == nil {
			return fmt.Errorf("stored container %d is missing", i)
		}
		seen := make(map[string]int, len(c.Env))
		for j, e := range c.Env {
			if e == nil {
				return fmt.Errorf("stored container %d env entry %d is missing", i, j)
			}
			if prev, dup := seen[e.Name]; dup {
				return fmt.Errorf("stored container %d env entry %d duplicates %q (entry %d)", i, j, e.Name, prev)
			}
			seen[e.Name] = j
		}
	}
	return nil
}

// equalStrings compares two string slices for exact content (order and
// length included) — the container command and args come from the render
// verbatim.
func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// equalEnv compares the env of two containers: every entry must be
// present on both sides with an identical value — including the dial
// credential, whose expected value is the bridge's own derivation
// (contract.md §1, B1: derived, not minted).
func equalEnv(stored, expected *Container) bool {
	got, want := envMap(stored), envMap(expected)
	if len(got) != len(want) {
		return false
	}
	for k, v := range want {
		sv, ok := got[k]
		if !ok {
			return false
		}
		// No exemption for MULTICA_ACP_DIAL_CRED (B1, sign-off §1): the
		// expected render carries the locally derived credential, so the
		// stored value is compared like any other env value. A stored
		// revision whose credential was not derived from this bridge's
		// secret for exactly this digest fails closed.
		if sv != v {
			return false
		}
	}
	return true
}

// envMap flattens a container's env into a name→value map.
func envMap(c *Container) map[string]string {
	m := make(map[string]string, len(c.Env))
	for _, e := range c.Env {
		m[e.Name] = e.Value
	}
	return m
}

// envSummary renders an env list for error messages with values redacted
// (names only) so a mismatch never echoes a credential.
func envSummary(env []*EnvVar) string {
	names := make([]string, 0, len(env))
	for _, e := range env {
		names = append(names, e.Name)
	}
	return strings.Join(names, ",")
}

// equalVolumes compares volume lists for identical names and sources.
func equalVolumes(a, b []*Volume) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		pa, pb := a[i], b[i]
		if pa == nil || pb == nil {
			if pa != pb {
				return false
			}
			continue
		}
		if pa.Name != pb.Name || (pa.DurableDir == nil) != (pb.DurableDir == nil) {
			return false
		}
		if pa.DurableDir != nil && pa.DurableDir.Path != pb.DurableDir.Path {
			return false
		}
	}
	return true
}

// volumeSummary renders a volume list for error messages.
func volumeSummary(vols []*Volume) string {
	names := make([]string, 0, len(vols))
	for _, v := range vols {
		if v == nil {
			names = append(names, "<nil>")
			continue
		}
		names = append(names, v.Name)
	}
	return strings.Join(names, ",")
}

// equalSnapshotConfig compares the snapshot policies (nil-tolerant).
func equalSnapshotConfig(a, b *SnapshotConfig) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.PreferredFidelity == b.PreferredFidelity
}

// snapshotFidelity renders a snapshot policy for error messages.
func snapshotFidelity(sc *SnapshotConfig) string {
	if sc == nil {
		return "<nil>"
	}
	return sc.PreferredFidelity
}

// equalWorkerSelector compares two worker selector maps (nil vs empty are
// equal — the render normalizes an empty selector to an empty map).
func equalWorkerSelector(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}

// equalProbe compares two wakeup probes for identical HTTP GET specs.
func equalProbe(a, b *WakeupProbe) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if (a.HTTPGet == nil) != (b.HTTPGet == nil) {
		return false
	}
	if a.HTTPGet == nil {
		return true
	}
	return a.HTTPGet.Path == b.HTTPGet.Path &&
		a.HTTPGet.Port == b.HTTPGet.Port &&
		a.HTTPGet.TimeoutSeconds == b.HTTPGet.TimeoutSeconds
}

// containerEnvValue returns the value of the named env var in c, with ok
// set when it is present.
func containerEnvValue(c *Container, name string) (string, bool) {
	if c == nil {
		return "", false
	}
	for _, e := range c.Env {
		if e == nil {
			continue // verifyRevision's anomaly gate rejects these before adoption
		}
		if e.Name == name {
			return e.Value, true
		}
	}
	return "", false
}

// equalEgressPolicy compares two egress policy templates on their
// rendered rules (the only golden-egress surface the PoC sets).
func equalEgressPolicy(a, b *EgressPolicyTemplate) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if len(a.Rules) != len(b.Rules) {
		return false
	}
	for i, ra := range a.Rules {
		rb := b.Rules[i]
		if (ra.HTTPS == nil) != (rb.HTTPS == nil) {
			return false
		}
		if ra.HTTPS == nil {
			continue
		}
		if len(ra.HTTPS.HostPatterns) != len(rb.HTTPS.HostPatterns) {
			return false
		}
		for j, pa := range ra.HTTPS.HostPatterns {
			if pa != rb.HTTPS.HostPatterns[j] {
				return false
			}
		}
	}
	return true
}

// egressPatterns renders a policy's host patterns for error detail.
func egressPatterns(p *EgressPolicyTemplate) string {
	if p == nil {
		return "none"
	}
	patterns := make([]string, 0, len(p.Rules))
	for _, r := range p.Rules {
		if r.HTTPS != nil {
			patterns = append(patterns, strings.Join(r.HTTPS.HostPatterns, ","))
		}
	}
	return "[" + strings.Join(patterns, "; ") + "]"
}

// compile renders the ActorTemplate spec for c. It is deterministic: the
// same (config, cfg) pair renders byte-identical templates, which is what
// the golden tests pin.
func (tc *TemplateCompiler) compile(c StableConfig, digest, name, dialCred string) *ActorTemplate {
	env := []*EnvVar{
		{Name: "MULTICA_AGENT_CONFIG_JSON", Value: CanonicalStableConfig(c)},
		// The shim listener contract (contract.md §1): the ACP server the
		// agent connects to inside the actor. Fixed values keep the probe
		// and dial side simple for the PoC.
		{Name: "MULTICA_ACP_WS_PORT", Value: acpWSPort},
		// The dial credential (B1, round-3 review): provisioned out-of-band
		// in the template env so the shim can verify the upgrade's
		// Authorization header against it (contract.md §1). The value is
		// derived from the per-profile bridge secret (SUBSTRATE_DIALCRED_KEY,
		// SUBSTRATE_DIALCRED_EPOCH) — identical on every compile of the same
		// revision, so the verify-on-reuse comparison treats it like any
		// other env value (no exemption, no first-mint-wins adoption).
		{Name: dialCredentialEnvName, Value: dialCred},
	}
	// No agent custom env here (W5): env is per-run and rides the WS
	// handshake run_env, so an immutable revision never persists values
	// that may hold credentials or rotate between runs.

	mounts := []*Volume{dataVolume()}
	resources := &Resources{
		CpuMillicores: tc.cfg.actorCPUMillicores(),
		MemoryBytes:   tc.cfg.actorMemoryBytes(),
	}
	return &ActorTemplate{
		Metadata: ResourceMetadata{Name: name},
		WorkerSelector: func() map[string]string {
			if len(tc.cfg.WorkerSelector) == 0 {
				return map[string]string{}
			}
			out := make(map[string]string, len(tc.cfg.WorkerSelector))
			for k, v := range tc.cfg.WorkerSelector {
				out[k] = v
			}
			return out
		}(),
		Containers: []*Container{{
			Name:        actorContainerName,
			Image:       tc.cfg.ActorImage,
			Command:     tc.cfg.shimCommand(),
			Args:        tc.cfg.shimArgs(),
			Env:         env,
			Mounts:      mounts,
			WakeupProbe: &WakeupProbe{HTTPGet: &WakeupProbeHTTPGet{Path: "/healthz", Port: acpPort()}},
		}},
		Volumes:        []*Volume{dataVolume()},
		SnapshotConfig: &SnapshotConfig{PreferredFidelity: "SNAPSHOT_FIDELITY_VOLUMES"},
		Resources:      resources,
		GoldenEgressPolicy: &EgressPolicyTemplate{
			Rules: tc.cfg.egressRules(),
		},
	}
}

const (
	actorContainerName = "actor"
	acpWSPort          = "9750"
)

// acpPort returns the numeric ACP WebSocket port (probe target).
func acpPort() int { return 9750 }

// dataVolume is the per-issue durable workdir volume shared by the
// container mount and the template volume list (proto requires both).
func dataVolume() *Volume {
	return &Volume{Name: "data", DurableDir: &DurableDirVolumeSource{Path: "/data"}}
}

// Actor accessors used by compile (defaults live on Config to keep the
// golden tests readable).

func (c *Config) actorCPUMillicores() int64 {
	if c.ActorCPUMillicores != 0 {
		return c.ActorCPUMillicores
	}
	return 2000
}

func (c *Config) actorMemoryBytes() int64 {
	if c.ActorMemoryBytes != 0 {
		return c.ActorMemoryBytes
	}
	return int64(4) << 30
}

func (c *Config) shimCommand() []string {
	if len(c.ShimCommand) > 0 {
		return c.ShimCommand
	}
	return []string{"/usr/local/bin/multica-shim"}
}

func (c *Config) shimArgs() []string {
	if c.ShimArgs != nil {
		return c.ShimArgs
	}
	return []string{"serve"}
}

// egressRules renders the template's golden egress baseline (W2):
// default-deny. The Multica server host — the only destination a run's
// daemon API needs — is the always-present baseline; EgressAllowHosts
// adds explicit host patterns, and the literal "*" is accepted only as an
// explicit opt-in. Compile validates the policy first and fails closed.
func (c *Config) egressRules() []*EgressRule {
	patterns, err := c.effectiveEgressPatterns()
	if err != nil {
		// Unreachable through Compile (which validates first); render the
		// baseline as empty so a direct DigestFor call still works.
		patterns = nil
	}
	return []*EgressRule{{HTTPS: &EgressHTTPSRule{HostPatterns: patterns}}}
}

// effectiveEgressPatterns returns the effective host patterns: the
// Multica server host baseline plus the configured patterns (default-
// deny; "*" only as explicit opt-in). It fails closed with
// ErrEgressInvalid when the server URL is unusable or a configured
// pattern is not a valid host pattern.
func (c *Config) effectiveEgressPatterns() ([]string, error) {
	patterns := make([]string, 0, len(c.EgressAllowHosts)+1)
	if c.ServerURL == "" {
		return nil, fmt.Errorf("%w: server URL is required for the egress baseline", ErrEgressInvalid)
	}
	host, err := hostOf(c.ServerURL)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrEgressInvalid, err)
	}
	patterns = append(patterns, host)
	if err := validateEgressPatterns(c.EgressAllowHosts); err != nil {
		return nil, err
	}
	return append(patterns, c.EgressAllowHosts...), nil
}

// validateEgressPatterns checks each pattern is the explicit "*" opt-in
// or a hostname pattern (an optional leading "*.", then a dotted host:
// no scheme, path, whitespace or bare TLD).
func validateEgressPatterns(patterns []string) error {
	for _, p := range patterns {
		if p == "*" {
			continue
		}
		host := p
		if strings.HasPrefix(p, "*.") {
			host = p[len("*."):]
		}
		if host == "" || strings.ContainsAny(host, "/ \t\n") || strings.Contains(host, "://") || !strings.Contains(host, ".") {
			return fmt.Errorf("%w: invalid egress host pattern %q (use a dotted host name, or * to opt in)", ErrEgressInvalid, p)
		}
	}
	return nil
}

// hostOf extracts the hostname of an http(s) URL, rejecting empty hosts.
func hostOf(rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("parse URL %q: %w", rawURL, err)
	}
	if u.Hostname() == "" {
		return "", fmt.Errorf("URL %q has no host", rawURL)
	}
	return u.Hostname(), nil
}
