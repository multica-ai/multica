package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/fieldlimit"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const (
	docsEnabledSettingKey = "docs_enabled"

	docTitleMaxLen   = 300
	docMessageMaxLen = 500
	// docBodyMaxBytes still fits a doc saved before fieldlimit.DocContentMaxChars
	// (up to 2 MB then), so it can be cut down.
	docBodyMaxBytes = 6 << 20
	docVersionsMax  = 500
)

var (
	validDocActions = []string{"edit", "restore"}
)

type DocSummaryResponse struct {
	ID            string   `json:"id"`
	WorkspaceID   string   `json:"workspace_id"`
	FolderID      *string  `json:"folder_id"`
	Title         string   `json:"title"`
	Position      *float64 `json:"position"`
	Revision      int64    `json:"revision"`
	VersionCount  int32    `json:"version_count"`
	Visibility    string   `json:"visibility"`
	OwnerID       *string  `json:"owner_id"`
	CreatedByType string   `json:"created_by_type"`
	CreatedByID   string   `json:"created_by_id"`
	UpdatedByType string   `json:"updated_by_type"`
	UpdatedByID   string   `json:"updated_by_id"`
	CreatedAt     string   `json:"created_at"`
	UpdatedAt     string   `json:"updated_at"`
}

type DocResponse struct {
	DocSummaryResponse
	Content string `json:"content"`
}

type DocFolderResponse struct {
	ID            string   `json:"id"`
	WorkspaceID   string   `json:"workspace_id"`
	ParentID      *string  `json:"parent_id"`
	Title         string   `json:"title"`
	Position      *float64 `json:"position"`
	Visibility    string   `json:"visibility"`
	OwnerID       *string  `json:"owner_id"`
	CreatedByType string   `json:"created_by_type"`
	CreatedByID   string   `json:"created_by_id"`
	CreatedAt     string   `json:"created_at"`
	UpdatedAt     string   `json:"updated_at"`
}

type DocVersionResponse struct {
	DocID      string  `json:"doc_id"`
	Number     int32   `json:"number"`
	Title      string  `json:"title"`
	AuthorType string  `json:"author_type"`
	AuthorID   string  `json:"author_id"`
	Message    string  `json:"message"`
	Action     string  `json:"action"`
	ActionRef  *int32  `json:"action_ref"`
	TaskID     *string `json:"task_id"`
	IssueID    *string `json:"issue_id"`
	// DocThreadID and DocThreadQuote name the discussion an agent was
	// answering when it made this edit; null when it was not, or when that
	// discussion has since been deleted.
	DocThreadID    *string `json:"doc_thread_id"`
	DocThreadQuote *string `json:"doc_thread_quote"`
	// Contributors lists everyone whose edits the version carries. Versions
	// saved before live co-editing have none; their author is the one.
	Contributors []DocContributor `json:"contributors"`
	CreatedAt    string           `json:"created_at"`
	UpdatedAt    string           `json:"updated_at"`
	Content      *string          `json:"content,omitempty"`
}

func float8ToPtr(v pgtype.Float8) *float64 {
	if !v.Valid {
		return nil
	}
	f := v.Float64
	return &f
}

func docToSummary(d db.Doc) DocSummaryResponse {
	return DocSummaryResponse{
		ID:            uuidToString(d.ID),
		WorkspaceID:   uuidToString(d.WorkspaceID),
		FolderID:      uuidToPtr(d.FolderID),
		Title:         d.Title,
		Position:      float8ToPtr(d.Position),
		Revision:      d.Revision,
		VersionCount:  d.VersionCount,
		Visibility:    d.Visibility,
		OwnerID:       uuidToPtr(d.OwnerID),
		CreatedByType: d.CreatedByType,
		CreatedByID:   uuidToString(d.CreatedByID),
		UpdatedByType: d.UpdatedByType,
		UpdatedByID:   uuidToString(d.UpdatedByID),
		CreatedAt:     timestampToString(d.CreatedAt),
		UpdatedAt:     timestampToString(d.UpdatedAt),
	}
}

func docListRowToSummary(d db.ListVisibleDocsRow) DocSummaryResponse {
	return DocSummaryResponse{
		ID:            uuidToString(d.ID),
		WorkspaceID:   uuidToString(d.WorkspaceID),
		FolderID:      uuidToPtr(d.FolderID),
		Title:         d.Title,
		Position:      float8ToPtr(d.Position),
		Revision:      d.Revision,
		VersionCount:  d.VersionCount,
		Visibility:    d.Visibility,
		OwnerID:       uuidToPtr(d.OwnerID),
		CreatedByType: d.CreatedByType,
		CreatedByID:   uuidToString(d.CreatedByID),
		UpdatedByType: d.UpdatedByType,
		UpdatedByID:   uuidToString(d.UpdatedByID),
		CreatedAt:     timestampToString(d.CreatedAt),
		UpdatedAt:     timestampToString(d.UpdatedAt),
	}
}

func docFolderToResponse(f db.DocFolder) DocFolderResponse {
	return DocFolderResponse{
		ID:            uuidToString(f.ID),
		WorkspaceID:   uuidToString(f.WorkspaceID),
		ParentID:      uuidToPtr(f.ParentID),
		Title:         f.Title,
		Position:      float8ToPtr(f.Position),
		Visibility:    f.Visibility,
		OwnerID:       uuidToPtr(f.OwnerID),
		CreatedByType: f.CreatedByType,
		CreatedByID:   uuidToString(f.CreatedByID),
		CreatedAt:     timestampToString(f.CreatedAt),
		UpdatedAt:     timestampToString(f.UpdatedAt),
	}
}

func docVersionToResponse(v db.DocVersion, withContent bool) DocVersionResponse {
	resp := DocVersionResponse{
		DocID:        uuidToString(v.DocID),
		Number:       v.Number,
		Title:        v.Title,
		AuthorType:   v.AuthorType,
		AuthorID:     uuidToString(v.AuthorID),
		Message:      v.Message,
		Action:       v.Action,
		ActionRef:    int4ToPtr(v.ActionRef),
		TaskID:       uuidToPtr(v.TaskID),
		IssueID:      uuidToPtr(v.IssueID),
		Contributors: parseDocContributors(v.Contributors),
		CreatedAt:    timestampToString(v.CreatedAt),
		UpdatedAt:    timestampToString(v.UpdatedAt),
	}
	if withContent {
		content := v.Content
		resp.Content = &content
	}
	return resp
}

