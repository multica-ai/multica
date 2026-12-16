package main

import (
	"context"
	"os"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

var modelsCmd = &cobra.Command{
	Use:   "models",
	Short: "List models across all enabled online runtimes",
	Long: "Lists the models of every runtime that is enabled and online in the workspace, in one call. " +
		"Reads the server-side model cache, so it makes no round trip to the user's machines. " +
		"Runtimes whose catalog is not warm yet are marked refreshing; retry to see their models.",
	RunE: runModels,
}

func init() {
	modelsCmd.Flags().String("output", "table", "Output format: table or json")
	modelsCmd.Flags().String("runtime", "", "Only show models for this provider (e.g. codex)")
}

type batchRuntimeModels struct {
	RuntimeID  string `json:"runtime_id"`
	Name       string `json:"name"`
	Provider   string `json:"provider"`
	Refreshing bool   `json:"refreshing"`
	Models     []struct {
		ID       string `json:"id"`
		Label    string `json:"label"`
		Provider string `json:"provider"`
		Default  bool   `json:"default"`
	} `json:"models"`
}

func runModels(cmd *cobra.Command, _ []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	var runtimes []batchRuntimeModels
	if err := client.GetJSON(ctx, "/api/models", &runtimes); err != nil {
		return err
	}

	providerFilter, _ := cmd.Flags().GetString("runtime")
	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		if providerFilter == "" {
			return cli.PrintJSON(os.Stdout, runtimes)
		}
		filtered := make([]batchRuntimeModels, 0, len(runtimes))
		for _, rt := range runtimes {
			if rt.Provider == providerFilter {
				filtered = append(filtered, rt)
			}
		}
		return cli.PrintJSON(os.Stdout, filtered)
	}

	rows := make([][]string, 0)
	for _, rt := range runtimes {
		if providerFilter != "" && rt.Provider != providerFilter {
			continue
		}
		for _, m := range rt.Models {
			def := ""
			if m.Default {
				def = "*"
			}
			rows = append(rows, []string{rt.Provider, rt.Name, m.ID, m.Label, def})
		}
	}
	cli.PrintTable(os.Stdout, []string{"PROVIDER", "RUNTIME", "MODEL ID", "LABEL", "DEFAULT"}, rows)
	return nil
}
