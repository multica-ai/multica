package handler

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

func TestTaskToolApprovalOriginalTaskAndPermissions(t *testing.T) {
	withVCSBox(t)
	runtimeID := dbfx.Runtime(t, "approval", testutil.Cols{"provider": "agents_api"})
	owner := dbfx.User(t, "Approval requester", "approval-requester@example.test")
	dbfx.Member(t, testWorkspaceID, owner, "member")
	agentID := dbfx.Agent(t, "approval", runtimeID, testutil.Cols{"owner_id": owner})
	chat := dbfx.ChatSession(t, agentID, testutil.Cols{"creator_id": owner})
	issue := dbfx.Issue(t, "approval", nil)
	var mu sync.Mutex
	var decisions = map[string][]map[string]string{}
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		path := r.URL.Path
		if r.Header.Get("Authorization") != "Bearer test-token" || !strings.HasSuffix(path, "/events") {
			t.Error("wrong connection")
		}
		if r.Method == "GET" {
			data := append([]map[string]string{}, decisions[path]...)
			json.NewEncoder(w).Encode(map[string]any{"data": data, "has_more": false})
			return
		}
		var input struct {
			Events []map[string]string `json:"events"`
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil || len(input.Events) != 1 {
			t.Error("invalid input")
			return
		}
		item := input.Events[0]
		item["id"] = "receipt-" + item["tool_use_id"]
		decisions[path] = append(decisions[path], item)
		json.NewEncoder(w).Encode(map[string]any{"data": input.Events})
	}))
	defer remote.Close()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: remote.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(remotemcp.DevOriginsEnv, remote.URL)
	t.Setenv(remotemcp.DevCAEnv, ca)
	seal := func(value any) string {
		b, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		s, err := testHandler.sealVCSSecret(string(b))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	ctx := context.Background()
	cfg := seal(managedCloudSettings{BaseURL: remote.URL + "/api/v1/cloud", Token: "test-token"})
	t.Cleanup(func() {
		_, _ = testPool.Exec(ctx, `DELETE FROM cloud_agent_connection WHERE workspace_id=$1 AND provider='agents_api'`, testWorkspaceID)
	})
	for _, surface := range []string{"chat", "issue"} {
		t.Run(surface, func(t *testing.T) {
			session := "sess_" + surface
			cols := testutil.Cols{"runtime_id": runtimeID, "session_id": session, "status": "running", "started_at": testutil.Raw("now()")}
			if surface == "chat" {
				cols["chat_session_id"] = chat
			} else {
				cols["issue_id"] = issue
			}
			taskID := dbfx.Task(t, agentID, cols)
			journal := seal(map[string]any{"runtime_id": runtimeID, "runs": []map[string]any{{"task_id": taskID, "session_id": session, "phase": "running", "pending_approvals": map[string]bool{"ask-1": true, "ask-2": true}}}})
			_, err := testPool.Exec(ctx, `INSERT INTO cloud_agent_connection (workspace_id,provider,owner_id,token_id,config_encrypted,journal_encrypted)
			VALUES ($1,'agents_api',$2,$2,$3,$4) ON CONFLICT(workspace_id,provider) DO UPDATE SET journal_encrypted=excluded.journal_encrypted`, testWorkspaceID, testUserID, cfg, journal)
			if err != nil {
				t.Fatal(err)
			}
			request := func(user, method, call, choice string) *http.Request {
				req := newRequestAs(user, method, "/api/tasks/"+taskID+"/tool-approvals", map[string]string{"call_id": call, "decision": choice})
				return withChatTestWorkspaceCtx(t, withURLParam(req, "taskId", taskID))
			}
			h := testHandler.TaskToolApprovals
			var state struct {
				Pending   []string
				CanDecide bool `json:"can_decide"`
			}
			testutil.Call(t, h, request(owner, "GET", "", "")).Want(200).JSON(&state)
			if !state.CanDecide || !slices.Equal(state.Pending, []string{"ask-1", "ask-2"}) {
				t.Fatal(state)
			}
			code := 403
			if surface == "chat" {
				code = 404
			}
			testutil.Call(t, h, request(testUserID, "POST", "ask-1", "allow")).Want(code)
			machine := request(owner, "POST", "ask-1", "allow")
			machine.Header.Set("X-Actor-Source", "task_token")
			testutil.Call(t, h, machine).Want(403)
			testutil.Call(t, h, request(owner, "POST", "other-call", "allow")).Want(409)
			// Two browsers can click before either sees the confirmation event.
			responses := make(chan int, 2)
			for range 2 {
				req := request(owner, "POST", "ask-1", "allow")
				go func() {
					w := httptest.NewRecorder()
					h(w, req)
					responses <- w.Code
				}()
			}
			for range 2 {
				if code := <-responses; code != 204 {
					t.Errorf("concurrent confirmation returned %d", code)
				}
			}
			testutil.Call(t, h, request(owner, "POST", "ask-2", "deny")).Want(204)
			testutil.Call(t, h, request(owner, "POST", "ask-1", "deny")).Want(409)
			mu.Lock()
			defer mu.Unlock()
			items := decisions["/api/v1/cloud/sessions/"+session+"/events"]
			if len(items) != 2 || items[0]["tool_use_id"] != "ask-1" || items[0]["result"] != "allow" ||
				items[1]["tool_use_id"] != "ask-2" || items[1]["result"] != "deny" {
				t.Fatal(items)
			}
		})
	}
}
