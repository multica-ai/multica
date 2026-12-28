package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

// onlyBrokenCopilot is a machine whose single discovered CLI cannot run, such
// as VS Code's `copilot` launcher without a Copilot CLI behind it.
func onlyBrokenCopilot(t *testing.T) *batchFixture {
	t.Helper()
	fx := newBatchFixture(t)
	fx.daemon.cfg.Agents = map[string]AgentEntry{"copilot": {Path: "/fake/copilot"}}
	fx.setProbeErr(func(path string, _ int) error {
		if path == "/fake/copilot" {
			return errors.New("exit status 127; stderr: GitHub Copilot CLI was not found")
		}
		return nil
	})
	fx.setWorkspaces(WorkspaceInfo{ID: "ws-1", Name: "one"}, WorkspaceInfo{ID: "ws-2", Name: "two"})
	return fx
}

func TestStartupExplainsWhyNoAgentIsUsable(t *testing.T) {
	fx := onlyBrokenCopilot(t)
	err := fx.daemon.syncWorkspacesFromAPI(context.Background(), false)
	if !errors.Is(err, errNoWorkspaceRuntimesRegistered) {
		t.Fatalf("sync error = %v, want errNoWorkspaceRuntimesRegistered", err)
	}
	if !isStartupRefusal(err) {
		t.Errorf("sync error = %v, want a refusal so a restarted daemon does not retry forever", err)
	}
	for _, want := range []string{
		NoUsableAgentCLI,
		"copilot: version detection failed: exit status 127; stderr: GitHub Copilot CLI was not found",
		installAgentCLIHint,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("sync error = %q, want it to contain %q", err, want)
		}
	}
}

// A workspace's custom runtime is reason enough to run, whatever is wrong with
// the CLIs found on PATH.
func TestStartupKeepsCustomRuntimeWhenNoBuiltinIsUsable(t *testing.T) {
	fx := onlyBrokenCopilot(t)
	origLookPath := lookPath
	t.Cleanup(func() { lookPath = origLookPath })
	lookPath = func(name string) (string, error) { return "/fake/" + name, nil }
	fx.profiles["ws-1"] = []RuntimeProfile{{
		ID: "prof-1", WorkspaceID: "ws-1", DisplayName: "Company Codex",
		ProtocolFamily: "codex", CommandName: "company-codex",
		Visibility: "workspace", Enabled: true,
	}}
	if err := fx.daemon.syncWorkspacesFromAPI(context.Background(), false); err != nil {
		t.Fatalf("sync error = %v, want the custom runtime to keep the daemon running", err)
	}
	if types, _ := fx.registrationFor("ws-1"); len(types) != 1 || types[0] != "codex" {
		t.Fatalf("ws-1 registered %v, want its custom runtime", types)
	}
}

// When the server refuses a usable CLI, installing another one does not help.
func TestStartupDoesNotSuggestInstallingWhenTheServerFails(t *testing.T) {
	fx := newBatchFixture(t)
	fx.daemon.cfg.Agents = map[string]AgentEntry{"claude": {Path: "/fake/claude"}}
	fx.setWorkspaces(WorkspaceInfo{ID: "ws-1", Name: "one"})
	fx.failRegister(true)
	err := fx.daemon.syncWorkspacesFromAPI(context.Background(), false)
	if !errors.Is(err, errNoWorkspaceRuntimesRegistered) || strings.Contains(err.Error(), "install") {
		t.Fatalf("sync error = %v, want a registration failure without install advice", err)
	}
}

// Without the workspace's custom runtimes, "nothing to register" is unknown, not
// confirmed: the machine may only need the server to answer.
func TestStartupKeepsReasonWhenCustomRuntimesCannotBeRead(t *testing.T) {
	fx := onlyBrokenCopilot(t)
	fx.failProfiles(true)
	err := fx.daemon.syncWorkspacesFromAPI(context.Background(), false)
	if !errors.Is(err, errNoWorkspaceRuntimesRegistered) {
		t.Fatalf("sync error = %v, want errNoWorkspaceRuntimesRegistered", err)
	}
	if strings.Contains(err.Error(), "install") {
		t.Errorf("sync error = %q, want no install advice", err)
	}
	if !errors.Is(err, errCustomRuntimesUnknown) || !strings.Contains(err.Error(), "500") {
		t.Errorf("sync error = %q, want the failed request", err)
	}
}

// /health is served without authentication on loopback.
func TestHealthSkippedAgentsHidesURLCredentials(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable fixture")
	}
	fx := newBatchFixture(t)
	detectAgentVersion = agent.DetectVersion
	cli := filepath.Join(t.TempDir(), "claude")
	writeTestExecutable(t, cli, []byte("#!/bin/sh\nprintf 'proxy \\033[31mhttps://user:\\033[1mexample-pass@proxy.invalid\\033[0m or \\033(Bhttp://example-token@proxy.invalid refused the connection\\n' >&2\nexit 1\n"))
	fx.daemon.cfg.Agents = map[string]AgentEntry{"claude": {Path: cli}}
	fx.daemon.detectBuiltinRuntimes(context.Background())

	rec := httptest.NewRecorder()
	fx.daemon.healthHandler(time.Now())(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	var health HealthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &health); err != nil {
		t.Fatal(err)
	}
	if reason := health.SkippedAgents["claude"]; !strings.Contains(reason, "proxy.invalid refused the connection") {
		t.Errorf("skipped reason = %q, want the CLI's own message", reason)
	}
	for _, secret := range []string{"example-pass", "example-token"} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Errorf("/health leaked %q: %s", secret, rec.Body.String())
		}
	}
}
