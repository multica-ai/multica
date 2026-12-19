package sharecrm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newFastTestClient(hc *http.Client) *Client {
	c := NewClient(hc)
	c.sleep = func(ctx context.Context, _ time.Duration) bool { return ctx.Err() == nil }
	c.jitter = func(d time.Duration) time.Duration { return d }
	c.sseRecoveryWait = 100 * time.Millisecond
	c.sseFallbackWait = 10 * time.Millisecond
	c.sendRetryDelay = time.Millisecond
	return c
}

func TestPing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/im-gateway/ping" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte("pong\n"))
	}))
	defer srv.Close()

	if err := Ping(context.Background(), srv.Client(), srv.URL); err != nil {
		t.Fatalf("Ping: %v", err)
	}
}

func TestFetchAccessTokenAndSend(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/im-gateway/auth/token", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"msg":  "success",
			"data": map[string]any{
				"accessToken": "tok-1",
				"expiresIn":   7200,
				"tokenType":   "Bearer",
			},
		})
	})
	mux.HandleFunc("/im-gateway/qixin/message/send", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok-1" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["chat_id"] != "0:fs:s:" || body["text"] != "hi" {
			t.Errorf("unexpected body %#v", body)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{"message_id": "out-9"},
		})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	ctx := context.Background()
	tok, exp, err := FetchAccessToken(ctx, srv.Client(), srv.URL, "app", "secret")
	if err != nil {
		t.Fatal(err)
	}
	if tok != "tok-1" || exp != 7200 {
		t.Fatalf("token=%q exp=%d", tok, exp)
	}

	c := newFastTestClient(srv.Client())
	msgID, err := c.SendMessage(ctx, srv.URL, "app", "secret", "0:fs:s:", "hi", nil)
	if err != nil {
		t.Fatal(err)
	}
	if msgID != "out-9" {
		t.Fatalf("msgID=%q", msgID)
	}
}

func TestAccessToken_RetriesTransient50000AndStopsOn40004(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		if n < 3 {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": codeInternalError, "msg": "busy"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{"accessToken": "tok-ok", "expiresIn": 7200, "tokenType": "Bearer"},
		})
	}))
	defer srv.Close()

	c := newFastTestClient(srv.Client())
	tok, err := c.accessToken(context.Background(), srv.URL, "app", "secret")
	if err != nil {
		t.Fatalf("accessToken after retries: %v", err)
	}
	if tok != "tok-ok" || attempts.Load() != 3 {
		t.Fatalf("tok=%q attempts=%d, want tok-ok in 3", tok, attempts.Load())
	}

	// Non-retryable 40004 (Account disabled) must fail immediately on 1st attempt.
	var nonRetryAttempts atomic.Int32
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nonRetryAttempts.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": codeAccountDisabled, "msg": "Account disabled"})
	}))
	defer srv2.Close()

	_, err = newFastTestClient(srv2.Client()).accessToken(context.Background(), srv2.URL, "app", "secret")
	if err == nil || nonRetryAttempts.Load() != 1 {
		t.Fatalf("40004 err=%v attempts=%d, want 1", err, nonRetryAttempts.Load())
	}
}

func TestAccessToken_SecretRotationInvalidatesCache(t *testing.T) {
	var authCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := authCalls.Add(1)
		var req map[string]string
		_ = json.NewDecoder(r.Body).Decode(&req)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{
				"accessToken": req["appSecret"] + "-tok",
				"expiresIn":   7200,
				"tokenType":   "Bearer",
			},
		})
		_ = n
	}))
	defer srv.Close()

	c := newFastTestClient(srv.Client())
	t1, err := c.accessToken(context.Background(), srv.URL, "app", "secret-1")
	if err != nil || t1 != "secret-1-tok" {
		t.Fatalf("t1=%q err=%v", t1, err)
	}
	// Same secret hits cache.
	t1b, err := c.accessToken(context.Background(), srv.URL, "app", "secret-1")
	if err != nil || t1b != "secret-1-tok" || authCalls.Load() != 1 {
		t.Fatalf("expected cached token, calls=%d", authCalls.Load())
	}
	// Rotated secret misses cache and mints fresh token.
	t2, err := c.accessToken(context.Background(), srv.URL, "app", "secret-2")
	if err != nil || t2 != "secret-2-tok" || authCalls.Load() != 2 {
		t.Fatalf("t2=%q calls=%d err=%v", t2, authCalls.Load(), err)
	}
}

