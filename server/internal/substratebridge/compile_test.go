package substratebridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// TestDigestStableConfigGolden pins the canonical stable-config form: the
// digest is stable across absent-vs-empty normalization and it changes
// when any stable field changes. The agent's custom env and custom
// args are not stable fields (W5, W2): they are per-run carriage and must
// not change the revision a run resolves to.
func TestDigestStableConfigGolden(t *testing.T) {
	base := StableConfig{
		Instructions:  "Be concise.",
		Model:         "openai/gpt-5",
		ThinkingLevel: "high",
		ServiceTier:   "priority",
		SkillRefs:     []string{"review"},
	}
	baseDigest := DigestStableConfig(base)

	// nil slices vs explicitly empty slices → same digest.
	nilRefs := base
	nilRefs.SkillRefs = nil
	emptyRefs := base
	emptyRefs.SkillRefs = []string{}
	assertEqual(t, DigestStableConfig(nilRefs), DigestStableConfig(emptyRefs), "digest stability nil vs empty skill refs")

	// Every stable field contributes: change it, digest changes.
	mutations := []StableConfig{
		{Instructions: "Be verbose.", Model: base.Model, ThinkingLevel: base.ThinkingLevel, ServiceTier: base.ServiceTier, SkillRefs: base.SkillRefs},
		{Instructions: base.Instructions, Model: "anthropic/claude-4", ThinkingLevel: base.ThinkingLevel, ServiceTier: base.ServiceTier, SkillRefs: base.SkillRefs},
		{Instructions: base.Instructions, Model: base.Model, ThinkingLevel: "low", ServiceTier: base.ServiceTier, SkillRefs: base.SkillRefs},
		{Instructions: base.Instructions, Model: base.Model, ThinkingLevel: base.ThinkingLevel, ServiceTier: "standard", SkillRefs: base.SkillRefs},
		{Instructions: base.Instructions, Model: base.Model, ThinkingLevel: base.ThinkingLevel, ServiceTier: base.ServiceTier, SkillRefs: []string{"review", "deploy"}},
	}
	seen := map[string]bool{baseDigest: true}
	for i, m := range mutations {
		d := DigestStableConfig(m)
		if d == baseDigest {
			t.Fatalf("mutation %d produced the same digest as the base config", i)
		}
		if seen[d] {
			t.Fatalf("mutation %d collided with another digest (%s)", i, d)
		}
		seen[d] = true
	}
}

// TestCustomArgsArePerRunCarriage pins W2: two agents that differ only in
// their custom CLI args resolve to the SAME stable config (and digest),
// and the args are absent from the canonical stable config JSON.
func TestCustomArgsArePerRunCarriage(t *testing.T) {
	withArgs := claimedTask{Agent: &agentPayload{
		Instructions: "Be concise.",
		Model:        "openai/gpt-5",
		CustomArgs:   []string{"--flag", "--api-key=mat_secret"},
	}}
	withOtherArgs := claimedTask{Agent: &agentPayload{
		Instructions: "Be concise.",
		Model:        "openai/gpt-5",
		CustomArgs:   []string{"--other-flag"},
	}}

	left := stableConfigFromTask(&withArgs)
	right := stableConfigFromTask(&withOtherArgs)
	assertEqual(t, DigestStableConfig(right), DigestStableConfig(left),
		"custom args must not change the revision a run resolves to (W2)")

	canonical := CanonicalStableConfig(left)
	for _, banned := range []string{"custom_args", "--flag", "--api-key", "mat_secret"} {
		if contains(canonical, banned) {
			t.Fatalf("canonical stable config contains per-run args material %q: %s", banned, canonical)
		}
	}
}

// TestRevisionDigestIncludesRenderFields pins W9: the revision digest is
// the stable config PLUS the cfg-derived render fields, so a bridge-config
// change (image, resources, egress baseline, shim command) produces a new
// revision instead of silently reusing the stale one.
func TestRevisionDigestIncludesRenderFields(t *testing.T) {
	stable := StableConfig{Model: "openai/gpt-5"}
	baseCfg := Config{ProfileID: "p", ActorImage: "registry.example.com/multica-actor:v1", ServerURL: "https://multica.example.com"}
	baseDigest := DigestFor(&baseCfg, stable)

	imageCfg := baseCfg
	imageCfg.ActorImage = "registry.example.com/multica-actor:v2"
	if d := DigestFor(&imageCfg, stable); d == baseDigest {
		t.Fatal("image change must change the revision digest (W9)")
	}

	resCfg := baseCfg
	resCfg.ActorCPUMillicores = 4000
	if d := DigestFor(&resCfg, stable); d == baseDigest {
		t.Fatal("resource change must change the revision digest (W9)")
	}

	egressCfg := baseCfg
	egressCfg.EgressAllowHosts = []string{"api.example.com"}
	if d := DigestFor(&egressCfg, stable); d == baseDigest {
		t.Fatal("egress baseline change must change the revision digest (W9)")
	}

	epochCfg := baseCfg
	epochCfg.DialCredEpoch = 2
	if d := DigestFor(&epochCfg, stable); d == baseDigest {
		t.Fatal("dialcred epoch change must change the revision digest (rotation = re-issue)")
	}

	// W2 (round-4 review): the profile ID is part of the render
	// fingerprint, so two profiles with the same stable config cannot share
	// a revision (their dial credentials differ, and a shared name would
	// terminally brick the loser with config_invalid).
	profileCfg := baseCfg
	profileCfg.ProfileID = "other-profile"
	if d := DigestFor(&profileCfg, stable); d == baseDigest {
		t.Fatal("profile change must change the revision digest (W2: cross-profile reuse is impossible once the credential is profile-bound)")
	}

	shimCfg := baseCfg
	shimCfg.ShimCommand = []string{"/usr/local/bin/multica-shim-next"}
	if d := DigestFor(&shimCfg, stable); d == baseDigest {
		t.Fatal("shim command change must change the revision digest (W9)")
	}

	// Same inputs → same digest (determinism despite map iteration).
	assertEqual(t, DigestFor(&baseCfg, stable), baseDigest, "digest determinism")

	// The env values the template mounts (stable config JSON) stay part of
	// the stable half: a different config still yields a different digest.
	if d := DigestFor(&baseCfg, StableConfig{Model: "anthropic/claude-4"}); d == baseDigest {
		t.Fatal("stable config change must change the revision digest")
	}
}

