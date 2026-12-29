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
	// Maximum delta messages folded in a single summarization LLM call.
	rollingSummaryMaxDeltaMessages = 80
	// Maximum consecutive summarization batches per pass (5 * 80 = 400 messages)
	// so large historical backlogs catch up contiguously to the verbatim tail
	// before any session rollover rotates away a live provider session.
	rollingSummaryMaxBatchesPerPass = 5
	// Hard cap on the persisted rolling summary so cold-start injection stays
	// compact across arbitrary project lifetimes.
	rollingSummaryMaxRunes = 3500
	// Per-message excerpt budget fed into the summarizer.
	rollingSummaryMsgMaxRunes = 1500
	// Bounded timeout for one summary LLM call.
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
	// ErrProjectChatSummaryIncomplete is returned when the assist LLM is enabled
	// and older messages beyond the verbatim tail could not be summarized
	// contiguously before rotating the session.
	ErrProjectChatSummaryIncomplete = errors.New("could not summarize earlier messages completely; keeping current session")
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
// one-shot session (Project check-in) that must neither resume nor overwrite
// the main chat's warm provider session pointer.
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
This summary is a working recap injected when the conversation rolls over into a fresh model session — NOT an authoritative record. Fidelity to original intent matters more than brevity.

Rules:
- Merge the EXISTING SUMMARY (if present) with the NEW MESSAGES into one updated, concise summary.
- Separate facts clearly under these headings (in the conversation's primary language):
  1. Confirmed User Decisions & Authorizations — ONLY decisions, constraints, and authorizations the human explicitly confirmed (including any explicit reply-language or deliverable-language instruction and its scope). Keep who, target/issue, exact action, conditions, and timeframe/release bounds intact (e.g. which issue, whether only implementation vs merge/deploy is approved, temporary vs pre-release).
  2. Lead Suggestions / Unconfirmed Proposals — options, extensions, or approaches proposed by the Lead Agent that the user has NOT explicitly confirmed. Never promote an unconfirmed suggestion into a confirmed decision or mandatory requirement.
  3. Open Items & Uncertainties — unresolved questions, blockers, pending next steps, and anything lacking clear confirmation. Keep uncertainty explicit instead of guessing.
- Preserve exact polarity, negation, modality, and qualifiers: never flip "remove" vs "keep", "optional / for reference" vs "must follow", or "approved implementation" vs "approved merge / deploy".
- Latest explicit user correction supersedes older conclusions: when NEW MESSAGES explicitly reverse, narrow, or correct an earlier conclusion (or conflict with EXISTING SUMMARY), replace the old entry with the new decision and drop the superseded claim.
- Never generalize one-off feedback, a single-issue authorization, or a tentative remark into a standing rule or project-wide policy.
- Preserve referenced issue identifiers (e.g. MUL-123). Drop greetings, raw logs, and obsolete back-and-forth.
- Write in the SAME primary language as the conversation messages below.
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

		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(rollingSummaryMaxBatchesPerPass+1)*rollingSummaryTimeout)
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

	// Automatic idle rollover requires the assist LLM to fold all messages older
	// than the verbatim tail into rolling_summary before discarding a healthy
	// warm session. Without an enabled LLM, keep the healthy provider session
	// intact rather than proactively downgrading it to a truncated tail.
	if s.RollingSummary == nil || !s.RollingSummary.Enabled() {
		return nil
	}

	minDelta := rollingSummaryMinDeltaMessages
	if shouldRollover {
		minDelta = 1
	}
	caughtUp, _, summaryErr := s.foldRollingSummaryBatches(ctx, cs, rollingSummaryKeepRecentMessages, minDelta, false)
	if summaryErr != nil {
		slog.Warn("project chat rolling summary generation failed; keeping current session",
			"chat_session_id", util.UUIDToString(cs.ID),
			"error", summaryErr,
		)
		return nil
	}
	if !shouldRollover || !caughtUp {
		// Never discard a healthy warm session while unsummarized messages
		// older than the verbatim tail remain. Any completed batches are
		// already persisted, so the next turn will finish catching up.
		return nil
	}

	// Step 2: acquire the chat_session row lock FIRST, then check active tasks
	// in a separate statement so READ COMMITTED is guaranteed to observe any
	// concurrent SendChatMessage enqueue that held the lock before us.
	var notice *db.ChatMessage
	var rotatedSession db.ChatSession
	rotated := false

	txErr := s.runInTx(ctx, func(qtx *db.Queries) error {
		locked, err := qtx.LockChatSessionForEnqueue(ctx, cs.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("lock chat session for idle rollover: %w", err)
		}
		if !locked.IsProjectMain || locked.Status != "active" ||
			locked.AgentID != task.AgentID ||
			!locked.SessionID.Valid || locked.SessionID.String != completedSessionID {
			return nil
		}
		activeNow, err := qtx.HasActiveChatTaskForSession(ctx, locked.ID)
		if err != nil {
			return fmt.Errorf("recheck active chat tasks for idle rollover: %w", err)
		}
		if activeNow {
			return nil
		}
		// Re-verify contiguous summary coverage INSIDE the row lock using the
		// latest committed cursor: if another turn completed while the LLM was
		// running, more than rollingSummaryKeepRecentMessages settled rows may
		// now sit after the cursor, which would leave a gap on handoff.
		uncovered, err := qtx.ListSettledChatMessagesAfterCursor(ctx, db.ListSettledChatMessagesAfterCursorParams{
			ChatSessionID: locked.ID,
			CursorAt:      locked.RollingSummaryCursorAt,
			CursorID:      locked.RollingSummaryCursorID,
			RowLimit:      rollingSummaryKeepRecentMessages + 1,
		})
		if err != nil {
			return fmt.Errorf("recheck summary coverage for idle rollover: %w", err)
		}
		if len(uncovered) > rollingSummaryKeepRecentMessages {
			return nil
		}
		updated, err := qtx.ForceRotateChatSession(ctx, locked.ID)
		if err != nil {
			return fmt.Errorf("rotate chat session: %w", err)
		}
		if err := qtx.ClearChatSessionAgentStateIfMatches(ctx, db.ClearChatSessionAgentStateIfMatchesParams{
			ChatSessionID: locked.ID,
			AgentID:       task.AgentID,
			SessionID:     pgtype.Text{String: completedSessionID, Valid: true},
			RuntimeID:     task.RuntimeID,
		}); err != nil {
			return fmt.Errorf("clear rotated agent state: %w", err)
		}
		msg, err := qtx.CreateChatMessage(ctx, db.CreateChatMessageParams{
			ID:            dbid.NewV7(),
			ChatSessionID: locked.ID,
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
// action on a Project's main chat: folds eligible settled messages contiguously
// into the rolling summary (when the assist LLM is configured), rotates the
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

	// Fast-path idempotency check: if no live provider session exists AND no
	// settled messages arrived since the last rollover, there is nothing to
	// organize (even when the assist LLM is unconfigured).
	preStats, err := s.Queries.GetChatSessionSegmentStats(ctx, cs.ID)
	if err != nil {
		return out, fmt.Errorf("get chat segment stats: %w", err)
	}
	if !cs.SessionID.Valid && preStats.MessageCount == 0 {
		out.AlreadyCompact = true
		return out, nil
	}

	// Fold older messages OUTSIDE any DB row lock so slow upstream LLM calls
	// never block concurrent readers or writers. Every batch persists via
	// monotonic CAS.
	if s.RollingSummary != nil && s.RollingSummary.Enabled() {
		caughtUp, updated, foldErr := s.foldRollingSummaryBatches(ctx, cs, rollingSummaryKeepRecentMessages, 1, false)
		if foldErr != nil || !caughtUp {
			// Refuse to discard the live provider session while older messages
			// beyond the verbatim tail remain unsummarized.
			if foldErr != nil {
				return out, fmt.Errorf("%w: %v", ErrProjectChatSummaryIncomplete, foldErr)
			}
			return out, ErrProjectChatSummaryIncomplete
		}
		out.SummaryUpdated = updated

		// For short chats (<= rollingSummaryKeepRecentMessages total), all
		// messages already fit inside the verbatim tail, so a failure here is
		// non-fatal, while a successful pass still seeds rolling_summary cleanly.
		if !updated {
			if _, shortUpdated, shortErr := s.foldRollingSummaryBatches(ctx, cs, 0, 1, true); shortErr == nil && shortUpdated {
				out.SummaryUpdated = true
			}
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
		// Re-check idempotency INSIDE the row lock using segment stats after
		// session_rollover_at so back-to-back or concurrent clicks never emit
		// duplicate dividers, regardless of whether an assist LLM is enabled.
		lockedStats, err := qtx.GetChatSessionSegmentStats(ctx, locked.ID)
		if err != nil {
			return fmt.Errorf("recheck chat segment stats: %w", err)
		}
		if !locked.SessionID.Valid && lockedStats.MessageCount == 0 {
			out.AlreadyCompact = true
			return nil
		}
		if s.RollingSummary != nil && s.RollingSummary.Enabled() {
			uncovered, err := qtx.ListSettledChatMessagesAfterCursor(ctx, db.ListSettledChatMessagesAfterCursorParams{
				ChatSessionID: locked.ID,
				CursorAt:      locked.RollingSummaryCursorAt,
				CursorID:      locked.RollingSummaryCursorID,
				RowLimit:      rollingSummaryKeepRecentMessages + 1,
			})
			if err != nil {
				return fmt.Errorf("recheck summary coverage for compact: %w", err)
			}
			if len(uncovered) > rollingSummaryKeepRecentMessages {
				return ErrProjectChatSummaryIncomplete
			}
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
	if out.AlreadyCompact {
		return out, nil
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

// foldRollingSummaryBatches incrementally folds settled messages older than
// keepRecent (or all settled messages when foldAll=true) into rolling_summary
// across up to rollingSummaryMaxBatchesPerPass consecutive batches.
//
// It returns caughtUp=true only when ZERO foldable messages remain beyond the
// verbatim tail, guaranteeing contiguous coverage across summary + recent turns.
func (s *TaskService) foldRollingSummaryBatches(
	ctx context.Context,
	cs db.ChatSession,
	keepRecent int,
	minDelta int,
	foldAll bool,
) (caughtUp bool, summaryUpdated bool, err error) {
	if s.RollingSummary == nil || !s.RollingSummary.Enabled() {
		return false, false, nil
	}

	curSummary := cs.RollingSummary.String
	cursorAt := cs.RollingSummaryCursorAt
	cursorID := cs.RollingSummaryCursorID
	fetchLimit := int32(rollingSummaryMaxDeltaMessages + keepRecent + 1)

	for batchIdx := 0; batchIdx < rollingSummaryMaxBatchesPerPass; batchIdx++ {
		rows, listErr := s.Queries.ListSettledChatMessagesAfterCursor(ctx, db.ListSettledChatMessagesAfterCursorParams{
			ChatSessionID: cs.ID,
			CursorAt:      cursorAt,
			CursorID:      cursorID,
			RowLimit:      fetchLimit,
		})
		if listErr != nil {
			return false, summaryUpdated, fmt.Errorf("list settled messages after cursor: %w", listErr)
		}

		moreRowsExist := len(rows) >= int(fetchLimit)
		foldable := rows
		if !foldAll {
			if len(rows) <= keepRecent {
				return true, summaryUpdated, nil
			}
			foldable = rows[:len(rows)-keepRecent]
		}
		if len(foldable) == 0 {
			return true, summaryUpdated, nil
		}
		if batchIdx == 0 && len(foldable) < minDelta {
			// Below the background batch threshold; no gap if not rotating,
			// but report caughtUp=false so callers know foldable turns remain.
			return false, summaryUpdated, nil
		}

		batch := foldable
		if len(batch) > rollingSummaryMaxDeltaMessages {
			batch = batch[:rollingSummaryMaxDeltaMessages]
		}

		summaryCtx, cancel := context.WithTimeout(ctx, rollingSummaryTimeout)
		updated, genErr := s.generateRollingSummary(summaryCtx, curSummary, batch)
		cancel()
		if genErr != nil {
			return false, summaryUpdated, genErr
		}
		if updated == "" {
			return false, summaryUpdated, errors.New("empty rolling summary response")
		}

		last := batch[len(batch)-1]
		if err := s.Queries.UpdateChatSessionRollingSummary(ctx, db.UpdateChatSessionRollingSummaryParams{
			ID:             cs.ID,
			RollingSummary: pgtype.Text{String: updated, Valid: true},
			CursorAt:       last.CreatedAt,
			CursorID:       last.ID,
		}); err != nil {
			return false, summaryUpdated, fmt.Errorf("persist rolling summary: %w", err)
		}
		curSummary = updated
		cursorAt = last.CreatedAt
		cursorID = last.ID
		summaryUpdated = true

		if !moreRowsExist && len(batch) == len(foldable) {
			return true, summaryUpdated, nil
		}
	}

	// Exhausted the per-pass batch budget with more foldable rows still ahead.
	return false, summaryUpdated, nil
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
	b.WriteString("NEW MESSAGES (chronological, oldest first):\n")
	for _, m := range messages {
		content := strings.TrimSpace(ChatTextForModel(m.Content, m.TaskID, m.FailureReason))
		if content == "" {
			continue
		}
		role := "User"
		if m.MessageKind == protocol.ChatMessageKindProjectNotice {
			role = "System"
		} else if m.Role == "assistant" {
			role = "Lead Agent"
		}
		header := role
		if m.CreatedAt.Valid {
			header = fmt.Sprintf("%s | %s", role, m.CreatedAt.Time.UTC().Format("2006-01-02 15:04 UTC"))
		}
		excerpt := truncateRollingSummaryRunes(content, rollingSummaryMsgMaxRunes)
		fmt.Fprintf(&b, "[%s] %s\n\n", header, excerpt)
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
