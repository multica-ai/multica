// substrate-runtime runs the M2 substrate bridge: a server-side daemon
// that claims tasks for a substrate runtime profile and executes them on
// Agent Substrate (ate) actors, one actor per issue, with per-issue
// session continuity across runs.
//
// M2 scope: the bridge compiles template revisions, resolves per-issue
// actors, drives the ACP-over-WebSocket session (the M3 contract,
// internal/substratebridge/contract.md), streams run messages, and maps
// failures onto Multica's retry semantics. It talks to ate through the
// AteAPI interface — M5 swaps the in-memory double for the real plane
// adapter (this binary requires ATE_URL only for validation, it does not
// dial it yet).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/multica-ai/multica/server/internal/substratebridge"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	configPath := flag.String("config", "", "JSON configuration file; supplied fields override environment variables")
	checkOnly := flag.Bool("check", false, "Validate configuration and render a template revision in-memory (FakeAte), without dialing any service")
	flag.Parse()

	cfg, err := loadConfig(*configPath, os.Getenv)
	if err != nil {
		log.Error("read bridge configuration", "error", err)
		os.Exit(1)
	}
	if err := cfg.Validate(); err != nil {
		log.Error("invalid bridge configuration", "error", err)
		os.Exit(1)
	}
	if *checkOnly {
		if err := check(cfg, log); err != nil {
			log.Error("bridge check failed", "error", err)
			os.Exit(1)
		}
		log.Info("bridge check passed: configuration valid, template render complete")
		return
	}

	ate := substratebridge.NewAteClient(substratebridge.AteClientConfig{
		BaseURL: cfg.AteURL,
		Token:   cfg.OwnerToken,
	})
	b, err := substratebridge.New(cfg, ate, log)
	if err != nil {
		log.Error("invalid bridge configuration", "error", err)
		os.Exit(1)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := b.Run(ctx); err != nil {
		log.ErrorContext(ctx, "substrate bridge stopped", "error", err)
		os.Exit(1)
	}
}

// durationFromEnv parses an optional duration flag value; "" or a valid
// duration yields (d, true). Invalid values fail config validation later
// via the explicit error.
func durationFromEnv(raw string) (time.Duration, error) {
	if raw == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("invalid duration %q", raw)
	}
	return d, nil
}

// intFromEnv parses an optional integer env value; "" yields 0, which
// Config.Validate rejects (the dialcred epoch is required, B1).
func intFromEnv(raw string) (int64, error) {
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid integer %q", raw)
	}
	return n, nil
}

// check validates the configuration and exercises the template compiler
// against the in-memory double: it renders the exact ActorTemplate revision
// the M2 claim path would compile (digest-pinned image, literal env, wakeup
// probe, durable volume, egress baseline) and prints it as JSON.
func check(cfg substratebridge.Config, log *slog.Logger) error {
	ate := substratebridge.NewFakeAte()
	compiler := substratebridge.NewTemplateCompiler(ate, cfg.AteAtespace, &cfg)
	compiled, err := compiler.Compile(context.Background(), substratebridge.StableConfig{
		Instructions: "bridge check",
		Model:        "openai/gpt-5",
	})
	if err != nil {
		return fmt.Errorf("template render: %w", err)
	}
	spec, err := json.Marshal(substratebridge.RedactedTemplate(compiled.Template))
	if err != nil {
		return fmt.Errorf("template marshal: %w", err)
	}
	log.Info("rendered template revision",
		"revision", compiled.TemplateName,
		"digest", compiled.Digest,
		"spec", string(spec))
	return nil
}

func loadConfig(path string, getenv func(string) string) (substratebridge.Config, error) {
	claimInterval, err := durationFromEnv(getenv("SUBSTRATE_CLAIM_INTERVAL"))
	if err != nil {
		return substratebridge.Config{}, fmt.Errorf("SUBSTRATE_CLAIM_INTERVAL: %w", err)
	}
	resumeTimeout, err := durationFromEnv(getenv("SUBSTRATE_RESUME_TIMEOUT"))
	if err != nil {
		return substratebridge.Config{}, fmt.Errorf("SUBSTRATE_RESUME_TIMEOUT: %w", err)
	}
	runTimeout, err := durationFromEnv(getenv("SUBSTRATE_RUN_TIMEOUT"))
	if err != nil {
		return substratebridge.Config{}, fmt.Errorf("SUBSTRATE_RUN_TIMEOUT: %w", err)
	}
	idleTTL, err := durationFromEnv(getenv("SUBSTRATE_ACTOR_IDLE_TTL"))
	if err != nil {
		return substratebridge.Config{}, fmt.Errorf("SUBSTRATE_ACTOR_IDLE_TTL: %w", err)
	}
	dialCredEpoch, err := intFromEnv(getenv("SUBSTRATE_DIALCRED_EPOCH"))
	if err != nil {
		return substratebridge.Config{}, fmt.Errorf("SUBSTRATE_DIALCRED_EPOCH: %w", err)
	}
	cfg := substratebridge.Config{
		Workspace:     getenv("MULTICA_WORKSPACE_ID"),
		ProfileID:     getenv("SUBSTRATE_PROFILE_ID"),
		DaemonID:      getenv("SUBSTRATE_BRIDGE_DAEMON_ID"),
		ServerURL:     getenv("MULTICA_SERVER_URL"),
		OwnerToken:    getenv("MULTICA_TOKEN"),
		AteURL:        getenv("ATE_URL"),
		AteAtespace:   getenv("ATE_ATESPACE"),
		ActorImage:    getenv("SUBSTRATE_ACTOR_IMAGE"),
		WSURLTemplate: getenv("SUBSTRATE_WS_URL_TEMPLATE"),
		DialCredKey:   getenv("SUBSTRATE_DIALCRED_KEY"),
		DialCredEpoch: dialCredEpoch,
		ClaimInterval: claimInterval,
		ResumeTimeout: resumeTimeout,
		RunTimeout:    runTimeout,
		ActorIdleTTL:  idleTTL,
	}
	if path == "" {
		// No config file: an unset idle TTL uses the documented default
		// (W6, round 4: the library no longer substitutes defaults).
		if cfg.ActorIdleTTL == 0 {
			cfg.ActorIdleTTL = substratebridge.DefaultIdleTTL
		}
		return cfg, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return cfg, fmt.Errorf("cannot open configuration file")
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return cfg, fmt.Errorf("cannot read configuration or file exceeds 1 MiB")
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return cfg, fmt.Errorf("configuration must be a JSON object")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("invalid configuration JSON or unknown field")
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return cfg, fmt.Errorf("configuration must contain one JSON object")
	}
	// Apply the documented idle-TTL default only when neither the env nor
	// the config file set it; an explicit zero disables the reaper (W6,
	// round 4: the library must not substitute defaults).
	if cfg.ActorIdleTTL == 0 && !idleTTLSet(raw) {
		cfg.ActorIdleTTL = substratebridge.DefaultIdleTTL
	}
	return cfg, nil
}

// idleTTLSet reports whether the raw configuration JSON carries an
// actor_idle_ttl key (the presence check distinguishes "unset" from an
// explicit disable).
func idleTTLSet(raw []byte) bool {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return false
	}
	_, ok := probe["ActorIdleTTL"]
	return ok
}
