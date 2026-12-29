package main

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"os"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

var skillVersionsCmd = &cobra.Command{
	Use:   "versions <id>",
	Short: "List immutable version history for a skill",
	Args:  exactArgs(1),
	RunE:  runSkillVersions,
}

func init() {
	skillVersionsCmd.Flags().String("output", "table", "Output format: table or json")
	skillCmd.AddCommand(skillVersionsCmd)

	skillGetCmd.Flags().Int("version", 0, "Read a specific immutable skill version snapshot (always includes full content and files)")
}

func runSkillVersions(cmd *cobra.Command, args []string) error {
	output, _ := cmd.Flags().GetString("output")
	if output != "table" && output != "json" {
		return fmt.Errorf("invalid --output %q: must be table or json", output)
	}

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	var versions []map[string]any
	path := "/api/skills/" + url.PathEscape(args[0]) + "/versions"
	if err := client.GetJSON(ctx, path, &versions); err != nil {
		return fmt.Errorf("list skill versions: %w", err)
	}
	if versions == nil {
		versions = []map[string]any{}
	}

	if output == "json" {
		return cli.PrintJSON(os.Stdout, versions)
	}

	headers := []string{"VERSION", "SOURCE", "RESTORED_FROM", "CREATED_BY", "CREATED_AT"}
	rows := make([][]string, 0, len(versions))
	for _, v := range versions {
		rows = append(rows, []string{
			skillVersionIntCell(v, "version"),
			strVal(v, "source"),
			skillVersionIntCell(v, "restored_from_version"),
			strVal(v, "created_by"),
			strVal(v, "created_at"),
		})
	}
	cli.PrintTable(os.Stdout, headers, rows)
	return nil
}

// maybeRunSkillGetVersion handles `multica skill get <id> --version <N>`.
// When --version is unset, it returns (false, nil) so the default live-skill
// path in runSkillGet runs unchanged.
func maybeRunSkillGetVersion(cmd *cobra.Command, args []string) (bool, error) {
	if !cmd.Flags().Changed("version") {
		return false, nil
	}

	version, _ := cmd.Flags().GetInt("version")
	if version <= 0 || version > math.MaxInt32 {
		return true, fmt.Errorf("--version must be a positive integer")
	}

	output, _ := cmd.Flags().GetString("output")
	if output != "json" && output != "table" {
		return true, fmt.Errorf("invalid --output %q: must be json or table", output)
	}

	client, err := newSkillAPIClient(cmd)
	if err != nil {
		return true, err
	}

	ctx, cancel := cli.StallAwareContext(context.Background())
	defer cancel()

	var snapshot map[string]any
	path := fmt.Sprintf("/api/skills/%s/versions/%d", url.PathEscape(args[0]), version)
	if err := client.GetJSON(ctx, path, &snapshot); err != nil {
		return true, fmt.Errorf("get skill version %d: %w", version, err)
	}

	if output == "json" {
		return true, cli.PrintJSON(os.Stdout, snapshot)
	}

	files, _ := snapshot["files"].([]any)
	headers := []string{"SKILL_ID", "VERSION", "NAME", "DESCRIPTION", "SOURCE", "FILES", "CREATED_AT"}
	rows := [][]string{{
		strVal(snapshot, "skill_id"),
		skillVersionIntCell(snapshot, "version"),
		strVal(snapshot, "name"),
		strVal(snapshot, "description"),
		strVal(snapshot, "source"),
		strconv.Itoa(len(files)),
		strVal(snapshot, "created_at"),
	}}
	cli.PrintTable(os.Stdout, headers, rows)
	return true, nil
}

func skillVersionIntCell(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	switch n := v.(type) {
	case float64:
		if math.Trunc(n) == n && !math.IsInf(n, 0) && !math.IsNaN(n) {
			return strconv.FormatInt(int64(n), 10)
		}
	case int:
		return strconv.Itoa(n)
	case int32:
		return strconv.FormatInt(int64(n), 10)
	case int64:
		return strconv.FormatInt(n, 10)
	}
	return fmt.Sprintf("%v", v)
}
