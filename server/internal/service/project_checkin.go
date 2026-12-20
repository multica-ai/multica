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
)

var (
	ErrProjectCheckinInput = errors.New("invalid project check-in")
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

// ProjectCheckinService runs periodic proactive "look around" check-ins for
// Projects with an enabled Lead Agent, enforcing four guardrails:
//  1. Zero-token pre-check: skips without invoking the LLM if nothing changed.
//  2. Silent check-in: Lead Agent can dismiss quietly via `checkin-silent`.
//  3. Idle auto-sleep: pauses after 5 days without activity; auto-resumes on
//     human chat message.
//  4. Advisory by default: prompt instructs Lead to summarize & propose, never
//     batch-create issues or overwrite Overview without confirmation.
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
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.processProject(ctx, id); err != nil {
			slog.Warn("project checkin: evaluation failed",
				"project_id", util.UUIDToString(id),
				"error", err,
			)
		}
	}
	return nil
}

type projectCheckinChangeSummary struct {
	ChangedIssues []string
	NewComments   int64
	ResourcesMoved bool
	OverviewMoved  bool
	StalledIssues  []string
	HasAnyChange   bool
	OverviewHash   string
	ResourcesHash  string
}

func (s *ProjectCheckinService) processProject(ctx context.Context, projectID pgtype.UUID) error {
	if s.Tasks == nil || s.Tasks.TxStarter == nil {
		return nil
	}
	now := s.clock()
	var enqueuedTask db.AgentTaskQueue
	var updatedProject db.Project
	var shouldBroadcast bool

	err := s.inTx(ctx, func(tx pgx.Tx, qtx *db.Queries) error {
		proj, err := qtx.LockProjectForCheckin(ctx, projectID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if !proj.CheckinEnabled || !proj.CheckinNextAt.Valid || proj.CheckinNextAt.Time.After(now) {
			return nil
		}

		interval := time.Duration(proj.CheckinIntervalSeconds) * time.Second
		if interval <= 0 {
			interval = time.Duration(ProjectCheckinDefaultInterval) * time.Second
		}
		nextAt := now.Add(interval)

		// Respect the workspace rollout gate: when project_workbench_v0 is
		// disabled for this workspace, never evaluate or enqueue check-ins.
		// Advance checkin_next_at without touching checkin_last_checked_at or
		// hashes so disabled rows don't starve the due-list batch and pending
		// changes survive a re-enable.
		wsCtx := featureflag.WithEvalContext(ctx, featureflag.EvalContext{
			WorkspaceID: util.UUIDToString(proj.WorkspaceID),
		})
		if !featureflags.ProjectWorkbenchV0Enabled(wsCtx, s.featureFlags()) {
			updatedProject, err = qtx.RecordProjectCheckinResult(ctx, db.RecordProjectCheckinResultParams{
				ID:                   proj.ID,
				CheckinEnabled:       proj.CheckinEnabled,
				CheckinPausedReason:  proj.CheckinPausedReason,
				CheckinLastCheckedAt: proj.CheckinLastCheckedAt,
				CheckinLastOutcome:   proj.CheckinLastOutcome,
				CheckinLastNote:      proj.CheckinLastNote,
				CheckinNextAt:        pgtype.Timestamptz{Time: nextAt, Valid: true},
			})
			return err
		}

		// Guardrail 3a: archived or closed projects auto-disable check-in.
		if proj.ArchivedAt.Valid || proj.Status == "completed" || proj.Status == "cancelled" || !proj.LeadAgentID.Valid || !proj.ChatSessionID.Valid {
			updatedProject, err = qtx.RecordProjectCheckinResult(ctx, db.RecordProjectCheckinResultParams{
				ID:                   proj.ID,
				CheckinEnabled:       false,
				CheckinPausedReason:  pgtype.Text{String: "project_closed", Valid: true},
				CheckinLastCheckedAt: pgtype.Timestamptz{Time: now, Valid: true},
				CheckinLastOutcome:   pgtype.Text{String: "paused_closed", Valid: true},
				CheckinLastNote:      pgtype.Text{String: "Project archived or closed", Valid: true},
				CheckinNextAt:        pgtype.Timestamptz{},
			})
			shouldBroadcast = err == nil
			return err
		}

		// Lock chat_session BEFORE agent and BEFORE checking session busyness so
		// this transaction follows the global lock order (project -> chat_session
		// -> agent -> agent_task_queue) shared with SendDirectChatMessage,
		// preventing 40P01 deadlocks and serializing the busy check cleanly.
		session, err := qtx.LockChatSessionForEnqueue(ctx, proj.ChatSessionID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && (session.Status != "active" || !session.IsProjectMain || session.WorkspaceID != proj.WorkspaceID || session.ProjectID != proj.ID)) {
			updatedProject, err = qtx.RecordProjectCheckinResult(ctx, db.RecordProjectCheckinResultParams{
				ID:                   proj.ID,
				CheckinEnabled:       false,
				CheckinPausedReason:  pgtype.Text{String: "session_archived", Valid: true},
				CheckinLastCheckedAt: pgtype.Timestamptz{Time: now, Valid: true},
				CheckinLastOutcome:   pgtype.Text{String: "paused_closed", Valid: true},
				CheckinLastNote:      pgtype.Text{String: "Project chat session is inactive", Valid: true},
				CheckinNextAt:        pgtype.Timestamptz{},
			})
			shouldBroadcast = err == nil
			return err
		}
		if err != nil {
			return err
		}

		// Re-check busyness under the chat_session lock so a concurrent user send
		// never races past the busy check.
		var activeChatTasks int64
		if err := tx.QueryRow(ctx, `
			SELECT COUNT(*) FROM agent_task_queue
			WHERE chat_session_id = $1 AND status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')`,
			proj.ChatSessionID,
		).Scan(&activeChatTasks); err != nil {
			return err
		}
		if activeChatTasks > 0 {
			updatedProject, err = qtx.RecordProjectCheckinResult(ctx, db.RecordProjectCheckinResultParams{
				ID:                   proj.ID,
				CheckinEnabled:       true,
				CheckinPausedReason:  pgtype.Text{},
				CheckinLastCheckedAt: proj.CheckinLastCheckedAt,
				CheckinLastOutcome:   proj.CheckinLastOutcome,
				CheckinLastNote:      proj.CheckinLastNote,
				CheckinNextAt:        pgtype.Timestamptz{Time: now.Add(projectCheckinBusyDefer), Valid: true},
			})
			return err
		}

		// Guardrail 3b: idle auto-sleep after 5 days without human/issue activity
		// and no active project issue runs.
		lastActivity := s.resolveLastActivity(ctx, tx, proj)
		if now.Sub(lastActivity) >= ProjectCheckinIdleWindow {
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
				updatedProject, err = qtx.RecordProjectCheckinResult(ctx, db.RecordProjectCheckinResultParams{
					ID:                   proj.ID,
					CheckinEnabled:       false,
					CheckinPausedReason:  pgtype.Text{String: "idle_paused", Valid: true},
					CheckinLastCheckedAt: pgtype.Timestamptz{Time: now, Valid: true},
					CheckinLastOutcome:   pgtype.Text{String: "paused_idle", Valid: true},
					CheckinLastNote:      pgtype.Text{String: "Paused after 5 days without activity", Valid: true},
					CheckinNextAt:        pgtype.Timestamptz{},
				})
				shouldBroadcast = err == nil
				return err
			}
		}

		if session.AgentID != proj.LeadAgentID {
			updatedProject, err = qtx.RecordProjectCheckinResult(ctx, db.RecordProjectCheckinResultParams{
				ID:                   proj.ID,
				CheckinEnabled:       false,
				CheckinPausedReason:  pgtype.Text{String: "project_closed", Valid: true},
				CheckinLastCheckedAt: pgtype.Timestamptz{Time: now, Valid: true},
				CheckinLastOutcome:   pgtype.Text{String: "paused_closed", Valid: true},
				CheckinLastNote:      pgtype.Text{String: "Project Lead Agent binding out of sync", Valid: true},
				CheckinNextAt:        pgtype.Timestamptz{},
			})
			shouldBroadcast = err == nil
			return err
		}

		agent, err := qtx.GetAgentForClaimUpdate(ctx, session.AgentID)
		if errors.Is(err, pgx.ErrNoRows) {
			updatedProject, err = qtx.RecordProjectCheckinResult(ctx, db.RecordProjectCheckinResultParams{
				ID:                   proj.ID,
				CheckinEnabled:       false,
				CheckinPausedReason:  pgtype.Text{String: "project_closed", Valid: true},
				CheckinLastCheckedAt: pgtype.Timestamptz{Time: now, Valid: true},
				CheckinLastOutcome:   pgtype.Text{String: "paused_closed", Valid: true},
				CheckinLastNote:      pgtype.Text{String: "Lead Agent no longer exists", Valid: true},
				CheckinNextAt:        pgtype.Timestamptz{},
			})
			shouldBroadcast = err == nil
			return err
		}
		if err != nil {
			return err
		}

		allowed, err := s.Tasks.MemberMayInvokeAgent(ctx, session.AgentID, session.CreatorID)
		if err != nil {
			return err
		}
		if !allowed {
			updatedProject, err = qtx.RecordProjectCheckinResult(ctx, db.RecordProjectCheckinResultParams{
				ID:                   proj.ID,
				CheckinEnabled:       false,
				CheckinPausedReason:  pgtype.Text{String: "permission_revoked", Valid: true},
				CheckinLastCheckedAt: pgtype.Timestamptz{Time: now, Valid: true},
				CheckinLastOutcome:   pgtype.Text{String: "paused_permission", Valid: true},
				CheckinLastNote:      pgtype.Text{String: "Lead Agent invocation permission revoked", Valid: true},
				CheckinNextAt:        pgtype.Timestamptz{},
			})
			shouldBroadcast = err == nil
			return err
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
				updatedProject, err = qtx.RecordProjectCheckinResult(ctx, db.RecordProjectCheckinResultParams{
					ID:                   proj.ID,
					CheckinEnabled:       false,
					CheckinPausedReason:  pgtype.Text{String: "permission_revoked", Valid: true},
					CheckinLastCheckedAt: pgtype.Timestamptz{Time: now, Valid: true},
					CheckinLastOutcome:   pgtype.Text{String: "paused_permission", Valid: true},
					CheckinLastNote:      pgtype.Text{String: "Private project access revoked", Valid: true},
					CheckinNextAt:        pgtype.Timestamptz{},
				})
				shouldBroadcast = err == nil
				return err
			}
		}

		// Guardrail 1: Zero-token pre-check — skip completely if nothing changed.
		// Never advance `since` from ordinary chat messages: a casual message in
		// the project chat must not swallow pending issue/overview/resource changes.
		since := proj.CreatedAt.Time
		if proj.CheckinLastCheckedAt.Valid && proj.CheckinLastCheckedAt.Time.After(since) {
			since = proj.CheckinLastCheckedAt.Time
		}

		changes, err := s.precheckChanges(ctx, tx, proj, since, now)
		if err != nil {
			return err
		}
		if !changes.HasAnyChange {
			updatedProject, err = qtx.RecordProjectCheckinResult(ctx, db.RecordProjectCheckinResultParams{
				ID:                       proj.ID,
				CheckinEnabled:           true,
				CheckinPausedReason:      pgtype.Text{},
				CheckinLastCheckedAt:     pgtype.Timestamptz{Time: now, Valid: true},
				CheckinLastOutcome:       pgtype.Text{String: "skipped_no_change", Valid: true},
				CheckinLastNote:          pgtype.Text{String: "No changes, skipped", Valid: true},
				CheckinNextAt:            pgtype.Timestamptz{Time: nextAt, Valid: true},
				CheckinLastOverviewHash:  pgtype.Text{String: changes.OverviewHash, Valid: true},
				CheckinLastResourcesHash: pgtype.Text{String: changes.ResourcesHash, Valid: true},
			})
			shouldBroadcast = err == nil
			return err
		}

		// Check agent is not archived and has an online runtime. On an offline
		// skip, preserve CheckinLastCheckedAt and content hashes so pending
		// changes are still picked up once the runtime returns online.
		if agent.ArchivedAt.Valid || !agent.RuntimeID.Valid {
			updatedProject, err = qtx.RecordProjectCheckinResult(ctx, db.RecordProjectCheckinResultParams{
				ID:                   proj.ID,
				CheckinEnabled:       true,
				CheckinPausedReason:  pgtype.Text{},
				CheckinLastCheckedAt: proj.CheckinLastCheckedAt,
				CheckinLastOutcome:   pgtype.Text{String: "skipped_offline", Valid: true},
				CheckinLastNote:      pgtype.Text{String: "Lead Agent offline or unavailable, skipped", Valid: true},
				CheckinNextAt:        pgtype.Timestamptz{Time: nextAt, Valid: true},
			})
			shouldBroadcast = err == nil
			return err
		}
		var runtimeStatus string
		if err := tx.QueryRow(ctx, `SELECT status FROM agent_runtime WHERE id = $1`, agent.RuntimeID).Scan(&runtimeStatus); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				updatedProject, err = qtx.RecordProjectCheckinResult(ctx, db.RecordProjectCheckinResultParams{
					ID:                   proj.ID,
					CheckinEnabled:       true,
					CheckinPausedReason:  pgtype.Text{},
					CheckinLastCheckedAt: proj.CheckinLastCheckedAt,
					CheckinLastOutcome:   pgtype.Text{String: "skipped_offline", Valid: true},
					CheckinLastNote:      pgtype.Text{String: "Lead Agent runtime unavailable, skipped", Valid: true},
					CheckinNextAt:        pgtype.Timestamptz{Time: nextAt, Valid: true},
				})
				shouldBroadcast = err == nil
				return err
			}
			return err
		}
		if runtimeStatus != "online" {
			updatedProject, err = qtx.RecordProjectCheckinResult(ctx, db.RecordProjectCheckinResultParams{
				ID:                   proj.ID,
				CheckinEnabled:       true,
				CheckinPausedReason:  pgtype.Text{},
				CheckinLastCheckedAt: proj.CheckinLastCheckedAt,
				CheckinLastOutcome:   pgtype.Text{String: "skipped_offline", Valid: true},
				CheckinLastNote:      pgtype.Text{String: "Lead Agent runtime offline, skipped", Valid: true},
				CheckinNextAt:        pgtype.Timestamptz{Time: nextAt, Valid: true},
			})
			shouldBroadcast = err == nil
			return err
		}

		// Build Guardrail 4 advisory-only prompt and enqueue hidden project_checkin turn.
		prompt := buildProjectCheckinPrompt(proj, changes, now)
		ctxMeta, _ := json.Marshal(map[string]any{
			"project_checkin": true,
			"project_id":      util.UUIDToString(proj.ID),
		})
		task, err := s.Tasks.EnqueueAutomatedChatTurnTx(ctx, qtx, AutomatedChatTurnParams{
			ChatSessionID: proj.ChatSessionID,
			RequesterID:   session.CreatorID,
			Content:       prompt,
			MessageKind:   protocol.ChatMessageKindProjectCheckin,
			TaskContext:   ctxMeta,
			Priority:      1,
		})
		if err != nil {
			return err
		}
		enqueuedTask = task

		updatedProject, err = qtx.RecordProjectCheckinResult(ctx, db.RecordProjectCheckinResultParams{
			ID:                       proj.ID,
			CheckinEnabled:           true,
			CheckinPausedReason:      pgtype.Text{},
			CheckinLastCheckedAt:     pgtype.Timestamptz{Time: now, Valid: true},
			CheckinLastOutcome:       pgtype.Text{String: "triggered", Valid: true},
			CheckinLastNote:          pgtype.Text{String: "Reviewing recent project changes", Valid: true},
			CheckinLastTaskID:        task.ID,
			CheckinNextAt:            pgtype.Timestamptz{Time: nextAt, Valid: true},
			CheckinLastOverviewHash:  pgtype.Text{String: changes.OverviewHash, Valid: true},
			CheckinLastResourcesHash: pgtype.Text{String: changes.ResourcesHash, Valid: true},
		})
		shouldBroadcast = err == nil
		return err
	})
	if err != nil {
		return err
	}
	if enqueuedTask.ID.Valid {
		s.Tasks.FinalizeAutomatedChatTurnEnqueue(ctx, enqueuedTask)
		slog.Info("project checkin triggered",
			"project_id", util.UUIDToString(projectID),
			"task_id", util.UUIDToString(enqueuedTask.ID),
		)
	}
	if shouldBroadcast && s.Tasks.Bus != nil && updatedProject.ID.Valid {
		s.Tasks.Bus.Publish(events.Event{
			Type:        protocol.EventProjectUpdated,
			WorkspaceID: util.UUIDToString(updatedProject.WorkspaceID),
			ActorType:   "system",
			Payload: map[string]any{
				"project_id": util.UUIDToString(updatedProject.ID),
			},
		})
	}
	return nil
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

	rows, err := tx.Query(ctx, `
		SELECT ws.issue_prefix||'-'||i.number, i.title, i.status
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
		var ident, title, status string
		if err := rows.Scan(&ident, &title, &status); err != nil {
			rows.Close()
			return out, err
		}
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
		SELECT ws.issue_prefix||'-'||i.number, i.title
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
		var ident, title string
		if err := stallRows.Scan(&ident, &title); err != nil {
			stallRows.Close()
			return out, err
		}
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
	fmt.Fprintf(&b, "[PROJECT CHECK-IN] Scheduled proactive check-in for Project %q (%s) at %s.\n",
		proj.Title, projectID, now.UTC().Format("15:04 UTC"))
	b.WriteString("This is an automated periodic look-around, not a new message from the user.\n\n")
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
	b.WriteString("\nInstructions & guardrails:\n")
	fmt.Fprintf(&b, "1. Inspect only the changed issues/comments above (using `multica issue get` / `multica issue list --project %s`).\n", projectID)
	b.WriteString("2. Only reply to the user if something genuinely needs their attention, decision, or review (e.g., review-ready deliverables not yet summarized, blockers, stalled work, or important new team feedback). Include clickable `[IDENTIFIER](mention://issue/<issue-id>)` links and concrete proposed next steps.\n")
	b.WriteString("3. Advisory by default: do NOT batch-create new issues or overwrite the Project Overview without the user's explicit confirmation — propose the action in your brief instead.\n")
	fmt.Fprintf(&b, "4. If nothing warrants interrupting the user, run `multica project checkin-silent %s --note \"<brief reason>\"` and end without replying so no message or unread indicator is added.\n", projectID)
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
	if !proj.ChatSessionID.Valid || proj.ChatSessionID != task.ChatSessionID {
		return db.Project{}, fmt.Errorf("%w: checkin-silent must be called from this project's main chat", ErrProjectCheckinInput)
	}
	if session.AgentID != task.AgentID {
		return db.Project{}, fmt.Errorf("%w: checkin-silent must be called by the project's current Lead Agent", ErrProjectCheckinInput)
	}
	wsCtx := featureflag.WithEvalContext(ctx, featureflag.EvalContext{
		WorkspaceID: util.UUIDToString(proj.WorkspaceID),
	})
	if !featureflags.ProjectWorkbenchV0Enabled(wsCtx, s.featureFlags()) {
		return db.Project{}, fmt.Errorf("%w: project workbench is not enabled for this workspace", ErrProjectCheckinInput)
	}
	if !proj.CheckinLastTaskID.Valid || (proj.CheckinLastTaskID != task.ID && proj.CheckinLastTaskID != chatInputOwnerID(task)) {
		return db.Project{}, fmt.Errorf("%w: checkin-silent can only be called from the turn started by a project check-in", ErrProjectCheckinInput)
	}
	updated, err := q.RecordProjectCheckinSilent(ctx, db.RecordProjectCheckinSilentParams{
		ID:                      proj.ID,
		WorkspaceID:             proj.WorkspaceID,
		CheckinLastNote:         pgtype.Text{String: note, Valid: true},
		CheckinLastSilentTaskID: task.ID,
	})
	if err != nil {
		return db.Project{}, err
	}
	if s.Tasks.Bus != nil {
		s.Tasks.Bus.Publish(events.Event{
			Type:        protocol.EventProjectUpdated,
			WorkspaceID: util.UUIDToString(updated.WorkspaceID),
			ActorType:   "agent",
			Payload: map[string]any{
				"project_id": util.UUIDToString(updated.ID),
			},
		})
	}
	return updated, nil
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
