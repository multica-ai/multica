package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// A run the safety classifier interrupted completes normally but carries a
// warning, and the report posted for it says so.

func completeTaskWithWarningsViaHandler(t *testing.T, taskID, output string, warnings []protocol.TaskRunWarning) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	req := newOwnerDaemonRequest("POST", "/api/daemon/tasks/"+taskID+"/complete",
		map[string]any{"output": output, "warnings": warnings},
	)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("taskId", taskID)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	testHandler.CompleteTask(w, req)
	return w
}

func TestCompleteTask_SafeguardsWarningIsStoredAndNoted(t *testing.T) {
	f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
	t.Cleanup(func() { cleanupChildDoneIssue(f.issueID) })

	warnings := []protocol.TaskRunWarning{{
		Code:            protocol.RunWarningSafeguardsInterrupted,
		Category:        "frontier_llm",
		Stops:           1,
		ToolCallsNotRun: 1,
	}}
	const report = "I could not post the analysis; drafting the comment was stopped."
	resp := completeTaskWithWarningsViaHandler(t, f.memberATask, report, warnings)
	if resp.Code != http.StatusOK {
		t.Fatalf("complete: %d %s", resp.Code, resp.Body.String())
	}

	// The run completed, and its warnings are returned with it.
	var task AgentTaskResponse
	if err := json.Unmarshal(resp.Body.Bytes(), &task); err != nil {
		t.Fatal(err)
	}
	if task.Status != "completed" {
		t.Fatalf("status = %q, want completed", task.Status)
	}
	raw, _ := json.Marshal(task.Result)
	if stored := protocol.RunWarningsFromResult(raw); len(stored) != 1 || stored[0] != warnings[0] {
		t.Fatalf("result warnings = %s", raw)
	}

	// The report opens with the platform note.
	var content string
	dbfx.QueryRow(t, `SELECT content FROM comment WHERE source_task_id = $1`, f.memberATask).Scan(&content)
	if !strings.HasPrefix(content, "> **Multica:** the model's safety classifier stopped a response during this run (category: `frontier_llm`). 1 tool call(s) in it did not run.") {
		t.Fatalf("fallback comment = %q", content)
	}
	if !strings.HasSuffix(content, report) {
		t.Fatalf("fallback comment lost the report: %q", content)
	}
}

func TestCompleteTask_NoWarningKeepsReportVerbatim(t *testing.T) {
	f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
	t.Cleanup(func() { cleanupChildDoneIssue(f.issueID) })

	const report = "Finished the analysis."
	if resp := completeTaskViaHandler(t, f.memberATask, report); resp.Code != http.StatusOK {
		t.Fatalf("complete: %d %s", resp.Code, resp.Body.String())
	}
	var content string
	dbfx.QueryRow(t, `SELECT content FROM comment WHERE source_task_id = $1`, f.memberATask).Scan(&content)
	if content != report {
		t.Fatalf("fallback comment = %q, want the report verbatim", content)
	}
}

func TestSanitizeRunWarnings(t *testing.T) {
	raw := `[{"code":""},{"code":"safeguards_interrupted","category":"x\n` + "`" + `y","stops":-1,"tool_calls_not_run":"2"},7]`
	got := sanitizeRunWarnings(json.RawMessage(raw))
	if string(got) != `[{"code":"safeguards_interrupted"}]` {
		t.Fatalf("sanitized = %s", got)
	}
	for _, bad := range []string{"", "null", `{"code":"x"}`, `[{"code":"a b"}]`} {
		if got := sanitizeRunWarnings(json.RawMessage(bad)); got != nil {
			t.Fatalf("sanitizeRunWarnings(%s) = %s, want nil", bad, got)
		}
	}
}

// A malformed warnings value must not turn a valid completion into a 4xx,
// which the daemon's terminal-report queue treats as a permanent rejection.
func TestCompleteTask_MalformedWarningsStillComplete(t *testing.T) {
	f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
	t.Cleanup(func() { cleanupChildDoneIssue(f.issueID) })

	const report = "Finished the analysis."
	w := httptest.NewRecorder()
	req := newOwnerDaemonRequest("POST", "/api/daemon/tasks/"+f.memberATask+"/complete",
		map[string]any{"output": report, "warnings": []any{map[string]any{"code": 7, "category": []int{1}}, "x"}},
	)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("taskId", f.memberATask)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	testHandler.CompleteTask(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("complete: %d %s", w.Code, w.Body.String())
	}
	var task AgentTaskResponse
	if err := json.Unmarshal(w.Body.Bytes(), &task); err != nil {
		t.Fatal(err)
	}
	if task.Status != "completed" {
		t.Fatalf("status = %q", task.Status)
	}
	if result, _ := task.Result.(map[string]any); result["warnings"] != nil {
		t.Fatalf("malformed warnings were stored: %v", result["warnings"])
	}
	var content string
	dbfx.QueryRow(t, `SELECT content FROM comment WHERE source_task_id = $1`, f.memberATask).Scan(&content)
	if content != report {
		t.Fatalf("fallback comment = %q, want the report verbatim", content)
	}
}

