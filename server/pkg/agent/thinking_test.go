package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

// ── Claude help parsing ──────────────────────────────────────────────

func TestParseClaudeEffortHelp_OldFormat(t *testing.T) {
	t.Parallel()
	// claude 2.1.109 — the older help omits xhigh.
	help := `Usage: claude [options]

Options:
  --model <model>     Model to use
  --effort <level>    Effort level for the current session (low, medium, high, max)
  --verbose
`
	got := parseClaudeEffortHelp(help)
	want := []string{"low", "medium", "high", "max"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseClaudeEffortHelp: got %v, want %v", got, want)
	}
}

func TestParseClaudeEffortHelp_NewFormat(t *testing.T) {
	t.Parallel()
	// claude 2.1.121 — the newer help adds xhigh.
	help := `Usage: claude [options]

Options:
  --effort <level>    Effort level for the current session (low, medium, high, xhigh, max)
`
	got := parseClaudeEffortHelp(help)
	want := []string{"low", "medium", "high", "xhigh", "max"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseClaudeEffortHelp: got %v, want %v", got, want)
	}
}

func TestParseClaudeEffortHelp_Missing(t *testing.T) {
	t.Parallel()
	help := `Usage: claude [options]

Options:
  --model <model>     Model to use
  --verbose
`
	got := parseClaudeEffortHelp(help)
	if got != nil {
		t.Fatalf("parseClaudeEffortHelp: expected nil, got %v", got)
	}
}

func TestClaudeEffortHelpFromText(t *testing.T) {
	t.Parallel()
	full := []string{"low", "medium", "high", "xhigh", "max"}
	for _, tc := range []struct {
		name       string
		help       string
		wantFlag   []string
		wantPicker []string
	}{
		{
			name:       "parsed value list is both the vocabulary and the picker",
			help:       "Options:\n  --effort <level>    Effort level for the current session (low, medium, high, xhigh, max)\n",
			wantFlag:   full,
			wantPicker: full,
		},
		{
			// The flag is advertised but the parenthesised value list is gone —
			// genuine help drift. The vocabulary is unknown, so nothing may be
			// vetoed, and the picker keeps offering the last known good superset.
			name:       "drifted format",
			help:       "Options:\n  --effort <level>    Choose how hard the model thinks\n",
			wantFlag:   nil,
			wantPicker: claudeStaticEffortFullSuperset,
		},
		{
			// A CLI released before --effort existed (e.g. claude 2.1.2). Its
			// vocabulary is empty, not unknown: injecting --effort makes the
			// binary reject the launch with "unknown option", failing the task.
			name:       "pre-effort CLI",
			help:       "Options:\n  --model <model>     Model to use\n  --verbose\n",
			wantFlag:   []string{},
			wantPicker: nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := claudeEffortHelpFromText(tc.help)
			if !reflect.DeepEqual(got.flag, tc.wantFlag) {
				t.Errorf("flag = %#v, want %#v", got.flag, tc.wantFlag)
			}
			if !reflect.DeepEqual(got.picker, tc.wantPicker) {
				t.Errorf("picker = %#v, want %#v", got.picker, tc.wantPicker)
			}
		})
	}
}

// Without discovery, every static model offers what `claude --help` lists —
// there is no per-model table narrowing it (MUL-7691) — and the catalog
// carries the binary's own vocabulary for the daemon to enforce.
func TestClaudeStaticCatalogOffersHelpSupersetOnEveryModel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}
	// This test resets the package-global thinking cache, so it must remain serial.
	fakeClaude := writeFakeClaudeHelpBinary(t)
	resetThinkingCacheForTests()
	defer resetThinkingCacheForTests()

	catalog := claudeStaticCatalog(context.Background(), Command{Path: fakeClaude})
	want := []string{"low", "medium", "high", "xhigh", "max"}
	if !catalog.Fallback {
		t.Fatal("static catalog must be flagged Fallback")
	}
	if !reflect.DeepEqual(catalog.CLIThinkingLevels, want) {
		t.Errorf("CLIThinkingLevels = %v, want %v", catalog.CLIThinkingLevels, want)
	}
	for _, m := range catalog.Models {
		if m.Thinking == nil {
			t.Errorf("%s: no effort picker", m.ID)
			continue
		}
		got := make([]string, 0, len(m.Thinking.SupportedLevels))
		for _, lvl := range m.Thinking.SupportedLevels {
			got = append(got, lvl.Value)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: levels = %v, want %v", m.ID, got, want)
		}
	}
}

// ── Codex discovery argv ────────────────────────────────────────────
//
// Elon's PR1 review found that `codex debug models --output json` is
// rejected by codex-cli 0.131.0 — there is no `--output` flag on the
// subcommand. The fix was to drop the flag. These two tests pin the contract:
//
//   - TestCodexDebugModelsArgs_Pinned asserts the literal argv we pass
//     so a future "let's add a flag" refactor breaks loudly instead of
//     silently swallowing the discovery output.
//   - TestRunCodexDebugModels_ArgvSeenByBinary plugs a fake `codex`
//     binary on PATH and verifies that what *actually* reaches the
//     process matches the pinned argv, not just what the var holds.

// TestRunCodexDebugModels_ArgvSeenByBinary executes runCodexDebugModels
// against a shell-script stand-in for `codex` that records its argv to
// a file and prints a minimal valid JSON payload. The check is on what
// the binary actually received (one argument per element, no merging
// or splitting), not just the package var — the original bug surfaced
// because a real codex saw `--output json` as two extra unknown args.
func TestRunCodexDebugModels_ArgvSeenByBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}
	t.Parallel()

	dir := t.TempDir()
	argvFile := filepath.Join(dir, "argv.txt")
	fake := filepath.Join(dir, "codex")
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$@\" > '" + argvFile + "'\n" +
		"echo '{\"models\":[]}'\n"
	// Use the ForkLock-protected helper instead of os.WriteFile: under
	// t.Parallel() with the rest of this package, a sibling test's
	// concurrent fork can inherit our still-open write fd, causing
	// Linux ETXTBSY when we exec the file (Go #22315).
	writeTestExecutable(t, fake, []byte(script))

	raw, err := runCodexDebugModels(context.Background(), Command{Path: fake}, codexDebugModelsArgs...)
	if err != nil {
		t.Fatalf("runCodexDebugModels: %v (output=%q)", err, raw)
	}

	data, err := os.ReadFile(argvFile)
	if err != nil {
		t.Fatalf("read argv file: %v", err)
	}
	got := splitNonEmptyLines(string(data))
	want := []string{"debug", "models"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("fake codex received argv %v, want %v", got, want)
	}
}

func splitNonEmptyLines(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			if i > start {
				out = append(out, s[start:i])
			}
			start = i + 1
		}
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

// ── Codex debug models version/catalog discovery ────────────────────

func TestCodexSupportsDebugModels(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		version string
		want    bool
	}{
		{"codex-cli 0.121.0", false},
		{"codex-cli 0.122.0", true},
		{"codex-cli 0.144.1", true},
		{"invalid", false},
	} {
		if got := codexSupportsDebugModels(tc.version); got != tc.want {
			t.Errorf("codexSupportsDebugModels(%q) = %v, want %v", tc.version, got, tc.want)
		}
	}
}

func TestCodexSupportsExplicitStandardServiceTier(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		version string
		want    bool
	}{
		{"codex-cli 0.132.0", false},
		{"codex-cli 0.133.0", true},
		{"codex-cli 0.144.1", true},
		{"invalid", false},
	} {
		if got := codexSupportsExplicitStandardServiceTier(tc.version); got != tc.want {
			t.Errorf("codexSupportsExplicitStandardServiceTier(%q) = %v, want %v", tc.version, got, tc.want)
		}
	}
}