func docVersionRowToResponse(v db.ListDocVersionsRow) DocVersionResponse {
	var threadQuote *string
	if v.DocThreadID.Valid {
		threadQuote = &v.DocThreadQuote
	}
	return DocVersionResponse{
		DocThreadID:    uuidToPtr(v.DocThreadID),
		DocThreadQuote: threadQuote,
		DocID:          uuidToString(v.DocID),
		Number:         v.Number,
		Title:          v.Title,
		AuthorType:     v.AuthorType,
		AuthorID:       uuidToString(v.AuthorID),
		Message:        v.Message,
		Action:         v.Action,
		ActionRef:      int4ToPtr(v.ActionRef),
		TaskID:         uuidToPtr(v.TaskID),
		IssueID:        uuidToPtr(v.IssueID),
		Contributors:   parseDocContributors(v.Contributors),
		CreatedAt:      timestampToString(v.CreatedAt),
		UpdatedAt:      timestampToString(v.UpdatedAt),
	}
}

// docTaskContext attributes an agent write to the task (and its issue) that
// made it, so history can link back to the run.
func (h *Handler) docTaskContext(r *http.Request, actorType string) (pgtype.UUID, pgtype.UUID) {
	if actorType != "agent" {
		return pgtype.UUID{}, pgtype.UUID{}
	}
	taskUUID, err := util.ParseUUID(r.Header.Get("X-Task-ID"))
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}
	}
	task, err := h.Queries.GetAgentTask(r.Context(), taskUUID)
	if err != nil {
		return taskUUID, pgtype.UUID{}
	}
	return taskUUID, task.IssueID
}

func validateDocTitle(w http.ResponseWriter, title string) bool {
	if utf8.RuneCountInString(title) > docTitleMaxLen {
		writeError(w, http.StatusBadRequest, "title must be at most 300 characters")
		return false
	}
	return true
}

// validateDocContent checks the encoding only. The length limit
// (fieldlimit.CheckDocContent) depends on the stored content.
func validateDocContent(w http.ResponseWriter, content string) bool {
	if !utf8.ValidString(content) {
		writeError(w, http.StatusBadRequest, "content must be valid UTF-8")
		return false
	}
	return true
}

func validateDocMessage(w http.ResponseWriter, message string) bool {
	if utf8.RuneCountInString(message) > docMessageMaxLen {
		writeError(w, http.StatusBadRequest, "message must be at most 500 characters")
		return false
	}
	return true
}

// workspaceDocsEnabled reports whether Workspace Docs is enabled in the
// workspace's settings JSONB. Absent or malformed values default to true so
// workspaces predating MUL-11949 keep Docs enabled; newly created workspaces
// explicitly store `"docs_enabled": false` until an admin opts in.
func workspaceDocsEnabled(settings []byte) bool {
	if len(settings) == 0 {
		return true
	}
	var parsed struct {
		DocsEnabled *bool `json:"docs_enabled"`
	}
	if err := json.Unmarshal(settings, &parsed); err != nil {
		return true
	}
	if parsed.DocsEnabled == nil {
		return true
	}
	return *parsed.DocsEnabled
}

func validateDocsEnabledSetting(incoming map[string]any) error {
	raw, exists := incoming[docsEnabledSettingKey]
	if !exists || raw == nil {
		return nil
	}
	if _, ok := raw.(bool); !ok {
		return fmt.Errorf("%s must be a boolean", docsEnabledSettingKey)
	}
	return nil
}

// RequireDocsEnabled rejects requests to Workspace Docs endpoints when the
// target workspace has disabled Docs (`settings.docs_enabled === false`).
func (h *Handler) RequireDocsEnabled(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		workspaceID := h.resolveWorkspaceID(r)
		wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
		if !ok {
			return
		}
		ws, err := h.Queries.GetWorkspace(r.Context(), wsUUID)
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "workspace not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load workspace")
			return
		}
		if !workspaceDocsEnabled(ws.Settings) {
			writeFeatureDisabled(w, "docs_disabled", "docs are disabled for this workspace")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *Handler) docWorkspace(w http.ResponseWriter, r *http.Request) (string, pgtype.UUID, string, bool) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return "", pgtype.UUID{}, "", false
	}
	workspaceID := h.resolveWorkspaceID(r)
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return "", pgtype.UUID{}, "", false
	}
	return userID, wsUUID, workspaceID, true
}

func (h *Handler) loadDoc(w http.ResponseWriter, r *http.Request, wsUUID pgtype.UUID) (db.Doc, bool) {
	docUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "doc id")
	if !ok {
		return db.Doc{}, false
	}
	doc, err := h.Queries.GetDoc(r.Context(), db.GetDocParams{ID: docUUID, WorkspaceID: wsUUID})
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "doc not found")
		} else {
			writeError(w, http.StatusInternalServerError, "failed to load doc")
		}
		return db.Doc{}, false
	}
	if !canAccessDoc(doc.Visibility, doc.OwnerID, h.docViewerID(r)) {
		writeError(w, http.StatusNotFound, "doc not found")
		return db.Doc{}, false
	}
	return doc, true
}

// lockDocForWrite is loadDoc inside a write transaction: it locks the doc row
// before the access check, so a concurrent visibility change (MoveDoc,
// MoveDocFolder) or delete either commits first and is seen here, or waits
// until this write commits. Callers publish events with the returned doc,
// whose visibility is the one the write ran under.
//
// viewer is resolved by the caller before the transaction opens: resolving it
// may read through the pool, and a request holding the doc row lock must not
// wait on a second pool connection.
func (h *Handler) lockDocForWrite(w http.ResponseWriter, r *http.Request, q *db.Queries, wsUUID, viewer pgtype.UUID, failMsg string) (db.Doc, bool) {
	docUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "doc id")
	if !ok {
		return db.Doc{}, false
	}
	doc, err := q.GetDocForUpdate(r.Context(), db.GetDocForUpdateParams{ID: docUUID, WorkspaceID: wsUUID})
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "doc not found")
		} else {
			writeError(w, http.StatusInternalServerError, failMsg)
		}
		return db.Doc{}, false
	}
	if !canAccessDoc(doc.Visibility, doc.OwnerID, viewer) {
		writeError(w, http.StatusNotFound, "doc not found")
		return db.Doc{}, false
	}
	return doc, true
}

// requireDocFolder checks that a target folder exists in the workspace and is
// visible to viewer. A nil or empty id means root (returns nil folder).
func requireDocFolder(ctx context.Context, w http.ResponseWriter, q *db.Queries, wsUUID pgtype.UUID, viewer pgtype.UUID, id *string, field string) (pgtype.UUID, *db.DocFolder, bool) {
	if id == nil || *id == "" {
		return pgtype.UUID{}, nil, true
	}
	folderUUID, ok := parseUUIDOrBadRequest(w, *id, field)
	if !ok {
		return pgtype.UUID{}, nil, false
	}
	folder, err := q.GetDocFolder(ctx, db.GetDocFolderParams{ID: folderUUID, WorkspaceID: wsUUID})
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusBadRequest, "folder not found")
		} else {
			writeError(w, http.StatusInternalServerError, "failed to load folder")
		}
		return pgtype.UUID{}, nil, false
	}
	if !canAccessDoc(folder.Visibility, folder.OwnerID, viewer) {
		writeError(w, http.StatusBadRequest, "folder not found")
		return pgtype.UUID{}, nil, false
	}
	return folderUUID, &folder, true
}

