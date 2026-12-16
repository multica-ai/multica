package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/agentconfig"
	"github.com/multica-ai/multica/server/internal/cli"
)

var runtimeCmd = &cobra.Command{
	Use:   "runtime",
	Short: "Work with agent runtimes",
}

var runtimeListCmd = &cobra.Command{
	Use:   "list",
	Short: "List runtimes in the workspace",
	RunE:  runRuntimeList,
}

var runtimeUsageCmd = &cobra.Command{
	Use:   "usage <runtime-id>",
	Short: "Get token usage for a runtime",
	Args:  exactArgs(1),
	RunE:  runRuntimeUsage,
}

var runtimeActivityCmd = &cobra.Command{
	Use:   "activity <runtime-id>",
	Short: "Get hourly run activity for a runtime",
	Args:  exactArgs(1),
	RunE:  runRuntimeActivity,
}

var runtimeUpdateCmd = &cobra.Command{
	Use:   "update <runtime-id>",
	Short: "Initiate a CLI update on a runtime",
	Args:  exactArgs(1),
	RunE:  runRuntimeUpdate,
}

var runtimeModelsCmd = &cobra.Command{
	Use:   "models <runtime-id>",
	Short: "List the models available on a runtime",
	Args:  exactArgs(1),
	RunE:  runRuntimeModels,
}

var runtimeRenameCmd = &cobra.Command{
	Use:   "rename <runtime-id> <name>",
	Short: "Set a custom display name for a runtime",
	Long: "Set (or clear) a runtime's custom display name.\n\n" +
		"Pass an empty name (\"\") to clear the custom name and fall back to the default. " +
		"Use --machine to apply the name to every runtime on the same machine.",
	Args: exactArgs(2),
	RunE: runRuntimeRename,
}

var runtimeConcurrencyCmd = &cobra.Command{
	Use:   "concurrency <runtime-id> <limit|none>",
	Short: "Set or clear a runtime-wide concurrency limit",
	Long: "Limit how many runs may be in progress at once across every agent bound to this runtime.\n\n" +
		"Each agent's own limit still applies; this caps their combined work, e.g. when several " +
		"agents share one local GPU. Pass \"none\" to remove the limit.",
	Args: exactArgs(2),
	RunE: runRuntimeConcurrency,
}

var runtimeDeleteCmd = &cobra.Command{
	Use:   "delete <runtime-id>",
	Short: "Delete a runtime from the workspace",
	Long: "Delete a runtime registration from the workspace.\n\n" +
		"By default this refuses when active agents are still bound to the runtime. " +
		"Pass --cascade to unbind those agents, cancel their queued or active runs, and delete the runtime. " +
		"Unbound agents keep their configuration, chats and run history; bind them to another runtime to run them again.",
	Args: exactArgs(1),
	RunE: runRuntimeDelete,
}

func init() {
	runtimeCmd.AddCommand(runtimeListCmd)
	runtimeCmd.AddCommand(runtimeUsageCmd)
	runtimeCmd.AddCommand(runtimeActivityCmd)
	runtimeCmd.AddCommand(runtimeModelsCmd)
	runtimeCmd.AddCommand(runtimeUpdateCmd)
	runtimeCmd.AddCommand(runtimeRenameCmd)
	runtimeCmd.AddCommand(runtimeConcurrencyCmd)
	runtimeCmd.AddCommand(runtimeDeleteCmd)

	// runtime list
	runtimeListCmd.Flags().String("output", "table", "Output format: table or json")

	// runtime usage
	runtimeUsageCmd.Flags().String("output", "table", "Output format: table or json")
	runtimeUsageCmd.Flags().Int("days", 90, "Number of days of usage data to retrieve (max 365)")

	// runtime activity
	runtimeActivityCmd.Flags().String("output", "table", "Output format: table or json")

	// runtime models
	runtimeModelsCmd.Flags().String("output", "table", "Output format: table or json")
	runtimeModelsCmd.Flags().Int("timeout", 30, "Seconds to wait for the runtime to report its models")

	// runtime update
	runtimeUpdateCmd.Flags().String("target-version", "", "Target version to update to (required)")
	runtimeUpdateCmd.Flags().String("output", "json", "Output format: table or json")
	runtimeUpdateCmd.Flags().Bool("wait", false, "Wait for update to complete (poll until done)")

	// runtime rename
	runtimeRenameCmd.Flags().Bool("machine", false, "Apply the name to every runtime on the same machine")
	runtimeRenameCmd.Flags().String("output", "table", "Output format: table or json")

	// runtime concurrency
	runtimeConcurrencyCmd.Flags().String("output", "table", "Output format: table or json")

	// runtime delete
	runtimeDeleteCmd.Flags().Bool("cascade", false, "Unbind active agents from the runtime, cancel their runs, then delete the runtime")
	runtimeDeleteCmd.Flags().String("output", "table", "Output format: table or json")
}

