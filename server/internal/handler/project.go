package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type ProjectResponse struct {
	ID          string  `json:"id"`
	WorkspaceID string  `json:"workspace_id"`
	Title       string  `json:"title"`
	Description *string `json:"description"`
	Icon        *string `json:"icon"`
	Status      string  `json:"status"`
	Priority    string  `json:"priority"`
	LeadType    *string `json:"lead_type"`
	LeadID      *string `json:"lead_id"`
	CreatorType *string `json:"creator_type"`
	CreatorID   *string `json:"creator_id"`
	// StartDate / DueDate are calendar days ("YYYY-MM-DD"), no time-of-day or
	// timezone — same contract as issue.start_date / issue.due_date.
	StartDate *string `json:"start_date"`
	DueDate   *string `json:"due_date"`
	CreatedAt string  `json:"created_at"`
	UpdatedAt string  `json:"updated_at"`
	// LastActivityAt is the later of the project's own updated_at and the
	// latest activity on any of its issues.
	LastActivityAt string `json:"last_activity_at"`
	IssueCount     int64  `json:"issue_count"`
	// DoneCount counts every terminal issue, cancelled included. Progress is
	// the figure to show as completion. (MUL-8879)
	DoneCount int64           `json:"done_count"`
	Progress  ProjectProgress `json:"progress"`
	// ResourceCount is a breadcrumb pointing at the sub-collection at
	// /api/projects/{id}/resources. Resources themselves stay out of this
	// payload to keep parent metadata and child collections separate; clients
	// that need the list call ListProjectResources directly.
	ResourceCount int64 `json:"resource_count"`
	// WorkflowID is the workflow this project uses; null means the workspace
	// Default workflow. (MUL-7420)
	WorkflowID *string `json:"workflow_id"`
	// Visibility is "workspace" (every member) or "private" (project members
	// only, whatever their workspace role). (MUL-8472, MUL-9284)
	Visibility string `json:"visibility"`
	// ArchivedAt is non-null while the project is archived: hidden from
	// default lists and pickers, closed to new issues, otherwise intact.
	// Orthogonal to Status. (MUL-8861)
	ArchivedAt     *string `json:"archived_at"`
	ArchivedByType *string `json:"archived_by_type"`
	ArchivedByID   *string `json:"archived_by_id"`
	// Project Workbench V0 (MUL-11612): LeadAgentID is orthogonal to the
	// human project owner (LeadType/LeadID). ChatSessionID binds the Project's
	// canonical 1:1 Lead Agent chat. DescriptionRevision enables optimistic
	// concurrency control and partial edits for Overview/Brief co-editing.
	LeadAgentID            *string         `json:"lead_agent_id"`
	ChatSessionID          *string         `json:"chat_session_id"`
	ChatSessionOwnerID     *string         `json:"chat_session_owner_id,omitempty"`
	DescriptionRevision    int64           `json:"description_revision"`
	CheckinQuietHours      json.RawMessage `json:"checkin_quiet_hours"`
	CheckinEnabled         bool            `json:"checkin_enabled"`
	CheckinIntervalSeconds int32           `json:"checkin_interval_seconds"`
	CheckinDailyTime       json.RawMessage `json:"checkin_daily_time"`
	CheckinPausedReason    *string         `json:"checkin_paused_reason"`
	CheckinLastCheckedAt   *string         `json:"checkin_last_checked_at"`
	CheckinLastOutcome     *string         `json:"checkin_last_outcome"`
	CheckinLastNote        *string         `json:"checkin_last_note"`
	CheckinNextAt          *string         `json:"checkin_next_at"`
}

func projectToResponse(p db.Project) ProjectResponse {
	resp := ProjectResponse{
		ID:          uuidToString(p.ID),
		WorkspaceID: uuidToString(p.WorkspaceID),
		Title:       p.Title,
		Description: textToPtr(p.Description),
		Icon:        textToPtr(p.Icon),
		Status:      p.Status,
		Priority:    p.Priority,
		LeadType:    textToPtr(p.LeadType),
		LeadID:      uuidToPtr(p.LeadID),
		CreatorType: textToPtr(p.CreatorType),
		CreatorID:   uuidToPtr(p.CreatorID),
		StartDate:   dateToPtr(p.StartDate),
		DueDate:     dateToPtr(p.DueDate),
		CreatedAt:   timestampToString(p.CreatedAt),
		UpdatedAt:   timestampToString(p.UpdatedAt),
		// Until issue stats are applied, the project's own edits are its activity.
		LastActivityAt: timestampToString(p.UpdatedAt),
		WorkflowID:     uuidToPtr(p.WorkflowID),
		Visibility:     projectVisibilityOrDefault(p.Visibility),
		Progress:       newProjectProgress(0, 0, 0, 0),

		ArchivedAt:          timestampToPtr(p.ArchivedAt),
		ArchivedByType:      textToPtr(p.ArchivedByType),
		ArchivedByID:        uuidToPtr(p.ArchivedByID),
		DescriptionRevision: p.DescriptionRevision,
	}
	setProjectChatFields(&resp, p)
	return resp
}

// setProjectChatFields fills the fields that are one person's: their lead, chat
// and check-in. projectToResponse starts from the project row; a response goes
// through fillProjectChat before it reaches anyone, and an event through
// broadcastProject.
func setProjectChatFields(resp *ProjectResponse, p db.Project) {
	// Only expose the schedule and last report for the restored private chat.
	checkin := &p
	if p.ChannelCheckinUserID.Valid {
		checkin = &db.Project{}
	}
	resp.LeadAgentID = uuidToPtr(p.LeadAgentID)
	resp.ChatSessionID = uuidToPtr(p.ChatSessionID)
	resp.CheckinQuietHours = checkin.CheckinQuietHours
	resp.CheckinEnabled = checkin.CheckinEnabled
	resp.CheckinIntervalSeconds = projectCheckinIntervalOrDefault(checkin.CheckinIntervalSeconds)
	resp.CheckinDailyTime = checkin.CheckinDailyTime
	resp.CheckinPausedReason = textToPtr(checkin.CheckinPausedReason)
	resp.CheckinLastCheckedAt = timestampToPtr(checkin.CheckinLastCheckedAt)
	resp.CheckinLastOutcome = textToPtr(checkin.CheckinLastOutcome)
	resp.CheckinLastNote = textToPtr(checkin.CheckinLastNote)
	resp.CheckinNextAt = timestampToPtr(checkin.CheckinNextAt)
}

func projectCheckinIntervalOrDefault(v int32) int32 {
	if v <= 0 {
		return service.ProjectCheckinDefaultInterval
	}
	return v
}

// projectVisibilityOrDefault keeps responses on the documented enum for a
// db.Project built outside sqlc that left Visibility empty.
func projectVisibilityOrDefault(v string) string {
	if v == "" {
		return projectaccess.VisibilityWorkspace
	}
	return v
}

// ProjectProgress is a project's completion, counted in issues. Cancelled
// (closed-category) issues leave the scope instead of counting as done, and
// started issues are reported but do not add to Percent. (MUL-8879)
type ProjectProgress struct {
	// Unit is what the counts measure; "issues" until estimates exist.
	Unit      string `json:"unit"`
	Scope     int64  `json:"scope"`
	Completed int64  `json:"completed"`
	Started   int64  `json:"started"`
	Unstarted int64  `json:"unstarted"`
	Cancelled int64  `json:"cancelled"`
	// Percent is Completed / Scope rounded down, so 100 means every issue in
	// scope is done.
	Percent int64 `json:"percent"`
}

func newProjectProgress(total, terminal, completed, started int64) ProjectProgress {
	cancelled := terminal - completed
	scope := total - cancelled
	p := ProjectProgress{
		Unit:      "issues",
		Scope:     scope,
		Completed: completed,
		Started:   started,
		Unstarted: scope - completed - started,
		Cancelled: cancelled,
	}
	if scope > 0 {
		p.Percent = completed * 100 / scope
	}
	return p
}

// applyProjectIssueStats fills the issue counts and progress, and moves
// LastActivityAt to the latest issue activity when that is later than the
// project's own edit.
func applyProjectIssueStats(resp *ProjectResponse, projectUpdatedAt pgtype.Timestamptz, s db.GetProjectIssueStatsRow) {
	resp.IssueCount = s.TotalCount
	resp.DoneCount = s.DoneCount
	resp.Progress = newProjectProgress(s.TotalCount, s.DoneCount, s.CompletedCount, s.StartedCount)
	if s.LastIssueActivityAt.Valid &&
		(!projectUpdatedAt.Valid || s.LastIssueActivityAt.Time.After(projectUpdatedAt.Time)) {
		resp.LastActivityAt = timestampToString(s.LastIssueActivityAt)
	}
}

// projectStatusKeySets holds the status keys of each category project
// progress counts, for indexed `status = ANY(...)` predicates.
type projectStatusKeySets struct {
	terminal  []string
	completed []string
	started   []string
}

// projectStatusKeySets keeps project responses useful if the custom status
// catalog cannot be read: the built-in keys are less complete than the
// workspace catalog, but they avoid rendering every project as 0/0.
func (h *Handler) projectStatusKeySets(ctx context.Context, workspaceID pgtype.UUID) projectStatusKeySets {
	custom, err := issuestatus.CustomKeyCategories(ctx, h.Queries, workspaceID)
	if err != nil {
		slog.Warn("read project status categories failed; using built-in keys",
			"workspace_id", uuidToString(workspaceID), "error", err)
		custom = nil
	}
	var sets projectStatusKeySets
	add := func(key, category string) {
		switch category {
		case issuestatus.CategoryDone:
			sets.completed = append(sets.completed, key)
			sets.terminal = append(sets.terminal, key)
		case issuestatus.CategoryClosed:
			sets.terminal = append(sets.terminal, key)
		case issuestatus.CategoryStarted:
			sets.started = append(sets.started, key)
		}
	}
	for _, key := range issuestatus.Canonical() {
		category, _ := issuestatus.CategoryForBehavior(key)
		add(key, category)
	}
	for key, category := range custom {
		add(key, category)
	}
	return sets
}

