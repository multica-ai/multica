package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/squadpack"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// ── Export preview / request types ──────────────────────────────────────────

type SquadExportPreviewResponse struct {
	Squad   SquadExportSummaryResponse  `json:"squad"`
	Members []SquadExportMemberResponse `json:"members"`
	Skills  []SquadExportSkillResponse  `json:"skills"`
}

type SquadExportSummaryResponse struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	HandoffMode string `json:"handoff_mode"`
}

type SquadExportMemberResponse struct {
	Key        string   `json:"key"`         // "agent:<uuid>" or "member:<uuid>"
	MemberType string   `json:"member_type"` // "agent" | "member"
	MemberID   string   `json:"member_id"`
	Name       string   `json:"name"`
	Role       string   `json:"role"`
	IsLeader   bool     `json:"is_leader"`
	IsArchived bool     `json:"is_archived"`
	Accessible bool     `json:"accessible"`
	SkillIDs   []string `json:"skill_ids"`
}

type SquadExportSkillResponse struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Description     string   `json:"description"`
	OriginType      string   `json:"origin_type"` // "manual" | "github" | "skills_sh" | "clawhub" | "runtime_local"
	SourceURL       string   `json:"source_url"`
	UnsafeSourceURL bool     `json:"unsafe_source_url,omitempty"`
	UnsafeContent   bool     `json:"unsafe_content,omitempty"`
	UnsafeFiles     []string `json:"unsafe_files,omitempty"`
	AgentIDs        []string `json:"agent_ids"`
}

type squadExportRequest struct {
	IncludeMemberKeys []string `json:"include_member_keys,omitempty"`
	IncludeSkillIDs   []string `json:"include_skill_ids,omitempty"`
}

type unsafeExportURLError struct {
	skillName string
	err       error
}

func (e *unsafeExportURLError) Error() string {
	return fmt.Sprintf("skill %q has an external source URL that cannot be safely shared (%s); clean its source URL or exclude this skill before exporting", e.skillName, e.err.Error())
}

type unsafeExportFileError struct {
	skillName string
	filePath  string
	reason    string
}

func (e *unsafeExportFileError) Error() string {
	return fmt.Sprintf("skill %q file %q contains sensitive content (%s) and cannot be safely rewritten without corrupting the file; clean the file or exclude this skill before exporting", e.skillName, e.filePath, e.reason)
}

type loadedSquadExport struct {
	workspaceID          pgtype.UUID
	squad                db.Squad
	members              []loadedExportMember
	skillsByID           map[string]db.ListSkillSummariesByWorkspaceRow
	skillOriginByID      map[string]skillOriginInfo
	skillAgentsByID      map[string][]string
	orderedSkillIDs      []string
	restrictedSkills     map[string]struct{}
	memberEmailsByUserID map[string]string
	runtimeIDs           map[string]struct{}
	knownIDs             map[string]struct{}
	leaderAccessible     bool
}

type loadedExportMember struct {
	key        string
	memberType string
	memberID   string
	name       string
	role       string
	isLeader   bool
	isArchived bool
	accessible bool
	agent      *db.Agent
	skillIDs   []string
}

type skillOriginInfo struct {
	OriginType string
	SourceURL  string
}

func extractSkillOrigin(rawConfig []byte) skillOriginInfo {
	if len(rawConfig) == 0 {
		return skillOriginInfo{OriginType: "manual"}
	}
	var cfg struct {
		Origin struct {
			Type      string `json:"type"`
			SourceURL string `json:"source_url"`
		} `json:"origin"`
	}
	if err := json.Unmarshal(rawConfig, &cfg); err != nil || cfg.Origin.Type == "" {
		return skillOriginInfo{OriginType: "manual"}
	}
	return skillOriginInfo{
		OriginType: cfg.Origin.Type,
		SourceURL:  strings.TrimSpace(cfg.Origin.SourceURL),
	}
}

func isExternalSkillOrigin(info skillOriginInfo) bool {
	if info.SourceURL == "" {
		return false
	}
	switch info.OriginType {
	case "github", "skills_sh", "clawhub":
		return true
	default:
		return false
	}
}

func memberExportKey(memberType, memberID string) string {
	return memberType + ":" + memberID
}

