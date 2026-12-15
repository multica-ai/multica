package main

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// A group command's Long once went unrendered because subHelpTemplate printed
// only Short, and rules written there never reached anyone. Every Long set on
// a listed command must show up in its --help. Unavailable commands (cobra's
// own help and hidden completion commands) keep cobra's templates.
func TestHelpRendersLongOnEveryCommand(t *testing.T) {
	var walk func(cmd *cobra.Command)
	walk = func(cmd *cobra.Command) {
		for _, c := range cmd.Commands() {
			if !c.IsAvailableCommand() {
				continue
			}
			if c.Long != "" {
				if help := renderHelp(t, c); !strings.Contains(help, c.Long) {
					t.Errorf("%s --help does not render its Long; rendered:\n%s", c.CommandPath(), help)
				}
			}
			walk(c)
		}
	}
	walk(rootCmd)
}

// The root help template lists only grouped commands, so a top-level command
// without a GroupID is silently missing from `multica --help` (doc and
// environment once were). Every available top-level command must be listed.
func TestRootHelpListsEveryCommand(t *testing.T) {
	help := renderHelp(t, rootCmd)
	for _, c := range rootCmd.Commands() {
		if !c.IsAvailableCommand() {
			continue
		}
		if !strings.Contains(help, "  "+c.Name()+":") {
			t.Errorf("multica --help does not list %q; set its GroupID in main.go", c.Name())
		}
	}
}

func TestIssueWakeupPRChecksHelp(t *testing.T) {
	for _, action := range []string{"create", "update"} {
		cmd, _, err := rootCmd.Find([]string{"issue", "wakeup", action})
		if err != nil {
			t.Fatal(err)
		}
		help := renderHelp(t, cmd)
		for _, want := range []string{"--until-pr", "checks_passed", "checks_failed", "after registration"} {
			if !strings.Contains(help, want) {
				t.Errorf("%s --help missing %q", cmd.CommandPath(), want)
			}
		}
	}
	cmd := newIssueWakeupCommand()
	cmd.SetArgs([]string{"events"})
	out, err := captureStdout(t, cmd.Execute)
	if err != nil || !strings.Contains(out, "--until-pr checks|checks_passed|checks_failed|merged|conflicts") {
		t.Fatalf("wakeup events missing PR conditions: %s, err=%v", out, err)
	}
}

// Subcommand templates once hard-coded an extra "--help   Show help for
// command" line under INHERITED FLAGS, so every page listed --help twice.
// Cobra already adds -h/--help to each command's own FLAGS; every help page
// must list it exactly once. Only flag lines count: examples may mention --help.
func TestHelpListsHelpFlagOnce(t *testing.T) {
	var walk func(cmd *cobra.Command)
	walk = func(cmd *cobra.Command) {
		// Cobra adds the help flag right before rendering; mirror that here.
		cmd.InitDefaultHelpFlag()
		help := renderHelp(t, cmd)
		count := 0
		for _, line := range strings.Split(help, "\n") {
			fields := strings.Fields(line)
			if len(fields) == 0 {
				continue
			}
			if fields[0] == "--help" || (fields[0] == "-h," && len(fields) > 1 && fields[1] == "--help") {
				count++
			}
		}
		if count != 1 {
			t.Errorf("%s --help lists the --help flag %d times; want 1. Rendered:\n%s", cmd.CommandPath(), count, help)
		}
		for _, c := range cmd.Commands() {
			if c.IsAvailableCommand() {
				walk(c)
			}
		}
	}
	walk(rootCmd)
}
