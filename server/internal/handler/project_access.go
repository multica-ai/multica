package handler

import (
	"context"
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

// hiddenProjects returns the private projects (MUL-8472) this request may not
// see. A member request is bounded by the member; an agent request by the
// run's originator and the agent's owner together (projectaccess.RunPrincipals).
//
// A request that keeps requestReads resolves it once; a failed lookup is not
// kept.
func (h *Handler) hiddenProjects(r *http.Request, workspaceID string) (projectaccess.Hidden, error) {
	return hiddenProjectsWithQueries(r, h.Queries, workspaceID)
}

func hiddenProjectsWithQueries(r *http.Request, q *db.Queries, workspaceID string) (projectaccess.Hidden, error) {
	wsUUID, err := util.ParseUUID(workspaceID)
	if err != nil {
		return projectaccess.Hidden{}, err
	}
	reads := requestReadsFrom(r.Context()).hidden()
	if hidden, ok := reads.get(wsUUID); ok {
		return hidden, nil
	}
	hidden, err := resolveHiddenProjects(r, q, wsUUID, workspaceID)
	if err != nil {
		return projectaccess.Hidden{}, err
	}
	reads.set(wsUUID, hidden)
	return hidden, nil
}

func resolveHiddenProjects(r *http.Request, q *db.Queries, wsUUID pgtype.UUID, workspaceID string) (projectaccess.Hidden, error) {
	ctx := r.Context()
	userID := requestUserID(r)
	actorType, actorID := resolveActorWithQueries(r, q, userID, workspaceID)
	if actorType == "agent" {
		return hiddenProjectsForAgentRunWithQueries(ctx, q, wsUUID, actorID, r.Header.Get("X-Task-ID"))
	}
	userUUID, err := util.ParseUUID(userID)
	if err != nil {
		return projectaccess.ForPrincipals(ctx, q, wsUUID)
	}
	if m, ok := ctxMember(ctx); ok && m.WorkspaceID == wsUUID && m.UserID == userUUID {
		return projectaccess.ForMember(ctx, q, m)
	}
	return projectaccess.ForPrincipals(ctx, q, wsUUID, userUUID)
}

func (h *Handler) hiddenProjectsForAgentRun(ctx context.Context, workspaceID pgtype.UUID, agentID, taskID string) (projectaccess.Hidden, error) {
	return hiddenProjectsForAgentRunWithQueries(ctx, h.Queries, workspaceID, agentID, taskID)
}

func hiddenProjectsForAgentRunWithQueries(ctx context.Context, q *db.Queries, workspaceID pgtype.UUID, agentID, taskID string) (projectaccess.Hidden, error) {
	// Most workspaces have no private project; skip the run lookups there.
	if private, err := q.ListPrivateProjectIDs(ctx, workspaceID); err != nil || len(private) == 0 {
		return projectaccess.Hidden{}, err
	}
	agentUUID, agentErr := util.ParseUUID(agentID)
	taskUUID, taskErr := util.ParseUUID(taskID)
	if agentErr != nil || taskErr != nil {
		return projectaccess.ForPrincipals(ctx, q, workspaceID)
	}
	task, err := q.GetAgentTask(ctx, taskUUID)
	if errors.Is(err, pgx.ErrNoRows) {
		return projectaccess.ForPrincipals(ctx, q, workspaceID)
	}
	if err != nil {
		return projectaccess.Hidden{}, err
	}
	agent, err := q.GetAgent(ctx, agentUUID)
	if errors.Is(err, pgx.ErrNoRows) {
		return projectaccess.ForPrincipals(ctx, q, workspaceID)
	}
	if err != nil {
		return projectaccess.Hidden{}, err
	}
	return projectaccess.ForPrincipals(ctx, q, workspaceID, projectaccess.RunPrincipals(task, agent.OwnerID)...)
}

// requestHiddenProjects is hiddenProjects for handlers: it writes a 500 and
// returns ok=false when access cannot be resolved, so callers fail closed.
func (h *Handler) requestHiddenProjects(w http.ResponseWriter, r *http.Request, workspaceID string) (projectaccess.Hidden, bool) {
	return requestHiddenProjectsWithQueries(w, r, h.Queries, workspaceID)
}

func requestHiddenProjectsWithQueries(w http.ResponseWriter, r *http.Request, q *db.Queries, workspaceID string) (projectaccess.Hidden, bool) {
	hidden, err := hiddenProjectsWithQueries(r, q, workspaceID)
	if err != nil {
		writeProjectAccessError(w, r, workspaceID, err)
		return projectaccess.Hidden{}, false
	}
	return hidden, true
}

// writeProjectAccessError answers a failed project access lookup: nothing for
// a request the client already cancelled, otherwise a logged 500.
func writeProjectAccessError(w http.ResponseWriter, r *http.Request, workspaceID string, err error) {
	if writeQueryCancellation(w, r, err) {
		return
	}
	slog.Warn("resolve project access failed", append(logger.RequestAttrs(r), "workspace_id", workspaceID, "error", err)...)
	writeError(w, http.StatusInternalServerError, "failed to resolve project access")
}

// requireProjectVisible writes status with notFoundMsg when projectID is a
// private project the request may not see. Callers pass the status and
// message they already use for a missing object: a hidden object must be
// indistinguishable from one that does not exist, so this never answers 403.
func (h *Handler) requireProjectVisible(w http.ResponseWriter, r *http.Request, workspaceID string, projectID pgtype.UUID, status int, notFoundMsg string) bool {
	// Only a guest is kept from objects outside any project.
	if m, ok := ctxMember(r.Context()); !projectID.Valid && ok && !projectaccess.IsGuestRole(m.Role) {
		return true
	}
	hidden, ok := h.requestHiddenProjects(w, r, workspaceID)
	if !ok {
		return false
	}
	if !hidden.CanSeeProject(projectID) {
		writeError(w, status, notFoundMsg)
		return false
	}
	return true
}

// requireIssueIDVisible is requireProjectVisible for objects that carry only
// an issue id (comments, attachments, reactions).
func (h *Handler) requireIssueIDVisible(w http.ResponseWriter, r *http.Request, workspaceID string, issueID pgtype.UUID, status int, notFoundMsg string) bool {
	return requireIssueIDVisibleWithQueries(w, r, h.Queries, workspaceID, issueID, status, notFoundMsg)
}

// Use the same connection for the caller's visibility and the issue's project.
func requireIssueIDVisibleWithQueries(w http.ResponseWriter, r *http.Request, q *db.Queries, workspaceID string, issueID pgtype.UUID, status int, notFoundMsg string) bool {
	if !issueID.Valid {
		return true
	}
	hidden, ok := requestHiddenProjectsWithQueries(w, r, q, workspaceID)
	if !ok {
		return false
	}
	if hidden.Empty() {
		return true
	}
	projectID, err := q.GetIssueProjectID(r.Context(), issueID)
	if errors.Is(err, pgx.ErrNoRows) {
		return true
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to resolve project access")
		return false
	}
	if !hidden.CanSeeProject(projectID) {
		writeError(w, status, notFoundMsg)
		return false
	}
	return true
}

// requireTaskVisible is requireIssueIDVisible for a run. A run without an
// issue (a run-only autopilot, a quick-create) still reads a project, so its
// visibility comes from projectaccess.TaskProjects rather than its issue id.
func (h *Handler) requireTaskVisible(w http.ResponseWriter, r *http.Request, workspaceID string, task db.AgentTaskQueue, status int, notFoundMsg string) bool {
	hidden, ok := h.requestHiddenProjects(w, r, workspaceID)
	if !ok {
		return false
	}
	if hidden.Empty() {
		return true
	}
	projects, err := projectaccess.TaskProjects(r.Context(), h.Queries, task)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to resolve project access")
		return false
	}
	if !hidden.CanSeeProjects(projects) {
		writeError(w, status, notFoundMsg)
		return false
	}
	return true
}

