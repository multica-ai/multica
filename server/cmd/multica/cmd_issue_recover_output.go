package main

import (
	"context"
	"fmt"
	"net/url"
	"os"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/spf13/cobra"
)

var issueRecoverOutputCmd = &cobra.Command{
	Use:   "recover-output <issue-id> <run-id>",
	Short: "Recover a completed run's retained result onto its issue",
	Long:  "Recover a retained result without rerunning the agent or dispatching its mentions. Large results are verified and attached. Repeated recovery is idempotent. Use --dry-run to inspect the proposed delivery first.",
	Args:  exactArgs(2),
	RunE:  runIssueRecoverOutput,
}

func init() {
	issueCmd.AddCommand(issueRecoverOutputCmd)
	issueRecoverOutputCmd.Flags().Bool("dry-run", false, "Inspect delivery without creating comments or uploading files")
	issueRecoverOutputCmd.Flags().String("output", "json", "Output format: table or json")
}

func runIssueRecoverOutput(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	issue, err := resolveIssueRef(ctx, client, args[0])
	if err != nil {
		return err
	}
	task, err := resolveTaskRunID(ctx, client, issue.ID, args[1])
	if err != nil {
		return err
	}
	dryRun, _ := cmd.Flags().GetBool("dry-run")
	var result map[string]any
	path := "/api/issues/" + url.PathEscape(issue.ID) + "/tasks/" + url.PathEscape(task.ID) + "/recover-output"
	if err := client.PostJSON(ctx, path, map[string]bool{"dry_run": dryRun}, &result); err != nil {
		return fmt.Errorf("recover output: %w", err)
	}
	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, result)
	}
	cli.PrintTable(os.Stdout, []string{"RUN", "COMMENT", "CREATED", "WOULD CREATE", "DRY RUN"}, [][]string{{
		task.ID, strVal(result, "comment_id"), fmt.Sprint(result["created"]), fmt.Sprint(result["would_create"]), fmt.Sprint(result["dry_run"]),
	}})
	return nil
}
