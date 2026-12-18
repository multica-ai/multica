package secretscan

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/ee/secretscan/scandb"
	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	defaultPageSize = 50
	maxPageSize     = 200
	maxActionTarget = 200
)

type SettingsResponse struct {
	Mode string `json:"mode"`
}

type FindingResponse struct {
	ID              string  `json:"id"`
	IssueID         string  `json:"issue_id"`
	IssueIdentifier string  `json:"issue_identifier,omitempty"`
	IssueTitle      string  `json:"issue_title,omitempty"`
	CommentID       string  `json:"comment_id"`
	AuthorType      string  `json:"author_type"`
	AuthorID        string  `json:"author_id"`
	Rule            string  `json:"rule"`
	Masked          string  `json:"masked"`
	Fingerprint     string  `json:"fingerprint"`
	Status          string  `json:"status"`
	ResolvedByType  *string `json:"resolved_by_type"`
	ResolvedByID    *string `json:"resolved_by_id"`
	ResolvedAt      *string `json:"resolved_at"`
	CreatedAt       string  `json:"created_at"`
}

type RedactionResponse struct {
	CommentID      string  `json:"comment_id"`
	ResolvedByType *string `json:"resolved_by_type"`
	ResolvedByID   *string `json:"resolved_by_id"`
	ResolvedAt     *string `json:"resolved_at"`
}

type FindingCounts struct {
	Open      int64 `json:"open"`
	Redacted  int64 `json:"redacted"`
	Dismissed int64 `json:"dismissed"`
}

type ListFindingsResponse struct {
	Findings   []FindingResponse `json:"findings"`
	Counts     FindingCounts     `json:"counts"`
	NextCursor *string           `json:"next_cursor,omitempty"`
}

type listCursor struct {
	At time.Time `json:"at"`
	FP string    `json:"fp"`
}

func encodeCursor(at time.Time, fp string) string {
	raw, _ := json.Marshal(listCursor{At: at.UTC(), FP: fp})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeCursor(s string) (listCursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return listCursor{}, err
	}
	var c listCursor
	if err := json.Unmarshal(raw, &c); err != nil || c.At.IsZero() || c.FP == "" {
		return listCursor{}, errors.New("invalid cursor")
	}
	return c, nil
}

func settingsResponse(s scandb.SecretScanSetting) SettingsResponse {
	return SettingsResponse{Mode: s.Mode}
}

func findingResponse(f scandb.SecretFinding) FindingResponse {
	return FindingResponse{
		ID:             util.UUIDToString(f.ID),
		IssueID:        util.UUIDToString(f.IssueID),
		CommentID:      util.UUIDToString(f.CommentID),
		AuthorType:     f.AuthorType,
		AuthorID:       util.UUIDToString(f.AuthorID),
		Rule:           f.Rule,
		Masked:         f.Masked,
		Fingerprint:    f.Fingerprint,
		Status:         f.Status,
		ResolvedByType: util.TextToPtr(f.ResolvedByType),
		ResolvedByID:   util.UUIDToPtr(f.ResolvedByID),
		ResolvedAt:     util.TimestampToPtr(f.ResolvedAt),
		CreatedAt:      util.TimestampToString(f.CreatedAt),
	}
}

type caller struct {
	workspaceID string
	workspace   pgtype.UUID
	userID      string
	admin       bool
}

func (s *Service) caller(w http.ResponseWriter, r *http.Request) (caller, bool) {
	userID, ok := handler.RequireUserID(w, r)
	if !ok {
		return caller{}, false
	}
	workspaceID := s.h.WorkspaceID(r)
	role, ok := s.h.WorkspaceRole(w, r, workspaceID)
	if !ok {
		return caller{}, false
	}
	ws, err := util.ParseUUID(workspaceID)
	if err != nil {
		handler.WriteError(w, http.StatusBadRequest, "invalid workspace id")
		return caller{}, false
	}
	return caller{workspaceID: workspaceID, workspace: ws, userID: userID, admin: handler.IsWorkspaceAdmin(role)}, true
}

func (s *Service) admin(w http.ResponseWriter, r *http.Request) (caller, bool) {
	c, ok := s.caller(w, r)
	if ok && !c.admin {
		handler.WriteError(w, http.StatusForbidden, "only workspace admins can manage secret scanning")
		return caller{}, false
	}
	return c, ok
}

// mayAct is who may redact or dismiss a finding: the people who may edit
// the comment it is in.
func (c caller) mayAct(authorType string, authorID pgtype.UUID) bool {
	return c.admin || (authorType == "member" && util.UUIDToString(authorID) == c.userID)
}

