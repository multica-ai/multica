// Package securityaudit writes the security audit trail
// (security_audit_event): who did what, with which credential, from where.
//
// Every row is filled from two sources. The caller supplies the action, the
// target and the details. The request context supplies the rest: the
// authenticated principal and the client address, user agent and request ID
// that middleware.RequestMetadata recorded. Calls outside a request (the
// scheduler, background workers) simply leave those columns empty.
//
// details carries key names, prefixes, counts and similar metadata. Callers
// must never put a secret value in it.
package securityaudit

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/netip"
	"strings"

	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/middleware"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// Actor types.
const (
	ActorMember    = "member"
	ActorAgent     = "agent"
	ActorSystem    = "system"
	ActorAnonymous = "anonymous"
)

// Outcomes.
const (
	OutcomeSuccess = "success"
	OutcomeFailure = "failure"
	OutcomeDenied  = "denied"
)

// Severities.
const (
	SeverityInfo   = "info"
	SeverityMedium = "medium"
	SeverityHigh   = "high"
)

// maxDetailsBytes bounds the details document. Details are metadata (key
// names, counts); anything larger is a caller bug and is replaced by a marker
// rather than failing the write.
const maxDetailsBytes = 16 << 10

// Event is one audit record as the caller describes it.
type Event struct {
	// WorkspaceID is empty for account-level events (sign-ins, personal
	// tokens).
	WorkspaceID string
	// ActorType and ActorID default to the request principal: the member
	// for user credentials, the agent for task tokens, anonymous otherwise.
	ActorType string
	ActorID   string
	// ActorEmail defaults to the member's current email.
	ActorEmail string

	Action      string
	TargetType  string
	TargetID    string
	TargetLabel string

	// Outcome defaults to success.
	Outcome string
	// Severity defaults to the action's rule (see severityFor).
	Severity string

	Details map[string]any
}

// Record writes ev through q. Pass a transaction-bound q when the audited
// change runs in a transaction, so the change and its audit row commit or
// roll back together.
//
// Only fail-closed actions (FailClosed) return an error; the caller must
// then refuse the operation. Every other write is isolated in a savepoint
// when q is transaction-bound, so a failed audit write is logged and counted
// but never aborts or rolls back the audited change.
func Record(ctx context.Context, q *db.Queries, ev Event) error {
	params := buildParams(ctx, ev)
	if FailClosed(ev.Action) {
		if err := q.InsertSecurityAuditEvent(ctx, params); err != nil {
			recordWriteFailure(ctx, ev.Action, err)
			return err
		}
		return nil
	}
	writeIsolated(ctx, q, ev.Action, func() error { return q.InsertSecurityAuditEvent(ctx, params) })
	return nil
}

// RecordBestEffort writes ev outside the caller's business transaction. A
// failed write is logged and counted but never returned.
func RecordBestEffort(ctx context.Context, q *db.Queries, ev Event) {
	if q == nil {
		return
	}
	if err := q.InsertSecurityAuditEvent(ctx, buildParams(ctx, ev)); err != nil {
		recordWriteFailure(ctx, ev.Action, err)
	}
}

// writeIsolated runs write behind a savepoint when q is bound to a
// transaction, rolling back to it when the write fails, so the transaction
// stays usable. Outside a transaction (SAVEPOINT is refused with
// no_active_sql_transaction) the write runs on its own.
func writeIsolated(ctx context.Context, q *db.Queries, action string, write func() error) {
	if err := q.SecurityAuditSavepoint(ctx); err != nil {
		if !isNoActiveTransaction(err) {
			// The transaction is already unusable (or the request is gone);
			// the audited change fails on its own.
			recordWriteFailure(ctx, action, err)
			return
		}
		if err := write(); err != nil {
			recordWriteFailure(ctx, action, err)
		}
		return
	}
	if err := write(); err != nil {
		recordWriteFailure(ctx, action, err)
		if rbErr := q.SecurityAuditRollbackSavepoint(ctx); rbErr != nil {
			slog.ErrorContext(ctx, "security audit: rolling back a failed write failed", "action", action, "error", rbErr)
		}
		return
	}
	if err := q.SecurityAuditReleaseSavepoint(ctx); err != nil {
		slog.ErrorContext(ctx, "security audit: releasing the write savepoint failed", "action", action, "error", err)
	}
}

func isNoActiveTransaction(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "25P01" // no_active_sql_transaction
}

func recordWriteFailure(ctx context.Context, action string, err error) {
	writeFailures.WithLabelValues(action).Inc()
	slog.ErrorContext(ctx, "security audit write failed",
		"action", action, "error", err, "request_id", chimw.GetReqID(ctx))
}