// Runtime commands

func runRuntimeList(cmd *cobra.Command, _ []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	var runtimes []map[string]any
	if err := client.GetJSON(ctx, "/api/runtimes", &runtimes); err != nil {
		return fmt.Errorf("list runtimes: %w", err)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, runtimes)
	}

	headers := []string{"ID", "NAME", "MODE", "PROVIDER", "STATUS", "LAST_SEEN"}
	rows := make([][]string, 0, len(runtimes))
	for _, rt := range runtimes {
		rows = append(rows, []string{
			strVal(rt, "id"),
			strVal(rt, "name"),
			strVal(rt, "runtime_mode"),
			strVal(rt, "provider"),
			strVal(rt, "status"),
			strVal(rt, "last_seen_at"),
		})
	}
	cli.PrintTable(os.Stdout, headers, rows)
	return nil
}

func runRuntimeUsage(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	days, _ := cmd.Flags().GetInt("days")
	if days < 1 || days > 365 {
		return fmt.Errorf("--days must be between 1 and 365")
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	var usage []map[string]any
	path := fmt.Sprintf("/api/runtimes/%s/usage?days=%d", args[0], days)
	if err := client.GetJSON(ctx, path, &usage); err != nil {
		return fmt.Errorf("get runtime usage: %w", err)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, usage)
	}

	headers := []string{"DATE", "PROVIDER", "MODEL", "INPUT_TOKENS", "OUTPUT_TOKENS", "CACHE_READ", "CACHE_WRITE"}
	rows := make([][]string, 0, len(usage))
	for _, u := range usage {
		rows = append(rows, []string{
			strVal(u, "date"),
			strVal(u, "provider"),
			strVal(u, "model"),
			strVal(u, "input_tokens"),
			strVal(u, "output_tokens"),
			strVal(u, "cache_read_tokens"),
			strVal(u, "cache_write_tokens"),
		})
	}
	cli.PrintTable(os.Stdout, headers, rows)
	return nil
}

func runRuntimeActivity(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	var activity []map[string]any
	if err := client.GetJSON(ctx, "/api/runtimes/"+args[0]+"/activity", &activity); err != nil {
		return fmt.Errorf("get runtime activity: %w", err)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, activity)
	}

	headers := []string{"HOUR", "COUNT"}
	rows := make([][]string, 0, len(activity))
	for _, a := range activity {
		rows = append(rows, []string{
			strVal(a, "hour"),
			strVal(a, "count"),
		})
	}
	cli.PrintTable(os.Stdout, headers, rows)
	return nil
}

