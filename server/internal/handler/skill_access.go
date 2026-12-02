package handler

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Skill visibility (MUL-6205). A skill is viewable by the whole workspace or
// only by specific members; its creator and workspace owners/admins always
// see it. Visibility governs reading a skill through the API. It never
// changes what an agent bound to the skill loads when it runs, and editing
// stays with canManageSkill.
//
// Limiting a skill to specific members is the paid feature
// skill_access_members: creating a skill that way, switching a skill to it
// and adding someone to the list are additions; removing people, switching
// back to the workspace and re-saving the same list are not.

const (
	skillVisibilityWorkspace = "workspace"
	skillVisibilityMembers   = "members"

	maxSkillVisibleTo = 1000

	skillAccessOpCreate     = "create"
	skillAccessOpRestrict   = "restrict"
	skillAccessOpAddMembers = "add_members"

	skillAccessDeniedCode = "skill_access_denied"
)

// SkillMemberAccessConfigKey is the client config key that tells clients
// whether this deployment offers limiting a skill to specific members
// (skillAccessReleased). It is derived, not a flag of its own.
const SkillMemberAccessConfigKey = "skill_member_access"

// skillAccessReleased reports whether this deployment offers limiting skills
// to specific members, on the same terms as guestsReleased: always without a
// Cloud URL, and with one once workspace subscriptions are on and the plan
// client is available.
func (h *Handler) skillAccessReleased(ctx context.Context) bool {
	if strings.TrimSpace(h.cfg.CloudURL) == "" {
		return true
	}
	if h.Features == nil {
		return false
	}
	return featureflags.BillingWorkspaceSubscriptionsEnabled(ctx, h.FeatureFlags)
}

func writeSkillAccessDisabled(w http.ResponseWriter) {
	writeFeatureDisabled(w, "skill_access_disabled", "skill access control is not enabled")
}

func writeSkillAccessDenied(w http.ResponseWriter) {
	writeJSON(w, http.StatusForbidden, map[string]string{
		"error": "you do not have access to this skill",
		"code":  skillAccessDeniedCode,
	})
}

// skillAccess is who may view one skill.
type skillAccess struct {
	ID         pgtype.UUID
	CreatedBy  pgtype.UUID
	Visibility string
	VisibleTo  []pgtype.UUID
}

func skillAccessOf(s db.Skill) skillAccess {
	return skillAccess{ID: s.ID, CreatedBy: s.CreatedBy, Visibility: s.Visibility, VisibleTo: s.VisibleTo}
}

func (a skillAccess) restricted() bool { return a.Visibility == skillVisibilityMembers }

// skillVisibleToStrings is the visible_to the API returns: sorted, without
// the creator, and [] rather than null.
func skillVisibleToStrings(createdBy pgtype.UUID, ids []pgtype.UUID) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if !id.Valid || (createdBy.Valid && id == createdBy) {
			continue
		}
		out = append(out, uuidToString(id))
	}
	sort.Strings(out)
	return out
}

// skillAccessAdds reports whether moving a skill's access from before to
// after adds to skill_access_members: after limits the skill to members and
// either before did not, or after names someone before did not. A create is
// the move from workspace visibility.
func skillAccessAdds(before, after skillAccess) bool {
	if !after.restricted() {
		return false
	}
	if !before.restricted() {
		return true
	}
	for _, id := range after.VisibleTo {
		if !slices.Contains(before.VisibleTo, id) {
			return true
		}
	}
	return false
}

func skillAccessOperation(before skillAccess) string {
	if before.restricted() {
		return skillAccessOpAddMembers
	}
	return skillAccessOpRestrict
}

// requireSkillAccessAddition admits a write that adds to
// skill_access_members: it must be released on this deployment
// (skillAccessReleased) and included in the workspace's plan.
func (h *Handler) requireSkillAccessAddition(w http.ResponseWriter, r *http.Request, workspaceID pgtype.UUID, operation string) (featureAdmission, bool) {
	if !h.skillAccessReleased(r.Context()) {
		writeSkillAccessDisabled(w)
		return featureAdmission{}, false
	}
	return h.requireFeatureAddition(w, r, workspaceID, entitlement.FeatureSkillAccessMembers, operation)
}

// admitNewSkillAccess admits creating a skill with access; workspace
// visibility needs nothing.
func (h *Handler) admitNewSkillAccess(w http.ResponseWriter, r *http.Request, workspaceID pgtype.UUID, access skillAccess) (featureAdmission, bool) {
	if !access.restricted() {
		return featureAdmission{}, true
	}
	return h.requireSkillAccessAddition(w, r, workspaceID, skillAccessOpCreate)
}

// parseSkillVisibility validates a requested visibility value.
func parseSkillVisibility(w http.ResponseWriter, v string) bool {
	if v == skillVisibilityWorkspace || v == skillVisibilityMembers {
		return true
	}
	writeError(w, http.StatusBadRequest, `visibility must be "workspace" or "members"`)
	return false
}

