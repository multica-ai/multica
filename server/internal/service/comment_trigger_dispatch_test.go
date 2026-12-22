package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// A run that posted nothing gets its final output saved as a comment, and only
// that comment is dispatched. When the server cannot tell whether the run
// already commented or recorded no_action, the output is still shown but starts
// nobody: its mentions may have been dispatched already.
func TestCompleteTaskDispatchesSynthesizedComment(t *testing.T) {
	for _, tc := range []struct {
		name, failOn   string
		wantDispatched int
	}{
		{"final output", "", 1},
		{"already-commented check fails", "-- name: HasAgentCommentedSince :one", 0},
		{"no_action check fails", "-- name: HasSquadLeaderNoActionEvaluationForTask :one", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, owner := newPrincipalFixture(t)
			issue := f.Issue(t, "synthesized comment dispatch")
			agent := f.privateAgentOwnedBy(t, owner, "dispatch")
			f.Cleanup(t, "DELETE FROM comment WHERE issue_id=$1", issue)
			var runtimeID string
			f.QueryRow(t, "SELECT runtime_id FROM agent WHERE id=$1", agent).Scan(&runtimeID)
			task := f.Task(t, agent, testutil.Cols{
				"runtime_id": runtimeID, "issue_id": issue, "status": "running",
				"started_at": testutil.Raw("now() - interval '1 minute'"),
			})

			svc := f.svc.TaskSvc
			if tc.failOn != "" {
				svc.Queries = db.New(failNamedQueryDBTX{DBTX: f.Pool, failOn: tc.failOn})
			}
			var dispatched []db.Comment
			svc.CommentTriggers = commentTriggerRecorder(func(_ context.Context, gotIssue db.Issue, gotComment db.Comment) {
				if gotIssue.ID != parseTestUUID(t, issue) {
					t.Errorf("dispatched issue %v, want %s", gotIssue.ID, issue)
				}
				dispatched = append(dispatched, gotComment)
			})
			if _, err := svc.CompleteTask(t.Context(), parseTestUUID(t, task), []byte(`{"output":"final output"}`), "", "", "", false, "", ""); err != nil {
				t.Fatalf("CompleteTask: %v", err)
			}

			if n := f.Count(t, "SELECT count(*) FROM comment WHERE issue_id=$1 AND type='comment' AND content='final output'", issue); n != 1 {
				t.Fatalf("saved %d final output comments, want 1", n)
			}
			if len(dispatched) != tc.wantDispatched {
				t.Fatalf("dispatched %d comments, want %d", len(dispatched), tc.wantDispatched)
			}
			if tc.wantDispatched == 1 {
				if got := dispatched[0]; got.Type != "comment" || got.AuthorID != parseTestUUID(t, agent) || got.Content != "final output" {
					t.Fatalf("dispatched %+v, want the agent's final output comment", got)
				}
			}
		})
	}
}

// A failure notice is not something the agent wrote. Error text can contain a
// mention, and it must not start anyone.
func TestSystemAgentCommentIsNotDispatched(t *testing.T) {
	f, owner := newPrincipalFixture(t)
	issue := f.Issue(t, "system comment is not dispatched")
	agent := f.privateAgentOwnedBy(t, owner, "system-notice")
	f.Cleanup(t, "DELETE FROM comment WHERE issue_id=$1", issue)
	f.svc.TaskSvc.CommentTriggers = commentTriggerRecorder(func(context.Context, db.Issue, db.Comment) {
		t.Error("a system comment was dispatched")
	})
	f.svc.TaskSvc.createAgentComment(t.Context(), parseTestUUID(t, issue), parseTestUUID(t, agent),
		"run failed: [@Agent](mention://agent/"+agent+")", "system", pgtype.UUID{}, pgtype.UUID{})
	if n := f.Count(t, "SELECT count(*) FROM comment WHERE issue_id=$1 AND type='system'", issue); n != 1 {
		t.Fatalf("saved %d system comments, want 1", n)
	}
}

// commentTriggerRecorder adapts a function to the CommentTriggerDispatcher
// port so a test can observe the dispatch without a Handler.
type commentTriggerRecorder func(ctx context.Context, issue db.Issue, comment db.Comment)

func (r commentTriggerRecorder) DispatchSynthesizedCommentTriggers(ctx context.Context, issue db.Issue, comment db.Comment) {
	r(ctx, issue, comment)
}

// failNamedQueryDBTX fails the single-row sqlc query whose header is failOn and
// passes everything else through.
type failNamedQueryDBTX struct {
	db.DBTX
	failOn string
}

func (f failNamedQueryDBTX) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if strings.Contains(sql, f.failOn) {
		return failedRow{}
	}
	return f.DBTX.QueryRow(ctx, sql, args...)
}

type failedRow struct{}

func (failedRow) Scan(...any) error { return errors.New("database unavailable") }
