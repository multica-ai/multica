package daemon

import (
	"context"
	"errors"
	"testing"
)

func TestDesktopFirstRuntime(t *testing.T) {
	t.Cleanup(stubAgentVersion(t))
	stubLookPath(t, map[string]string{"company-codex": "/opt/bin/company-codex"})
	fx := newDriftFixture(t, nil)
	d := fx.daemon
	d.cfg.Agents = map[string]AgentEntry{}
	list := func(context.Context) ([]WorkspaceInfo, error) { return []WorkspaceInfo{{ID: "ws-1", Name: "ws"}}, nil }
	err := d.syncWorkspaces(t.Context(), false, list)
	t.Logf("empty: err=%v startupAllowed=%t registers=%d", err, d.startupMayProceedWithoutRuntimes(err), fx.registerCalls.Load())
	if !errors.Is(err, errNoWorkspaceRuntimesRegistered) || d.startupMayProceedWithoutRuntimes(err) {
		t.Fatal("unexpected startup")
	}
	d.cfg.LaunchedBy = "desktop"
	d.cfg.DaemonID = "fixture-desktop"
	if err := d.syncWorkspaces(t.Context(), false, list); err != nil {
		t.Fatal(err)
	}
	if d.trackedWorkspaceCount() != 0 || len(d.allRuntimeIDs()) != 0 || fx.registerCalls.Load() != 1 {
		t.Fatal("setup must not advertise a runtime")
	}
	fx.setProfiles([]RuntimeProfile{{ID: "prof-1", WorkspaceID: "ws-1", DisplayName: "Company Codex", ProtocolFamily: "codex", CommandName: "company-codex", Visibility: "workspace", Enabled: true}})
	if err := d.syncWorkspaces(t.Context(), false, list); err != nil {
		t.Fatal(err)
	}
	t.Logf("after profile: tracked=%d runtimes=%d registers=%d", d.trackedWorkspaceCount(), len(d.allRuntimeIDs()), fx.registerCalls.Load())
	if len(d.allRuntimeIDs()) != 1 || fx.registerCalls.Load() != 2 {
		t.Fatal("registration mismatch")
	}
}

func TestDesktopFirstRuntimeCatalogFailure(t *testing.T) {
	for _, status := range []int{401, 503} {
		d := newProfileRegisterFixture(t, nil, status).daemon
		d.cfg.LaunchedBy = "desktop"
		d.cfg.DaemonID = "fixture-desktop"
		d.cfg.Agents = map[string]AgentEntry{}
		list := func(context.Context) ([]WorkspaceInfo, error) { return []WorkspaceInfo{{ID: "ws-1", Name: "ws"}}, nil }
		if err := d.syncWorkspaces(t.Context(), false, list); err == nil || d.startupMayProceedWithoutRuntimes(err) {
			t.Fatalf("catalog HTTP %d should block startup, got %v", status, err)
		}
	}
}
