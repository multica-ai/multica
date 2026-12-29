package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// StorageQuotaNoticeType is the Inbox type of the storage limit notice
// (MUL-12471).
const StorageQuotaNoticeType = "storage_quota_exceeded"

// deliverRejectionNotice tells the workspace's owners and admins that uploads
// are being refused, once per month or once per limit as Cloud asks. It is
// best-effort: a failure is logged and never changes the refusal.
func (q StorageQuota) deliverRejectionNotice(ctx context.Context, workspaceID pgtype.UUID, decision entitlement.Decision, period storagePeriod, used int64) {
	if q.TxStarter == nil || q.Overages.Queries == nil || decision.Gate.Notifications == nil {
		return
	}
	mode := decision.Gate.Notifications.OnRejection
	if mode != entitlement.NotificationFirstRejectionPerPeriod && mode != entitlement.NotificationFirstRejectionPerLimit {
		return
	}
	perLimit := mode == entitlement.NotificationFirstRejectionPerLimit
	if err := q.createRejectionNotice(ctx, workspaceID, gateLimit(decision), period, used, perLimit); err != nil {
		slog.WarnContext(ctx, "storage limit notice delivery failed; the refusal stands",
			"workspace_id", util.UUIDToString(workspaceID), "error", err)
	}
}

func (q StorageQuota) createRejectionNotice(ctx context.Context, workspaceID pgtype.UUID, limit int64, period storagePeriod, used int64, perLimit bool) error {
	tx, err := q.TxStarter.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin storage limit notice: %w", err)
	}
	defer tx.Rollback(ctx)
	qtx := q.Overages.Queries.WithTx(tx)
	// The claim holds the record's row lock until commit, so of the uploads an
	// agent has refused at once only one sends the notice.
	if _, err := qtx.ClaimEntitlementLimitRejectionNotice(ctx, db.ClaimEntitlementLimitRejectionNoticeParams{
		WorkspaceID: workspaceID,
		Gate:        string(entitlement.GateStorageBytes),
		PeriodStart: pgtype.Timestamptz{Time: period.start, Valid: true},
		PeriodEnd:   pgtype.Timestamptz{Time: period.end, Valid: true},
		LimitValue:  limit,
		PerLimit:    perLimit,
	}); errors.Is(err, pgx.ErrNoRows) {
		return nil // already notified at this limit
	} else if err != nil {
		return fmt.Errorf("claim storage limit notice: %w", err)
	}
	recipients, err := ListWorkspaceManagerNotificationRecipients(ctx, qtx, workspaceID)
	if err != nil {
		return fmt.Errorf("list storage limit notice recipients: %w", err)
	}
	body := fmt.Sprintf(
		"This workspace has used %s of its %s of attachment storage. New files that don't fit can't be uploaded until you free up space, upgrade the plan or add seats. Existing attachments aren't affected.",
		formatStorageSize(used), formatStorageSize(limit),
	)
	details, err := json.Marshal(map[string]string{
		"used_bytes":  strconv.FormatInt(used, 10),
		"limit_bytes": strconv.FormatInt(limit, 10),
	})
	if err != nil {
		return fmt.Errorf("marshal storage limit notice details: %w", err)
	}
	var pending inbox.Deferred
	delivered := 0
	for _, recipient := range recipients {
		_, inserted, err := inbox.Deliver(ctx, qtx, &pending, inbox.Notification{Params: db.CreateInboxItemParams{
			ID: dbid.NewV7(), WorkspaceID: workspaceID,
			RecipientType: recipient.Type, RecipientID: recipient.ID,
			Type: StorageQuotaNoticeType, Severity: "attention", IssueID: pgtype.UUID{},
			Title: "Attachment storage limit reached", Body: pgtype.Text{String: body, Valid: true},
			ActorType: pgtype.Text{String: "system", Valid: true}, ActorID: pgtype.UUID{},
			Details: details,
		}})
		if err != nil {
			return fmt.Errorf("create storage limit inbox item: %w", err)
		}
		if inserted {
			delivered++
		}
	}
	if delivered == 0 {
		// Roll the claim back so a later refusal can reach a manager added since.
		return nil
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit storage limit notice: %w", err)
	}
	pending.Flush(q.Bus)
	return nil
}

// formatStorageSize writes bytes for the notice's English fallback copy the
// way clients do (formatStorageBytes in packages/core/billing): decimal
// units, one decimal at most.
func formatStorageSize(bytes int64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	value := float64(max(bytes, 0))
	unit := 0
	// 999.95 already rounds to 1000 at one decimal.
	for value >= 999.95 && unit < len(units)-1 {
		value /= 1000
		unit++
	}
	return strconv.FormatFloat(math.Round(value*10)/10, 'f', -1, 64) + " " + units[unit]
}
