package handler

// Configurable direct squad handoff guards (workspace settings and squad
// overrides).

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// setWorkspaceHandoffLimits writes the shared test workspace's guard settings
// and restores the previous settings when the test ends.
func setWorkspaceHandoffLimits(t *testing.T, settings string) {
	t.Helper()
	var prev []byte
	dbfx.QueryRow(t, `SELECT settings FROM workspace WHERE id = $1`, testWorkspaceID).Scan(&prev)
	dbfx.Exec(t, `UPDATE workspace SET settings = COALESCE(settings, '{}'::jsonb) || $2::jsonb WHERE id = $1`, testWorkspaceID, settings)
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `UPDATE workspace SET settings = $2 WHERE id = $1`, testWorkspaceID, prev)
	})
}

func putSquad(t *testing.T, squadID string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	testHandler.UpdateSquad(w, squadScopeReq("", http.MethodPut, "/api/squads/"+squadID, body, map[string]string{"id": squadID}))
	return w
}

func TestUpdateSquadHandoffLimits(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
	decode := func(t *testing.T, w *httptest.ResponseRecorder) SquadResponse {
		t.Helper()
		var resp SquadResponse
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &resp) != nil {
			t.Fatalf("update: %d %s", w.Code, w.Body.String())
		}
		return resp
	}
	resp := decode(t, putSquad(t, f.squadID, map[string]any{"handoff_round_limit": 5, "handoff_daily_limit": 1000}))
	if resp.HandoffRoundLimit == nil || *resp.HandoffRoundLimit != 5 || resp.HandoffDailyLimit == nil || *resp.HandoffDailyLimit != 1000 {
		t.Fatalf("set: %+v", resp)
	}
	resp = decode(t, putSquad(t, f.squadID, map[string]any{"description": "kept"}))
	if resp.HandoffRoundLimit == nil || *resp.HandoffRoundLimit != 5 {
		t.Fatalf("a write without the limits must keep them: %+v", resp)
	}
	resp = decode(t, putSquad(t, f.squadID, map[string]any{"handoff_round_limit": nil}))
	if resp.HandoffRoundLimit != nil || resp.HandoffDailyLimit == nil || *resp.HandoffDailyLimit != 1000 {
		t.Fatalf("null must clear only that limit: %+v", resp)
	}
	for _, bad := range []any{0, -1, 2.5, "5", true} {
		if w := putSquad(t, f.squadID, map[string]any{"handoff_daily_limit": bad}); w.Code != http.StatusBadRequest {
			t.Fatalf("handoff_daily_limit=%v: got %d", bad, w.Code)
		}
	}
}