func TestSendMessage_40101RefreshesTokenAndRetriesOnce(t *testing.T) {
	var authCount atomic.Int32
	var sendCount atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/im-gateway/auth/token", func(w http.ResponseWriter, r *http.Request) {
		n := authCount.Add(1)
		tok := "tok-old"
		if n > 1 {
			tok = "tok-fresh"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{"accessToken": tok, "expiresIn": 3600, "tokenType": "Bearer"},
		})
	})
	mux.HandleFunc("/im-gateway/qixin/message/send", func(w http.ResponseWriter, r *http.Request) {
		sendCount.Add(1)
		if r.Header.Get("Authorization") == "Bearer tok-old" {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": codeTokenExpired, "msg": "Token expired"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"message_id": "ok-2"}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := newFastTestClient(srv.Client())
	msgID, err := c.SendMessage(context.Background(), srv.URL, "app", "sec", "chat", "hello", nil)
	if err != nil || msgID != "ok-2" || authCount.Load() != 2 || sendCount.Load() != 2 {
		t.Fatalf("msgID=%q err=%v auth=%d send=%d", msgID, err, authCount.Load(), sendCount.Load())
	}
}

func TestSendMessage_50001WaitsForSSERecoveryAndRetries(t *testing.T) {
	var sendCount atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/im-gateway/auth/token", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{"accessToken": "tok", "expiresIn": 3600, "tokenType": "Bearer"},
		})
	})
	mux.HandleFunc("/im-gateway/qixin/message/send", func(w http.ResponseWriter, r *http.Request) {
		n := sendCount.Add(1)
		if n == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": codeBotNotConnected, "msg": "Bot not connected"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"message_id": "after-sse"}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := newFastTestClient(srv.Client())
	c.sseRecoveryWait = time.Second
	c.markSSEDisconnected("app")
	go func() {
		time.Sleep(25 * time.Millisecond)
		c.markSSEConnected("app")
	}()

	msgID, err := c.SendMessage(context.Background(), srv.URL, "app", "sec", "chat", "hi", nil)
	if err != nil || msgID != "after-sse" || sendCount.Load() != 2 {
		t.Fatalf("msgID=%q err=%v sends=%d", msgID, err, sendCount.Load())
	}
}

func TestSendMessage_DoesNotRetry40002OrReadTimeout(t *testing.T) {
	var paramCalls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/im-gateway/auth/token", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{"accessToken": "tok", "expiresIn": 3600, "tokenType": "Bearer"},
		})
	})
	mux.HandleFunc("/im-gateway/qixin/message/send", func(w http.ResponseWriter, r *http.Request) {
		paramCalls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": codeInvalidParam, "msg": "bad chat_id"})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := newFastTestClient(srv.Client())
	if _, err := c.SendMessage(context.Background(), srv.URL, "app", "sec", "bad", "hi", nil); err == nil {
		t.Fatal("expected error for 40002")
	}
	if paramCalls.Load() != 1 {
		t.Fatalf("40002 must not retry, got %d calls", paramCalls.Load())
	}

	// Indeterminate read error (unexpected EOF after request reached server) must
	// not retry because /qixin/message/send has no idempotency key.
	var eofCalls atomic.Int32
	hc := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == authTokenPath {
				return jsonResp(`{"code":0,"data":{"accessToken":"tok","expiresIn":3600}}`), nil
			}
			eofCalls.Add(1)
			return nil, io.ErrUnexpectedEOF
		}),
	}
	if _, err := newFastTestClient(hc).SendMessage(context.Background(), "https://gw.example", "app", "sec", "c", "hi", nil); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("expected ErrUnexpectedEOF, got %v", err)
	}
	if eofCalls.Load() != 1 {
		t.Fatalf("indeterminate read failure must not retry, got %d calls", eofCalls.Load())
	}

	// Ambiguous proxy/timeout HTTP statuses (504, 503, 502, 408, bare 500) must NOT retry.
	for _, status := range []int{
		http.StatusGatewayTimeout,
		http.StatusServiceUnavailable,
		http.StatusBadGateway,
		http.StatusRequestTimeout,
		http.StatusInternalServerError,
	} {
		var calls atomic.Int32
		ambigClient := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == authTokenPath {
					return jsonResp(`{"code":0,"data":{"accessToken":"tok","expiresIn":3600}}`), nil
				}
				calls.Add(1)
				return &http.Response{
					StatusCode: status,
					Header:     http.Header{"Content-Type": []string{"text/plain"}},
					Body:       io.NopCloser(strings.NewReader("upstream ambiguous failure")),
				}, nil
			}),
		}
		if _, err := newFastTestClient(ambigClient).SendMessage(context.Background(), "https://gw.example", "app", "sec", "c", "hi", nil); err == nil {
			t.Fatalf("status %d: expected error", status)
		}
		if calls.Load() != 1 {
			t.Fatalf("status %d must not retry (no idempotency key), got %d calls", status, calls.Load())
		}
	}

	// Explicit code 50000 and HTTP 429 are safe to retry once.
	for _, tc := range []struct {
		name string
		resp func() *http.Response
	}{
		{
			name: "gateway code 50000",
			resp: func() *http.Response {
				return jsonResp(`{"code":50000,"msg":"internal error"}`)
			},
		},
		{
			name: "http 429",
			resp: func() *http.Response {
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     http.Header{"Content-Type": []string{"text/plain"}},
					Body:       io.NopCloser(strings.NewReader("rate limited")),
				}
			},
		},
	} {
		var calls atomic.Int32
		retryClient := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == authTokenPath {
					return jsonResp(`{"code":0,"data":{"accessToken":"tok","expiresIn":3600}}`), nil
				}
				if calls.Add(1) == 1 {
					return tc.resp(), nil
				}
				return jsonResp(`{"code":0,"data":{"message_id":"retried-ok"}}`), nil
			}),
		}
		id, err := newFastTestClient(retryClient).SendMessage(context.Background(), "https://gw.example", "app", "sec", "c", "hi", nil)
		if err != nil || id != "retried-ok" || calls.Load() != 2 {
			t.Fatalf("%s: id=%q err=%v calls=%d, want retried-ok in 2 calls", tc.name, id, err, calls.Load())
		}
	}
}

