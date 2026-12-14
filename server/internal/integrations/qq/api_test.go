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

func TestClientSendsMarkdownAndStreamSnapshots(t *testing.T) {
	var markdownBody map[string]any
	var streamBodies []map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("/app/getAppAccessToken", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"access_token": "access", "expires_in": 7200})
	})
	mux.HandleFunc("/v2/groups/group-openid/messages", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&markdownBody)
		writeJSON(w, map[string]any{"id": "sent-markdown"})
	})
	mux.HandleFunc("/v2/users/user-openid/stream_messages", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		streamBodies = append(streamBodies, body)
		writeJSON(w, map[string]any{"id": "stream-1"})
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	client := NewClient(ClientConfig{AppID: "1020", AppSecret: "secret", APIBase: server.URL, TokenURL: server.URL + "/app/getAppAccessToken"})
	id, err := client.SendMarkdown(context.Background(), channel.ChatTypeGroup, "group-openid", "msg-1", 1, "**hello**")
	if err != nil || id != "sent-markdown" {
		t.Fatalf("markdown send = %q, %v", id, err)
	}
	if markdownBody["msg_type"] != float64(2) || markdownBody["content"] != nil {
		t.Fatalf("markdown body = %+v", markdownBody)
	}
	markdown, _ := markdownBody["markdown"].(map[string]any)
	if markdown["content"] != "**hello**" {
		t.Fatalf("markdown content = %+v", markdown)
	}

	id, err = client.StreamText(context.Background(), "user-openid", "msg-1", "", 0, 1, "Hel", 1)
	if err != nil || id != "stream-1" {
		t.Fatalf("first stream = %q, %v", id, err)
	}
	id, err = client.StreamText(context.Background(), "user-openid", "msg-1", "stream-1", 1, 1, "Hello", 10)
	if err != nil || id != "stream-1" {
		t.Fatalf("final stream = %q, %v", id, err)
	}
	if len(streamBodies) != 2 {
		t.Fatalf("stream calls = %d", len(streamBodies))
	}
	if streamBodies[0]["content_type"] != "markdown" || streamBodies[0]["input_state"] != float64(1) || streamBodies[0]["index"] != float64(0) {
		t.Fatalf("first stream body = %+v", streamBodies[0])
	}
	if _, ok := streamBodies[0]["stream_msg_id"]; ok {
		t.Fatalf("first stream carried an id: %+v", streamBodies[0])
	}
	if streamBodies[1]["stream_msg_id"] != "stream-1" || streamBodies[1]["input_state"] != float64(10) || streamBodies[1]["content_raw"] != "Hello" {
		t.Fatalf("final stream body = %+v", streamBodies[1])
	}
}

func TestSendMarkdownFallsBackToPlainText(t *testing.T) {
	var kinds []float64
	mux := http.NewServeMux()
	mux.HandleFunc("/app/getAppAccessToken", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"access_token": "access", "expires_in": 7200})
	})
	mux.HandleFunc("/v2/users/user-openid/messages", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		kind, _ := body["msg_type"].(float64)
		kinds = append(kinds, kind)
		if len(kinds) == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 40034011, "message": "invalid markdown"})
			return
		}
		writeJSON(w, map[string]any{"id": "sent-text"})
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	client := NewClient(ClientConfig{AppID: "1020", AppSecret: "secret", APIBase: server.URL, TokenURL: server.URL + "/app/getAppAccessToken"})
	id, err := client.SendMarkdown(context.Background(), channel.ChatTypeP2P, "user-openid", "msg-1", 1, "**hello**")
	if err != nil || id != "sent-text" {
		t.Fatalf("fallback = %q, %v", id, err)
	}
	if len(kinds) != 2 || kinds[0] != 2 || kinds[1] != 0 {
		t.Fatalf("message kinds = %v", kinds)
	}
}
