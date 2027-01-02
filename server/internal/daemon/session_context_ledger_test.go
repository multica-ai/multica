package daemon

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/connectedapps"
	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/internal/runtimeapps"
	"github.com/multica-ai/multica/server/pkg/agent"
)

// requireContextCleared checks that a resumed turn announces each section that
// no longer applies, without the values of the earlier turns.
func requireContextCleared(t *testing.T, prompt string, stale ...string) {
	t.Helper()
	for _, section := range []string{"## On Behalf Of", "## Managed Git Identity", "## Connected Apps"} {
		if !strings.Contains(prompt, section) {
			t.Errorf("prompt does not clear %q:\n%s", section, prompt)
		}
	}
	for _, value := range stale {
		if strings.Contains(prompt, value) {
			t.Errorf("cleared prompt still has %q:\n%s", value, prompt)
		}
	}
}

func TestSessionContextDeduplication_UnchangedResumedTurnEmitsZeroBytes(t *testing.T) {
	t.Parallel()

	fiveApps := []ConnectedAppData{
		{Provider: "multica", ServerName: "multica_apps", ToolkitSlug: "discord", ToolkitName: "Discord", AccountScope: "personal", Level: "write", AccountStatus: "connected"},
		{Provider: "multica", ServerName: "multica_apps", ToolkitSlug: "elevenlabs", ToolkitName: "Elevenlabs", AccountScope: "team", Level: "write", AccountStatus: "connected"},
		{Provider: connectedapps.CLIProvider, ServerName: "lark-cli", ToolkitSlug: "feishu", ToolkitName: "Feishu / Lark", AccountScope: "personal", Level: "write", AccountStatus: "connected"},
		{Provider: connectedapps.RemoteProvider, ServerName: "mobbin", ToolkitSlug: "mobbin", ToolkitName: "Mobbin", AccountScope: "team", Level: "write", AccountStatus: "connected"},
		{Provider: "multica", ServerName: "multica_apps", ToolkitSlug: "youtube", ToolkitName: "Youtube", AccountScope: "personal", Level: "write", AccountStatus: "connected"},
	}

	turn1 := Task{
		IssueID:              "issue-1",
		IssueIdentifier:      "ISS-101",
		InitiatorName:        "Alex Chen",
		InitiatorEmail:       "alex@example.com",
		InitiatorGitHubLogin: "alexchen",
		AgentGitIdentityMode: "bot",
		Agent:                &AgentData{Name: "BuilderBot"},
		ConnectedApps:        fiveApps,
	}

	// Turn 1 (fresh): emits compact baseline for all 3 blocks.
	p1 := BuildPrompt(turn1, "claude")
	for _, want := range []string{"## On Behalf Of", "## Managed Git Identity", "## Connected Apps", "CLI `multica app feishu`"} {
		if !strings.Contains(p1, want) {
			t.Fatalf("turn 1 prompt missing %q\n---\n%s", want, p1)
		}
	}
	appsBlock := execenv.BuildConnectedAppsBlock(fiveApps)
	if len(appsBlock) > 400 {
		t.Fatalf("compact 5-app Turn-1 Connected Apps block should stay <= 400 bytes, got %d:\n%s", len(appsBlock), appsBlock)
	}

	// Turn 2 (resumed, identical context): emits ZERO bytes for all 3 blocks.
	snap1 := buildSessionContextSnapshot(turn1)
	turn2 := turn1
	turn2.PriorSessionID = "sess-1"
	turn2.TriggerCommentID = "c-2"
	turn2.TriggerCommentContent = "continue"
	p2 := BuildPrompt(turn2, "claude", WithPriorContextSnapshot(&snap1))
	for _, omitted := range []string{"## On Behalf Of", "## Managed Git Identity", "## Connected Apps"} {
		if strings.Contains(p2, omitted) {
			t.Errorf("unchanged resumed turn must omit %q:\n---\n%s", omitted, p2)
		}
	}

	// Turn 3 (resumed, different user + Feishu not_connected): emits updated On Behalf Of,
	// updated Managed Git Identity, and a concise 1-line Connected Apps delta.
	turn3 := turn2
	turn3.InitiatorName = "Alice"
	turn3.InitiatorEmail = "alice@example.com"
	turn3.InitiatorGitHubLogin = "alice"
	turn3.ConnectedApps = append([]ConnectedAppData(nil), fiveApps...)
	turn3.ConnectedApps[2].AccountStatus = "not_connected"
	p3 := BuildPrompt(turn3, "claude", WithPriorContextSnapshot(&snap1))
	for _, want := range []string{
		"## On Behalf Of",
		"**Alice** (alice@example.com)",
		"## Managed Git Identity",
		"Requested by: alice",
		"## Connected Apps",
		"Updated: Feishu / Lark (`feishu`, personal, write, not connected",
	} {
		if !strings.Contains(p3, want) {
			t.Errorf("changed resumed turn missing %q:\n---\n%s", want, p3)
		}
	}
	if strings.Contains(p3, "Discord") || strings.Contains(p3, "Mobbin") {
		t.Errorf("delta must not repeat unchanged apps:\n---\n%s", p3)
	}

	// Turn 4 (resume unavailable / fresh retry): ignores prior snapshot and
	// re-emits full Turn-1 baseline.
	turn4 := turn2
	turn4.PriorSessionResumeUnavailable = true
	p4 := BuildPrompt(turn4, "claude", WithPriorContextSnapshot(&snap1))
	for _, want := range []string{"## On Behalf Of", "## Managed Git Identity", "## Connected Apps", "Discord (`discord`"} {
		if !strings.Contains(p4, want) {
			t.Errorf("resume-fallback turn must re-emit full baseline %q:\n---\n%s", want, p4)
		}
	}

	// Turn 5 (human -> unattended & bot -> off): emits explicit cleared notices.
	turn5 := turn2
	turn5.InitiatorName = ""
	turn5.InitiatorEmail = ""
	turn5.AgentGitIdentityMode = ""
	turn5.ConnectedApps = nil
	p5 := BuildPrompt(turn5, "claude", WithPriorContextSnapshot(&snap1))
	requireContextCleared(t, p5, "Alex Chen", "alexchen", "feishu", "Discord")

	// Turn 6 (Feishu stays connected, incremental scope/domain grant updates PolicyDigest & CLIDomains):
	// snapshot must detect the change and emit a concise permission-updated delta.
	turn6 := turn2
	turn6.ConnectedApps = append([]ConnectedAppData(nil), fiveApps...)
	turn6.ConnectedApps[2].PolicyDigest = "feishu-v2-scopes"
	turn6.ConnectedApps[2].CLIDomains = []string{"im", "docs", "calendar"}
	p6 := BuildPrompt(turn6, "claude", WithPriorContextSnapshot(&snap1))
	if !strings.Contains(p6, "Updated: Feishu / Lark (`feishu`, personal, write, CLI `multica app feishu`, permissions updated: calendar, docs, im)") {
		t.Errorf("incremental Feishu scope grant must emit permissions-updated delta:\n---\n%s", p6)
	}
	if strings.Contains(p6, "## On Behalf Of") || strings.Contains(p6, "Discord") {
		t.Errorf("Feishu scope delta must not repeat unchanged identity or other apps:\n---\n%s", p6)
	}
}

