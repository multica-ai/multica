package service

import (
	"context"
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
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Rolling summary & idle session rollover budgets (MUL-11913).
const (
	// Keep the latest settled messages verbatim so immediate follow-ups retain
	// exact wording and tone rather than reading a summary of what was just said.
	rollingSummaryKeepRecentMessages = 6
	// Minimum newly-foldable messages required before spending a background LLM
	// call to refresh the rolling summary.
	rollingSummaryMinDeltaMessages = 4
	// Maximum delta messages folded in a single summarization pass.
	rollingSummaryMaxDeltaMessages = 80
	// Hard cap on the persisted rolling summary so cold-start injection stays
	// compact across arbitrary project lifetimes.
	rollingSummaryMaxRunes = 3500
	// Per-message excerpt budget fed into the summarizer.
	rollingSummaryMsgMaxRunes = 1500
	// Bounded timeout for one summary pass (background or manual).
	rollingSummaryTimeout = 15 * time.Second
	// Process-wide concurrency ceiling for detached rolling summary passes.
	rollingSummaryMaxConcurrent = 8

	// Idle auto-rollover thresholds for Project main chats.
	// A segment must accumulate at least rolloverMinSegmentMessages settled
	// messages before auto-rollover can trigger, preventing prompt-cache
	// thrashing on a single tool-heavy turn in a fresh session.
	rolloverMinSegmentMessages = 8
	rolloverMaxSegmentMessages = 24
	rolloverMaxSegmentChars    = 40_000
	// High cumulative per-turn input+cache token burn (combined with the
	// minimum message floor) triggers an idle rollover on token-reporting
	// providers before the context window degrades or overflows.
	rolloverTokenThreshold = 400_000
)

var (
	// ErrProjectChatBusy is returned when manual context compaction is requested
	// while a turn is still queued or running on the session.
	ErrProjectChatBusy = errors.New("wait for the current reply to finish before organizing context")
	// ErrProjectChatUnavailable is returned when the project has no active main
	// chat session to compact.
	ErrProjectChatUnavailable = errors.New("project chat is not active")
)

// ChatRollingSummaryLLM is the narrow LLM seam used to maintain platform-level
// rolling conversation summaries, satisfied directly by *llm.Client.
type ChatRollingSummaryLLM interface {
	Enabled() bool
	GenerateText(ctx context.Context, model, systemPrompt, userPrompt string) (string, error)
}

// CompactProjectChatResult reports the outcome of a manual or automatic
// project-chat context compaction/rollover.
type CompactProjectChatResult struct {
	Compacted      bool            `json:"compacted"`
	AlreadyCompact bool            `json:"already_compact"`
	SummaryUpdated bool            `json:"summary_updated"`
	NoticeMessage  *db.ChatMessage `json:"-"`
}

// IsIsolatedProjectCheckinTask reports whether task runs in an isolated
// one-shot session (scheduled Project check-in) that must neither resume nor
// overwrite the main chat's warm provider session pointer.
func IsIsolatedProjectCheckinTask(task db.AgentTaskQueue) bool {
	if len(task.Context) == 0 {
		return false
	}
	var payload struct {
		IsolatedSession bool `json:"isolated_session"`
	}
	if err := json.Unmarshal(task.Context, &payload); err != nil {
		return false
	}
	return payload.IsolatedSession
}

const chatRollingSummarySystemPrompt = `You maintain a compact rolling summary of an ongoing project conversation between a human and a Project Lead Agent.
This summary will be injected when the conversation rolls over into a fresh model session so the agent picks up seamlessly with zero amnesia.

Rules:
- Merge the EXISTING SUMMARY (if present) with the NEW MESSAGES into one updated, concise summary.
- Preserve concrete facts that matter later: agreed decisions, active goals, referenced issue identifiers (e.g. MUL-123), user preferences/constraints, unresolved blockers, and agreed next steps.
- Drop obsolete back-and-forth, greetings, raw logs, and already-superseded ideas.
- Write in the SAME primary language as the conversation messages below.
- Use short scannable bullet points grouped under brief headings (Decisions, Current Focus, Open Items / Constraints).
- Keep the entire summary compact (under 600 words / 1200 CJK characters).
- Output ONLY the updated summary text — no preamble, no meta-commentary.`

// MaintainProjectChatContextAsync runs best-effort background rolling summary
// maintenance and idle session rollover for a Project main chat after a turn
// finishes. It never blocks chat completion delivery.
func (s *TaskService) MaintainProjectChatContextAsync(task db.AgentTaskQueue, completedSessionID string) {
	if !task.ChatSessionID.Valid || IsIsolatedProjectCheckinTask(task) {
		return
	}
	sessionKey := util.UUIDToString(task.ChatSessionID)
	if sessionKey == "" {
		return
	}
	if _, loaded := s.rollingSummaryInFlight.LoadOrStore(sessionKey, struct{}{}); loaded {
		return
	}
	if s.rollingSummaryRunning.Add(1) > rollingSummaryMaxConcurrent {
		s.rollingSummaryRunning.Add(-1)
		s.rollingSummaryInFlight.Delete(sessionKey)
		return
	}

	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				slog.Error("project chat rolling summary panicked",
					"chat_session_id", sessionKey,
					"task_id", util.UUIDToString(task.ID),
					"panic", rec,
				)
			}
			s.rollingSummaryRunning.Add(-1)
			s.rollingSummaryInFlight.Delete(sessionKey)
		}()

		ctx, cancel := context.WithTimeout(context.Background(), 2*rollingSummaryTimeout)
		defer cancel()

		if err := s.MaintainProjectChatContext(ctx, task, completedSessionID); err != nil {
			slog.Warn("project chat rolling summary maintenance failed",
				"chat_session_id", sessionKey,
				"task_id", util.UUIDToString(task.ID),
				"error", err,
			)
		}
	}()
}

