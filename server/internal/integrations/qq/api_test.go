package qq

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
)

func TestClientFetchesTokenOnceAndSendsBothChatKinds(t *testing.T) {
	var tokens int32
	var groupSeq, userSeq int
	mux := http.NewServeMux()
	mux.HandleFunc("/app/getAppAccessToken", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&tokens, 1)
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("token body: %v", err)
		}
		if body["appId"] != "1020" || body["clientSecret"] != "secret" {
			t.Fatalf("token body = %+v", body)
		}
		writeJSON(w, map[string]any{"access_token": "access", "expires_in": "7200"})
	})
	mux.HandleFunc("/v2/groups/group-openid/messages", func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "QQBot access" {
			t.Fatalf("Authorization = %q", got)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		groupSeq = int(body["msg_seq"].(float64))
		if body["msg_id"] != "msg-1" || body["content"] != "hello" {
			t.Fatalf("group body = %+v", body)
		}
		writeJSON(w, map[string]any{"id": "sent-group"})
	})
	mux.HandleFunc("/v2/users/user-openid/messages", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if seq, ok := body["msg_seq"].(float64); ok {
			userSeq = int(seq)
		}
		if _, ok := body["msg_id"]; ok {
			t.Fatalf("active message carried msg_id: %+v", body)
		}
		writeJSON(w, map[string]any{"id": "sent-user"})
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	client := NewClient(ClientConfig{
		AppID: "1020", AppSecret: "secret", APIBase: server.URL, TokenURL: server.URL + "/app/getAppAccessToken",
	})
	id, err := client.SendText(context.Background(), channel.ChatTypeGroup, "group-openid", "msg-1", 2, "hello")
	if err != nil || id != "sent-group" {
		t.Fatalf("group send = %q, %v", id, err)
	}
	id, err = client.SendText(context.Background(), channel.ChatTypeP2P, "user-openid", "", 0, "hello")
	if err != nil || id != "sent-user" {
		t.Fatalf("user send = %q, %v", id, err)
	}
	if tokens != 1 {
		t.Fatalf("token fetched %d times, want 1", tokens)
	}
	if groupSeq != 2 || userSeq != 0 {
		t.Fatalf("seq = %d/%d", groupSeq, userSeq)
	}
}

func TestClientSurfacesProviderErrorCode(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/app/getAppAccessToken") {
			writeJSON(w, map[string]any{"access_token": "access", "expires_in": 7200})
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 40034005, "message": "expired"})
	}))
	defer server.Close()

	client := NewClient(ClientConfig{AppID: "1020", AppSecret: "secret", APIBase: server.URL, TokenURL: server.URL + "/app/getAppAccessToken"})
	_, err := client.SendText(context.Background(), channel.ChatTypeP2P, "user-openid", "msg", 1, "hi")
	if err == nil {
		t.Fatal("provider error was accepted")
	}
	apiErr, ok := err.(*APIError)
	if !ok || apiErr.Code != 40034005 {
		t.Fatalf("err = %#v", err)
	}
}

func TestClientMeRejectsEmptyIdentity(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/app/getAppAccessToken") {
			writeJSON(w, map[string]any{"access_token": "access", "expires_in": 7200})
			return
		}
		writeJSON(w, map[string]any{})
	}))
	defer server.Close()

	client := NewClient(ClientConfig{AppID: "1020", AppSecret: "secret", APIBase: server.URL, TokenURL: server.URL + "/app/getAppAccessToken"})
	if _, err := client.Me(context.Background()); err != ErrProtocol {
		t.Fatalf("err = %v", err)
	}
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}
