package securityaudit

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// RecordAgentInvoked writes agent.invoked for a task that was just enqueued.
// Pass the q the task was inserted with so the row commits with the task. A
// failed write is isolated in a savepoint and never blocks the enqueue; the
// error return is always nil and kept for the call sites' shape.
//
// The actor is the task's accountable human: the person who started the run,
// or for an unattended chain (autopilot, webhook, agent-to-agent) the human at
// the top of it. originator_user_id (whose authority the run carries) and the
// attribution source are kept in details. Runs started outside a request
// (scheduler, webhooks) have no client address, which is expected.
func RecordAgentInvoked(ctx context.Context, q *db.Queries, task db.AgentTaskQueue, origin string) error {
	rc := fromContext(ctx)
	actor := task.AccountableUserID
	if !actor.Valid {
		actor = task.OriginatorUserID
	}

	details := map[string]any{"task_id": uuidString(task.ID), "origin": origin}
	putUUID(details, "issue_id", task.IssueID)
	putUUID(details, "chat_session_id", task.ChatSessionID)
	putUUID(details, "autopilot_run_id", task.AutopilotRunID)
	putUUID(details, "delegated_from_task_id", task.DelegatedFromTaskID)
	putUUID(details, "originator_user_id", task.OriginatorUserID)
	putUUID(details, "trigger_comment_id", task.TriggerCommentID)
	if task.OriginatorSource.Valid {
		details["attribution_source"] = task.OriginatorSource.String
	}
	if task.TriggerEvidenceKind.Valid {
		details["trigger_kind"] = task.TriggerEvidenceKind.String
	}
	raw, _ := json.Marshal(details)

	ipKey := ""
	if actor.Valid {
		ipKey = IPKey(rc.clientIP)
	}
	params := db.InsertAgentInvokedAuditEventParams{
		ID:             dbid.NewV7(),
		ActorID:        actor,
		CredentialType: text(rc.credentialType),
		CredentialRef:  text(rc.credentialRef),
		IpKey:          text(ipKey),
		ClientIp:       addrOrNil(rc.clientIP),
		RemoteAddr:     addrOrNil(rc.peerIP),
		UserAgent:      text(rc.userAgent),
		ClientPlatform: text(rc.clientPlatform),
		ClientVersion:  text(rc.clientVersion),
		RequestID:      text(rc.requestID),
		Details:        raw,
		AgentID:        task.AgentID,
	}
	writeIsolated(ctx, q, ActionAgentInvoked, func() error { return q.InsertAgentInvokedAuditEvent(ctx, params) })
	return nil
}

func putUUID(m map[string]any, key string, u pgtype.UUID) {
	if u.Valid {
		m[key] = uuidString(u)
	}
}

func uuidString(u pgtype.UUID) string {
	if !u.Valid {
		return ""
	}
	v, err := u.Value()
	if err != nil || v == nil {
		return ""
	}
	s, _ := v.(string)
	return s
}

// Retention is not configured here: it lives in the security_audit_policy
// table (365 days by default), so the table's append-only guard can hold the
// pruning path to it (migration 1055).

// PruneBatch deletes up to batch rows older than the retention policy, as
// the table owner through security_audit_prune.
func PruneBatch(ctx context.Context, q *db.Queries, batch int32) (int64, error) {
	return q.PruneSecurityAuditEvents(ctx, batch)
}

// AnonymizeActor clears the email and user-agent snapshots of a deleted
// account's rows and forgets its address history. Rows matched by the
// account's address instead of its id were cleared when it was deleted, by
// the security_audit_user_deleted trigger. actor_id stays, so the
// trail still links the account's actions together. The database refuses it
// for an account that is not deleted.
func AnonymizeActor(ctx context.Context, tx TxBeginner, userID pgtype.UUID) error {
	t, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	defer t.Rollback(ctx) //nolint:errcheck // no-op after commit
	q := db.New(t)
	if _, err := q.ForgetSecurityAuditUser(ctx, userID); err != nil {
		return err
	}
	if err := q.DeleteSecuritySeenIPsByUser(ctx, userID); err != nil {
		return err
	}
	return t.Commit(ctx)
}

// TxBeginner starts a transaction (a *pgxpool.Pool in production).
type TxBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}
