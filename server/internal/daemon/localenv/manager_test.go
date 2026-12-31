//go:build !windows

package localenv

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// TestHelperProcess is the environment under test: the test binary re-run as
// a server on MULTICA_PORT, or as a command that fails on start.
func TestHelperProcess(t *testing.T) {
	switch os.Getenv("LOCALENV_HELPER") {
	case "serve":
		ln, err := net.Listen("tcp", "127.0.0.1:"+os.Getenv("MULTICA_PORT"))
		if err != nil {
			fmt.Println("listen:", err)
			os.Exit(2)
		}
		fmt.Println("serving", os.Getenv("MULTICA_ENVIRONMENT"))
		http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ok") }))
	case "detach":
		// What `make up` does: start the server in a process group of its
		// own, then stay around for as long as the environment should live.
		server := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
		server.Env = append(os.Environ(), "LOCALENV_HELPER=serve")
		server.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := server.Start(); err != nil {
			fmt.Println("detach:", err)
			os.Exit(2)
		}
		os.WriteFile(os.Getenv("LOCALENV_PID_FILE"), []byte(strconv.Itoa(server.Process.Pid)), 0o600)
		server.Wait()
	case "crash":
		fmt.Println("boom: cannot reach postgres://demo:" + crashSecret + "@db.invalid/app")
		os.Exit(3)
	}
}

const crashSecret = "fake-password-for-tests"

func helperCommand(mode string) string {
	return fmt.Sprintf("LOCALENV_HELPER=%s exec '%s' -test.run='^TestHelperProcess$'", mode, os.Args[0])
}

