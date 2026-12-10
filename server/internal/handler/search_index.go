package handler

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Local search index sync (MUL-7754).
//
// Web and Desktop keep a per-workspace copy of issue, comment, and project text
// and search it locally. A client bootstraps with GET /manifest (which pins the
// snapshot the copy starts from) followed by GET /snapshot pages, then catches
// up with POST /changes. Catch-up reads search_index_change (migration 561):
// an entity is returned when its latest write committed in the target snapshot
// but not in the snapshot the client already holds. Comparing xids against
// pg_snapshot values is exact under any commit order and is not held back by
// long-running transactions elsewhere in the database.
//
// Every read runs on the primary: a replica would hand out a snapshot and rows
// from different points in time, and the difference would be lost silently.
const (
	searchIndexSnapshotDefaultLimit = 200
	searchIndexSnapshotMaxLimit     = 500
	searchIndexChangesDefaultLimit  = 500
	searchIndexChangesMaxLimit      = 1000
	// A pg_snapshot lists every in-progress xid, so its text grows with write
	// concurrency. This bounds a cursor far above any realistic snapshot.
	searchIndexCursorMaxBytes = 256 << 10
	searchIndexCursorVersion  = 1
	searchIndexStatementLimit = 15 * time.Second
	// searchIndexAccessRules numbers the rules that decide which projects a
	// caller may see, and goes up whenever they get stricter. Such a change
	// writes no search_index_change row, so a copy built before it keeps
	// content its holder may no longer read; a cursor carries the number it
	// was issued under so that copy can be told to rebuild.
	//
	//	1: a private project is visible to its member list only. Before this,
	//	   workspace owners and admins saw every private project (MUL-9284).
	searchIndexAccessRules = 1
)

// searchIndexBootstrapSlots bounds the manifest and snapshot reads one API
// process runs at once. Every client builds its first copy with these, and they
// all start together right after a release or an outage; without a bound that
// herd would take most of the connection pool. Callers that cannot get a slot
// soon answer 503 with Retry-After, and clients back off with jitter.
var searchIndexBootstrapSlots = make(chan struct{}, 4)

// searchIndexChangesSlots bounds the catch-ups one API process runs at once.
// A catch-up is usually a handful of small rows, but every open client asks
// for one after each burst of writes, and the pages it reads are held in
// memory while they are encoded. A slot is taken before the read transaction
// opens, so a caller waiting for one never holds a database connection.
var searchIndexChangesSlots = make(chan struct{}, 16)

// searchIndexOversizedSlots bounds the catch-up pages that carry one entity
// larger than the page budget (descriptions and comments from before content
// limits existed can be many MiB). Such a page is still served, alone, so the
// cursor advances; callers that find both slots taken answer 503 at once
// instead of waiting while their read transaction holds a connection.
var searchIndexOversizedSlots = make(chan struct{}, 2)

// searchIndexChangesPageBytes is the estimated text one catch-up page may
// carry. Pages used to be bounded by entity count only, so a run of large
// comments could put gigabytes into one response.
var searchIndexChangesPageBytes int64 = 4 << 20

// searchIndexEntityOverhead approximates the encoded fields around an entity's
// text: ids, timestamps, status, labels, blockers.
const searchIndexEntityOverhead = 1 << 10

var searchIndexSlotWait = 2 * time.Second

var errSearchIndexBusy = errors.New("search index is busy")

func acquireSearchIndexBootstrapSlot(ctx context.Context) (release func(), ok bool) {
	return acquireSearchIndexSlot(ctx, searchIndexBootstrapSlots)
}

func acquireSearchIndexSlot(ctx context.Context, slots chan struct{}) (release func(), ok bool) {
	timer := time.NewTimer(searchIndexSlotWait)
	defer timer.Stop()
	select {
	case slots <- struct{}{}:
		return func() { <-slots }, true
	case <-timer.C:
		return nil, false
	case <-ctx.Done():
		return nil, false
	}
}

func tryAcquireSearchIndexSlot(slots chan struct{}) (release func(), ok bool) {
	select {
	case slots <- struct{}{}:
		return func() { <-slots }, true
	default:
		return nil, false
	}
}

