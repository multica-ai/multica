package handler

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestChatTitleFlightKeyDistinguishesSource(t *testing.T) {
	id := parseUUID("11111111-1111-1111-1111-111111111111")
	base := chatTitleFlightKey(id, "original", "first source")
	sameSource := chatTitleFlightKey(id, "original", "first source")
	otherSource := chatTitleFlightKey(id, "original", "second source")
	otherTitle := chatTitleFlightKey(id, "renamed", "first source")
	if base != sameSource {
		t.Fatal("same session/title/source produced different keys")
	}
	if base == otherSource {
		t.Fatal("different source texts shared a flight key")
	}
	if base == otherTitle {
		t.Fatal("different base titles shared a flight key")
	}
}

// TestChatTitle_ConcurrentCallsShareOneRequest pins that concurrent title
// triggers for the same session and opening message collapse into one LLM
// request instead of paying for each duplicate.
func TestChatTitle_ConcurrentCallsShareOneRequest(t *testing.T) {
	requireDB(t)

	var calls int32
	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		startOnce.Do(func() { close(started) })
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"cmpl-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"concurrent title"},"finish_reason":"stop"}]}`)
	}))
	t.Cleanup(srv.Close)
	withStubLLM(t, srv)

	original := "original title"
	source := "please fix the login redirect loop"
	session := newChatTitleTestSession(t, original)

	const callers = 4
	ready := make(chan struct{}, callers)
	errs := make(chan error, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ready <- struct{}{}
			if _, _, err := testHandler.generateChatSessionTitle(context.Background(), session.ID, original, source); err != nil {
				errs <- err
			}
		}()
	}
	for i := 0; i < callers; i++ {
		<-ready
	}
	<-started
	// Give the other callers time to join the in-flight singleflight entry
	// before the stubbed upstream replies.
	time.Sleep(150 * time.Millisecond)
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("generateChatSessionTitle: %v", err)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("LLM calls = %d, want 1 (concurrent triggers must share one request)", got)
	}
	if title := chatSessionTitleFromDB(t, session.ID); title != "concurrent title" {
		t.Fatalf("title = %q, want %q", title, "concurrent title")
	}
}
