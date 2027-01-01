package dingtalk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	testScanCode = "dingtalk-device-code"
	testScanQR   = "https://open-dev.dingtalk.com/openapp/registration/openClaw?code=test"
)

func scanTestService(t *testing.T, q *fakeInstallQueries, replies ...string) (*ScanService, ScanTarget, *atomic.Int64) {
	t.Helper()
	var polls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || r.Method != http.MethodPost {
			t.Errorf("invalid provider request for %s: %v", r.URL.Path, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		var response any
		switch r.URL.Path {
		case "/init":
			if body["source"] != "test-approved-source" {
				t.Error("init must use the explicitly configured source")
			}
			response = map[string]any{"errcode": 0, "nonce": "one-shot-nonce"}
		case "/begin":
			if body["nonce"] != "one-shot-nonce" {
				t.Error("begin did not submit the init nonce")
			}
			response = map[string]any{
				"errcode": 0, "device_code": testScanCode, "verification_uri_complete": testScanQR,
				"expires_in": 7200, "interval": 2,
			}
		case "/poll":
			if body["device_code"] != testScanCode {
				t.Error("poll did not submit the device code")
			}
			call := polls.Add(1)
			if call > int64(len(replies)) {
				t.Error("unexpected provider poll")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			response = map[string]any{
				"errcode": 0, "status": replies[call-1], "client_id": "scanned-app", "client_secret": "scanned-secret",
			}
		case accessTokenPath:
			if body["appKey"] != "scanned-app" || body["appSecret"] != "scanned-secret" {
				t.Error("credential verification did not use the scanned robot")
			}
			response = map[string]any{"accessToken": "test-token", "expireIn": 7200}
		default:
			t.Errorf("unexpected provider route %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(response)
	}))
	t.Cleanup(server.Close)
	install := newTestInstallService(t, q)
	install.apiBase = server.URL
	scan := newScanService(install, nil, "test-approved-source")
	scan.provider.baseURL = server.URL
	params := byoParams("11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222")
	target := ScanTarget{WorkspaceID: params.WorkspaceID, AgentID: params.AgentID, InitiatorID: params.InitiatorID}
	return scan, target, &polls
}

func TestDingTalkScanInstallsAuthorizedRobot(t *testing.T) {
	q := &fakeInstallQueries{rowID: pgtypeUUID("44444444-4444-4444-4444-444444444444")}
	scan, target, polls := scanTestService(t, q, "WAITING", "SUCCESS")
	now := time.Now()
	scan.now = func() time.Time { return now }
	ctx := context.Background()
	session, err := scan.Begin(ctx, target)
	if err != nil || session.QRCodeURL != testScanQR || session.PollIntervalSeconds != 2 || session.ExpiresInSeconds != 600 {
		t.Fatalf("Begin = %+v, %v", session, err)
	}
	wire, err := json.Marshal(session)
	if err != nil || strings.Contains(string(wire), testScanCode) || strings.Contains(string(wire), "client_secret") {
		t.Fatal("begin response must keep provider credentials server-side")
	}
	stored, err := scan.sessions.get(ctx, target.key())
	if err != nil || len(stored.DeviceCode) == 0 || string(stored.DeviceCode) == testScanCode {
		t.Fatal("pending session must hold an encrypted device code")
	}

	now = now.Add(2 * time.Second)
	for _, outside := range []ScanTarget{
		{WorkspaceID: q.rowID, AgentID: target.AgentID, InitiatorID: target.InitiatorID},
		{WorkspaceID: target.WorkspaceID, AgentID: q.rowID, InitiatorID: target.InitiatorID},
		{WorkspaceID: target.WorkspaceID, AgentID: target.AgentID, InitiatorID: q.rowID},
	} {
		if _, _, err := scan.Poll(ctx, outside, session.SessionID); !errors.Is(err, ErrScanSessionNotFound) {
			t.Errorf("unrelated target got %v, want not found", err)
		}
	}
	if polls.Load() != 0 {
		t.Fatal("a different target reached DingTalk")
	}
	for range 2 {
		status, row, err := scan.Poll(ctx, target, session.SessionID)
		if err != nil || status != scanPending || row != nil {
			t.Fatalf("waiting Poll = %q, %v, %v", status, row, err)
		}
	}
	if polls.Load() != 1 {
		t.Fatal("polling before the next allowed time reached DingTalk")
	}
	now = now.Add(2 * time.Second)
	status, row, err := scan.Poll(ctx, target, session.SessionID)
	if err != nil || status != scanConnected || row == nil || row.ID != q.rowID {
		t.Fatalf("completed Poll = %q, %v, %v", status, row, err)
	}
	var cfg installConfig
	if err := json.Unmarshal(q.upsertParams.Config, &cfg); err != nil {
		t.Fatal(err)
	}
	secret, err := decryptToken(cfg.AppSecretEncrypted, scan.install.box.Open)
	if err != nil || secret != "scanned-secret" || cfg.RobotCode != "scanned-app" || q.upsertParams.AgentID != target.AgentID {
		t.Fatal("expected the scanned robot installed with an encrypted secret for the initiating agent")
	}
	status, row, err = scan.Poll(ctx, target, session.SessionID)
	if err != nil || status != scanConnected || row != nil || polls.Load() != 2 {
		t.Fatalf("re-read Poll = %q, %v, %v after %d provider polls", status, row, err, polls.Load())
	}
	stored, err = scan.sessions.get(ctx, target.key())
	if err != nil || len(stored.DeviceCode) != 0 {
		t.Fatal("terminal session should release its device code")
	}
}

func TestDingTalkScanCannotReplaceConnectedRobot(t *testing.T) {
	q := &fakeInstallQueries{}
	scan, target, _ := scanTestService(t, q, "SUCCESS")
	now := time.Now()
	scan.now = func() time.Time { return now }
	ctx := context.Background()
	session, err := scan.Begin(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	q.existing = &db.ChannelInstallation{ID: pgtypeUUID("44444444-4444-4444-4444-444444444444"), Status: "active"}
	q.existingAppID = "already-connected-manually"
	now = now.Add(2 * time.Second)
	status, installed, err := scan.Poll(ctx, target, session.SessionID)
	if err != nil || status != scanConflict || installed != nil || q.replaceCalled || q.upsertCalled {
		t.Fatalf("stale scan Poll = %q, %v, %v, replaced=%t, upserted=%t",
			status, installed, err, q.replaceCalled, q.upsertCalled)
	}
}

func TestDingTalkScanExpiryStopsProviderPolling(t *testing.T) {
	scan, target, polls := scanTestService(t, &fakeInstallQueries{})
	now := time.Now()
	scan.now = func() time.Time { return now }
	ctx := context.Background()
	session, err := scan.Begin(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Hour)
	status, installed, err := scan.Poll(ctx, target, session.SessionID)
	if err != nil || status != scanExpired || installed != nil || polls.Load() != 0 {
		t.Fatalf("expired Poll = %q, %v, %v after %d polls", status, installed, err, polls.Load())
	}
}

// No existing DingTalk deployment gains QR registration merely by configuring
// encryption. Neither an unapproved source nor a missing shared store can enable it.
func TestDingTalkScanRequiresExplicitSourceAndSharedStore(t *testing.T) {
	install := newTestInstallService(t, &fakeInstallQueries{})
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
	defer rdb.Close()
	for _, svc := range []*ScanService{
		NewScanService(install, nil, "test-approved-source"),
		NewScanService(install, rdb, ""),
		NewScanService(nil, rdb, "test-approved-source"),
	} {
		if svc != nil {
			t.Fatal("scan unexpectedly enabled")
		}
	}
	if NewScanService(install, rdb, " test-approved-source ") == nil {
		t.Fatal("explicit config rejected")
	}
}

func TestDingTalkScanDuplicateBeginAndCancellation(t *testing.T) {
	scan, target, polls := scanTestService(t, &fakeInstallQueries{})
	ctx := context.Background()
	now := time.Now()
	scan.now = func() time.Time { return now }
	first, err := scan.Begin(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := scan.Begin(ctx, target)
	if err != nil || replay.SessionID != first.SessionID || replay.QRCodeURL != first.QRCodeURL {
		t.Fatalf("replay: %+v %v", replay, err)
	}
	other := target
	other.InitiatorID = pgtypeUUID(uuid.NewString())
	if _, err := scan.Begin(ctx, other); !errors.Is(err, ErrScanBusy) {
		t.Fatalf("other begin: %v", err)
	}
	if err := scan.Cancel(ctx, other, first.SessionID); !errors.Is(err, ErrScanSessionNotFound) {
		t.Fatalf("other cancel: %v", err)
	}
	if err := scan.Cancel(ctx, target, first.SessionID); err != nil {
		t.Fatal(err)
	}
	now = now.Add(6 * time.Second)
	status, row, err := scan.Poll(ctx, target, first.SessionID)
	if err != nil || row != nil || status != scanCancelled || polls.Load() != 0 {
		t.Fatalf("cancelled poll: %s %v %v", status, row, err)
	}
	stored, err := scan.sessions.get(ctx, target.key())
	if err != nil || len(stored.DeviceCode)+len(stored.QRCode)+len(stored.Authorized) != 0 {
		t.Fatal("cancel did not erase sealed credentials")
	}
	next, err := scan.Begin(ctx, target)
	if err != nil || next.SessionID == first.SessionID {
		t.Fatalf("fresh: %+v %v", next, err)
	}
	if _, _, err := scan.Poll(ctx, target, first.SessionID); !errors.Is(err, ErrScanSessionNotFound) {
		t.Fatalf("old ID still works: %v", err)
	}
}

func TestDingTalkScanDoesNotRotateSameActiveRobot(t *testing.T) {
	q := &fakeInstallQueries{}
	scan, target, _ := scanTestService(t, q, "SUCCESS")
	now := time.Now()
	scan.now = func() time.Time { return now }
	ctx := context.Background()
	session, err := scan.Begin(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	q.existing = &db.ChannelInstallation{ID: pgtypeUUID(uuid.NewString()), Status: "active"}
	q.existingAppID = "scanned-app"
	now = now.Add(2 * time.Second)
	status, row, err := scan.Poll(ctx, target, session.SessionID)
	if err != nil || status != scanConflict || row != nil || q.upsertCalled || q.replaceCalled {
		t.Fatalf("same app was not protected: %q %v %v", status, row, err)
	}
}

func TestDingTalkScanRetriesPersistWithoutConsumingProviderAgain(t *testing.T) {
	q := &fakeInstallQueries{rowID: pgtypeUUID(uuid.NewString()), upsertError: errors.New("temporary store error")}
	scan, target, polls := scanTestService(t, q, "SUCCESS")
	now := time.Now()
	scan.now = func() time.Time { return now }
	ctx := context.Background()
	session, err := scan.Begin(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Second)
	if _, _, err := scan.Poll(ctx, target, session.SessionID); err == nil {
		t.Fatal("expected transient store error")
	}
	stored, err := scan.sessions.get(ctx, target.key())
	if err != nil || len(stored.Authorized) == 0 || len(stored.DeviceCode) != 0 || strings.Contains(string(stored.Authorized), "scanned-secret") {
		t.Fatal("authorized result not retained securely")
	}
	q.upsertError = nil
	now = now.Add(2 * time.Second)
	status, row, err := scan.Poll(ctx, target, session.SessionID)
	if err != nil || status != scanConnected || row == nil || polls.Load() != 1 {
		t.Fatalf("retry: %q %v %v, upstream calls=%d", status, row, err, polls.Load())
	}
}

// The production store uses a claim token for all writes including cancellation.
// Test against an explicit test Redis only, with unique keys (no database flush).
func TestDingTalkScanSharedStoreClaimFencing(t *testing.T) {
	raw := os.Getenv("REDIS_TEST_URL")
	if raw == "" {
		t.Skip("REDIS_TEST_URL not set")
	}
	opts, err := redis.ParseURL(raw)
	if err != nil {
		t.Fatal(err)
	}
	a := redis.NewClient(opts)
	b := redis.NewClient(opts)
	defer a.Close()
	defer b.Close()
	ctx := t.Context()
	if err := a.Ping(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	key := scanSessionPrefix + "{test-" + uuid.NewString() + "}"
	defer func() { _ = a.Del(context.Background(), key, key+":claim").Err() }()
	one := newScanSessions(a)
	two := newScanSessions(b)
	claim, err := one.claim(ctx, key)
	if err != nil || claim == nil {
		t.Fatalf("claim: %v", err)
	}
	if other, err := two.claim(ctx, key); err != nil || other != nil {
		t.Fatal("second replica acquired active claim")
	}
	session := scanSession{ID: uuid.NewString(), Status: scanPending, ExpiresAt: time.Now().Add(time.Minute)}
	if err := claim.save(ctx, session); err != nil {
		t.Fatal(err)
	}
	read, err := two.get(ctx, key)
	if err != nil || read.ID != session.ID {
		t.Fatal("state not shared")
	}
	// Simulate the prior claim expiring without waiting a full request deadline.
	if err := a.Del(ctx, key+":claim").Err(); err != nil {
		t.Fatal(err)
	}
	current, err := two.claim(ctx, key)
	if err != nil || current == nil {
		t.Fatal("new claim missing")
	}
	defer current.release(ctx)
	session.Status = scanCancelled
	if err := current.save(ctx, session); err != nil {
		t.Fatal(err)
	}
	session.Status = scanConnected
	if err := claim.save(ctx, session); !errors.Is(err, ErrScanBusy) {
		t.Fatal("stale claim overwrote terminal state")
	}
	claim.release(ctx)
	read, err = one.get(ctx, key)
	if err != nil || read.Status != scanCancelled {
		t.Fatal("terminal state was overwritten")
	}
}
