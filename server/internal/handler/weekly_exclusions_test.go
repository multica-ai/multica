package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWeeklyExclusionsRoundTrip(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database unavailable")
	}
	ap := createAutopilotAs(t, "", "ws375-weekly")
	w := createScheduleTrigger(t, ap, map[string]any{"kind": "schedule", "cron_expression": "0 9 * * 1,5", "timezone": "Asia/Shanghai", "exclude_holidays": true})
	if w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	created := decodeTrigger(t, w)
	if !created.ExcludeHolidays || created.ExcludeSwapWorkdays {
		t.Fatal(created)
	}
	for _, tc := range []struct {
		body            map[string]any
		code            int
		holidays, swaps bool
	}{
		{map[string]any{"label": "rename", "exclude_holidays": nil}, 200, true, false},
		{map[string]any{"cron_expression": "0 10 * * 1,5"}, 409, true, false},
		{map[string]any{"exclude_swap_workdays": true}, 200, true, true},
		{map[string]any{"cron_expression": "0 10 * * *", "exclude_holidays": true, "exclude_swap_workdays": true}, 400, true, true},
		{map[string]any{"exclude_holidays": false}, 200, false, true},
		{map[string]any{"exclude_swap_workdays": false, "cron_expression": "0 10 * * *", "exclude_holidays": false}, 200, false, false},
	} {
		w = httptest.NewRecorder()
		r := newRequest("PATCH", "/api/autopilots/"+ap+"/triggers/"+created.ID+"?workspace_id="+testWorkspaceID, tc.body)
		r = withURLParams(r, "id", ap, "triggerId", created.ID)
		testHandler.UpdateAutopilotTrigger(w, r)
		if w.Code != tc.code {
			t.Fatalf("patch %v: %d %s", tc.body, w.Code, w.Body.String())
		}
		if w.Code == 200 {
			got := decodeTrigger(t, w)
			if got.ExcludeHolidays != tc.holidays || got.ExcludeSwapWorkdays != tc.swaps {
				t.Fatal(got)
			}
		}
	}
}
func TestWeeklyExclusionsPreview(t *testing.T) {
	for _, tc := range []struct {
		expr, query string
		code        int
	}{
		{"0 9 * * 0", "exclude_swap_workdays=true", 200},
		{"0 9 * * *", "exclude_holidays=true", 400},
		{"0 9 * * 0", "exclude_holidays=yes", 400},
		{"0 9 * * 0", "exclude_holidays=false", 200},
	} {
		r := cronPreviewRequestWithCalendar(tc.expr, "Asia/Shanghai", "none")
		r.URL.RawQuery += "&" + tc.query
		w := httptest.NewRecorder()
		(&Handler{}).CronPreview(w, r)
		if w.Code != tc.code {
			t.Fatalf("%s: %d %s", tc.query, w.Code, w.Body.String())
		}
		if tc.code == http.StatusOK && tc.query == "exclude_swap_workdays=true" {
			var got struct{ Calendar struct{ Kind string } }
			json.Unmarshal(w.Body.Bytes(), &got)
			if got.Calendar.Kind != "weekly" {
				t.Fatal(w.Body.String())
			}
		}
	}
}