// ListDocTree returns folders and docs (metadata only) visible to the caller
// in the workspace.
func (h *Handler) ListDocTree(w http.ResponseWriter, r *http.Request) {
	_, wsUUID, _, ok := h.docWorkspace(w, r)
	if !ok {
		return
	}
	scope, ok := parseDocScope(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "scope must be all, workspace, or private")
		return
	}
	viewer := h.docViewerID(r)
	if scope == docScopePrivate && !viewer.Valid {
		writeJSON(w, http.StatusOK, map[string]any{"folders": []DocFolderResponse{}, "docs": []DocSummaryResponse{}})
		return
	}
	folders, err := h.Queries.ListVisibleDocFolders(r.Context(), db.ListVisibleDocFoldersParams{
		WorkspaceID: wsUUID,
		Scope:       scope,
		OwnerID:     viewer,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list folders")
		return
	}
	docs, err := h.Queries.ListVisibleDocs(r.Context(), db.ListVisibleDocsParams{
		WorkspaceID: wsUUID,
		Scope:       scope,
		OwnerID:     viewer,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list docs")
		return
	}
	folderResp := make([]DocFolderResponse, len(folders))
	for i, f := range folders {
		folderResp[i] = docFolderToResponse(f)
	}
	docResp := make([]DocSummaryResponse, len(docs))
	for i, d := range docs {
		docResp[i] = docListRowToSummary(d)
	}
	writeJSON(w, http.StatusOK, map[string]any{"folders": folderResp, "docs": docResp})
}

func (h *Handler) GetDoc(w http.ResponseWriter, r *http.Request) {
	userID, wsUUID, workspaceID, ok := h.docWorkspace(w, r)
	if !ok {
		return
	}
	doc, ok := h.loadDoc(w, r, wsUUID)
	if !ok {
		return
	}
	// Agents and the CLI read what people have typed so far. Editors in the
	// app already see it live, and refetch on every save. A doc over the
	// limit is never open for live editing.
	if h.Collab != nil && !fieldlimit.DocOverLiveLimit(doc.Content) {
		actorType, _ := h.resolveActor(r, userID, workspaceID)
		if actorType == "agent" || r.URL.Query().Get("flush") == "true" {
			h.flushDocCollab(r.Context(), doc.ID)
			if doc, ok = h.loadDoc(w, r, wsUUID); !ok {
				return
			}
		}
	}
	writeJSON(w, http.StatusOK, DocResponse{DocSummaryResponse: docToSummary(doc), Content: doc.Content})
}

type CreateDocRequest struct {
	Title      string  `json:"title"`
	Content    string  `json:"content"`
	FolderID   *string `json:"folder_id"`
	Visibility string  `json:"visibility"`
	Message    string  `json:"message"`
}

func (h *Handler) CreateDoc(w http.ResponseWriter, r *http.Request) {
	userID, wsUUID, workspaceID, ok := h.docWorkspace(w, r)
	if !ok {
		return
	}
	var req CreateDocRequest
	r.Body = http.MaxBytesReader(w, r.Body, docBodyMaxBytes)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	// PostgreSQL TEXT rejects NUL, which survives a JSON round trip.
	req.Title = strings.TrimSpace(sanitizeNullBytes(req.Title))
	req.Content = sanitizeNullBytes(req.Content)
	req.Message = sanitizeNullBytes(req.Message)
	if !validateDocTitle(w, req.Title) || !validateDocContent(w, req.Content) || !validateDocMessage(w, req.Message) {
		return
	}
	if req.Visibility != "" && !validDocVisibility(req.Visibility) {
		writeError(w, http.StatusBadRequest, "visibility must be workspace or private")
		return
	}
	if writeIfFieldTooLong(w, fieldlimit.CheckDocContent(req.Content, "")) {
		return
	}

	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	taskID, issueID := h.docTaskContext(r, actorType)
	viewer := h.docViewerID(r)

	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create doc")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	if err := qtx.LockDocTree(ctx, wsUUID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create doc")
		return
	}
	folderUUID, parentFolder, ok := requireDocFolder(ctx, w, qtx, wsUUID, viewer, req.FolderID, "folder_id")
	if !ok {
		return
	}
	visibility := docVisibilityWorkspace
	var ownerID pgtype.UUID
	if parentFolder != nil {
		if req.Visibility != "" && req.Visibility != parentFolder.Visibility {
			writeError(w, http.StatusBadRequest, "visibility does not match destination folder")
			return
		}
		visibility = parentFolder.Visibility
		ownerID = parentFolder.OwnerID
	} else if req.Visibility == docVisibilityPrivate {
		if !viewer.Valid {
			writeError(w, http.StatusForbidden, "private docs can only be created by a member or their own agent")
			return
		}
		visibility = docVisibilityPrivate
		ownerID = viewer
	} else if req.Visibility == "" {
		visibility, ownerID = h.defaultCreateDocVisibility(ctx, qtx, r, wsUUID, viewer)
	}
	doc, err := qtx.CreateDoc(ctx, db.CreateDocParams{
		WorkspaceID: wsUUID,
		FolderID:    folderUUID,
		Title:       req.Title,
		Content:     req.Content,
		Visibility:  visibility,
		OwnerID:     ownerID,
		AuthorType:  actorType,
		AuthorID:    parseUUID(actorID),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create doc")
		return
	}
	if _, err := qtx.InsertDocVersion(ctx, db.InsertDocVersionParams{
		DocID:        doc.ID,
		WorkspaceID:  wsUUID,
		Number:       1,
		Title:        doc.Title,
		Content:      doc.Content,
		AuthorType:   actorType,
		AuthorID:     parseUUID(actorID),
		Message:      req.Message,
		Action:       "create",
		TaskID:       taskID,
		IssueID:      issueID,
		Contributors: docContributorsJSON([]DocContributor{{Type: actorType, ID: actorID}}),
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create doc")
		return
	}
	if err := recordDocRevision(ctx, qtx, doc); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create doc")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create doc")
		return
	}

	h.publishDocEvent(protocol.EventDocCreated, workspaceID, actorType, actorID, doc.Visibility, doc.OwnerID, map[string]any{"doc": docToSummary(doc)})
	writeJSON(w, http.StatusCreated, DocResponse{DocSummaryResponse: docToSummary(doc), Content: doc.Content})
}

