package main

import (
	"context"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

var runtimePreferenceCmd = &cobra.Command{
	Use:   "preference",
	Short: "Manage your workspace-scoped preferred runtime configuration for smart-runtime agents",
}

var runtimePreferenceGetCmd = &cobra.Command{
	Use:   "get",
	Short: "Get your preferred runtime configuration in the current workspace",
	Args:  exactArgs(0),
	RunE:  runRuntimePreferenceGet,
}

var runtimePreferenceSetCmd = &cobra.Command{
	Use:   "set",
	Short: "Update your preferred runtime configuration in the current workspace",
	Args:  exactArgs(0),
	RunE:  runRuntimePreferenceSet,
}

var runtimePreferenceResetCmd = &cobra.Command{
	Use:   "reset",
	Short: "Reset your workspace preferred runtime configuration to defaults",
	Args:  exactArgs(0),
	RunE:  runRuntimePreferenceReset,
}

func init() {
	runtimeCmd.AddCommand(runtimePreferenceCmd)
	runtimePreferenceCmd.AddCommand(runtimePreferenceGetCmd)
	runtimePreferenceCmd.AddCommand(runtimePreferenceSetCmd)
	runtimePreferenceCmd.AddCommand(runtimePreferenceResetCmd)

	runtimePreferenceGetCmd.Flags().String("output", "json", "Output format: json or table")

	runtimePreferenceSetCmd.Flags().String("runtime-id", "", "Preferred runtime ID (empty follows your first available runtime)")
	runtimePreferenceSetCmd.Flags().String("model", "", "Preferred model override; empty uses the runtime default")
	runtimePreferenceSetCmd.Flags().String("thinking-level", "", "Preferred thinking/effort level; empty uses the runtime default")
	runtimePreferenceSetCmd.Flags().String("service-tier", "", "Preferred Codex service tier; empty inherits local Codex configuration")
	runtimePreferenceSetCmd.Flags().Int32("max-concurrent-tasks", 0, "Preferred maximum concurrent runs (1-50, or 0 to follow each agent)")
	runtimePreferenceSetCmd.Flags().Bool("prioritize-over-recommended", false, "Prioritize personal preference over the agent's recommended runtime config")
	runtimePreferenceSetCmd.Flags().String("output", "json", "Output format: json or table")

	runtimePreferenceResetCmd.Flags().String("output", "json", "Output format: json or table")
}

func runRuntimePreferenceGet(cmd *cobra.Command, _ []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	var pref map[string]any
	if err := client.GetJSON(ctx, "/api/runtime-preferences", &pref); err != nil {
		return fmt.Errorf("get runtime preference: %w", err)
	}
	return printRuntimePreference(cmd, pref)
}

func runRuntimePreferenceSet(cmd *cobra.Command, _ []string) error {
	body := map[string]any{}
	if cmd.Flags().Changed("runtime-id") {
		body["runtime_id"] = flagString(cmd, "runtime-id")
	}
	if cmd.Flags().Changed("model") {
		body["model"] = flagString(cmd, "model")
	}
	if cmd.Flags().Changed("thinking-level") {
		body["thinking_level"] = flagString(cmd, "thinking-level")
	}
	if cmd.Flags().Changed("service-tier") {
		body["service_tier"] = flagString(cmd, "service-tier")
	}
	if cmd.Flags().Changed("max-concurrent-tasks") {
		maxConcurrent, _ := cmd.Flags().GetInt32("max-concurrent-tasks")
		if maxConcurrent != 0 {
			if err := validateAgentMaxConcurrentTasksFlag(maxConcurrent); err != nil {
				return err
			}
		}
		body["max_concurrent_tasks"] = maxConcurrent
	}
	if cmd.Flags().Changed("prioritize-over-recommended") {
		prioritize, _ := cmd.Flags().GetBool("prioritize-over-recommended")
		body["prioritize_over_recommended"] = prioritize
	}
	if len(body) == 0 {
		return fmt.Errorf("at least one preference flag must be specified")
	}

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	var pref map[string]any
	if err := client.PutJSON(ctx, "/api/runtime-preferences", body, &pref); err != nil {
		return fmt.Errorf("set runtime preference: %w", err)
	}
	return printRuntimePreference(cmd, pref)
}

func runRuntimePreferenceReset(cmd *cobra.Command, _ []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	var pref map[string]any
	if err := client.DeleteJSONResponse(ctx, "/api/runtime-preferences", &pref); err != nil {
		return fmt.Errorf("reset runtime preference: %w", err)
	}
	return printRuntimePreference(cmd, pref)
}

func printRuntimePreference(cmd *cobra.Command, pref map[string]any) error {
	if flagString(cmd, "output") == "json" {
		return cli.PrintJSON(os.Stdout, pref)
	}
	cli.PrintTable(os.Stdout,
		[]string{"RUNTIME_ID", "MODEL", "THINKING", "SERVICE_TIER", "MAX_RUNS", "PRIORITIZE", "PERSISTED", "STATUS"},
		[][]string{{
			strVal(pref, "runtime_id"),
			strVal(pref, "model"),
			strVal(pref, "thinking_level"),
			strVal(pref, "service_tier"),
			strVal(pref, "max_concurrent_tasks"),
			strVal(pref, "prioritize_over_recommended"),
			strVal(pref, "persisted"),
			strVal(pref, "resolution_status"),
		}},
	)
	return nil
}