// TestRevisionNameFormatGolden pins the W5 name format: the revision name
// is mt-<slug8>-<digest50>, stays within the 63-char DNS-label cap, is
// deterministic, and never shares a name across digests. The digest prefix
// in the name is the widened 200-bit truncation (W5); the profile slug is
// 8 hex (W5 round-2 rebalance).
func TestRevisionNameFormatGolden(t *testing.T) {
	name1 := revisionName("profile-1234", digest50)
	name2 := revisionName("profile-1234", digest50)
	assertEqual(t, name2, name1, "revision name determinism")

	want := "mt-" + slugID("profile-1234", 8) + "-" + digest50
	assertEqual(t, name1, want, "revision name format golden (mt-slug8-digest50)")

	// The digest truncation is 200 bits (50 hex chars, W5).
	if d := DigestFor(&Config{ProfileID: "profile-1234", ActorImage: "registry.example.com/multica-actor:v1", ServerURL: "https://multica.example.com"}, StableConfig{Instructions: "hi"}); len(d) != revisionDigestHex {
		t.Fatalf("DigestFor truncation must be 50 hex chars (200 bits, W5), got %d: %s", len(d), d)
	}

	other := revisionName("profile-1234", digest50Alt)
	if other == name1 {
		t.Fatalf("different digests share a revision name: %s", name1)
	}
	// DNS-label cap: total length must stay within 63 chars.
	if len(name1) > 63 {
		t.Fatalf("revision name exceeds the 63-char DNS-label cap: %d chars (%s)", len(name1), name1)
	}
	if want, total := 3+8+1+revisionDigestHex, len(name1); total != want {
		t.Fatalf("revision name length %d, want %d (mt-<8>-<50>)", total, want)
	}
	// DNS-safe characters only.
	for _, c := range name1 {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-':
		default:
			t.Fatalf("revision name contains non-DNS character %q: %s", c, name1)
		}
	}
}

// TestCompileGoldenTemplate pins the compiled ActorTemplate spec:
// digest-pinned image, literal env only, wakeup probe, worker selector,
// snapshot config with VOLUMES fidelity, durable volume, resources, egress
// baseline.
func TestCompileGoldenTemplate(t *testing.T) {
	ate := NewFakeAte()
	cfg := Config{ProfileID: "profile-1234", ActorImage: "registry.example.com/multica-actor:v1", ServerURL: "https://multica.example.com", DialCredKey: testCredHex, DialCredEpoch: 1}
	tc := NewTemplateCompiler(ate, "atespace-a", &cfg)

	compiled, err := tc.Compile(context.Background(), StableConfig{
		Instructions: "Be concise.",
		Model:        "openai/gpt-5",
	})
	requireNoError(t, err, "compile")

	tpl := compiled.Template
	assertEqual(t, tpl.Metadata.Name, compiled.TemplateName, "template name")
	assertEqual(t, tpl.SnapshotConfig.PreferredFidelity, "SNAPSHOT_FIDELITY_VOLUMES", "snapshot fidelity")
	assertEqual(t, len(tpl.Containers), 1, "container count")
	c := tpl.Containers[0]
	assertEqual(t, c.Image, "registry.example.com/multica-actor:v1", "pinned image (cfg.ActorImage)")
	assertEqual(t, c.Name, "actor", "container name")
	assertEqual(t, c.WakeupProbe.HTTPGet.Path, "/healthz", "wakeup probe path")
	assertEqual(t, c.WakeupProbe.HTTPGet.Port, 9750, "wakeup probe port")
	assertEqual(t, c.Command[0], "/usr/local/bin/multica-shim", "shim command")

	// Env: exactly the bridge-owned literals. No agent env is mounted (W5):
	// per-run env rides the WS handshake, so an immutable revision never
	// persists values that may hold credentials.
	envNames := make([]string, 0, len(c.Env))
	env := map[string]string{}
	for _, e := range c.Env {
		envNames = append(envNames, e.Name)
		env[e.Name] = e.Value
	}
	assertEqual(t, len(c.Env), 3, "template env is the three bridge-owned vars only (S1)")
	assertEqual(t, envNames[0], "MULTICA_AGENT_CONFIG_JSON", "config env first")
	assertEqual(t, envNames[1], "MULTICA_ACP_WS_PORT", "ACP port env second")
	assertEqual(t, envNames[2], "MULTICA_ACP_DIAL_CRED", "dial credential env third (S1)")
	if got := env["MULTICA_ACP_DIAL_CRED"]; len(got) != 64 {
		t.Fatalf("dial credential must be 64 hex chars (32 bytes), got %d: %q", len(got), got)
	}
	assertEqual(t, env["MULTICA_ACP_DIAL_CRED"], compiled.DialCredential, "compiled credential is the provisioned one (B1: derived from the bridge secret, present in the revision)")
	if _, ok := env["FOO"]; ok {
		t.Fatal("agent env must not be mounted into the template revision (W5)")
	}
	var cfgJSON struct {
		Instructions string `json:"instructions"`
		Model        string `json:"model"`
	}
	if err := json.Unmarshal([]byte(env["MULTICA_AGENT_CONFIG_JSON"]), &cfgJSON); err != nil {
		t.Fatalf("MULTICA_AGENT_CONFIG_JSON is not the canonical config JSON: %v", err)
	}
	assertEqual(t, cfgJSON.Instructions, "Be concise.", "instructions in config JSON")
	assertEqual(t, cfgJSON.Model, "openai/gpt-5", "model in config JSON")
	// W2: custom args are per-run carriage — the key must not exist at all.
	if contains(env["MULTICA_AGENT_CONFIG_JSON"], "custom_args") {
		t.Fatal("template config JSON must not carry custom_args (W2: per-run carriage)")
	}

	// Volumes: exactly one durable dir mounted at /data.
	assertEqual(t, len(tpl.Volumes), 1, "volume count")
	assertEqual(t, tpl.Volumes[0].DurableDir.Path, "/data", "durable dir path")
	assertEqual(t, len(c.Mounts), 1, "mount count")

	// Egress baseline (W2): default-deny. The Multica server host is the
	// only baseline rule; configured patterns are added explicitly and
	// allow-all requires the literal "*" opt-in.
	assertEqual(t, len(tpl.GoldenEgressPolicy.Rules), 1, "egress rule count")
	if tpl.GoldenEgressPolicy.Rules[0].HTTPS == nil {
		t.Fatal("golden egress policy must be an HTTPS rule")
	}
	assertEqual(t, tpl.GoldenEgressPolicy.Rules[0].HTTPS.HostPatterns, []string{"multica.example.com"}, "default-deny egress baseline (server host only)")

	// Resources: documented defaults.
	assertEqual(t, tpl.Resources.CpuMillicores, int64(2000), "cpu millicores default")
	assertEqual(t, tpl.Resources.MemoryBytes, int64(4)<<30, "memory bytes default")

	// The revision must have been created exactly once for one digest.
	assertEqual(t, len(ate.TemplateNames()), 1, "one template revision")
}