// projectChatProjectID returns the project whose conversation a chat session
// is, or an invalid id for every other chat, which only its creator bounds.
func (h *Handler) projectChatProjectID(ctx context.Context, sessionID pgtype.UUID) (pgtype.UUID, error) {
	session, err := h.Queries.GetChatSession(ctx, sessionID)
	if err != nil || !session.IsProjectMain {
		return pgtype.UUID{}, err
	}
	return session.ProjectID, nil
}

// commentInHiddenProject reports whether a comment sits on an issue in a
// private project the request cannot see. A missing comment is not hidden;
// the caller's own lookup answers for it.
func (h *Handler) commentInHiddenProject(r *http.Request, workspaceID string, commentID pgtype.UUID) (bool, error) {
	hidden, err := h.hiddenProjects(r, workspaceID)
	if err != nil || hidden.Empty() {
		return false, err
	}
	projectID, err := h.Queries.GetCommentIssueProjectID(r.Context(), commentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !hidden.CanSeeProject(projectID), nil
}

// issueInHiddenProject is commentInHiddenProject for an issue id.
func (h *Handler) issueInHiddenProject(r *http.Request, workspaceID string, issueID pgtype.UUID) (bool, error) {
	hidden, err := h.hiddenProjects(r, workspaceID)
	if err != nil || hidden.Empty() {
		return false, err
	}
	projectID, err := h.Queries.GetIssueProjectID(r.Context(), issueID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !hidden.CanSeeProject(projectID), nil
}

// taskInHiddenProject is commentInHiddenProject for a run, whose projects come
// from projectaccess.TaskProjects as in requireTaskVisible.
func (h *Handler) taskInHiddenProject(r *http.Request, workspaceID, taskID pgtype.UUID) (bool, error) {
	hidden, err := h.hiddenProjects(r, uuidToString(workspaceID))
	if err != nil || hidden.Empty() {
		return false, err
	}
	task, err := h.Queries.GetAgentTaskInWorkspace(r.Context(), db.GetAgentTaskInWorkspaceParams{ID: taskID, WorkspaceID: workspaceID})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	projects, err := projectaccess.TaskProjects(r.Context(), h.Queries, task)
	if err != nil {
		return false, err
	}
	return !hidden.CanSeeProjects(projects), nil
}

// sourceContextProjectVisible answers a hidden target project of a comment
// sub-issue exactly like a missing one.
func (h *Handler) sourceContextProjectVisible(r *http.Request, workspaceID, projectID pgtype.UUID) error {
	hidden, err := h.hiddenProjects(r, uuidToString(workspaceID))
	if err != nil {
		return err
	}
	if !hidden.CanSeeProject(projectID) {
		return sourceContextBadRequest("project not found")
	}
	return nil
}

// requireAssigneeCanAccessProject refuses handing an issue in a private
// project to an agent (or a squad, through its leader) whose owner cannot
// see that project (MUL-8472). Enqueue enforces the same rule
// (service.ErrProjectAccessDenied); checking at assignment turns what would be
// a run that never starts into an explicit 403 with a stable reason code.
func (h *Handler) requireAssigneeCanAccessProject(w http.ResponseWriter, r *http.Request, workspaceID pgtype.UUID, assigneeType pgtype.Text, assigneeID, projectID pgtype.UUID) bool {
	if !projectID.Valid || !assigneeType.Valid || !assigneeID.Valid {
		return true
	}
	ctx := r.Context()
	agentID := assigneeID
	switch assigneeType.String {
	case "agent":
	case "squad":
		squad, err := h.Queries.GetSquadInWorkspace(ctx, db.GetSquadInWorkspaceParams{ID: assigneeID, WorkspaceID: workspaceID})
		if err != nil {
			return true // validateAssigneePair owns the missing-squad answer
		}
		agentID = squad.LeaderID
	default:
		return true
	}
	project, err := h.Queries.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{ID: projectID, WorkspaceID: workspaceID})
	if err != nil || project.Visibility != projectaccess.VisibilityPrivate {
		return true
	}
	agent, err := h.Queries.GetAgent(ctx, agentID)
	if err != nil || !agent.OwnerID.Valid {
		return true
	}
	hidden, err := projectaccess.ForPrincipals(ctx, h.Queries, workspaceID, agent.OwnerID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to resolve project access")
		return false
	}
	if !hidden.CanSeeProject(projectID) {
		h.writeDispatchBlocked(w, http.StatusForbidden, ReasonProjectAccessBlocked)
		return false
	}
	return true
}

// attachmentInHiddenProject reports whether an attachment belongs to an issue,
// or to a comment on an issue, in one of the hidden projects. A comment
// attachment need not carry its issue id, so the comment answers for it.
func (h *Handler) attachmentInHiddenProject(ctx context.Context, hidden projectaccess.Hidden, att db.Attachment) (bool, error) {
	if hidden.Empty() {
		return false, nil
	}
	var projectID pgtype.UUID
	var err error
	switch {
	case att.IssueID.Valid:
		projectID, err = h.Queries.GetIssueProjectID(ctx, att.IssueID)
	case att.CommentID.Valid:
		projectID, err = h.Queries.GetCommentIssueProjectID(ctx, att.CommentID)
	default:
		return false, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !hidden.CanSeeProject(projectID), nil
}

// requireAttachmentVisible 404s an attachment on an issue (or a comment on an
// issue) in a project the caller cannot see, or a private project chat file
// belonging to another member or a project the caller can no longer see.
func (h *Handler) requireAttachmentVisible(w http.ResponseWriter, r *http.Request, workspaceID string, att db.Attachment) bool {
	if ok, err := h.canReadProjectChatAttachment(r, att); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to resolve chat access")
		return false
	} else if !ok {
		writeError(w, http.StatusNotFound, "attachment not found")
		return false
	}
	if !att.IssueID.Valid && !att.CommentID.Valid {
		// Outside any issue (docs, chat): a guest (MUL-9420) sees nothing
		// outside its projects, except what it uploaded itself, such as an
		// image in a comment it has not posted yet.
		userID := requestUserID(r)
		ownUpload := att.UploaderType == "member" && uuidToString(att.UploaderID) == userID
		if !ownUpload && h.isGuest(r, workspaceID, userID) {
			writeError(w, http.StatusNotFound, "attachment not found")
			return false
		}
		return true
	}
	hidden, ok := h.requestHiddenProjects(w, r, workspaceID)
	if !ok {
		return false
	}
	inHidden, err := h.attachmentInHiddenProject(r.Context(), hidden, att)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to resolve project access")
		return false
	}
	if inHidden {
		writeError(w, http.StatusNotFound, "attachment not found")
		return false
	}
	return true
}

