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

// Fallback summary & manual compaction budgets (MUL-11913, MUL-12506).
//
// Project main chats rely on the underlying provider's warm session and native
// compaction during normal turns (zero proactive auto-rollover and zero
// per-turn background rewrites). Platform summarization runs strictly on demand
// when a warm session cannot continue (context overflow / resume-unsafe
// failure, Lead hot-swap, isolated check-in cold start) or when the user
// explicitly clicks "Organize context".
const (
	// Keep the latest settled messages verbatim so cold-start handoffs retain
	// exact wording, nuance, and attachment context for recent turns without
	// summarizing what was just said.
	rollingSummaryKeepRecentMessages = 12
	// Maximum delta messages folded in a single summarization LLM call.
	rollingSummaryMaxDeltaMessages = 80
	// Maximum consecutive summarization batches per pass (5 * 80 = 400 messages)
	// so large historical backlogs catch up contiguously to the verbatim tail
	// on fallback handoff or manual compaction.
	rollingSummaryMaxBatchesPerPass = 5
	// Hard cap on the persisted fallback summary so cold-start injection stays
	// compact across arbitrary project lifetimes.
	rollingSummaryMaxRunes = 3500
	// Per-message excerpt budget fed into the summarizer.
	rollingSummaryMsgMaxRunes = 1500
	// Bounded timeout for one summary LLM call. Passive fallback folds up to
	// 80 accumulated messages per batch (rather than 4-message micro-batches)
	// and runs strictly off the claim path, so allow 45s per batch (MUL-12506).
	rollingSummaryTimeout = 45 * time.Second
	// Process-wide concurrency ceiling for detached post-overflow summary
	// pre-warm passes.
	rollingSummaryMaxConcurrent = 8
	// Maximum attachments listed inline per message in summary / handoff metadata.
	chatAttachmentMetadataLimit = 10
	// Hard rune cap on a single attachment filename/type token and on the total
	// inline metadata marker so 12 full-length verbatim messages always fit
	// inside the cold-start character budget without creating a middle gap.
	chatAttachmentTokenMaxRunes    = 80
	chatAttachmentMetadataMaxRunes = 500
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

const chatRollingSummarySystemPrompt = `You maintain a compact fallback summary of an ongoing project conversation between a human and a Project Lead Agent.
This summary is a working recap injected only when the conversation starts a fresh model session (after context overflow, Lead swap, isolated check-in, or explicit manual organize) — NOT an authoritative record. Fidelity to original intent matters more than brevity.

Rules:
- Merge the EXISTING SUMMARY (if present) with the NEW MESSAGES into one updated, concise summary.
- Separate facts clearly under these headings (in the conversation's primary language):
  1. Confirmed User Decisions & Authorizations — ONLY decisions, delivery goals, constraints, exclusions, and authorizations the human explicitly confirmed (including any explicit reply-language or deliverable-language instruction and its scope). Keep who, target/issue, exact action, stage boundaries, conditions, and timeframe/release bounds intact (e.g. which issue, whether the user asked to build X after picking a design option, whether only implementation vs merge/deploy is approved, temporary vs pre-release).
  2. Lead Suggestions / Unconfirmed Proposals — options, extensions, or approaches proposed by the Lead Agent that the user has NOT explicitly confirmed. Never promote an unconfirmed suggestion into a confirmed decision or mandatory requirement.
  3. Open Items & Uncertainties — unresolved questions, blockers, pending next steps, and anything lacking clear confirmation. Keep uncertainty explicit instead of guessing.
- Never downgrade an already-confirmed user delivery goal or staged workflow into Lead Suggestions, and NEVER fabricate unstated denials or prohibitions (for example, do not write "user has not authorized development/implementation" when the user asked to build a feature after picking a design option — record the exact stage boundary instead).
- Preserve exact polarity, negation, modality, and qualifiers: never flip "remove" vs "keep", "optional / for reference" vs "must follow", or "approved implementation" vs "approved merge / deploy".
- Latest explicit user correction supersedes older conclusions: when NEW MESSAGES explicitly reverse, narrow, or correct an earlier conclusion (or conflict with EXISTING SUMMARY), replace the old entry with the new decision and drop the superseded claim.
- Never generalize one-off feedback, a single-issue authorization, or a tentative remark into a standing rule or project-wide policy.
- Preserve concrete identifiers of referenced issues, cancelled plans, and excluded/legacy assets (e.g. MUL-123, mockup/asset names, attachment filenames). Drop greetings, raw logs, and obsolete back-and-forth.
- Write in the SAME primary language as the conversation messages below.
- Keep the entire summary compact (under 600 words / 1200 CJK characters).
- Output ONLY the updated summary text — no preamble, no meta-commentary.`

// acquireRollingSummaryFlight coordinates concurrent fallback summary passes
// for the same chat session so a fast cold-start claim waits for an in-flight
// post-overflow pre-warm pass instead of issuing a duplicate LLM call.
func (s *TaskService) acquireRollingSummaryFlight(ctx context.Context, sessionKey string) (release func(), waited bool, err error) {
	for {
		done := make(chan struct{})
		actual, loaded := s.rollingSummaryInFlight.LoadOrStore(sessionKey, done)
		if !loaded {
			return func() {
				s.rollingSummaryInFlight.Delete(sessionKey)
				close(done)
			}, waited, nil
		}
		waited = true
		existingDone, ok := actual.(chan struct{})
		if !ok {
			return nil, true, nil
		}
		select {
		case <-existingDone:
		case <-ctx.Done():
			return nil, true, ctx.Err()
		}
	}
}

// PrepareProjectChatFallbackSummaryAsync pre-warms the fallback summary in the
// background right after a Project main chat hits a resume-unsafe failure (such
// as context_overflow or oversized session rollout) so the next cold-start
// retry has an up-to-date recap ready with minimal claim latency.
func (s *TaskService) PrepareProjectChatFallbackSummaryAsync(chatSessionID pgtype.UUID) {
	if !chatSessionID.Valid || s.RollingSummary == nil || !s.RollingSummary.Enabled() {
		return
	}
	sessionKey := util.UUIDToString(chatSessionID)
	if sessionKey == "" {
		return
	}
	done := make(chan struct{})
	if _, loaded := s.rollingSummaryInFlight.LoadOrStore(sessionKey, done); loaded {
		return
	}
	if s.rollingSummaryRunning.Add(1) > rollingSummaryMaxConcurrent {
		s.rollingSummaryRunning.Add(-1)
		s.rollingSummaryInFlight.Delete(sessionKey)
		close(done)
		return
	}

	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				slog.Error("project chat fallback summary pre-warm panicked",
					"chat_session_id", sessionKey,
					"panic", rec,
				)
			}
			s.rollingSummaryRunning.Add(-1)
			s.rollingSummaryInFlight.Delete(sessionKey)
			close(done)
		}()

		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(rollingSummaryMaxBatchesPerPass+1)*rollingSummaryTimeout)
		defer cancel()

		if _, _, err := s.ensureProjectChatFallbackSummaryLocked(ctx, chatSessionID); err != nil {
			slog.Warn("project chat fallback summary pre-warm failed",
				"chat_session_id", sessionKey,
				"error", err,
			)
		}
	}()
}