type UpdateDocRequest struct {
	Title        *string `json:"title"`
	Content      *string `json:"content"`
	BaseRevision int64   `json:"base_revision"`
	Message      string  `json:"message"`
	Action       string  `json:"action"`
	ActionRef    *int32  `json:"action_ref"`
}

// UpdateDoc appends a snapshot after checking the writer's base revision.
func (h *Handler) UpdateDoc(w http.ResponseWriter, r *http.Request) {
	userID, wsUUID, workspaceID, ok := h.docWorkspace(w, r)
	if !ok {
		return
	}
	docUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "doc id")
	if !ok {
		return
	}
	var req UpdateDocRequest
	r.Body = http.MaxBytesReader(w, r.Body, docBodyMaxBytes)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.BaseRevision <= 0 {
		writeError(w, http.StatusBadRequest, "base_revision is required")
		return
	}
	if req.Action == "" {
		req.Action = "edit"
	}
	if !contains(validDocActions, req.Action) {
		writeError(w, http.StatusBadRequest, "action must be edit or restore")
		return
	}
	if req.Action != "edit" && (req.ActionRef == nil || *req.ActionRef <= 0) {
		writeError(w, http.StatusBadRequest, "action_ref is required for restore")
		return
	}
	if req.Title != nil {
		trimmed := strings.TrimSpace(sanitizeNullBytes(*req.Title))
		req.Title = &trimmed
		if !validateDocTitle(w, trimmed) {
			return
		}
	}
	if req.Content != nil {
		content := sanitizeNullBytes(*req.Content)
		req.Content = &content
		if !validateDocContent(w, content) {
			return
		}
	}
	req.Message = sanitizeNullBytes(req.Message)
	if !validateDocMessage(w, req.Message) {
		return
	}

	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	taskID, issueID := h.docTaskContext(r, actorType)

	ctx := r.Context()
	if h.Collab != nil {
		actor := h.collabActor(ctx, actorType, actorID)
		if h.updateDocViaCollab(w, r, wsUUID, docUUID, req, actor, taskID) {
			return
		}
		// A transition to solo editing must finish before live joins resume.
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, docDirectWriteTimeout)
		defer cancel()
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update doc")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)

	doc, err := qtx.GetDocForUpdate(ctx, db.GetDocForUpdateParams{ID: docUUID, WorkspaceID: wsUUID})
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "doc not found")
		} else {
			writeError(w, http.StatusInternalServerError, "failed to update doc")
		}
		return
	}
	if !canAccessDoc(doc.Visibility, doc.OwnerID, h.docViewerID(r)) {
		writeError(w, http.StatusNotFound, "doc not found")
		return
	}
	if doc.Revision != req.BaseRevision {
		writeRevisionConflict(w, "doc", doc.ID, req.BaseRevision, doc.Revision)
		return
	}

	title, content := doc.Title, doc.Content
	if req.Action == "restore" {
		source, err := qtx.GetDocVersion(ctx, db.GetDocVersionParams{DocID: doc.ID, Number: *req.ActionRef})
		if err != nil {
			if isNotFound(err) {
				writeError(w, http.StatusBadRequest, "version not found")
			} else {
				writeError(w, http.StatusInternalServerError, "failed to update doc")
			}
			return
		}
		title, content = source.Title, source.Content
	} else {
		if req.Title != nil {
			title = *req.Title
		}
		if req.Content != nil {
			content = *req.Content
		}
	}
	if writeIfFieldTooLong(w, fieldlimit.CheckDocContent(content, doc.Content)) {
		return
	}
	if req.Action == "edit" && title == doc.Title && content == doc.Content {
		writeJSON(w, http.StatusOK, DocResponse{DocSummaryResponse: docToSummary(doc), Content: doc.Content})
		return
	}
	// Autosave writes every pause; keep one snapshot per editing stretch
	// instead of one per pause.
	updated, number, err := commitDocWrite(ctx, qtx, doc, docWrite{
		title: title, content: content, actorType: actorType, actorID: actorID,
		message: req.Message, action: req.Action, actionRef: req.ActionRef,
		taskID: taskID, issueID: issueID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update doc")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update doc")
		return
	}

	h.publishDocEvent(protocol.EventDocUpdated, workspaceID, actorType, actorID, updated.Visibility, updated.OwnerID, map[string]any{
		"doc":     docToSummary(updated),
		"version": number,
	})
	writeJSON(w, http.StatusOK, DocResponse{DocSummaryResponse: docToSummary(updated), Content: updated.Content})
}

type MoveDocRequest struct {
	FolderID   *string `json:"folder_id"`
	Visibility *string `json:"visibility"`
}

