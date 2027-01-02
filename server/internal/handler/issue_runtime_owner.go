package handler

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// applyRuntimeOwnerUpdate validates and applies a persistent per-issue
// runtime_owner_user_id update. Returns false after writing the HTTP error response.
func (h *Handler) applyRuntimeOwnerUpdate(
	w http.ResponseWriter,
	r *http.Request,
	prevIssue db.Issue,
	requested *string,
	callerType, callerID string,
	params *db.UpdateIssueParams,
) bool {
	workspaceID := uuidToString(prevIssue.WorkspaceID)
	if callerType == "member" {
		member, err := h.getWorkspaceMember(r.Context(), callerID, workspaceID)
		if err != nil {
			writeError(w, http.StatusForbidden, "workspace membership required")
			return false
		}
		if projectaccess.IsGuestRole(member.Role) {
			writeError(w, http.StatusForbidden, "guests cannot change issue runtime owner")
			return false
		}
	}

	originatorStr := h.invokeOriginatorFromRequest(r, callerType, callerID)
	originatorUUID, _ := util.ParseUUID(originatorStr)
	if !originatorUUID.Valid {
		writeError(w, http.StatusForbidden, "runtime_owner_user_id requires a human actor or active delegated human originator")
		return false
	}
	originatorMember, err := h.getWorkspaceMember(r.Context(), uuidToString(originatorUUID), workspaceID)
	if err != nil {
		writeError(w, http.StatusForbidden, "workspace membership required")
		return false
	}
	if projectaccess.IsGuestRole(originatorMember.Role) {
		writeError(w, http.StatusForbidden, "guests cannot change issue runtime owner")
		return false
	}

	var target pgtype.UUID
	if requested != nil {
		trimmed := strings.TrimSpace(*requested)
		switch strings.ToLower(trimmed) {
		case "", "default", "creator":
			// Clear back to the issue creator / default owner.
		case "me":
			target = originatorUUID
		default:
			parsed, ok := parseUUIDOrBadRequest(w, trimmed, "runtime_owner_user_id")
			if !ok {
				return false
			}
			target = parsed
		}
	}

	if target.Valid {
		targetMember, err := h.Queries.GetMemberByUserAndWorkspace(r.Context(), db.GetMemberByUserAndWorkspaceParams{
			UserID:      target,
			WorkspaceID: prevIssue.WorkspaceID,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeError(w, http.StatusBadRequest, "runtime_owner_user_id must be a member of this workspace")
				return false
			}
			slog.Warn("update issue: validate runtime owner", append(logger.RequestAttrs(r), "error", err)...)
			writeError(w, http.StatusInternalServerError, "failed to validate runtime owner")
			return false
		}
		if projectaccess.IsGuestRole(targetMember.Role) {
			writeError(w, http.StatusForbidden, "runtime_owner_user_id cannot be a guest member")
			return false
		}
		hidden, err := projectaccess.ForMember(r.Context(), h.Queries, targetMember)
		if err != nil {
			slog.Warn("update issue: resolve target project access", append(logger.RequestAttrs(r), "error", err)...)
			writeError(w, http.StatusInternalServerError, "failed to resolve target project access")
			return false
		}
		if !hidden.CanSeeProject(params.ProjectID) {
			writeError(w, http.StatusForbidden, "runtime_owner_user_id cannot access this issue's project")
			return false
		}

		var creationOwner pgtype.UUID
		if h.TaskService != nil {
			creationOwner = h.TaskService.ResolveIssueCreationOriginator(r.Context(), prevIssue)
		}
		allowed := (originatorUUID.Valid && target == originatorUUID) ||
			(creationOwner.Valid && target == creationOwner) ||
			(prevIssue.RuntimeOwnerUserID.Valid && target == prevIssue.RuntimeOwnerUserID)
		if !allowed {
			hasRun, err := h.Queries.HasIssueTaskForRuntimeUser(r.Context(), db.HasIssueTaskForRuntimeUserParams{
				IssueID: prevIssue.ID,
				UserID:  target,
			})
			if err != nil {
				slog.Warn("update issue: verify runtime owner history", append(logger.RequestAttrs(r), "error", err)...)
				writeError(w, http.StatusInternalServerError, "failed to verify runtime owner history")
				return false
			}
			allowed = hasRun
		}
		if !allowed {
			writeError(w, http.StatusForbidden, "runtime_owner_user_id can only be set to yourself, the issue creator, or a member whose runtime has already run on this issue")
			return false
		}
	}

	params.SetRuntimeOwnerUserID = pgtype.Bool{Bool: true, Valid: true}
	params.RuntimeOwnerUserID = target
	return true
}