func runRuntimeModels(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	runtimeID := args[0]
	var req struct {
		ID string `json:"id"`
	}
	if err := client.PostJSON(ctx, "/api/runtimes/"+runtimeID+"/models", map[string]any{}, &req); err != nil {
		return fmt.Errorf("list models: %w", err)
	}

	timeout, _ := cmd.Flags().GetInt("timeout")
	if timeout < 1 {
		return fmt.Errorf("--timeout must be at least 1 second")
	}
	deadline := time.Now().Add(time.Duration(timeout) * time.Second)

	var result struct {
		Status string `json:"status"`
		Models []struct {
			ID       string `json:"id"`
			Label    string `json:"label"`
			Provider string `json:"provider"`
		} `json:"models"`
	}
	for {
		if err := client.GetJSON(ctx, "/api/runtimes/"+runtimeID+"/models/"+req.ID, &result); err != nil {
			return fmt.Errorf("get model list: %w", err)
		}
		if result.Status == "completed" || result.Status == "failed" || result.Status == "timeout" {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for runtime %s to report models (last status: %s)", runtimeID, result.Status)
		}
		time.Sleep(time.Second)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, result)
	}
	if result.Status != "completed" {
		return fmt.Errorf("model discovery %s", result.Status)
	}
	rows := make([][]string, 0, len(result.Models))
	for _, m := range result.Models {
		rows = append(rows, []string{m.ID, m.Label, m.Provider})
	}
	cli.PrintTable(os.Stdout, []string{"ID", "LABEL", "PROVIDER"}, rows)
	return nil
}

func runRuntimeDelete(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	runtimeID := args[0]
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	var conflict runtimeDeleteConflictPayload
	hadConflict := false
	err = client.DeleteJSONWithConflict(ctx, "/api/runtimes/"+runtimeID, func(body io.Reader) error {
		hadConflict = true
		return readRuntimeDeleteConflict(body, &conflict)
	})
	if err != nil {
		if hadConflict {
			return err
		}
		return fmt.Errorf("delete runtime: %w", err)
	}
	if !hadConflict {
		return printRuntimeDeleteResult(cmd, map[string]any{
			"id":      runtimeID,
			"deleted": true,
		})
	}

	cascade, _ := cmd.Flags().GetBool("cascade")
	if !cascade {
		return fmt.Errorf(
			"delete runtime: runtime has active agents bound to it (%s); rebind them to another runtime first, or rerun with --cascade to unbind them and delete the runtime (the agents and their history are kept)",
			strings.Join(conflict.AgentDisplays(), ", "),
		)
	}

	body := map[string]any{
		"expected_active_agent_ids": conflict.AgentIDs(),
	}
	var result map[string]any
	if err := client.PostJSON(ctx, "/api/runtimes/"+runtimeID+"/unbind-agents-and-delete", body, &result); err != nil {
		var httpErr *cli.HTTPError
		if errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusConflict {
			// A changed plan includes fresh agent instructions. Do not retain
			// that body in the error chain, even for --debug output.
			var refusal struct {
				Error string `json:"error"`
			}
			if json.Unmarshal([]byte(httpErr.Body), &refusal) == nil && refusal.Error != "" {
				return fmt.Errorf("cascade delete runtime: %s", refusal.Error)
			}
			return errors.New("cascade delete runtime: server refused confirmation; recheck active-agent bindings and retry")
		}
		return fmt.Errorf("cascade delete runtime: %w", err)
	}
	result["id"] = runtimeID
	result["deleted"] = true
	return printRuntimeDeleteResult(cmd, result)
}

func runRuntimeRename(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	machine, _ := cmd.Flags().GetBool("machine")
	body := map[string]any{"custom_name": args[1]}
	if machine {
		body["apply_to_machine"] = true
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	var rt map[string]any
	if err := client.PatchJSON(ctx, "/api/runtimes/"+args[0], body, &rt); err != nil {
		return fmt.Errorf("rename runtime: %w", err)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, rt)
	}

	if strings.TrimSpace(args[1]) == "" {
		fmt.Fprintf(os.Stderr, "Custom name cleared; runtime is now %q.\n", strVal(rt, "name"))
	} else {
		fmt.Fprintf(os.Stderr, "Runtime renamed to %q.\n", strVal(rt, "custom_name"))
	}
	return nil
}