// The full settings write of older clients (a snapshot of every setting)
// neither sets nor clears the limits; a workspace update can still carry them
// in squad_handoff_limits, saved together with its other fields.
func TestUpdateWorkspaceSquadHandoffLimits(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized (no DB?)")
	}
	wsID := dbfx.Insert(t, "workspace", testutil.Cols{
		"name": "Handoff limits", "slug": "handoff-limits-ws", "description": "", "issue_prefix": "HLW",
		"settings": `{"pr_merge_status":"done"}`,
	})
	dbfx.Exec(t, `INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`, wsID, testUserID)
	patch := func(body map[string]any) (int, WorkspaceResponse) {
		w := httptest.NewRecorder()
		testHandler.UpdateWorkspace(w, withURLParam(newRequest("PATCH", "/api/workspaces/"+wsID, body), "id", wsID))
		var resp WorkspaceResponse
		_ = json.Unmarshal(w.Body.Bytes(), &resp)
		return w.Code, resp
	}
	patchLimits := func(body map[string]any) int {
		w := httptest.NewRecorder()
		testHandler.UpdateWorkspaceSquadHandoffLimits(w, withURLParam(newRequest("PATCH", "/api/workspaces/"+wsID+"/squad-handoff-limits", body), "id", wsID))
		return w.Code
	}
	stored := func() (string, map[string]any) {
		var name string
		var raw []byte
		dbfx.QueryRow(t, `SELECT name, settings FROM workspace WHERE id = $1`, wsID).Scan(&name, &raw)
		var s map[string]any
		_ = json.Unmarshal(raw, &s)
		return name, s
	}

	if code := patchLimits(map[string]any{"daily_limit": 45}); code != http.StatusOK {
		t.Fatalf("set daily: %d", code)
	}
	// A settings page loaded before the limit was set saves its snapshot.
	if code, _ := patch(map[string]any{"settings": map[string]any{"pr_merge_status": "none"}}); code != http.StatusOK {
		t.Fatalf("snapshot write: %d", code)
	}
	if _, s := stored(); s["squad_handoff_daily_limit"] != float64(45) || s["pr_merge_status"] != "none" {
		t.Fatalf("a snapshot without the limit must keep it and save the rest: %v", s)
	}
	// A snapshot holding other (even invalid) values changes nothing either.
	if code, _ := patch(map[string]any{"settings": map[string]any{"squad_handoff_daily_limit": 10, "squad_handoff_round_limit": 0}}); code != http.StatusOK {
		t.Fatalf("stale snapshot write: %d", code)
	}
	if _, s := stored(); s["squad_handoff_daily_limit"] != float64(45) || s["squad_handoff_round_limit"] != nil {
		t.Fatalf("a snapshot must not set the limits: %v", s)
	}

	// One request saves the regular fields and the limits together.
	code, resp := patch(map[string]any{"name": "Renamed", "squad_handoff_limits": map[string]any{"round_limit": 7, "daily_limit": nil}})
	if name, s := stored(); code != http.StatusOK || name != "Renamed" || s["squad_handoff_round_limit"] != float64(7) || s["squad_handoff_daily_limit"] != nil ||
		resp.Settings == nil {
		t.Fatalf("combined update: %d name=%q settings=%v", code, name, s)
	}
	// An invalid limit rejects the whole request.
	for _, bad := range []any{map[string]any{"round_limit": 0}, map[string]any{"daily_limit": "10"}, map[string]any{},
		7, "7", []any{7}, true, nil} {
		if code, _ := patch(map[string]any{"name": "Not saved", "squad_handoff_limits": bad}); code != http.StatusBadRequest {
			t.Fatalf("squad_handoff_limits=%v: got %d", bad, code)
		}
	}
	// A body with trailing data after the first object is rejected too.
	w := httptest.NewRecorder()
	raw := `{"name":"Not saved","squad_handoff_limits":0}{"name":"Other"}`
	req := withURLParam(httptest.NewRequest("PATCH", "/api/workspaces/"+wsID, strings.NewReader(raw)), "id", wsID)
	req.Header = newRequest("PATCH", "/api/workspaces/"+wsID, nil).Header
	testHandler.UpdateWorkspace(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("trailing JSON: got %d", w.Code)
	}
	if name, _ := stored(); name != "Renamed" {
		t.Fatalf("a rejected request must save nothing: name=%q", name)
	}

	// Settings that are not a JSON object cannot take the limits without
	// losing what is stored: every path rejects with 409 and changes nothing.
	rawSettings := func() string {
		var raw string
		dbfx.QueryRow(t, `SELECT settings::text FROM workspace WHERE id = $1`, wsID).Scan(&raw)
		return raw
	}
	// A full settings write of a non-object would drop the stored limits.
	before := rawSettings()
	if code, _ := patch(map[string]any{"name": "Not saved", "settings": 5}); code != http.StatusConflict {
		t.Fatalf("scalar settings over stored limits: got %d", code)
	}
	if name, _ := stored(); name != "Renamed" || rawSettings() != before {
		t.Fatalf("a rejected settings write must change nothing: name=%q settings=%s", name, rawSettings())
	}
	// Settings already stored as an array (accepted by the settings write
	// before any limit existed) stay as they are.
	dbfx.Exec(t, `UPDATE workspace SET settings = '[{"kept": true}]'::jsonb WHERE id = $1`, wsID)
	if code := patchLimits(map[string]any{"daily_limit": 9}); code != http.StatusConflict {
		t.Fatalf("limits over array settings: got %d", code)
	}
	if code, _ := patch(map[string]any{"name": "Not saved", "squad_handoff_limits": map[string]any{"round_limit": 4}}); code != http.StatusConflict {
		t.Fatalf("combined update over array settings: got %d", code)
	}
	if name, _ := stored(); name != "Renamed" || rawSettings() != `[{"kept": true}]` {
		t.Fatalf("array settings must be kept and the combined update rolled back: name=%q settings=%s", name, rawSettings())
	}
	// JSON null settings are empty and take the limits.
	dbfx.Exec(t, `UPDATE workspace SET settings = 'null'::jsonb WHERE id = $1`, wsID)
	if code := patchLimits(map[string]any{"daily_limit": 9}); code != http.StatusOK {
		t.Fatalf("limits over null settings: got %d", code)
	}
	if _, s := stored(); s["squad_handoff_daily_limit"] != float64(9) {
		t.Fatalf("limits over null settings: %v", s)
	}
}

