package handler

import (
	"context"
	"net/http"
	"sync"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/projectaccess"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// requestReads keeps, for one request, reads that several steps of the
// request would otherwise each repeat: the caller's hidden projects, the
// workspace row and an issue's blockers (MUL-11329). A handler opts in with
// withRequestReads; without it every lookup reads the database as before.
//
// Only read-only handlers may opt in: a handler that changes project access
// or blockers and then reads them again must see its own write.
type requestReads struct {
	hiddenByWorkspace requestMemo[pgtype.UUID, projectaccess.Hidden]
	workspaceByID     requestMemo[pgtype.UUID, db.Workspace]
	blockersByIssue   requestMemo[issueKey, blockerRead]
}

type issueKey struct{ workspaceID, issueID pgtype.UUID }

type blockerRead struct {
	rows []db.ListIssueBlockersRow
	err  error
}

type requestReadsKey struct{}

// withRequestReads gives the rest of the request one requestReads. Install it
// before withBlockerViewer, whose saved request must carry it too.
func withRequestReads(r *http.Request) *http.Request {
	if requestReadsFrom(r.Context()) != nil {
		return r
	}
	return r.WithContext(context.WithValue(r.Context(), requestReadsKey{}, &requestReads{}))
}

// requestReadsFrom returns the request's requestReads, or nil. The accessors
// below accept nil and then return a nil memo, which keeps nothing.
func requestReadsFrom(ctx context.Context) *requestReads {
	m, _ := ctx.Value(requestReadsKey{}).(*requestReads)
	return m
}

func (r *requestReads) hidden() *requestMemo[pgtype.UUID, projectaccess.Hidden] {
	if r == nil {
		return nil
	}
	return &r.hiddenByWorkspace
}

func (r *requestReads) workspaces() *requestMemo[pgtype.UUID, db.Workspace] {
	if r == nil {
		return nil
	}
	return &r.workspaceByID
}

func (r *requestReads) blockers() *requestMemo[issueKey, blockerRead] {
	if r == nil {
		return nil
	}
	return &r.blockersByIssue
}

// requestMemo is one kind of read a request keeps. The zero value is ready to
// use; a nil one keeps nothing.
type requestMemo[K comparable, V any] struct {
	mu sync.Mutex
	m  map[K]V
}

func (m *requestMemo[K, V]) get(key K) (V, bool) {
	var value V
	if m == nil {
		return value, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	value, ok := m.m[key]
	return value, ok
}

func (m *requestMemo[K, V]) set(key K, value V) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.m == nil {
		m.m = map[K]V{}
	}
	m.m[key] = value
}

// getWorkspace reads a workspace row once per request that keeps
// requestReads.
func (h *Handler) getWorkspace(ctx context.Context, id pgtype.UUID) (db.Workspace, error) {
	reads := requestReadsFrom(ctx).workspaces()
	if ws, ok := reads.get(id); ok {
		return ws, nil
	}
	ws, err := h.Queries.GetWorkspace(ctx, id)
	if err != nil {
		return db.Workspace{}, err
	}
	reads.set(id, ws)
	return ws, nil
}

// issueDetailReads are the issue detail's reads that depend on nothing but the
// issue itself.
type issueDetailReads struct {
	sourceContext     db.IssueSourceContext
	sourceContextErr  error
	dependents        []db.ListIssueDependentsRow
	dependentsErr     error
	labels            []db.ListLabelsForIssuesRow
	labelsErr         error
	reactions         []db.IssueReaction
	reactionsErr      error
	attachments       []db.Attachment
	attachmentsErr    error
	subIssueLayout    db.GetSubIssueLayoutRow
	subIssueLayoutErr error
}

// readIssueDetail sends the issue detail's independent reads in one round
// trip. The issue's blockers go to requestReads, where the status filler's
// blocker projection finds them.
//
// The source context comes first: a failed statement ends the batch, and the
// source context is the one read whose failure fails the request, so a
// failure in an optional read never takes it down.
//
// Reads whose field the response will not carry are skipped entirely: a caller
// that projects fields out passes the needs it actually has, so the batch does
// not load rows the response would drop.
func (h *Handler) readIssueDetail(ctx context.Context, issue db.Issue, hidden projectaccess.Hidden, needs issueDetailReadNeeds) issueDetailReads {
	var d issueDetailReads
	var blockers blockerRead
	ids := []pgtype.UUID{issue.ID}
	b := newReadBatch(h.Queries)
	if needs.SourceContext {
		queueRead(b, &d.sourceContext, &d.sourceContextErr, func(ctx context.Context, q *db.Queries) (db.IssueSourceContext, error) {
			return q.GetIssueSourceContextByIssue(ctx, db.GetIssueSourceContextByIssueParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID})
		})
	}
	queueRead(b, &blockers.rows, &blockers.err, func(ctx context.Context, q *db.Queries) ([]db.ListIssueBlockersRow, error) {
		return listIssueBlockersForIssue(ctx, q, issue.WorkspaceID, issue.ID)
	})
	if needs.Dependents {
		queueRead(b, &d.dependents, &d.dependentsErr, func(ctx context.Context, q *db.Queries) ([]db.ListIssueDependentsRow, error) {
			return q.ListIssueDependents(ctx, db.ListIssueDependentsParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID})
		})
	}
	if needs.Labels {
		queueRead(b, &d.labels, &d.labelsErr, func(ctx context.Context, q *db.Queries) ([]db.ListLabelsForIssuesRow, error) {
			return q.ListLabelsForIssues(ctx, db.ListLabelsForIssuesParams{IssueIds: ids, WorkspaceID: issue.WorkspaceID})
		})
	}
	if needs.Reactions {
		queueRead(b, &d.reactions, &d.reactionsErr, func(ctx context.Context, q *db.Queries) ([]db.IssueReaction, error) {
			return q.ListIssueReactions(ctx, issue.ID)
		})
	}
	if needs.Attachments {
		queueRead(b, &d.attachments, &d.attachmentsErr, func(ctx context.Context, q *db.Queries) ([]db.Attachment, error) {
			return q.ListAttachmentsByIssue(ctx, db.ListAttachmentsByIssueParams{IssueID: issue.ID, WorkspaceID: issue.WorkspaceID})
		})
	}
	if needs.SubIssueLayout {
		queueRead(b, &d.subIssueLayout, &d.subIssueLayoutErr, func(ctx context.Context, q *db.Queries) (db.GetSubIssueLayoutRow, error) {
			return q.GetSubIssueLayout(ctx, db.GetSubIssueLayoutParams{WorkspaceID: issue.WorkspaceID, ParentIssueID: issue.ID, HiddenProjectIds: hidden.Param()})
		})
	}
	b.send(ctx)
	requestReadsFrom(ctx).blockers().set(issueKey{issue.WorkspaceID, issue.ID}, blockers)
	return d
}

// issueDetailReadNeeds selects which optional issue-detail reads a request
// needs. The default for an unprojected detail read is everything but the
// opt-in SubIssueLayout.
type issueDetailReadNeeds struct {
	SourceContext bool
	Reactions     bool
	Dependents    bool
	Labels        bool
	Attachments   bool
	// SubIssueLayout is opt-in: only the issue page lays out from it.
	SubIssueLayout bool
}

func allIssueDetailReadNeeds() issueDetailReadNeeds {
	return issueDetailReadNeeds{SourceContext: true, Reactions: true, Dependents: true, Labels: true, Attachments: true}
}
