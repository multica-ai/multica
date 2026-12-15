package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

type mcpWorkspace struct {
	ID    string
	Label string
}

func resolveMcpWorkspace(ctx context.Context, cmd *cobra.Command, args []string) (mcpWorkspace, error) {
	selector, _ := cmd.Flags().GetString("workspace")
	selector = strings.TrimSpace(selector)
	if cmd.Flags().Changed("workspace") && selector == "" {
		return mcpWorkspace{}, fmt.Errorf("--workspace must not be empty")
	}
	if selector != "" && len(args) > 0 {
		return mcpWorkspace{}, fmt.Errorf("use either --workspace or the positional workspace argument, not both")
	}
	if selector != "" && cmd.Flags().Changed("workspace-id") {
		return mcpWorkspace{}, fmt.Errorf("use either --workspace or --workspace-id, not both")
	}
	if len(args) > 0 {
		selector = strings.TrimSpace(args[0])
		if selector == "" {
			return mcpWorkspace{}, fmt.Errorf("workspace argument must not be empty")
		}
	}
	if selector == "" {
		selector = strings.TrimSpace(resolveWorkspaceID(cmd))
	}
	if selector == "" {
		return mcpWorkspace{}, fmt.Errorf("workspace ID is required; pass --workspace <slug> or --workspace-id <uuid>, or run 'multica workspace switch <slug>'")
	}
	if uuidRegexp.MatchString(selector) || (len(args) == 0 && !cmd.Flags().Changed("workspace")) {
		return mcpWorkspace{ID: selector, Label: truncateID(selector)}, nil
	}
	ws, err := resolveWorkspaceRef(ctx, cmd, selector)
	if err != nil {
		return mcpWorkspace{}, err
	}
	label := ws.Slug
	if ws.Name != "" && ws.Slug != "" {
		label = ws.Name + " (" + ws.Slug + ")"
	} else if ws.Name != "" {
		label = ws.Name
	}
	if label == "" {
		label = truncateID(ws.ID)
	} else {
		label += " [" + truncateID(ws.ID) + "]"
	}
	return mcpWorkspace{ID: ws.ID, Label: label}, nil
}

func mcpWorkspaceError(ws mcpWorkspace, err error) error {
	if err == nil {
		return nil
	}
	var httpErr *cli.HTTPError
	if (errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusNotFound) ||
		strings.Contains(strings.ToLower(err.Error()), "not found") || strings.Contains(strings.ToLower(err.Error()), "no agent found") {
		message := fmt.Sprintf("%s (workspace: %s). Switch with 'multica workspace switch <slug>' or pass --workspace <slug> / --workspace-id <uuid>", cli.FormatError(err, false), ws.Label)
		return cli.WithUserMessage(message, err)
	}
	return err
}

func printMcpWorkspace(cmd *cobra.Command, ws mcpWorkspace) {
	if output, _ := cmd.Flags().GetString("output"); output == "table" {
		fmt.Fprintf(os.Stdout, "Workspace: %s\n", ws.Label)
	}
}

// resolveMcpServer preserves the UUID fast path and resolves names and short
// IDs against the selected workspace's write-only server summaries.
func resolveMcpServer(ctx context.Context, client *cli.APIClient, input string) (string, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return "", fmt.Errorf("MCP server name or ID is required")
	}
	if uuidRegexp.MatchString(input) {
		return input, nil
	}
	if client.WorkspaceID == "" {
		return "", fmt.Errorf("workspace ID is required to resolve an MCP server by name or prefix; use --workspace or --workspace-id")
	}
	var servers []workspaceMcpServer
	path := "/api/workspaces/" + url.PathEscape(client.WorkspaceID) + "/mcp-servers"
	if err := client.GetJSON(ctx, path, &servers); err != nil {
		return "", fmt.Errorf("list workspace MCP servers: %w", err)
	}
	var exact, folded, prefixes []workspaceMcpServer
	idPrefix, prefixErr := normalizeUUIDPrefix(input)
	for _, server := range servers {
		switch {
		case server.Name == input:
			exact = append(exact, server)
		case strings.EqualFold(server.Name, input):
			folded = append(folded, server)
		case strings.HasPrefix(strings.ToLower(server.Name), strings.ToLower(input)) || (prefixErr == nil && strings.HasPrefix(compactUUID(server.ID), idPrefix)):
			prefixes = append(prefixes, server)
		}
	}
	for _, matches := range [][]workspaceMcpServer{exact, folded, prefixes} {
		switch len(matches) {
		case 0:
			continue
		case 1:
			return matches[0].ID, nil
		default:
			sort.Slice(matches, func(i, j int) bool { return matches[i].ID < matches[j].ID })
			parts := make([]string, 0, len(matches))
			for _, match := range matches {
				parts = append(parts, fmt.Sprintf("  %s (%s)", match.Name, match.ID))
			}
			return "", fmt.Errorf("ambiguous MCP server %q; matches:\n%s\nUse the full name or UUID", input, strings.Join(parts, "\n"))
		}
	}
	return "", fmt.Errorf("MCP server %q not found; run 'multica workspace mcp list' to see available servers", input)
}

