package daemon

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

func TestRunTaskReportsCodexSkillDiscovery(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	fake := filepath.Join(t.TempDir(), "codex-fixture")
	writeTestExecutable(t, fake, []byte(`#!/bin/sh
case "$*" in *--version*) echo 'codex-cli 0.170.0'; exit 0;; esac
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*) printf '{"id":%s,"result":{}}\n' "$id";;
    *'"method":"thread/name/set"'*) printf '{"id":%s,"result":{}}\n' "$id";;
    *'"method":"thread/start"'*) printf '{"id":%s,"result":{"thread":{"id":"receipt-thread"}}}\n' "$id";;
    *'"method":"skills/list"'*)
      printf '{"id":%s,"result":{"data":[{"cwd":"%s","skills":[{"name":"review-code","path":"%s/skills/review-code/SKILL.md","enabled":true}],"errors":[]}]}}\n' "$id" "$PWD" "$CODEX_HOME";;
    *'"method":"turn/start"'*)
      printf '{"id":%s,"result":{"turn":{"id":"receipt-turn"}}}\n' "$id"
      printf '%s\n' '{"method":"turn/completed","params":{"threadId":"receipt-thread","turn":{"id":"receipt-turn","status":"completed"}}}'
      exit 0;;
  esac
done`))
	var mu sync.Mutex
	var receipts []ContextReceipt
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/context-receipt") {
			var body struct{ Receipt ContextReceipt }
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode receipt: %v", err)
			}
			mu.Lock()
			receipts = append(receipts, body.Receipt)
			mu.Unlock()
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := &Daemon{
		client: NewClient(srv.URL), logger: logger,
		workspaces: make(map[string]*workspaceState), activeEnvRoots: make(map[string]int),
		activeStores: make(map[string]int),
		runtimeIndex: map[string]Runtime{"test-runtime": {ID: "test-runtime", Provider: "codex"}},
		cfg: Config{
			WorkspacesRoot: t.TempDir(), AgentTimeout: 5 * time.Second, ServerBaseURL: srv.URL,
			Agents: map[string]AgentEntry{"codex": {Path: fake}},
		},
	}
	task := Task{
		ID: "receipt-task", WorkspaceID: "test-workspace", RuntimeID: "test-runtime",
		AgentID: "test-agent", AuthToken: "mat_receipt_fixture", ChatSessionID: "test-chat",
		ChatMessage: "Review the change.",
		Agent: &AgentData{ID: "test-agent", Name: "test", Skills: []SkillData{
			{ID: "review-skill", Name: "Review Code", Content: "Review carefully."},
		}},
	}
	result, err := d.runTask(t.Context(), task, "codex", 0, logger)
	if err != nil || result.Status != "completed" {
		t.Fatalf("run=%+v err=%v", result, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(receipts) != 2 {
		t.Fatalf("receipts = %d, want initial and discovery receipts", len(receipts))
	}
	initial := receiptSource(t, receipts[0], ReceiptKindSkill, "review-code")
	final := receiptSource(t, receipts[1], ReceiptKindSkill, "review-code")
	if initial.Discovery != "" || final.Discovery != "discovered" || final.Load != ReceiptLoadUnverified {
		t.Fatalf("initial=%+v final=%+v", initial, final)
	}
}

func TestContextReceiptReportsPreserveFreshAttemptOrder(t *testing.T) {
	firstStarted, releaseFirst := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseFirst) }) }
	var mu sync.Mutex
	var persisted []ContextReceipt
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Receipt ContextReceipt }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode receipt: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var discovery string
		for _, source := range body.Receipt.Sources {
			if source.Kind == ReceiptKindSkill {
				discovery = source.Discovery
			}
		}
		if !body.Receipt.FreshRetry && discovery == "" {
			close(firstStarted)
			<-releaseFirst
		}
		mu.Lock()
		persisted = append(persisted, body.Receipt)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer func() { release(); srv.Close() }()
	d := &Daemon{client: NewClient(srv.URL)}
	var wg sync.WaitGroup
	start := d.newContextReceiptReporter(t.Context(), "receipt-task", slog.New(slog.NewTextHandler(io.Discard, nil)), &wg)
	home := t.TempDir()
	in := contextReceiptInput{
		Provider: "codex", CodexHome: home, ResumedSession: true,
		Skills: []execenv.SkillReceipt{{Name: "review", Available: true}},
	}
	observe := start(in)
	select {
	case <-firstStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("initial receipt did not reach the server")
	}
	paths := map[string]string{filepath.Join(home, "skills", "review", "SKILL.md"): "review"}
	observe(paths)
	in.ResumedSession, in.FreshRetry, in.CodexSkillPaths = false, true, paths
	retryObserve := start(in)
	retryObserve(map[string]string{})
	release()
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if len(persisted) != 4 {
		t.Fatalf("persisted %d receipts, want initial/discovery for each attempt", len(persisted))
	}
	for i, want := range []string{"", "discovered", "", "not_discovered"} {
		receipt := persisted[i]
		if got := receiptSource(t, receipt, ReceiptKindSkill, "review"); got.Discovery != want || got.Load != ReceiptLoadUnverified {
			t.Errorf("receipt %d: %+v, want discovery=%q", i, got, want)
		}
		if receipt.FreshRetry != (i >= 2) || receipt.ResumedSession != (i < 2) {
			t.Errorf("receipt %d lost attempt identity: %+v", i, receipt)
		}
	}
}
