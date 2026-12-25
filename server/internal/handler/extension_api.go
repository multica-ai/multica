package handler

import (
	"context"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// The exported surface server/ee builds its handlers on. Commercial packages
// mount routes through package extension and reach request context, events
// and visibility only through these, so open-source code never imports them.

// WorkspaceID is the workspace the request is scoped to.
func (h *Handler) WorkspaceID(r *http.Request) string { return h.resolveWorkspaceID(r) }

// Actor is who the request acts as in the workspace: a member, or the agent
// running on the member's behalf.
func (h *Handler) Actor(r *http.Request, userID, workspaceID string) (actorType, actorID string) {
	return h.resolveActor(r, userID, workspaceID)
}

// Publish broadcasts a realtime event to the workspace.
func (h *Handler) Publish(eventType, workspaceID, actorType, actorID string, payload any) {
	h.publish(eventType, workspaceID, actorType, actorID, payload)
}

// RequireProjectVisible answers 404 unless the caller can see the project.
func (h *Handler) RequireProjectVisible(w http.ResponseWriter, r *http.Request, workspaceID string, projectID pgtype.UUID) bool {
	return h.requireProjectVisible(w, r, workspaceID, projectID, http.StatusNotFound, "project not found")
}

// HiddenProjects resolves the projects the caller cannot see, answering 500
// when it cannot.
func (h *Handler) HiddenProjects(w http.ResponseWriter, r *http.Request, workspaceID string) (projectaccess.Hidden, bool) {
	return h.requestHiddenProjects(w, r, workspaceID)
}

// RequireIssueVisible answers 404 unless the caller can see the issue.
func (h *Handler) RequireIssueVisible(w http.ResponseWriter, r *http.Request, workspaceID string, issueID pgtype.UUID) bool {
	return h.requireIssueIDVisible(w, r, workspaceID, issueID, http.StatusNotFound, "issue not found")
}

// WorkspaceRole is the caller's role in the workspace, answering 404 when
// they are not a member.
func (h *Handler) WorkspaceRole(w http.ResponseWriter, r *http.Request, workspaceID string) (string, bool) {
	member, ok := h.workspaceMember(w, r, workspaceID)
	return member.Role, ok
}

// IsWorkspaceAdmin reports whether role manages the workspace.
func IsWorkspaceAdmin(role string) bool { return roleAllowed(role, "owner", "admin") }

// FeatureRestricted reports whether the workspace's plan enforces a
// restriction on feature. Nil h.Features (self-hosted without Cloud) and
// non-enforce actions return false.
func (h *Handler) FeatureRestricted(ctx context.Context, workspaceID pgtype.UUID, feature entitlement.FeatureName) bool {
	if h.Features == nil || !workspaceID.Valid {
		return false
	}
	return h.Features.Feature(ctx, uuid.UUID(workspaceID.Bytes), feature).Restricted()
}

// RequireFeatureAddition checks whether the caller may add to feature's
// configuration in workspaceID. Under enforce it records the rejection and
// writes 403 feature_locked; otherwise it returns an admit callback to invoke
// after the write commits.
func (h *Handler) RequireFeatureAddition(w http.ResponseWriter, r *http.Request, workspaceID pgtype.UUID, feature entitlement.FeatureName, operation string) (func(context.Context), bool) {
	admission, ok := h.requireFeatureAddition(w, r, workspaceID, feature, operation)
	return admission.admitted, ok
}

// CommentWrite carries the text and optional structured payloads of a comment
// write so the scanner inspects and (in auto-redact mode) cleans every copy
// stored on the comment row together.
type CommentWrite struct {
	Content        string
	Question       []byte
	QuestionAnswer []byte
	// QuestionContext carries the parent question's JSON payload when writing
	// an answer comment so scanning and auto-redaction inspect quoted titles
	// and option labels and re-render Content cleanly. Never stored on the row.
	QuestionContext []byte
	// MaxRunes bounds the rewritten Content length (0 uses the default
	// CommentContentMaxChars limit).
	MaxRunes int
	// AgentWritten marks text an agent wrote. Its credentials are masked
	// before it is stored whatever the scanner does, so a scanner records
	// them as already redacted.
	AgentWritten bool
}

// CommentScanner sees every comment created or edited through the comment
// endpoints, question answers, quick actions, steering messages added to a
// running turn, and public plugin API.
type CommentScanner interface {
	// ScanComment returns the write payload to store, and a function to call
	// with the comment once it is saved, or nil when there is nothing to
	// record. edit is true when the content replaces an existing comment.
	ScanComment(ctx context.Context, workspaceID pgtype.UUID, write CommentWrite, edit bool) (stored CommentWrite, saved func(context.Context, db.Comment))
}

// SetCommentScanner installs s for every comment write. Call it while
// mounting routes, before the server starts serving.
func (h *Handler) SetCommentScanner(s CommentScanner) { h.commentScanner = s }

func RequireUserID(w http.ResponseWriter, r *http.Request) (string, bool) { return requireUserID(w, r) }

func WriteJSON(w http.ResponseWriter, status int, v any) { writeJSON(w, status, v) }

func WriteError(w http.ResponseWriter, status int, msg string) { writeError(w, status, msg) }

func ParseUUIDOrBadRequest(w http.ResponseWriter, s, fieldName string) (pgtype.UUID, bool) {
	return parseUUIDOrBadRequest(w, s, fieldName)
}

func IsUniqueViolation(err error) bool { return isUniqueViolation(err) }