func TestParseCodexModelCatalog(t *testing.T) {
	t.Parallel()
	raw := []byte(`{
		"models": [
			{
				"slug": "gpt-5.6-sol",
				"display_name": "GPT-5.6-Sol",
				"visibility": "list",
				"default_reasoning_level": "low",
				"supported_reasoning_levels": [
					{"effort": "low", "description": "Fast"},
					{"effort": "max", "description": "Maximum"},
					{"effort": "ultra", "description": "Delegates"},
					{"effort": "persistent"},
					{"effort": "future", "description": "New CLI value"}
				],
				"service_tiers": [
					{"id": "priority", "name": "Fast", "description": "1.5x speed, increased usage"}
				]
			},
			{
				"slug": "gpt-5.6-terra",
				"display_name": "GPT-5.6-Terra",
				"visibility": "list",
				"supported_reasoning_levels": []
			},
			{
				"slug": "gpt-5.6-luna",
				"display_name": "GPT-5.6-Luna",
				"visibility": "list",
				"supported_reasoning_levels": []
			},
			{
				"slug": "hidden-model",
				"display_name": "Hidden",
				"visibility": "hide",
				"supported_reasoning_levels": [{"effort": "low"}]
			},
			{
				"slug": "no-reasoning",
				"display_name": "No Reasoning",
				"visibility": "list",
				"supported_reasoning_levels": []
			},
			{
				"slug": "gpt-6-astra",
				"display_name": "GPT-6-Astra",
				"visibility": "list",
				"supported_reasoning_levels": []
			},
			{
				"slug": "gpt-6.1-sol",
				"display_name": "GPT-6.1-Sol",
				"visibility": "list",
				"default_reasoning_level": "low",
				"supported_reasoning_levels": [{"effort": "low"}, {"effort": "max"}, {"effort": "ultra"}],
				"service_tiers": [{"id": "priority", "name": "Fast", "description": "2x speed, increased usage"}]
			}
		]
	}`)
	got, err := parseCodexModelCatalog(raw)
	if err != nil {
		t.Fatalf("parseCodexModelCatalog: %v", err)
	}
	if len(got) != 6 {
		t.Fatalf("expected six visible models, got %+v", got)
	}
	if got[0].ID != "gpt-5.6-sol" || got[0].Label != "GPT-5.6 Sol" || !got[0].Default {
		t.Errorf("unexpected first model: %+v", got[0])
	}
	for _, want := range []struct {
		id    string
		label string
	}{
		{"gpt-5.6-sol", "GPT-5.6 Sol"},
		{"gpt-5.6-terra", "GPT-5.6 Terra"},
		{"gpt-5.6-luna", "GPT-5.6 Luna"},
		{"gpt-6-astra", "GPT-6 Astra"},
		{"gpt-6.1-sol", "GPT-6.1 Sol"},
	} {
		var found *Model
		for i := range got {
			if got[i].ID == want.id {
				found = &got[i]
				break
			}
		}
		if found == nil {
			t.Errorf("missing %s in dynamic Codex catalog: %+v", want.id, got)
			continue
		}
		if found.Label != want.label {
			t.Errorf("%s dynamic label = %q, want %q", want.id, found.Label, want.label)
		}
	}
	if got[0].Thinking == nil || got[0].Thinking.DefaultLevel != "low" || !hasThinkingLevel(got[0].Thinking, "max") || !hasThinkingLevel(got[0].Thinking, "ultra") || !hasThinkingLevel(got[0].Thinking, "future") {
		t.Fatalf("unexpected per-model thinking catalog: %+v", got[0].Thinking)
	}
	if levels := got[0].Thinking.SupportedLevels; len(levels) < 4 || levels[3].Value != "persistent" || levels[3].Label != "Persistent" {
		t.Fatalf("unexpected persistent level in %+v", levels)
	}
	if len(got[0].ServiceTiers) != 1 || got[0].ServiceTiers[0].ID != "priority" || got[0].ServiceTiers[0].Name != "Fast" {
		t.Errorf("unexpected service-tier catalog: %+v", got[0].ServiceTiers)
	}
	if got[3].ID != "no-reasoning" || got[3].Thinking != nil {
		t.Errorf("model without reasoning should remain selectable without a thinking picker: %+v", got[3])
	}
	if got[5].Thinking == nil || got[5].Thinking.DefaultLevel != "low" || !hasThinkingLevel(got[5].Thinking, "ultra") || len(got[5].ServiceTiers) != 1 || got[5].ServiceTiers[0].ID != "priority" {
		t.Errorf("GPT-6.1 Sol must preserve runtime capabilities: %+v", got[5])
	}
}

// Codex reports the GPT-6 family as "GPT-6-Sol" and so on (codex-cli 0.155.1
// `debug models`). The picker shows each one the way the static catalog
// spells it, so a model reads the same whether discovery succeeded or not.
func TestNormalizeCodexModelLabelMatchesStaticGPT6Family(t *testing.T) {
	t.Parallel()
	static := map[string]string{}
	for _, m := range codexStaticModels() {
		static[m.ID] = m.Label
		if m.ID == "gpt-6.1-sol" || m.ID == "gpt-6.1-terra" {
			if m.Thinking == nil || m.Thinking.DefaultLevel != "low" || len(m.Thinking.SupportedLevels) != 6 || !hasThinkingLevel(m.Thinking, "max") || !hasThinkingLevel(m.Thinking, "ultra") {
				t.Errorf("%s fallback must match the observed live efforts: %+v", m.ID, m.Thinking)
			}
			if m.Default || len(m.ServiceTiers) != 0 {
				t.Errorf("new fallback must not change the default or guess service tiers: %+v", m)
			}
		}
	}
	for id, reported := range map[string]string{
		"gpt-6-astra":   "GPT-6-Astra",
		"gpt-6.1-sol":   "GPT-6.1-Sol",
		"gpt-6.1-terra": "GPT-6.1 Terra",
		"gpt-6-sol":     "GPT-6-Sol",
		"gpt-6-luna":    "GPT-6-Luna",
	} {
		if static[id] == "" {
			t.Errorf("%s missing from the static Codex catalog", id)
			continue
		}
		if got := normalizeCodexModelLabel(id, reported); got != static[id] {
			t.Errorf("normalizeCodexModelLabel(%q, %q) = %q, want %q", id, reported, got, static[id])
		}
	}
}

func TestParseCodexModelCatalogMalformed(t *testing.T) {
	t.Parallel()
	if _, err := parseCodexModelCatalog([]byte("not json")); err == nil {
		t.Fatal("expected malformed catalog error")
	}
}

func TestDiscoverCodexModelsVersionGateAndFallback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	t.Run("supported version prefers live catalog", func(t *testing.T) {
		dir := t.TempDir()
		fake := filepath.Join(dir, "codex")
		script := `#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "codex-cli 0.122.0"
  exit 0
fi
printf '%s\n' "$@" > "` + filepath.Join(dir, "argv.txt") + `"
if [ "$3" = "--bundled" ]; then
  echo '{"models":[{"slug":"bundled-model","display_name":"Bundled Model","visibility":"list"}]}'
else
  echo '{"models":[{"slug":"live-model","display_name":"Live Model","visibility":"list","default_reasoning_level":"high","supported_reasoning_levels":[{"effort":"high","description":"Live"}]}]}'
fi
`
		writeTestExecutable(t, fake, []byte(script))

		catalog := discoverCodexCatalog(context.Background(), Command{Path: fake})
		if len(catalog.Models) != 1 || catalog.Models[0].ID != "live-model" || catalog.Models[0].Thinking == nil || !hasThinkingLevel(catalog.Models[0].Thinking, "high") {
			t.Fatalf("expected live runtime catalog, got %+v", catalog.Models)
		}
		if catalog.Fallback {
			t.Fatal("live catalog must be authoritative")
		}
		if catalog.Models[0].SupportsExplicitStandardServiceTier {
			t.Fatalf("Codex 0.122.0 must not advertise explicit-standard support: %+v", catalog.Models[0])
		}
	})

	t.Run("live failure uses bundled catalog as non-authoritative fallback", func(t *testing.T) {
		dir := t.TempDir()
		fake := filepath.Join(dir, "codex")
		script := `#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "codex-cli 0.144.1"
  exit 0
fi
if [ "$3" = "--bundled" ]; then
  echo '{"models":[{"slug":"bundled-model","display_name":"Bundled Model","visibility":"list"}]}'
  exit 0
fi
exit 1
`
		writeTestExecutable(t, fake, []byte(script))

		catalog, err := ListModels(context.Background(), "codex", Command{Path: fake})
		if err != nil {
			t.Fatalf("ListModels: %v", err)
		}
		if len(catalog.Models) != 1 || catalog.Models[0].ID != "bundled-model" {
			t.Fatalf("expected bundled fallback, got %+v", catalog.Models)
		}
		if !catalog.Fallback {
			t.Fatal("bundled catalog after live discovery failure must be non-authoritative")
		}
	})

	t.Run("old version uses static fallback", func(t *testing.T) {
		dir := t.TempDir()
		fake := filepath.Join(dir, "codex")
		script := "#!/bin/sh\n" +
			"if [ \"$1\" = \"--version\" ]; then echo 'codex-cli 0.121.0'; exit 0; fi\n" +
			"exit 99\n"
		writeTestExecutable(t, fake, []byte(script))

		catalog, err := ListModels(context.Background(), "codex", Command{Path: fake})
		if err != nil {
			t.Fatalf("ListModels: %v", err)
		}
		if len(catalog.Models) == 0 || catalog.Models[0].ID != "gpt-6-astra" {
			t.Fatalf("expected static fallback, got %+v", catalog.Models)
		}
		if !catalog.Fallback {
			t.Fatal("static catalog for an old Codex must be non-authoritative")
		}
		if catalog.Models[0].SupportsExplicitStandardServiceTier {
			t.Fatalf("old Codex must not advertise explicit-standard support: %+v", catalog.Models[0])
		}
	})

	t.Run("debug command failure uses static fallback", func(t *testing.T) {
		dir := t.TempDir()
		fake := filepath.Join(dir, "codex")
		script := "#!/bin/sh\n" +
			"if [ \"$1\" = \"--version\" ]; then echo 'codex-cli 0.144.1'; exit 0; fi\n" +
			"exit 1\n"
		writeTestExecutable(t, fake, []byte(script))

		catalog, err := ListModels(context.Background(), "codex", Command{Path: fake})
		if err != nil {
			t.Fatalf("ListModels: %v", err)
		}
		if len(catalog.Models) == 0 || catalog.Models[0].ID != "gpt-6-astra" || catalog.Models[0].Thinking == nil {
			t.Fatalf("expected model + thinking fallback, got %+v", catalog.Models)
		}
		if !catalog.Fallback {
			t.Fatal("static catalog after both discovery attempts fail must be non-authoritative")
		}
		if !catalog.Models[0].SupportsExplicitStandardServiceTier {
			t.Fatalf("supported Codex version must retain explicit-standard capability through catalog fallback: %+v", catalog.Models[0])
		}
	})
}

