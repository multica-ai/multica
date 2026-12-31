package handler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/imagemetadata"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/storage"
	"github.com/multica-ai/multica/server/internal/thumbnail"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

// extContentTypes overrides http.DetectContentType for extensions it gets wrong.
// Go's sniffer returns text/xml for SVG, text/plain for CSS/JS, etc.
var extContentTypes = map[string]string{
	".svg":  "image/svg+xml",
	".css":  "text/css",
	".js":   "application/javascript",
	".mjs":  "application/javascript",
	".json": "application/json",
	".wasm": "application/wasm",
}

const defaultAttachmentDownloadURLTTL = 30 * time.Minute

type attachmentDownloadMode string

const (
	attachmentDownloadModeAuto       attachmentDownloadMode = "auto"
	attachmentDownloadModeCloudFront attachmentDownloadMode = "cloudfront"
	attachmentDownloadModePresign    attachmentDownloadMode = "presign"
	attachmentDownloadModeProxy      attachmentDownloadMode = "proxy"
)

// Response types

type AttachmentResponse struct {
	ID            string  `json:"id"`
	WorkspaceID   string  `json:"workspace_id"`
	IssueID       *string `json:"issue_id"`
	CommentID     *string `json:"comment_id"`
	ChatSessionID *string `json:"chat_session_id"`
	ChatMessageID *string `json:"chat_message_id"`
	UploaderType  string  `json:"uploader_type"`
	UploaderID    string  `json:"uploader_id"`
	Filename      string  `json:"filename"`
	URL           string  `json:"url"`
	DownloadURL   string  `json:"download_url"`
	// AttachmentDownloadURL is a credential-free URL that forces a
	// Content-Disposition: attachment across every storage mode, for the
	// download BUTTON — unlike DownloadURL, which is load-intent and keeps
	// serving media inline so the preview path (resolvePreviewMediaUrl) can
	// render it. Like DownloadURL it can be short-lived (a 60s proxy capability,
	// a presigned URL) and therefore MUST NOT be persisted, and it is emitted
	// ONLY by the single-attachment endpoint (GetAttachmentByID), never in list
	// responses. Empty when the server cannot mint one for the object's storage
	// mode; clients fall back to DownloadURL. (MUL follow-up to #6092 / #6713.)
	AttachmentDownloadURL string `json:"attachment_download_url,omitempty"`
	// MarkdownURL is the durable, absolute-when-possible URL the client
	// SHOULD persist into markdown bodies (issue descriptions, comments,
	// chat messages). It is computed per deployment policy by
	// buildMarkdownURL — preferring the storage URL when it is already a
	// public, durable absolute URL (public CDN), and otherwise prefixing
	// MULTICA_PUBLIC_URL onto the stable per-attachment endpoint that the
	// server self-resigns / proxies on every request.
	//
	// Why a separate field from URL / DownloadURL:
	//   - URL retains the storage URL for avatar/logo uploads. Bound local
	//     attachments use the stable authenticated API URL so installed
	//     clients enter their existing authenticated image-fetch path.
	//   - DownloadURL is the URL the renderer uses for THIS response — it
	//     can be a short-lived signed URL (CloudFront, S3 presign) and
	//     therefore must NOT be persisted. It expires.
	//   - MarkdownURL is contracted to be persistable: it never carries a
	//     TTL. Private attachments require cookies or an authenticated byte
	//     fetch; token-mode clients cannot use this URL as a bare native src.
	//
	// MUL-3192 — fixes the Desktop / mobile-webview regression where the
	// previous site-relative `/api/attachments/<id>/download` link only
	// resolved when the document origin proxied /api to the API host.
	MarkdownURL string `json:"markdown_url"`
	// Comment origin, set only by the issue attachment list: who posted the
	// comment this file belongs to, and when. Absent for description files and
	// for a comment that is gone. Lets the issue's file inventory label every
	// historical file without loading the comments that carry it.
	CommentAuthorType *string `json:"comment_author_type,omitempty"`
	CommentAuthorID   *string `json:"comment_author_id,omitempty"`
	CommentCreatedAt  *string `json:"comment_created_at,omitempty"`
	ContentType       string  `json:"content_type"`
	SizeBytes         int64   `json:"size_bytes"`
	CreatedAt         string  `json:"created_at"`
	// Displayed image dimensions, absent for non-images and older uploads.
	Width  *int32 `json:"width,omitempty"`
	Height *int32 `json:"height,omitempty"`
	// ThumbnailURL is the stable, auth-gated path of a downscaled copy for
	// grid tiles, set only for large raster images. Durable like the stable
	// download path; never a substitute for the original in viewers or
	// downloads.
	ThumbnailURL string `json:"thumbnail_url,omitempty"`
}

// attachmentURLMode selects how DownloadURL is rendered on a response.
//
// MUL-5372 / GitHub #5999. A CloudFront-signed DownloadURL is ~800 chars, of
// which ~630 are a Policy+Signature pair that is re-minted on every request
// (the policy embeds now+TTL at second granularity). Emitting it for every
// attachment of every list response is expensive three times over: raw payload,
// a fresh RSA sign per attachment per request, and — because the bytes differ on
// each read — it defeats any cache keyed on response content. Agents pay all
// three and use none of it: they fetch files through the single-attachment
// endpoint, which needs only the id.
//
// The mode is a caller capability declaration, never a server-side default
// flip, so a client that does not know about it is served byte-identically to
// before. See attachmentURLModeFromRequest.
type attachmentURLMode int

const (
	// attachmentURLModeSigned pre-binds authorization into DownloadURL so the
	// caller can hand it straight to a native resource load (browser <img>,
	// Linking.openURL) that cannot attach an Authorization header. This is the
	// default for every caller that does not opt out.
	attachmentURLModeSigned attachmentURLMode = iota
	// attachmentURLModeStable renders DownloadURL as the stable
	// /api/attachments/{id}/download path. That endpoint re-signs and 302s on
	// every hit, so the value stays correct forever and costs ~95 chars instead
	// of ~800. Callers that pick this mode must be able to follow an
	// authenticated redirect, or fetch a fresh signature from the
	// single-attachment endpoint before handing a URL to a native loader.
	attachmentURLModeStable
)

// ClientCapabilityStableAttachmentURLs is the X-Client-Capabilities token a
// caller advertises to receive stable attachment paths instead of pre-signed
// URLs in bulk responses. Reusing the existing capability header (rather than a
// query parameter) keeps the declaration client-wide: it is a property of what
// the caller can process, not of the resource being requested.
const ClientCapabilityStableAttachmentURLs = "stable_attachment_urls"

// attachmentURLModeFromRequest resolves the mode a request asked for. Absent or
// unrecognized declarations resolve to attachmentURLModeSigned, which is what
// makes this change safe to ship ahead of any client: the server default never
// moves, callers migrate on their own release cadence.
func attachmentURLModeFromRequest(r *http.Request) attachmentURLMode {
	if r != nil && requestHasClientCapability(r, ClientCapabilityStableAttachmentURLs) {
		return attachmentURLModeStable
	}
	return attachmentURLModeSigned
}

func (h *Handler) attachmentToResponse(a db.Attachment, mode attachmentURLMode) AttachmentResponse {
	return h.attachmentToResponseWithProjectChat(a, mode, false)
}

func (h *Handler) attachmentToResponseForContext(ctx context.Context, a db.Attachment, mode attachmentURLMode) AttachmentResponse {
	projectChat, err := h.isProjectMainChatAttachment(ctx, a)
	if err != nil {
		// Fail closed: keep project-chat-safe proxy URLs rather than minting a
		// direct storage or CDN URL when session classification fails.
		projectChat = true
	}
	return h.attachmentToResponseWithProjectChat(a, mode, projectChat)
}

func (h *Handler) attachmentToResponseWithProjectChat(a db.Attachment, mode attachmentURLMode, projectChat bool) AttachmentResponse {
	id := uuidToString(a.ID)
	relPath := util.AttachmentDownloadPath(id)
	markdownURL := h.buildMarkdownURL(a, id)
	if projectChat {
		publicURL := strings.TrimRight(h.cfg.PublicURL, "/")
		if publicURL != "" {
			markdownURL = publicURL + relPath
		} else {
			markdownURL = relPath
		}
	}
	resp := AttachmentResponse{
		ID:           id,
		WorkspaceID:  uuidToString(a.WorkspaceID),
		UploaderType: a.UploaderType,
		UploaderID:   uuidToString(a.UploaderID),
		Filename:     a.Filename,
		URL:          a.Url,
		DownloadURL:  relPath,
		MarkdownURL:  markdownURL,
		ThumbnailURL: h.attachmentThumbnailURL(a, id),
		ContentType:  a.ContentType,
		SizeBytes:    a.SizeBytes,
		CreatedAt:    a.CreatedAt.Time.Format("2006-01-02T15:04:05Z07:00"),
	}
	// Installed clients recognize this API shape and fetch private image bytes
	// with credentials. Keep unbound upload URLs intact for avatar setters.
	// Project-chat attachments always stay on the auth-gated API path so they
	// never expose a raw direct storage URL.
	if projectChat {
		resp.URL = resp.MarkdownURL
	} else if _, local := h.Storage.(*storage.LocalStorage); local && attachmentIsBound(a) {
		resp.URL = resp.MarkdownURL
	}
	// Only CloudFront mode overrides the stable path here; the presign and proxy
	// modes already leave DownloadURL as the stable path and resolve it at
	// download time, so stable mode is a no-op for them. Project-chat files
	// stay on the stable server-checked path so revocation takes effect
	// immediately instead of waiting for a signed CDN URL to expire.
	if !projectChat && h.CFSigner != nil && mode != attachmentURLModeStable {
		resp.DownloadURL = h.CFSigner.SignedURL(a.Url, time.Now().Add(h.attachmentDownloadURLTTL()))
	}
	if a.Width.Valid && a.Height.Valid {
		resp.Width, resp.Height = &a.Width.Int32, &a.Height.Int32
	}
	if a.IssueID.Valid {
		s := uuidToString(a.IssueID)
		resp.IssueID = &s
	}
	if a.CommentID.Valid {
		s := uuidToString(a.CommentID)
		resp.CommentID = &s
	}
	if a.ChatSessionID.Valid {
		s := uuidToString(a.ChatSessionID)
		resp.ChatSessionID = &s
	}
	if a.ChatMessageID.Valid {
		s := uuidToString(a.ChatMessageID)
		resp.ChatMessageID = &s
	}
	return resp
}

