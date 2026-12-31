package main

import (
	"os"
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
