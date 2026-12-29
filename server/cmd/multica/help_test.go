package main

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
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

// The runtime brief directs agents here instead of enumerating optional
// flags. Check what they can actually read, not just flag registration.
func TestIssueWriteHelpCoversRuntimeBriefFlags(t *testing.T) {
	for _, tc := range []struct {
		cmd   *cobra.Command
		flags []string
	}{
		{issueCreateCmd, []string{"priority", "status", "assignee", "assignee-id", "parent", "stage", "project", "attachment"}},
		{issueUpdateCmd, []string{"title", "priority", "status", "assignee", "parent", "stage", "project", "description-base-revision"}},
		{issueQuestionAskCmd, []string{"content-file", "attachment", "parent"}},
	} {
		help := renderHelp(t, tc.cmd)
		for _, flag := range tc.flags {
			if !strings.Contains(help, "--"+flag+" ") {
				t.Errorf("%s --help missing --%s", tc.cmd.CommandPath(), flag)
			}
		}
	}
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

// pflag takes the first backquoted text in a flag's usage as its value
// placeholder, so quoting a command there renders help like
// "--fields issue get". Backquotes in a usage string must name a one-word
// placeholder, as in "The revision `N` from ...".
func TestFlagUsageBackquotesNamePlaceholder(t *testing.T) {
	var walk func(cmd *cobra.Command)
	walk = func(cmd *cobra.Command) {
		cmd.LocalFlags().VisitAll(func(f *pflag.Flag) {
			if !strings.Contains(f.Usage, "`") {
				return
			}
			if name, _ := pflag.UnquoteUsage(f); name == "" || strings.ContainsAny(name, " \t\n") {
				t.Errorf("%s --%s: help shows %q as the value placeholder; remove the backquotes from its usage", cmd.CommandPath(), f.Name, name)
			}
		})
		for _, c := range cmd.Commands() {
			walk(c)
		}
	}
	walk(rootCmd)
}
