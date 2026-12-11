package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/spf13/cobra"
)

func setMcpTestFlags(t *testing.T, cmd *cobra.Command, values ...string) {
	t.Helper()
	for i := 0; i < len(values); i += 2 {
		if err := cmd.Flags().Set(values[i], values[i+1]); err != nil {
			t.Fatalf("set --%s: %v", values[i], err)
		}
	}
}

func TestWorkspaceMcpShortcutConfig(t *testing.T) {
	const token = " Bearer private-header-value "
	t.Setenv("MCP_TEST_TOKEN", token)
	t.Setenv("MCP_TEST_OTHER", "another-value")
	var body struct {
		Name   string         `json:"name"`
		Config map[string]any `json:"config"`
	}
	mcpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/workspaces/"+testWorkspaceMcpID+"/mcp-servers" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		_ = json.NewEncoder(w).Encode(serverResponse("example"))
	})
	cmd := newWorkspaceMcpTestCmd("add")
	setMcpTestFlags(t, cmd, "url", "https://mcp.example/path", "transport", "sse", "header", "Accept:application/json", "header", "X-Client: example", "header-env", "Authorization=MCP_TEST_TOKEN", "header-env", "X-Secret=MCP_TEST_OTHER")
	out, err := captureStdout(t, func() error { return runWorkspaceMcpAdd(cmd, []string{"example"}) })
	if err != nil {
		t.Fatal(err)
	}
	if body.Name != "example" || body.Config["type"] != "sse" || body.Config["url"] != "https://mcp.example/path" {
		t.Fatalf("unexpected server configuration: %#v", body.Config)
	}
	headers, ok := body.Config["headers"].(map[string]any)
	if !ok || headers["Accept"] != "application/json" || headers["X-Client"] != "example" || headers["Authorization"] != token || headers["X-Secret"] != "another-value" {
		t.Fatal("shortcut headers were not sent as expected")
	}
	if strings.Contains(out, token) || !json.Valid([]byte(out)) {
		t.Fatalf("output was not secret-safe JSON: %q", out)
	}
}

func TestWorkspaceMcpStdioShortcut(t *testing.T) {
	var config map[string]any
	mcpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		config, _ = body["config"].(map[string]any)
		_ = json.NewEncoder(w).Encode(serverResponse("local"))
	})
	cmd := newWorkspaceMcpTestCmd("add")
	setMcpTestFlags(t, cmd, "transport", "stdio", "command", "npx", "args", "-y", "args", "mcp-server", "env", "MODE=test=value")
	if _, err := captureStdout(t, func() error { return runWorkspaceMcpAdd(cmd, []string{"local"}) }); err != nil {
		t.Fatal(err)
	}
	args, _ := config["args"].([]any)
	env, _ := config["env"].(map[string]any)
	if config["type"] != "stdio" || config["command"] != "npx" || len(args) != 2 || args[0] != "-y" || args[1] != "mcp-server" || env["MODE"] != "test=value" {
		t.Fatalf("unexpected stdio config: %#v", config)
	}
}

func TestWorkspaceMcpShortcutValidation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"url":"https://example.test"}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MCP_TEST_EMPTY", "")
	for _, tc := range []struct {
		name  string
		flags []string
		want  string
	}{
		{"inline conflict", []string{"url", "https://example.test", "server-config", "{}"}, "cannot be combined"},
		{"file conflict", []string{"url", "https://example.test", "server-config-file", path}, "cannot be combined"},
		{"stdin conflict", []string{"url", "https://example.test", "server-config-stdin", "true"}, "cannot be combined"},
		{"missing variable", []string{"url", "https://example.test", "header-env", "Auth=MCP_TEST_ABSENT_12515"}, "unset or empty"},
		{"empty variable", []string{"url", "https://example.test", "header-env", "Auth=MCP_TEST_EMPTY"}, "unset or empty"},
		{"bad header", []string{"url", "https://example.test", "header", "missing-colon"}, "Key:Value"},
		{"bad header env", []string{"url", "https://example.test", "header-env", "Auth:KEY"}, "Header=ENV_VAR"},
		{"bad transport", []string{"url", "https://example.test", "transport", "websocket"}, "http, sse, or stdio"},
		{"missing url", []string{"transport", "http"}, "--url"},
		{"missing command", []string{"transport", "stdio"}, "--command"},
		{"mixed transports", []string{"transport", "stdio", "command", "npx", "url", "https://example.test"}, "require http or sse"},
		{"bad stdio env", []string{"command", "npx", "env", "NOT-VALID=x"}, "KEY=VALUE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := newWorkspaceMcpTestCmd("add")
			setMcpTestFlags(t, cmd, tc.flags...)
			_, _, err := mcpShortcutConfig(cmd)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v; want %q", err, tc.want)
			}
		})
	}
}

