//go:build agentintegration

package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

// Run in a dedicated VM with an explicitly supplied raw OpenCode binary. The
// broken plugin and all XDG directories are private to this test.
func TestHandleModelList_RealOpenCodePluginFailure(t *testing.T) {
	executable := os.Getenv("MULTICA_TEST_OPENCODE")
	if os.Getenv("MULTICA_RUN_REAL_AGENT_SMOKE") != "1" || executable == "" {
		t.Skip("requires opt-in and an isolated VM OpenCode executable")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	for _, kind := range []string{"CONFIG", "DATA", "CACHE", "STATE"} {
		t.Setenv("XDG_"+kind+"_HOME", filepath.Join(dir, kind))
	}
	if err := os.Mkdir(filepath.Join(dir, "plugin"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, contents := range map[string]string{
		"opencode.json":     `{"plugins":["./plugin"]}`,
		"plugin/server.mjs": `export default { id: "failing-plugin", setup() { throw new Error("isolated plugin initialization failure") } };`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	fx := newModelListFixture(t)
	listModels = agent.ListModels
	fx.daemon.cfg.Agents = map[string]AgentEntry{"opencode": {Path: executable}}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	fx.daemon.handleModelList(ctx, Runtime{ID: "rt-opencode", Provider: "opencode"}, "req-plugin-failure")
	_, _, _, report := fx.snapshot()
	if report["status"] != "failed" {
		t.Fatalf("plugin failure reported as success: %v", report)
	}
	message, _ := report["error"].(string)
	if !strings.Contains(message, "incomplete") {
		t.Fatalf("missing incomplete-discovery explanation: %v", report)
	}
	if _, ok := report["models"]; ok {
		t.Fatal("failed report contains a replacement catalog")
	}
	t.Logf("real plugin failure: status=%s error=%s models omitted", report["status"], message)
}