// A fallback catalog is a picker affordance, not an answer: whatever the static
// list says about a model, a saved level passes through to the CLI (MUL-7691).
func TestValidateThinkingLevelCodexFallbackCatalogPassesThrough(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ model, level string }{
		{model: "gpt-6-astra", level: "ultra"},
		{model: "gpt-5.6-luna", level: "ultra"}, // the static list gives Luna no ultra
		{model: "gpt-5.3-codex", level: "max"},  // ...nor gpt-5.3-codex max
		{model: "gpt-7", level: "high"},         // absent from the static list
	} {
		got, err := ValidateThinkingLevel(context.Background(), "codex", Command{Path: "/nonexistent/codex"}, tc.model, tc.level)
		if got || !errors.Is(err, errUnverifiedCatalog) {
			t.Errorf("ValidateThinkingLevel(%q, %q) = (%v, %v), want errUnverifiedCatalog", tc.model, tc.level, got, err)
		}
	}
}

// Only a verified catalog may reject a saved capability. A fallback stand-in and
// an empty catalog both mean "unknown", for every provider alike: the value
// passes through with errUnverifiedCatalog whether or not the stand-in happens
// to list the model, and an empty model no longer borrows the stand-in's
// Default entry (MUL-7691).
func TestValidateCapabilitiesPassThroughUnverifiedCatalog(t *testing.T) {
	t.Parallel()
	listed := Model{ID: "listed", Default: true, Thinking: &ModelThinking{SupportedLevels: []ThinkingLevel{{Value: "low"}}}}
	unverified := map[string]Catalog{
		"fallback": {Models: []Model{listed}, Fallback: true},
		"empty":    {Models: []Model{}},
	}
	for _, provider := range []string{"claude", "codex", "grok", "codebuddy", "dim", "opencode", "reasonix"} {
		for name, catalog := range unverified {
			load := func() (Catalog, error) { return catalog, nil }
			models := []string{"listed", "unlisted"}
			if !ThinkingRequiresExplicitModel(provider) {
				models = append(models, "")
			}
			for _, model := range models {
				if ok, err := ValidateThinkingLevelWith(load, provider, model, "high"); ok || !errors.Is(err, errUnverifiedCatalog) {
					t.Errorf("%s, %s catalog, model %q: got (%v, %v), want errUnverifiedCatalog", provider, name, model, ok, err)
				}
			}
		}
	}
	for name, catalog := range unverified {
		load := func() (Catalog, error) { return catalog, nil }
		for _, model := range []string{"listed", "unlisted"} {
			if ok, err := ValidateServiceTierWith(load, "codex", model, "priority"); ok || !errors.Is(err, errUnverifiedCatalog) {
				t.Errorf("service tier, %s catalog, model %q: got (%v, %v), want errUnverifiedCatalog", name, model, ok, err)
			}
		}
	}

	// A listed model still decides. An omitted Codex model has unknown effort
	// capabilities even when the catalog otherwise looks verified.
	verified := func() (Catalog, error) { return Catalog{Models: []Model{listed}}, nil }
	for _, model := range []string{"listed", "unlisted"} {
		if ok, err := ValidateThinkingLevelWith(verified, "codex", model, "high"); ok || errors.Is(err, errUnverifiedCatalog) != (model == "unlisted") {
			t.Errorf("verified catalog, model %q thinking: got (%v, %v), want unknown only for an unlisted model", model, ok, err)
		}
		if ok, err := ValidateServiceTierWith(verified, "codex", model, "priority"); ok || err != nil {
			t.Errorf("verified catalog, model %q tier: got (%v, %v), want (false, nil)", model, ok, err)
		}
	}

	// codex's empty model fails closed before any catalog read, so a failed
	// discovery cannot turn it into a pass-through.
	noRead := func() (Catalog, error) { t.Error("empty model must not read catalog"); return Catalog{}, nil }
	if ok, err := ValidateThinkingLevelWith(noRead, "codex", "", "high"); ok || err != nil {
		t.Errorf("empty model thinking = (%v, %v), want (false, nil)", ok, err)
	}
	if ok, err := ValidateServiceTierWith(noRead, "codex", "", "priority"); ok || err != nil {
		t.Errorf("empty model tier = (%v, %v), want (false, nil)", ok, err)
	}
}

// The binary's own effort vocabulary is the one thing an unverified catalog
// still enforces: a value outside it makes the CLI reject the launch outright,
// so it is dropped rather than passed through.
func TestValidateThinkingLevelEnforcesCLIVocabularyOnUnverifiedCatalog(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		cli         []string
		value       string
		passThrough bool
	}{
		{name: "binary has no effort flag", cli: []string{}, value: "high"},
		{name: "value outside the vocabulary", cli: []string{"low", "medium", "high"}, value: "max"},
		{name: "value inside the vocabulary", cli: []string{"low", "medium", "high"}, value: "high", passThrough: true},
		{name: "vocabulary unknown", cli: nil, value: "max", passThrough: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			load := func() (Catalog, error) {
				return Catalog{Models: claudeStaticModels(), Fallback: true, CLIThinkingLevels: tc.cli}, nil
			}
			for _, model := range []string{"claude-opus-5", "claude-opus-5-5", ""} {
				ok, err := ValidateThinkingLevelWith(load, "claude", model, tc.value)
				if ok || errors.Is(err, errUnverifiedCatalog) != tc.passThrough {
					t.Errorf("model %q: got (%v, %v), want pass-through=%v", model, ok, err, tc.passThrough)
				}
			}
		})
	}
}

func TestValidateServiceTierStandardUsesCLICapabilityOnFallback(t *testing.T) {
	for _, tc := range []struct {
		name      string
		supported bool
	}{
		{"before 0.133", false},
		{"0.133 and later", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			catalog := Catalog{Models: []Model{{ID: "gpt-5.5", SupportsExplicitStandardServiceTier: tc.supported}}, Fallback: true}
			load := func() (Catalog, error) { return catalog, nil }
			for _, model := range []string{"gpt-5.5", "gpt-6-sol"} {
				got, err := ValidateServiceTierWith(load, "codex", model, "default")
				if err != nil || got != tc.supported {
					t.Errorf("model %q on fallback (supported=%v): got (%v, %v), want (%v, nil)", model, tc.supported, got, err, tc.supported)
				}
			}
		})
	}
}

