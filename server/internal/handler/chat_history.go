package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/slack"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// ChatChannelHistoryReader reads a chat session's bound IM-channel history. The
// Slack reader (slack.History) satisfies it; a future platform registers its
// own. Two operations back the two agent commands: ChannelOverview is the
// channel table-of-contents (`multica chat history`), Thread reads one thread's
// messages (`multica chat thread [id]`). Both are scoped server-side to the
// session's own channel (MUL-3871).
type ChatChannelHistoryReader interface {
	ChannelOverview(ctx context.Context, chatSessionID pgtype.UUID, opts channel.HistoryOptions) (channel.HistoryPage, error)
	Thread(ctx context.Context, chatSessionID pgtype.UUID, threadID string, opts channel.HistoryOptions) (channel.HistoryPage, error)
}

type slackTaskSourceReader interface {
	TaskSource(context.Context, db.ChannelTaskDelivery, pgtype.UUID) *protocol.ChatSource
}

// ChatChannelHistoryResponse is the unified payload for both commands — the SAME
// shape no matter which channel backs the session, the agent never sees a
// per-platform API.
type ChatChannelHistoryResponse struct {
	ChannelID   string `json:"channel_id,omitempty"`
	ChannelName string `json:"channel_name,omitempty"`
	Permalink   string `json:"permalink,omitempty"`
	ChannelType string `json:"channel_type"`
	// ThreadID is set on a thread read: which thread the messages belong to.
	ThreadID string `json:"thread_id,omitempty"`
	// AnchorID is set on an --around window read: the centered message id.
	AnchorID   string                   `json:"anchor_id,omitempty"`
	Messages   []channel.HistoryMessage `json:"messages"`
	NextCursor string                   `json:"next_cursor,omitempty"`
	// Truncated indicates that additional neighbors or message content were
	// omitted to stay within the response size budget.
	Truncated bool `json:"truncated,omitempty"`
	// Note explains an empty result (e.g. the session is not channel-backed), so
	// the agent gets a clear answer instead of a bare empty list.
	Note string `json:"note,omitempty"`
}

// ChatHistorySearchMatch is a single bounded hit returned by
// GET /api/chat/history/search (`multica chat search`).
type ChatHistorySearchMatch struct {
	ID        string              `json:"id"`
	TS        string              `json:"ts"`
	Role      channel.HistoryRole `json:"role"`
	Author    string              `json:"author"`
	Snippet   string              `json:"snippet"`
	IsCheckin bool                `json:"is_checkin,omitempty"`
}

// ChatHistorySearchResponse is the payload for GET /api/chat/history/search.
type ChatHistorySearchResponse struct {
	Query         string                   `json:"query"`
	ChannelType   string                   `json:"channel_type,omitempty"`
	Matches       []ChatHistorySearchMatch `json:"matches"`
	TotalReturned int                      `json:"total_returned"`
	Truncated     bool                     `json:"truncated,omitempty"`
	Hint          string                   `json:"hint,omitempty"`
	Note          string                   `json:"note,omitempty"`
}

// GetChatChannelHistory serves `multica chat history` — the channel overview:
// recent top-level messages, each thread tagged with its id + reply count (no
// thread contents). The agent drills into a thread with `multica chat thread`.
//
// A chat session that is NOT backed by an IM channel has no channel overview to
// read — its history is the chat_message table itself (web chat, Feishu). For
// those, this endpoint falls back to returning that transcript, so the agent can
// reconstruct the conversation after a lost resume instead of being told nothing
// is readable (see the continuity-notice split in execenv).
func (h *Handler) GetChatChannelHistory(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.chatHistorySession(w, r)
	if !ok {
		return
	}
	if aroundRaw := strings.TrimSpace(r.URL.Query().Get("around")); aroundRaw != "" {
		if strings.TrimSpace(r.URL.Query().Get("before")) != "" {
			writeError(w, http.StatusBadRequest, "cannot combine around and before parameters")
			return
		}
		if strings.TrimSpace(r.URL.Query().Get("topic")) != "" {
			writeError(w, http.StatusBadRequest, "cannot combine around and topic parameters")
			return
		}
		h.respondChatHistoryAround(w, r, scope, aroundRaw)
		return
	}
	if !h.chatHistoryTopicFilter(w, r, &scope) {
		return
	}
	var page channel.HistoryPage
	var err error
	if h.SlackHistory == nil || scope.topicFiltered() {
		// No Slack integration configured, so the session cannot be Slack-backed:
		// serve the stored transcript directly. Without this a no-Slack deployment
		// — the exact one this feature targets — would dead-end on a "no channel
		// integration" note and never reach the transcript.
		page, err = h.chatMessageHistory(r, scope)
	} else {
		page, err = h.SlackHistory.ChannelOverview(r.Context(), scope.sessionID, scope.historyOptions(r))
		if errors.Is(err, slack.ErrNoSlackSession) {
			// Not Slack-backed: read the session's own stored transcript instead.
			page, err = h.chatMessageHistory(r, scope)
		}
	}
	h.respondChatHistory(w, r, scope.sessionID, page, err)
}

