//go:build linux || darwin

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon"
	"github.com/multica-ai/multica/server/internal/filelock"
	"github.com/multica-ai/multica/server/pkg/agent"
)

const (
	stopAgentsDaemonEnv  = "MULTICA_TEST_STOP_AGENTS_DAEMON"
	stopAgentsServerEnv  = "MULTICA_TEST_STOP_AGENTS_SERVER"
	stopAgentsHomeEnv    = "MULTICA_TEST_STOP_AGENTS_HOME"
	stopAgentsProfile    = "stop-agents-test"
	stopAgentsDaemonID   = "daemon-1"
	stopAgentsAgentReady = "agent.pid"
)

// TestDaemonStopAgentsProcess is a real daemon with one working Agent, which
// the test below force stops. It prints the Agent's process group once the
// daemon has recorded it.
func TestDaemonStopAgentsProcess(t *testing.T) {
	dir := os.Getenv(stopAgentsDaemonEnv)
	if dir == "" {
		t.Skip("subprocess helper")
	}
	// TestMain gives every test process a home of its own; share the parent's.
	redirectTestHome(t, os.Getenv(stopAgentsHomeEnv))
	lock, acquired, err := filelock.Try(filepath.Join(daemonDirForProfile(stopAgentsProfile), "daemon.lock"))
	if err != nil || !acquired {
		t.Fatalf("acquire profile lock: %v", err)
	}
	defer lock.Close()
	workspacesRoot, err := resolveWorkspacesRootForProfile(stopAgentsProfile, "")
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	d := daemon.New(daemon.Config{
		ServerBaseURL:      os.Getenv(stopAgentsServerEnv),
		DaemonID:           stopAgentsDaemonID,
		Profile:            stopAgentsProfile,
		WorkspacesRoot:     workspacesRoot,
		Agents:             map[string]daemon.AgentEntry{"claude": {Path: filepath.Join(dir, "claude")}},
		PollInterval:       time.Hour,
		HeartbeatInterval:  time.Hour,
		MaxConcurrentTasks: 1,
	}, logger)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = d.RunWithHealthListener(context.Background(), ln) }()
	for !stopAgentsDaemonReady(ln.Addr().String()) {
		time.Sleep(10 * time.Millisecond)
	}
	backend, err := agent.New("claude", agent.Config{ExecutablePath: filepath.Join(dir, "claude"), Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := backend.Execute(context.Background(), "work", agent.ExecOptions{Cwd: dir}); err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(dir, stopAgentsAgentReady)
	for {
		if body, err := os.ReadFile(ready); err == nil {
			fmt.Println(strings.TrimSpace(string(body)))
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {}
}

func stopAgentsDaemonReady(addr string) bool {
	resp, err := http.Get("http://" + addr + "/health")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var health daemon.HealthResponse
	return json.NewDecoder(resp.Body).Decode(&health) == nil && health.Status == "running"
}

func TestDaemonStopForceStopsAgentsTheDaemonLeft(t *testing.T) {
	clearDaemonTaskEnv(t)
	home := mkProfiles(t, stopAgentsProfile)
	if err := os.WriteFile(filepath.Join(home, ".multica", "profiles", stopAgentsProfile, "config.json"), []byte(`{"token":"mul_test"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MULTICA_WORKSPACES_ROOT", "")
	dir := filepath.Join(t.TempDir(), "agent files")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/me":
			_, _ = w.Write([]byte(`{"id":"stop-agents-account"}`))
		case "/api/daemon/workspaces":
			_, _ = w.Write([]byte(`[{"id":"ws-1","name":"stop"}]`))
		case "/api/daemon/register":
			_ = json.NewEncoder(w).Encode(daemon.RegisterResponse{
				Runtimes: []daemon.Runtime{{ID: "rt-1", Name: "Claude", Provider: "claude", Status: "online"}},
			})
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer api.Close()
	script := fmt.Sprintf(`#!/bin/sh
if [ "$1" = --version ]; then echo "2.1.100 (Claude Code)"; exit 0; fi
sleep 600 &
echo $$ > %[1]s.tmp && mv %[1]s.tmp %[1]s
wait
`, shellQuoteArg(filepath.Join(dir, stopAgentsAgentReady)))
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	child := exec.Command(os.Args[0], "-test.run=^TestDaemonStopAgentsProcess$")
	child.Env = append(os.Environ(), stopAgentsDaemonEnv+"="+dir, stopAgentsServerEnv+"="+api.URL, stopAgentsHomeEnv+"="+home)
	child.Stderr = os.Stderr
	stdout, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("daemon did not start its Agent: %v", err)
	}
	pgid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || pgid <= 1 {
		t.Fatalf("Agent process group: %q, %v", line, err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-pgid, syscall.SIGKILL) })
	workspacesRoot, err := resolveWorkspacesRootForProfile(stopAgentsProfile, "")
	if err != nil {
		t.Fatal(err)
	}
	records := func() []string {
		files, err := filepath.Glob(filepath.Join(workspacesRoot, ".running-agents", "v1", "*", "*"))
		if err != nil {
			t.Fatal(err)
		}
		return files
	}
	if len(records()) != 1 {
		t.Fatalf("records = %v, want the Agent's own", records())
	}

	health := map[string]any{
		"status": "running", "profile": stopAgentsProfile, "pid": float64(child.Process.Pid),
		"server_url": api.URL, "daemon_id": stopAgentsDaemonID,
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/shutdown" {
			http.Error(w, "shutdown unavailable", http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(health)
	}))
	defer server.Close()
	port := server.Listener.Addr().(*net.TCPAddr).Port

	// The killed daemon stays an unreaped zombie of this test process while
	// the stop runs, as a daemon whose parent is slow to reap it would.
	if err := stopDaemonAndWait(stopAgentsProfile, port, health, 0, 5*time.Second); err != nil {
		t.Fatalf("forced stop did not stop the Agent the daemon left: %v", err)
	}
	if syscall.Kill(-pgid, 0) == nil {
		t.Fatalf("Agent process group %d is still running", pgid)
	}
	if left := records(); len(left) != 0 {
		t.Fatalf("records left after the Agent was stopped: %v", left)
	}
	// A repeated stop finds the confirmed cleanup.
	if err := stopDaemonAndWait(stopAgentsProfile, 0, nil, 0, 0); err != nil {
		t.Fatalf("repeated stop: %v", err)
	}
}
