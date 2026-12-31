package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// The relationships an issue delete used to leave to foreign keys (MUL-11573):
// the 13 keys to issue, and the keys to the comments and tasks it deletes with
// it. Migrations 972-975 dropped the comment keys (MUL-11576) and 999-1018 the
// rest (MUL-11577). These tests check that they are gone from the shared
// database, so no cascade can do the work the delete path must do itself.
var (
	noFKActivityRef    = testutil.Reference{Table: "activity_log", Column: "issue_id", Parent: "issue"}
	noFKTaskRef        = testutil.Reference{Table: "agent_task_queue", Column: "issue_id", Parent: "issue"}
	noFKAttachmentRef  = testutil.Reference{Table: "attachment", Column: "issue_id", Parent: "issue"}
	noFKCommentRef     = testutil.Reference{Table: "comment", Column: "issue_id", Parent: "issue"}
	noFKInboxRef       = testutil.Reference{Table: "inbox_item", Column: "issue_id", Parent: "issue"}
	noFKParentRef      = testutil.Reference{Table: "issue", Column: "parent_issue_id", Parent: "issue"}
	noFKPullRequestRef = testutil.Reference{Table: "issue_pull_request", Column: "issue_id", Parent: "issue"}
	noFKReactionRef    = testutil.Reference{Table: "issue_reaction", Column: "issue_id", Parent: "issue"}
	noFKSubscriberRef  = testutil.Reference{Table: "issue_subscriber", Column: "issue_id", Parent: "issue"}
	noFKLabelRef       = testutil.Reference{Table: "issue_to_label", Column: "issue_id", Parent: "issue"}
	issueForeignRefs   = []testutil.Reference{
		noFKActivityRef,
		noFKTaskRef,
		noFKAttachmentRef,
		{Table: "autopilot_run", Column: "issue_id", Parent: "issue"},
		noFKCommentRef,
		noFKInboxRef,
		noFKParentRef,
		{Table: "issue_dependency", Column: "depends_on_issue_id", Parent: "issue"},
		{Table: "issue_dependency", Column: "issue_id", Parent: "issue"},
		noFKPullRequestRef,
		noFKReactionRef,
		noFKSubscriberRef,
		noFKLabelRef,
	}
	commentForeignRefs = []testutil.Reference{
		{Table: "agent_task_queue", Column: "trigger_comment_id", Parent: "comment"},
		{Table: "attachment", Column: "comment_id", Parent: "comment"},
		{Table: "comment", Column: "parent_id", Parent: "comment"},
		{Table: "comment_reaction", Column: "comment_id", Parent: "comment"},
	}
	taskForeignRefs = []testutil.Reference{
		{Table: "agent_task_queue", Column: "parent_task_id", Parent: "agent_task_queue"},
		{Table: "autopilot_run", Column: "task_id", Parent: "agent_task_queue"},
		{Table: "lark_outbound_card_message", Column: "task_id", Parent: "agent_task_queue"},
		{Table: "task_message", Column: "task_id", Parent: "agent_task_queue"},
		{Table: "task_token", Column: "task_id", Parent: "agent_task_queue"},
		{Table: "task_usage", Column: "task_id", Parent: "agent_task_queue"},
	}
)

// noFKIssueDB is a handler and a workspace of the test's own, with a member,
// runtime and agent, on the shared database, which has no foreign key into
// issue, comment or agent_task_queue.
type noFKIssueDB struct {
	pool    *pgxpool.Pool
	fx      *testutil.Fixture
	h       *Handler
	ws      pgtype.UUID
	user    pgtype.UUID
	agent   string
	runtime string
}

func newNoFKIssueDB(t *testing.T) *noFKIssueDB {
	t.Helper()
	if testPool == nil {
		t.Skip("database not available")
	}
	requireNoForeignKeys(t, slices.Concat(issueForeignRefs, commentForeignRefs, taskForeignRefs)...)
	pool := testPool
	fx := testutil.New(pool, "", "")
	suffix := uuid.NewString()
	fx.UserID = fx.User(t, "No FK Owner", "nofk-owner-"+suffix+"@multica.test")
	fx.WorkspaceID = fx.Workspace(t, "No FK", "nofk-"+suffix)
	fx.Member(t, fx.WorkspaceID, fx.UserID, "owner")
	runtime := fx.Runtime(t, "No FK Runtime")
	agent := fx.Agent(t, "No FK Agent", runtime)
	h := New(db.New(pool), pool, realtime.NewHub(), events.New(), nil, nil, nil, analytics.NoopClient{}, Config{})
	return &noFKIssueDB{
		pool: pool, fx: fx, h: h,
		ws: parseUUID(fx.WorkspaceID), user: parseUUID(fx.UserID),
		agent: agent, runtime: runtime,
	}
}

func (d *noFKIssueDB) issue(t *testing.T, title string, over ...testutil.Cols) db.Issue {
	t.Helper()
	id := d.fx.Issue(t, title, over...)
	issue, err := d.h.Queries.GetIssue(t.Context(), parseUUID(id))
	if err != nil {
		t.Fatal(err)
	}
	return issue
}

// issueRows is everything seedIssueRows hangs off one issue.
type issueRows struct {
	comments, tasks, attachmentURLs []string
}

