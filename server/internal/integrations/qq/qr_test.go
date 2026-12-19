package qq

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/util"
)

type fakeScanInstaller struct {
	mu    sync.Mutex
	calls []RegisterParams
	// capturedKey is the AES key the test needs to encrypt the fake secret.
	key []byte
}

func (f *fakeScanInstaller) Register(_ context.Context, p RegisterParams) (dbInstallation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, p)
	return dbInstallation{ID: util.MustParseUUID("0198f000-0000-7000-8000-000000000001")}, nil
}

func (f *fakeScanInstaller) secrets() []RegisterParams {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]RegisterParams(nil), f.calls...)
}

func encryptTestSecret(t *testing.T, key []byte, plain string) string {
	t.Helper()
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(gcm.Seal(nonce, nonce, []byte(plain), nil))
}

func TestQrServiceCreatesScansAndInstallsOnce(t *testing.T) {
	installer := &fakeScanInstaller{}
	var key string
	status := 1
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/lite/create_bind_task":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			key = body["key"]
			writeJSON(w, map[string]any{"retcode": 0, "data": map[string]string{"task_id": "task-1"}})
		case "/lite/poll_bind_result":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["task_id"] != "task-1" {
				t.Fatalf("task_id = %q", body["task_id"])
			}
			if status == 1 {
				writeJSON(w, map[string]any{"retcode": 0, "data": map[string]any{"status": 1}})
				return
			}
			rawKey, _ := base64.StdEncoding.DecodeString(key)
			writeJSON(w, map[string]any{"retcode": 0, "data": map[string]any{
				"status": 2, "bot_appid": 1020,
				"bot_encrypt_secret": encryptTestSecret(t, rawKey, "s3cret"),
			}})
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()

	workspace := util.MustParseUUID("0198f000-0000-7000-8000-000000000010")
	agent := util.MustParseUUID("0198f000-0000-7000-8000-000000000020")
	user := util.MustParseUUID("0198f000-0000-7000-8000-000000000030")
	now := time.Now()
	svc := newQrService(installer, server.Client(), server.URL, nil, func() time.Time { return now })

	begin, err := svc.Begin(context.Background(), workspace, agent, user)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if begin.SessionID == "" || !strings.Contains(begin.QRCodeURL, "/qqbot/openclaw/connect.html?") || !strings.Contains(begin.QRCodeURL, "task_id=task-1") {
		t.Fatalf("begin = %+v", begin)
	}
	if len(key) == 0 {
		t.Fatal("create_bind_task did not receive a key")
	}

	pending, err := svc.Poll(context.Background(), begin.SessionID, workspace, agent, user)
	if err != nil || pending.Status != "pending" {
		t.Fatalf("pending poll = %+v, %v", pending, err)
	}
	status = 2
	done, err := svc.Poll(context.Background(), begin.SessionID, workspace, agent, user)
	if err != nil {
		t.Fatalf("completed poll: %v", err)
	}
	if done.Status != "success" || !done.NewInstallation || done.InstallationID == "" {
		t.Fatalf("completed = %+v", done)
	}
	if len(installer.secrets()) != 1 {
		t.Fatalf("install calls = %d", len(installer.secrets()))
	}
	if got := installer.secrets()[0]; got.AppID != "1020" || got.AppSecret != "s3cret" {
		t.Fatalf("install params = %+v", got)
	}
	again, err := svc.Poll(context.Background(), begin.SessionID, workspace, agent, user)
	if err != nil || again.Status != "success" || again.NewInstallation {
		t.Fatalf("second success poll = %+v, %v", again, err)
	}
}

func TestQrServiceExpiresAndScopesSessions(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"retcode": 0, "data": map[string]string{"task_id": "task-2"}})
	}))
	defer server.Close()
	workspace := util.MustParseUUID("0198f000-0000-7000-8000-000000000010")
	agent := util.MustParseUUID("0198f000-0000-7000-8000-000000000020")
	user := util.MustParseUUID("0198f000-0000-7000-8000-000000000030")
	other := util.MustParseUUID("0198f000-0000-7000-8000-000000000040")
	now := time.Now()
	svc := newQrService(&fakeScanInstaller{}, server.Client(), server.URL, nil, func() time.Time { return now })

	begin, err := svc.Begin(context.Background(), workspace, agent, user)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Poll(context.Background(), begin.SessionID, workspace, agent, other); !errors.Is(err, ErrScanSessionNotFound) {
		t.Fatalf("cross-user poll err = %v", err)
	}
	now = now.Add(DefaultScanTTL + time.Second)
	view, err := svc.Poll(context.Background(), begin.SessionID, workspace, agent, user)
	if err != nil || view.Status != "expired" {
		t.Fatalf("expired = %+v, %v", view, err)
	}
}

func TestQrServiceSurfacesPortalRefusal(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"retcode": 100001, "msg": "no permission"})
	}))
	defer server.Close()
	svc := newQrService(&fakeScanInstaller{}, server.Client(), server.URL, nil, time.Now)
	_, err := svc.Begin(context.Background(), util.MustParseUUID("0198f000-0000-7000-8000-000000000010"), util.MustParseUUID("0198f000-0000-7000-8000-000000000020"), pgtype.UUID{})
	if !errors.Is(err, ErrScanUnavailable) {
		t.Fatalf("err = %v", err)
	}
}