// EnsureProjectChatFallbackSummary catches up rolling_summary on demand right
// before a Project main chat cold-start handoff (after context overflow, Lead
// swap, isolated check-in, or lost provider session). Normal warm turns never
// call this. When the session has <= rollingSummaryKeepRecentMessages settled
// messages beyond the cursor, it makes zero LLM calls.
func (s *TaskService) EnsureProjectChatFallbackSummary(ctx context.Context, chatSessionID pgtype.UUID) (db.ChatSession, bool, error) {
	if !chatSessionID.Valid || s.RollingSummary == nil || !s.RollingSummary.Enabled() {
		return db.ChatSession{}, false, nil
	}
	sessionKey := util.UUIDToString(chatSessionID)
	if sessionKey == "" {
		return db.ChatSession{}, false, nil
	}
	release, waited, err := s.acquireRollingSummaryFlight(ctx, sessionKey)
	if err != nil {
		return db.ChatSession{}, false, err
	}
	if release != nil {
		defer release()
	}
	cs, updated, err := s.ensureProjectChatFallbackSummaryLocked(ctx, chatSessionID)
	return cs, updated || waited, err
}

func (s *TaskService) ensureProjectChatFallbackSummaryLocked(ctx context.Context, chatSessionID pgtype.UUID) (db.ChatSession, bool, error) {
	cs, err := s.Queries.GetChatSession(ctx, chatSessionID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return db.ChatSession{}, false, nil
		}
		return db.ChatSession{}, false, fmt.Errorf("load chat session: %w", err)
	}
	if !cs.IsProjectMain || cs.Status != "active" {
		return cs, false, nil
	}
	if s.RollingSummary == nil || !s.RollingSummary.Enabled() {
		return cs, false, nil
	}

	_, updated, foldErr := s.foldRollingSummaryBatches(ctx, cs, rollingSummaryKeepRecentMessages, 1, false)
	if updated {
		if refreshed, reloadErr := s.Queries.GetChatSession(ctx, chatSessionID); reloadErr == nil {
			cs = refreshed
		}
	}
	if foldErr != nil {
		return cs, updated, foldErr
	}
	return cs, updated, nil
}

