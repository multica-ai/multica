package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

// Dynamic agents are ordinary agents with a reserved naming convention. No
// server-side changes are needed: a dynamic agent is identified by the
// "agent:" prefix on the agent name, and the rest of the name encodes
// capability, provider and model. Keeping this as a convention means the user
// sees and manages them as normal agents in the UI, and the orchestrating
// agent can discover them with the existing `multica agent list` API.
const dynamicAgentPrefix = "agent:"

// dynamicAgentInstructions is deliberately thin. The real role and task
// arrive at run time in the issue description (the task prompt). A dynamic
// agent only fixes the durable behavior boundary so reused runs stay in scope.
const dynamicAgentInstructions = "You are a task executor. Follow the task prompt in the issue description exactly. " +
	"Do not expand scope, do not invent requirements, and do not act on anything outside the described task. " +
	"Report the result concisely in a comment on the issue."

var dynamicAgentCmd = &cobra.Command{
	Use:   "dynamic-agent",
	Short: "Manage dynamic agents (reusable agents bound to a model)",
}

var dynamicAgentListCmd = &cobra.Command{
	Use:   "list",
	Short: "List dynamic agents",
	RunE:  runDynamicAgentList,
}

var dynamicAgentCreateCmd = &cobra.Command{
	Use:   "create <capability> --runtime-id <id> --model <model>",
	Short: "Create a dynamic agent",
	Args:  exactArgs(1),
	RunE:  runDynamicAgentCreate,
}

var dynamicAgentShowCmd = &cobra.Command{
	Use:   "show <agent-name>",
	Short: "Show a dynamic agent's details",
	Args:  exactArgs(1),
	RunE:  runDynamicAgentShow,
}

type dynamicAgentSkill struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
}

type dynamicAgent struct {
	ID           string              `json:"id"`
	Name         string              `json:"name"`
	Description  string              `json:"description"`
	Instructions string              `json:"instructions"`
	RuntimeID    string              `json:"runtime_id"`
	Model        string              `json:"model"`
	Skills       []dynamicAgentSkill `json:"skills,omitempty"`
	ArchivedAt   *string             `json:"archived_at"`
}

func init() {
	dynamicAgentCmd.AddCommand(dynamicAgentListCmd)
	dynamicAgentCmd.AddCommand(dynamicAgentCreateCmd)
	dynamicAgentCmd.AddCommand(dynamicAgentShowCmd)

	dynamicAgentListCmd.Flags().String("output", "table", "Output format: table or json")
	dynamicAgentCreateCmd.Flags().String("runtime-id", "", "Runtime ID (required)")
	dynamicAgentCreateCmd.Flags().String("model", "", "Model identifier (required)")
	dynamicAgentCreateCmd.Flags().String("provider", "", "Provider name for the agent name (default: derived from runtime)")
	dynamicAgentCreateCmd.Flags().StringSlice("skill-ids", nil, "Workspace skill IDs to bind to the dynamic agent")
	dynamicAgentCreateCmd.Flags().String("output", "table", "Output format: table or json")
	dynamicAgentShowCmd.Flags().String("output", "table", "Output format: table or json")
}

func isDynamicAgent(a dynamicAgent) bool {
	return strings.HasPrefix(a.Name, dynamicAgentPrefix)
}

func loadDynamicAgents(ctx context.Context, client *cli.APIClient) ([]dynamicAgent, error) {
	var agents []dynamicAgent
	if err := client.GetJSON(ctx, "/api/agents", &agents); err != nil {
		return nil, err
	}
	matched := make([]dynamicAgent, 0, len(agents))
	for _, a := range agents {
		if isDynamicAgent(a) && a.ArchivedAt == nil {
			matched = append(matched, a)
		}
	}
	return matched, nil
}

func runDynamicAgentList(cmd *cobra.Command, _ []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	agents, err := loadDynamicAgents(ctx, client)
	if err != nil {
		return fmt.Errorf("list dynamic agents: %w", err)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, agents)
	}
	rows := make([][]string, 0, len(agents))
	for _, a := range agents {
		rows = append(rows, []string{a.Name, a.Model, a.RuntimeID})
	}
	cli.PrintTable(os.Stdout, []string{"NAME", "MODEL", "RUNTIME ID"}, rows)
	return nil
}

func runDynamicAgentShow(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	agents, err := loadDynamicAgents(ctx, client)
	if err != nil {
		return fmt.Errorf("list dynamic agents: %w", err)
	}
	var found *dynamicAgent
	for i := range agents {
		if agents[i].Name == args[0] {
			found = &agents[i]
			break
		}
	}
	if found == nil {
		return fmt.Errorf("dynamic agent %q not found", args[0])
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, found)
	}
	skillNames := make([]string, 0, len(found.Skills))
	for _, s := range found.Skills {
		if s.Enabled {
			skillNames = append(skillNames, s.Name)
		}
	}
	fmt.Printf("Name: %s\nModel: %s\nRuntime: %s\nSkills: %v\nInstructions: %s\n",
		found.Name, found.Model, found.RuntimeID, skillNames, found.Instructions)
	return nil
}

func runDynamicAgentCreate(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	runtimeID, _ := cmd.Flags().GetString("runtime-id")
	model, _ := cmd.Flags().GetString("model")
	if runtimeID == "" || model == "" {
		return fmt.Errorf("--runtime-id and --model are required")
	}
	provider, _ := cmd.Flags().GetString("provider")
	skillIDs, _ := cmd.Flags().GetStringSlice("skill-ids")

	// Derive a short, stable model token for the name. Keep it readable and
	// safe to use on a shell command line.
	shortModel := model
	if i := strings.LastIndex(shortModel, "/"); i >= 0 {
		shortModel = shortModel[i+1:]
	}
	shortModel = strings.NewReplacer(" ", "-", ":", "-").Replace(shortModel)

	name := fmt.Sprintf("%s%s:%s:%s", dynamicAgentPrefix, args[0], provider, shortModel)
	if provider == "" {
		name = fmt.Sprintf("%s%s:%s", dynamicAgentPrefix, args[0], shortModel)
	}

	body := map[string]any{
		"name":         name,
		"description":  fmt.Sprintf("Dynamic agent for %s tasks using %s", args[0], model),
		"instructions": dynamicAgentInstructions,
		"runtime_id":   runtimeID,
		"model":        model,
	}
	if len(skillIDs) > 0 {
		body["skill_ids"] = skillIDs
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	var agent dynamicAgent
	if err := client.PostJSON(ctx, "/api/agents", body, &agent); err != nil {
		return fmt.Errorf("create dynamic agent: %w", err)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, agent)
	}
	fmt.Printf("Created dynamic agent %s (id: %s)\n", agent.Name, agent.ID)
	return nil
}
