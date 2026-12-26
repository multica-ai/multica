//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

// Run from server with MULTICA_PROVIDER_TEST_DSN pointing at a disposable
// PostgreSQL server: go test -tags integration ./integration -run TestProviderIndependence -v
func TestProviderIndependence(t *testing.T) {
	dsn := os.Getenv("MULTICA_PROVIDER_TEST_DSN")
	if dsn == "" {
		t.Skip("set MULTICA_PROVIDER_TEST_DSN to a disposable PostgreSQL server")
	}
	pool := testutil.IsolatedDB(t, dsn)
	db := testutil.New(pool, "", "")
	db.UserID = db.User(t, "Provider test", "provider@example.test")
	db.WorkspaceID = db.Workspace(t, "Provider test", "providers")
	db.Member(t, db.WorkspaceID, db.UserID, "owner")
	pat, err := auth.GeneratePATToken()
	must(t, err)
	db.Insert(t, "personal_access_token", testutil.Cols{"user_id": db.UserID, "name": "fixture", "token_hash": auth.HashToken(pat), "token_prefix": pat[:12]})

	sessions := &providerSessions{workspace: db.WorkspaceID, inputs: make(map[string]int), environments: make(map[string]string), submitted: make(chan string, 1)}
	upstream := httptest.NewTLSServer(http.HandlerFunc(sessions.serve))
	t.Cleanup(upstream.Close)
	// Only the child has this proxy. It fails Qoder CONNECT locally; the real
	// Qoder allowlist stays enabled and no connection is forwarded upstream.
	var qoderAttempts atomic.Int32
	offline := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect && r.Host == "api.qoder.com:443" {
			qoderAttempts.Add(1)
		}
		http.Error(w, "fixture offline", http.StatusServiceUnavailable)
	}))
	t.Cleanup(offline.Close)
	client := &http.Client{Timeout: 10 * time.Second}
	server := startProviderServer(t, pool.Config().ConnString(), upstream, offline.URL)
	request := func(method, path string, body any) (int, []byte) {
		t.Helper()
		var reader io.Reader
		if body != nil {
			data, err := json.Marshal(body)
			must(t, err)
			reader = bytes.NewReader(data)
		}
		req, err := http.NewRequestWithContext(t.Context(), method, server+path, reader)
		must(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+pat)
		req.Header.Set("X-Workspace-ID", db.WorkspaceID)
		res, err := client.Do(req)
		must(t, err)
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		must(t, err)
		return res.StatusCode, data
	}
	workspace := "/api/workspaces/" + db.WorkspaceID
	agentsPath, qoderPath := workspace+"/agents-api", workspace+"/qoder"
	api := func(method, path string, body any, status int, out any) {
		t.Helper()
		code, data := request(method, path, body)
		// Qoder's own heartbeat can briefly hold its synchronization lease.
		// An active-task conflict must still fail while the Agents input is held.
		if method == "PUT" && path == qoderPath || method == "POST" && path == qoderPath+"/stop" {
			until := time.Now().Add(2 * time.Second)
			for code == http.StatusConflict && bytes.Contains(data, []byte("is synchronizing; retry shortly")) && time.Now().Before(until) {
				time.Sleep(100 * time.Millisecond)
				code, data = request(method, path, body)
			}
		}
		if code != status {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, code, status, data)
		}
		if out != nil {
			must(t, json.Unmarshal(data, out))
		}
	}
	type connection struct {
		Configured, Enabled bool
		Status, Name        string
	}
	var qoder connection
	api("GET", qoderPath, nil, 200, &qoder)
	equal(t, false, qoder.Configured)
	cfg := map[string]string{"name": "Independent agents", "base_url": upstream.URL, "token": "agents-fixture"}
	catalog := func(path, method string, body any, id string) {
		t.Helper()
		var reply struct{ Items []struct{ ID string } }
		api(method, path, body, 200, &reply)
		equal(t, 1, len(reply.Items))
		equal(t, id, reply.Items[0].ID)
	}

	api("POST", agentsPath+"/check", cfg, 200, nil)
	api("PUT", agentsPath, cfg, 200, nil)
	catalog(agentsPath+"/agents", "GET", nil, "agent_local")
	catalog(agentsPath+"/environments", "GET", nil, "env_local")
	var runtimeID string
	waitFor(t, func() bool {
		var view connection
		api("GET", agentsPath, nil, 200, &view)
		return view.Enabled && view.Status == "online"
	}, 30*time.Second, 200*time.Millisecond, "managed Agents API bridge did not register")
	db.QueryRow(t, `SELECT id::text FROM agent_runtime WHERE workspace_id=$1 AND provider='agents_api' AND status='online'`, db.WorkspaceID).Scan(&runtimeID)
	var agent struct{ ID string }
	api("POST", "/api/agents/", map[string]any{"name": "Provider fixture", "runtime_id": runtimeID, "runtime_config": map[string]string{"agent_id": "agent_local", "environment_id": "env_local"}, "max_concurrent_tasks": 1}, 201, &agent)
	run := func(title string, whileRunning func(), expectedEnv string) {
		t.Helper()
		sessions.hold.Store(whileRunning != nil)
		var issue struct{ ID string }
		api("POST", "/api/issues/", map[string]string{"title": title, "status": "todo", "assignee_type": "agent", "assignee_id": agent.ID}, 201, &issue)
		var pendingID string
		if whileRunning != nil {
			select {
			case pendingID = <-sessions.submitted:
			case <-time.After(45 * time.Second):
				t.Fatal("bridge did not submit the in-flight input")
			}
			whileRunning()
			sessions.hold.Store(false)
		}
		var taskID, status, session string
		waitFor(t, func() bool {
			err := pool.QueryRow(t.Context(), `SELECT id::text,status,coalesce(session_id,'') FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 AND runtime_id=$3`, issue.ID, agent.ID, runtimeID).Scan(&taskID, &status, &session)
			if errors.Is(err, pgx.ErrNoRows) {
				return false
			}
			must(t, err)
			return status == "completed" || status == "failed" || status == "cancelled"
		}, 45*time.Second, 250*time.Millisecond, "task did not finish: "+title)
		if pendingID != "" {
			equal(t, pendingID, taskID)
		}
		equal(t, "completed", status)
		equal(t, "sess_"+taskID, session)
		var messages []struct{ Content string }
		api("GET", "/api/tasks/"+taskID+"/messages", nil, 200, &messages)
		equal(t, 1, len(messages))
		equal(t, "reply for "+taskID, messages[0].Content)
		sessions.mu.Lock()
		defer sessions.mu.Unlock()
		equal(t, 1, sessions.inputs[taskID])
		equal(t, expectedEnv, sessions.environments[taskID])
		t.Logf("%s: completed with one provider input and one persisted reply", title)
	}
	run("Before connecting Qoder", nil, "env_local")
	equal(t, int32(0), qoderAttempts.Load())
	equal(t, 0, db.Count(t, `SELECT count(*) FROM cloud_agent_connection WHERE workspace_id=$1 AND provider='qoder_cloud'`, db.WorkspaceID))

	qcfg := map[string]string{"name": "Offline Qoder", "environment_id": "env_qoder", "base_url": "https://api.qoder.com/api/v1/cloud", "qoder_token": "qoder-fixture"}
	api("PUT", qoderPath, qcfg, 200, nil)
	api("POST", qoderPath+"/check", qcfg, 502, nil)
	if qoderAttempts.Load() == 0 {
		t.Fatal("Qoder check did not reach offline endpoint")
	}
	run("While changing and stopping Qoder", func() {
		qcfg["name"] = "Changed Qoder"
		qcfg["qoder_token"] = "replacement-fixture"
		api("PUT", qoderPath, qcfg, 200, &qoder)
		equal(t, "Changed Qoder", qoder.Name)
		api("POST", qoderPath+"/stop", nil, 200, &qoder)
		equal(t, true, qoder.Configured)
		equal(t, false, qoder.Enabled)
		equal(t, "stopped", qoder.Status)
	}, "env_local")
	catalog(agentsPath+"/agents", "GET", nil, "agent_local")
	catalog(agentsPath+"/environments", "GET", nil, "env_local")
	var view connection
	api("GET", agentsPath, nil, 200, &view)
	equal(t, true, view.Enabled)
	equal(t, "Independent agents", view.Name)
	equal(t, "online", view.Status)
	run("After changing and stopping Qoder", nil, "env_local")
	api("POST", "/api/agents/", map[string]any{"name": "Second agent", "runtime_id": runtimeID, "runtime_config": map[string]string{"agent_id": "agent_local", "environment_id": "env_second"}}, 201, &agent)
	run("Same remote agent on another environment", nil, "env_second")
}

