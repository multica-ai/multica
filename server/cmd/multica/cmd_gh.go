package main

import (
	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/pkg/agent"
)

var ghCmd = &cobra.Command{
	Use:                "gh [args...]",
	Short:              "Run GitHub CLI with the active Managed Bot token",
	DisableFlagParsing: true,
	Hidden:             true,
	RunE: func(_ *cobra.Command, args []string) error {
		if code := agent.RunManagedGH(args); code != 0 {
			return &childExitError{code: code}
		}
		return nil
	},
}
