package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/service"
)

// ── cron preview · calendar parameter ───────────────────────────────────────

func cronPreviewRequestWithCalendar(expr, tz, calendar string) *http.Request {
	q := url.Values{}
	q.Set("expr", expr)
	if tz != "" {
		q.Set("tz", tz)
	}
	if calendar != "" {
		q.Set("calendar", calendar)
	}
	return newRequest("GET", "/api/autopilots/cron-preview?"+q.Encode(), nil)
}

// TestCronPreview_CalendarWorkdaySkipsStatutoryHolidays drives the calendar
// preview through the run rules: every returned run sits on an arrangement
// working day (in coverage) or degrades to Mon–Fri with the tentative badge
// (beyond coverage). A statutory-holiday weekday must never surface as a run.
func TestCronPreview_CalendarWorkdaySkipsStatutoryHolidays(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	w := httptest.NewRecorder()
	testHandler.CronPreview(w, cronPreviewRequestWithCalendar("0 9 * * 1-5", "Asia/Shanghai", "workday"))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		NextRuns []string `json:"next_runs"`
		Calendar struct {
			Kind   string `json:"kind"`
			Status string `json:"status"`
			Region string `json:"region"`
			Items  []struct {
				At    string  `json:"at"`
				Badge *string `json:"badge"`
			} `json:"items"`
			Skipped map[string]int `json:"skipped"`
		} `json:"calendar"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Calendar.Kind != "workday" || body.Calendar.Region != service.CalendarRegionCN {
		t.Fatalf("calendar section = kind %q region %q", body.Calendar.Kind, body.Calendar.Region)
	}
	switch body.Calendar.Status {
	case service.CalendarStatusOK, service.CalendarStatusExpiring, service.CalendarStatusStale:
	default:
		t.Fatalf("unexpected status %q", body.Calendar.Status)
	}
	if len(body.NextRuns) == 0 {
		t.Fatal("expected runs: Mon–Fri degrades to Mon–Fri even past coverage")
	}
	if len(body.NextRuns) != len(body.Calendar.Items) {
		t.Fatalf("next_runs/items length mismatch: %d vs %d", len(body.NextRuns), len(body.Calendar.Items))
	}
	for i, item := range body.Calendar.Items {
		ts, err := time.Parse(time.RFC3339, item.At)
		if err != nil {
			t.Fatalf("items[%d] not RFC3339: %v", i, err)
		}
		cls := service.ClassifyCalendarDay(ts.Year(), ts.Month(), ts.Day())
		isWeekend := ts.Weekday() == time.Saturday || ts.Weekday() == time.Sunday
		badge := ""
		if item.Badge != nil {
			badge = *item.Badge
		}
		switch badge {
		case "":
			if !cls.Known || isWeekend || !cls.WorkDay {
				t.Fatalf("items[%d] (%s) plain run must be an in-coverage working weekday", i, item.At)
			}
		case service.CalendarBadgeSwap:
			if !cls.SwapWorkday {
				t.Fatalf("items[%d] (%s) swap badge requires a swapped-in weekend", i, item.At)
			}
		case service.CalendarBadgeTentative:
			if cls.Known || isWeekend {
				t.Fatalf("items[%d] (%s) tentative requires an uncovered weekday", i, item.At)
			}
		default:
			t.Fatalf("items[%d] badge %q not in the workday vocabulary", i, badge)
		}
	}
}

// TestCronPreview_CalendarHolidayListsOnlyRestDays pins the holiday view:
// every run is a designated rest day inside coverage; past coverage the list
// just ends (暂不执行), with no tentative badge ever.
func TestCronPreview_CalendarHolidayListsOnlyRestDays(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	w := httptest.NewRecorder()
	testHandler.CronPreview(w, cronPreviewRequestWithCalendar("0 9 * * *", "Asia/Shanghai", "holiday"))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		NextRuns []string `json:"next_runs"`
		Calendar struct {
			Status string `json:"status"`
			Items  []struct {
				At    string  `json:"at"`
				Badge *string `json:"badge"`
			} `json:"items"`
		} `json:"calendar"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	for i, item := range body.Calendar.Items {
		if item.Badge == nil || *item.Badge != service.CalendarBadgeHoliday {
			t.Fatalf("items[%d] badge = %v, want holiday for every holiday-view run", i, item.Badge)
		}
		ts, err := time.Parse(time.RFC3339, item.At)
		if err != nil {
			t.Fatalf("items[%d] not RFC3339: %v", i, err)
		}
		cls := service.ClassifyCalendarDay(ts.Year(), ts.Month(), ts.Day())
		if !cls.Known || !cls.OffDay {
			t.Fatalf("items[%d] (%s) is not a designated rest day", i, item.At)
		}
	}
}

