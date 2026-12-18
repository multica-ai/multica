package main

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

func TestAgentMcpWriteHelp(t *testing.T) {
	for _, cmd := range []*cobra.Command{agentMcpAddCmd, agentMcpEnableCmd, agentMcpDisableCmd, agentMcpRemoveCmd} {
		help := renderHelp(t, cmd)
		for _, want := range []string{"human", "agent's owner", "workspace owner or admin", "Agents", "task tokens", "MCP credentials"} {
			if !strings.Contains(help, want) {
				t.Errorf("%s help missing %q", cmd.Name(), want)
			}
		}
	}
	if strings.Contains(renderHelp(t, agentMcpListCmd), "task tokens") {
		t.Error("list help should not impose the write restriction")
	}
}

func TestAgentMcpAssignmentDenied(t *testing.T) {
	const reason = "agents cannot modify MCP server assignments"
	const denied = `{"error":"` + reason + `"}`
	t.Setenv("MULTICA_DEBUG", "")
	for _, tc := range []struct {
		name   string
		cmd    *cobra.Command
		status int
		body   string
		locale string
		hint   string
	}{
		{"add", agentMcpAddCmd, 403, denied, "C", "Ask the agent's owner"},
		{"enable", agentMcpEnableCmd, 403, denied, "C", "Ask the agent's owner"},
		{"disable", agentMcpDisableCmd, 403, denied, "C", "Ask the agent's owner"},
		{"remove", agentMcpRemoveCmd, 403, denied, "zh_CN", "请智能体所有者"},
		{"extra field", agentMcpAddCmd, 403, `{"error":"` + reason + `","detail":"secret"}`, "C", "Ask the agent's owner"},
		{"list", agentMcpListCmd, 403, denied, "C", ""},
		{"unauthorized", agentMcpAddCmd, 401, denied, "C", ""},
		{"other refusal", agentMcpAddCmd, 403, `{"error":"insufficient permissions","detail":"secret"}`, "C", ""},
		{"suffix", agentMcpAddCmd, 403, `{"error":"` + reason + ` secret"}`, "C", ""},
		{"wrong field", agentMcpAddCmd, 403, `{"message":"` + reason + `"}`, "C", ""},
		{"trailing space", agentMcpAddCmd, 403, `{"error":"` + reason + ` "}`, "C", ""},
		{"invalid JSON", agentMcpAddCmd, 403, denied + "secret", "C", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("LC_ALL", tc.locale)
			mcpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			})
			args := []string{testMcpAgentID, testMcpServerID}
			if tc.cmd == agentMcpListCmd {
				args = args[:1]
			}
			err := tc.cmd.RunE(newAgentMcpTestCmd(), args)
			var httpErr *cli.HTTPError
			if !errors.As(err, &httpErr) || httpErr.StatusCode != tc.status || cli.ExitCodeFor(err) != 3 {
				t.Fatalf("expected HTTP %d and exit 3, got %v", tc.status, err)
			}
			got := cli.FormatError(err, false)
			if strings.Contains(got, "secret") {
				t.Fatalf("response leaked in %q", got)
			}
			if tc.hint == "" {
				if want := cli.FormatError(httpErr, false); got != want {
					t.Errorf("got %q, want unchanged %q", got, want)
				}
				return
			}
			if !strings.Contains(got, reason) || !strings.Contains(got, tc.hint) {
				t.Errorf("expected refusal and human guidance, got %q", got)
			}
			if debug := cli.FormatError(err, true); !strings.Contains(debug, "status=403 body="+tc.body) {
				t.Errorf("lost HTTP details in %q", debug)
			}
		})
	}
}

func TestAgentMcpWriteNetworkError(t *testing.T) {
	mcpTestServer(t, func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler)
	})
	err := runAgentMcpAdd(newAgentMcpTestCmd(), []string{testMcpAgentID, testMcpServerID})
	var netErr *cli.NetworkError
	if !errors.As(err, &netErr) || cli.ExitCodeFor(err) != cli.ExitNetwork || cli.UserMessage(err) != cli.UserMessage(netErr) {
		t.Errorf("expected the original network error, got %v", err)
	}
}
