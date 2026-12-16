package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/internal/wakeupcallback"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// A callback condition waits for something outside any agent run to report
// that it ended: a command the daemon supervises exiting, a CI step, a hook.
// Creating the rule mints a single-use bearer token (returned once, stored
// only as its SHA-256); POST /api/wakeups/callback with that token stores the
// reported outcome and satisfies the condition, so the agent wakes when the
// work ends instead of checking back on a timer.
const (
	callbackConditionType = "callback"
	// callbackHintType is the input a delivered callback leaves on an issue
	// rule, so the scheduler evaluates it at once rather than on its next
	// check. It is a hint like any other and never becomes a run input.
	callbackHintType = "callback.received"
	// callbackSafetyPoll is how often a callback rule is evaluated without a
	// hint. Delivery hints the rule itself, so this only covers a hint lost
	// to a crash between commit and dispatch.
	callbackSafetyPoll = 10 * time.Minute
	// callbackLabelMax bounds the display label a client may give a callback
	// condition, such as the command it waits for.
	callbackLabelMax = 200
	// callbackRetention keeps used and orphaned callback rows for a week, as
	// wakeup receipts are kept.
	callbackRetention = 7 * 24 * time.Hour
)

var (
	// ErrWakeupCallbackNotFound: no callback has this token.
	ErrWakeupCallbackNotFound = errors.New("wakeup callback not found")
	// ErrWakeupCallbackUsed: the token was already used; callbacks are
	// single-use, so a replay is refused.
	ErrWakeupCallbackUsed = errors.New("wakeup callback already used")
	// ErrWakeupCallbackEnded: the rule the token belongs to has ended (fired,
	// passed its deadline, turned off, cancelled or deleted), which expires
	// the token with it.
	ErrWakeupCallbackEnded = errors.New("the wakeup this callback belongs to has ended")
)

// isCallbackCondition reports whether a stored or requested condition is a
// callback.
func isCallbackCondition(raw []byte) bool {
	if len(raw) == 0 {
		return false
	}
	var c struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(raw, &c) == nil && c.Type == callbackConditionType
}

// IsCallbackCondition is isCallbackCondition for handlers deciding whether to
// mint a token.
func IsCallbackCondition(raw []byte) bool { return isCallbackCondition(raw) }

func normalizeCallbackLabel(label string) (string, bool) {
	label = strings.Join(strings.Fields(label), " ")
	return label, utf8.RuneCountInString(label) <= callbackLabelMax
}

// insertWakeupCallback stores a new rule's callback credential and returns
// the condition with the callback's id filled in.
func insertWakeupCallback(ctx context.Context, tx pgx.Tx, workspaceID pgtype.UUID, kind string, wakeupID pgtype.UUID, hash []byte, condition []byte) ([]byte, error) {
	if len(hash) == 0 {
		return nil, errors.New("wakeup callback: token hash is required")
	}
	id := dbid.NewV7()
	if _, err := tx.Exec(ctx, "INSERT INTO wakeup_callback(id,workspace_id,wakeup_kind,wakeup_id,token_hash) VALUES($1,$2,$3,$4,$5)", id, workspaceID, kind, wakeupID, hash); err != nil {
		return nil, err
	}
	var c map[string]any
	if err := json.Unmarshal(condition, &c); err != nil {
		return nil, err
	}
	c["callback_id"] = util.UUIDToString(id)
	return json.Marshal(c)
}

// evaluateCallback reads a callback condition: it holds once the callback
// was delivered, and the observation is the reported outcome.
func evaluateCallback(ctx context.Context, tx pgx.Tx, workspaceID pgtype.UUID, raw []byte) (bool, string, map[string]any, error) {
	var c struct {
		CallbackID string `json:"callback_id"`
		Label      string `json:"label"`
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return false, "", nil, err
	}
	if c.CallbackID == "" {
		return false, "", nil, nil
	}
	var usedAt pgtype.Timestamptz
	var outcome []byte
	err := tx.QueryRow(ctx, "SELECT used_at,outcome FROM wakeup_callback WHERE id=$1 AND workspace_id=$2", c.CallbackID, workspaceID).Scan(&usedAt, &outcome)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, "", nil, nil
	}
	if err != nil {
		return false, "", nil, err
	}
	if !usedAt.Valid {
		return false, "", nil, nil
	}
	observed := map[string]any{"received_at": usedAt.Time.UTC().Format(time.RFC3339)}
	if c.Label != "" {
		observed["label"] = c.Label
	}
	if len(outcome) > 0 {
		observed["outcome"] = json.RawMessage(outcome)
	}
	return true, "callback:" + c.CallbackID, observed, nil
}

// WakeupCallbackService delivers callbacks to the rules they belong to.
type WakeupCallbackService struct {
	Tasks *TaskService
}

// WakeupCallbackDelivery says which rule a delivered callback reached.
type WakeupCallbackDelivery struct {
	WakeupKind string `json:"wakeup_kind"`
	WakeupID   string `json:"wakeup_id"`
}