func TestSessionContextLedger_EndToEndDaemonRunTask(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	home := t.TempDir()
	redirectTestHome(t, home)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	// Persistent fake Claude that saves each turn's stdin JSON line to disk so
	// we can inspect the exact prompts delivered on Turn 1, Turn 2, and Turn 3.
	captureDir := t.TempDir()
	fakeClaude := filepath.Join(t.TempDir(), "claude")
	writeTestExecutable(t, fakeClaude, []byte(`#!/bin/sh
turn=0
while IFS= read -r line; do
  [ -z "$line" ] && continue
  turn=$((turn + 1))
  printf '%s\n' "$line" > "`+captureDir+`/turn-${turn}.json"
  printf '%s\n' '{"type":"result","subtype":"success","session_id":"ctx-sess-1","result":"ok"}'
done
`))

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	pool := agent.NewWarmSessionPool(agent.WarmSessionPoolConfig{IdleTTL: time.Minute, MaxIdle: 4, Logger: logger})
	defer pool.Close()

	workspacesRoot := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(workspacesRoot); err == nil {
		workspacesRoot = resolved
	}

	d := &Daemon{
		client:          NewClient(srv.URL),
		logger:          logger,
		warmPool:        pool,
		sessionMCPProxy: newDaemonSessionMCPProxy(true, logger),
		workspaces:      make(map[string]*workspaceState),
		activeEnvRoots:  make(map[string]int),
		cfg: Config{
			WorkspacesRoot: workspacesRoot,
			AgentTimeout:   10 * time.Second,
			ServerBaseURL:  srv.URL,
			Agents:         map[string]AgentEntry{"claude": {Path: fakeClaude}},
		},
	}
	defer d.closeSessionMCPProxy()

	apps := []runtimeapps.ConnectedApp{
		{Provider: "multica", ServerName: "multica_apps", ToolkitSlug: "discord", ToolkitName: "Discord", AccountScope: "personal", Level: "write", AccountStatus: "connected"},
		{Provider: connectedapps.CLIProvider, ServerName: "lark-cli", ToolkitSlug: "feishu", ToolkitName: "Feishu / Lark", AccountScope: "personal", Level: "write", AccountStatus: "not_connected"},
	}

	makeTask := func(taskID, initiator, email, priorSession, priorWorkDir string, curApps []runtimeapps.ConnectedApp) Task {
		return Task{
			ID:                   taskID,
			AuthToken:            "mat_" + taskID,
			WorkspaceID:          "ws-ctx",
			RuntimeID:            "rt-ctx",
			IssueID:              "issue-ctx-1",
			IssueIdentifier:      "ISS-101",
			AgentID:              "agent-ctx-1",
			PriorSessionID:       priorSession,
			PriorWorkDir:         priorWorkDir,
			InitiatorName:        initiator,
			InitiatorEmail:       email,
			AgentGitIdentityMode: "bot",
			ConnectedApps:        curApps,
			Agent:                &AgentData{ID: "agent-ctx-1", Name: "BuilderBot"},
		}
	}

	// Turn 1: fresh -> receives baseline.
	res1, err := d.runTask(t.Context(), makeTask("t1", "Alex Chen", "alex@example.com", "", "", apps), "claude", 0, logger)
	if err != nil || res1.Status != "completed" {
		t.Fatalf("turn 1 failed: %q %v", res1.Status, err)
	}

	// Turn 2: resumed, unchanged -> omits On Behalf Of, Managed Git Identity, Connected Apps.
	res2, err := d.runTask(t.Context(), makeTask("t2", "Alex Chen", "alex@example.com", res1.SessionID, res1.WorkDir, apps), "claude", 0, logger)
	if err != nil || res2.Status != "completed" {
		t.Fatalf("turn 2 failed: %q %v", res2.Status, err)
	}

	// Turn 3: resumed, Feishu becomes connected -> emits only Feishu delta, still omits On Behalf Of & Git Identity.
	apps3 := append([]runtimeapps.ConnectedApp(nil), apps...)
	apps3[1].AccountStatus = "connected"
	res3, err := d.runTask(t.Context(), makeTask("t3", "Alex Chen", "alex@example.com", res2.SessionID, res2.WorkDir, apps3), "claude", 0, logger)
	if err != nil || res3.Status != "completed" {
		t.Fatalf("turn 3 failed: %q %v", res3.Status, err)
	}

	readPrompt := func(turn int) string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(captureDir, "turn-"+string(rune('0'+turn))+".json"))
		if err != nil {
			t.Fatalf("read turn %d input: %v", turn, err)
		}
		var frame struct {
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if err := json.Unmarshal(raw, &frame); err != nil {
			t.Fatalf("decode turn %d json: %v", turn, err)
		}
		var asString string
		if err := json.Unmarshal(frame.Message.Content, &asString); err == nil {
			return asString
		}
		var blocks []struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(frame.Message.Content, &blocks); err != nil {
			t.Fatalf("decode turn %d content blocks: %v", turn, err)
		}
		var out strings.Builder
		for _, blk := range blocks {
			out.WriteString(blk.Text)
		}
		return out.String()
	}

	p1 := readPrompt(1)
	for _, want := range []string{"## On Behalf Of", "## Managed Git Identity", "## Connected Apps", "Discord (`discord`"} {
		if !strings.Contains(p1, want) {
			t.Fatalf("turn 1 missing %q:\n%s", want, p1)
		}
	}

	p2 := readPrompt(2)
	for _, banned := range []string{"## On Behalf Of", "## Managed Git Identity", "## Connected Apps"} {
		if strings.Contains(p2, banned) {
			t.Fatalf("turn 2 (unchanged resume) must omit %q:\n%s", banned, p2)
		}
	}

	p3 := readPrompt(3)
	if strings.Contains(p3, "## On Behalf Of") || strings.Contains(p3, "## Managed Git Identity") {
		t.Fatalf("turn 3 (only apps changed) must still omit unchanged identity blocks:\n%s", p3)
	}
	if !strings.Contains(p3, "Updated: Feishu / Lark (`feishu`, personal, write, CLI `multica app feishu`)") {
		t.Fatalf("turn 3 missing concise Feishu connected delta:\n%s", p3)
	}
	if strings.Contains(p3, "Discord") {
		t.Fatalf("turn 3 delta must not repeat unchanged Discord:\n%s", p3)
	}
}