// MaintainProjectChatContext is the synchronous core of background rolling
// summary refresh and idle rollover for a Project main chat. Exported so tests
// can exercise the exact production path deterministically.
func (s *TaskService) MaintainProjectChatContext(ctx context.Context, task db.AgentTaskQueue, completedSessionID string) error {
	if !task.ChatSessionID.Valid || IsIsolatedProjectCheckinTask(task) {
		return nil
	}
	cs, err := s.Queries.GetChatSession(ctx, task.ChatSessionID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return fmt.Errorf("load chat session: %w", err)
	}
	if !cs.IsProjectMain || cs.Status != "active" {
		return nil
	}

	shouldRollover, err := s.shouldAutoRolloverProjectChat(ctx, cs, task.ID, completedSessionID)
	if err != nil {
		return err
	}

	// Step 1: incrementally fold settled messages older than the verbatim tail
	// into rolling_summary whenever the assist LLM is enabled.
	minDelta := rollingSummaryMinDeltaMessages
	if shouldRollover {
		// When we are about to rotate to a fresh underlying session, fold even
		// a single newly-eligible message so nothing before the verbatim tail
		// is left behind.
		minDelta = 1
	}
	if _, err := s.refreshRollingSummary(ctx, cs, rollingSummaryKeepRecentMessages, minDelta, false); err != nil {
		slog.Warn("project chat rolling summary generation failed; continuing rollover check",
			"chat_session_id", util.UUIDToString(cs.ID),
			"error", err,
		)
	}

	if !shouldRollover {
		return nil
	}

	// Step 2: atomically rotate the underlying provider session ONLY if the
	// session is still idle and still pointing at completedSessionID.
	var notice *db.ChatMessage
	var rotatedSession db.ChatSession
	rotated := false

	txErr := s.runInTx(ctx, func(qtx *db.Queries) error {
		updated, err := qtx.RotateChatSessionIfMatches(ctx, db.RotateChatSessionIfMatchesParams{
			ID:        cs.ID,
			AgentID:   task.AgentID,
			SessionID: pgtype.Text{String: completedSessionID, Valid: true},
		})
		if errors.Is(err, pgx.ErrNoRows) {
			// A new turn already started, the Lead swapped, or another pass
			// already rotated the session. Leave it untouched.
			return nil
		}
		if err != nil {
			return fmt.Errorf("rotate chat session: %w", err)
		}
		if err := qtx.ClearChatSessionAgentStateIfMatches(ctx, db.ClearChatSessionAgentStateIfMatchesParams{
			ChatSessionID: cs.ID,
			AgentID:       task.AgentID,
			SessionID:     pgtype.Text{String: completedSessionID, Valid: true},
			RuntimeID:     task.RuntimeID,
		}); err != nil {
			return fmt.Errorf("clear rotated agent state: %w", err)
		}
		msg, err := qtx.CreateChatMessage(ctx, db.CreateChatMessageParams{
			ID:            dbid.NewV7(),
			ChatSessionID: cs.ID,
			Role:          "assistant",
			Content:       protocol.ChatContextCompactedNoticeText,
			MessageKind:   pgtype.Text{String: protocol.ChatMessageKindProjectNotice, Valid: true},
		})
		if err != nil {
			return fmt.Errorf("insert rollover notice: %w", err)
		}
		rotated = true
		rotatedSession = updated
		notice = &msg
		return nil
	})
	if txErr != nil {
		return txErr
	}
	if rotated && notice != nil {
		s.broadcastProjectNoticeMessage(rotatedSession, *notice)
	}
	return nil
}