// buildMarkdownURL chooses the durable URL the client persists into
// markdown bodies. It has no TTL; private URLs require cookies or an
// authenticated client fetch rather than exposing the raw storage object.
//
// Decision:
//
//  1. Persist `a.Url` only when the deployment has signaled the storage
//     backend serves URLs publicly without per-request auth:
//     - `Storage.CdnDomain()` is non-empty (operator configured a
//     public-facing base URL — `S3_CDN_DOMAIN` for the S3 backend), AND
//     - the backend is not LocalStorage (always private), AND
//     - `h.CFSigner` is nil (no per-request CloudFront signing — when
//     signing is on, the same CDN domain serves PRIVATE content via
//     time-bounded signed URLs and the raw `a.Url` is unauth-deny),
//     AND
//     - `a.Url` is itself an absolute http(s) URL with no signature
//     query — defends against legacy rows backfilled while baseURL
//     was unset, and against a freshly-signed `download_url` ever
//     leaking into `a.Url` (the original MUL-3130 bug).
//
//  2. Every other shape — CloudFront-signed mode, S3 presign /proxy
//     against a private bucket without a CDN domain, raw S3 / R2 /
//     MinIO, and all LocalStorage deployments — uses the
//     stable per-attachment endpoint that the server self-signs /
//     proxies on every request, anchored on `MULTICA_PUBLIC_URL` so the
//     persisted URL keeps working for clients that don't share the
//     document origin (Desktop / mobile webview).
//
//  3. Last-resort fallback (no `MULTICA_PUBLIC_URL` configured): emit
//     the site-relative path. Web's Next.js rewrite handles this; non-
//     web clients on a deployment without `PublicURL` configured were
//     already broken before MUL-3192 and stay broken here, but we
//     don't make them worse.
func (h *Handler) buildMarkdownURL(a db.Attachment, id string) string {
	relPath := util.AttachmentDownloadPath(id)
	publicURL := strings.TrimRight(h.cfg.PublicURL, "/")

	if h.storageURLIsPubliclyReadable(a.Url) {
		return a.Url
	}

	if publicURL != "" {
		return publicURL + relPath
	}
	return relPath
}

// storageURLIsPubliclyReadable returns true when the deployment has signaled
// that `a.Url` can be loaded directly by an unauthenticated native browser
// fetch — the only case where it is safe to persist `a.Url` into a markdown
// body that will outlive the current session.
func (h *Handler) storageURLIsPubliclyReadable(rawURL string) bool {
	if _, local := h.Storage.(*storage.LocalStorage); local {
		return false
	}
	if h.Storage == nil || h.CFSigner != nil {
		// CFSigner != nil is per-request signing; the CDN domain serves
		// private content via signed URLs and `a.Url` is the raw S3 URL.
		return false
	}
	if h.Storage.CdnDomain() == "" {
		// No public-facing base URL configured — the storage's URL is
		// the raw private object URL (S3 / R2 / MinIO) or a site-relative
		// LocalStorage path that doesn't carry an origin.
		return false
	}
	return isDurablePublicURL(rawURL)
}