// seedIssueRows gives an issue one row in every table that names it, two
// comments with what hangs off comments, and three tasks with what hangs off
// tasks. other is an issue the dependencies point at both ways.
func (d *noFKIssueDB) seedIssueRows(t *testing.T, issueID, other, label, pullRequest, autopilot string) issueRows {
	t.Helper()
	fx := d.fx
	var rows issueRows
	root := fx.Comment(t, issueID, "root")
	reply := fx.Comment(t, issueID, "reply", testutil.Cols{"parent_id": root})
	rows.comments = []string{root, reply}
	fx.Insert(t, "comment_reaction", testutil.Cols{
		"comment_id": root, "workspace_id": fx.WorkspaceID, "actor_type": "member", "actor_id": fx.UserID, "emoji": "+1",
	})
	attachment := func(cols testutil.Cols) {
		url := "https://files.test/" + issueID + "/" + fmt.Sprint(len(rows.attachmentURLs))
		rows.attachmentURLs = append(rows.attachmentURLs, url)
		cols["workspace_id"], cols["uploader_type"], cols["uploader_id"] = fx.WorkspaceID, "member", fx.UserID
		cols["filename"], cols["url"], cols["content_type"], cols["size_bytes"] = "f", url, "text/plain", 1
		fx.Insert(t, "attachment", cols)
	}
	attachment(testutil.Cols{"issue_id": issueID})
	attachment(testutil.Cols{"issue_id": issueID, "comment_id": root})
	// A legacy comment attachment without the issue id.
	attachment(testutil.Cols{"comment_id": reply})
	fx.Insert(t, "activity_log", testutil.Cols{"workspace_id": fx.WorkspaceID, "issue_id": issueID, "action": "created"})
	fx.Insert(t, "inbox_item", testutil.Cols{
		"workspace_id": fx.WorkspaceID, "recipient_type": "member", "recipient_id": fx.UserID,
		"type": "mentioned", "title": "t", "issue_id": issueID,
	})
	fx.Insert(t, "issue_dependency", testutil.Cols{"issue_id": issueID, "depends_on_issue_id": other, "type": "blocks"})
	fx.Insert(t, "issue_dependency", testutil.Cols{"issue_id": other, "depends_on_issue_id": issueID, "type": "blocks"})
	fx.Insert(t, "issue_reaction", testutil.Cols{
		"issue_id": issueID, "workspace_id": fx.WorkspaceID, "actor_type": "member", "actor_id": fx.UserID, "emoji": "+1",
	})
	fx.Exec(t, `INSERT INTO issue_subscriber (issue_id, user_type, user_id, reason) VALUES ($1, 'member', $2, 'creator')`, issueID, fx.UserID)
	fx.Exec(t, `INSERT INTO issue_to_label (issue_id, label_id) VALUES ($1, $2)`, issueID, label)
	fx.Exec(t, `INSERT INTO issue_pull_request (issue_id, pull_request_id) VALUES ($1, $2)`, issueID, pullRequest)
	fx.Insert(t, "autopilot_run", testutil.Cols{
		"autopilot_id": autopilot, "source": "manual", "status": "issue_created", "issue_id": issueID,
	})
	for i := range 3 {
		task := fx.Task(t, d.agent, testutil.Cols{"issue_id": issueID, "runtime_id": d.runtime, "status": "completed"})
		rows.tasks = append(rows.tasks, task)
		fx.Insert(t, "task_message", testutil.Cols{"task_id": task, "seq": i, "type": "text"})
		fx.Insert(t, "task_usage", testutil.Cols{"task_id": task, "model": "m"})
		fx.Insert(t, "task_token", testutil.Cols{
			"token_hash": "nofk-" + task, "task_id": task, "agent_id": d.agent, "workspace_id": fx.WorkspaceID,
			"user_id": fx.UserID, "expires_at": testutil.Raw("now() + interval '1 hour'"),
		})
	}
	return rows
}

// TestIssueDeleteWithoutForeignKeys runs the issue delete on the database
// without the foreign keys. Its cases share one workspace.
func TestIssueDeleteWithoutForeignKeys(t *testing.T) {
	d := newNoFKIssueDB(t)
	t.Run("cleans up", func(t *testing.T) { testIssueDeleteCleansUp(t, d) })
	writers := issueChildWriters(t, d)
	t.Run("child write waits for delete", func(t *testing.T) { testChildWriteWaitsForIssueDelete(t, d, writers) })
	t.Run("delete waits for child write", func(t *testing.T) { testIssueDeleteWaitsForChildWrite(t, d, writers) })
}