// loadSquadExportData gathers the squad, its members (respecting per-agent
// visibility), and viewable enabled skills in batched queries (zero N+1).
func (h *Handler) loadSquadExportData(r *http.Request, member db.Member, squad db.Squad, wsUUID pgtype.UUID) (*loadedSquadExport, error) {
	ctx := r.Context()
	rawMembers, err := h.Queries.ListSquadMembers(ctx, squad.ID)
	if err != nil {
		return nil, fmt.Errorf("list squad members: %w", err)
	}

	allAgents, err := h.Queries.ListAllAgents(ctx, wsUUID)
	if err != nil {
		return nil, fmt.Errorf("list agents: %w", err)
	}
	agentByID := make(map[string]db.Agent, len(allAgents))
	for _, a := range allAgents {
		agentByID[uuidToString(a.ID)] = a
	}

	// Ensure any wired system agent (e.g., Mika) or leader not returned by
	// ListAllAgents is still resolved within the same workspace.
	var agentUUIDs []pgtype.UUID
	seenAgentIDs := map[string]struct{}{}
	ensureAgent := func(id pgtype.UUID) {
		sid := uuidToString(id)
		if _, ok := seenAgentIDs[sid]; ok {
			return
		}
		seenAgentIDs[sid] = struct{}{}
		if _, ok := agentByID[sid]; !ok {
			if a, err := h.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{
				ID:          id,
				WorkspaceID: wsUUID,
			}); err == nil {
				agentByID[sid] = a
			}
		}
		if _, ok := agentByID[sid]; ok {
			agentUUIDs = append(agentUUIDs, id)
		}
	}
	ensureAgent(squad.LeaderID)
	for _, m := range rawMembers {
		if m.MemberType == "agent" {
			ensureAgent(m.MemberID)
		}
	}

	targetsByAgent := make(map[string][]db.AgentInvocationTarget, len(agentUUIDs))
	if len(agentUUIDs) > 0 {
		targetRows, err := h.Queries.ListAgentInvocationTargetsByAgentIDs(ctx, agentUUIDs)
		if err != nil {
			return nil, fmt.Errorf("list agent invocation targets: %w", err)
		}
		for _, t := range targetRows {
			aid := uuidToString(t.AgentID)
			targetsByAgent[aid] = append(targetsByAgent[aid], t)
		}
	}

	wsMembers, err := h.Queries.ListMembersWithUser(ctx, wsUUID)
	if err != nil {
		return nil, fmt.Errorf("list workspace members: %w", err)
	}
	wsRuntimeIDs, err := h.Queries.ListAgentRuntimeIDsByWorkspace(ctx, wsUUID)
	if err != nil {
		return nil, fmt.Errorf("list workspace runtimes: %w", err)
	}
	userNameByID := make(map[string]string, len(wsMembers))
	memberEmailsByUserID := make(map[string]string, len(wsMembers))
	runtimeIDs := make(map[string]struct{}, len(wsRuntimeIDs))
	knownIDs := map[string]struct{}{
		strings.ToLower(uuidToString(wsUUID)):   {},
		strings.ToLower(uuidToString(squad.ID)): {},
	}
	for _, rid := range wsRuntimeIDs {
		rs := strings.ToLower(uuidToString(rid))
		if rs != "" {
			runtimeIDs[rs] = struct{}{}
			knownIDs[rs] = struct{}{}
		}
	}
	for aid, ag := range agentByID {
		knownIDs[strings.ToLower(aid)] = struct{}{}
		if ag.RuntimeID.Valid {
			rs := strings.ToLower(uuidToString(ag.RuntimeID))
			if rs != "" {
				runtimeIDs[rs] = struct{}{}
				knownIDs[rs] = struct{}{}
			}
		}
	}
	for _, wm := range wsMembers {
		uid := uuidToString(wm.UserID)
		userNameByID[uid] = wm.UserName
		if email := strings.TrimSpace(wm.UserEmail); email != "" {
			memberEmailsByUserID[uid] = email
		}
		knownIDs[strings.ToLower(uid)] = struct{}{}
		knownIDs[strings.ToLower(uuidToString(wm.ID))] = struct{}{}
	}

	viewer, err := h.skillViewerFor(r, wsUUID)
	if err != nil {
		return nil, fmt.Errorf("resolve skill viewer: %w", err)
	}
	allSkills, err := h.Queries.ListSkillSummariesByWorkspace(ctx, wsUUID)
	if err != nil {
		return nil, fmt.Errorf("list skills: %w", err)
	}
	skillsByID := make(map[string]db.ListSkillSummariesByWorkspaceRow, len(allSkills))
	restrictedSkills := make(map[string]struct{})
	for _, s := range allSkills {
		sid := uuidToString(s.ID)
		knownIDs[strings.ToLower(sid)] = struct{}{}
		if viewer.canViewSkill(skillAccessOfSummary(s.ID, s.CreatedBy, s.Visibility, s.VisibleTo)) {
			skillsByID[sid] = s
		} else {
			restrictedSkills[sid] = struct{}{}
		}
	}

	agentSkillRows, err := h.Queries.ListAgentSkillsByWorkspace(ctx, wsUUID)
	if err != nil {
		return nil, fmt.Errorf("list agent skills: %w", err)
	}
	enabledSkillsByAgent := make(map[string][]string)
	for _, row := range agentSkillRows {
		if !row.Enabled {
			continue
		}
		sid := uuidToString(row.ID)
		if _, ok := skillsByID[sid]; !ok {
			continue
		}
		aid := uuidToString(row.AgentID)
		enabledSkillsByAgent[aid] = append(enabledSkillsByAgent[aid], sid)
	}

	userID := uuidToString(member.UserID)
	leaderID := uuidToString(squad.LeaderID)
	leaderAccessible := false

	loadedMembers := make([]loadedExportMember, 0, len(rawMembers))
	seenMemberKeys := map[string]struct{}{}

	for _, rm := range rawMembers {
		mid := uuidToString(rm.MemberID)
		key := memberExportKey(rm.MemberType, mid)
		if _, dup := seenMemberKeys[key]; dup {
			continue
		}
		seenMemberKeys[key] = struct{}{}

		if rm.MemberType == "agent" {
			ag, exists := agentByID[mid]
			if !exists {
				continue
			}
			accessible := memberAllowedToViewAgent(ag, targetsByAgent[mid], userID, member.Role)
			isLeader := mid == leaderID
			if isLeader {
				leaderAccessible = accessible
			}
			agCopy := ag
			var sids []string
			if accessible {
				sids = append([]string(nil), enabledSkillsByAgent[mid]...)
				sort.Slice(sids, func(i, j int) bool {
					return skillsByID[sids[i]].Name < skillsByID[sids[j]].Name
				})
			}
			loadedMembers = append(loadedMembers, loadedExportMember{
				key:        key,
				memberType: "agent",
				memberID:   mid,
				name:       ag.Name,
				role:       rm.Role,
				isLeader:   isLeader,
				isArchived: ag.ArchivedAt.Valid,
				accessible: accessible,
				agent:      &agCopy,
				skillIDs:   sids,
			})
		} else {
			displayName := userNameByID[mid]
			if displayName == "" {
				displayName = rm.Role
			}
			if displayName == "" {
				displayName = "Member"
			}
			loadedMembers = append(loadedMembers, loadedExportMember{
				key:        key,
				memberType: "member",
				memberID:   mid,
				name:       displayName,
				role:       rm.Role,
				accessible: true,
			})
		}
	}

	// Sort deterministically: leader first, then non-archived agents, then human
	// slots, then archived agents at the bottom.
	sort.SliceStable(loadedMembers, func(i, j int) bool {
		rank := func(m loadedExportMember) int {
			if m.isLeader {
				return 0
			}
			if m.memberType == "agent" && !m.isArchived {
				return 1
			}
			if m.memberType == "member" {
				return 2
			}
			return 3
		}
		ri, rj := rank(loadedMembers[i]), rank(loadedMembers[j])
		if ri != rj {
			return ri < rj
		}
		return strings.ToLower(loadedMembers[i].name) < strings.ToLower(loadedMembers[j].name)
	})

	// Collect deduplicated viewable skills referenced by accessible agents.
	skillAgentsByID := make(map[string][]string)
	skillOriginByID := make(map[string]skillOriginInfo)
	orderedSkillIDs := make([]string, 0)
	for _, m := range loadedMembers {
		if m.memberType != "agent" || !m.accessible {
			continue
		}
		for _, sid := range m.skillIDs {
			if _, seen := skillAgentsByID[sid]; !seen {
				orderedSkillIDs = append(orderedSkillIDs, sid)
				skillOriginByID[sid] = extractSkillOrigin(skillsByID[sid].Config)
			}
			skillAgentsByID[sid] = append(skillAgentsByID[sid], m.memberID)
		}
	}
	sort.Slice(orderedSkillIDs, func(i, j int) bool {
		return strings.ToLower(skillsByID[orderedSkillIDs[i]].Name) < strings.ToLower(skillsByID[orderedSkillIDs[j]].Name)
	})

	return &loadedSquadExport{
		workspaceID:          wsUUID,
		squad:                squad,
		members:              loadedMembers,
		skillsByID:           skillsByID,
		skillOriginByID:      skillOriginByID,
		skillAgentsByID:      skillAgentsByID,
		orderedSkillIDs:      orderedSkillIDs,
		restrictedSkills:     restrictedSkills,
		memberEmailsByUserID: memberEmailsByUserID,
		runtimeIDs:           runtimeIDs,
		knownIDs:             knownIDs,
		leaderAccessible:     leaderAccessible,
	}, nil
}