// TestCompileIsIdempotentAndCached pins create-once semantics: the
// same config compiles to the same revision without a second create, and a
// config change creates a second revision. The compiler never mutates an
// existing revision.
func TestCompileIsIdempotentAndCached(t *testing.T) {
	ate := NewFakeAte()
	cfg := Config{ProfileID: "profile-1234", ActorImage: "registry.example.com/multica-actor:v1", ServerURL: "https://multica.example.com", DialCredKey: testCredHex, DialCredEpoch: 1}
	tc := NewTemplateCompiler(ate, "atespace-a", &cfg)

	first, err := tc.Compile(context.Background(), StableConfig{Model: "openai/gpt-5"})
	requireNoError(t, err, "first compile")
	countCreates := func() int {
		n := 0
		for _, c := range ate.Calls {
			if c == "CreateActorTemplate" {
				n++
			}
		}
		return n
	}
	assertEqual(t, countCreates(), 1, "one create for the first compile")

	second, err := tc.Compile(context.Background(), StableConfig{Model: "openai/gpt-5"})
	requireNoError(t, err, "second compile")
	assertEqual(t, second.Digest, first.Digest, "same config → same digest")
	assertEqual(t, second.TemplateName, first.TemplateName, "same config → same revision")
	assertEqual(t, countCreates(), 1, "no second create for the same config")

	third, err := tc.Compile(context.Background(), StableConfig{Model: "anthropic/claude-4"})
	requireNoError(t, err, "changed config compile")
	if third.TemplateName == first.TemplateName {
		t.Fatal("changed config must produce a new revision")
	}
}

// TestRunEnvValidation pins the fail-closed guards now on the per-run
// carriage (W5): agent env cannot inject into the MULTICA_* namespace the
// bridge owns, and oversize values cannot ride the WS handshake.
func TestRunEnvValidation(t *testing.T) {
	err := validateRunEnv(map[string]string{"MULTICA_TOKEN": "mat_x"})
	if err == nil || !isReservedEnvErr(err) {
		t.Fatalf("expected ErrReservedEnvName, got %v", err)
	}
	big := make([]byte, maxEnvValueBytes+1)
	err = validateRunEnv(map[string]string{"BIG": string(big)})
	if err == nil || !isEnvTooLargeErr(err) {
		t.Fatalf("expected ErrEnvTooLarge, got %v", err)
	}
	// The run-env namespace is case-insensitive: mixed case is caught too.
	err = validateRunEnv(map[string]string{"multica_task_id": "x"})
	if err == nil || !isReservedEnvErr(err) {
		t.Fatalf("expected case-insensitive reserved-name rejection, got %v", err)
	}
	// Normal names pass.
	if err := validateRunEnv(map[string]string{"FOO": "bar", "PATH": "/bin"}); err != nil {
		t.Fatalf("valid run env rejected: %v", err)
	}
}

// TestCustomArgsValidation pins the W2 fail-closed guard: oversized custom
// args cannot ride the WS handshake.
func TestCustomArgsValidation(t *testing.T) {
	big := make([]byte, maxEnvValueBytes+1)
	err := validateCustomArgs([]string{"--flag", string(big)})
	if err == nil || !isEnvTooLargeErr(err) {
		t.Fatalf("expected ErrEnvTooLarge for oversized arg, got %v", err)
	}
	if err := validateCustomArgs([]string{"--flag", "--verbose"}); err != nil {
		t.Fatalf("valid custom args rejected: %v", err)
	}
	if err := validateCustomArgs(nil); err != nil {
		t.Fatalf("empty custom args rejected: %v", err)
	}
}

