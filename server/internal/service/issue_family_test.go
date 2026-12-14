package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/eventcontract"
)

type familyStore struct {
	runs    []db.ListIssueFamilyRunsRow
	locked  db.LockIssueRunFamilyParams
	waiting db.AgentTaskQueue
	missing bool
}

// Read the active states from the generated query so the fake cannot admit
// a run that ListIssueFamilyRuns would filter out.
type familyRunQuery struct {
	noRowsDBTX
	statuses string
}

func (q *familyRunQuery) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	_, list, _ := strings.Cut(sql, "t.status IN (")
	q.statuses, _, _ = strings.Cut(list, ")")
	return &sliceRows{}, nil
}

func (s *familyStore) LockIssueRunFamily(_ context.Context, p db.LockIssueRunFamilyParams) error {
	s.locked = p
	return nil
}

func (s *familyStore) ListIssueFamilyRuns(ctx context.Context, p db.ListIssueFamilyRunsParams) ([]db.ListIssueFamilyRunsRow, error) {
	if s.locked.RootID != p.RootID || s.locked.AgentID != p.AgentID {
		panic("family read before admission lock")
	}
	var query familyRunQuery
	if _, err := db.New(&query).ListIssueFamilyRuns(ctx, p); err != nil {
		return nil, err
	}
	var out []db.ListIssueFamilyRunsRow
	for _, run := range s.runs {
		if !s.missing && run.AgentID == p.AgentID && run.WorkspaceID == p.WorkspaceID &&
			(run.IssueID == p.RootID || run.ParentIssueID == p.RootID) &&
			strings.Contains(query.statuses, "'"+run.Status+"'") {
			out = append(out, run)
		}
	}
	return out, nil
}

func (s *familyStore) PromoteFamilyTask(_ context.Context, id pgtype.UUID) (db.AgentTaskQueue, error) {
	if id != s.waiting.ID || s.waiting.Status != "deferred" {
		return db.AgentTaskQueue{}, pgx.ErrNoRows
	}
	s.waiting.Status = "queued"
	return s.waiting, nil
}

func familyLeader(issue, parent byte) db.ListIssueFamilyRunsRow {
	run := db.ListIssueFamilyRunsRow{
		ID: testUUID(issue + 100), IssueID: testUUID(issue), AgentID: testUUID(10), WorkspaceID: testUUID(11),
		OriginatorUserID: testUUID(12), IsLeaderTask: true, SquadID: testUUID(13), AssigneeID: testUUID(13),
		AssigneeType: pgtype.Text{String: "squad", Valid: true}, Status: "running", CanSteer: true,
	}
	if parent != 0 {
		run.ParentIssueID = testUUID(parent)
		run.TriggerCommentID = testUUID(issue + 50)
	}
	return run
}

func familyIssue(run db.ListIssueFamilyRunsRow) db.Issue {
	return db.Issue{
		ID: run.IssueID, ParentIssueID: run.ParentIssueID, WorkspaceID: run.WorkspaceID,
		AssigneeType: run.AssigneeType, AssigneeID: run.AssigneeID, ProjectID: run.ProjectID,
	}
}

func familyDirect(run db.ListIssueFamilyRunsRow) db.ListIssueFamilyRunsRow {
	run.AssigneeType = pgtype.Text{String: "agent", Valid: true}
	run.AssigneeID = run.AgentID
	run.IsLeaderTask = false
	run.SquadID, run.TriggerCommentID = pgtype.UUID{}, pgtype.UUID{}
	return run
}

