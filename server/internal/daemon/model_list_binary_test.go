package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/multica-ai/multica/server/pkg/agent"
)

// modelListFixture stands up a Daemon whose model-list report is captured and
// whose agent.ListModels call is stubbed, so a test can assert exactly which
// command model discovery enumerated — path and launch prefix both — without
// shelling out to a CLI.
type modelListFixture struct {
	daemon *Daemon

	mu             sync.Mutex
	listedProvider string
	listedPath     string
	listedPrefix   []string
	listCalls      int
	report         map[string]any
}

func newModelListFixture(t *testing.T) *modelListFixture {
	t.Helper()
	withFastLocalSkillReportBackoffs(t)

	fx := &modelListFixture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		fx.mu.Lock()
		fx.report = body
		fx.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	t.Cleanup(srv.Close)

	d := freshDaemon(srv.URL)
	d.profileLaunchSpecs = make(map[string]profileLaunchSpec)
	fx.daemon = d

	orig := listModels
	listModels = func(_ context.Context, provider string, runtimeCmd agent.Command) (agent.Catalog, error) {
		fx.mu.Lock()
		fx.listedProvider = provider
		fx.listedPath = runtimeCmd.Path
		fx.listedPrefix = append([]string(nil), runtimeCmd.Prefix...)
		fx.listCalls++
		fx.mu.Unlock()
		return agent.Catalog{Models: []agent.Model{{
			ID:                                  "m-1",
			Label:                               "M 1",
			SupportsExplicitStandardServiceTier: true,
		}}}, nil
	}
	t.Cleanup(func() { listModels = orig })

	return fx
}

func (fx *modelListFixture) snapshot() (provider, path string, calls int, report map[string]any) {
	fx.mu.Lock()
	defer fx.mu.Unlock()
	return fx.listedProvider, fx.listedPath, fx.listCalls, fx.report
}

// fakeExecutable writes an executable file the daemon's exec.LookPath-based
// presence check accepts. Tests must never resolve a user-installed agent CLI,
// so every built-in AgentEntry.Path in this file points at one of these.
func fakeExecutable(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write fake executable: %v", err)
	}
	return path
}