func (s *Service) GetSettings(w http.ResponseWriter, r *http.Request) {
	c, ok := s.admin(w, r)
	if !ok {
		return
	}
	setting, err := s.q.GetSetting(r.Context(), c.workspace)
	if errors.Is(err, pgx.ErrNoRows) {
		handler.WriteJSON(w, http.StatusOK, SettingsResponse{Mode: ModeNotify})
		return
	}
	if err != nil {
		slog.Warn("secret scan: get setting", append(logger.RequestAttrs(r), "error", err)...)
		handler.WriteError(w, http.StatusInternalServerError, "failed to load settings")
		return
	}
	handler.WriteJSON(w, http.StatusOK, settingsResponse(setting))
}

func (s *Service) UpdateSettings(w http.ResponseWriter, r *http.Request) {
	c, ok := s.admin(w, r)
	if !ok {
		return
	}
	var req struct {
		Mode string `json:"mode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		handler.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Mode != ModeNotify && req.Mode != ModeRedact {
		handler.WriteError(w, http.StatusBadRequest, "mode must be notify or redact")
		return
	}
	currentMode := ModeNotify
	if existing, err := s.q.GetSetting(r.Context(), c.workspace); err == nil {
		currentMode = existing.Mode
	} else if !errors.Is(err, pgx.ErrNoRows) {
		slog.Warn("secret scan: load current setting", append(logger.RequestAttrs(r), "error", err)...)
		handler.WriteError(w, http.StatusInternalServerError, "failed to update settings")
		return
	}
	// Switching notify -> redact adds to the paid feature; same-value
	// write-backs and reverting redact -> notify stay allowed on every plan.
	var admitted func(ctx context.Context)
	if req.Mode == ModeRedact && currentMode != ModeRedact {
		var allowed bool
		admitted, allowed = s.h.RequireFeatureAddition(w, r, c.workspace, entitlement.FeatureSecretScanning, "enable_auto_redact")
		if !allowed {
			return
		}
	}
	setting, err := s.q.SetMode(r.Context(), scandb.SetModeParams{WorkspaceID: c.workspace, Mode: req.Mode})
	if err != nil {
		slog.Warn("secret scan: set mode", append(logger.RequestAttrs(r), "error", err)...)
		handler.WriteError(w, http.StatusInternalServerError, "failed to update settings")
		return
	}
	if admitted != nil {
		admitted(r.Context())
	}
	actorType, actorID := s.h.Actor(r, c.userID, c.workspaceID)
	s.h.Publish(EventChanged, c.workspaceID, actorType, actorID, map[string]any{})
	handler.WriteJSON(w, http.StatusOK, settingsResponse(setting))
}

func (s *Service) ListFindings(w http.ResponseWriter, r *http.Request) {
	c, ok := s.admin(w, r)
	if !ok {
		return
	}
	status := r.URL.Query().Get("status")
	if status == "" {
		status = StatusOpen
	}
	if status != StatusOpen && status != StatusRedacted && status != StatusDismissed {
		handler.WriteError(w, http.StatusBadRequest, "status must be open, redacted or dismissed")
		return
	}
	pageSize := defaultPageSize
	if rawLimit := r.URL.Query().Get("limit"); rawLimit != "" {
		n, err := strconv.Atoi(rawLimit)
		if err != nil || n < 1 || n > maxPageSize {
			handler.WriteError(w, http.StatusBadRequest, fmt.Sprintf("limit must be between 1 and %d", maxPageSize))
			return
		}
		pageSize = n
	}
	var cursorAt pgtype.Timestamptz
	var cursorFP pgtype.Text
	if rawCursor := r.URL.Query().Get("cursor"); rawCursor != "" {
		cur, err := decodeCursor(rawCursor)
		if err != nil {
			handler.WriteError(w, http.StatusBadRequest, "invalid cursor")
			return
		}
		cursorAt = pgtype.Timestamptz{Time: cur.At, Valid: true}
		cursorFP = pgtype.Text{String: cur.FP, Valid: true}
	}
	hidden, ok := s.h.HiddenProjects(w, r, c.workspaceID)
	if !ok {
		return
	}
	fpRows, err := s.q.ListFindingFingerprints(r.Context(), scandb.ListFindingFingerprintsParams{
		WorkspaceID:       c.workspace,
		Status:            status,
		HiddenProjectIds:  hidden.Param(),
		CursorAt:          cursorAt,
		CursorFingerprint: cursorFP,
		PageLimit:         int32(pageSize + 1),
	})
	if err != nil {
		slog.Warn("secret scan: list finding fingerprints", append(logger.RequestAttrs(r), "error", err)...)
		handler.WriteError(w, http.StatusInternalServerError, "failed to list findings")
		return
	}
	var nextCursor *string
	if len(fpRows) > pageSize {
		last := fpRows[pageSize-1]
		enc := encodeCursor(last.LatestAt.Time, last.Fingerprint)
		nextCursor = &enc
		fpRows = fpRows[:pageSize]
	}
	counts, err := s.q.CountFindings(r.Context(), scandb.CountFindingsParams{WorkspaceID: c.workspace, HiddenProjectIds: hidden.Param()})
	if err != nil {
		slog.Warn("secret scan: count findings", append(logger.RequestAttrs(r), "error", err)...)
		handler.WriteError(w, http.StatusInternalServerError, "failed to list findings")
		return
	}
	resp := ListFindingsResponse{
		Findings:   make([]FindingResponse, 0),
		NextCursor: nextCursor,
	}
	for _, n := range counts {
		switch n.Status {
		case StatusOpen:
			resp.Counts.Open += n.Total
		case StatusRedacted:
			resp.Counts.Redacted += n.Total
		case StatusDismissed:
			resp.Counts.Dismissed += n.Total
		}
	}
	if len(fpRows) > 0 {
		fps := make([]string, len(fpRows))
		for i, row := range fpRows {
			fps[i] = row.Fingerprint
		}
		rows, err := s.q.ListFindingsByFingerprints(r.Context(), scandb.ListFindingsByFingerprintsParams{
			WorkspaceID:      c.workspace,
			Status:           status,
			Fingerprints:     fps,
			HiddenProjectIds: hidden.Param(),
		})
		if err != nil {
			slog.Warn("secret scan: list findings by fingerprints", append(logger.RequestAttrs(r), "error", err)...)
			handler.WriteError(w, http.StatusInternalServerError, "failed to list findings")
			return
		}
		prefix := ""
		if ws, err := s.h.Queries.GetWorkspace(r.Context(), c.workspace); err == nil {
			prefix = ws.IssuePrefix
		}
		byFP := make(map[string][]FindingResponse, len(fps))
		for _, row := range rows {
			f := findingResponse(row.SecretFinding)
			f.IssueIdentifier = fmt.Sprintf("%s-%d", prefix, row.IssueNumber)
			f.IssueTitle = row.IssueTitle
			byFP[f.Fingerprint] = append(byFP[f.Fingerprint], f)
		}
		for _, fp := range fps {
			resp.Findings = append(resp.Findings, byFP[fp]...)
		}
	}
	handler.WriteJSON(w, http.StatusOK, resp)
}

// ListIssueFindings lists the open findings in an issue's comments that the
// caller may act on, plus redaction markers for comments on the issue.
func (s *Service) ListIssueFindings(w http.ResponseWriter, r *http.Request) {
	c, ok := s.caller(w, r)
	if !ok {
		return
	}
	issueID, ok := handler.ParseUUIDOrBadRequest(w, chi.URLParam(r, "issueId"), "issue id")
	if !ok {
		return
	}
	if _, err := s.h.Queries.GetIssueInWorkspace(r.Context(), db.GetIssueInWorkspaceParams{ID: issueID, WorkspaceID: c.workspace}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			handler.WriteError(w, http.StatusNotFound, "issue not found")
		} else {
			handler.WriteError(w, http.StatusInternalServerError, "failed to load issue")
		}
		return
	}
	if !s.h.RequireIssueVisible(w, r, c.workspaceID, issueID) {
		return
	}
	rows, err := s.q.ListOpenIssueFindings(r.Context(), scandb.ListOpenIssueFindingsParams{WorkspaceID: c.workspace, IssueID: issueID})
	if err != nil {
		slog.Warn("secret scan: list issue findings", append(logger.RequestAttrs(r), "error", err)...)
		handler.WriteError(w, http.StatusInternalServerError, "failed to list findings")
		return
	}
	out := make([]FindingResponse, 0, len(rows))
	for _, f := range rows {
		if c.mayAct(f.AuthorType, f.AuthorID) {
			out = append(out, findingResponse(f))
		}
	}
	redactionRows, err := s.q.ListIssueRedactions(r.Context(), scandb.ListIssueRedactionsParams{WorkspaceID: c.workspace, IssueID: issueID})
	if err != nil {
		slog.Warn("secret scan: list issue redactions", append(logger.RequestAttrs(r), "error", err)...)
		handler.WriteError(w, http.StatusInternalServerError, "failed to list findings")
		return
	}
	redactions := make([]RedactionResponse, 0, len(redactionRows))
	for _, row := range redactionRows {
		redactions = append(redactions, RedactionResponse{
			CommentID:      util.UUIDToString(row.CommentID),
			ResolvedByType: util.TextToPtr(row.ResolvedByType),
			ResolvedByID:   util.UUIDToPtr(row.ResolvedByID),
			ResolvedAt:     util.TimestampToPtr(row.ResolvedAt),
		})
	}
	handler.WriteJSON(w, http.StatusOK, map[string]any{"findings": out, "redactions": redactions})
}

// targets loads the open findings a redact or dismiss request names,
// answering 404 unless the caller may act on every one of them.
func (s *Service) targets(w http.ResponseWriter, r *http.Request, c caller) ([]scandb.GetFindingsRow, bool) {
	var req struct {
		FindingIDs []string `json:"finding_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		handler.WriteError(w, http.StatusBadRequest, "invalid request body")
		return nil, false
	}
	if len(req.FindingIDs) == 0 || len(req.FindingIDs) > maxActionTarget {
		handler.WriteError(w, http.StatusBadRequest, fmt.Sprintf("finding_ids must name 1 to %d findings", maxActionTarget))
		return nil, false
	}
	ids := make([]pgtype.UUID, 0, len(req.FindingIDs))
	seen := make(map[string]bool, len(req.FindingIDs))
	for _, raw := range req.FindingIDs {
		id, ok := handler.ParseUUIDOrBadRequest(w, raw, "finding id")
		if !ok {
			return nil, false
		}
		if key := util.UUIDToString(id); !seen[key] {
			seen[key] = true
			ids = append(ids, id)
		}
	}
	rows, err := s.q.GetFindings(r.Context(), scandb.GetFindingsParams{WorkspaceID: c.workspace, Ids: ids})
	if err != nil {
		slog.Warn("secret scan: get findings", append(logger.RequestAttrs(r), "error", err)...)
		handler.WriteError(w, http.StatusInternalServerError, "failed to load findings")
		return nil, false
	}
	hidden, ok := s.h.HiddenProjects(w, r, c.workspaceID)
	if !ok {
		return nil, false
	}
	if len(rows) != len(ids) {
		handler.WriteError(w, http.StatusNotFound, "finding not found")
		return nil, false
	}
	open := rows[:0]
	for _, f := range rows {
		visible := hidden.Empty() || !f.ProjectID.Valid || hidden.CanSeeProject(f.ProjectID)
		if !visible || !c.mayAct(f.AuthorType, f.AuthorID) {
			handler.WriteError(w, http.StatusNotFound, "finding not found")
			return nil, false
		}
		if f.Status == StatusOpen {
			open = append(open, f)
		}
	}
	return open, true
}