// Regression for A(ok) -> B(fail) -> A(ok): when User B's turn receives a
// handoff/delta prompt and then fails, the prior ledger entry for User A MUST
// be invalidated so Turn 3 (User A resuming) re-emits A's full identity and
// connected-apps baseline rather than emitting 0 bytes on top of User B's
// failed turn.
func TestSessionContextLedger_FailedSwitchInvalidatesPriorSnapshot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	home := t.TempDir()
	redirectTestHome(t, home)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	captureDir := t.TempDir()
	fakeClaude := filepath.Join(t.TempDir(), "claude")
	writeTestExecutable(t, fakeClaude, []byte(`#!/bin/sh
seq_file="`+captureDir+`/seq.txt"
n=0
if [ -f "$seq_file" ]; then n=$(cat "$seq_file"); fi
while IFS= read -r line; do
  [ -z "$line" ] && continue
  n=$((n + 1))
  echo "$n" > "$seq_file"
  printf '%s\n' "$line" > "`+captureDir+`/turn-${n}.json"
  if [ "$n" -eq 2 ]; then
    printf '%s\n' '{"type":"result","subtype":"error_during_execution","is_error":true,"session_id":"switch-sess-1","result":"boom"}'
    exit 1
  fi
  printf '%s\n' '{"type":"result","subtype":"success","session_id":"switch-sess-1","result":"ok"}'
done
`))

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	pool := agent.NewWarmSessionPool(agent.WarmSessionPoolConfig{IdleTTL: time.Minute, MaxIdle: 4, Logger: logger})
	defer pool.Close()

	workspacesRoot := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(workspacesRoot); err == nil {
		workspacesRoot = resolved
	}
	d := &Daemon{
		client:          NewClient(srv.URL),
		logger:          logger,
		warmPool:        pool,
		sessionMCPProxy: newDaemonSessionMCPProxy(true, logger),
		workspaces:      make(map[string]*workspaceState),
		activeEnvRoots:  make(map[string]int),
		cfg: Config{
			WorkspacesRoot: workspacesRoot,
			AgentTimeout:   10 * time.Second,
			ServerBaseURL:  srv.URL,
			Agents:         map[string]AgentEntry{"claude": {Path: fakeClaude}},
		},
	}
	defer d.closeSessionMCPProxy()

	appsA := []runtimeapps.ConnectedApp{
		{Provider: connectedapps.CLIProvider, ServerName: "lark-cli", ToolkitSlug: "feishu", ToolkitName: "Feishu / Lark", AccountScope: "personal", Level: "write", AccountStatus: "connected"},
	}
	appsB := []runtimeapps.ConnectedApp{
		{Provider: connectedapps.CLIProvider, ServerName: "lark-cli", ToolkitSlug: "feishu", ToolkitName: "Feishu / Lark", AccountScope: "personal", Level: "write", AccountStatus: "not_connected"},
	}
	makeTask := func(taskID, name, email, login, priorSession, priorWorkDir string, apps []runtimeapps.ConnectedApp) Task {
		return Task{
			ID:                   taskID,
			AuthToken:            "mat_" + taskID,
			WorkspaceID:          "ws-sw",
			RuntimeID:            "rt-sw",
			IssueID:              "issue-sw-1",
			IssueIdentifier:      "ISS-202",
			AgentID:              "agent-sw-1",
			PriorSessionID:       priorSession,
			PriorWorkDir:         priorWorkDir,
			InitiatorName:        name,
			InitiatorEmail:       email,
			InitiatorGitHubLogin: login,
			AgentGitIdentityMode: "bot",
			ConnectedApps:        apps,
			Agent:                &AgentData{ID: "agent-sw-1", Name: "SwitchBot"},
		}
	}

	// Turn 1: User A succeeds -> ledger records User A.
	res1, err := d.runTask(t.Context(), makeTask("sw-1", "Alice", "alice@example.com", "alice", "", "", appsA), "claude", 0, logger)
	if err != nil || res1.Status != "completed" {
		t.Fatalf("turn 1 failed: %q %v", res1.Status, err)
	}

	// Turn 2: User B resumes, receives handoff notice, then FAILS -> ledger MUST invalidate.
	res2, _ := d.runTask(t.Context(), makeTask("sw-2", "Bob", "bob@example.com", "bob", res1.SessionID, res1.WorkDir, appsB), "claude", 0, logger)
	if res2.Status == "completed" {
		t.Fatalf("expected turn 2 to fail, got completed")
	}

	// Turn 3: User A resumes -> MUST re-emit User A's identity, Git identity, and Connected Apps!
	res3, err := d.runTask(t.Context(), makeTask("sw-3", "Alice", "alice@example.com", "alice", res1.SessionID, res1.WorkDir, appsA), "claude", 0, logger)
	if err != nil || res3.Status != "completed" {
		t.Fatalf("turn 3 failed: %q %v", res3.Status, err)
	}

	raw3, err := os.ReadFile(filepath.Join(captureDir, "turn-3.json"))
	if err != nil {
		t.Fatalf("read turn-3.json: %v", err)
	}
	p3 := string(raw3)
	for _, want := range []string{"## On Behalf Of", "**Alice**", "## Managed Git Identity", "Requested by: alice", "## Connected Apps", "CLI `multica app feishu`"} {
		if !strings.Contains(p3, want) {
			t.Fatalf("turn 3 after failed user switch must re-emit %q:\n%s", want, p3)
		}
	}
}

