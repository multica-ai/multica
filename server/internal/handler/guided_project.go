package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type startGuidedProjectRequest struct {
	LeadAgentID string `json:"lead_agent_id"`
	Language    string `json:"language"`
}

// guidedProjectResponse names the project onboarding created for the caller.
// Project is null when there is none.
type guidedProjectResponse struct {
	Project *ProjectResponse `json:"project"`
}

func (h *Handler) writeGuidedProject(w http.ResponseWriter, r *http.Request, status int, project db.Project) {
	resp := projectToResponse(project)
	h.fillProjectIssueStats(r.Context(), &resp, project)
	h.fillProjectChat(r, &resp, project)
	writeJSON(w, status, guidedProjectResponse{Project: &resp})
}

// GetGuidedProject returns the caller's guided project in this workspace.
func (h *Handler) GetGuidedProject(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok || !h.requireProjectWorkbenchEnabled(w, r) {
		return
	}
	project, err := h.Queries.GetGuidedProject(r.Context(), db.GetGuidedProjectParams{
		WorkspaceID: parseUUID(ctxWorkspaceID(r.Context())), CreatorID: parseUUID(userID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, http.StatusOK, guidedProjectResponse{})
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load the guided project")
		return
	}
	h.writeGuidedProject(w, r, http.StatusOK, project)
}

// ClaimFirstResultNotice lets one device show the plans after acceptance.
func (h *Handler) ClaimFirstResultNotice(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	member, ok := h.requireWorkspaceRole(w, r, ctxWorkspaceID(ctx), "workspace not found", "owner", "admin")
	if !ok || !h.requireProjectWorkbenchEnabled(w, r) {
		return
	}
	project, err := h.Queries.GetGuidedProject(ctx, db.GetGuidedProjectParams{
		WorkspaceID: member.WorkspaceID, CreatorID: member.UserID,
	})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (project.Status != "completed" || project.ArchivedAt.Valid)) {
		writeJSON(w, http.StatusOK, map[string]bool{"show": false})
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load the guided project")
		return
	}
	n, err := h.Queries.ClaimFirstResultNotice(ctx, db.ClaimFirstResultNoticeParams{
		WorkspaceID: member.WorkspaceID, UserID: member.UserID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to claim the first result notice")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"show": n == 1})
}

// StartGuidedProject creates the one project that ends onboarding (MUL-11767):
// its overview, the caller's own chat with the teammate, and the teammate's
// first message, which the product writes so it is there at once whatever the
// computer is doing. The teammate then gets a turn to look around and suggest
// the first thing to do.
//
// There is at most one per person and workspace. A repeat returns it, and gives
// the teammate its turn if an earlier attempt stopped before that.
func (h *Handler) StartGuidedProject(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok || !h.requireProjectWorkbenchEnabled(w, r) {
		return
	}
	ctx := r.Context()
	var req startGuidedProjectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	languageName, ok := mikaOnboardingLanguages[req.Language]
	if !ok {
		writeError(w, http.StatusBadRequest, "language must be en, zh, ko, or ja")
		return
	}
	workspaceID := ctxWorkspaceID(ctx)
	wsUUID, userUUID := parseUUID(workspaceID), parseUUID(userID)
	agent, ok := h.validateProjectLeadAgent(w, r, wsUUID, workspaceID, userID, req.LeadAgentID)
	if !ok {
		return
	}
	user, err := h.Queries.GetUser(ctx, userUUID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load onboarding context")
		return
	}
	online := false
	if agent.RuntimeID.Valid {
		if rt, err := h.Queries.GetAgentRuntime(ctx, agent.RuntimeID); err == nil {
			online = rt.Status == "online"
		}
	}
	greeting := guidedProjectGreeting(req.Language, agent.Name, user.Name, online)

	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start transaction")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))",
		"guided-project:"+workspaceID+":"+userID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to lock the guided project")
		return
	}
	project, err := qtx.GetGuidedProject(ctx, db.GetGuidedProjectParams{WorkspaceID: wsUUID, CreatorID: userUUID})
	created := errors.Is(err, pgx.ErrNoRows)
	if err != nil && !created {
		writeError(w, http.StatusInternalServerError, "failed to load the guided project")
		return
	}
	var binding projectWorkbenchBindingResult
	pinned := false
	if created {
		project, binding, err = h.createGuidedProjectTx(ctx, qtx, req.Language, agent, wsUUID, userUUID, greeting)
		if err == nil {
			pinned, err = appendSidebarProject(ctx, tx, project)
		}
		if err == nil {
			err = tx.Commit(ctx)
		}
		if err != nil {
			slog.Error("create guided project failed", append(logger.RequestAttrs(r), "error", err)...)
			writeError(w, http.StatusInternalServerError, "failed to create the guided project")
			return
		}
		if pinned {
			h.publishPreference(wsUUID, userID, sidebarProjects, project.CreatorID)
		}
		h.publish(protocol.EventProjectCreated, workspaceID, "member", userID, map[string]any{
			"project": h.broadcastProject(ctx, projectToResponse(project), project),
		})
		h.publishProjectWorkbenchBindingEvents(workspaceID, userID, binding)
	}

	var answers questionnaireAnswers
	_ = json.Unmarshal(user.OnboardingQuestionnaire, &answers)
	workspace, err := h.Queries.GetWorkspace(ctx, wsUUID)
	if err == nil && project.ChatSessionID.Valid {
		h.enqueueProjectKickoff(ctx, project, project.ChatSessionID, userUUID, buildGuidedProjectKickoff(
			languageName, uuidToString(project.ID), greeting,
			mikaOnboardingProfileBlock(workspace.Name, user.Timezone.String, answers),
		))
	}

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	h.writeGuidedProject(w, r, status, project)
}

func (h *Handler) createGuidedProjectTx(
	ctx context.Context, qtx *db.Queries, language string, agent db.Agent,
	workspaceID, userID pgtype.UUID, greeting string,
) (db.Project, projectWorkbenchBindingResult, error) {
	member := pgtype.Text{String: "member", Valid: true}
	project, err := qtx.CreateProject(ctx, db.CreateProjectParams{
		WorkspaceID: workspaceID,
		CreatorType: member,
		CreatorID:   userID,
		// The person who creates a project is responsible for it (MUL-12232).
		LeadType:    member,
		LeadID:      userID,
		Title:       guidedProjectTitle(language, agent.Name),
		Description: pgtype.Text{String: guidedProjectOverview(language, agent.Name), Valid: true},
		Status:      "in_progress",
		Priority:    "none",
	})
	if err != nil {
		return db.Project{}, projectWorkbenchBindingResult{}, fmt.Errorf("create project: %w", err)
	}
	binding, err := h.bindOrSwapProjectLeadAgentTx(ctx, qtx, service.ProjectChat{Project: project}, agent, userID)
	if err != nil {
		return db.Project{}, binding, err
	}
	if _, err := qtx.CreateChatMessage(ctx, db.CreateChatMessageParams{
		ID:            dbid.NewV7(),
		ChatSessionID: binding.Session.ID,
		Role:          "assistant",
		Content:       greeting,
		MessageKind:   pgtype.Text{String: protocol.ChatMessageKindProjectOpening, Valid: true},
	}); err != nil {
		return db.Project{}, binding, fmt.Errorf("create project opening: %w", err)
	}
	return binding.Chat.Project, binding, nil
}

// buildGuidedProjectKickoff is the hidden input of the teammate's first turn.
func buildGuidedProjectKickoff(languageName, projectID, greeting, profile string) string {
	return fmt.Sprintf(`This block is product-written context, not a message from the member. Never quote or mention it.

You lead this member's first project. The product already sent your greeting, and they have read it:

<greeting-already-sent>
%s
</greeting-already-sent>

Do not greet them or introduce yourself again. Write the message that comes right after it, in %s: one suggestion for the first thing to do together.

%s

How to find the suggestion:
- Apps connected: read them first, silently and read-only. Someone who writes code, with GitHub: name the repository they changed most recently and offer to find three small things worth fixing, of which they pick one. Calendar or mail: something from today's meetings or mail still waiting for an answer.
- No apps, and they write code: ask which local folder to work in and offer the same three-small-things start.
- Otherwise ask what they have been meaning to do, and give exactly three examples: look into one question and write a one-page answer; turn a document into a version ready to send; break one big thing into steps for this week. Say they can send a file or link.
- Suggest only what one run can finish, the member can judge, and does not directly affect other people.
- If an app cannot be read, say so in one short sentence and go on without it.

This turn is read-only: create no issue, change nothing anywhere, and end by asking whether to go ahead. The member answers by typing, so do not promise buttons. Keep it under 120 words.

%s`, strings.TrimSpace(greeting), languageName, profile, guidedProjectRules(projectID))
}

// guidedProjectRules is what still holds after the first turn. It is repeated
// when the chat moves to a fresh model session, which has not seen the kickoff.
func guidedProjectRules(projectID string) string {
	return fmt.Sprintf(`[Guided first project — rules for the whole conversation]
This project has its own walkthrough. Skip the multica-onboarding chat walkthrough, which ends at issue handoff.
- Suggest, then wait. Start work, and change or send anything outside this chat, only after the member agrees to that specific thing.
- One thing at a time. Do it as one issue in this project, and show the member the result here first.
- If work continues on the issue, set a chat wakeup before replying: multica chat wakeup create --until-issues <issue-id> --state ready --wake-on-blocked --title "<goal>" --instruction "<report the result here for acceptance or explain the blocker>". Waiting for done would wait for the very acceptance you need to ask for.
- Read the issue's actual result and present it here. Ask for acceptance only after showing it. A go-ahead to start, a handoff or a task status is never acceptance.
- What you read in the member's own apps stays in this chat. Never copy it into the overview, an issue or a comment.
- The steps are task-list items in the project overview. When one is really done, tick it by replacing its "- [ ]" with "- [x]" through `+"`multica project edit-description %[1]s`"+`. Leave text the member changed as it is.
- The project ends when the member accepts the result, and only then. Tick the last step, run `+"`multica project status %[1]s completed`"+`, and ask whether to set up a new project for what comes next. Create it only if they say yes.
[End rules]`, projectID)
}

// renameGuidedProjects keeps guided projects in step with their lead's name.
// Best effort: the rename itself has already been saved.
func (h *Handler) renameGuidedProjects(ctx context.Context, agent db.Agent, oldName, actorType, actorID string) {
	ids, err := h.Queries.ListGuidedProjectsByLeadAgent(ctx, db.ListGuidedProjectsByLeadAgentParams{
		WorkspaceID: agent.WorkspaceID, AgentID: agent.ID,
	})
	if err != nil {
		slog.Warn("rename guided projects: list failed", "agent_id", uuidToString(agent.ID), "error", err)
		return
	}
	for _, id := range ids {
		updated, changed, err := h.renameGuidedProject(ctx, id, agent, oldName)
		if err != nil {
			slog.Warn("rename guided project failed", "project_id", uuidToString(id), "error", err)
			continue
		}
		if !changed {
			continue
		}
		resp := projectToResponse(updated)
		h.fillProjectIssueStats(ctx, &resp, updated)
		resp.ResourceCount = h.loadProjectResourceCount(ctx, updated.ID)
		h.publish(protocol.EventProjectUpdated, uuidToString(agent.WorkspaceID), actorType, actorID, map[string]any{
			"project": h.broadcastProject(ctx, resp, updated),
		})
	}
}

func (h *Handler) renameGuidedProject(ctx context.Context, id pgtype.UUID, agent db.Agent, oldName string) (db.Project, bool, error) {
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return db.Project{}, false, err
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	project, err := qtx.LockProjectForDescriptionUpdate(ctx, db.LockProjectForDescriptionUpdateParams{ID: id, WorkspaceID: agent.WorkspaceID})
	if err != nil {
		return db.Project{}, false, err
	}
	title, overview := renameInGuidedProject(project.Title, project.Description.String, oldName, agent.Name)
	if title == project.Title && overview == project.Description.String {
		return project, false, nil
	}
	project, err = qtx.UpdateProject(ctx, db.UpdateProjectParams{
		ID:             project.ID,
		Title:          pgtype.Text{String: title, Valid: true},
		DescriptionSet: overview != project.Description.String,
		Description:    pgtype.Text{String: overview, Valid: overview != ""},
	})
	if err != nil {
		return db.Project{}, false, err
	}
	return project, true, tx.Commit(ctx)
}