func newTestManager(t *testing.T) (*Manager, Task) {
	t.Helper()
	root := t.TempDir()
	writeConfig(t, root, fmt.Sprintf(`
[environments.web]
label = "Web app"
start = "%s"

[environments.broken]
start = "%s"
`, helperCommand("serve"), helperCommand("crash")))
	m := NewManager(t.TempDir(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	task := Task{TaskID: "task-1", IssueID: "issue-1", WorkspaceID: "ws-1", RootDir: root}
	t.Cleanup(func() {
		for _, env := range m.Snapshot() {
			if env.State == StateStarting || env.State == StateRunning {
				m.Stop(task, env.Name)
			}
		}
	})
	return m, task
}

func waitReady(t *testing.T, m *Manager, key string) Environment {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return m.WaitReady(ctx, key)
}

// The public host may not resolve on, or route back to, the machine itself, so
// an environment still becomes ready on localhost.
func TestManagerReportsThePublicHost(t *testing.T) {
	m, task := newTestManager(t)
	m.PublicHost = "devbox.invalid"
	env, err := m.Start(task, task.RootDir, "web", os.Getenv("PATH"))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	env = waitReady(t, m, env.Key)
	if env.State != StateRunning || env.URL != fmt.Sprintf("http://devbox.invalid:%d", env.Port) {
		t.Fatalf("environment = %+v, want it running at the public host", env)
	}
	if !slices.Contains(childEnv("", env.Port, "web", m.PublicHost), "MULTICA_HOST=devbox.invalid") {
		t.Fatal("start and stop commands do not see MULTICA_HOST")
	}
}

func TestManagerStartsSupervisesAndStops(t *testing.T) {
	m, task := newTestManager(t)
	env, err := m.Start(task, task.RootDir, "web", os.Getenv("PATH"))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	env = waitReady(t, m, env.Key)
	if env.State != StateRunning || env.Label != "Web app" || env.URL != fmt.Sprintf("http://localhost:%d", env.Port) {
		t.Fatalf("started environment = %+v", env)
	}
	// The repository is named as DiscoverDeclared names it, so the sidebar
	// can match the two.
	if want := filepath.Base(task.RootDir); env.Repo != want {
		t.Fatalf("Repo = %q, want %q", env.Repo, want)
	}
	if env.ExpiresAt == nil || env.ExpiresAt.Sub(env.StartedAt) != DefaultTTL {
		t.Fatalf("ExpiresAt = %v, want start + %s", env.ExpiresAt, DefaultTTL)
	}
	resp, err := http.Get(env.URL)
	if err != nil {
		t.Fatalf("environment is not serving: %v", err)
	}
	resp.Body.Close()

	again, err := m.Start(task, task.RootDir, "web", "")
	if err != nil || again.Key != env.Key {
		t.Fatalf("second Start = %+v, %v; want the running environment back", again, err)
	}

	stopped, err := m.Stop(task, "web")
	if err != nil || stopped.State != StateStopped {
		t.Fatalf("Stop = %+v, %v", stopped, err)
	}
	if groupAlive(env.pgid) {
		t.Fatal("process group still alive after Stop")
	}
	if _, err := m.Stop(task, "web"); err != ErrNotFound {
		t.Fatalf("second Stop = %v, want ErrNotFound", err)
	}
}

func TestManagerReportsACrash(t *testing.T) {
	m, task := newTestManager(t)
	env, err := m.Start(task, task.RootDir, "broken", "")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	env = waitReady(t, m, env.Key)
	if env.State != StateExited || env.Detail != "exit status 3" {
		t.Fatalf("crashed environment = %+v, want exited with only its exit status", env)
	}
	if env.ExpiresAt != nil {
		t.Fatalf("an ended environment has no expiry, got %v", env.ExpiresAt)
	}
	log, err := os.ReadFile(env.LogPath)
	if err != nil || !strings.Contains(string(log), crashSecret) {
		t.Fatalf("local log = %q, %v; want the command's output kept there", log, err)
	}
}

func TestManagerWaitsForAHealthyReadyCheck(t *testing.T) {
	var healthy atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !healthy.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		io.WriteString(w, "ok")
	}))
	defer srv.Close()
	root := t.TempDir()
	writeConfig(t, root, fmt.Sprintf("[environments.web]\nstart = \"exec sleep 60\"\nurl = %q\n", srv.URL))
	m := NewManager(t.TempDir(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	task := Task{TaskID: "task-1", IssueID: "issue-1", WorkspaceID: "ws-1", RootDir: root}
	env, err := m.Start(task, root, "web", os.Getenv("PATH"))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { m.Stop(task, "web") })

	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	got := m.WaitReady(ctx, env.Key)
	cancel()
	if got.State != StateStarting {
		t.Fatalf("state while the ready check answers 503 = %q, want starting", got.State)
	}
	healthy.Store(true)
	if got = waitReady(t, m, env.Key); got.State != StateRunning {
		t.Fatalf("state once the ready check answers 200 = %q, want running", got.State)
	}
}

