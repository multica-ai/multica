package handler

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/featureflag"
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

// searchIndexSnapshotPageBytes is the estimated text one snapshot page may
// carry. Pages used to be bounded by issue count only, and every issue brings
// all of its comments.
var searchIndexSnapshotPageBytes int64 = 4 << 20

// searchIndexUnitMaxBytes bounds one issue together with all of its comments,
// the unit a snapshot page cannot split: the page cursor is an issue number.
// A larger unit is sent without its comments, and an issue larger on its own
// is not sent at all, so one long thread does not cost the whole workspace its
// local copy. Comments written later still arrive through catch-up.
var searchIndexUnitMaxBytes int64 = 16 << 20

// Codes on the 404s that decline a workspace, so a client can tell them from a
// disabled index and wait much longer before measuring the workspace again.
const (
	searchIndexTooLargeCode = "search_index_too_large"
	searchIndexTimedOutCode = "search_index_timed_out"
)

// searchIndexEntityOverhead approximates the encoded fields around an entity's
// text: ids, timestamps, status, labels, blockers.
const searchIndexEntityOverhead = 1 << 10

// searchIndexCommentOverhead approximates the encoded fields around a snapshot
// comment's content: its id, issue id, and timestamp.
const searchIndexCommentOverhead = 256

var searchIndexSlotWait = 2 * time.Second

var errSearchIndexBusy = errors.New("search index is busy")

var errSearchIndexTooLarge = errors.New("workspace too large for a local search index")

// searchIndexTimeoutDecline is how long a workspace whose manifest ran past
// the statement timeout is declined without reading it again. Sizing a
// workspace reads the length of every live comment, so one with that many
// comments would otherwise spend the whole timeout on the primary at each
// client's next attempt. Released clients wait as long after a 404.
var searchIndexTimeoutDecline = time.Hour

// searchIndexTimedOut maps a workspace to the time until which its manifest
// is declined after timing out.
var searchIndexTimedOut = struct {
	sync.Mutex
	until map[pgtype.UUID]time.Time
}{until: map[pgtype.UUID]time.Time{}}

func searchIndexDeclinedAfterTimeout(wsUUID pgtype.UUID) bool {
	searchIndexTimedOut.Lock()
	defer searchIndexTimedOut.Unlock()
	until, ok := searchIndexTimedOut.until[wsUUID]
	if ok && time.Now().After(until) {
		delete(searchIndexTimedOut.until, wsUUID)
		return false
	}
	return ok
}

func declineSearchIndexAfterTimeout(wsUUID pgtype.UUID) {
	searchIndexTimedOut.Lock()
	defer searchIndexTimedOut.Unlock()
	searchIndexTimedOut.until[wsUUID] = time.Now().Add(searchIndexTimeoutDecline)
}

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

// searchIndexUnitBytes estimates the encoded size of one snapshot unit: an
// issue and every live comment on it, with a tenth more for JSON escaping plus
// the fields around each entity. The manifest and the snapshot both decide
// with it, so a workspace the manifest accepts is not declined partway
// through its snapshot by a different measure.
func searchIndexUnitBytes(u db.ListSearchIndexIssueSizesRow) int64 {
	stored := u.TextBytes + u.FieldBytes + u.CommentBytes
	return stored + stored/10 + searchIndexEntityOverhead + u.CommentCount*searchIndexCommentOverhead
}

// searchIndexUnitPart is what a snapshot sends of one issue.
type searchIndexUnitPart int

const (
	searchIndexSendAll searchIndexUnitPart = iota
	searchIndexSendIssueOnly
	searchIndexSendNothing
)

// searchIndexUnitPlan decides what a snapshot sends of one issue within
// searchIndexUnitMaxBytes, and the estimated size of that. The manifest and
// the snapshot both decide with it.
func searchIndexUnitPlan(u db.ListSearchIndexIssueSizesRow) (searchIndexUnitPart, int64) {
	if size := searchIndexUnitBytes(u); size <= searchIndexUnitMaxBytes {
		return searchIndexSendAll, size
	}
	issueOnly := u
	issueOnly.CommentCount, issueOnly.CommentBytes = 0, 0
	if size := searchIndexUnitBytes(issueOnly); size <= searchIndexUnitMaxBytes {
		return searchIndexSendIssueOnly, size
	}
	return searchIndexSendNothing, 0
}