// isDurablePublicURL is true when `rawURL` is an absolute http(s) URL that
// is safe to persist into long-lived markdown bodies — i.e. it carries no
// CloudFront / S3 signature query that would make it expire.
func isDurablePublicURL(rawURL string) bool {
	if rawURL == "" {
		return false
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	if u.Host == "" {
		return false
	}
	q := u.Query()
	for _, k := range []string{
		"Signature",
		"X-Amz-Signature",
		"Key-Pair-Id",
		"Expires",
		"X-Amz-Expires",
	} {
		if q.Get(k) != "" {
			return false
		}
	}
	return true
}

func normalizeAttachmentDownloadMode(raw string) (attachmentDownloadMode, bool) {
	switch attachmentDownloadMode(strings.ToLower(strings.TrimSpace(raw))) {
	case "", attachmentDownloadModeAuto:
		return attachmentDownloadModeAuto, true
	case attachmentDownloadModeCloudFront:
		return attachmentDownloadModeCloudFront, true
	case attachmentDownloadModePresign:
		return attachmentDownloadModePresign, true
	case attachmentDownloadModeProxy:
		return attachmentDownloadModeProxy, true
	default:
		return attachmentDownloadModeAuto, false
	}
}

func (h *Handler) attachmentDownloadMode() attachmentDownloadMode {
	mode, _ := normalizeAttachmentDownloadMode(h.cfg.AttachmentDownloadMode)
	return mode
}

func (h *Handler) attachmentDownloadURLTTL() time.Duration {
	if h.cfg.AttachmentDownloadURLTTL > 0 {
		return h.cfg.AttachmentDownloadURLTTL
	}
	return defaultAttachmentDownloadURLTTL
}

// groupAttachments loads attachments for multiple comments and groups them by comment ID.
func (h *Handler) groupAttachments(r *http.Request, commentIDs []pgtype.UUID) map[string][]AttachmentResponse {
	if len(commentIDs) == 0 {
		return nil
	}
	workspaceID := h.resolveWorkspaceID(r)
	attachments, err := h.Queries.ListAttachmentsByCommentIDs(r.Context(), db.ListAttachmentsByCommentIDsParams{
		Column1:     commentIDs,
		WorkspaceID: parseUUID(workspaceID),
	})
	if err != nil {
		slog.Error("failed to load attachments for comments", "error", err)
		return nil
	}
	mode := attachmentURLModeFromRequest(r)
	grouped := make(map[string][]AttachmentResponse, len(commentIDs))
	for _, a := range attachments {
		cid := uuidToString(a.CommentID)
		grouped[cid] = append(grouped[cid], h.attachmentToResponse(a, mode))
	}
	return grouped
}

// groupChatMessageAttachments loads attachments for multiple chat messages
// and groups them by chat_message_id. Mirrors groupAttachments — used so the
// chat message list can surface attachment metadata to the UI bubble (file
// cards, click-through download) without an N+1 query per message.
func (h *Handler) groupChatMessageAttachments(ctx context.Context, workspaceID string, messages []db.ChatMessage) map[string][]AttachmentResponse {
	if len(messages) == 0 {
		return nil
	}
	messageIDs := make([]pgtype.UUID, len(messages))
	var forkMessageIDs []pgtype.UUID
	for i, message := range messages {
		messageIDs[i] = message.ID
		if len(message.ForkAttachmentIds) > 0 {
			forkMessageIDs = append(forkMessageIDs, message.ID)
		}
	}
	attachments, err := h.Queries.ListAttachmentsByChatMessageIDs(ctx, db.ListAttachmentsByChatMessageIDsParams{
		Column1:     messageIDs,
		WorkspaceID: parseUUID(workspaceID),
	})
	if err != nil {
		slog.Error("failed to load attachments for chat messages", "error", err)
		return nil
	}
	grouped := make(map[string][]AttachmentResponse, len(messageIDs))
	projectChatBySession := make(map[pgtype.UUID]bool)
	for _, a := range attachments {
		mid := uuidToString(a.ChatMessageID)
		projectChat := false
		if a.ChatSessionID.Valid {
			cached, seen := projectChatBySession[a.ChatSessionID]
			if !seen {
				var checkErr error
				cached, checkErr = h.isProjectMainChatAttachment(ctx, a)
				if checkErr != nil {
					cached = true
				}
				projectChatBySession[a.ChatSessionID] = cached
			}
			projectChat = cached
		}
		grouped[mid] = append(grouped[mid], h.attachmentToResponseWithProjectChat(a, attachmentURLModeSigned, projectChat))
	}
	if len(forkMessageIDs) > 0 {
		references, err := h.Queries.ListChatForkAttachmentReferences(ctx, db.ListChatForkAttachmentReferencesParams{
			MessageIds: forkMessageIDs, WorkspaceID: parseUUID(workspaceID),
		})
		if err != nil {
			slog.Error("failed to load attachment references for chat forks", "error", err)
		}
		for _, reference := range references {
			mid := uuidToString(reference.MessageID)
			grouped[mid] = append(grouped[mid], h.attachmentToResponse(reference.Attachment, attachmentURLModeSigned))
		}
	}
	return grouped
}

// UploadFile — POST /api/upload-file

func (h *Handler) UploadFile(w http.ResponseWriter, r *http.Request) {
	r = h.withWakeupActor(r)
	if h.Storage == nil {
		writeFeatureDisabled(w, "file_upload_not_configured", "file upload not configured")
		return
	}

	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}

	workspaceID := h.resolveWorkspaceID(r)
	// A workspace-bound PAT uploads only into its own workspace: not into
	// another one, and not as a user-level file outside any workspace.
	if patBoundToOtherWorkspace(r, workspaceID) {
		writeError(w, http.StatusForbidden, "token is bound to a different workspace")
		return
	}

	err := parseUploadForm(w, r)
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	if err != nil {
		var sizeErr *http.MaxBytesError
		if errors.As(err, &sizeErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "file exceeds the 100 MiB upload limit")
		} else {
			writeError(w, http.StatusBadRequest, "invalid multipart form")
		}
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("missing file field: %v", err))
		return
	}
	defer file.Close()

	// Sniff actual content type from file bytes instead of trusting the client header.
	buf := make([]byte, 512)
	n, err := file.Read(buf)
	if err != nil && err != io.EOF {
		writeError(w, http.StatusBadRequest, "failed to read file")
		return
	}
	contentType := http.DetectContentType(buf[:n])
	// Override with extension-based type when the sniffer gets it wrong.
	if ct, ok := extContentTypes[strings.ToLower(path.Ext(header.Filename))]; ok {
		contentType = ct
	}
	// Seek back so the full file is uploaded.
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read file")
		return
	}

	data, err := io.ReadAll(file)
	if err != nil {
		writeError(w, http.StatusBadRequest, "failed to read file")
		return
	}

	// Generate a UUIDv7 to use as both the attachment ID and S3 key.
	id, err := uuid.NewV7()
	if err != nil {
		slog.Error("failed to generate uuid", "error", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	filename := id.String() + storage.KeyExt(header.Filename)
	var key string
	if workspaceID != "" {
		key = "workspaces/" + workspaceID + "/" + filename
	} else {
		key = "users/" + userID + "/" + filename
	}

	// If workspace context is available, validate membership before uploading.
	if workspaceID != "" {
		member, err := h.getWorkspaceMember(r.Context(), userID, workspaceID)
		if err != nil {
			writeError(w, http.StatusForbidden, "not a member of this workspace")
			return
		}

		uploaderType, uploaderID := h.resolveActor(r, userID, workspaceID)

		params := db.CreateAttachmentParams{
			ID:           pgtype.UUID{Bytes: id, Valid: true},
			WorkspaceID:  parseUUID(workspaceID),
			UploaderType: uploaderType,
			UploaderID:   parseUUID(uploaderID),
			Filename:     header.Filename,
			ContentType:  contentType,
			SizeBytes:    int64(len(data)),
		}

		if (r.FormValue("chat_session_id") != "" || r.FormValue("task_id") != "") &&
			(r.FormValue("issue_id") != "" || r.FormValue("comment_id") != "") {
			writeError(w, http.StatusBadRequest, "chat_session_id cannot be combined with issue_id or comment_id")
			return
		}

		if issueID := r.FormValue("issue_id"); issueID != "" {
			issueUUID, ok := parseUUIDOrBadRequest(w, issueID, "issue_id")
			if !ok {
				return
			}
			issue, err := h.Queries.GetIssueInWorkspace(r.Context(), db.GetIssueInWorkspaceParams{
				ID:          issueUUID,
				WorkspaceID: parseUUID(workspaceID),
			})
			if err != nil {
				writeError(w, http.StatusForbidden, "invalid issue_id")
				return
			}
			if !h.requireProjectVisible(w, r, workspaceID, issue.ProjectID, http.StatusForbidden, "invalid issue_id") {
				return
			}
			// A guest's upload (MUL-9420) is a draft for its next comment, not
			// a change to the issue: it stays unbound, visible only to the
			// guest, until CreateComment links it with the comment
			// (LinkAttachmentsToComment accepts unbound rows). A member's
			// upload still attaches to the issue at once.
			if uploaderType != "member" || !h.isGuest(r, workspaceID, userID) {
				params.IssueID = issue.ID
			}
		}
		if commentID := r.FormValue("comment_id"); commentID != "" {
			commentUUID, ok := parseUUIDOrBadRequest(w, commentID, "comment_id")
			if !ok {
				return
			}
			comment, err := h.Queries.GetComment(r.Context(), commentUUID)
			// A deleted comment's tombstone takes no attachments.
			if err != nil || uuidToString(comment.WorkspaceID) != workspaceID || comment.DeletedAt.Valid {
				writeError(w, http.StatusForbidden, "invalid comment_id")
				return
			}
			if !h.requireIssueIDVisible(w, r, workspaceID, comment.IssueID, http.StatusForbidden, "invalid comment_id") {
				return
			}
			// A guest attaches files only to its own comments (MUL-9420);
			// seeing a comment is not enough to add to it.
			if uploaderType == "member" && h.isGuest(r, workspaceID, userID) &&
				(comment.AuthorType != "member" || uuidToString(comment.AuthorID) != userID) {
				writeError(w, http.StatusForbidden, "invalid comment_id")
				return
			}
			params.CommentID = comment.ID
		}
		if chatSessionID := r.FormValue("chat_session_id"); chatSessionID != "" {
			// Require the member-visible Chat projection as well as private-agent
			// access. A cached command-only session id must not accept uploads that
			// could later be attached by an old client and resurrect the session.
			session, ok := h.gatePublicChatSessionForUser(w, r, userID, workspaceID, chatSessionID)
			if !ok {
				return
			}
			if session.IsProjectMain {
				if session.Status != "active" {
					writeError(w, http.StatusBadRequest, "chat session is archived")
					return
				}
				if session.ProjectID.Valid {
					proj, projErr := h.Queries.GetProjectInWorkspace(r.Context(), db.GetProjectInWorkspaceParams{
						ID:          session.ProjectID,
						WorkspaceID: session.WorkspaceID,
					})
					if projErr != nil {
						if isNotFound(projErr) {
							writeError(w, http.StatusNotFound, "chat session not found")
						} else {
							writeError(w, http.StatusInternalServerError, "failed to load project")
						}
						return
					}
					if proj.ArchivedAt.Valid {
						writeProjectArchived(w)
						return
					}
				}
			}
			params.ChatSessionID = session.ID
		}
		// task_id upload: an agent producing an image/file for its chat reply.
		// The row is tagged with the producing task and its chat session so
		// CompleteTask can bind it to the assistant message it synthesizes.
		// Gate: the request must come from a task-scoped token, the form task_id
		// must equal that token's task, the caller must be that task's agent,
		// and it must be a chat task (has a chat_session_id).
		if taskID := r.FormValue("task_id"); taskID != "" {
			// Authoritative task-token boundary (load-bearing, mirrors
			// chat_history.go:chatHistorySession). X-Task-ID is only trustworthy
			// when the auth middleware set it from a task-scoped `mat_` token:
			// that is the only branch that stamps it, because the middleware
			// deletes any client-supplied agent/task identity first (MUL-3428).
			// The gate is kept explicit because of what it protects — an
			// attachment injected onto another chat task's assistant reply is a
			// cross-session privacy leak, and this endpoint should say which
			// credential it requires rather than rely on a distant strip.
			if r.Header.Get("X-Actor-Source") != "task_token" {
				writeError(w, http.StatusForbidden, "task_id upload is only available from within an agent task")
				return
			}
			taskUUID, ok := parseUUIDOrBadRequest(w, taskID, "task_id")
			if !ok {
				return
			}
			// Pin to the run's own task: the middleware-injected X-Task-ID is the
			// single source of truth for which task this token may act on, so a
			// run authorized for task A cannot tag an attachment onto task B —
			// even another chat task of the same agent, whose session may belong
			// to a different user.
			boundTaskID := strings.TrimSpace(r.Header.Get("X-Task-ID"))
			if boundTaskID == "" || !strings.EqualFold(boundTaskID, strings.TrimSpace(taskID)) {
				writeError(w, http.StatusForbidden, "task_id must match the request's task token")
				return
			}
			task, err := h.Queries.GetAgentTaskInWorkspace(r.Context(), db.GetAgentTaskInWorkspaceParams{
				ID:          taskUUID,
				WorkspaceID: parseUUID(workspaceID),
			})
			if err != nil {
				writeError(w, http.StatusForbidden, "invalid task_id")
				return
			}
			if uploaderType != "agent" || uuidToString(task.AgentID) != uploaderID {
				writeError(w, http.StatusForbidden, "task_id upload requires the task's own agent")
				return
			}
			if !task.ChatSessionID.Valid {
				writeError(w, http.StatusBadRequest, "task_id upload requires a chat task")
				return
			}
			params.TaskID = task.ID
			// Bind the session too so reads (groupChatMessageAttachments) and
			// GC classify the row consistently before it gains a message id.
			params.ChatSessionID = task.ChatSessionID
		}

		// Every field is validated; check the storage limit before writing
		// the object, so a refused upload stores nothing.
		if err := h.storageQuota().Admit(r.Context(), params.WorkspaceID, params.SizeBytes, service.StorageSourceUpload); err != nil {
			// The role read with membership above decides, so a failed
			// second lookup cannot show a guest the workspace's usage.
			if !writeStorageLimitReached(w, err, !projectaccess.IsGuestRole(member.Role)) {
				writeError(w, http.StatusInternalServerError, "upload failed")
			}
			return
		}

		if dimensions, ok := imagemetadata.Dimensions(data); ok {
			params.Width = pgtype.Int4{Int32: dimensions.Width, Valid: true}
			params.Height = pgtype.Int4{Int32: dimensions.Height, Valid: true}
		}
		link, err := h.Storage.Upload(r.Context(), key, data, contentType, header.Filename)
		if err != nil {
			if writeRequestCancellation(w, r, err) {
				return
			}
			slog.Error("file upload failed", "error", err)
			writeError(w, http.StatusInternalServerError, "upload failed")
			return
		}
		params.Url = link

		var att db.CreateAttachmentRow
		if params.CommentID.Valid {
			// A comment attachment is written under the comment's lock, so a
			// delete that commits while the object uploaded cannot leave it on
			// a tombstone. A refused upload takes its stored object with it.
			err = h.withLiveCommentLock(r.Context(), params.CommentID, params.WorkspaceID, func(qtx *db.Queries) error {
				var createErr error
				att, createErr = qtx.CreateAttachment(r.Context(), params)
				return createErr
			})
			if errors.Is(err, pgx.ErrNoRows) {
				h.deleteS3Objects(r.Context(), []string{link})
				writeError(w, http.StatusForbidden, "invalid comment_id")
				return
			}
		} else {
			att, err = wakeupWrite(h, r, func(q *db.Queries) (db.CreateAttachmentRow, error) {
				return q.CreateAttachment(r.Context(), params)
			})
		}
		if err != nil {
			if writeRequestCancellation(w, r, err) {
				// The record write may have committed. Deleting uploaded bytes
				// could leave a committed attachment pointing at a missing object.
				return
			}
			if params.ChatSessionID.Valid {
				if delErr := h.deleteStoredObjects(r.Context(), h.storedObjectKeys([]string{link})); delErr != nil {
					slog.Error("chat upload failed after object write: stored object left behind", "key", key, "error", delErr)
				}
				if errors.Is(err, pgx.ErrNoRows) {
					writeError(w, http.StatusNotFound, "chat session not found")
					return
				}
				slog.Error("failed to create chat attachment record", "error", err)
				writeError(w, http.StatusInternalServerError, "failed to create attachment record")
				return
			}
			slog.Error("failed to create attachment record", "error", err)
			// S3 upload succeeded but DB record failed — still return the link
			// so the file is usable. Log the error for investigation.
		} else {
			h.prewarmAttachmentThumbnail(att.Attachment())
			if att.IssueRevision > 0 && att.IssueID.Valid {
				h.publish(protocol.EventIssueAttachmentsChanged, workspaceID, uploaderType, uploaderID, map[string]any{
					"issue_id":       uuidToString(att.IssueID),
					"issue_revision": att.IssueRevision,
				})
			}
			if att.CommentRevision > 0 && att.CommentID.Valid {
				if comment, loadErr := h.Queries.GetCommentInWorkspace(r.Context(), db.GetCommentInWorkspaceParams{
					ID:          att.CommentID,
					WorkspaceID: att.WorkspaceID,
				}); loadErr == nil {
					commentID := uuidToString(comment.ID)
					reactions := h.groupReactions(r, []pgtype.UUID{comment.ID})
					attachments := h.groupAttachments(r, []pgtype.UUID{comment.ID})
					h.publish(protocol.EventCommentUpdated, workspaceID, uploaderType, uploaderID, map[string]any{
						"comment": commentToResponse(comment, reactions[commentID], attachments[commentID]),
					})
				}
			}
			writeJSON(w, http.StatusOK, h.attachmentToResponseForContext(r.Context(), att.Attachment(), attachmentURLModeFromRequest(r)))
			return
		}

		writeJSON(w, http.StatusOK, map[string]string{
			"id":       "",
			"url":      link,
			"filename": header.Filename,
		})
		return
	}

	// No workspace context (e.g. avatar upload) — upload directly.
	link, err := h.Storage.Upload(r.Context(), key, data, contentType, header.Filename)
	if err != nil {
		if writeRequestCancellation(w, r, err) {
			return
		}
		slog.Error("file upload failed", "error", err)
		writeError(w, http.StatusInternalServerError, "upload failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"id":       id.String(),
		"url":      link,
		"filename": header.Filename,
	})
}

// ListAttachments — GET /api/issues/{id}/attachments

func (h *Handler) ListAttachments(w http.ResponseWriter, r *http.Request) {
	issueID := chi.URLParam(r, "id")
	issue, ok := h.loadIssueForUser(w, r, issueID)
	if !ok {
		return
	}

	attachments, err := h.Queries.ListAttachmentsByIssue(r.Context(), db.ListAttachmentsByIssueParams{
		IssueID:     issue.ID,
		WorkspaceID: issue.WorkspaceID,
	})
	if err != nil {
		slog.Error("failed to list attachments", "error", err)
		writeError(w, http.StatusInternalServerError, "failed to list attachments")
		return
	}

	origins, err := h.attachmentCommentOrigins(r.Context(), issue, attachments)
	if err != nil {
		slog.Error("failed to load attachment comment origins", "error", err)
		writeError(w, http.StatusInternalServerError, "failed to list attachments")
		return
	}

	mode := attachmentURLModeFromRequest(r)
	resp := make([]AttachmentResponse, len(attachments))
	for i, a := range attachments {
		resp[i] = h.attachmentToResponse(a, mode)
		if origin, ok := origins[a.CommentID]; ok {
			authorType, authorID, createdAt := origin.AuthorType, uuidToString(origin.AuthorID), timestampToString(origin.CreatedAt)
			resp[i].CommentAuthorType, resp[i].CommentAuthorID, resp[i].CommentCreatedAt = &authorType, &authorID, &createdAt
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// attachmentCommentOrigins loads, in one query, the author and time of each
// live comment the attachments belong to, scoped to the issue and workspace.
func (h *Handler) attachmentCommentOrigins(ctx context.Context, issue db.Issue, attachments []db.Attachment) (map[pgtype.UUID]db.ListCommentOriginsForIssueRow, error) {
	ids := make([]pgtype.UUID, 0)
	seen := make(map[pgtype.UUID]bool)
	for _, a := range attachments {
		if a.CommentID.Valid && !seen[a.CommentID] {
			seen[a.CommentID] = true
			ids = append(ids, a.CommentID)
		}
	}
	origins := make(map[pgtype.UUID]db.ListCommentOriginsForIssueRow, len(ids))
	if len(ids) == 0 {
		return origins, nil
	}
	rows, err := h.Queries.ListCommentOriginsForIssue(ctx, db.ListCommentOriginsForIssueParams{
		Ids: ids, IssueID: issue.ID, WorkspaceID: issue.WorkspaceID,
	})
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		origins[row.ID] = row
	}
	return origins, nil
}

// GetAttachmentByID — GET /api/attachments/{id}

func (h *Handler) GetAttachmentByID(w http.ResponseWriter, r *http.Request) {
	att, ok := h.loadAttachmentForRequest(w, r)
	if !ok {
		return
	}
	h.writeSignedAttachmentMetadata(w, r, att)
}

// GetAttachmentForDownload resolves the workspace from the attachment, as the
// durable Markdown download URL does. A link can be pasted into a different
// workspace; the current workspace header must not change its target. The
// membership check is the same one used by the protected download endpoint.
func (h *Handler) GetAttachmentForDownload(w http.ResponseWriter, r *http.Request) {
	att, ok := h.loadAttachmentForDownload(w, r)
	if !ok {
		return
	}
	h.writeSignedAttachmentMetadata(w, r, att)
}

func (h *Handler) writeSignedAttachmentMetadata(w http.ResponseWriter, r *http.Request, att db.Attachment) {
	projectChat, err := h.isProjectMainChatAttachment(r.Context(), att)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to resolve chat access")
		return
	}

	// Always signed, regardless of what the caller advertised: this endpoint is
	// the single source of fresh, natively-loadable URLs. Stable-mode callers
	// (CLI `attachment download`, the web inline-media re-sign hook) exchange a
	// stable path for a signature HERE, so honoring the capability would break
	// the very flow that makes stable mode safe elsewhere.
	resp := h.attachmentToResponseWithProjectChat(att, attachmentURLModeSigned, projectChat)
	if projectChat {
		// Project-chat attachments never emit direct CloudFront/S3 presigned
		// storage URLs: every download and native preview routes through an
		// actor-bound proxy capability whose redemption re-verifies live
		// membership and project visibility.
		actorUserID := requestUserID(r)
		actorTaskID := ""
		if isTaskTokenRequest(r) {
			actorTaskID = strings.TrimSpace(r.Header.Get("X-Task-ID"))
		}
		now := time.Now()
		resp.DownloadURL = attachmentActorCapabilityPath(resp.ID, actorUserID, actorTaskID, now, false)
		resp.AttachmentDownloadURL = attachmentActorCapabilityPath(resp.ID, actorUserID, actorTaskID, now, true)
		writeJSON(w, http.StatusOK, resp)
		return
	}
	// Token-mode clients use this authenticated endpoint to replace the
	// auth-gated API path with a URL that native media elements can load.
	// Assert the same storage.DownloadPresigner that resolveAttachmentDownloadMode
	// keys its presign decision on, so the mode resolution and the presign call
	// can never disagree. An empty content disposition inherits the object's
	// stored Content-Disposition (inline for media, attachment otherwise), which
	// keeps images renderable inline while preserving the original download
	// filename.
	switch mode := h.resolveAttachmentDownloadMode(att.Url); mode {
	case attachmentDownloadModeCloudFront:
		// CloudFront mode: attachmentToResponse already set DownloadURL to an
		// inline-intent signed URL. The download button needs the forced-
		// attachment sibling. response-content-disposition is folded into the
		// signed Resource (SignedURLWithContentDisposition), so a client cannot
		// strip or alter it without invalidating the signature. Keying on the
		// resolved mode (not h.CFSigner != nil) lets an explicit proxy/presign
		// override take effect even when a signer is configured; the nil guard
		// keeps an explicit cloudfront mode without a configured signer from
		// panicking — the field is left empty and the client falls back to
		// download_url, the same graceful degrade attachmentToResponse uses.
		if h.CFSigner != nil {
			resp.AttachmentDownloadURL = h.CFSigner.SignedURLWithContentDisposition(
				att.Url,
				storage.AttachmentContentDisposition(att.Filename),
				time.Now().Add(h.attachmentDownloadURLTTL()),
			)
		}
	case attachmentDownloadModePresign:
		if presigner, ok := h.Storage.(storage.DownloadPresigner); ok {
			key := h.Storage.KeyFromURL(att.Url)
			signedURL, err := presigner.PresignGetWithContentDisposition(r.Context(), key, h.attachmentDownloadURLTTL(), "")
			if err != nil {
				slog.Warn("failed to presign inline attachment URL", "id", uuidToString(att.ID), "key", key, "error", err)
			} else {
				resp.DownloadURL = signedURL
			}
			// Download-intent sibling: the same presigned object, but with a
			// forced attachment disposition so the download button saves the
			// file instead of previewing it. Independent of DownloadURL's inline
			// signature above; either may be present without the other.
			if dlURL, err := presigner.PresignGetWithContentDisposition(r.Context(), key, h.attachmentDownloadURLTTL(), storage.AttachmentContentDisposition(att.Filename)); err != nil {
				slog.Warn("failed to presign attachment download URL", "id", uuidToString(att.ID), "key", key, "error", err)
			} else {
				resp.AttachmentDownloadURL = dlURL
			}
		}
	case attachmentDownloadModeProxy:
		// Proxy mode has no signed storage URL to offer, so this response
		// would otherwise hand back the auth-gated API path — which a
		// native download on a token-mode client cannot authenticate,
		// leaving the user with no file (MUL-5292). Mint a
		// single-attachment, 60-second capability instead, so the same
		// "replace the auth-gated path with something a native loader can
		// fetch" contract holds in all three modes.
		//
		// Only here, never in attachmentToResponse: list responses are held
		// far longer than the TTL, so a capability embedded in one would be
		// expired by the time anything used it.
		resp.DownloadURL = attachmentCapabilityPath(resp.ID, time.Now())
		// Download-intent sibling capability (dl=1): the redemption route turns
		// it into a Content-Disposition: attachment, for the download button.
		resp.AttachmentDownloadURL = attachmentDownloadCapabilityPath(resp.ID, time.Now())
	}

	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) loadAttachmentForRequest(w http.ResponseWriter, r *http.Request) (db.Attachment, bool) {
	attachmentID := chi.URLParam(r, "id")
	workspaceID := h.resolveWorkspaceID(r)
	if workspaceID == "" {
		writeError(w, http.StatusBadRequest, "workspace_id is required")
		return db.Attachment{}, false
	}

	attUUID, ok := parseUUIDOrBadRequest(w, attachmentID, "attachment id")
	if !ok {
		return db.Attachment{}, false
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return db.Attachment{}, false
	}

	att, err := h.Queries.GetAttachment(r.Context(), db.GetAttachmentParams{
		ID:          attUUID,
		WorkspaceID: wsUUID,
	})
	if err != nil {
		// Only a missing row (absent, or in another workspace) is a 404. A
		// failed query is not proof the file is gone: callers such as Quick
		// Create recovery drop a 404 attachment for good, but retry a 5xx.
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "attachment not found")
		} else {
			slog.Error("failed to load attachment", "id", attachmentID, "error", err)
			writeError(w, http.StatusInternalServerError, "failed to load attachment")
		}
		return db.Attachment{}, false
	}
	if !h.requireAttachmentVisible(w, r, workspaceID, att) {
		return db.Attachment{}, false
	}

	return att, true
}

