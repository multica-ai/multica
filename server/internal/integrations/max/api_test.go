package max

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBotAPIContract(t *testing.T) {
	const token = "test-token"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != token || r.URL.Query().Has("access_token") {
			t.Error("token must be sent only in the Authorization header")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /me":
			_, _ = w.Write([]byte(`{"user_id":9007199254740993,"username":"multica_bot","is_bot":true}`))
		case "GET /subscriptions":
			_, _ = w.Write([]byte(`{"subscriptions":[{"url":"https://other.example/webhook"}]}`))
		case "POST /subscriptions":
			var body subscription
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.URL != "https://multica.example/hook" || body.Secret != "secret" || len(body.UpdateTypes) != 2 || body.UpdateTypes[0] != "message_created" || body.UpdateTypes[1] != "bot_started" {
				t.Error("invalid subscription contract", err)
			}
			_, _ = w.Write([]byte(`{"success":true}`))
		case "DELETE /subscriptions":
			if r.URL.Query().Get("url") != "https://multica.example/hook" {
				t.Error("invalid subscription URL")
			}
			_, _ = w.Write([]byte(`{"success":true}`))
		case "POST /messages":
			if r.URL.Query().Get("chat_id") != "-101" {
				t.Error("wrong recipient")
			}
			var body sendMessage
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Text != "hello" || body.Link == nil || body.Link.Type != "reply" || body.Link.MID != "mid.parent" {
				t.Error("wrong message", body, err)
			}
			_, _ = w.Write([]byte(`{"message":{"body":{"mid":"mid.reply"}}}`))
		default:
			t.Error("unexpected request", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	api := &botAPI{base: srv.URL, token: token, client: srv.Client()}
	ctx := t.Context()
	me, err := api.me(ctx)
	if err != nil || me.ID != 9007199254740993 || !me.IsBot {
		t.Fatalf("me = %+v, %v", me, err)
	}
	subscriptions, err := api.subscriptions(ctx)
	if err != nil || len(subscriptions) != 1 {
		t.Fatalf("subscriptions = %+v, %v", subscriptions, err)
	}
	if err := api.subscribe(ctx, "https://multica.example/hook", "secret"); err != nil {
		t.Fatal(err)
	}
	if err := api.unsubscribe(ctx, "https://multica.example/hook"); err != nil {
		t.Fatal(err)
	}
	id, err := api.send(ctx, "chat_id", "-101", "hello", "mid.parent")
	if err != nil || id != "mid.reply" {
		t.Fatalf("send = %q, %v", id, err)
	}
}

func TestBotAPIFailureOmitsProviderBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":false,"message":"test-secret"}`))
	}))
	defer srv.Close()
	api := &botAPI{base: srv.URL, token: "test-secret", client: srv.Client()}
	if err := api.subscribe(t.Context(), "https://multica.example/hook", "secret"); err != errProviderRejected {
		t.Fatalf("subscribe error = %v", err)
	}
}