// chatMessageHistory reads a chat session's own stored transcript (chat_message)
// as a channel.HistoryPage, oldest-first, honoring the shared ?limit / ?before
// paging contract. It backs `multica chat history` for sessions with no IM
// channel (web chat, Feishu, WeCom, DingTalk), whose history lives only in
// Multica — there is no platform to read back. It pages through the same
// (created_at, id) cursor the frontend's message list uses, so an agent can walk
// a long session back without re-reading the recent window each time.
func (h *Handler) chatMessageHistory(r *http.Request, scope chatHistoryScope) (channel.HistoryPage, error) {
	limit := clampTranscriptLimit(parseHistoryLimit(r.URL.Query().Get("limit")))
	beforeCreatedAt, beforeID := parseTranscriptCursor(r.URL.Query().Get("before"))
	var messages []db.ChatMessage
	var err error
	if scope.contextRevision.Valid {
		messages, err = h.Queries.ListChatMessagesPageForChannelContext(r.Context(), db.ListChatMessagesPageForChannelContextParams{
			ChatSessionID: scope.sessionID, ChannelContextRevision: scope.contextRevision,
			PageLimit: int32(limit), BeforeCreatedAt: beforeCreatedAt, BeforeID: beforeID,
		})
	} else {
		messages, err = h.Queries.ListChatMessagesPage(r.Context(), db.ListChatMessagesPageParams{
			ChatSessionID: scope.sessionID, Limit: int32(limit),
			BeforeCreatedAt: beforeCreatedAt, BeforeID: beforeID,
			TopicID: scope.topicID, GeneralOnly: scope.generalOnly,
		})
	}
	if err != nil {
		return channel.HistoryPage{}, err
	}
	// ListChatMessagesPage returns newest-first; the channel contract is
	// oldest-first, so emit the rows in reverse.
	out := make([]channel.HistoryMessage, 0, len(messages))
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		role := channel.HistoryRoleUser
		if m.Role == "assistant" {
			role = channel.HistoryRoleAssistant
		}
		out = append(out, channel.HistoryMessage{
			ID:     uuidToString(m.ID),
			Role:   role,
			Text:   m.Content,
			Author: transcriptAuthor(role),
			TS:     m.CreatedAt.Time.UTC().Format(time.RFC3339Nano),
		})
	}
	// Name the platform the transcript came from. HistoryPage.ChannelType is
	// documented as empty ONLY for a session bound to no channel, so leaving it
	// unset here would tell a Feishu/WeCom/DingTalk agent it is in a web-only
	// chat — and would disagree with the empty-read path below, which already
	// reports the bound platform for the very same session.
	channelType, err := h.sessionChannelType(r.Context(), scope.sessionID)
	if err != nil {
		return channel.HistoryPage{}, fmt.Errorf("%w: %w", errChannelBindingRead, err)
	}
	page := channel.HistoryPage{ChannelType: channelType, Messages: out}
	// Advertise a cursor when a full page came back, so the agent can page to
	// older messages (mirrors the Slack reader's "more may exist" signal).
	if len(messages) == limit && len(out) > 0 {
		oldest := messages[len(messages)-1]
		page.NextCursor = transcriptCursor(oldest.CreatedAt.Time, oldest.ID)
	}
	return page, nil
}