func (h *Handler) MoveDoc(w http.ResponseWriter, r *http.Request) {
	userID, wsUUID, workspaceID, ok := h.docWorkspace(w, r)
	if !ok {
		return
	}
	docUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "doc id")
	if !ok {
		return
	}
	var req MoveDocRequest
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Visibility != nil && !validDocVisibility(*req.Visibility) {
		writeError(w, http.StatusBadRequest, "visibility must be workspace or private")
		return
	}
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	viewer := h.docViewerID(r)

	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to move doc")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	if err := qtx.LockDocTree(ctx, wsUUID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to move doc")
		return
	}
	existing, err := qtx.GetDoc(ctx, db.GetDocParams{ID: docUUID, WorkspaceID: wsUUID})
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "doc not found")
		} else {
			writeError(w, http.StatusInternalServerError, "failed to move doc")
		}
		return
	}
	if !canAccessDoc(existing.Visibility, existing.OwnerID, viewer) {
		writeError(w, http.StatusNotFound, "doc not found")
		return
	}
	folderUUID, destFolder, ok := requireDocFolder(ctx, w, qtx, wsUUID, viewer, req.FolderID, "folder_id")
	if !ok {
		return
	}

	destVis := existing.Visibility
	destOwner := existing.OwnerID
	if destFolder != nil {
		if req.Visibility != nil && *req.Visibility != destFolder.Visibility {
			writeError(w, http.StatusBadRequest, "visibility does not match destination folder")
			return
		}
		if destFolder.Visibility != existing.Visibility && req.Visibility == nil {
			writeErrorCode(w, http.StatusBadRequest, "visibility_change_required", "moving a doc across workspace and private scopes requires explicit visibility")
			return
		}
		destVis = destFolder.Visibility
		destOwner = destFolder.OwnerID
	} else if req.Visibility != nil {
		destVis = *req.Visibility
	}

	visibilityChanged := destVis != existing.Visibility
	if visibilityChanged {
		newOwner, ok := h.requireDocVisibilityChange(w, r, workspaceID, destVis, "doc", func(aid string, member db.Member) bool {
			return h.canReclaimDocItem(r, wsUUID, aid, member, existing.CreatedByType, existing.CreatedByID)
		})
		if !ok {
			return
		}
		destOwner = newOwner
	}

	doc, err := qtx.MoveDoc(ctx, db.MoveDocParams{
		FolderID:    folderUUID,
		Visibility:  destVis,
		OwnerID:     destOwner,
		ID:          docUUID,
		WorkspaceID: wsUUID,
	})
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "doc not found")
		} else {
			writeError(w, http.StatusInternalServerError, "failed to move doc")
		}
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to move doc")
		return
	}

	summary := docToSummary(doc)
	if visibilityChanged && doc.Visibility == docVisibilityPrivate {
		// Cancel active runs on this doc originated by other members now that it is private.
		if err := h.TaskService.CancelTasksForDocExceptOriginator(ctx, doc.ID, doc.OwnerID); err != nil {
			slog.Warn("reclaim doc: cancel non-owner runs failed", "doc_id", uuidToString(doc.ID), "error", err)
		}
		// Workspace broadcast carries only the doc_id so former viewers drop it
		// from cache and collab revalidates live editors without leaking private metadata.
		h.publish(protocol.EventDocUpdated, workspaceID, actorType, actorID, map[string]any{
			"doc_id":             uuidToString(doc.ID),
			"visibility_changed": true,
		})
		h.publishDocEvent(protocol.EventDocUpdated, workspaceID, actorType, actorID, doc.Visibility, doc.OwnerID, map[string]any{
			"doc": summary,
		})
	} else if visibilityChanged {
		h.publish(protocol.EventDocUpdated, workspaceID, actorType, actorID, map[string]any{
			"doc":                summary,
			"visibility_changed": true,
		})
	} else {
		h.publishDocEvent(protocol.EventDocUpdated, workspaceID, actorType, actorID, doc.Visibility, doc.OwnerID, map[string]any{"doc": summary})
	}
	writeJSON(w, http.StatusOK, summary)
}

func (h *Handler) DeleteDoc(w http.ResponseWriter, r *http.Request) {
	userID, wsUUID, workspaceID, ok := h.docWorkspace(w, r)
	if !ok {
		return
	}
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "doc id")
	if !ok {
		return
	}
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, 500, "failed to delete doc")
		return
	}
	defer tx.Rollback(ctx)
	q := h.Queries.WithTx(tx)
	doc, err := q.GetDocForUpdate(ctx, db.GetDocForUpdateParams{ID: id, WorkspaceID: wsUUID})
	if err != nil {
		if isNotFound(err) {
			writeError(w, 404, "doc not found")
		} else {
			writeError(w, 500, "failed to delete doc")
		}
		return
	}
	if !canAccessDoc(doc.Visibility, doc.OwnerID, h.docViewerID(r)) {
		writeError(w, 404, "doc not found")
		return
	}
	if !h.requireDocDeletionFor(w, r, doc) {
		return
	}
	if err = q.DeleteDoc(ctx, db.DeleteDocParams{ID: id, WorkspaceID: wsUUID}); err != nil {
		writeError(w, 500, "failed to delete doc")
		return
	}
	if err = tx.Commit(ctx); err != nil {
		writeError(w, 500, "failed to delete doc")
		return
	}
	// Runs answering the doc's discussions have nothing left to answer.
	if err := h.TaskService.CancelTasksForDoc(ctx, id); err != nil {
		slog.Warn("delete doc: cancel doc runs failed", "doc_id", uuidToString(id), "error", err)
	}
	h.publishDocEvent(protocol.EventDocDeleted, workspaceID, actorType, actorID, doc.Visibility, doc.OwnerID, map[string]any{"doc_id": uuidToString(id)})
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) ListDocVersions(w http.ResponseWriter, r *http.Request) {
	_, wsUUID, workspaceID, ok := h.docWorkspace(w, r)
	if !ok {
		return
	}
	doc, ok := h.loadDoc(w, r, wsUUID)
	if !ok {
		return
	}
	rows, err := h.Queries.ListDocVersions(r.Context(), db.ListDocVersionsParams{DocID: doc.ID, Limit: docVersionsMax})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list versions")
		return
	}
	versions := make([]DocVersionResponse, len(rows))
	issueIDs := make([]pgtype.UUID, len(rows))
	for i, v := range rows {
		versions[i] = docVersionRowToResponse(v)
		issueIDs[i] = v.IssueID
	}
	if !h.hideDocVersionIssues(w, r, workspaceID, versions, issueIDs) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"versions": versions})
}

func (h *Handler) GetDocVersion(w http.ResponseWriter, r *http.Request) {
	_, wsUUID, workspaceID, ok := h.docWorkspace(w, r)
	if !ok {
		return
	}
	doc, ok := h.loadDoc(w, r, wsUUID)
	if !ok {
		return
	}
	number, err := strconv.ParseInt(chi.URLParam(r, "number"), 10, 32)
	if err != nil || number <= 0 {
		writeError(w, http.StatusBadRequest, "invalid version number")
		return
	}
	v, err := h.Queries.GetDocVersion(r.Context(), db.GetDocVersionParams{DocID: doc.ID, Number: int32(number)})
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "version not found")
		} else {
			writeError(w, http.StatusInternalServerError, "failed to load version")
		}
		return
	}
	versions := []DocVersionResponse{docVersionToResponse(v, true)}
	if !h.hideDocVersionIssues(w, r, workspaceID, versions, []pgtype.UUID{v.IssueID}) {
		return
	}
	writeJSON(w, http.StatusOK, versions[0])
}

// hideDocVersionIssues clears issue_id on the versions whose issue sits in a
// private project the caller cannot see (MUL-8472). The edit and its task_id
// stay, as a restricted run does in an agent's history. versions and issueIDs
// are parallel slices. It writes a 500 and returns false when access cannot
// be resolved.
func (h *Handler) hideDocVersionIssues(w http.ResponseWriter, r *http.Request, workspaceID string, versions []DocVersionResponse, issueIDs []pgtype.UUID) bool {
	hidden, ok := h.requestHiddenProjects(w, r, workspaceID)
	if !ok {
		return false
	}
	named := make([]pgtype.UUID, 0, len(issueIDs))
	for _, id := range issueIDs {
		if id.Valid {
			named = append(named, id)
		}
	}
	hiddenIssues, err := h.hiddenIssueIDs(r, hidden, named)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to resolve project access")
		return false
	}
	for i, id := range issueIDs {
		if _, hide := hiddenIssues[id]; hide {
			versions[i].IssueID = nil
		}
	}
	return true
}

// --- Folders ---

