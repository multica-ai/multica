package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/skillbundle"
)

// memberSkillCandidate pairs a server-authenticated human member sender with
// the raw markdown text they authored for this turn. Only direct chat member
// messages and member-authored issue comments qualify — never agent/system
// comments, wakeups, autopilots, or channel-ingested messages.
type memberSkillCandidate struct {
	senderID pgtype.UUID
	content  string
}

type ephemeralSkillRequest struct {
	skillID  pgtype.UUID
	rawID    string
	senderID pgtype.UUID
}

// extractEphemeralSkillRequests pulls active explicit skill links from
// human-authored texts, skipping any skill already bound to the agent and
// optionally filtering to a specific requested ID set (used by resolve).
func extractEphemeralSkillRequests(
	candidates []memberSkillCandidate,
	alreadyBound map[string]bool,
	filterIDs map[string]bool,
) []ephemeralSkillRequest {
	if len(candidates) == 0 {
		return nil
	}
	type pairKey struct {
		skillID  string
		senderID [16]byte
	}
	seenPair := make(map[pairKey]bool)
	var out []ephemeralSkillRequest
	for _, c := range candidates {
		if !c.senderID.Valid || c.content == "" {
			continue
		}
		refs := util.ExtractActiveSkillRefs(c.content)
		for _, ref := range refs {
			if alreadyBound[ref.ID] {
				continue
			}
			if filterIDs != nil && !filterIDs[ref.ID] {
				continue
			}
			skillUUID, err := util.ParseUUID(ref.ID)
			if err != nil {
				continue
			}
			key := pairKey{skillID: ref.ID, senderID: c.senderID.Bytes}
			if seenPair[key] {
				continue
			}
			seenPair[key] = true
			out = append(out, ephemeralSkillRequest{
				skillID:  skillUUID,
				rawID:    ref.ID,
				senderID: c.senderID,
			})
		}
	}
	return out
}

// resolveAuthorizedEphemeralSkills loads workspace skills explicitly requested
// by human members for this run and filters them through the sender's exact
// skill-visibility check (skill_access.go). Guests, non-members, cross-workspace
// IDs, and restricted skills the sender cannot view are silently skipped.
func (h *Handler) resolveAuthorizedEphemeralSkills(
	ctx context.Context,
	workspaceID pgtype.UUID,
	candidates []memberSkillCandidate,
	alreadyBound map[string]bool,
	filterIDs map[string]bool,
) ([]db.Skill, error) {
	reqs := extractEphemeralSkillRequests(candidates, alreadyBound, filterIDs)
	if len(reqs) == 0 {
		return nil, nil
	}

	type senderAuth struct {
		allowed bool
		admin   bool
	}
	senderCache := make(map[[16]byte]senderAuth)
	checkSender := func(senderID pgtype.UUID) (senderAuth, error) {
		if cached, ok := senderCache[senderID.Bytes]; ok {
			return cached, nil
		}
		member, err := h.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{
			UserID:      senderID,
			WorkspaceID: workspaceID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			auth := senderAuth{allowed: false}
			senderCache[senderID.Bytes] = auth
			return auth, nil
		}
		if err != nil {
			return senderAuth{}, fmt.Errorf("lookup ephemeral skill sender: %w", err)
		}
		if projectaccess.IsGuestRole(member.Role) {
			auth := senderAuth{allowed: false}
			senderCache[senderID.Bytes] = auth
			return auth, nil
		}
		auth := senderAuth{
			allowed: true,
			admin:   roleAllowed(member.Role, "owner", "admin"),
		}
		senderCache[senderID.Bytes] = auth
		return auth, nil
	}

	skillCache := make(map[string]*db.Skill)
	authorizedIDs := make(map[string]bool)
	var authorized []db.Skill

	for _, req := range reqs {
		if authorizedIDs[req.rawID] {
			continue
		}
		auth, err := checkSender(req.senderID)
		if err != nil {
			return nil, err
		}
		if !auth.allowed {
			continue
		}
		sk, cached := skillCache[req.rawID]
		if !cached {
			row, err := h.Queries.GetSkillInWorkspace(ctx, db.GetSkillInWorkspaceParams{
				ID:          req.skillID,
				WorkspaceID: workspaceID,
			})
			if errors.Is(err, pgx.ErrNoRows) {
				skillCache[req.rawID] = nil
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("load ephemeral skill %s: %w", req.rawID, err)
			}
			sk = &row
			skillCache[req.rawID] = sk
		}
		if sk == nil {
			continue
		}
		if !memberCanViewSkill(skillAccessOf(*sk), req.senderID, auth.admin) {
			continue
		}
		authorizedIDs[req.rawID] = true
		authorized = append(authorized, *sk)
	}
	return authorized, nil
}