func TestManagerStopsAnExpiredEnvironment(t *testing.T) {
	m, task := newTestManager(t)
	env, err := m.Start(task, task.RootDir, "web", "")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitReady(t, m, env.Key)
	m.now = func() time.Time { return time.Now().Add(DefaultTTL + time.Minute) }
	m.Tick()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if got := m.List(task)[0]; got.State == StateStopped {
			if got.Detail != "expired" {
				t.Fatalf("expired environment detail = %q", got.Detail)
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("environment past its TTL is still %+v", m.List(task)[0])
}

func TestManagerAdoptsEnvironmentsAfterRestart(t *testing.T) {
	m, task := newTestManager(t)
	env, err := m.Start(task, task.RootDir, "web", "")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitReady(t, m, env.Key)

	restarted := NewManager(m.dir, m.logger)
	if err := restarted.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !restarted.HasActive() {
		t.Fatal("missing adopted environment")
	}
	adopted := restarted.List(task)
	if len(adopted) != 1 || adopted[0].Key != env.Key || adopted[0].State != StateRunning {
		t.Fatalf("adopted = %+v, want the running environment", adopted)
	}
	if got := restarted.Owner(env.pgid); got != env.Key {
		t.Fatalf("restarted manager names %q as the owner of the adopted process, want %q", got, env.Key)
	}
	if _, err := restarted.Stop(task, "web"); err != nil {
		t.Fatalf("Stop after restart: %v", err)
	}
	if restarted.HasActive() {
		t.Fatal("stopped environment still active")
	}
	if groupAlive(env.pgid) {
		t.Fatal("adopted environment still alive after Stop")
	}
}

// A daemon that replaced itself in place is still the parent of the start
// command, so nothing but the new image can collect its exit.
func TestManagerNoticesTheExitOfAnInheritedEnvironment(t *testing.T) {
	m, task := newTestManager(t)
	cmd := shellCommand("exec sleep 600")
	setProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = signalGroup(cmd.Process.Pid, syscall.SIGKILL) })
	previous := &entry{rec: record{
		ID: "inherited", TaskID: task.TaskID, IssueID: task.IssueID, WorkspaceID: task.WorkspaceID,
		Name: "web", RepoRoot: task.RootDir, PID: cmd.Process.Pid, State: StateRunning,
		StartedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour),
	}}
	if err := os.MkdirAll(filepath.Join(m.dir, previous.rec.ID), 0o700); err != nil {
		t.Fatal(err)
	}
	m.persistLocked(previous)
	if err := m.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := m.List(task); len(got) != 1 || got[0].State != StateRunning {
		t.Fatalf("adopted = %+v, want the running environment", got)
	}

	if err := signalGroup(cmd.Process.Pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		m.Tick()
		if m.List(task)[0].State == StateExited {
			return
		}
	}
	t.Fatalf("environment whose process exited is still %+v", m.List(task)[0])
}

func TestManagerScopesEnvironmentsToTheIssue(t *testing.T) {
	m, task := newTestManager(t)
	env, err := m.Start(task, task.RootDir, "web", "")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitReady(t, m, env.Key)

	laterTask := task
	laterTask.TaskID = "task-2"
	if got := m.List(laterTask); len(got) != 1 {
		t.Fatalf("a later task on the same issue sees %d environments, want 1", len(got))
	}
	otherIssue := Task{TaskID: "task-3", IssueID: "issue-2", WorkspaceID: "ws-1", RootDir: task.RootDir}
	if got := m.List(otherIssue); len(got) != 0 {
		t.Fatalf("another issue sees %d environments", len(got))
	}
	if _, err := m.Stop(otherIssue, "web"); err != ErrNotFound {
		t.Fatalf("another issue stopped the environment: %v", err)
	}
}

func TestManagerRefusesDirectoriesOutsideTheTask(t *testing.T) {
	m, task := newTestManager(t)
	outside := t.TempDir()
	writeConfig(t, outside, fmt.Sprintf("[environments.web]\nstart = \"%s\"", helperCommand("serve")))
	if _, err := m.Start(task, outside, "web", ""); err == nil {
		t.Fatal("Start accepted a directory outside the task")
	}
	if _, err := m.Start(task, task.RootDir, "missing", ""); err == nil || !strings.Contains(err.Error(), "declared: broken, web") {
		t.Fatalf("Start of an undeclared environment = %v", err)
	}
	if len(m.Snapshot()) != 0 {
		t.Fatal("refused starts left environments behind")
	}
}

func TestManagerAllocatesDistinctPortBlocks(t *testing.T) {
	m, task := newTestManager(t)
	first, err := m.Start(task, task.RootDir, "web", "")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	other := Task{TaskID: "task-9", IssueID: "issue-9", WorkspaceID: "ws-1", RootDir: task.RootDir}
	second, err := m.Start(other, task.RootDir, "web", "")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { m.Stop(other, "web") })
	if first.Port == second.Port || first.Port%portBlock != 0 || second.Port%portBlock != 0 {
		t.Fatalf("ports = %d and %d, want distinct block starts", first.Port, second.Port)
	}
	if _, err := os.Stat(filepath.Join(m.dir, strings.TrimPrefix(first.Key, "config:"), stateFile)); err != nil {
		t.Fatalf("state was not persisted: %v", err)
	}
}