// loadAttachmentForDownload is a workspace-self-resolving variant used by the
// /api/attachments/{id}/download endpoint. It looks the attachment up by ID
// alone, then enforces that the authenticated user is a member of the
// attachment's workspace.
//
// Why a separate code path: a native browser <img>/<video> resource load on
// /api/attachments/{id}/download cannot attach the X-Workspace-Slug /
// X-Workspace-ID headers that loadAttachmentForRequest relies on. Putting
// the workspace into the URL (?workspace_slug=...) would work mechanically
// but bakes a non-essential identifier into every persisted comment markdown
// link — unnecessary because the attachment row already records its
// workspace. This helper keeps the URL clean (`/api/attachments/{id}/download`)
// and treats the attachment id + cookie/Bearer auth as sufficient.
//
// A denied membership check returns 404 so the route does not reveal
// attachment IDs belonging to a different workspace.
func (h *Handler) loadAttachmentForDownload(w http.ResponseWriter, r *http.Request) (db.Attachment, bool) {
	attachmentID := chi.URLParam(r, "id")
	attUUID, ok := parseUUIDOrBadRequest(w, attachmentID, "attachment id")
	if !ok {
		return db.Attachment{}, false
	}
	att, err := h.Queries.GetAttachmentByIDOnly(r.Context(), attUUID)
	if err != nil {
		// Non-member and non-existent look identical to outside callers.
		writeError(w, http.StatusNotFound, "attachment not found")
		return db.Attachment{}, false
	}

	userID, ok := requireUserID(w, r)
	if !ok {
		return db.Attachment{}, false
	}

	workspaceID := uuidToString(att.WorkspaceID)
	if workspaceID == "" {
		writeError(w, http.StatusNotFound, "attachment not found")
		return db.Attachment{}, false
	}
	// A task token acts only in the workspace it is bound to; Auth stamps
	// that workspace into X-Workspace-ID. Membership alone is not enough:
	// the task's user may belong to the attachment's other workspace too.
	if r.Header.Get("X-Actor-Source") == "task_token" && r.Header.Get("X-Workspace-ID") != workspaceID {
		writeError(w, http.StatusNotFound, "attachment not found")
		return db.Attachment{}, false
	}
	// A workspace-bound PAT likewise reads only its own workspace's files.
	if patBoundToOtherWorkspace(r, workspaceID) {
		writeError(w, http.StatusNotFound, "attachment not found")
		return db.Attachment{}, false
	}
	if !isTaskTokenRequest(r) && h.MembershipCache.Get(r.Context(), userID, workspaceID) {
		if !h.requireAttachmentVisible(w, r, workspaceID, att) {
			return db.Attachment{}, false
		}
		return att, true
	}
	member, err := h.getWorkspaceMember(r.Context(), userID, workspaceID)
	if err != nil {
		writeError(w, http.StatusNotFound, "attachment not found")
		return db.Attachment{}, false
	}
	h.cacheMembership(r.Context(), member)
	if !h.requireAttachmentVisible(w, r, workspaceID, att) {
		return db.Attachment{}, false
	}
	return att, true
}

