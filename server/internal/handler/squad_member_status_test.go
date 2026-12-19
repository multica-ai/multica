package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestDeriveSquadMemberStatus(t *testing.T) {
	now := time.Date(2026, 5, 18, 12, 0, 0, 0, time.UTC)
	online := pgtype.Text{String: "online", Valid: true}
	offline := pgtype.Text{String: "offline", Valid: true}
	missing := pgtype.Text{}

	tsAgo := func(d time.Duration) pgtype.Timestamptz {
		return pgtype.Timestamptz{Time: now.Add(-d), Valid: true}
	}
	tsNone := pgtype.Timestamptz{}

	cases := []struct {
		name           string
		archived       bool
		runtimeStatus  pgtype.Text
		lastSeen       pgtype.Timestamptz
		hasWorkingTask bool
		want           string
	}{
		{"working wins over offline runtime", false, offline, tsAgo(time.Hour), true, "working"},
		{"working wins over missing runtime", false, missing, tsNone, true, "working"},
		{"online runtime, no task", false, online, tsAgo(2 * time.Second), false, "idle"},
		{"offline runtime, recent heartbeat", false, offline, tsAgo(2 * time.Minute), false, "unstable"},
		{"offline runtime, stale heartbeat", false, offline, tsAgo(2 * time.Hour), false, "offline"},
		{"offline runtime, no heartbeat", false, offline, tsNone, false, "offline"},
		{"no runtime row", false, missing, tsNone, false, "offline"},
		// Archived agents always report archived regardless of any leftover
		// runtime row or task — they should appear in the squad listing
		// but never look like they're still working or merely offline.
		{"archived agent with active task", true, online, tsAgo(time.Second), true, "archived"},
		{"archived agent with online runtime", true, online, tsAgo(time.Second), false, "archived"},
		{"archived agent already offline", true, offline, tsAgo(time.Hour), false, "archived"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := deriveSquadMemberStatus(tc.archived, tc.runtimeStatus, tc.lastSeen, tc.hasWorkingTask, now)
			if got != tc.want {
				t.Fatalf("deriveSquadMemberStatus = %q, want %q", got, tc.want)
			}
		})
	}
}