// parseRuntimeConcurrencyArg maps the CLI argument onto the PATCH value:
// "none" clears the limit (JSON null), otherwise an integer in the agent
// limit range.
func parseRuntimeConcurrencyArg(arg string) (any, error) {
	if strings.EqualFold(strings.TrimSpace(arg), "none") {
		return nil, nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(arg))
	if err != nil || n < int(agentconfig.MinMaxConcurrentTasks) || n > int(agentconfig.MaxMaxConcurrentTasks) {
		return nil, fmt.Errorf("limit must be \"none\" or an integer between %d and %d", agentconfig.MinMaxConcurrentTasks, agentconfig.MaxMaxConcurrentTasks)
	}
	return n, nil
}

func runRuntimeConcurrency(cmd *cobra.Command, args []string) error {
	limit, err := parseRuntimeConcurrencyArg(args[1])
	if err != nil {
		return err
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	var rt map[string]any
	body := map[string]any{"max_concurrent_tasks": limit}
	if err := client.PatchJSON(ctx, "/api/runtimes/"+args[0], body, &rt); err != nil {
		return fmt.Errorf("set runtime concurrency: %w", err)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, rt)
	}
	if limit == nil {
		fmt.Fprintln(os.Stderr, "Runtime concurrency limit removed.")
	} else {
		fmt.Fprintf(os.Stderr, "Runtime concurrency limit set to %d.\n", limit)
	}
	return nil
}

// runtimeUpdatePollInterval spaces the status checks of `runtime update --wait`.
// Tests shorten it.
var runtimeUpdatePollInterval = 2 * time.Second

func runRuntimeUpdate(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	targetVersion, _ := cmd.Flags().GetString("target-version")
	if targetVersion == "" {
		return fmt.Errorf("--target-version is required")
	}

	ctx, cancel := context.WithTimeout(context.Background(), cli.AtLeastAPITimeout(150*time.Second))
	defer cancel()

	body := map[string]any{
		"target_version": targetVersion,
	}

	var update map[string]any
	if err := client.PostJSON(ctx, "/api/runtimes/"+args[0]+"/update", body, &update); err != nil {
		return fmt.Errorf("initiate update: %w", err)
	}

	wait, _ := cmd.Flags().GetBool("wait")
	if !wait {
		output, _ := cmd.Flags().GetString("output")
		if output == "json" {
			return cli.PrintJSON(os.Stdout, update)
		}
		fmt.Printf("Update initiated: %s (status: %s)\n", strVal(update, "id"), strVal(update, "status"))
		return nil
	}

	// Poll until completed/failed/timeout.
	updateID := strVal(update, "id")
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("timed out waiting for update (last status: %s)", strVal(update, "status"))
		case <-time.After(runtimeUpdatePollInterval):
		}

		if err := client.GetJSON(ctx, "/api/runtimes/"+args[0]+"/update/"+updateID, &update); err != nil {
			return fmt.Errorf("get update status: %w", err)
		}

		status := strVal(update, "status")
		if status == "completed" || status == "failed" || status == "timeout" {
			output, _ := cmd.Flags().GetString("output")
			if status != "completed" {
				// main prints the returned error, so printing the same sentence here
				// would show the failure twice. JSON stays on stdout for scripts.
				if output == "json" {
					if err := cli.PrintJSON(os.Stdout, update); err != nil {
						return err
					}
				}
				return fmt.Errorf("runtime update %s: %s", status, strVal(update, "error"))
			}
			if output == "json" {
				return cli.PrintJSON(os.Stdout, update)
			}
			fmt.Printf("Update completed: %s\n", strVal(update, "output"))
			return nil
		}
	}
}