func TestIssueFamilyOrchestration(t *testing.T) {
	parent, child, sibling := familyLeader(1, 0), familyLeader(2, 1), familyLeader(3, 1)
	wake := familyDirect(parent)
	wake.Wakeup, wake.TriggerCommentID = true, testUUID(41)
	worker := child
	worker.IsLeaderTask = false
	otherAgent := child
	otherAgent.AgentID = testUUID(77)
	otherMember := child
	otherMember.OriginatorUserID = testUUID(78)
	otherProject := child
	otherProject.ProjectID = testUUID(79)
	noSteer := child
	noSteer.CanSteer = false
	queued, dispatched := parent, sibling
	queued.Status, dispatched.Status = "queued", "dispatched"
	waiting, siblingWake := child, sibling
	waiting.Status, siblingWake.Wakeup = "waiting_local_directory", true
	for _, tc := range []struct {
		name          string
		trigger, host db.ListIssueFamilyRunsRow
		want          string
	}{
		{"parent wake joins child", wake, child, "steer"},
		{"parent assignment joins child", familyDirect(parent), child, "steer"},
		{"worker reply joins parent", child, parent, "steer"},
		{"child joins parent wake", child, wake, "steer"},
		{"sibling joins sibling", child, sibling, "steer"},
		{"queued parent", child, queued, "defer"},
		{"dispatched sibling", child, dispatched, "defer"},
		{"parent wake waits for directory owner", wake, waiting, "defer"},
		{"sibling wake waits for directory owner", siblingWake, waiting, "defer"},
		{"executor bypasses directory owner", familyDirect(sibling), waiting, "independent"},
		{"waiting executor does not block parent", wake, familyDirect(waiting), "independent"},
		{"non-steerable child", parent, noSteer, "defer"},
		{"different originator", parent, otherMember, "defer"},
		{"different project", parent, otherProject, "defer"},
		{"direct child and parent", familyDirect(child), parent, "independent"},
		{"direct child and sibling", familyDirect(child), sibling, "independent"},
		{"parent and executor", wake, familyDirect(child), "independent"},
		{"sibling and executor", sibling, familyDirect(child), "independent"},
		{"parallel executor assignments", familyDirect(child), familyDirect(sibling), "independent"},
		{"squad worker trigger", worker, parent, "independent"},
		{"squad worker target", parent, worker, "independent"},
		{"same issue", parent, parent, "independent"},
		{"other agent", parent, otherAgent, "independent"},
		{"unrelated issue", child, familyLeader(4, 0), "independent"},
		{"standalone issue", familyLeader(4, 0), child, "independent"},
		{"grandchild target", parent, familyLeader(5, 2), "independent"},
		{"grandchild trigger", familyLeader(5, 2), parent, "independent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &familyStore{runs: []db.ListIssueFamilyRunsRow{tc.host}}
			raw, err := planFamilyWait(t.Context(), store, familyIssue(tc.trigger), tc.trigger, false)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "independent" {
				if raw != nil {
					t.Fatalf("unexpected family wait %s", raw)
				}
				return
			}
			var wait familyWait
			wantSteer := ""
			if tc.want == "steer" {
				wantSteer = "pending"
			}
			if err := json.Unmarshal(raw, &wait); err != nil || wait.TaskID != tc.host.ID || wait.Steer != wantSteer {
				t.Fatalf("got %s (%v), want %s on %v", raw, err, tc.want, tc.host.ID)
			}
		})
	}
	store := &familyStore{missing: true, runs: []db.ListIssueFamilyRunsRow{sibling}}
	if wait, err := planFamilyWait(t.Context(), store, familyIssue(child), child, false); err != nil || wait != nil {
		t.Fatalf("missing parent: wait=%s err=%v", wait, err)
	}
}

func TestIssueFamilyStagePromotionByLeaderRetry(t *testing.T) {
	original := familyLeader(1, 0)
	original.Wakeup, original.Status = true, "failed"
	retry := original
	retry.ID, retry.Status, retry.CanSteer = testUUID(91), "running", false
	waiting := retry
	waiting.Status = "waiting_local_directory"
	child := familyLeader(2, 1)
	issue := familyIssue(child)
	issue.Stage = pgtype.Int4{Int32: 2, Valid: true}
	assignment := child
	assignment.TriggerCommentID = pgtype.UUID{}
	wakeup := assignment
	wakeup.Wakeup = true
	sibling := familyLeader(3, 1)

	for _, tc := range []struct {
		name     string
		promoter pgtype.UUID
		trigger  db.ListIssueFamilyRunsRow
		runs     []db.ListIssueFamilyRunsRow
		wantWait pgtype.UUID
	}{
		{"retry starts next stage", retry.ID, assignment, []db.ListIssueFamilyRunsRow{original, retry}, pgtype.UUID{}},
		{"waiting leader cannot start next stage", waiting.ID, assignment, []db.ListIssueFamilyRunsRow{waiting}, waiting.ID},
		{"unrelated assignment", pgtype.UUID{}, assignment, []db.ListIssueFamilyRunsRow{retry}, retry.ID},
		{"other attempt", original.ID, assignment, []db.ListIssueFamilyRunsRow{retry}, retry.ID},
		{"worker reply", retry.ID, child, []db.ListIssueFamilyRunsRow{retry}, retry.ID},
		{"child wakeup", retry.ID, wakeup, []db.ListIssueFamilyRunsRow{retry}, retry.ID},
		{"another active sibling", retry.ID, assignment, []db.ListIssueFamilyRunsRow{retry, sibling}, sibling.ID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := WithStagePromoter(t.Context(), tc.promoter)
			raw, err := planFamilyWait(ctx, &familyStore{runs: tc.runs}, issue, tc.trigger, false)
			if err != nil {
				t.Fatal(err)
			}
			if !tc.wantWait.Valid {
				if raw != nil {
					t.Fatalf("stage promotion should queue its own leader task, got %s", raw)
				}
				return
			}
			var wait familyWait
			if err := json.Unmarshal(raw, &wait); err != nil || wait.TaskID != tc.wantWait {
				t.Fatalf("got %s (%v), want wait on %v", raw, err, tc.wantWait)
			}
		})
	}
}

