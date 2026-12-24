package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// TestQuietHoursConfigChangesRefreshNextRunWithoutFakingLastFiredAt verifies
// that changing workspace default quiet hours or per-autopilot quiet hours
// (override and reset to inherit) immediately updates next_run_at in both list
// and detail responses without touching last_fired_at on never-fired or
// previously fired triggers.
func TestQuietHoursConfigChangesRefreshNextRunWithoutFakingLastFiredAt(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatalf("load tz: %v", err)
	}

	// Preserve and restore workspace settings around this test.
	var prevSettings []byte
	if err := testPool.QueryRow(ctx, `SELECT settings FROM workspace WHERE id = $1`, testWorkspaceID).Scan(&prevSettings); err != nil {
		t.Fatalf("read workspace settings: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `UPDATE workspace SET settings = $2 WHERE id = $1`, testWorkspaceID, prevSettings)
	})
	if _, err := testPool.Exec(ctx, `UPDATE workspace SET settings = '{}'::jsonb WHERE id = $1`, testWorkspaceID); err != nil {
		t.Fatalf("reset workspace settings: %v", err)
	}

	agentID := createHandlerTestAgent(t, "QuietHoursRefreshAgent", []byte("[]"))

	createAutopilot := func(body map[string]any) AutopilotResponse {
		t.Helper()
		req := withChatTestWorkspaceCtx(t, newRequest(http.MethodPost, "/api/autopilots", body))
		w := httptest.NewRecorder()
		testHandler.CreateAutopilot(w, req)
		if w.Code != http.StatusCreated {
			t.Fatalf("CreateAutopilot status = %d: %s", w.Code, w.Body.String())
		}
		var out AutopilotResponse
		if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
			t.Fatalf("decode autopilot: %v", err)
		}
		return out
	}

	createTrigger := func(autopilotID string, body map[string]any) AutopilotTriggerResponse {
		t.Helper()
		req := withURLParam(newRequest(http.MethodPost, "/api/autopilots/"+autopilotID+"/triggers", body), "id", autopilotID)
		req = withChatTestWorkspaceCtx(t, req)
		w := httptest.NewRecorder()
		testHandler.CreateAutopilotTrigger(w, req)
		if w.Code != http.StatusCreated {
			t.Fatalf("CreateAutopilotTrigger status = %d: %s", w.Code, w.Body.String())
		}
		var out AutopilotTriggerResponse
		if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
			t.Fatalf("decode trigger: %v", err)
		}
		return out
	}

	// 1. Create an autopilot (inheriting workspace default: quiet_hours = NULL)
	//    and a daily 02:00 Asia/Shanghai schedule trigger.
	ap := createAutopilot(map[string]any{
		"title":          "Nightly 2am routine",
		"assignee_type":  "agent",
		"assignee_id":    agentID,
		"execution_mode": "run_only",
	})
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM autopilot_trigger WHERE autopilot_id = $1`, ap.ID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM autopilot WHERE id = $1`, ap.ID)
	})

	trig := createTrigger(ap.ID, map[string]any{
		"kind":            "schedule",
		"cron_expression": "0 2 * * *",
		"timezone":        "Asia/Shanghai",
	})
	if trig.NextRunAt == nil {
		t.Fatalf("expected non-nil initial next_run_at")
	}
	if trig.LastFiredAt != nil {
		t.Fatalf("new trigger must have nil last_fired_at, got %v", *trig.LastFiredAt)
	}

	// Also create a second autopilot with an already-fired historical trigger to
	// verify its real last_fired_at is strictly preserved across all edits.
	apFired := createAutopilot(map[string]any{
		"title":          "Already fired nightly routine",
		"assignee_type":  "agent",
		"assignee_id":    agentID,
		"execution_mode": "run_only",
	})
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM autopilot_trigger WHERE autopilot_id = $1`, apFired.ID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM autopilot WHERE id = $1`, apFired.ID)
	})
	trigFired := createTrigger(apFired.ID, map[string]any{
		"kind":            "schedule",
		"cron_expression": "0 2 * * *",
		"timezone":        "Asia/Shanghai",
	})
	historicFired := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if _, err := testPool.Exec(ctx, `UPDATE autopilot_trigger SET last_fired_at = $2 WHERE id = $1`, trigFired.ID, historicFired); err != nil {
		t.Fatalf("seed historic last_fired_at: %v", err)
	}

	readDetailTrigger := func(autopilotID string) AutopilotTriggerResponse {
		t.Helper()
		req := withURLParam(newRequest(http.MethodGet, "/api/autopilots/"+autopilotID, nil), "id", autopilotID)
		req = withChatTestWorkspaceCtx(t, req)
		w := httptest.NewRecorder()
		testHandler.GetAutopilot(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("GetAutopilot status = %d: %s", w.Code, w.Body.String())
		}
		var detail struct {
			Triggers []AutopilotTriggerResponse `json:"triggers"`
		}
		if err := json.NewDecoder(w.Body).Decode(&detail); err != nil {
			t.Fatalf("decode detail: %v", err)
		}
		if len(detail.Triggers) != 1 {
			t.Fatalf("expected 1 trigger, got %d", len(detail.Triggers))
		}
		return detail.Triggers[0]
	}

	readListNextRun := func(autopilotID string) *string {
		t.Helper()
		req := withChatTestWorkspaceCtx(t, newRequest(http.MethodGet, "/api/autopilots", nil))
		w := httptest.NewRecorder()
		testHandler.ListAutopilots(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("ListAutopilots status = %d: %s", w.Code, w.Body.String())
		}
		var list struct {
			Autopilots []AutopilotResponse `json:"autopilots"`
		}
		if err := json.NewDecoder(w.Body).Decode(&list); err != nil {
			t.Fatalf("decode list: %v", err)
		}
		for _, item := range list.Autopilots {
			if item.ID == autopilotID {
				return item.NextRunAt
			}
		}
		t.Fatalf("autopilot %s not found in list", autopilotID)
		return nil
	}

	assertClock := func(label string, raw *string, wantHour, wantMin int) {
		t.Helper()
		if raw == nil {
			t.Fatalf("%s: next_run_at is nil", label)
		}
		parsed, err := time.Parse(time.RFC3339, *raw)
		if err != nil {
			t.Fatalf("%s: parse %q: %v", label, *raw, err)
		}
		inLoc := parsed.In(loc)
		if inLoc.Hour() != wantHour || inLoc.Minute() != wantMin {
			t.Fatalf("%s: next_run_at = %s (in Asia/Shanghai), want %02d:%02d", label, inLoc.Format(time.RFC3339), wantHour, wantMin)
		}
	}

	assertLastFiredUnchanged := func(label string) {
		t.Helper()
		fresh := readDetailTrigger(ap.ID)
		if fresh.LastFiredAt != nil {
			t.Fatalf("%s: never-fired trigger got fake last_fired_at = %s", label, *fresh.LastFiredAt)
		}
		fired := readDetailTrigger(apFired.ID)
		if fired.LastFiredAt == nil {
			t.Fatalf("%s: historic last_fired_at was cleared", label)
		}
		gotFired, err := time.Parse(time.RFC3339, *fired.LastFiredAt)
		if err != nil || !gotFired.Equal(historicFired) {
			t.Fatalf("%s: historic last_fired_at = %v, want %v", label, fired.LastFiredAt, historicFired)
		}
	}

	// Initially (no quiet hours): both detail and list show 02:00 CST.
	assertClock("initial detail", readDetailTrigger(ap.ID).NextRunAt, 2, 0)
	assertClock("initial list", readListNextRun(ap.ID), 2, 0)
	assertLastFiredUnchanged("initial")

	// 2. Update workspace default quiet hours to 23:00-08:00 Asia/Shanghai via UpdateWorkspace.
	updateWS := func(settings map[string]any) {
		t.Helper()
		req := withURLParam(newRequest(http.MethodPatch, "/api/workspaces/"+testWorkspaceID, map[string]any{
			"settings": settings,
		}), "id", testWorkspaceID)
		req = withChatTestWorkspaceCtx(t, req)
		w := httptest.NewRecorder()
		testHandler.UpdateWorkspace(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("UpdateWorkspace status = %d: %s", w.Code, w.Body.String())
		}
	}
	updateWS(map[string]any{
		service.WorkspaceSettingAutomationQuietHours: map[string]any{
			"enabled":  true,
			"start":    "23:00",
			"end":      "08:00",
			"timezone": "Asia/Shanghai",
		},
	})
	assertClock("after workspace quiet hours detail", readDetailTrigger(ap.ID).NextRunAt, 8, 0)
	assertClock("after workspace quiet hours list", readListNextRun(ap.ID), 8, 0)
	assertClock("after workspace quiet hours (historic trigger)", readDetailTrigger(apFired.ID).NextRunAt, 8, 0)
	assertLastFiredUnchanged("after workspace quiet hours")

	// 3. Override single autopilot to explicit 24/7 (enabled=false): next_run_at returns to 02:00 CST.
	patchAutopilot := func(autopilotID string, body map[string]any) {
		t.Helper()
		req := withURLParam(newRequest(http.MethodPatch, "/api/autopilots/"+autopilotID, body), "id", autopilotID)
		req = withChatTestWorkspaceCtx(t, req)
		w := httptest.NewRecorder()
		testHandler.UpdateAutopilot(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("UpdateAutopilot status = %d: %s", w.Code, w.Body.String())
		}
	}
	patchAutopilot(ap.ID, map[string]any{
		"quiet_hours": map[string]any{
			"enabled":  false,
			"start":    "23:00",
			"end":      "08:00",
			"timezone": "Asia/Shanghai",
		},
	})
	assertClock("after single 24/7 override detail", readDetailTrigger(ap.ID).NextRunAt, 2, 0)
	assertClock("after single 24/7 override list", readListNextRun(ap.ID), 2, 0)
	assertLastFiredUnchanged("after single 24/7 override")

	// 4. Reset single autopilot to inherit workspace default (quiet_hours: null): next_run_at returns to 08:00 CST.
	patchAutopilot(ap.ID, map[string]any{
		"quiet_hours": nil,
	})
	assertClock("after reset to inherit detail", readDetailTrigger(ap.ID).NextRunAt, 8, 0)
	assertClock("after reset to inherit list", readListNextRun(ap.ID), 8, 0)
	assertLastFiredUnchanged("after reset to inherit")
}

