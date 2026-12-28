package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/pkg/agent"
)

var agentQuotaCmd = &cobra.Command{
	Use:   "quota <agent-id>",
	Short: "Read the agent's current runtime quota snapshot, without starting a run",
	Args:  exactArgs(1),
	RunE:  runAgentQuota,
}

func runAgentQuota(cmd *cobra.Command, args []string) error {
	if out, _ := cmd.Flags().GetString("output"); out != "json" {
		return fmt.Errorf("quota supports --output json")
	}
	id, err := uuid.Parse(args[0])
	if err != nil {
		return fmt.Errorf("invalid agent ID")
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	var a struct {
		Model        string
		Availability string `json:"runtime_availability"`
		RuntimeID    string `json:"runtime_id"`
		Bound        bool   `json:"runtime_bound"`
	}
	if err := client.GetJSON(ctx, "/api/agents/"+id.String(), &a); err != nil {
		return err
	}
	var snapshot struct {
		Provider string                   `json:"provider"`
		Limits   *agent.RateLimitSnapshot `json:"rate_limits"`
	}
	state := "unbound"
	if a.Bound && a.RuntimeID != "" {
		state = "missing"
		rid, err := uuid.Parse(a.RuntimeID)
		if err != nil {
			return fmt.Errorf("invalid runtime ID")
		}
		if err := client.GetJSON(ctx, "/api/runtimes/"+rid.String()+"/rate-limits", &snapshot); err != nil {
			return err
		}
	}
	if limits := snapshot.Limits; limits != nil {
		now := time.Now()
		if (snapshot.Provider == "antigravity" || snapshot.Provider == "") && strings.HasPrefix(a.Model, "gemini-") {
			*limits, state = agent.GeminiQuota(*limits, a.Model, now)
		}
		if snapshot.Provider == "dsh" && limits.Credits != nil {
			switch {
			case !strings.HasPrefix(a.Model, "deepseek-account/"):
				limits.Credits = nil
				state = "no_matching_pool"
			case !agent.FreshDSHBalance(limits.ObservedAt, now):
				limits.Credits = nil
				state = "stale"
			}
		}
		if len(limits.Windows) == 0 && (limits.Credits == nil || !limits.Credits.HasCredits && !limits.Credits.Unlimited) {
			snapshot.Limits = nil
		} else {
			state = "reported"
		}
	}
	return cli.PrintJSON(os.Stdout, map[string]any{
		"agent_id": id.String(), "model": a.Model,
		"runtime_id": a.RuntimeID, "runtime_availability": a.Availability,
		"quota_state": state, "rate_limits": snapshot.Limits,
	})
}
