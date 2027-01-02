// Copyright 2026 Multica. All rights reserved.

package daemon

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/agent"
)

// testGoBuildCacheEnv captures the host's GOCACHE / GOMODCACHE / GOPATH BEFORE
// TestMain redirects HOME to a scratch directory, so nested `go build` calls in
// integration tests run offline without re-downloading module dependencies.
var testGoBuildCacheEnv []string

func captureHostGoBuildCacheEnv() []string {
	keys := []string{"GOCACHE", "GOMODCACHE", "GOPATH"}
	var out []string
	var missing []string
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			out = append(out, k+"="+v)
		} else {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		args := append([]string{"env"}, missing...)
		if raw, err := exec.Command("go", args...).Output(); err == nil {
			lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
			for i, k := range missing {
				if i < len(lines) {
					if v := strings.TrimSpace(lines[i]); v != "" {
						out = append(out, k+"="+v)
					}
				}
			}
		}
	}
	return out
}

// TestMain redirects the home environment variables to one scratch directory
// for the whole binary before any test runs. Config paths resolve through
// os.UserHomeDir — USERPROFILE on Windows, HOME elsewhere — while Hermes uses
// LOCALAPPDATA on Windows. Process-wide redirection isolates tests that forget
// their own redirect; per-test t.Setenv overrides still take precedence.
func TestMain(m *testing.M) {
	if len(os.Args) >= 3 && os.Args[1] == agent.GHRelayHelperArg {
		os.Exit(agent.RunGHRelay(os.Args[2:]))
	}
	if len(os.Args) >= 2 && os.Args[1] == "gh" {
		os.Exit(agent.RunManagedGH(os.Args[2:]))
	}
	if len(os.Args) >= 2 && os.Args[1] == "__multica-test-fake-lark-cli" {
		os.Exit(runTestFakeLarkCLI(os.Args[2:]))
	}
	if testutil.RunPiCleanupFixture() {
		os.Exit(0)
	}
	testGoBuildCacheEnv = captureHostGoBuildCacheEnv()
	for _, key := range []string{
		"MULTICA_AGENT_ID",
		"MULTICA_TASK_ID",
		"MULTICA_TOKEN",
		"MULTICA_DAEMON_PORT",
		"MULTICA_WORKSPACE_ID",
		"MULTICA_PROJECT_ID",
		"MULTICA_SERVER_URL",
		"MULTICA_TASK_CONFIG_ROOT",
		"MULTICA_LARK_CLI_PATH",
		"LARK_CLI_PATH",
		"LARKSUITE_CLI_PROXY_ENABLE",
		"LARKSUITE_CLI_PROXY_ADDRESS",
		"LARKSUITE_CLI_CA_PATH",
		"LARKSUITE_CLI_USER_ACCESS_TOKEN",
		"LARKSUITE_CLI_APP_ID",
		"LARKSUITE_CLI_BRAND",
		"LARKSUITE_CLI_STRICT_MODE",
		"LARKSUITE_CLI_DEFAULT_AS",
		"LARKSUITE_CLI_AUTH_PROXY",
		// Claude config resolution follows this; a value inherited from the
		// machine running the suite must not redirect home-based fixtures.
		"CLAUDE_CONFIG_DIR",
	} {
		os.Unsetenv(key)
	}

	scratchHome, err := testutil.IsolateUserHome("multica-daemon-tests-home-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "isolate internal/daemon test home: %v\n", err)
		os.Exit(1)
	}
	if err := os.Setenv("LOCALAPPDATA", filepath.Join(scratchHome, "AppData", "Local")); err != nil {
		fmt.Fprintf(os.Stderr, "isolate internal/daemon LOCALAPPDATA: %v\n", err)
		_ = os.RemoveAll(scratchHome)
		os.Exit(1)
	}

	// Cursor treats the nearest enclosing .git as the project; a stray one
	// above the temp dir on the machine running the suite must not become the
	// project of every fixture.
	execenv.SetCursorProjectRootCeilingForTest(os.TempDir())

	// Isolate daemon registration & task startup tests from whatever lark-cli
	// binary may be installed on the test runner's host PATH. Tests exercising
	// larkCLIInstaller construct their own isolated instance directly.
	defaultLarkCLIInstaller.lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	defaultLarkCLIInstaller.probeBinary = func(context.Context, string) (string, error) { return "", exec.ErrNotFound }

	// Discovery must not extend the test process's PATH with the host's own.
	persistedPath = func() (string, error) { return "", nil }

	code := m.Run()
	_ = os.RemoveAll(scratchHome)
	os.Exit(code)
}

var redirectTestHome = testutil.RedirectUserHome
