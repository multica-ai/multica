package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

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
// messages and delivered member-authored issue comments qualify — never
// agent/system comments, wakeups, autopilots, or channel-ingested messages.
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

// taskRunSkillViewer builds the run-scoped skillViewer for an agent task using
// the exact same RunPrincipals rule as agentRunSkillViewer in skill_access.go,
// without marking unbound ephemeral skills as bound. Every principal the run
// acts for (agent owner, task originator, etc.) must be a non-guest workspace
// member who can view a restricted skill before it may be mounted ephemerally.
func taskRunSkillViewer(
	ctx context.Context, q *db.Queries,
	workspaceID pgtype.UUID,
	task db.AgentTaskQueue,
	agentOwnerID pgtype.UUID,
) (skillViewer, error) {
	v := skillViewer{agentRun: true, bound: map[[16]byte]bool{}}
	var principals []skillPrincipal
	for _, p := range projectaccess.RunPrincipals(task, agentOwnerID) {
		if !p.Valid || slices.ContainsFunc(principals, func(x skillPrincipal) bool { return x.userID == p }) {
			continue
		}
		m, err := q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{
			UserID:      p,
			WorkspaceID: workspaceID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			// A missing principal fails closed for restricted skills (empty principals).
			return v, nil
		}
		if err != nil {
			return skillViewer{}, fmt.Errorf("lookup run principal for ephemeral skill: %w", err)
		}
		if projectaccess.IsGuestRole(m.Role) {
			return v, nil
		}
		principals = append(principals, skillPrincipal{
			userID: p,
			admin:  roleAllowed(m.Role, "owner", "admin"),
		})
	}
	v.principals = principals
	return v, nil
}

