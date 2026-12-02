package collab

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSignTicketMatchesCollabService(t *testing.T) {
	// Signed by apps/collab/src/ticket.ts signTicket with the same inputs.
	const want = "eyJkIjoiaXNzdWU6MDE5M2ExYjItYzNkNC03ZTVmLThhOWItMGMxZDJlM2Y0YTViIiwidyI6IndzLTEiLCJ0IjoibWVtYmVyIiwiaSI6IjExMTExMTExLTExMTEtMTExMS0xMTExLTExMTExMTExMTExMSIsIm4iOiJBZGEiLCJybyI6ZmFsc2UsImV4cCI6NDEwMjQ0NDgwMCwiaWF0Ijo0MTAyNDQ0NTAwMTIzfQ.UAJDw59s6wQDpr62SZtihpFAwdZpjRa3aJxbvaiY2ds"
	got := SignTicket("s3cret", Ticket{
		Document:    IssueDocumentName("0193a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"),
		WorkspaceID: "ws-1",
		Actor:       Actor{Type: "member", ID: "11111111-1111-1111-1111-111111111111", Name: "Ada"},
		IssuedAt:    time.UnixMilli(4102444500123),
		ExpiresAt:   time.Unix(4102444800, 0),
	})
	if got != want {
		t.Fatalf("ticket mismatch:\n got %s\nwant %s", got, want)
	}
}

