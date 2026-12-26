package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

var runtimeMcpCmd = &cobra.Command{Use: "mcp", Short: "Inspect a runtime's own MCP servers"}

var runtimeMcpListCmd = &cobra.Command{
	Use:   "list <runtime-id>",
	Short: "List the MCP servers a runtime inherits from its agent CLI config",
	Args:  exactArgs(1),
	RunE:  runRuntimeMcpList,
}

func init() {
	runtimeCmd.AddCommand(runtimeMcpCmd)
	runtimeMcpCmd.AddCommand(runtimeMcpListCmd)
	runtimeMcpListCmd.Flags().String("output", "table", "Output format: table or json")
}

type runtimeLocalMcpServer struct {
	Name      string `json:"name"`
	Transport string `json:"transport,omitempty"`
	Source    string `json:"source,omitempty"`
	Enabled   bool   `json:"enabled"`
}

func runRuntimeMcpList(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	servers, err := listRuntimeMcpServers(client, args[0])
	if err != nil {
		return fmt.Errorf("list runtime MCP servers: %w", err)
	}
	if output, _ := cmd.Flags().GetString("output"); output == "json" {
		return cli.PrintJSON(os.Stdout, servers)
	}
	printRuntimeMcpTable(servers)
	return nil
}

func listRuntimeMcpServers(client *cli.APIClient, runtimeID string) ([]runtimeLocalMcpServer, error) {
	ctx, cancel := context.WithTimeout(context.Background(), cli.AtLeastAPITimeout(30*time.Second))
	defer cancel()

	path := "/api/runtimes/" + url.PathEscape(runtimeID) + "/local-skills"
	var d struct {
		ID           string                  `json:"id"`
		Status       string                  `json:"status"`
		Error        string                  `json:"error"`
		McpSupported bool                    `json:"mcp_supported"`
		McpServers   []runtimeLocalMcpServer `json:"mcp_servers"`
	}
	err := client.PostJSON(ctx, path, nil, &d)
	for err == nil && (d.Status == "pending" || d.Status == "running") {
		time.Sleep(500 * time.Millisecond)
		err = client.GetJSON(ctx, path+"/"+url.PathEscape(d.ID), &d)
	}
	switch {
	case err != nil:
		return nil, err
	case d.Status != "completed":
		return nil, fmt.Errorf("discovery %s %s", d.Status, d.Error)
	case !d.McpSupported:
		return nil, errors.New("this runtime does not report its MCP servers")
	}
	if d.McpServers == nil {
		return []runtimeLocalMcpServer{}, nil
	}
	return d.McpServers, nil
}

func printRuntimeMcpTable(servers []runtimeLocalMcpServer) {
	rows := make([][]string, 0, len(servers))
	for _, s := range servers {
		state := "enabled"
		if !s.Enabled {
			state = "disabled"
		}
		rows = append(rows, []string{s.Name, s.Transport, s.Source, state})
	}
	cli.PrintTable(os.Stdout, []string{"NAME", "TRANSPORT", "SOURCE", "STATUS"}, rows)
}
