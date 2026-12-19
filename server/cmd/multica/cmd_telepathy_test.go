package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

func newTelepathySendTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "send"}
	cmd.Flags().String("content", "", "")
	cmd.Flags().Bool("content-stdin", false, "")
	cmd.Flags().String("content-file", "", "")
	cmd.Flags().String("kind", "ask", "")
	cmd.Flags().Bool("sensitive-reply", false, "")
	cmd.Flags().Bool("wait", false, "")
	cmd.Flags().Duration("timeout", 5*time.Minute, "")
	cmd.Flags().String("output", "text", "")
	return cmd
}

type telepathyCLIServer struct {
	mu      sync.Mutex
	sends   []map[string]any
	waits   []string
	answer  bool
	runLive bool
}

func (s *telepathyCLIServer) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/telepathy":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			s.sends = append(s.sends, body)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "tp-1", "status": "open"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/telepathy/tp-1/reply":
			s.waits = append(s.waits, r.URL.Query().Get("wait"))
			if s.answer {
				_ = json.NewEncoder(w).Encode(map[string]any{"id": "tp-1", "status": "answered", "run_live": true,
					"reply": map[string]any{"content": "eu-west", "author_name": "Sam", "delivery": "wait"}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "tp-1", "status": "open", "run_live": s.runLive})
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})
}

func TestTelepathySendReturnsTheIDAtOnce(t *testing.T) {
	fake := &telepathyCLIServer{}
	srv := httptest.NewServer(fake.handler(t))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	t.Setenv("MULTICA_TASK_ID", "task-1")
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	cmd := newTelepathySendTestCmd()
	_ = cmd.Flags().Set("sensitive-reply", "true")
	stderr := captureStderr(t)
	out, err := captureStdout(t, func() error { return runTelepathySend(cmd, []string{"What is the code?"}) })
	stderr.restore()
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if strings.TrimSpace(out) != "tp-1" {
		t.Fatalf("stdout = %q, want the id", out)
	}
	if len(fake.sends) != 1 || fake.sends[0]["content"] != "What is the code?" || fake.sends[0]["sensitive_reply"] != true {
		t.Fatalf("server got %v", fake.sends)
	}
	if len(fake.waits) != 0 {
		t.Fatal("send without --wait waited")
	}
}

func TestTelepathySendWaitPrintsTheReply(t *testing.T) {
	fake := &telepathyCLIServer{answer: true}
	srv := httptest.NewServer(fake.handler(t))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	t.Setenv("MULTICA_TASK_ID", "task-1")
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	cmd := newTelepathySendTestCmd()
	_ = cmd.Flags().Set("wait", "true")
	stderr := captureStderr(t)
	out, err := captureStdout(t, func() error { return runTelepathySend(cmd, []string{"Region?"}) })
	stderr.restore()
	if err != nil {
		t.Fatalf("send --wait: %v", err)
	}
	if !strings.Contains(out, "eu-west") {
		t.Fatalf("stdout = %q, want the reply", out)
	}
}

// No reply: exit status 6, never a hot loop. Once the run has ended the server
// holds nothing more, so the CLI stops at the first answer.
func TestTelepathyWaitWithoutAReplyExitsSix(t *testing.T) {
	fake := &telepathyCLIServer{runLive: false}
	srv := httptest.NewServer(fake.handler(t))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	t.Setenv("MULTICA_TASK_ID", "task-1")
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	cmd := newTelepathySendTestCmd()
	_ = cmd.Flags().Set("wait", "true")
	_ = cmd.Flags().Set("timeout", "30s")
	stderr := captureStderr(t)
	_, err := captureStdout(t, func() error { return runTelepathySend(cmd, []string{"Still there?"}) })
	report := stderr.read()
	stderr.restore()
	if !errors.Is(err, errTelepathyNoReply) || cli.ExitCodeFor(err) != telepathyNoReplyExitCode {
		t.Fatalf("err = %v (exit %d), want no reply with exit %d", err, cli.ExitCodeFor(err), telepathyNoReplyExitCode)
	}
	if len(fake.waits) != 1 {
		t.Fatalf("made %d wait requests, want 1", len(fake.waits))
	}
	if !strings.Contains(report, "No reply") {
		t.Fatalf("stderr = %q", report)
	}
}

func TestTelepathySendNeedsAnAgentRun(t *testing.T) {
	t.Setenv("MULTICA_TASK_ID", "")
	err := runTelepathySend(newTelepathySendTestCmd(), []string{"hi"})
	if err == nil || !strings.Contains(err.Error(), "inside an agent run") {
		t.Fatalf("err = %v", err)
	}
}

func TestTelepathySendShareAndRefusesAShareThatWaits(t *testing.T) {
	fake := &telepathyCLIServer{}
	srv := httptest.NewServer(fake.handler(t))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	t.Setenv("MULTICA_TASK_ID", "task-1")
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	cmd := newTelepathySendTestCmd()
	_ = cmd.Flags().Set("kind", "share")
	stderr := captureStderr(t)
	out, err := captureStdout(t, func() error { return runTelepathySend(cmd, []string{"Heads up: tests pass on main."}) })
	stderr.restore()
	if err != nil || strings.TrimSpace(out) != "tp-1" {
		t.Fatalf("share: out %q, err %v", out, err)
	}
	if len(fake.sends) != 1 || fake.sends[0]["kind"] != "share" {
		t.Fatalf("server got %v", fake.sends)
	}

	for _, flags := range [][2]string{{"wait", "true"}, {"sensitive-reply", "true"}} {
		cmd := newTelepathySendTestCmd()
		_ = cmd.Flags().Set("kind", "share")
		_ = cmd.Flags().Set(flags[0], flags[1])
		if err := runTelepathySend(cmd, []string{"x"}); err == nil || !strings.Contains(err.Error(), "a share asks for nothing") {
			t.Fatalf("share with --%s: err %v", flags[0], err)
		}
	}
	cmd = newTelepathySendTestCmd()
	_ = cmd.Flags().Set("kind", "poll")
	if err := runTelepathySend(cmd, []string{"x"}); err == nil {
		t.Fatal("an unknown kind must fail")
	}
	if len(fake.sends) != 1 {
		t.Fatalf("a refused send reached the server: %v", fake.sends)
	}
}