// Transcript paging bounds, mirroring the Slack reader's clamp so an agent
// cannot dump a long session's whole transcript into its context.
const (
	defaultTranscriptLimit = 30
	maxTranscriptLimit     = 50

	defaultAroundWindow    = 4
	maxAroundWindow        = 10
	aroundAnchorMaxRunes   = 3000
	aroundNeighborMaxRunes = 1500
	aroundTotalMaxRunes    = 12000

	defaultChatSearchLimit    = 10
	maxChatSearchLimit        = 20
	maxChatSearchQueryRunes   = 200
	maxChatSearchTokens       = 6
	chatSearchSnippetMaxRunes = 500
	chatSearchTotalMaxRunes   = 6000
	chatSearchTimeout         = 5 * time.Second
)

func clampAroundWindow(n int) int {
	if n <= 0 {
		return defaultAroundWindow
	}
	if n > maxAroundWindow {
		return maxAroundWindow
	}
	return n
}

func clampChatSearchLimit(n int) int {
	if n <= 0 {
		return defaultChatSearchLimit
	}
	if n > maxChatSearchLimit {
		return maxChatSearchLimit
	}
	return n
}

// respondChatHistoryAround serves `multica chat history --around <message_id>`
// by fetching a bounded chronological slice centered on an anchor message
// strictly within the caller's own session and channel context revision.
func (h *Handler) respondChatHistoryAround(w http.ResponseWriter, r *http.Request, scope chatHistoryScope, aroundRaw string) {
	anchorUUID, err := util.ParseUUID(aroundRaw)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid around message id")
		return
	}
	window := clampAroundWindow(parseHistoryLimit(r.URL.Query().Get("window")))
	ctx, cancel := context.WithTimeout(r.Context(), chatSearchTimeout)
	defer cancel()

	anchor, err := h.Queries.GetVisibleChatMessageInSession(ctx, db.GetVisibleChatMessageInSessionParams{
		ID:                     anchorUUID,
		ChatSessionID:          scope.sessionID,
		ChannelContextRevision: scope.contextRevision,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "message not found in this chat session")
			return
		}
		slog.Error("chat history around anchor lookup failed", append(logger.RequestAttrs(r),
			"error", err, "chat_session_id", uuidToString(scope.sessionID))...)
		writeError(w, http.StatusInternalServerError, "failed to read chat history")
		return
	}

	beforeRows, err := h.Queries.ListChatMessagesBeforeAnchor(ctx, db.ListChatMessagesBeforeAnchorParams{
		ChatSessionID:          scope.sessionID,
		AnchorCreatedAt:        anchor.CreatedAt,
		AnchorID:               anchor.ID,
		ChannelContextRevision: scope.contextRevision,
		RowLimit:               int32(window),
	})
	if err != nil {
		slog.Error("chat history around before query failed", append(logger.RequestAttrs(r),
			"error", err, "chat_session_id", uuidToString(scope.sessionID))...)
		writeError(w, http.StatusInternalServerError, "failed to read chat history")
		return
	}

	afterRows, err := h.Queries.ListChatMessagesAfterAnchor(ctx, db.ListChatMessagesAfterAnchorParams{
		ChatSessionID:          scope.sessionID,
		AnchorCreatedAt:        anchor.CreatedAt,
		AnchorID:               anchor.ID,
		ChannelContextRevision: scope.contextRevision,
		RowLimit:               int32(window),
	})
	if err != nil {
		slog.Error("chat history around after query failed", append(logger.RequestAttrs(r),
			"error", err, "chat_session_id", uuidToString(scope.sessionID))...)
		writeError(w, http.StatusInternalServerError, "failed to read chat history")
		return
	}

	channelType, err := h.sessionChannelType(ctx, scope.sessionID)
	if err != nil {
		slog.Error("chat session channel binding read failed", append(logger.RequestAttrs(r),
			"error", err, "chat_session_id", uuidToString(scope.sessionID))...)
		writeError(w, http.StatusInternalServerError, "failed to read chat session channel binding")
		return
	}

	messages, truncated := buildAroundWindowMessages(anchor, beforeRows, afterRows, aroundAnchorMaxRunes, aroundNeighborMaxRunes, aroundTotalMaxRunes)
	writeJSON(w, http.StatusOK, ChatChannelHistoryResponse{
		ChannelType: channelType,
		AnchorID:    uuidToString(anchor.ID),
		Messages:    messages,
		Truncated:   truncated,
	})
}