func (s *Service) Dismiss(w http.ResponseWriter, r *http.Request) {
	c, ok := s.caller(w, r)
	if !ok {
		return
	}
	targets, ok := s.targets(w, r, c)
	if !ok {
		return
	}
	actorType, actorID := s.h.Actor(r, c.userID, c.workspaceID)
	ids := make([]pgtype.UUID, len(targets))
	for i, f := range targets {
		ids[i] = f.ID
	}
	settled, err := s.dismiss(r, c, ids, actorType, actorID)
	if err != nil {
		slog.Warn("secret scan: dismiss", append(logger.RequestAttrs(r), "error", err)...)
		handler.WriteError(w, http.StatusInternalServerError, "failed to dismiss findings")
		return
	}
	handler.WriteJSON(w, http.StatusOK, map[string]any{"settled": settled})
}

// Redact replaces the named secrets in their comments (including structured
// question/answer payloads) with placeholders, and in the notification copies
// of those comments. Findings are settled only after both the comment and its
// notification copies are clean, so a transient failure stays retryable.
func (s *Service) Redact(w http.ResponseWriter, r *http.Request) {
	c, ok := s.caller(w, r)
	if !ok {
		return
	}
	targets, ok := s.targets(w, r, c)
	if !ok {
		return
	}
	if len(targets) == 0 {
		handler.WriteJSON(w, http.StatusOK, map[string]any{"settled": 0})
		return
	}
	setting, err := s.q.EnsureSetting(r.Context(), c.workspace)
	if err != nil {
		slog.Warn("secret scan: load setting", append(logger.RequestAttrs(r), "error", err)...)
		handler.WriteError(w, http.StatusInternalServerError, "failed to redact")
		return
	}
	actorType, actorID := s.h.Actor(r, c.userID, c.workspaceID)

	type group struct {
		issueID pgtype.UUID
		ids     []pgtype.UUID
		fps     map[string]bool
	}
	var order []pgtype.UUID
	groups := map[pgtype.UUID]*group{}
	for _, f := range targets {
		g := groups[f.CommentID]
		if g == nil {
			g = &group{issueID: f.IssueID, fps: map[string]bool{}}
			groups[f.CommentID] = g
			order = append(order, f.CommentID)
		}
		g.ids = append(g.ids, f.ID)
		g.fps[f.Fingerprint] = true
	}

	settled := 0
	for _, commentID := range order {
		g := groups[commentID]
		rewrite := stripByFingerprints(setting.Salt, g.fps)
		comment, commentChanged, err := s.h.RewriteComment(r, c.workspace, commentID, rewrite, actorType, actorID)
		if errors.Is(err, pgx.ErrNoRows) {
			handler.WriteError(w, http.StatusConflict, "the comment changed; reload and try again")
			return
		}
		if err != nil {
			slog.Warn("secret scan: rewrite comment", append(logger.RequestAttrs(r), "comment_id", util.UUIDToString(commentID), "error", err)...)
			handler.WriteError(w, http.StatusInternalServerError, "failed to redact")
			return
		}
		inboxChanged, err := s.cleanInbox(r.Context(), g.issueID, commentID, rewrite)
		if err != nil {
			slog.Warn("secret scan: clean inbox copies", append(logger.RequestAttrs(r), "comment_id", util.UUIDToString(commentID), "error", err)...)
			handler.WriteError(w, http.StatusInternalServerError, "failed to redact notification copies; try again")
			return
		}
		status := StatusRedacted
		if !commentChanged && !inboxChanged {
			status = StatusResolved
		}
		if s.beforeSettle != nil {
			s.beforeSettle(commentID)
		}
		n, err := s.settleComment(r, c, commentID, g.ids, status, actorType, actorID, comment.Revision)
		if err != nil {
			slog.Warn("secret scan: settle findings", append(logger.RequestAttrs(r), "error", err)...)
			handler.WriteError(w, http.StatusInternalServerError, "failed to redact")
			return
		}
		if n < len(g.ids) {
			remainingOpen, err := s.q.CountOpenFindingsByIDs(r.Context(), scandb.CountOpenFindingsByIDsParams{
				WorkspaceID: c.workspace,
				Ids:         g.ids,
			})
			if err != nil {
				slog.Warn("secret scan: verify settled findings", append(logger.RequestAttrs(r), "error", err)...)
				handler.WriteError(w, http.StatusInternalServerError, "failed to redact")
				return
			}
			if remainingOpen > 0 {
				handler.WriteError(w, http.StatusConflict, "the comment changed; reload and try again")
				return
			}
		}
		settled += n
	}
	handler.WriteJSON(w, http.StatusOK, map[string]any{"settled": settled})
}