// DownloadAttachment — GET /api/attachments/{id}/download
//
// Workspace context is derived from the attachment row itself, not from
// X-Workspace-Slug / X-Workspace-ID headers. This is what lets a markdown
// `<img src="/api/attachments/{id}/download">` work as a native browser
// resource load: the browser cannot attach those headers to <img>/<video>
// fetches, so resolving via the attachment row is the only way to keep
// the URL stable across reloads (the previous design persisted a 30-min
// signed /uploads URL into the markdown body — that URL stopped working
// the moment the signature expired).
//
// Membership is enforced inside loadAttachmentForDownload with a 404 deny
// shape so the route doesn't IDOR-leak attachment IDs to non-members.

func (h *Handler) DownloadAttachment(w http.ResponseWriter, r *http.Request) {
	att, ok := h.loadAttachmentForDownload(w, r)
	if !ok {
		return
	}
	if h.Storage == nil {
		writeFeatureDisabled(w, "storage_not_configured", "storage not configured")
		return
	}

	key := h.Storage.KeyFromURL(att.Url)
	projectChat, err := h.isProjectMainChatAttachment(r.Context(), att)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to resolve chat access")
		return
	}
	if projectChat {
		// Always stream project-chat files through the API instead of issuing
		// a redirect to a time-bounded CDN/S3 URL that would outlive revocation.
		h.proxyAttachmentDownload(w, r, att, key, false)
		return
	}
	switch h.resolveAttachmentDownloadMode(att.Url) {
	case attachmentDownloadModeCloudFront:
		if h.CFSigner == nil {
			writeError(w, http.StatusInternalServerError, "cloudfront attachment downloads are not configured")
			return
		}
		h.setAttachmentPreviewSecurityHeaders(w)
		http.Redirect(
			w,
			r,
			h.CFSigner.SignedURLWithContentDisposition(
				att.Url,
				storage.AttachmentContentDisposition(att.Filename),
				time.Now().Add(h.attachmentDownloadURLTTL()),
			),
			http.StatusFound,
		)
	case attachmentDownloadModePresign:
		presigner, ok := h.Storage.(storage.DownloadPresigner)
		if !ok {
			writeError(w, http.StatusInternalServerError, "attachment storage does not support presigned downloads")
			return
		}
		signedURL, err := presigner.PresignGetWithContentDisposition(
			r.Context(),
			key,
			h.attachmentDownloadURLTTL(),
			storage.AttachmentContentDisposition(att.Filename),
		)
		if err != nil {
			slog.Error("failed to presign attachment download", "id", uuidToString(att.ID), "key", key, "error", err)
			writeError(w, http.StatusBadGateway, "failed to create download URL")
			return
		}
		h.setAttachmentPreviewSecurityHeaders(w)
		http.Redirect(w, r, signedURL, http.StatusFound)
	case attachmentDownloadModeProxy:
		h.proxyAttachmentDownload(w, r, att, key, false)
	default:
		writeError(w, http.StatusInternalServerError, "invalid attachment download mode")
	}
}

func (h *Handler) resolveAttachmentDownloadMode(rawURL string) attachmentDownloadMode {
	switch h.attachmentDownloadMode() {
	case attachmentDownloadModeCloudFront:
		return attachmentDownloadModeCloudFront
	case attachmentDownloadModePresign:
		return attachmentDownloadModePresign
	case attachmentDownloadModeProxy:
		return attachmentDownloadModeProxy
	}
	if h.CFSigner != nil {
		return attachmentDownloadModeCloudFront
	}
	if shouldProxyAttachmentURL(rawURL) {
		return attachmentDownloadModeProxy
	}
	if _, ok := h.Storage.(storage.DownloadPresigner); ok {
		return attachmentDownloadModePresign
	}
	return attachmentDownloadModeProxy
}

func shouldProxyAttachmentURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return true
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	if !strings.Contains(host, ".") {
		return true
	}
	switch {
	case strings.HasSuffix(host, ".local"),
		strings.HasSuffix(host, ".localdomain"),
		strings.HasSuffix(host, ".internal"),
		strings.HasSuffix(host, ".lan"),
		strings.HasSuffix(host, ".home"),
		strings.HasSuffix(host, ".docker"):
		return true
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.IsLoopback() ||
			addr.IsPrivate() ||
			addr.IsLinkLocalUnicast() ||
			addr.IsLinkLocalMulticast() ||
			addr.IsUnspecified()
	}
	return false
}

// proxyAttachmentDownload streams an attachment through the API instead of
// redirecting to a signed storage URL (used for local-disk / private-host
// backends, see resolveAttachmentDownloadMode).
//
// It supports HTTP Range requests so a download interrupted mid-stream can be
// resumed with `Range: bytes=<resume>-` instead of restarting from byte 0
// (RAS-29). Two paths:
//
//   - Seekable backend (local disk returns *os.File): delegate to
//     http.ServeContent, which implements Range / If-Range / 206 /
//     Content-Range / 416 correctly out of the box.
//   - Non-seekable backend (S3/MinIO streaming body): advertise
//     Accept-Ranges and implement single-range requests by hand
//     (serveProxyRange). Multi-range is not implemented on this path; per
//     RFC 7233 it is ignored and the full body is served (200), matching the
//     seekable path's successful outcome rather than failing with 416.
func (h *Handler) proxyAttachmentDownload(w http.ResponseWriter, r *http.Request, att db.Attachment, key string, forceAttachment bool) {
	reader, err := h.Storage.GetReader(r.Context(), key)
	if err != nil {
		if writeRequestCancellation(w, r, err) {
			return
		}
		slog.Error("failed to open attachment for download", "id", uuidToString(att.ID), "key", key, "error", err)
		writeError(w, http.StatusNotFound, "attachment object not found")
		return
	}
	defer reader.Close()
	if writeRequestCancellation(w, r, r.Context().Err()) {
		return
	}

	if att.ContentType != "" {
		w.Header().Set("Content-Type", att.ContentType)
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	disposition := storage.ContentDisposition(att.ContentType, att.Filename)
	if forceAttachment {
		// Download-intent capability (dl=1): override the media-aware inline
		// disposition so the browser saves the file instead of previewing it.
		disposition = storage.AttachmentContentDisposition(att.Filename)
	}
	w.Header().Set("Content-Disposition", disposition)
	// no-store predates Range support; keep it. Range/206 semantics are
	// independent of caching — clients resume via Content-Range, not the cache.
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	h.setAttachmentPreviewSecurityHeaders(w)

	// Seekable backends get full standard-library Range handling. A zero
	// modTime disables Last-Modified / If-Modified-Since (we keep no-store);
	// ServeContent still honors Range and sets Accept-Ranges / Content-Length /
	// Content-Range / status itself, and respects the headers we set above.
	if seeker, ok := reader.(io.ReadSeeker); ok {
		http.ServeContent(w, r, att.Filename, time.Time{}, seeker)
		return
	}

	// Non-seekable backend: single-range fallback.
	h.serveProxyRange(w, r, att, reader)
}

// A socket write can report a closed connection instead of context.Canceled.
// Preserve unrelated write errors and distinguish them from storage reads.
type attachmentStreamWriter struct {
	http.ResponseWriter
	request *http.Request
}

func (w attachmentStreamWriter) Write(data []byte) (int, error) {
	n, err := w.ResponseWriter.Write(data)
	if errors.Is(w.request.Context().Err(), context.Canceled) &&
		(errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, net.ErrClosed)) {
		err = errors.Join(context.Canceled, err)
	}
	return n, err
}

// serveProxyRange streams a (possibly partial) attachment body from a
// forward-only reader. It always advertises Accept-Ranges: bytes and, when the
// request carries a satisfiable single-range `Range` header, replies 206 +
// Content-Range with just that byte interval. Without a Range header (or when
// the size is unknown) it streams the whole body as a 200, preserving the
// pre-RAS-29 behavior. An unsatisfiable range yields 416 + `Content-Range:
// bytes */<total>` per RFC 7233.
func (h *Handler) serveProxyRange(w http.ResponseWriter, r *http.Request, att db.Attachment, reader io.Reader) {
	total := att.SizeBytes
	w.Header().Set("Accept-Ranges", "bytes")

	rangeHeader := strings.TrimSpace(r.Header.Get("Range"))

	// Decide how to respond. We serve the full body (200) when there is no Range,
	// when the total size is unknown (total < 0), or when parseSingleByteRange
	// classifies the Range as unsupported — multi-range, or a well-formed range
	// against an empty object (see rangeUnsupported). A well-formed, in-bounds
	// single range yields 206; a well-formed but out-of-bounds range on a
	// non-empty object is the only case that yields 416.
	serveFull := rangeHeader == "" || total < 0
	var start, length int64
	if !serveFull {
		var outcome rangeParseOutcome
		start, length, outcome = parseSingleByteRange(rangeHeader, total)
		switch outcome {
		case rangeUnsupported:
			// Unsupported Range form (multi-range). RFC 7233 requires an
			// unsupported Range to be *ignored* and the full representation served
			// (200), not rejected with 416. This also keeps the non-seekable path
			// from diverging from the seekable http.ServeContent path, which
			// answers multi-range with a successful 206 multipart: both backends
			// now return complete, correctly-labeled data instead of one silently
			// turning a resumable download into a hard 416 failure.
			serveFull = true
		case rangeUnsatisfiable:
			// Well-formed bytes range that does not overlap the content. RFC 7233
			// §4.4 requires the total in the Content-Range of a 416 response.
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", total))
			writeError(w, http.StatusRequestedRangeNotSatisfiable, "requested range not satisfiable")
			return
		}
	}

	if serveFull {
		if writeRequestCancellation(w, r, r.Context().Err()) {
			return
		}
		if total >= 0 {
			w.Header().Set("Content-Length", strconv.FormatInt(total, 10))
		}
		w.WriteHeader(http.StatusOK)
		if _, err := io.Copy(attachmentStreamWriter{ResponseWriter: w, request: r}, reader); err != nil {
			if isRequestCancellation(r, err) {
				slog.Info("attachment download cancelled", "id", uuidToString(att.ID))
				return
			}
			slog.Error("failed to stream attachment download", "id", uuidToString(att.ID), "error", err)
		}
		return
	}

	// Satisfiable single range → 206. Forward-only reader: discard the bytes
	// before `start` before copying the requested interval. Wasteful for large
	// offsets but correct; seekable backends never reach here (they take the
	// ServeContent path above).
	if start > 0 {
		if _, err := io.CopyN(io.Discard, reader, start); err != nil {
			if writeRequestCancellation(w, r, err) {
				return
			}
			// The skip failed BEFORE any response header was written. We must send
			// an explicit error status here: a bare `return` would let net/http
			// emit its default 200 OK + empty body, which a resuming client reads
			// as "Range ignored, here is the whole file" — silently turning a
			// transient storage read error into a corrupt/empty download and
			// defeating the very resume feature this path implements. (A copy
			// failure AFTER WriteHeader below can only be logged: the 206 status
			// is already on the wire and cannot be revised.)
			slog.Error("failed to skip to range start for attachment", "id", uuidToString(att.ID), "error", err)
			writeError(w, http.StatusBadGateway, "failed to read attachment range")
			return
		}
	}
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, start+length-1, total))
	w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
	w.WriteHeader(http.StatusPartialContent)
	if _, err := io.CopyN(attachmentStreamWriter{ResponseWriter: w, request: r}, reader, length); err != nil {
		if isRequestCancellation(r, err) {
			slog.Info("attachment range download cancelled", "id", uuidToString(att.ID))
			return
		}
		slog.Error("failed to stream attachment range", "id", uuidToString(att.ID), "error", err)
	}
}

// rangeParseOutcome classifies how serveProxyRange must respond to a `Range`
// header on the forward-only (non-seekable) proxy path. It exists so the three
// distinct HTTP outcomes required by RFC 7233 are not collapsed into a single
// bool — collapsing them is exactly what caused a multi-range request to fail
// with 416 on this path while succeeding (206 multipart) on the seekable path.
type rangeParseOutcome int

const (
	// rangeSatisfiable: a single byte range we can serve as 206 + Content-Range.
	rangeSatisfiable rangeParseOutcome = iota
	// rangeUnsatisfiable: a well-formed request that cannot be served as a range
	// we support — a bytes range that does not overlap the content (start at/after
	// EOF, reversed), or a malformed / unknown-unit Range. stdlib http.ServeContent
	// answers all of these with 416, so replying 416 here keeps the two backends
	// aligned; the caller adds `Content-Range: bytes */<total>` (RFC 7233 §4.4).
	rangeUnsatisfiable
	// rangeUnsupported: a well-formed Range this path answers by ignoring the
	// Range and serving the full body (200), per RFC 7233. Two cases:
	//   - multi-range (`bytes=a-b,c-d`): the seekable path serves it as a 206
	//     multipart, so a full 200 here keeps both paths returning complete data
	//     instead of one hard-failing with 416.
	//   - a well-formed byte range against an EMPTY object (size == 0): there are
	//     no bytes to satisfy any range, and stdlib http.ServeContent ignores the
	//     Range and returns an empty 200 rather than 416. Classifying it here as
	//     unsupported (→ empty 200) keeps the non-seekable path aligned with the
	//     seekable one; answering 416 would make the same request against a
	//     0-byte attachment succeed on a seekable backend but fail on an
	//     S3/MinIO stream. Genuinely malformed / unknown-unit ranges against an
	//     empty object stay rangeUnsatisfiable (416), matching ServeContent.
	rangeUnsupported
)

