package telegram

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Why a connected bot receives no messages. Both last until somebody acts, so
// the installation shows them; an outage passes by itself and is only logged.
const (
	// ReceiveIssueTokenRejected: the token was replaced in @BotFather, or the
	// bot was deleted.
	ReceiveIssueTokenRejected = "token_rejected"
	// ReceiveIssueConflict: another program polls with the same token, or the
	// bot has a webhook.
	ReceiveIssueConflict = "conflict"
	// ReceiveIssueUnspecified stands for either of them towards somebody who
	// cannot connect or disconnect the bot.
	ReceiveIssueUnspecified = "unspecified"
)

// receiveSettle is how long polling has to go without a conflict before a bot
// counts as receiving again. Two programs on one token interrupt each other in
// turns, and the Supervisor waits up to 90 seconds between attempts, so a poll
// that works for less may only mean the other side is waiting. A conflict
// that comes back within it is one that lasts. A single getUpdates call from
// elsewhere interrupts the loop once, and is not shown.
const receiveSettle = 2 * time.Minute

// receiveRetry spaces the attempts to record that a bot receives again when
// that write fails: a busy chat answers many polls a second.
const receiveRetry = time.Minute

// receiveIssueOf reads the receive issue off a getUpdates failure, or "".
func receiveIssueOf(err error) string {
	if errors.Is(err, ErrConflict) {
		return ReceiveIssueConflict
	}
	var ae *apiError
	if errors.As(err, &ae) && ae.Code == http.StatusUnauthorized {
		return ReceiveIssueTokenRejected
	}
	return ""
}

// ReceiveIssueRecorder keeps what a polling loop found on its installation; an
// empty issue means the bot receives. sealedToken is the stored token the loop
// polls with: once the bot is connected again, a loop still running on the
// previous token has nothing to say about it.
type ReceiveIssueRecorder func(ctx context.Context, installationID pgtype.UUID, sealedToken, issue string) error

// NewReceiveIssueRecorder builds the ReceiveIssueRecorder on
// channel_installation. Open clients refetch when the issue changes.
func NewReceiveIssueRecorder(q *db.Queries, bus *events.Bus) ReceiveIssueRecorder {
	return func(ctx context.Context, installationID pgtype.UUID, sealedToken, issue string) error {
		workspaceID, err := q.SetTelegramReceiveIssue(ctx, db.SetTelegramReceiveIssueParams{
			ID: installationID, BotTokenEncrypted: sealedToken, ReceiveIssue: issue,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("telegram: record receive issue: %w", err)
		}
		bus.Publish(events.Event{
			Type:        protocol.EventTelegramInstallationUpdated,
			WorkspaceID: util.UUIDToString(workspaceID),
			ActorType:   "system",
			Payload:     map[string]any{"id": util.UUIDToString(installationID)},
		})
		return nil
	}
}