// isProjectMainChatAttachment reports whether att belongs to a member's
// private project chat (or references a missing chat session, failing closed).
// Attachments outside a chat session return false without touching the DB.
func (h *Handler) isProjectMainChatAttachment(ctx context.Context, att db.Attachment) (bool, error) {
	if !att.ChatSessionID.Valid || h.Queries == nil {
		return false, nil
	}
	session, err := h.Queries.GetChatSession(ctx, att.ChatSessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return true, err
	}
	return session.IsProjectMain, nil
}

// canReadProjectChatAttachment keeps a file in a project chat as private as the
// chat (MUL-12129, MUL-12470): from the initial draft upload onward, its owner
// reads it while they can see the project. Member drafts (unsent, removed, or
// cancel-detached) are human-only and never readable by any agent task; sent
// files and an agent's own in-progress artifact remain readable to authorized
// runs while the owner and agent owner can see the project. Missing sessions
// fail closed. Other attachments pass.
func (h *Handler) canReadProjectChatAttachment(r *http.Request, att db.Attachment) (bool, error) {
	if !att.ChatSessionID.Valid {
		return true, nil
	}
	isTask := isTaskTokenRequest(r)
	taskID := ""
	if isTask {
		taskID = strings.TrimSpace(r.Header.Get("X-Task-ID"))
	}
	return h.canReadProjectChatAttachmentForActor(r.Context(), att, requestUserID(r), isTask, taskID)
}