// parseSingleByteRange parses a single-range HTTP `Range` header value against
// a known content size and returns the absolute start offset, byte length, and
// an outcome telling the caller which status to send (see rangeParseOutcome).
// start/length are only meaningful when the outcome is rangeSatisfiable.
//
// Supported forms (RFC 7233): `bytes=start-end`, `bytes=start-` (to EOF), and
// `bytes=-suffix` (final suffix bytes). An out-of-range end is clamped to the
// last byte; a start at or past EOF on a non-empty object is unsatisfiable (416).
// Multi-range, and any well-formed range against an empty object (size == 0),
// are valid-but-unsupported forms and yield rangeUnsupported (ignored → full
// body), matching how the seekable http.ServeContent path handles them.
func parseSingleByteRange(header string, size int64) (start, length int64, outcome rangeParseOutcome) {
	const prefix = "bytes="
	if !strings.HasPrefix(header, prefix) {
		// Unknown / missing unit (e.g. "items=0-10", "0-100"). stdlib
		// http.ServeContent rejects these with 416; mirror that here.
		return 0, 0, rangeUnsatisfiable
	}
	spec := strings.TrimSpace(header[len(prefix):])
	if spec == "" {
		return 0, 0, rangeUnsatisfiable
	}
	// Multi-range is a valid HTTP form we do not implement on this forward-only
	// path; ignore it and serve the full body rather than failing with 416.
	if strings.Contains(spec, ",") {
		return 0, 0, rangeUnsupported
	}
	dash := strings.IndexByte(spec, '-')
	if dash < 0 {
		return 0, 0, rangeUnsatisfiable
	}
	startStr := strings.TrimSpace(spec[:dash])
	endStr := strings.TrimSpace(spec[dash+1:])

	if startStr == "" {
		// Suffix form: bytes=-N → final N bytes.
		if endStr == "" {
			return 0, 0, rangeUnsatisfiable
		}
		n, err := strconv.ParseInt(endStr, 10, 64)
		if err != nil || n <= 0 {
			return 0, 0, rangeUnsatisfiable
		}
		if size == 0 {
			// Well-formed suffix against an empty object: no bytes to satisfy it.
			// Ignore the Range and serve an empty 200 (rangeUnsupported) to match
			// the seekable path, instead of a divergent 416.
			return 0, 0, rangeUnsupported
		}
		if n > size {
			n = size
		}
		return size - n, n, rangeSatisfiable
	}

	s, err := strconv.ParseInt(startStr, 10, 64)
	if err != nil || s < 0 {
		return 0, 0, rangeUnsatisfiable
	}
	if s >= size {
		// The start is at or beyond EOF, so no bytes overlap. For an empty object
		// (size == 0) every start is at EOF; stdlib http.ServeContent ignores the
		// Range and serves an empty 200 there (it never validates the end once the
		// start is out of range), so classify as rangeUnsupported (→ empty 200) to
		// stay aligned. For a non-empty object a start past EOF is a genuine 416.
		if size == 0 {
			return 0, 0, rangeUnsupported
		}
		return 0, 0, rangeUnsatisfiable
	}
	if endStr == "" {
		return s, size - s, rangeSatisfiable
	}
	e, err := strconv.ParseInt(endStr, 10, 64)
	if err != nil || e < s {
		return 0, 0, rangeUnsatisfiable
	}
	if e >= size {
		e = size - 1
	}
	return s, e - s + 1, rangeSatisfiable
}

func (h *Handler) setAttachmentPreviewSecurityHeaders(w http.ResponseWriter) {
	// Attachment preview responses may be loaded by the web app in same-origin
	// deployments or split app/api self-hosted deployments. Allow only the API
	// origin itself plus configured frontend/CORS origins.
	w.Header().Set("Content-Security-Policy", attachmentPreviewCSPHeader(h.cfg.AttachmentFrameAncestors))
}

func attachmentPreviewCSPHeader(frameAncestors []string) string {
	ancestors := []string{"'self'"}
	seen := map[string]struct{}{"'self'": {}}
	for _, raw := range frameAncestors {
		source, ok := normalizeFrameAncestorSource(raw)
		if !ok {
			continue
		}
		if _, exists := seen[source]; exists {
			continue
		}
		seen[source] = struct{}{}
		ancestors = append(ancestors, source)
	}
	return "default-src 'none'; " +
		"img-src 'self' data:; " +
		"media-src 'self'; " +
		"frame-ancestors " + strings.Join(ancestors, " ") + "; " +
		"object-src 'none'; " +
		"base-uri 'none'; " +
		"form-action 'none'"
}

func normalizeFrameAncestorSource(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "*" {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	return scheme + "://" + strings.ToLower(u.Host), true
}

// GetAttachmentContent — GET /api/attachments/{id}/content
//
// Streams the bytes of a text-previewable attachment back to the client. UTF-16
// files with a byte order mark are converted to UTF-8; everything else is sent
// unchanged.
// Exists to (a) bypass CloudFront CORS (not configured) and (b) bypass
// Content-Disposition: attachment which Chromium honors for iframe document
// loads. Media types (image/video/audio/pdf) intentionally use download_url
// instead. Metadata download_url keeps CloudFront/S3's media preview behavior;
// the explicit /download route signs redirects as attachment downloads and
// proxy mode streams with the same media-type policy as storage uploads.
//
// Files above the configured preview limit return 413. The limit applies to the
// stored file, before any UTF-16 conversion. Anything outside the
// text whitelist returns 415.

func (h *Handler) GetAttachmentContent(w http.ResponseWriter, r *http.Request) {
	att, ok := h.loadAttachmentForRequest(w, r)
	if !ok {
		return
	}
	attachmentID := uuidToString(att.ID)

	if !isTextPreviewable(att.ContentType, att.Filename) {
		writeError(w, http.StatusUnsupportedMediaType, "preview not supported for this file type")
		return
	}

	if h.Storage == nil {
		writeFeatureDisabled(w, "storage_not_configured", "storage not configured")
		return
	}
	limit := h.maxPreviewSizeBytes()
	if att.SizeBytes > limit {
		writeError(w, http.StatusRequestEntityTooLarge, "file too large for inline preview")
		return
	}
	key := h.Storage.KeyFromURL(att.Url)
	reader, err := h.Storage.GetReader(r.Context(), key)
	if err != nil {
		slog.Error("failed to open attachment for preview", "id", attachmentID, "key", key, "error", err)
		writeError(w, http.StatusNotFound, "attachment object not found")
		return
	}
	defer reader.Close()

	// Check actual bytes as well as metadata. The hard maximum keeps limit+1
	// safe, while the extra byte distinguishes the exact boundary from overflow.
	body, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		slog.Error("failed to read attachment body for preview", "id", attachmentID, "error", err)
		writeError(w, http.StatusBadGateway, "failed to read attachment body")
		return
	}
	if int64(len(body)) > limit {
		writeError(w, http.StatusRequestEntityTooLarge, "file too large for inline preview")
		return
	}

	// Windows PowerShell 5.1 and Excel save text as UTF-16 with a byte order
	// mark, and the reply is declared as UTF-8. Anything else is sent as is.
	// The size limit above applies to the stored file, so a converted reply
	// can be up to about 1.5x the limit.
	if bytes.HasPrefix(body, []byte{0xff, 0xfe}) || bytes.HasPrefix(body, []byte{0xfe, 0xff}) {
		body, _, err = transform.Bytes(unicode.BOMOverride(transform.Nop), body)
		if err != nil {
			slog.Error("failed to decode attachment body for preview", "id", attachmentID, "error", err)
			writeError(w, http.StatusBadGateway, "failed to read attachment body")
			return
		}
	}

	// Always reply as text/plain so a hostile HTML payload can't be
	// re-interpreted as a document by the browser. The original MIME is
	// surfaced via X-Original-Content-Type for the client-side dispatcher.
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Original-Content-Type", att.ContentType)
	// No-store: workspace membership / attachment ACL can change between
	// requests (member removed, attachment deleted). A cached body would
	// stay readable past the revocation window. The redundant request is
	// fine here — bodies are bounded by the preview limit and the endpoint is only hit
	// when a user explicitly opens a preview.
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	h.setAttachmentPreviewSecurityHeaders(w)
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(body)))
	if _, err := w.Write(body); err != nil {
		slog.Error("failed to write attachment preview body", "id", attachmentID, "error", err)
	}
}

// isTextPreviewable is the whitelist for the text preview proxy.
//
// The Go handler embeds attachment_text_preview.json directly. The client
// imports a generated representation of the same source, and CI rejects stale
// generated output.
func isTextPreviewable(contentType, filename string) bool {
	return attachmentTextPreview.allows(contentType, filename)
}

