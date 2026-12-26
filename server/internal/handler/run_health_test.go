package handler

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/testutil"
)

const healthQuery = "view=timeline&active=true&health=true"

func TestIssueRunHealth(t *testing.T) {
	f := newFamilyFixture(t)
	id := f.task(t, f.parentID, "running")
	dbfx.Exec(t, `INSERT INTO task_message (task_id, seq, type, tool, call_id, output)
    SELECT $1, n, 'tool_result', 'secret-tool', 'secret-call-'||n, 'secret-output'
    FROM generate_series(1,5) n`, id)
	got := runsResponse(t, f.parentID, healthQuery).Want(http.StatusOK).Body.String()
	if !strings.Contains(got, `"repeated_output"`) || strings.Contains(got, "secret-") {
		t.Fatalf("want a repeated output signal without tool details, got %s", got)
	}
}

func TestIssueRunHealthUnavailable(t *testing.T) {
	f := newFamilyFixture(t)
	id := f.task(t, f.parentID, "running")
	h := handlerOn(failQueryDBTX{DBTX: testPool, failOn: "ListRunHealthEvents", err: fmt.Errorf("unavailable")})
	req := withURLParam(newRequest(http.MethodGet, "/api/issues/"+f.parentID+"/task-runs?"+healthQuery, nil), "id", f.parentID)
	var rows []AgentTaskResponse
	testutil.Call(t, h.ListTasksByIssue, req).Want(http.StatusOK).JSON(&rows)
	if len(rows) != 1 || rows[0].ID != id || rows[0].Health != nil {
		t.Fatalf("list lost or diagnostics invented: %+v", rows)
	}
}

func TestIssueRunHealthAudienceAndScope(t *testing.T) {
	f := newFamilyFixture(t)
	id := f.task(t, f.childA, "running")
	done := f.task(t, f.childA, "completed")
	queued := f.task(t, f.childA, "queued")
	other := f.task(t, f.unrelated, "running")
	purged := f.task(t, f.childB, "running")
	dbfx.Exec(t, `UPDATE agent_task_queue SET transcript_purged_at = now() WHERE id = $1`, purged)
	dbfx.Exec(t, `UPDATE agent SET tool_details_visibility='restricted' WHERE id=$1`, f.agentID)
	for _, task := range []string{id, done, queued, other, purged} {
		dbfx.Exec(t, `INSERT INTO task_message (task_id, seq, type, content) SELECT $1,n,'error','failed to parse function arguments: private' FROM generate_series(1,3) n`, task)
	}
	for _, query := range []string{"", "active=true", "view=timeline", "active=true&view=timeline", "scope=family&" + healthQuery} {
		if strings.Contains(runsResponse(t, f.childA, query).Want(http.StatusOK).Body.String(), `"health"`) {
			t.Fatalf("unexpected diagnostics on %s", query)
		}
	}
	member := createTestUserAndMember(t, "member")
	for _, tc := range []struct {
		name, user       string
		machine, allowed bool
	}{
		{"admin", testUserID, false, true}, {"ordinary member", member, false, false}, {"task token", testUserID, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := "/api/issues/" + f.parentID + "/task-runs?scope=subtree&" + healthQuery
			req := withURLParam(asUser(newRequest(http.MethodGet, path, nil), tc.user), "id", f.parentID)
			if tc.machine {
				req.Header.Set("X-Actor-Source", "task_token")
				req.Header.Set("X-Agent-ID", f.agentID)
			}
			var rows []AgentTaskResponse
			testutil.Call(t, testHandler.ListTasksByIssue, req).Want(http.StatusOK).JSON(&rows)
			if !sameIDs(taskIDs(rows), sortedCopy(id, queued, purged)) {
				t.Fatalf("scope: %v", taskIDs(rows))
			}
			for _, r := range rows {
				if (r.Health != nil) != (tc.allowed && r.ID == id) {
					t.Fatalf("health for %s = %+v", r.ID, r.Health)
				}
				if r.Health != nil && (r.Health.ParseErrors != 3 || !slices.Equal(r.Health.Reasons, []string{"argument_errors"})) {
					t.Fatalf("bad error summary: %+v", r.Health)
				}
			}
		})
	}
}

