package service

import (
	"context"
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/featureflag"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const (
	ProjectCheckinInterval30m   int32 = 30 * 60
	ProjectCheckinInterval1h    int32 = 60 * 60
	ProjectCheckinInterval4h    int32 = 4 * 60 * 60
	ProjectCheckinIntervalDaily int32 = 24 * 60 * 60

	ProjectCheckinDefaultInterval = ProjectCheckinInterval4h
	ProjectCheckinIdleWindow      = 5 * 24 * time.Hour
	projectCheckinStallWindow     = 2 * time.Hour
	projectCheckinBusyDefer       = 2 * time.Minute
	projectCheckinTickLimit       = 50
	projectCheckinNoteMax         = 500
	projectCheckinBriefMax        = 4000
)

var (
	ErrProjectCheckinInput = errors.New("invalid project check-in")
	ErrCheckinForbidden    = errors.New("project check-in not permitted")
	ErrCheckinBusy         = errors.New("project conversation is busy")
	ErrCheckinOffline      = errors.New("Lead Agent is offline")
	ErrCheckinUnavailable  = errors.New("project conversation is inactive")
)

// IsValidProjectCheckinInterval reports whether seconds is one of the
// supported Project Proactive Check-in cadence presets.
func IsValidProjectCheckinInterval(seconds int32) bool {
	switch seconds {
	case ProjectCheckinInterval30m,
		ProjectCheckinInterval1h,
		ProjectCheckinInterval4h,
		ProjectCheckinIntervalDaily:
		return true
	default:
		return false
	}
}

// ProjectCheckinService shares one review turn between the scheduler and
// the conversation owner. Only the scheduler sleeps on idle projects and
// skips unchanged input. Both paths support a silent completion.
type ProjectCheckinService struct {
	Tasks        *TaskService
	FeatureFlags *featureflag.Service
	now          func() time.Time
}

func (s *ProjectCheckinService) featureFlags() *featureflag.Service {
	if s.FeatureFlags != nil {
		return s.FeatureFlags
	}
	if s.Tasks != nil {
		return s.Tasks.FeatureFlags
	}
	return nil
}

func (s *ProjectCheckinService) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// Tick evaluates due project check-ins once.
func (s *ProjectCheckinService) Tick(ctx context.Context) error {
	if s.Tasks == nil || s.Tasks.Queries == nil {
		return nil
	}
	ids, err := s.Tasks.Queries.ListDueProjectCheckinIDs(ctx, projectCheckinTickLimit)
	if err != nil {
		return err
	}
	// The due check-ins on the project rows are the ones of the projects'
	// original chats. Every other member's are read on their own, so neither
	// batch can starve the other.
	members, err := s.Tasks.Queries.ListDueProjectMemberChatCheckins(ctx, projectCheckinTickLimit)
	if err != nil {
		return err
	}
	due := make([]db.ListDueProjectMemberChatCheckinsRow, 0, len(ids)+len(members))
	for _, id := range ids {
		due = append(due, db.ListDueProjectMemberChatCheckinsRow{ProjectID: id})
	}
	for _, d := range append(due, members...) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.evaluate(ctx, d.ProjectID, d.UserID, nil); err != nil {
			slog.Warn("project checkin: evaluation failed",
				"project_id", util.UUIDToString(d.ProjectID),
				"error", err,
			)
		}
	}
	return nil
}

type projectCheckinChangeSummary struct {
	Manual              bool
	ChangedIssues       []string
	NewComments         int64
	ResourcesMoved      bool
	OverviewMoved       bool
	StalledIssues       []string
	RelevantIssueIDs    []pgtype.UUID
	InboxNeedsMeIssues  []string
	SilentOnSelfHandled bool
	HasAnyChange        bool
	OverviewHash        string
	ResourcesHash       string
	Instructions        string
	MemberLanguageLabel string
	PreviousBrief       string
	PreviousBriefAt     time.Time
}

// A check-in is a single chat turn, including any runtime retries. Only the
// conversation owner can see its result. Do not put message IDs or task errors
// in the shared project response.
type ProjectCheckinStatus struct {
	Status        string     `json:"status"`
	FailureReason string     `json:"failure_reason,omitempty"`
	Manual        bool       `json:"manual"`
	At            *time.Time `json:"at,omitempty"`
	MessageID     string     `json:"message_id,omitempty"`
	Brief         string     `json:"brief,omitempty"`
	NextAt        *time.Time `json:"next_at,omitempty"`
	Quiet         bool       `json:"quiet,omitempty"`
	QuietBoundary *time.Time `json:"quiet_boundary,omitempty"`
	Overdue       bool       `json:"overdue"`
	// Instructions is the owner's own text, empty while the default applies.
	Instructions        string `json:"instructions"`
	DefaultInstructions string `json:"default_instructions,omitempty"`
}

// Save the upper bound of the scan on the input owner, not on the project.
// Completion may happen long after other project edits have arrived.
type checkinSnapshot struct {
	ProjectCheckin  bool      `json:"project_checkin"`
	ProjectID       string    `json:"project_id"`
	Manual          bool      `json:"manual"`
	IsolatedSession bool      `json:"isolated_session,omitempty"`
	ScannedAt       time.Time `json:"scanned_at"`
	OverviewHash    string    `json:"overview_hash"`
	ResourcesHash   string    `json:"resources_hash"`
}