// CompactProjectChat performs an explicit user-triggered "Organize context"
// action on a Project's main chat: folds eligible settled messages into the
// rolling summary (best-effort if the assist LLM is configured), rotates the
// underlying provider session to start fresh on the next turn, and appends a
// subtle divider notice to the timeline.
func (s *TaskService) CompactProjectChat(ctx context.Context, chatSessionID pgtype.UUID) (CompactProjectChatResult, error) {
	var out CompactProjectChatResult
	cs, err := s.Queries.GetChatSession(ctx, chatSessionID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return out, ErrProjectChatUnavailable
		}
		return out, fmt.Errorf("load project chat session: %w", err)
	}
	if !cs.IsProjectMain || cs.Status != "active" {
		return out, ErrProjectChatUnavailable
	}

	busy, err := s.Queries.HasActiveChatTaskForSession(ctx, cs.ID)
	if err != nil {
		return out, fmt.Errorf("check active chat tasks: %w", err)
	}
	if busy {
		return out, ErrProjectChatBusy
	}

	// Check whether there is any uncompacted work or live provider session.
	pendingMsgs, err := s.Queries.ListSettledChatMessagesAfterCursor(ctx, db.ListSettledChatMessagesAfterCursorParams{
		ChatSessionID: cs.ID,
		CursorAt:      cs.RollingSummaryCursorAt,
		CursorID:      cs.RollingSummaryCursorID,
		RowLimit:      rollingSummaryMaxDeltaMessages + rollingSummaryKeepRecentMessages,
	})
	if err != nil {
		return out, fmt.Errorf("list settled chat messages: %w", err)
	}
	if !cs.SessionID.Valid && len(pendingMsgs) == 0 {
		out.AlreadyCompact = true
		return out, nil
	}

	// Compute the updated rolling summary OUTSIDE any DB row lock so slow
	// upstream LLM calls never block concurrent readers or writers.
	var (
		computedSummary  string
		computedCursorAt pgtype.Timestamptz
		computedCursorID pgtype.UUID
		hasSummaryUpdate bool
	)
	if s.RollingSummary != nil && s.RollingSummary.Enabled() && len(pendingMsgs) > 0 {
		toFold := pendingMsgs
		if len(toFold) > rollingSummaryMaxDeltaMessages {
			toFold = toFold[:rollingSummaryMaxDeltaMessages]
		}
		summaryCtx, cancel := context.WithTimeout(ctx, rollingSummaryTimeout)
		generated, genErr := s.generateRollingSummary(summaryCtx, cs.RollingSummary.String, toFold)
		cancel()
		if genErr != nil {
			slog.Warn("manual project chat compact: summary generation failed; proceeding with rotation",
				"chat_session_id", util.UUIDToString(cs.ID),
				"error", genErr,
			)
		} else if generated != "" {
			last := toFold[len(toFold)-1]
			computedSummary = generated
			computedCursorAt = last.CreatedAt
			computedCursorID = last.ID
			hasSummaryUpdate = true
		}
	}

	var rotatedSession db.ChatSession
	var notice *db.ChatMessage
	txErr := s.runInTx(ctx, func(qtx *db.Queries) error {
		locked, err := qtx.LockChatSessionForEnqueue(ctx, cs.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrProjectChatUnavailable
		}
		if err != nil {
			return fmt.Errorf("lock chat session: %w", err)
		}
		if !locked.IsProjectMain || locked.Status != "active" {
			return ErrProjectChatUnavailable
		}
		activeNow, err := qtx.HasActiveChatTaskForSession(ctx, locked.ID)
		if err != nil {
			return fmt.Errorf("recheck active chat tasks: %w", err)
		}
		if activeNow {
			return ErrProjectChatBusy
		}
		if hasSummaryUpdate {
			if err := qtx.UpdateChatSessionRollingSummary(ctx, db.UpdateChatSessionRollingSummaryParams{
				ID:             locked.ID,
				RollingSummary: pgtype.Text{String: computedSummary, Valid: true},
				CursorAt:       computedCursorAt,
				CursorID:       computedCursorID,
			}); err != nil {
				return fmt.Errorf("update rolling summary: %w", err)
			}
			out.SummaryUpdated = true
		}
		updated, err := qtx.ForceRotateChatSession(ctx, locked.ID)
		if err != nil {
			return fmt.Errorf("force rotate chat session: %w", err)
		}
		if err := qtx.ClearAllChatSessionAgentStateSessions(ctx, locked.ID); err != nil {
			return fmt.Errorf("clear agent session states: %w", err)
		}
		msg, err := qtx.CreateChatMessage(ctx, db.CreateChatMessageParams{
			ID:            dbid.NewV7(),
			ChatSessionID: locked.ID,
			Role:          "assistant",
			Content:       protocol.ChatContextCompactedNoticeText,
			MessageKind:   pgtype.Text{String: protocol.ChatMessageKindProjectNotice, Valid: true},
		})
		if err != nil {
			return fmt.Errorf("insert compact notice: %w", err)
		}
		rotatedSession = updated
		notice = &msg
		return nil
	})
	if txErr != nil {
		return out, txErr
	}

	out.Compacted = true
	out.NoticeMessage = notice
	if notice != nil {
		s.broadcastProjectNoticeMessage(rotatedSession, *notice)
	}
	return out, nil
}

