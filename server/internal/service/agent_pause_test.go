package service

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// TestPausedAgentClaimsNothingUntilResumed is the PANT-1973 acceptance test:
// a paused agent claims no new tasks through any claim path, its queued rows
// stay queued (never cancelled), and resume restores claiming.
func TestPausedAgentClaimsNothingUntilResumed(t *testing.T) {
	pool := newResolveOriginatorPool(t)
	ctx := context.Background()
	q := db.New(pool)
	_, userID, agentID, issueID := seedAttributionFixture(t, pool)
	svc := NewTaskService(q, pool, nil, events.New())

	var runtimeID string
	if err := pool.QueryRow(ctx, `SELECT runtime_id::text FROM agent WHERE id = $1`, agentID).Scan(&runtimeID); err != nil {
		t.Fatalf("read agent runtime: %v", err)
	}
	t.Cleanup(func() {
		pool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE issue_id = $1`, issueID)
	})

	var taskID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (agent_id, runtime_id, issue_id, status, priority)
		VALUES ($1, $2, $3, 'queued', 0)
		RETURNING id
	`, agentID, runtimeID, issueID).Scan(&taskID); err != nil {
		t.Fatalf("insert queued task: %v", err)
	}

	paused, err := q.PauseAgent(ctx, db.PauseAgentParams{
		ID:       util.MustParseUUID(agentID),
		PausedBy: util.MustParseUUID(userID),
	})
	if err != nil {
		t.Fatalf("PauseAgent: %v", err)
	}
	if !paused.PausedAt.Valid {
		t.Fatal("PauseAgent did not set paused_at")
	}
	if util.UUIDToString(paused.PausedBy) != userID {
		t.Fatalf("paused_by = %s, want %s", util.UUIDToString(paused.PausedBy), userID)
	}

	assertStillQueued := func(label string) {
		t.Helper()
		var status string
		if err := pool.QueryRow(ctx, `SELECT status FROM agent_task_queue WHERE id = $1`, taskID).Scan(&status); err != nil {
			t.Fatalf("%s: read task status: %v", label, err)
		}
		if status != "queued" {
			t.Fatalf("%s: task status = %q, want queued (pause must never cancel or dispatch)", label, status)
		}
	}

	// Direct SQL claim: no rows, row untouched.
	if _, err := q.ClaimAgentTask(ctx, db.ClaimAgentTaskParams{
		AgentID:          util.MustParseUUID(agentID),
		RuntimeID:        util.MustParseUUID(runtimeID),
		PrepareLeaseSecs: 60,
		RuntimeStaleSecs: RuntimeClaimFreshnessSeconds,
	}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("paused ClaimAgentTask error = %v, want no rows", err)
	}
	assertStillQueued("sql claim")

	// Candidate lists exclude the paused agent so idle polls do not even try.
	candidates, err := q.ListQueuedClaimCandidatesByRuntime(ctx, util.MustParseUUID(runtimeID))
	if err != nil {
		t.Fatalf("list singular candidates: %v", err)
	}
	if len(candidates) != 0 {
		t.Fatalf("singular candidates = %d, want 0 while paused", len(candidates))
	}
	batchCandidates, err := q.ListQueuedClaimCandidatesByRuntimes(ctx, []pgtype.UUID{util.MustParseUUID(runtimeID)})
	if err != nil {
		t.Fatalf("list batch candidates: %v", err)
	}
	if len(batchCandidates) != 0 {
		t.Fatalf("batch candidates = %d, want 0 while paused", len(batchCandidates))
	}

	// Service claim paths: singular, runtime-scoped and batch all return nothing.
	claimed, err := svc.ClaimTask(ctx, util.MustParseUUID(agentID))
	if err != nil {
		t.Fatalf("paused ClaimTask: %v", err)
	}
	if claimed != nil {
		t.Fatalf("paused ClaimTask claimed %s", util.UUIDToString(claimed.ID))
	}
	claimed, err = svc.ClaimTaskForRuntime(ctx, util.MustParseUUID(runtimeID))
	if err != nil {
		t.Fatalf("paused ClaimTaskForRuntime: %v", err)
	}
	if claimed != nil {
		t.Fatalf("paused ClaimTaskForRuntime claimed %s", util.UUIDToString(claimed.ID))
	}
	batch, err := svc.ClaimTasksForRuntimes(ctx, []pgtype.UUID{util.MustParseUUID(runtimeID)}, 5)
	if err != nil {
		t.Fatalf("paused ClaimTasksForRuntimes: %v", err)
	}
	if len(batch) != 0 {
		t.Fatalf("paused batch claimed %d tasks, want 0", len(batch))
	}
	assertStillQueued("service claims")

	// Resume clears the pause and the same row claims again.
	resumed, err := q.ResumeAgent(ctx, util.MustParseUUID(agentID))
	if err != nil {
		t.Fatalf("ResumeAgent: %v", err)
	}
	if resumed.PausedAt.Valid || resumed.PausedBy.Valid {
		t.Fatal("ResumeAgent did not clear paused_at/paused_by")
	}
	svc.NotifyRuntimeMayHaveWork(util.MustParseUUID(runtimeID))

	claimed, err = svc.ClaimTaskForRuntime(ctx, util.MustParseUUID(runtimeID))
	if err != nil {
		t.Fatalf("resumed claim: %v", err)
	}
	if claimed == nil || util.UUIDToString(claimed.ID) != taskID {
		t.Fatalf("resumed claim = %+v, want task %s", claimed, taskID)
	}
}

// TestPausedAgentRunningWorkCompletes proves the pause is non-destructive:
// pausing an agent with a running task leaves that task running, it completes
// normally, and a queued successor waits until resume instead of being
// cancelled or dispatched.
func TestPausedAgentRunningWorkCompletes(t *testing.T) {
	pool := newResolveOriginatorPool(t)
	ctx := context.Background()
	q := db.New(pool)
	workspaceID, userID, agentID, issueID := seedAttributionFixture(t, pool)
	svc := NewTaskService(q, pool, nil, events.New())

	var runtimeID string
	if err := pool.QueryRow(ctx, `SELECT runtime_id::text FROM agent WHERE id = $1`, agentID).Scan(&runtimeID); err != nil {
		t.Fatalf("read agent runtime: %v", err)
	}
	t.Cleanup(func() {
		pool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE issue_id = $1`, issueID)
	})

	running, err := svc.EnqueueTaskForIssue(ctx, db.Issue{
		ID:           util.MustParseUUID(issueID),
		AssigneeID:   util.MustParseUUID(agentID),
		Priority:     "medium",
		CreatorType:  "member",
		CreatorID:    util.MustParseUUID(userID),
		WorkspaceID:  util.MustParseUUID(workspaceID),
		AssigneeType: pgtype.Text{String: "agent", Valid: true},
	})
	if err != nil {
		t.Fatalf("enqueue running task: %v", err)
	}
	claimed, err := svc.ClaimTask(ctx, util.MustParseUUID(agentID))
	if err != nil || claimed == nil {
		t.Fatalf("claim before pause: task=%v err=%v", claimed, err)
	}
	if _, err := svc.StartTask(ctx, claimed.ID); err != nil {
		t.Fatalf("start task: %v", err)
	}

	if _, err := q.PauseAgent(ctx, db.PauseAgentParams{
		ID:       util.MustParseUUID(agentID),
		PausedBy: util.MustParseUUID(userID),
	}); err != nil {
		t.Fatalf("PauseAgent: %v", err)
	}

	// The running row is untouched by the pause.
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM agent_task_queue WHERE id = $1`, running.ID).Scan(&status); err != nil {
		t.Fatalf("read running task: %v", err)
	}
	if status != "running" {
		t.Fatalf("running task status after pause = %q, want running", status)
	}

	// A second issue's task queues behind the pause and stays queued.
	var issue2ID, queuedID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO issue (workspace_id, number, title, creator_type, creator_id, assignee_type, assignee_id, priority)
		SELECT workspace_id, (SELECT COALESCE(MAX(number), 0) + 1 FROM issue i WHERE i.workspace_id = a.workspace_id),
		       'pause successor', 'member', $2, 'agent', $1, 'medium'
		FROM agent a WHERE id = $1
		RETURNING id
	`, agentID, userID).Scan(&issue2ID); err != nil {
		t.Fatalf("seed second issue: %v", err)
	}
	t.Cleanup(func() { pool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE issue_id = $1`, issue2ID) })
	if err := pool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (agent_id, runtime_id, issue_id, status, priority)
		VALUES ($1, $2, $3, 'queued', 0)
		RETURNING id
	`, agentID, runtimeID, issue2ID).Scan(&queuedID); err != nil {
		t.Fatalf("insert queued successor: %v", err)
	}

	// Running work finishes normally while paused.
	completed, err := svc.CompleteTask(ctx, running.ID, []byte(`{"output":"done while paused"}`), "", "", "", false, "", "")
	if err != nil {
		t.Fatalf("CompleteTask while paused: %v", err)
	}
	if completed.Status != "completed" {
		t.Fatalf("completed status = %q, want completed", completed.Status)
	}

	// The queued successor did not dispatch on completion and was not cancelled.
	if err := pool.QueryRow(ctx, `SELECT status FROM agent_task_queue WHERE id = $1`, queuedID).Scan(&status); err != nil {
		t.Fatalf("read queued successor: %v", err)
	}
	if status != "queued" {
		t.Fatalf("queued successor status = %q, want queued while paused", status)
	}
	if _, err := svc.ClaimTaskForRuntime(ctx, util.MustParseUUID(runtimeID)); err != nil {
		t.Fatalf("claim while paused: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT status FROM agent_task_queue WHERE id = $1`, queuedID).Scan(&status); err != nil {
		t.Fatalf("re-read queued successor: %v", err)
	}
	if status != "queued" {
		t.Fatalf("queued successor status after paused claim = %q, want queued", status)
	}

	// Resume lets the successor claim.
	if _, err := q.ResumeAgent(ctx, util.MustParseUUID(agentID)); err != nil {
		t.Fatalf("ResumeAgent: %v", err)
	}
	svc.NotifyRuntimeMayHaveWork(util.MustParseUUID(runtimeID))
	claimed, err = svc.ClaimTaskForRuntime(ctx, util.MustParseUUID(runtimeID))
	if err != nil {
		t.Fatalf("claim after resume: %v", err)
	}
	if claimed == nil || util.UUIDToString(claimed.ID) != queuedID {
		t.Fatalf("claim after resume = %+v, want successor %s", claimed, queuedID)
	}
}

func mustWorkspaceOfAgent(t *testing.T, pool interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, agentID string) string {
	t.Helper()
	var workspaceID string
	if err := pool.QueryRow(context.Background(), `SELECT workspace_id::text FROM agent WHERE id = $1`, agentID).Scan(&workspaceID); err != nil {
		t.Fatalf("read agent workspace: %v", err)
	}
	return workspaceID
}