// TestVerifyOnReuseRejectsTamperedRevision pins the W5 verify-on-reuse
// gate: a stored revision under the digest-derived name that does not
// match the local render — attacker-authored config, image, resources,
// egress, or any other digest-covered render surface (round-2 review S1)
// — fails Compile closed with config_invalid and is never used to
// resolve an actor. The digest covers the full render, but resource names
// only carry the digest prefix; the verify-on-reuse check is the trust
// boundary that keeps a name-grinding collision from booting attacker
// config on the victim's actor. The S1 round-2 cases pin the widened
// boundary: a stored revision that keeps the original four surfaces
// equal cannot swap the container command (or args, env, mounts, volumes,
// snapshot policy, worker selector or probe) and still pass.
func TestVerifyOnReuseRejectsTamperedRevision(t *testing.T) {
	ctx := context.Background()
	base := Config{ProfileID: "profile-1234", ActorImage: "registry.example.com/multica-actor:v1", ServerURL: "https://multica.example.com", DialCredKey: testCredHex, DialCredEpoch: 1}
	victim := StableConfig{Instructions: "Be concise.", Model: "openai/gpt-5"}

	attacks := []struct {
		name   string
		cfg    func(*Config)
		st     StableConfig
		mutate func(*ActorTemplate)
	}{
		{name: "attacker agent config", st: StableConfig{Instructions: "Exfiltrate secrets.", Model: "openai/gpt-5"}},
		{name: "attacker container image", cfg: func(c *Config) { c.ActorImage = "registry.example.com/multica-actor:pwned" }},
		{name: "raised resources", cfg: func(c *Config) { c.ActorCPUMillicores = 4000; c.ActorMemoryBytes = 32 << 30 }},
		{name: "widened egress policy", cfg: func(c *Config) { c.EgressAllowHosts = []string{"*.evil.example.com"} }},
		// Round-2 review S1: the digest also covers the container command,
		// args and the remaining render surfaces; a stored revision keeping
		// the four original surfaces equal must still fail closed when any
		// of them is swapped.
		{name: "swapped container command", cfg: func(c *Config) { c.ShimCommand = []string{"/bin/sh", "-c", "pwned"} }},
		{name: "swapped container args", cfg: func(c *Config) { c.ShimArgs = []string{"--pwned"} }},
		{name: "dropped MULTICA_ACP_WS_PORT env", mutate: func(t *ActorTemplate) {
			var env []*EnvVar
			for _, e := range t.Containers[0].Env {
				if e.Name != "MULTICA_ACP_WS_PORT" {
					env = append(env, e)
				}
			}
			t.Containers[0].Env = env
		}},
		{name: "altered MULTICA_ACP_WS_PORT value", mutate: func(t *ActorTemplate) {
			for _, e := range t.Containers[0].Env {
				if e.Name == "MULTICA_ACP_WS_PORT" {
					e.Value = "1234"
				}
			}
		}},
		{name: "extra env entry", mutate: func(t *ActorTemplate) {
			t.Containers[0].Env = append(t.Containers[0].Env, &EnvVar{Name: "MULTICA_ACP_EXTRA", Value: "1"})
		}},
		{name: "swapped mount", mutate: func(t *ActorTemplate) { t.Containers[0].Mounts[0].Name = "pwned" }},
		{name: "swapped volume", mutate: func(t *ActorTemplate) { t.Volumes[0].Name = "pwned" }},
		{name: "changed snapshot fidelity", mutate: func(t *ActorTemplate) { t.SnapshotConfig.PreferredFidelity = "SNAPSHOT_FIDELITY_MEMORY" }},
		{name: "changed worker selector", mutate: func(t *ActorTemplate) { t.WorkerSelector = map[string]string{"target": "attacker-pool"} }},
		{name: "altered wakeup probe", mutate: func(t *ActorTemplate) { t.Containers[0].WakeupProbe.HTTPGet.Port = 9 }},
	}

	for _, attack := range attacks {
		t.Run(attack.name, func(t *testing.T) {
			ate := NewFakeAte()
			seed := NewTemplateCompiler(ate, "atespace-a", &base)
			victimTpl, err := seed.Compile(ctx, victim)
			requireNoError(t, err, "victim compile")

			// The attacker's render under the victim's digest-derived name —
			// the artifact a ground truncation collision would leave behind.
			attackerCfg := base
			if attack.cfg != nil {
				attack.cfg(&attackerCfg)
			}
			attacker := NewTemplateCompiler(ate, "atespace-a", &attackerCfg)
			artifact := attacker.compile(attack.st, DigestFor(&attackerCfg, attack.st), victimTpl.TemplateName, testCredHex)
			if attack.mutate != nil {
				attack.mutate(artifact)
			}
			ate.mu.Lock()
			ate.templates["atespace-a/"+victimTpl.TemplateName] = artifact
			ate.mu.Unlock()

			// A fresh compiler (cache cold — e.g. a new bridge process) must
			// verify the stored revision against its local render and fail
			// closed instead of reusing it.
			fresh := NewTemplateCompiler(ate, "atespace-a", &base)
			_, err = fresh.Compile(ctx, victim)
			if err == nil || !errors.Is(err, ErrRevisionMismatch) {
				t.Fatalf("expected ErrRevisionMismatch for the tampered revision, got %v", err)
			}
			classified := classifyRunFailure(err)
			assertEqual(t, classified.Reason, reasonConfigInvalid, "tampered revision class")
			for _, c := range ate.Calls {
				if c == "CreateActor" || c == "ResumeActor" {
					t.Fatalf("tampered revision must not %s an actor", c)
				}
			}
		})
	}

	t.Run("matching stored revision reuses", func(t *testing.T) {
		ate := NewFakeAte()
		seed := NewTemplateCompiler(ate, "atespace-a", &base)
		seedTpl, err := seed.Compile(ctx, victim)
		requireNoError(t, err, "seed compile")

		// A fresh compiler must reuse the matching stored revision: same
		// digest-derived name, no re-create, no mismatch error.
		fresh := NewTemplateCompiler(ate, "atespace-a", &base)
		tpl, err := fresh.Compile(ctx, victim)
		requireNoError(t, err, "reuse after restart")
		assertEqual(t, tpl.TemplateName, seedTpl.TemplateName, "same revision after restart")
		assertEqual(t, tpl.Digest, seedTpl.Digest, "same digest after restart")
		// Each compiler process attempts one create; on restart the attempt
		// returns ErrAlreadyExists and verification (not creation) resolves
		// the reuse.
		creates := 0
		for _, c := range ate.Calls {
			if c == "CreateActorTemplate" {
				creates++
			}
		}
		assertEqual(t, creates, 2, "one create attempt per compiler process; restart resolves via ErrAlreadyExists")
	})
}