// CompactProjectChat performs an explicit user-triggered "Organize context"
// action on a Project's main chat: folds eligible settled messages contiguously
// into the fallback summary (when the assist LLM is configured), rotates the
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
	// never block concurrent readers or writers. Coordinate via single-flight
	// with any post-overflow pre-warm pass; every batch persists via monotonic CAS.
	if s.RollingSummary != nil && s.RollingSummary.Enabled() {
		sessionKey := util.UUIDToString(cs.ID)
		release, waited, flightErr := s.acquireRollingSummaryFlight(ctx, sessionKey)
		if flightErr != nil {
			return out, fmt.Errorf("%w: %v", ErrProjectChatSummaryIncomplete, flightErr)
		}
		if release != nil {
			defer release()
		}
		if waited {
			if fresh, reloadErr := s.Queries.GetChatSession(ctx, cs.ID); reloadErr == nil {
				cs = fresh
			}
		}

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
			return false, summaryUpdated, nil
		}

		batch := foldable
		if len(batch) > rollingSummaryMaxDeltaMessages {
			batch = batch[:rollingSummaryMaxDeltaMessages]
		}

		attsByMsg := s.loadChatMessageAttachmentsMap(ctx, cs.WorkspaceID, batch)

		summaryCtx, cancel := context.WithTimeout(ctx, rollingSummaryTimeout)
		updated, genErr := s.generateRollingSummary(summaryCtx, curSummary, batch, attsByMsg)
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

func (s *TaskService) loadChatMessageAttachmentsMap(
	ctx context.Context,
	workspaceID pgtype.UUID,
	messages []db.ListSettledChatMessagesAfterCursorRow,
) map[pgtype.UUID][]db.Attachment {
	if len(messages) == 0 || !workspaceID.Valid {
		return nil
	}
	ids := make([]pgtype.UUID, 0, len(messages))
	for _, m := range messages {
		if m.ID.Valid {
			ids = append(ids, m.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	atts, err := s.Queries.ListAttachmentsByChatMessageIDs(ctx, db.ListAttachmentsByChatMessageIDsParams{
		Column1:     ids,
		WorkspaceID: workspaceID,
	})
	if err != nil || len(atts) == 0 {
		return nil
	}
	out := make(map[pgtype.UUID][]db.Attachment, len(atts))
	for _, a := range atts {
		if a.ChatMessageID.Valid {
			out[a.ChatMessageID] = append(out[a.ChatMessageID], a)
		}
	}
	return out
}

// FormatChatMessageAttachmentMetadata renders a compact, sanitized metadata
// marker (filenames and MIME types only — never URLs, storage keys, or file
// contents) so cold-start handoffs and fallback summaries know which visual or
// document files accompanied a message.
func FormatChatMessageAttachmentMetadata(atts []db.Attachment) string {
	if len(atts) == 0 {
		return ""
	}
	parts := make([]string, 0, min(len(atts), chatAttachmentMetadataLimit))
	for _, a := range atts {
		if len(parts) >= chatAttachmentMetadataLimit {
			break
		}
		name := truncateRollingSummaryRunes(sanitizeAttachmentMetadataToken(a.Filename), chatAttachmentTokenMaxRunes)
		if name == "" {
			name = "attachment"
		}
		ctype := truncateRollingSummaryRunes(sanitizeAttachmentMetadataToken(a.ContentType), chatAttachmentTokenMaxRunes)
		if ctype != "" {
			parts = append(parts, fmt.Sprintf("%s (%s)", name, ctype))
		} else {
			parts = append(parts, name)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	suffix := ""
	if len(atts) > chatAttachmentMetadataLimit {
		suffix = fmt.Sprintf(", +%d more", len(atts)-chatAttachmentMetadataLimit)
	}
	rendered := "[Attachments: " + strings.Join(parts, ", ") + suffix + "]"
	if utf8.RuneCountInString(rendered) > chatAttachmentMetadataMaxRunes {
		innerBudget := chatAttachmentMetadataMaxRunes - 2
		rendered = truncateRollingSummaryRunes(strings.TrimSuffix(rendered, "]"), innerBudget) + "]"
	}
	return rendered
}

func sanitizeAttachmentMetadataToken(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "[", "(")
	s = strings.ReplaceAll(s, "]", ")")
	return strings.TrimSpace(s)
}

func (s *TaskService) generateRollingSummary(
	ctx context.Context,
	existingSummary string,
	messages []db.ListSettledChatMessagesAfterCursorRow,
	attsByMsg map[pgtype.UUID][]db.Attachment,
) (string, error) {
	prompt := buildRollingSummaryPrompt(existingSummary, messages, attsByMsg)
	if prompt == "" {
		return strings.TrimSpace(existingSummary), nil
	}
	raw, err := s.RollingSummary.GenerateText(ctx, "", chatRollingSummarySystemPrompt, prompt)
	if err != nil {
		return "", err
	}
	return sanitizeRollingSummary(raw), nil
}

func buildRollingSummaryPrompt(
	existingSummary string,
	messages []db.ListSettledChatMessagesAfterCursorRow,
	attsByMsg map[pgtype.UUID][]db.Attachment,
) string {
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
	wroteAny := false
	for _, m := range messages {
		content := strings.TrimSpace(m.Content)
		attMeta := FormatChatMessageAttachmentMetadata(attsByMsg[m.ID])
		if content == "" && attMeta == "" {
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
		body := excerpt
		if attMeta != "" {
			if body != "" {
				body += " " + attMeta
			} else {
				body = attMeta
			}
		}
		fmt.Fprintf(&b, "[%s] %s\n\n", header, body)
		wroteAny = true
	}
	if !wroteAny {
		return ""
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
