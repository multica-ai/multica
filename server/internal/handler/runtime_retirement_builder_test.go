package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// Retiring one instance must not take a colleague's unfinished Builder work
// with it. A conversation the creator can return to (a message or a saved
// configuration) keeps its session, draft and history; its carrier is left
// unbound, and the creator picks a runtime they can use before sending again.
// Archived and untouched conversations are still cleaned up.
func TestProfileRuntimeRetirementKeepsColleaguesBuilderConversations(t *testing.T) {
	ctx := context.Background()
	creator := dbfx.User(t, "Builder colleague", "retirement-builder-colleague@multica.ai")
	dbfx.Member(t, testWorkspaceID, creator, "member")
	target, profile := createProfileBackedRuntime(t, ctx, "Retired Builder host")
	sibling := insertProfileRuntimeFixture(t, ctx, profile, "Remaining Builder host", "codex")
	dbfx.Exec(t, `UPDATE agent_runtime SET visibility='public' WHERE id = ANY($1::uuid[])`, []string{target, sibling})

	newSession := func() CreateAgentBuilderSessionResponse {
		t.Helper()
		w := httptest.NewRecorder()
		testHandler.CreateAgentBuilderSession(w, newRequestAs(creator, http.MethodPost, "/api/agent-builder/sessions", map[string]any{"runtime_id": target}))
		if w.Code != http.StatusCreated {
			t.Fatalf("create builder: %d %s", w.Code, w.Body.String())
		}
		var s CreateAgentBuilderSessionResponse
		if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			testPool.Exec(context.Background(), `DELETE FROM agent_builder_draft WHERE chat_session_id=$1`, s.SessionID)
			testPool.Exec(context.Background(), `DELETE FROM agent WHERE id=$1`, s.BuilderAgentID)
		})
		return s
	}

	draftOnly := newSession()
	dbfx.Exec(t, `INSERT INTO agent_builder_draft (chat_session_id, workspace_id, draft) VALUES ($1, $2, '{"name":"Triage bot"}'::jsonb)`, draftOnly.SessionID, testWorkspaceID)
	messageOnly := newSession()
	insertChatMessage(t, messageOnly.SessionID, "user", "make me a release agent")
	finished := newSession()
	insertChatMessage(t, finished.SessionID, "user", "already created")
	dbfx.Exec(t, `UPDATE chat_session SET status='archived' WHERE id=$1`, finished.SessionID)
	untouched := newSession()

	dbfx.Exec(t, `UPDATE agent_runtime SET status='offline' WHERE id=$1`, target)
	req := withURLParam(newRequest(http.MethodDelete, "/api/runtimes/"+target, nil), "runtimeId", target)
	testutil.Call(t, testHandler.DeleteAgentRuntime, req).Want(http.StatusOK)

	for _, kept := range []CreateAgentBuilderSessionResponse{draftOnly, messageOnly} {
		var unbound, sessionActive bool
		dbfx.QueryRow(t, `SELECT runtime_id IS NULL FROM agent WHERE id=$1`, kept.BuilderAgentID).Scan(&unbound)
		dbfx.QueryRow(t, `SELECT status = 'active' FROM chat_session WHERE id=$1`, kept.SessionID).Scan(&sessionActive)
		if !unbound || !sessionActive {
			t.Fatalf("session %s: carrier unbound=%t session active=%t", kept.SessionID, unbound, sessionActive)
		}
	}
	var drafts, messages int
	dbfx.QueryRow(t, `SELECT count(*) FROM agent_builder_draft WHERE chat_session_id=$1`, draftOnly.SessionID).Scan(&drafts)
	dbfx.QueryRow(t, `SELECT count(*) FROM chat_message WHERE chat_session_id=$1`, messageOnly.SessionID).Scan(&messages)
	if drafts != 1 || messages != 1 {
		t.Fatalf("draft rows=%d message rows=%d, want both kept", drafts, messages)
	}
	assertBuilderSessionGone(t, ctx, finished)
	assertBuilderSessionGone(t, ctx, untouched)

	// The creator sees the conversation unbound and can move it to a runtime
	// that still exists.
	w := httptest.NewRecorder()
	testHandler.ListAgentBuilderSessions(w, newRequestAs(creator, http.MethodGet, "/api/agent-builder/sessions", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("list builder sessions: %d %s", w.Code, w.Body.String())
	}
	var list ListAgentBuilderSessionsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	listed := map[string]string{}
	for _, s := range list.Sessions {
		listed[s.SessionID] = s.RuntimeID
	}
	if rt, ok := listed[draftOnly.SessionID]; !ok || rt != "" {
		t.Fatalf("draft-only session listed=%t runtime=%q, want listed and unbound", ok, rt)
	}
	w = httptest.NewRecorder()
	switchReq := withURLParams(newRequestAs(creator, http.MethodPatch, "/api/agent-builder/sessions/"+draftOnly.SessionID+"/runtime", map[string]any{
		"runtime_id": sibling,
	}), "sessionId", draftOnly.SessionID)
	testHandler.SwitchAgentBuilderRuntime(w, switchReq)
	if w.Code != http.StatusOK {
		t.Fatalf("switch unbound builder: %d %s", w.Code, w.Body.String())
	}
	var rebound string
	dbfx.QueryRow(t, `SELECT runtime_id FROM agent WHERE id=$1`, draftOnly.BuilderAgentID).Scan(&rebound)
	if rebound != sibling {
		t.Fatalf("carrier runtime after switch=%q, want %q", rebound, sibling)
	}
}

