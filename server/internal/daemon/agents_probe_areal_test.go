package daemon

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/multica-ai/multica/server/pkg/agent"
)

func TestProbeAgentCLIsDiscoversNativeAreal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable fixture")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeDaemonTestExecutable(t, filepath.Join(dir, "areal"), []byte("#!/bin/sh\nexit 0\n"))
	orig := resolveAgentsViaLoginShell
	t.Cleanup(func() { resolveAgentsViaLoginShell = orig })
	resolveAgentsViaLoginShell = func([]string) map[string]string { return map[string]string{} }
	resetShellResolveCacheForTest(t)
	t.Setenv("PATH", dir)
	t.Setenv("MULTICA_AREAL_PATH", "")

	if entry, ok := probeAgentCLIs()["areal"]; ok {
		t.Fatalf("unrelated areal CLI discovered as Harness: %+v", entry)
	}
	binary := filepath.Join(dir, "areal-harness")
	writeDaemonTestExecutable(t, binary, []byte("#!/bin/sh\nexit 0\n"))
	entry, ok := probeAgentCLIs()["areal"]
	if !ok || entry.Command != "areal-harness" || entry.Path != binary {
		t.Fatalf("AReaL Harness not discovered as a native family: %+v ok=%v", entry, ok)
	}
	pinned := filepath.Join(dir, "pinned-areal")
	writeDaemonTestExecutable(t, pinned, []byte("#!/bin/sh\nexit 0\n"))
	t.Setenv("MULTICA_AREAL_PATH", pinned)
	if entry := probeAgentCLIs()["areal"]; entry.Path != pinned {
		t.Fatalf("expected pinned AReaL CLI, got %+v", entry)
	}
	if providerDisplayName("areal") != "AReaL Harness" || agent.IsBuiltinRuntime("areal") {
		t.Fatal("AReaL Harness must be a native protocol family, not a self-referencing builtin descriptor")
	}
}

func TestArealRegistrationUsesBinaryVersionGate(t *testing.T) {
	for _, tc := range []struct {
		version string
		allowed bool
	}{
		{"areal 0.1.33", true}, {"areal-harness 0.1.33", true}, {"areal-harness v0.1.40", true},
		{"0.1.29", false}, {"0.1.30", true}, {"0.2.0", true}, {"0.0.0-dev", false},
	} {
		t.Run(tc.version, func(t *testing.T) {
			fx := newBatchFixture(t)
			fx.probeVersion = tc.version
			checkAgentMinVersion = agent.CheckMinVersion
			fx.daemon.cfg.Agents = map[string]AgentEntry{"areal": {Path: "/fake/areal-harness", Command: "areal-harness"}}
			runtimes, belowMin, _ := fx.daemon.detectBuiltinRuntimes(context.Background())
			if (len(runtimes) == 1) != tc.allowed || (len(belowMin) == 0) != tc.allowed {
				t.Fatalf("version %s: runtimes=%v belowMin=%v", tc.version, runtimes, belowMin)
			}
		})
	}
}
