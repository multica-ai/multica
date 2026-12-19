package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

// Agent presets: named layers of agent settings (model, thinking level,
// instructions, launch arguments). An agent inherits from one base preset and
// may allow run presets, which an issue or chat session selects for its runs.

var agentPresetCmd = &cobra.Command{
	Use:   "preset",
	Short: "Manage agent presets: reusable settings an agent inherits (base) or an issue selects for one run (run preset)",
	Long: `Agent presets are named layers of agent settings: model, thinking_level,
instructions and custom_args. A preset may extend one parent preset.

An agent inherits from at most one base preset and may allow any number of run
presets. An issue (issue create/update --run-preset) or a chat session selects
one of the allowed run presets for its runs. Each run resolves:

  base preset chain (root first) -> the agent's own settings -> run preset chain

model and thinking_level: the last layer that sets one wins. instructions and
custom_args are appended in that order; a preset with instructions_mode or
custom_args_mode "replace" discards what came before it.

Presets are shared and stored unsealed, so they never hold credentials; keep
those in the agent's own env or custom args.`,
}

var agentPresetListCmd = &cobra.Command{
	Use:   "list",
	Short: "List the workspace's agent presets",
	Args:  exactArgs(0),
	RunE:  runAgentPresetList,
}

var agentPresetGetCmd = &cobra.Command{
	Use:   "get <preset>",
	Short: "Show one preset (by ID or name)",
	Args:  exactArgs(1),
	RunE:  runAgentPresetGet,
}

var agentPresetCreateCmd = &cobra.Command{
	Use:   "create",
	Short: "Create a preset (workspace owner or admin)",
	Args:  exactArgs(0),
	RunE:  runAgentPresetCreate,
}

var agentPresetUpdateCmd = &cobra.Command{
	Use:   "update <preset>",
	Short: "Update a preset; flags not given keep their current value (workspace owner or admin)",
	Args:  exactArgs(1),
	RunE:  runAgentPresetUpdate,
}

var agentPresetDeleteCmd = &cobra.Command{
	Use:   "delete <preset>",
	Short: "Delete a preset that no agent or preset uses (workspace owner or admin)",
	Args:  exactArgs(1),
	RunE:  runAgentPresetDelete,
}

var agentPresetShowCmd = &cobra.Command{
	Use:   "show <agent-id>",
	Short: "Show an agent's base preset, allowed run presets, and its effective settings with where each value came from",
	Args:  exactArgs(1),
	RunE:  runAgentPresetShow,
}

var agentPresetBindCmd = &cobra.Command{
	Use:   "bind <agent-id>",
	Short: "Set an agent's base preset and allowed run presets; flags not given keep their current value (agent owner or workspace admin)",
	Args:  exactArgs(1),
	RunE:  runAgentPresetBind,
}

func init() {
	agentCmd.AddCommand(agentPresetCmd)
	agentPresetCmd.AddCommand(agentPresetListCmd, agentPresetGetCmd, agentPresetCreateCmd, agentPresetUpdateCmd, agentPresetDeleteCmd, agentPresetShowCmd, agentPresetBindCmd)

	for _, c := range []*cobra.Command{agentPresetCreateCmd, agentPresetUpdateCmd} {
		c.Flags().String("name", "", "Preset name (unique in the workspace, case-insensitive)")
		c.Flags().String("description", "", "Description")
		c.Flags().String("parent", "", `Parent preset to extend (ID or name; "" for none)`)
		c.Flags().String("model", "", `Model ("" to inherit)`)
		c.Flags().String("thinking-level", "", `Thinking/effort level ("" to inherit)`)
		c.Flags().String("instructions", "", "Instructions this layer adds")
		c.Flags().String("instructions-file", "", "Read the instructions from a UTF-8 file")
		c.Flags().String("instructions-mode", "", `"append" (default) or "replace" what earlier layers set`)
		c.Flags().String("custom-args", "", `Launch arguments as a JSON array, e.g. '["--settings","{\"a\":true}"]'`)
		c.Flags().String("custom-args-mode", "", `"append" (default) or "replace" what earlier layers set`)
		c.Flags().String("settings-file", "", "Read the whole settings document from a JSON file (other settings flags then override fields in it)")
		c.Flags().String("output", "json", "Output format: table or json")
	}
	agentPresetListCmd.Flags().String("output", "table", "Output format: table or json")
	agentPresetGetCmd.Flags().String("output", "json", "Output format: table or json")
	agentPresetShowCmd.Flags().String("output", "json", "Output format: table or json")
	agentPresetBindCmd.Flags().String("base", "", `Base preset (ID or name; "" to remove)`)
	agentPresetBindCmd.Flags().StringSlice("run", nil, `Allowed run presets (IDs or names, comma-separated; "" for none). Replaces the list.`)
	agentPresetBindCmd.Flags().String("output", "json", "Output format: table or json")
}

type cliPreset struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Description string         `json:"description"`
	ParentID    *string        `json:"parent_id"`
	Settings    map[string]any `json:"settings"`
}