func (s *Service) dismiss(r *http.Request, c caller, ids []pgtype.UUID, actorType, actorID string) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	rows, err := s.q.DismissFindings(r.Context(), scandb.DismissFindingsParams{
		ResolvedByType: util.StrToText(actorType),
		ResolvedByID:   parseOptionalUUID(actorID),
		WorkspaceID:    c.workspace,
		Ids:            ids,
	})
	if err != nil {
		return 0, err
	}
	issues := map[pgtype.UUID]bool{}
	for _, row := range rows {
		if !issues[row.IssueID] {
			issues[row.IssueID] = true
			s.publishIssue(c.workspaceID, row.IssueID, actorType, actorID)
		}
	}
	return len(rows), nil
}

func (s *Service) settleComment(r *http.Request, c caller, commentID pgtype.UUID, ids []pgtype.UUID, status, actorType, actorID string, expectedRevision int64) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	rows, err := s.q.SettleCommentFindings(r.Context(), scandb.SettleCommentFindingsParams{
		Status:           status,
		ResolvedByType:   util.StrToText(actorType),
		ResolvedByID:     parseOptionalUUID(actorID),
		ExpectedRevision: expectedRevision,
		WorkspaceID:      c.workspace,
		CommentID:        commentID,
		Ids:              ids,
	})
	if err != nil {
		return 0, err
	}
	issues := map[pgtype.UUID]bool{}
	for _, row := range rows {
		if !issues[row.IssueID] {
			issues[row.IssueID] = true
			s.publishIssue(c.workspaceID, row.IssueID, actorType, actorID)
		}
	}
	return len(rows), nil
}

func parseOptionalUUID(s string) pgtype.UUID {
	id, err := util.ParseUUID(s)
	if err != nil {
		return pgtype.UUID{}
	}
	return id
}
