package handler

import (
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/logger"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// The war table answers, for every intent at once: what is moving, what is
// stuck, which agents are on it now and what waits on a person. It is built
// from four reads (issues with their effective intent, live runs, recent real
// movements, recent token use) and aggregated in buildWarTable, which is pure
// so its rules are tested without a database.

const (
	warTableMovementWindow = 30 * 24 * time.Hour
	warTableDoneWindow     = 7 * 24 * time.Hour
	warTableTokenWindow    = 7 * 24 * time.Hour
	warTableStaleReview    = 3 * 24 * time.Hour
	warTableStalledRun     = 30 * time.Minute
	warTableTimelineLimit  = 50
	warTableDecisionLimit  = 20
)

type WarTableCounts struct {
	Todo       int `json:"todo"`
	InProgress int `json:"in_progress"`
	InReview   int `json:"in_review"`
	Blocked    int `json:"blocked"`
	Done7d     int `json:"done_7d"`
	Open       int `json:"open"`
}

type WarTableRun struct {
	TaskID          string  `json:"task_id"`
	AgentID         string  `json:"agent_id"`
	IssueID         string  `json:"issue_id"`
	IssueIdentifier string  `json:"issue_identifier"`
	IssueTitle      string  `json:"issue_title"`
	Status          string  `json:"status"`
	StartedAt       *string `json:"started_at"`
	LastProgressAt  *string `json:"last_progress_at"`
	Stalled         bool    `json:"stalled"`
}

type WarTableMovement struct {
	Kind            string  `json:"kind"`
	At              string  `json:"at"`
	IssueID         string  `json:"issue_id"`
	IssueIdentifier string  `json:"issue_identifier"`
	IssueTitle      string  `json:"issue_title"`
	ActorType       *string `json:"actor_type"`
	ActorID         *string `json:"actor_id"`
	Summary         string  `json:"summary"`
}

type WarTableWaiting struct {
	IssueID         string  `json:"issue_id"`
	IssueIdentifier string  `json:"issue_identifier"`
	IssueTitle      string  `json:"issue_title"`
	Kind            string  `json:"kind"`
	AssigneeType    *string `json:"assignee_type"`
	AssigneeID      *string `json:"assignee_id"`
	Since           string  `json:"since"`
	ForViewer       bool    `json:"for_viewer"`
}

type WarTableStuck struct {
	Blocked      int `json:"blocked"`
	StalledRuns  int `json:"stalled_runs"`
	StaleReviews int `json:"stale_reviews"`
}

type WarTableCard struct {
	Intent       *IntentResponse   `json:"intent"`
	Counts       WarTableCounts    `json:"counts"`
	ActiveRuns   []WarTableRun     `json:"active_runs"`
	LastMovement *WarTableMovement `json:"last_movement"`
	Waiting      []WarTableWaiting `json:"waiting"`
	Stuck        WarTableStuck     `json:"stuck"`
	Tokens7d     *int64            `json:"tokens_7d"`
	Children     []string          `json:"children"`
}

type WarTableResponse struct {
	GeneratedAt string         `json:"generated_at"`
	ViewerID    string         `json:"viewer_id"`
	Intents     []WarTableCard `json:"intents"`
	Unassigned  WarTableCard   `json:"unassigned"`
}

type WarTableIssue struct {
	ID             string  `json:"id"`
	Identifier     string  `json:"identifier"`
	Title          string  `json:"title"`
	Status         string  `json:"status"`
	StatusCategory string  `json:"status_category"`
	Bucket         string  `json:"bucket"`
	AssigneeType   *string `json:"assignee_type"`
	AssigneeID     *string `json:"assignee_id"`
	Priority       string  `json:"priority"`
	UpdatedAt      string  `json:"updated_at"`
	ParentIssueID  *string `json:"parent_issue_id"`
	Explicit       bool    `json:"explicit"`
}

type WarTableTimelineEntry struct {
	Kind            string  `json:"kind"`
	At              string  `json:"at"`
	IssueID         *string `json:"issue_id"`
	IssueIdentifier *string `json:"issue_identifier"`
	IssueTitle      *string `json:"issue_title"`
	ActorType       *string `json:"actor_type"`
	ActorID         *string `json:"actor_id"`
	Summary         string  `json:"summary"`
	FromStatus      *string `json:"from_status"`
	ToStatus        *string `json:"to_status"`
}

type WarTableDecision struct {
	IssueID         string  `json:"issue_id"`
	IssueIdentifier string  `json:"issue_identifier"`
	IssueTitle      string  `json:"issue_title"`
	CommentID       *string `json:"comment_id"`
	At              string  `json:"at"`
	AuthorType      *string `json:"author_type"`
	AuthorID        *string `json:"author_id"`
	Excerpt         string  `json:"excerpt"`
	Open            bool    `json:"open"`
}

type IntentDetailResponse struct {
	Intent    *IntentResponse         `json:"intent"`
	Card      WarTableCard            `json:"card"`
	Issues    []WarTableIssue         `json:"issues"`
	Timeline  []WarTableTimelineEntry `json:"timeline"`
	Decisions []WarTableDecision      `json:"decisions"`
}

// warTableInput is everything buildWarTable needs, already read.
type warTableInput struct {
	Now       time.Time
	ViewerID  string
	Prefix    string
	Intents   []db.Intent
	Issues    []db.ListWarTableIssuesRow
	Runs      []db.ListWarTableActiveRunsRow
	Movements []db.ListWarTableMovementsRow
	Tokens    []db.ListWarTableTokensRow
}

// issueBucket maps a status onto the war table's five lanes. Built-in keys
// map directly; custom statuses map by category. Closed issues get "".
func issueBucket(status, category string) string {
	switch status {
	case "backlog", "todo":
		return "todo"
	case "in_progress", "in_review", "blocked", "done":
		return status
	case "cancelled":
		return ""
	}
	switch category {
	case "unstarted":
		return "todo"
	case "started":
		return "in_progress"
	case "done":
		return "done"
	}
	return ""
}

var handbackHeadRE = regexp.MustCompile(`(?i)^(review needed|decision needed|human action needed)`)

// handbackKind reads the start of an issue's latest comment. A hand-back to
// a person opens with what it needs from them.
func handbackKind(head string) string {
	m := handbackHeadRE.FindStringSubmatch(strings.TrimSpace(head))
	if m == nil {
		return ""
	}
	switch strings.ToLower(m[1]) {
	case "review needed":
		return "review"
	case "decision needed":
		return "decision"
	default:
		return "action"
	}
}

func issueIdentifierOf(prefix string, number int32) string {
	return prefix + "-" + strconv.Itoa(int(number))
}

func textPtr(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	s := t.String
	return &s
}

func nonEmptyPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

type warTableIssueState struct {
	row      db.ListWarTableIssuesRow
	bucket   string
	intentID string // "" = no effective intent
	done7d   bool
}

// buildWarTable aggregates the reads into cards. Cards keep the intents'
// order (position, then creation). The unassigned card holds issues with no
// effective intent.
func buildWarTable(in warTableInput) (WarTableResponse, map[string]*warTableIssueState) {
	issues := make(map[string]*warTableIssueState, len(in.Issues))
	for _, row := range in.Issues {
		bucket := issueBucket(row.Status, row.StatusCategory)
		if bucket == "" {
			continue
		}
		st := &warTableIssueState{row: row, bucket: bucket}
		if row.IntentID.Valid {
			st.intentID = uuidToString(row.IntentID)
		}
		if bucket == "done" {
			if !row.StatusSince.Valid || in.Now.Sub(row.StatusSince.Time) > warTableDoneWindow {
				continue
			}
			st.done7d = true
		}
		issues[uuidToString(row.ID)] = st
	}

	cards := make(map[string]*WarTableCard, len(in.Intents)+1)
	order := make([]string, 0, len(in.Intents))
	for _, it := range in.Intents {
		resp := intentToResponse(it)
		id := resp.ID
		cards[id] = &WarTableCard{Intent: &resp, ActiveRuns: []WarTableRun{}, Waiting: []WarTableWaiting{}, Children: []string{}}
		order = append(order, id)
	}
	unassigned := &WarTableCard{ActiveRuns: []WarTableRun{}, Waiting: []WarTableWaiting{}, Children: []string{}}
	cards[""] = unassigned
	for _, it := range in.Intents {
		if it.ParentIntentID.Valid {
			if parent, ok := cards[uuidToString(it.ParentIntentID)]; ok && parent.Intent != nil {
				parent.Children = append(parent.Children, uuidToString(it.ID))
			}
		}
	}
	cardFor := func(st *warTableIssueState) *WarTableCard {
		if c, ok := cards[st.intentID]; ok {
			return c
		}
		// An intent the caller can no longer see (deleted mid-read) counts
		// as no intent rather than vanishing.
		return unassigned
	}

	// Iterate issues in a stable order so waiting lists and counts never
	// depend on map order.
	ids := make([]string, 0, len(issues))
	for id := range issues {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(a, b int) bool { return issues[ids[a]].row.Number < issues[ids[b]].row.Number })

	for _, id := range ids {
		st := issues[id]
		card := cardFor(st)
		switch st.bucket {
		case "todo":
			card.Counts.Todo++
		case "in_progress":
			card.Counts.InProgress++
		case "in_review":
			card.Counts.InReview++
			if st.row.StatusSince.Valid && in.Now.Sub(st.row.StatusSince.Time) > warTableStaleReview {
				card.Stuck.StaleReviews++
			}
		case "blocked":
			card.Counts.Blocked++
			card.Stuck.Blocked++
		case "done":
			card.Counts.Done7d++
		}
		if st.bucket == "done" {
			continue
		}
		card.Counts.Open++
		if st.row.AssigneeType.String != "member" || !st.row.AssigneeID.Valid {
			continue
		}
		kind := handbackKind(st.row.LatestCommentHead)
		if kind == "" {
			switch st.bucket {
			case "in_review":
				kind = "review"
			case "blocked":
				kind = "blocked"
			}
		}
		if kind == "" {
			continue
		}
		assignee := uuidToString(st.row.AssigneeID)
		card.Waiting = append(card.Waiting, WarTableWaiting{
			IssueID:         id,
			IssueIdentifier: issueIdentifierOf(in.Prefix, st.row.Number),
			IssueTitle:      st.row.Title,
			Kind:            kind,
			AssigneeType:    textPtr(st.row.AssigneeType),
			AssigneeID:      &assignee,
			Since:           timestampToString(st.row.StatusSince),
			ForViewer:       in.ViewerID != "" && assignee == in.ViewerID,
		})
	}
	for _, card := range cards {
		sort.SliceStable(card.Waiting, func(a, b int) bool {
			if card.Waiting[a].ForViewer != card.Waiting[b].ForViewer {
				return card.Waiting[a].ForViewer
			}
			return card.Waiting[a].Since < card.Waiting[b].Since
		})
	}

	for _, run := range in.Runs {
		st, ok := issues[uuidToString(run.IssueID)]
		if !ok || st.bucket == "done" && !st.done7d {
			continue
		}
		card := cardFor(st)
		progress := run.LastMessageAt
		if !progress.Valid {
			progress = run.StartedAt
		}
		stalled := false
		if run.Status == "running" || run.Status == "dispatched" {
			ref := progress
			if !ref.Valid {
				ref = run.CreatedAt
			}
			stalled = ref.Valid && in.Now.Sub(ref.Time) > warTableStalledRun
		}
		if stalled {
			card.Stuck.StalledRuns++
		}
		card.ActiveRuns = append(card.ActiveRuns, WarTableRun{
			TaskID:          uuidToString(run.ID),
			AgentID:         uuidToString(run.AgentID),
			IssueID:         uuidToString(run.IssueID),
			IssueIdentifier: issueIdentifierOf(in.Prefix, st.row.Number),
			IssueTitle:      st.row.Title,
			Status:          run.Status,
			StartedAt:       timestampToPtr(run.StartedAt),
			LastProgressAt:  timestampToPtr(progress),
			Stalled:         stalled,
		})
	}

	for _, m := range in.Movements {
		st, ok := issues[uuidToString(m.IssueID)]
		if !ok {
			continue
		}
		card := cardFor(st)
		if card.LastMovement != nil {
			continue
		}
		mv := movementOf(in.Prefix, st, m)
		card.LastMovement = &mv
	}

	if len(in.Tokens) > 0 {
		for _, t := range in.Tokens {
			st, ok := issues[uuidToString(t.IssueID)]
			if !ok {
				continue
			}
			card := cardFor(st)
			if card.Tokens7d == nil {
				var zero int64
				card.Tokens7d = &zero
			}
			*card.Tokens7d += t.Tokens
		}
	}

	resp := WarTableResponse{
		GeneratedAt: in.Now.UTC().Format(time.RFC3339),
		ViewerID:    in.ViewerID,
		Intents:     make([]WarTableCard, 0, len(order)),
		Unassigned:  *unassigned,
	}
	for _, id := range order {
		resp.Intents = append(resp.Intents, *cards[id])
	}
	return resp, issues
}

func movementOf(prefix string, st *warTableIssueState, m db.ListWarTableMovementsRow) WarTableMovement {
	return WarTableMovement{
		Kind:            m.Kind,
		At:              timestampToString(m.At),
		IssueID:         uuidToString(st.row.ID),
		IssueIdentifier: issueIdentifierOf(prefix, st.row.Number),
		IssueTitle:      st.row.Title,
		ActorType:       nonEmptyPtr(m.ActorType),
		ActorID:         uuidToPtr(m.ActorID),
		Summary:         movementSummary(m.Kind, m.Summary),
	}
}

var (
	markdownLinkRe   = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	markdownMarkRe   = regexp.MustCompile("[*_`~]+")
	markdownLeadRe   = regexp.MustCompile(`(?m)^[ \t]*(?:#{1,6}|>|[-+]|\d+\.)[ \t]+`)
	handbackPrefixRe = regexp.MustCompile(`(?i)^(review needed|decision needed|human action needed)[\s:.,\x{2014}-]*`)
	whitespaceRe     = regexp.MustCompile(`\s+`)
)

// movementSummary is the line shown under a movement. A status change needs
// none: its kind already says where the issue went, and the raw status keys
// are not for display. A hand-back comment's opening becomes one plain line:
// links and mentions keep only their label, Markdown marks go, the hand-back
// prefix (already shown as the kind) is dropped with the rest starting in
// upper case, and it ends at 160 runes.
func movementSummary(kind, summary string) string {
	switch kind {
	case "in_review", "done":
		return ""
	case "handback":
		return plainExcerpt(summary, 160)
	}
	return summary
}

func plainExcerpt(text string, limit int) string {
	text = markdownLinkRe.ReplaceAllString(text, "$1")
	text = markdownLeadRe.ReplaceAllString(text, "")
	text = markdownMarkRe.ReplaceAllString(text, "")
	text = strings.TrimSpace(whitespaceRe.ReplaceAllString(text, " "))
	if stripped := handbackPrefixRe.ReplaceAllString(text, ""); stripped != text {
		text = stripped
		if r := []rune(text); len(r) > 0 {
			text = string(unicode.ToUpper(r[0])) + string(r[1:])
		}
	}
	if r := []rune(text); len(r) > limit {
		text = strings.TrimSpace(string(r[:limit-1])) + "\u2026"
	}
	return text
}

// buildIntentDetail narrows the aggregated table to one intent (intentID
// "" = the unassigned bucket) and adds its issues, timeline and decisions.
func buildIntentDetail(in warTableInput, intentID string, events []db.IntentEvent) (IntentDetailResponse, bool) {
	table, issues := buildWarTable(in)
	var card *WarTableCard
	if intentID == "" {
		card = &table.Unassigned
	} else {
		for i := range table.Intents {
			if table.Intents[i].Intent != nil && table.Intents[i].Intent.ID == intentID {
				card = &table.Intents[i]
				break
			}
		}
	}
	if card == nil {
		return IntentDetailResponse{}, false
	}
	resp := IntentDetailResponse{
		Intent:    card.Intent,
		Card:      *card,
		Issues:    []WarTableIssue{},
		Timeline:  []WarTableTimelineEntry{},
		Decisions: []WarTableDecision{},
	}
	ids := make([]string, 0)
	for id, st := range issues {
		if st.intentID == intentID || (intentID == "" && st.intentID != "" && !intentKnown(in.Intents, st.intentID)) {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(a, b int) bool { return issues[ids[a]].row.Number < issues[ids[b]].row.Number })
	member := make(map[string]bool, len(ids))
	for _, id := range ids {
		st := issues[id]
		member[id] = true
		resp.Issues = append(resp.Issues, WarTableIssue{
			ID:             id,
			Identifier:     issueIdentifierOf(in.Prefix, st.row.Number),
			Title:          st.row.Title,
			Status:         st.row.Status,
			StatusCategory: st.row.StatusCategory,
			Bucket:         st.bucket,
			AssigneeType:   textPtr(st.row.AssigneeType),
			AssigneeID:     uuidToPtr(st.row.AssigneeID),
			Priority:       st.row.Priority,
			UpdatedAt:      timestampToString(st.row.UpdatedAt),
			ParentIssueID:  uuidToPtr(st.row.ParentIssueID),
			Explicit:       st.row.ExplicitIntent,
		})
	}
	for _, e := range events {
		kind := "intent_updated"
		switch e.Kind {
		case "created":
			kind = "intent_created"
		case "status_changed":
			kind = "intent_status"
		}
		actorID := uuidToString(e.ActorID)
		actorType := e.ActorType
		resp.Timeline = append(resp.Timeline, WarTableTimelineEntry{
			Kind: kind, At: timestampToString(e.CreatedAt),
			ActorType: &actorType, ActorID: &actorID,
			FromStatus: textPtr(e.FromStatus), ToStatus: textPtr(e.ToStatus),
		})
	}
	for _, m := range in.Movements {
		id := uuidToString(m.IssueID)
		if !member[id] {
			continue
		}
		st := issues[id]
		mv := movementOf(in.Prefix, st, m)
		issueID, ident, title := mv.IssueID, mv.IssueIdentifier, mv.IssueTitle
		if len(resp.Timeline) < warTableTimelineLimit*2 {
			resp.Timeline = append(resp.Timeline, WarTableTimelineEntry{
				Kind: mv.Kind, At: mv.At, IssueID: &issueID, IssueIdentifier: &ident, IssueTitle: &title,
				ActorType: mv.ActorType, ActorID: mv.ActorID, Summary: mv.Summary,
			})
		}
		if m.Kind == "handback" && handbackKind(m.Summary) == "decision" && len(resp.Decisions) < warTableDecisionLimit {
			open := st.bucket != "done" && handbackKind(st.row.LatestCommentHead) == "decision"
			resp.Decisions = append(resp.Decisions, WarTableDecision{
				IssueID: issueID, IssueIdentifier: ident, IssueTitle: title,
				CommentID: uuidToPtr(m.CommentID), At: mv.At,
				AuthorType: mv.ActorType, AuthorID: mv.ActorID,
				Excerpt: mv.Summary, Open: open,
			})
		}
	}
	sort.SliceStable(resp.Timeline, func(a, b int) bool { return resp.Timeline[a].At > resp.Timeline[b].At })
	if len(resp.Timeline) > warTableTimelineLimit {
		resp.Timeline = resp.Timeline[:warTableTimelineLimit]
	}
	return resp, true
}

func intentKnown(intents []db.Intent, id string) bool {
	for _, it := range intents {
		if uuidToString(it.ID) == id {
			return true
		}
	}
	return false
}

// loadWarTableInput runs the four reads for the request's workspace.
func (h *Handler) loadWarTableInput(w http.ResponseWriter, r *http.Request) (warTableInput, bool) {
	workspaceID := h.resolveWorkspaceID(r)
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return warTableInput{}, false
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return warTableInput{}, false
	}
	hidden, ok := h.requestHiddenProjects(w, r, workspaceID)
	if !ok {
		return warTableInput{}, false
	}
	ctx := r.Context()
	now := time.Now()
	fail := func(what string, err error) (warTableInput, bool) {
		if writeQueryCancellation(w, r, err) {
			return warTableInput{}, false
		}
		slog.Warn("war table read failed", append(logger.RequestAttrs(r), "read", what, "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to load the war table")
		return warTableInput{}, false
	}
	in := warTableInput{Now: now, ViewerID: userID, Prefix: h.getIssuePrefix(ctx, wsUUID)}
	var err error
	if in.Intents, err = h.Queries.ListIntents(ctx, wsUUID); err != nil {
		return fail("intents", err)
	}
	if in.Issues, err = h.Queries.ListWarTableIssues(ctx, db.ListWarTableIssuesParams{
		WorkspaceID: wsUUID, HiddenProjectIds: hidden.Param(),
	}); err != nil {
		return fail("issues", err)
	}
	if in.Runs, err = h.Queries.ListWarTableActiveRuns(ctx, wsUUID); err != nil {
		return fail("runs", err)
	}
	if in.Movements, err = h.Queries.ListWarTableMovements(ctx, db.ListWarTableMovementsParams{
		WorkspaceID: wsUUID, Since: pgtype.Timestamptz{Time: now.Add(-warTableMovementWindow), Valid: true},
	}); err != nil {
		return fail("movements", err)
	}
	if in.Tokens, err = h.Queries.ListWarTableTokens(ctx, db.ListWarTableTokensParams{
		WorkspaceID: wsUUID, Since: pgtype.Timestamptz{Time: now.Add(-warTableTokenWindow), Valid: true},
	}); err != nil {
		return fail("tokens", err)
	}
	return in, true
}

func (h *Handler) GetIntentWarTable(w http.ResponseWriter, r *http.Request) {
	if !h.requireIntentsV1(w, r) {
		return
	}
	in, ok := h.loadWarTableInput(w, r)
	if !ok {
		return
	}
	resp, _ := buildWarTable(in)
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) GetIntentDetail(w http.ResponseWriter, r *http.Request) {
	if !h.requireIntentsV1(w, r) {
		return
	}
	workspaceID := h.resolveWorkspaceID(r)
	var intent db.Intent
	intentID := ""
	if chi.URLParam(r, "id") != "unassigned" {
		var ok bool
		if intent, ok = h.loadIntent(w, r, workspaceID); !ok {
			return
		}
		intentID = uuidToString(intent.ID)
	}
	in, ok := h.loadWarTableInput(w, r)
	if !ok {
		return
	}
	var events []db.IntentEvent
	if intentID != "" {
		var err error
		events, err = h.Queries.ListIntentEvents(r.Context(), db.ListIntentEventsParams{
			IntentID: intent.ID, WorkspaceID: intent.WorkspaceID, Limit: warTableTimelineLimit,
		})
		if err != nil {
			slog.Warn("ListIntentEvents failed", append(logger.RequestAttrs(r), "error", err)...)
			writeError(w, http.StatusInternalServerError, "failed to load the intent")
			return
		}
	}
	resp, found := buildIntentDetail(in, intentID, events)
	if !found {
		writeError(w, http.StatusNotFound, "intent not found")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}