func TestSendMessageChunks_SplitsLongUTF8AndQuotesFirstChunkOnly(t *testing.T) {
	var bodies []map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("/im-gateway/auth/token", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{"accessToken": "tok", "expiresIn": 3600},
		})
	})
	mux.HandleFunc("/im-gateway/qixin/message/send", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"message_id": "m"}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// 4500 Chinese runes -> 2 chunks.
	longText := stringRepeat("中", 3900) + "\n\n" + stringRepeat("文", 600)
	replyID := int64(999)
	ids, err := newFastTestClient(srv.Client()).SendMessageChunks(context.Background(), srv.URL, "app", "sec", "chat", longText, &replyID)
	if err != nil {
		t.Fatalf("SendMessageChunks: %v", err)
	}
	if len(ids) != 2 || len(bodies) != 2 {
		t.Fatalf("chunks=%d bodies=%d, want 2", len(ids), len(bodies))
	}
	if bodies[0]["reply_message_id"] != float64(999) {
		t.Fatalf("first chunk reply_message_id = %v, want 999", bodies[0]["reply_message_id"])
	}
	if _, ok := bodies[1]["reply_message_id"]; ok {
		t.Fatalf("second chunk must not carry reply_message_id: %v", bodies[1])
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func jsonResp(body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func stringRepeat(s string, n int) string {
	b := make([]byte, 0, len(s)*n)
	for i := 0; i < n; i++ {
		b = append(b, s...)
	}
	return string(b)
}