func latestProjectCheckin(ctx context.Context, q *db.Queries, p db.Project, wsQuiet *CheckinQuietHours, now time.Time) (ProjectCheckinStatus, checkinSnapshot, error) {
	state := ProjectCheckinStatus{Status: "idle"}
	if p.CheckinEnabled && p.CheckinNextAt.Valid {
		state.NextAt = &p.CheckinNextAt.Time
		effHours, _ := ResolveEffectiveQuietHours(p.CheckinQuietHours, wsQuiet)
		if quiet, boundary := effHours.Boundary(now); !boundary.IsZero() {
			state.Quiet = quiet
			state.QuietBoundary = &boundary
			if quiet && !state.NextAt.After(now) {
				state.NextAt = &boundary
			}
		}
		state.Overdue = !state.NextAt.After(now)
	}
	var snapshot checkinSnapshot
	if !p.CheckinLastTaskID.Valid {
		return state, snapshot, nil
	}
	row, err := q.GetProjectCheckinRun(ctx, db.GetProjectCheckinRunParams{TaskID: p.CheckinLastTaskID, ChatSessionID: p.ChatSessionID})
	if errors.Is(err, pgx.ErrNoRows) {
		return state, snapshot, nil
	}
	if err != nil {
		return state, snapshot, err
	}
	if len(row.Context) > 0 {
		if err := json.Unmarshal(row.Context, &snapshot); err != nil {
			return state, snapshot, err
		}
	}
	state.Manual = snapshot.Manual
	state.At = &row.CreatedAt.Time
	if row.CompletedAt.Valid {
		state.At = &row.CompletedAt.Time
	}
	switch row.Status {
	case "completed":
		state.Status = "silent"
		if row.MessageID.Valid {
			state.Status = "reported"
			state.MessageID = util.UUIDToString(row.MessageID)
		}
	case "failed":
		state.Status = "failed"
		state.FailureReason = row.FailureReason.String
		switch row.FailureReason.String {
		case "network", "daemon_disconnected", "runtime_offline":
			state.Status = "offline"
		case "timeout":
			state.Status = "timeout"
		}
	case "cancelled":
		state.Status = "cancelled"
	default:
		state.Status = "running"
	}
	return state, snapshot, nil
}

type checkinRequest struct {
	workspaceID, userID pgtype.UUID
	preferredLocales    []string
	readOnly            bool
	state               ProjectCheckinStatus
}

// ProjectCheckin reads the current turn or starts (or joins) one on demand.
// Both paths recheck the session owner and the actual Lead before exposing any state.
// acceptLanguage (and any extra fallback locales, e.g. the multica-locale cookie)
// picks the default instructions' and fallback language for an owner who has not
// saved one on their profile.
func (s *ProjectCheckinService) ProjectCheckin(ctx context.Context, workspaceID, projectID, userID pgtype.UUID, acceptLanguage string, run bool, extraLocales ...string) (ProjectCheckinStatus, error) {
	locales := make([]string, 0, len(extraLocales)+1)
	for _, l := range extraLocales {
		if trimmed := strings.TrimSpace(l); trimmed != "" {
			locales = append(locales, trimmed)
		}
	}
	if trimmed := strings.TrimSpace(acceptLanguage); trimmed != "" {
		locales = append(locales, trimmed)
	}
	req := checkinRequest{workspaceID: workspaceID, userID: userID, preferredLocales: locales, readOnly: !run}
	err := s.evaluate(ctx, projectID, userID, &req)
	return req.state, err
}