// loadProjectIssueStatsMap returns issue stats keyed by project id. A failed
// read leaves the map empty, so callers render zero counts rather than fail.
func (h *Handler) loadProjectIssueStatsMap(ctx context.Context, workspaceID pgtype.UUID, projectIDs []pgtype.UUID) map[string]db.GetProjectIssueStatsRow {
	out := make(map[string]db.GetProjectIssueStatsRow, len(projectIDs))
	if len(projectIDs) == 0 {
		return out
	}
	keys := h.projectStatusKeySets(ctx, workspaceID)
	stats, err := h.Queries.GetProjectIssueStats(ctx, db.GetProjectIssueStatsParams{
		WorkspaceID:         workspaceID,
		ProjectIds:          projectIDs,
		TerminalStatusKeys:  keys.terminal,
		CompletedStatusKeys: keys.completed,
		StartedStatusKeys:   keys.started,
	})
	if err != nil {
		slog.Warn("load project issue stats failed",
			"workspace_id", uuidToString(workspaceID), "error", err)
		return out
	}
	for _, s := range stats {
		out[uuidToString(s.ProjectID)] = s
	}
	return out
}

func (h *Handler) fillProjectIssueStats(ctx context.Context, resp *ProjectResponse, project db.Project) {
	if s, ok := h.loadProjectIssueStatsMap(ctx, project.WorkspaceID, []pgtype.UUID{project.ID})[uuidToString(project.ID)]; ok {
		applyProjectIssueStats(resp, project.UpdatedAt, s)
	}
}

func (h *Handler) loadProjectResourceCount(ctx context.Context, projectID pgtype.UUID) int64 {
	rows, err := h.Queries.GetProjectResourceCounts(ctx, []pgtype.UUID{projectID})
	if err != nil || len(rows) == 0 {
		return 0
	}
	return rows[0].ResourceCount
}

type CreateProjectRequest struct {
	Title       string                                `json:"title"`
	Description *string                               `json:"description"`
	Icon        *string                               `json:"icon"`
	Status      string                                `json:"status"`
	Priority    string                                `json:"priority"`
	LeadType    *string                               `json:"lead_type"`
	LeadID      *string                               `json:"lead_id"`
	StartDate   *string                               `json:"start_date"`
	DueDate     *string                               `json:"due_date"`
	Resources   []CreateProjectResourceRequestPayload `json:"resources,omitempty"`
	// Visibility "private" creates a private project (MUL-8472). MemberIDs seeds its member list; the creator is
	// always added.
	Visibility *string  `json:"visibility,omitempty"`
	MemberIDs  []string `json:"member_ids,omitempty"`
	// WorkflowID picks the project's workflow at creation; omitted or null
	// uses the workspace Default workflow. A new project has no issues, so no
	// status mapping is involved. (MUL-7420)
	WorkflowID *string `json:"workflow_id,omitempty"`
	// LeadAgentID binds an initial Lead Agent and creates the Project's main
	// 1:1 workbench chat session atomically (MUL-11612).
	LeadAgentID *string `json:"lead_agent_id,omitempty"`
	// TriggerLeadKickoff asks the server to enqueue a single proactive opening
	// turn by the Lead Agent when its main chat session is first created. Sent
	// only by interactive UI flows; CLI/API bulk calls leave this false.
	TriggerLeadKickoff bool `json:"trigger_lead_kickoff,omitempty"`
	// Proactive periodic check-in settings (MUL-11612).
	CheckinQuietHours      *service.CheckinQuietHours `json:"checkin_quiet_hours,omitempty"`
	CheckinEnabled         *bool                      `json:"checkin_enabled,omitempty"`
	CheckinIntervalSeconds *int32                     `json:"checkin_interval_seconds,omitempty"`
}

// CreateProjectResourceRequestPayload mirrors CreateProjectResourceRequest but
// is embedded inside the project create payload. Kept as a separate type so a
// future change to the standalone request can't silently break this surface.
type CreateProjectResourceRequestPayload struct {
	ResourceType string          `json:"resource_type"`
	ResourceRef  json.RawMessage `json:"resource_ref"`
	Label        *string         `json:"label"`
	Position     *int32          `json:"position"`
}

type UpdateProjectRequest struct {
	Title       *string `json:"title"`
	Description *string `json:"description"`
	Icon        *string `json:"icon"`
	Status      *string `json:"status"`
	Priority    *string `json:"priority"`
	LeadType    *string `json:"lead_type"`
	LeadID      *string `json:"lead_id"`
	StartDate   *string `json:"start_date"`
	DueDate     *string `json:"due_date"`
	// Visibility switches between "workspace" and "private" (MUL-8472).
	// MemberIDs adds project members to a project that is or becomes
	// "private"; see prepareProjectAccessUpdate.
	Visibility *string  `json:"visibility"`
	MemberIDs  []string `json:"member_ids,omitempty"`
	// LeadAgentID attaches, hot-swaps, or clears the Project workbench's Lead
	// Agent (MUL-11612).
	LeadAgentID *string `json:"lead_agent_id"`
	// ExpectedDescriptionRevision, when supplied with description, rejects the
	// write with 409 Conflict if another human or agent edited Overview first.
	ExpectedDescriptionRevision *int64 `json:"expected_description_revision,omitempty"`
	// TriggerLeadKickoff enqueues a single proactive opening turn when a legacy
	// project binds a Lead Agent (and creates its main chat session) for the first
	// time from interactive UI. Ignored on hot-swaps where a session already exists.
	TriggerLeadKickoff bool `json:"trigger_lead_kickoff,omitempty"`
	// Proactive periodic check-in settings (MUL-11612).
	CheckinQuietHours      *service.CheckinQuietHours `json:"checkin_quiet_hours,omitempty"`
	CheckinEnabled         *bool                      `json:"checkin_enabled,omitempty"`
	CheckinIntervalSeconds *int32                     `json:"checkin_interval_seconds,omitempty"`
	// CheckinDailyTime is when a Daily check-in runs (MUL-12035).
	CheckinDailyTime *service.CheckinDailyTime `json:"checkin_daily_time,omitempty"`
	// CheckinInstructions replaces the default check-in instructions; null or
	// blank restores them. Read it back from GET /checkin (owner only).
	CheckinInstructions *string `json:"checkin_instructions,omitempty"`
}