// Regression for Must-fix #4: A(ok) -> B(fail, invalidating ledger) ->
// resumed same session with NO initiator, default Git identity, and NO apps.
// Because prior session history still holds old identity/app directives while
// the ledger snapshot is unknown, Turn 3 MUST explicitly emit all three clear
// notices so stale directives are wiped.
func TestSessionContextLedger_FailedSwitchThenClearedToEmptyEmitsAllThreeClearNotices(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	home := t.TempDir()
	redirectTestHome(t, home)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	captureDir := t.TempDir()
	fakeClaude := filepath.Join(t.TempDir(), "claude")
	writeTestExecutable(t, fakeClaude, []byte(`#!/bin/sh
seq_file="`+captureDir+`/seq.txt"
n=0
if [ -f "$seq_file" ]; then n=$(cat "$seq_file"); fi
while IFS= read -r line; do
  [ -z "$line" ] && continue
  n=$((n + 1))
  echo "$n" > "$seq_file"
  printf '%s\n' "$line" > "`+captureDir+`/turn-${n}.json"
  if [ "$n" -eq 2 ]; then
    printf '%s\n' '{"type":"result","subtype":"error_during_execution","is_error":true,"session_id":"clr-sess-1","result":"boom"}'
    exit 1
  fi
  printf '%s\n' '{"type":"result","subtype":"success","session_id":"clr-sess-1","result":"ok"}'
done
`))

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	pool := agent.NewWarmSessionPool(agent.WarmSessionPoolConfig{IdleTTL: time.Minute, MaxIdle: 4, Logger: logger})
	defer pool.Close()

	workspacesRoot := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(workspacesRoot); err == nil {
		workspacesRoot = resolved
	}
	d := &Daemon{
		client:          NewClient(srv.URL),
		logger:          logger,
		warmPool:        pool,
		sessionMCPProxy: newDaemonSessionMCPProxy(true, logger),
		workspaces:      make(map[string]*workspaceState),
		activeEnvRoots:  make(map[string]int),
		cfg: Config{
			WorkspacesRoot: workspacesRoot,
			AgentTimeout:   10 * time.Second,
			ServerBaseURL:  srv.URL,
			Agents:         map[string]AgentEntry{"claude": {Path: fakeClaude}},
		},
	}
	defer d.closeSessionMCPProxy()

	appsA := []runtimeapps.ConnectedApp{
		{Provider: connectedapps.CLIProvider, ServerName: "lark-cli", ToolkitSlug: "feishu", ToolkitName: "Feishu / Lark", AccountScope: "personal", Level: "write", AccountStatus: "connected"},
	}
	appsB := []runtimeapps.ConnectedApp{
		{Provider: connectedapps.CLIProvider, ServerName: "lark-cli", ToolkitSlug: "feishu", ToolkitName: "Feishu / Lark", AccountScope: "personal", Level: "write", AccountStatus: "not_connected"},
	}
	makeTask := func(taskID, name, email, login, gitMode, priorSession, priorWorkDir string, apps []runtimeapps.ConnectedApp) Task {
		return Task{
			ID:                   taskID,
			AuthToken:            "mat_" + taskID,
			WorkspaceID:          "ws-clr",
			RuntimeID:            "rt-clr",
			IssueID:              "issue-clr-1",
			IssueIdentifier:      "ISS-505",
			AgentID:              "agent-clr-1",
			PriorSessionID:       priorSession,
			PriorWorkDir:         priorWorkDir,
			InitiatorName:        name,
			InitiatorEmail:       email,
			InitiatorGitHubLogin: login,
			AgentGitIdentityMode: gitMode,
			ConnectedApps:        apps,
			Agent:                &AgentData{ID: "agent-clr-1", Name: "ClearBot"},
		}
	}

	// Turn 1: User A succeeds with Managed Bot Git + Feishu.
	res1, err := d.runTask(t.Context(), makeTask("clr-1", "Alice", "alice@example.com", "alice", "bot", "", "", appsA), "claude", 0, logger)
	if err != nil || res1.Status != "completed" {
		t.Fatalf("turn 1 failed: %q %v", res1.Status, err)
	}
	// Turn 2: User B resumes, receives handoff notice, and FAILS -> ledger invalidated.
	res2, _ := d.runTask(t.Context(), makeTask("clr-2", "Bob", "bob@example.com", "bob", "bot", res1.SessionID, res1.WorkDir, appsB), "claude", 0, logger)
	if res2.Status == "completed" {
		t.Fatalf("expected turn 2 to fail, got completed")
	}
	// Turn 3: Resumes same session with NO initiator, default Git, NO apps ->
	// MUST explicitly clear all three blocks!
	res3, err := d.runTask(t.Context(), makeTask("clr-3", "", "", "", "", res1.SessionID, res1.WorkDir, nil), "claude", 0, logger)
	if err != nil || res3.Status != "completed" {
		t.Fatalf("turn 3 failed: %q %v", res3.Status, err)
	}

	raw3, err := os.ReadFile(filepath.Join(captureDir, "turn-3.json"))
	if err != nil {
		t.Fatalf("read turn-3.json: %v", err)
	}
	requireContextCleared(t, string(raw3), "Alice", "Bob", "alice", "bob", "feishu")
}

