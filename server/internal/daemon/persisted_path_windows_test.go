//go:build windows

package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"

	"github.com/multica-ai/multica/server/pkg/agent"
)

// TestPersistedPathFromWindowsRegistry installs a CLI the way a Windows
// installer does, by editing the user's PATH in the registry, and checks that
// this already-running process discovers and runs it. It rewrites the real user
// PATH (and restores it), so it runs only where that was asked for.
func TestPersistedPathFromWindowsRegistry(t *testing.T) {
	if os.Getenv("MULTICA_TEST_WRITE_USER_PATH") != "1" {
		t.Skip("set MULTICA_TEST_WRITE_USER_PATH=1 to let this test edit the user PATH")
	}
	useDaemonStartPath(t)
	orig := persistedPath
	t.Cleanup(func() { persistedPath = orig })
	persistedPath = readPersistedPath

	cliDir, interpreterDir := installLateCLI(t, "1.8.0")
	if entry, ok := probeAgentCLIs()["antigravity"]; ok {
		t.Fatalf("antigravity discovered before it was installed: %+v", entry)
	}

	key, err := registry.OpenKey(registry.CURRENT_USER, "Environment", registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { key.Close() })
	userPath, valueType, err := key.GetStringValue("Path")
	existed := err == nil
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		t.Fatal(err)
	}

	// The second directory is reached through a variable that is also newer than
	// this process, as nvm-windows does.
	lateVar := fmt.Sprintf("MULTICA_TEST_LATE_%d_%d", os.Getpid(), time.Now().UnixNano())
	if _, _, err := key.GetStringValue(lateVar); !errors.Is(err, registry.ErrNotExist) {
		t.Fatalf("user variable %s is already in use (error %v)", lateVar, err)
	}
	if err := key.SetStringValue(lateVar, interpreterDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := key.DeleteValue(lateVar); err != nil {
			t.Errorf("delete user variable %s: %v", lateVar, err)
		}
	})

	t.Cleanup(func() {
		var err error
		switch {
		case !existed:
			err = key.DeleteValue("Path")
		case valueType == registry.EXPAND_SZ:
			err = key.SetExpandStringValue("Path", userPath)
		default:
			err = key.SetStringValue("Path", userPath)
		}
		if err != nil {
			t.Errorf("restore the user PATH: %v", err)
		}
	})
	if err := key.SetExpandStringValue("Path", strings.Join([]string{userPath, cliDir, "%" + lateVar + "%"}, ";")); err != nil {
		t.Fatal(err)
	}

	entry, ok := probeAgentCLIs()["antigravity"]
	if !ok {
		t.Fatalf("antigravity not discovered after the user PATH changed; daemon PATH = %q", os.Getenv("PATH"))
	}
	if want := filepath.Join(cliDir, "agy.cmd"); !strings.EqualFold(entry.Path, want) {
		t.Fatalf("path = %q, want %q", entry.Path, want)
	}
	version, err := agent.DetectVersion(context.Background(), agent.Command{Path: entry.Path}.ForVersionProbe("antigravity"))
	if err != nil || !strings.Contains(version, "1.8.0") {
		t.Fatalf("run discovered CLI: version %q, error %v", version, err)
	}
}
