package agent

import (
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// writeZcodeDesktop lays out a Desktop install: the Electron executable with
// the bundled CLI and provider config beside it.
func writeZcodeDesktop(t *testing.T, name string) (bin, script, builtin string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin = filepath.Join(root, "ZCode install", name)
	resources := filepath.Join(filepath.Dir(bin), "resources")
	script = filepath.Join(resources, "glm", "zcode.cjs")
	builtin = filepath.Join(resources, "config", "provider", "zcode-builtin.json")
	for _, path := range []string{bin, script, builtin} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("{}"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return bin, script, builtin
}

func TestZcodeWindowsDesktopRunsBundledCLIHeadlessly(t *testing.T) {
	bin, script, builtin := writeZcodeDesktop(t, "ZCode.exe")
	t.Setenv("PATH", t.TempDir()) // No standalone Node.js.

	argv0, args := chooseZcodeInvocation("zcode", bin, []string{"app-server"}, slog.Default())
	if argv0 != bin || !slices.Equal(args, []string{script, "app-server"}) {
		t.Fatalf("invocation = %q %q, want %q to run %q", argv0, args, bin, script)
	}
	if err := requireNodeForZcodeScript(bin); err != nil {
		t.Fatalf("Desktop entry must not require Node.js: %v", err)
	}
	env := zcodeRuntimeEnv(bin, []string{"ELECTRON_RUN_AS_NODE=0"})
	if env[len(env)-1] != "ZCODE_BUILTIN_PROVIDER_CONFIG_FILE="+builtin || !slices.Contains(env, "ELECTRON_RUN_AS_NODE=1") {
		t.Fatalf("env = %q", env)
	}
	if slices.Index(env, "ELECTRON_RUN_AS_NODE=1") < slices.Index(env, "ELECTRON_RUN_AS_NODE=0") {
		t.Fatalf("an inherited ELECTRON_RUN_AS_NODE=0 wins and opens the GUI: %q", env)
	}
}

func TestZcodeWindowsDesktopMissingCLI(t *testing.T) {
	bin, script, _ := writeZcodeDesktop(t, "ZCode.exe")
	if err := os.Remove(script); err != nil {
		t.Fatal(err)
	}
	err := requireNodeForZcodeScript(bin)
	if err == nil || !strings.Contains(err.Error(), "MULTICA_ZCODE_PATH") {
		t.Fatalf("expected a headless CLI configuration error, got %v", err)
	}
}