func (h *Handler) ListProjects(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace_id")
	if !ok {
		return
	}
	query, err := parseProjectListQuery(r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Archived projects are opt-in so agents resolving a project by name only
	// see the ones that still accept work.
	projects, err := h.Queries.ListProjects(r.Context(), db.ListProjectsParams{
		WorkspaceID:     wsUUID,
		IncludeArchived: query.includeArchived,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list projects")
		return
	}
	hidden, ok := h.requestHiddenProjects(w, r, workspaceID)
	if !ok {
		return
	}
	// Filters, sort and paging run here, after visibility, so a page never
	// counts or skips a project the caller cannot see.
	visible := projects[:0:0]
	for _, p := range projects {
		if (hidden.Empty() || hidden.CanSeeProject(p.ID)) && query.matchesProject(p) {
			visible = append(visible, p)
		}
	}
	projects = visible

	// Batch-fetch issue stats and resource counts for all projects
	statsMap := map[string]db.GetProjectIssueStatsRow{}
	resourceCountMap := make(map[string]int64)
	if len(projects) > 0 {
		projectIDs := make([]pgtype.UUID, len(projects))
		for i, p := range projects {
			projectIDs[i] = p.ID
		}
		statsMap = h.loadProjectIssueStatsMap(r.Context(), wsUUID, projectIDs)
		counts, err := h.Queries.GetProjectResourceCounts(r.Context(), projectIDs)
		if err == nil {
			for _, c := range counts {
				resourceCountMap[uuidToString(c.ProjectID)] = c.ResourceCount
			}
		}
	}

	resp := make([]ProjectResponse, len(projects))
	for i, p := range projects {
		resp[i] = projectToResponse(p)
		if s, ok := statsMap[resp[i].ID]; ok {
			applyProjectIssueStats(&resp[i], p.UpdatedAt, s)
		}
		resp[i].ResourceCount = resourceCountMap[resp[i].ID]
	}
	h.fillProjectChats(r, resp, projects)
	sortProjectResponses(resp, query.sort, query.desc)
	total := len(resp)
	page := query.page(resp)
	writeJSON(w, http.StatusOK, map[string]any{
		"projects": page,
		"total":    total,
		"has_more": query.offset+len(page) < total,
	})
}

func (h *Handler) GetProject(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	workspaceID := h.resolveWorkspaceID(r)
	idUUID, ok := parseUUIDOrBadRequest(w, id, "project id")
	if !ok {
		return
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	project, err := h.Queries.GetProjectInWorkspace(r.Context(), db.GetProjectInWorkspaceParams{
		ID: idUUID, WorkspaceID: wsUUID,
	})
	if isNotFound(err) {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	if err != nil {
		// Clients drop what they hold of a project on a 404, so a failed read
		// must not look like one.
		if !writeQueryCancellation(w, r, err) {
			slog.Warn("load project failed", append(logger.RequestAttrs(r), "project_id", id, "error", err)...)
			writeError(w, http.StatusInternalServerError, "failed to load project")
		}
		return
	}
	if !h.requireProjectVisible(w, r, workspaceID, project.ID, http.StatusNotFound, "project not found") {
		return
	}
	resp := projectToResponse(project)
	h.fillProjectIssueStats(r.Context(), &resp, project)
	resp.ResourceCount = h.loadProjectResourceCount(r.Context(), project.ID)
	h.fillProjectChat(r, &resp, project)
	writeJSON(w, http.StatusOK, resp)
}

// validProjectStatuses / validProjectPriorities mirror the CHECK constraints on
// the project table (migrations 034, 035). CreateProject / UpdateProject
// pre-validate against these so an unknown enum value returns a clean 400 with
// the allowed list instead of surfacing the DB CHECK violation as a 500 — the
// exact mismatch reported in #3925 (`--status active`).
var validProjectStatuses = []string{"planned", "in_progress", "paused", "completed", "cancelled"}
var validProjectPriorities = []string{"urgent", "high", "medium", "low", "none"}

// validateProjectEnum writes a 400 and returns false when value is not in
// allowed; the caller returns immediately on false.
func validateProjectEnum(w http.ResponseWriter, field, value string, allowed []string) bool {
	for _, a := range allowed {
		if value == a {
			return true
		}
	}
	writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid %s %q; valid values: %s", field, value, strings.Join(allowed, ", ")))
	return false
}

// writeProjectWriteError maps a failed project INSERT/UPDATE to an HTTP
// response. A CHECK constraint violation is a client error (400) — pre-validation
// already covers status/priority, so this backstops any other constrained column
// (e.g. lead_type). Anything else is a genuine server fault: log the underlying
// error so transient DB failures are diagnosable (#3925 had no server-side
// signal) and return 500.
func (h *Handler) writeProjectWriteError(w http.ResponseWriter, r *http.Request, err error, action string) {
	if isCheckViolation(err) {
		writeError(w, http.StatusBadRequest, "project "+action+" rejected: a field value failed a database constraint")
		return
	}
	slog.Error("project "+action+" failed", append(logger.RequestAttrs(r), "error", err)...)
	writeError(w, http.StatusInternalServerError, "failed to "+action+" project")
}

func (h *Handler) CreateProject(w http.ResponseWriter, r *http.Request) {
	var req CreateProjectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	// PostgreSQL TEXT rejects NUL, which survives a JSON round trip.
	req.Title = sanitizeNullBytes(req.Title)
	req.Description = sanitizeNullBytesPtr(req.Description)
	if req.Title == "" {
		writeError(w, http.StatusBadRequest, "title is required")
		return
	}
	workspaceID := h.resolveWorkspaceID(r)
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	status := req.Status
	if status == "" {
		status = "planned"
	}
	if !validateProjectEnum(w, "status", status, validProjectStatuses) {
		return
	}
	priority := req.Priority
	if priority == "" {
		priority = "none"
	}
	if !validateProjectEnum(w, "priority", priority, validProjectPriorities) {
		return
	}
	var leadType pgtype.Text
	var leadID pgtype.UUID
	if req.LeadType != nil {
		leadType = pgtype.Text{String: *req.LeadType, Valid: true}
	}
	if req.LeadID != nil {
		id, ok := parseUUIDOrBadRequest(w, *req.LeadID, "lead_id")
		if !ok {
			return
		}
		leadID = id
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace_id")
	if !ok {
		return
	}
	var workflowID pgtype.UUID
	if req.WorkflowID != nil && *req.WorkflowID != "" {
		id, ok := parseUUIDOrBadRequest(w, *req.WorkflowID, "workflow_id")
		if !ok {
			return
		}
		row, err := h.Queries.GetIssueWorkflow(r.Context(), db.GetIssueWorkflowParams{ID: id, WorkspaceID: wsUUID})
		if err != nil {
			writeError(w, http.StatusBadRequest, "workflow not found in this workspace")
			return
		}
		if !row.IsDefault {
			workflowID = id
		}
	}

	// start_date / due_date are optional calendar days; an absent or empty
	// value leaves the column NULL. Mirrors CreateIssue's date handling.
	var startDate pgtype.Date
	if req.StartDate != nil && *req.StartDate != "" {
		d, err := util.ParseCalendarDate(*req.StartDate)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid start_date format, expected YYYY-MM-DD")
			return
		}
		startDate = d
	}
	var dueDate pgtype.Date
	if req.DueDate != nil && *req.DueDate != "" {
		d, err := util.ParseCalendarDate(*req.DueDate)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid due_date format, expected YYYY-MM-DD")
			return
		}
		dueDate = d
	}

	// Pre-validate every resource payload before opening a transaction so an
	// invalid ref produces a clean 400 with no DB work. For local_directory we
	// also enforce one row per daemon_id within the batch — the daemon-side
	// resolver picks the first match by daemon_id, so two rows on the same
	// daemon would silently route the agent into whichever sorts first.
	// The standalone POST/PUT paths run the same check via
	// findLocalDirectoryConflict; this loop just covers the bundled-create
	// surface, where there is no existing row to compare against yet.
	normalizedRefs := make([]json.RawMessage, len(req.Resources))
	localDirSeen := map[string]int{}
	for i, res := range req.Resources {
		res.ResourceType = strings.TrimSpace(res.ResourceType)
		if res.ResourceType == "" {
			writeError(w, http.StatusBadRequest, "resources[].resource_type is required")
			return
		}
		ref, err := validateAndNormalizeResourceRef(res.ResourceType, res.ResourceRef)
		if err != nil {
			writeError(w, http.StatusBadRequest, "resources["+strconv.Itoa(i)+"]: "+err.Error())
			return
		}
		normalizedRefs[i] = ref
		if res.ResourceType == "local_directory" {
			var ld localDirectoryRef
			if err := json.Unmarshal(ref, &ld); err != nil {
				writeError(w, http.StatusBadRequest, "resources["+strconv.Itoa(i)+"]: "+err.Error())
				return
			}
			if prev, ok := localDirSeen[ld.DaemonID]; ok {
				writeError(w, http.StatusBadRequest, "resources["+strconv.Itoa(i)+"]: duplicate local_directory for daemon (already at index "+strconv.Itoa(prev)+"); each daemon may attach at most one local_directory per project")
				return
			}
			localDirSeen[ld.DaemonID] = i
			// Same worktree gate the standalone POST/PUT paths run. This
			// bundled-create surface skipped it, so a project created with a
			// worktree local_directory could store a mode the machine cannot
			// run — caught only later, by the claim gate cancelling the task.
			// It writes its own 422; it runs before the transaction, so a
			// rejection leaves nothing behind.
			if !requireWorktreeCapableDaemon(w, r, h.Queries, wsUUID, res.ResourceType, ref) {
				return
			}
		}
	}

	// MUL-8472: a private project is created with its member list in the same
	// transaction, so it is never briefly visible to the whole workspace.
	private := false
	var privateMemberIDs []pgtype.UUID
	if req.Visibility != nil && *req.Visibility != "" && *req.Visibility != projectaccess.VisibilityWorkspace {
		if *req.Visibility != projectaccess.VisibilityPrivate {
			writeError(w, http.StatusBadRequest, "invalid visibility: must be one of workspace, private")
			return
		}
		if !h.requireHumanProjectAccessActor(w, r, workspaceID) {
			return
		}
		ids, ok := parseProjectMemberIDs(w, req.MemberIDs, "member_ids")
		if !ok {
			return
		}
		creator, ok := parseUUIDOrBadRequest(w, userID, "user id")
		if !ok {
			return
		}
		ids = append(ids, creator)
		if leadType.Valid && leadType.String == "member" && leadID.Valid {
			ids = append(ids, leadID)
		}
		private = true
		privateMemberIDs = ids
	}
	var admission featureAdmission
	if private {
		if admission, ok = h.requireFeatureAddition(w, r, wsUUID, entitlement.FeaturePrivateProjects, privateProjectOpCreate); !ok {
			return
		}
	}
	// A new project shared with a guest is a guest addition (MUL-9420).
	guestAdmission, ok := h.requireGuestProjectAddition(w, r, wsUUID, pgtype.UUID{}, privateMemberIDs)
	if !ok {
		return
	}

	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	creatorID, ok := parseUUIDOrBadRequest(w, actorID, "creator_id")
	if !ok {
		return
	}
	createParams := db.CreateProjectParams{
		CreatorType: pgtype.Text{String: actorType, Valid: true},
		CreatorID:   creatorID,
		WorkspaceID: wsUUID,
		Title:       req.Title,
		Description: ptrToText(req.Description),
		Icon:        ptrToText(req.Icon),
		Status:      status,
		LeadType:    leadType,
		LeadID:      leadID,
		Priority:    priority,
		StartDate:   startDate,
		DueDate:     dueDate,
		WorkflowID:  workflowID,
	}

	hasWorkbenchCreateFields := (req.LeadAgentID != nil && strings.TrimSpace(*req.LeadAgentID) != "") ||
		req.TriggerLeadKickoff ||
		req.CheckinQuietHours != nil ||
		req.CheckinEnabled != nil ||
		req.CheckinIntervalSeconds != nil
	if hasWorkbenchCreateFields && !h.requireProjectWorkbenchEnabled(w, r) {
		return
	}
	if req.CheckinQuietHours != nil && !req.CheckinQuietHours.Valid() {
		writeError(w, http.StatusBadRequest, "invalid check-in quiet hours")
		return
	}
	if req.CheckinIntervalSeconds != nil && !service.IsValidProjectCheckinInterval(*req.CheckinIntervalSeconds) {
		writeError(w, http.StatusBadRequest, "checkin_interval_seconds must be one of 1800, 3600, 14400, or 86400")
		return
	}

	var leadAgent *db.Agent
	if req.LeadAgentID != nil && strings.TrimSpace(*req.LeadAgentID) != "" {
		a, ok := h.validateProjectLeadAgent(w, r, wsUUID, workspaceID, userID, *req.LeadAgentID)
		if !ok {
			return
		}
		leadAgent = &a
	}
	if req.CheckinEnabled != nil && *req.CheckinEnabled && leadAgent == nil {
		writeError(w, http.StatusBadRequest, "assign a Lead Agent before enabling proactive check-in")
		return
	}

	// Transactional path: project + all resources are atomic.
	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start transaction")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)

	project, err := qtx.CreateProject(r.Context(), createParams)
	if err != nil {
		h.writeProjectWriteError(w, r, err, "create")
		return
	}
	if private {
		inserted, err := qtx.AddProjectMembers(r.Context(), db.AddProjectMembersParams{
			ProjectID:   project.ID,
			WorkspaceID: project.WorkspaceID,
			UserIds:     privateMemberIDs,
			AddedBy:     parseUUIDOrInvalid(userID),
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to add project members")
			return
		}
		if !h.allProjectMembersExist(w, r, qtx, project, privateMemberIDs, inserted) {
			return
		}
		project, err = qtx.UpdateProjectVisibility(r.Context(), db.UpdateProjectVisibilityParams{
			ID:          project.ID,
			WorkspaceID: project.WorkspaceID,
			Visibility:  projectaccess.VisibilityPrivate,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to set project visibility")
			return
		}
	}

	creator, _ := h.parseUserUUIDOrZero(userID)
	var bindingRes projectWorkbenchBindingResult
	if leadAgent != nil {
		var bindErr error
		bindingRes, bindErr = h.bindOrSwapProjectLeadAgentTx(r.Context(), qtx, service.ProjectChat{Project: project}, *leadAgent, creator)
		if bindErr != nil {
			if errors.Is(bindErr, errLeadAgentProjectAccessDenied) {
				h.writeDispatchBlocked(w, http.StatusForbidden, ReasonProjectAccessBlocked)
				return
			}
			slog.Error("bind project lead agent on create failed", append(logger.RequestAttrs(r), "error", bindErr)...)
			writeError(w, http.StatusInternalServerError, "failed to bind lead agent")
			return
		}
		project = bindingRes.Chat.Project
	}
	if req.CheckinQuietHours != nil || req.CheckinEnabled != nil || req.CheckinIntervalSeconds != nil {
		var wsQuiet *service.CheckinQuietHours
		if ws, wsErr := qtx.GetWorkspace(r.Context(), project.WorkspaceID); wsErr == nil {
			wsQuiet = service.ParseWorkspaceAutomationSettings(ws.Settings).QuietHours
		}
		project, err = qtx.UpdateProjectCheckinConfig(r.Context(), checkinConfig(project, req.CheckinEnabled, req.CheckinIntervalSeconds, nil, req.CheckinQuietHours, false, wsQuiet))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to configure project check-in")
			return
		}
	}
	resourceRows := make([]db.ProjectResource, 0, len(req.Resources))
	for i, res := range req.Resources {
		var label pgtype.Text
		if res.Label != nil && strings.TrimSpace(*res.Label) != "" {
			label = pgtype.Text{String: strings.TrimSpace(*res.Label), Valid: true}
		}
		var position int32 = int32(i)
		if res.Position != nil {
			position = *res.Position
		}
		row, err := qtx.CreateProjectResource(r.Context(), db.CreateProjectResourceParams{
			ProjectID:    project.ID,
			WorkspaceID:  project.WorkspaceID,
			ResourceType: res.ResourceType,
			ResourceRef:  normalizedRefs[i],
			Label:        label,
			Position:     position,
			CreatedBy:    creator,
		})
		if err != nil {
			if isUniqueViolation(err) {
				writeError(w, http.StatusConflict, "resources["+strconv.Itoa(i)+"]: this resource is already attached")
				return
			}
			writeError(w, http.StatusInternalServerError, "failed to attach resource at index "+strconv.Itoa(i))
			return
		}
		resourceRows = append(resourceRows, row)
	}
	if err := service.SettleAutopilotRunsForTerminalTasks(r.Context(), qtx, bindingRes.CancelledTasks...); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to settle project chat autopilot runs")
		return
	}
	appended, err := appendSidebarProject(r.Context(), tx, project)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to append sidebar project")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit project create")
		return
	}
	if appended {
		h.publishPreference(wsUUID, uuidToString(project.CreatorID), sidebarProjects, project.CreatorID)
	}
	admission.admitted(r.Context())
	guestAdmission.admitted(r.Context())

	resourceResp := make([]ProjectResourceResponse, len(resourceRows))
	for i, row := range resourceRows {
		resourceResp[i] = projectResourceToResponse(row)
	}
	resp := projectToResponse(project)
	resp.ResourceCount = int64(len(resourceResp))
	if bindingRes.Session != nil {
		if owner := uuidToString(bindingRes.Session.CreatorID); owner != "" {
			resp.ChatSessionOwnerID = &owner
		}
	}
	h.publish(protocol.EventProjectCreated, workspaceID, "member", userID, map[string]any{"project": h.broadcastProject(r.Context(), resp, project)})
	h.publishProjectWorkbenchBindingEvents(workspaceID, userID, bindingRes)
	if req.TriggerLeadKickoff && leadAgent != nil && bindingRes.SessionCreated && bindingRes.Session != nil {
		h.tryEnqueueProjectLeadKickoff(r.Context(), project, *leadAgent, *bindingRes.Session, resourceRows, false)
	}
	for _, rr := range resourceResp {
		h.publish(protocol.EventProjectResourceCreated, workspaceID, "member", userID, map[string]any{
			"resource":   rr,
			"project_id": resp.ID,
		})
	}
	// One-shot create echo: the parent ProjectResponse fields plus the just-
	// created resources. This is a transient creation echo, not a contract for
	// reads — GET /projects/{id} stays metadata-only with resource_count.
	writeJSON(w, http.StatusCreated, struct {
		ProjectResponse
		Resources []ProjectResourceResponse `json:"resources"`
	}{
		ProjectResponse: resp,
		Resources:       resourceResp,
	})
}

func (h *Handler) UpdateProject(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	workspaceID := h.resolveWorkspaceID(r)
	idUUID, ok := parseUUIDOrBadRequest(w, id, "project id")
	if !ok {
		return
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	prevProject, err := h.Queries.GetProjectInWorkspace(r.Context(), db.GetProjectInWorkspaceParams{
		ID: idUUID, WorkspaceID: wsUUID,
	})
	if err != nil {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	if !h.requireProjectVisible(w, r, workspaceID, prevProject.ID, http.StatusNotFound, "project not found") {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "failed to read request body")
		return
	}
	var req UpdateProjectRequest
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	req.Title = sanitizeNullBytesPtr(req.Title)
	req.Description = sanitizeNullBytesPtr(req.Description)
	if req.Title != nil && *req.Title == "" {
		writeError(w, http.StatusBadRequest, "title is required")
		return
	}
	var rawFields map[string]json.RawMessage
	json.Unmarshal(bodyBytes, &rawFields)

	params := db.UpdateProjectParams{ID: prevProject.ID}
	_, params.DescriptionSet = rawFields["description"]
	if params.DescriptionSet && !h.allowCheckinWrite(w, r) {
		return
	}
	_, params.IconSet = rawFields["icon"]
	_, params.LeadTypeSet = rawFields["lead_type"]
	_, params.LeadIDSet = rawFields["lead_id"]
	_, params.StartDateSet = rawFields["start_date"]
	_, params.DueDateSet = rawFields["due_date"]
	if req.Title != nil {
		params.Title = pgtype.Text{String: *req.Title, Valid: true}
	}
	if req.Status != nil {
		if !validateProjectEnum(w, "status", *req.Status, validProjectStatuses) {
			return
		}
		params.Status = pgtype.Text{String: *req.Status, Valid: true}
	}
	if req.Priority != nil {
		if !validateProjectEnum(w, "priority", *req.Priority, validProjectPriorities) {
			return
		}
		params.Priority = pgtype.Text{String: *req.Priority, Valid: true}
	}
	if _, ok := rawFields["description"]; ok {
		if req.Description != nil {
			params.Description = pgtype.Text{String: *req.Description, Valid: true}
		} else {
			params.Description = pgtype.Text{Valid: false}
		}
	}
	if _, ok := rawFields["icon"]; ok {
		if req.Icon != nil {
			params.Icon = pgtype.Text{String: *req.Icon, Valid: true}
		} else {
			params.Icon = pgtype.Text{Valid: false}
		}
	}
	if _, ok := rawFields["lead_type"]; ok {
		if req.LeadType != nil {
			params.LeadType = pgtype.Text{String: *req.LeadType, Valid: true}
		} else {
			params.LeadType = pgtype.Text{Valid: false}
		}
	}
	if _, ok := rawFields["lead_id"]; ok {
		if req.LeadID != nil {
			leadUUID, ok := parseUUIDOrBadRequest(w, *req.LeadID, "lead_id")
			if !ok {
				return
			}
			params.LeadID = leadUUID
		} else {
			params.LeadID = pgtype.UUID{Valid: false}
		}
	}
	// Dates follow the issue contract: a present key with an empty/null value
	// clears the date; an absent key leaves the prior value untouched.
	if _, ok := rawFields["start_date"]; ok {
		if req.StartDate != nil && *req.StartDate != "" {
			d, err := util.ParseCalendarDate(*req.StartDate)
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid start_date format, expected YYYY-MM-DD")
				return
			}
			params.StartDate = d
		} else {
			params.StartDate = pgtype.Date{Valid: false} // explicit null = clear date
		}
	}
	if _, ok := rawFields["due_date"]; ok {
		if req.DueDate != nil && *req.DueDate != "" {
			d, err := util.ParseCalendarDate(*req.DueDate)
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid due_date format, expected YYYY-MM-DD")
				return
			}
			params.DueDate = d
		} else {
			params.DueDate = pgtype.Date{Valid: false} // explicit null = clear date
		}
	}
	newLeadType, newLeadID := prevProject.LeadType, prevProject.LeadID
	if params.LeadTypeSet {
		newLeadType = params.LeadType
	}
	if params.LeadIDSet {
		newLeadID = params.LeadID
	}
	leadChanged := newLeadType != prevProject.LeadType || newLeadID != prevProject.LeadID
	access, ok := h.prepareProjectAccessUpdate(w, r, prevProject, req.Visibility, req.MemberIDs, newLeadType, newLeadID, leadChanged)
	if !ok {
		return
	}
	var admission featureAdmission
	if access.privateAddition != "" {
		if admission, ok = h.requireFeatureAddition(w, r, prevProject.WorkspaceID, entitlement.FeaturePrivateProjects, access.privateAddition); !ok {
			return
		}
	}
	// Adding a guest to the member list (or naming one lead of a private
	// project) shares the project with it (MUL-9420).
	guestAdmission, ok := h.requireGuestProjectAddition(w, r, prevProject.WorkspaceID, prevProject.ID, access.addIDs)
	if !ok {
		return
	}
	_, leadAgentSet := rawFields["lead_agent_id"]
	_, checkinEnabledSet := rawFields["checkin_enabled"]
	_, checkinIntervalSet := rawFields["checkin_interval_seconds"]
	_, quietSet := rawFields["checkin_quiet_hours"]
	clearQuietHours := quietSet && req.CheckinQuietHours == nil
	_, dailyTimeSet := rawFields["checkin_daily_time"]
	_, instructionsSet := rawFields["checkin_instructions"]
	scheduleSet := checkinEnabledSet || checkinIntervalSet || quietSet || dailyTimeSet
	checkinSet := scheduleSet || instructionsSet
	if checkinSet && !h.allowCheckinWrite(w, r) {
		return
	}
	if quietSet && req.CheckinQuietHours != nil && !req.CheckinQuietHours.Valid() {
		writeError(w, http.StatusBadRequest, "invalid check-in quiet hours")
		return
	}
	if dailyTimeSet && (req.CheckinDailyTime == nil || !req.CheckinDailyTime.Valid()) {
		writeError(w, http.StatusBadRequest, "checkin_daily_time needs a time (HH:MM) and an IANA timezone")
		return
	}
	var instructions pgtype.Text
	if instructionsSet && req.CheckinInstructions != nil {
		text, ok := service.NormalizeProjectCheckinInstructions(sanitizeNullBytes(*req.CheckinInstructions))
		if !ok {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("checkin_instructions is limited to %d characters", service.ProjectCheckinInstructionsMax))
			return
		}
		instructions = pgtype.Text{String: text, Valid: text != ""}
	}
	if (leadAgentSet || checkinSet || req.TriggerLeadKickoff) && !h.requireProjectWorkbenchEnabled(w, r) {
		return
	}
	// Only the private owner may authorize handing existing history to a
	// lead. A task's runtime owner alone does not establish that authority.
	if prevProject.ChatSessionID.Valid && (leadAgentSet || checkinSet) && !h.requireChatOwnerAccess(w, r, userID, workspaceID) {
		return
	}
	var newLeadAgent *db.Agent
	if leadAgentSet && req.LeadAgentID != nil && strings.TrimSpace(*req.LeadAgentID) != "" {
		a, ok := h.validateProjectLeadAgent(w, r, wsUUID, workspaceID, userID, *req.LeadAgentID)
		if !ok {
			return
		}
		newLeadAgent = &a
	}
	if req.ExpectedDescriptionRevision != nil && *req.ExpectedDescriptionRevision < 0 {
		writeError(w, http.StatusBadRequest, "expected_description_revision must be non-negative")
		return
	}
	if checkinIntervalSet {
		if req.CheckinIntervalSeconds == nil || !service.IsValidProjectCheckinInterval(*req.CheckinIntervalSeconds) {
			writeError(w, http.StatusBadRequest, "checkin_interval_seconds must be one of 1800, 3600, 14400, or 86400")
			return
		}
	}
	var project db.Project
	var bindingRes projectWorkbenchBindingResult
	var clearedChatSessionID pgtype.UUID
	var clearedCancelledTasks []db.AgentTaskQueue
	var clearedSupplementSettlement service.ChatSupplementSettlement
	var preparedSwap []service.PreparedChatTaskEnqueue
	if newLeadAgent != nil && prevProject.ChatSessionID.Valid && newLeadAgent.RuntimeID.Valid && h.TaskService != nil {
		if creatorUUID, ok := h.parseUserUUIDOrZero(userID); ok && creatorUUID.Valid {
			if prep, prepErr := h.TaskService.PrepareChatTaskEnqueue(r.Context(), newLeadAgent.ID, creatorUUID); prepErr == nil {
				preparedSwap = append(preparedSwap, prep)
			}
		}
	}
	needsWorkbenchTx := leadAgentSet || checkinSet || (params.DescriptionSet && req.ExpectedDescriptionRevision != nil)
	if !needsWorkbenchTx {
		project, ok = h.writeProjectUpdate(w, r, params, access, userID)
		if !ok {
			return
		}
	} else {
		tx, err := h.TxStarter.Begin(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to start transaction")
			return
		}
		defer tx.Rollback(r.Context())
		qtx := h.Queries.WithTx(tx)

		locked, err := qtx.LockProjectForDescriptionUpdate(r.Context(), db.LockProjectForDescriptionUpdateParams{
			ID:          prevProject.ID,
			WorkspaceID: prevProject.WorkspaceID,
		})
		if err != nil {
			if isNotFound(err) {
				writeError(w, http.StatusNotFound, "project not found")
			} else {
				writeError(w, http.StatusInternalServerError, "failed to lock project")
			}
			return
		}
		if params.DescriptionSet && req.ExpectedDescriptionRevision != nil && locked.DescriptionRevision != *req.ExpectedDescriptionRevision {
			writeProjectDescriptionConflict(w, *req.ExpectedDescriptionRevision, locked.DescriptionRevision, locked.Description.String)
			return
		}
		// The lead and check-in a member writes are their own (MUL-12129).
		creatorUUID, _ := h.parseUserUUIDOrZero(userID)
		chat, err := service.ProjectChatForUser(r.Context(), qtx, locked, creatorUUID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load project chat session")
			return
		}
		if checkinSet && chat.Project.ChannelCheckinUserID.Valid {
			writeErrorCode(w, http.StatusForbidden, "checkin_forbidden", service.ErrCheckinForbidden.Error())
			return
		}
		if checkinSet && newLeadAgent == nil && !chat.IsOriginal() && !chat.Project.ChatSessionID.Valid {
			writeError(w, http.StatusForbidden, "choose your own Lead Agent in this project before managing your check-in")
			return
		}
		updated, err := qtx.UpdateProject(r.Context(), params)
		if err != nil {
			h.writeProjectWriteError(w, r, err, "update")
			return
		}
		if len(access.addIDs) > 0 {
			inserted, err := qtx.AddProjectMembers(r.Context(), db.AddProjectMembersParams{
				ProjectID:   updated.ID,
				WorkspaceID: updated.WorkspaceID,
				UserIds:     access.addIDs,
				AddedBy:     parseUUIDOrInvalid(userID),
			})
			if err != nil {
				writeError(w, http.StatusInternalServerError, "failed to add project members")
				return
			}
			if !h.allProjectMembersExist(w, r, qtx, updated, access.addIDs, inserted) {
				return
			}
		}
		if access.visibility != "" {
			updated, err = qtx.UpdateProjectVisibility(r.Context(), db.UpdateProjectVisibilityParams{
				ID:          updated.ID,
				WorkspaceID: updated.WorkspaceID,
				Visibility:  access.visibility,
			})
			if err != nil {
				writeError(w, http.StatusInternalServerError, "failed to update project visibility")
				return
			}
		}
		if !access.empty() {
			if err := touchProjectSearchIndex(r, qtx, updated); err != nil {
				writeError(w, http.StatusInternalServerError, "failed to update search index")
				return
			}
		}
		chat.Rebase(updated)
		if leadAgentSet {
			if newLeadAgent != nil {
				var bindErr error
				bindingRes, bindErr = h.bindOrSwapProjectLeadAgentTx(r.Context(), qtx, chat, *newLeadAgent, creatorUUID, preparedSwap...)
				if bindErr != nil {
					switch {
					case errors.Is(bindErr, errLeadAgentProjectAccessDenied):
						h.writeDispatchBlocked(w, http.StatusForbidden, ReasonProjectAccessBlocked)
					case errors.Is(bindErr, errProjectChatNotOwner):
						writeError(w, http.StatusForbidden, bindErr.Error())
					default:
						slog.Error("bind or swap project lead agent failed", append(logger.RequestAttrs(r), "error", bindErr)...)
						writeError(w, http.StatusInternalServerError, "failed to update lead agent")
					}
					return
				}
				chat = bindingRes.Chat
			} else {
				// Clearing the Lead Agent archives the bound main chat session
				// first (so terminal supplement settlement never re-queues onto
				// the outgoing Lead), stops active tasks in `project ->
				// chat_session -> agent -> agent_task_queue` lock order, and
				// ends active wakeups post-commit.
				if chat.Project.ChatSessionID.Valid {
					if _, lockErr := qtx.LockChatSessionForDelete(r.Context(), chat.Project.ChatSessionID); lockErr == nil {
						if sess, getErr := qtx.GetChatSession(r.Context(), chat.Project.ChatSessionID); getErr == nil {
							if _, archErr := qtx.SetChatSessionArchived(r.Context(), db.SetChatSessionArchivedParams{
								ID:       sess.ID,
								Archived: true,
							}); archErr != nil && !errors.Is(archErr, pgx.ErrNoRows) {
								writeError(w, http.StatusInternalServerError, "failed to archive project chat session")
								return
							}
							if _, agErr := qtx.GetAgentForClaimUpdate(r.Context(), sess.AgentID); agErr == nil || errors.Is(agErr, pgx.ErrNoRows) {
								if cancelled, cancelErr := qtx.CancelProjectMainChatTasksForLeadClear(r.Context(), sess.ID); cancelErr != nil {
									writeError(w, http.StatusInternalServerError, "failed to cancel active project chat tasks")
									return
								} else if len(cancelled) > 0 {
									for _, t := range cancelled {
										_ = qtx.DeleteHiddenSystemChatInputsForTask(r.Context(), t.ID)
									}
									settlement, settleErr := service.SettleTerminalTaskStateWithSupplementsDeferredAutopilot(r.Context(), qtx, cancelled...)
									if settleErr != nil {
										writeError(w, http.StatusInternalServerError, "failed to settle cancelled tasks")
										return
									}
									clearedCancelledTasks = cancelled
									clearedSupplementSettlement = settlement
								}
								if _, markErr := qtx.MarkPendingReceiptsForLeadClear(r.Context(), sess.ID); markErr != nil {
									writeError(w, http.StatusInternalServerError, "failed to mark pending project chat receipts for lead clear")
									return
								}
							}
							clearedChatSessionID = sess.ID
						} else if !errors.Is(getErr, pgx.ErrNoRows) {
							writeError(w, http.StatusInternalServerError, "failed to load project chat session")
							return
						}
					} else if !errors.Is(lockErr, pgx.ErrNoRows) {
						writeError(w, http.StatusInternalServerError, "failed to lock project chat session")
						return
					}
				}
				if err := chat.SetLead(r.Context(), qtx, pgtype.UUID{}, pgtype.UUID{}); err != nil {
					writeError(w, http.StatusInternalServerError, "failed to clear lead agent")
					return
				}
				if mine := chat.Project; !mine.ChannelCheckinUserID.Valid && (mine.CheckinEnabled || mine.CheckinNextAt.Valid) {
					if err := chat.UpdateCheckinConfig(r.Context(), qtx, db.UpdateProjectCheckinConfigParams{
						CheckinEnabled:         false,
						CheckinIntervalSeconds: projectCheckinIntervalOrDefault(mine.CheckinIntervalSeconds),
						CheckinPausedReason:    pgtype.Text{String: "project_closed", Valid: true},
						CheckinNextAt:          pgtype.Timestamptz{},
					}); err != nil {
						writeError(w, http.StatusInternalServerError, "failed to disable project check-in")
						return
					}
				}
			}
		}
		if instructionsSet {
			// Only the chat owner can see the text, so there must be one.
			if !chat.Project.ChatSessionID.Valid {
				writeError(w, http.StatusBadRequest, "assign a Lead Agent before setting check-in instructions")
				return
			}
			if err := chat.UpdateCheckinInstructions(r.Context(), qtx, instructions); err != nil {
				writeError(w, http.StatusInternalServerError, "failed to update project check-in instructions")
				return
			}
		}
		if scheduleSet {
			var wsQuiet *service.CheckinQuietHours
			if ws, wsErr := qtx.GetWorkspace(r.Context(), updated.WorkspaceID); wsErr == nil {
				wsQuiet = service.ParseWorkspaceAutomationSettings(ws.Settings).QuietHours
			}
			config := checkinConfig(chat.Project, req.CheckinEnabled, req.CheckinIntervalSeconds, req.CheckinDailyTime, req.CheckinQuietHours, clearQuietHours, wsQuiet)
			if config.CheckinEnabled && (!chat.Project.LeadAgentID.Valid || !chat.Project.ChatSessionID.Valid) {
				writeError(w, http.StatusBadRequest, "assign a Lead Agent before enabling proactive check-in")
				return
			}
			if err := chat.UpdateCheckinConfig(r.Context(), qtx, config); err != nil {
				writeError(w, http.StatusInternalServerError, "failed to update project check-in settings")
				return
			}
		}
		// A member's own state is not on the row.
		if chat.IsOriginal() {
			updated = chat.Project
		}
		allCancelled := make([]db.AgentTaskQueue, 0, len(bindingRes.CancelledTasks)+len(clearedCancelledTasks))
		allCancelled = append(allCancelled, bindingRes.CancelledTasks...)
		allCancelled = append(allCancelled, clearedCancelledTasks...)
		if err := service.SettleAutopilotRunsForTerminalTasks(r.Context(), qtx, allCancelled...); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to settle cancelled autopilot runs")
			return
		}
		if err := tx.Commit(r.Context()); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to commit project update")
			return
		}
		if access.visibility != "" {
			slog.Info("project visibility changed", append(logger.RequestAttrs(r),
				"project_id", uuidToString(updated.ID), "visibility", updated.Visibility)...)
		}
		if len(access.addIDs) > 0 {
			h.publishProjectMembersChanged(updated, parseUUIDOrInvalid(userID))
		}
		if access.visibility == projectaccess.VisibilityPrivate {
			h.publishProjectHiddenFromWorkspace(r, updated, userID)
		}
		project = updated
	}
	admission.admitted(r.Context())
	guestAdmission.admitted(r.Context())
	resp := projectToResponse(project)
	h.fillProjectIssueStats(r.Context(), &resp, project)
	resp.ResourceCount = h.loadProjectResourceCount(r.Context(), project.ID)
	h.fillProjectChat(r, &resp, project)
	h.publish(protocol.EventProjectUpdated, workspaceID, "member", userID, map[string]any{"project": h.broadcastProject(r.Context(), resp, project)})
	h.publishProjectWorkbenchBindingEvents(workspaceID, userID, bindingRes)
	if clearedChatSessionID.Valid && h.TaskService != nil {
		if len(clearedCancelledTasks) > 0 {
			h.TaskService.BroadcastCancelledTasks(r.Context(), workspaceID, clearedCancelledTasks)
		}
		h.TaskService.PublishChatSupplementSettlement(r.Context(), clearedSupplementSettlement)
		(&service.ChatWakeupService{Tasks: h.TaskService}).EndForArchivedSession(r.Context(), clearedChatSessionID)
	}
	if req.TriggerLeadKickoff && newLeadAgent != nil && bindingRes.SessionCreated && bindingRes.Session != nil && bindingRes.Chat.IsOriginal() {
		// Only the first chat of a project opens with a status brief. A further
		// member joins work that is already under way (MUL-12129).
		h.tryEnqueueProjectLeadKickoff(r.Context(), project, *newLeadAgent, *bindingRes.Session, nil, true)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) DeleteProject(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	workspaceID := h.resolveWorkspaceID(r)
	idUUID, ok := parseUUIDOrBadRequest(w, id, "project id")
	if !ok {
		return
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	project, err := h.Queries.GetProjectInWorkspace(r.Context(), db.GetProjectInWorkspaceParams{
		ID: idUUID, WorkspaceID: wsUUID,
	})
	if err != nil {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	if !h.requireProjectVisible(w, r, workspaceID, project.ID, http.StatusNotFound, "project not found") {
		return
	}
	if !h.requireProjectDeletion(w, r, project) {
		return
	}
	userID := requestUserID(r)
	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start transaction")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)

	if _, err := qtx.LockProjectForDelete(r.Context(), db.LockProjectForDeleteParams{
		ID:          project.ID,
		WorkspaceID: project.WorkspaceID,
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "project not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to lock project")
		return
	}
	// Deactivate every member's chat with their lead in lock order
	// `project -> chat_session -> agent -> agent_task_queue`: cancel active
	// tasks and archive the session so no background turn or wakeup can
	// continue after the project is gone (MUL-11612). Active chat_wakeups are
	// ended right after commit to preserve `chat_wakeup -> chat_session` order.
	chatIDs, err := service.ProjectChatSessionIDs(r.Context(), qtx, project)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load project chats")
		return
	}
	var archivedChats []db.ChatSession
	var cancelledChatTasks []db.AgentTaskQueue
	cancelledReactionTargets := map[string]*events.ChannelReactionTarget{}
	for _, chatID := range chatIDs {
		if _, err := qtx.LockChatSessionForDelete(r.Context(), chatID); errors.Is(err, pgx.ErrNoRows) {
			continue
		} else if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to lock project chat")
			return
		}
		archived, cancelled, targets, err := closeProjectChatTx(r.Context(), qtx, chatID)
		if err != nil {
			slog.Error("close project chat failed", append(logger.RequestAttrs(r), "chat_session_id", uuidToString(chatID), "error", err)...)
			writeError(w, http.StatusInternalServerError, "failed to close project chat")
			return
		}
		archivedChats = append(archivedChats, archived)
		cancelledChatTasks = append(cancelledChatTasks, cancelled...)
		for id, target := range targets {
			cancelledReactionTargets[id] = target
		}
	}
	if err := qtx.ClearChatSessionProjectByProject(r.Context(), db.ClearChatSessionProjectByProjectParams{
		ProjectID:   project.ID,
		WorkspaceID: project.WorkspaceID,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to clear project chat context")
		return
	}
	// Project-scoped saved views live on the project page; once the project
	// is gone they are unreachable, so they go in the same transaction.
	if err := qtx.DeleteIssueViewsByProjectScope(r.Context(), db.DeleteIssueViewsByProjectScopeParams{
		WorkspaceID: project.WorkspaceID,
		ScopeID:     project.ID,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete project views")
		return
	}
	if err := qtx.DeleteProjectMembersByProject(r.Context(), db.DeleteProjectMembersByProjectParams{
		ProjectID:   project.ID,
		WorkspaceID: project.WorkspaceID,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete project members")
		return
	}
	if err := qtx.DeleteProjectSubscribersByProject(r.Context(), db.DeleteProjectSubscribersByProjectParams{
		ProjectID:   project.ID,
		WorkspaceID: project.WorkspaceID,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete project subscribers")
		return
	}
	// No foreign key detaches issues and autopilots or deletes resources any
	// more (MUL-11572).
	if err := qtx.DetachProjectReferences(r.Context(), db.DetachProjectReferencesParams{
		ProjectID:   project.ID,
		WorkspaceID: project.WorkspaceID,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to detach project references")
		return
	}
	if err := qtx.DeleteProject(r.Context(), db.DeleteProjectParams{
		ID:          project.ID,
		WorkspaceID: project.WorkspaceID,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete project")
		return
	}
	if err := service.SettleAutopilotRunsForTerminalTasks(r.Context(), qtx, cancelledChatTasks...); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to settle project chat autopilot runs")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit project delete")
		return
	}
	if h.TaskService != nil && len(cancelledChatTasks) > 0 {
		h.TaskService.BroadcastCancelledTasks(r.Context(), workspaceID, cancelledChatTasks, cancelledReactionTargets)
	}
	for _, chat := range archivedChats {
		h.chatWakeups().EndForArchivedSession(r.Context(), chat.ID)
		sessionID, status := uuidToString(chat.ID), chat.Status
		// To the chat's owner, who need not be the one deleting the project.
		h.publishChat(protocol.EventChatSessionUpdated, workspaceID, "member", uuidToString(chat.CreatorID), sessionID, protocol.ChatSessionUpdatedPayload{
			ChatSessionID: sessionID,
			Title:         chat.Title,
			Status:        &status,
			UpdatedAt:     timestampToString(chat.UpdatedAt),
		})
	}
	h.publish(protocol.EventProjectDeleted, workspaceID, "member", userID, map[string]any{"project_id": uuidToString(project.ID)})
	w.WriteHeader(http.StatusNoContent)
}

// closeProjectChatTx cancels a project chat's work and archives it. The caller
// holds the project and session row locks.
func closeProjectChatTx(ctx context.Context, qtx *db.Queries, chatID pgtype.UUID) (db.ChatSession, []db.AgentTaskQueue, map[string]*events.ChannelReactionTarget, error) {
	fail := func(step string, err error) (db.ChatSession, []db.AgentTaskQueue, map[string]*events.ChannelReactionTarget, error) {
		return db.ChatSession{}, nil, nil, fmt.Errorf("%s: %w", step, err)
	}
	session, err := qtx.GetChatSession(ctx, chatID)
	if err != nil {
		return fail("load session", err)
	}
	if _, err := qtx.GetAgentForClaimUpdate(ctx, session.AgentID); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fail("lock agent", err)
	}
	cancelled, err := qtx.CancelAgentTasksByChatSession(ctx, session.ID)
	if err != nil {
		return fail("cancel tasks", err)
	}
	if len(cancelled) > 0 {
		ids := make([]pgtype.UUID, 0, len(cancelled))
		for _, t := range cancelled {
			ids = append(ids, t.ID)
		}
		if err := qtx.WithdrawChatTaskSupplementsByTasks(ctx, ids); err != nil {
			return fail("withdraw supplements", err)
		}
	}
	if err := service.SettleTerminalTaskStateDeferredAutopilot(ctx, qtx, cancelled...); err != nil {
		return fail("settle tasks", err)
	}
	for _, t := range cancelled {
		if err := qtx.AdvanceCancelledChatSessionPointer(ctx, t.ID); err != nil {
			return fail("settle session pointer", err)
		}
		if err := qtx.AdvanceCancelledChatSessionAgentState(ctx, t.ID); err != nil {
			return fail("settle agent state", err)
		}
	}
	targets, err := service.CaptureChannelReactionTargets(ctx, qtx, cancelled)
	if err != nil {
		return fail("capture reactions", err)
	}
	if _, err := qtx.CancelPendingAppActionRequestsForChatSession(ctx, db.CancelPendingAppActionRequestsForChatSessionParams{
		WorkspaceID: session.WorkspaceID, ChatSessionID: session.ID,
	}); err != nil {
		return fail("cancel app requests", err)
	}
	archived, err := qtx.SetChatSessionArchived(ctx, db.SetChatSessionArchivedParams{ID: session.ID, Archived: true})
	if err != nil {
		return fail("archive session", err)
	}
	return archived, cancelled, targets, nil
}

// SearchProjectResponse extends ProjectResponse with search metadata.
type SearchProjectResponse struct {
	ProjectResponse
	MatchSource    string  `json:"match_source"`
	MatchedSnippet *string `json:"matched_snippet,omitempty"`
}

// buildProjectSearchQuery builds a dynamic SQL query for project search.
func buildProjectSearchQuery(phrase string, terms []string, includeClosed, includeArchived bool, hiddenProjectIDs ...pgtype.UUID) (string, []any) {
	phrase = strings.ToLower(phrase)
	for i, t := range terms {
		terms[i] = strings.ToLower(t)
	}

	argIdx := 1
	args := []any{}
	nextArg := func(val any) string {
		args = append(args, val)
		s := fmt.Sprintf("$%d", argIdx)
		argIdx++
		return s
	}

	escapedPhrase := escapeLike(phrase)
	phraseParam := foldParam(nextArg(escapedPhrase))
	phraseContains := "'%' || " + phraseParam + " || '%'"
	phraseStartsWith := phraseParam + " || '%'"

	wsParam := nextArg(nil) // workspace_id placeholder

	var termParams []string
	if len(terms) > 1 {
		for _, t := range terms {
			et := escapeLike(t)
			termParams = append(termParams, foldParam(nextArg(et)))
		}
	}

	// --- WHERE clause ---
	var whereParts []string

	// Full phrase match: title or description
	phraseMatch := fmt.Sprintf(
		"(unaccent('unaccent'::regdictionary, LOWER(p.title)) LIKE %s OR unaccent('unaccent'::regdictionary, LOWER(COALESCE(p.description, ''))) LIKE %s)",
		phraseContains, phraseContains,
	)
	whereParts = append(whereParts, phraseMatch)

	// Multi-word AND match
	if len(termParams) > 1 {
		var termConditions []string
		for _, tp := range termParams {
			tc := "'%' || " + tp + " || '%'"
			termConditions = append(termConditions, fmt.Sprintf(
				"(unaccent('unaccent'::regdictionary, LOWER(p.title)) LIKE %s OR unaccent('unaccent'::regdictionary, LOWER(COALESCE(p.description, ''))) LIKE %s)",
				tc, tc,
			))
		}
		whereParts = append(whereParts, "("+strings.Join(termConditions, " AND ")+")")
	}

	whereClause := "(" + strings.Join(whereParts, " OR ") + ")"

	if !includeClosed {
		whereClause += " AND p.status NOT IN ('completed', 'cancelled')"
	}
	if !includeArchived {
		whereClause += " AND p.archived_at IS NULL"
	}

	// --- ORDER BY ranking ---
	var rankCases []string

	// Tier 0: Exact title match
	rankCases = append(rankCases, fmt.Sprintf("WHEN unaccent('unaccent'::regdictionary, LOWER(p.title)) = %s THEN 0", phraseParam))

	// Tier 1: Title starts with phrase
	rankCases = append(rankCases, fmt.Sprintf("WHEN unaccent('unaccent'::regdictionary, LOWER(p.title)) LIKE %s THEN 1", phraseStartsWith))

	// Tier 2: Title contains phrase
	rankCases = append(rankCases, fmt.Sprintf("WHEN unaccent('unaccent'::regdictionary, LOWER(p.title)) LIKE %s THEN 2", phraseContains))

	// Tier 3: Title matches all words (multi-word only)
	if len(termParams) > 1 {
		var titleTerms []string
		for _, tp := range termParams {
			titleTerms = append(titleTerms, fmt.Sprintf("unaccent('unaccent'::regdictionary, LOWER(p.title)) LIKE '%s' || %s || '%s'", "%", tp, "%"))
		}
		rankCases = append(rankCases, fmt.Sprintf("WHEN (%s) THEN 3", strings.Join(titleTerms, " AND ")))
	}

	// Tier 4: Description contains phrase
	rankCases = append(rankCases, fmt.Sprintf("WHEN unaccent('unaccent'::regdictionary, LOWER(COALESCE(p.description, ''))) LIKE %s THEN 4", phraseContains))

	rankExpr := "CASE " + strings.Join(rankCases, " ") + " ELSE 5 END"

	// Cancelled projects are abandoned work. Project search has no other status
	// ranking, and the command palette renders projects above issues, so
	// without this a cancelled project can be the very first row of the result
	// list. Demote ahead of rankExpr, with the same direct-hit exception as
	// issue search (see buildSearchQuery): an exact title means the user is
	// targeting that one project.
	// Archived projects sink below cancelled ones for the same reason: they
	// stay findable, but are rarely what the user is reaching for.
	cancelledRank := fmt.Sprintf(
		"CASE WHEN unaccent('unaccent'::regdictionary, LOWER(p.title)) = %s THEN 0 WHEN p.archived_at IS NOT NULL THEN 2 WHEN p.status = 'cancelled' THEN 1 ELSE 0 END",
		phraseParam,
	)

	// --- match_source expression ---
	matchSourceExpr := fmt.Sprintf(`CASE
		WHEN unaccent('unaccent'::regdictionary, LOWER(p.title)) LIKE %s THEN 'title'
		ELSE 'description'
	END`, phraseContains)

	if len(termParams) > 1 {
		var titleTerms []string
		for _, tp := range termParams {
			titleTerms = append(titleTerms, fmt.Sprintf("unaccent('unaccent'::regdictionary, LOWER(p.title)) LIKE '%s' || %s || '%s'", "%", tp, "%"))
		}
		matchSourceExpr = fmt.Sprintf(`CASE
			WHEN unaccent('unaccent'::regdictionary, LOWER(p.title)) LIKE %s THEN 'title'
			WHEN (%s) THEN 'title'
			ELSE 'description'
		END`,
			phraseContains, strings.Join(titleTerms, " AND "),
		)
	}

	if len(hiddenProjectIDs) > 0 {
		whereClause += fmt.Sprintf(" AND NOT (p.id = ANY(%s::uuid[]))", nextArg(hiddenProjectIDs))
	}

	limitParam := nextArg(nil)
	offsetParam := nextArg(nil)

	query := fmt.Sprintf(`SELECT p.id, p.workspace_id, p.title, p.description, p.icon,
		p.status, p.priority, p.lead_type, p.lead_id,
		p.start_date, p.due_date,
		p.created_at, p.updated_at, p.visibility, p.creator_type, p.creator_id,
		p.archived_at, p.archived_by_type, p.archived_by_id,
		%s AS match_source
	FROM project p
	WHERE p.workspace_id = %s AND %s
	ORDER BY %s, %s, p.updated_at DESC
	LIMIT %s OFFSET %s`,
		matchSourceExpr,
		wsParam,
		whereClause,
		cancelledRank,
		rankExpr,
		limitParam,
		offsetParam,
	)

	return query, args
}

func (h *Handler) SearchProjects(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	workspaceID := h.resolveWorkspaceID(r)

	q := r.URL.Query().Get("q")
	if q == "" {
		writeError(w, http.StatusBadRequest, "q parameter is required")
		return
	}

	limit := 20
	offset := 0
	if l := r.URL.Query().Get("limit"); l != "" {
		if v, err := strconv.Atoi(l); err == nil && v > 0 {
			limit = v
		}
	}
	if limit > 50 {
		limit = 50
	}
	if o := r.URL.Query().Get("offset"); o != "" {
		if v, err := strconv.Atoi(o); err == nil && v >= 0 {
			offset = v
		}
	}

	includeClosed := r.URL.Query().Get("include_closed") == "true"
	includeArchived := r.URL.Query().Get("include_archived") == "true"

	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace_id")
	if !ok {
		return
	}
	terms := splitSearchTerms(q)

	hidden, ok := h.requestHiddenProjects(w, r, workspaceID)
	if !ok {
		return
	}
	sqlQuery, args := buildProjectSearchQuery(q, terms, includeClosed, includeArchived, hidden.Param()...)
	args[1] = wsUUID
	args[len(args)-2] = limit
	args[len(args)-1] = offset

	type projectSearchRow struct {
		project     db.Project
		matchSource string
	}

	var results []projectSearchRow
	err := runSearchQuery(ctx, h.TxStarter, sqlQuery, args, func(rows pgx.Rows) error {
		for rows.Next() {
			var row projectSearchRow
			if err := rows.Scan(
				&row.project.ID,
				&row.project.WorkspaceID,
				&row.project.Title,
				&row.project.Description,
				&row.project.Icon,
				&row.project.Status,
				&row.project.Priority,
				&row.project.LeadType,
				&row.project.LeadID,
				&row.project.StartDate,
				&row.project.DueDate,
				&row.project.CreatedAt,
				&row.project.UpdatedAt,
				&row.project.Visibility,
				&row.project.CreatorType,
				&row.project.CreatorID,
				&row.project.ArchivedAt,
				&row.project.ArchivedByType,
				&row.project.ArchivedByID,
				&row.matchSource,
			); err != nil {
				return fmt.Errorf("scan: %w", err)
			}
			results = append(results, row)
		}
		return rows.Err()
	})
	if err != nil {
		if writeQueryCancellation(w, r, err) {
			return
		}
		// Statement-timeout surfaces as SQLSTATE 57014 — same
		// fail-fast contract as SearchIssues (see runSearchQuery).
		if isSearchStatementTimeout(err) {
			slog.Warn("search projects timed out",
				"workspace_id", workspaceID,
				"query", q,
				"timeout", searchStatementTimeout)
			writeError(w, http.StatusServiceUnavailable, "search timed out; please refine your query or try again")
			return
		}
		slog.Warn("search projects failed", "error", err, "workspace_id", workspaceID, "query", q)
		writeError(w, http.StatusInternalServerError, "failed to search projects")
		return
	}
	if writeQueryCancellation(w, r, ctx.Err()) {
		return
	}

	// Batch-fetch issue stats and resource counts
	statsMap := map[string]db.GetProjectIssueStatsRow{}
	resourceCountMap := make(map[string]int64)
	if len(results) > 0 {
		projectIDs := make([]pgtype.UUID, len(results))
		for i, r := range results {
			projectIDs[i] = r.project.ID
		}
		statsMap = h.loadProjectIssueStatsMap(ctx, wsUUID, projectIDs)
		counts, err := h.Queries.GetProjectResourceCounts(ctx, projectIDs)
		if err == nil {
			for _, c := range counts {
				resourceCountMap[uuidToString(c.ProjectID)] = c.ResourceCount
			}
		}
	}

	projects := make([]db.Project, len(results))
	personal := make([]ProjectResponse, len(results))
	for i, row := range results {
		projects[i] = row.project
		personal[i] = projectToResponse(row.project)
	}
	h.fillProjectChats(r, personal, projects)
	resp := make([]SearchProjectResponse, len(results))
	for i, row := range results {
		pr := personal[i]
		if s, ok := statsMap[pr.ID]; ok {
			applyProjectIssueStats(&pr, row.project.UpdatedAt, s)
		}
		pr.ResourceCount = resourceCountMap[pr.ID]
		spr := SearchProjectResponse{
			ProjectResponse: pr,
			MatchSource:     row.matchSource,
		}
		if row.matchSource == "description" {
			desc := ""
			if row.project.Description.Valid {
				desc = row.project.Description.String
			}
			if desc != "" {
				snippet := extractSnippet(desc, q)
				spr.MatchedSnippet = &snippet
			}
		}
		resp[i] = spr
	}

	if writeQueryCancellation(w, r, ctx.Err()) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"projects": resp,
	})
}

// checkinConfig also schedules idle resumes. Omitted preferences survive older clients.
func checkinConfig(p db.Project, enabled *bool, interval *int32, daily *service.CheckinDailyTime, hours *service.CheckinQuietHours, clearQuietHours bool, wsQuiet *service.CheckinQuietHours) db.UpdateProjectCheckinConfigParams {
	now := time.Now().UTC()
	cfg := db.UpdateProjectCheckinConfigParams{
		ID:                     p.ID,
		WorkspaceID:            p.WorkspaceID,
		CheckinEnabled:         p.CheckinEnabled,
		CheckinIntervalSeconds: projectCheckinIntervalOrDefault(p.CheckinIntervalSeconds),
		CheckinDailyTime:       daily.JSON(),
		CheckinQuietHours:      hours.JSON(),
		CheckinQuietHoursClear: clearQuietHours,
		CheckinLastActivityAt:  pgtype.Timestamptz{Time: now, Valid: true},
	}
	if enabled != nil {
		cfg.CheckinEnabled = *enabled
	}
	if interval != nil {
		cfg.CheckinIntervalSeconds = *interval
	}
	if !cfg.CheckinEnabled {
		if enabled == nil {
			cfg.CheckinPausedReason = p.CheckinPausedReason
		}
		return cfg
	}
	dailyTime := cfg.CheckinDailyTime
	if daily == nil {
		dailyTime = p.CheckinDailyTime
	}
	candidate := service.NextProjectCheckin(cfg.CheckinIntervalSeconds, dailyTime, now, now)
	window, _ := service.ResolveEffectiveQuietHours(p.CheckinQuietHours, wsQuiet)
	if clearQuietHours {
		window, _ = service.ResolveEffectiveQuietHours(nil, wsQuiet)
	} else if hours != nil {
		// Turning quiet hours on must not delay an already legitimate slot.
		sameCadence := p.CheckinEnabled && daily == nil && cfg.CheckinIntervalSeconds == p.CheckinIntervalSeconds
		if hours.Enabled && !window.Enabled && sameCadence && p.CheckinNextAt.Valid && p.CheckinNextAt.Time.After(now) {
			candidate = p.CheckinNextAt.Time
		}
		window = *hours
	}
	cfg.CheckinNextAt = pgtype.Timestamptz{Time: window.Next(candidate), Valid: true}
	return cfg
}