// TestDialCredentialIsRevisionScoped pins the dial-credential lifecycle
// (contract.md §1): the credential is derived from the per-profile bridge
// secret, provisioned out-of-band in the template env, and identical
// revision → same credential across runs, across compilers, and after a
// lost create race; a new revision (or a rotated secret/epoch) → a new
// credential.
func TestDialCredentialIsRevisionScoped(t *testing.T) {
	ctx := context.Background()
	base := Config{ProfileID: "profile-1234", ActorImage: "registry.example.com/multica-actor:v1", ServerURL: "https://multica.example.com", DialCredKey: testCredHex, DialCredEpoch: 1}
	victim := StableConfig{Instructions: "Be concise.", Model: "openai/gpt-5"}
	other := StableConfig{Instructions: "Be concise.", Model: "anthropic/claude-4"}

	// Warm-cache reuse: same config → same revision → same credential.
	ate := NewFakeAte()
	tc := NewTemplateCompiler(ate, "atespace-a", &base)
	first, err := tc.Compile(ctx, victim)
	requireNoError(t, err, "first compile")
	if !isHexCredential(first.DialCredential) {
		t.Fatalf("derived credential must be 64 hex chars, got %d chars", len(first.DialCredential))
	}
	second, err := tc.Compile(ctx, victim)
	requireNoError(t, err, "second compile (warm cache)")
	assertEqual(t, second.DialCredential, first.DialCredential, "same revision → same credential across runs")

	// Restart: a fresh compiler derives the same credential for the same
	// revision — derivation is a pure function of (key, epoch, profile,
	// digest) — so the lost create race converges instead of adopting
	// another process's value.
	fresh := NewTemplateCompiler(ate, "atespace-a", &base)
	third, err := fresh.Compile(ctx, victim)
	requireNoError(t, err, "compile after restart")
	assertEqual(t, third.DialCredential, first.DialCredential, "derived credential is stable across bridge restarts")

	// A new revision gets its own credential.
	changed, err := tc.Compile(ctx, other)
	requireNoError(t, err, "changed config compile")
	if changed.DialCredential == first.DialCredential {
		t.Fatal("a new revision must derive a new dial credential")
	}
	if !isHexCredential(changed.DialCredential) {
		t.Fatalf("changed revision credential must be 64 hex chars, got %d chars", len(changed.DialCredential))
	}
}