// TestHandleModelList_DiscoversLiveAfterSignIn pins the model picker path:
// after the agent CLI gains a provider (for example an OpenCode sign-in), the
// next model list request must report it instead of the daemon's memo.
func TestHandleModelList_DiscoversLiveAfterSignIn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	fx := newModelListFixture(t)
	d := fx.daemon

	modelsFile := filepath.Join(t.TempDir(), "models.txt")
	t.Setenv("MODELS_FILE", modelsFile)
	writeModels := func(body string) {
		t.Helper()
		if err := os.WriteFile(modelsFile, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(t.TempDir(), "opencode")
	script := `#!/bin/sh
if [ "$1" = "--version" ]; then echo "1.18.31"; exit 0; fi
if [ "$1" = "models" ]; then cat "$MODELS_FILE"; exit 0; fi
exit 1
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	d.cfg.Agents = map[string]AgentEntry{"opencode": {Path: bin}}
	rt := Runtime{ID: "rt-opencode", Provider: "opencode"}
	d.runtimeIndex[rt.ID] = rt

	origListModels := listModels
	listModels = agent.ListModels
	t.Cleanup(func() { listModels = origListModels })

	reportedIDs := func() []string {
		t.Helper()
		_, _, _, report := fx.snapshot()
		models, _ := report["models"].([]any)
		var ids []string
		for _, raw := range models {
			entry, _ := raw.(map[string]any)
			id, _ := entry["id"].(string)
			ids = append(ids, id)
		}
		return ids
	}

	writeModels("opencode/big-pickle\n")
	d.handleModelList(context.Background(), rt, "req-before")
	if ids := reportedIDs(); len(ids) != 1 || ids[0] != "opencode/big-pickle" {
		t.Fatalf("before sign-in models = %v, want the free model only", ids)
	}

	writeModels("opencode/big-pickle\nanthropic/claude-sonnet-5\n")
	d.handleModelList(context.Background(), rt, "req-after")
	if ids := reportedIDs(); len(ids) != 2 || ids[1] != "anthropic/claude-sonnet-5" {
		t.Fatalf("after sign-in models = %v, want the signed-in provider's model", ids)
	}
}

// TestHandleModelList_CustomProfileEnumeratesProfileBinary pins the core of
// MUL-5789: a profile-backed runtime must have its models discovered from the
// binary the profile pinned, not from the built-in CLI of the same protocol
// family that happens to also be installed. Enumerating the built-in advertises
// a catalog the launched binary never agreed to.
func TestHandleModelList_CustomProfileEnumeratesProfileBinary(t *testing.T) {
	fx := newModelListFixture(t)
	d := fx.daemon

	builtinPath := fakeExecutable(t, "hermes")
	d.cfg.Agents = map[string]AgentEntry{"hermes": {Path: builtinPath}}
	d.runtimeIndex["rt-custom"] = Runtime{ID: "rt-custom", Provider: "hermes", ProfileID: "prof-1"}
	d.profileLaunchSpecs["prof-1"] = profileLaunchSpec{path: "/usr/local/bin/jcode", version: "1.2.3"}

	d.handleModelList(context.Background(), d.runtimeIndex["rt-custom"], "req-1")

	provider, path, calls, report := fx.snapshot()
	if calls != 1 {
		t.Fatalf("expected exactly 1 discovery call, got %d", calls)
	}
	if provider != "hermes" {
		t.Fatalf("discovery provider = %q, want the protocol family %q", provider, "hermes")
	}
	if path != "/usr/local/bin/jcode" {
		t.Fatalf("discovery path = %q, want the profile's command path", path)
	}
	if got := report["status"]; got != "completed" {
		t.Fatalf("report status = %v, want completed (report: %v)", got, report)
	}
}

// TestHandleModelList_CustomProfileWithoutBuiltinAgent is the reported failure
// (GitHub #6466): a host that has only the custom command installed — no
// built-in CLI of the same protocol family — used to answer the model list with
// `no agent configured for provider`, leaving the picker empty even though the
// same runtime executes tasks fine.
func TestHandleModelList_CustomProfileWithoutBuiltinAgent(t *testing.T) {
	fx := newModelListFixture(t)
	d := fx.daemon

	// No built-in agents at all on this host.
	d.cfg.Agents = map[string]AgentEntry{}
	d.runtimeIndex["rt-custom"] = Runtime{ID: "rt-custom", Provider: "hermes", ProfileID: "prof-1"}
	d.profileLaunchSpecs["prof-1"] = profileLaunchSpec{path: "/usr/local/bin/jcode"}

	d.handleModelList(context.Background(), d.runtimeIndex["rt-custom"], "req-1")

	_, path, calls, report := fx.snapshot()
	if calls != 1 {
		t.Fatalf("expected discovery to run, got %d calls (report: %v)", calls, report)
	}
	if path != "/usr/local/bin/jcode" {
		t.Fatalf("discovery path = %q, want the profile's command path", path)
	}
	if got := report["status"]; got != "completed" {
		t.Fatalf("report status = %v, want completed (report: %v)", got, report)
	}
	if _, hasErr := report["error"]; hasErr {
		t.Fatalf("report carried an error: %v", report)
	}
}

// TestHandleModelList_BuiltinRuntimeUnaffected pins that the built-in path is
// untouched, including when unrelated profile launch specs exist on the same
// daemon. A built-in runtime has no ProfileID, so it must keep resolving
// through the provider's agent entry.
func TestHandleModelList_BuiltinRuntimeUnaffected(t *testing.T) {
	fx := newModelListFixture(t)
	d := fx.daemon

	builtinPath := fakeExecutable(t, "codex")
	d.cfg.Agents = map[string]AgentEntry{"codex": {Path: builtinPath}}
	d.runtimeIndex["rt-builtin"] = Runtime{ID: "rt-builtin", Provider: "codex"}
	// A custom profile for a different runtime must not leak into this lookup.
	d.runtimeIndex["rt-custom"] = Runtime{ID: "rt-custom", Provider: "codex", ProfileID: "prof-1"}
	d.profileLaunchSpecs["prof-1"] = profileLaunchSpec{path: "/opt/bin/company-codex"}

	d.handleModelList(context.Background(), d.runtimeIndex["rt-builtin"], "req-1")

	_, path, calls, report := fx.snapshot()
	if calls != 1 {
		t.Fatalf("expected exactly 1 discovery call, got %d", calls)
	}
	if path != builtinPath {
		t.Fatalf("discovery path = %q, want the built-in entry path %q", path, builtinPath)
	}
	if got := report["status"]; got != "completed" {
		t.Fatalf("report status = %v, want completed (report: %v)", got, report)
	}
}

func TestHandleModelListReportsExplicitStandardCapability(t *testing.T) {
	fx := newModelListFixture(t)
	d := fx.daemon

	builtinPath := fakeExecutable(t, "codex")
	d.cfg.Agents = map[string]AgentEntry{"codex": {Path: builtinPath}}
	d.runtimeIndex["rt-builtin"] = Runtime{ID: "rt-builtin", Provider: "codex"}

	d.handleModelList(context.Background(), d.runtimeIndex["rt-builtin"], "req-1")

	_, _, _, report := fx.snapshot()
	models, ok := report["models"].([]any)
	if !ok || len(models) != 1 {
		t.Fatalf("report models = %T %v, want one model", report["models"], report["models"])
	}
	model, ok := models[0].(map[string]any)
	if !ok {
		t.Fatalf("reported model = %T %v, want object", models[0], models[0])
	}
	if got := model["supports_explicit_standard_service_tier"]; got != true {
		t.Fatalf("reported capability = %v, want true (model: %v)", got, model)
	}
}

// TestHandleModelList_NoProfileAndNoBuiltinStillFails pins that the failure
// message survives for the case it was actually written for: a built-in runtime
// whose provider has no agent entry on this host.
func TestHandleModelList_NoProfileAndNoBuiltinStillFails(t *testing.T) {
	fx := newModelListFixture(t)
	d := fx.daemon

	d.cfg.Agents = map[string]AgentEntry{}
	d.runtimeIndex["rt-builtin"] = Runtime{ID: "rt-builtin", Provider: "codex"}

	d.handleModelList(context.Background(), d.runtimeIndex["rt-builtin"], "req-1")

	_, _, calls, report := fx.snapshot()
	if calls != 0 {
		t.Fatalf("expected no discovery call, got %d", calls)
	}
	if got := report["status"]; got != "failed" {
		t.Fatalf("report status = %v, want failed (report: %v)", got, report)
	}
	if got, want := report["error"], `no agent configured for provider "codex"`; got != want {
		t.Fatalf("report error = %v, want %q", got, want)
	}
}

// TestHandleModelList_UnresolvedProfileFallsBackToBuiltin covers the profile
// whose command never resolved on this host (registration skipped it, so there
// is no launch spec). Discovery must not invent a path — it falls through to
// the built-in entry, matching customProfileLaunchForRuntime's contract.
func TestHandleModelList_UnresolvedProfileFallsBackToBuiltin(t *testing.T) {
	fx := newModelListFixture(t)
	d := fx.daemon

	builtinPath := fakeExecutable(t, "hermes")
	d.cfg.Agents = map[string]AgentEntry{"hermes": {Path: builtinPath}}
	d.runtimeIndex["rt-custom"] = Runtime{ID: "rt-custom", Provider: "hermes", ProfileID: "prof-missing"}

	d.handleModelList(context.Background(), d.runtimeIndex["rt-custom"], "req-1")

	_, path, calls, report := fx.snapshot()
	if calls != 1 {
		t.Fatalf("expected exactly 1 discovery call, got %d", calls)
	}
	if path != builtinPath {
		t.Fatalf("discovery path = %q, want the built-in fallback %q", path, builtinPath)
	}
	if got := report["status"]; got != "completed" {
		t.Fatalf("report status = %v, want completed (report: %v)", got, report)
	}
}

// TestHandleModelList_CustomProfileCarriesFixedArgs is the discovery half of
// GH #7046. #6488 aligned model discovery to the profile's own binary but
// carried only the path, so a wrapper whose CLI is reachable only through a
// subcommand was enumerated as `ccms models` — the wrapper's own catalog, or
// more often an error — instead of `ccms start q36 models`. The launch prefix
// has to travel with the path.
func TestHandleModelList_CustomProfileCarriesFixedArgs(t *testing.T) {
	fx := newModelListFixture(t)
	d := fx.daemon

	d.cfg.Agents = map[string]AgentEntry{}
	d.runtimeIndex["rt-custom"] = Runtime{ID: "rt-custom", Provider: "claude", ProfileID: "prof-1"}
	d.profileLaunchSpecs["prof-1"] = profileLaunchSpec{
		path:      "/usr/local/bin/ccms",
		fixedArgs: []string{"start", "q36"},
	}

	d.handleModelList(context.Background(), d.runtimeIndex["rt-custom"], "req-1")

	fx.mu.Lock()
	path, prefix := fx.listedPath, append([]string(nil), fx.listedPrefix...)
	fx.mu.Unlock()

	if path != "/usr/local/bin/ccms" {
		t.Fatalf("discovery path = %q, want the profile's command path", path)
	}
	if strings.Join(prefix, "\x00") != "start\x00q36" {
		t.Fatalf("discovery launch prefix = %v, want the profile's fixed_args [start q36]", prefix)
	}
}

// TestHandleModelList_FixedArgsFilteredBeforeDiscovery: the prefix a probe runs
// with is the same one a task launches with, protocol-critical flags dropped.
// If the two disagreed, the picker would enumerate a CLI configured
// differently from the one that runs.
func TestHandleModelList_FixedArgsFilteredBeforeDiscovery(t *testing.T) {
	fx := newModelListFixture(t)
	d := fx.daemon

	d.cfg.Agents = map[string]AgentEntry{}
	d.runtimeIndex["rt-custom"] = Runtime{ID: "rt-custom", Provider: "claude", ProfileID: "prof-1"}
	d.profileLaunchSpecs["prof-1"] = profileLaunchSpec{
		path:      "/usr/local/bin/ccms",
		fixedArgs: []string{"start", "q36", "--output-format", "text"},
	}

	d.handleModelList(context.Background(), d.runtimeIndex["rt-custom"], "req-1")

	fx.mu.Lock()
	prefix := append([]string(nil), fx.listedPrefix...)
	fx.mu.Unlock()

	if strings.Join(prefix, "\x00") != "start\x00q36" {
		t.Fatalf("discovery prefix = %v, want the protocol flag filtered out", prefix)
	}
}

func TestHandleModelList_CustomOmpCompatibilityTarget(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	fx := newModelListFixture(t)
	listModels = agent.ListModels
	path := fakeExecutable(t, "omp-wrapper")
	script := `#!/bin/sh
[ "$1" = "launch" ] || exit 3
shift
if [ "$1 $2" = "models --json" ]; then
 echo '{"models":[{"provider":"commandcode","id":"deepseek/model","selector":"commandcode/deepseek/model"}]}'
 exit 0
fi
echo "Error: unknown flags: $*" >&2
exit 2
`
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	d := fx.daemon
	d.cfg.Agents = map[string]AgentEntry{}
	rt := Runtime{ID: "rt-custom", Provider: "omp", ProfileID: "prof-1"}
	d.runtimeIndex[rt.ID] = rt
	d.profileLaunchSpecs[rt.ProfileID] = profileLaunchSpec{path: path, fixedArgs: []string{"launch"}}
	d.handleModelList(context.Background(), rt, "req-omp")
	_, _, _, report := fx.snapshot()
	if report["status"] != "completed" {
		t.Fatalf("OMP discovery: %+v", report)
	}
	models, _ := report["models"].([]any)
	if len(models) != 1 || models[0].(map[string]any)["id"] != "commandcode/deepseek/model" {
		t.Fatalf("lost provider-qualified selector: %+v", report)
	}
	rt.Provider = "pi"
	d.handleModelList(context.Background(), rt, "req-pi")
	_, _, _, report = fx.snapshot()
	reason, _ := report["error"].(string)
	if report["status"] != "failed" || !strings.Contains(reason, "unknown flags") {
		t.Fatalf("failed probes must report a reason: %+v", report)
	}
}

func TestHandleModelList_AntigravityFailedHelpColdAndWarm(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	fx := newModelListFixture(t)
	d := fx.daemon

	dir := t.TempDir()
	failHelpFlag := filepath.Join(dir, "fail-help")
	bin := filepath.Join(dir, "agy")
	script := `#!/bin/sh
if [ "$1" = "models" ]; then
  printf 'gemini-4-neon-low\tGemini 4 Neon (Low)\n'
  printf 'gemini-4-neon-high\tGemini 4 Neon (High)\n'
  exit 0
fi
if [ "$1" = "--help" ]; then
  if [ -f "` + failHelpFlag + `" ]; then
    echo "transient help failure" >&2
    exit 1
  fi
  echo '  --effort   Reasoning effort (low|high)' >&2
  exit 0
fi
exit 1
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	d.cfg.Agents = map[string]AgentEntry{"antigravity": {Path: bin}}
	rt := Runtime{ID: "rt-agy", Provider: "antigravity"}
	d.runtimeIndex[rt.ID] = rt

	origListModels := listModels
	listModels = agent.ListModels
	t.Cleanup(func() { listModels = origListModels })

	// 1. Cold start with failing --help: reports completed + fallback=true and
	// effort_discovery_incomplete=false so the server's normal fallback branch
	// applies.
	if err := os.WriteFile(failHelpFlag, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.handleModelList(context.Background(), rt, "req-cold")
	_, _, _, report := fx.snapshot()
	if report["status"] != "completed" || report["fallback"] != true || report["effort_discovery_incomplete"] != false {
		t.Fatalf("cold failed --help report = %+v, want completed fallback=true effort_discovery_incomplete=false", report)
	}
	models, _ := report["models"].([]any)
	if len(models) != 2 {
		t.Fatalf("cold failed --help models = %+v, want 2 ungrouped rows", models)
	}

	// 2. Healthy refresh populates the daemon's verified grouped catalog.
	if err := os.Remove(failHelpFlag); err != nil {
		t.Fatal(err)
	}
	d.handleModelList(context.Background(), rt, "req-warm")
	_, _, _, report = fx.snapshot()
	if report["status"] != "completed" || report["fallback"] != false {
		t.Fatalf("healthy report = %+v, want completed fallback=false", report)
	}
	models, _ = report["models"].([]any)
	if len(models) != 1 || models[0].(map[string]any)["id"] != "gemini-4-neon" {
		t.Fatalf("healthy models = %+v, want grouped gemini-4-neon", models)
	}

	// 3. Subsequent failed --help while daemon holds a previous catalog must
	// report status=failed rather than returning the previous list as a live
	// refresh.
	if err := os.WriteFile(failHelpFlag, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.handleModelList(context.Background(), rt, "req-degraded")
	_, _, _, report = fx.snapshot()
	if report["status"] != "failed" || report["error"] == "" {
		t.Fatalf("warm failed --help report = %+v, want status=failed with error", report)
	}
}
