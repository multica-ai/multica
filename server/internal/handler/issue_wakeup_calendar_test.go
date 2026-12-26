package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// The calendar field round-trips through the wakeup API, a full
// replace without it resets to none, and invalid combinations are rejected.
func TestIssueWakeupCalendarAPI(t *testing.T) {
	issue := dbfx.Issue(t, "wake calendar api")
	agent := dbfx.Agent(t, "wake calendar target", testRuntimeID)
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", issue)

	var created db.IssueWakeup
	testutil.Call(t, testHandler.CreateIssueWakeup, withURLParam(newRequest(http.MethodPost, "/", map[string]any{
		"agent_id": agent, "kind": "cron", "cron_expression": "23 3 * * 1-5", "timezone": "UTC", "calendar": "workday", "instruction": "workday check",
	}), "id", issue)).Want(http.StatusCreated).JSON(&created)
	if created.Calendar != service.CalendarWorkday {
		t.Fatalf("created calendar %q, want workday", created.Calendar)
	}

	// Timeline entries retain the calendar semantics independently of the rule.
	var raw []byte
	dbfx.QueryRow(t, `SELECT details FROM activity_log
		WHERE issue_id=$1 AND action='wakeup_created' AND details->'wakeup'->>'id'=$2`,
		issue, uuidToString(created.ID)).Scan(&raw)
	var activity struct {
		Wakeup struct {
			Calendar string `json:"calendar"`
		} `json:"wakeup"`
	}
	if err := json.Unmarshal(raw, &activity); err != nil {
		t.Fatal(err)
	}
	if activity.Wakeup.Calendar != service.CalendarWorkday {
		t.Fatalf("created activity calendar %q, want workday", activity.Wakeup.Calendar)
	}

	var rows []db.IssueWakeup
	testutil.Call(t, testHandler.ListIssueWakeups, withURLParam(newRequest(http.MethodGet, "/", nil), "id", issue)).Want(http.StatusOK).JSON(&rows)
	if len(rows) != 1 || rows[0].Calendar != service.CalendarWorkday {
		t.Fatalf("list calendar projection: %d rows, calendar=%v", len(rows), rows[0].Calendar)
	}

	// The summary projection must carry the calendar too (smoke regression:
	// its outer SELECT once dropped the column and summaries read null).
	var summaries []struct {
		ID       string `json:"id"`
		Kind     string `json:"kind"`
		Calendar string `json:"calendar"`
	}
	testutil.Call(t, testHandler.ListWorkspaceWakeupSummaries, newRequest(http.MethodGet, "/api/issue-wakeup-summaries", nil)).Want(http.StatusOK).JSON(&summaries)
	for _, s := range summaries {
		if s.ID == uuidToString(created.ID) && s.Calendar != service.CalendarWorkday {
			t.Fatalf("summary calendar projection %q, want workday", s.Calendar)
		}
	}

	// Updating without calendar is a full replace: the rule drops back to the
	// plain cron semantics.
	var updated db.IssueWakeup
	testutil.Call(t, testHandler.CreateIssueWakeup, withURLParams(newRequest(http.MethodPut, "/", map[string]any{
		"agent_id": agent, "kind": "cron", "cron_expression": "15 8 * * *", "timezone": "UTC", "instruction": "plain daily",
	}), "id", issue, "wakeupID", uuidToString(created.ID))).Want(http.StatusOK).JSON(&updated)
	if updated.Calendar != service.CalendarNone {
		t.Fatalf("replaced calendar %q, want none", updated.Calendar)
	}

	rejections := map[string]map[string]any{
		"unknown kind":         {"agent_id": agent, "kind": "cron", "cron_expression": "23 3 * * 1-5", "timezone": "UTC", "calendar": "lunar", "instruction": "x"},
		"calendar on every":    {"agent_id": agent, "kind": "every", "interval_seconds": 3600, "calendar": "workday", "instruction": "x"},
		"day-of-week mismatch": {"agent_id": agent, "kind": "cron", "cron_expression": "23 3 * * *", "timezone": "UTC", "calendar": "workday", "instruction": "x"},
		"pinned day-of-month":  {"agent_id": agent, "kind": "cron", "cron_expression": "23 3 1 * 1-5", "timezone": "UTC", "calendar": "workday", "instruction": "x"},
	}
	for name, body := range rejections {
		res := testutil.Call(t, testHandler.CreateIssueWakeup, withURLParam(newRequest(http.MethodPost, "/", body), "id", issue))
		if res.Code != http.StatusBadRequest || res.Body.String() == "" {
			t.Fatalf("%s: expected 400 with a reason, got %d: %s", name, res.Code, res.Body.String())
		}
	}
}

// The R4 sentinel keeps its own code so the UI can point at the calendar
// state row instead of a generic invalid-input message.
func TestWakeupCalendarUnavailableErrorMapping(t *testing.T) {
	rec := httptest.NewRecorder()
	wakeupError(rec, service.ErrWakeupCalendarUnavailable)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "wakeup_calendar_unavailable") {
		t.Fatalf("calendar-unavailable mapping %d: %s", rec.Code, rec.Body.String())
	}
}