// testIssueDeleteCleansUp deletes two issues in one batch and checks that
// nothing is left naming them, their comments or their tasks, that the rows
// which outlive them are detached the way the keys' ON DELETE SET NULL did,
// and that a third issue's rows are untouched.
func testIssueDeleteCleansUp(t *testing.T, d *noFKIssueDB) {
	ctx := t.Context()
	fx := d.fx
	prevPageSize := service.TaskDeletePageSize
	service.TaskDeletePageSize = 2 // three tasks per issue cross a page boundary
	t.Cleanup(func() { service.TaskDeletePageSize = prevPageSize })

	label := fx.Insert(t, "issue_label", testutil.Cols{"workspace_id": fx.WorkspaceID, "name": "nofk", "color": "red"})
	pullRequest := fx.Insert(t, "github_pull_request", testutil.Cols{
		"workspace_id": fx.WorkspaceID, "installation_id": 1, "repo_owner": "o", "repo_name": "r", "pr_number": 1,
		"title": "t", "state": "open", "html_url": "https://github.test/o/r/pull/1",
		"pr_created_at": testutil.Raw("now()"), "pr_updated_at": testutil.Raw("now()"),
	})
	autopilot := fx.Insert(t, "autopilot", testutil.Cols{
		"workspace_id": fx.WorkspaceID, "title": "a", "assignee_id": d.agent,
		"created_by_type": "member", "created_by_id": fx.UserID,
	})

	first := d.issue(t, "victim one")
	second := d.issue(t, "victim two")
	survivor := d.issue(t, "survivor")
	other := d.issue(t, "other")
	child := d.issue(t, "child of victim one", testutil.Cols{"parent_issue_id": uuidToString(first.ID)})
	victims := []string{uuidToString(first.ID), uuidToString(second.ID)}
	seed := func(issue db.Issue) issueRows {
		return d.seedIssueRows(t, uuidToString(issue.ID), uuidToString(other.ID), label, pullRequest, autopilot)
	}
	firstRows, secondRows, survivorRows := seed(first), seed(second), seed(survivor)
	victimComments := slices.Concat(firstRows.comments, secondRows.comments)
	victimTasks := slices.Concat(firstRows.tasks, secondRows.tasks)

	// Rows elsewhere that point into the victims and must outlive them: a task
	// on another issue triggered by a victim's comment and spawned by a
	// victim's task, and an autopilot run that recorded a victim's task.
	survivingTask := fx.Task(t, d.agent, testutil.Cols{
		"issue_id": uuidToString(other.ID), "runtime_id": d.runtime, "status": "completed",
		"trigger_comment_id": firstRows.comments[0], "parent_task_id": firstRows.tasks[0],
	})
	runForTask := fx.Insert(t, "autopilot_run", testutil.Cols{
		"autopilot_id": autopilot, "source": "manual", "status": "completed", "task_id": firstRows.tasks[0],
	})

	allRefs := slices.Concat(issueForeignRefs, commentForeignRefs, taskForeignRefs)
	survivorCounts := map[testutil.Reference]int{}
	for _, ref := range issueForeignRefs {
		survivorCounts[ref] = fx.References(t, ref, uuidToString(survivor.ID))
	}
	for _, ref := range commentForeignRefs {
		survivorCounts[ref] = fx.References(t, ref, survivorRows.comments...)
	}
	for _, ref := range taskForeignRefs {
		survivorCounts[ref] = fx.References(t, ref, survivorRows.tasks...)
	}

	result, err := d.h.deleteIssuesAndCollectAttachmentURLs(ctx, []db.Issue{second, first}, []pgtype.UUID{first.ID, second.ID})
	if err != nil {
		t.Fatalf("delete issues: %v", err)
	}

	for _, ref := range allRefs {
		var ids []string
		switch ref.Parent {
		case "issue":
			ids = victims
		case "comment":
			ids = victimComments
		default:
			ids = victimTasks
		}
		if n := fx.References(t, ref, ids...); n != 0 {
			t.Errorf("%d rows of %s still point at a deleted row", n, ref)
		}
	}
	if n := fx.Count(t, `SELECT count(*) FROM issue WHERE id = ANY($1::uuid[])`, victims); n != 0 {
		t.Errorf("%d victims left", n)
	}
	if n := fx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id = ANY($1::uuid[])`, victimTasks); n != 0 {
		t.Errorf("%d victim tasks left", n)
	}

	// What ON DELETE SET NULL kept: the child issue, the other issue's task,
	// and the autopilot runs, detached.
	if n := fx.Count(t, `SELECT count(*) FROM issue WHERE id = $1 AND parent_issue_id IS NULL`, child.ID); n != 1 {
		t.Error("the child issue should stay, detached from its deleted parent")
	}
	if n := fx.Count(t, `SELECT count(*) FROM agent_task_queue
		WHERE id = $1 AND trigger_comment_id IS NULL AND parent_task_id IS NULL`, survivingTask); n != 1 {
		t.Error("the other issue's task should stay, detached from the deleted comment and task")
	}
	if n := fx.Count(t, `SELECT count(*) FROM autopilot_run
		WHERE autopilot_id = $1 AND issue_id IS NULL AND task_id IS NULL`, autopilot); n != 3 {
		t.Errorf("autopilot runs kept as history with no issue or task: %d, want 3", n)
	}
	if n := fx.Count(t, `SELECT count(*) FROM autopilot_run WHERE id = $1`, runForTask); n != 1 {
		t.Error("the run that recorded a deleted task should stay")
	}

	// The survivor keeps everything, and the dependencies on it from the
	// other issue go only where they named a victim.
	for ref, before := range survivorCounts {
		var ids []string
		switch ref.Parent {
		case "issue":
			ids = []string{uuidToString(survivor.ID)}
		case "comment":
			ids = survivorRows.comments
		default:
			ids = survivorRows.tasks
		}
		if after := fx.References(t, ref, ids...); after != before {
			t.Errorf("the survivor's %s rows: %d, want %d", ref, after, before)
		}
	}

	wantURLs := slices.Concat(firstRows.attachmentURLs, secondRows.attachmentURLs)
	slices.Sort(wantURLs)
	gotURLs := slices.Clone(result.AttachmentURLs)
	slices.Sort(gotURLs)
	if !slices.Equal(gotURLs, wantURLs) {
		t.Errorf("collected attachment URLs = %v, want %v", gotURLs, wantURLs)
	}
}

// issueChildWriter is one write that used to rely on a foreign key to the
// issue. write reports whether it wrote a row; spare is an unrelated issue a
// writer may use as the row it writes.
type issueChildWriter struct {
	name  string
	ref   testutil.Reference
	write func(ctx context.Context, d *noFKIssueDB, q *db.Queries, issue, spare db.Issue) (bool, error)
}

// wrote turns a :one query's "nothing written" into false.
func wrote(err error) (bool, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func issueChildWriters(t *testing.T, d *noFKIssueDB) []issueChildWriter {
	t.Helper()
	fx := d.fx
	label := parseUUID(fx.Insert(t, "issue_label", testutil.Cols{"workspace_id": fx.WorkspaceID, "name": "race", "color": "red"}))
	pullRequest := parseUUID(fx.Insert(t, "github_pull_request", testutil.Cols{
		"workspace_id": fx.WorkspaceID, "installation_id": 1, "repo_owner": "o", "repo_name": "r", "pr_number": 2,
		"title": "t", "state": "open", "html_url": "https://github.test/o/r/pull/2",
		"pr_created_at": testutil.Raw("now()"), "pr_updated_at": testutil.Raw("now()"),
	}))
	return []issueChildWriter{
		{"comment", noFKCommentRef, func(ctx context.Context, d *noFKIssueDB, q *db.Queries, issue, spare db.Issue) (bool, error) {
			_, err := q.CreateComment(ctx, db.CreateCommentParams{
				IssueID: issue.ID, WorkspaceID: d.ws, AuthorType: "member", AuthorID: d.user, Content: "race", Type: "comment",
			})
			return wrote(err)
		}},
		{"task", noFKTaskRef, func(ctx context.Context, d *noFKIssueDB, q *db.Queries, issue, spare db.Issue) (bool, error) {
			return wrote(enqueueViaRealQuery(ctx, q, d.agent, d.runtime, uuidToString(issue.ID)))
		}},
		{"activity", noFKActivityRef, func(ctx context.Context, d *noFKIssueDB, q *db.Queries, issue, spare db.Issue) (bool, error) {
			_, err := q.CreateActivity(ctx, db.CreateActivityParams{WorkspaceID: d.ws, IssueID: issue.ID, Action: "race", Details: []byte("{}")})
			return wrote(err)
		}},
		{"inbox", noFKInboxRef, func(ctx context.Context, d *noFKIssueDB, q *db.Queries, issue, spare db.Issue) (bool, error) {
			_, err := q.CreateInboxItem(ctx, db.CreateInboxItemParams{
				WorkspaceID: d.ws, RecipientType: "member", RecipientID: d.user, Type: "mentioned", Severity: "info",
				IssueID: issue.ID, Title: "race", Details: []byte("{}"),
			})
			return wrote(err)
		}},
		{"attachment", noFKAttachmentRef, func(ctx context.Context, d *noFKIssueDB, q *db.Queries, issue, spare db.Issue) (bool, error) {
			_, err := q.CreateAttachment(ctx, db.CreateAttachmentParams{
				ID: parseUUID(uuid.NewString()), WorkspaceID: d.ws, UploaderType: "member", UploaderID: d.user,
				Filename: "f", Url: "https://files.test/race", ContentType: "text/plain", SizeBytes: 1, IssueID: issue.ID,
			})
			return wrote(err)
		}},
		{"reaction", noFKReactionRef, func(ctx context.Context, d *noFKIssueDB, q *db.Queries, issue, spare db.Issue) (bool, error) {
			// The handler locks the issue first (LockIssueForWrite).
			if _, err := q.LockIssueForWrite(ctx, db.LockIssueForWriteParams{ID: issue.ID, WorkspaceID: d.ws}); err != nil {
				return wrote(err)
			}
			_, err := q.AddIssueReaction(ctx, db.AddIssueReactionParams{
				IssueID: issue.ID, WorkspaceID: d.ws, ActorType: "member", ActorID: d.user, Emoji: "+1",
			})
			return wrote(err)
		}},
		{"subscriber", noFKSubscriberRef, func(ctx context.Context, d *noFKIssueDB, q *db.Queries, issue, spare db.Issue) (bool, error) {
			n, err := q.AddIssueSubscriber(ctx, db.AddIssueSubscriberParams{IssueID: issue.ID, UserType: "member", UserID: d.user, Reason: "manual"})
			return n > 0, err
		}},
		{"label", noFKLabelRef, func(ctx context.Context, d *noFKIssueDB, q *db.Queries, issue, spare db.Issue) (bool, error) {
			row, err := q.AttachLabelToIssue(ctx, db.AttachLabelToIssueParams{IssueID: issue.ID, LabelID: label, WorkspaceID: d.ws})
			return row.Changed, err
		}},
		{"pull request link", noFKPullRequestRef, func(ctx context.Context, d *noFKIssueDB, q *db.Queries, issue, spare db.Issue) (bool, error) {
			n, err := q.LinkIssueToPullRequest(ctx, db.LinkIssueToPullRequestParams{IssueID: issue.ID, PullRequestID: pullRequest})
			return n > 0, err
		}},
		{"sub-issue", noFKParentRef, func(ctx context.Context, d *noFKIssueDB, q *db.Queries, issue, spare db.Issue) (bool, error) {
			var number int32
			if err := d.pool.QueryRow(ctx, `SELECT COALESCE(MAX(number), 0) + 1000 FROM issue WHERE workspace_id = $1`, d.ws).Scan(&number); err != nil {
				return false, err
			}
			_, err := q.CreateIssue(ctx, db.CreateIssueParams{
				WorkspaceID: d.ws, Title: "sub-issue", Status: "todo", Priority: "none",
				CreatorType: "member", CreatorID: d.user, ParentIssueID: issue.ID, Number: number,
			})
			return wrote(err)
		}},
		{"move under", noFKParentRef, func(ctx context.Context, d *noFKIssueDB, q *db.Queries, issue, spare db.Issue) (bool, error) {
			// The spare issue moves under the victim, the way an update that
			// changes only the parent writes it.
			_, err := q.UpdateIssue(ctx, db.UpdateIssueParams{
				ID: spare.ID, AssigneeType: spare.AssigneeType, AssigneeID: spare.AssigneeID,
				StartDate: spare.StartDate, DueDate: spare.DueDate, ProjectID: spare.ProjectID,
				Stage: spare.Stage, ParentIssueID: issue.ID,
			})
			return wrote(err)
		}},
	}
}

// testChildWriteWaitsForIssueDelete: a write that arrives while the issue is
// being deleted waits for the delete, then writes nothing, instead of leaving
// a row that names the deleted issue.
func testChildWriteWaitsForIssueDelete(t *testing.T, d *noFKIssueDB, writers []issueChildWriter) {
	for _, writer := range writers {
		t.Run(writer.name, func(t *testing.T) {
			ctx := t.Context()
			issue := d.issue(t, "deleted while "+writer.name+" waits")
			spare := d.issue(t, "spare")

			// The delete transaction, in the handler's order, up to the lock.
			tx, err := d.pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			qtx := d.h.Queries.WithTx(tx)
			if _, err := qtx.LockIssueForDelete(ctx, db.LockIssueForDeleteParams{ID: issue.ID, WorkspaceID: d.ws}); err != nil {
				t.Fatal(err)
			}

			var wg sync.WaitGroup
			var wroteRow bool
			var writeErr error
			writerPID := make(chan int32, 1)
			wg.Add(1)
			go func() {
				defer wg.Done()
				conn, err := d.pool.Acquire(ctx)
				if err != nil {
					writeErr = err
					close(writerPID)
					return
				}
				defer conn.Release()
				var pid int32
				if err := conn.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
					writeErr = err
					close(writerPID)
					return
				}
				writerPID <- pid
				wroteRow, writeErr = writer.write(ctx, d, db.New(conn), issue, spare)
			}()
			pid, ok := <-writerPID
			if !ok {
				wg.Wait()
				t.Fatalf("writer could not start: %v", writeErr)
			}
			waitForBlockedWriter(t, ctx, pid)

			if err := deleteIssueRows(ctx, qtx, issue); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			wg.Wait()

			if writeErr != nil {
				t.Fatalf("write after the issue was deleted: %v, want nothing written and no error", writeErr)
			}
			if wroteRow {
				t.Error("the write went through after the issue was deleted")
			}
			if n := d.fx.References(t, writer.ref, uuidToString(issue.ID)); n != 0 {
				t.Errorf("%d rows of %s name the deleted issue", n, writer.ref)
			}
		})
	}
}

// testIssueDeleteWaitsForChildWrite: a write that locked the issue first
// holds the delete until it commits; the delete then sees the new row and
// cleans it up.
func testIssueDeleteWaitsForChildWrite(t *testing.T, d *noFKIssueDB, writers []issueChildWriter) {
	for _, writer := range writers {
		t.Run(writer.name, func(t *testing.T) {
			ctx := t.Context()
			issue := d.issue(t, "deleted after "+writer.name)
			spare := d.issue(t, "spare")

			tx, err := d.pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			var writerPID int32
			if err := tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&writerPID); err != nil {
				t.Fatal(err)
			}
			if ok, err := writer.write(ctx, d, d.h.Queries.WithTx(tx), issue, spare); err != nil || !ok {
				t.Fatalf("write: wrote=%v err=%v", ok, err)
			}

			var wg sync.WaitGroup
			var deleteErr error
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, deleteErr = d.h.deleteIssuesAndCollectAttachmentURLs(ctx, []db.Issue{issue}, nil)
			}()
			waitForBackendBlockedBy(t, ctx, writerPID)
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			wg.Wait()

			if deleteErr != nil {
				var pgErr *pgconn.PgError
				if errors.As(deleteErr, &pgErr) && pgErr.Code == "23503" {
					t.Fatalf("a foreign key refused the delete (%v); this database must have none", deleteErr)
				}
				t.Fatalf("delete issue: %v", deleteErr)
			}
			if n := d.fx.References(t, writer.ref, uuidToString(issue.ID)); n != 0 {
				t.Errorf("%d rows of %s name the deleted issue", n, writer.ref)
			}
		})
	}
}

// A failed delete must preserve even the pages and issues processed before
// the failure. Use real lock waits to interrupt the delete at each boundary.
func TestDeleteIssues_RollsBackTaskHistory(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	prevPageSize := service.TaskDeletePageSize
	service.TaskDeletePageSize = 2
	t.Cleanup(func() { service.TaskDeletePageSize = prevPageSize })

	runtime := handlerTestRuntimeID(t)
	agent := dbfx.Agent(t, "Issue delete rollback agent", runtime)
	for _, tc := range []struct {
		name   string
		batch  bool
		cancel bool
	}{
		{name: "graph lock timeout"},
		{name: "cancel on second task page", cancel: true},
		{name: "timeout on second issue", batch: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			ids := []string{dbfx.Issue(t, "rollback")}
			if tc.batch {
				ids = append(ids, dbfx.Issue(t, "rollback batch"))
				slices.Sort(ids) // Match the delete's lock order.
			}
			var issues []db.Issue
			var issueIDs []pgtype.UUID
			var tasks []string
			for _, id := range ids {
				issue, err := testHandler.Queries.GetIssue(ctx, parseUUID(id))
				if err != nil {
					t.Fatal(err)
				}
				issues = append(issues, issue)
				issueIDs = append(issueIDs, issue.ID)
				dbfx.Comment(t, id, "keep this comment")
				for range 3 {
					task := dbfx.Task(t, agent, testutil.Cols{"issue_id": id, "runtime_id": runtime, "status": "completed"})
					dbfx.Insert(t, "task_message", testutil.Cols{"task_id": task, "seq": 1, "type": "text"})
					dbfx.Insert(t, "task_usage", testutil.Cols{"task_id": task, "model": "m"})
					tasks = append(tasks, task)
				}
			}

			holder, err := testPool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer holder.Rollback(ctx)
			q := testHandler.Queries.WithTx(holder)
			switch {
			case tc.cancel:
				// The highest task ID is alone on the second keyset page.
				_, err = holder.Exec(ctx, "SELECT id FROM agent_task_queue WHERE id = $1 FOR UPDATE", slices.Max(tasks))
			case tc.batch:
				_, err = q.LockIssueForDelete(ctx, db.LockIssueForDeleteParams{ID: issues[1].ID, WorkspaceID: issues[1].WorkspaceID})
			default:
				err = q.LockIssueBlockerGraph(ctx, issues[0].WorkspaceID)
			}
			if err != nil {
				t.Fatal(err)
			}

			if tc.cancel {
				deleteCtx, cancel := context.WithCancel(ctx)
				defer cancel()
				done := make(chan error, 1)
				go func() {
					_, err := testHandler.deleteIssueAndCollectAttachmentURLs(deleteCtx, issues[0], nil)
					done <- err
				}()
				waitForBackendBlockedBy(t, ctx, int32(holder.Conn().PgConn().PID()))
				cancel()
				if err := <-done; !errors.Is(err, context.Canceled) {
					t.Fatalf("delete error = %v, want cancellation", err)
				}
			} else {
				// Scope lock_timeout to a dedicated connection.
				cfg := testPool.Config().ConnConfig
				cfg.RuntimeParams["lock_timeout"] = "100ms"
				conn, err := pgx.ConnectConfig(ctx, cfg)
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close(ctx)
				h := &Handler{Queries: db.New(conn), TxStarter: conn}
				if tc.batch {
					_, err = h.deleteIssuesAndCollectAttachmentURLs(ctx, issues, issueIDs)
				} else {
					_, err = h.deleteIssueAndCollectAttachmentURLs(ctx, issues[0], nil)
				}
				var pgErr *pgconn.PgError
				if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
					t.Fatalf("delete error = %v, want lock timeout", err)
				}
			}
			if err := holder.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
			checks := []struct {
				query string
				ids   []string
			}{
				{"SELECT count(*) FROM issue WHERE id = ANY($1::uuid[])", ids},
				{"SELECT count(*) FROM comment WHERE issue_id = ANY($1::uuid[])", ids},
				{"SELECT count(*) FROM agent_task_queue WHERE id = ANY($1::uuid[])", tasks},
				{"SELECT count(*) FROM task_message WHERE task_id = ANY($1::uuid[])", tasks},
				{"SELECT count(*) FROM task_usage WHERE task_id = ANY($1::uuid[])", tasks},
			}
			for _, check := range checks {
				if n := dbfx.Count(t, check.query, check.ids); n != len(check.ids) {
					t.Errorf("%s after failed delete = %d, want %d", check.query, n, len(check.ids))
				}
			}

			if _, err := testHandler.deleteIssuesAndCollectAttachmentURLs(ctx, issues, issueIDs); err != nil {
				t.Fatalf("retry delete: %v", err)
			}
			for _, check := range checks {
				if n := dbfx.Count(t, check.query, check.ids); n != 0 {
					t.Errorf("%s after retry = %d, want 0", check.query, n)
				}
			}
		})
	}
}

// explainingDBTX explains the statement a query method would run instead of
// running it.
type explainingDBTX struct {
	db.DBTX
	plan string
}

func (d *explainingDBTX) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	rows, err := d.DBTX.Query(ctx, "EXPLAIN (COSTS OFF) "+sql, args...)
	if err != nil {
		return pgconn.CommandTag{}, err
	}
	lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
	d.plan = strings.Join(lines, "\n")
	return pgconn.CommandTag{}, err
}

// DeleteIssueDependents runs once per deleted issue under the graph lock, so
// every arm must be an index lookup. With sequential scans disabled the
// planner still picks one when no index serves an arm.
func TestDeleteIssueDependents_UsesAnIndexForEveryTable(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	issue := dbfx.Issue(t, "explained")
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SET LOCAL enable_seqscan = off"); err != nil {
		t.Fatal(err)
	}
	explain := &explainingDBTX{DBTX: tx}
	if err := db.New(explain).DeleteIssueDependents(ctx, db.DeleteIssueDependentsParams{
		ID: parseUUID(issue), WorkspaceID: parseUUID(testWorkspaceID),
	}); err != nil {
		t.Fatal(err)
	}
	if explain.plan == "" {
		t.Fatal("no plan captured")
	}
	if strings.Contains(explain.plan, "Seq Scan") {
		t.Errorf("DeleteIssueDependents scans a table:\n%s", explain.plan)
	}
}

// holdIssueDelete begins a transaction that holds issue FOR UPDATE, as the
// delete transaction does from LockIssueForDelete until it commits.
func holdIssueDelete(t *testing.T, issue db.Issue) (pgx.Tx, int32) {
	t.Helper()
	ctx := t.Context()
	holder, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { holder.Rollback(context.Background()) })
	var pid int32
	if err := holder.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	if _, err := testHandler.Queries.WithTx(holder).LockIssueForDelete(ctx, db.LockIssueForDeleteParams{
		ID: issue.ID, WorkspaceID: issue.WorkspaceID,
	}); err != nil {
		t.Fatal(err)
	}
	return holder, pid
}

// An update that moves an issue under a parent that is being deleted waits for
// the delete and writes nothing (UpdateIssue's FOR KEY SHARE on the parent).
// The response says the parent is gone, not that the issue changed under the
// caller (409) or that the server failed.
func TestUpdateIssue_ParentDeletedWhileTheUpdateWaits(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	for _, withRevision := range []bool{true, false} {
		t.Run(fmt.Sprintf("expected_revision=%v", withRevision), func(t *testing.T) {
			ctx := t.Context()
			childID := createTestIssue(t, "moved under a parent being deleted", "todo", "low")
			t.Cleanup(func() { deleteTestIssue(t, childID) })
			parentID := createTestIssue(t, "parent deleted during the move", "todo", "low")
			t.Cleanup(func() { deleteTestIssue(t, parentID) })
			child, err := testHandler.Queries.GetIssue(ctx, parseUUID(childID))
			if err != nil {
				t.Fatal(err)
			}
			parent, err := testHandler.Queries.GetIssue(ctx, parseUUID(parentID))
			if err != nil {
				t.Fatal(err)
			}

			holder, holderPID := holdIssueDelete(t, parent)
			body := map[string]any{"parent_issue_id": parentID}
			if withRevision {
				body["expected_revision"] = child.Revision
			}
			w := httptest.NewRecorder()
			done := make(chan struct{})
			go func() {
				defer close(done)
				testHandler.UpdateIssue(w, withURLParam(newRequest(http.MethodPut, "/api/issues/"+childID, body), "id", childID))
			}()
			waitForBackendBlockedBy(t, ctx, holderPID)
			if err := deleteIssueRows(ctx, testHandler.Queries.WithTx(holder), parent); err != nil {
				t.Fatal(err)
			}
			if err := holder.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			<-done

			if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "parent issue not found") {
				t.Fatalf("update = %d %s, want 400 parent issue not found", w.Code, w.Body.String())
			}
			after, err := testHandler.Queries.GetIssue(ctx, child.ID)
			if err != nil {
				t.Fatal(err)
			}
			if after.ParentIssueID.Valid || after.Revision != child.Revision {
				t.Errorf("the issue changed: parent %v, revision %d -> %d", after.ParentIssueID.Valid, child.Revision, after.Revision)
			}
		})
	}
}

// A sub-issue created under a parent that is being deleted waits for the delete
// and writes nothing (CreateIssue's FOR KEY SHARE on the parent). The sub-issue
// takes its parent's project, which still exists, so the response must name the
// parent rather than the project.
func TestCreateIssue_ParentDeletedWhileTheCreateWaits(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	var projectID string
	if err := testPool.QueryRow(ctx,
		`INSERT INTO project (workspace_id, title) VALUES ($1, 'parent deleted during a create') RETURNING id`,
		testWorkspaceID,
	).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testPool.Exec(context.Background(), `DELETE FROM project WHERE id = $1`, projectID) })
	parentID := createTestIssue(t, "parent deleted during a create", "todo", "low")
	t.Cleanup(func() { deleteTestIssue(t, parentID) })
	if _, err := testPool.Exec(ctx, `UPDATE issue SET project_id = $2 WHERE id = $1`, parentID, projectID); err != nil {
		t.Fatal(err)
	}
	parent, err := testHandler.Queries.GetIssue(ctx, parseUUID(parentID))
	if err != nil {
		t.Fatal(err)
	}

	holder, holderPID := holdIssueDelete(t, parent)
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		testHandler.CreateIssue(w, newRequest(http.MethodPost, "/api/issues?workspace_id="+testWorkspaceID, map[string]any{
			"title": "sub-issue of a parent being deleted", "status": "todo", "priority": "low", "parent_issue_id": parentID,
		}))
	}()
	waitForBackendBlockedBy(t, ctx, holderPID)
	if err := deleteIssueRows(ctx, testHandler.Queries.WithTx(holder), parent); err != nil {
		t.Fatal(err)
	}
	if err := holder.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	<-done

	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "parent issue not found") {
		t.Fatalf("create = %d %s, want 400 parent issue not found", w.Code, w.Body.String())
	}
	var left int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM issue WHERE project_id = $1`, projectID).Scan(&left); err != nil {
		t.Fatal(err)
	} else if left != 0 {
		t.Errorf("the create left %d issue(s) in the project", left)
	}
}