func TestIssueFamilyDeferredPromotion(t *testing.T) {
	for _, pair := range [][2]db.ListIssueFamilyRunsRow{
		{familyLeader(1, 0), familyLeader(2, 1)},
		{familyLeader(2, 1), familyLeader(1, 0)},
		{familyLeader(2, 1), familyLeader(3, 1)},
	} {
		trigger, host := pair[0], pair[1]
		host.CanSteer = false
		store := &familyStore{runs: []db.ListIssueFamilyRunsRow{host}}
		issue := familyIssue(trigger)
		raw, err := planFamilyWait(t.Context(), store, issue, trigger, false)
		if err != nil || raw == nil {
			t.Fatalf("plan wait: %s %v", raw, err)
		}
		store.waiting = db.AgentTaskQueue{
			ID: trigger.ID, AgentID: trigger.AgentID, IssueID: issue.ID, Status: "deferred",
			TriggerCommentID: trigger.TriggerCommentID, HandoffNote: pgtype.Text{String: "inspect checks", Valid: true}, Context: raw,
		}
		s := &TaskService{Bus: events.New()}
		var emitted []events.Event
		s.Bus.SubscribeAll(func(e events.Event) { emitted = append(emitted, e) })
		s.publishIssueTask(t.Context(), issue, store.waiting)
		if len(emitted) != 1 || emitted[0].Type != eventcontract.EventTaskDeferred ||
			emitted[0].Payload.(map[string]any)["issue_id"] != util.UUIDToString(issue.ID) {
			t.Fatalf("deferred event = %+v", emitted)
		}
		row := db.ListReadyFamilyTasksRow{ID: trigger.ID, AgentID: trigger.AgentID, IssueID: issue.ID, ParentIssueID: issue.ParentIssueID, WorkspaceID: issue.WorkspaceID}
		if next, err := promoteFamilyTask(t.Context(), store, row); err != nil || next.ID.Valid {
			t.Fatalf("promoted while blocked: %v %v", next.ID, err)
		}
		// The original blocker finished, but a different run now owns the family.
		store.runs[0].ID = testUUID(99)
		store.runs[0].Status = "waiting_local_directory"
		if next, err := promoteFamilyTask(t.Context(), store, row); err != nil || next.ID.Valid {
			t.Fatalf("promoted past a directory waiter: %v %v", next.ID, err)
		}
		store.runs[0].Status = "completed"
		next, err := promoteFamilyTask(t.Context(), store, row)
		if err != nil || next.Status != "queued" || next.IssueID != issue.ID || next.TriggerCommentID != trigger.TriggerCommentID || next.HandoffNote.String != "inspect checks" {
			t.Fatalf("lost deferred plan: %+v %v", next, err)
		}
	}
}

type familyAckDB struct {
	noRowsDBTX
	source db.AgentTaskQueue
	entry  []byte
}

func (f *familyAckDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if strings.Contains(sql, "-- name: AckFamilySteer") {
		return &mockRow{task: &f.source}
	}
	return f.noRowsDBTX.QueryRow(ctx, sql, args...)
}

func (f *familyAckDB) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if strings.Contains(sql, "-- name: RecordFamilyJoin") {
		f.entry = args[0].([]byte)
	}
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