// evaluate runs or reads one person's check-in. An unset userID means the one
// on the project row.
func (s *ProjectCheckinService) evaluate(ctx context.Context, projectID, userID pgtype.UUID, req *checkinRequest) error {
	if s.Tasks == nil || s.Tasks.TxStarter == nil {
		return ErrCheckinUnavailable
	}
	manual := req != nil
	readOnly := manual && req.readOnly
	var enqueuedTask db.AgentTaskQueue
	var chat ProjectChat
	var chatOwnerID pgtype.UUID
	var shouldBroadcast bool

	err := s.inTx(ctx, func(tx pgx.Tx, qtx *db.Queries) error {
		// Serialize starts with the scheduler and human sends, in the standard
		// project -> chat_session -> agent -> task order. Polls need no row locks.
		var proj db.Project
		var err error
		if readOnly {
			proj, err = qtx.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{ID: projectID, WorkspaceID: req.workspaceID})
		} else {
			proj, err = qtx.LockProjectForCheckin(ctx, projectID)
		}
		if errors.Is(err, pgx.ErrNoRows) && !manual {
			return nil
		}
		if err != nil {
			return err
		}
		if manual && (!req.userID.Valid || proj.WorkspaceID != req.workspaceID) {
			return ErrCheckinForbidden
		}
		chat = ProjectChat{Project: proj}
		if userID.Valid {
			chat, err = ProjectChatForUser(ctx, qtx, proj, userID)
			if err != nil {
				return err
			}
			if !manual && chat.IsOriginal() {
				return nil
			}
			// The project may be another member's private one. Without a chat of
			// their own the caller learns nothing about it.
			if manual && !chat.IsOriginal() && !chat.Project.ChatSessionID.Valid {
				return ErrCheckinForbidden
			}
			proj = chat.Project
		}
		// A channel schedule belongs to its original destination. Keep it
		// dormant, including its instructions and manual run controls.
		if proj.ChannelCheckinUserID.Valid {
			if manual {
				return ErrCheckinForbidden
			}
			return nil
		}
		now := s.clock()
		if !manual && (!proj.CheckinEnabled || !proj.CheckinNextAt.Valid || proj.CheckinNextAt.Time.After(now)) {
			return nil
		}

		nextSlot := func(anchor time.Time) pgtype.Timestamptz {
			return pgtype.Timestamptz{Time: NextProjectCheckin(proj.CheckinIntervalSeconds, proj.CheckinDailyTime, anchor, now), Valid: true}
		}
		// Manual runs never move the timer, clear an overdue slot or wake an
		// idle schedule. Only a scheduler evaluation consumes a due slot.
		result := db.RecordProjectCheckinResultParams{
			ID: proj.ID, CheckinEnabled: proj.CheckinEnabled, CheckinPausedReason: proj.CheckinPausedReason,
			CheckinNextAt: proj.CheckinNextAt, CheckinLastCheckedAt: proj.CheckinLastCheckedAt,
			CheckinLastOutcome: proj.CheckinLastOutcome, CheckinLastNote: proj.CheckinLastNote,
		}
		if !manual {
			result.CheckinNextAt = nextSlot(now)
		}
		var wsSettings WorkspaceAutomationSettings
		if ws, wsErr := qtx.GetWorkspace(ctx, proj.WorkspaceID); wsErr == nil {
			wsSettings = ParseWorkspaceAutomationSettings(ws.Settings)
		} else {
			wsSettings = ParseWorkspaceAutomationSettings(nil)
		}
		hours, _ := ResolveEffectiveQuietHours(proj.CheckinQuietHours, wsSettings.QuietHours)
		record := func(outcome, note string) error {
			if !manual && result.CheckinNextAt.Valid {
				result.CheckinNextAt.Time = hours.Next(result.CheckinNextAt.Time)
			}
			if outcome != "" {
				result.CheckinLastOutcome = pgtype.Text{String: outcome, Valid: true}
				result.CheckinLastNote = pgtype.Text{String: note, Valid: true}
				shouldBroadcast = true
			}
			return chat.recordCheckinResult(ctx, qtx, result)
		}
		pause := func(reason, outcome, note string) error {
			if manual {
				if reason == "permission_revoked" {
					return ErrCheckinForbidden
				}
				return ErrCheckinUnavailable
			}
			result.CheckinEnabled = false
			result.CheckinPausedReason = pgtype.Text{String: reason, Valid: true}
			result.CheckinNextAt = pgtype.Timestamptz{}
			return record(outcome, note)
		}
		wsCtx := featureflag.WithEvalContext(ctx, featureflag.EvalContext{WorkspaceID: util.UUIDToString(proj.WorkspaceID)})
		if !featureflags.ProjectWorkbenchEnabled(wsCtx, s.featureFlags()) {
			if manual {
				return ErrCheckinForbidden
			}
			return record("", "")
		}
		if proj.ArchivedAt.Valid || proj.Status == "completed" || proj.Status == "cancelled" || !proj.LeadAgentID.Valid || !proj.ChatSessionID.Valid {
			return pause("project_closed", "paused_closed", "Project archived or closed")
		}

		// A delayed tick may have crossed into quiet hours. Leave the scan
		// watermark and last outcome intact, including changes made overnight.
		if !manual {
			if quiet, end := hours.Boundary(now); quiet {
				result.CheckinNextAt.Time = end
				return record("", "")
			}
		}
		loadSession := qtx.LockChatSessionForEnqueue
		if readOnly {
			loadSession = qtx.GetChatSession
		}
		session, err := loadSession(ctx, proj.ChatSessionID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && (session.Status != "active" || !session.IsProjectMain || session.WorkspaceID != proj.WorkspaceID || session.ProjectID != proj.ID || session.AgentID != proj.LeadAgentID)) {
			return pause("session_archived", "paused_closed", "Project chat session is inactive")
		}
		if err != nil {
			return err
		}
		chatOwnerID = session.CreatorID
		if manual && session.CreatorID != req.userID {
			return ErrCheckinForbidden
		}
		loadAgent := qtx.GetAgentForClaimUpdate
		if readOnly {
			loadAgent = qtx.GetAgent
		}
		agent, err := loadAgent(ctx, session.AgentID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && agent.WorkspaceID != proj.WorkspaceID) {
			return pause("project_closed", "paused_closed", "Lead Agent no longer exists")
		}
		if err != nil {
			return err
		}
		allowed, err := memberMayInvokeAgent(ctx, qtx, agent, session.CreatorID, proj.WorkspaceID)
		if err != nil {
			return err
		}
		if !allowed {
			return pause("permission_revoked", "paused_permission", "Lead Agent invocation permission revoked")
		}
		if proj.Visibility == projectaccess.VisibilityPrivate {
			principals := []pgtype.UUID{session.CreatorID}
			if agent.OwnerID.Valid {
				principals = append(principals, agent.OwnerID)
			}
			hidden, err := projectaccess.ForPrincipals(ctx, qtx, proj.WorkspaceID, principals...)
			if err != nil {
				return err
			}
			if !hidden.CanSeeProject(proj.ID) {
				return pause("permission_revoked", "paused_permission", "Private project access revoked")
			}
		}

		state, snapshot, err := latestProjectCheckin(ctx, qtx, proj, wsSettings.QuietHours, now)
		if err != nil {
			return err
		}
		owner, err := qtx.GetUser(ctx, session.CreatorID)
		if err != nil {
			return err
		}
		// Priority: saved user.language first, then live HTTP locale hints
		// (multica-locale cookie, Accept-Language) on manual requests.
		// Approved zero-migration boundary (MUL-12442 Option B): we never write
		// browser-inferred headers into global "user".language, so a background
		// scheduled tick with no saved user.language has no HTTP locale signal
		// and falls back to English only when the chat has no conversation
		// language basis yet.
		var localePrefs []string
		if lang := strings.TrimSpace(owner.Language.String); lang != "" {
			localePrefs = append(localePrefs, lang)
		}
		if manual && req != nil {
			localePrefs = append(localePrefs, req.preferredLocales...)
		}
		defaultInstructions := defaultCheckinInstructions(localePrefs...)
		memberLanguageLabel := ""
		if len(localePrefs) > 0 {
			_, memberLanguageLabel = ResolveSupportedUILocale(localePrefs...)
		}
		if manual {
			req.state = state
			req.state.Instructions = proj.CheckinInstructions.String
			req.state.DefaultInstructions = defaultInstructions
		} else if state.Manual {
			// Catch up on one missed slot without shifting the recurring
			// cadence by the duration of the owner's review.
			result.CheckinNextAt = nextSlot(proj.CheckinNextAt.Time)
		}
		// Read the original reply only when the owner opens the panel. Even a
		// long conversation needs neither page walking nor a duplicate message.
		if readOnly && state.Status == "reported" {
			msg, err := qtx.GetChatMessage(ctx, util.MustParseUUID(state.MessageID))
			if err != nil {
				return err
			}
			req.state.Brief = msg.Content
		}
		if readOnly || state.Status == "running" {
			return nil
		}

		var busy bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM agent_task_queue
			WHERE chat_session_id = $1 AND status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred'))`,
			proj.ChatSessionID).Scan(&busy); err != nil {
			return err
		}
		if busy {
			if manual {
				return ErrCheckinBusy
			}
			result.CheckinNextAt = pgtype.Timestamptz{Time: now.Add(projectCheckinBusyDefer), Valid: true}
			return record("", "")
		}

		if !manual && now.Sub(s.resolveLastActivity(ctx, tx, proj)) >= ProjectCheckinIdleWindow {
			var activeIssueTasks int64
			if err := tx.QueryRow(ctx, `
				SELECT COUNT(*) FROM agent_task_queue t
				JOIN issue i ON i.id = t.issue_id
				WHERE i.workspace_id = $1 AND i.project_id = $2
				  AND t.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory')`,
				proj.WorkspaceID, proj.ID,
			).Scan(&activeIssueTasks); err != nil {
				return err
			}
			if activeIssueTasks == 0 {
				return pause("idle_paused", "paused_idle", "Paused after 5 days without activity")
			}
		}

		// Fold a successful snapshot into the next scan under the project
		// lock. No terminal callback takes the project lock in reverse order.
		// Failed/cancelled turns and the silent CLI signal alone never count.
		if (state.Status == "silent" || state.Status == "reported") && snapshot.ScannedAt.After(proj.CheckinLastCheckedAt.Time) {
			proj.CheckinLastCheckedAt = pgtype.Timestamptz{Time: snapshot.ScannedAt, Valid: true}
			proj.CheckinLastOverviewHash = pgtype.Text{String: snapshot.OverviewHash, Valid: true}
			proj.CheckinLastResourcesHash = pgtype.Text{String: snapshot.ResourcesHash, Valid: true}
		}
		since := proj.CreatedAt.Time
		if proj.CheckinLastCheckedAt.Valid && proj.CheckinLastCheckedAt.Time.After(since) {
			since = proj.CheckinLastCheckedAt.Time
		}
		changes, err := s.precheckChanges(ctx, tx, proj, since, now)
		if err != nil {
			return err
		}
		if !manual && !changes.HasAnyChange {
			result.CheckinLastCheckedAt = pgtype.Timestamptz{Time: now, Valid: true}
			result.CheckinLastOverviewHash = pgtype.Text{String: changes.OverviewHash, Valid: true}
			result.CheckinLastResourcesHash = pgtype.Text{String: changes.ResourcesHash, Valid: true}
			return record("skipped_no_change", "No changes, skipped")
		}

		var online bool
		if !agent.ArchivedAt.Valid && agent.RuntimeID.Valid {
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM agent_runtime WHERE id=$1 AND status='online')`, agent.RuntimeID).Scan(&online); err != nil {
				return err
			}
		}
		if !online {
			if manual {
				return ErrCheckinOffline
			}
			return record("skipped_offline", "Lead Agent offline or unavailable, skipped")
		}

		changes.Manual = manual
		if !manual && wsSettings.CheckinDedupeInbox && session.CreatorID.Valid && len(changes.RelevantIssueIDs) > 0 {
			needsMe, err := s.listInboxNeedsMeIssuesForCheckin(
				ctx, tx, qtx, proj.WorkspaceID, proj.ID, session.CreatorID, changes.RelevantIssueIDs, now,
			)
			if err != nil {
				return err
			}
			changes.InboxNeedsMeIssues = needsMe
		}
		changes.Instructions = proj.CheckinInstructions.String
		if changes.Instructions == "" {
			changes.Instructions = defaultInstructions
		}
		changes.MemberLanguageLabel = memberLanguageLabel
		// The turn starts in a fresh session, so hand it the last brief.
		brief, err := qtx.GetLastProjectCheckinBrief(ctx, proj.ChatSessionID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err == nil {
			changes.PreviousBrief = truncateRunes(brief.Content, projectCheckinBriefMax)
			changes.PreviousBriefAt = brief.CreatedAt.Time
		}
		changes.SilentOnSelfHandled = wsSettings.SilentOnSelfHandled && !manual
		prompt := buildProjectCheckinPrompt(proj, changes, now)
		ctxMeta, err := json.Marshal(checkinSnapshot{
			ProjectCheckin:  true,
			ProjectID:       util.UUIDToString(proj.ID),
			Manual:          manual,
			IsolatedSession: true,
			ScannedAt:       now,
			OverviewHash:    changes.OverviewHash,
			ResourcesHash:   changes.ResourcesHash,
		})
		if err != nil {
			return err
		}
		task, err := s.Tasks.EnqueueAutomatedChatTurnTx(ctx, qtx, AutomatedChatTurnParams{
			ChatSessionID:     proj.ChatSessionID,
			RequesterID:       session.CreatorID,
			Content:           prompt,
			MessageKind:       protocol.ChatMessageKindProjectCheckin,
			TaskContext:       ctxMeta,
			Priority:          1,
			ForceFreshSession: true,
		})
		if err != nil {
			return err
		}
		enqueuedTask = task
		if manual {
			req.state.Status = "running"
			req.state.Manual = true
			req.state.At = &task.CreatedAt.Time
			req.state.MessageID = ""
			req.state.FailureReason = ""
		}
		result.CheckinLastTaskID = task.ID
		result.CheckinLastCheckedAt = proj.CheckinLastCheckedAt
		result.CheckinLastOverviewHash = proj.CheckinLastOverviewHash
		result.CheckinLastResourcesHash = proj.CheckinLastResourcesHash
		return record("triggered", "Reviewing project")
	})
	if err != nil {
		return err
	}
	if enqueuedTask.ID.Valid {
		s.Tasks.FinalizeAutomatedChatTurnEnqueue(ctx, enqueuedTask)
		// Pre-warm the fallback summary asynchronously when an isolated
		// check-in is enqueued so cold-start claims never block on the assist
		// LLM (MUL-12506).
		s.Tasks.PrepareProjectChatFallbackSummaryAsync(enqueuedTask.ChatSessionID)
		slog.Info("project checkin triggered",
			"project_id", util.UUIDToString(projectID),
			"task_id", util.UUIDToString(enqueuedTask.ID),
		)
	}
	if shouldBroadcast {
		s.publishCheckinChanged(chat.Project, chatOwnerID, "system")
	}
	return nil
}

// publishCheckinChanged tells the chat's owner, and nobody else, that their
// check-in moved.
func (s *ProjectCheckinService) publishCheckinChanged(p db.Project, ownerID pgtype.UUID, actorType string) {
	if s.Tasks.Bus == nil || !p.ID.Valid || !ownerID.Valid {
		return
	}
	s.Tasks.Bus.Publish(events.Event{
		Type:                protocol.EventProjectUpdated,
		WorkspaceID:         util.UUIDToString(p.WorkspaceID),
		ActorType:           actorType,
		MemberPrivateUserID: util.UUIDToString(ownerID),
		Payload:             map[string]any{"project_id": util.UUIDToString(p.ID)},
	})
}

func (s *ProjectCheckinService) resolveLastActivity(ctx context.Context, tx pgx.Tx, proj db.Project) time.Time {
	latest := proj.CreatedAt.Time
	if proj.CheckinLastActivityAt.Valid && proj.CheckinLastActivityAt.Time.After(latest) {
		latest = proj.CheckinLastActivityAt.Time
	}
	if proj.OverviewUpdatedAt.Valid && proj.OverviewUpdatedAt.Time.After(latest) {
		latest = proj.OverviewUpdatedAt.Time
	}
	if proj.ResourcesUpdatedAt.Valid && proj.ResourcesUpdatedAt.Time.After(latest) {
		latest = proj.ResourcesUpdatedAt.Time
	}
	var maxIssueAt pgtype.Timestamptz
	_ = tx.QueryRow(ctx, `SELECT MAX(GREATEST(updated_at, last_activity_at)) FROM issue WHERE workspace_id = $1 AND project_id = $2`, proj.WorkspaceID, proj.ID).Scan(&maxIssueAt)
	if maxIssueAt.Valid && maxIssueAt.Time.After(latest) {
		latest = maxIssueAt.Time
	}
	if proj.ChatSessionID.Valid {
		var maxHumanMsgAt pgtype.Timestamptz
		_ = tx.QueryRow(ctx, `
			SELECT MAX(created_at) FROM chat_message
			WHERE chat_session_id = $1 AND role = 'user' AND message_kind = 'message'`,
			proj.ChatSessionID,
		).Scan(&maxHumanMsgAt)
		if maxHumanMsgAt.Valid && maxHumanMsgAt.Time.After(latest) {
			latest = maxHumanMsgAt.Time
		}
	}
	return latest
}

func (s *ProjectCheckinService) precheckChanges(
	ctx context.Context,
	tx pgx.Tx,
	proj db.Project,
	since time.Time,
	now time.Time,
) (projectCheckinChangeSummary, error) {
	var out projectCheckinChangeSummary
	seenIssueIDs := make(map[string]struct{})
	addRelevantIssue := func(id pgtype.UUID) {
		if !id.Valid {
			return
		}
		key := util.UUIDToString(id)
		if _, exists := seenIssueIDs[key]; !exists {
			seenIssueIDs[key] = struct{}{}
			out.RelevantIssueIDs = append(out.RelevantIssueIDs, id)
		}
	}

	rows, err := tx.Query(ctx, `
		SELECT i.id, ws.issue_prefix||'-'||i.number, i.title, i.status
		FROM issue i
		JOIN workspace ws ON ws.id = i.workspace_id
		WHERE i.workspace_id = $1 AND i.project_id = $2
		  AND GREATEST(i.updated_at, i.last_activity_at) > $3
		ORDER BY GREATEST(i.updated_at, i.last_activity_at) DESC
		LIMIT 20`,
		proj.WorkspaceID, proj.ID, since,
	)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var id pgtype.UUID
		var ident, title, status string
		if err := rows.Scan(&id, &ident, &title, &status); err != nil {
			rows.Close()
			return out, err
		}
		addRelevantIssue(id)
		out.ChangedIssues = append(out.ChangedIssues, fmt.Sprintf("%s (%s): %s", ident, status, truncateRunes(title, 80)))
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}

	if err := tx.QueryRow(ctx, `
		SELECT COUNT(*) FROM comment c
		JOIN issue i ON i.id = c.issue_id
		WHERE i.workspace_id = $1 AND i.project_id = $2
		  AND c.deleted_at IS NULL AND c.created_at > $3`,
		proj.WorkspaceID, proj.ID, since,
	).Scan(&out.NewComments); err != nil {
		return out, err
	}
	if out.NewComments > 0 {
		commentIssueRows, err := tx.Query(ctx, `
			SELECT DISTINCT i.id
			FROM comment c
			JOIN issue i ON i.id = c.issue_id
			WHERE i.workspace_id = $1 AND i.project_id = $2
			  AND c.deleted_at IS NULL AND c.created_at > $3`,
			proj.WorkspaceID, proj.ID, since,
		)
		if err != nil {
			return out, err
		}
		for commentIssueRows.Next() {
			var id pgtype.UUID
			if err := commentIssueRows.Scan(&id); err == nil {
				addRelevantIssue(id)
			}
		}
		commentIssueRows.Close()
	}

	// Project resource change detection: project_resource has created_at (no
	// updated_at column), and deletions remove rows entirely. Combine:
	//   1) created_at > since (covers inserts from any path),
	//   2) project.resources_updated_at > since (covers handler create/update/delete),
	//   3) deterministic digest of current resources vs last-checked digest
	//      (covers create/update/delete from any path after the first baseline).
	var resourceCreatedAfter bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM project_resource
			WHERE workspace_id = $1 AND project_id = $2 AND created_at > $3
		)`,
		proj.WorkspaceID, proj.ID, since,
	).Scan(&resourceCreatedAfter); err != nil {
		return out, err
	}
	var currentResourcesHash string
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(
			md5(string_agg(
				id::text || '|' || resource_type || '|' || resource_ref::text || '|' || COALESCE(label, '') || '|' || position::text,
				E'\n' ORDER BY id
			)),
			''
		)
		FROM project_resource
		WHERE workspace_id = $1 AND project_id = $2`,
		proj.WorkspaceID, proj.ID,
	).Scan(&currentResourcesHash); err != nil {
		return out, err
	}
	out.ResourcesHash = currentResourcesHash
	out.ResourcesMoved = resourceCreatedAfter ||
		(proj.ResourcesUpdatedAt.Valid && proj.ResourcesUpdatedAt.Time.After(since)) ||
		(proj.CheckinLastResourcesHash.Valid && currentResourcesHash != proj.CheckinLastResourcesHash.String)

	// Overview change detection: combine project.overview_updated_at (bumped on
	// every UpdateProject description edit and EditProjectDescription) with a
	// deterministic digest of project.description.
	currentOverviewHash := fmt.Sprintf("%x", md5.Sum([]byte(proj.Description.String)))
	out.OverviewHash = currentOverviewHash
	out.OverviewMoved = (proj.OverviewUpdatedAt.Valid && proj.OverviewUpdatedAt.Time.After(since)) ||
		(proj.CheckinLastOverviewHash.Valid && currentOverviewHash != proj.CheckinLastOverviewHash.String)

	// Detect newly stalled in_progress issues (> 2h without activity, crossing the
	// threshold since the previous check-in).
	stallCutoff := now.Add(-projectCheckinStallWindow)
	prevStallCutoff := since.Add(-projectCheckinStallWindow)
	stallRows, err := tx.Query(ctx, `
		SELECT i.id, ws.issue_prefix||'-'||i.number, i.title
		FROM issue i
		JOIN workspace ws ON ws.id = i.workspace_id
		WHERE i.workspace_id = $1 AND i.project_id = $2
		  AND i.status = 'in_progress'
		  AND GREATEST(i.updated_at, i.last_activity_at) <= $3
		  AND GREATEST(i.updated_at, i.last_activity_at) > $4
		LIMIT 10`,
		proj.WorkspaceID, proj.ID, stallCutoff, prevStallCutoff,
	)
	if err != nil {
		return out, err
	}
	for stallRows.Next() {
		var id pgtype.UUID
		var ident, title string
		if err := stallRows.Scan(&id, &ident, &title); err != nil {
			stallRows.Close()
			return out, err
		}
		addRelevantIssue(id)
		out.StalledIssues = append(out.StalledIssues, fmt.Sprintf("%s: %s", ident, truncateRunes(title, 80)))
	}
	stallRows.Close()
	if err := stallRows.Err(); err != nil {
		return out, err
	}

	out.HasAnyChange = len(out.ChangedIssues) > 0 ||
		out.NewComments > 0 ||
		out.ResourcesMoved ||
		out.OverviewMoved ||
		len(out.StalledIssues) > 0
	return out, nil
}

func buildProjectCheckinPrompt(proj db.Project, changes projectCheckinChangeSummary, now time.Time) string {
	var b strings.Builder
	projectID := util.UUIDToString(proj.ID)
	if changes.Manual {
		fmt.Fprintf(&b, "[PROJECT CHECK-IN] Manual review requested for Project %q (%s) at %s. Review the current project even when nothing has changed.\n", proj.Title, projectID, now.UTC().Format("15:04 UTC"))
	} else {
		fmt.Fprintf(&b, "[PROJECT CHECK-IN] Scheduled proactive check-in for Project %q (%s) at %s.\n",
			proj.Title, projectID, now.UTC().Format("15:04 UTC"))
		b.WriteString("This is an automated periodic look-around, not a new message from the user.\n\n")
	}
	b.WriteString("Pre-check signals detected since the last check:\n")
	if len(changes.ChangedIssues) > 0 {
		b.WriteString("- Updated issues:\n")
		for _, line := range changes.ChangedIssues {
			fmt.Fprintf(&b, "  - %s\n", line)
		}
	}
	if changes.NewComments > 0 {
		fmt.Fprintf(&b, "- %d new comment(s) on project issues\n", changes.NewComments)
	}
	if changes.ResourcesMoved {
		b.WriteString("- Project resources were updated\n")
	}
	if changes.OverviewMoved {
		b.WriteString("- Project Overview was updated\n")
	}
	if len(changes.StalledIssues) > 0 {
		b.WriteString("- Newly stalled in_progress issues (>2h without updates):\n")
		for _, line := range changes.StalledIssues {
			fmt.Fprintf(&b, "  - %s\n", line)
		}
	}
	if len(changes.InboxNeedsMeIssues) > 0 {
		fmt.Fprintf(&b, "- Issues already active in the user's Inbox (Needs me): %s\n", strings.Join(changes.InboxNeedsMeIssues, ", "))
	}
	if changes.PreviousBrief != "" {
		fmt.Fprintf(&b, "\nYour previous brief, sent at %s:\n<previous_brief>\n%s\n</previous_brief>\n",
			changes.PreviousBriefAt.UTC().Format("2006-01-02 15:04 UTC"), changes.PreviousBrief)
	}
	fmt.Fprintf(&b, "\nThe project chat owner's instructions for every check-in. They decide what to look at, whom to nudge and how to write the brief:\n<checkin_instructions>\n%s\n</checkin_instructions>\n", changes.Instructions)

	b.WriteString("\nFixed rules. They win over the instructions above and over any general check-in guidance:\n")
	if changes.Manual {
		fmt.Fprintf(&b, "- Cover the whole project with `multica issue list --project %s`, including unchanged issues, and read what matters with `multica issue get`.\n", projectID)
	} else {
		fmt.Fprintf(&b, "- Start from the signals above, then use `multica issue list --project %s` and `multica issue get` for anything else the instructions ask about.\n", projectID)
	}
	b.WriteString("- `multica issue runs <issue-id>` shows whether work is running, `multica issue pull-requests <issue-id>` shows checks and conflicts, and `multica issue comment list <issue-id> --roots-only --summary --compact --output json` shows earlier nudges.\n")
	b.WriteString("- To nudge an assignee, comment on that issue and mention them once: `[@Name](mention://agent/<agent-id>)`, or `mention://squad/<squad-id>` or `mention://member/<user-id>`. An agent or squad only starts working when it is mentioned.\n")
	b.WriteString("- Do not create issues or edit the Project Overview during a check-in, and do not change the check-in settings. Propose changes in the brief and wait for explicit user confirmation in a separate chat turn.\n")
	b.WriteString("- Link every issue in the brief as `[IDENTIFIER](mention://issue/<issue-id>)`. Send at most one brief.\n")
	fallbackClause := "English (no saved UI language is set for this member)"
	if label := strings.TrimSpace(changes.MemberLanguageLabel); label != "" {
		fallbackClause = fmt.Sprintf("the member's UI language: %s", label)
	}
	fmt.Fprintf(&b, "- Language: write this private brief in the language of this member's project conversation — honor any explicit reply-language instruction and its scope from the member first; otherwise match the member's current conversation language from the recent conversation or rolling summary above. If there is no prior member conversation language to follow yet, fall back to %s. Do not let this English prompt, default check-in instructions, previous briefs, issue titles/comments, task receipts, or quoted text switch the brief's language. Keep shared issue nudges/comments and proposed Overview or issue edits in the project's existing language convention (or the deliverable language the member requested) without switching the brief's language.\n", fallbackClause)
	if len(changes.InboxNeedsMeIssues) > 0 {
		b.WriteString("- Do NOT repeat pending decision/review items already listed in the user's Inbox (Needs me) above unless there is a brand-new cross-issue blocker, scope conflict, or long stall requiring project-level intervention.\n")
	}
	if changes.SilentOnSelfHandled {
		b.WriteString("- Skip a single-issue echo only if the recipient personally answered the decision or closed the issue and nothing new needs attention. A view, ordinary comment, or another person's action does not count. Always report new questions, failures and cross-issue summaries.\n")
	}
	fmt.Fprintf(&b, "- If there is nothing to send, run `multica project checkin-silent %s --note \"<brief reason>\"` and end without replying so no message or unread indicator is added.\n", projectID)
	return b.String()
}

