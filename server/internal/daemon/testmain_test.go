// Copyright 2026 Multica. All rights reserved.

package daemon

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// TestMain redirects the home environment variables to one scratch directory
// for the whole binary before any test runs. Config paths resolve through
// os.UserHomeDir — USERPROFILE on Windows, HOME elsewhere — while Hermes uses
// LOCALAPPDATA on Windows. Process-wide redirection isolates tests that forget
// their own redirect; per-test t.Setenv overrides still take precedence.
func TestMain(m *testing.M) {
	if testutil.RunPiCleanupFixture() {
		os.Exit(0)
	}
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

	code := m.Run()
	_ = os.RemoveAll(scratchHome)
	os.Exit(code)
}

var redirectTestHome = testutil.RedirectUserHome