func buildParams(ctx context.Context, ev Event) db.InsertSecurityAuditEventParams {
	rc := fromContext(ctx)

	actorType, actorID := ev.ActorType, ev.ActorID
	details := ev.Details
	if actorID == "" && actorType == "" {
		actorType, actorID = rc.actorType, rc.actorID
		if rc.onBehalfOfUserID != "" {
			details = withDetail(details, "on_behalf_of_user_id", rc.onBehalfOfUserID)
		}
	}
	if actorType == "" {
		if actorID != "" {
			actorType = ActorMember
		} else {
			actorType = ActorAnonymous
		}
	}

	outcome := ev.Outcome
	if outcome == "" {
		outcome = OutcomeSuccess
	}
	severity := ev.Severity
	if severity == "" {
		severity = severityFor(ev.Action, outcome)
	}

	return db.InsertSecurityAuditEventParams{
		ID:              dbid.NewV7(),
		WorkspaceID:     uuidOrNull(ev.WorkspaceID),
		ActorType:       actorType,
		ActorID:         uuidOrNull(actorID),
		ActorEmail:      text(ev.ActorEmail),
		CredentialType:  text(rc.credentialType),
		CredentialRef:   text(rc.credentialRef),
		Action:          ev.Action,
		TargetType:      text(ev.TargetType),
		TargetID:        text(ev.TargetID),
		TargetLabel:     text(truncate(ev.TargetLabel, 256)),
		Outcome:         outcome,
		Severity:        severity,
		EscalateOnNewIp: ev.Severity == "" && isSensitive(ev.Action) && actorType == ActorMember,
		IpKey:           text(IPKey(rc.clientIP)),
		ClientIp:        addrOrNil(rc.clientIP),
		RemoteAddr:      addrOrNil(rc.peerIP),
		UserAgent:       text(rc.userAgent),
		ClientPlatform:  text(rc.clientPlatform),
		ClientVersion:   text(rc.clientVersion),
		RequestID:       text(rc.requestID),
		Details:         marshalDetails(details),
	}
}

// requestContext is what the audit row takes from the request.
type requestContext struct {
	actorType        string
	actorID          string
	onBehalfOfUserID string
	credentialType   string
	credentialRef    string
	clientIP         netip.Addr
	peerIP           netip.Addr
	userAgent        string
	clientPlatform   string
	clientVersion    string
	requestID        string
}

func fromContext(ctx context.Context) requestContext {
	var rc requestContext
	if meta := middleware.RequestMetaFromContext(ctx); meta != nil {
		rc.clientIP = meta.ClientIP
		rc.peerIP = meta.PeerIP
		rc.userAgent = meta.UserAgent
	}
	platform, version, _ := middleware.ClientMetadataFromContext(ctx)
	rc.clientPlatform = middleware.ClampHeader(platform, 64)
	rc.clientVersion = middleware.ClampHeader(version, 64)
	rc.requestID = chimw.GetReqID(ctx)

	p, ok := middleware.PrincipalFromContext(ctx)
	if !ok {
		if meta := middleware.RequestMetaFromContext(ctx); meta != nil {
			p, ok = meta.Principal()
		}
	}
	if ok {
		rc.credentialType = string(p.CredentialType)
		rc.credentialRef = p.CredentialRef
		switch {
		case p.CredentialType == middleware.CredentialTaskToken && p.AgentID != "":
			rc.actorType, rc.actorID = ActorAgent, p.AgentID
			rc.onBehalfOfUserID = p.UserID
		case p.UserID != "":
			rc.actorType, rc.actorID = ActorMember, p.UserID
		}
	}
	return rc
}

// IPKey is the address identity used for "new address" decisions: the exact
// address for IPv4 and the /64 prefix for IPv6, where clients rotate the low
// bits for privacy. It is empty for an unknown address.
func IPKey(addr netip.Addr) string {
	if !addr.IsValid() {
		return ""
	}
	addr = addr.Unmap()
	if addr.Is4() {
		return addr.String()
	}
	prefix, err := addr.Prefix(64)
	if err != nil {
		return addr.String()
	}
	return prefix.String()
}

func withDetail(details map[string]any, key string, value any) map[string]any {
	out := make(map[string]any, len(details)+1)
	for k, v := range details {
		out[k] = v
	}
	out[key] = value
	return out
}

func marshalDetails(details map[string]any) []byte {
	if len(details) == 0 {
		return []byte("{}")
	}
	raw, err := json.Marshal(details)
	if err != nil {
		return []byte(`{"details_error":"unencodable"}`)
	}
	if len(raw) > maxDetailsBytes {
		return []byte(`{"details_truncated":true}`)
	}
	return raw
}

func uuidOrNull(s string) pgtype.UUID {
	var u pgtype.UUID
	if s == "" {
		return u
	}
	if err := u.Scan(s); err != nil {
		return pgtype.UUID{}
	}
	return u
}

func text(s string) pgtype.Text {
	if s == "" {
		return pgtype.Text{}
	}
	return pgtype.Text{String: s, Valid: true}
}

func addrOrNil(a netip.Addr) *netip.Addr {
	if !a.IsValid() {
		return nil
	}
	a = a.Unmap()
	return &a
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
