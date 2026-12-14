package handler

import (
	"net/http"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// requireWorkspaceProjectLeadChange guards changing the lead of an existing
// workspace-visible project. The member who leads a project may switch its
// workflow (canManageProjectWorkflow), so the lead is not a field any member
// may set: workspace owners and admins may change it, and so may the member
// who currently leads the project, to hand it on or step down. A project led
// by an agent or by nobody is changed by owners and admins only. Agent runs
// and other machine credentials never change it, whoever's role they carry.
//
// Whoever creates a project still names its lead. Private projects keep their
// own rule: the lead is an access change there (prepareProjectAccessUpdate).
func (h *Handler) requireWorkspaceProjectLeadChange(w http.ResponseWriter, r *http.Request, project db.Project) bool {
	workspaceID := uuidToString(project.WorkspaceID)
	if actorType, _ := h.resolveActor(r, requestUserID(r), workspaceID); actorType == "agent" || isMachineCredentialActor(r) {
		writeError(w, http.StatusForbidden, "agents cannot change the lead of an existing project")
		return false
	}
	member, ok := h.workspaceMember(w, r, workspaceID)
	if !ok {
		return false
	}
	if isWorkspaceAdmin(member) {
		return true
	}
	if project.LeadType.Valid && project.LeadType.String == "member" && project.LeadID == member.UserID {
		return true
	}
	writeError(w, http.StatusForbidden, "only workspace admins and the project lead can change the lead of this project")
	return false
}