func (s *TaskService) shouldAutoRolloverProjectChat(ctx context.Context, cs db.ChatSession, taskID pgtype.UUID, completedSessionID string) (bool, error) {
	if completedSessionID == "" || !cs.SessionID.Valid || cs.SessionID.String != completedSessionID {
		return false, nil
	}
	stats, err := s.Queries.GetChatSessionSegmentStats(ctx, cs.ID)
	if err != nil {
		return false, fmt.Errorf("get segment stats: %w", err)
	}
	if stats.MessageCount < rolloverMinSegmentMessages {
		return false, nil
	}
	if stats.MessageCount >= rolloverMaxSegmentMessages || stats.TotalChars >= rolloverMaxSegmentChars {
		return true, nil
	}
	usage, err := s.Queries.GetTaskContextTokenUsage(ctx, taskID)
	if err != nil {
		// Usage read failure must not block normal maintenance; fall back to
		// the count/char thresholds already checked above.
		return false, nil
	}
	return usage.MaxModelInputTokens >= rolloverTokenThreshold, nil
}

func (s *TaskService) refreshRollingSummary(
	ctx context.Context,
	cs db.ChatSession,
	keepRecent int,
	minDelta int,
	foldAll bool,
) (bool, error) {
	if s.RollingSummary == nil || !s.RollingSummary.Enabled() {
		return false, nil
	}
	rows, err := s.Queries.ListSettledChatMessagesAfterCursor(ctx, db.ListSettledChatMessagesAfterCursorParams{
		ChatSessionID: cs.ID,
		CursorAt:      cs.RollingSummaryCursorAt,
		CursorID:      cs.RollingSummaryCursorID,
		RowLimit:      int32(rollingSummaryMaxDeltaMessages + keepRecent),
	})
	if err != nil {
		return false, fmt.Errorf("list settled messages after cursor: %w", err)
	}
	foldable := rows
	if !foldAll {
		if len(rows) <= keepRecent {
			return false, nil
		}
		foldable = rows[:len(rows)-keepRecent]
	}
	if len(foldable) < minDelta {
		return false, nil
	}
	if len(foldable) > rollingSummaryMaxDeltaMessages {
		foldable = foldable[:rollingSummaryMaxDeltaMessages]
	}

	summaryCtx, cancel := context.WithTimeout(ctx, rollingSummaryTimeout)
	defer cancel()

	updated, err := s.generateRollingSummary(summaryCtx, cs.RollingSummary.String, foldable)
	if err != nil {
		return false, err
	}
	if updated == "" {
		return false, nil
	}
	last := foldable[len(foldable)-1]
	if err := s.Queries.UpdateChatSessionRollingSummary(ctx, db.UpdateChatSessionRollingSummaryParams{
		ID:             cs.ID,
		RollingSummary: pgtype.Text{String: updated, Valid: true},
		CursorAt:       last.CreatedAt,
		CursorID:       last.ID,
	}); err != nil {
		return false, fmt.Errorf("persist rolling summary: %w", err)
	}
	return true, nil
}