// canReadProjectChatAttachmentForActor is the request-free core of
// canReadProjectChatAttachment so both authenticated routes and live
// capability redemptions (/api/attachments/{id}/signed-download) enforce the
// exact same project-chat and member-draft policy.
func (h *Handler) canReadProjectChatAttachmentForActor(ctx context.Context, att db.Attachment, userID string, isTask bool, taskID string) (bool, error) {
	if !att.ChatSessionID.Valid {
		return true, nil
	}
	session, err := h.Queries.GetChatSession(ctx, att.ChatSessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !session.IsProjectMain {
		return true, nil
	}
	readerID := parseUUIDOrInvalid(userID)
	principals := []pgtype.UUID{readerID}
	if isTask {
		if taskID == "" {
			return false, nil
		}
		task, err := h.Queries.GetAgentTask(ctx, parseUUIDOrInvalid(taskID))
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if task.ChatSessionID != session.ID && task.OriginatorUserID != session.CreatorID {
			return false, nil
		}
		if !att.ChatMessageID.Valid {
			// Member drafts (unsent, removed, or cancel-detached) are strictly
			// human-only — never readable by any agent task, even in the same
			// session. Only the producing task may read its own in-progress
			// agent upload before CompleteTask binds chat_message_id.
			if att.UploaderType != "agent" || !att.TaskID.Valid || att.TaskID != task.ID || task.ChatSessionID != session.ID {
				return false, nil
			}
		}
		if _, err := h.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{
			UserID:      session.CreatorID,
			WorkspaceID: session.WorkspaceID,
		}); errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		} else if err != nil {
			return false, err
		}
		agent, err := h.Queries.GetAgent(ctx, task.AgentID)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if agent.WorkspaceID != session.WorkspaceID {
			return false, nil
		}
		readerID = session.CreatorID
		principals = []pgtype.UUID{session.CreatorID}
		if agent.OwnerID.Valid {
			principals = append(principals, agent.OwnerID)
		}
	}
	if readerID != session.CreatorID {
		return false, nil
	}
	if !session.ProjectID.Valid {
		return true, nil
	}
	hidden, err := projectaccess.ForPrincipals(ctx, h.Queries, session.WorkspaceID, principals...)
	if err != nil {
		return false, err
	}
	return hidden.CanSeeProject(session.ProjectID), nil
}