// The real full settings write interleaved with the limits endpoint: a
// snapshot saved while the limits change never loses them.
func TestWorkspaceSnapshotWriteInterleavedWithHandoffLimits(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized (no DB?)")
	}
	wsID := dbfx.Insert(t, "workspace", testutil.Cols{
		"name": "Handoff limits race", "slug": "handoff-limits-race", "description": "", "issue_prefix": "HLR",
	})
	dbfx.Exec(t, `INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`, wsID, testUserID)
	for i := 0; i < 10; i++ {
		var wg sync.WaitGroup
		codes := make([]int, 2)
		wg.Add(2)
		go func() {
			defer wg.Done()
			w := httptest.NewRecorder()
			testHandler.UpdateWorkspaceSquadHandoffLimits(w, withURLParam(newRequest("PATCH", "/api/workspaces/"+wsID+"/squad-handoff-limits",
				map[string]any{"daily_limit": 50 + i}), "id", wsID))
			codes[0] = w.Code
		}()
		go func() {
			defer wg.Done()
			// A settings page loaded before any limit was set.
			w := httptest.NewRecorder()
			testHandler.UpdateWorkspace(w, withURLParam(newRequest("PATCH", "/api/workspaces/"+wsID,
				map[string]any{"settings": map[string]any{"github_pr_sidebar_enabled": i}}), "id", wsID))
			codes[1] = w.Code
		}()
		wg.Wait()
		var raw []byte
		dbfx.QueryRow(t, `SELECT settings FROM workspace WHERE id = $1`, wsID).Scan(&raw)
		var s map[string]any
		_ = json.Unmarshal(raw, &s)
		if codes[0] != http.StatusOK || codes[1] != http.StatusOK || s["squad_handoff_daily_limit"] != float64(50+i) || s["github_pr_sidebar_enabled"] != float64(i) {
			t.Fatalf("iteration %d: codes=%v settings=%v", i, codes, s)
		}
	}
}