// fitSearchIndexChangesPage keeps the longest prefix of changes whose estimated
// encoded size fits the budget, and always the first change, so every catch-up
// advances even past an entity larger than the budget. It returns the size of
// what it kept and whether it dropped any. Each entity's stored size gets a
// tenth more for JSON escaping and its encoded fields; the budget is an
// estimate, not a hard cap on the encoded page.
func fitSearchIndexChangesPage(changes []db.ListSearchIndexChangesRow, budget int64) ([]db.ListSearchIndexChangesRow, int64, bool) {
	var total int64
	for i, c := range changes {
		size := c.StoredBytes + c.StoredBytes/10 + searchIndexEntityOverhead
		if i > 0 && total+size > budget {
			return changes[:i], total, true
		}
		total += size
	}
	return changes, total, false
}

func writeSearchIndexBusy(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "5")
	writeError(w, http.StatusServiceUnavailable, "search index is busy; retry later")
}

var pgSnapshotTextRe = regexp.MustCompile(`^[0-9]{1,20}:[0-9]{1,20}:([0-9]{1,20}(,[0-9]{1,20})*)?$`)

// validPGSnapshotText applies pg_snapshot's own input rules. Postgres only
// checks them when a plan happens to evaluate the cast, which an empty range
// can skip, so a bad cursor must be rejected here.
func validPGSnapshotText(s string) bool {
	if !pgSnapshotTextRe.MatchString(s) {
		return false
	}
	parts := strings.SplitN(s, ":", 3)
	xmin, err := strconv.ParseUint(parts[0], 10, 64)
	if err != nil || xmin == 0 {
		return false
	}
	xmax, err := strconv.ParseUint(parts[1], 10, 64)
	if err != nil || xmin > xmax {
		return false
	}
	if parts[2] == "" {
		return true
	}
	last := xmin
	for _, raw := range strings.Split(parts[2], ",") {
		xip, err := strconv.ParseUint(raw, 10, 64)
		if err != nil || xip < last || xip >= xmax {
			return false
		}
		last = xip
	}
	return true
}

// searchIndexCursor is opaque to clients. Since is the snapshot whose changes
// the client already holds. Target and the After* keyset are set only while a
// catch-up spans several pages; once it completes, Target becomes the next
// Since. AccessRules is the searchIndexAccessRules the cursor was issued
// under; it is an optional field rather than a new Version so that a server
// from before it existed still accepts the cursor.
type searchIndexCursor struct {
	Version     int    `json:"v"`
	Since       string `json:"s"`
	Target      string `json:"t,omitempty"`
	AfterXid    string `json:"x,omitempty"`
	AfterType   string `json:"e,omitempty"`
	AfterID     string `json:"i,omitempty"`
	AccessRules int    `json:"a,omitempty"`
}

