package daemon

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/multica-ai/multica/server/pkg/agent"
)

func TestZcodeDesktopBundlePathsFor(t *testing.T) {
	const home = "/home/jane"
	local := filepath.Join(home, "AppData", "Local")
	macBundle := filepath.Join("ZCode.app", "Contents", "Resources", "glm", "zcode.cjs")
	for _, tc := range []struct {
		name, goos string
		env        map[string]string
		want       []string
	}{
		{"windows", "windows", map[string]string{"LOCALAPPDATA": local, "ProgramFiles": "/pf", "ProgramW6432": "/pf"}, []string{
			filepath.Join(local, "Programs", "ZCode", "ZCode.exe"),
			filepath.Join("/pf", "ZCode", "ZCode.exe"),
		}},
		{"windows without LOCALAPPDATA", "windows", nil, []string{
			filepath.Join(local, "Programs", "ZCode", "ZCode.exe"),
		}},
		{"darwin", "darwin", nil, []string{
			filepath.Join("/Applications", macBundle),
			filepath.Join(home, "Applications", macBundle),
		}},
		{"linux", "linux", nil, []string{"/opt/ZCode/zcode"}},
		{"other", "freebsd", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := zcodeDesktopBundlePathsFor(tc.goos, envFrom(tc.env), home); !slices.Equal(got, tc.want) {
				t.Fatalf("paths = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestProbeAgentCLIsDiscoversWindowsZCodeDesktop(t *testing.T) {
	const (
		absent   = ""
		exeOnly  = "exe only"
		noCLI    = "resources without the CLI"
		complete = "complete"
	)
	for _, tc := range []struct {
		name              string
		perUser, allUsers string
		onPath            bool
		override          string
		want              string // "per-user", "all-users", "PATH" or "" for none
	}{
		{name: "per-user install", perUser: complete, want: "per-user"},
		{name: "all-users install", allUsers: complete, want: "all-users"},
		{name: "per-user install wins", perUser: complete, allUsers: complete, want: "per-user"},
		{name: "exe only", perUser: exeOnly},
		{name: "exe only next to a complete install", perUser: exeOnly, allUsers: complete, want: "all-users"},
		{name: "missing CLI next to a complete install", perUser: noCLI, allUsers: complete, want: "all-users"},
		{name: "standalone CLI on PATH", perUser: complete, onPath: true, want: "PATH"},
		// An explicit but wrong override must not silently select the Desktop app.
		{name: "invalid override", perUser: complete, override: "missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			write := func(path string) string {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("MZ"), 0o755); err != nil {
					t.Fatal(err)
				}
				return path
			}
			install := func(dir, state string) string {
				t.Helper()
				if state == absent {
					return ""
				}
				if state != exeOnly {
					write(filepath.Join(dir, "resources", "config", "provider", "zcode-builtin.json"))
				}
				if state == complete {
					write(filepath.Join(dir, "resources", "glm", "zcode.cjs"))
				}
				return write(filepath.Join(dir, "ZCode.exe"))
			}
			env := map[string]string{
				"LOCALAPPDATA": filepath.Join(root, "local"),
				"ProgramFiles": filepath.Join(root, "programs"),
				"ProgramW6432": "",
				"PATH":         filepath.Join(root, "bin"),
			}
			paths := map[string]string{
				"per-user":  install(filepath.Join(env["LOCALAPPDATA"], "Programs", "ZCode"), tc.perUser),
				"all-users": install(filepath.Join(env["ProgramFiles"], "ZCode"), tc.allUsers),
			}
			if tc.onPath {
				name := "zcode"
				if runtime.GOOS == "windows" {
					name += ".exe"
				}
				paths["PATH"] = write(filepath.Join(env["PATH"], name))
			}
			for key, value := range env {
				t.Setenv(key, value)
			}
			t.Setenv("MULTICA_ZCODE_PATH", "")
			if tc.override != "" {
				t.Setenv("MULTICA_ZCODE_PATH", filepath.Join(root, tc.override, "ZCode.exe"))
			}
			// Windows exercises the real lookup; other hosts use its layout.
			if runtime.GOOS != "windows" {
				origPaths := zcodeDesktopAppBundlePaths
				t.Cleanup(func() { zcodeDesktopAppBundlePaths = origPaths })
				zcodeDesktopAppBundlePaths = func() []string {
					return zcodeDesktopBundlePathsFor("windows", os.Getenv, "")
				}
			}
			origResolve := resolveAgentsViaLoginShell
			t.Cleanup(func() { resolveAgentsViaLoginShell = origResolve })
			resolveAgentsViaLoginShell = func([]string) map[string]string { return map[string]string{} }
			resetShellResolveCacheForTest(t)

			entry, ok := probeAgentCLIs()["zcode"]
			if tc.want == "" {
				if ok {
					t.Fatalf("discovered %q, want none", entry.Path)
				}
				return
			}
			if want := paths[tc.want]; !ok || entry.Path != want || entry.Command != "zcode" {
				t.Fatalf("discovered ZCode = %+v, present = %v, want path %q", entry, ok, want)
			}
		})
	}
}

func TestProbeAgentCLIsDiscoversZCodeAppBundle(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the ZCode app-bundle fallback is a macOS layout")
	}
	origBundlePaths := zcodeDesktopAppBundlePaths
	t.Cleanup(func() { zcodeDesktopAppBundlePaths = origBundlePaths })
	bundle := filepath.Join(t.TempDir(), "ZCode.app", "Contents", "Resources", "glm", "zcode.cjs")
	if err := os.MkdirAll(filepath.Dir(bundle), 0o755); err != nil {
		t.Fatal(err)
	}
	// A Node script with the executable bit — exactly what the app bundle
	// ships, and what executableCandidate requires on Unix.
	if err := os.WriteFile(bundle, []byte("#!/usr/bin/env node\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	zcodeDesktopAppBundlePaths = func() []string { return []string{bundle} }

	origResolve := resolveAgentsViaLoginShell
	t.Cleanup(func() { resolveAgentsViaLoginShell = origResolve })
	resolveAgentsViaLoginShell = func([]string) map[string]string { return map[string]string{} }
	resetShellResolveCacheForTest(t)

	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	t.Setenv("MULTICA_ZCODE_PATH", "")

	entry, ok := probeAgentCLIs()["zcode"]
	if !ok {
		t.Fatal("ZCode was not discovered from its app-bundle fallback path")
	}
	if filepath.Clean(entry.Path) != filepath.Clean(bundle) {
		t.Fatalf("ZCode path = %q, want %q", entry.Path, bundle)
	}
	if entry.Command != "zcode" {
		t.Fatalf("unexpected ZCode entry: %+v", entry)
	}
	if got := providerDisplayName("zcode"); got != "ZCode" {
		t.Fatalf("ZCode display name = %q, want ZCode", got)
	}
}

func TestProbeAgentCLIsLinuxZcodeDesktop(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix desktop entry point")
	}
	for _, source := range []string{"PATH", "login shell", "override", "default install"} {
		t.Run(source, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			bin := filepath.Join(root, "ZCode install", "zcode")
			script := filepath.Join(filepath.Dir(bin), "resources", "glm", "zcode.cjs")
			if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(script, []byte("// bundled CLI\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(bin, []byte(`#!/bin/sh
[ "$ELECTRON_RUN_AS_NODE" = 1 ] && [ -f "$1" ] && [ "$2" = --version ] || exit 42
printf '0.17.1\n'
`), 0o755); err != nil {
				t.Fatal(err)
			}
			origPaths := zcodeDesktopAppBundlePaths
			t.Cleanup(func() { zcodeDesktopAppBundlePaths = origPaths })
			zcodeDesktopAppBundlePaths = func() []string {
				if source == "default install" {
					return []string{bin}
				}
				return nil
			}
			origResolve := resolveAgentsViaLoginShell
			t.Cleanup(func() { resolveAgentsViaLoginShell = origResolve })
			resolveAgentsViaLoginShell = func([]string) map[string]string { return nil }
			resetShellResolveCacheForTest(t)
			t.Setenv("PATH", root)
			t.Setenv("MULTICA_ZCODE_PATH", "")
			t.Setenv("MULTICA_ZCODE_MODEL", "zai/glm-5.3")
			switch source {
			case "PATH":
				link := filepath.Join(root, "zcode")
				if err := os.Symlink(bin, link); err != nil {
					t.Fatal(err)
				}
			case "login shell":
				resolveAgentsViaLoginShell = func([]string) map[string]string { return map[string]string{"zcode": bin} }
			case "override":
				t.Setenv("MULTICA_ZCODE_PATH", bin)
			}
			entry, ok := probeAgentCLIs()["zcode"]
			if !ok || entry.Path != bin || entry.Model != "zai/glm-5.3" {
				t.Fatalf("discovered ZCode = %+v, present = %v", entry, ok)
			}
			version, err := agent.DetectVersion(context.Background(), agent.NewCommand(entry.Path, nil).ForVersionProbe("zcode"))
			if err != nil || version != "0.17.1" {
				t.Fatalf("version = %q, err = %v", version, err)
			}
		})
	}
}