// The endpoint must use the requesting member's resolved machine, including
// resolution without a saved override; task aggregation remains independent.
func TestListSquadMemberStatusPersonalRuntime(t *testing.T) {
	ctx := context.Background()
	viewer := dbfx.User(t, "Squad viewer", uuid.NewString()+"@example.com")
	other := dbfx.User(t, "Other squad viewer", uuid.NewString()+"@example.com")
	missing := dbfx.User(t, "Viewer without runtime", uuid.NewString()+"@example.com")
	for _, user := range []string{viewer, other, missing} {
		dbfx.Member(t, testWorkspaceID, user, "member")
	}
	seen := time.Now().UTC().Truncate(time.Second)
	online := dbfx.Runtime(t, "Viewer online", testutil.Cols{"owner_id": viewer, "provider": "codex", "last_seen_at": seen})
	offline := dbfx.Runtime(t, "Other offline", testutil.Cols{"owner_id": other, "provider": "codex", "status": "offline", "last_seen_at": seen.Add(-time.Hour)})
	agent := dbfx.Agent(t, "Smart squad member", "", testutil.Cols{"recommended_cli": "codex", "share_runtime": false, "visibility": "workspace"})
	fixed := dbfx.Agent(t, "Fixed squad member", online, testutil.Cols{"share_runtime": true})
	squad := dbfx.Squad(t, "Personal runtime squad", agent)
	dbfx.SquadMember(t, squad, "agent", agent)
	dbfx.SquadMember(t, squad, "agent", fixed)
	dbfx.SquadMember(t, squad, "member", viewer)

	read := func(user, agentID, want string, heartbeat *time.Time) SquadMemberStatusResponse {
		t.Helper()
		var response SquadMemberStatusListResponse
		testutil.Call(t, testHandler.ListSquadMemberStatus, squadScopeReq(user, http.MethodGet,
			"/api/squads/"+squad+"/members/status", nil, map[string]string{"id": squad})).Want(http.StatusOK).JSON(&response)
		for _, member := range response.Members {
			if member.MemberType == "member" && (member.Status != nil || member.LastActiveAt != nil) {
				t.Fatalf("human member acquired runtime state: %+v", member)
			}
			if member.MemberID != agentID {
				continue
			}
			if member.Status == nil || *member.Status != want {
				t.Fatalf("viewer %s member %s status = %v, want %s", user, agentID, member.Status, want)
			}
			if heartbeat != nil {
				if member.LastActiveAt == nil {
					t.Fatal("missing effective runtime heartbeat")
				}
				got, err := time.Parse(time.RFC3339Nano, *member.LastActiveAt)
				if err != nil || !got.Equal(*heartbeat) {
					t.Fatalf("activity = %v, want %v", member.LastActiveAt, heartbeat)
				}
			}
			return member
		}
		t.Fatal("member missing from response")
		return SquadMemberStatusResponse{}
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := testPool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}

	// No override: recommended CLI match, with different viewers isolated.
	read(viewer, agent, "idle", &seen)
	old := seen.Add(-time.Hour)
	read(other, agent, "offline", &old)
	if got := read(missing, agent, "offline", nil); got.LastActiveAt != nil {
		t.Fatalf("missing runtime borrowed another machine's activity: %+v", got)
	}
	read(other, fixed, "idle", &seen)
	// No matching CLI: personal fallback must still find this viewer's machine.
	exec("UPDATE agent SET recommended_cli = 'claude' WHERE id = $1", agent)
	read(viewer, agent, "idle", &seen)
	// Explicit config wins over an online recommended match.
	custom := dbfx.Runtime(t, "Viewer custom offline", testutil.Cols{"owner_id": viewer, "status": "offline", "last_seen_at": old})
	dbfx.InsertNoID(t, "agent_user_runtime_config", testutil.Cols{
		"agent_id": agent, "user_id": viewer, "runtime_id": custom,
	}, "agent_id = $1 AND user_id = $2", agent, viewer)
	read(viewer, agent, "offline", &old)
	read(other, agent, "offline", &old)
	// The waiting task's dispatch time is not this viewer's runtime heartbeat.
	waiter := dbfx.Task(t, agent, testutil.Cols{"runtime_id": offline, "status": "waiting_local_directory", "dispatched_at": seen})
	read(viewer, agent, "offline", &old)
	recent := seen.Add(-time.Minute)
	exec("UPDATE agent_runtime SET last_seen_at = $2 WHERE id = $1", custom, recent)
	read(viewer, agent, "unstable", &recent)
	exec("UPDATE agent_runtime SET status = 'online', last_seen_at = $2 WHERE id = $1", custom, seen)
	read(viewer, agent, "idle", &seen)
	// Switching config follows the new machine and never the previous one.
	exec("UPDATE agent_user_runtime_config SET runtime_id = $3 WHERE agent_id = $1 AND user_id = $2", agent, viewer, online)
	read(viewer, agent, "idle", &seen)
	// A no-issue execution still wins over a missing personal runtime.
	exec("UPDATE agent_task_queue SET status = 'dispatched' WHERE id = $1", waiter)
	read(missing, agent, "working", nil)
	exec("UPDATE agent SET archived_at = now() WHERE id = $1", agent)
	read(missing, agent, "archived", nil)
	exec("UPDATE agent SET archived_at = NULL WHERE id = $1", agent)
	exec("UPDATE agent_task_queue SET status = 'completed' WHERE id = $1", waiter)
	private := newPrivateProjectFixture(t)
	second := dbfx.Issue(t, "Second visible squad issue")
	for _, issue := range []string{private.secretIssue, private.publicIssue, second} {
		dbfx.Task(t, agent, testutil.Cols{"runtime_id": online, "issue_id": issue, "status": "running"})
	}
	visible := read(private.outsider, agent, "working", nil)
	if len(visible.ActiveIssues) != 2 {
		t.Fatalf("outsider active issues = %+v, want two visible issues", visible.ActiveIssues)
	}
	for _, issue := range visible.ActiveIssues {
		if issue.IssueID == private.secretIssue {
			t.Fatal("private issue leaked through squad status")
		}
	}
	if got := read(private.insider, agent, "working", nil); len(got.ActiveIssues) != 3 {
		t.Fatalf("insider active issues = %+v, want all three", got.ActiveIssues)
	}
}