// attachClaimEphemeralSkills augments a claimed task's agent skill list with
// workspace skills explicitly selected via $skill by an authenticated human
// member, even when the skill is not permanently enabled on the target agent.
// Mounted ephemerally for this run only; never persisted to agent_skills.
func (h *Handler) attachClaimEphemeralSkills(
	ctx context.Context,
	task *db.AgentTaskQueue,
	workspaceID pgtype.UUID,
	resp *AgentTaskResponse,
	candidates []memberSkillCandidate,
	useSkillRefs bool,
) (int, error) {
	if resp == nil || resp.Agent == nil || len(candidates) == 0 {
		return 0, nil
	}
	alreadyBound := make(map[string]bool)
	if useSkillRefs {
		for _, ref := range resp.Agent.SkillRefs {
			if ref.Source == skillbundle.SourceWorkspace {
				alreadyBound[ref.ID] = true
			}
		}
	} else {
		for _, sk := range resp.Agent.Skills {
			if sk.Source == "" || sk.Source == skillbundle.SourceWorkspace {
				alreadyBound[sk.ID] = true
			}
		}
	}

	authorized, err := h.resolveAuthorizedEphemeralSkills(ctx, workspaceID, candidates, alreadyBound, nil)
	if err != nil {
		return 0, err
	}
	if len(authorized) == 0 {
		return 0, nil
	}
	bundles, refs, err := h.TaskService.BuildWorkspaceSkillBundles(ctx, authorized)
	if err != nil {
		return 0, err
	}
	if useSkillRefs {
		resp.Agent.SkillRefs = append(resp.Agent.SkillRefs, refs...)
		return len(refs), nil
	}
	resp.Agent.Skills = append(resp.Agent.Skills, bundles...)
	return len(bundles), nil
}

// loadTaskEphemeralSkillCandidates reconstructs the server-authenticated human
// member inputs for an already-dispatched task during /skill-bundles/resolve.
func (h *Handler) loadTaskEphemeralSkillCandidates(
	ctx context.Context,
	task db.AgentTaskQueue,
	workspaceID pgtype.UUID,
) ([]memberSkillCandidate, error) {
	if taskToResponse(task, uuidToString(workspaceID)).WakeupID != "" || task.AutopilotRunID.Valid {
		return nil, nil
	}

	// Direct chat turn: only member-sent, non-channel-ingested messages qualify.
	if task.ChatSessionID.Valid && !task.IssueID.Valid {
		cs, err := h.Queries.GetChatSession(ctx, task.ChatSessionID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("load chat session for ephemeral skills: %w", err)
		}
		if cs.WorkspaceID != workspaceID || !cs.CreatorID.Valid {
			return nil, nil
		}
		var unanswered []db.ChatMessage
		if task.ChatInputTaskID.Valid {
			unanswered, err = h.Queries.ListChatInputMessages(ctx, task.ChatInputTaskID)
		} else {
			var msgs []db.ChatMessage
			msgs, err = h.Queries.ListChatMessagesForLegacyTask(ctx, cs.ID)
			if err == nil {
				unanswered = trailingUserMessages(msgs)
			}
		}
		if err != nil {
			return nil, fmt.Errorf("load chat messages for ephemeral skills: %w", err)
		}
		msg := memberChatSkillMessage(task.Context, unanswered)
		if msg == nil || *msg == "" {
			return nil, nil
		}
		return []memberSkillCandidate{{senderID: cs.CreatorID, content: *msg}}, nil
	}

	// Issue comment turn: only member-authored trigger / coalesced comments qualify.
	if task.IssueID.Valid && !task.ChatSessionID.Valid && task.TriggerCommentID.Valid {
		planned := append([]pgtype.UUID{}, task.CoalescedCommentIds...)
		planned = append(planned, task.TriggerCommentID)
		loaded, err := h.buildCoalescedCommentData(ctx, workspaceID, planned)
		if err != nil {
			return nil, fmt.Errorf("load issue comments for ephemeral skills: %w", err)
		}
		candidates := make([]memberSkillCandidate, 0, len(loaded))
		for _, c := range loaded {
			if c.AuthorType == "member" && c.Content != "" && c.source.AuthorID.Valid {
				candidates = append(candidates, memberSkillCandidate{
					senderID: c.source.AuthorID,
					content:  c.Content,
				})
			}
		}
		return candidates, nil
	}

	return nil, nil
}

// resolveTaskEphemeralSkillBundles resolves any missing workspace skill refs in
// ResolveTaskSkillBundles that were ephemerally authorized for this task's
// human-authored explicit skill selections.
func (h *Handler) resolveTaskEphemeralSkillBundles(
	ctx context.Context,
	task db.AgentTaskQueue,
	workspaceID pgtype.UUID,
	missingIDs map[string]bool,
) (map[string]service.AgentSkillData, error) {
	if len(missingIDs) == 0 {
		return nil, nil
	}
	candidates, err := h.loadTaskEphemeralSkillCandidates(ctx, task, workspaceID)
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	authorized, err := h.resolveAuthorizedEphemeralSkills(ctx, workspaceID, candidates, nil, missingIDs)
	if err != nil {
		return nil, err
	}
	if len(authorized) == 0 {
		return nil, nil
	}
	bundles, _, err := h.TaskService.BuildWorkspaceSkillBundles(ctx, authorized)
	if err != nil {
		return nil, err
	}
	out := make(map[string]service.AgentSkillData, len(bundles))
	for _, b := range bundles {
		out[service.AgentSkillBundleKey(b.Source, b.ID)] = b
	}
	slog.Debug("resolve skill bundles: authorized ephemeral skills for task",
		"task_id", uuidToString(task.ID),
		"count", len(out),
	)
	return out, nil
}