// TestParseCodexModelCatalog_PreservesFutureEfforts pins the dynamic-catalog
// contract: a future Codex effort should reach the picker without a Multica
// code update, pass the server's safe-token gate, and remain scoped to the
// model that advertised it.
func TestParseCodexModelCatalog_PreservesFutureEfforts(t *testing.T) {
	t.Parallel()
	raw := []byte(`{
		"models": [
			{
				"slug": "gpt-5.6-sol",
				"display_name": "GPT-5.6-Sol",
				"visibility": "list",
				"default_reasoning_level": "high",
				"supported_reasoning_levels": [
					{"effort": "medium"},
					{"effort": "high"},
					{"effort": "max"},
					{"effort": "ultra"},
					{"effort": "hyper"}
				]
			},
			{
				"slug": "gpt-5.6-luna",
				"display_name": "GPT-5.6-Luna",
				"visibility": "list",
				"default_reasoning_level": "medium",
				"supported_reasoning_levels": [
					{"effort": "medium"},
					{"effort": "max"}
				]
			}
		]
	}`)
	got, err := parseCodexModelCatalog(raw)
	if err != nil {
		t.Fatalf("parseCodexModelCatalog: %v", err)
	}
	byID := make(map[string]Model, len(got))
	for _, model := range got {
		byID[model.ID] = model
	}

	sol := byID["gpt-5.6-sol"]
	if sol.Thinking == nil {
		t.Fatalf("missing gpt-5.6-sol thinking entry: %+v", got)
	}
	if !hasThinkingLevel(sol.Thinking, "hyper") {
		t.Errorf("future effort should be preserved for sol: %+v", sol.Thinking.SupportedLevels)
	}
	if !IsKnownThinkingValue("codex", "hyper") {
		t.Error("future safe Codex effort should pass the server token gate")
	}
	luna := byID["gpt-5.6-luna"]
	if luna.Thinking == nil {
		t.Fatalf("missing gpt-5.6-luna thinking entry: %+v", got)
	}
	if hasThinkingLevel(luna.Thinking, "hyper") {
		t.Errorf("future effort must remain model-specific: %+v", luna.Thinking.SupportedLevels)
	}
}

func hasThinkingLevel(mt *ModelThinking, value string) bool {
	for _, lvl := range mt.SupportedLevels {
		if lvl.Value == value {
			return true
		}
	}
	return false
}

// ── IsKnownThinkingValue (server-side enum gate) ─────────────────────

func TestIsKnownThinkingValue(t *testing.T) {
	t.Parallel()
	tests := []struct {
		provider string
		value    string
		want     bool
	}{
		{"claude", "", true},
		{"claude", "low", true},
		{"claude", "xhigh", true},
		{"claude", "max", true},
		{"claude", "none", false}, // Codex-only token rejected for Claude
		{"codex", "", true},
		{"codex", "none", true},
		{"codex", "minimal", true},
		{"codex", "xhigh", true},
		{"codex", "max", true},
		{"codex", "ultra", true},
		{"codex", "future-level", true}, // exact support is checked against the daemon catalog
		{"codex", ".hidden", false},
		{"codex", "bad value", false},
		{"opencode", "", true},
		{"opencode", "max", true},
		{"opencode", "fast-mode", true},  // custom opencode.json variant names are valid
		{"opencode", ".hidden", false},   // reject suspicious / malformed names server-side
		{"opencode", "bad value", false}, // spaces are not valid variant names
		{"pi", "", true},
		{"pi", "off", true},
		{"pi", "minimal", true},
		{"pi", "max", true},
		{"pi", "ultra", false},
		{"pi", "future-level", false},
		{"omp", "", true},
		{"omp", "off", true},
		{"omp", "minimal", true},
		{"omp", "max", true},
		// omp's --thinking accepts `auto`, but it picks an effort rather than
		// being one, so Multica deliberately does not expose it (MUL-7412).
		{"omp", "auto", false},
		{"omp", "future-level", false},
		{"kimi", "", true},
		{"kimi", "low", true},
		{"kimi", "max", true},
		{"kimi", "future-level", true}, // exact support is checked against the daemon catalog
		{"kimi", ".hidden", false},
		{"kimi", "bad value", false},
		{"kiro", "", true},
		{"kiro", "none", true},
		{"kiro", "max", true},
		{"kiro", "future-level", true},
		{"kiro", ".hidden", false},
		{"kiro", "bad value", false},
		{"hermes", "", true},
		// jcode runs under this provider and applies an advertised effort;
		// Hermes Agent advertises none. The per-session catalog decides, so the
		// literal gate opens for both.
		{"hermes", "low", true},
		{"grok", "", true},
		{"grok", "none", true},
		{"grok", "minimal", true},
		{"grok", "low", true},
		{"grok", "medium", true},
		{"grok", "high", true},
		{"grok", "xhigh", true},
		{"grok", "future-level", true}, // exact support is checked against the daemon catalog
		{"grok", ".hidden", false},
		{"grok", "bad value", false},
		{"antigravity", "", true},
		{"antigravity", "none", true},
		{"antigravity", "low", true},
		{"antigravity", "medium", true},
		{"antigravity", "high", true},
		{"antigravity", "xhigh", true},
		{"antigravity", "max", true},
		{"antigravity", "future-level", true}, // exact support is checked against the daemon catalog
		{"antigravity", ".hidden", false},
		{"antigravity", "bad value", false},
	}
	for _, tc := range tests {
		if got := IsKnownThinkingValue(tc.provider, tc.value); got != tc.want {
			t.Errorf("IsKnownThinkingValue(%q, %q) = %v, want %v",
				tc.provider, tc.value, got, tc.want)
		}
	}
}

// TestThinkingControlSupported pins which runtimes Multica can actually hand a
// per-agent effort to. The distinction drives the API's rejection copy, so a
// provider must not drift into "supported" without a real injection path.
func TestThinkingControlSupported(t *testing.T) {
	t.Parallel()
	tests := []struct {
		provider string
		want     bool
	}{
		{"claude", true},
		{"codebuddy", true},
		{"antigravity", true},
		{"grok", true},
		{"codex", true},    // dynamic catalog, validated per model by the daemon
		{"dsh", true},      // dynamic catalog from the installed DSH profile
		{"opencode", true}, // dynamic variant names from opencode.json
		{"pi", true},       // fixed tokens, per-model subset discovered over RPC
		{"omp", true},      // pi backend identity; per-model subset from `omp models --json`
		{"hermes", true},   // jcode applies it; Hermes Agent gets an empty catalog
		{"kimi", true},     // dynamic catalog; ACP session/set_config_option applies it
		{"kiro", true},     // native model options and session effort command
		{"qwenpaw", false},
		{"", false},
		{"not-a-runtime", false},
	}
	for _, tc := range tests {
		if got := ThinkingControlSupported(tc.provider); got != tc.want {
			t.Errorf("ThinkingControlSupported(%q) = %v, want %v", tc.provider, got, tc.want)
		}
	}
}

// TestThinkingControlSupportedMatchesTokenGate keeps the capability predicate
// and the value gate from disagreeing: if a provider accepts any non-empty
// token it must report the capability, and if it reports none it must accept
// nothing but the empty "runtime default" sentinel. Otherwise the API can
// reject a level while claiming the runtime supports one, or vice versa.
func TestThinkingControlSupportedMatchesTokenGate(t *testing.T) {
	t.Parallel()
	providers := []string{"claude", "codebuddy", "antigravity", "grok", "codex", "opencode", "pi", "omp", "hermes", "kimi", "kiro", "cursor"}
	// "medium" is in every fixed enum and is a well-formed dynamic token, so a
	// provider with any reasoning control accepts it.
	for _, provider := range providers {
		accepts := IsKnownThinkingValue(provider, "medium")
		if got := ThinkingControlSupported(provider); got != accepts {
			t.Errorf("provider %q: ThinkingControlSupported = %v but IsKnownThinkingValue(%q, \"medium\") = %v",
				provider, got, provider, accepts)
		}
	}
}

// TestCodexAdvertisedLevelsArePersistable pins the catalog → API contract:
// every effort token Codex discovery can label (a key in codexEffortLabel)
// must pass the server's Create/Update enum gate. Otherwise the daemon
// advertises a level the picker shows but the server 400s on save — the
// exact drift the gpt-5.6 `max`/`ultra` additions introduced.
func TestCodexAdvertisedLevelsArePersistable(t *testing.T) {
	t.Parallel()
	for effort := range codexEffortLabel {
		if !IsKnownThinkingValue("codex", effort) {
			t.Errorf("Codex advertises effort %q but IsKnownThinkingValue rejects it; "+
				"keep the dynamic Codex token gate compatible so it can be saved", effort)
		}
	}
}