func TestRunHealthWindow(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	var events []healthEvent
	add := func(kind, tool, id, out string, age time.Duration) {
		events = append(events, healthEvent{Seq: int32(len(events) + 1), Type: kind, Tool: tool, CallID: id, Preview: out, CreatedAt: pgtype.Timestamptz{Valid: true, Time: now.Add(-age)}})
	}
	check := func(reasons ...string) *runHealth {
		t.Helper()
		got := diagnoseRun(slices.Clone(events), now.Add(-3*time.Hour), now)
		if !slices.Equal(got.Reasons, reasons) {
			t.Fatalf("want %v, got %+v", reasons, got)
		}
		return got
	}
	t.Run("recent denominator drops noise and replays", func(t *testing.T) {
		events = nil
		for n := range 5 {
			add("tool_result", "shell", fmt.Sprint(n), fmt.Sprintf("  same  \n2026-01-01T12:00:0%dZ\n", n), time.Minute)
			add("tool_result", "shell", fmt.Sprint(n), "same", time.Minute)
			add("tool_result", "shell", "", fmt.Sprint(n), time.Minute)
			for _, out := range []string{"", "  ", "(Bash completed with no output)", "[12:00:00]"} {
				add("tool_result", "shell", "", out, 0)
			}
		}
		got := check("repeated_output")
		if got.RecentResults != 30 || got.Eligible != 10 || got.Repeated != 5 || got.Distinct != 6 || got.Outputs != 10 {
			t.Fatalf("wrong ratio %+v", got)
		}
		add("tool_result", "shell", "", "different", 0)
		check()
		for n := range 200 {
			add("tool_result", "shell", "", fmt.Sprint(n), time.Minute)
		}
		got = check()
		if !got.Truncated || got.Events != 128 || got.Distinct != 128 || got.Repeated != 1 || got.Eligible != 30 {
			t.Fatalf("unbounded or incorrect sample: %+v", got)
		}
	})
	t.Run("outside the freshness window", func(t *testing.T) {
		events = nil
		for range 30 {
			add("tool_result", "shell", "", "same", 11*time.Minute)
		}
		add("text", "", "", "recent", 0)
		check()
	})
	t.Run("a replay cannot make an old loop fresh", func(t *testing.T) {
		events = nil
		for n := range 5 {
			add("tool_result", "shell", fmt.Sprint(n), "same", time.Hour)
		}
		add("tool_result", "shell", "2", "same", 0)
		got := check()
		if got.Repeated != 5 || !got.InferredSuccessAt.Equal(now.Add(-time.Hour)) {
			t.Fatalf("replay advanced progress: %+v", got)
		}
	})
	t.Run("an incomplete result window cannot prove a majority", func(t *testing.T) {
		events = nil
		for range 125 {
			add("text", "", "", "", time.Minute)
		}
		for range 5 {
			add("tool_result", "shell", "", "same", time.Minute)
		}
		if got := check(); !got.Truncated || got.RecentResults != 5 || got.Eligible != 5 {
			t.Fatalf("unproven denominator: %+v", got)
		}
	})
	t.Run("sleep streak and intervening work", func(t *testing.T) {
		events = nil
		add("tool_result", "Read", "a", "file", 21*time.Minute)
		for n := range 19 {
			add("tool_use", "sleep", fmt.Sprint(n), "", time.Minute)
			add("tool_result", "", fmt.Sprint(n), "ok", time.Minute)
		}
		check()
		add("tool_use", "sleep", "19", "", 0)
		got := check("sleep_loop")
		if got.Sleeps != 20 || !got.InferredSuccessAt.Equal(now.Add(-21*time.Minute)) {
			t.Fatalf("sleep was progress: %+v", got)
		}
		add("tool_use", "shell", "work", "", 0)
		if check().Sleeps != 0 {
			t.Fatal("real work did not interrupt the streak")
		}
		for n := range 130 {
			add("tool_use", "sleep", fmt.Sprint(n), "", time.Minute)
		}
		if got := check(); !got.Truncated || !got.InferredSuccessAt.IsZero() {
			t.Fatalf("assumed missing history: %+v", got)
		}
	})
	t.Run("parallel calls and late deliveries", func(t *testing.T) {
		events = nil
		add("tool_use", "shell", "slow", "", 40*time.Minute)
		add("tool_use", "shell", "fast", "", 30*time.Minute)
		add("tool_result", "", "fast", "done", 25*time.Minute)
		add("tool_result", "", "fast", "done", 25*time.Minute)
		add("tool_result", "shell", "early", "done", 22*time.Minute)
		add("tool_use", "shell", "early", "", 20*time.Minute)
		slices.Reverse(events)
		got := check("waiting_for_result")
		if got.PendingTool != "shell" || got.PendingCalls != 1 || !got.PendingSince.Equal(now.Add(-40*time.Minute)) || got.Outputs != 2 {
			t.Fatalf("wrong matching: %+v", got)
		}
		add("text", "", "", "heartbeat of transcript", 0)
		check()
		add("tool_result", "shell", "slow", "done", 0)
		if check().PendingCalls != 0 {
			t.Fatal("completed call still pending")
		}
	})
	t.Run("long run with a small rotating set", func(t *testing.T) {
		events = nil
		for n := range 60 {
			add("tool_result", "shell", "", fmt.Sprint(n%6), time.Minute)
		}
		if h := check("low_diversity"); h.Distinct != 6 || h.Outputs != 60 {
			t.Fatalf("diversity: %+v", h)
		}
		if got := diagnoseRun(events, now.Add(-30*time.Minute), now); len(got.Reasons) > 0 {
			t.Fatalf("short run: %+v", got)
		}
	})
	t.Run("anonymous call after a settled one", func(t *testing.T) {
		events = nil
		add("tool_use", "shell", "", "", time.Hour)
		add("tool_result", "shell", "", "done", time.Hour)
		add("tool_use", "unknown-private-name", "", "", 29*time.Minute)
		got := check("waiting_for_result")
		if got.PendingTool != "" || got.PendingCalls != 1 || !got.PendingSince.Equal(now.Add(-29*time.Minute)) {
			t.Fatalf("legacy wait: %+v", got)
		}
	})
	t.Run("only observed failures count", func(t *testing.T) {
		events = nil
		add("text", "", "", "failed to push some refs", 0)
		for range 3 {
			add("tool_result", "exec_command", "", "failed to parse function arguments: missing field", time.Minute)
			add("tool_result", "shell", "", "Failed to connect to github.com port 443", time.Minute)
			add("tool_result", "shell", "", "拒绝推送：local sha", time.Minute)
		}
		add("tool_result", "shell", "", "Process exited with code 1", 0)
		got := check("argument_errors", "transport_errors", "push_rejections")
		if got.ParseErrors != 3 || got.TransportErrors != 3 || got.PushRejections != 3 || !got.InferredSuccessAt.IsZero() {
			t.Fatalf("wrong failure summary: %+v", got)
		}
		add("tool_result", "shell", "", "new work", 0)
		check("transport_errors", "push_rejections")
	})
}