func TestManagerOwnsAServerDetachedIntoItsOwnProcessGroup(t *testing.T) {
	root := t.TempDir()
	pidFile := filepath.Join(t.TempDir(), "server.pid")
	writeConfig(t, root, fmt.Sprintf(`
[environments.web]
start = "LOCALENV_PID_FILE='%s' %s"
`, pidFile, helperCommand("detach")))
	m := NewManager(t.TempDir(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	task := Task{TaskID: "task-1", IssueID: "issue-1", WorkspaceID: "ws-1", RootDir: root}
	env, err := m.Start(task, root, "web", os.Getenv("PATH"))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if ready := waitReady(t, m, env.Key); ready.State != StateRunning {
		t.Fatalf("environment = %+v, want running", ready)
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("read the detached server's pid: %v", err)
	}
	server, _ := strconv.Atoi(string(data))
	t.Cleanup(func() {
		m.Stop(task, "web")
		syscall.Kill(server, syscall.SIGKILL)
	})

	if processGroup(server) == env.pgid {
		t.Fatal("the server shares the start command's process group; the test proves nothing")
	}
	if got := m.Owner(server); got != env.Key {
		t.Fatalf("Owner(detached server) = %q, want %q", got, env.Key)
	}
	if got := m.Owner(os.Getpid()); got != "" {
		t.Fatalf("Owner(this test) = %q, want none", got)
	}
	if _, err := m.Stop(task, "web"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if got := m.Owner(server); got != "" {
		t.Fatalf("Owner after stop = %q, want none: a stopped environment owns nothing", got)
	}
}

func TestManagerPassesASharedServerToTheEnvironmentStillUsingIt(t *testing.T) {
	for _, first := range []string{"api", "web"} {
		t.Run("stop "+first+" first", func(t *testing.T) {
			root := t.TempDir()
			pidFile := filepath.Join(t.TempDir(), "server.pid")
			// api detaches a server the way `make up` detaches the API that
			// both environments of a checkout use.
			writeConfig(t, root, fmt.Sprintf(`
[environments.api]
start = "LOCALENV_PID_FILE='%s' %s"

[environments.web]
start = "%s"
`, pidFile, helperCommand("detach"), helperCommand("serve")))
			dir := t.TempDir()
			m := NewManager(dir, slog.New(slog.NewTextHandler(io.Discard, nil)))
			task := Task{TaskID: "task-1", IssueID: "issue-1", WorkspaceID: "ws-1", RootDir: root}
			keys := map[string]string{}
			for _, name := range []string{"api", "web"} {
				env, err := m.Start(task, root, name, os.Getenv("PATH"))
				if err != nil {
					t.Fatalf("Start %s: %v", name, err)
				}
				if ready := waitReady(t, m, env.Key); ready.State != StateRunning {
					t.Fatalf("%s = %+v, want running", name, ready)
				}
				keys[name] = env.Key
			}
			data, err := os.ReadFile(pidFile)
			if err != nil {
				t.Fatalf("read the detached server's pid: %v", err)
			}
			server, _ := strconv.Atoi(string(data))
			t.Cleanup(func() {
				m.Stop(task, "api")
				m.Stop(task, "web")
				syscall.Kill(server, syscall.SIGKILL)
			})

			second := map[string]string{"api": "web", "web": "api"}[first]
			if _, err := m.Stop(task, first); err != nil {
				t.Fatalf("Stop %s: %v", first, err)
			}
			if !groupAlive(processGroup(server)) {
				t.Fatal("the shared server stopped with the first environment; the test proves nothing")
			}
			if got := m.Owner(server); got != keys[second] {
				t.Fatalf("Owner(shared server) after stopping %s = %q, want %s, which still runs", first, got, second)
			}

			// The ownership survives a daemon restart.
			restarted := NewManager(dir, m.logger)
			if err := restarted.Load(); err != nil {
				t.Fatalf("Load: %v", err)
			}
			if got := restarted.Owner(server); got != keys[second] {
				t.Fatalf("after a restart Owner(shared server) = %q, want %s", got, keys[second])
			}

			if _, err := m.Stop(task, second); err != nil {
				t.Fatalf("Stop %s: %v", second, err)
			}
			if got := m.Owner(server); got != "" {
				t.Fatalf("Owner after both stopped = %q, want none", got)
			}
		})
	}
}

func TestReserveRemovalWaitsForTheLastEnvironmentInACheckout(t *testing.T) {
	m, task := newTestManager(t)
	writeConfig(t, task.RootDir, "[environments.one]\nstart = \"exec sleep 60\"\nurl = \"\"\nttl = \"1h\"\n"+
		"[environments.two]\nstart = \"exec sleep 60\"\nurl = \"\"\n")
	for _, name := range []string{"one", "two"} {
		if _, err := m.Start(task, task.RootDir, name, os.Getenv("PATH")); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := m.ReserveRemoval(task.RootDir); ok {
		t.Fatal("reserved a checkout two environments run from")
	}
	if _, err := m.Stop(task, "two"); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.ReserveRemoval(task.RootDir); ok {
		t.Fatal("reserved a checkout an environment still runs from")
	}

	m.mu.Lock()
	m.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	m.mu.Unlock()
	m.Tick() // "one" is past its TTL
	var release func()
	for deadline := time.Now().Add(20 * time.Second); release == nil; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the checkout is still in use after its last environment expired")
		}
		if r, ok := m.ReserveRemoval(task.RootDir); ok {
			release = r
		}
	}
	if _, err := m.Start(task, task.RootDir, "one", ""); err != ErrGone {
		t.Fatalf("Start in a checkout being removed = %v, want ErrGone", err)
	}
	release()
	if _, err := m.Start(task, task.RootDir, "one", ""); err != nil {
		t.Fatalf("Start after the reservation ended: %v", err)
	}
}

func TestRestartKeepsItsCheckoutReserved(t *testing.T) {
	m, task := newTestManager(t)
	env, err := m.Start(task, task.RootDir, "web", os.Getenv("PATH"))
	if err != nil {
		t.Fatal(err)
	}
	waitReady(t, m, env.Key)
	id, _ := IDFromKey(env.Key)
	// resolve runs once the old environment has stopped and before the new one
	// starts, when nothing runs from the checkout.
	restarted, err := m.Restart(id, func(string) (Task, bool) {
		if _, ok := m.ReserveRemoval(task.RootDir); ok {
			t.Error("the checkout could be removed in the middle of a restart")
		}
		return task, true
	})
	if err != nil || restarted.Key == env.Key {
		t.Fatalf("Restart = %+v, %v", restarted, err)
	}
}

func TestManagerLoadReadOnly(t *testing.T) {
	live, dead := shellCommand("exec sleep 30"), shellCommand("exit 0")
	setProcessGroup(live)
	setProcessGroup(dead)
	if dead.Run() != nil || live.Start() != nil {
		t.Fatal("start helper process groups failed")
	}
	t.Cleanup(func() { _ = signalGroup(live.Process.Pid, syscall.SIGKILL); _ = live.Wait() })
	dir, lp := t.TempDir(), live.Process.Pid
	_ = os.WriteFile(filepath.Join(dir, "reported.json"), []byte(`[]`), 0o600)
	cases := map[string]string{
		"live-run":   fmt.Sprintf(`{"id":"live-run","repo_root":%q,"pid":%d,"state":"running"}`, dir, lp),
		"live-start": fmt.Sprintf(`{"id":"live-start","repo_root":%q,"pid":%d,"state":"starting","ended_at":"0001-01-01T00:00:00Z"}`, dir, lp),
		"dead":       fmt.Sprintf(`{"id":"dead","pid":%d,"state":"running"}`, dead.Process.Pid),
		"ended":      fmt.Sprintf(`{"id":"ended","pid":%d,"state":"running","ended_at":"2026-12-29T00:00:00Z"}`, lp),
		"stopped":    fmt.Sprintf(`{"id":"stopped","pid":%d,"state":"stopped"}`, lp),
		"exited":     fmt.Sprintf(`{"id":"exited","pid":%d,"state":"exited"}`, lp),
	}
	for id, body := range cases {
		p := filepath.Join(dir, id, stateFile)
		if os.MkdirAll(filepath.Dir(p), 0o700) != nil || os.WriteFile(p, []byte(body), 0o600) != nil {
			t.Fatalf("seed %s failed", id)
		}
	}
	m := NewManager(dir, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := m.LoadReadOnly(); err != nil || !m.HasActive() {
		t.Fatalf("LoadReadOnly: err=%v active=%v", err, m.HasActive())
	}
	if snap := m.Snapshot(); len(snap) != 2 || snap[0].ExpiresAt == nil || snap[1].ExpiresAt == nil {
		t.Fatalf("LoadReadOnly snapshot = %+v, want 2 live envs", snap)
	}
	for id, want := range cases {
		if got, err := os.ReadFile(filepath.Join(dir, id, stateFile)); err != nil || string(got) != want {
			t.Fatalf("%s modified: %v", id, err)
		}
	}
	badCases := []struct{ name, body string }{
		{"missing state.json", ""},
		{"malformed json", `{bad`},
		{"id mismatch", fmt.Sprintf(`{"id":"other","repo_root":%q,"pid":%d,"state":"running"}`, dir, lp)},
		{"empty id", fmt.Sprintf(`{"repo_root":%q,"pid":%d,"state":"running"}`, dir, lp)},
		{"unknown state", fmt.Sprintf(`{"id":"bad","repo_root":%q,"pid":%d,"state":"unknown"}`, dir, lp)},
		{"invalid pid", fmt.Sprintf(`{"id":"bad","repo_root":%q,"pid":0,"state":"running"}`, dir)},
		{"missing repo_root", fmt.Sprintf(`{"id":"bad","pid":%d,"state":"running"}`, lp)},
		{"relative repo_root", fmt.Sprintf(`{"id":"bad","repo_root":"workdir","pid":%d,"state":"running"}`, lp)},
	}
	goodBody := fmt.Sprintf(`{"id":"good","repo_root":%q,"pid":%d,"state":"running"}`, dir, lp)
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			badRoot := t.TempDir()
			goodPath, badState := filepath.Join(badRoot, "good", stateFile), filepath.Join(badRoot, "bad", stateFile)
			target, content := badState, tc.body
			if tc.body == "" {
				target, content = filepath.Join(badRoot, "bad", outputFile), "log\n"
			}
			if os.MkdirAll(filepath.Dir(goodPath), 0o700) != nil || os.WriteFile(goodPath, []byte(goodBody), 0o600) != nil ||
				os.MkdirAll(filepath.Dir(target), 0o700) != nil || os.WriteFile(target, []byte(content), 0o600) != nil {
				t.Fatal("seed bad state test failed")
			}
			bm := NewManager(badRoot, m.logger)
			if err := bm.LoadReadOnly(); err == nil || !strings.Contains(err.Error(), badState) || bm.HasActive() {
				t.Fatalf("LoadReadOnly(%s): err=%v active=%v (want error containing %s)", tc.name, err, bm.HasActive(), badState)
			}
		})
	}
	m.dir = filepath.Join(t.TempDir(), "missing")
	f := filepath.Join(t.TempDir(), "f")
	if m.LoadReadOnly() != nil || m.HasActive() || os.WriteFile(f, nil, 0o600) != nil {
		t.Fatal("missing dir must clear active envs")
	}
	if err := NewManager(f, m.logger).LoadReadOnly(); err == nil || !strings.Contains(err.Error(), f) {
		t.Fatalf("non-dir state path err = %v, want error containing %s", err, f)
	}
}