func TestWorkspaceMcpHeaderEnvDoesNotLeakOnAPIError(t *testing.T) {
	const secret = "Bearer secret-echo-on-error"
	t.Setenv("MCP_TEST_SECRET", secret)
	mcpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "bad value: " + secret})
	})
	cmd := newWorkspaceMcpTestCmd("add")
	setMcpTestFlags(t, cmd, "url", "https://example.test", "header-env", "Authorization=MCP_TEST_SECRET")
	out, err := captureStdout(t, func() error { return runWorkspaceMcpAdd(cmd, []string{"example"}) })
	if err == nil {
		t.Fatal("expected API failure")
	}
	for _, result := range []string{out, err.Error(), cli.FormatError(err, false), cli.FormatError(err, true)} {
		if strings.Contains(result, secret) {
			t.Fatal("environment-sourced secret leaked in output or error")
		}
	}
}

func TestWorkspaceMcpAddDetectsPositionalURL(t *testing.T) {
	cmd := newWorkspaceMcpTestCmd("add")
	for _, candidate := range []string{"https://mcp.example", "HTTP://mcp.example"} {
		err := runWorkspaceMcpAdd(cmd, []string{"example", candidate})
		if err == nil || !strings.Contains(err.Error(), "--url") || !strings.Contains(err.Error(), "--server-config-stdin") {
			t.Fatalf("error = %v, want URL hint", err)
		}
	}
}

func TestMcpExplicitAndPositionalWorkspaceSelection(t *testing.T) {
	const wsID = "33333333-3333-3333-3333-333333333333"
	var requestPath, requestWorkspace string
	mcpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/workspaces" {
			_ = json.NewEncoder(w).Encode([]workspaceSummary{{ID: wsID, Name: "Example Team", Slug: "example-team"}})
			return
		}
		requestPath, requestWorkspace = r.URL.Path, r.Header.Get("X-Workspace-ID")
		_ = json.NewEncoder(w).Encode([]workspaceMcpServer{})
	})
	for _, tc := range []struct {
		name       string
		selector   string
		positional bool
	}{
		{"flag UUID", wsID, false},
		{"flag slug", "example-team", false},
		{"flag prefix", "33333333", false},
		{"positional UUID", wsID, true},
		{"positional slug", "example-team", true},
		{"positional prefix", "33333333", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := newWorkspaceMcpTestCmd("list")
			var args []string
			if tc.positional {
				args = []string{tc.selector}
			} else {
				setMcpTestFlags(t, cmd, "workspace", tc.selector)
			}
			if _, err := captureStdout(t, func() error { return runWorkspaceMcpList(cmd, args) }); err != nil {
				t.Fatal(err)
			}
			if requestPath != "/api/workspaces/"+wsID+"/mcp-servers" || requestWorkspace != wsID {
				t.Fatalf("path = %q, workspace header = %q", requestPath, requestWorkspace)
			}
		})
	}
	cmd := newWorkspaceMcpTestCmd("list")
	setMcpTestFlags(t, cmd, "workspace", "example-team")
	if err := runWorkspaceMcpList(cmd, []string{wsID}); err == nil || !strings.Contains(err.Error(), "not both") {
		t.Fatalf("error = %v, want conflicting workspace selectors", err)
	}
	cmd = newWorkspaceMcpTestCmd("list")
	setMcpTestFlags(t, cmd, "workspace", "example-team", "workspace-id", wsID)
	if err := runWorkspaceMcpList(cmd, nil); err == nil || !strings.Contains(err.Error(), "not both") {
		t.Fatalf("error = %v, want conflicting workspace flags", err)
	}
}