func presetPath(ref string) string {
	return "/api/agent-presets/" + url.PathEscape(strings.TrimSpace(ref))
}

func printPresetOutput(cmd *cobra.Command, v any, table func()) error {
	output, _ := cmd.Flags().GetString("output")
	if output == "table" {
		table()
		return nil
	}
	return cli.PrintJSON(os.Stdout, v)
}

func presetTableRows(presets []cliPreset) [][]string {
	rows := make([][]string, 0, len(presets))
	for _, p := range presets {
		parent := ""
		if p.ParentID != nil {
			parent = *p.ParentID
		}
		var parts []string
		for _, k := range []string{"model", "thinking_level", "instructions_mode", "custom_args_mode"} {
			if v, ok := p.Settings[k].(string); ok && v != "" {
				parts = append(parts, k+"="+v)
			}
		}
		if s, ok := p.Settings["instructions"].(string); ok && s != "" {
			parts = append(parts, fmt.Sprintf("instructions=%d chars", len([]rune(s))))
		}
		if a, ok := p.Settings["custom_args"].([]any); ok && len(a) > 0 {
			parts = append(parts, fmt.Sprintf("custom_args=%d", len(a)))
		}
		rows = append(rows, []string{p.ID, p.Name, parent, strings.Join(parts, " ")})
	}
	return rows
}

func runAgentPresetList(cmd *cobra.Command, _ []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	var resp struct {
		Presets []cliPreset `json:"presets"`
	}
	if err := client.GetJSON(ctx, "/api/agent-presets", &resp); err != nil {
		return fmt.Errorf("list presets: %w", err)
	}
	return printPresetOutput(cmd, resp, func() {
		if len(resp.Presets) == 0 {
			fmt.Println("No presets")
			return
		}
		cli.PrintTable(os.Stdout, []string{"ID", "NAME", "PARENT", "SETTINGS"}, presetTableRows(resp.Presets))
	})
}

func runAgentPresetGet(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	var p cliPreset
	if err := client.GetJSON(ctx, presetPath(args[0]), &p); err != nil {
		return fmt.Errorf("get preset: %w", err)
	}
	return printPresetOutput(cmd, p, func() {
		cli.PrintTable(os.Stdout, []string{"ID", "NAME", "PARENT", "SETTINGS"}, presetTableRows([]cliPreset{p}))
	})
}

// presetBodyFromFlags builds the request body, starting from base (the
// current preset on update) and applying only the flags that were given.
func presetBodyFromFlags(cmd *cobra.Command, base cliPreset) (map[string]any, error) {
	settings := map[string]any{}
	for k, v := range base.Settings {
		settings[k] = v
	}
	if path, _ := cmd.Flags().GetString("settings-file"); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read --settings-file: %w", err)
		}
		settings = map[string]any{}
		if err := json.Unmarshal(data, &settings); err != nil {
			return nil, fmt.Errorf("--settings-file must hold a JSON object: %w", err)
		}
	}
	setOrDelete := func(key, flag string) {
		if cmd.Flags().Changed(flag) {
			v, _ := cmd.Flags().GetString(flag)
			if v == "" {
				delete(settings, key)
			} else {
				settings[key] = v
			}
		}
	}
	setOrDelete("model", "model")
	setOrDelete("thinking_level", "thinking-level")
	setOrDelete("instructions", "instructions")
	setOrDelete("instructions_mode", "instructions-mode")
	setOrDelete("custom_args_mode", "custom-args-mode")
	if path, _ := cmd.Flags().GetString("instructions-file"); path != "" {
		if cmd.Flags().Changed("instructions") {
			return nil, fmt.Errorf("use either --instructions or --instructions-file, not both")
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read --instructions-file: %w", err)
		}
		settings["instructions"] = string(data)
	}
	if cmd.Flags().Changed("custom-args") {
		raw, _ := cmd.Flags().GetString("custom-args")
		if strings.TrimSpace(raw) == "" {
			delete(settings, "custom_args")
		} else {
			var args []string
			if err := json.Unmarshal([]byte(raw), &args); err != nil {
				return nil, fmt.Errorf("--custom-args must be a JSON array of strings: %w", err)
			}
			settings["custom_args"] = args
		}
	}

	body := map[string]any{
		"name":        base.Name,
		"description": base.Description,
		"settings":    settings,
	}
	if base.ParentID != nil {
		body["parent_id"] = *base.ParentID
	}
	if cmd.Flags().Changed("name") {
		v, _ := cmd.Flags().GetString("name")
		body["name"] = v
	}
	if cmd.Flags().Changed("description") {
		v, _ := cmd.Flags().GetString("description")
		body["description"] = v
	}
	if cmd.Flags().Changed("parent") {
		v, _ := cmd.Flags().GetString("parent")
		if strings.TrimSpace(v) == "" {
			delete(body, "parent_id")
		} else {
			body["parent_id"] = v
		}
	}
	return body, nil
}