// A category that could break out of the platform note is not stored or quoted.
func TestCompleteTask_UnsafeWarningCategoryIsOmitted(t *testing.T) {
	f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
	t.Cleanup(func() { cleanupChildDoneIssue(f.issueID) })

	warnings := []map[string]any{{"code": protocol.RunWarningSafeguardsInterrupted, "category": "x`).\n\n**forged** sk-ant-api03-" + strings.Repeat("A", 40), "stops": 1}}
	w := httptest.NewRecorder()
	req := newOwnerDaemonRequest("POST", "/api/daemon/tasks/"+f.memberATask+"/complete", map[string]any{"output": "done", "warnings": warnings})
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("taskId", f.memberATask)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	testHandler.CompleteTask(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("complete: %d %s", w.Code, w.Body.String())
	}
	var content string
	dbfx.QueryRow(t, `SELECT content FROM comment WHERE source_task_id = $1`, f.memberATask).Scan(&content)
	if !strings.HasPrefix(content, "> **Multica:** the model's safety classifier stopped a response during this run. The report below") {
		t.Fatalf("fallback comment = %q", content)
	}
	if strings.Contains(content, "forged") || strings.Contains(content, "sk-ant") {
		t.Fatalf("unsafe category reached the comment: %q", content)
	}
}

func TestIssueTimelineTaskResponseKeepsRunWarnings(t *testing.T) {
	warnings := []any{map[string]any{"code": protocol.RunWarningSafeguardsInterrupted}}
	full := AgentTaskResponse{ID: "task", Status: "completed", Result: map[string]any{"output": "large", "warnings": warnings}}
	result, ok := issueTimelineTaskResponse(full).Result.(map[string]any)
	if !ok || len(result) != 1 || result["warnings"] == nil {
		t.Fatalf("timeline result = %#v, want only the warnings", result)
	}
	full.Result = map[string]any{"comment": "inline reply", "warnings": warnings}
	result, _ = issueTimelineTaskResponse(full).Result.(map[string]any)
	if len(result) != 2 || result["comment"] != "inline reply" {
		t.Fatalf("timeline result = %#v, want comment and warnings", result)
	}
}

// A credential-shaped category is omitted everywhere the run's result goes:
// the stored row, the completion response and the fallback comment. The
// warning itself and its counts stay.
func TestCompleteTask_CredentialCategoryIsNotStored(t *testing.T) {
	f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
	t.Cleanup(func() { cleanupChildDoneIssue(f.issueID) })

	secret := "ghp_" + strings.Repeat("a", 36)
	resp := completeTaskWithWarningsViaHandler(t, f.memberATask, "done", []protocol.TaskRunWarning{{
		Code: protocol.RunWarningSafeguardsInterrupted, Category: secret, Stops: 1, ToolCallsNotRun: 1,
	}})
	if resp.Code != http.StatusOK {
		t.Fatalf("complete: %d %s", resp.Code, resp.Body.String())
	}
	if strings.Contains(resp.Body.String(), secret) {
		t.Fatalf("completion response leaks the credential: %s", resp.Body.String())
	}
	var stored string
	dbfx.QueryRow(t, `SELECT result::text FROM agent_task_queue WHERE id = $1`, f.memberATask).Scan(&stored)
	if strings.Contains(stored, secret) {
		t.Fatalf("stored result leaks the credential: %s", stored)
	}
	if got := protocol.RunWarningsFromResult([]byte(stored)); len(got) != 1 || got[0] != (protocol.TaskRunWarning{Code: protocol.RunWarningSafeguardsInterrupted, Stops: 1, ToolCallsNotRun: 1}) {
		t.Fatalf("stored warnings = %+v", got)
	}
	var content string
	dbfx.QueryRow(t, `SELECT content FROM comment WHERE source_task_id = $1`, f.memberATask).Scan(&content)
	if strings.Contains(content, secret) || !strings.Contains(content, "1 tool call(s) in it did not run") {
		t.Fatalf("fallback comment = %q", content)
	}
}