func chatMessageToHistoryMessage(m db.ChatMessage, maxRunes int) (channel.HistoryMessage, bool) {
	role := channel.HistoryRoleUser
	if m.Role == "assistant" {
		role = channel.HistoryRoleAssistant
	}
	text, cut := capHistoryTextRunes(m.Content, maxRunes)
	return channel.HistoryMessage{
		ID:     uuidToString(m.ID),
		Role:   role,
		Text:   text,
		Author: transcriptAuthor(role),
		TS:     m.CreatedAt.Time.UTC().Format(time.RFC3339Nano),
	}, cut
}

func capHistoryTextRunes(s string, maxRunes int) (string, bool) {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s, false
	}
	runes := []rune(s)
	return strings.TrimSpace(string(runes[:maxRunes])) + "…", true
}

// buildAroundWindowMessages expands outward symmetrically from anchor while
// respecting per-message and total rune budgets. Each side stops as soon as
// its next neighbor exceeds the remaining budget so the returned slice is
// always a contiguous chronological window around the anchor with no gaps.
func buildAroundWindowMessages(
	anchor db.ChatMessage,
	beforeDesc []db.ChatMessage,
	afterAsc []db.ChatMessage,
	anchorMax int,
	neighborMax int,
	totalMax int,
) ([]channel.HistoryMessage, bool) {
	anchorMsg, truncated := chatMessageToHistoryMessage(anchor, anchorMax)
	used := utf8.RuneCountInString(anchorMsg.Text)

	selectedBefore := make([]channel.HistoryMessage, 0, len(beforeDesc))
	selectedAfter := make([]channel.HistoryMessage, 0, len(afterAsc))
	beforeBlocked := false
	afterBlocked := false

	maxSide := len(beforeDesc)
	if len(afterAsc) > maxSide {
		maxSide = len(afterAsc)
	}
	for i := 0; i < maxSide; i++ {
		if i < len(beforeDesc) {
			if beforeBlocked {
				truncated = true
			} else {
				msg, cut := chatMessageToHistoryMessage(beforeDesc[i], neighborMax)
				cost := utf8.RuneCountInString(msg.Text)
				if used+cost <= totalMax {
					selectedBefore = append(selectedBefore, msg)
					used += cost
					if cut {
						truncated = true
					}
				} else {
					beforeBlocked = true
					truncated = true
				}
			}
		}
		if i < len(afterAsc) {
			if afterBlocked {
				truncated = true
			} else {
				msg, cut := chatMessageToHistoryMessage(afterAsc[i], neighborMax)
				cost := utf8.RuneCountInString(msg.Text)
				if used+cost <= totalMax {
					selectedAfter = append(selectedAfter, msg)
					used += cost
					if cut {
						truncated = true
					}
				} else {
					afterBlocked = true
					truncated = true
				}
			}
		}
	}

	out := make([]channel.HistoryMessage, 0, len(selectedBefore)+1+len(selectedAfter))
	for i := len(selectedBefore) - 1; i >= 0; i-- {
		out = append(out, selectedBefore[i])
	}
	out = append(out, anchorMsg)
	out = append(out, selectedAfter...)
	return out, truncated
}