func TestApplyTextEdits(t *testing.T) {
	cases := []struct {
		name    string
		text    string
		edits   []TextEdit
		want    string
		failure *EditFailure
	}{
		{"single", "Status: draft", []TextEdit{{OldText: "draft", NewText: "approved"}}, "Status: approved", nil},
		{"sequential", "a b", []TextEdit{{OldText: "a", NewText: "c"}, {OldText: "c b", NewText: "done"}}, "done", nil},
		{"replace all", "x x x", []TextEdit{{OldText: "x", NewText: "y", ReplaceAll: true}}, "y y y", nil},
		{"not found", "abc", []TextEdit{{OldText: "zzz", NewText: "y"}}, "", &EditFailure{Reason: "not_found"}},
		{"ambiguous", "x x", []TextEdit{{OldText: "x", NewText: "y"}}, "", &EditFailure{Reason: "ambiguous", Matches: 2}},
		{"empty", "abc", []TextEdit{{OldText: "a", NewText: "b"}, {OldText: "", NewText: "y"}}, "", &EditFailure{Reason: "empty", Index: 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, failure := ApplyTextEdits(tc.text, tc.edits, 1<<20)
			if (failure == nil) != (tc.failure == nil) || (failure != nil && *failure != *tc.failure) {
				t.Fatalf("failure = %+v, want %+v", failure, tc.failure)
			}
			if got != tc.want {
				t.Fatalf("text = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestApplyTextEditsStopsAtTheLimit(t *testing.T) {
	cases := []struct {
		name    string
		text    string
		edits   []TextEdit
		want    string
		failure *EditFailure
	}{
		{"up to the limit", "ab", []TextEdit{{OldText: "a", NewText: "aaaaaaaaa"}}, "aaaaaaaaab", nil},
		{"over the limit", "ab", []TextEdit{{OldText: "b", NewText: "bb"}, {OldText: "a", NewText: "aaaaaaaaaa"}}, "", &EditFailure{Reason: "too_large", Index: 1}},
		{"replace all over the limit", "xxxx", []TextEdit{{OldText: "x", NewText: "xxx", ReplaceAll: true}}, "", &EditFailure{Reason: "too_large"}},
		{"shrinking from over the limit", "aaaaaaaaaaaa", []TextEdit{{OldText: "aaaaaaaaaaaa", NewText: "b"}}, "b", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, failure := ApplyTextEdits(tc.text, tc.edits, 10)
			if (failure == nil) != (tc.failure == nil) || (failure != nil && *failure != *tc.failure) {
				t.Fatalf("failure = %+v, want %+v", failure, tc.failure)
			}
			if got != tc.want {
				t.Fatalf("text = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNewClientDisabledWithoutSettings(t *testing.T) {
	for _, c := range [][2]string{{"", "s"}, {"http://x", ""}, {"", ""}} {
		client, err := NewClient(c[0], c[1])
		if client != nil || err != nil {
			t.Fatalf("NewClient(%q, %q) = %v, %v; want nil, nil", c[0], c[1], client, err)
		}
	}
	if _, err := NewClient("ftp://x", "s"); err == nil {
		t.Fatal("expected an error for a non-http URL")
	}
}

func TestClientMapsServiceResponses(t *testing.T) {
	var gotPath, gotSecret string
	var gotBody map[string]any
	status, body := http.StatusOK, `{"status":"ok","revision":7,"content":"x","merged":true}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotSecret = r.URL.Path, r.Header.Get(SecretHeader)
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	client, err := NewClient(srv.URL, "s3cret")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	content := "new"
	result, err := client.Write(ctx, IssueDocumentName("abc"), WriteRequest{Actor: Actor{Type: "agent", ID: "a"}, Content: &content})
	if err != nil || result.Status != StatusOK || result.Revision != 7 || !result.Merged {
		t.Fatalf("write = %+v, %v", result, err)
	}
	if gotPath != "/internal/documents/issue:abc/write" || gotSecret != "s3cret" || gotBody["content"] != "new" {
		t.Fatalf("request = %s %q %v", gotPath, gotSecret, gotBody)
	}

	status, body = http.StatusConflict, `{"error":"edit_failed","status":"edit_failed","revision":3,"content":"c","failure":{"reason":"ambiguous","index":0,"matches":2}}`
	result, err = client.Edit(ctx, IssueDocumentName("abc"), EditRequest{Edits: []TextEdit{{OldText: "x", NewText: "y"}}})
	if err != nil || result.Status != StatusEditFailed || result.Failure == nil || result.Failure.Matches != 2 {
		t.Fatalf("edit = %+v, %v", result, err)
	}

	status, body = http.StatusNotFound, `{}`
	if result, err = client.Write(ctx, IssueDocumentName("abc"), WriteRequest{}); err != nil || result.Status != StatusGone {
		t.Fatalf("gone = %+v, %v", result, err)
	}

	status, body = http.StatusRequestEntityTooLarge, `{"error":"content_too_large","status":"too_large","revision":3}`
	if result, err = client.Edit(ctx, IssueDocumentName("abc"), EditRequest{}); err != nil || result.Status != StatusTooLarge {
		t.Fatalf("too large = %+v, %v", result, err)
	}

	// A refused request must not be written around the running service.
	status, body = http.StatusBadRequest, `{"error":"bad"}`
	if _, err = client.Write(ctx, IssueDocumentName("abc"), WriteRequest{}); err == nil || errors.Is(err, ErrUnavailable) {
		t.Fatalf("400 err = %v, want an error other than ErrUnavailable", err)
	}

	status, body = http.StatusInternalServerError, `{"error":"boom"}`
	if _, err = client.Write(ctx, IssueDocumentName("abc"), WriteRequest{}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("500 err = %v, want ErrUnavailable", err)
	}

	srv.Close()
	if _, err = client.Flush(ctx, IssueDocumentName("abc")); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("unreachable err = %v, want ErrUnavailable", err)
	}
}

func TestRevalidate(t *testing.T) {
	var gotPath, gotSecret string
	var got RevalidateRequest
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotSecret = r.URL.Path, r.Header.Get(SecretHeader)
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"asked":1}`))
	}))
	defer srv.Close()
	client, err := NewClient(srv.URL, "s3cret")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	req := RevalidateRequest{WorkspaceID: "ws-1", Actor: &Actor{Type: "member", ID: "u-1"}, NotBefore: 42}
	if err := client.Revalidate(ctx, req); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/internal/revalidate" || gotSecret != "s3cret" || got.WorkspaceID != "ws-1" || got.Actor == nil || got.Actor.ID != "u-1" || got.NotBefore != 42 {
		t.Fatalf("request = %s %q %+v", gotPath, gotSecret, got)
	}

	status = http.StatusBadRequest
	if err := client.Revalidate(ctx, req); err == nil {
		t.Fatal("a refused revalidate must return an error")
	}
	srv.Close()
	if err := client.Revalidate(ctx, req); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("unreachable err = %v, want ErrUnavailable", err)
	}
}

func TestProxyCapsSocketsPerClient(t *testing.T) {
	arrived := make(chan struct{}, 8)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		<-release
		w.WriteHeader(http.StatusTeapot)
	}))
	defer srv.Close()
	client, err := NewClient(srv.URL, "s3cret")
	if err != nil {
		t.Fatal(err)
	}
	proxy := client.Proxy(2, func(r *http.Request) string { return r.Header.Get("X-Test-Client") })
	open := func(clientKey string) int {
		req := httptest.NewRequest(http.MethodGet, "/collab", nil)
		req.Header.Set("Upgrade", "websocket")
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("X-Test-Client", clientKey)
		rec := httptest.NewRecorder()
		proxy.ServeHTTP(rec, req)
		return rec.Code
	}

	held := make(chan int, 2)
	for range 2 {
		go func() { held <- open("a") }()
		<-arrived
	}
	if code := open("a"); code != http.StatusTooManyRequests {
		t.Fatalf("third socket from one client = %d, want 429", code)
	}
	go func() { held <- open("b") }()
	<-arrived

	close(release)
	for range 2 {
		<-held
	}
	if code := open("a"); code != http.StatusTeapot {
		t.Fatalf("a closed socket must free its slot: got %d", code)
	}
}