// GetAttachmentBinaryPreview — GET /api/attachments/{id}/preview-binary
//
// Streams the raw bytes of an allowlisted client-parsed binary attachment
// (XLSX, DOCX, ZIP, TAR/TGZ/TAR.GZ) back to the browser. Exists for the same
// reason as GetAttachmentContent: CloudFront does not send CORS headers for
// script-driven ArrayBuffer fetches.
//
// Always replies as application/octet-stream with Content-Disposition:
// attachment and nosniff so the browser never interprets the response as an
// active document. Files above the binary preview limit return 413; anything
// outside the binary whitelist returns 415.
func (h *Handler) GetAttachmentBinaryPreview(w http.ResponseWriter, r *http.Request) {
	att, ok := h.loadAttachmentForRequest(w, r)
	if !ok {
		return
	}
	attachmentID := uuidToString(att.ID)

	if !isBinaryPreviewable(att.ContentType, att.Filename) {
		writeError(w, http.StatusUnsupportedMediaType, "binary preview not supported for this file type")
		return
	}

	if h.Storage == nil {
		writeFeatureDisabled(w, "storage_not_configured", "storage not configured")
		return
	}
	limit := h.maxBinaryPreviewSizeBytes()
	if att.SizeBytes > limit {
		writeError(w, http.StatusRequestEntityTooLarge, "file too large for inline preview")
		return
	}
	key := h.Storage.KeyFromURL(att.Url)
	reader, err := h.Storage.GetReader(r.Context(), key)
	if err != nil {
		slog.Error("failed to open attachment for binary preview", "id", attachmentID, "key", key, "error", err)
		writeError(w, http.StatusNotFound, "attachment object not found")
		return
	}
	defer reader.Close()

	body, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		slog.Error("failed to read attachment body for binary preview", "id", attachmentID, "error", err)
		writeError(w, http.StatusBadGateway, "failed to read attachment body")
		return
	}
	if int64(len(body)) > limit {
		writeError(w, http.StatusRequestEntityTooLarge, "file too large for inline preview")
		return
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", storage.AttachmentContentDisposition(att.Filename))
	w.Header().Set("X-Original-Content-Type", att.ContentType)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	h.setAttachmentPreviewSecurityHeaders(w)
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(body)))
	if _, err := w.Write(body); err != nil {
		slog.Error("failed to write attachment binary preview body", "id", attachmentID, "error", err)
	}
}

// DeleteAttachment — DELETE /api/attachments/{id}

func (h *Handler) DeleteAttachment(w http.ResponseWriter, r *http.Request) {
	r = h.withWakeupActor(r)
	attachmentID := chi.URLParam(r, "id")
	workspaceID := h.resolveWorkspaceID(r)
	if workspaceID == "" {
		writeError(w, http.StatusBadRequest, "workspace_id is required")
		return
	}

	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}

	attUUID, ok := parseUUIDOrBadRequest(w, attachmentID, "attachment id")
	if !ok {
		return
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}

	att, err := h.Queries.GetAttachment(r.Context(), db.GetAttachmentParams{
		ID:          attUUID,
		WorkspaceID: wsUUID,
	})
	if err != nil {
		writeError(w, http.StatusNotFound, "attachment not found")
		return
	}
	if !h.requireAttachmentVisible(w, r, workspaceID, att) {
		return
	}
	// Captured-context attachments are immutable historical copies. They are
	// deleted only with their target issue, workspace, or abandoned context.
	if att.SourceContextID.Valid {
		writeError(w, http.StatusNotFound, "attachment not found")
		return
	}

	// Only the uploader (or workspace admin) can delete
	uploaderID := uuidToString(att.UploaderID)
	isUploader := att.UploaderType == "member" && uploaderID == userID
	member, hasMember := ctxMember(r.Context())
	isAdmin := hasMember && (member.Role == "admin" || member.Role == "owner")

	if !isUploader && !isAdmin {
		writeError(w, http.StatusForbidden, "not authorized to delete this attachment")
		return
	}

	var deleted db.DeleteAttachmentRow
	deleteParams := db.DeleteAttachmentParams{ID: att.ID, WorkspaceID: att.WorkspaceID}
	err = h.withAttachmentOwnerLock(r.Context(), att, func(qtx *db.Queries) error {
		var deleteErr error
		deleted, deleteErr = qtx.DeleteAttachment(r.Context(), deleteParams)
		return deleteErr
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// The attachment is gone — with its comment, with its issue, or on its
		// own — while this waited for the owner lock.
		writeError(w, http.StatusNotFound, "attachment not found")
		return
	}
	if err != nil {
		slog.Error("failed to delete attachment", "error", err)
		writeError(w, http.StatusInternalServerError, "failed to delete attachment")
		return
	}
	if deleted.Changed && att.IssueID.Valid {
		h.publish(protocol.EventIssueAttachmentsChanged, workspaceID, "member", userID, map[string]any{
			"issue_id":       uuidToString(att.IssueID),
			"issue_revision": deleted.IssueRevision,
		})
	}
	if deleted.Changed && att.CommentID.Valid {
		if comment, loadErr := h.Queries.GetCommentInWorkspace(r.Context(), db.GetCommentInWorkspaceParams{
			ID:          att.CommentID,
			WorkspaceID: att.WorkspaceID,
		}); loadErr == nil {
			commentID := uuidToString(comment.ID)
			reactions := h.groupReactions(r, []pgtype.UUID{comment.ID})
			attachments := h.groupAttachments(r, []pgtype.UUID{comment.ID})
			h.publish(protocol.EventCommentUpdated, workspaceID, "member", userID, map[string]any{
				"comment": commentToResponse(comment, reactions[commentID], attachments[commentID]),
			})
		}
	}

	h.deleteS3Object(r.Context(), att.Url)
	w.WriteHeader(http.StatusNoContent)
}

// Attachment linking

// attachmentOwnerLockAttempts bounds the re-read below. An attachment gains an
// owner once, when the issue or comment it was uploaded for links it, so one
// retry is enough in practice; the bound is what keeps a pathological
// interleaving from looping.
const attachmentOwnerLockAttempts = 3

// withAttachmentOwnerLock runs write in a transaction that locks the
// attachment's owners first — the issue, then the comment when it has one —
// which is the issue -> comment -> child order LockIssueForDelete,
// UpdateComment, LockLiveComment and CreateComment all take. Locking the
// attachment row and then touching its issue is the opposite order, and closes
// a deadlock cycle with issue teardown: teardown holds the issue and then
// deletes the same attachment by issue_id (DeleteIssueDependents).
//
// The row is re-read under those locks, so a link that committed while this
// waited is seen before the write; an attachment that gained an owner is
// retried with that owner locked. Returns pgx.ErrNoRows when the attachment,
// or the comment owning it, is gone.
func (h *Handler) withAttachmentOwnerLock(ctx context.Context, att db.Attachment, write func(*db.Queries) error) error {
	for attempt := 0; ; attempt++ {
		fresh, err := h.attachmentOwnerLockAttempt(ctx, att, write)
		if !errors.Is(err, errAttachmentOwnerChanged) {
			return err
		}
		if attempt+1 >= attachmentOwnerLockAttempts {
			return errors.New("attachment owner kept changing under the lock")
		}
		att = fresh
	}
}

// errAttachmentOwnerChanged reports that the attachment gained or changed an
// owner while the transaction was waiting, so the locks it took are the wrong
// ones and the attempt must be retried against the new owner.
var errAttachmentOwnerChanged = errors.New("attachment owner changed")

func (h *Handler) attachmentOwnerLockAttempt(ctx context.Context, att db.Attachment, write func(*db.Queries) error) (db.Attachment, error) {
	tx, err := h.beginWakeupWrite(ctx)
	if err != nil {
		return db.Attachment{}, err
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	if att.IssueID.Valid {
		// A missing issue is not an error here: its delete took the attachment
		// with it, which the re-read below reports as pgx.ErrNoRows.
		if _, err := qtx.LockIssueForWrite(ctx, db.LockIssueForWriteParams{
			ID:          att.IssueID,
			WorkspaceID: att.WorkspaceID,
		}); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return db.Attachment{}, err
		}
	}
	if att.CommentID.Valid {
		if _, err := qtx.LockLiveComment(ctx, db.LockLiveCommentParams{
			ID:          att.CommentID,
			WorkspaceID: att.WorkspaceID,
		}); err != nil {
			return db.Attachment{}, err
		}
	}
	var fresh db.Attachment
	if att.IssueID.Valid || att.CommentID.Valid {
		fresh, err = qtx.GetAttachment(ctx, db.GetAttachmentParams{ID: att.ID, WorkspaceID: att.WorkspaceID})
	} else {
		// Nothing to lock above: take the row itself so it cannot gain an owner
		// between this read and the write.
		fresh, err = qtx.LockAttachmentRow(ctx, db.LockAttachmentRowParams{ID: att.ID, WorkspaceID: att.WorkspaceID})
	}
	if err != nil {
		return db.Attachment{}, err
	}
	if fresh.IssueID != att.IssueID || fresh.CommentID != att.CommentID {
		return fresh, errAttachmentOwnerChanged
	}
	if err := write(qtx); err != nil {
		return db.Attachment{}, err
	}
	return fresh, tx.Commit(ctx)
}

// deleteS3Object removes a single file, and its thumbnail, from S3 by its CDN URL.
func (h *Handler) deleteS3Object(ctx context.Context, url string) {
	if h.Storage == nil || url == "" {
		return
	}
	h.deleteS3Objects(ctx, []string{url})
}

// deleteS3Objects removes multiple files, and their thumbnails, from S3 by
// their CDN URLs.
func (h *Handler) deleteS3Objects(ctx context.Context, urls []string) {
	if h.Storage == nil || len(urls) == 0 {
		return
	}
	keys := make([]string, 0, len(urls))
	for _, u := range urls {
		key := h.Storage.KeyFromURL(u)
		keys = append(keys, key)
		if thumbKey, ok := thumbnail.StorageKey(key); ok {
			keys = append(keys, thumbKey)
		}
	}
	h.Storage.DeleteKeys(ctx, keys)
}