// ── ValidateThinkingLevel default-model handling ─────────────────────
//
// Elon's PR1 review called out that an empty model on a default-model
// task must not be misjudged as "unknown model → reject". The fix is to
// resolve empty model to the catalog's default entry inside the
// validator. Both the daemon's per-model guard and the server's API
// layer call this; if it gets default-model wrong, any agent without an
// explicit model set would have its thinking_level dropped silently.

func TestValidateThinkingLevel_PiRPCPerModelCatalog(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake pi binary is a /bin/sh script")
	}
	fakePi := writeFakePiRPCModelsBinary(t)
	ctx := context.Background()

	check := func(model, value string, want bool) {
		t.Helper()
		ok, err := ValidateThinkingLevel(ctx, "pi", Command{Path: fakePi}, model, value)
		if err != nil {
			t.Fatalf("ValidateThinkingLevel(pi, %q, Command{Path: %q}): %v", model, value, err)
		}
		if ok != want {
			t.Errorf("ValidateThinkingLevel(pi, %q, Command{Path: %q}) = %v, want %v", model, value, ok, want)
		}
	}

	check("openai-multi/gpt-5.6-sol", "high", true)
	check("openai-multi/gpt-5.6-sol", "xhigh", false)
	check("openai-multi/gpt-5.6-luna", "max", true)
	check("openai-multi/gpt-5.6-luna", "medium", false)
	check("openai-multi/plain-chat", "off", false)
	check("", "max", true)     // current Pi model is Luna
	check("", "medium", false) // Luna explicitly disables medium in the fixture
	check("openai-multi/gpt-5.6-luna", "", true)
}

// claudeVerifiedCatalog has the shape live Claude discovery produces: each
// model states its own effort levels and the CLI's default row is flagged
// Default.
func claudeVerifiedCatalog() (Catalog, error) {
	levels := func(values ...string) *ModelThinking {
		out := &ModelThinking{}
		for _, v := range values {
			out.SupportedLevels = append(out.SupportedLevels, ThinkingLevel{Value: v})
		}
		return out
	}
	return Catalog{Models: []Model{
		{ID: "claude-sonnet-4-6", Default: true, Thinking: levels("low", "medium", "high", "max")},
		{ID: "claude-opus-4-7", Thinking: levels("low", "medium", "high", "xhigh", "max")},
		{ID: "claude-opus-5", Thinking: levels("low", "medium", "high", "xhigh", "max")},
	}}, nil
}

func TestValidateThinkingLevel_EmptyModelResolvesToDefault(t *testing.T) {
	t.Parallel()

	t.Run("valid level on default model passes", func(t *testing.T) {
		// The catalog flags Sonnet 4.6 as Default. Sonnet advertises
		// low/medium/high/max (no xhigh), so "high" must round-trip when model
		// is left empty.
		ok, err := ValidateThinkingLevelWith(claudeVerifiedCatalog, "claude", "", "high")
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !ok {
			t.Errorf("default-model high should be valid for claude; got false")
		}
	})

	t.Run("invalid level on default model fails", func(t *testing.T) {
		// Sonnet does not advertise xhigh; resolving "" to the default model
		// should reject it, not silently accept.
		ok, err := ValidateThinkingLevelWith(claudeVerifiedCatalog, "claude", "", "xhigh")
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if ok {
			t.Errorf("xhigh should be invalid on sonnet (the default model); got true")
		}
	})

	t.Run("empty value always valid", func(t *testing.T) {
		// Empty value means "use runtime default" — should pass
		// regardless of model resolution.
		ok, err := ValidateThinkingLevelWith(claudeVerifiedCatalog, "claude", "", "")
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !ok {
			t.Errorf("empty value must always be valid")
		}
	})
}

func TestValidateThinkingLevel_ExplicitModel(t *testing.T) {
	t.Parallel()
	check := func(model, value string, want bool) {
		t.Helper()
		ok, err := ValidateThinkingLevelWith(claudeVerifiedCatalog, "claude", model, value)
		if err != nil {
			t.Fatalf("ValidateThinkingLevelWith(claude, %q, %q): unexpected err: %v", model, value, err)
		}
		if ok != want {
			t.Errorf("ValidateThinkingLevelWith(claude, %q, %q) = %v, want %v", model, value, ok, want)
		}
	}

	check("claude-opus-4-7", "xhigh", true)
	for _, level := range []string{"low", "medium", "high", "xhigh", "max"} {
		check("claude-opus-5", level, true)
	}

	// Claude Code appends a bracketed context-window tag to the model ID for
	// long-context sessions. Capability validation must inherit the base
	// model's effort catalog without rewriting the model passed to the CLI.
	check("claude-opus-5[1m]", "xhigh", true)
	check("claude-opus-5[500k]", "high", true)

	// Arbitrary bracket suffixes are not context-window tags. Keep malformed
	// variants fail-closed even when their apparent base model is known.
	check("claude-opus-5[weird]", "high", false)

	// Sonnet does not advertise xhigh.
	check("claude-sonnet-4-6[1m]", "xhigh", false)

	// Claude's picker may omit runnable explicit models. An unlisted model is
	// unknown, rather than evidence that its saved effort is unsupported.
	if ok, err := ValidateThinkingLevelWith(claudeVerifiedCatalog, "claude", "claude-nonexistent", "high"); ok || !errors.Is(err, errUnverifiedCatalog) {
		t.Errorf("unlisted Claude model = (%v, %v), want unknown capability", ok, err)
	}
}

// TestValidateThinkingLevel_CodexEmptyModelFailsClosed pins the MUL-4347
// fix: an explicit codex model is validated against its own per-model
// catalog, but an EMPTY model (follow config.toml, which can resolve to any
// installed model) must NOT borrow the flagged Default entry's catalog. The
// flagged Default (currently Astra) advertises `ultra`; letting an empty
// model inherit that catalog would green-light a level Luna / gpt-5.5 don't
// support and Codex won't reject. So an empty codex model fails closed for
// every level and the daemon drops it — users must pick an explicit model to
// pin an effort.
func TestValidateThinkingLevel_CodexEmptyModelFailsClosed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	fakeCodex := writeFakeCodexModelsBinary(t)
	ctx := context.Background()

	check := func(model, value string, want bool) {
		t.Helper()
		ok, err := ValidateThinkingLevel(ctx, "codex", Command{Path: fakeCodex}, model, value)
		if err != nil {
			t.Fatalf("ValidateThinkingLevel(codex, %q, Command{Path: %q}): unexpected err: %v", model, value, err)
		}
		if ok != want {
			t.Errorf("ValidateThinkingLevel(codex, %q, Command{Path: %q}) = %v, want %v", model, value, ok, want)
		}
	}

	// Explicit models resolve against their own per-model catalog.
	check("gpt-5.6-sol", "ultra", true)   // sol advertises ultra
	check("gpt-5.6-terra", "ultra", true) // ...and so does terra
	check("gpt-5.6-luna", "ultra", false) // luna tops out at max
	check("gpt-5.6-luna", "max", true)    // ...which is valid
	check("gpt-5.6-luna", "medium", true) // as are the base levels

	// Empty model cannot be validated per-model, so it fails closed for EVERY
	// level — including `ultra` (must not pass via the flagged Default) and even a
	// level every model supports (`medium`). The daemon drops it.
	check("", "ultra", false)
	check("", "medium", false)

	// Empty VALUE always means "use runtime default" and stays valid — this is
	// the path a follow-CLI-config agent takes, and the honest orphan/clear
	// flow relies on it (an already-persisted level round-trips to empty).
	check("", "", true)
	check("gpt-5.6-luna", "", true)
}

func TestValidateThinkingLevel_PreEffortCLIRejectsAllLevels(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}
	// This test resets the package-global thinking cache, so it must remain serial.

	// End-to-end guard for the daemon's pre-execution check against a CLI
	// that predates --effort: the catalog must offer no levels, so any
	// persisted thinking_level is dropped (with a warning) instead of being
	// injected as a flag the binary rejects with "unknown option".
	fakeClaude := writeFakeClaudePreEffortHelpBinary(t)
	resetThinkingCacheForTests()
	defer resetThinkingCacheForTests()

	ctx := context.Background()

	for _, level := range []string{"low", "medium", "high", "xhigh", "max"} {
		ok, err := ValidateThinkingLevel(ctx, "claude", Command{Path: fakeClaude}, "claude-fable-5", level)
		if err != nil {
			t.Fatalf("unexpected err for %q: %v", level, err)
		}
		if ok {
			t.Errorf("level %q must be invalid on a pre-effort CLI; got true", level)
		}
	}

	// Empty value still means "use runtime default" and must stay valid.
	ok, err := ValidateThinkingLevel(ctx, "claude", Command{Path: fakeClaude}, "claude-fable-5", "")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !ok {
		t.Errorf("empty value must always be valid")
	}
}