type CreateDocFolderRequest struct {
	Title      string  `json:"title"`
	ParentID   *string `json:"parent_id"`
	Visibility string  `json:"visibility"`
}

func validateDocFolderTitle(w http.ResponseWriter, title string) bool {
	if l := utf8.RuneCountInString(title); l < 1 || l > 200 {
		writeError(w, http.StatusBadRequest, "folder name must be between 1 and 200 characters")
		return false
	}
	return true
}

func (h *Handler) CreateDocFolder(w http.ResponseWriter, r *http.Request) {
	userID, wsUUID, workspaceID, ok := h.docWorkspace(w, r)
	if !ok {
		return
	}
	var req CreateDocFolderRequest
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	req.Title = strings.TrimSpace(sanitizeNullBytes(req.Title))
	if !validateDocFolderTitle(w, req.Title) {
		return
	}
	if req.Visibility != "" && !validDocVisibility(req.Visibility) {
		writeError(w, http.StatusBadRequest, "visibility must be workspace or private")
		return
	}
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	viewer := h.docViewerID(r)

	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create folder")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	if err := qtx.LockDocTree(ctx, wsUUID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create folder")
		return
	}
	parentUUID, parentFolder, ok := requireDocFolder(ctx, w, qtx, wsUUID, viewer, req.ParentID, "parent_id")
	if !ok {
		return
	}
	visibility := docVisibilityWorkspace
	var ownerID pgtype.UUID
	if parentFolder != nil {
		if req.Visibility != "" && req.Visibility != parentFolder.Visibility {
			writeError(w, http.StatusBadRequest, "visibility does not match parent folder")
			return
		}
		visibility = parentFolder.Visibility
		ownerID = parentFolder.OwnerID
	} else if req.Visibility == docVisibilityPrivate {
		if !viewer.Valid {
			writeError(w, http.StatusForbidden, "private folders can only be created by a member or their own agent")
			return
		}
		visibility = docVisibilityPrivate
		ownerID = viewer
	} else if req.Visibility == "" {
		visibility, ownerID = h.defaultCreateDocVisibility(ctx, qtx, r, wsUUID, viewer)
	}
	folder, err := qtx.CreateDocFolder(ctx, db.CreateDocFolderParams{
		WorkspaceID:   wsUUID,
		ParentID:      parentUUID,
		Title:         req.Title,
		Visibility:    visibility,
		OwnerID:       ownerID,
		CreatedByType: actorType,
		CreatedByID:   parseUUID(actorID),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create folder")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create folder")
		return
	}
	resp := docFolderToResponse(folder)
	h.publishDocEvent(protocol.EventDocFolderCreated, workspaceID, actorType, actorID, folder.Visibility, folder.OwnerID, map[string]any{"folder": resp})
	writeJSON(w, http.StatusCreated, resp)
}

type UpdateDocFolderRequest struct {
	Title string `json:"title"`
}

func (h *Handler) UpdateDocFolder(w http.ResponseWriter, r *http.Request) {
	userID, wsUUID, workspaceID, ok := h.docWorkspace(w, r)
	if !ok {
		return
	}
	folderUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "folder id")
	if !ok {
		return
	}
	var req UpdateDocFolderRequest
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	req.Title = strings.TrimSpace(sanitizeNullBytes(req.Title))
	if !validateDocFolderTitle(w, req.Title) {
		return
	}
	// Check access and rename under the doc tree
	// lock that visibility changes (MoveDocFolder) take, so a folder made
	// private between the check and the write cannot be renamed by a former
	// viewer, and the event below uses the visibility the write saw. The
	// viewer is resolved before the lock is held (see lockDocForWrite).
	viewer := h.docViewerID(r)
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to rename folder")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	if err := qtx.LockDocTree(ctx, wsUUID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to rename folder")
		return
	}
	existing, err := qtx.GetDocFolder(ctx, db.GetDocFolderParams{ID: folderUUID, WorkspaceID: wsUUID})
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "folder not found")
		} else {
			writeError(w, http.StatusInternalServerError, "failed to rename folder")
		}
		return
	}
	if !canAccessDoc(existing.Visibility, existing.OwnerID, viewer) {
		writeError(w, http.StatusNotFound, "folder not found")
		return
	}
	folder, err := qtx.RenameDocFolder(ctx, db.RenameDocFolderParams{Title: req.Title, ID: folderUUID, WorkspaceID: wsUUID})
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "folder not found")
		} else {
			writeError(w, http.StatusInternalServerError, "failed to rename folder")
		}
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to rename folder")
		return
	}
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	resp := docFolderToResponse(folder)
	h.publishDocEvent(protocol.EventDocFolderUpdated, workspaceID, actorType, actorID, folder.Visibility, folder.OwnerID, map[string]any{"folder": resp})
	writeJSON(w, http.StatusOK, resp)
}

type MoveDocFolderRequest struct {
	ParentID   *string `json:"parent_id"`
	Visibility *string `json:"visibility"`
}

// docFolderCreatesCycle reports whether putting folder under newParent would
// make it its own ancestor.
func docFolderCreatesCycle(folders []db.DocFolder, folder, newParent pgtype.UUID) bool {
	if !newParent.Valid {
		return false
	}
	parentOf := make(map[pgtype.UUID]pgtype.UUID, len(folders))
	for _, f := range folders {
		parentOf[f.ID] = f.ParentID
	}
	cur := newParent
	for steps := 0; cur.Valid && steps <= len(folders); steps++ {
		if cur == folder {
			return true
		}
		cur = parentOf[cur]
	}
	return false
}