// If another delete wins the graph lock and removes an issue, skip that
// issue as missing and delete the rest of the batch.
func TestBatchDeleteIssues_SkipsAnIssueDeletedWhileItWaited(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	runtime := handlerTestRuntimeID(t)
	agent := dbfx.Agent(t, "Batch delete race agent", runtime)
	goneID := createTestIssue(t, "deleted by the other request", "todo", "low")
	t.Cleanup(func() { deleteTestIssue(t, goneID) })
	keptID := createTestIssue(t, "deleted by the batch", "todo", "low")
	t.Cleanup(func() { deleteTestIssue(t, keptID) })
	task := dbfx.Task(t, agent, testutil.Cols{"issue_id": keptID, "runtime_id": runtime, "status": "completed"})
	gone, err := testHandler.Queries.GetIssue(ctx, parseUUID(goneID))
	if err != nil {
		t.Fatal(err)
	}

	// The other request's delete transaction: graph lock, then the issue.
	other, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Rollback(ctx)
	var otherPID int32
	if err := other.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&otherPID); err != nil {
		t.Fatal(err)
	}
	oq := testHandler.Queries.WithTx(other)
	if err := oq.LockIssueBlockerGraph(ctx, gone.WorkspaceID); err != nil {
		t.Fatal(err)
	}
	if _, err := oq.LockIssueForDelete(ctx, db.LockIssueForDeleteParams{ID: gone.ID, WorkspaceID: gone.WorkspaceID}); err != nil {
		t.Fatal(err)
	}
	if err := deleteIssueRows(ctx, oq, gone); err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		testHandler.BatchDeleteIssues(w, newRequest("POST", "/api/issues/batch-delete", map[string]any{
			"issue_ids": []string{goneID, keptID},
		}))
	}()
	waitForBackendBlockedBy(t, ctx, otherPID)
	if err := other.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	<-done

	if w.Code != http.StatusOK {
		t.Fatalf("batch delete = %d %s, want 200", w.Code, w.Body.String())
	}
	var resp struct {
		Deleted int                `json:"deleted"`
		Results []batchIssueResult `json:"results"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Deleted != 1 {
		t.Errorf("deleted = %d, want 1", resp.Deleted)
	}
	for _, result := range resp.Results {
		switch result.IssueID {
		case goneID:
			if result.Outcome != batchOutcomeSkipped || result.Code != "not_found" {
				t.Errorf("issue the other request deleted: %+v, want skipped not_found", result)
			}
		case keptID:
			if result.Outcome != batchOutcomeDeleted {
				t.Errorf("issue the batch deleted: %+v", result)
			}
		}
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM issue WHERE id = ANY($1::uuid[])`, []string{goneID, keptID}); n != 0 {
		t.Errorf("%d issues left", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id = $1`, task); n != 0 {
		t.Error("the batch's issue went but its task stayed")
	}
}

// Deleting an issue's comments, attachments, reactions and labels fires the
// wakeup capture triggers. DeleteIssueDependents clears the issue's wakeups in
// the same statement, so the triggers record nothing for an issue that is
// going away.
func TestDeleteIssueDependents_RecordsNoWakeupEvents(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	runtime := handlerTestRuntimeID(t)
	agent := dbfx.Agent(t, "Wakeup capture agent", runtime)
	issueID := createTestIssue(t, "deleted with an event wakeup", "todo", "low")
	t.Cleanup(func() { deleteTestIssue(t, issueID) })
	issue, err := testHandler.Queries.GetIssue(ctx, parseUUID(issueID))
	if err != nil {
		t.Fatal(err)
	}
	wakeupID := dbfx.Insert(t, "issue_wakeup", testutil.Cols{
		"id": testutil.Raw("gen_random_uuid()"), "workspace_id": testWorkspaceID, "issue_id": issueID,
		"agent_id": agent, "created_by": testUserID, "instruction": "wake on comments",
		"kind": "event", "mode": "continuous",
		"event_types": testutil.Raw("ARRAY['comment.deleted','reaction.removed','attachment.detached']"),
	})
	root := dbfx.Comment(t, issueID, "root")
	dbfx.Comment(t, issueID, "reply", testutil.Cols{"parent_id": root})
	dbfx.Insert(t, "comment_reaction", testutil.Cols{
		"comment_id": root, "workspace_id": testWorkspaceID, "actor_type": "member", "actor_id": testUserID, "emoji": "+1",
	})

	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := testHandler.Queries.WithTx(tx).DeleteIssueDependents(ctx, db.DeleteIssueDependentsParams{
		ID: issue.ID, WorkspaceID: issue.WorkspaceID,
	}); err != nil {
		t.Fatal(err)
	}
	// Receipt cleanup is part of the delete statement. Any receipt written
	// by an AFTER trigger would remain for this wakeup after it returns.
	// The statistics view can retain counts from earlier work on this connection.
	var receipts int64
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM issue_wakeup_receipt WHERE wakeup_id = $1`, parseUUID(wakeupID)).Scan(&receipts); err != nil {
		t.Fatal(err)
	}
	if receipts != 0 {
		t.Errorf("the delete recorded %d wakeup events for the issue it deletes", receipts)
	}
}