// Settings are saved as a whole, so most saves carry quiet hours that did not
// change; those must not touch any trigger. A real change reaches every schedule
// that inherits the workspace default and nothing else.
func TestWorkspaceSettingsRefreshNextRunOnlyWhenQuietHoursChange(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	var prevSettings []byte
	dbfx.QueryRow(t, `SELECT settings FROM workspace WHERE id = $1`, testWorkspaceID).Scan(&prevSettings)
	dbfx.Cleanup(t, `UPDATE workspace SET settings = $2 WHERE id = $1`, testWorkspaceID, prevSettings)
	dbfx.Exec(t, `UPDATE workspace SET settings = '{}'::jsonb WHERE id = $1`, testWorkspaceID)

	agentID := createHandlerTestAgent(t, "QuietHoursChangeAgent", []byte("[]"))
	otherWorkspaceID := dbfx.Insert(t, "workspace", testutil.Cols{
		"name": "Quiet hours neighbour", "slug": "quiet-hours-neighbour", "description": "", "issue_prefix": "QHN",
	})

	// No schedule below can produce this time, so a trigger that still holds it
	// was not refreshed.
	untouched := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
	firedAt := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	autopilot := func(workspaceID, status string, quietHours any) string {
		return dbfx.Insert(t, "autopilot", testutil.Cols{
			"workspace_id": workspaceID, "title": "Quiet hours change", "assignee_type": "agent", "assignee_id": agentID,
			"status": status, "execution_mode": "run_only", "created_by_type": "member", "created_by_id": testUserID,
			"quiet_hours": quietHours,
		})
	}
	trigger := func(autopilotID, kind string, cron, timezone any) string {
		return dbfx.Insert(t, "autopilot_trigger", testutil.Cols{
			"autopilot_id": autopilotID, "kind": kind, "cron_expression": cron, "timezone": timezone,
			"next_run_at": untouched, "last_fired_at": firedAt,
		})
	}

	const nightly = "0 2 * * *"
	first := autopilot(testWorkspaceID, "active", nil)
	second := autopilot(testWorkspaceID, "paused", nil)
	inheriting := map[string]string{
		"shanghai schedule":              trigger(first, "schedule", nightly, "Asia/Shanghai"),
		"second schedule, same routine":  trigger(first, "schedule", "30 3 * * *", "Asia/Shanghai"),
		"schedule of a second autopilot": trigger(second, "schedule", nightly, "Asia/Shanghai"),
		"schedule without a timezone":    trigger(second, "schedule", "0 18 * * *", nil),
	}
	unrelated := map[string]string{
		"override":          trigger(autopilot(testWorkspaceID, "active", []byte(`{"enabled":false}`)), "schedule", nightly, "Asia/Shanghai"),
		"archived":          trigger(autopilot(testWorkspaceID, "archived", nil), "schedule", nightly, "Asia/Shanghai"),
		"another workspace": trigger(autopilot(otherWorkspaceID, "active", nil), "schedule", nightly, "Asia/Shanghai"),
		"webhook":           trigger(first, "webhook", nil, nil),
		"broken schedule":   trigger(first, "schedule", "not a cron", "Asia/Shanghai"),
	}

	save := func(settings map[string]any) {
		t.Helper()
		req := withURLParam(newRequest(http.MethodPatch, "/api/workspaces/"+testWorkspaceID, map[string]any{"settings": settings}), "id", testWorkspaceID)
		testutil.Call(t, testHandler.UpdateWorkspace, withChatTestWorkspaceCtx(t, req)).Want(http.StatusOK)
	}
	quiet := func(enabled bool, end string) map[string]any {
		return map[string]any{"enabled": enabled, "start": "23:00", "end": end, "timezone": "Asia/Shanghai"}
	}
	assertNextRuns := func(step string, triggers map[string]string, want func(time.Time) bool) {
		t.Helper()
		for name, id := range triggers {
			var next, fired time.Time
			dbfx.QueryRow(t, `SELECT next_run_at, last_fired_at FROM autopilot_trigger WHERE id = $1`, id).Scan(&next, &fired)
			if !want(next) {
				t.Errorf("%s: %s next_run_at = %s", step, name, next.UTC().Format(time.RFC3339))
			}
			if !fired.Equal(firedAt) {
				t.Errorf("%s: %s last_fired_at = %s, want it unchanged", step, name, fired)
			}
		}
	}
	isUntouched := func(next time.Time) bool { return next.Equal(untouched) }
	// Every inheriting schedule falls inside the quiet hours, which end at 08:00
	// or 09:00 in Shanghai: 00:00 or 01:00 UTC.
	endsAtUTC := func(hour int) func(time.Time) bool {
		return func(next time.Time) bool {
			next = next.UTC()
			return next.After(time.Now()) && next.Hour() == hour && next.Minute() == 0
		}
	}

	save(map[string]any{"unrelated_setting": true})
	assertNextRuns("other setting saved", inheriting, isUntouched)
	save(map[string]any{service.WorkspaceSettingAutomationQuietHours: quiet(false, "08:00")})
	assertNextRuns("quiet hours still off", inheriting, isUntouched)

	save(map[string]any{service.WorkspaceSettingAutomationQuietHours: quiet(true, "08:00")})
	assertNextRuns("quiet hours turned on", inheriting, endsAtUTC(0))

	dbfx.Exec(t, `UPDATE autopilot_trigger SET next_run_at = $2 WHERE autopilot_id = ANY($1::uuid[])`, []string{first, second}, untouched)
	save(map[string]any{service.WorkspaceSettingAutomationQuietHours: quiet(true, "08:00"), "unrelated_setting": false})
	assertNextRuns("same quiet hours saved again", inheriting, isUntouched)

	save(map[string]any{service.WorkspaceSettingAutomationQuietHours: quiet(true, "09:00")})
	assertNextRuns("quiet hours end moved", inheriting, endsAtUTC(1))

	save(map[string]any{})
	assertNextRuns("quiet hours removed", map[string]string{"shanghai schedule": inheriting["shanghai schedule"]}, endsAtUTC(18))
	assertNextRuns("after every change", unrelated, isUntouched)
}