func mcpShortcutConfig(cmd *cobra.Command) (json.RawMessage, bool, error) {
	shortcutFlags := []string{"url", "transport", "header", "header-env", "command", "args", "env"}
	shortcut := false
	for _, name := range shortcutFlags {
		shortcut = shortcut || cmd.Flags().Changed(name)
	}
	if !shortcut {
		return nil, false, nil
	}
	if cmd.Flags().Changed("server-config") || cmd.Flags().Changed("server-config-file") || cmd.Flags().Changed("server-config-stdin") {
		return nil, false, fmt.Errorf("shortcut flags cannot be combined with --server-config, --server-config-file, or --server-config-stdin")
	}
	serverURL, _ := cmd.Flags().GetString("url")
	command, _ := cmd.Flags().GetString("command")
	transport, _ := cmd.Flags().GetString("transport")
	serverURL, command, transport = strings.TrimSpace(serverURL), strings.TrimSpace(command), strings.ToLower(strings.TrimSpace(transport))
	if transport == "" {
		if command != "" {
			transport = "stdio"
		} else {
			transport = "http"
		}
	}
	entry := map[string]any{"type": transport}
	switch transport {
	case "http", "sse":
		parsed, err := url.Parse(serverURL)
		if err != nil || parsed == nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return nil, false, fmt.Errorf("--url must be a valid http or https URL for %s transport", transport)
		}
		if cmd.Flags().Changed("command") || cmd.Flags().Changed("args") || cmd.Flags().Changed("env") {
			return nil, false, fmt.Errorf("--command, --args, and --env require stdio transport")
		}
		entry["url"] = serverURL
	case "stdio":
		if command == "" {
			return nil, false, fmt.Errorf("--command is required for stdio transport")
		}
		if cmd.Flags().Changed("url") || cmd.Flags().Changed("header") || cmd.Flags().Changed("header-env") {
			return nil, false, fmt.Errorf("--url, --header, and --header-env require http or sse transport")
		}
		entry["command"] = command
		args, _ := cmd.Flags().GetStringArray("args")
		if len(args) > 0 {
			entry["args"] = args
		}
		envArgs, _ := cmd.Flags().GetStringArray("env")
		if len(envArgs) > 0 {
			env := map[string]string{}
			for _, item := range envArgs {
				key, value, ok := strings.Cut(item, "=")
				if !ok || !validEnvName(key) {
					return nil, false, fmt.Errorf("--env must have the form KEY=VALUE")
				}
				env[key] = value
			}
			entry["env"] = env
		}
	default:
		return nil, false, fmt.Errorf("--transport must be http, sse, or stdio")
	}
	if transport != "stdio" {
		headers := map[string]string{}
		addHeader := func(key, value string) error {
			key = strings.TrimSpace(key)
			if !validHeaderName(key) || strings.TrimSpace(value) == "" || strings.ContainsAny(value, "\r\n") {
				return fmt.Errorf("invalid MCP header name or empty/invalid value")
			}
			key = textproto.CanonicalMIMEHeaderKey(key)
			if _, exists := headers[key]; exists {
				return fmt.Errorf("MCP headers must not repeat the same name")
			}
			headers[key] = value
			return nil
		}
		headerArgs, _ := cmd.Flags().GetStringArray("header")
		for _, item := range headerArgs {
			key, value, ok := strings.Cut(item, ":")
			if !ok {
				return nil, false, fmt.Errorf("--header must have the form Key:Value")
			}
			if err := addHeader(key, strings.TrimSpace(value)); err != nil {
				return nil, false, err
			}
		}
		envHeaders, _ := cmd.Flags().GetStringArray("header-env")
		for _, item := range envHeaders {
			key, envName, ok := strings.Cut(item, "=")
			if !ok || !validEnvName(envName) {
				return nil, false, fmt.Errorf("--header-env must have the form Header=ENV_VAR")
			}
			value, exists := os.LookupEnv(envName)
			if !exists || strings.TrimSpace(value) == "" {
				return nil, false, fmt.Errorf("--header-env references an unset or empty environment variable")
			}
			if err := addHeader(key, value); err != nil {
				return nil, false, err
			}
		}
		if len(headers) > 0 {
			entry["headers"] = headers
		}
	}
	raw, err := json.Marshal(entry)
	return raw, true, err
}

func validEnvName(name string) bool {
	if name == "" {
		return false
	}
	for i, c := range name {
		if !(c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

func validHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for _, c := range name {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.ContainsRune("!#$%&'*+-.^_`|~", c)) {
			return false
		}
	}
	return true
}

// A server may echo a rejected request. Do not expose its response body when
// it could contain an environment-sourced header, even under --debug.
func redactMcpSecretError(err error, cmd *cobra.Command) error {
	var httpErr *cli.HTTPError
	if cmd.Flags().Changed("header-env") && errors.As(err, &httpErr) {
		redacted := *httpErr
		redacted.Body = "[redacted]"
		return &redacted
	}
	return err
}
