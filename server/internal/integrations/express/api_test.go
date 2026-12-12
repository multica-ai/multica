package express

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const testBot = "49eac56a-c0d8-51d7-863e-925028f05110"
const testChat = "8dada2c8-67a6-4434-9dec-570d244e78ee"
const testSecret = "utf-8 secret ключ"

func TestCallbackAuthentication(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	creds := credentials{BotID: testBot, ServerURL: "https://cts.example.com", Secret: testSecret}
	for _, test := range []struct {
		name, issuer, audience string
		exp                    time.Time
		method                 jwt.SigningMethod
		valid                  bool
	}{
		{"valid", "cts.example.com", testBot, now.Add(time.Minute), jwt.SigningMethodHS256, true},
		{"wrong issuer", "unrelated.example.com", testBot, now.Add(time.Minute), jwt.SigningMethodHS256, false},
		{"wrong audience", "cts.example.com", testChat, now.Add(time.Minute), jwt.SigningMethodHS256, false},
		{"expired", "cts.example.com", testBot, now.Add(-time.Minute), jwt.SigningMethodHS256, false},
		{"long-lived", "cts.example.com", testBot, now.Add(time.Hour), jwt.SigningMethodHS256, false},
		{"wrong alg", "cts.example.com", testBot, now.Add(time.Minute), jwt.SigningMethodHS512, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			claims := jwt.MapClaims{"aud": []string{test.audience}, "iss": test.issuer, "jti": "unique-jti", "iat": now.Unix(), "nbf": now.Unix(), "exp": test.exp.Unix()}
			token, err := jwt.NewWithClaims(test.method, claims).SignedString([]byte(testSecret))
			if err != nil {
				t.Fatal(err)
			}
			_, err = verifyCallback("Bearer "+token, creds, now)
			if (err == nil) != test.valid {
				t.Fatalf("verify error = %v, valid = %v", err, test.valid)
			}
		})
	}
}

func TestSendBotXNotification(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v4/botx/notifications/direct/sync" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		token, err := jwt.Parse(r.Header.Get("Authorization")[len("Bearer "):], func(*jwt.Token) (any, error) { return []byte(testSecret), nil },
			jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer(testBot), jwt.WithAudience("127.0.0.1"), jwt.WithExpirationRequired())
		if err != nil {
			t.Error(err)
		} else if token.Claims.(jwt.MapClaims)["version"] != float64(2) {
			t.Errorf("wrong version")
		}
		var payload struct {
			Chat         string            `json:"group_chat_id"`
			Notification map[string]string `json:"notification"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		if payload.Chat != testChat || payload.Notification["status"] != "ok" || payload.Notification["body"] != "Hello, мир" {
			t.Errorf("unexpected payload: %#v", payload)
		}
		_, _ = w.Write([]byte(`{"status":"ok","result":{"sync_id":"8dada2c8-67a6-4434-9dec-570d244e78ee"}}`))
	}))
	defer server.Close()
	origin, _ := url.Parse(server.URL)
	api := botAPI{credentials{BotID: testBot, ServerURL: origin.String(), Secret: testSecret}, server.Client()}
	id, err := api.send(context.Background(), testChat, "Hello, мир")
	if err != nil || id != testChat {
		t.Fatalf("send = %q, %v", id, err)
	}
}

func TestBotXDoesNotFollowRedirects(t *testing.T) {
	followed := make(chan struct{}, 1)
	destination := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		followed <- struct{}{}
	}))
	defer destination.Close()
	source := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL+"/collect", http.StatusTemporaryRedirect)
	}))
	defer source.Close()
	client := newHTTPClient("")
	client.Transport = source.Client().Transport
	api := botAPI{credentials{BotID: testBot, ServerURL: source.URL, Secret: testSecret}, client}
	if _, err := api.send(context.Background(), testChat, "hello"); err != botxHTTPError(http.StatusTemporaryRedirect) {
		t.Fatalf("redirect not rejected at send boundary: %v", err)
	}
	select {
	case <-followed:
		t.Fatal("BotX client's auth or body followed redirect")
	default:
	}
}
