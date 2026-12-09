package dingtalk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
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
			if len(body) != 0 {
				t.Error("unbranded init must not include another product's source")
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
	scan := NewScanService(install, nil)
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
	if err != nil || session.QRCodeURL != testScanQR || session.PollIntervalSeconds != 2 || session.ExpiresInSeconds != 7200 {
		t.Fatalf("Begin = %+v, %v", session, err)
	}
	wire, err := json.Marshal(session)
	if err != nil || strings.Contains(string(wire), testScanCode) || strings.Contains(string(wire), "client_secret") {
		t.Fatal("begin response must keep provider credentials server-side")
	}
	stored, err := scan.sessions.get(ctx, session.SessionID)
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
	stored, err = scan.sessions.get(ctx, session.SessionID)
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