func encodeSearchIndexCursor(c searchIndexCursor) string {
	c.Version = searchIndexCursorVersion
	c.AccessRules = searchIndexAccessRules
	raw, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeSearchIndexCursor(s string) (searchIndexCursor, error) {
	var c searchIndexCursor
	if s == "" || len(s) > searchIndexCursorMaxBytes {
		return c, errors.New("invalid cursor")
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return c, errors.New("invalid cursor")
	}
	if err := json.Unmarshal(raw, &c); err != nil || c.Version != searchIndexCursorVersion {
		return c, errors.New("invalid cursor")
	}
	if !validPGSnapshotText(c.Since) {
		return c, errors.New("invalid cursor")
	}
	if c.Target == "" {
		if c.AfterXid != "" || c.AfterType != "" || c.AfterID != "" {
			return c, errors.New("invalid cursor")
		}
		return c, nil
	}
	if !validPGSnapshotText(c.Target) {
		return c, errors.New("invalid cursor")
	}
	if _, err := strconv.ParseUint(c.AfterXid, 10, 64); err != nil {
		return c, errors.New("invalid cursor")
	}
	switch c.AfterType {
	case "issue", "comment", "project":
	default:
		return c, errors.New("invalid cursor")
	}
	if _, err := parseUUIDStrict(c.AfterID); err != nil {
		return c, errors.New("invalid cursor")
	}
	return c, nil
}

func parseUUIDStrict(s string) (pgtype.UUID, error) {
	var u pgtype.UUID
	if err := u.Scan(s); err != nil {
		return u, err
	}
	if !u.Valid {
		return u, errors.New("invalid uuid")
	}
	return u, nil
}

// SearchIndexIssue is the issue record a client indexes: the same shape the
// search endpoint returns, plus the sub-second timestamps that server-side
// ordering breaks ties with (IssueResponse's are second-precision). Labels are
// always present, so a client can answer the issue table locally (MUL-10738).
type SearchIndexIssue struct {
	IssueResponse
	SearchUpdatedAt string `json:"search_updated_at"`
	SearchCreatedAt string `json:"search_created_at"`
}

// SearchIndexProject is the project search result shape without the issue and
// resource counts, which change without a project write and are not shown in
// search results.
type SearchIndexProject struct {
	ProjectResponse
	SearchUpdatedAt string `json:"search_updated_at"`
}

type SearchIndexComment struct {
	ID        string `json:"id"`
	IssueID   string `json:"issue_id"`
	Content   string `json:"content"`
	CreatedAt string `json:"created_at"`
}

type SearchIndexManifestResponse struct {
	Cursor       string `json:"cursor"`
	IssueCount   int64  `json:"issue_count"`
	CommentCount int64  `json:"comment_count"`
	ProjectCount int64  `json:"project_count"`
	// TextBytes totals the UTF-8 bytes of every title, description, and live
	// comment, so a client can decline a workspace its memory budget cannot hold.
	TextBytes int64 `json:"text_bytes"`
	// IssueTable says whether the client may answer the issue table from its
	// copy (the local_issue_table switch).
	IssueTable bool `json:"issue_table"`
}

type SearchIndexSnapshotResponse struct {
	Issues          []SearchIndexIssue   `json:"issues"`
	Comments        []SearchIndexComment `json:"comments"`
	Projects        []SearchIndexProject `json:"projects"`
	NextAfterNumber int32                `json:"next_after_number"`
	Done            bool                 `json:"done"`
}

type SearchIndexDeleted struct {
	Issues   []string `json:"issues"`
	Comments []string `json:"comments"`
	Projects []string `json:"projects"`
}

type SearchIndexChangesResponse struct {
	Issues   []SearchIndexIssue   `json:"issues"`
	Comments []SearchIndexComment `json:"comments"`
	Projects []SearchIndexProject `json:"projects"`
	Deleted  SearchIndexDeleted   `json:"deleted"`
	Cursor   string               `json:"cursor"`
	HasMore  bool                 `json:"has_more"`
	// IssueTable repeats the manifest's switch on every catch-up, so turning
	// it off reaches clients whose copy is already built.
	IssueTable bool `json:"issue_table"`
}

// RequireLocalSearchIndex answers 404 while the local_search_index kill switch
// is off. Clients treat that like an older server without these endpoints and
// keep using server search.
func (h *Handler) RequireLocalSearchIndex(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !featureflags.LocalSearchIndexEnabled(r.Context(), h.FeatureFlags) {
			writeError(w, http.StatusNotFound, "local search index is disabled")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// runSearchIndexRead runs fn in a read-only REPEATABLE READ transaction, so the
// snapshot returned by pg_current_snapshot() is exactly the one fn reads under.
func (h *Handler) runSearchIndexRead(ctx context.Context, fn func(q *db.Queries) error) error {
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin search index tx: %w", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	// Must be the first statement: the isolation level cannot change once the
	// transaction has taken its snapshot.
	if _, err := tx.Exec(ctx, "SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY"); err != nil {
		return fmt.Errorf("set search index isolation: %w", err)
	}
	timeoutMs := int(searchIndexStatementLimit / time.Millisecond)
	if _, err := tx.Exec(ctx, fmt.Sprintf("SET LOCAL statement_timeout = %d", timeoutMs)); err != nil {
		return fmt.Errorf("set search index statement_timeout: %w", err)
	}
	if err := fn(h.Queries.WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (h *Handler) writeSearchIndexError(w http.ResponseWriter, r *http.Request, op string, err error) {
	if writeQueryCancellation(w, r, err) {
		return
	}
	if isSearchStatementTimeout(err) {
		writeError(w, http.StatusServiceUnavailable, "search index read timed out; please retry")
		return
	}
	slog.Warn("search index read failed", append(logger.RequestAttrs(r), "op", op, "error", err)...)
	writeError(w, http.StatusInternalServerError, "failed to read search index")
}

// GetSearchIndexManifest returns the snapshot a new local copy starts from and
// the size of the text it would hold.
func (h *Handler) GetSearchIndexManifest(w http.ResponseWriter, r *http.Request) {
	r = h.withBlockerViewer(r)
	wsUUID, ok := parseUUIDOrBadRequest(w, h.resolveWorkspaceID(r), "workspace_id")
	if !ok {
		return
	}
	hidden, ok := h.requestHiddenProjects(w, r, uuidToString(wsUUID))
	if !ok {
		return
	}
	release, ok := acquireSearchIndexBootstrapSlot(r.Context())
	if !ok {
		if writeRequestCancellation(w, r, r.Context().Err()) {
			return
		}
		writeSearchIndexBusy(w)
		return
	}
	defer release()
	var row db.GetSearchIndexManifestRow
	err := h.runSearchIndexRead(r.Context(), func(q *db.Queries) error {
		var err error
		row, err = q.GetSearchIndexManifest(r.Context(), db.GetSearchIndexManifestParams{
			WorkspaceID:      wsUUID,
			HiddenProjectIds: hidden.Param(),
		})
		return err
	})
	if err != nil {
		h.writeSearchIndexError(w, r, "manifest", err)
		return
	}
	if writeQueryCancellation(w, r, r.Context().Err()) {
		return
	}
	writeJSON(w, http.StatusOK, SearchIndexManifestResponse{
		Cursor:       encodeSearchIndexCursor(searchIndexCursor{Since: row.Snapshot}),
		IssueCount:   row.IssueCount,
		CommentCount: row.CommentCount,
		ProjectCount: row.ProjectCount,
		TextBytes:    row.IssueBytes + row.CommentBytes + row.ProjectBytes,
		IssueTable:   featureflags.LocalIssueTableEnabled(r.Context(), h.FeatureFlags),
	})
}

// GetSearchIndexSnapshot returns one page of issues ordered by number, every
// live comment on those issues, and (on the first page) every project.
func (h *Handler) GetSearchIndexSnapshot(w http.ResponseWriter, r *http.Request) {
	r = h.withBlockerViewer(r)
	ctx := r.Context()
	wsUUID, ok := parseUUIDOrBadRequest(w, h.resolveWorkspaceID(r), "workspace_id")
	if !ok {
		return
	}
	afterNumber := int64(0)
	if raw := r.URL.Query().Get("after_number"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || v < 0 {
			writeError(w, http.StatusBadRequest, "invalid after_number")
			return
		}
		afterNumber = v
	}
	limit := searchIndexSnapshotDefaultLimit
	if raw := r.URL.Query().Get("limit"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 {
			writeError(w, http.StatusBadRequest, "invalid limit")
			return
		}
		limit = min(v, searchIndexSnapshotMaxLimit)
	}
	release, ok := acquireSearchIndexBootstrapSlot(ctx)
	if !ok {
		if writeRequestCancellation(w, r, r.Context().Err()) {
			return
		}
		writeSearchIndexBusy(w)
		return
	}
	defer release()

	var (
		issues   []db.Issue
		comments []db.ListSearchIndexCommentsByIssuesRow
		projects []db.Project
	)
	err := h.runSearchIndexRead(ctx, func(q *db.Queries) error {
		var err error
		issues, err = q.ListSearchIndexIssuesPage(ctx, db.ListSearchIndexIssuesPageParams{
			WorkspaceID: wsUUID,
			AfterNumber: int32(afterNumber),
			PageLimit:   int32(limit),
		})
		if err != nil {
			return err
		}
		if len(issues) > 0 {
			ids := make([]pgtype.UUID, len(issues))
			for i, is := range issues {
				ids[i] = is.ID
			}
			comments, err = q.ListSearchIndexCommentsByIssues(ctx, db.ListSearchIndexCommentsByIssuesParams{
				WorkspaceID: wsUUID,
				IssueIds:    ids,
			})
			if err != nil {
				return err
			}
		}
		if afterNumber == 0 {
			projects, err = q.ListSearchIndexProjects(ctx, wsUUID)
		}
		return err
	})
	if err != nil {
		h.writeSearchIndexError(w, r, "snapshot", err)
		return
	}
	hidden, ok := h.requestHiddenProjects(w, r, uuidToString(wsUUID))
	if !ok {
		return
	}
	// Paging advances over the unfiltered page so a hidden issue cannot end
	// the snapshot early or stall it.
	pageLen := len(issues)
	nextAfterNumber := int32(afterNumber)
	if pageLen > 0 {
		nextAfterNumber = issues[pageLen-1].Number
	}
	visibleIssues := filterVisibleIssues(hidden, issues)
	visibleIssueIDs := make(map[pgtype.UUID]bool, len(visibleIssues))
	for _, is := range visibleIssues {
		visibleIssueIDs[is.ID] = true
	}

	indexIssues, err := h.searchIndexIssues(ctx, wsUUID, hidden, visibleIssues)
	if err != nil {
		h.writeSearchIndexError(w, r, "snapshot", err)
		return
	}
	resp := SearchIndexSnapshotResponse{
		Issues:          indexIssues,
		Comments:        make([]SearchIndexComment, 0, len(comments)),
		Projects:        searchIndexProjects(visibleProjects(hidden, projects)),
		NextAfterNumber: nextAfterNumber,
		Done:            pageLen < limit,
	}
	for _, c := range comments {
		if !visibleIssueIDs[c.IssueID] {
			continue
		}
		resp.Comments = append(resp.Comments, searchIndexComment(c.ID, c.IssueID, c.Content, c.CreatedAt))
	}
	if writeQueryCancellation(w, r, r.Context().Err()) {
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// ListSearchIndexChanges returns the entities written after the cursor's
// snapshot: live rows as upserts, missing rows (and comment tombstones) as
// deletions. Returns 410 when retention pruning may have dropped a change the
// cursor has not seen, or when the copy predates the current access rules and
// the caller cannot see every project; the client must then rebuild its copy.
func (h *Handler) ListSearchIndexChanges(w http.ResponseWriter, r *http.Request) {
	r = h.withBlockerViewer(r)
	ctx := r.Context()
	wsUUID, ok := parseUUIDOrBadRequest(w, h.resolveWorkspaceID(r), "workspace_id")
	if !ok {
		return
	}
	var req struct {
		Cursor string `json:"cursor"`
		Limit  int    `json:"limit"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, searchIndexCursorMaxBytes+1024)).Decode(&req); err != nil {
		if writeRequestCancellation(w, r, err) {
			return
		}
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	cur, err := decodeSearchIndexCursor(req.Cursor)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid cursor")
		return
	}
	limit := searchIndexChangesDefaultLimit
	if req.Limit > 0 {
		limit = min(req.Limit, searchIndexChangesMaxLimit)
	}
	release, ok := acquireSearchIndexSlot(ctx, searchIndexChangesSlots)
	if !ok {
		if writeRequestCancellation(w, r, ctx.Err()) {
			return
		}
		writeSearchIndexBusy(w)
		return
	}
	defer release()

	// Agents and other non-user callers have no per-user marker to check.
	viewer, _ := util.ParseUUID(requestUserID(r))
	var (
		pruned           bool
		accessChanged    bool
		hasMore          bool
		releaseOversized = func() {}
		target           = cur.Target
		changes          []db.ListSearchIndexChangesRow
		issues           []db.Issue
		comments         []db.ListSearchIndexCommentsByIDsRow
		projects         []db.Project
	)
	defer func() { releaseOversized() }()
	err = h.runSearchIndexRead(ctx, func(q *db.Queries) error {
		var err error
		if pruned, err = q.SearchIndexSinceIsPruned(ctx, cur.Since); err != nil || pruned {
			return err
		}
		if viewer.Valid {
			if accessChanged, err = q.SearchAccessChangedAfter(ctx, db.SearchAccessChangedAfterParams{
				WorkspaceID: wsUUID, UserID: viewer, SinceSnapshot: cur.Since,
			}); err != nil || accessChanged {
				return err
			}
		}
		if target == "" {
			if target, err = q.GetSearchIndexCurrentSnapshot(ctx); err != nil {
				return err
			}
		}
		params := db.ListSearchIndexChangesParams{
			WorkspaceID:    wsUUID,
			SinceSnapshot:  cur.Since,
			TargetSnapshot: target,
			AfterXid:       "0",
			AfterType:      "",
			AfterID:        pgtype.UUID{Valid: true},
			PageLimit:      int32(limit + 1),
		}
		if cur.Target != "" {
			params.AfterXid = cur.AfterXid
			params.AfterType = cur.AfterType
			params.AfterID, _ = parseUUIDStrict(cur.AfterID)
		}
		if changes, err = q.ListSearchIndexChanges(ctx, params); err != nil {
			return err
		}
		if len(changes) > limit {
			changes = changes[:limit]
			hasMore = true
		}
		var pageBytes int64
		var cut bool
		changes, pageBytes, cut = fitSearchIndexChangesPage(changes, searchIndexChangesPageBytes)
		hasMore = hasMore || cut
		if pageBytes > searchIndexChangesPageBytes {
			release, ok := tryAcquireSearchIndexSlot(searchIndexOversizedSlots)
			if !ok {
				return errSearchIndexBusy
			}
			releaseOversized = release
		}
		var issueIDs, commentIDs, projectIDs []pgtype.UUID
		for _, c := range changes {
			switch c.EntityType {
			case "issue":
				issueIDs = append(issueIDs, c.EntityID)
			case "comment":
				commentIDs = append(commentIDs, c.EntityID)
			case "project":
				projectIDs = append(projectIDs, c.EntityID)
			}
		}
		if len(issueIDs) > 0 {
			if issues, err = q.ListSearchIndexIssuesByIDs(ctx, db.ListSearchIndexIssuesByIDsParams{WorkspaceID: wsUUID, Ids: issueIDs}); err != nil {
				return err
			}
		}
		if len(commentIDs) > 0 {
			if comments, err = q.ListSearchIndexCommentsByIDs(ctx, db.ListSearchIndexCommentsByIDsParams{WorkspaceID: wsUUID, Ids: commentIDs}); err != nil {
				return err
			}
		}
		if len(projectIDs) > 0 {
			if projects, err = q.ListSearchIndexProjectsByIDs(ctx, db.ListSearchIndexProjectsByIDsParams{WorkspaceID: wsUUID, Ids: projectIDs}); err != nil {
				return err
			}
		}
		return nil
	})
	if errors.Is(err, errSearchIndexBusy) {
		writeSearchIndexBusy(w)
		return
	}
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "22P02" {
			// A syntactically valid snapshot the server still rejects, e.g.
			// xmin greater than xmax.
			writeError(w, http.StatusBadRequest, "invalid cursor")
			return
		}
		h.writeSearchIndexError(w, r, "changes", err)
		return
	}
	if pruned {
		writeError(w, http.StatusGone, "search index cursor expired; rebuild the local index")
		return
	}
	if accessChanged {
		// The caller's access changed after this copy's snapshot (made a
		// guest or a member, or a guest gained or lost a project). The
		// content it gained or lost was not rewritten, so no change would
		// deliver or remove it; only a rebuild does.
		writeError(w, http.StatusGone, "search index access changed; rebuild the local index")
		return
	}
	// Entities in a project the caller cannot see are reported as deleted, so
	// a client that synced them before losing access drops its copy.
	hidden, ok := h.requestHiddenProjects(w, r, uuidToString(wsUUID))
	if !ok {
		return
	}
	if cur.AccessRules != searchIndexAccessRules && !hidden.Empty() {
		// The copy was built under other access rules and may hold a project
		// this caller cannot see any more; only a rebuild drops it. A caller
		// who sees every project has nothing to drop and just gets a current
		// cursor back.
		writeError(w, http.StatusGone, "search index access rules changed; rebuild the local index")
		return
	}
	if !hidden.Empty() {
		issues = filterVisibleIssues(hidden, issues)
		projects = visibleProjects(hidden, projects)
		visibleComments := comments[:0:0]
		issueProjects := map[pgtype.UUID]pgtype.UUID{}
		for _, c := range comments {
			projectID, seen := issueProjects[c.IssueID]
			if !seen {
				projectID, err = h.Queries.GetIssueProjectID(ctx, c.IssueID)
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					h.writeSearchIndexError(w, r, "changes", err)
					return
				}
				issueProjects[c.IssueID] = projectID
			}
			if hidden.CanSeeProject(projectID) {
				visibleComments = append(visibleComments, c)
			}
		}
		comments = visibleComments
	}

	indexIssues, err := h.searchIndexIssues(ctx, wsUUID, hidden, issues)
	if err != nil {
		h.writeSearchIndexError(w, r, "changes", err)
		return
	}
	resp := SearchIndexChangesResponse{
		IssueTable: featureflags.LocalIssueTableEnabled(ctx, h.FeatureFlags),
		Issues:     indexIssues,
		Comments:   []SearchIndexComment{},
		Projects:   searchIndexProjects(projects),
		Deleted: SearchIndexDeleted{
			Issues:   []string{},
			Comments: []string{},
			Projects: []string{},
		},
	}
	liveIssues := make(map[pgtype.UUID]bool, len(issues))
	for _, is := range issues {
		liveIssues[is.ID] = true
	}
	liveProjects := make(map[pgtype.UUID]bool, len(projects))
	for _, p := range projects {
		liveProjects[p.ID] = true
	}
	liveComments := make(map[pgtype.UUID]bool, len(comments))
	for _, c := range comments {
		if c.DeletedAt.Valid {
			continue
		}
		liveComments[c.ID] = true
		resp.Comments = append(resp.Comments, searchIndexComment(c.ID, c.IssueID, c.Content, c.CreatedAt))
	}
	for _, c := range changes {
		switch c.EntityType {
		case "issue":
			if !liveIssues[c.EntityID] {
				resp.Deleted.Issues = append(resp.Deleted.Issues, uuidToString(c.EntityID))
			}
		case "comment":
			if !liveComments[c.EntityID] {
				resp.Deleted.Comments = append(resp.Deleted.Comments, uuidToString(c.EntityID))
			}
		case "project":
			if !liveProjects[c.EntityID] {
				resp.Deleted.Projects = append(resp.Deleted.Projects, uuidToString(c.EntityID))
			}
		}
	}

	if hasMore {
		// Keep the target snapshot fixed until the keyset runs dry, then
		// promote it to the next Since.
		last := changes[len(changes)-1]
		resp.HasMore = true
		resp.Cursor = encodeSearchIndexCursor(searchIndexCursor{
			Since:     cur.Since,
			Target:    target,
			AfterXid:  last.ChangeXid,
			AfterType: last.EntityType,
			AfterID:   uuidToString(last.EntityID),
		})
	} else {
		resp.Cursor = encodeSearchIndexCursor(searchIndexCursor{Since: target})
	}
	if writeQueryCancellation(w, r, r.Context().Err()) {
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) searchIndexIssues(ctx context.Context, wsUUID pgtype.UUID, hidden projectaccess.Hidden, issues []db.Issue) ([]SearchIndexIssue, error) {
	out := make([]SearchIndexIssue, 0, len(issues))
	if len(issues) == 0 {
		return out, nil
	}
	prefix := h.getIssuePrefix(ctx, wsUUID)
	var originals []pgtype.UUID
	ids := make([]pgtype.UUID, 0, len(issues))
	for _, is := range issues {
		originals = appendDuplicateOriginal(originals, is.Status, is.DuplicateOfIssueID)
		ids = append(ids, is.ID)
	}
	// Unlike list endpoints, a failed label read fails the page: a copy that
	// stored an issue without its labels would keep answering with none until
	// the issue is written again.
	labels, err := h.loadLabelsByIssue(ctx, wsUUID, ids)
	if err != nil {
		return nil, fmt.Errorf("list labels for search index issues: %w", err)
	}
	fill := h.newStatusCategoryFiller(ctx, wsUUID, hidden, originals, ids...)
	for _, is := range issues {
		resp := issueToResponse(is, prefix)
		fill(&resp)
		issueLabels := labels[uuidToString(is.ID)]
		if issueLabels == nil {
			issueLabels = []LabelResponse{}
		}
		resp.Labels = &issueLabels
		out = append(out, SearchIndexIssue{
			IssueResponse:   resp,
			SearchUpdatedAt: is.UpdatedAt.Time.UTC().Format(time.RFC3339Nano),
			SearchCreatedAt: is.CreatedAt.Time.UTC().Format(time.RFC3339Nano),
		})
	}
	return out, nil
}

func searchIndexProjects(projects []db.Project) []SearchIndexProject {
	out := make([]SearchIndexProject, 0, len(projects))
	for _, p := range projects {
		out = append(out, SearchIndexProject{
			ProjectResponse: projectToResponse(p),
			SearchUpdatedAt: p.UpdatedAt.Time.UTC().Format(time.RFC3339Nano),
		})
	}
	return out
}

func searchIndexComment(id, issueID pgtype.UUID, content string, createdAt pgtype.Timestamptz) SearchIndexComment {
	return SearchIndexComment{
		ID:        uuidToString(id),
		IssueID:   uuidToString(issueID),
		Content:   content,
		CreatedAt: createdAt.Time.UTC().Format(time.RFC3339Nano),
	}
}

func visibleProjects(hidden projectaccess.Hidden, projects []db.Project) []db.Project {
	if hidden.Empty() {
		return projects
	}
	out := projects[:0:0]
	for _, p := range projects {
		if hidden.CanSeeProject(p.ID) {
			out = append(out, p)
		}
	}
	return out
}
