//go:build windows

package execenv

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/multica-ai/multica/server/internal/util"
)

func cursorTestJunction(t *testing.T, link, target string) {
	t.Helper()
	if out, err := exec.Command("cmd", "/d", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %s: %v", out, err)
	}
}

func TestCursorManagedWorkspaceThroughJunction(t *testing.T) {
	t.Parallel()
	home := newTestRepo(t)
	alias := filepath.Join(t.TempDir(), "alias")
	cursorTestJunction(t, alias, home)
	root, work := newCursorUserTaskRoot(t, alias, "task")
	resolved, err := util.ResolveSymlinks(work)
	if err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(alias, "profile", cursorMcpAuthStoreRoot, "agent", cursorMcpAuthFile)
	cfg := json.RawMessage(`{"mcpServers":{"mobbin":{"url":"https://example.com/mcp"}}}`)
	login, data, err := PrepareCursorMcpLoginWorkspace("", store, cfg, []string{"mobbin"})
	if err != nil {
		t.Fatal(err)
	}
	cursorSave(t, CursorMcpAuthPath(data, login), testCursorLogin)
	env := &Environment{}
	manifest := &sidecarManifest{}
	if err := prepareCursorMcp(env, root, work, cfg, "", store, "", manifest, nil); err != nil {
		t.Fatal(err)
	}
	if got := cursorProjectRoot(work); got != resolved {
		t.Fatalf("project = %q, want %q", got, resolved)
	}
	assertCursorAuthJSON(t, CursorMcpAuthPath(env.CursorDataDir, resolved), testCursorLogin)
	assertCursorAuthJSON(t, filepath.Join(resolved, ".cursor", "mcp.json"), string(cfg))
	if err := writeSidecarManifest(root, manifest); err != nil {
		t.Fatal(err)
	}
	updated := json.RawMessage(`{"mcpServers":{}}`)
	if Reuse(ReuseParams{Provider: "cursor", WorkDir: work, McpConfig: updated}, testLogger()) == nil {
		t.Fatal("failed to refresh resolved sidecars through junction")
	}
	assertCursorAuthJSON(t, filepath.Join(resolved, ".cursor", "mcp.json"), string(updated))
	if _, err := os.Stat(filepath.Join(home, ".cursor")); !os.IsNotExist(err) {
		t.Fatalf("touched enclosing project: %v", err)
	}
}

func TestCursorManagedRejectsExternalConfigJunction(t *testing.T) {
	t.Parallel()
	root, work := newCursorUserTaskRoot(t, t.TempDir(), "task")
	target := t.TempDir()
	cursorTestJunction(t, filepath.Join(work, ".cursor"), target)
	cfg := json.RawMessage(`{"mcpServers":{}}`)
	if _, err := prepareCursorMcpConfig(root, work, cfg, "", "", &sidecarManifest{}, nil); err == nil {
		t.Fatal("accepted .cursor junction to an external directory")
	}
	if _, err := os.Stat(filepath.Join(target, "mcp.json")); !os.IsNotExist(err) {
		t.Fatalf("wrote through external junction: %v", err)
	}
}

func TestCursorManagedReuseThroughJunctionWorkspacesRoot(t *testing.T) {
	t.Parallel()
	assertReuseThroughLinkedRootRefreshesSkills(t, cursorTestJunction)
}