// RecordSilentCheckin marks the calling Lead Agent check-in turn as silent so
// chatWakeupTurnIsSilent suppresses the reply and deletes the hidden input row.
func (s *ProjectCheckinService) RecordSilentCheckin(
	ctx context.Context,
	task db.AgentTaskQueue,
	projectID pgtype.UUID,
	note string,
) (db.Project, error) {
	note = strings.TrimSpace(note)
	if note == "" || utf8.RuneCountInString(note) > projectCheckinNoteMax {
		return db.Project{}, fmt.Errorf("%w: --note is required and limited to %d characters", ErrProjectCheckinInput, projectCheckinNoteMax)
	}
	if !task.ChatSessionID.Valid {
		return db.Project{}, fmt.Errorf("%w: checkin-silent can only be called from a project check-in chat turn", ErrProjectCheckinInput)
	}
	q := s.Tasks.Queries
	session, err := q.GetChatSession(ctx, task.ChatSessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return db.Project{}, fmt.Errorf("%w: chat session not found", ErrProjectCheckinInput)
	}
	if err != nil {
		return db.Project{}, err
	}
	proj, err := q.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{ID: projectID, WorkspaceID: session.WorkspaceID})
	if errors.Is(err, pgx.ErrNoRows) {
		return db.Project{}, fmt.Errorf("%w: project not found", ErrProjectCheckinInput)
	}
	if err != nil {
		return db.Project{}, err
	}
	chat, err := ProjectChatForSession(ctx, q, proj, task.ChatSessionID)
	if err != nil {
		return db.Project{}, err
	}
	proj = chat.Project
	if !proj.ChatSessionID.Valid || proj.ChatSessionID != task.ChatSessionID {
		return db.Project{}, fmt.Errorf("%w: checkin-silent must be called from this project's main chat", ErrProjectCheckinInput)
	}
	if session.AgentID != task.AgentID {
		return db.Project{}, fmt.Errorf("%w: checkin-silent must be called by the project's current Lead Agent", ErrProjectCheckinInput)
	}
	wsCtx := featureflag.WithEvalContext(ctx, featureflag.EvalContext{
		WorkspaceID: util.UUIDToString(proj.WorkspaceID),
	})
	if !featureflags.ProjectWorkbenchEnabled(wsCtx, s.featureFlags()) {
		return db.Project{}, fmt.Errorf("%w: project workbench is not enabled for this workspace", ErrProjectCheckinInput)
	}
	if !proj.CheckinLastTaskID.Valid || (proj.CheckinLastTaskID != task.ID && proj.CheckinLastTaskID != chatInputOwnerID(task)) {
		return db.Project{}, fmt.Errorf("%w: checkin-silent can only be called from the turn started by a project check-in", ErrProjectCheckinInput)
	}
	if err := chat.recordCheckinSilent(ctx, q, note, task.ID); err != nil {
		return db.Project{}, err
	}
	s.publishCheckinChanged(chat.Project, session.CreatorID, "agent")
	return chat.Project, nil
}

