package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/multica-ai/multica/server/pkg/agent"
)

// installRetainedVersion lays out the Claude Code native installer's shape: a
// concrete versioned binary plus a stable command name linked to it. Unlike
// installVersionedCodex's callers, these tests keep the old version on disk.
func installRetainedVersion(t *testing.T, root, command, version string) string {
	t.Helper()
	target := filepath.Join(root, "share", command, version, "bin", command)
	writeExecStub(t, target)
	link := filepath.Join(root, "bin", command)
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatalf("mkdir stable bin: %v", err)
	}
	_ = os.Remove(link)
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink %s -> %s: %v", link, target, err)
	}
	return canonicalExecutablePath(link)
}

// discoverRetainedInstall runs real discovery against root/bin only, so the
// entry carries exactly what a daemon records at startup.
func discoverRetainedInstall(t *testing.T, root, command string) AgentEntry {
	t.Helper()
	t.Setenv("PATH", filepath.Join(root, "bin"))
	t.Setenv("HOME", t.TempDir())
	// An unsupported shell disables the login-shell fallback, so a CLI
	// installed on the host running the test cannot be resolved instead.
	t.Setenv("SHELL", filepath.Join(t.TempDir(), "fish"))
	entry, ok := probeAgentCLIs()[command]
	if !ok {
		t.Fatalf("%s was not discovered", command)
	}
	return entry
}

func skipLinkTestsOnWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows follows installer junctions through executablePathForLaunch")
	}
}

// An installer that keeps the previous version never makes the pinned path
// vanish, so the running daemon has to notice the repointed link itself.
func TestHandleModelList_FollowsUpgradeThatKeepsTheOldVersion(t *testing.T) {
	skipLinkTestsOnWindows(t)
	stubDetectVersionFromPath(t)
	root := t.TempDir()
	v1 := installRetainedVersion(t, root, "claude", "2.1.351")

	fx := newModelListFixture(t)
	d := fx.daemon
	d.cfg.Agents = map[string]AgentEntry{"claude": discoverRetainedInstall(t, root, "claude")}
	d.runtimeIndex["rt"] = Runtime{ID: "rt", Provider: "claude"}

	d.handleModelList(context.Background(), d.runtimeIndex["rt"], "req-1")
	if _, path, _, _ := fx.snapshot(); path != v1 {
		t.Fatalf("discovery path before the upgrade = %q, want %q", path, v1)
	}

	v2 := installRetainedVersion(t, root, "claude", "2.1.354")
	d.handleModelList(context.Background(), d.runtimeIndex["rt"], "req-2")
	if _, path, _, _ := fx.snapshot(); path != v2 {
		t.Fatalf("discovery path after the upgrade = %q, want %q", path, v2)
	}
}

func TestResolveAgentEntry_FollowsRepointedLink(t *testing.T) {
	skipLinkTestsOnWindows(t)
	stubDetectVersionFromPath(t)
	root := t.TempDir()
	v1 := installRetainedVersion(t, root, "codex", "0.144.1")
	entry := discoverRetainedInstall(t, root, "codex")
	d := newSelfHealTestDaemon()
	d.setAgentVersion("codex", "0.144.1")
	ctx := context.Background()

	expect := func(step, path, version string) {
		t.Helper()
		got, ver, err := d.resolveAgentEntryForLaunch(ctx, "codex", entry)
		if err != nil || got.Path != path || ver != version {
			t.Fatalf("%s: got (%q, %q, %v), want (%q, %q)", step, got.Path, ver, err, path, version)
		}
	}

	expect("before upgrade", v1, "0.144.1")
	v2 := installRetainedVersion(t, root, "codex", "0.144.2")
	expect("first upgrade", v2, "0.144.2")
	v3 := installRetainedVersion(t, root, "codex", "0.144.3")
	expect("second upgrade", v3, "0.144.3")
	installRetainedVersion(t, root, "codex", "0.144.1")
	expect("rollback", v1, "0.144.1")

	// Only the discovered link is followed: another install that now comes
	// first on PATH must not redirect launches.
	other := t.TempDir()
	installRetainedVersion(t, other, "codex", "0.150.0")
	t.Setenv("PATH", filepath.Join(other, "bin")+string(os.PathListSeparator)+filepath.Join(root, "bin"))
	expect("PATH change", v1, "0.144.1")

	// Mid-upgrade the link can be missing or dangling.
	link := filepath.Join(root, "bin", "codex")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	expect("missing link", v1, "0.144.1")
	if err := os.Symlink(filepath.Join(root, "not-installed-yet"), link); err != nil {
		t.Fatal(err)
	}
	expect("dangling link", v1, "0.144.1")
}