// SearchChatHistory serves GET /api/chat/history/search (`multica chat search`),
// searching stored messages strictly within the calling task's own chat session.
func (h *Handler) SearchChatHistory(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.chatHistorySession(w, r)
	if !ok {
		return
	}
	rawQuery := strings.TrimSpace(r.URL.Query().Get("q"))
	if rawQuery == "" {
		writeError(w, http.StatusBadRequest, "query parameter q is required")
		return
	}
	if utf8.RuneCountInString(rawQuery) > maxChatSearchQueryRunes {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("query exceeds maximum length of %d characters", maxChatSearchQueryRunes))
		return
	}
	tokens := parseChatSearchTokens(rawQuery, maxChatSearchTokens)
	if len(tokens) == 0 {
		writeError(w, http.StatusBadRequest, "query parameter q is required")
		return
	}
	patterns := make([]string, len(tokens))
	for i, tok := range tokens {
		patterns[i] = "%" + escapeChatSearchLike(tok) + "%"
	}

	limit := clampChatSearchLimit(parseHistoryLimit(r.URL.Query().Get("limit")))
	excludeCheckins := parseQueryBool(r.URL.Query().Get("exclude_checkins"))

	ctx, cancel := context.WithTimeout(r.Context(), chatSearchTimeout)
	defer cancel()

	rows, err := h.Queries.SearchChatSessionMessages(ctx, db.SearchChatSessionMessagesParams{
		ChatSessionID:          scope.sessionID,
		ChannelContextRevision: scope.contextRevision,
		ExcludeCheckins:        excludeCheckins,
		Patterns:               patterns,
		RowLimit:               int32(limit + 1),
	})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			writeError(w, http.StatusServiceUnavailable, "chat history search timed out")
			return
		}
		slog.Error("chat history search failed", append(logger.RequestAttrs(r),
			"error", err, "chat_session_id", uuidToString(scope.sessionID))...)
		writeError(w, http.StatusInternalServerError, "failed to search chat history")
		return
	}

	truncated := false
	if len(rows) > limit {
		rows = rows[:limit]
		truncated = true
	}

	matches := make([]ChatHistorySearchMatch, 0, len(rows))
	usedRunes := 0
	for _, row := range rows {
		snippet := extractSearchSnippet(row.Content, tokens, chatSearchSnippetMaxRunes)
		cost := utf8.RuneCountInString(snippet)
		if len(matches) > 0 && usedRunes+cost > chatSearchTotalMaxRunes {
			truncated = true
			break
		}
		role := channel.HistoryRoleUser
		if row.Role == "assistant" {
			role = channel.HistoryRoleAssistant
		}
		matches = append(matches, ChatHistorySearchMatch{
			ID:        uuidToString(row.ID),
			TS:        row.CreatedAt.Time.UTC().Format(time.RFC3339Nano),
			Role:      role,
			Author:    transcriptAuthor(role),
			Snippet:   snippet,
			IsCheckin: row.IsCheckin,
		})
		usedRunes += cost
	}

	channelType, err := h.sessionChannelType(ctx, scope.sessionID)
	if err != nil {
		slog.Error("chat session channel binding read failed", append(logger.RequestAttrs(r),
			"error", err, "chat_session_id", uuidToString(scope.sessionID))...)
		writeError(w, http.StatusInternalServerError, "failed to read chat session channel binding")
		return
	}

	resp := ChatHistorySearchResponse{
		Query:         rawQuery,
		ChannelType:   channelType,
		Matches:       matches,
		TotalReturned: len(matches),
		Truncated:     truncated,
	}
	if len(matches) > 0 {
		resp.Hint = "To inspect surrounding messages verbatim, run: multica chat history --around <id> --window 4"
	} else if channelType == "slack" {
		resp.Note = "Searched stored session messages; for full Slack channel history use multica chat history or multica chat thread."
	}
	writeJSON(w, http.StatusOK, resp)
}

func parseChatSearchTokens(raw string, maxTokens int) []string {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(fields))
	out := make([]string, 0, min(len(fields), maxTokens))
	for _, f := range fields {
		lower := strings.ToLower(f)
		if _, dup := seen[lower]; dup {
			continue
		}
		seen[lower] = struct{}{}
		out = append(out, f)
		if len(out) >= maxTokens {
			break
		}
	}
	return out
}

