package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// The report route takes only an agent run's task token, and only from the
// delegate's run on the delegated issue; the waiting member reads the result.
func TestReportBackAPI(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	waiting := dbfx.Issue(t, "report-back api waiter")
	waiter := dbfx.Agent(t, "report-back api waiter", testRuntimeID)
	delegate := dbfx.Agent(t, "report-back api delegate", testRuntimeID)
	delegated := dbfx.Issue(t, "report-back api delegated", testutil.Cols{"assignee_type": "agent", "assignee_id": delegate})
	for _, issue := range []string{waiting, delegated} {
		dbfx.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", issue)
		dbfx.Cleanup(t, "DELETE FROM issue_wakeup_receipt WHERE wakeup_id IN(SELECT id FROM issue_wakeup WHERE issue_id=$1)", issue)
		dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", issue)
	}
	dbfx.Cleanup(t, "DELETE FROM report_back WHERE issue_id=$1", delegated)
	body := map[string]any{"agent_id": waiter, "kind": "event", "instruction": "read the report",
		"condition": map[string]any{"type": "report", "issue_id": delegated, "watchdog_seconds": 1800}}
	rec := httptest.NewRecorder()
	testHandler.CreateIssueWakeup(rec, withURLParam(newRequest("POST", "/api/issues/"+waiting+"/wakeups", body), "id", waiting))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create %d: %s", rec.Code, rec.Body.String())
	}
	var created struct {
		ID        string `json:"id"`
		Condition struct {
			ReportID        string `json:"report_id"`
			ActivitySeconds int64  `json:"activity_seconds"`
		} `json:"condition"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.Condition.ReportID == "" || created.Condition.ActivitySeconds != 3600 {
		t.Fatalf("create response: %s", rec.Body.String())
	}
	id := created.Condition.ReportID
	path := "/api/report-backs/" + id
	report := map[string]any{"status": "done", "summary": "all green"}
	asTask := func(method string, agent, issue string, body any) *http.Request {
		task := dbfx.Task(t, agent, testutil.Cols{"issue_id": issue, "status": "running", "runtime_id": testRuntimeID})
		req := newRequest(method, path, body)
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Task-ID", task)
		req.Header.Set("X-Agent-ID", agent)
		return withURLParam(req, "reportID", id)
	}

	for name, req := range map[string]*http.Request{
		"a member":               withURLParam(newRequest("POST", path, report), "reportID", id),
		"another agent's run":    asTask("POST", waiter, delegated, report),
		"the delegate elsewhere": asTask("POST", delegate, waiting, report),
	} {
		rec := httptest.NewRecorder()
		testHandler.ReportBack(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	rec = httptest.NewRecorder()
	testHandler.ReportBack(rec, asTask("POST", delegate, delegated, report))
	if rec.Code != http.StatusOK {
		t.Fatalf("report %d: %s", rec.Code, rec.Body.String())
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE context->>'wakeup_id'=$1", created.ID); n != 1 {
		t.Fatalf("runs after the report = %d", n)
	}
	rec = httptest.NewRecorder()
	testHandler.ReportBack(rec, asTask("POST", delegate, delegated, report))
	if rec.Code != http.StatusConflict {
		t.Fatalf("second final %d: %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	testHandler.GetReportBack(rec, withURLParam(newRequest("GET", path, nil), "reportID", id))
	if rec.Code != http.StatusOK || !json.Valid(rec.Body.Bytes()) {
		t.Fatalf("get %d: %s", rec.Code, rec.Body.String())
	}
	var view struct {
		FinalStatus string `json:"final_status"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &view)
	if view.FinalStatus != "done" {
		t.Fatalf("view: %s", rec.Body.String())
	}
	rec = httptest.NewRecorder()
	testHandler.RearmReportBackWatchdog(rec, withURLParam(newRequest("POST", path+"/watchdog", map[string]any{}), "reportID", id))
	if rec.Code != http.StatusConflict {
		t.Fatalf("re-arm after the final report %d: %s", rec.Code, rec.Body.String())
	}
}