// Regression for context compaction invalidation (Claude compact_boundary):
// when Turn 2 compacts context, Turn 3 MUST re-emit all 3 baseline blocks.
func TestSessionContextLedger_ClaudeCompactionInvalidatesSnapshot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	home := t.TempDir()
	redirectTestHome(t, home)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	captureDir := t.TempDir()
	fakeClaude := filepath.Join(t.TempDir(), "claude")
	writeTestExecutable(t, fakeClaude, []byte(`#!/bin/sh
turn=0
while IFS= read -r line; do
  [ -z "$line" ] && continue
  turn=$((turn + 1))
  printf '%s\n' "$line" > "`+captureDir+`/turn-${turn}.json"
  if [ "$turn" -eq 2 ]; then
    printf '%s\n' '{"type":"system","subtype":"compact_boundary","session_id":"cmp-sess-1"}'
  fi
  printf '%s\n' '{"type":"result","subtype":"success","session_id":"cmp-sess-1","result":"ok"}'
done
`))

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	pool := agent.NewWarmSessionPool(agent.WarmSessionPoolConfig{IdleTTL: time.Minute, MaxIdle: 4, Logger: logger})
	defer pool.Close()

	workspacesRoot := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(workspacesRoot); err == nil {
		workspacesRoot = resolved
	}
	d := &Daemon{
		client:          NewClient(srv.URL),
		logger:          logger,
		warmPool:        pool,
		sessionMCPProxy: newDaemonSessionMCPProxy(true, logger),
		workspaces:      make(map[string]*workspaceState),
		activeEnvRoots:  make(map[string]int),
		cfg: Config{
			WorkspacesRoot: workspacesRoot,
			AgentTimeout:   10 * time.Second,
			ServerBaseURL:  srv.URL,
			Agents:         map[string]AgentEntry{"claude": {Path: fakeClaude}},
		},
	}
	defer d.closeSessionMCPProxy()

	apps := []runtimeapps.ConnectedApp{
		{Provider: "multica", ServerName: "multica_apps", ToolkitSlug: "discord", ToolkitName: "Discord", AccountScope: "personal", Level: "write", AccountStatus: "connected"},
	}
	makeTask := func(taskID, priorSession, priorWorkDir string) Task {
		return Task{
			ID:                   taskID,
			AuthToken:            "mat_" + taskID,
			WorkspaceID:          "ws-cmp",
			RuntimeID:            "rt-cmp",
			IssueID:              "issue-cmp-1",
			IssueIdentifier:      "ISS-303",
			AgentID:              "agent-cmp-1",
			PriorSessionID:       priorSession,
			PriorWorkDir:         priorWorkDir,
			InitiatorName:        "Alex Chen",
			InitiatorEmail:       "alex@example.com",
			InitiatorGitHubLogin: "alexchen",
			AgentGitIdentityMode: "bot",
			ConnectedApps:        apps,
			Agent:                &AgentData{ID: "agent-cmp-1", Name: "CompactBot"},
		}
	}

	res1, err := d.runTask(t.Context(), makeTask("cmp-1", "", ""), "claude", 0, logger)
	if err != nil || res1.Status != "completed" {
		t.Fatalf("turn 1 failed: %q %v", res1.Status, err)
	}
	// Turn 2 compacts context -> ledger entry must be invalidated despite status == completed.
	res2, err := d.runTask(t.Context(), makeTask("cmp-2", res1.SessionID, res1.WorkDir), "claude", 0, logger)
	if err != nil || res2.Status != "completed" {
		t.Fatalf("turn 2 failed: %q %v", res2.Status, err)
	}
	// Turn 3 must re-emit all 3 baseline blocks after compaction.
	res3, err := d.runTask(t.Context(), makeTask("cmp-3", res2.SessionID, res2.WorkDir), "claude", 0, logger)
	if err != nil || res3.Status != "completed" {
		t.Fatalf("turn 3 failed: %q %v", res3.Status, err)
	}

	raw3, err := os.ReadFile(filepath.Join(captureDir, "turn-3.json"))
	if err != nil {
		t.Fatal(err)
	}
	p3 := string(raw3)
	for _, want := range []string{"## On Behalf Of", "## Managed Git Identity", "## Connected Apps", "Discord (`discord`"} {
		if !strings.Contains(p3, want) {
			t.Fatalf("turn 3 after compact_boundary must re-emit %q:\n%s", want, p3)
		}
	}
}