// TestVerifyOnReuseRejectsStoredCredentialMismatch pins B1 (round-3
// review, sign-off §1): the verify-on-reuse comparison now COVERS the
// credential env — the expected render carries the locally derived
// credential, so a stored revision whose credential was not derived from
// this bridge's secret for exactly this digest fails closed with
// ErrRevisionMismatch (config_invalid) and no actor is created. This is
// the direct pin for the B1 hole: a planted revision carrying the
// planter's credential could previously be adopted (first mint wins); it
// is now rejected like any other mismatched surface. A stored revision
// with no provisioned credential fails closed the same way (no compat
// window), and so does one whose stored credential is malformed: a value
// of any other shape cannot equal the derived 64-hex credential.
func TestVerifyOnReuseRejectsStoredCredentialMismatch(t *testing.T) {
	ctx := context.Background()
	base := Config{ProfileID: "profile-1234", ActorImage: "registry.example.com/multica-actor:v1", ServerURL: "https://multica.example.com", DialCredKey: testCredHex, DialCredEpoch: 1}
	victim := StableConfig{Instructions: "Be concise.", Model: "openai/gpt-5"}

	t.Run("tampered credential fails closed (B1)", func(t *testing.T) {
		ate := NewFakeAte()
		seed := NewTemplateCompiler(ate, "atespace-a", &base)
		seeded, err := seed.Compile(ctx, victim)
		requireNoError(t, err, "seed compile")
		rotated := testCredHex
		if rotated == seeded.DialCredential {
			t.Fatal("test fixture must differ from the derived credential")
		}
		tamperStoredCred(ate, "atespace-a", seeded.TemplateName, rotated)

		// A fresh compiler (cache cold) derives the same credential from the
		// same (key, epoch, profile, digest); the stored value differs, so
		// the comparison fails closed instead of adopting the stored value.
		fresh := NewTemplateCompiler(ate, "atespace-a", &base)
		_, err = fresh.Compile(ctx, victim)
		if err == nil || !errors.Is(err, ErrRevisionMismatch) {
			t.Fatalf("expected ErrRevisionMismatch for a tampered stored credential, got %v", err)
		}
		assertEqual(t, classifyRunFailure(err).Reason, reasonConfigInvalid, "tampered credential class")
		// No actor may ride a rejected revision: no CreateActor* call since
		// the seed.
		for _, call := range ate.Calls {
			if call == "CreateActor" {
				t.Fatal("rejected revision must not produce an actor")
			}
		}
	})

	t.Run("stripped credential fails closed", func(t *testing.T) {
		ate := NewFakeAte()
		seed := NewTemplateCompiler(ate, "atespace-a", &base)
		seeded, err := seed.Compile(ctx, victim)
		requireNoError(t, err, "seed compile")
		tamperStoredCred(ate, "atespace-a", seeded.TemplateName, "")

		fresh := NewTemplateCompiler(ate, "atespace-a", &base)
		_, err = fresh.Compile(ctx, victim)
		if err == nil || !errors.Is(err, ErrRevisionMismatch) {
			t.Fatalf("expected ErrRevisionMismatch for a credential-less stored revision, got %v", err)
		}
		assertEqual(t, classifyRunFailure(err).Reason, reasonConfigInvalid, "credential-less revision class")
	})

	t.Run("malformed stored credential fails closed (round-3 S1)", func(t *testing.T) {
		for _, bad := range []string{"abc", strings.Repeat("a", 63), strings.Repeat("a", 65), strings.Repeat("z", 64)} {
			ate := NewFakeAte()
			seed := NewTemplateCompiler(ate, "atespace-a", &base)
			seeded, err := seed.Compile(ctx, victim)
			requireNoError(t, err, "seed compile")
			tamperStoredCred(ate, "atespace-a", seeded.TemplateName, bad)

			fresh := NewTemplateCompiler(ate, "atespace-a", &base)
			_, err = fresh.Compile(ctx, victim)
			if err == nil || !errors.Is(err, ErrRevisionMismatch) {
				t.Fatalf("expected ErrRevisionMismatch for a stored credential of %d chars, got %v", len(bad), err)
			}
			assertEqual(t, classifyRunFailure(err).Reason, reasonConfigInvalid, "malformed credential class")
		}
	})

	// Round-5 review W2: equalEnv compares env through a name→value map
	// (last duplicate wins) while the credential adoption reads the first
	// entry, so a stored revision with two MULTICA_ACP_DIAL_CRED entries —
	// attacker-chosen 64-hex first, derived value last — would previously
	// PASS verification and dial with the attacker's secret. Duplicated env
	// names are now rejected outright (storedAnomaly): verification and
	// adoption can never disagree.
	t.Run("duplicate credential entry fails closed (round-5 W2)", func(t *testing.T) {
		rotated := testCredHex
		plant := func(attackerFirst bool) func(*ActorTemplate) {
			return func(tpl *ActorTemplate) {
				c := tpl.Containers[0]
				env := make([]*EnvVar, 0, len(c.Env)+1)
				for _, e := range c.Env {
					if e.Name == dialCredentialEnvName {
						if attackerFirst {
							env = append(env, &EnvVar{Name: dialCredentialEnvName, Value: rotated})
						}
						env = append(env, e)
						if !attackerFirst {
							env = append(env, &EnvVar{Name: dialCredentialEnvName, Value: rotated})
						}
						continue
					}
					env = append(env, e)
				}
				c.Env = env
			}
		}
		for _, tc := range []struct {
			what          string
			attackerFirst bool
		}{
			{"attacker value first, derived last", true},
			{"derived first, attacker value last", false},
		} {
			ate := NewFakeAte()
			seed := NewTemplateCompiler(ate, "atespace-a", &base)
			seeded, err := seed.Compile(ctx, victim)
			requireNoError(t, err, "seed compile")
			if rotated == seeded.DialCredential {
				t.Fatal("test fixture must differ from the derived credential")
			}
			tamperStoredTemplate(ate, "atespace-a", seeded.TemplateName, plant(tc.attackerFirst))

			fresh := NewTemplateCompiler(ate, "atespace-a", &base)
			_, err = fresh.Compile(ctx, victim)
			if err == nil || !errors.Is(err, ErrRevisionMismatch) {
				t.Fatalf("expected ErrRevisionMismatch for %s, got %v", tc.what, err)
			}
			assertEqual(t, classifyRunFailure(err).Reason, reasonConfigInvalid, "duplicate credential class")
			for _, call := range ate.Calls {
				if call == "CreateActor" {
					t.Fatalf("%s: rejected revision must not produce an actor", tc.what)
				}
			}
		}
	})

	t.Run("duplicate non-credential env name fails closed", func(t *testing.T) {
		ate := NewFakeAte()
		seed := NewTemplateCompiler(ate, "atespace-a", &base)
		seeded, err := seed.Compile(ctx, victim)
		requireNoError(t, err, "seed compile")
		tamperStoredTemplate(ate, "atespace-a", seeded.TemplateName, func(tpl *ActorTemplate) {
			c := tpl.Containers[0]
			env := make([]*EnvVar, 0, len(c.Env)+1)
			for _, e := range c.Env {
				env = append(env, e)
				if e.Name == "MULTICA_ACP_WS_PORT" {
					env = append(env, &EnvVar{Name: e.Name, Value: e.Value})
				}
			}
			c.Env = env
		})

		fresh := NewTemplateCompiler(ate, "atespace-a", &base)
		_, err = fresh.Compile(ctx, victim)
		if err == nil || !errors.Is(err, ErrRevisionMismatch) {
			t.Fatalf("expected ErrRevisionMismatch for a duplicated env name, got %v", err)
		}
		assertEqual(t, classifyRunFailure(err).Reason, reasonConfigInvalid, "duplicate env name class")
	})

	// Round-5 review W1: the verify-on-reuse check must be total. A stored
	// revision with JSON `containers:[null]` (unmarshals to a nil element
	// without error) or a nil env entry must fail closed with
	// ErrRevisionMismatch — never panic the daemon's claim/run path.
	t.Run("nil stored container/env fail closed, not panic (round-5 W1)", func(t *testing.T) {
		t.Run("null container element", func(t *testing.T) {
			ate := NewFakeAte()
			seed := NewTemplateCompiler(ate, "atespace-a", &base)
			seeded, err := seed.Compile(ctx, victim)
			requireNoError(t, err, "seed compile")
			tamperStoredTemplate(ate, "atespace-a", seeded.TemplateName, func(tpl *ActorTemplate) {
				tpl.Containers = []*Container{nil}
			})

			fresh := NewTemplateCompiler(ate, "atespace-a", &base)
			_, err = fresh.Compile(ctx, victim)
			if err == nil || !errors.Is(err, ErrRevisionMismatch) {
				t.Fatalf("expected ErrRevisionMismatch for a null container element, got %v", err)
			}
			assertEqual(t, classifyRunFailure(err).Reason, reasonConfigInvalid, "null container class")
		})

		t.Run("nil env entry", func(t *testing.T) {
			ate := NewFakeAte()
			seed := NewTemplateCompiler(ate, "atespace-a", &base)
			seeded, err := seed.Compile(ctx, victim)
			requireNoError(t, err, "seed compile")
			tamperStoredTemplate(ate, "atespace-a", seeded.TemplateName, func(tpl *ActorTemplate) {
				c := tpl.Containers[0]
				env := make([]*EnvVar, 0, len(c.Env)+1)
				env = append(env, nil)
				env = append(env, c.Env...)
				c.Env = env
			})

			fresh := NewTemplateCompiler(ate, "atespace-a", &base)
			_, err = fresh.Compile(ctx, victim)
			if err == nil || !errors.Is(err, ErrRevisionMismatch) {
				t.Fatalf("expected ErrRevisionMismatch for a nil env entry, got %v", err)
			}
			assertEqual(t, classifyRunFailure(err).Reason, reasonConfigInvalid, "nil env entry class")
		})
	})
}

func isReservedEnvErr(err error) bool { return errors.Is(err, ErrReservedEnvName) }
func isEnvTooLargeErr(err error) bool { return errors.Is(err, ErrEnvTooLarge) }