// GetSquadExportPreview returns the exportable members and viewable skills for
// the lightweight Export Squad dialog.
func (h *Handler) GetSquadExportPreview(w http.ResponseWriter, r *http.Request) {
	workspaceID := workspaceIDFromURL(r, "workspaceId")
	member, ok := h.requireWorkspaceMember(w, r, workspaceID, "workspace not found")
	if !ok {
		return
	}
	if member.Role == "guest" {
		writeError(w, http.StatusForbidden, "guests cannot export squads")
		return
	}
	squad, _, ok := h.loadSquadInWorkspace(w, r)
	if !ok {
		return
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace_id")
	if !ok {
		return
	}

	data, err := h.loadSquadExportData(r, member, squad, wsUUID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load squad export preview")
		return
	}
	if !data.leaderAccessible {
		writeError(w, http.StatusForbidden, "you do not have access to this squad's leader agent")
		return
	}

	members := make([]SquadExportMemberResponse, 0, len(data.members))
	for _, m := range data.members {
		skillIDs := m.skillIDs
		if skillIDs == nil {
			skillIDs = []string{}
		}
		name := m.name
		if !m.accessible {
			name = "Private agent"
		}
		members = append(members, SquadExportMemberResponse{
			Key:        m.key,
			MemberType: m.memberType,
			MemberID:   m.memberID,
			Name:       name,
			Role:       m.role,
			IsLeader:   m.isLeader,
			IsArchived: m.isArchived,
			Accessible: m.accessible,
			SkillIDs:   skillIDs,
		})
	}

	// Batch-inspect non-prose supporting files on bundled skills so preview
	// warns users before export instead of silently corrupting or failing late.
	bundledPreviewSkillIDs := make([]pgtype.UUID, 0, len(data.orderedSkillIDs))
	for _, sid := range data.orderedSkillIDs {
		if !isExternalSkillOrigin(data.skillOriginByID[sid]) {
			bundledPreviewSkillIDs = append(bundledPreviewSkillIDs, data.skillsByID[sid].ID)
		}
	}
	unsafeFilesBySkillID := make(map[string][]string)
	if len(bundledPreviewSkillIDs) > 0 {
		previewEmails := make(map[string]string, len(data.memberEmailsByUserID))
		for _, email := range data.memberEmailsByUserID {
			if lower := strings.ToLower(strings.TrimSpace(email)); lower != "" {
				previewEmails[lower] = ""
			}
		}
		previewCtx := squadpack.SanitizeContext{
			WorkspaceID:  uuidToString(data.workspaceID),
			SquadID:      uuidToString(data.squad.ID),
			SquadName:    data.squad.Name,
			MemberEmails: previewEmails,
			RuntimeIDs:   data.runtimeIDs,
			KnownIDs:     data.knownIDs,
		}
		fileRows, err := h.Queries.ListSkillFilesBySkillIDs(r.Context(), bundledPreviewSkillIDs)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to inspect bundled skill files")
			return
		}
		for _, f := range fileRows {
			if squadpack.IsProseFilePath(f.Path) {
				continue
			}
			if _, unsafe := squadpack.InspectUnsafeFileContent(f.Content, previewCtx); unsafe {
				sid := uuidToString(f.SkillID)
				unsafeFilesBySkillID[sid] = append(unsafeFilesBySkillID[sid], f.Path)
			}
		}
		for sid := range unsafeFilesBySkillID {
			sort.Strings(unsafeFilesBySkillID[sid])
		}
	}

	skills := make([]SquadExportSkillResponse, 0, len(data.orderedSkillIDs))
	for _, sid := range data.orderedSkillIDs {
		sk := data.skillsByID[sid]
		origin := data.skillOriginByID[sid]
		sourceURL := ""
		unsafeURL := false
		if isExternalSkillOrigin(origin) {
			if clean, err := squadpack.ValidateExternalSkillURL(origin.SourceURL); err == nil {
				sourceURL = clean
			} else {
				unsafeURL = true
			}
		}
		unsafeFiles := unsafeFilesBySkillID[sid]
		skills = append(skills, SquadExportSkillResponse{
			ID:              sid,
			Name:            sk.Name,
			Description:     sk.Description,
			OriginType:      origin.OriginType,
			SourceURL:       sourceURL,
			UnsafeSourceURL: unsafeURL,
			UnsafeContent:   len(unsafeFiles) > 0,
			UnsafeFiles:     unsafeFiles,
			AgentIDs:        data.skillAgentsByID[sid],
		})
	}

	writeJSON(w, http.StatusOK, SquadExportPreviewResponse{
		Squad: SquadExportSummaryResponse{
			ID:          uuidToString(squad.ID),
			Name:        squad.Name,
			Description: squad.Description,
			HandoffMode: squad.HandoffMode,
		},
		Members: members,
		Skills:  skills,
	})
}