// Retirement acts with the workspace role, like deleting the profile, so a
// task or MCP credential must not borrow its owner's admin role.
func TestProfileRuntimeRetirementRejectsMachineCredentials(t *testing.T) {
	for _, source := range []string{"task_token", "mcp"} {
		t.Run(source, func(t *testing.T) {
			target, _ := createProfileBackedRuntime(t, t.Context(), "Machine credential "+source)
			dbfx.Exec(t, `UPDATE agent_runtime SET status='offline' WHERE id=$1`, target)
			req := withURLParam(newRequest(http.MethodDelete, "/api/runtimes/"+target, nil), "runtimeId", target)
			req.Header.Set("X-Actor-Source", source)
			testutil.Call(t, testHandler.DeleteAgentRuntime, req).Want(http.StatusForbidden)
			var present bool
			dbfx.QueryRow(t, `SELECT EXISTS(SELECT FROM agent_runtime WHERE id=$1)`, target).Scan(&present)
			if !present {
				t.Fatal("machine credential retired the runtime")
			}
		})
	}
}

// A runtime removed by another request or the sweeper after the preflight is
// gone, not a server error.
func TestProfileRuntimeRetirementConcurrentRemovalIsNotFound(t *testing.T) {
	target, _ := createProfileBackedRuntime(t, t.Context(), "Removed concurrently")
	dbfx.Exec(t, `UPDATE agent_runtime SET status='offline' WHERE id=$1`, target)
	h := *testHandler
	h.TxStarter = hookedTxStarter{base: testPool, hook: func() error {
		dbfx.Exec(t, `DELETE FROM agent_runtime WHERE id=$1`, target)
		return nil
	}}
	req := withURLParam(newRequest(http.MethodDelete, "/api/runtimes/"+target, nil), "runtimeId", target)
	testutil.Call(t, h.DeleteAgentRuntime, req).Want(http.StatusNotFound)
}

