package handler

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/featureflag"
)

// Keep the initial brief and the latest turns. Use the same settled-message
// filters as project handoff so queued follow-ups never enter an earlier turn.
// No user-wide memory, background summarizer or extra transcript is stored.
func (h *Handler) agentChatRecovery(ctx context.Context, cs db.ChatSession, current []pgtype.UUID) string {
	ctx = featureflag.WithEvalContext(ctx, featureflag.EvalContext{WorkspaceID: util.UUIDToString(cs.WorkspaceID)})
	if !featureflags.MulticaV1Enabled(ctx, h.FeatureFlags) {
		return ""
	}
	const opening, recent = 4, 24
	tail, err := h.Queries.ListRecentChatMessagesForHandoff(ctx, db.ListRecentChatMessagesForHandoffParams{
		ChatSessionID: cs.ID, Limit: opening + recent + 1,
	})
	if err != nil {
		slog.WarnContext(ctx, "load recent chat recovery messages failed", "session_id", cs.ID, "error", err)
		return ""
	}
	if len(tail) == 0 {
		return ""
	}
	var b strings.Builder
	appendMessage := func(id pgtype.UUID, role, text string) {
		if slices.Contains(current, id) || strings.TrimSpace(text) == "" {
			return
		}
		fmt.Fprintf(&b, "%s: %q\n", role, truncateRunesWithEllipsis(strings.TrimSpace(text), 500))
	}
	if len(tail) > opening+recent {
		first, err := h.Queries.ListSettledChatMessagesAfterCursor(ctx, db.ListSettledChatMessagesAfterCursorParams{ChatSessionID: cs.ID, RowLimit: opening})
		if err != nil {
			slog.WarnContext(ctx, "load opening chat recovery messages failed", "session_id", cs.ID, "error", err)
		} else {
			for _, m := range first {
				appendMessage(m.ID, m.Role, m.Content)
			}
		}
		b.WriteString("[Earlier turns omitted]\n")
		tail = tail[:recent]
	}
	for i := len(tail) - 1; i >= 0; i-- {
		m := tail[i]
		appendMessage(m.ID, m.Role, m.Content)
	}
	return b.String()
}