func TestListSquadMemberStatusRetainsWaiterIssueWithoutWorkingStatus(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	ctx := context.Background()
	agentID := createHandlerTestAgent(t, "squad-status-local-directory-waiter", []byte(`{}`))
	squadID := createCommentTriggerPreviewSquad(t, "Squad Status Local Directory Waiter", agentID)
	issueID := createCommentTriggerPreviewIssue(t, "Directory waiter remains visible", "agent", agentID)

	if _, err := testPool.Exec(ctx, `
		INSERT INTO squad_member (squad_id, member_type, member_id)
		VALUES ($1, 'agent', $2)
	`, squadID, agentID); err != nil {
		t.Fatalf("insert squad member: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM squad_member WHERE squad_id = $1 AND member_id = $2`, squadID, agentID)
	})

	var taskID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (agent_id, runtime_id, issue_id, status, priority, dispatched_at)
		VALUES ($1, $2, $3, 'waiting_local_directory', 0, now())
		RETURNING id
	`, agentID, handlerTestRuntimeID(t), issueID).Scan(&taskID); err != nil {
		t.Fatalf("insert local-directory waiter: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE id = $1`, taskID)
	})

	rows, err := testHandler.Queries.ListSquadMemberStatusRows(ctx, db.ListSquadMemberStatusRowsParams{
		SquadID: parseUUID(squadID),
	})
	if err != nil {
		t.Fatalf("ListSquadMemberStatusRows with waiter: %v", err)
	}
	if len(rows) != 1 || !rows[0].TaskID.Valid || rows[0].TaskStatus.String != "waiting_local_directory" {
		t.Fatalf("waiter-only squad member rows = %+v, want the waiting task retained", rows)
	}

	assertSquadMember := func(wantWorking bool) {
		t.Helper()
		w := httptest.NewRecorder()
		testHandler.ListSquadMemberStatus(w, squadScopeReq(
			"",
			http.MethodGet,
			"/api/squads/"+squadID+"/members/status",
			nil,
			map[string]string{"id": squadID},
		))
		if w.Code != http.StatusOK {
			t.Fatalf("ListSquadMemberStatus: got %d: %s", w.Code, w.Body.String())
		}
		var resp SquadMemberStatusListResponse
		if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
			t.Fatalf("decode squad member status: %v", err)
		}
		if len(resp.Members) != 1 {
			t.Fatalf("squad members = %+v, want one member", resp.Members)
		}
		member := resp.Members[0]
		if member.Status == nil {
			t.Fatal("agent member status is nil")
		}
		if gotWorking := *member.Status == "working"; gotWorking != wantWorking {
			t.Fatalf("member status = %q, want working=%t", *member.Status, wantWorking)
		}
		if len(member.ActiveIssues) != 1 || member.ActiveIssues[0].IssueID != issueID {
			t.Fatalf("active issues = %+v, want waiting issue %s", member.ActiveIssues, issueID)
		}
	}
	assertSquadMember(false)

	if _, err := testPool.Exec(ctx, `
		UPDATE agent_task_queue SET status = 'dispatched' WHERE id = $1
	`, taskID); err != nil {
		t.Fatalf("promote waiter to dispatched: %v", err)
	}
	rows, err = testHandler.Queries.ListSquadMemberStatusRows(ctx, db.ListSquadMemberStatusRowsParams{
		SquadID: parseUUID(squadID),
	})
	if err != nil {
		t.Fatalf("ListSquadMemberStatusRows with dispatched task: %v", err)
	}
	if len(rows) != 1 || !rows[0].TaskID.Valid {
		t.Fatalf("dispatched squad member rows = %+v, want one working task row", rows)
	}
	assertSquadMember(true)
}