// ExportSquad streams a deterministic, zero-secret .squad (ZIP) archive for
// the squad following the open SQUAD.md directory convention.
func (h *Handler) ExportSquad(w http.ResponseWriter, r *http.Request) {
	workspaceID := workspaceIDFromURL(r, "workspaceId")
	member, ok := h.requireWorkspaceMember(w, r, workspaceID, "workspace not found")
	if !ok {
		return
	}
	if member.Role == "guest" {
		writeError(w, http.StatusForbidden, "guests cannot export squads")
		return
	}
	squad, _, ok := h.loadSquadInWorkspace(w, r)
	if !ok {
		return
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace_id")
	if !ok {
		return
	}

	var req squadExportRequest
	if r.Body != nil {
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}

	data, err := h.loadSquadExportData(r, member, squad, wsUUID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load squad export data")
		return
	}
	if !data.leaderAccessible {
		writeError(w, http.StatusForbidden, "you do not have access to this squad's leader agent")
		return
	}

	// Determine selected members.
	var selectedMembers []loadedExportMember
	if req.IncludeMemberKeys != nil {
		allowed := make(map[string]struct{}, len(req.IncludeMemberKeys))
		for _, k := range req.IncludeMemberKeys {
			allowed[strings.TrimSpace(k)] = struct{}{}
		}
		for _, m := range data.members {
			if _, picked := allowed[m.key]; !picked {
				continue
			}
			if !m.accessible {
				writeError(w, http.StatusForbidden, "cannot export an agent you do not have access to")
				return
			}
			selectedMembers = append(selectedMembers, m)
		}
	} else {
		for _, m := range data.members {
			if !m.accessible {
				continue
			}
			if m.isArchived && !m.isLeader {
				continue
			}
			selectedMembers = append(selectedMembers, m)
		}
	}

	hasLeader := false
	for _, m := range selectedMembers {
		if m.isLeader {
			hasLeader = true
			break
		}
	}
	if !hasLeader {
		writeError(w, http.StatusBadRequest, "squad leader must be included in export")
		return
	}

	// Determine selected skills.
	var allowedSkillIDs map[string]struct{}
	if req.IncludeSkillIDs != nil {
		allowedSkillIDs = make(map[string]struct{}, len(req.IncludeSkillIDs))
		for _, sid := range req.IncludeSkillIDs {
			clean := strings.TrimSpace(sid)
			if clean == "" {
				continue
			}
			if _, restricted := data.restrictedSkills[clean]; restricted {
				writeError(w, http.StatusForbidden, "cannot export a skill you do not have access to")
				return
			}
			allowedSkillIDs[clean] = struct{}{}
		}
	}

	bp, err := h.buildSquadBlueprint(r.Context(), data, selectedMembers, allowedSkillIDs)
	if err != nil {
		var urlErr *unsafeExportURLError
		var fileErr *unsafeExportFileError
		if errors.As(err, &urlErr) || errors.As(err, &fileErr) {
			writeError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to build squad export package")
		return
	}

	zipBytes, err := squadpack.PackZip(bp)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to package squad archive")
		return
	}

	filename := bp.Slug + ".squad"
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(zipBytes)
}

func (h *Handler) buildSquadBlueprint(
	ctx context.Context,
	data *loadedSquadExport,
	selectedMembers []loadedExportMember,
	allowedSkillIDs map[string]struct{},
) (squadpack.Blueprint, error) {
	squadSlug := squadpack.Slugify(data.squad.Name, "squad")

	usedHandles := make(map[string]struct{}, len(selectedMembers))
	agentHandles := make(map[string]string)
	humanHandles := make(map[string]string)
	handlesByMemberKey := make(map[string]string, len(selectedMembers))

	for _, m := range selectedMembers {
		if m.memberType == "agent" {
			handle := squadpack.AllocateSlug(usedHandles, m.name, "agent")
			agentHandles[m.memberID] = handle
			handlesByMemberKey[m.key] = handle
		} else {
			roleHint := strings.TrimSpace(m.role)
			handle := squadpack.AllocateSlug(usedHandles, roleHint, "member")
			humanHandles[m.memberID] = handle
			handlesByMemberKey[m.key] = handle
		}
	}

	memberEmails := make(map[string]string, len(data.memberEmailsByUserID))
	for uid, email := range data.memberEmailsByUserID {
		lower := strings.ToLower(strings.TrimSpace(email))
		if lower == "" {
			continue
		}
		memberEmails[lower] = humanHandles[uid]
	}

	sanitizeCtx := squadpack.SanitizeContext{
		WorkspaceID:  uuidToString(data.workspaceID),
		SquadID:      uuidToString(data.squad.ID),
		SquadName:    data.squad.Name,
		AgentHandles: agentHandles,
		HumanHandles: humanHandles,
		MemberEmails: memberEmails,
		RuntimeIDs:   data.runtimeIDs,
		KnownIDs:     data.knownIDs,
	}

	// Allocate slugs for bundled workspace-authored skills, validate external
	// skill URLs fail-closed, and gather IDs for batched skill + skill_file lookup.
	usedSkillSlugs := make(map[string]struct{})
	bundledSlugByID := make(map[string]string)
	externalURLByID := make(map[string]string)
	bundledSkillIDs := make([]pgtype.UUID, 0)
	bundledSkillOrder := make([]string, 0)

	skillIncluded := func(sid string) bool {
		if _, ok := data.skillsByID[sid]; !ok {
			return false
		}
		if allowedSkillIDs == nil {
			return true
		}
		_, ok := allowedSkillIDs[sid]
		return ok
	}

	for _, m := range selectedMembers {
		if m.memberType != "agent" {
			continue
		}
		for _, sid := range m.skillIDs {
			if !skillIncluded(sid) {
				continue
			}
			origin := data.skillOriginByID[sid]
			if isExternalSkillOrigin(origin) {
				if _, validated := externalURLByID[sid]; !validated {
					cleanURL, err := squadpack.ValidateExternalSkillURL(origin.SourceURL)
					if err != nil {
						return squadpack.Blueprint{}, &unsafeExportURLError{
							skillName: data.skillsByID[sid].Name,
							err:       err,
						}
					}
					externalURLByID[sid] = cleanURL
				}
				continue
			}
			if _, already := bundledSlugByID[sid]; already {
				continue
			}
			sk := data.skillsByID[sid]
			bundledSlugByID[sid] = squadpack.AllocateSlug(usedSkillSlugs, sk.Name, "skill")
			bundledSkillIDs = append(bundledSkillIDs, sk.ID)
			bundledSkillOrder = append(bundledSkillOrder, sid)
		}
	}

	filesBySkillID := make(map[string][]squadpack.SkillFile, len(bundledSkillIDs))
	fullSkillsByID := make(map[string]db.Skill, len(bundledSkillIDs))
	if len(bundledSkillIDs) > 0 {
		skillRows, err := h.Queries.ListSkillsByIDs(ctx, db.ListSkillsByIDsParams{
			WorkspaceID: data.workspaceID,
			SkillIds:    bundledSkillIDs,
		})
		if err != nil {
			return squadpack.Blueprint{}, fmt.Errorf("list skills by ids: %w", err)
		}
		for _, s := range skillRows {
			fullSkillsByID[uuidToString(s.ID)] = s
		}

		fileRows, err := h.Queries.ListSkillFilesBySkillIDs(ctx, bundledSkillIDs)
		if err != nil {
			return squadpack.Blueprint{}, fmt.Errorf("list skill files: %w", err)
		}
		for _, f := range fileRows {
			sid := uuidToString(f.SkillID)
			content := f.Content
			if squadpack.IsProseFilePath(f.Path) {
				content = squadpack.SanitizeText(f.Content, sanitizeCtx)
			} else if reason, unsafe := squadpack.InspectUnsafeFileContent(f.Content, sanitizeCtx); unsafe {
				return squadpack.Blueprint{}, &unsafeExportFileError{
					skillName: data.skillsByID[sid].Name,
					filePath:  f.Path,
					reason:    reason,
				}
			}
			filesBySkillID[sid] = append(filesBySkillID[sid], squadpack.SkillFile{
				Path:    f.Path,
				Content: content,
			})
		}
	}

	bundledSkills := make([]squadpack.BundledSkill, 0, len(bundledSkillOrder))
	for _, sid := range bundledSkillOrder {
		fullSkill, ok := fullSkillsByID[sid]
		if !ok {
			return squadpack.Blueprint{}, fmt.Errorf("bundled skill %s not found", sid)
		}
		bundledSkills = append(bundledSkills, squadpack.BundledSkill{
			Slug:        bundledSlugByID[sid],
			Name:        fullSkill.Name,
			Description: squadpack.SanitizeText(fullSkill.Description, sanitizeCtx),
			Content:     squadpack.SanitizeText(fullSkill.Content, sanitizeCtx),
			Files:       filesBySkillID[sid],
		})
	}

	members := make([]squadpack.Member, 0, len(selectedMembers))
	for _, m := range selectedMembers {
		handle := handlesByMemberKey[m.key]
		if m.memberType != "agent" || m.agent == nil {
			role := strings.TrimSpace(squadpack.SanitizeText(m.role, sanitizeCtx))
			if role == "" {
				role = "Member"
			}
			members = append(members, squadpack.Member{
				Kind:   "human",
				Handle: handle,
				Role:   role,
			})
			continue
		}

		ag := m.agent
		var skillRefs []string
		for _, sid := range m.skillIDs {
			if !skillIncluded(sid) {
				continue
			}
			if cleanURL, ok := externalURLByID[sid]; ok {
				skillRefs = append(skillRefs, cleanURL)
			} else if slug, ok := bundledSlugByID[sid]; ok {
				skillRefs = append(skillRefs, "./skills/"+slug)
			}
		}

		var starters []squadpack.ConversationStarter
		if len(ag.ConversationStarters) > 0 {
			var raw []struct {
				Label  string `json:"label"`
				Prompt string `json:"prompt"`
			}
			if err := json.Unmarshal(ag.ConversationStarters, &raw); err == nil {
				for _, s := range raw {
					label := squadpack.SanitizeText(s.Label, sanitizeCtx)
					prompt := squadpack.SanitizeText(s.Prompt, sanitizeCtx)
					if strings.TrimSpace(label) != "" || strings.TrimSpace(prompt) != "" {
						starters = append(starters, squadpack.ConversationStarter{
							Label:  label,
							Prompt: prompt,
						})
					}
				}
			}
		}

		members = append(members, squadpack.Member{
			Kind:                 "agent",
			Handle:               handle,
			Role:                 squadpack.SanitizeText(m.role, sanitizeCtx),
			Leader:               m.isLeader,
			Name:                 ag.Name,
			Description:          squadpack.SanitizeText(ag.Description, sanitizeCtx),
			Avatar:               squadpack.PortableAvatar(ag.AvatarUrl.String),
			Instructions:         squadpack.SanitizeText(ag.Instructions, sanitizeCtx),
			ConversationStarters: starters,
			Skills:               skillRefs,
		})
	}

	return squadpack.Blueprint{
		Slug:         squadSlug,
		Name:         data.squad.Name,
		Description:  squadpack.SanitizeText(data.squad.Description, sanitizeCtx),
		HandoffMode:  data.squad.HandoffMode,
		Avatar:       squadpack.PortableAvatar(data.squad.AvatarUrl.String),
		Instructions: squadpack.SanitizeText(data.squad.Instructions, sanitizeCtx),
		Members:      members,
		Skills:       bundledSkills,
	}, nil
}