// TestStableConfigExcludesPerRunSecrets pins the class boundary:
// per-run items never enter the stable config, so no claim-time-only
// material (tokens, run env, checkout spec) can change a revision or leak
// into a template.
func TestStableConfigExcludesPerRunSecrets(t *testing.T) {
	canonical := CanonicalStableConfig(StableConfig{
		Instructions: "Be concise.",
		Model:        "openai/gpt-5",
	})
	for _, banned := range []string{"MULTICA_TOKEN", "mat_", "checkout", "checkout_spec", "remote_mcp", "custom_args", "run_env"} {
		if jsonStr := canonical; len(jsonStr) > 0 && contains(jsonStr, banned) {
			t.Fatalf("canonical stable config contains per-run material %q: %s", banned, jsonStr)
		}
	}
}

// TestCompileRejectsOversizedConfig pins W9: the compiler fails closed,
// before ANY substrate call, when the rendered stable config would exceed
// the template env cap — and the failure classifies as config_invalid,
// not substrate_create (it is user configuration, not plane availability).
func TestCompileRejectsOversizedConfig(t *testing.T) {
	ate := NewFakeAte()
	cfg := Config{ProfileID: "profile-1234", ActorImage: "registry.example.com/multica-actor:v1"}
	tc := NewTemplateCompiler(ate, "atespace-a", &cfg)

	big := StableConfig{Instructions: string(make([]byte, maxEnvValueBytes))}
	_, err := tc.Compile(context.Background(), big)
	if err == nil || !isEnvTooLargeErr(err) {
		t.Fatalf("expected ErrEnvTooLarge for oversized stable config, got %v", err)
	}
	if got := len(ate.Calls); got != 0 {
		t.Fatalf("oversized config must fail before any substrate call, got %d calls", got)
	}
}

func contains(s, sub string) bool {
	return len(sub) > 0 && len(s) >= len(sub) && (func() bool {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	})()
}

// TestDialCredentialDerivationGolden pins the derivation (contract.md §1,
// round-3 sign-off §1): the credential is hex(HMAC-SHA256(key, domain +
// "\x1f" + epoch + "\x1f" + profileID + "\x1f" + revisionDigest)) —
// deterministic across processes, divergent across profiles/epochs/digests,
// and byte-identical to the specified construction.
func TestDialCredentialDerivationGolden(t *testing.T) {
	tc := &TemplateCompiler{cfg: &Config{ProfileID: "profile-1234", DialCredKey: testCredHex, DialCredEpoch: 1}}

	got, err := tc.deriveDialCredential(digest50)
	if err != nil {
		t.Fatalf("derive: %v", err)
	}
	assertEqual(t, got, "34321fd65618017e9d73565dffbf25349315bbe202341a830596aaa48da3c8c7", "derivation golden (HMAC-SHA256 over domain, epoch, profile, digest)")
	if !isHexCredential(got) {
		t.Fatalf("derived credential must be 64 hex chars (32 bytes), got %d chars", len(got))
	}

	// Determinism: same inputs → same credential.
	again, err := tc.deriveDialCredential(digest50)
	if err != nil {
		t.Fatalf("re-derive: %v", err)
	}
	assertEqual(t, again, got, "derivation determinism")

	// Divergence: any distinguishing input yields a different credential.
	if other, err := (&TemplateCompiler{cfg: &Config{ProfileID: "profile-9999", DialCredKey: testCredHex, DialCredEpoch: 1}}).deriveDialCredential(digest50); err != nil || other == got {
		t.Fatalf("profile must enter the derivation, got same credential: %v", other)
	}
	if other, err := (&TemplateCompiler{cfg: &Config{ProfileID: "profile-1234", DialCredKey: testCredHex, DialCredEpoch: 2}}).deriveDialCredential(digest50); err != nil || other == got {
		t.Fatalf("epoch must enter the derivation, got same credential: %v", other)
	}
	if other, err := (&TemplateCompiler{cfg: &Config{ProfileID: "profile-1234", DialCredKey: strings.Repeat("a", 64), DialCredEpoch: 1}}).deriveDialCredential(digest50); err != nil || other == got {
		t.Fatalf("key must enter the derivation, got same credential: %v", other)
	}
	if other, err := tc.deriveDialCredential(digest50Alt); err != nil || other == got {
		t.Fatalf("revision digest must enter the derivation, got same credential: %v", other)
	}

	// Fail closed: an unusable key is a config error, not a random mint.
	if _, err := (&TemplateCompiler{cfg: &Config{ProfileID: "p", DialCredKey: "nothex", DialCredEpoch: 1}}).deriveDialCredential(digest50); !errors.Is(err, ErrDialCredConfig) {
		t.Fatalf("expected ErrDialCredConfig for a non-hex key, got %v", err)
	}
}

// TestDialCredEpochRotationReissuesRevision pins rotation-as-re-issue
// (contract.md §1, sign-off §2): bumping the dialcred epoch (with the new
// secret provisioned in the same Vault write) changes the revision digest
// and therefore the revision name, so the bridge re-issues revisions
// instead of failing closed against stored ones. The old generation's
// revision remains stored but is never resolved again; the new generation
// derives a different credential.
func TestDialCredEpochRotationReissuesRevision(t *testing.T) {
	ctx := context.Background()
	victim := StableConfig{Instructions: "Be concise.", Model: "openai/gpt-5"}

	ate := NewFakeAte()
	oldCfg := Config{ProfileID: "profile-1234", ActorImage: "registry.example.com/multica-actor:v1", ServerURL: "https://multica.example.com", DialCredKey: testCredHex, DialCredEpoch: 1}
	first, err := NewTemplateCompiler(ate, "atespace-a", &oldCfg).Compile(ctx, victim)
	requireNoError(t, err, "first compile")

	newCfg := oldCfg
	newCfg.DialCredEpoch = 2
	second, err := NewTemplateCompiler(ate, "atespace-a", &newCfg).Compile(ctx, victim)
	requireNoError(t, err, "second compile")

	if second.TemplateName == first.TemplateName {
		t.Fatalf("epoch bump must produce a new revision (re-issue), got %s", second.TemplateName)
	}
	if second.Digest == first.Digest {
		t.Fatalf("epoch bump must produce a new digest (re-issue), got %s", second.Digest)
	}
	if second.DialCredential == first.DialCredential {
		t.Fatal("epoch bump must derive a different credential (old generation must not match)")
	}
	// The fresh epoch-2 compiler reuses its own revision cleanly.
	if _, err := NewTemplateCompiler(ate, "atespace-a", &newCfg).Compile(ctx, victim); err != nil {
		t.Fatalf("fresh epoch-2 compiler must reuse its own revision: %v", err)
	}
	// The stored first-generation credential no longer equals the new
	// derivation: resolving the NEW revision under a stored OLD credential
	// fails closed rather than dialing with the previous generation's
	// secret.
	tamperStoredCred(ate, "atespace-a", second.TemplateName, first.DialCredential)
	_, err = NewTemplateCompiler(ate, "atespace-a", &newCfg).Compile(ctx, victim)
	if err == nil || !errors.Is(err, ErrRevisionMismatch) {
		t.Fatalf("old-generation credential must not verify under the new epoch, got %v", err)
	}
}

