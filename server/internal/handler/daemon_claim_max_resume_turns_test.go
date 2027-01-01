package handler

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestClaimTask_MaxResumeTurns(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	type historyTurn struct {
		session string
		status  string
	}
	tests := []struct {
		name        string
		max         int
		history     []historyTurn
		wantSession string
	}{
		{
			name: "resumes within limit",
			max:  2,
			history: []historyTurn{
				{session: "sess-shared", status: "completed"},
				{session: "sess-shared", status: "completed"},
			},
			wantSession: "sess-shared",
		},
		{
			name: "starts fresh once limit is reached",
			max:  2,
			history: []historyTurn{
				{session: "sess-shared", status: "completed"},
				{session: "sess-shared", status: "completed"},
				{session: "sess-shared", status: "failed"},
			},
			wantSession: "",
		},
		{
			name: "counts only the session being resumed",
			max:  2,
			history: []historyTurn{
				{session: "sess-old", status: "completed"},
				{session: "sess-old", status: "completed"},
				{session: "sess-old", status: "completed"},
				{session: "sess-current", status: "completed"},
			},
			wantSession: "sess-current",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			agentID, runtimeID, daemonID := createRuntimeGuardAgent(t, ctx)
			dbfx.Exec(t, `UPDATE agent SET runtime_config = $2::jsonb WHERE id = $1`,
				agentID, fmt.Sprintf(`{"max_resume_turns":%d}`, tt.max))
			issueID := dbfx.Issue(t, "max resume turns "+tt.name)

			for i, turn := range tt.history {
				dbfx.Task(t, agentID, testutil.Cols{
					"issue_id":     issueID,
					"runtime_id":   runtimeID,
					"status":       turn.status,
					"session_id":   turn.session,
					"work_dir":     "/tmp/max-resume-workdir",
					"started_at":   testutil.Raw(fmt.Sprintf("now() - interval '%d minutes'", 20-i*2)),
					"completed_at": testutil.Raw(fmt.Sprintf("now() - interval '%d minutes'", 19-i*2)),
				})
			}
			dbfx.Task(t, agentID, testutil.Cols{
				"issue_id":   issueID,
				"runtime_id": runtimeID,
			})

			task := claimTaskForRuntimeGuard(t, runtimeID, daemonID)
			if task.PriorSessionID != tt.wantSession {
				t.Fatalf("PriorSessionID = %q, want %q", task.PriorSessionID, tt.wantSession)
			}
			if task.PriorWorkDir != "/tmp/max-resume-workdir" {
				t.Fatalf("PriorWorkDir = %q, want /tmp/max-resume-workdir", task.PriorWorkDir)
			}
		})
	}
}

func TestAgentRuntimeConfigMaxResumeTurnsValidation(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}

	runtimeID := dbfx.Runtime(t, "max resume turns validation runtime")
	agentID := dbfx.Agent(t, "max resume turns validation agent", runtimeID)

	for _, test := range []struct {
		name  string
		value any
	}{
		{name: "zero", value: 0},
		{name: "negative", value: -1},
		{name: "too large", value: 101},
		{name: "string", value: "3"},
		{name: "fraction", value: 3.5},
	} {
		t.Run("update rejects "+test.name, func(t *testing.T) {
			req := withURLParam(newRequest(http.MethodPut, "/api/agents/"+agentID, map[string]any{
				"runtime_config": map[string]any{"max_resume_turns": test.value},
			}), "id", agentID)
			testutil.Call(t, testHandler.UpdateAgent, req).Want(http.StatusBadRequest)
		})
		t.Run("create rejects "+test.name, func(t *testing.T) {
			req := newRequest(http.MethodPost, "/api/agents", map[string]any{
				"name":           "max resume turns create " + test.name,
				"runtime_id":     runtimeID,
				"runtime_config": map[string]any{"max_resume_turns": test.value},
			})
			testutil.Call(t, testHandler.CreateAgent, req).Want(http.StatusBadRequest)
		})
	}

	req := withURLParam(newRequest(http.MethodPut, "/api/agents/"+agentID, map[string]any{
		"runtime_config": map[string]any{"max_resume_turns": 3},
	}), "id", agentID)
	testutil.Call(t, testHandler.UpdateAgent, req).Want(http.StatusOK)
	var stored string
	dbfx.QueryRow(t, `SELECT runtime_config->>'max_resume_turns' FROM agent WHERE id = $1`, agentID).Scan(&stored)
	if stored != "3" {
		t.Fatalf("stored max_resume_turns = %q, want 3", stored)
	}
}