// A smart-runtime squad member carries no template runtime. Its health
// resolves through the viewer's personal runtime configuration: with the
// configured runtime online the member reads idle, and without any saved
// configuration it degrades to offline instead of guessing.
func TestSquadMemberStatusResolvesSmartRuntimeThroughViewerConfig(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	agentID := createHandlerTestAgent(t, "squad-status-smart-runtime", []byte(`{}`))
	squadID := createCommentTriggerPreviewSquad(t, "Squad Status Smart Runtime", agentID)
	t.Cleanup(func() {
		testPool.Exec(ctx, `DELETE FROM squad WHERE id = $1`, squadID)
		testPool.Exec(ctx, `DELETE FROM squad_member WHERE squad_id = $1`, squadID)
		testPool.Exec(ctx, `DELETE FROM agent_user_runtime_config WHERE agent_id = $1`, agentID)
		testPool.Exec(ctx, `DELETE FROM agent WHERE id = $1`, agentID)
	})

	if _, err := testPool.Exec(ctx, `
		INSERT INTO squad_member (squad_id, member_type, member_id)
		VALUES ($1, 'agent', $2)
	`, squadID, agentID); err != nil {
		t.Fatalf("insert squad member: %v", err)
	}

	// Make the agent smart: no template runtime binding.
	if _, err := testPool.Exec(ctx, `
		UPDATE agent SET share_runtime = true, runtime_id = NULL WHERE id = $1
	`, agentID); err != nil {
		t.Fatalf("make agent smart: %v", err)
	}

	// The viewer saves a personal config pointing at the heartbeating runtime.
	viewerID := parseUUID(testUserID)
	runtimeID := handlerTestRuntimeID(t)
	if _, err := testPool.Exec(ctx, `
		INSERT INTO agent_user_runtime_config
			(agent_id, user_id, runtime_id, model, thinking_level, service_tier, runtime_config, max_concurrent_tasks, created_at, updated_at)
		VALUES ($1, $2, $3, '', '', '', '{}'::jsonb, 1, now(), now())
	`, agentID, viewerID, runtimeID); err != nil {
		t.Fatalf("insert viewer config: %v", err)
	}
	if _, err := testPool.Exec(ctx, `
		UPDATE agent_runtime SET status = 'online', last_seen_at = now() WHERE id = $1
	`, runtimeID); err != nil {
		t.Fatalf("heartbeat runtime: %v", err)
	}

	readStatus := func(viewer string) string {
		t.Helper()
		w := httptest.NewRecorder()
		testHandler.ListSquadMemberStatus(w, squadScopeReq(
			viewer,
			http.MethodGet,
			"/api/squads/"+squadID+"/members/status",
			nil,
			map[string]string{"id": squadID},
		))
		if w.Code != http.StatusOK {
			t.Fatalf("ListSquadMemberStatus (viewer=%q): got %d: %s", viewer, w.Code, w.Body.String())
		}
		var wrapped struct {
			Members []struct {
				MemberID string `json:"member_id"`
				Status   string `json:"status"`
			} `json:"members"`
		}
		if err := json.NewDecoder(w.Body).Decode(&wrapped); err != nil {
			t.Fatalf("decode: %v", err)
		}
		for _, row := range wrapped.Members {
			if row.MemberID == agentID {
				return row.Status
			}
		}
		return "<missing>"
	}

	if got := readStatus(testUserID); got != "idle" {
		t.Errorf("configured viewer status = %q, want idle", got)
	}
	// Without any viewer context the personal-config join misses entirely and
	// the member reads offline (verified by calling the query directly with a
	// NULL viewer above and in the pre-existing derive coverage).
	rows2, err2 := testHandler.Queries.ListSquadMemberStatusRows(ctx, db.ListSquadMemberStatusRowsParams{
		SquadID:      parseUUID(squadID),
		ViewerUserID: pgtype.UUID{},
	})
	if err2 != nil {
		t.Fatalf("NULL viewer query: %v", err2)
	}
	for _, row := range rows2 {
		if row.MemberID.Valid && uuidToString(row.MemberID) == agentID && row.RuntimeStatus.Valid {
			t.Errorf("NULL viewer still resolved a runtime status %q; the smart member must not read the template binding", row.RuntimeStatus.String)
		}
	}
}