func TestDirectSquadHandoffConfiguredLimits(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	t.Run("a squad daily limit applies and is recorded", func(t *testing.T) {
		f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
		putSquad(t, f.squadID, map[string]any{"handoff_daily_limit": 2})
		other := dbfx.Agent(t, "Handoff Third", f.runtimeB)
		dbfx.SquadMember(t, f.squadID, "agent", other)
		f.seedMemberHandoff(t, other, f.memberB)
		f.seedMemberHandoff(t, f.memberB, other)
		f.postAsMemberA(t, handoffMention("agent", "Reviewer", f.memberB)+" please review")
		if f.queuedTasks(t, f.memberB) != 0 || f.queuedTasks(t, f.leaderID) != 1 {
			t.Fatal("the squad's daily limit of 2 must redirect the third handoff")
		}
		if got := f.handoffs(t); got[0]["reason"] != "daily_limit" || got[0]["limit"] != "2" {
			t.Fatalf("handoff records = %+v", got[0])
		}
	})

	t.Run("a workspace round limit applies to squads without an override", func(t *testing.T) {
		setWorkspaceHandoffLimits(t, `{"squad_handoff_round_limit":1}`)
		f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
		f.seedMemberHandoff(t, f.memberA, f.memberB)
		f.seedMemberHandoff(t, f.memberB, f.memberA)
		f.postAsMemberA(t, handoffMention("agent", "Reviewer", f.memberB)+" fixed, please re-review")
		if f.queuedTasks(t, f.memberB) != 0 || f.queuedTasks(t, f.leaderID) != 1 {
			t.Fatal("the workspace round limit of 1 must redirect a second round")
		}
		if got := f.handoffs(t); got[0]["reason"] != "round_limit" || got[0]["limit"] != "1" {
			t.Fatalf("handoff records = %+v", got[0])
		}
	})

	t.Run("a squad override beats the workspace setting", func(t *testing.T) {
		setWorkspaceHandoffLimits(t, `{"squad_handoff_round_limit":1}`)
		f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
		putSquad(t, f.squadID, map[string]any{"handoff_round_limit": 4})
		f.seedMemberHandoff(t, f.memberA, f.memberB)
		f.seedMemberHandoff(t, f.memberB, f.memberA)
		f.postAsMemberA(t, handoffMention("agent", "Reviewer", f.memberB)+" fixed, please re-review")
		if f.queuedTasks(t, f.memberB) != 1 || f.queuedTasks(t, f.leaderID) != 0 {
			t.Fatal("the squad's round limit of 4 must let a second round through")
		}
	})

	t.Run("briefs state the configured limits", func(t *testing.T) {
		setWorkspaceHandoffLimits(t, `{"squad_handoff_daily_limit":77}`)
		f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
		putSquad(t, f.squadID, map[string]any{"handoff_round_limit": 9})
		w := httptest.NewRecorder()
		testHandler.ListSquadBriefs(w, squadScopeReq("", http.MethodGet, "/api/squads/"+f.squadID+"/briefs", nil, map[string]string{"id": f.squadID}))
		var resp SquadBriefsResponse
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &resp) != nil || len(resp.Briefs) == 0 {
			t.Fatalf("list briefs: %d %s", w.Code, w.Body.String())
		}
		for _, b := range resp.Briefs {
			if b.IsLeader {
				if !strings.Contains(b.Brief, "more than 9 rounds") || !strings.Contains(b.Brief, "exceeds 77 member handoffs") {
					t.Fatalf("leader brief does not state the configured limits:\n%s", b.Brief)
				}
			} else if !strings.Contains(b.Brief, "at most 9 rounds") || !strings.Contains(b.Brief, "at most 77 member handoffs") {
				t.Fatalf("member brief does not state the configured limits:\n%s", b.Brief)
			}
		}
	})
}

// A configured round limit larger than the first history page still holds:
// the streak is followed across pages.
func TestDirectSquadHandoffRoundLimitBeyondFirstHistoryPage(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	for _, tc := range []struct {
		limit    int
		redirect bool
	}{{limit: 30, redirect: true}, {limit: 31, redirect: false}} {
		t.Run(fmt.Sprintf("limit %d", tc.limit), func(t *testing.T) {
			f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
			putSquad(t, f.squadID, map[string]any{"handoff_round_limit": tc.limit, "handoff_daily_limit": 1000})
			for i := 0; i < 30; i++ { // 60 records, past the 50-row first page
				f.seedMemberHandoff(t, f.memberA, f.memberB)
				f.seedMemberHandoff(t, f.memberB, f.memberA)
			}
			f.postAsMemberA(t, handoffMention("agent", "Reviewer", f.memberB)+" round 31")
			gotLeader, gotMember := f.queuedTasks(t, f.leaderID), f.queuedTasks(t, f.memberB)
			if tc.redirect && (gotLeader != 1 || gotMember != 0) {
				t.Fatalf("round 31 over a limit of 30 must go to the leader: leader=%d member=%d", gotLeader, gotMember)
			}
			if !tc.redirect && (gotLeader != 0 || gotMember != 1) {
				t.Fatalf("round 31 within a limit of 31 must reach the member: leader=%d member=%d", gotLeader, gotMember)
			}
		})
	}
}

