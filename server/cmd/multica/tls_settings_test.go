package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/multica-ai/multica/server/internal/cli"
)

// TestPersistedDisableTLSMLKEMReachesGODEBUG is GH #11239: a daemon started
// at login never sees the user's shell GODEBUG, so the profile setting has to
// take effect inside the process, for whichever profile the command runs
// under.
func TestPersistedDisableTLSMLKEMReachesGODEBUG(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	if err := cli.SaveCLIConfigForProfile(cli.CLIConfig{DisableTLSMLKEM: true}, "tlscompat"); err != nil {
		t.Fatal(err)
	}
	profileFlag := rootCmd.PersistentFlags().Lookup("profile")
	t.Cleanup(func() {
		rootCmd.SetArgs(nil)
		_ = profileFlag.Value.Set("")
		profileFlag.Changed = false
	})

	run := func(args ...string) string {
		t.Helper()
		rootCmd.SetArgs(args)
		if _, err := captureStdout(t, rootCmd.Execute); err != nil {
			t.Fatalf("multica %v: %v", args, err)
		}
		return os.Getenv("GODEBUG")
	}

	t.Setenv("GODEBUG", "")
	if got := run("config", "show"); got != "" {
		t.Fatalf("default profile without the setting changed GODEBUG to %q", got)
	}
	if got := run("config", "show", "--profile", "tlscompat"); got != "tlsmlkem=0" {
		t.Fatalf("GODEBUG = %q, want tlsmlkem=0", got)
	}

	// An explicit GODEBUG keeps the last word.
	t.Setenv("GODEBUG", "tlsmlkem=1")
	if got := run("config", "show", "--profile", "tlscompat"); got != "tlsmlkem=1" {
		t.Fatalf("GODEBUG = %q, want the explicit tlsmlkem=1 kept", got)
	}
}

func TestPersistedTLSSettingsTaskConfigBoundary(t *testing.T) {
	for _, mode := range []string{"agent", "task", "daemon-port", "marker", "task-root"} {
		t.Run(mode, func(t *testing.T) {
			t.Chdir(t.TempDir())
			redirectTestHome(t, t.TempDir())
			for _, key := range []string{"MULTICA_AGENT_ID", "MULTICA_TASK_ID", "MULTICA_DAEMON_PORT", cli.TaskConfigRootEnv} {
				t.Setenv(key, "")
			}
			if err := cli.SaveCLIConfig(cli.CLIConfig{DisableTLSMLKEM: true}); err != nil {
				t.Fatal(err)
			}
			flag := rootCmd.PersistentFlags().Lookup("profile")
			old, changed := flag.Value.String(), flag.Changed
			t.Cleanup(func() { _ = flag.Value.Set(old); flag.Changed = changed })
			_ = flag.Value.Set("")
			switch mode {
			case "agent":
				t.Setenv("MULTICA_AGENT_ID", "synthetic-agent")
			case "task":
				t.Setenv("MULTICA_TASK_ID", "synthetic-task")
			case "daemon-port":
				t.Setenv("MULTICA_DAEMON_PORT", "23456")
			case "marker":
				if err := os.MkdirAll(".multica", 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(".multica", "daemon_task_context.json"), []byte(`{"managed_by":"multica-daemon-task"}`), 0600); err != nil {
					t.Fatal(err)
				}
			case "task-root":
				t.Setenv("MULTICA_TASK_ID", "synthetic-task")
				t.Setenv(cli.TaskConfigRootEnv, t.TempDir())
				if err := cli.SaveCLIConfig(cli.CLIConfig{DisableTLSMLKEM: true}); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("GODEBUG", "")
			applyPersistedTLSSettings()
			want := ""
			if mode == "task-root" {
				want = "tlsmlkem=0"
			}
			if got := os.Getenv("GODEBUG"); got != want {
				t.Fatalf("%s: GODEBUG=%q, want %q; owner settings must not enter task context", mode, got, want)
			}
		})
	}
}