func TestWorkspaceMcpAddAssignsAgentsAndReportsPartialFailure(t *testing.T) {
	const secondAgent = "44444444-4444-4444-4444-444444444444"
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("failure=%v", fail), func(t *testing.T) {
			var created bool
			var assigned []string
			mcpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/api/agents":
					_ = json.NewEncoder(w).Encode([]map[string]string{{"id": testMcpAgentID, "name": "Assistant"}, {"id": secondAgent, "name": "Reviewer"}})
				case r.Method == http.MethodPost && r.URL.Path == "/api/workspaces/"+testWorkspaceMcpID+"/mcp-servers":
					created = true
					_ = json.NewEncoder(w).Encode(serverResponse("example"))
				case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/agents/"):
					var body map[string]string
					_ = json.NewDecoder(r.Body).Decode(&body)
					if body["server_id"] != testMcpServerID {
						t.Errorf("wrong server assignment: %#v", body)
					}
					assigned = append(assigned, r.URL.Path)
					if fail && strings.Contains(r.URL.Path, secondAgent) {
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
					_ = json.NewEncoder(w).Encode([]workspaceMcpServer{})
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			})
			cmd := newWorkspaceMcpTestCmd("add")
			setMcpTestFlags(t, cmd, "url", "https://example.test", "agent", "Assistant", "agent", secondAgent)
			out, err := captureStdout(t, func() error { return runWorkspaceMcpAdd(cmd, []string{"example"}) })
			if !created || len(assigned) != 2 || !strings.Contains(assigned[0], testMcpAgentID) || !strings.Contains(assigned[1], secondAgent) {
				t.Fatalf("created=%v, assigned=%v", created, assigned)
			}
			if fail {
				if err == nil {
					t.Fatal("expected partial failure")
				}
				msg := cli.FormatError(err, false)
				for _, want := range []string{"registered", "example", testMcpServerID, secondAgent, "multica agent mcp add"} {
					if !strings.Contains(msg, want) {
						t.Errorf("partial failure %q lacks %q", msg, want)
					}
				}
			} else if err != nil || !json.Valid([]byte(out)) {
				t.Fatalf("output = %q, error = %v", out, err)
			}
		})
	}
}

func TestMcpCommandsResolveNamesAndRejectAmbiguity(t *testing.T) {
	const otherServer = "55555555-5555-5555-5555-555555555555"
	tests := []struct {
		name  string
		agent bool
		run   func(*cobra.Command, []string) error
	}{
		{"workspace update", false, runWorkspaceMcpUpdate},
		{"workspace remove", false, runWorkspaceMcpRemove},
		{"agent add", true, runAgentMcpAdd},
		{"agent remove", true, runAgentMcpRemove},
		{"agent enable", true, runAgentMcpEnable},
		{"agent disable", true, runAgentMcpDisable},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var lastMutation string
			var mutations int
			mcpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/api/agents":
					if r.URL.Query().Get("workspace_id") != testWorkspaceMcpID || r.Header.Get("X-Workspace-ID") != testWorkspaceMcpID {
						t.Errorf("wrong agent workspace")
					}
					_ = json.NewEncoder(w).Encode([]map[string]string{{"id": testMcpAgentID, "name": "Assistant"}})
				case r.Method == http.MethodGet && r.URL.Path == "/api/workspaces/"+testWorkspaceMcpID+"/mcp-servers":
					_ = json.NewEncoder(w).Encode([]workspaceMcpServer{{ID: testMcpServerID, Name: "linear", Transport: "http"}, {ID: otherServer, Name: "linear-extra", Transport: "sse"}})
				default:
					mutations++
					lastMutation = r.URL.Path
					if tc.agent {
						if r.Method == http.MethodPost {
							var body map[string]string
							_ = json.NewDecoder(r.Body).Decode(&body)
							if body["server_id"] != testMcpServerID {
								t.Errorf("wrong server id: %#v", body)
							}
						}
						_ = json.NewEncoder(w).Encode([]map[string]any{serverResponse("linear")})
					} else if r.Method == http.MethodDelete {
						w.WriteHeader(http.StatusNoContent)
					} else {
						_ = json.NewEncoder(w).Encode(serverResponse("renamed"))
					}
				}
			})
			for _, ref := range []string{"linear", "LINEAR", "1111"} {
				var cmd *cobra.Command
				var args []string
				if tc.agent {
					cmd, args = newAgentMcpTestCmd(), []string{"Assistant", ref}
				} else {
					use := "remove"
					if tc.name == "workspace update" {
						use = "update"
					}
					cmd, args = newWorkspaceMcpTestCmd(use), []string{ref}
					if use == "update" {
						setMcpTestFlags(t, cmd, "name", "renamed")
					}
				}
				setMcpTestFlags(t, cmd, "output", "table")
				out, err := captureStdout(t, func() error { return tc.run(cmd, args) })
				if err != nil {
					t.Fatalf("resolve %q: %v", ref, err)
				}
				if !strings.Contains(out, "Workspace: "+truncateID(testWorkspaceMcpID)) {
					t.Fatalf("missing workspace context: %q", out)
				}
				if !strings.Contains(lastMutation, testMcpServerID) && !(tc.name == "agent add" && strings.Contains(lastMutation, testMcpAgentID)) {
					t.Fatalf("resolved %q to wrong path %q", ref, lastMutation)
				}
			}
			var cmd *cobra.Command
			var args []string
			if tc.agent {
				cmd, args = newAgentMcpTestCmd(), []string{"Assistant", "lin"}
			} else if tc.name == "workspace update" {
				cmd, args = newWorkspaceMcpTestCmd("update"), []string{"lin"}
				setMcpTestFlags(t, cmd, "name", "renamed")
			} else {
				cmd, args = newWorkspaceMcpTestCmd("remove"), []string{"lin"}
			}
			before := mutations
			err := tc.run(cmd, args)
			if err == nil || !strings.Contains(err.Error(), "ambiguous") || !strings.Contains(err.Error(), "linear-extra") || !strings.Contains(err.Error(), otherServer) || mutations != before {
				t.Fatalf("ambiguity error=%v; mutations=%d (was %d)", err, mutations, before)
			}
		})
	}
}