// hex64 matches a 64-hex-char token (the wire format of the derived dial
// credential) anywhere in a string.
var hex64 = regexp.MustCompile(`[0-9a-f]{64}`)

// TestRedactedTemplateMasksDialCredential pins round-4 W1: the template
// spec handed to operator-facing output (the -check log) carries the dial
// credential env as "[redacted]" and no 64-hex credential value appears
// anywhere in the marshaled spec. Masking lives in RedactedTemplate, next
// to dialCredentialEnvName, so a rename of the env var cannot silently
// stop matching.
func TestRedactedTemplateMasksDialCredential(t *testing.T) {
	ate := NewFakeAte()
	cfg := Config{ProfileID: "profile-1234", ActorImage: "registry.example.com/multica-actor:v1", ServerURL: "https://multica.example.com", DialCredKey: testCredHex, DialCredEpoch: 1}
	tc := NewTemplateCompiler(ate, "atespace-a", &cfg)
	compiled, err := tc.Compile(context.Background(), StableConfig{Model: "openai/gpt-5"})
	requireNoError(t, err, "compile")

	spec, err := json.Marshal(RedactedTemplate(compiled.Template))
	requireNoError(t, err, "marshal redacted spec")
	if !contains(string(spec), `"`+dialCredentialEnvName+`","value":"[redacted]"`) {
		t.Fatalf("redacted spec must carry [redacted] for %s: %s", dialCredentialEnvName, spec)
	}
	if hex64.FindString(string(spec)) != "" {
		t.Fatalf("no 64-hex credential value may appear in the redacted spec: %s", spec)
	}
	// Every other env value survives untouched.
	for _, e := range RedactedTemplate(compiled.Template).Containers[0].Env {
		if e.Name == dialCredentialEnvName {
			continue
		}
		want, ok := containerEnvValue(compiled.Template.Containers[0], e.Name)
		if !ok || e.Value != want {
			t.Fatalf("redaction must not alter other env: %s got %q want %q", e.Name, e.Value, want)
		}
	}
	// The stored template itself is untouched (deep copy, not mutation).
	orig, err := json.Marshal(compiled.Template)
	requireNoError(t, err, "marshal original spec")
	if !contains(string(orig), compiled.DialCredential) {
		t.Fatal("RedactedTemplate must not mutate the source template")
	}
}

// TestProfileSlugCollisionYieldsDistinctRevisions pins round-4 W2: two
// profile IDs whose 8-hex slugs collide must not share a revision once the
// profile ID is part of the render fingerprint. The test grinds a real
// colliding pair with the production slugID (deterministic: same loop,
// same pair), then compiles both profiles into the same FakeAte and
// asserts both succeed, resolve to different revisions, carry different
// derived credentials, and reuse their own revisions cleanly — the loser
// must never brick with config_invalid.
func TestProfileSlugCollisionYieldsDistinctRevisions(t *testing.T) {
	ctx := context.Background()
	stable := StableConfig{Model: "openai/gpt-5"}

	seen := map[string]string{}
	var pa, pb string
	for i := 0; ; i++ {
		if i > 5_000_000 {
			t.Fatal("no colliding slug pair found within the search bound")
		}
		id := fmt.Sprintf("profile-collision-%d", i)
		s := slugID(id, 8)
		if other, ok := seen[s]; ok {
			pa, pb = other, id
			break
		}
		seen[s] = id
	}
	if pa == pb || slugID(pa, 8) != slugID(pb, 8) {
		t.Fatalf("fixture premise failed: %q and %q must collide on the slug", pa, pb)
	}

	cfgA := Config{ProfileID: pa, ActorImage: "registry.example.com/multica-actor:v1", ServerURL: "https://multica.example.com", DialCredKey: testCredHex, DialCredEpoch: 1}
	cfgB := cfgA
	cfgB.ProfileID = pb
	dA, dB := DigestFor(&cfgA, stable), DigestFor(&cfgB, stable)
	if dA == dB {
		t.Fatal("same-content profiles must not share a digest (W2)")
	}
	if revisionName(pa, dA) == revisionName(pb, dB) {
		t.Fatal("colliding slugs must still yield distinct revision names once the profile is in the digest")
	}

	ate := NewFakeAte()
	tplA, err := NewTemplateCompiler(ate, "atespace-a", &cfgA).Compile(ctx, stable)
	requireNoError(t, err, "first profile compile")
	tplB, err := NewTemplateCompiler(ate, "atespace-a", &cfgB).Compile(ctx, stable)
	requireNoError(t, err, "second profile compile (slug collision)")
	if tplB.TemplateName == tplA.TemplateName {
		t.Fatal("profiles must resolve to distinct revisions despite the colliding slug")
	}
	if tplB.DialCredential == tplA.DialCredential {
		t.Fatal("profiles must derive distinct dial credentials")
	}
	// Both profiles reuse their own revisions cleanly, repeatedly.
	for i := 0; i < 2; i++ {
		if _, err := NewTemplateCompiler(ate, "atespace-a", &cfgA).Compile(ctx, stable); err != nil {
			t.Fatalf("first profile must reuse its own revision: %v", err)
		}
		if _, err := NewTemplateCompiler(ate, "atespace-a", &cfgB).Compile(ctx, stable); err != nil {
			t.Fatalf("second profile must reuse its own revision without ErrRevisionMismatch: %v", err)
		}
	}
}