func TestValidateThinkingLevel_OpenCodeEmptyModelUsesAdvertisedVariants(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	modelCacheMu.Lock()
	delete(modelCache, "opencode")
	modelCacheMu.Unlock()
	defer func() {
		modelCacheMu.Lock()
		delete(modelCache, "opencode")
		modelCacheMu.Unlock()
	}()

	dir := t.TempDir()
	fake := filepath.Join(dir, "opencode")
	endpoint := openCodeCatalogServer(t, `{"data":[{"providerID":"opencode","id":"deepseek-v4","variants":[{"id":"high"},{"id":"max"}]}]}`, http.StatusOK)
	script := fmt.Sprintf(`#!/bin/sh
case "$1" in
  --version) echo 'opencode v2.0.32' ;;
  serve) echo '{"url":"%s"}'; cat >/dev/null ;;
  *) exit 1 ;;
esac
`, endpoint)
	writeTestExecutable(t, fake, []byte(script))

	ctx := context.Background()
	ok, err := ValidateThinkingLevel(ctx, "opencode", Command{Path: fake}, "", "max")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !ok {
		t.Fatalf("expected empty-model opencode max to pass when any advertised model supports it")
	}

	ok, err = ValidateThinkingLevel(ctx, "opencode", Command{Path: fake}, "", "xhigh")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if ok {
		t.Fatalf("xhigh should fail when no advertised OpenCode model exposes it")
	}
}

// writeFakeClaudeHelpBinary writes a small shell script that mimics
// `claude --help`, emitting the full effort superset line. Returns the path
// to the executable.
func writeFakeClaudeHelpBinary(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "claude")
	script := "#!/bin/sh\n" +
		"cat <<'EOF'\n" +
		"Usage: claude [options]\n" +
		"\n" +
		"Options:\n" +
		"  --model <model>     Model to use\n" +
		"  --effort <level>    Effort level for the current session (low, medium, high, xhigh, max)\n" +
		"EOF\n"
	// Same ForkLock rationale as TestRunCodexDebugModels_ArgvSeenByBinary —
	// the parser tests that consume this helper exec the script in parallel,
	// so a sibling fork can otherwise inherit our write fd and trip ETXTBSY.
	writeTestExecutable(t, path, []byte(script))
	return path
}

// writeFakeClaudePreEffortHelpBinary mimics a Claude Code release from
// before the --effort flag existed (e.g. 2.1.2): --help succeeds but has
// no --effort line at all.
func writeFakeClaudePreEffortHelpBinary(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "claude")
	script := "#!/bin/sh\n" +
		"cat <<'EOF'\n" +
		"Usage: claude [options]\n" +
		"\n" +
		"Options:\n" +
		"  --model <model>     Model to use\n" +
		"  --verbose\n" +
		"EOF\n"
	writeTestExecutable(t, path, []byte(script))
	return path
}

// writeFakeCodexModelsBinary writes a stand-in `codex` that answers
// `debug models --bundled` with a Codex 0.144.1-shaped gpt-5.6 catalog
// (sol/terra advertise max+ultra, luna tops out at max) and prints a version
// string for any other invocation (DetectVersion's probe). Used to exercise
// ValidateThinkingLevel against a real per-model catalog without a codex install.
func writeFakeCodexModelsBinary(t *testing.T) string {
	return writeFakeCodexModelsBinaryVersion(t, "0.144.1")
}

func writeFakeCodexModelsBinaryVersion(t *testing.T, version string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "codex")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"debug\" ]; then\n" +
		"cat <<'EOF'\n" +
		`{"models":[` +
		`{"slug":"gpt-5.6-sol","default_reasoning_level":"high","supported_reasoning_levels":[{"effort":"low"},{"effort":"medium"},{"effort":"high"},{"effort":"xhigh"},{"effort":"max"},{"effort":"ultra"}],"service_tiers":[{"id":"priority","name":"Fast","description":"1.5x speed"}]},` +
		`{"slug":"gpt-5.6-terra","default_reasoning_level":"high","supported_reasoning_levels":[{"effort":"low"},{"effort":"medium"},{"effort":"high"},{"effort":"xhigh"},{"effort":"max"},{"effort":"ultra"}],"service_tiers":[{"id":"priority","name":"Fast"}]},` +
		`{"slug":"gpt-5.6-luna","default_reasoning_level":"medium","supported_reasoning_levels":[{"effort":"low"},{"effort":"medium"},{"effort":"high"},{"effort":"xhigh"},{"effort":"max"}]}` +
		`]}` + "\n" +
		"EOF\n" +
		"exit 0\n" +
		"fi\n" +
		"echo 'codex-cli " + version + "'\n"
	writeTestExecutable(t, path, []byte(script))
	return path
}

func TestValidateServiceTierRejectsExplicitStandardForOldCodex(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}
	t.Parallel()
	fake := writeFakeCodexModelsBinaryVersion(t, "0.132.0")

	for _, model := range []string{"gpt-5.6-sol", ""} {
		got, err := ValidateServiceTier(context.Background(), "codex", Command{Path: fake}, model, "default")
		if err != nil {
			t.Fatalf("ValidateServiceTier with old Codex: %v", err)
		}
		if got {
			t.Errorf("old Codex accepted explicit standard for model %q", model)
		}
	}
}

func TestValidateServiceTierCodexPerModelCatalog(t *testing.T) {
	t.Parallel()
	fake := writeFakeCodexModelsBinary(t)
	for _, tc := range []struct {
		provider string
		model    string
		tier     string
		want     bool
	}{
		{provider: "codex", model: "gpt-5.6-sol", tier: "priority", want: true},
		{provider: "codex", model: "gpt-5.6-sol", tier: "default", want: true},
		{provider: "codex", model: "", tier: "default", want: true},
		{provider: "codex", model: "gpt-5.6-luna", tier: "priority", want: false},
		{provider: "codex", model: "", tier: "priority", want: false},
		{provider: "claude", model: "gpt-5.6-sol", tier: "priority", want: false},
		{provider: "codex", model: "gpt-5.6-sol", tier: "", want: true},
	} {
		got, err := ValidateServiceTier(context.Background(), tc.provider, Command{Path: fake}, tc.model, tc.tier)
		if err != nil {
			t.Fatalf("ValidateServiceTier(%q, %q, Command{Path: %q}): %v", tc.provider, tc.model, tc.tier, err)
		}
		if got != tc.want {
			t.Errorf("ValidateServiceTier(%q, %q, Command{Path: %q}) = %v, want %v", tc.provider, tc.model, tc.tier, got, tc.want)
		}
	}
}

func TestIsKnownServiceTier(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		provider string
		value    string
		want     bool
	}{
		{provider: "codex", value: "", want: true},
		{provider: "claude", value: "", want: true},
		{provider: "codex", value: "priority", want: true},
		{provider: "codex", value: "future.fast", want: true},
		{provider: "codex", value: "../priority", want: false},
		{provider: "claude", value: "priority", want: false},
	} {
		if got := IsKnownServiceTier(tc.provider, tc.value); got != tc.want {
			t.Errorf("IsKnownServiceTier(%q, %q) = %v, want %v", tc.provider, tc.value, got, tc.want)
		}
	}
}

// ── Cache key invalidation ───────────────────────────────────────────

func TestThinkingCacheKeyDistinct(t *testing.T) {
	// This test resets the package-global thinking cache, so it must remain serial.
	resetThinkingCacheForTests()
	defer resetThinkingCacheForTests()

	a := thinkingCacheKey{provider: "claude", command: "/bin/claude", cliVersion: "2.1.121"}
	b := thinkingCacheKey{provider: "claude", command: "/bin/claude", cliVersion: "2.1.122"}
	c := thinkingCacheKey{provider: "claude", command: "/opt/claude", cliVersion: "2.1.121"}

	thinkingCachePut(a, claudeEffortHelp{picker: []string{"a"}})
	thinkingCachePut(b, claudeEffortHelp{picker: []string{"b"}})
	thinkingCachePut(c, claudeEffortHelp{picker: []string{"c"}})

	assertLevel := func(name string, key thinkingCacheKey, want string) {
		t.Helper()
		help, ok := thinkingCacheGet(key)
		if !ok {
			t.Fatalf("cache key %s: entry missing", name)
		}
		if len(help.picker) != 1 || help.picker[0] != want {
			t.Errorf("cache key %s: got %v, want [%s]", name, help.picker, want)
		}
	}

	assertLevel("A", a, "a")
	assertLevel("B", b, "b")
	assertLevel("C", c, "c")
}