func (s *TaskService) generateRollingSummary(
	ctx context.Context,
	existingSummary string,
	messages []db.ListSettledChatMessagesAfterCursorRow,
) (string, error) {
	prompt := buildRollingSummaryPrompt(existingSummary, messages)
	if prompt == "" {
		return "", nil
	}
	raw, err := s.RollingSummary.GenerateText(ctx, "", chatRollingSummarySystemPrompt, prompt)
	if err != nil {
		return "", err
	}
	return sanitizeRollingSummary(raw), nil
}

func buildRollingSummaryPrompt(existingSummary string, messages []db.ListSettledChatMessagesAfterCursorRow) string {
	if len(messages) == 0 {
		return ""
	}
	var b strings.Builder
	if existing := strings.TrimSpace(existingSummary); existing != "" {
		b.WriteString("EXISTING SUMMARY:\n")
		b.WriteString(existing)
		b.WriteString("\n\n")
	}
	b.WriteString("NEW MESSAGES:\n")
	for _, m := range messages {
		content := strings.TrimSpace(m.Content)
		if content == "" {
			continue
		}
		role := "User"
		if m.MessageKind == protocol.ChatMessageKindProjectNotice {
			role = "System"
		} else if m.Role == "assistant" {
			role = "Lead Agent"
		}
		excerpt := truncateRollingSummaryRunes(content, rollingSummaryMsgMaxRunes)
		fmt.Fprintf(&b, "[%s] %s\n\n", role, excerpt)
	}
	return strings.TrimSpace(b.String())
}

func sanitizeRollingSummary(raw string) string {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return ""
	}
	return truncateRollingSummaryRunes(cleaned, rollingSummaryMaxRunes)
}

func truncateRollingSummaryRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return strings.TrimSpace(string(runes[:maxRunes])) + "…"
}

func (s *TaskService) broadcastProjectNoticeMessage(cs db.ChatSession, msg db.ChatMessage) {
	if s.Bus == nil {
		return
	}
	wsID := util.UUIDToString(cs.WorkspaceID)
	sessionID := util.UUIDToString(cs.ID)
	ownerID := util.UUIDToString(cs.CreatorID)
	payload := map[string]any{
		"chat_session_id": sessionID,
		"message": map[string]any{
			"id":              util.UUIDToString(msg.ID),
			"chat_session_id": sessionID,
			"role":            msg.Role,
			"content":         msg.Content,
			"task_id":         nil,
			"message_kind":    msg.MessageKind,
			"created_at":      msg.CreatedAt.Time.UTC().Format(time.RFC3339Nano),
			"quick_actions":   []protocol.ChatQuickAction{},
		},
	}
	s.Bus.Publish(events.Event{
		Type:               protocol.EventChatMessage,
		WorkspaceID:        wsID,
		ActorType:          "agent",
		ActorID:            "",
		ChatSessionID:      sessionID,
		ChatSessionOwnerID: ownerID,
		Payload:            payload,
	})
}
