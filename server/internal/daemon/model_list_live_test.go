package daemon

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/agent"
)

// changingModelCLI is a stand-in Claude CLI whose list-models answer is a file
// the test rewrites, so the catalog can change between requests. It keeps the
// real agent discovery cache in the test: the memo is what is under test.
type changingModelCLI struct {
	t     *testing.T
	path  string
	reply string
}

func newChangingModelCLI(t *testing.T) *changingModelCLI {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}
	c := &changingModelCLI{t: t, reply: filepath.Join(t.TempDir(), "reply")}
	c.path = filepath.Join(filepath.Dir(c.reply), "claude")
	c.setModels("model-a")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" != \"--print\" ]; then echo '2.1.358 (Claude Code)'; exit 0; fi\n" +
		"cat > /dev/null\n" +
		"cat '" + c.reply + "'\n"
	if err := os.WriteFile(c.path, []byte(script), 0o755); err != nil {
		t.Fatalf("write stand-in CLI: %v", err)
	}
	return c
}

// setModels makes the stand-in answer the list_models request with models.
func (c *changingModelCLI) setModels(models ...string) {
	var rows strings.Builder
	for i, model := range models {
		if i > 0 {
			rows.WriteString(",")
		}
		rows.WriteString(`{"value":"` + model + `","resolvedModel":"` + model + `","displayName":"` + model + `"}`)
	}
	reply := `{"type":"control_response","response":{"subtype":"success","request_id":"multica-list-models","response":{"models":[` +
		rows.String() + `]}}}` + "\n"
	if err := os.WriteFile(c.reply, []byte(reply), 0o600); err != nil {
		c.t.Fatalf("write reply: %v", err)
	}
}

// setGarbage makes the stand-in fail discovery with a reply that is not a
// control response.
func (c *changingModelCLI) setGarbage() {
	if err := os.WriteFile(c.reply, []byte("garbage that is not a control response\n"), 0o600); err != nil {
		c.t.Fatalf("write reply: %v", err)
	}
}

// liveModelListFixture stands up a Daemon whose model-list report is captured
// and whose list requests run the real agent discovery cache against cli.
func liveModelListFixture(t *testing.T, cli *changingModelCLI) (*Daemon, func() map[string]any) {
	t.Helper()
	fx := newModelListFixture(t)
	// The fixture stubs both listing hooks; a live request must run the real
	// memo, and a verified memo entry is what its fallback serves.
	listModels = agent.ListModels
	listModelsLive = agent.ListModelsLive

	d := fx.daemon
	d.cfg.Agents = map[string]AgentEntry{"claude": {Path: cli.path}}
	d.runtimeIndex["rt-live"] = Runtime{ID: "rt-live", Provider: "claude"}
	return d, func() map[string]any {
		_, _, _, report := fx.snapshot()
		return report
	}
}

func reportedModelIDs(report map[string]any) []string {
	rows, _ := report["models"].([]any)
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		if model, ok := row.(map[string]any); ok {
			ids = append(ids, model["id"].(string))
		}
	}
	return ids
}

// TestHandleModelListReadsLiveCatalog is the regression for the model
// picker's refresh action. The server's force path waits for the daemon's
// answer, but the daemon served every list request from its memo, so a
// catalog that changed inside the memo's fresh window was reported back
// unchanged until the window expired.
func TestHandleModelListReadsLiveCatalog(t *testing.T) {
	cli := newChangingModelCLI(t)
	d, report := liveModelListFixture(t, cli)

	// Fill the memo with a verified catalog, the way any earlier list request
	// or task-launch validation leaves it.
	if _, err := agent.ListModels(context.Background(), "claude", agent.NewCommand(cli.path, nil)); err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	cli.setModels("model-b")

	d.handleModelList(context.Background(), d.runtimeIndex["rt-live"], "req-1")

	r := report()
	if got := reportedModelIDs(r); !slices.Equal(got, []string{"model-b"}) {
		t.Fatalf("reported models = %v, want the live catalog [model-b] (report: %v)", got, r)
	}
	if r["fallback"] == true {
		t.Fatalf("a live catalog must not be reported as a fallback: %v", r)
	}
}

// TestHandleModelListReportsLastVerifiedCatalogWhenDiscoveryFails covers a
// list request whose discovery fails. The last verified catalog is what the
// runtime last advertised, so it is reported instead of the provider's static
// stand-in.
func TestHandleModelListReportsLastVerifiedCatalogWhenDiscoveryFails(t *testing.T) {
	cli := newChangingModelCLI(t)
	d, report := liveModelListFixture(t, cli)

	if _, err := agent.ListModels(context.Background(), "claude", agent.NewCommand(cli.path, nil)); err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	cli.setGarbage()

	d.handleModelList(context.Background(), d.runtimeIndex["rt-live"], "req-1")

	r := report()
	if got := reportedModelIDs(r); !slices.Equal(got, []string{"model-a"}) {
		t.Fatalf("reported models = %v, want the last verified catalog [model-a] (report: %v)", got, r)
	}
	if r["fallback"] == true {
		t.Fatalf("a last verified catalog must not be reported as a fallback, or the server drops its cached catalog: %v", r)
	}
}