func escapeChatSearchLike(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '\\', '%', '_':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func parseQueryBool(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

// extractSearchSnippet centers a bounded rune window around the earliest
// case-insensitive token match so long messages always show the matched term
// in context without secondary LLM summarization.
func extractSearchSnippet(content string, tokens []string, maxRunes int) string {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" || maxRunes <= 0 {
		return trimmed
	}
	runes := []rune(trimmed)
	if len(runes) <= maxRunes {
		return trimmed
	}

	lowerRunes := []rune(strings.ToLower(trimmed))
	matchPos := -1
	for _, tok := range tokens {
		tokRunes := []rune(strings.ToLower(tok))
		if len(tokRunes) == 0 {
			continue
		}
		if idx := indexRunes(lowerRunes, tokRunes); idx >= 0 {
			if matchPos < 0 || idx < matchPos {
				matchPos = idx
			}
		}
	}

	start := 0
	if matchPos >= 0 {
		lead := maxRunes / 3
		if matchPos > lead {
			start = matchPos - lead
		}
		if start+maxRunes > len(runes) {
			start = len(runes) - maxRunes
		}
		if start < 0 {
			start = 0
		}
	}
	end := start + maxRunes
	if end > len(runes) {
		end = len(runes)
	}

	var b strings.Builder
	if start > 0 {
		b.WriteString("…")
	}
	b.WriteString(strings.TrimSpace(string(runes[start:end])))
	if end < len(runes) {
		b.WriteString("…")
	}
	return b.String()
}

func indexRunes(haystack, needle []rune) int {
	if len(needle) == 0 || len(needle) > len(haystack) {
		return -1
	}
	limit := len(haystack) - len(needle)
	for i := 0; i <= limit; i++ {
		matched := true
		for j := range needle {
			if haystack[i+j] != needle[j] {
				matched = false
				break
			}
		}
		if matched {
			return i
		}
	}
	return -1
}

func clampTranscriptLimit(n int) int {
	if n <= 0 {
		return defaultTranscriptLimit
	}
	if n > maxTranscriptLimit {
		return maxTranscriptLimit
	}
	return n
}

// transcriptCursor encodes a (created_at, id) pair into the opaque ?before
// cursor the channel contract uses. The transcript pages by the same
// (created_at, id) tuple as the frontend's message list, so the cursor must
// carry both halves; RFC3339Nano keeps the timestamp lossless and readable to
// an agent that inspects it.
func transcriptCursor(createdAt time.Time, id pgtype.UUID) string {
	return createdAt.UTC().Format(time.RFC3339Nano) + "|" + uuidToString(id)
}

// parseTranscriptCursor splits a ?before cursor back into the (created_at, id)
// tuple ListChatMessagesPage pages by. A missing or malformed cursor returns
// zero values so the read starts at the most recent messages.
func parseTranscriptCursor(before string) (pgtype.Timestamptz, pgtype.UUID) {
	ts, id, ok := strings.Cut(before, "|")
	if !ok {
		return pgtype.Timestamptz{}, pgtype.UUID{}
	}
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return pgtype.Timestamptz{}, pgtype.UUID{}
	}
	uid, err := util.ParseUUID(id)
	if err != nil {
		return pgtype.Timestamptz{}, pgtype.UUID{}
	}
	return pgtype.Timestamptz{Time: t, Valid: true}, uid
}

// transcriptAuthor labels a chat_message row with the channel vocabulary
// ("Bot" / "User") rather than the raw role string, so an agent reading the
// transcript sees the same author kinds as the Slack path instead of literal
// "user" / "assistant".
func transcriptAuthor(role channel.HistoryRole) string {
	if role == channel.HistoryRoleAssistant {
		return "Bot"
	}
	return "User"
}

// GetChatThread serves `multica chat thread [id]` — one thread's messages. With
// ?id it reads that specific thread; without, the thread the session is in. The
// channel stays server-pinned to the session, so the id is only a within-channel
// locator.
func (h *Handler) GetChatThread(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.chatHistorySession(w, r)
	if !ok {
		return
	}
	if h.SlackHistory == nil {
		h.writeNoChannelIntegration(w)
		return
	}
	threadID := r.URL.Query().Get("id")
	page, err := h.SlackHistory.Thread(r.Context(), scope.sessionID, threadID, scope.historyOptions(r))
	h.respondChatHistory(w, r, scope.sessionID, page, err)
}

// chatHistorySession authorizes the request and returns the caller's own chat
// session. It is authorized by the task-scoped token alone: the auth middleware
// deletes client-supplied X-Actor-Source / X-Agent-ID / X-Task-ID from every
// request and re-stamps them only on the mat_ branch (MUL-3428), so a normal
// JWT / mul_ PAT arrives here carrying no task context at all.
//
// The actor check stays anyway, and stays load-bearing: this endpoint returns
// another member's chat history if its task binding is ever wrong, so it names
// the credential it requires rather than inheriting that guarantee silently
// from a middleware two layers away.
type chatHistoryScope struct {
	sessionID       pgtype.UUID
	contextRevision pgtype.Int8
	historyStart    string
	historyEnd      string
	boundaryPending bool
	// topicID or generalOnly narrow the stored transcript to one topic or to
	// the general stream (`multica chat history --topic`).
	topicID     pgtype.UUID
	generalOnly bool
}

func (s chatHistoryScope) topicFiltered() bool { return s.topicID.Valid || s.generalOnly }