// parseSkillVisibleTo parses a requested visible_to list.
func parseSkillVisibleTo(w http.ResponseWriter, raw []string) ([]pgtype.UUID, bool) {
	if len(raw) > maxSkillVisibleTo {
		writeError(w, http.StatusBadRequest, "visible_to has too many members")
		return nil, false
	}
	ids := make([]pgtype.UUID, 0, len(raw))
	for _, value := range raw {
		id, err := util.ParseUUID(strings.TrimSpace(value))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid visible_to: "+value)
			return nil, false
		}
		ids = append(ids, id)
	}
	return ids, true
}

var errInvalidSkillVisibleTo = errors.New("every visible_to entry must be a member of this workspace (guests cannot be added)")

// normalizeSkillVisibleTo drops the creator (who always sees the skill) and
// duplicates, checks that everyone left is a non-guest member of the
// workspace, and sorts the list. The result is never nil.
func normalizeSkillVisibleTo(ctx context.Context, q *db.Queries, workspaceID, createdBy pgtype.UUID, ids []pgtype.UUID) ([]pgtype.UUID, error) {
	out := make([]pgtype.UUID, 0, len(ids))
	for _, id := range ids {
		if (createdBy.Valid && id == createdBy) || slices.Contains(out, id) {
			continue
		}
		out = append(out, id)
	}
	if len(out) == 0 {
		return out, nil
	}
	members, err := q.ListSkillAccessMemberIDs(ctx, db.ListSkillAccessMemberIDsParams{WorkspaceID: workspaceID, UserIds: out})
	if err != nil {
		return nil, err
	}
	if len(members) != len(out) {
		return nil, errInvalidSkillVisibleTo
	}
	sort.Slice(out, func(i, j int) bool { return uuidToString(out[i]) < uuidToString(out[j]) })
	return out, nil
}

// resolveNewSkillAccess turns a create or import request's optional
// visibility and visible_to into the new skill's access, writing a 400 for
// invalid input. Omitted means the whole workspace.
func (h *Handler) resolveNewSkillAccess(w http.ResponseWriter, r *http.Request, workspaceID, creatorID pgtype.UUID, visibility *string, visibleTo []string) (skillAccess, bool) {
	access := skillAccess{CreatedBy: creatorID, Visibility: skillVisibilityWorkspace, VisibleTo: []pgtype.UUID{}}
	if visibility == nil {
		if len(visibleTo) > 0 {
			writeError(w, http.StatusBadRequest, `visible_to requires visibility "members"`)
			return skillAccess{}, false
		}
		return access, true
	}
	if !parseSkillVisibility(w, *visibility) {
		return skillAccess{}, false
	}
	if *visibility == skillVisibilityWorkspace {
		return access, true
	}
	ids, ok := parseSkillVisibleTo(w, visibleTo)
	if !ok {
		return skillAccess{}, false
	}
	normalized, err := normalizeSkillVisibleTo(r.Context(), h.Queries, workspaceID, creatorID, ids)
	if err != nil {
		writeSkillVisibleToError(w, err)
		return skillAccess{}, false
	}
	access.Visibility = skillVisibilityMembers
	access.VisibleTo = normalized
	return access, true
}

func writeSkillVisibleToError(w http.ResponseWriter, err error) {
	if errors.Is(err, errInvalidSkillVisibleTo) {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, "failed to validate visible_to")
}

// skillViewer is who a request reads skills as.
type skillViewer struct {
	userID pgtype.UUID
	admin  bool

	// agentRun marks a task-token request. A run sees a restricted skill
	// bound to its agent, or one every person it acts for
	// (projectaccess.RunPrincipals) can see. principals is empty when those
	// people cannot be resolved or one of them is no longer a member.
	agentRun   bool
	bound      map[[16]byte]bool
	principals []skillPrincipal
}

type skillPrincipal struct {
	userID pgtype.UUID
	admin  bool
}

func memberCanViewSkill(s skillAccess, userID pgtype.UUID, admin bool) bool {
	if !s.restricted() || admin {
		return true
	}
	if !userID.Valid {
		return false
	}
	return s.CreatedBy == userID || slices.Contains(s.VisibleTo, userID)
}

// canViewSkill is the one view check for skills.
func (v skillViewer) canViewSkill(s skillAccess) bool {
	if !s.restricted() {
		return true
	}
	if !v.agentRun {
		return memberCanViewSkill(s, v.userID, v.admin)
	}
	if v.bound[s.ID.Bytes] {
		return true
	}
	if len(v.principals) == 0 {
		return false
	}
	for _, p := range v.principals {
		if !memberCanViewSkill(s, p.userID, p.admin) {
			return false
		}
	}
	return true
}