// End-to-end Codex regression covering BOTH:
//  1. Live thread/resume rejection falling back to thread/start receives
//     ExecOptions.FreshFallbackPrompt with all 3 baseline blocks intact.
//  2. thread/compacted notification invalidates the ledger so the next resumed
//     turn re-emits all 3 baseline blocks.
func TestSessionContextLedger_CodexLiveFallbackAndCompaction(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	home := t.TempDir()
	redirectTestHome(t, home)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	captureDir := t.TempDir()
	// Fake Codex app-server:
	// - thread/start: creates rollout file under $CODEX_HOME/sessions/ and returns thread id.
	// - thread/resume: rejects "thread-1" (forcing live fallback to thread/start -> "thread-2"),
	//   succeeds on "thread-2".
	// - turn/start: records the exact RPC payload to captureDir/turn-N.json; on turn 3
	//   emits a `thread/compacted` notification before completing.
	fakeCodex := filepath.Join(t.TempDir(), "codex")
	writeTestExecutable(t, fakeCodex, []byte(`#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "codex-cli 0.118.0"
  exit 0
fi
seq_file="`+captureDir+`/turn_seq.txt"
thread_seq_file="`+captureDir+`/thread_seq.txt"
cur_thread=""
while IFS= read -r line; do
  [ -z "$line" ] && continue
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"userAgent":"codex-test"}}\n' "$id"
      ;;
    *'"method":"thread/start"'*)
      tn=0
      if [ -f "$thread_seq_file" ]; then tn=$(cat "$thread_seq_file"); fi
      tn=$((tn + 1))
      echo "$tn" > "$thread_seq_file"
      cur_thread="thread-${tn}"
      mkdir -p "$CODEX_HOME/sessions/2026/12/20"
      printf '{}\n' > "$CODEX_HOME/sessions/2026/12/20/rollout-2026-12-20T00-00-00-${cur_thread}.jsonl"
      printf '{"jsonrpc":"2.0","id":%s,"result":{"thread":{"id":"%s"}}}\n' "$id" "$cur_thread"
      ;;
    *'"method":"thread/resume"'*)
      if printf '%s' "$line" | grep -q '"thread-1"'; then
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"thread not found"}}\n' "$id"
      else
        cur_thread="thread-2"
        printf '{"jsonrpc":"2.0","id":%s,"result":{"thread":{"id":"thread-2"}}}\n' "$id"
      fi
      ;;
    *'"method":"turn/start"'*)
      n=0
      if [ -f "$seq_file" ]; then n=$(cat "$seq_file"); fi
      n=$((n + 1))
      echo "$n" > "$seq_file"
      printf '%s\n' "$line" > "`+captureDir+`/turn-${n}.json"
      printf '{"jsonrpc":"2.0","id":%s,"result":{"turn":{"id":"t-%s"}}}\n' "$id" "$n"
      printf '{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"%s","turn":{"id":"t-%s"}}}\n' "$cur_thread" "$n"
      if [ "$n" -eq 3 ]; then
        printf '{"jsonrpc":"2.0","method":"thread/compacted","params":{"threadId":"%s"}}\n' "$cur_thread"
      fi
      printf '{"jsonrpc":"2.0","method":"item/completed","params":{"threadId":"%s","item":{"id":"m-%s","type":"agentMessage","text":"done"}}}\n' "$cur_thread" "$n"
      printf '{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"%s","turn":{"id":"t-%s","status":"completed"}}}\n' "$cur_thread" "$n"
      ;;
    *)
      if [ -n "$id" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
      fi
      ;;
  esac
done
`))

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	workspacesRoot := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(workspacesRoot); err == nil {
		workspacesRoot = resolved
	}
	d := &Daemon{
		client:          NewClient(srv.URL),
		logger:          logger,
		sessionMCPProxy: newDaemonSessionMCPProxy(false, logger),
		workspaces:      make(map[string]*workspaceState),
		activeEnvRoots:  make(map[string]int),
		activeStores:    make(map[string]int),
		agentVersions:   map[string]string{"codex": "0.118.0"},
		cfg: Config{
			WorkspacesRoot: workspacesRoot,
			AgentTimeout:   15 * time.Second,
			ServerBaseURL:  srv.URL,
			Agents:         map[string]AgentEntry{"codex": {Path: fakeCodex}},
		},
	}
	defer d.closeSessionMCPProxy()

	apps := []runtimeapps.ConnectedApp{
		{Provider: "multica", ServerName: "multica_apps", ToolkitSlug: "discord", ToolkitName: "Discord", AccountScope: "personal", Level: "write", AccountStatus: "connected"},
	}
	makeTask := func(taskID, priorSession, priorWorkDir string) Task {
		return Task{
			ID:                   taskID,
			AuthToken:            "mat_" + taskID,
			WorkspaceID:          "ws-cdx",
			RuntimeID:            "rt-cdx",
			IssueID:              "issue-cdx-1",
			IssueIdentifier:      "ISS-404",
			AgentID:              "agent-cdx-1",
			PriorSessionID:       priorSession,
			PriorWorkDir:         priorWorkDir,
			InitiatorName:        "Alex Chen",
			InitiatorEmail:       "alex@example.com",
			InitiatorGitHubLogin: "alexchen",
			AgentGitIdentityMode: "bot",
			ConnectedApps:        apps,
			Agent:                &AgentData{ID: "agent-cdx-1", Name: "CodexBot"},
		}
	}

	// Turn 1: fresh thread-1 -> records ledger.
	res1, err := d.runTask(t.Context(), makeTask("cdx-1", "", ""), "codex", 0, logger)
	if err != nil || res1.Status != "completed" || res1.SessionID != "thread-1" {
		t.Fatalf("turn 1 = (%+v, %v), want completed thread-1", res1, err)
	}

	// Turn 2: attempts thread/resume(thread-1) -> Codex rejects & live-falls back to thread/start(thread-2).
	// FreshFallbackPrompt must restore all 3 baseline blocks on the wire!
	res2, err := d.runTask(t.Context(), makeTask("cdx-2", res1.SessionID, res1.WorkDir), "codex", 0, logger)
	if err != nil || res2.Status != "completed" || res2.SessionID != "thread-2" {
		t.Fatalf("turn 2 = (%+v, %v), want completed thread-2", res2, err)
	}
	raw2, err := os.ReadFile(filepath.Join(captureDir, "turn-2.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"## On Behalf Of", "## Managed Git Identity", "## Connected Apps", "Discord (`discord`"} {
		if !strings.Contains(string(raw2), want) {
			t.Fatalf("Codex live resume->fresh fallback turn 2 missing %q:\n%s", want, raw2)
		}
	}

	// Turn 3: resumes thread-2 cleanly (deduplicated 0 bytes) AND emits thread/compacted.
	res3, err := d.runTask(t.Context(), makeTask("cdx-3", res2.SessionID, res2.WorkDir), "codex", 0, logger)
	if err != nil || res3.Status != "completed" {
		t.Fatalf("turn 3 = (%+v, %v)", res3, err)
	}
	raw3, err := os.ReadFile(filepath.Join(captureDir, "turn-3.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, omitted := range []string{"## On Behalf Of", "## Managed Git Identity", "## Connected Apps"} {
		if strings.Contains(string(raw3), omitted) {
			t.Fatalf("Codex unchanged resumed turn 3 should omit %q:\n%s", omitted, raw3)
		}
	}

	// Turn 4: resumes thread-2 after Turn 3 compacted -> MUST re-emit all 3 baseline blocks!
	res4, err := d.runTask(t.Context(), makeTask("cdx-4", res3.SessionID, res3.WorkDir), "codex", 0, logger)
	if err != nil || res4.Status != "completed" {
		t.Fatalf("turn 4 = (%+v, %v)", res4, err)
	}
	raw4, err := os.ReadFile(filepath.Join(captureDir, "turn-4.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"## On Behalf Of", "## Managed Git Identity", "## Connected Apps", "Discord (`discord`"} {
		if !strings.Contains(string(raw4), want) {
			t.Fatalf("Codex turn 4 after thread/compacted must re-emit %q:\n%s", want, raw4)
		}
	}
}

func BenchmarkPerTurnContextBlocks_FreshVsResumedDedup(b *testing.B) {
	fiveApps := []ConnectedAppData{
		{Provider: "multica", ServerName: "multica_apps", ToolkitSlug: "discord", ToolkitName: "Discord", AccountScope: "personal", Level: "write", AccountStatus: "connected"},
		{Provider: "multica", ServerName: "multica_apps", ToolkitSlug: "elevenlabs", ToolkitName: "Elevenlabs", AccountScope: "team", Level: "write", AccountStatus: "connected"},
		{Provider: connectedapps.CLIProvider, ServerName: "lark-cli", ToolkitSlug: "feishu", ToolkitName: "Feishu / Lark", AccountScope: "personal", Level: "write", AccountStatus: "connected"},
		{Provider: connectedapps.RemoteProvider, ServerName: "mobbin", ToolkitSlug: "mobbin", ToolkitName: "Mobbin", AccountScope: "team", Level: "write", AccountStatus: "connected"},
		{Provider: "multica", ServerName: "multica_apps", ToolkitSlug: "youtube", ToolkitName: "Youtube", AccountScope: "personal", Level: "write", AccountStatus: "connected"},
	}
	freshTask := Task{
		IssueID:              "issue-bench",
		IssueIdentifier:      "ISS-101",
		InitiatorName:        "Alex Chen",
		InitiatorEmail:       "alex@example.com",
		InitiatorGitHubLogin: "alexchen",
		AgentGitIdentityMode: "bot",
		Agent:                &AgentData{Name: "BuilderBot"},
		ConnectedApps:        fiveApps,
	}
	resumedTask := freshTask
	resumedTask.PriorSessionID = "sess-bench"
	snap := buildSessionContextSnapshot(freshTask)

	b.Run("fresh_turn1", func(b *testing.B) {
		var n int
		for i := 0; i < b.N; i++ {
			n = len(perTurnContextBlocks(freshTask, promptOpts{}))
		}
		b.ReportMetric(float64(n), "bytes/turn")
	})

	b.Run("resumed_unchanged", func(b *testing.B) {
		var n int
		opts := promptOpts{priorContext: &snap}
		for i := 0; i < b.N; i++ {
			n = len(perTurnContextBlocks(resumedTask, opts))
		}
		b.ReportMetric(float64(n), "bytes/turn")
	})
}

func BenchmarkLarkStartup_EagerPerTaskSidecarVsLazyZeroCall(b *testing.B) {
	fakeBin := filepath.Join(b.TempDir(), "lark-cli")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		b.Fatal(err)
	}
	apps := []runtimeapps.ConnectedApp{{
		Provider:      connectedapps.CLIProvider,
		ServerName:    "lark-cli",
		ToolkitSlug:   connectedapps.LarkAppSlug,
		ToolkitName:   connectedapps.LarkAppName,
		AccountScope:  connectedapps.ScopePersonal,
		AccountStatus: "connected",
		CLIBrand:      connectedapps.LarkBrandFeishu,
		CLIAppID:      "cli_bench",
		CLIProxyURL:   "https://server.example/api/apps/lark/proxy",
	}}
	installer := offlineStubLarkInstaller(fakeBin)

	b.Run("legacy_eager_per_task_sidecar", func(b *testing.B) {
		tmp := b.TempDir()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			broker, err := startTaskLarkSidecar(b.Context(), "task-bench", apps, "gw-tok", "", nil, nil, larkSidecarOptions{
				TaskTempDir: tmp,
				Installer:   installer,
			})
			if err != nil {
				b.Fatal(err)
			}
			broker.Close()
		}
	})

	b.Run("new_lazy_zero_call_registration", func(b *testing.B) {
		d := &Daemon{}
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			d.registerActiveRepoCheckoutTask("tok", activeRepoCheckoutTask{
				TaskID:           "task-bench",
				TaskCtx:          b.Context(),
				AppsGatewayToken: "gw-tok",
				ConnectedApps:    apps,
			})
			d.clearActiveRepoCheckoutTask("tok")
		}
	})
}