// visibleAttachmentIDs drops, from ids an issue is about to adopt, every
// attachment the request cannot see, so a hidden one is skipped exactly like
// a missing one. Files in a project chat are dropped for everyone, their owner
// included: the issue is shared, the chat is not (MUL-12129). It writes a 500 and returns ok=false when access cannot be
// resolved.
func (h *Handler) visibleAttachmentIDs(w http.ResponseWriter, r *http.Request, workspaceID pgtype.UUID, ids []pgtype.UUID) ([]pgtype.UUID, bool) {
	if len(ids) == 0 {
		return ids, true
	}
	hidden, ok := h.requestHiddenProjects(w, r, uuidToString(workspaceID))
	if !ok {
		return nil, false
	}
	inChat, err := h.Queries.ListProjectChatAttachmentIDsAmong(r.Context(), db.ListProjectChatAttachmentIDsAmongParams{AttachmentIds: ids, WorkspaceID: workspaceID})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to resolve chat access")
		return nil, false
	}
	drop := map[pgtype.UUID]bool{}
	for _, id := range inChat {
		drop[id] = true
	}
	if !hidden.Empty() {
		atts, err := h.Queries.ListAttachmentsByIDs(r.Context(), db.ListAttachmentsByIDsParams{AttachmentIds: ids, WorkspaceID: workspaceID})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to resolve project access")
			return nil, false
		}
		for _, att := range atts {
			inHidden, err := h.attachmentInHiddenProject(r.Context(), hidden, att)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "failed to resolve project access")
				return nil, false
			}
			drop[att.ID] = drop[att.ID] || inHidden
		}
	}
	out := ids[:0:0]
	for _, id := range ids {
		if !drop[id] {
			out = append(out, id)
		}
	}
	return out, true
}

// requireChatProjectVisible gates a chat session's project context
// (MUL-8472). The context is injected into the chat agent's runs, so both the
// caller and the agent's owner must see the project; otherwise it 404s like a
// missing project.
func (h *Handler) requireChatProjectVisible(w http.ResponseWriter, r *http.Request, workspaceID string, projectID, agentID pgtype.UUID) bool {
	if !projectID.Valid {
		return true
	}
	if !h.requireProjectVisible(w, r, workspaceID, projectID, http.StatusNotFound, "project not found") {
		return false
	}
	agent, err := h.Queries.GetAgent(r.Context(), agentID)
	if err != nil {
		writeError(w, http.StatusNotFound, "agent not found")
		return false
	}
	if !agent.OwnerID.Valid {
		return true
	}
	hidden, err := projectaccess.ForPrincipals(r.Context(), h.Queries, agent.WorkspaceID, agent.OwnerID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to resolve project access")
		return false
	}
	if !hidden.CanSeeProject(projectID) {
		writeError(w, http.StatusNotFound, "project not found")
		return false
	}
	return true
}

// chatRunProjectID is the chat session project whose context a claimed chat
// run may carry: none once the session's creator, the run's human or the
// agent's owner can no longer see it. The session keeps its project_id, so
// the context comes back if access does.
func (h *Handler) chatRunProjectID(ctx context.Context, cs db.ChatSession, task db.AgentTaskQueue, agentOwnerID pgtype.UUID) (pgtype.UUID, error) {
	if !cs.ProjectID.Valid {
		return cs.ProjectID, nil
	}
	principals := append(projectaccess.RunPrincipals(task, agentOwnerID), cs.CreatorID)
	hidden, err := projectaccess.ForPrincipals(ctx, h.Queries, cs.WorkspaceID, principals...)
	if err != nil {
		return pgtype.UUID{}, err
	}
	if !hidden.CanSeeProject(cs.ProjectID) {
		return pgtype.UUID{}, nil
	}
	return cs.ProjectID, nil
}

// hiddenProjectPredicate is the dynamic-SQL twin of the sqlc
// hidden_project_ids filter: rows outside any project pass unless the set
// holds projectaccess.NoProject.
func hiddenProjectPredicate(column, param string) string {
	return "(NOT (COALESCE(" + column + ", '" + noProjectSQL + "'::uuid) = ANY(" + param + "::uuid[])))"
}

const noProjectSQL = "00000000-0000-0000-0000-000000000000"

// filterVisibleIssues drops issues in hidden projects from an unpaginated list.
func filterVisibleIssues(hidden projectaccess.Hidden, issues []db.Issue) []db.Issue {
	if hidden.Empty() {
		return issues
	}
	out := issues[:0:0]
	for _, issue := range issues {
		if hidden.CanSeeProject(issue.ProjectID) {
			out = append(out, issue)
		}
	}
	return out
}