// searchIndexProjectsBytes estimates the encoded size of the projects the
// first snapshot page carries, by the same rule as searchIndexUnitBytes.
func searchIndexProjectsBytes(count, stored int64) int64 {
	return stored + stored/10 + count*searchIndexEntityOverhead
}

// fitSearchIndexSnapshotPage keeps the longest prefix of units that fits the
// budget on top of used, and always the first unit, so every page advances
// even past a unit larger than the budget. A unit in a hidden project is not
// sent and costs nothing. It returns the largest unit kept and whether it
// dropped any.
func fitSearchIndexSnapshotPage(units []db.ListSearchIndexIssueSizesRow, hidden projectaccess.Hidden, used, budget int64) ([]db.ListSearchIndexIssueSizesRow, int64, bool) {
	var largest int64
	for i, u := range units {
		var size int64
		if hidden.CanSeeProject(u.ProjectID) {
			_, size = searchIndexUnitPlan(u)
		}
		if i > 0 && used+size > budget {
			return units[:i], largest, true
		}
		used += size
		largest = max(largest, size)
	}
	return units, largest, false
}

// searchIndexSnapshotSizeBatch is the first batch of issues a snapshot page
// sizes; each further batch doubles.
const searchIndexSnapshotSizeBatch = 16

// sizeSearchIndexSnapshotUnits sizes the issues after afterNumber, in batches
// that double, until it holds limit+1 of them (one more than a page, to tell
// whether another page follows), the workspace runs out, or the units already
// overflow the page budget on top of used. A page of long threads then reads
// the comment lengths of a few issues, not of limit issues it cannot send.
func sizeSearchIndexSnapshotUnits(
	afterNumber int32,
	limit int,
	hidden projectaccess.Hidden,
	used int64,
	sizes func(afterNumber int32, n int) ([]db.ListSearchIndexIssueSizesRow, error),
) ([]db.ListSearchIndexIssueSizesRow, error) {
	var units []db.ListSearchIndexIssueSizesRow
	for batch := searchIndexSnapshotSizeBatch; len(units) <= limit; batch *= 2 {
		n := min(batch, limit+1-len(units))
		rows, err := sizes(afterNumber, n)
		if err != nil {
			return nil, err
		}
		units = append(units, rows...)
		if len(rows) < n {
			break
		}
		afterNumber = rows[len(rows)-1].Number
		for _, u := range rows {
			if hidden.CanSeeProject(u.ProjectID) {
				_, size := searchIndexUnitPlan(u)
				used += size
			}
		}
		if used > searchIndexSnapshotPageBytes {
			break
		}
	}
	return units, nil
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
// search endpoint returns, plus the sub-second updated_at that server-side
// ranking breaks ties with (IssueResponse.UpdatedAt is second-precision).
type SearchIndexIssue struct {
	IssueResponse
	SearchUpdatedAt string `json:"search_updated_at"`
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
}

// RequireLocalSearchIndex answers 404 while the local_search_index kill switch
// is off for the caller. Clients treat that like an older server without these
// endpoints and keep using server search. The flag is evaluated for the
// calling user and workspace, so a percent rollout buckets by user, and later
// handlers see the same evaluation context.
func (h *Handler) RequireLocalSearchIndex(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(featureflag.WithEvalContext(r.Context(), featureflag.EvalContext{
			UserID:      requestUserID(r),
			WorkspaceID: h.resolveWorkspaceID(r),
		}))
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
// the size of the text it would hold. It answers 404, as for a disabled index
// but with a code saying why, when the workspace's projects are too large for
// the first snapshot page, or it has too many comments to size within the
// statement timeout, so the client searches through the server instead of
// downloading a copy it could never finish.
func (h *Handler) GetSearchIndexManifest(w http.ResponseWriter, r *http.Request) {
	r = h.withBlockerViewer(r)
	ctx := r.Context()
	wsUUID, ok := parseUUIDOrBadRequest(w, h.resolveWorkspaceID(r), "workspace_id")
	if !ok {
		return
	}
	if searchIndexDeclinedAfterTimeout(wsUUID) {
		writeSearchIndexTimedOut(w)
		return
	}
	hidden, ok := h.requestHiddenProjects(w, r, uuidToString(wsUUID))
	if !ok {
		return
	}
	release, ok := acquireSearchIndexBootstrapSlot(ctx)
	if !ok {
		if writeRequestCancellation(w, r, ctx.Err()) {
			return
		}
		writeSearchIndexBusy(w)
		return
	}
	defer release()
	var (
		row   db.GetSearchIndexManifestRow
		units []db.ListSearchIndexWorkspaceIssueSizesRow
	)
	err := h.runSearchIndexRead(ctx, func(q *db.Queries) error {
		var err error
		row, err = q.GetSearchIndexManifest(ctx, db.GetSearchIndexManifestParams{
			WorkspaceID:      wsUUID,
			HiddenProjectIds: hidden.Param(),
		})
		if err != nil {
			return err
		}
		units, err = q.ListSearchIndexWorkspaceIssueSizes(ctx, wsUUID)
		return err
	})
	if isSearchStatementTimeout(err) && ctx.Err() == nil {
		declineSearchIndexAfterTimeout(wsUUID)
		slog.Info("search index declined a workspace it could not size in time",
			append(logger.RequestAttrs(r), "workspace_id", uuidToString(wsUUID))...)
		writeSearchIndexTimedOut(w)
		return
	}
	if err != nil {
		h.writeSearchIndexError(w, r, "manifest", err)
		return
	}
	resp := SearchIndexManifestResponse{
		Cursor:       encodeSearchIndexCursor(searchIndexCursor{Since: row.Snapshot}),
		ProjectCount: row.ProjectCount,
		TextBytes:    row.ProjectBytes,
	}
	// The first snapshot page carries every project, so they count as a unit.
	largest := searchIndexProjectsBytes(row.ProjectCount, row.ProjectBytes)
	// Count only what the snapshot will send, so the client measures its
	// memory budget against the copy it will actually hold.
	for _, u := range units {
		if !hidden.CanSeeProject(u.ProjectID) {
			continue
		}
		switch part, _ := searchIndexUnitPlan(db.ListSearchIndexIssueSizesRow(u)); part {
		case searchIndexSendAll:
			resp.IssueCount++
			resp.CommentCount += u.CommentCount
			resp.TextBytes += u.TextBytes + u.CommentBytes
		case searchIndexSendIssueOnly:
			resp.IssueCount++
			resp.TextBytes += u.TextBytes
		}
	}
	if largest > searchIndexUnitMaxBytes {
		writeSearchIndexTooLarge(w, r, wsUUID, largest)
		return
	}
	if writeQueryCancellation(w, r, ctx.Err()) {
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// GetSearchIndexSnapshot returns one page of issues ordered by number, every
// live comment on those issues, and (on the first page) every project. A page
// ends at limit issues or at the text budget, whichever comes first; sizes are
// read before any body, so only the issues and comments the page sends are
// loaded.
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
	hidden, ok := h.requestHiddenProjects(w, r, uuidToString(wsUUID))
	if !ok {
		return
	}
	release, ok := acquireSearchIndexBootstrapSlot(ctx)
	if !ok {
		if writeRequestCancellation(w, r, ctx.Err()) {
			return
		}
		writeSearchIndexBusy(w)
		return
	}
	defer release()

	var (
		units    []db.ListSearchIndexIssueSizesRow
		largest  int64
		hasMore  bool
		issues   []db.Issue
		comments []db.ListSearchIndexCommentsByIssuesRow
		projects []db.Project
	)
	err := h.runSearchIndexRead(ctx, func(q *db.Queries) error {
		var err error
		var used int64
		if afterNumber == 0 {
			if projects, err = q.ListSearchIndexProjects(ctx, wsUUID); err != nil {
				return err
			}
			projects = visibleProjects(hidden, projects)
			var stored int64
			for _, p := range projects {
				stored += int64(len(p.Title) + len(p.Description.String))
			}
			used = searchIndexProjectsBytes(int64(len(projects)), stored)
		}
		units, err = sizeSearchIndexSnapshotUnits(int32(afterNumber), limit, hidden, used,
			func(after int32, n int) ([]db.ListSearchIndexIssueSizesRow, error) {
				return q.ListSearchIndexIssueSizes(ctx, db.ListSearchIndexIssueSizesParams{
					WorkspaceID: wsUUID,
					AfterNumber: after,
					PageLimit:   int32(n),
				})
			})
		if err != nil {
			return err
		}
		if len(units) > limit {
			units = units[:limit]
			hasMore = true
		}
		// Paging advances over hidden issues too, so they cannot end the
		// snapshot early or stall it; they are just not sent.
		var largestUnit int64
		var cut bool
		units, largestUnit, cut = fitSearchIndexSnapshotPage(units, hidden, used, searchIndexSnapshotPageBytes)
		hasMore = hasMore || cut
		if largest = max(used, largestUnit); largest > searchIndexUnitMaxBytes {
			return errSearchIndexTooLarge
		}
		var ids, withComments []pgtype.UUID
		for _, u := range units {
			if !hidden.CanSeeProject(u.ProjectID) {
				continue
			}
			switch part, _ := searchIndexUnitPlan(u); part {
			case searchIndexSendAll:
				ids = append(ids, u.ID)
				withComments = append(withComments, u.ID)
			case searchIndexSendIssueOnly:
				ids = append(ids, u.ID)
				slog.Info("search index sent an oversized issue without its comments",
					append(logger.RequestAttrs(r), "workspace_id", uuidToString(wsUUID), "issue_number", u.Number, "unit_bytes", searchIndexUnitBytes(u))...)
			default:
				slog.Info("search index skipped an oversized issue",
					append(logger.RequestAttrs(r), "workspace_id", uuidToString(wsUUID), "issue_number", u.Number, "unit_bytes", searchIndexUnitBytes(u))...)
			}
		}
		if len(ids) == 0 {
			return nil
		}
		if issues, err = q.ListSearchIndexIssuesByIDs(ctx, db.ListSearchIndexIssuesByIDsParams{WorkspaceID: wsUUID, Ids: ids}); err != nil {
			return err
		}
		if len(withComments) == 0 {
			return nil
		}
		comments, err = q.ListSearchIndexCommentsByIssues(ctx, db.ListSearchIndexCommentsByIssuesParams{
			WorkspaceID: wsUUID,
			IssueIds:    withComments,
		})
		return err
	})
	if errors.Is(err, errSearchIndexTooLarge) {
		// The projects grew past the bound after the manifest accepted the workspace.
		writeSearchIndexTooLarge(w, r, wsUUID, largest)
		return
	}
	if err != nil {
		h.writeSearchIndexError(w, r, "snapshot", err)
		return
	}
	nextAfterNumber := int32(afterNumber)
	if len(units) > 0 {
		nextAfterNumber = units[len(units)-1].Number
	}
	slices.SortFunc(issues, func(a, b db.Issue) int { return cmp.Compare(a.Number, b.Number) })

	resp := SearchIndexSnapshotResponse{
		Issues:          h.searchIndexIssues(ctx, wsUUID, hidden, issues),
		Comments:        make([]SearchIndexComment, 0, len(comments)),
		Projects:        searchIndexProjects(projects),
		NextAfterNumber: nextAfterNumber,
		Done:            !hasMore,
	}
	for _, c := range comments {
		resp.Comments = append(resp.Comments, searchIndexComment(c.ID, c.IssueID, c.Content, c.CreatedAt))
	}
	if writeQueryCancellation(w, r, ctx.Err()) {
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// writeSearchIndexTooLarge answers like a disabled index, so released clients
// drop their copy and search through the server; the code tells newer clients
// to wait days, not an hour, before measuring the workspace again.
func writeSearchIndexTooLarge(w http.ResponseWriter, r *http.Request, wsUUID pgtype.UUID, unitBytes int64) {
	slog.Info("search index declined a workspace with an oversized unit",
		append(logger.RequestAttrs(r), "workspace_id", uuidToString(wsUUID), "unit_bytes", unitBytes)...)
	writeErrorCode(w, http.StatusNotFound, searchIndexTooLargeCode, "workspace is too large for a local search index")
}

// writeSearchIndexTimedOut answers like writeSearchIndexTooLarge for a
// workspace that could not be sized in time. Its own code lets clients retry
// sooner than for a known size, since a slow primary can cause it too.
func writeSearchIndexTimedOut(w http.ResponseWriter) {
	writeErrorCode(w, http.StatusNotFound, searchIndexTimedOutCode, "workspace is too large for a local search index")
}

// ListSearchIndexChanges returns the entities written after the cursor's
// snapshot: live rows as upserts, missing rows (and comment tombstones) as
// deletions. Returns 410 when retention pruning may have dropped a change the
// cursor has not seen, when the cursor is ahead of this database (issued
// before a restore or failover), or when the copy predates the current access
// rules and the caller cannot see every project; the client must then rebuild
// its copy.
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
	newest := cur.Since
	if cur.Target != "" {
		newest = cur.Target
	}
	var (
		expired          bool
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
		if expired, err = q.SearchIndexCursorExpired(ctx, db.SearchIndexCursorExpiredParams{
			NewestSnapshot: newest, SinceSnapshot: cur.Since,
		}); err != nil || expired {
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
	if expired {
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
		issueProjects := make(map[pgtype.UUID]pgtype.UUID)
		var ids []pgtype.UUID
		for _, c := range comments {
			if _, seen := issueProjects[c.IssueID]; !seen {
				ids = append(ids, c.IssueID)
				issueProjects[c.IssueID] = pgtype.UUID{}
			}
		}
		if len(ids) > 0 {
			rows, err := h.Queries.ListIssueProjectIDs(ctx, ids)
			if err != nil {
				h.writeSearchIndexError(w, r, "changes", err)
				return
			}
			for _, row := range rows {
				issueProjects[row.ID] = row.ProjectID
			}
			comments = slices.DeleteFunc(comments, func(c db.ListSearchIndexCommentsByIDsRow) bool {
				return !hidden.CanSeeProject(issueProjects[c.IssueID])
			})
		}
	}

	resp := SearchIndexChangesResponse{
		Issues:   h.searchIndexIssues(ctx, wsUUID, hidden, issues),
		Comments: []SearchIndexComment{},
		Projects: searchIndexProjects(projects),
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

func (h *Handler) searchIndexIssues(ctx context.Context, wsUUID pgtype.UUID, hidden projectaccess.Hidden, issues []db.Issue) []SearchIndexIssue {
	out := make([]SearchIndexIssue, 0, len(issues))
	if len(issues) == 0 {
		return out
	}
	prefix := h.getIssuePrefix(ctx, wsUUID)
	var originals []pgtype.UUID
	var blockerPageIDs []pgtype.UUID
	for _, is := range issues {
		originals = appendDuplicateOriginal(originals, is.Status, is.DuplicateOfIssueID)
		blockerPageIDs = append(blockerPageIDs, is.ID)
	}
	fill := h.newStatusCategoryFiller(ctx, wsUUID, hidden, originals, blockerPageIDs...)
	for _, is := range issues {
		resp := issueToResponse(is, prefix)
		fill(&resp)
		out = append(out, SearchIndexIssue{
			IssueResponse:   resp,
			SearchUpdatedAt: is.UpdatedAt.Time.UTC().Format(time.RFC3339Nano),
		})
	}
	return out
}

func searchIndexProjects(projects []db.Project) []SearchIndexProject {
	out := make([]SearchIndexProject, 0, len(projects))
	for _, p := range projects {
		out = append(out, SearchIndexProject{
			// Clients keep the index; it holds nobody's own chat or check-in.
			ProjectResponse: projectToResponse(service.WithoutProjectChat(p)),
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
