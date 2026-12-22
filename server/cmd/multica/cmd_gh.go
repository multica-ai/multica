package main

import (
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/pkg/agent"
)

var ghCmd = &cobra.Command{
	Use:                "gh [args...]",
	Short:              "Run GitHub CLI with the active Managed Bot credential proxy",
	DisableFlagParsing: true,
	Hidden:             true,
	RunE: func(cmd *cobra.Command, args []string) error {
		if strings.TrimSpace(os.Getenv(agent.ManagedGHProxyEnv)) == "1" {
			return runRepoGHProxy(cmd, args)
		}
		if code := agent.RunManagedGH(args); code != 0 {
			return &childExitError{code: code}
		}
		return nil
	},
}
