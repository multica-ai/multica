package email

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/resend/resend-go/v2"
)

// NotifierQueries is the DB surface the Notifier needs. Production wires
// it via an adapter (cmd/server) that pulls .Email / .Slug / .Preferences
// off the corresponding *db.Queries return rows. Tests substitute a fake.
type NotifierQueries interface {
	GetUserEmail(ctx context.Context, userID pgtype.UUID) (string, error)
	GetNotificationPreference(ctx context.Context, arg GetNotificationPreferenceParams) ([]byte, error)
	GetWorkspaceSlug(ctx context.Context, workspaceID pgtype.UUID) (string, error)
	// CanSeeIssue reports whether the user currently belongs to the workspace
	// and can see issueID ("" when the notification is about no issue). A
	// confirmed non-member, or a member the issue's project is hidden from
	// (a guest outside it, anyone outside a private project), is (false, nil).
	CanSeeIssue(ctx context.Context, workspaceID, userID pgtype.UUID, issueID string) (bool, error)
}

// GetNotificationPreferenceParams mirrors the sqlc-generated params struct
// (workspace_id, user_id). Re-declared locally to keep this package decoupled
// from db types.
type GetNotificationPreferenceParams struct {
	WorkspaceID pgtype.UUID
	UserID      pgtype.UUID
}

// NotifierConfig holds optional dependencies.
type NotifierConfig struct {
	Renderer *Renderer
	Logger   *slog.Logger
	// Timeout bounds one delivery end to end once a worker picks it up:
	// lookups, pacing, the send itself and rate-limit retries.
	Timeout time.Duration
	// MaxConcurrent is the number of delivery workers.
	MaxConcurrent int
	// QueueSize bounds deliveries waiting for a worker. When it is full new
	// notifications are dropped (and logged) rather than buffered without
	// limit, so a slow or unavailable provider cannot grow memory.
	QueueSize int
	// SendInterval is the minimum spacing between notification sends across
	// all workers. The default keeps notifications at half of Resend's
	// default 2 requests/second, leaving headroom on the same API key for
	// login codes and invitations, which are not retried.
	SendInterval time.Duration
	// MaxAttempts is the total number of tries for a rate-limited send.
	MaxAttempts int
	// RetryBackoff is the wait before retrying a rate-limited send when the
	// provider does not say how long to wait; it doubles on each retry.
	RetryBackoff time.Duration
}