// Hold the last issue's transcript until the request is cancelled. At this
// point the delete has already processed the active runs, even for a batch.
func TestDeleteIssueRollsBackActiveRuns(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	runtime := handlerTestRuntimeID(t)
	agent := dbfx.Agent(t, "Issue delete active runs", runtime)
	autopilot := dbfx.Insert(t, "autopilot", testutil.Cols{
		"workspace_id": testWorkspaceID, "title": "Issue delete", "assignee_id": agent,
		"created_by_type": "member", "created_by_id": testUserID,
	})
	for _, kind := range []string{"single", "batch"} {
		t.Run(kind, func(t *testing.T) {
			ids := []string{dbfx.Issue(t, "First issue")}
			if kind == "batch" {
				ids = append(ids, dbfx.Issue(t, "Second issue"))
				slices.Sort(ids)
			}
			var tasks, runs []string
			for _, id := range ids {
				tasks = append(tasks, dbfx.Task(t, agent, testutil.Cols{
					"issue_id": id, "runtime_id": runtime, "status": "running",
				}))
				runs = append(runs, dbfx.Insert(t, "autopilot_run", testutil.Cols{
					"autopilot_id": autopilot, "source": "manual", "status": "issue_created", "issue_id": id,
				}))
			}
			last := tasks[len(tasks)-1]
			dbfx.Insert(t, "task_message", testutil.Cols{"task_id": last, "seq": 1, "type": "text"})
			holder, err := testPool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer holder.Rollback(ctx)
			if _, err := holder.Exec(ctx, "SELECT id FROM task_message WHERE task_id=$1 FOR UPDATE", last); err != nil {
				t.Fatal(err)
			}

			bus := events.New()
			h := New(testHandler.Queries, testPool, realtime.NewHub(), bus, nil, nil, nil, analytics.NoopClient{}, Config{})
			recorder := &terminalWakeupRecorder{}
			h.TaskService.TerminalWakeup = recorder
			notified := make(map[string]int)
			bus.Subscribe(protocol.EventTaskCancelled, func(e events.Event) {
				if e.WorkspaceID == testWorkspaceID {
					notified[e.TaskID]++
				}
			})
			remove := func(ctx context.Context) int {
				w := httptest.NewRecorder()
				if kind == "single" {
					req := withURLParam(newRequest(http.MethodDelete, "/api/issues/"+ids[0], nil).WithContext(ctx), "id", ids[0])
					h.DeleteIssue(w, req)
				} else {
					req := newRequest(http.MethodPost, "/api/issues/batch-delete", map[string]any{"issue_ids": ids})
					h.BatchDeleteIssues(w, req.WithContext(ctx))
				}
				return w.Code
			}
			reqCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			done := make(chan int, 1)
			go func() { done <- remove(reqCtx) }()
			waitForBackendBlockedBy(t, ctx, int32(holder.Conn().PgConn().PID()))
			cancel()
			if code := <-done; code != http.StatusInternalServerError {
				t.Fatalf("interrupted delete returned %d", code)
			}
			if err := holder.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
			if n := dbfx.Count(t, "SELECT count(*) FROM issue WHERE id=ANY($1::uuid[])", ids); n != len(ids) {
				t.Errorf("retained %d/%d issues", n, len(ids))
			}
			if n := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE id=ANY($1::uuid[]) AND status='running'", tasks); n != len(tasks) {
				t.Errorf("still running: %d/%d", n, len(tasks))
			}
			if n := dbfx.Count(t, "SELECT count(*) FROM autopilot_run WHERE id=ANY($1::uuid[]) AND status='issue_created' AND issue_id IS NOT NULL", runs); n != len(runs) {
				t.Errorf("still linked and active: %d/%d", n, len(runs))
			}
			if len(recorder.terminal) != 0 || len(notified) != 0 {
				t.Errorf("sent %d terminal hints and %d cancellations before commit", len(recorder.terminal), len(notified))
			}
			if code := remove(ctx); code != http.StatusOK && code != http.StatusNoContent {
				t.Fatalf("retry delete returned %d", code)
			}
			if n := dbfx.Count(t, "SELECT count(*) FROM autopilot_run WHERE id=ANY($1::uuid[]) AND status='failed' AND issue_id IS NULL", runs); n != len(runs) {
				t.Errorf("failed and detached after retry: %d/%d", n, len(runs))
			}
			for _, id := range tasks {
				if notified[id] != 1 {
					t.Errorf("cancellation events for %s after retry: %d, want 1", id, notified[id])
				}
			}
			if len(recorder.terminal) != len(tasks) {
				t.Errorf("terminal hints after retry: %d, want %d", len(recorder.terminal), len(tasks))
			}
		})
	}
}
