package agentsapiruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestToolApprovalRecovery(t *testing.T) {
	var messages []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var batch struct {
			Messages []map[string]any `json:"messages"`
		}
		if req.URL.Path != "/api/daemon/tasks/task/messages" || json.NewDecoder(req.Body).Decode(&batch) != nil {
			t.Error("invalid transcript batch")
		}
		messages = append(messages, batch.Messages...)
		fmt.Fprint(w, "{}")
	}))
	defer server.Close()
	api, _ := newAPI(server.URL, "test", "")
	b := Bridge{multica: api}
	r := &run{TaskID: "task", SessionID: "session", Phase: "running", Started: true}
	for i, kind := range []string{"agent.tool_use", "agent.mcp_tool_use", "agent.custom_tool_use", "agent.tool_use"} {
		id := fmt.Sprintf("call%d", i)
		permission := "ask"
		if i == 3 {
			permission = "allow"
		}
		e := event{ID: id, Type: kind, Permission: permission, Name: "Bash", Input: map[string]any{"command": "pwd"}}
		if err := b.forwardEvent(context.Background(), r, e); err != nil {
			t.Fatal(err)
		}
		if (messages[i]["content"] == "agents-api:approval-request") != (i < 2) {
			t.Fatalf("unexpected request for %s: %v", id, messages[i])
		}
	}
	var idle event
	json.Unmarshal([]byte(`{"type":"session.status_idle","stop_reason":{"type":"requires_action"}}`), &idle)
	if err := b.forwardEvent(context.Background(), r, idle); err != nil || r.Phase != "running" {
		t.Fatal(err, r.Phase)
	}
	raw, err := json.Marshal(journal{RuntimeID: "runtime", Binding: "binding", Runs: []*run{r}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		runtime, task, session string
		want                   []string
	}{
		{"runtime", "task", "session", []string{"call0", "call1"}},
		{"runtime", "older-task", "session", nil}, {"different-runtime", "task", "session", nil}, {"runtime", "task", "other-session", nil},
	} {
		got, err := PendingToolApprovals(string(raw), tc.runtime, tc.task, tc.session)
		if err != nil || !slices.Equal(got, tc.want) {
			t.Fatalf("lookup %+v = %v, %v", tc, got, err)
		}
	}
	recovered, err := decodeJournal(raw, "binding")
	if err != nil {
		t.Fatal(err)
	}
	r = recovered.Runs[0]
	for _, e := range []event{
		{Type: "user.tool_confirmation", ToolUseID: "call0", Result: "deny"},
		{Type: "agent.mcp_tool_result", MCPUseID: "call1"},
	} {
		if err := b.forwardEvent(context.Background(), r, e); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.PendingApprovals) != 0 || r.Phase != "running" {
		t.Fatalf("after decision: %+v", r)
	}
	idle.StopReason.Type = "end_turn"
	if err := b.forwardEvent(context.Background(), r, idle); err != nil || r.Outcome != "completed" {
		t.Fatal(err, r.Outcome)
	}
}

func TestConfirmToolUsesOriginalCallAndReconciles(t *testing.T) {
	for _, choice := range []string{"allow", "deny"} {
		t.Run(choice, func(t *testing.T) {
			posts := 0
			var receipt string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/sessions/original/events" {
					t.Error(r.URL.Path)
				}
				if r.Method == "GET" {
					if r.URL.Query().Get("types[]") != "user.tool_confirmation" {
						t.Error("unfiltered history")
					}
					fmt.Fprintf(w, `{"data":[%s],"has_more":false}`, receipt)
					return
				}
				var batch struct {
					Events []event `json:"events"`
				}
				if json.NewDecoder(r.Body).Decode(&batch) != nil || len(batch.Events) != 1 ||
					batch.Events[0].Type != "user.tool_confirmation" || batch.Events[0].ToolUseID != "call" ||
					batch.Events[0].Result != choice || r.Header.Get("Idempotency-Key") != "multica:approval:call" {
					t.Error("invalid confirmation")
				}
				posts++
				receipt = fmt.Sprintf(`{"id":"receipt","type":"user.tool_confirmation","tool_use_id":"call","result":%q}`, choice)
				// The decision was accepted but the caller did not get the receipt.
				fmt.Fprint(w, `{"data":[]}`)
			}))
			defer server.Close()
			api, _ := newAPI(server.URL, "test", "")
			c := SteerClient{remote: api}
			ctx := context.Background()
			if c.ConfirmTool(ctx, "original", "call", choice) == nil {
				t.Fatal("accepted malformed receipt")
			}
			if err := c.ConfirmTool(ctx, "original", "call", choice); err != nil {
				t.Fatal(err)
			}
			other := "allow"
			if choice == "allow" {
				other = "deny"
			}
			if err := c.ConfirmTool(ctx, "original", "call", other); !errors.Is(err, ErrApprovalClosed) {
				t.Fatal(err)
			}
			if posts != 1 {
				t.Fatalf("posted %d times", posts)
			}
		})
	}
}
