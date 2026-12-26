package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/spf13/cobra"
)

func newIssueDispatchCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "dispatch <issue> --agent <agent>",
		Short: "Queue a new run for the current agent assignee and return its task ID",
		Long:  "Queue one run without changing ownership or replacing active work. The optional comment is saved as a /note and delivered to this run. If the response is lost, check issue runs before retrying.",
		Args:  cobra.ExactArgs(1),
		RunE:  runIssueDispatch,
	}
	cmd.Flags().String("agent", "", "Current agent assignee (UUID or name)")
	_ = cmd.MarkFlagRequired("agent")
	cmd.Flags().String("comment", "", "Instruction for this run only")
	cmd.Flags().String("output", "json", "Output format: table or json")
	return cmd
}

func runIssueDispatch(cmd *cobra.Command, args []string) error {
	output, _ := cmd.Flags().GetString("output")
	if output != "json" && output != "table" {
		return errors.New("--output must be json or table")
	}
	agent, _ := cmd.Flags().GetString("agent")
	if strings.TrimSpace(agent) == "" {
		return errors.New("--agent is required")
	}
	body := make(map[string]string)
	if cmd.Flags().Changed("comment") {
		comment, _ := cmd.Flags().GetString("comment")
		if strings.TrimSpace(comment) == "" {
			return errors.New("--comment cannot be empty")
		}
		body["comment"] = comment
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	issue, err := resolveIssueRef(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}
	body["agent_id"], err = resolveAgent(ctx, client, strings.TrimSpace(agent))
	if err != nil {
		return fmt.Errorf("resolve agent: %w", err)
	}
	var receipt struct {
		TaskID     string `json:"task_id"`
		Status     string `json:"status"`
		ReasonCode string `json:"reason_code,omitempty"`
		Error      string `json:"error,omitempty"`
	}
	if err := client.PostJSON(ctx, "/api/issues/"+issue.ID+"/dispatch", body, &receipt); err != nil {
		return fmt.Errorf("dispatch issue: %w", err)
	}
	if receipt.Status != "queued" || receipt.Error != "" || (receipt.ReasonCode != "" && receipt.ReasonCode != "queued") ||
		!uuidRegexp.MatchString(receipt.TaskID) || receipt.TaskID == "00000000-0000-0000-0000-000000000000" {
		return errors.New("dispatch returned no valid queued task receipt; check issue runs before retrying")
	}
	if output == "json" {
		return cli.PrintJSON(os.Stdout, receipt)
	}
	_, err = fmt.Fprintf(os.Stdout, "Task %s queued for agent %s on %s\n", receipt.TaskID, body["agent_id"], issue.Display)
	return err
}