// Deliver records a callback's outcome and wakes its rule. The token is
// single-use and lives only as long as its rule waits: a replay, an unknown
// token or a rule that has ended is refused, and nothing is recorded.
func (s *WakeupCallbackService) Deliver(ctx context.Context, token string, outcome wakeupcallback.Outcome) (WakeupCallbackDelivery, error) {
	var out WakeupCallbackDelivery
	if !wakeupcallback.WellFormed(token) {
		return out, ErrWakeupCallbackNotFound
	}
	payload, err := json.Marshal(outcome)
	if err != nil {
		return out, err
	}
	var issueRule db.IssueWakeup
	var chatID pgtype.UUID
	tx, err := s.Tasks.TxStarter.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	q := s.Tasks.Queries.WithTx(tx)
	var id, workspaceID, wakeupID pgtype.UUID
	var kind string
	var usedAt pgtype.Timestamptz
	err = tx.QueryRow(ctx, "SELECT id,workspace_id,wakeup_kind,wakeup_id,used_at FROM wakeup_callback WHERE token_hash=$1 FOR UPDATE", wakeupcallback.Hash(token)).Scan(&id, &workspaceID, &kind, &wakeupID, &usedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrWakeupCallbackNotFound
	}
	if err != nil {
		return out, err
	}
	if usedAt.Valid {
		return out, ErrWakeupCallbackUsed
	}
	var now time.Time
	if err = tx.QueryRow(ctx, "SELECT now()").Scan(&now); err != nil {
		return out, err
	}
	switch kind {
	case "issue":
		w, err := q.LockIssueWakeup(ctx, wakeupID)
		if errors.Is(err, pgx.ErrNoRows) {
			return out, ErrWakeupCallbackEnded
		}
		if err != nil {
			return out, err
		}
		if w.WorkspaceID != workspaceID || !w.Enabled || w.DisabledAt.Valid || w.LastTaskID.Valid || (w.ExpiresAt.Valid && !w.ExpiresAt.Time.After(now)) || !isCallbackCondition(w.Condition) {
			return out, ErrWakeupCallbackEnded
		}
		if _, err = tx.Exec(ctx, "UPDATE wakeup_callback SET used_at=$2,outcome=$3 WHERE id=$1", id, now, payload); err != nil {
			return out, err
		}
		hint, _ := json.Marshal(map[string]any{"callback_id": util.UUIDToString(id)})
		if _, err = q.RecordWakeupReceipt(ctx, db.RecordWakeupReceiptParams{ID: dbid.NewV7(), WakeupID: w.ID, Revision: w.Revision, EventKey: "callback:" + util.UUIDToString(id), EventType: callbackHintType, Payload: hint}); err != nil {
			return out, err
		}
		issueRule = w
	case "chat":
		w, err := q.LockChatWakeup(ctx, wakeupID)
		if errors.Is(err, pgx.ErrNoRows) {
			return out, ErrWakeupCallbackEnded
		}
		if err != nil {
			return out, err
		}
		if w.WorkspaceID != workspaceID || w.Status != "active" || !w.ExpiresAt.Time.After(now) || !isCallbackCondition(w.Condition) {
			return out, ErrWakeupCallbackEnded
		}
		if _, err = tx.Exec(ctx, "UPDATE wakeup_callback SET used_at=$2,outcome=$3 WHERE id=$1", id, now, payload); err != nil {
			return out, err
		}
		if _, err = tx.Exec(ctx, "UPDATE chat_wakeup SET next_eval_at=$2 WHERE id=$1", w.ID, now); err != nil {
			return out, err
		}
		chatID = w.ID
	default:
		return out, fmt.Errorf("wakeup callback: unknown kind %q", kind)
	}
	if err = tx.Commit(ctx); err != nil {
		return out, err
	}
	out = WakeupCallbackDelivery{WakeupKind: kind, WakeupID: util.UUIDToString(wakeupID)}
	// Wake the rule now rather than on the next scheduler pass, which retries
	// if this attempt loses a lock race. The delivery is already committed.
	if issueRule.ID.Valid {
		issues := IssueWakeupService{Tasks: s.Tasks}
		_ = issues.dispatch(context.WithoutCancel(ctx), issueRule)
	}
	if chatID.Valid {
		chats := ChatWakeupService{Tasks: s.Tasks}
		_, _ = chats.process(context.WithoutCancel(ctx), chatID)
	}
	return out, nil
}

// SweepWakeupCallbacks deletes callbacks used more than a week ago and those
// whose rule is gone or ended more than a week ago, and report-backs the same
// way.
func SweepWakeupCallbacks(ctx context.Context, starter TxStarter) error {
	tx, err := starter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	cutoff := time.Now().Add(-callbackRetention)
	_, err = tx.Exec(ctx, `DELETE FROM wakeup_callback c WHERE c.created_at < $1 AND (
		c.used_at IS NOT NULL
		OR (c.wakeup_kind='issue' AND NOT EXISTS (SELECT 1 FROM issue_wakeup w WHERE w.id=c.wakeup_id AND w.enabled))
		OR (c.wakeup_kind='chat' AND NOT EXISTS (SELECT 1 FROM chat_wakeup w WHERE w.id=c.wakeup_id AND w.status='active')))`, cutoff)
	if err != nil {
		return err
	}
	if err = sweepReportBacks(ctx, tx, cutoff); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
