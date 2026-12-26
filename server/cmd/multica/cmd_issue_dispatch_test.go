package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestIssueDispatchCommand(t *testing.T) {
	cmd, _, err := issueCmd.Find([]string{"dispatch"})
	if err != nil || cmd.Name() != "dispatch" {
		t.Fatalf("issue dispatch is missing: got %q, err=%v", cmd.Name(), err)
	}
	if cmd.Flags().Lookup("agent") == nil || cmd.Flags().Lookup("comment") == nil {
		t.Fatal("issue dispatch must accept --agent and --comment")
	}
}

func TestRunIssueDispatch(t *testing.T) {
	t.Chdir(t.TempDir())
	const issue = "1881a167-4bb6-4602-944b-f40ce4192fe6"
	const agent = "cccccccc-1111-4222-8333-444444444444"
	const task = "dddddddd-1111-4222-8333-444444444444"
	const receipt = `{"status":"queued","reason_code":"queued","task_id":"` + task + `"}`
	t.Setenv("MULTICA_TOKEN", "mat_fixture")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	for _, tc := range []struct {
		name  string
		args  []string
		code  int
		reply string
	}{
		{"JSON by key and name", []string{"DEV-1", "--agent", "Robin", "--comment", "check input"}, 202, receipt},
		{"table", []string{issue, "--agent", agent, "--output", "table"}, 202, receipt},
		{"missing agent", []string{issue}, 0, ""},
		{"invalid output", []string{issue, "--agent", agent, "--output", "csv"}, 0, ""},
		{"blank comment", []string{issue, "--agent", agent, "--comment", " "}, 0, ""},
		{"denied", nil, 403, `{"error":"denied","reason_code":"invocation_not_allowed"}`},
		{"conflict", nil, 409, `{"error":"already active"}`},
		{"old server", nil, 404, `{"error":"missing endpoint"}`},
		{"empty", nil, 202, `{}`},
		{"missing ID", nil, 202, `{"status":"queued"}`},
		{"invalid ID", nil, 202, `{"task_id":"test","status":"queued"}`},
		{"zero ID", nil, 202, `{"task_id":"00000000-0000-0000-0000-000000000000","status":"queued"}`},
		{"conflicting reason", nil, 202, `{"task_id":"` + task + `","status":"queued","reason_code":"already_active"}`},
		{"error with ID", nil, 202, `{"task_id":"` + task + `","status":"queued","error":"failed"}`},
		{"merged", nil, 202, `{"task_id":"` + task + `","status":"coalesced"}`},
		{"waiting", nil, 202, `{"task_id":"` + task + `","status":"deferred"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/issues/DEV-1":
					fmt.Fprintf(w, `{"id":"%s","identifier":"DEV-1"}`, issue)
				case "/api/agents":
					fmt.Fprintf(w, `[{"id":"%s","name":"Robin"}]`, agent)
				case "/api/issues/" + issue + "/dispatch":
					posts.Add(1)
					var body map[string]string
					if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil || body["agent_id"] != agent {
						t.Errorf("unexpected dispatch %s %v", r.Method, body)
					}
					if tc.name == "JSON by key and name" {
						if len(body) != 2 || body["comment"] != "check input" {
							t.Errorf("body: %v", body)
						}
					} else if len(body) != 1 {
						t.Errorf("body: %v", body)
					}
					if tc.code == 0 {
						t.Error("unexpected POST")
						return
					}
					w.WriteHeader(tc.code)
					fmt.Fprint(w, tc.reply)
				default:
					t.Errorf("unexpected request: %s", r.URL.Path)
				}
			}))
			defer srv.Close()
			t.Setenv("MULTICA_SERVER_URL", srv.URL)
			cmd := newIssueDispatchCmd()
			cmd.SilenceUsage = true
			cmd.SilenceErrors = true
			args := tc.args
			if args == nil {
				args = []string{issue, "--agent", agent}
			}
			cmd.SetArgs(args)
			out, err := captureStdout(t, cmd.Execute)
			if (tc.code == 0 && posts.Load() != 0) || (tc.code != 0 && posts.Load() != 1) {
				t.Fatalf("posts=%d err=%v", posts.Load(), err)
			}
			if tc.reply != receipt {
				if err == nil || out != "" {
					t.Fatalf("false receipt: out=%q err=%v", out, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "table" {
				if !strings.Contains(out, task) || !strings.Contains(out, "queued") || !strings.Contains(out, agent) {
					t.Fatalf("table %q", out)
				}
				return
			}
			var got map[string]string
			if json.Unmarshal([]byte(out), &got) != nil || got["task_id"] != task || got["status"] != "queued" {
				t.Fatalf("json %q", out)
			}
		})
	}
}