// chatHistoryTopicFilter reads ?topic (a topic reference or "general") into
// the scope. It needs chat topics on and a chat with no messaging channel.
func (h *Handler) chatHistoryTopicFilter(w http.ResponseWriter, r *http.Request, scope *chatHistoryScope) bool {
	ref := strings.TrimSpace(r.URL.Query().Get("topic"))
	if ref == "" {
		return true
	}
	if !h.chatTopicsEnabled(r) {
		writeError(w, http.StatusBadRequest, "chat topics are not enabled")
		return false
	}
	topics := h.chatTopics()
	session, err := h.Queries.GetChatSession(r.Context(), scope.sessionID)
	if err != nil {
		chatTopicError(w, r, err)
		return false
	}
	if err := topics.RequireTopicSession(r.Context(), session); err != nil {
		chatTopicError(w, r, err)
		return false
	}
	if strings.EqualFold(ref, service.ChatTopicGeneral) {
		scope.generalOnly = true
		return true
	}
	topic, err := topics.Resolve(r.Context(), scope.sessionID, ref)
	if err != nil {
		chatTopicError(w, r, err)
		return false
	}
	scope.topicID = topic.ID
	return true
}

func (s chatHistoryScope) historyOptions(r *http.Request) channel.HistoryOptions {
	opts := historyOptionsFrom(r)
	opts.BoundaryPending = s.boundaryPending
	opts.After = s.historyStart
	opts.Until = s.historyEnd
	if s.contextRevision.Valid {
		opts.ContextRevision = s.contextRevision.Int64
	}
	return opts
}

func (h *Handler) chatHistorySession(w http.ResponseWriter, r *http.Request) (chatHistoryScope, bool) {
	if r.Header.Get("X-Actor-Source") != "task_token" {
		writeError(w, http.StatusForbidden, "chat history is only available from within an agent task")
		return chatHistoryScope{}, false
	}
	taskIDHeader := r.Header.Get("X-Task-ID")
	if taskIDHeader == "" {
		writeError(w, http.StatusBadRequest, "missing task context")
		return chatHistoryScope{}, false
	}
	taskUUID, err := util.ParseUUID(taskIDHeader)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid task id")
		return chatHistoryScope{}, false
	}
	task, err := h.Queries.GetAgentTask(r.Context(), taskUUID)
	if err != nil {
		writeError(w, http.StatusNotFound, "task not found")
		return chatHistoryScope{}, false
	}
	if !task.ChatSessionID.Valid {
		writeError(w, http.StatusBadRequest, "this task is not a chat task")
		return chatHistoryScope{}, false
	}
	// Defense in depth: load the session and confirm it lives in the token's
	// stamped workspace. The token→task binding already guarantees the agent can
	// only reach its own task; this makes a future wiring regression fail closed.
	session, err := h.Queries.GetChatSession(r.Context(), task.ChatSessionID)
	if err != nil || session.IsProjectChannel {
		writeError(w, http.StatusNotFound, "chat session not found")
		return chatHistoryScope{}, false
	}
	if ws := ctxWorkspaceID(r.Context()); ws != "" && uuidToString(session.WorkspaceID) != ws {
		writeError(w, http.StatusForbidden, "chat session does not belong to this workspace")
		return chatHistoryScope{}, false
	}
	scope := chatHistoryScope{sessionID: task.ChatSessionID, contextRevision: task.ChannelContextRevision}
	if task.ChannelContextRevision.Valid {
		generation, err := h.Queries.GetChannelChatContextGeneration(r.Context(), db.GetChannelChatContextGenerationParams{
			ChatSessionID: task.ChatSessionID, Revision: task.ChannelContextRevision.Int64,
		})
		if err != nil {
			writeError(w, http.StatusNotFound, "chat context generation not found")
			return chatHistoryScope{}, false
		}
		scope.historyStart = generation.HistoryStartMessageID.String
		scope.historyEnd = generation.HistoryEndMessageID.String
		scope.boundaryPending = generation.HistoryBoundaryPending
	}
	return scope, true
}

