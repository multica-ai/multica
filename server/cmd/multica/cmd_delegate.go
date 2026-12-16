package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

var delegateCmd = &cobra.Command{
	Use:   "delegate --prompt <text> --dynamic-agent <agent-name>",
	Short: "Delegate a one-off task to a dynamic agent",
	Long: "Creates an issue whose description is the runtime task prompt and assigns it to a dynamic agent. " +
		"The agent's instructions stay thin; the real role and task come from --prompt at run time. " +
		"The dynamic agent is reused across delegations — no agent is created or destroyed here.",
	RunE: runDelegate,
}

type delegateResult struct {
	IssueID      string `json:"issue_id"`
	Identifier   string `json:"identifier"`
	DynamicAgent string `json:"dynamic_agent"`
	AgentID      string `json:"agent_id"`
	Model        string `json:"model"`
	RunID        string `json:"run_id,omitempty"`
	RunStatus    string `json:"run_status,omitempty"`
	RunMessages  []struct {
		Seq     int    `json:"seq"`
		Type    string `json:"type"`
		Content string `json:"content"`
		Output  string `json:"output"`
	} `json:"run_messages,omitempty"`
}

func init() {
	delegateCmd.Flags().String("prompt", "", "Task prompt, injected at run time as the issue description (required)")
	delegateCmd.Flags().String("prompt-file", "", "Read the task prompt from a UTF-8 file")
	delegateCmd.Flags().String("dynamic-agent", "", "Dynamic agent name (required, e.g. agent:code:codex:MODEL_ID)")
	delegateCmd.Flags().String("title", "", "Issue title (default: derived from the prompt)")
	delegateCmd.Flags().String("parent", "", "Parent issue id or identifier; makes the delegated issue a child so the parent assignee is woken when it closes")
	delegateCmd.Flags().Bool("wait", false, "Wait for the delegated run to finish and print its result")
	delegateCmd.Flags().Int("timeout", 600, "Seconds to wait with --wait")
	delegateCmd.Flags().String("output", "table", "Output format: table or json")
}

func runDelegate(cmd *cobra.Command, _ []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	prompt, _ := cmd.Flags().GetString("prompt")
	promptFile, _ := cmd.Flags().GetString("prompt-file")
	if promptFile != "" {
		data, err := os.ReadFile(promptFile)
		if err != nil {
			return fmt.Errorf("read prompt file: %w", err)
		}
		prompt = string(data)
	}
	if strings.TrimSpace(prompt) == "" {
		return fmt.Errorf("provide --prompt or --prompt-file")
	}

	agentName, _ := cmd.Flags().GetString("dynamic-agent")
	if agentName == "" {
		return fmt.Errorf("--dynamic-agent is required")
	}

	// Resolve the dynamic agent by name. Reusing an existing agent is the whole
	// point: delegate never creates or archives agents.
	agents, err := loadDynamicAgents(ctx, client)
	if err != nil {
		return fmt.Errorf("list dynamic agents: %w", err)
	}
	var agent *dynamicAgent
	for i := range agents {
		if agents[i].Name == agentName {
			agent = &agents[i]
			break
		}
	}
	if agent == nil {
		return fmt.Errorf("dynamic agent %q not found; create it with 'multica dynamic-agent create' first", agentName)
	}

	title, _ := cmd.Flags().GetString("title")
	if title == "" {
		// First line, bounded — a readable issue title without dumping the
		// whole task prompt into the listing.
		first := strings.TrimSpace(strings.SplitN(prompt, "\n", 2)[0])
		runes := []rune(first)
		if len(runes) > 80 {
			first = string(runes[:80]) + "…"
		}
		title = fmt.Sprintf("[delegate] %s", first)
	}

	body := map[string]any{
		"title":           title,
		"description":     prompt,
		"assignee_type":   "agent",
		"assignee_id":     agent.ID,
		"allow_duplicate": true,
	}

	// A child issue wakes its parent's assignee when it closes. That is how
	// the orchestrator gets the result without blocking on delegate --wait.
	if parentRef, _ := cmd.Flags().GetString("parent"); parentRef != "" {
		parentIssue, err := resolveIssueRef(ctx, client, parentRef)
		if err != nil {
			return fmt.Errorf("resolve parent issue: %w", err)
		}
		body["parent_issue_id"] = parentIssue.ID
	}
	var issue struct {
		ID         string `json:"id"`
		Identifier string `json:"identifier"`
	}
	if err := client.PostJSON(ctx, "/api/issues", body, &issue); err != nil {
		return fmt.Errorf("create delegated issue: %w", err)
	}

	result := delegateResult{
		IssueID:      issue.ID,
		Identifier:   issue.Identifier,
		DynamicAgent: agent.Name,
		AgentID:      agent.ID,
		Model:        agent.Model,
	}

	wait, _ := cmd.Flags().GetBool("wait")
	if wait {
		timeout, _ := cmd.Flags().GetInt("timeout")
		if timeout < 1 {
			return fmt.Errorf("--timeout must be at least 1 second")
		}
		deadline := time.Now().Add(time.Duration(timeout) * time.Second)
		for {
			var runs []struct {
				ID     string `json:"id"`
				Status string `json:"status"`
			}
			if err := client.GetJSON(ctx, "/api/issues/"+issue.ID+"/task-runs", &runs); err != nil {
				return fmt.Errorf("list runs: %w", err)
			}
			if len(runs) > 0 {
				run := runs[0]
				result.RunID = run.ID
				result.RunStatus = run.Status
				if isTerminalRunStatus(run.Status) {
					var msgs []struct {
						Seq     int    `json:"seq"`
						Type    string `json:"type"`
						Content string `json:"content"`
						Output  string `json:"output"`
					}
					if err := client.GetJSON(ctx, "/api/tasks/"+run.ID+"/messages", &msgs); err == nil {
						result.RunMessages = msgs
					}
					break
				}
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("timed out waiting for run (last status: %s); issue: %s", result.RunStatus, issue.Identifier)
			}
			time.Sleep(2 * time.Second)
		}
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, result)
	}
	fmt.Printf("Delegated %s to dynamic agent %s (model %s)\n", result.Identifier, result.DynamicAgent, result.Model)
	if wait {
		fmt.Printf("Run %s: %s\n", result.RunID, result.RunStatus)
		for _, m := range result.RunMessages {
			content := m.Content
			if content == "" {
				content = m.Output
			}
			if content != "" {
				fmt.Printf("  [%s] %s\n", m.Type, content)
			}
		}
	}
	return nil
}

func isTerminalRunStatus(status string) bool {
	switch strings.ToLower(status) {
	case "completed", "failed", "cancelled", "canceled", "timeout", "timed_out":
		return true
	default:
		return false
	}
}