// skillViewerFor resolves who r reads workspaceID's skills as.
func (h *Handler) skillViewerFor(r *http.Request, workspaceID pgtype.UUID) (skillViewer, error) {
	ctx := r.Context()
	userID := requestUserID(r)
	actorType, actorID := h.resolveActor(r, userID, uuidToString(workspaceID))
	if actorType == "agent" {
		return h.agentRunSkillViewer(ctx, workspaceID, actorID, r.Header.Get("X-Task-ID"))
	}
	userUUID, err := util.ParseUUID(userID)
	if err != nil {
		return skillViewer{}, nil
	}
	if m, ok := ctxMember(ctx); ok && m.WorkspaceID == workspaceID && m.UserID == userUUID {
		return skillViewer{userID: userUUID, admin: roleAllowed(m.Role, "owner", "admin")}, nil
	}
	m, err := h.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{UserID: userUUID, WorkspaceID: workspaceID})
	if errors.Is(err, pgx.ErrNoRows) {
		return skillViewer{}, nil
	}
	if err != nil {
		return skillViewer{}, err
	}
	return skillViewer{userID: userUUID, admin: roleAllowed(m.Role, "owner", "admin")}, nil
}

func (h *Handler) agentRunSkillViewer(ctx context.Context, workspaceID pgtype.UUID, agentID, taskID string) (skillViewer, error) {
	v := skillViewer{agentRun: true, bound: map[[16]byte]bool{}}
	agentUUID, err := util.ParseUUID(agentID)
	if err != nil {
		return v, nil
	}
	bound, err := h.Queries.ListAgentSkillIDs(ctx, agentUUID)
	if err != nil {
		return skillViewer{}, err
	}
	for _, id := range bound {
		v.bound[id.Bytes] = true
	}
	taskUUID, err := util.ParseUUID(taskID)
	if err != nil {
		return v, nil
	}
	task, err := h.Queries.GetAgentTask(ctx, taskUUID)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, nil
	}
	if err != nil {
		return skillViewer{}, err
	}
	agent, err := h.Queries.GetAgent(ctx, agentUUID)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, nil
	}
	if err != nil {
		return skillViewer{}, err
	}
	var principals []skillPrincipal
	for _, p := range projectaccess.RunPrincipals(task, agent.OwnerID) {
		if !p.Valid || slices.ContainsFunc(principals, func(x skillPrincipal) bool { return x.userID == p }) {
			continue
		}
		m, err := h.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{UserID: p, WorkspaceID: workspaceID})
		if errors.Is(err, pgx.ErrNoRows) {
			return v, nil
		}
		if err != nil {
			return skillViewer{}, err
		}
		principals = append(principals, skillPrincipal{userID: p, admin: roleAllowed(m.Role, "owner", "admin")})
	}
	v.principals = principals
	return v, nil
}

// requireSkillVisible writes 403 skill_access_denied when r may not view
// skill. Workspace-visible skills need no lookup.
func (h *Handler) requireSkillVisible(w http.ResponseWriter, r *http.Request, skill db.Skill) bool {
	access := skillAccessOf(skill)
	if !access.restricted() {
		return true
	}
	viewer, err := h.skillViewerFor(r, skill.WorkspaceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to resolve skill access")
		return false
	}
	if !viewer.canViewSkill(access) {
		writeSkillAccessDenied(w)
		return false
	}
	return true
}

// publishSkillChanged announces a skill create or update. Clients refetch
// through the access-checked endpoints on any skill event, so a skill only
// specific members may view is announced to the workspace by id alone and
// its content never reaches members who cannot see it.
func (h *Handler) publishSkillChanged(eventType, workspaceID, actorType, actorID string, resp SkillWithFilesResponse) {
	if resp.Visibility == skillVisibilityMembers {
		h.publish(eventType, workspaceID, actorType, actorID, map[string]any{"skill_id": resp.ID})
		return
	}
	h.publish(eventType, workspaceID, actorType, actorID, map[string]any{"skill": resp})
}

// skillAccessOfSummary is skillAccess for a row read without the skill body.
func skillAccessOfSummary(id, createdBy pgtype.UUID, visibility string, visibleTo []pgtype.UUID) skillAccess {
	return skillAccess{ID: id, CreatedBy: createdBy, Visibility: visibility, VisibleTo: visibleTo}
}

// agentSkillSummaryFor is one of an agent's skills as viewer sees it. A
// skill viewer may not open keeps its name, so whoever manages the agent can
// still see and remove it, but not its description.
func agentSkillSummaryFor(viewer skillViewer, access skillAccess, name, description string, enabled bool) AgentSkillSummary {
	summary := AgentSkillSummary{
		ID:          uuidToString(access.ID),
		Name:        name,
		Description: description,
		Enabled:     enabled,
		membersOnly: access.restricted(),
	}
	if !viewer.canViewSkill(access) {
		summary.Description = ""
		summary.Restricted = true
	}
	return summary
}

// publicAgentSkills is an agent's skill list as a workspace-wide broadcast
// may carry it: every members-only skill shown as restricted.
func publicAgentSkills(skills []AgentSkillSummary) []AgentSkillSummary {
	out := make([]AgentSkillSummary, len(skills))
	for i, s := range skills {
		if s.membersOnly {
			s.Description = ""
			s.Restricted = true
		}
		out[i] = s
	}
	return out
}