// respondChatHistory writes the shared response: a note (200) when the session
// is not channel-backed, a 502 on a real read failure, the page otherwise.
func (h *Handler) respondChatHistory(w http.ResponseWriter, r *http.Request, sessionID pgtype.UUID, page channel.HistoryPage, err error) {
	if err != nil {
		if errors.Is(err, slack.ErrNoSlackSession) {
			// One read of the binding, two derived fields. Reading it twice
			// lets an archive land between them and produce a response whose
			// channel_type names a platform while its note says there is no
			// channel.
			channelType, bindingErr := h.sessionChannelType(r.Context(), sessionID)
			if bindingErr != nil {
				slog.Error("chat session channel binding read failed", append(logger.RequestAttrs(r),
					"error", bindingErr, "chat_session_id", uuidToString(sessionID))...)
				writeError(w, http.StatusInternalServerError, "failed to read chat session channel binding")
				return
			}
			writeJSON(w, http.StatusOK, ChatChannelHistoryResponse{
				ChannelType: channelType,
				Messages:    []channel.HistoryMessage{},
				Note:        noHistoryNote(channelType),
			})
			return
		}
		if errors.Is(err, errChannelBindingRead) {
			slog.Error("chat session channel binding read failed", append(logger.RequestAttrs(r),
				"error", err, "chat_session_id", uuidToString(sessionID))...)
			writeError(w, http.StatusInternalServerError, "failed to read chat session channel binding")
			return
		}
		slog.Error("chat channel history read failed", append(logger.RequestAttrs(r),
			"error", err, "chat_session_id", uuidToString(sessionID))...)
		writeError(w, http.StatusBadGateway, "failed to read channel history")
		return
	}
	messages := page.Messages
	if messages == nil {
		messages = []channel.HistoryMessage{}
	}
	writeJSON(w, http.StatusOK, ChatChannelHistoryResponse{
		ChannelType: page.ChannelType,
		ChannelID:   page.ChannelID,
		ChannelName: page.ChannelName,
		Permalink:   page.Permalink,
		ThreadID:    page.ThreadID,
		Messages:    messages,
		NextCursor:  page.NextCursor,
	})
}

func (h *Handler) writeNoChannelIntegration(w http.ResponseWriter) {
	writeJSON(w, http.StatusOK, ChatChannelHistoryResponse{
		Messages: []channel.HistoryMessage{},
		Note:     "No chat channel integration is configured on this server.",
	})
}

// historyOptionsFrom reads the shared ?limit / ?before paging params.
func historyOptionsFrom(r *http.Request) channel.HistoryOptions {
	return channel.HistoryOptions{
		Limit:  parseHistoryLimit(r.URL.Query().Get("limit")),
		Before: r.URL.Query().Get("before"),
	}
}

// parseHistoryLimit reads the ?limit query param, ignoring junk (the reader
// clamps the range). 0 means "use the reader's default".
func parseHistoryLimit(raw string) int {
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// noHistoryNote explains an empty read in terms the agent can act on. It is a
// pure function of the channel type its caller already resolved, so the note
// and the response's channel_type cannot disagree.
//
// The reader is Slack-only, so every other platform lands here — and the note
// said "this conversation is not connected to a chat channel", which for a
// WeCom, Lark or DingTalk session is simply false. An agent told it is in a
// web-only conversation reasons differently about who can see its answer than
// one told it is in a group whose backlog it cannot read, and that is a
// difference worth not lying about.
func noHistoryNote(channelType string) string {
	if channelType == "" {
		return "This conversation is not connected to a chat channel, so there is no channel history to read."
	}
	return "This conversation is on " + channelType + ", whose backlog this server cannot read. You can see the messages addressed to you in this session, but not the rest of the room."
}

// errChannelBindingRead marks a transcript read whose MESSAGES were fetched but
// whose channel binding could not be. It is not an upstream channel failure, so
// respondChatHistory answers it like the empty-read path answers the same
// failure — one status code for one cause, whether or not the session happened
// to have messages.
var errChannelBindingRead = errors.New("chat session channel binding read failed")

// sessionChannelType names the platform behind a session, or "" when there is
// none. Channel-agnostic on purpose: a per-platform lookup here would go blind
// the next time a channel is added, which is exactly how the note above came
// to be wrong.
//
// Only "no such row" means "no channel". Any other failure is us being unable
// to tell, and answering "" there hands the agent the very note this change
// removes — a WeCom or Lark session told it is web-only, on a 200, because a
// connection blipped. The caller reports that rather than guessing, the same
// way the archive path refuses to guess about the same read.
func (h *Handler) sessionChannelType(ctx context.Context, sessionID pgtype.UUID) (string, error) {
	if h.Queries == nil || !sessionID.Valid {
		return "", nil
	}
	binding, err := h.Queries.GetChannelChatSessionBindingBySessionAny(ctx, sessionID)
	switch {
	case err == nil:
		return binding.ChannelType, nil
	case errors.Is(err, pgx.ErrNoRows):
		return "", nil
	default:
		return "", err
	}
}
