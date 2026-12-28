package handler

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// faultyBatches sends batches to the pool, after making the named statement
// fail on the server (division by zero) or cancelling the request first.
type faultyBatches struct {
	*pgxpool.Pool
	fail   string
	cancel context.CancelFunc
}

func (p faultyBatches) SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults {
	for _, qq := range b.QueuedQueries {
		if sqlcName(qq.SQL) == p.fail {
			qq.SQL, qq.Arguments = "SELECT 1/0", nil
		}
	}
	if p.cancel != nil {
		p.cancel()
	}
	return p.Pool.SendBatch(ctx, b)
}

type batchReads struct {
	workspace    db.Workspace
	workspaceErr error
	context      db.IssueSourceContext
	contextErr   error
	reactions    []db.IssueReaction
	reactionsErr error
}

func queueThreeReads(b *readBatch, issueID pgtype.UUID, out *batchReads) {
	queueRead(b, &out.workspace, &out.workspaceErr, func(ctx context.Context, q *db.Queries) (db.Workspace, error) {
		return q.GetWorkspace(ctx, parseUUID(testWorkspaceID))
	})
	queueRead(b, &out.context, &out.contextErr, func(ctx context.Context, q *db.Queries) (db.IssueSourceContext, error) {
		return q.GetIssueSourceContextByIssue(ctx, db.GetIssueSourceContextByIssueParams{WorkspaceID: parseUUID(testWorkspaceID), IssueID: issueID})
	})
	queueRead(b, &out.reactions, &out.reactionsErr, func(ctx context.Context, q *db.Queries) ([]db.IssueReaction, error) {
		return q.ListIssueReactions(ctx, issueID)
	})
}

func TestReadBatchAnswersEachReadInOneRoundTrip(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	issueID := parseUUID(dbfx.Issue(t, "read batch"))
	dbfx.Insert(t, "issue_reaction", testutil.Cols{
		"issue_id": uuidToString(issueID), "workspace_id": testWorkspaceID, "actor_type": "member", "actor_id": testUserID, "emoji": "+1",
	})

	for _, tc := range []struct {
		name  string
		trips int
		via   func(*roundTripSpy) db.DBTX
	}{
		{"batch", 1, func(s *roundTripSpy) db.DBTX { return s }},
		// A connection that cannot batch runs each read on its own.
		{"no batch support", 3, func(s *roundTripSpy) db.DBTX { return struct{ db.DBTX }{s} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spy := &roundTripSpy{pool: testPool}
			var out batchReads
			b := newReadBatch(db.New(tc.via(spy)))
			queueThreeReads(b, issueID, &out)
			b.send(t.Context())

			if trips := spy.take(); len(trips) != tc.trips {
				t.Fatalf("round trips = %v, want %d", trips, tc.trips)
			}
			if out.workspaceErr != nil || uuidToString(out.workspace.ID) != testWorkspaceID {
				t.Fatalf("workspace = %v, %v", out.workspace.ID, out.workspaceErr)
			}
			if !errors.Is(out.contextErr, pgx.ErrNoRows) {
				t.Fatalf("missing source context error = %v, want pgx.ErrNoRows", out.contextErr)
			}
			if out.reactionsErr != nil || len(out.reactions) != 1 || out.reactions[0].Emoji != "+1" {
				t.Fatalf("reactions = %v, %v", out.reactions, out.reactionsErr)
			}
		})
	}
}

func TestReadBatchFailureFailsTheReadsAfterIt(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	issueID := parseUUID(dbfx.Issue(t, "read batch failure"))
	var out batchReads
	b := newReadBatch(db.New(faultyBatches{Pool: testPool, fail: "GetIssueSourceContextByIssue"}))
	queueThreeReads(b, issueID, &out)
	b.send(t.Context())

	if out.workspaceErr != nil || uuidToString(out.workspace.ID) != testWorkspaceID {
		t.Fatalf("read before the failure = %v, %v", out.workspace.ID, out.workspaceErr)
	}
	var pgErr *pgconn.PgError
	if !errors.As(out.contextErr, &pgErr) || pgErr.Code != "22012" {
		t.Fatalf("failed read error = %v, want the statement's division_by_zero", out.contextErr)
	}
	if out.reactionsErr == nil || out.reactions != nil {
		t.Fatalf("read after the failure = %v, %v, want an error", out.reactions, out.reactionsErr)
	}
}

// The batched detail reads keep GetIssue's failure answers: a failed optional
// read leaves its part out, a failed source context is a 500, and a client
// that went away gets 499 rather than either.
func TestGetIssueBatchFailures(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	issueID := dbfx.Issue(t, "batch failures")
	for _, tc := range []struct {
		name, fail string
		cancel     bool
		status     int
	}{
		{"optional read", "ListLabelsForIssues", false, http.StatusOK},
		{"source context", "GetIssueSourceContextByIssue", false, http.StatusInternalServerError},
		{"client gone", "", true, 499},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := withURLParam(newRequest(http.MethodGet, "/api/issues/"+issueID, nil), "id", issueID)
			ctx, cancel := context.WithCancel(req.Context())
			defer cancel()
			fault := faultyBatches{Pool: testPool, fail: tc.fail}
			if tc.cancel {
				fault.cancel = cancel
			}
			h := *testHandler
			h.Queries = db.New(fault)
			resp := testutil.Call(t, h.GetIssue, req.WithContext(ctx)).Want(tc.status)
			if tc.status != http.StatusOK {
				return
			}
			var body IssueResponse
			resp.JSON(&body)
			// Labels and every read after them in the batch are left out;
			// the dependents, read before them, are still there.
			if body.Labels == nil || len(*body.Labels) != 0 || body.Blocking == nil {
				t.Fatalf("detail after a failed label read = labels %v blocking %v", body.Labels, body.Blocking)
			}
		})
	}
}