// The refusal names the request that was refused and the blocker that refused
// it, so it never suggests a retirement that would be refused too.
func TestProfileRuntimeRetirementGuidanceMatchesRequestAndBlocker(t *testing.T) {
	t.Run("drained cascade points at the strict delete", func(t *testing.T) {
		target, _ := createProfileBackedRuntime(t, t.Context(), "Drained cascade")
		dbfx.Exec(t, `UPDATE agent_runtime SET status='offline' WHERE id=$1`, target)
		req := withURLParam(newRequest(http.MethodDelete, "/api/runtimes/"+target+"?cascade_preflight=true", nil), "runtimeId", target)
		var body map[string]any
		testutil.Call(t, testHandler.DeleteAgentRuntime, req).Want(http.StatusConflict).JSON(&body)
		msg := conflictMessage(t, body)
		if !strings.HasPrefix(msg, "cascade deletion is unavailable") || !strings.Contains(msg, "retire it now with multica runtime delete "+target+" (without --cascade)") {
			t.Fatalf("drained cascade guidance: %s", msg)
		}
	})
	t.Run("online strict delete says how to retire after stopping", func(t *testing.T) {
		target, _ := createProfileBackedRuntime(t, t.Context(), "Online strict")
		req := withURLParam(newRequest(http.MethodDelete, "/api/runtimes/"+target, nil), "runtimeId", target)
		var body map[string]any
		testutil.Call(t, testHandler.DeleteAgentRuntime, req).Want(http.StatusConflict).JSON(&body)
		msg := conflictMessage(t, body)
		if strings.Contains(msg, "cascade") || !strings.Contains(msg, "Stop that daemon first") || !strings.Contains(msg, "can retire it with multica runtime delete "+target) {
			t.Fatalf("online strict guidance: %s", msg)
		}
	})
	t.Run("system task on another runtime is named, not retire-now", func(t *testing.T) {
		target, _ := createProfileBackedRuntime(t, t.Context(), "System task elsewhere")
		other := dbfx.Runtime(t, "System task host")
		carrier := dbfx.Agent(t, "System carrier", target, testutil.Cols{"kind": "system", "system_key": "retirement-probe:" + target})
		dbfx.Task(t, carrier, testutil.Cols{"runtime_id": other, "issue_id": dbfx.Issue(t, "Pinned elsewhere")})
		dbfx.Exec(t, `UPDATE agent_runtime SET status='offline' WHERE id=$1`, target)
		for _, path := range []string{"/api/runtimes/" + target, "/api/runtimes/" + target + "?cascade_preflight=true"} {
			req := withURLParam(newRequest(http.MethodDelete, path, nil), "runtimeId", target)
			var body map[string]any
			testutil.Call(t, testHandler.DeleteAgentRuntime, req).Want(http.StatusConflict).JSON(&body)
			msg := conflictMessage(t, body)
			if !strings.Contains(msg, "1 unfinished task(s) of its built-in agents are pinned to another runtime") || strings.Contains(msg, "retire it now") {
				t.Fatalf("%s guidance: %s", path, msg)
			}
			if body["undrained_task_count"] != float64(1) {
				t.Fatalf("%s undrained_task_count=%v, want 1", path, body["undrained_task_count"])
			}
		}
	})
}

// State and blockers are independent: an online runtime that is also held by
// an agent and a pinned system task names all three, and the cleanup sentence
// makes clear that automatic cleanup needs the same drain.
func TestProfileRuntimeRetirementGuidanceCombinesStateAndBlockers(t *testing.T) {
	target, _ := createProfileBackedRuntime(t, t.Context(), "Online and held")
	other := dbfx.Runtime(t, "Pinned system task host")
	dbfx.Agent(t, "Bound worker", target)
	carrier := dbfx.Agent(t, "System carrier", target, testutil.Cols{"kind": "system", "system_key": "retirement-probe:" + target})
	dbfx.Task(t, carrier, testutil.Cols{"runtime_id": other, "issue_id": dbfx.Issue(t, "Pinned elsewhere while online")})
	check := func(label string) {
		t.Helper()
		req := withURLParam(newRequest(http.MethodDelete, "/api/runtimes/"+target, nil), "runtimeId", target)
		var body map[string]any
		testutil.Call(t, testHandler.DeleteAgentRuntime, req).Want(http.StatusConflict).JSON(&body)
		msg := conflictMessage(t, body)
		for _, want := range []string{
			"1 agent(s) are still bound to it",
			"1 unfinished task(s) of its built-in agents are pinned to another runtime",
			"Automatic cleanup waits for the same conditions",
		} {
			if !strings.Contains(msg, want) {
				t.Fatalf("%s guidance missing %q: %s", label, want, msg)
			}
		}
		if online := strings.Contains(msg, "Stop that daemon first"); online != (label == "online") {
			t.Fatalf("%s guidance stop-daemon=%t: %s", label, online, msg)
		}
	}
	check("online")
	dbfx.Exec(t, `UPDATE agent_runtime SET status='offline' WHERE id=$1`, target)
	check("offline")
}