func runAgentPresetCreate(cmd *cobra.Command, _ []string) error {
	if !cmd.Flags().Changed("name") {
		return fmt.Errorf("--name is required")
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	body, err := presetBodyFromFlags(cmd, cliPreset{})
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	var p cliPreset
	if err := client.PostJSON(ctx, "/api/agent-presets", body, &p); err != nil {
		return fmt.Errorf("create preset: %w", err)
	}
	return printPresetOutput(cmd, p, func() {
		cli.PrintTable(os.Stdout, []string{"ID", "NAME", "PARENT", "SETTINGS"}, presetTableRows([]cliPreset{p}))
	})
}

func runAgentPresetUpdate(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	var current cliPreset
	if err := client.GetJSON(ctx, presetPath(args[0]), &current); err != nil {
		return fmt.Errorf("get preset: %w", err)
	}
	body, err := presetBodyFromFlags(cmd, current)
	if err != nil {
		return err
	}
	var p cliPreset
	if err := client.PutJSON(ctx, presetPath(current.ID), body, &p); err != nil {
		return fmt.Errorf("update preset: %w", err)
	}
	return printPresetOutput(cmd, p, func() {
		cli.PrintTable(os.Stdout, []string{"ID", "NAME", "PARENT", "SETTINGS"}, presetTableRows([]cliPreset{p}))
	})
}

func runAgentPresetDelete(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	if err := client.DeleteJSON(ctx, presetPath(args[0])); err != nil {
		return fmt.Errorf("delete preset: %w", err)
	}
	fmt.Fprintf(os.Stderr, "Deleted preset %s\n", args[0])
	return nil
}

type cliAgentPresets struct {
	Base       *cliPreset     `json:"base"`
	RunPresets []cliPreset    `json:"run_presets"`
	Effective  map[string]any `json:"effective"`
}

func printAgentPresets(cmd *cobra.Command, resp cliAgentPresets) error {
	return printPresetOutput(cmd, resp, func() {
		base := "(none)"
		if resp.Base != nil {
			base = resp.Base.Name
		}
		var run []string
		for _, p := range resp.RunPresets {
			run = append(run, p.Name)
		}
		if len(run) == 0 {
			run = []string{"(none)"}
		}
		fmt.Printf("Base preset:  %s\nRun presets:  %s\n\n", base, strings.Join(run, ", "))
		sources, _ := resp.Effective["sources"].(map[string]any)
		src := func(k string) string {
			switch v := sources[k].(type) {
			case string:
				return v
			case []any:
				parts := make([]string, 0, len(v))
				for _, s := range v {
					parts = append(parts, fmt.Sprint(s))
				}
				return strings.Join(parts, " + ")
			}
			return ""
		}
		instr, _ := resp.Effective["instructions"].(string)
		args, _ := json.Marshal(resp.Effective["custom_args"])
		cli.PrintTable(os.Stdout, []string{"SETTING", "VALUE", "FROM"}, [][]string{
			{"model", fmt.Sprint(resp.Effective["model"]), src("model")},
			{"thinking_level", fmt.Sprint(resp.Effective["thinking_level"]), src("thinking_level")},
			{"instructions", fmt.Sprintf("%d chars", len([]rune(instr))), src("instructions")},
			{"custom_args", string(args), src("custom_args")},
		})
	})
}

func runAgentPresetShow(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	var resp cliAgentPresets
	if err := client.GetJSON(ctx, "/api/agents/"+url.PathEscape(args[0])+"/presets", &resp); err != nil {
		return fmt.Errorf("get agent presets: %w", err)
	}
	return printAgentPresets(cmd, resp)
}

func runAgentPresetBind(cmd *cobra.Command, args []string) error {
	if !cmd.Flags().Changed("base") && !cmd.Flags().Changed("run") {
		return fmt.Errorf("give --base, --run, or both")
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	path := "/api/agents/" + url.PathEscape(args[0]) + "/presets"
	var current cliAgentPresets
	if err := client.GetJSON(ctx, path, &current); err != nil {
		return fmt.Errorf("get agent presets: %w", err)
	}
	body := map[string]any{}
	if cmd.Flags().Changed("base") {
		v, _ := cmd.Flags().GetString("base")
		body["base_preset_id"] = strings.TrimSpace(v)
	} else if current.Base != nil {
		body["base_preset_id"] = current.Base.ID
	}
	run := []string{}
	if cmd.Flags().Changed("run") {
		refs, _ := cmd.Flags().GetStringSlice("run")
		for _, r := range refs {
			if r = strings.TrimSpace(r); r != "" {
				run = append(run, r)
			}
		}
	} else {
		for _, p := range current.RunPresets {
			run = append(run, p.ID)
		}
	}
	body["run_preset_ids"] = run
	var resp cliAgentPresets
	if err := client.PutJSON(ctx, path, body, &resp); err != nil {
		return fmt.Errorf("set agent presets: %w", err)
	}
	return printAgentPresets(cmd, resp)
}