// The calendar parameter must never change the legacy contract: without it
// the response carries no calendar key at all, and with "none" the same.
func TestCronPreview_NoCalendarParamKeepsLegacyShape(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	for _, tc := range []struct{ name, calendar string }{
		{"absent", ""},
		{"none", "none"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			testHandler.CronPreview(w, cronPreviewRequestWithCalendar("0 9 * * *", "UTC", tc.calendar))
			if w.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
			}
			var raw map[string]json.RawMessage
			if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if _, has := raw["calendar"]; has {
				t.Fatal("legacy preview must not carry a calendar key")
			}
			if _, has := raw["next_runs"]; !has {
				t.Fatal("legacy preview must keep next_runs")
			}
		})
	}
}

func TestCronPreview_CalendarBadRequests(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	cases := []struct {
		name     string
		expr     string
		calendar string
		code     string
	}{
		{"unknown kind", "0 9 * * 1-5", "festive", cronPreviewInvalidCalendar},
		{"pinned dom", "0 9 1 * *", "workday", cronPreviewCronCalendarMismatch},
		{"workday needs canonical dow", "0 9 * * *", "workday", cronPreviewCronCalendarMismatch},
		{"holiday rejects weekly dow", "0 9 * * 1-5", "holiday", cronPreviewCronCalendarMismatch},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			testHandler.CronPreview(w, cronPreviewRequestWithCalendar(tc.expr, "UTC", tc.calendar))
			if w.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
			}
			var body struct {
				Code string `json:"code"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Code != tc.code {
				t.Fatalf("expected code %q, got %q (%s)", tc.code, body.Code, w.Body.String())
			}
		})
	}
}

// ── holiday calendar status endpoint ────────────────────────────────────────

// The status endpoint answers the editor's data row: a four-state status with
// consistent coverage fields. With the embedded data present it must never
// report unavailable — that state is reserved for a genuinely unreadable
// dataset.
func TestHolidayCalendarStatusEndpoint(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	w := httptest.NewRecorder()
	testHandler.HolidayCalendarStatus(w, newRequest("GET", "/api/autopilots/holiday-calendar", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var cov service.CalendarCoverage
	if err := json.Unmarshal(w.Body.Bytes(), &cov); err != nil {
		t.Fatalf("decode: %v", err)
	}
	switch cov.Status {
	case service.CalendarStatusOK, service.CalendarStatusExpiring, service.CalendarStatusStale:
		if cov.CoverageStart == "" || cov.CoverageEnd == "" || cov.DaysRemaining == nil {
			t.Fatalf("status %q must carry coverage dates and remaining days: %+v", cov.Status, cov)
		}
	case service.CalendarStatusUnavailable:
		t.Fatal("embedded data must load; unavailable is for unreadable datasets")
	default:
		t.Fatalf("status %q outside the four-state vocabulary", cov.Status)
	}
	if cov.Region != service.CalendarRegionCN {
		t.Fatalf("region = %q, want %q", cov.Region, service.CalendarRegionCN)
	}
}

// ── trigger create/update · calendar field ──────────────────────────────────

func createScheduleTrigger(t *testing.T, apID string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	r := newRequest("POST", "/api/autopilots/"+apID+"/triggers?workspace_id="+testWorkspaceID, body)
	r = withURLParam(r, "id", apID)
	testHandler.CreateAutopilotTrigger(w, r)
	return w
}

func decodeTrigger(t *testing.T, w *httptest.ResponseRecorder) AutopilotTriggerResponse {
	t.Helper()
	var resp AutopilotTriggerResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode trigger response: %v", err)
	}
	return resp
}

func TestAutopilotTriggerCalendarRoundTrip(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	apID := createAutopilotAs(t, "", "ws368-calendar-roundtrip")

	// Create: the workday kind round-trips on the response.
	w := createScheduleTrigger(t, apID, map[string]any{
		"kind":            "schedule",
		"cron_expression": "0 9 * * 1-5",
		"timezone":        "Asia/Shanghai",
		"calendar":        "workday",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create workday trigger: expected 201, got %d: %s", w.Code, w.Body.String())
	}
	created := decodeTrigger(t, w)
	if created.Calendar != "workday" {
		t.Fatalf("created calendar = %q, want workday", created.Calendar)
	}

	// Update: switching kinds rewrites the cron in the same PATCH.
	w = httptest.NewRecorder()
	r := newRequest("PATCH", "/api/autopilots/"+apID+"/triggers/"+created.ID+"?workspace_id="+testWorkspaceID,
		map[string]any{"cron_expression": "0 9 * * *", "calendar": "holiday"})
	r = withURLParams(r, "id", apID, "triggerId", created.ID)
	testHandler.UpdateAutopilotTrigger(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("patch to holiday: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if got := decodeTrigger(t, w).Calendar; got != "holiday" {
		t.Fatalf("patched calendar = %q, want holiday", got)
	}

	// Update: omitting the field leaves it untouched.
	w = httptest.NewRecorder()
	r = newRequest("PATCH", "/api/autopilots/"+apID+"/triggers/"+created.ID+"?workspace_id="+testWorkspaceID,
		map[string]any{"label": "untouched calendar"})
	r = withURLParams(r, "id", apID, "triggerId", created.ID)
	testHandler.UpdateAutopilotTrigger(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("patch without calendar: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if got := decodeTrigger(t, w).Calendar; got != "holiday" {
		t.Fatalf("calendar after unrelated patch = %q, want holiday", got)
	}

	// Update: "" clears back to none.
	w = httptest.NewRecorder()
	r = newRequest("PATCH", "/api/autopilots/"+apID+"/triggers/"+created.ID+"?workspace_id="+testWorkspaceID,
		map[string]any{"calendar": ""})
	r = withURLParams(r, "id", apID, "triggerId", created.ID)
	testHandler.UpdateAutopilotTrigger(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("clear calendar: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if got := decodeTrigger(t, w).Calendar; got != "none" {
		t.Fatalf("cleared calendar = %q, want none", got)
	}
}

func TestAutopilotTriggerCalendarValidation(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	apID := createAutopilotAs(t, "", "ws368-calendar-validation")

	cases := []struct {
		name string
		body map[string]any
	}{
		{"unknown kind", map[string]any{"kind": "schedule", "cron_expression": "0 9 * * 1-5", "calendar": "festive"}},
		{"workday with wildcard dow", map[string]any{"kind": "schedule", "cron_expression": "0 9 * * *", "calendar": "workday"}},
		{"holiday with weekly dow", map[string]any{"kind": "schedule", "cron_expression": "0 9 * * 1-5", "calendar": "holiday"}},
		{"pinned dom", map[string]any{"kind": "schedule", "cron_expression": "0 9 1 * 1-5", "calendar": "workday"}},
		{"calendar on webhook", map[string]any{"kind": "webhook", "calendar": "workday"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := createScheduleTrigger(t, apID, tc.body)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
			}
		})
	}

	// A webhook trigger must reject calendar edits on update too.
	w := createScheduleTrigger(t, apID, map[string]any{"kind": "webhook"})
	if w.Code != http.StatusCreated {
		t.Fatalf("webhook create: expected 201, got %d: %s", w.Code, w.Body.String())
	}
	webhook := decodeTrigger(t, w)
	w = httptest.NewRecorder()
	r := newRequest("PATCH", "/api/autopilots/"+apID+"/triggers/"+webhook.ID+"?workspace_id="+testWorkspaceID,
		map[string]any{"calendar": "workday"})
	r = withURLParams(r, "id", apID, "triggerId", webhook.ID)
	testHandler.UpdateAutopilotTrigger(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("webhook calendar patch: expected 400, got %d: %s", w.Code, w.Body.String())
	}
}
