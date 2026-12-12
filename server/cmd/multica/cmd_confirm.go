package main

import (
	"bufio"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

func confirmCLIAction(cmd *cobra.Command, prompt string) (bool, error) {
	if yes, _ := cmd.Flags().GetBool("yes"); yes {
		return true, nil
	}
	fmt.Fprint(cmd.ErrOrStderr(), prompt+" [y/N] ")
	answer, readErr := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
	answer = strings.TrimSpace(strings.ToLower(answer))
	if answer == "y" || answer == "yes" {
		return true, nil
	}
	if answer == "" && readErr != nil {
		return false, fmt.Errorf("no confirmation received (stdin is not interactive); re-run with --yes to confirm")
	}
	fmt.Fprintln(cmd.ErrOrStderr(), "Aborted.")
	return false, nil
}
