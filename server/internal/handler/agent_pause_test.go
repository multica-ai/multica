package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestPauseResumeAgent covers the PANT-1973 API contract: pause sets
// paused_at/paused_by without cancelling any task, double pause and stray
// resume conflict, resume clears the fields, and an archived agent cannot be
// paused.
func TestPauseResumeAgent(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	agentID := createHandlerTestAgent(t, "pause-resume-agent", nil)
	taskID := insertHandlerTestTask(t, agentID)

	call := func(action string) *httptest.ResponseRecorder {
		t.Helper()
		req := newRequest(http.MethodPost, "/api/agents/"+agentID+"/"+action, nil)
		req = withURLParam(req, "id", agentID)
		w := httptest.NewRecorder()
		switch action {
		case "pause":
			testHandler.PauseAgent(w, req)
		case "resume":
			testHandler.ResumeAgent(w, req)
		default:
			t.Fatalf("unknown action %q", action)
		}
		return w
	}

	// Stray resume conflicts.
	if w := call("resume"); w.Code != http.StatusConflict {
		t.Fatalf("resume unpaused agent: expected 409, got %d: %s", w.Code, w.Body.String())
	}

	w := call("pause")
	if w.Code != http.StatusOK {
		t.Fatalf("PauseAgent: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var paused AgentResponse
	if err := json.NewDecoder(w.Body).Decode(&paused); err != nil {
		t.Fatalf("decode pause: %v", err)
	}
	if paused.PausedAt == nil || *paused.PausedAt == "" {
		t.Fatal("PauseAgent response missing paused_at")
	}
	if paused.PausedBy == nil || *paused.PausedBy != testUserID {
		t.Fatalf("paused_by = %v, want %s", paused.PausedBy, testUserID)
	}
	if paused.ArchivedAt != nil {
		t.Fatal("pause must not archive the agent")
	}

	// The running task is untouched: pause never cancels work.
	var status string
	if err := testPool.QueryRow(ctx, `SELECT status FROM agent_task_queue WHERE id = $1`, taskID).Scan(&status); err != nil {
		t.Fatalf("read task after pause: %v", err)
	}
	if status != "running" {
		t.Fatalf("task status after pause = %q, want running", status)
	}

	// Double pause conflicts.
	if w := call("pause"); w.Code != http.StatusConflict {
		t.Fatalf("double pause: expected 409, got %d: %s", w.Code, w.Body.String())
	}

	w = call("resume")
	if w.Code != http.StatusOK {
		t.Fatalf("ResumeAgent: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resumed AgentResponse
	if err := json.NewDecoder(w.Body).Decode(&resumed); err != nil {
		t.Fatalf("decode resume: %v", err)
	}
	if resumed.PausedAt != nil || resumed.PausedBy != nil {
		t.Fatalf("resume left paused fields set: %+v", resumed)
	}
	if err := testPool.QueryRow(ctx, `SELECT status FROM agent_task_queue WHERE id = $1`, taskID).Scan(&status); err != nil {
		t.Fatalf("read task after resume: %v", err)
	}
	if status != "running" {
		t.Fatalf("task status after resume = %q, want running", status)
	}
}

// TestPauseAgentRejectsArchivedAgent keeps the two lifecycle controls distinct:
// archive already cancelled the agent's work, so pausing it is a conflict, not
// a silent state overwrite.
func TestPauseAgentRejectsArchivedAgent(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	agentID := createHandlerTestAgent(t, "pause-archived-agent", nil)

	archiveReq := newRequest(http.MethodPost, "/api/agents/"+agentID+"/archive", nil)
	archiveReq = withURLParam(archiveReq, "id", agentID)
	archiveW := httptest.NewRecorder()
	testHandler.ArchiveAgent(archiveW, archiveReq)
	if archiveW.Code != http.StatusOK {
		t.Fatalf("ArchiveAgent: expected 200, got %d: %s", archiveW.Code, archiveW.Body.String())
	}

	pauseReq := newRequest(http.MethodPost, "/api/agents/"+agentID+"/pause", nil)
	pauseReq = withURLParam(pauseReq, "id", agentID)
	pauseW := httptest.NewRecorder()
	testHandler.PauseAgent(pauseW, pauseReq)
	if pauseW.Code != http.StatusConflict {
		t.Fatalf("pause archived agent: expected 409, got %d: %s", pauseW.Code, pauseW.Body.String())
	}
}