func (h *Handler) MoveDocFolder(w http.ResponseWriter, r *http.Request) {
	userID, wsUUID, workspaceID, ok := h.docWorkspace(w, r)
	if !ok {
		return
	}
	folderUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "folder id")
	if !ok {
		return
	}
	var req MoveDocFolderRequest
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Visibility != nil && !validDocVisibility(*req.Visibility) {
		writeError(w, http.StatusBadRequest, "visibility must be workspace or private")
		return
	}
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	viewer := h.docViewerID(r)

	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to move folder")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	if err := qtx.LockDocTree(ctx, wsUUID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to move folder")
		return
	}
	existing, err := qtx.GetDocFolder(ctx, db.GetDocFolderParams{ID: folderUUID, WorkspaceID: wsUUID})
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "folder not found")
		} else {
			writeError(w, http.StatusInternalServerError, "failed to move folder")
		}
		return
	}
	if !canAccessDoc(existing.Visibility, existing.OwnerID, viewer) {
		writeError(w, http.StatusNotFound, "folder not found")
		return
	}
	parentUUID, destParent, ok := requireDocFolder(ctx, w, qtx, wsUUID, viewer, req.ParentID, "parent_id")
	if !ok {
		return
	}
	folders, err := qtx.ListDocFolders(ctx, wsUUID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to move folder")
		return
	}
	if docFolderCreatesCycle(folders, folderUUID, parentUUID) {
		writeErrorCode(w, http.StatusBadRequest, "folder_cycle", "a folder cannot be moved into itself or one of its subfolders")
		return
	}

	destVis := existing.Visibility
	destOwner := existing.OwnerID
	if destParent != nil {
		if req.Visibility != nil && *req.Visibility != destParent.Visibility {
			writeError(w, http.StatusBadRequest, "visibility does not match destination folder")
			return
		}
		if destParent.Visibility != existing.Visibility && req.Visibility == nil {
			writeErrorCode(w, http.StatusBadRequest, "visibility_change_required", "moving a folder across workspace and private scopes requires explicit visibility")
			return
		}
		destVis = destParent.Visibility
		destOwner = destParent.OwnerID
	} else if req.Visibility != nil {
		destVis = *req.Visibility
	}

	visibilityChanged := destVis != existing.Visibility
	if visibilityChanged {
		var subtreeFolders []db.ListDocFolderSubtreeFoldersRow
		var subtreeDocs []db.ListDocFolderSubtreeDocsRow
		if destVis == docVisibilityPrivate {
			subtreeFolders, err = qtx.ListDocFolderSubtreeFolders(ctx, db.ListDocFolderSubtreeFoldersParams{
				FolderID: folderUUID, WorkspaceID: wsUUID,
			})
			if err != nil {
				writeError(w, http.StatusInternalServerError, "failed to move folder")
				return
			}
			subtreeDocs, err = qtx.ListDocFolderSubtreeDocs(ctx, db.ListDocFolderSubtreeDocsParams{
				FolderID: folderUUID, WorkspaceID: wsUUID,
			})
			if err != nil {
				writeError(w, http.StatusInternalServerError, "failed to move folder")
				return
			}
		}
		newOwner, ok := h.requireDocVisibilityChange(w, r, workspaceID, destVis, "folder", func(aid string, member db.Member) bool {
			if roleAllowed(member.Role, "owner", "admin") {
				return true
			}
			for _, sf := range subtreeFolders {
				if !h.canReclaimDocItem(r, wsUUID, aid, member, sf.CreatedByType, sf.CreatedByID) {
					return false
				}
			}
			for _, sd := range subtreeDocs {
				if !h.canReclaimDocItem(r, wsUUID, aid, member, sd.CreatedByType, sd.CreatedByID) {
					return false
				}
			}
			return true
		})
		if !ok {
			return
		}
		destOwner = newOwner
	}

	folder, err := qtx.MoveDocFolder(ctx, db.MoveDocFolderParams{
		ParentID:    parentUUID,
		Visibility:  destVis,
		OwnerID:     destOwner,
		ID:          folderUUID,
		WorkspaceID: wsUUID,
	})
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "folder not found")
		} else {
			writeError(w, http.StatusInternalServerError, "failed to move folder")
		}
		return
	}
	var affectedDocUUIDs []pgtype.UUID
	if visibilityChanged {
		if err := qtx.UpdateDocFolderSubtreeVisibility(ctx, db.UpdateDocFolderSubtreeVisibilityParams{
			FolderID:    folderUUID,
			WorkspaceID: wsUUID,
			Visibility:  destVis,
			OwnerID:     destOwner,
		}); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to move folder")
			return
		}
		affectedDocUUIDs, err = qtx.UpdateDocFolderSubtreeDocsVisibility(ctx, db.UpdateDocFolderSubtreeDocsVisibilityParams{
			FolderID:    folderUUID,
			WorkspaceID: wsUUID,
			Visibility:  destVis,
			OwnerID:     destOwner,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to move folder")
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to move folder")
		return
	}

	resp := docFolderToResponse(folder)
	if visibilityChanged && folder.Visibility == docVisibilityPrivate {
		affectedDocIDs := make([]string, len(affectedDocUUIDs))
		for i, id := range affectedDocUUIDs {
			affectedDocIDs[i] = uuidToString(id)
			if err := h.TaskService.CancelTasksForDocExceptOriginator(ctx, id, folder.OwnerID); err != nil {
				slog.Warn("reclaim folder: cancel non-owner runs failed", "doc_id", affectedDocIDs[i], "error", err)
			}
		}
		h.publish(protocol.EventDocFolderUpdated, workspaceID, actorType, actorID, map[string]any{
			"folder_id":          uuidToString(folder.ID),
			"doc_ids":            affectedDocIDs,
			"visibility_changed": true,
		})
		h.publishDocEvent(protocol.EventDocFolderUpdated, workspaceID, actorType, actorID, folder.Visibility, folder.OwnerID, map[string]any{
			"folder": resp,
		})
	} else if visibilityChanged {
		h.publish(protocol.EventDocFolderUpdated, workspaceID, actorType, actorID, map[string]any{
			"folder":             resp,
			"visibility_changed": true,
		})
	} else {
		h.publishDocEvent(protocol.EventDocFolderUpdated, workspaceID, actorType, actorID, folder.Visibility, folder.OwnerID, map[string]any{"folder": resp})
	}
	writeJSON(w, http.StatusOK, resp)
}

// DeleteDocFolder removes an empty folder. Non-empty folders are refused so a
// misclick can never take docs and their history with it.
func (h *Handler) DeleteDocFolder(w http.ResponseWriter, r *http.Request) {
	userID, wsUUID, workspaceID, ok := h.docWorkspace(w, r)
	if !ok {
		return
	}
	folderUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "folder id")
	if !ok {
		return
	}
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete folder")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	if err := qtx.LockDocTree(ctx, wsUUID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete folder")
		return
	}
	folder, err := qtx.GetDocFolder(ctx, db.GetDocFolderParams{ID: folderUUID, WorkspaceID: wsUUID})
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "folder not found")
		} else {
			writeError(w, http.StatusInternalServerError, "failed to delete folder")
		}
		return
	}
	if !canAccessDoc(folder.Visibility, folder.OwnerID, h.docViewerID(r)) {
		writeError(w, http.StatusNotFound, "folder not found")
		return
	}
	if !h.requireDocFolderDeletionFor(w, r, folder) {
		return
	}
	children, err := qtx.CountDocFolderChildren(ctx, db.CountDocFolderChildrenParams{WorkspaceID: wsUUID, FolderID: folderUUID})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete folder")
		return
	}
	if children > 0 {
		writeErrorCode(w, http.StatusConflict, "folder_not_empty", "move or delete the folder's contents first")
		return
	}
	if err := qtx.DeleteDocFolder(ctx, db.DeleteDocFolderParams{ID: folderUUID, WorkspaceID: wsUUID}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete folder")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete folder")
		return
	}
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	h.publishDocEvent(protocol.EventDocFolderDeleted, workspaceID, actorType, actorID, folder.Visibility, folder.OwnerID, map[string]any{"folder_id": uuidToString(folderUUID)})
	w.WriteHeader(http.StatusNoContent)
}