func TestMcpWorkspaceContextAndJSON(t *testing.T) {
	const wsID = "33333333-3333-3333-3333-333333333333"
	var notFound bool
	mcpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/workspaces" {
			_ = json.NewEncoder(w).Encode([]workspaceSummary{{ID: wsID, Name: "Example Team", Slug: "example-team"}})
			return
		}
		if notFound {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/agents":
			_ = json.NewEncoder(w).Encode([]map[string]string{{"id": testMcpAgentID, "name": "Assistant"}})
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/workspaces/"):
			_ = json.NewEncoder(w).Encode(serverResponse("example"))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/workspaces/"):
			w.WriteHeader(http.StatusNoContent)
		default:
			_ = json.NewEncoder(w).Encode([]workspaceMcpServer{{ID: testMcpServerID, Name: "example"}})
		}
	})
	for _, output := range []string{"table", "json"} {
		for _, agent := range []bool{false, true} {
			var cmd *cobra.Command
			var run func() error
			if agent {
				cmd = newAgentMcpTestCmd()
				run = func() error { return runAgentMcpAdd(cmd, []string{testMcpAgentID, testMcpServerID}) }
			} else {
				cmd = newWorkspaceMcpTestCmd("add")
				setMcpTestFlags(t, cmd, "url", "https://example.test")
				run = func() error { return runWorkspaceMcpAdd(cmd, []string{"example"}) }
			}
			setMcpTestFlags(t, cmd, "workspace", "example-team", "output", output)
			out, err := captureStdout(t, run)
			if err != nil {
				t.Fatal(err)
			}
			if output == "json" {
				if !json.Valid([]byte(out)) || strings.Contains(out, "Example Team") {
					t.Fatalf("invalid JSON output: %q", out)
				}
			} else if !strings.Contains(out, "Example Team") || !strings.Contains(out, "example-team") {
				t.Fatalf("missing workspace context: %q", out)
			}
		}
	}
	remove := newWorkspaceMcpTestCmd("remove")
	setMcpTestFlags(t, remove, "workspace", "example-team", "output", "json")
	out, err := captureStdout(t, func() error { return runWorkspaceMcpRemove(remove, []string{testMcpServerID}) })
	if err != nil || !json.Valid([]byte(out)) {
		t.Fatalf("remove output=%q error=%v", out, err)
	}
	notFound = true
	cmd := newAgentMcpTestCmd()
	setMcpTestFlags(t, cmd, "workspace", "example-team")
	err = runAgentMcpAdd(cmd, []string{testMcpAgentID, testMcpServerID})
	if err == nil {
		t.Fatal("expected not found")
	}
	msg := cli.FormatError(err, false)
	for _, want := range []string{"Example Team", "example-team", "workspace switch", "--workspace", "--workspace-id"} {
		if !strings.Contains(msg, want) {
			t.Errorf("not-found message %q lacks %q", msg, want)
		}
	}
}