func (c NotifierConfig) withDefaults() NotifierConfig {
	if c.Renderer == nil {
		c.Renderer = NewRenderer("")
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
	if c.Timeout == 0 {
		c.Timeout = 2 * time.Minute
	}
	if c.MaxConcurrent <= 0 {
		c.MaxConcurrent = 2
	}
	if c.QueueSize <= 0 {
		c.QueueSize = 1000
	}
	if c.SendInterval <= 0 {
		c.SendInterval = time.Second
	}
	if c.MaxAttempts <= 0 {
		c.MaxAttempts = 4
	}
	if c.RetryBackoff <= 0 {
		c.RetryBackoff = time.Second
	}
	return c
}

// maxRetryWait caps a provider-supplied Retry-After so one rate-limited
// email cannot hold a delivery worker indefinitely.
const maxRetryWait = 30 * time.Second

// Notifier subscribes to EventInboxNew and sends an email per inbox row.
type Notifier struct {
	queries  NotifierQueries
	sender   EmailSender
	cfg      NotifierConfig
	queue    chan events.Event // bounded backlog drained by cfg.MaxConcurrent workers
	pacer    pacer
	inflight sync.WaitGroup // queued + running deliveries; tests Wait() on it
}

func NewNotifier(queries NotifierQueries, sender EmailSender, cfg NotifierConfig) *Notifier {
	cfg = cfg.withDefaults()
	return &Notifier{
		queries: queries,
		sender:  sender,
		cfg:     cfg,
		queue:   make(chan events.Event, cfg.QueueSize),
		pacer:   pacer{interval: cfg.SendInterval},
	}
}

// pacer spaces calls at least interval apart across goroutines. The first
// call proceeds immediately.
type pacer struct {
	mu       sync.Mutex
	interval time.Duration
	next     time.Time
}

func (p *pacer) wait(ctx context.Context) error {
	p.mu.Lock()
	now := time.Now()
	at := p.next
	if at.Before(now) {
		at = now
	}
	p.next = at.Add(p.interval)
	p.mu.Unlock()
	return sleepCtx(ctx, time.Until(at))
}

// sleepCtx waits for d or until ctx is done, whichever comes first.
func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Register subscribes the notifier to the bus. Call exactly once during boot,
// after construction and before HTTP traffic starts.
//
// The subscribed callback only enqueues and never blocks. This is required
// because events.Bus.Publish is synchronous — a stuck SMTP send would
// otherwise block the HTTP request that triggered the inbox row, scaled by
// the number of recipients. A fixed pool of workers drains the bounded queue;
// when the queue is full the notification is dropped and logged. Workers
// inherit no caller context and use their own timeout from cfg.
func (n *Notifier) Register(bus *events.Bus) {
	for i := 0; i < n.cfg.MaxConcurrent; i++ {
		go n.worker()
	}
	bus.Subscribe(protocol.EventInboxNew, func(e events.Event) {
		n.inflight.Add(1)
		select {
		case n.queue <- e:
		default:
			n.inflight.Done()
			n.cfg.Logger.Warn("email notifier: delivery queue full, dropping notification",
				"workspace_id", e.WorkspaceID, "queue_size", n.cfg.QueueSize)
		}
	})
}

func (n *Notifier) worker() {
	for e := range n.queue {
		n.processEvent(e)
		n.inflight.Done()
	}
}

// WaitInflight blocks until every queued delivery has been processed. Tests
// call this after bus.Publish to synchronize on delivery; the production
// server never calls it.
func (n *Notifier) WaitInflight() {
	n.inflight.Wait()
}

func (n *Notifier) processEvent(e events.Event) {
	ctx, cancel := context.WithTimeout(context.Background(), n.cfg.Timeout)
	defer cancel()

	payload, ok := e.Payload.(map[string]any)
	if !ok {
		return
	}
	item, ok := payload["item"].(map[string]any)
	if !ok {
		return
	}

	recipientType, _ := item["recipient_type"].(string)
	if recipientType != "member" {
		return // agents don't get emails
	}

	recipientIDStr, _ := item["recipient_id"].(string)
	notifType, _ := item["type"].(string)
	issueTitle, _ := item["title"].(string)
	// inbox.Deliver stores issue_id via util.UUIDToPtr, so the payload value
	// is *string, not string. Accept both forms so a future serializer
	// change to a plain string doesn't silently break deep links.
	issueID := stringOrPtr(item["issue_id"])

	if recipientIDStr == "" || notifType == "" {
		return
	}

	recipientID := parseUUID(recipientIDStr)
	workspaceID := parseUUID(e.WorkspaceID)
	if !recipientID.Valid || !workspaceID.Valid {
		return
	}

	// Inbox items can still target a user who has since left the workspace
	// (e.g. a reaction on their old comment), and a guest's inbox rows are
	// filtered by project only when the inbox is read. Email leaves the app,
	// so only deliver to current members who can see the issue, and fail
	// closed on lookup errors.
	canSee, err := n.queries.CanSeeIssue(ctx, workspaceID, recipientID, issueID)
	if err != nil || !canSee {
		n.cfg.Logger.Debug("email notifier: recipient cannot see the notification",
			"user_id", recipientIDStr, "workspace_id", e.WorkspaceID, "error", err)
		return
	}

	if n.isEmailMuted(ctx, workspaceID, recipientID) {
		return
	}

	to, err := n.queries.GetUserEmail(ctx, recipientID)
	if err != nil || to == "" {
		n.cfg.Logger.Debug("email notifier: no email for recipient",
			"user_id", recipientIDStr, "error", err)
		return
	}

	slug, err := n.queries.GetWorkspaceSlug(ctx, workspaceID)
	if err != nil {
		n.cfg.Logger.Debug("email notifier: workspace slug lookup failed",
			"workspace_id", e.WorkspaceID, "error", err)
		slug = ""
	}

	docID, docThreadID := docDestination(item["details"])
	out := n.cfg.Renderer.Render(RenderInput{
		NotifType:     notifType,
		IssueTitle:    issueTitle,
		IssueID:       issueID,
		DocID:         docID,
		DocThreadID:   docThreadID,
		WorkspaceSlug: slug,
	})

	n.send(ctx, to, notifType, out)
}

// send delivers one rendered email, retrying only when the provider reports
// a rate limit. Other errors are not retried: an SMTP failure after the
// message was accepted would otherwise deliver a duplicate.
func (n *Notifier) send(ctx context.Context, to, notifType string, out RenderOutput) {
	backoff := n.cfg.RetryBackoff
	for attempt := 1; ; attempt++ {
		err := n.pacer.wait(ctx)
		if err == nil {
			err = n.sender.SendNotification(ctx, to, out.Subject, out.Text, out.HTML)
			if err == nil {
				return
			}
		}
		if !errors.Is(err, resend.ErrRateLimit) || attempt >= n.cfg.MaxAttempts {
			n.cfg.Logger.Warn("email notifier: send failed",
				"to", to, "notif_type", notifType, "attempts", attempt, "error", err)
			return
		}
		if werr := sleepCtx(ctx, retryWait(err, backoff)); werr != nil {
			n.cfg.Logger.Warn("email notifier: send failed",
				"to", to, "notif_type", notifType, "attempts", attempt, "error", err)
			return
		}
		backoff *= 2
	}
}

// retryWait honours the provider's Retry-After (seconds) when present,
// capped at maxRetryWait, and otherwise uses the exponential fallback.
func retryWait(err error, fallback time.Duration) time.Duration {
	wait := fallback
	var rl *resend.RateLimitError
	if errors.As(err, &rl) {
		if secs, perr := strconv.ParseFloat(rl.RetryAfter, 64); perr == nil && secs > 0 {
			wait = time.Duration(secs * float64(time.Second))
		}
	}
	if wait > maxRetryWait {
		wait = maxRetryWait
	}
	return wait
}

func (n *Notifier) isEmailMuted(ctx context.Context, wsID, userID pgtype.UUID) bool {
	raw, err := n.queries.GetNotificationPreference(ctx,
		GetNotificationPreferenceParams{WorkspaceID: wsID, UserID: userID})
	if err != nil {
		// A confirmed missing row means the user still has the default
		// preferences (email enabled). Any other lookup failure must fail
		// closed so a transient DB error cannot bypass an explicit opt-out.
		return !errors.Is(err, pgx.ErrNoRows)
	}
	var prefs map[string]string
	if err := json.Unmarshal(raw, &prefs); err != nil {
		return true
	}
	return prefs["email_notifications"] == "muted"
}

func parseUUID(s string) pgtype.UUID {
	var u pgtype.UUID
	_ = u.Scan(s)
	return u
}

// stringOrPtr accepts both the production payload shape (*string from
// util.UUIDToPtr) and the simpler plain-string form used in some tests, and
// returns the empty string when the value is nil or absent.
func stringOrPtr(v any) string {
	switch s := v.(type) {
	case string:
		return s
	case *string:
		if s == nil {
			return ""
		}
		return *s
	default:
		return ""
	}
}

// docDestination reads a doc notification's doc and discussion from the
// item's details. inbox.Deliver publishes details as raw JSON; a decoded
// map is accepted too so a serializer change does not drop the link.
func docDestination(v any) (docID, threadID string) {
	var details map[string]any
	switch d := v.(type) {
	case map[string]any:
		details = d
	case json.RawMessage:
		_ = json.Unmarshal(d, &details)
	case []byte:
		_ = json.Unmarshal(d, &details)
	case string:
		_ = json.Unmarshal([]byte(d), &details)
	}
	docID, _ = details["doc_id"].(string)
	threadID, _ = details["thread_id"].(string)
	return docID, threadID
}
