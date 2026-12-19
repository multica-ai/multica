package express

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func newDatabaseTest(t *testing.T) (*Service, *testutil.Fixture, db.ChannelInstallation, pgtype.UUID, pgtype.UUID) {
	t.Helper()
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("requires migrated DATABASE_URL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Skipf("test database unavailable: %v", err)
	}
	f := testutil.New(pool, "", "")
	suffix := util.UUIDToString(dbid.NewV7())
	f.UserID = f.User(t, "eXpress tester", suffix+"@example.test")
	f.WorkspaceID = f.Workspace(t, "eXpress fixture", "express-"+suffix)
	f.Member(t, f.WorkspaceID, f.UserID, "admin")
	agent := f.Agent(t, "eXpress agent", "")
	outsider := f.User(t, "Different workspace", suffix+"-outsider@example.test")

	box, err := secretbox.New(bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	q := db.New(pool)
	svc := &Service{q: q, tx: pool, box: box, log: slog.Default(), appURL: "https://multica.example.test"}
	cfg := config{BotID: suffix, ServerURL: "https://cts.example.com"}
	cfg.SecretEncrypted, err = box.SealWithAAD([]byte(testSecret), credentialScope(cfg))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	inst := f.Insert(t, "channel_installation", testutil.Cols{
		"workspace_id": f.WorkspaceID, "agent_id": agent,
		"channel_type": string(TypeExpress), "installer_user_id": f.UserID, "config": string(raw),
	})
	id, _ := util.ParseUUID(inst)
	for _, table := range []string{"channel_binding_token", "channel_user_binding", "channel_inbound_message_dedup"} {
		f.Cleanup(t, "DELETE FROM "+table+" WHERE installation_id = $1", id)
	}
	row, err := svc.activeInstallation(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	memberID, _ := util.ParseUUID(f.UserID)
	outsiderID, _ := util.ParseUUID(outsider)
	return svc, f, row, memberID, outsiderID
}

func TestCallbackSingleUseAndRevocation(t *testing.T) {
	svc, _, inst, _, _ := newDatabaseTest(t)
	ctx := context.Background()
	creds, err := svc.decodeCredentials(inst)
	if err != nil {
		t.Fatal(err)
	}
	sign := func(jti, key string) string {
		now := time.Now().Unix()
		token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
			"iss": "cts.example.com", "aud": []string{creds.BotID}, "jti": jti, "iat": now, "nbf": now, "exp": now + 60,
		}).SignedString([]byte(key))
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	body := strings.Replace(testCommandBody("chat", "hello", "[]", "[]"), testBot, creds.BotID, 1)
	post := func(token, body string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/command", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		svc.Command(w, r, inst.ID)
		if w.Code != want {
			t.Fatalf("command status=%d want=%d body=%s", w.Code, want, w.Body.String())
		}
	}
	var routed []channel.InboundMessage
	routeFails := true
	svc.router = func(_ context.Context, msg channel.InboundMessage) error {
		if routeFails {
			return errors.New("fixture persistence failure")
		}
		routed = append(routed, msg)
		return nil
	}

	pendingJTI := "express-jwt:" + hashToken("pending")
	pendingClaim, err := svc.Claim(ctx, inst.ID, pendingJTI)
	if err != nil {
		t.Fatal(err)
	}
	post(sign("pending", testSecret), body, http.StatusServiceUnavailable)
	if err := svc.Release(ctx, inst.ID, pendingJTI, pendingClaim); err != nil {
		t.Fatal(err)
	}

	post(sign("invalid-signature", "bad secret"), body, http.StatusUnauthorized)
	post(sign("malformed", testSecret), body+"{}", http.StatusBadRequest)
	post(sign("wrong-bot", testSecret), strings.Replace(body, creds.BotID, testBot, 1), http.StatusForbidden)
	post(sign("valid", testSecret), body, http.StatusServiceUnavailable)
	routeFails = false
	post(sign("valid", testSecret), body, http.StatusAccepted)
	post(sign("valid", testSecret), body, http.StatusUnauthorized)
	if len(routed) != 1 {
		t.Fatalf("received %d commands, want one", len(routed))
	}
	job := routed[0]
	if _, err := svc.ResolveInstallation(ctx, job); err != nil {
		t.Fatal(err)
	}
	claim, err := svc.Claim(ctx, inst.ID, job.MessageID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Claim(ctx, inst.ID, job.MessageID); !errors.Is(err, errInboundClaimPending) {
		t.Fatalf("in-flight message returned a final duplicate: %v", err)
	}
	if err := svc.Mark(ctx, inst.ID, job.MessageID, claim); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Claim(ctx, inst.ID, job.MessageID); !errors.Is(err, engine.ErrDuplicate) {
		t.Fatalf("message dedup error = %v", err)
	}
	if err := svc.Revoke(ctx, inst.WorkspaceID, inst.ID); err != nil {
		t.Fatal(err)
	}
	post(sign("revoked", testSecret), body, http.StatusNotFound)
	if _, err := svc.ResolveInstallation(ctx, job); !errors.Is(err, engine.ErrInstallationNotFound) {
		t.Fatalf("queued command survived revocation: %v", err)
	}
	if _, err := svc.sendActive(ctx, inst, testChat, "stale reply"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoked installation created outbound client: %v", err)
	}
}

func TestBindingMembershipAndReplay(t *testing.T) {
	svc, f, inst, member, outsider := newDatabaseTest(t)
	ctx := context.Background()
	msg := channel.InboundMessage{Source: channel.Source{SenderID: testSender, ChatType: channel.ChatTypeGroup}}
	groupText, err := svc.bindingText(ctx, inst, msg)
	if err != nil || strings.Contains(groupText, "token=") {
		t.Fatalf("group issued public binding token: %q %v", groupText, err)
	}
	msg.Source.ChatType = channel.ChatTypeP2P
	mint := func() string {
		t.Helper()
		text, err := svc.bindingText(ctx, inst, msg)
		if err != nil {
			t.Fatal(err)
		}
		_, link, _ := strings.Cut(text, "\n")
		u, err := url.Parse(link)
		if err != nil || u.Path != "/express/bind" || u.Query().Get("token") == "" {
			t.Fatalf("bad binding URL")
		}
		return u.Query().Get("token")
	}
	raw := mint()
	if f.Count(t, "SELECT count(*) FROM channel_binding_token WHERE installation_id=$1 AND token_hash=$2", inst.ID, hashToken(raw)) != 1 {
		t.Fatal("stored binding token was not hashed")
	}
	if _, err := svc.Redeem(ctx, raw, outsider); !errors.Is(err, ErrNotMember) {
		t.Fatalf("outsider redeem: %v", err)
	}
	if row, err := svc.Redeem(ctx, raw, member); err != nil || row.InstallationID != inst.ID {
		t.Fatalf("redeem failed: %v", err)
	}
	if _, err := svc.Redeem(ctx, raw, member); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("replay: %v", err)
	}
	rightBeforeRevocation := mint()
	if err := svc.Revoke(ctx, inst.WorkspaceID, inst.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Redeem(ctx, rightBeforeRevocation, member); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("revoked token: %v", err)
	}
}

type fixtureTransport func(*http.Request) (*http.Response, error)

func (f fixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTerminalDeliveryLease(t *testing.T) {
	for _, scenario := range []string{"accepted", "throttled", "throttled-exhausted", "ambiguous", "rejected", "web-origin", "revoked", "retry-pending"} {
		t.Run(scenario, func(t *testing.T) {
			svc, f, inst, _, _ := newDatabaseTest(t)
			ctx := context.Background()
			agent := util.UUIDToString(inst.AgentID)
			session := f.ChatSession(t, agent)
			task := f.Task(t, agent, testutil.Cols{"chat_session_id": session, "status": "completed", "runtime_id": f.Runtime(t, "eXpress runtime")})
			var sent []string
			svc.client = &http.Client{Transport: fixtureTransport(func(r *http.Request) (*http.Response, error) {
				var body struct {
					ChatID       string `json:"group_chat_id"`
					Notification struct {
						Body string `json:"body"`
					} `json:"notification"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				if body.ChatID != testChat {
					t.Fatalf("wrong chat %s", body.ChatID)
				}
				sent = append(sent, body.Notification.Body)
				w := httptest.NewRecorder()
				if scenario == "ambiguous" {
					_, _ = w.WriteString("truncated response")
				} else if (scenario == "throttled" && len(sent) == 1) || (scenario == "throttled-exhausted" && len(sent) <= maxThrottleAttempts) {
					w.Header().Set("Retry-After", "0")
					w.WriteHeader(http.StatusTooManyRequests)
				} else if scenario == "rejected" {
					_, _ = w.WriteString(`{"status":"error","reason":"chat_not_found","errors":[]}`)
				} else {
					_, _ = w.WriteString(`{"status":"ok","result":{"sync_id":"` + util.UUIDToString(dbid.NewV7()) + `"}}`)
				}
				return w.Result(), nil
			})}
			f.Exec(t, "UPDATE agent_task_queue SET chat_input_task_id=id WHERE id=$1", task)
			f.Insert(t, "chat_message", testutil.Cols{"chat_session_id": session, "role": "user", "content": "hello", "task_id": task, "channel_ingested": scenario != "web-origin"})
			binding := f.Insert(t, "channel_chat_session_binding", testutil.Cols{"chat_session_id": session, "installation_id": inst.ID, "channel_type": string(TypeExpress), "channel_chat_id": testChat, "chat_type": "p2p"})
			f.InsertNoID(t, "channel_task_delivery", testutil.Cols{"task_id": task, "binding_id": binding, "installation_id": inst.ID, "channel_type": string(TypeExpress), "channel_chat_id": testChat, "chat_type": "p2p", "route_revision": 1, "config": "{}"}, "task_id=$1", task)
			f.Cleanup(t, "DELETE FROM channel_reply_delivery WHERE turn_id=$1", task)
			f.Cleanup(t, "DELETE FROM channel_outbound_message WHERE installation_id=$1", inst.ID)
			if scenario == "revoked" {
				if err := svc.Revoke(ctx, inst.WorkspaceID, inst.ID); err != nil {
					t.Fatal(err)
				}
			}
			content := strings.Repeat("д", maxTextRunes) + "tail"
			event := events.Event{Type: protocol.EventChatDone, WorkspaceID: f.WorkspaceID, ChatSessionID: session, Payload: map[string]any{
				"task_id": task, "content": content, "retry_pending": scenario == "retry-pending",
			}}
			firstErr := svc.deliverEvent(ctx, event)
			if (firstErr != nil) != (scenario == "ambiguous" || scenario == "rejected" || scenario == "throttled-exhausted") {
				t.Fatalf("delivery error = %v", firstErr)
			}
			if err := svc.deliverEvent(ctx, event); err != nil {
				t.Fatalf("repeated delivery: %v", err)
			}
			switch scenario {
			case "accepted":
				if len(sent) != 2 || strings.Join(sent, "") != content {
					t.Fatalf("expected complete reply in two chunks, got %d sends", len(sent))
				}
			case "throttled":
				if len(sent) != 3 || sent[0] != sent[1] || strings.Join(sent[1:], "") != content {
					t.Fatalf("expected only the rejected chunk to be retried, got %d sends", len(sent))
				}
			case "throttled-exhausted":
				if len(sent) != maxThrottleAttempts {
					t.Fatalf("duplicate event bypassed the throttle cooldown, sends=%d", len(sent))
				}
				f.Exec(t, "UPDATE channel_reply_delivery SET owner_expires_at=now()-interval '1 second' WHERE turn_id=$1", task)
				if err := svc.deliverEvent(ctx, event); err != nil {
					t.Fatal(err)
				}
				if len(sent) != maxThrottleAttempts+2 || strings.Join(sent[maxThrottleAttempts:], "") != content {
					t.Fatal("reply did not resume at the rejected chunk after cooldown")
				}
			case "ambiguous", "rejected":
				if len(sent) != 1 {
					t.Fatalf("unsuccessful provider result was replayed, sends=%d", len(sent))
				}
				turnID, _ := util.ParseUUID(task)
				lease, err := svc.q.GetChannelReplyDelivery(ctx, turnID)
				want := map[string]string{"ambiguous": "send_result_unknown", "rejected": "provider_rejected"}[scenario]
				if err != nil || lease.SettledReason != want {
					t.Fatalf("settled reason=%q want=%q err=%v", lease.SettledReason, want, err)
				}
			default:
				if len(sent) != 0 {
					t.Fatalf("unexpected outbound sends=%d", len(sent))
				}
			}
		})
	}
}

func TestInstallVerifiesCurrentBotXJWTAndSealsSecret(t *testing.T) {
	svc, _, previous, member, _ := newDatabaseTest(t)
	ctx := context.Background()
	if err := svc.Revoke(ctx, previous.WorkspaceID, previous.ID); err != nil {
		t.Fatal(err)
	}
	botID := util.UUIDToString(dbid.NewV7())
	svc.client = &http.Client{Transport: fixtureTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.URL.String() != "https://cts.example.com/api/v1/botx/bots/catalog" {
			t.Fatalf("unexpected install verification: %s %s", r.Method, r.URL)
		}
		bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			t.Fatal("verification request missing BotX JWT")
		}
		token, err := jwt.Parse(bearer, func(*jwt.Token) (any, error) { return []byte(testSecret), nil },
			jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer(botID), jwt.WithAudience("cts.example.com"), jwt.WithExpirationRequired())
		if err != nil || token.Claims.(jwt.MapClaims)["version"] != float64(2) {
			t.Fatalf("wrong JWT version or signature: %v", err)
		}
		w := httptest.NewRecorder()
		_, _ = w.WriteString(`{"status":"ok","result":{"bots":[{"user_huid":"` + botID + `","name":"Fixture bot","enabled":true}]}}`)
		return w.Result(), nil
	})}
	params := RegisterParams{
		WorkspaceID: previous.WorkspaceID, AgentID: previous.AgentID, InstallerID: member,
		BotID: botID, BotSecret: testSecret, ServerURL: "https://CTS.EXAMPLE.COM/",
	}
	row, err := svc.Install(ctx, params)
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != "active" || row.ID != previous.ID || bytes.Contains(row.Config, []byte(testSecret)) {
		t.Fatal("expected reactivated installation with encrypted credentials")
	}
	public := DecodePublicConfig(row.Config)
	if public.BotID != botID || public.BotUsername != "Fixture bot" || public.ServerURL != "https://cts.example.com" {
		t.Fatalf("wrong public config: %+v", public)
	}
	if got, err := svc.decodeCredentials(row); err != nil || got.Secret != testSecret {
		t.Fatalf("encrypted secret could not be opened: %v", err)
	}
	var changed config
	if err := json.Unmarshal(row.Config, &changed); err != nil {
		t.Fatal(err)
	}
	changed.ServerURL = "https://different.example.com"
	row.Config, err = json.Marshal(changed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.decodeCredentials(row); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("credentials retained after server identity changed: %v", err)
	}
	if _, err := svc.Install(ctx, params); !errors.Is(err, ErrConflict) {
		t.Fatalf("active connection unexpectedly overwritten: %v", err)
	}
}

func TestRevokeWaitsForActiveSendAndFencesLaterCalls(t *testing.T) {
	svc, _, inst, _, _ := newDatabaseTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	started, resume := make(chan struct{}), make(chan struct{})
	requests := make(chan struct{}, 2)
	svc.client = &http.Client{Transport: fixtureTransport(func(r *http.Request) (*http.Response, error) {
		requests <- struct{}{}
		select {
		case <-started:
		default:
			close(started)
		}
		select {
		case <-resume:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
		w := httptest.NewRecorder()
		_, _ = w.WriteString(`{"status":"ok","result":{"sync_id":"` + testSyncID + `"}}`)
		return w.Result(), nil
	})}
	sendResult := make(chan error, 1)
	go func() {
		_, err := svc.sendActive(ctx, inst, testChat, "in flight")
		sendResult <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("provider call did not start")
	}
	revoked := make(chan error, 1)
	go func() { revoked <- svc.Revoke(ctx, inst.WorkspaceID, inst.ID) }()
	select {
	case err := <-revoked:
		t.Fatalf("revocation finished during a provider send: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	close(resume)
	if err := <-sendResult; err != nil {
		t.Fatalf("in-flight send: %v", err)
	}
	if err := <-revoked; err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, err := svc.sendActive(ctx, inst, testChat, "stale"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoked installation sent a stale reply: %v", err)
	}
	if got := len(requests); got != 1 {
		t.Fatalf("provider received %d requests, expected only the in-flight call", got)
	}
}

func TestReconcileTerminalReplyWithoutCompletionEvent(t *testing.T) {
	svc, f, inst, _, _ := newDatabaseTest(t)
	ctx := context.Background()
	svc.outbound = make(chan events.Event, 256)
	agent := util.UUIDToString(inst.AgentID)
	session := f.ChatSession(t, agent)
	task := f.Task(t, agent, testutil.Cols{
		"chat_session_id": session, "status": "completed", "completed_at": testutil.Raw("now() - interval '20 seconds'"),
		"runtime_id": f.Runtime(t, "eXpress runtime"),
	})
	content := "Recovered from the database after restart."
	f.Insert(t, "chat_message", testutil.Cols{"chat_session_id": session, "role": "assistant", "content": content, "task_id": task})
	binding := f.Insert(t, "channel_chat_session_binding", testutil.Cols{
		"chat_session_id": session, "installation_id": inst.ID, "channel_type": string(TypeExpress), "channel_chat_id": testChat, "chat_type": "p2p",
	})
	f.InsertNoID(t, "channel_task_delivery", testutil.Cols{
		"task_id": task, "binding_id": binding, "installation_id": inst.ID, "channel_type": string(TypeExpress),
		"channel_chat_id": testChat, "chat_type": "p2p", "route_revision": 1, "config": "{}",
	}, "task_id=$1", task)
	f.Cleanup(t, "DELETE FROM channel_reply_delivery WHERE turn_id=$1", task)
	f.Cleanup(t, "DELETE FROM channel_outbound_message WHERE installation_id=$1", inst.ID)
	var sent []string
	svc.client = &http.Client{Transport: fixtureTransport(func(r *http.Request) (*http.Response, error) {
		var body struct {
			Notification struct {
				Body string `json:"body"`
			} `json:"notification"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		sent = append(sent, body.Notification.Body)
		w := httptest.NewRecorder()
		_, _ = w.WriteString(`{"status":"ok","result":{"sync_id":"` + testSyncID + `"}}`)
		return w.Result(), nil
	})}
	for range 2 {
		svc.reconcileReplies(ctx)
		for len(svc.outbound) > 0 {
			event := <-svc.outbound
			if event.TaskID == task {
				if err := svc.deliverEvent(ctx, event); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	if len(sent) != 1 || sent[0] != content {
		t.Fatalf("reconciliation delivered %q", sent)
	}
}