// A new target that cannot be verified must not replace a version that works.
func TestResolveAgentEntry_KeepsWorkingVersionWhenLinkTargetIsUnusable(t *testing.T) {
	skipLinkTestsOnWindows(t)
	for name, tc := range map[string]struct {
		version string
		err     error
	}{
		"below minimum":            {version: "0.9.0"},
		"version detection failed": {version: "0.150.0", err: errors.New("broken install")},
	} {
		t.Run(name, func(t *testing.T) {
			stubDetectVersionFromPath(t)
			detect := detectAgentVersion
			detectAgentVersion = func(ctx context.Context, cmd agent.Command) (string, error) {
				version, err := detect(ctx, cmd)
				if version == tc.version && tc.err != nil {
					return "", tc.err
				}
				return version, err
			}
			t.Cleanup(func() { detectAgentVersion = detect })

			root := t.TempDir()
			v1 := installRetainedVersion(t, root, "codex", "0.144.1")
			entry := discoverRetainedInstall(t, root, "codex")
			d := newSelfHealTestDaemon()
			d.setAgentVersion("codex", "0.144.1")
			installRetainedVersion(t, root, "codex", tc.version)

			got, ver, err := d.resolveAgentEntryForLaunch(context.Background(), "codex", entry)
			if err != nil || got.Path != v1 || ver != "0.144.1" {
				t.Fatalf("got (%q, %q, %v), want the working (%q, %q)", got.Path, ver, err, v1, "0.144.1")
			}
			if cached := d.agentVersion("codex"); cached != "0.144.1" {
				t.Fatalf("cached version = %q, want 0.144.1", cached)
			}
		})
	}
}

// The periodic version round is what tells the server about the upgrade.
func TestRefreshAgentVersions_ReportsUpgradeThatKeepsTheOldVersion(t *testing.T) {
	skipLinkTestsOnWindows(t)
	root := t.TempDir()
	installRetainedVersion(t, root, "codex", "0.144.1")
	entry := discoverRetainedInstall(t, root, "codex")

	fx := newBatchFixture(t)
	stubDetectVersionFromPath(t)
	d := fx.daemon
	d.cfg.Agents = map[string]AgentEntry{"codex": entry}
	stubAgentProbe(t, map[string]AgentEntry{"codex": entry})
	fx.setWorkspaces(WorkspaceInfo{ID: "ws-1", Name: "one"})
	if err := d.syncWorkspacesFromAPI(context.Background(), false); err != nil {
		t.Fatalf("syncWorkspacesFromAPI: %v", err)
	}
	if got := fx.registeredVersionFor("ws-1", "codex"); got != "0.144.1" {
		t.Fatalf("registered version before the upgrade = %q, want 0.144.1", got)
	}

	installRetainedVersion(t, root, "codex", "0.144.3")
	d.refreshAgentVersions(context.Background())
	if got := fx.registeredVersionFor("ws-1", "codex"); got != "0.144.3" {
		t.Fatalf("registered version after the upgrade = %q, want 0.144.3", got)
	}
}

// Task startup may use a memoized catalog; a model list request may not, or a CLI
// upgraded in place at the same path keeps showing its old models.
func TestHandleModelList_RequestsLiveDiscovery(t *testing.T) {
	fx := newModelListFixture(t)
	d := fx.daemon
	bin := fakeExecutable(t, "agy")
	d.cfg.Agents = map[string]AgentEntry{"antigravity": {Path: bin}}
	d.runtimeIndex["rt"] = Runtime{ID: "rt", Provider: "antigravity"}

	var live bool
	listModels = func(ctx context.Context, _ string, _ agent.Command) (agent.Catalog, error) {
		live = agent.LiveModelDiscovery(ctx)
		return agent.Catalog{Models: []agent.Model{{ID: "m-1"}}}, nil
	}
	d.handleModelList(context.Background(), d.runtimeIndex["rt"], "req-1")
	if !live {
		t.Fatal("model list request was allowed to use the memoized catalog")
	}
}