func TestIssueRunHealthBatchBound(t *testing.T) {
	f := newFamilyFixture(t)
	for range 17 {
		id := f.task(t, f.parentID, "running")
		dbfx.Exec(t, `INSERT INTO task_message (task_id,seq,type,tool,output)
  SELECT $1,n,'tool_result','shell',CASE WHEN n<=128 THEN 'stale' ELSE n::text END FROM generate_series(1,256) n`, id)
	}
	spy := &queryNameSpy{DBTX: testPool}
	h := handlerOn(spy)
	req := withURLParam(newRequest(http.MethodGet, "/api/issues/"+f.parentID+"/task-runs?"+healthQuery, nil), "id", f.parentID)
	var rows []AgentTaskResponse
	testutil.Call(t, h.ListTasksByIssue, req).Want(http.StatusOK).JSON(&rows)
	if len(rows) != 17 {
		t.Fatalf("runs: %d", len(rows))
	}
	for _, r := range rows {
		if r.Health == nil || !r.Health.Truncated || r.Health.Events != 128 || r.Health.Distinct != 128 || len(r.Health.Reasons) != 0 {
			t.Fatalf("wrong sample: %+v", r.Health)
		}
	}
	calls := 0
	for _, name := range spy.take() {
		switch name {
		case "ListRunHealthEvents":
			calls++
		case "ListTaskMessages", "ListTaskMessagesSince":
			t.Fatalf("unbounded read: %s", name)
		}
	}
	if calls != 1 {
		t.Fatalf("got %d health queries for 17 runs", calls)
	}
}

func TestIssueRunHealthHiddenSubtree(t *testing.T) {
	f := newPrivateProjectFixture(t)
	dbfx.Exec(t, `UPDATE issue SET parent_issue_id=$1 WHERE id=$2`, f.publicIssue, f.secretIssue)
	agent := createHandlerTestAgent(t, "PrivateRuns", []byte("[]"))
	id := dbfx.Task(t, agent, testutil.Cols{"issue_id": f.secretIssue, "runtime_id": testRuntimeID, "status": "running"})
	dbfx.Exec(t, `INSERT INTO task_message(task_id,seq,type,tool) VALUES($1,1,'tool_use','shell')`, id)
	req := asUser(newRequest(http.MethodGet, "/api/issues/"+f.publicIssue+"/task-runs?scope=subtree&"+healthQuery, nil), f.outsider)
	var rows []AgentTaskResponse
	testutil.Call(t, testHandler.ListTasksByIssue, withURLParam(req, "id", f.publicIssue)).Want(http.StatusOK).JSON(&rows)
	if len(rows) != 1 || rows[0].ID != id {
		t.Fatalf("missing subtree fixture: %+v", rows)
	}
	for _, row := range rows {
		if !row.Restricted || row.Health != nil {
			t.Fatalf("exposed restricted run: %+v", row)
		}
	}
}
