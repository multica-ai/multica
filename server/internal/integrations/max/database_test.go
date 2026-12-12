package max

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	dbfx "github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type maxFixture struct {
	f                     *dbfx.Fixture
	svc                   *InstallService
	q                     *db.Queries
	params                RegisterParams
	member                pgtype.UUID
	outsider              pgtype.UUID
	mu                    sync.Mutex
	providerSubscriptions []subscription
	providerMessages      []sendMessage
	sendFailed            bool
	throttleSends         int
	retryAfterHeader      string
	loseSubscribeResponse bool
}

func newMaxFixture(t *testing.T) *maxFixture {
	t.Helper()
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("requires DATABASE_URL for a migrated PostgreSQL test database")
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(t.Context()); err != nil {
		t.Fatalf("test database unavailable: %v", err)
	}

	f := dbfx.New(pool, "", "")
	suffix := util.UUIDToString(dbid.NewV7())
	f.UserID = f.User(t, "MAX admin", suffix+"-admin@example.test")
	f.WorkspaceID = f.Workspace(t, "MAX test", "max-"+suffix)
	f.Member(t, f.WorkspaceID, f.UserID, "admin")
	member := f.User(t, "MAX member", suffix+"-member@example.test")
	f.Member(t, f.WorkspaceID, member, "member")
	outsider := f.User(t, "MAX outsider", suffix+"-outsider@example.test")
	parse := func(raw string) pgtype.UUID {
		id, err := util.ParseUUID(raw)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	x := &maxFixture{f: f, q: db.New(pool), params: RegisterParams{
		WorkspaceID: parse(f.WorkspaceID), AgentID: parse(f.Agent(t, "MAX agent", "")), InitiatorID: parse(f.UserID), BotToken: "fixture-max-token",
	}, member: parse(member), outsider: parse(outsider)}
	f.Cleanup(t, `DELETE FROM channel_installation WHERE workspace_id=$1`, f.WorkspaceID)
	f.Cleanup(t, `DELETE FROM channel_binding_token WHERE workspace_id=$1`, f.WorkspaceID)
	f.Cleanup(t, `DELETE FROM channel_user_binding WHERE workspace_id=$1`, f.WorkspaceID)
	f.Cleanup(t, `DELETE FROM channel_inbound_message_dedup WHERE installation_id IN (SELECT id FROM channel_installation WHERE workspace_id=$1)`, f.WorkspaceID)

	botID := time.Now().UnixNano()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		x.mu.Lock()
		defer x.mu.Unlock()
		if r.Header.Get("Authorization") != x.params.BotToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /me":
			_ = json.NewEncoder(w).Encode(providerUser{ID: botID, Username: "multica_bot", IsBot: true})
		case "GET /subscriptions":
			_ = json.NewEncoder(w).Encode(map[string]any{"subscriptions": append([]subscription{}, x.providerSubscriptions...)})
		case "POST /subscriptions":
			var in subscription
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				t.Error(err)
			}
			x.providerSubscriptions = []subscription{in}
			if x.loseSubscribeResponse {
				x.loseSubscribeResponse = false
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			_, _ = w.Write([]byte(`{"success":true}`))
		case "DELETE /subscriptions":
			if len(x.providerSubscriptions) != 1 || x.providerSubscriptions[0].URL != r.URL.Query().Get("url") {
				t.Error("attempted to delete an unrelated MAX subscription")
			}
			x.providerSubscriptions = nil
			_, _ = w.Write([]byte(`{"success":true}`))
		case "POST /messages":
			var in sendMessage
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				t.Error(err)
			}
			if (r.URL.Query().Get("user_id") != "51" && r.URL.Query().Get("chat_id") != "-100") || r.URL.Query().Get("disable_link_preview") != "true" {
				t.Error("unexpected reply query")
			}
			x.providerMessages = append(x.providerMessages, in)
			if x.throttleSends > 0 {
				x.throttleSends--
				w.Header().Set("Retry-After", x.retryAfterHeader)
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			if x.sendFailed {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			_, _ = fmt.Fprintf(w, `{"message":{"body":{"mid":"mid.reply.%d"}}}`, len(x.providerMessages))
		default:
			t.Errorf("unexpected MAX request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(provider.Close)
	box, err := secretbox.New(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	x.svc, err = NewInstallService(x.q, pool, box, "https://multica.example")
	if err != nil {
		t.Fatal(err)
	}
	x.svc.apiBase = provider.URL
	return x
}

func (x *maxFixture) register(t *testing.T) db.ChannelInstallation {
	t.Helper()
	row, err := x.svc.Register(t.Context(), x.params)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func TestInstallBindingWebhookDedupAndRevoke(t *testing.T) {
	x := newMaxFixture(t)
	ctx := t.Context()
	denied := x.params
	denied.InitiatorID = x.member
	if _, err := x.svc.Register(ctx, denied); !errors.Is(err, ErrAccess) {
		t.Fatalf("member install: %v", err)
	}
	bad := x.params
	bad.BotToken = "bad"
	if _, err := x.svc.Register(ctx, bad); !errors.Is(err, ErrCredentialsRejected) {
		t.Fatalf("bad token: %v", err)
	}
	x.mu.Lock()
	x.providerSubscriptions = []subscription{{URL: "https://unrelated.example/webhook"}}
	x.mu.Unlock()
	if _, err := x.svc.Register(ctx, x.params); !errors.Is(err, ErrWebhookConfigured) {
		t.Fatalf("existing webhook: %v", err)
	}
	x.mu.Lock()
	if len(x.providerSubscriptions) != 1 || x.providerSubscriptions[0].URL != "https://unrelated.example/webhook" {
		t.Error("external webhook was replaced")
	}
	x.providerSubscriptions = nil
	x.mu.Unlock()

	row := x.register(t)
	cfg := DecodePublicConfig(row.Config)
	creds, err := x.svc.credentials(row)
	if err != nil || cfg.WebhookURL != x.svc.webhookURL(row.ID) || len(creds.WebhookSecret) != 64 ||
		bytes.Contains(row.Config, []byte(x.params.BotToken)) || bytes.Contains(row.Config, []byte(creds.WebhookSecret)) {
		t.Fatalf("unexpected encrypted installation: %v", err)
	}

	svc := NewBindingTokenService(x.q, x.svc.tx)
	token, err := svc.Mint(ctx, row.WorkspaceID, row.ID, "51")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RedeemAndBind(ctx, token.Raw, x.outsider); !errors.Is(err, ErrBindingNotWorkspaceMember) {
		t.Fatalf("outsider binding: %v", err)
	}
	if res, err := svc.RedeemAndBind(ctx, token.Raw, x.member); err != nil || res.MaxUserID != "51" {
		t.Fatalf("member binding: %+v %v", res, err)
	}
	if _, err := svc.RedeemAndBind(ctx, token.Raw, x.member); !errors.Is(err, ErrBindingTokenInvalid) {
		t.Fatalf("redeemed token reused: %v", err)
	}

	d := deduper{q: x.q}
	claim, err := d.Claim(ctx, row.ID, "mid.original")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Mark(ctx, row.ID, "mid.original", claim); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Claim(ctx, row.ID, "mid.original"); !errors.Is(err, engine.ErrDuplicate) {
		t.Fatalf("duplicate claim: %v", err)
	}

	token, err = svc.Mint(ctx, row.WorkspaceID, row.ID, "52")
	if err != nil {
		t.Fatal(err)
	}
	if err := x.svc.Revoke(ctx, row.ID, row.WorkspaceID, x.member); !errors.Is(err, ErrAccess) {
		t.Fatalf("member revoke: %v", err)
	}
	if err := x.svc.Revoke(ctx, row.ID, row.WorkspaceID, x.params.InitiatorID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RedeemAndBind(ctx, token.Raw, x.member); !errors.Is(err, ErrBindingTokenInvalid) {
		t.Fatalf("revoked token: %v", err)
	}

	c := NewChannel(x.svc, nil)
	req := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(groupUpdate))
	req.Header.Set(secretHeader, creds.WebhookSecret)
	w := httptest.NewRecorder()
	c.ServeWebhook(w, req, row.ID)
	if w.Code != 200 {
		t.Fatalf("stale webhook status: %d", w.Code)
	}
	reinstalled := x.register(t)
	fresh, err := x.svc.credentials(reinstalled)
	if err != nil || fresh.WebhookSecret == creds.WebhookSecret {
		t.Fatal("reinstallation did not rotate the webhook secret")
	}
}

func TestOutboundDeliveryLeasePreventsDuplicateAndAmbiguousReplay(t *testing.T) {
	x := newMaxFixture(t)
	ctx := t.Context()
	row := x.register(t)
	session := x.f.ChatSession(t, util.UUIDToString(x.params.AgentID))
	cfg, err := json.Marshal(bindingConfig{BotID: DecodePublicConfig(row.Config).BotID})
	if err != nil {
		t.Fatal(err)
	}
	binding := x.f.Insert(t, "channel_chat_session_binding", dbfx.Cols{
		"chat_session_id": session, "installation_id": row.ID, "channel_type": "max", "channel_chat_id": "user:51", "chat_type": "p2p", "config": cfg,
	})
	runtime := x.f.Runtime(t, "MAX fixture runtime")
	makeEventAs := func(content string, initiator pgtype.UUID) events.Event {
		task := x.f.Task(t, util.UUIDToString(x.params.AgentID), dbfx.Cols{"chat_session_id": session, "status": "completed", "completed_at": dbfx.Raw("now() - interval '1 minute'"), "runtime_id": runtime, "initiator_user_id": initiator})
		x.f.Exec(t, `UPDATE agent_task_queue SET chat_input_task_id=id WHERE id=$1`, task)
		x.f.Insert(t, "chat_message", dbfx.Cols{"chat_session_id": session, "role": "user", "content": "hello", "task_id": task, "channel_ingested": true})
		x.f.Insert(t, "chat_message", dbfx.Cols{"chat_session_id": session, "role": "assistant", "content": content, "task_id": task})
		x.f.InsertNoID(t, "channel_task_delivery", dbfx.Cols{
			"task_id": task, "binding_id": binding, "installation_id": row.ID, "channel_type": "max",
			"channel_chat_id": "user:51", "channel_message_id": "mid.original", "chat_type": "p2p", "route_revision": 1, "config": cfg,
		}, "task_id=$1", task)
		x.f.Cleanup(t, `DELETE FROM channel_reply_delivery WHERE turn_id=$1`, task)
		return events.Event{Type: protocol.EventChatDone, WorkspaceID: x.f.WorkspaceID, ChatSessionID: session, TaskID: task, Payload: map[string]any{"content": content}}
	}
	makeEvent := func(content string) events.Event { return makeEventAs(content, x.params.InitiatorID) }

	x.f.Cleanup(t, `DELETE FROM channel_outbound_message WHERE installation_id=$1`, row.ID)
	sender := NewOutbound(x.q, x.svc, nil)
	send := func(e events.Event) error {
		reply, err := sender.prepareEvent(ctx, e)
		if err != nil || reply == nil {
			return err
		}
		return sender.deliverReply(ctx, *reply)
	}
	ok := makeEvent("complete reply")
	x.mu.Lock()
	x.throttleSends = 1
	x.retryAfterHeader = "0"
	x.mu.Unlock()
	for range 2 {
		if err := send(ok); err != nil {
			t.Fatal(err)
		}
	}
	// Simulate a completion lost before reply admission. The fresh sender
	// must recover it from task and conversation rows with no bus event.
	missed := makeEvent("recovered reply")
	formerMember := makeEventAs("former member must not see this reply", x.member)
	formerTask, _ := util.ParseUUID(formerMember.TaskID)
	x.f.Exec(t, `DELETE FROM member WHERE workspace_id=$1 AND user_id=$2`, row.WorkspaceID, x.member)
	sender.enqueue(missed)
	queued := 0
	for _, queue := range sender.queues {
		queued += len(queue)
	}
	if queued != 1 {
		t.Fatal("completion did not reach the original process queue")
	}
	restarted := NewOutbound(x.q, x.svc, nil)
	restartedCtx, stop := context.WithCancel(ctx)
	restarted.Start(restartedCtx)
	t.Cleanup(func() { stop(); restarted.WaitWithTimeout(3 * time.Second) })
	deadline := time.Now().Add(5 * time.Second)
	for {
		x.mu.Lock()
		recovered := len(x.providerMessages) == 3 && x.providerMessages[2].Text == "recovered reply"
		x.mu.Unlock()
		formerReceipt, receiptErr := x.q.GetChannelReplyDelivery(ctx, formerTask)
		if recovered && receiptErr == nil && formerReceipt.SettledReason == "workspace_membership_removed" {
			if formerReceipt.SendState != "none" {
				t.Fatal("former member recovery made a delivery attempt")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("recovery did not deliver the current member and block the former member: recovered=%v receipt=%+v err=%v", recovered, formerReceipt, receiptErr)
		}
		time.Sleep(20 * time.Millisecond)
	}
	stop()
	if !restarted.WaitWithTimeout(3 * time.Second) {
		t.Fatal("restarted sender did not shut down")
	}

	exhausted := makeEvent("throttled reply")
	x.mu.Lock()
	x.throttleSends = 1
	x.retryAfterHeader = "3600"
	x.mu.Unlock()
	var rateLimited *rateLimitError
	if err := send(exhausted); !errors.As(err, &rateLimited) {
		t.Fatalf("exhausted retry: %v", err)
	}
	exhaustedTask, _ := util.ParseUUID(exhausted.TaskID)
	delivery, err := x.q.GetChannelReplyDelivery(ctx, exhaustedTask)
	if err != nil || delivery.Phase != "terminal" || !delivery.OwnerToken.Valid || delivery.SendState != "none" ||
		time.Until(delivery.OwnerExpiresAt.Time) < 59*time.Minute {
		t.Fatalf("explicit throttling did not park the lease for Retry-After: %+v / %v", delivery, err)
	}
	if err := send(exhausted); err != nil {
		t.Fatal(err)
	}
	x.mu.Lock()
	calls := len(x.providerMessages)
	x.mu.Unlock()
	if calls != 4 {
		t.Fatalf("duplicate event bypassed the throttle lease: %d calls", calls)
	}
	x.f.Exec(t, `UPDATE channel_reply_delivery SET updated_at=now() - interval '1 minute' WHERE turn_id=$1`, exhaustedTask)
	early, err := x.q.ListPendingWebhookChannelReplies(ctx, string(TypeMax))
	if err != nil {
		t.Fatal(err)
	}
	for _, candidate := range early {
		if candidate.TaskID == exhaustedTask {
			t.Fatal("recovery bypassed Retry-After")
		}
	}
	x.f.Exec(t, `UPDATE channel_reply_delivery SET owner_expires_at=now() - interval '1 second' WHERE turn_id=$1`, exhaustedTask)

	pending, err := x.q.ListPendingWebhookChannelReplies(ctx, string(TypeMax))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range pending {
		if row.TaskID == exhaustedTask {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("exhausted throttled message was not eligible for reconciliation after cooldown")
	}
	if err := send(exhausted); err != nil {
		t.Fatal(err)
	}

	unknown := makeEvent("uncertain reply")
	x.mu.Lock()
	x.sendFailed = true
	x.mu.Unlock()
	if err := send(unknown); err == nil {
		t.Fatal("provider failure did not propagate")
	}
	if err := send(unknown); err != nil {
		t.Fatal(err)
	}
	stale := makeEvent("revoked reply")
	if err := x.svc.Revoke(ctx, row.ID, row.WorkspaceID, x.params.InitiatorID); err != nil {
		t.Fatal(err)
	}
	if err := send(stale); err != nil {
		t.Fatal(err)
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	got := x.providerMessages
	if len(got) != 6 || got[0].Text != "complete reply" || got[0].Link == nil || got[0].Link.MID != "mid.original" ||
		got[1].Text != "complete reply" || got[2].Text != "recovered reply" || got[3].Text != "throttled reply" || got[4].Text != "throttled reply" || got[5].Text != "uncertain reply" {
		t.Fatalf("unexpected sends: %+v", got)
	}
}

func TestWebhookRoutesBindingPromptOnceAndNeverInAGroup(t *testing.T) {
	x := newMaxFixture(t)
	row := x.register(t)
	x.f.Cleanup(t, `DELETE FROM channel_inbound_audit WHERE installation_id=$1`, row.ID)
	creds, err := x.svc.credentials(row)
	if err != nil {
		t.Fatal(err)
	}
	router := engine.NewRouter(nil, nil, nil, engine.RouterConfig{})
	binding := NewBindingTokenService(x.q, x.svc.tx)
	router.Register(TypeMax, NewMaxResolverSet(x.q, x.svc.tx, NewReplier(x.svc, binding, "https://app.example")))
	webhook := NewChannel(x.svc, router.Handle)
	post := func(body string, status int) {
		req := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(body))
		req.Header.Set(secretHeader, creds.WebhookSecret)
		res := httptest.NewRecorder()
		webhook.ServeWebhook(res, req, row.ID)
		if res.Code != status {
			t.Fatalf("webhook status: %d, want %d", res.Code, status)
		}
	}
	msg := `{"update_type":"bot_started","timestamp":1700000000000,"user":{"user_id":51}}`
	d := deduper{q: x.q}
	const startedID = "started:51:1700000000000"
	claim, err := d.Claim(t.Context(), row.ID, startedID)
	if err != nil {
		t.Fatal(err)
	}
	post(msg, http.StatusServiceUnavailable)
	if err := d.Release(t.Context(), row.ID, startedID, claim); err != nil {
		t.Fatal(err)
	}
	post(msg, http.StatusOK)
	post(msg, http.StatusOK)
	group := strings.ReplaceAll(groupUpdate, "mid.original", "mid.group")
	post(group, http.StatusOK)
	drain, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if !router.Drain(drain) {
		t.Fatal("MAX replies did not finish")
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	var private, groupHints int
	for _, body := range x.providerMessages {
		if strings.Contains(body.Text, "https://app.example/max/bind?token=") {
			private++
			if body.Link != nil {
				t.Error("bot-start reply linked a synthetic message ID")
			}
		}
		if strings.Contains(body.Text, "Open a private chat") {
			groupHints++
			if strings.Contains(body.Text, "token=") {
				t.Error("group reply leaked a link token")
			}
		}
	}
	if private != 1 || groupHints != 1 || len(x.providerMessages) != 2 {
		t.Fatalf("expected one private link and one group hint, got private=%d group=%d total=%d", private, groupHints, len(x.providerMessages))
	}
}

type commitFaultStarter struct {
	engine.TxStarter
	count          int
	failAt         int
	actuallyCommit bool
}

func (s *commitFaultStarter) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := s.TxStarter.Begin(ctx)
	s.count++
	if err != nil || s.count != s.failAt {
		return tx, err
	}
	return &commitFaultTx{Tx: tx, actuallyCommit: s.actuallyCommit}, nil
}

type commitFaultTx struct {
	pgx.Tx
	actuallyCommit bool
}

var errCommitDisconnected = errors.New("simulated disconnection during COMMIT")

func (tx *commitFaultTx) Commit(ctx context.Context) error {
	if tx.actuallyCommit {
		if err := tx.Tx.Commit(ctx); err != nil {
			return err
		}
	} else {
		if err := tx.Tx.Rollback(ctx); err != nil {
			return err
		}
	}
	return errCommitDisconnected
}

func TestInstallationResumesAfterSubscriptionAndFailedCommit(t *testing.T) {
	x := newMaxFixture(t)
	original := x.svc.tx
	x.svc.tx = &commitFaultStarter{TxStarter: original, failAt: 2}
	if _, err := x.svc.Register(t.Context(), x.params); !errors.Is(err, errCommitDisconnected) {
		t.Fatalf("expected simulated finalization failure, got %v", err)
	}
	rows, err := x.svc.List(t.Context(), x.params.WorkspaceID)
	if err != nil || len(rows) != 1 {
		t.Fatalf("registration intent missing: %v", err)
	}
	pending := rows[0]
	cfg := DecodePublicConfig(pending.Config)
	if !cfg.WebhookPending {
		t.Fatal("failed installation was published as ready")
	}
	x.mu.Lock()
	if len(x.providerSubscriptions) != 1 || x.providerSubscriptions[0].URL != cfg.WebhookURL {
		t.Error("subscription does not match persisted intent")
	}
	x.mu.Unlock()

	creds, err := x.svc.credentials(pending)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(groupUpdate))
	req.Header.Set(secretHeader, creds.WebhookSecret)
	response := httptest.NewRecorder()
	NewChannel(x.svc, nil).ServeWebhook(response, req, pending.ID)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("pending callback was acknowledged: HTTP %d", response.Code)
	}

	x.svc.tx = original
	ready := x.register(t)
	current := DecodePublicConfig(ready.Config)
	if ready.ID != pending.ID || current.WebhookURL != cfg.WebhookURL || current.webhookGeneration != cfg.webhookGeneration || current.WebhookPending {
		t.Fatal("registration did not activate the original callback")
	}
}

func TestInstallationReadsBackAmbiguousCommit(t *testing.T) {
	for _, failAt := range []int{1, 2} {
		t.Run(fmt.Sprint(failAt), func(t *testing.T) {
			x := newMaxFixture(t)
			x.svc.tx = &commitFaultStarter{TxStarter: x.svc.tx, failAt: failAt, actuallyCommit: true}
			row := x.register(t)
			if DecodePublicConfig(row.Config).WebhookPending {
				t.Fatal("registration remained pending")
			}
		})
	}
}

func TestInstallationResumesAfterLostSubscriptionResponse(t *testing.T) {
	x := newMaxFixture(t)
	x.mu.Lock()
	x.loseSubscribeResponse = true
	x.mu.Unlock()
	if _, err := x.svc.Register(t.Context(), x.params); !errors.Is(err, ErrProviderUnavailable) {
		t.Fatalf("expected ambiguous provider failure, got %v", err)
	}
	rows, err := x.svc.List(t.Context(), x.params.WorkspaceID)
	if err != nil || len(rows) != 1 || !DecodePublicConfig(rows[0].Config).WebhookPending {
		t.Fatalf("recoverable intent missing: %v", err)
	}
	ready := x.register(t)
	if ready.ID != rows[0].ID || DecodePublicConfig(ready.Config).WebhookPending {
		t.Fatal("retry did not recover persisted registration")
	}
}