func TestIssueFamilySteerDelivery(t *testing.T) {
	parent, child := familyLeader(1, 0), familyLeader(2, 1)
	store := &familyStore{runs: []db.ListIssueFamilyRunsRow{parent}}
	issue := familyIssue(child)
	raw, err := planFamilyWait(t.Context(), store, issue, child, false)
	if err != nil {
		t.Fatal(err)
	}
	host := db.AgentTaskQueue{ID: parent.ID, IssueID: parent.IssueID, AgentID: parent.AgentID, Status: "running"}
	fake := &familyAckDB{source: db.AgentTaskQueue{
		ID: child.ID, IssueID: issue.ID, AgentID: child.AgentID, RuntimeID: testUUID(63),
		TriggerCommentID: child.TriggerCommentID, Status: "deferred", Context: raw,
	}}
	var signalled pgtype.UUID
	s := &TaskService{Queries: db.New(fake), Bus: events.New(), SignalTaskSupplement: func(_ context.Context, _, id pgtype.UUID) { signalled = id }}
	s.publishIssueTask(t.Context(), issue, fake.source)
	if signalled != host.ID {
		t.Fatalf("signalled %v, want parent %v", signalled, host.ID)
	}
	steer := db.ClaimFamilySteerRow{
		IssueID: child.IssueID, IssuePrefix: "FAM", Number: 42, Title: "Review release",
		CommentID: child.TriggerCommentID, Content: "The worker finished",
	}
	content := FamilySteerContent(steer)
	for _, want := range []string{"FAM-42", steer.Title, util.UUIDToString(steer.IssueID), util.UUIDToString(steer.CommentID), steer.Content} {
		if !strings.Contains(content, want) {
			t.Fatalf("steer missing %q: %s", want, content)
		}
	}
	steer.WakeupID = util.UUIDToString(testUUID(70))
	steer.HandoffNote = pgtype.Text{String: "Check the PR\nchecks_finished", Valid: true}
	if msg := FamilySteerContent(steer); !strings.Contains(msg, steer.HandoffNote.String) || !strings.Contains(msg, steer.WakeupID) {
		t.Fatalf("wakeup facts missing: %s", msg)
	}
	if err := s.AckFamilySteer(t.Context(), host, child.ID, false); err != nil || fake.entry != nil {
		t.Fatalf("rejected input recorded as joined: %s %v", fake.entry, err)
	}
	fake.source.Status = "cancelled"
	if err := s.AckFamilySteer(t.Context(), host, child.ID, true); err != nil {
		t.Fatal(err)
	}
	var joined map[string]string
	if err := json.Unmarshal(fake.entry, &joined); err != nil || joined["outcome"] != "merged" ||
		joined["task_id"] != util.UUIDToString(host.ID) || joined["issue_id"] != util.UUIDToString(child.IssueID) ||
		joined["comment_id"] != util.UUIDToString(child.TriggerCommentID) {
		t.Fatalf("join history: %s %v", fake.entry, err)
	}
	history, _ := json.Marshal(map[string]any{"family_joined": []json.RawMessage{fake.entry}})
	if !strings.Contains(JoinedWakeupNotes(history), util.UUIDToString(child.IssueID)) {
		t.Fatal("host history does not identify the originating issue")
	}
	receipt, _ := json.Marshal(familyWait{TaskID: host.ID, Steer: "joined"})
	if !strings.Contains(JoinedWakeupNotes(receipt), util.UUIDToString(host.ID)) {
		t.Fatal("source history does not identify the run that took the trigger")
	}
}

func TestIssueFamilyLeavesSameIssueWakeupJoinedIntact(t *testing.T) {
	run := familyLeader(1, 0)
	run.Status = "queued"
	store := &familyStore{runs: []db.ListIssueFamilyRunsRow{run}}
	raw, err := planFamilyWait(t.Context(), store, familyIssue(run), run, false)
	if err != nil || raw != nil {
		t.Fatalf("same-issue task diverted to family queue: %s %v", raw, err)
	}
	note := joinedWakeupNote(db.IssueWakeup{ID: testUUID(42)}, "review changes", []db.IssueWakeupReceipt{{EventType: "comment.created", Payload: []byte("{}")}})
	data, _ := json.Marshal(map[string]any{"wakeup_joined": []joinedWakeup{{Note: note}}})
	if got := JoinedWakeupNotes(data); !strings.Contains(got, "review changes") || !strings.Contains(got, "comment.created") {
		t.Fatalf("same-issue notes missing: %s", got)
	}
}