func TestMcpPersistentWorkspaceFlagBeforeAndAfterSubcommand(t *testing.T) {
	const wsID = "33333333-3333-3333-3333-333333333333"
	var selected string
	mcpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/workspaces" {
			_ = json.NewEncoder(w).Encode([]workspaceSummary{{ID: wsID, Slug: "example-team"}})
			return
		}
		selected = r.Header.Get("X-Workspace-ID")
		_ = json.NewEncoder(w).Encode([]workspaceMcpServer{})
	})
	for _, argv := range [][]string{{"--workspace", "example-team", "list"}, {"list", "--workspace", "example-team"}} {
		group := &cobra.Command{Use: "mcp", SilenceUsage: true, SilenceErrors: true}
		group.PersistentFlags().String("workspace", "", "")
		group.PersistentFlags().String("workspace-id", "", "")
		group.PersistentFlags().String("profile", "", "")
		group.PersistentFlags().String("server-url", "", "")
		list := &cobra.Command{Use: "list", RunE: runWorkspaceMcpList}
		list.Flags().String("output", "json", "")
		group.AddCommand(list)
		group.SetArgs(argv)
		if _, err := captureStdout(t, group.Execute); err != nil {
			t.Fatalf("args %v: %v", argv, err)
		}
		if selected != wsID {
			t.Fatalf("args %v selected %q, want %q", argv, selected, wsID)
		}
	}
}

func TestWorkspaceMcpAddStdinPreservesPositionalWorkspace(t *testing.T) {
	const wsID = "33333333-3333-3333-3333-333333333333"
	var posted map[string]any
	mcpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/workspaces/"+wsID+"/mcp-servers" || r.Header.Get("X-Workspace-ID") != wsID {
			t.Errorf("wrong workspace: %s", r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&posted)
		_ = json.NewEncoder(w).Encode(serverResponse("example"))
	})
	cmd := newWorkspaceMcpTestCmd("add")
	setMcpTestFlags(t, cmd, "server-config-stdin", "true")
	cmd.SetIn(strings.NewReader(`{"url":"https://example.test"}`))
	if _, err := captureStdout(t, func() error { return runWorkspaceMcpAdd(cmd, []string{"example", wsID}) }); err != nil {
		t.Fatal(err)
	}
	config, _ := posted["config"].(map[string]any)
	if config["url"] != "https://example.test" {
		t.Fatalf("stdin config missing: %#v", posted)
	}
}

func TestMcpAgentLookupAmbiguityAndMissingResourceContext(t *testing.T) {
	const otherAgent = "44444444-4444-4444-4444-444444444444"
	var mutated bool
	mcpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/agents":
			_ = json.NewEncoder(w).Encode([]map[string]string{{"id": testMcpAgentID, "name": "Assistant"}, {"id": otherAgent, "name": "Assistant Ops"}})
		case "/api/workspaces/" + testWorkspaceMcpID + "/mcp-servers":
			_ = json.NewEncoder(w).Encode([]workspaceMcpServer{})
		default:
			mutated = true
		}
	})
	cmd := newAgentMcpTestCmd()
	err := runAgentMcpAdd(cmd, []string{"Assis", testMcpServerID})
	if err == nil || !strings.Contains(err.Error(), "ambiguous") || !strings.Contains(err.Error(), "Assistant Ops") || mutated {
		t.Fatalf("ambiguous agent error = %v, mutated = %v", err, mutated)
	}
	for _, args := range [][]string{{"missing-agent", testMcpServerID}, {testMcpAgentID, "missing-server"}} {
		err = runAgentMcpAdd(cmd, args)
		if err == nil {
			t.Fatalf("expected not-found error for %v", args)
		}
		msg := cli.FormatError(err, false)
		if !strings.Contains(msg, truncateID(testWorkspaceMcpID)) || !strings.Contains(msg, "--workspace") || !strings.Contains(msg, "workspace switch") {
			t.Errorf("missing workspace context for %v: %s", args, msg)
		}
	}
}

func TestMcpHelpShowsWorkspaceAndShortcutFlags(t *testing.T) {
	for _, cmd := range []*cobra.Command{workspaceMcpAddCmd, workspaceMcpListCmd, agentMcpAddCmd} {
		help := renderHelp(t, cmd)
		if !strings.Contains(help, "--workspace ") {
			t.Errorf("%s help lacks --workspace: %s", cmd.CommandPath(), help)
		}
	}
	help := renderHelp(t, workspaceMcpAddCmd)
	for _, want := range []string{"--url", "--transport", "--header ", "--header-env", "--command", "--args", "--env", "--agent"} {
		if !strings.Contains(help, want) {
			t.Errorf("workspace mcp add help lacks %q", want)
		}
	}
}