const maxDocReorderBatch = 2000

type ReorderDocTreeRequest struct {
	Kind       string   `json:"kind"`
	ParentID   *string  `json:"parent_id"`
	Visibility string   `json:"visibility"`
	OrderedIDs []string `json:"ordered_ids"`
}

// ReorderDocTree atomically updates the manual order (and optionally parent
// folder) of sibling folders or docs within one visibility scope.
func (h *Handler) ReorderDocTree(w http.ResponseWriter, r *http.Request) {
	userID, wsUUID, workspaceID, ok := h.docWorkspace(w, r)
	if !ok {
		return
	}
	var req ReorderDocTreeRequest
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Kind != "folder" && req.Kind != "doc" {
		writeError(w, http.StatusBadRequest, "kind must be folder or doc")
		return
	}
	if req.Visibility != "" && !validDocVisibility(req.Visibility) {
		writeError(w, http.StatusBadRequest, "visibility must be workspace or private")
		return
	}
	if len(req.OrderedIDs) == 0 || len(req.OrderedIDs) > maxDocReorderBatch {
		writeError(w, http.StatusBadRequest, "ordered_ids must contain between 1 and 2000 ids")
		return
	}
	ids := make([]pgtype.UUID, len(req.OrderedIDs))
	seen := make(map[pgtype.UUID]struct{}, len(req.OrderedIDs))
	for i, raw := range req.OrderedIDs {
		id, ok := parseUUIDOrBadRequest(w, raw, "ordered_ids")
		if !ok {
			return
		}
		if _, dup := seen[id]; dup {
			writeError(w, http.StatusBadRequest, "ordered_ids must not contain duplicates")
			return
		}
		seen[id] = struct{}{}
		ids[i] = id
	}

	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	viewer := h.docViewerID(r)
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to reorder docs")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	if err := qtx.LockDocTree(ctx, wsUUID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to reorder docs")
		return
	}
	parentUUID, parentFolder, ok := requireDocFolder(ctx, w, qtx, wsUUID, viewer, req.ParentID, "parent_id")
	if !ok {
		return
	}
	targetVis := docVisibilityWorkspace
	var targetOwner pgtype.UUID
	if parentFolder != nil {
		if req.Visibility != "" && req.Visibility != parentFolder.Visibility {
			writeError(w, http.StatusBadRequest, "visibility does not match parent folder")
			return
		}
		targetVis = parentFolder.Visibility
		targetOwner = parentFolder.OwnerID
	} else if req.Visibility == docVisibilityPrivate {
		if !viewer.Valid {
			writeError(w, http.StatusForbidden, "private docs can only be reordered by their owner")
			return
		}
		targetVis = docVisibilityPrivate
		targetOwner = viewer
	}

	offset := float64(len(ids)) + 1
	if req.Kind == "folder" {
		folders, err := qtx.ListDocFolders(ctx, wsUUID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to reorder folders")
			return
		}
		existing := make(map[pgtype.UUID]db.DocFolder, len(folders))
		for _, f := range folders {
			existing[f.ID] = f
		}
		for _, id := range ids {
			f, exists := existing[id]
			if !exists || !canAccessDoc(f.Visibility, f.OwnerID, viewer) {
				writeError(w, http.StatusNotFound, "folder not found")
				return
			}
			if f.Visibility != targetVis || f.OwnerID != targetOwner {
				writeErrorCode(w, http.StatusBadRequest, "visibility_change_required", "cannot reorder folders across workspace and private scopes")
				return
			}
			if f.ParentID != parentUUID && docFolderCreatesCycle(folders, id, parentUUID) {
				writeErrorCode(w, http.StatusBadRequest, "folder_cycle", "a folder cannot be moved into itself or one of its subfolders")
				return
			}
		}
		if err := qtx.BumpUnlistedDocFolderPositions(ctx, db.BumpUnlistedDocFolderPositionsParams{
			PosOffset:   offset,
			WorkspaceID: wsUUID,
			ParentID:    parentUUID,
			Visibility:  targetVis,
			OwnerID:     targetOwner,
			Ids:         ids,
		}); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to reorder folders")
			return
		}
		updated, err := qtx.ReorderDocFolders(ctx, db.ReorderDocFoldersParams{
			ParentID:    parentUUID,
			WorkspaceID: wsUUID,
			Ids:         ids,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to reorder folders")
			return
		}
		if updated != int64(len(ids)) {
			writeError(w, http.StatusNotFound, "folder not found")
			return
		}
	} else {
		docRows, err := qtx.ListDocsByIDs(ctx, db.ListDocsByIDsParams{WorkspaceID: wsUUID, Ids: ids})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to reorder docs")
			return
		}
		existing := make(map[pgtype.UUID]db.ListDocsByIDsRow, len(docRows))
		for _, d := range docRows {
			existing[d.ID] = d
		}
		for _, id := range ids {
			d, exists := existing[id]
			if !exists || !canAccessDoc(d.Visibility, d.OwnerID, viewer) {
				writeError(w, http.StatusNotFound, "doc not found")
				return
			}
			if d.Visibility != targetVis || d.OwnerID != targetOwner {
				writeErrorCode(w, http.StatusBadRequest, "visibility_change_required", "cannot reorder docs across workspace and private scopes")
				return
			}
		}
		if err := qtx.BumpUnlistedDocPositions(ctx, db.BumpUnlistedDocPositionsParams{
			PosOffset:   offset,
			WorkspaceID: wsUUID,
			FolderID:    parentUUID,
			Visibility:  targetVis,
			OwnerID:     targetOwner,
			Ids:         ids,
		}); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to reorder docs")
			return
		}
		updated, err := qtx.ReorderDocs(ctx, db.ReorderDocsParams{
			FolderID:    parentUUID,
			WorkspaceID: wsUUID,
			Ids:         ids,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to reorder docs")
			return
		}
		if updated != int64(len(ids)) {
			writeError(w, http.StatusNotFound, "doc not found")
			return
		}
	}

	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to reorder docs")
		return
	}
	// Existing and new clients both invalidate the doc tree query on doc_folder:updated.
	h.publishDocEvent(protocol.EventDocFolderUpdated, workspaceID, actorType, actorID, targetVis, targetOwner, map[string]any{
		"kind":      req.Kind,
		"parent_id": req.ParentID,
	})
	w.WriteHeader(http.StatusNoContent)
}