// ── Shared injection fixture (Trump's MUL-2339 constraint) ───────────
//
// The three Codex injection points (thread/start.config,
// thread/resume.config, turn/start.effort) must encode the same
// thinking_level value, in the same shape per call type, with no
// drift. This fixture defines the expected payload once and asserts
// it across all three sites so a future refactor of any one site
// breaks the test if the other two aren't kept in sync.

// codexReasoningInjection is the shared expectation table for the
// three Codex injection points. value→{turnStartEffort, configKey}.
// One row per scenario.
type codexReasoningCase struct {
	name  string
	level string
}

var codexReasoningCases = []codexReasoningCase{
	{"empty-level-is-noop", ""},
	{"low", "low"},
	{"medium", "medium"},
	{"high", "high"},
	{"xhigh", "xhigh"},
	{"none-codex-only", "none"},
}

func TestApplyCodexReasoningEffort_ThreePoints(t *testing.T) {
	t.Parallel()
	for _, tc := range codexReasoningCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// 1. thread/start params shape.
			startParams := map[string]any{
				"model": "gpt-5.5",
				"cwd":   "/work",
			}
			applyCodexReasoningEffort(startParams, tc.level)
			assertCodexThreadConfigEffort(t, "thread/start", startParams, tc.level)

			// 2. thread/resume params shape.
			resumeParams := map[string]any{
				"threadId": "thr_prior",
				"cwd":      "/work",
				"model":    "gpt-5.5",
			}
			applyCodexReasoningEffort(resumeParams, tc.level)
			assertCodexThreadConfigEffort(t, "thread/resume", resumeParams, tc.level)

			// 3. turn/start params shape.
			turnParams := map[string]any{
				"threadId": "thr_x",
				"input":    []map[string]any{{"type": "text", "text": "hi"}},
			}
			applyCodexReasoningEffort(turnParams, tc.level)
			assertCodexTurnEffort(t, "turn/start", turnParams, tc.level)
		})
	}
}

// assertCodexThreadConfigEffort verifies the nested
// `config.model_reasoning_effort` shape used by thread/start and
// thread/resume. Empty level means the helper must be a no-op
// (no key emitted), not an empty-string value.
func assertCodexThreadConfigEffort(t *testing.T, method string, params map[string]any, want string) {
	t.Helper()
	cfgAny, hasCfg := params["config"]
	if want == "" {
		// Empty level → helper must not touch `config`. We allow the
		// caller to have pre-populated config with other keys, but the
		// reasoning effort key must NOT appear.
		if !hasCfg {
			return
		}
		cfg, _ := cfgAny.(map[string]any)
		if _, has := cfg["model_reasoning_effort"]; has {
			t.Errorf("%s: empty level must not emit model_reasoning_effort, got %v", method, cfg["model_reasoning_effort"])
		}
		return
	}
	if !hasCfg {
		t.Fatalf("%s: expected config block when level=%q", method, want)
	}
	cfg, ok := cfgAny.(map[string]any)
	if !ok {
		t.Fatalf("%s: config has wrong type %T", method, cfgAny)
	}
	got, ok := cfg["model_reasoning_effort"]
	if !ok {
		t.Fatalf("%s: missing config.model_reasoning_effort for level=%q (params=%+v)", method, want, params)
	}
	if got != want {
		t.Errorf("%s: config.model_reasoning_effort = %v, want %q", method, got, want)
	}
	// `effort` (turn/start key) must NOT leak into a thread call.
	if _, leaked := params["effort"]; leaked {
		t.Errorf("%s: top-level effort key leaked into thread params: %+v", method, params)
	}
}

// assertCodexTurnEffort verifies the top-level `effort` shape used by
// turn/start. Empty level means the helper must be a no-op (no key
// emitted), not an empty-string value.
func assertCodexTurnEffort(t *testing.T, method string, params map[string]any, want string) {
	t.Helper()
	got, has := params["effort"]
	if want == "" {
		if has {
			t.Errorf("%s: empty level must not emit effort, got %v", method, got)
		}
		// Nested config must also stay empty for the turn/start shape.
		if cfg, hasCfg := params["config"]; hasCfg {
			t.Errorf("%s: turn-shape params must not gain a config block, got %v", method, cfg)
		}
		return
	}
	if !has {
		t.Fatalf("%s: missing top-level effort for level=%q (params=%+v)", method, want, params)
	}
	if got != want {
		t.Errorf("%s: effort = %v, want %q", method, got, want)
	}
	// `config.model_reasoning_effort` must NOT leak into a turn call.
	if cfg, hasCfg := params["config"]; hasCfg {
		cfgMap, _ := cfg.(map[string]any)
		if _, leaked := cfgMap["model_reasoning_effort"]; leaked {
			t.Errorf("%s: config.model_reasoning_effort leaked into turn params: %+v", method, params)
		}
	}
}

func TestApplyCodexReasoningEffort_NilParamsSafe(t *testing.T) {
	t.Parallel()
	// Must not panic — defensive against future call sites passing nil.
	applyCodexReasoningEffort(nil, "high")
}

func TestApplyCodexReasoningEffort_PreservesPreExistingConfig(t *testing.T) {
	t.Parallel()
	// thread/start may already have other config keys (e.g. future Codex
	// fields). Reasoning effort must be additive, not destructive.
	startParams := map[string]any{
		"model": "gpt-5.5",
		"config": map[string]any{
			"some_future_key": "preserve_me",
		},
	}
	applyCodexReasoningEffort(startParams, "high")
	cfg, _ := startParams["config"].(map[string]any)
	if cfg["some_future_key"] != "preserve_me" {
		t.Errorf("pre-existing config key was clobbered: %+v", cfg)
	}
	if cfg["model_reasoning_effort"] != "high" {
		t.Errorf("reasoning effort not injected: %+v", cfg)
	}
}

func TestApplyCodexServiceTier_ThreePoints(t *testing.T) {
	t.Parallel()
	for _, tier := range []string{"", "default", "priority", "future-fast"} {
		t.Run(tier, func(t *testing.T) {
			for _, params := range []map[string]any{
				{"model": "gpt-5.6-sol", "cwd": "/work"},
				{"threadId": "prior", "cwd": "/work"},
				{"threadId": "thread", "input": []map[string]any{{"type": "text", "text": "hi"}}},
			} {
				applyCodexServiceTier(params, tier)
				got, exists := params["serviceTier"]
				if tier == "" {
					if exists {
						t.Errorf("empty tier emitted serviceTier=%v", got)
					}
				} else if !exists || got != tier {
					t.Errorf("serviceTier = %v (exists=%v), want %q", got, exists, tier)
				}
			}
		})
	}
	applyCodexServiceTier(nil, "priority")
}

// ── End-to-end: build*Args + thinking_level wiring ───────────────────

func TestBuildClaudeArgs_InjectsEffort(t *testing.T) {
	t.Parallel()
	args := buildClaudeArgs(ExecOptions{Model: "claude-opus-4-7", ThinkingLevel: "xhigh"}, slog.Default())
	if !containsAdjacent(args, "--effort", "xhigh") {
		t.Errorf("expected --effort xhigh in args: %v", args)
	}
	// Must appear after --model (cosmetic but enforced for log readability).
	modelIdx := argIndexOf(args, "--model")
	effortIdx := argIndexOf(args, "--effort")
	if modelIdx < 0 || effortIdx < 0 || modelIdx > effortIdx {
		t.Errorf("expected --model before --effort: %v", args)
	}
}

func TestBuildClaudeArgs_ContextTaggedModelKeepsModelAndEffort(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		resumeID string
	}{
		{name: "fresh"},
		{name: "resume", resumeID: "session-123"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			args := buildClaudeArgs(ExecOptions{
				Model:           "claude-opus-5[1m]",
				ThinkingLevel:   "xhigh",
				ResumeSessionID: tc.resumeID,
			}, slog.Default())
			if !containsAdjacent(args, "--model", "claude-opus-5[1m]") {
				t.Errorf("expected original context-tagged --model value: %v", args)
			}
			if !containsAdjacent(args, "--effort", "xhigh") {
				t.Errorf("expected --effort xhigh: %v", args)
			}
			if tc.resumeID != "" && !containsAdjacent(args, "--resume", tc.resumeID) {
				t.Errorf("expected --resume %s: %v", tc.resumeID, args)
			}
		})
	}
}

