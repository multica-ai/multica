//go:build unix

package daemon

import (
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

func writeCodexVSCodeBinary(t *testing.T, home, extension, platform string) string {
	t.Helper()
	path := filepath.Join(home, ".vscode-server", "extensions", extension, "bin", platform, "codex")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestExecutable(t, path, []byte("#!/bin/sh\n: > \"$0.ran\"\nexit 23\n"))
	return path
}

func TestCodexVSCodePlatforms(t *testing.T) {
	home := t.TempDir()
	x64 := writeCodexVSCodeBinary(t, home, "openai.chatgpt-0.0.0-linux-x64", "linux-x86_64")
	arm := writeCodexVSCodeBinary(t, home, "openai.chatgpt-0.5.0-linux-arm64", "linux-aarch64")
	writeCodexVSCodeBinary(t, home, "openai.chatgpt-1.0.0-linux-x64", "linux-aarch64")
	writeCodexVSCodeBinary(t, home, "openai.chatgpt-2.0.0-linux-arm64", "linux-x86_64")
	for _, tc := range []struct{ goos, goarch, want string }{
		{"linux", "amd64", x64},
		{"linux", "arm64", arm},
		{"linux", "386", ""},
		{"darwin", "amd64", ""},
		{"windows", "arm64", ""},
	} {
		if got := codexVSCodePathFor(tc.goos, tc.goarch, home); got != tc.want {
			t.Errorf("%s/%s: got %q, want %q", tc.goos, tc.goarch, got, tc.want)
		}
	}
	t.Chdir(home)
	for _, relative := range []string{"", "."} {
		if got := codexVSCodePathFor("linux", "amd64", relative); got != "" {
			t.Errorf("home %q resolved %q", relative, got)
		}
	}
}

func TestCodexVSCodeVersions(t *testing.T) {
	home := t.TempDir()
	check := func(want string) {
		t.Helper()
		if got := codexVSCodePathFor("linux", "amd64", home); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	check("")
	for _, name := range []string{
		"other.chatgpt-1.2.3-linux-x64", "openaiXchatgpt-1.2.3-linux-x64",
		"openai.chatgpt-v1.2.3-linux-x64", "openai.chatgpt- 1.2.3-linux-x64",
		"openai.chatgpt-1.2-linux-x64", "openai.chatgpt-1.2.3.4-linux-x64",
		"openai.chatgpt-1.2.3-beta-linux-x64", "openai.chatgpt-1.2.3-linux-x64-extra",
		"openai.chatgpt-1.2.3", "nested/openai.chatgpt-1.2.3-linux-x64",
		"openai.chatgpt-0.0.999999999999999999999999-linux-x64",
	} {
		writeCodexVSCodeBinary(t, home, name, "linux-x86_64")
	}
	check("")
	install := func(version string) string {
		t.Helper()
		return writeCodexVSCodeBinary(t, home, "openai.chatgpt-"+version+"-linux-x64", "linux-x86_64")
	}
	old := install("0.4.9")
	best := install("0.4.10")
	if err := os.Chmod(install("0.4.11"), 0o644); err != nil {
		t.Fatal(err)
	}
	special := filepath.Join(home, ".vscode-server", "extensions", "openai.chatgpt-0.4.12-linux-x64", "bin", "linux-x86_64", "codex")
	if err := os.MkdirAll(special, 0o755); err != nil {
		t.Fatal(err)
	}
	check(best)
	if err := os.Remove(special); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(special, 0o755); err != nil {
		t.Fatal(err)
	}
	check(best)
	if _, err := os.Stat(best + ".ran"); !os.IsNotExist(err) {
		t.Fatalf("discovery must not run the CLI, marker stat error = %v", err)
	}
	if err := os.Remove(best); err != nil {
		t.Fatal(err)
	}
	check(old)
	check(install("0.5.0"))
}

func TestCodexVSCodeProbe(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	redirectTestHome(t, home)
	t.Setenv("PATH", t.TempDir())
	t.Setenv("SHELL", filepath.Join(home, "missing"))
	t.Setenv("MULTICA_CODEX_PATH", "")
	t.Setenv("MULTICA_CODEX_MODEL", " example ")
	pinNonCodexAgentsToMissingPaths(t)
	t.Setenv("MULTICA_ZCODE_PATH", filepath.Join(home, "missing-zcode"))
	desktop, shell := codexDesktopAppBundlePaths, resolveAgentsViaLoginShell
	t.Cleanup(func() { codexDesktopAppBundlePaths, resolveAgentsViaLoginShell = desktop, shell })
	codexDesktopAppBundlePaths = func() []string { return nil }
	resolveAgentsViaLoginShell = func([]string) map[string]string { return nil }
	resetShellResolveCacheForTest(t)

	check := func(path, cmd string) {
		t.Helper()
		got, ok := probeAgentCLIs()["codex"]
		if ok != (path != "") || ok && (got.Path != path || got.Command != cmd || got.Model != "example") {
			t.Fatalf("codex = %+v, present = %v, want path %q and command %q", got, ok, path, cmd)
		}
	}
	check("", "")
	x64 := writeCodexVSCodeBinary(t, home, "openai.chatgpt-0.4.9-linux-x64", "linux-x86_64")
	arm := writeCodexVSCodeBinary(t, home, "openai.chatgpt-0.4.9-linux-arm64", "linux-aarch64")
	switch {
	case runtime.GOOS == "linux" && runtime.GOARCH == "amd64":
		check(x64, "codex")
	case runtime.GOOS == "linux" && runtime.GOARCH == "arm64":
		check(arm, "codex")
	default:
		check("", "")
	}
	for _, override := range []string{"custom-codex", "codex", filepath.Join(home, "missing")} {
		t.Setenv("MULTICA_CODEX_PATH", override)
		check("", "")
	}
	t.Setenv("MULTICA_CODEX_PATH", "")
	bundle := fakeExecutable(t, "codex")
	codexDesktopAppBundlePaths = func() []string { return []string{bundle} }
	check(bundle, "codex")
	shellPath := fakeExecutable(t, "codex")
	resolveAgentsViaLoginShell = func([]string) map[string]string { return map[string]string{"codex": shellPath} }
	resetShellResolveCacheForTest(t)
	check(shellPath, "codex")
	bin := filepath.Join(home, "codex")
	writeTestExecutable(t, bin, []byte("#!/bin/sh\nexit 0\n"))
	t.Setenv("PATH", home)
	check(bin, "codex")
	pin := fakeExecutable(t, "pinned")
	t.Setenv("MULTICA_CODEX_PATH", pin)
	check(pin, pin)
}