// serverConflictMessage pulls the server's own sentence out of a 409 body.
//
// The refusals behind runtime and profile deletion are written to be read by
// the person who ran the command — they name the machine, the profile and what
// to do instead. HTTPError.Error() would bury that sentence inside a raw JSON
// dump of the whole response, which is what a blocked user used to see.
func serverConflictMessage(err error) (code string, message string, ok bool) {
	var httpErr *cli.HTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusConflict {
		return "", "", false
	}
	body := strings.TrimSpace(httpErr.Body)
	if body == "" {
		return "", "", false
	}
	var payload struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	if json.Unmarshal([]byte(body), &payload) != nil {
		// Not JSON. An older or proxied server can still put a readable
		// sentence here, and swallowing it would be worse than passing it
		// through — there is nothing to leak when the body was never
		// structured in the first place.
		return "", body, true
	}
	if strings.TrimSpace(payload.Error) == "" {
		return payload.Code, "", false
	}
	return payload.Code, payload.Error, true
}

type runtimeDeleteConflictPayload struct {
	Code         string `json:"code"`
	Error        string `json:"error"`
	ActiveAgents []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"active_agents"`
}

func readRuntimeDeleteConflict(body io.Reader, payload *runtimeDeleteConflictPayload) error {
	// This response contains full agent representations. Read the entire
	// snapshot within a bounded budget; never confirm a truncated list.
	const maxSnapshotBytes = 8 << 20
	data, err := io.ReadAll(io.LimitReader(body, maxSnapshotBytes+1))
	if err != nil || len(data) > maxSnapshotBytes {
		return errors.New("delete runtime: cannot read the complete active-agent snapshot; rebind agents before retrying")
	}
	if err := json.Unmarshal(data, payload); err != nil {
		// An invalid response can still contain agent instructions. Do not
		// print it as plain text or confirm a partial snapshot.
		return errors.New("delete runtime: invalid conflict response; no agents were unbound")
	}
	if payload.Code != "runtime_has_active_agents" {
		if payload.Error != "" {
			return errors.New(payload.Error)
		}
		return errors.New("delete runtime: server refused the request without an explanation")
	}
	if len(payload.ActiveAgents) == 0 || len(payload.AgentIDs()) != len(payload.ActiveAgents) {
		return errors.New("delete runtime: incomplete active-agent snapshot; no agents were unbound")
	}
	return nil
}

func (p runtimeDeleteConflictPayload) AgentIDs() []string {
	ids := make([]string, 0, len(p.ActiveAgents))
	for _, agent := range p.ActiveAgents {
		if agent.ID != "" {
			ids = append(ids, agent.ID)
		}
	}
	return ids
}

func (p runtimeDeleteConflictPayload) AgentDisplays() []string {
	displays := make([]string, 0, len(p.ActiveAgents))
	for _, agent := range p.ActiveAgents {
		switch {
		case agent.Name != "" && agent.ID != "":
			displays = append(displays, fmt.Sprintf("%s (%s)", agent.Name, agent.ID))
		case agent.Name != "":
			displays = append(displays, agent.Name)
		case agent.ID != "":
			displays = append(displays, agent.ID)
		}
	}
	return displays
}

func printRuntimeDeleteResult(cmd *cobra.Command, result map[string]any) error {
	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, result)
	}

	if agentsUnbound, ok := result["agents_unbound"]; ok {
		fmt.Fprintf(os.Stderr, "Runtime %s deleted; unbound %v agent(s)", strVal(result, "id"), agentsUnbound)
		if paused, ok := result["autopilots_paused"]; ok {
			fmt.Fprintf(os.Stderr, " and paused %v autopilot(s)", paused)
		}
		fmt.Fprintln(os.Stderr, ".")
		return nil
	}
	// Compatibility fallback for an older server that only returns the
	// pre-MUL-5559 mirror.
	if agentsArchived, ok := result["agents_archived"]; ok {
		fmt.Fprintf(os.Stderr, "Runtime %s deleted; processed %v agent(s).\n", strVal(result, "id"), agentsArchived)
		return nil
	}
	fmt.Fprintf(os.Stderr, "Runtime %s deleted.\n", strVal(result, "id"))
	return nil
}