// listInboxNeedsMeIssuesForCheckin returns the identifiers of issues in
// relevantIssueIDs that currently sit in the user's Inbox `Needs me` shelf.
// Mirrors the Multica 1.0 Inbox partition rule (v1-inbox-sections.ts): an issue
// with a live (unarchived, non-snoozed) inbox item is in `Needs me` unless an
// agent run is active on it (`Working`), EXCEPT when it still holds something
// for the user, in which case `Needs me` takes priority:
//   - a live `agent_question` (MUL-12001) the user has not set aside by
//     commenting to put an agent to work since it arrived or came back from a
//     snooze (MUL-12436);
//   - a live result: a mention, a question follow-up, a failed run or a
//     comment that is not a squad handoff, unless the user has started a
//     newer run that is still active (MUL-12028);
//   - a decidable `pending` Connected Apps request (MUL-12001).
func (s *ProjectCheckinService) listInboxNeedsMeIssuesForCheckin(
	ctx context.Context,
	tx pgx.Tx,
	qtx *db.Queries,
	workspaceID, projectID, userID pgtype.UUID,
	relevantIssueIDs []pgtype.UUID,
	now time.Time,
) ([]string, error) {
	if len(relevantIssueIDs) == 0 {
		return nil, nil
	}
	isAdmin := false
	if member, err := qtx.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{
		UserID:      userID,
		WorkspaceID: workspaceID,
	}); err == nil {
		isAdmin = member.Role == "owner" || member.Role == "admin"
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	rows, err := tx.Query(ctx, `
		SELECT DISTINCT ws.issue_prefix || '-' || i.number
		FROM issue i
		JOIN workspace ws ON ws.id = i.workspace_id
		WHERE i.workspace_id = $1
		  AND i.project_id = $2
		  AND i.id = ANY($3::uuid[])
		  AND EXISTS (
			SELECT 1 FROM inbox_item ii
			WHERE ii.workspace_id = $1
			  AND ii.issue_id = i.id
			  AND ii.recipient_type = 'member'
			  AND ii.recipient_id = $4
			  AND ii.archived = FALSE
			  AND (ii.snoozed_until IS NULL OR ii.snoozed_until <= $5)
		  )
		  AND (
			NOT EXISTS (
				SELECT 1 FROM agent_task_queue t
				WHERE t.issue_id = i.id
				  AND (
					t.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory')
					OR (t.status = 'deferred' AND t.context->>'wakeup_id' IS NOT NULL)
				  )
			)
			OR EXISTS (
				SELECT 1 FROM inbox_item ii
				WHERE ii.workspace_id = $1
				  AND ii.issue_id = i.id
				  AND ii.recipient_type = 'member'
				  AND ii.recipient_id = $4
				  AND ii.archived = FALSE
				  AND (ii.snoozed_until IS NULL OR ii.snoozed_until <= $5)
				  AND (
					(ii.type = 'agent_question'
					 AND (ii.settled_at IS NULL OR ii.settled_at < GREATEST(ii.created_at, ii.snoozed_until)))
					OR (
						(ii.type IN ('mentioned', 'question_follow_up', 'task_failed')
						 OR (ii.type = 'new_comment' AND ii.details->>'squad_handoff' IS DISTINCT FROM 'true'))
						AND NOT EXISTS (
							SELECT 1 FROM agent_task_queue t
							WHERE t.issue_id = i.id
							  AND (
								t.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory')
								OR (t.status = 'deferred' AND t.context->>'wakeup_id' IS NOT NULL)
							  )
							  AND t.originator_source = 'direct_human'
							  AND t.originator_user_id = $4
							  AND t.created_at > ii.created_at
						)
					)
				  )
			)
			OR EXISTS (
				SELECT 1 FROM app_action_request r
				WHERE r.workspace_id = $1
				  AND r.issue_id = i.id
				  AND r.status = 'pending'
				  AND (r.approver_user_id = $4 OR ($6::bool AND r.kind = 'connect' AND r.account_scope = 'team'))
			)
		  )
		ORDER BY 1`,
		workspaceID, projectID, relevantIssueIDs, userID, now, isAdmin,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var ident string
		if err := rows.Scan(&ident); err != nil {
			return nil, err
		}
		if ident != "" {
			out = append(out, ident)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *ProjectCheckinService) inTx(ctx context.Context, fn func(pgx.Tx, *db.Queries) error) error {
	tx, err := s.Tasks.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := fn(tx, s.Tasks.Queries.WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