// The full resolution chain must cover the recommended-match case: a smart
// agent with a recommended CLI but no persisted personal config still reads
// idle for a viewer whose own matching runtime is online.
func TestSquadMemberStatusResolvesRecommendedMatch(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	agentID := createHandlerTestAgent(t, "squad-status-recommended-match", []byte(`{}`))
	squadID := createCommentTriggerPreviewSquad(t, "Squad Status Recommended Match", agentID)
	t.Cleanup(func() {
		testPool.Exec(ctx, `DELETE FROM squad WHERE id = $1`, squadID)
		testPool.Exec(ctx, `DELETE FROM squad_member WHERE squad_id = $1`, squadID)
		testPool.Exec(ctx, `DELETE FROM agent WHERE id = $1`, agentID)
	})

	if _, err := testPool.Exec(ctx, `
		INSERT INTO squad_member (squad_id, member_type, member_id)
		VALUES ($1, 'agent', $2)
	`, squadID, agentID); err != nil {
		t.Fatalf("insert squad member: %v", err)
	}

	// Smart with a recommended CLI, and no persisted personal config rows.
	if _, err := testPool.Exec(ctx, `
		UPDATE agent SET share_runtime = false, runtime_id = NULL, recommended_cli = 'codex', model = ''
		WHERE id = $1
	`, agentID); err != nil {
		t.Fatalf("make agent smart: %v", err)
	}

	// The viewer owns a matching online Codex runtime.
	viewerID := parseUUID(testUserID)
	var viewerRuntimeID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_runtime (id, workspace_id, owner_id, provider, name, runtime_mode, status, last_seen_at, created_at, updated_at)
		VALUES (gen_random_uuid(), $1, $2, 'codex', 'Codex Local', 'local', 'online', now(), now(), now())
		RETURNING id
	`, testWorkspaceID, viewerID).Scan(&viewerRuntimeID); err != nil {
		t.Fatalf("insert viewer runtime: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(ctx, `DELETE FROM agent_runtime WHERE id = $1`, viewerRuntimeID)
	})

	agent, err := testHandler.Queries.GetAgent(ctx, parseUUID(agentID))
	if err != nil {
		t.Fatalf("GetAgent: %v", err)
	}
	userRuntimes, _ := testHandler.Queries.ListAgentRuntimesByOwner(ctx, db.ListAgentRuntimesByOwnerParams{
		WorkspaceID: parseUUID(testWorkspaceID),
		OwnerID:     viewerID,
	})
	t.Logf("DBG userRuntimes=%d", len(userRuntimes))
	effective, err := service.ResolveEffectiveRuntimeConfig(ctx, testHandler.Queries, agent, viewerID)
	if err != nil {
		t.Fatalf("ResolveEffectiveRuntimeConfig: %v", err)
	}
	if !effective.RuntimeID.Valid {
		t.Logf("DBG userRuntimes detail:")
		for _, rt := range userRuntimes {
			t.Logf("  provider=%s status=%v last=%v mode=%v", rt.Provider, rt.Status, rt.LastSeenAt, rt.RuntimeMode)
		}
		t.Fatalf("resolution status = %q (%s); want a runtime id", effective.ResolutionStatus, effective.ResolutionMessage)
	}

	w := httptest.NewRecorder()
	testHandler.ListSquadMemberStatus(w, squadScopeReq(
		testUserID,
		http.MethodGet,
		"/api/squads/"+squadID+"/members/status",
		nil,
		map[string]string{"id": squadID},
	))
	if w.Code != http.StatusOK {
		t.Fatalf("ListSquadMemberStatus: got %d: %s", w.Code, w.Body.String())
	}
	var wrapped struct {
		Members []struct {
			MemberID string `json:"member_id"`
			Status   string `json:"status"`
		} `json:"members"`
	}
	if err := json.NewDecoder(w.Body).Decode(&wrapped); err != nil {
		t.Fatalf("decode: %v", err)
	}
	for _, row := range wrapped.Members {
		if row.MemberID == agentID && row.Status != "idle" {
			t.Fatalf("recommended-match member status = %q, want idle", row.Status)
		}
	}
}