// resolveAuthorizedEphemeralSkills loads workspace skills explicitly requested
// by human members for this run and authorizes each one against BOTH:
//  1. the human sender's own visibility permission (memberCanViewSkill), AND
//  2. the run's full principal set (taskRunSkillViewer / RunPrincipals), so a
//     restricted skill can never be mounted into a run whose agent owner or
//     originator is not allowed to see it.
//
// Guests, non-members, cross-workspace IDs, and unauthorized restricted skills
// are silently skipped (fail-closed).
func (h *Handler) resolveAuthorizedEphemeralSkills(
	ctx context.Context,
	workspaceID pgtype.UUID,
	task db.AgentTaskQueue,
	agentOwnerID pgtype.UUID,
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

	var runViewerLoaded bool
	var runViewer skillViewer
	ensureRunViewer := func() (skillViewer, error) {
		if runViewerLoaded {
			return runViewer, nil
		}
		v, err := taskRunSkillViewer(ctx, h.Queries, workspaceID, task, agentOwnerID)
		if err != nil {
			return skillViewer{}, err
		}
		runViewer = v
		runViewerLoaded = true
		return runViewer, nil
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
		access := skillAccessOf(*sk)
		if !memberCanViewSkill(access, req.senderID, auth.admin) {
			continue
		}
		if access.restricted() {
			rv, err := ensureRunViewer()
			if err != nil {
				return nil, err
			}
			if !rv.canViewSkill(access) {
				continue
			}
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
	agentOwnerID pgtype.UUID,
	resp *AgentTaskResponse,
	candidates []memberSkillCandidate,
	useSkillRefs bool,
) (int, error) {
	if resp == nil || resp.Agent == nil || len(candidates) == 0 {
		return 0, nil
	}
	alreadyBound := claimedWorkspaceSkills(resp.Agent, useSkillRefs)

	authorized, err := h.resolveAuthorizedEphemeralSkills(ctx, workspaceID, *task, agentOwnerID, candidates, alreadyBound, nil)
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
	// Mark them so the daemon keeps them out of the resident skill list in the
	// cached runtime brief; they are appended after the resident skills so the
	// resident on-disk slugs never shift.
	if useSkillRefs {
		for i := range refs {
			refs[i].Ephemeral = true
		}
		resp.Agent.SkillRefs = append(resp.Agent.SkillRefs, refs...)
		return len(refs), nil
	}
	for i := range bundles {
		bundles[i].Ephemeral = true
	}
	resp.Agent.Skills = append(resp.Agent.Skills, bundles...)
	return len(bundles), nil
}

// loadTaskEphemeralSkillCandidates reconstructs the server-authenticated human
// member inputs actually delivered for an already-dispatched task during
// /skill-bundles/resolve.
//
// For issue comments, ONLY task.DeliveredCommentIds (persisted by
// FinalizeTaskClaim) are considered — never undelivered CoalescedCommentIds —
// and comments edited after task.DispatchedAt are ignored so post-claim edits
// cannot expand resolve authorization beyond what was delivered at claim time.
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
		if cs.IsProjectChannel || cs.WorkspaceID != workspaceID || !cs.CreatorID.Valid {
			return nil, nil
		}
		var unanswered []db.ChatMessage
		if task.ChatInputTaskID.Valid {
			unanswered, err = h.Queries.ListChatInputMessages(ctx, task.ChatInputTaskID)
		} else {
			var msgs []db.ChatMessage
			msgs, err = h.Queries.ListChatMessagesForLegacyTask(ctx, cs.ID)
			if err == nil {
				if task.DispatchedAt.Valid {
					filtered := make([]db.ChatMessage, 0, len(msgs))
					for _, m := range msgs {
						if m.CreatedAt.Valid && m.CreatedAt.Time.After(task.DispatchedAt.Time) {
							continue
						}
						filtered = append(filtered, m)
					}
					msgs = filtered
				}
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

	// Issue comment turn: strictly bounded to the comments actually delivered in
	// this claim (task.DeliveredCommentIds), excluding post-claim edits.
	if task.IssueID.Valid && !task.ChatSessionID.Valid && task.TriggerCommentID.Valid {
		if len(task.DeliveredCommentIds) == 0 {
			return nil, nil
		}
		loaded, err := h.buildCoalescedCommentData(ctx, workspaceID, task.DeliveredCommentIds)
		if err != nil {
			return nil, fmt.Errorf("load delivered comments for ephemeral skills: %w", err)
		}
		candidates := make([]memberSkillCandidate, 0, len(loaded))
		for _, c := range loaded {
			if c.AuthorType != "member" || c.Content == "" || !c.source.AuthorID.Valid {
				continue
			}
			// Reject comments edited after this claim was dispatched so a
			// post-claim edit cannot expand resolve authorization.
			if task.DispatchedAt.Valid && c.source.UpdatedAt.Valid && c.source.UpdatedAt.Time.After(task.DispatchedAt.Time) {
				continue
			}
			candidates = append(candidates, memberSkillCandidate{
				senderID: c.source.AuthorID,
				content:  c.Content,
			})
		}
		return candidates, nil
	}

	return nil, nil
}

// resolveTaskEphemeralSkillBundles resolves any missing workspace skill refs in
// ResolveTaskSkillBundles that were ephemerally authorized for this task's
// delivered human-authored explicit skill selections.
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
	agent, err := h.Queries.GetAgent(ctx, task.AgentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load agent for ephemeral skill resolve: %w", err)
	}
	authorized, err := h.resolveAuthorizedEphemeralSkills(ctx, workspaceID, task, agent.OwnerID, candidates, nil, missingIDs)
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

func claimedWorkspaceSkills(agent *TaskAgentData, useSkillRefs bool) map[string]bool {
	alreadyBound := make(map[string]bool)
	if useSkillRefs {
		for _, ref := range agent.SkillRefs {
			if ref.Source == skillbundle.SourceWorkspace {
				alreadyBound[ref.ID] = true
			}
		}
	} else {
		for _, sk := range agent.Skills {
			if sk.Source == "" || sk.Source == skillbundle.SourceWorkspace {
				alreadyBound[sk.ID] = true
			}
		}
	}
	return alreadyBound
}