type providerSessions struct {
	workspace    string
	mu           sync.Mutex
	inputs       map[string]int
	environments map[string]string
	hold         atomic.Bool
	submitted    chan string
}

func (s *providerSessions) serve(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer agents-fixture" {
		http.Error(w, "wrong provider token", 401)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	path, valid := strings.CutPrefix(r.URL.Path, "/v1/agents-api")
	if !valid {
		http.NotFound(w, r)
		return
	}
	switch r.Method + " " + path {
	case "GET /environments":
		io.WriteString(w, `{"page_num":1,"total_pages":1,"data":[{"id":"env_local","name":"Environment"}]}`)
		return
	case "GET /agents":
		io.WriteString(w, `{"page_num":1,"total_pages":1,"data":[{"id":"agent_local","name":"Local agent"}]}`)
		return
	case "GET /environments/env_local":
		io.WriteString(w, `{"id":"env_local","config":{"type":"cloud"}}`)
		return
	case "POST /sessions":
		var body struct {
			Agent       string
			Environment string `json:"environment_id"`
			Metadata    map[string]string
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Agent != "agent_local" || (body.Environment != "env_local" && body.Environment != "env_second") || body.Metadata["multica_workspace_id"] != s.workspace {
			http.Error(w, "unexpected session binding", 400)
			return
		}
		id := body.Metadata["multica_task_id"]
		if _, err := uuid.Parse(id); err != nil {
			http.Error(w, "invalid task", 400)
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, dup := s.inputs[id]; dup {
			http.Error(w, "duplicate session", 409)
			return
		}
		s.inputs[id] = 0
		s.environments[id] = body.Environment
		json.NewEncoder(w).Encode(map[string]string{"id": "sess_" + id})
		return
	}
	id, ok := strings.CutPrefix(path, "/sessions/sess_")
	id, route, _ := strings.Cut(id, "/")
	s.mu.Lock()
	defer s.mu.Unlock()
	count, exists := s.inputs[id]
	if !ok || !exists {
		http.NotFound(w, r)
		return
	}
	switch r.Method + " " + route {
	case "POST events":
		if r.Header.Get("Idempotency-Key") != "multica:"+id {
			http.Error(w, "wrong input identity", 400)
			return
		}
		var body struct {
			Events []struct {
				Type    string
				Content []struct{ Type, Text string }
			}
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Events) != 1 || body.Events[0].Type != "user.message" || len(body.Events[0].Content) == 0 || !strings.Contains(body.Events[0].Content[0].Text, id) {
			http.Error(w, "empty or invalid task input", 400)
			return
		}
		s.inputs[id]++
		if s.hold.Load() && count == 0 {
			select {
			case s.submitted <- id:
			default:
				http.Error(w, "unexpected concurrent task", 409)
				return
			}
		}
		io.WriteString(w, `{"data":[{"type":"user.message","id":"input","session_thread_id":"thread_local"}]}`)
	case "GET events/stream":
		// An unavailable stream makes the real bridge read durable history.
		http.Error(w, "history only", 503)
	case "GET events":
		if count == 0 || s.hold.Load() {
			io.WriteString(w, `{"data":[]}`)
			return
		}
		fmt.Fprintf(w, `{"data":[{"type":"user.message","id":"input"},{"id":"start","type":"session.input_status","input_event_id":"input","status":"started"},{"id":"answer","type":"agent.message","session_thread_id":"thread_local","content":[{"type":"text","text":"reply for %s"}]},{"id":"idle","type":"session.status_idle","stop_reason":{"type":"end_turn"}}]}`, id)
	default:
		http.NotFound(w, r)
	}
}

func startProviderServer(t *testing.T, dsn string, upstream *httptest.Server, proxy string) string {
	t.Helper()
	dir := t.TempDir()
	binary := filepath.Join(dir, "server")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "../cmd/server")
	output, err := build.CombinedOutput()
	if err != nil {
		t.Fatalf("build server: %v\n%s", err, output)
	}
	ca := filepath.Join(dir, "provider.pem")
	must(t, os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw}), 0600))
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	must(t, err)
	port := listener.Addr().(*net.TCPAddr).Port
	must(t, listener.Close())
	ctx, cancel := context.WithCancel(t.Context())
	cmd := exec.CommandContext(ctx, binary)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "PATH=" + os.Getenv("PATH"), "DATABASE_URL=" + dsn, "PORT=" + fmt.Sprint(port), "DO_NOT_TRACK=1", "JWT_SECRET=" + uuid.NewString(),
		"MULTICA_VCS_SECRET_KEY=" + base64.StdEncoding.EncodeToString([]byte(strings.Repeat("t", 32))),
		remotemcp.DevOriginsEnv + "=" + upstream.URL, remotemcp.DevCAEnv + "=" + ca, "HTTPS_PROXY=" + proxy, "HTTP_PROXY=" + proxy, "NO_PROXY=localhost,127.0.0.1"}
	log, err := os.Create(filepath.Join(dir, "server.log"))
	must(t, err)
	cmd.Stdout, cmd.Stderr = log, log
	must(t, cmd.Start())
	t.Cleanup(func() {
		cancel()
		_ = cmd.Wait()
		log.Close()
		if t.Failed() {
			data, _ := os.ReadFile(log.Name())
			if len(data) > 10000 {
				data = data[len(data)-10000:]
			}
			t.Logf("server diagnostics: %s", data)
		}
	})
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	waitFor(t, func() bool {
		res, err := http.Get(base + "/health")
		if err != nil {
			return false
		}
		res.Body.Close()
		return res.StatusCode == 200
	}, 15*time.Second, 100*time.Millisecond, "server readiness")
	return base
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func equal[T comparable](t *testing.T, want, got T) {
	t.Helper()
	if got != want {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func waitFor(t *testing.T, predicate func() bool, timeout, interval time.Duration, reason string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !predicate() {
		if time.Now().After(deadline) {
			t.Fatal(reason)
		}
		time.Sleep(interval)
	}
}