func TestBuildClaudeArgs_OmitsEffortWhenEmpty(t *testing.T) {
	t.Parallel()
	args := buildClaudeArgs(ExecOptions{Model: "claude-sonnet-4-6"}, slog.Default())
	if argIndexOf(args, "--effort") >= 0 {
		t.Errorf("expected no --effort when level empty: %v", args)
	}
}

func TestBuildClaudeArgs_BlocksUserEffortOverride(t *testing.T) {
	t.Parallel()
	args := buildClaudeArgs(ExecOptions{
		Model:         "claude-opus-4-7",
		ThinkingLevel: "high",
		CustomArgs:    []string{"--effort", "max", "--keep-me"},
	}, slog.Default())
	// Daemon-injected --effort survives.
	if !containsAdjacent(args, "--effort", "high") {
		t.Errorf("daemon-injected --effort high should remain: %v", args)
	}
	// User attempt to override is filtered out: no second --effort,
	// no `max` token.
	count := 0
	for _, a := range args {
		if a == "--effort" {
			count++
		}
	}
	if count != 1 {
		t.Errorf("expected exactly one --effort, got %d: %v", count, args)
	}
	if argIndexOf(args, "max") >= 0 {
		t.Errorf("filtered user --effort value still appears: %v", args)
	}
	// Other custom args pass through.
	if argIndexOf(args, "--keep-me") < 0 {
		t.Errorf("non-blocked custom arg was dropped: %v", args)
	}
}

// ── Helpers ──────────────────────────────────────────────────────────

func containsAdjacent(haystack []string, a, b string) bool {
	for i := 0; i < len(haystack)-1; i++ {
		if haystack[i] == a && haystack[i+1] == b {
			return true
		}
	}
	return false
}

func argIndexOf(slice []string, target string) int {
	for i, v := range slice {
		if v == target {
			return i
		}
	}
	return -1
}

// End to end through a Claude CLI whose discovery fails: a model the static
// list does not name (a release newer than this daemon) and an empty model both
// carry their saved level through to the CLI — the list needs no update for
// either. Only a level outside the binary's own `--effort` vocabulary is
// dropped (MUL-7691).
func TestValidateThinkingLevel_ClaudeFallbackPassesSavedLevelThrough(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}
	// This test resets the package-global thinking cache, so it must remain serial.
	fakeClaude := writeFakeClaudeHelpBinary(t)
	resetThinkingCacheForTests()
	defer resetThinkingCacheForTests()

	ctx := context.Background()
	for _, model := range []string{"claude-fable-5-1", "claude-opus-5-5", ""} {
		for _, level := range []string{"low", "medium", "high", "xhigh", "max"} {
			ok, err := ValidateThinkingLevel(ctx, "claude", Command{Path: fakeClaude}, model, level)
			if ok || !errors.Is(err, errUnverifiedCatalog) {
				t.Errorf("model %q, level %q: got (%v, %v), want errUnverifiedCatalog", model, level, ok, err)
			}
		}
		ok, err := ValidateThinkingLevel(ctx, "claude", Command{Path: fakeClaude}, model, "ultra")
		if ok || err != nil {
			t.Errorf("model %q, level outside --help: got (%v, %v), want (false, nil)", model, ok, err)
		}
	}
}

// Codex app-server pinned effort to a fixed enum until 0.138.0-alpha.4; from then on
// any advertised value is accepted and validated by Codex per model.
func TestCodexCLIThinkingLevelsByVersion(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		version string
		want    []string
	}{
		{version: "0.100.0", want: codexFixedEffortVocabulary},
		{version: "0.137.0", want: codexFixedEffortVocabulary},
		{version: "codex-cli 0.138.0-alpha.1", want: codexFixedEffortVocabulary},
		{version: "codex-cli 0.138.0-alpha.3", want: codexFixedEffortVocabulary},
		{version: "codex-cli 0.138.0-alpha.4", want: nil},
		{version: "codex-cli 0.138.0-alpha.10", want: nil},
		{version: "codex-cli 0.138.0-beta.1", want: nil},
		{version: "0.138.0", want: nil},
		{version: "codex-cli 0.139.0-alpha.1", want: nil},
		{version: "0.167.2", want: nil},
	} {
		if got := codexCLIThinkingLevels(tc.version); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("codexCLIThinkingLevels(%q) = %v, want %v", tc.version, got, tc.want)
		}
	}
}

func TestCheckThinkingLevelWith_Antigravity(t *testing.T) {
	t.Parallel()

	catalog := Catalog{
		CLIThinkingLevels: []string{"none", "low", "medium", "high", "xhigh", "max"},
		Models: []Model{
			{
				ID:       "gemini-4-neon",
				Label:    "Gemini 4 Neon",
				Provider: "antigravity",
				Thinking: &ModelThinking{
					SupportedLevels: []ThinkingLevel{
						{Value: "low", Label: "Low"},
						{Value: "medium", Label: "Medium"},
						{Value: "high", Label: "High"},
						{Value: "xhigh", Label: "Extra high"},
					},
				},
			},
			{
				ID:       "gemini-3.1-pro",
				Label:    "Gemini 3.1 Pro",
				Provider: "antigravity",
				Thinking: &ModelThinking{
					SupportedLevels: []ThinkingLevel{
						{Value: "low", Label: "Low"},
						{Value: "high", Label: "High"},
					},
				},
			},
			{
				ID:       "claude-opus-4-6-thinking",
				Label:    "Claude Opus 4.6 (Thinking)",
				Provider: "antigravity",
			},
		},
	}
	load := func() (Catalog, error) { return catalog, nil }

	cases := []struct {
		name      string
		model     string
		level     string
		wantValid bool
	}{
		{"base model valid xhigh", "gemini-4-neon", "xhigh", true},
		{"base model unsupported max", "gemini-4-neon", "max", false},
		{"pro model valid low", "gemini-3.1-pro", "low", true},
		{"pro model unsupported medium", "gemini-3.1-pro", "medium", false},
		{"legacy effort-suffixed model valid override", "gemini-4-neon-high", "xhigh", true},
		{"legacy effort-suffixed model unsupported level", "gemini-3.1-pro-high", "xhigh", false},
		{"invalid effort-suffixed model rejected fail-closed", "gemini-3.1-pro-xhigh", "low", false},
		{"non-effort model rejected", "claude-opus-4-6-thinking", "high", false},
		{"empty model rejected fail-closed", "", "high", false},
		{"empty level always valid", "", "", true},
	}
	for _, tc := range cases {
		check, err := CheckThinkingLevelWith(load, "antigravity", tc.model, tc.level)
		if err != nil {
			t.Errorf("%s: unexpected error: %v", tc.name, err)
			continue
		}
		if check.Valid != tc.wantValid {
			t.Errorf("%s: Valid = %v (reason=%q), want %v", tc.name, check.Valid, check.Reason, tc.wantValid)
		}
	}

	// Legacy ungrouped catalog prefers exact model ID match over suffix stripping.
	ungroupedLoad := func() (Catalog, error) {
		return Catalog{
			CLIThinkingLevels: []string{"low", "high"},
			Models: []Model{
				{
					ID:       "gemini-3.1-pro-high",
					Label:    "Gemini 3.1 Pro (High)",
					Provider: "antigravity",
					Thinking: &ModelThinking{SupportedLevels: []ThinkingLevel{{Value: "high", Label: "High"}}},
				},
				{
					ID:       "gemini-3.1-pro-low",
					Label:    "Gemini 3.1 Pro (Low)",
					Provider: "antigravity",
				},
			},
		}, nil
	}
	if check, err := CheckThinkingLevelWith(ungroupedLoad, "antigravity", "gemini-3.1-pro-low", "high"); err != nil || check.Valid {
		t.Errorf("ungrouped catalog matched wrong sibling for gemini-3.1-pro-low: got (%+v, %v), want invalid", check, err)
	}

	// Legacy CLI predating --effort rejects any non-empty level.
	legacyLoad := func() (Catalog, error) {
		return Catalog{
			CLIThinkingLevels: []string{},
			Models: []Model{
				{ID: "gemini-4-neon-high", Label: "Gemini 4 Neon (High)", Provider: "antigravity"},
			},
		}, nil
	}
	check, err := CheckThinkingLevelWith(legacyLoad, "antigravity", "gemini-4-neon-high", "high")
	if err != nil || check.Valid {
		t.Errorf("legacy CLI without --effort: got (%+v, %v), want invalid", check, err)
	}
}