// Two people each changing one squad limit at the same time keep both.
func TestUpdateSquadHandoffLimitsConcurrentPartialUpdates(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
	for i := 0; i < 10; i++ {
		var wg sync.WaitGroup
		codes := make([]int, 2)
		for j, body := range []map[string]any{{"handoff_round_limit": 5 + i}, {"handoff_daily_limit": 100 + i}} {
			wg.Add(1)
			go func(j int, body map[string]any) {
				defer wg.Done()
				codes[j] = putSquad(t, f.squadID, body).Code
			}(j, body)
		}
		wg.Wait()
		var round, daily int
		dbfx.QueryRow(t, `SELECT handoff_round_limit, handoff_daily_limit FROM squad WHERE id = $1`, f.squadID).Scan(&round, &daily)
		if codes[0] != http.StatusOK || codes[1] != http.StatusOK || round != 5+i || daily != 100+i {
			t.Fatalf("iteration %d: codes=%v round=%d daily=%d", i, codes, round, daily)
		}
	}
}

// The workspace limits endpoint changes only its keys, atomically: saving both
// limits and an unrelated setting at the same time keeps all three.
func TestUpdateWorkspaceSquadHandoffLimitsMergesConcurrentEdits(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized (no DB?)")
	}
	wsID := dbfx.Insert(t, "workspace", testutil.Cols{
		"name": "Handoff limits merge", "slug": "handoff-limits-merge", "description": "", "issue_prefix": "HLM",
		"settings": `{"pr_merge_status":"done"}`,
	})
	dbfx.Exec(t, `INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`, wsID, testUserID)
	patchLimits := func(body map[string]any) int {
		w := httptest.NewRecorder()
		testHandler.UpdateWorkspaceSquadHandoffLimits(w, withURLParam(newRequest("PATCH", "/api/workspaces/"+wsID+"/squad-handoff-limits", body), "id", wsID))
		return w.Code
	}
	for i := 0; i < 10; i++ {
		var wg sync.WaitGroup
		codes := make([]int, 3)
		wg.Add(3)
		go func() { defer wg.Done(); codes[0] = patchLimits(map[string]any{"round_limit": 4 + i}) }()
		go func() { defer wg.Done(); codes[1] = patchLimits(map[string]any{"daily_limit": 50 + i}) }()
		go func() {
			defer wg.Done()
			// An unrelated setting changed by another writer at the same time.
			_, err := testPool.Exec(context.Background(), `UPDATE workspace SET settings = settings || jsonb_build_object('github_pr_sidebar_enabled', $2::int) WHERE id = $1`, wsID, i)
			if err == nil {
				codes[2] = http.StatusOK
			}
		}()
		wg.Wait()
		var raw []byte
		dbfx.QueryRow(t, `SELECT settings FROM workspace WHERE id = $1`, wsID).Scan(&raw)
		var s map[string]any
		_ = json.Unmarshal(raw, &s)
		if codes[0] != http.StatusOK || codes[1] != http.StatusOK || codes[2] != http.StatusOK ||
			s["squad_handoff_round_limit"] != float64(4+i) || s["squad_handoff_daily_limit"] != float64(50+i) ||
			s["github_pr_sidebar_enabled"] != float64(i) || s["pr_merge_status"] != "done" {
			t.Fatalf("iteration %d: codes=%v settings=%v", i, codes, s)
		}
	}
	if code := patchLimits(map[string]any{"round_limit": nil}); code != http.StatusOK {
		t.Fatalf("clear: %d", code)
	}
	var raw []byte
	dbfx.QueryRow(t, `SELECT settings FROM workspace WHERE id = $1`, wsID).Scan(&raw)
	var s map[string]any
	_ = json.Unmarshal(raw, &s)
	if _, ok := s["squad_handoff_round_limit"]; ok || s["squad_handoff_daily_limit"] == nil {
		t.Fatalf("null must remove only that key: %v", s)
	}
	for _, bad := range []map[string]any{{}, {"daily_limit": 0}, {"round_limit": 1.5}, {"round_limit": "3"}} {
		if code := patchLimits(bad); code != http.StatusBadRequest {
			t.Fatalf("%v: got %d", bad, code)
		}
	}
}
