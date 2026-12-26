package agentsapiruntime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestContinuationTimeoutRetainsPreviousSession(t *testing.T) {
	for _, sessionID := range []string{"", "sess_old"} {
		t.Run("journal_session="+sessionID, func(t *testing.T) {
			var failure struct {
				SessionID string `json:"session_id"`
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == "/api/daemon/tasks/task-a/status" {
					fmt.Fprint(w, `{"status":"running"}`)
					return
				}
				if r.Method == http.MethodPost && r.URL.Path == "/api/daemon/tasks/task-a/messages" {
					fmt.Fprint(w, "{}")
					return
				}
				if r.Method != http.MethodPost || r.URL.Path != "/api/daemon/tasks/task-a/fail" {
					t.Errorf("unsent continuation timed out and called %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				if err := json.NewDecoder(r.Body).Decode(&failure); err != nil {
					t.Error(err)
				}
				fmt.Fprint(w, `{}`)
			}))
			defer server.Close()
			bridge, err := New(Config{MulticaURL: server.URL, MulticaToken: "test", WorkspaceID: "a0000000-0000-4000-8000-000000000001",
				APIURL: server.URL, APIToken: "test", StateDir: t.TempDir()}, nil)
			if err != nil {
				t.Fatal(err)
			}
			current := &run{TaskID: "task-a", PriorSessionID: "sess_old", SessionID: sessionID, Phase: "prepared", Deadline: time.Now().Add(-time.Second)}
			bridge.state = &journal{Runs: []*run{current}}
			if err := bridge.stepRun(context.Background(), current); err != nil || failure.SessionID != "sess_old" || len(bridge.state.Cleanup) != 0 {
				t.Fatalf("err=%v failed session=%q cleanup=%v", err, failure.SessionID, bridge.state.Cleanup)
			}
		})
	}
}

func TestContinuationRecoversOriginalSessionAcrossRestart(t *testing.T) {
	status := "rescheduling"
	interrupts, inputs, creates := 0, 0, 0
	completed := ""
	var interruptKey string
	live := false
	fingerprint := sha256.Sum256([]byte("multica-agents-api-resources-v1\n"))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		write := func(body string) { _, _ = fmt.Fprint(w, body) }
		switch r.Method + " " + r.URL.Path {
		case "GET /api/daemon/tasks/task-a/status":
			write(`{"status":"running"}`)
		case "GET /v1/agents-api/sessions/sess_old":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": status, "agent": map[string]string{"id": "agent_a"}, "environment_id": "env_a",
				"metadata": map[string]string{resourcesMetadataKey: hex.EncodeToString(fingerprint[:])},
			})
		case "GET /v1/agents-api/environments/env_a":
			write(`{"id":"env_a","config":{"type":"self_hosted"}}`)
		case "POST /v1/agents-api/sessions/sess_old":
			write(`{"id":"sess_old"}`)
		case "POST /v1/agents-api/sessions/sess_old/events":
			var body struct {
				Events []event `json:"events"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Events) != 1 {
				t.Error("recovery controls must be separate event batches")
				w.WriteHeader(400)
				return
			}
			switch body.Events[0].Type {
			case "user.interrupt":
				interrupts++
				if interruptKey == "" {
					interruptKey = r.Header.Get("Idempotency-Key")
				}
				if interruptKey == "" || interruptKey != r.Header.Get("Idempotency-Key") {
					t.Error("interrupt has no stable key")
				}
				if interrupts == 1 {
					w.WriteHeader(503)
					return
				}
				write(`{"data":[{"id":"interrupted","type":"user.interrupt"}]}`)
			case "user.message":
				inputs++
				if interrupts != 2 {
					t.Error("new input must follow the acknowledged interrupt")
				}
				if r.Header.Get("Idempotency-Key") != "multica:task-a" {
					t.Error("new input must use its own idempotency key")
				}
				write(`{"data":[{"id":"input","type":"user.message","session_thread_id":"thread_a"}]}`)
			default:
				t.Errorf("unexpected event %s", body.Events[0].Type)
			}
		case "POST /v1/agents-api/sessions":
			creates++
			write(`{"id":"sess_new"}`)
		case "GET /v1/agents-api/sessions/sess_old/events":
			if !live {
				write(`{"data":[{"id":"old-error","type":"session.error","error":{"message":"previous failure"},"retry_status":{"type":"exhausted"}},{"id":"input","type":"user.message"},{"id":"old-idle","type":"session.status_idle","stop_reason":{"type":"interrupted"}}]}`)
				return
			}
			write(`{"data":[{"id":"input","type":"user.message"},{"id":"old-idle","type":"session.status_idle","stop_reason":{"type":"interrupted"}},{"id":"started","type":"session.input_status","input_event_id":"input","status":"started"},{"id":"answer","type":"agent.message","content":[{"type":"text","text":"context preserved"}]},{"id":"idle","type":"session.status_idle","stop_reason":{"type":"end_turn"}}]}`)
		case "POST /api/daemon/tasks/task-a/session", "POST /api/daemon/tasks/task-a/messages":
			write(`{}`)
		case "POST /api/daemon/tasks/task-a/complete":
			var body struct {
				Output string `json:"output"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			completed = body.Output
			write(`{}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	cfg := Config{MulticaURL: server.URL, MulticaToken: "multica-test", WorkspaceID: "a0000000-0000-4000-8000-000000000001",
		APIURL: server.URL, APIToken: "agents-test", StateDir: t.TempDir()}
	bridge, err := New(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	current := &run{TaskID: "task-a", AgentID: "agent_a", EnvironmentID: "env_a", PriorSessionID: "sess_old", Phase: "prepared", Prompt: "continue"}
	bridge.state = &journal{Runs: []*run{current}, Cleanup: []string{"sess_old"}}
	if err := bridge.stepRun(context.Background(), current); err == nil || inputs != 0 || creates != 0 {
		t.Fatalf("ambiguous recovery should retain the original session: err=%v inputs=%d creates=%d", err, inputs, creates)
	}
	bridge, err = New(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	bridge.state, err = readJournal(bridge.path, "")
	if err != nil {
		t.Fatal(err)
	}
	current = bridge.state.Runs[0]
	if err := bridge.stepRun(context.Background(), current); err != nil || inputs != 1 || completed != "" || current.Phase != "running" {
		t.Fatalf("acknowledged interrupt must enqueue input without waiting for idle or completing on the old turn: %v, inputs=%d, phase=%s", err, inputs, current.Phase)
	}
	live = true
	if err := bridge.stepRun(context.Background(), current); err != nil {
		t.Fatal(err)
	}
	if completed != "context preserved" || creates != 0 || inputs != 1 || interrupts != 2 || len(bridge.state.Cleanup) != 0 {
		t.Fatalf("output=%q creates=%d inputs=%d interrupts=%d cleanup=%v", completed, creates, inputs, interrupts, bridge.state.Cleanup)
	}
}

func TestContinuationIdleSessionSendsInputWithoutControl(t *testing.T) {
	fingerprint := sha256.Sum256([]byte("multica-agents-api-resources-v1\n"))
	var events []string
	inputKey := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		write := func(body string) { _, _ = fmt.Fprint(w, body) }
		switch r.Method + " " + r.URL.Path {
		case "GET /api/daemon/tasks/task-a/status":
			write(`{"status":"running"}`)
		case "GET /v1/agents-api/sessions/sess_old":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"usage":  map[string]any{"model_credits": "0.013", "billing_complete": true},
				"status": "idle", "agent": map[string]string{"id": "agent_a"}, "environment_id": "env_a",
				"metadata": map[string]string{resourcesMetadataKey: hex.EncodeToString(fingerprint[:])},
			})
		case "GET /v1/agents-api/environments/env_a":
			write(`{"id":"env_a","config":{"type":"cloud"}}`)
		case "POST /v1/agents-api/sessions/sess_old/events":
			var body struct {
				Events []event `json:"events"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Events) != 1 {
				t.Error("idle continuation must submit one event batch")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			events = append(events, body.Events[0].Type)
			switch body.Events[0].Type {
			case "user.interrupt", "user.resume_queue":
				t.Errorf("idle session must not receive %s", body.Events[0].Type)
				w.WriteHeader(http.StatusBadRequest)
			case "user.message":
				inputKey = r.Header.Get("Idempotency-Key")
				write(`{"data":[{"id":"input","type":"user.message","session_thread_id":"thread_a"}]}`)
			default:
				t.Errorf("unexpected event %s", body.Events[0].Type)
				w.WriteHeader(http.StatusBadRequest)
			}
		case "GET /v1/agents-api/sessions/sess_old/events":
			write(`{"data":[{"id":"input","type":"user.message"}]}`)
		case "POST /api/daemon/tasks/task-a/session", "POST /api/daemon/tasks/task-a/messages":
			write(`{}`)
		case "GET /v1/agents-api/sessions/sess_old/threads":
			t.Error("continuation must not look up the session thread queue")
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	bridge, err := New(Config{MulticaURL: server.URL, MulticaToken: "multica-test", WorkspaceID: "a0000000-0000-4000-8000-000000000001", APIURL: server.URL, APIToken: "agents-test", StateDir: t.TempDir()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	current := &run{TaskID: "task-a", AgentID: "agent_a", EnvironmentID: "env_a", PriorSessionID: "sess_old", Phase: "prepared", Prompt: "continue"}
	bridge.cfg.BeforeResume = func(ctx context.Context, _ string) error {
		if deadline, ok := ctx.Deadline(); !ok || !deadline.Equal(current.Deadline) {
			t.Error("continuation can outlive the task deadline")
		}
		return nil
	}
	bridge.state = &journal{Runs: []*run{current}}
	if err := bridge.stepRun(context.Background(), current); err != nil {
		t.Fatal(err)
	}
	if v, ok := current.UsageBase.micros(); !ok || v != 13000 {
		t.Fatal("continued session lost its pre-submission usage baseline")
	}
	if len(events) != 1 || events[0] != "user.message" || inputKey != "multica:task-a" ||
		current.Phase != "running" || !current.Continued || current.SessionID != "sess_old" {
		t.Fatalf("idle continuation must send the new input directly: events=%v key=%q run=%+v", events, inputKey, current)
	}
}

func TestContinuationRunningSessionWaitsWithoutControl(t *testing.T) {
	fingerprint := sha256.Sum256([]byte("multica-agents-api-resources-v1\n"))
	events := 0
	creates := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		write := func(body string) { _, _ = fmt.Fprint(w, body) }
		switch r.Method + " " + r.URL.Path {
		case "GET /api/daemon/tasks/task-a/status":
			write(`{"status":"running"}`)
		case "GET /v1/agents-api/sessions/sess_old":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "running", "agent": map[string]string{"id": "agent_a"}, "environment_id": "env_a",
				"metadata": map[string]string{resourcesMetadataKey: hex.EncodeToString(fingerprint[:])},
			})
		case "GET /v1/agents-api/environments/env_a":
			write(`{"id":"env_a","config":{"type":"cloud"}}`)
		case "POST /v1/agents-api/sessions/sess_old/events":
			events++
			write(`{"data":[{"id":"unexpected","type":"user.interrupt"}]}`)
		case "POST /v1/agents-api/sessions":
			creates++
			write(`{"id":"sess_new"}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	bridge, err := New(Config{MulticaURL: server.URL, MulticaToken: "multica-test", WorkspaceID: "a0000000-0000-4000-8000-000000000001", APIURL: server.URL, APIToken: "agents-test", StateDir: t.TempDir()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	current := &run{TaskID: "task-a", AgentID: "agent_a", EnvironmentID: "env_a", PriorSessionID: "sess_old", Phase: "prepared", Prompt: "continue"}
	bridge.state = &journal{Runs: []*run{current}}
	if err := bridge.stepRun(context.Background(), current); err == nil {
		t.Fatal("running session must be retried later")
	}
	if events != 0 || creates != 0 || current.Phase != "prepared" {
		t.Fatalf("running session must not be interrupted or replaced: events=%d creates=%d run=%+v", events, creates, current)
	}
}

func TestContinuationUpdatesEnvironmentOnlyForSelfHosted(t *testing.T) {
	const workspace = "a0000000-0000-4000-8000-000000000001"
	const publicServerURL = "https://multica.example.com"
	fingerprint := sha256.Sum256([]byte("multica-agents-api-resources-v1\n"))
	for _, tc := range []struct {
		name            string
		environmentType string
		passToken       bool
		wantUpdate      bool
	}{
		{name: "self hosted with token", environmentType: "self_hosted", passToken: true, wantUpdate: true},
		{name: "self hosted default", environmentType: "self_hosted", wantUpdate: true},
		{name: "cloud with token", environmentType: "cloud", passToken: true, wantUpdate: false},
		{name: "cloud default", environmentType: "cloud", wantUpdate: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var updates int
			var updateBody map[string]any
			var idempotencyKey string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				write := func(body string) { _, _ = fmt.Fprint(w, body) }
				switch r.Method + " " + r.URL.Path {
				case "GET /v1/agents-api/sessions/sess_old":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"status": "idle", "agent": map[string]string{"id": "agent_a"},
						"environment_id": "env_a",
						"metadata":       map[string]string{resourcesMetadataKey: hex.EncodeToString(fingerprint[:])},
					})
				case "GET /v1/agents-api/environments/env_a":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"id": "env_a", "config": map[string]string{"type": tc.environmentType},
					})
				case "POST /v1/agents-api/sessions/sess_old":
					updates++
					idempotencyKey = r.Header.Get("Idempotency-Key")
					if err := json.NewDecoder(r.Body).Decode(&updateBody); err != nil {
						t.Error(err)
					}
					write(`{"id":"sess_old"}`)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()

			bridge, err := New(Config{
				MulticaURL: server.URL, MulticaToken: "multica-test", WorkspaceID: workspace,
				SessionServerURL: publicServerURL,
				APIURL:           server.URL, APIToken: "agents-test",
				StateDir: t.TempDir(), PassTokenViaEnvironment: tc.passToken,
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			current := &run{
				TaskID: "task-a", AgentID: "agent_a", EnvironmentID: "env_a", PriorSessionID: "sess_old",
				TaskToken: "mat_test", MulticaAgentID: "agent_local",
				AgentName: "Code Reviewer", Phase: "prepared",
			}
			bridge.state = &journal{Runs: []*run{current}}
			continued, err := bridge.continueSession(context.Background(), current, hex.EncodeToString(fingerprint[:]))
			if err != nil || !continued {
				t.Fatalf("continuation failed: continued=%v err=%v", continued, err)
			}
			if tc.wantUpdate {
				environment, ok := updateBody["environment_variables"].(map[string]any)
				if updates != 1 || !ok ||
					environment["MULTICA_AGENT_ID"] != "agent_local" ||
					environment["MULTICA_AGENT_NAME"] != "Code Reviewer" ||
					environment["MULTICA_WORKSPACE_ID"] != workspace ||
					environment["MULTICA_SERVER_URL"] != publicServerURL {
					t.Fatalf("unexpected environment update: calls=%d body=%#v", updates, updateBody)
				}
				if tc.passToken && environment["MULTICA_TOKEN"] != "mat_test" {
					t.Fatalf("token is missing from environment update: %#v", environment)
				}
				if !tc.passToken {
					if _, present := environment["MULTICA_TOKEN"]; present {
						t.Fatalf("default-off update unexpectedly carried token: %#v", environment)
					}
				}
				if idempotencyKey != "multica:task-a:environment" {
					t.Fatalf("unexpected idempotency key %q", idempotencyKey)
				}
			} else if updates != 0 {
				t.Fatalf("cloud environment must not update Session config, got %#v", updateBody)
			}
		})
	}
}

func TestContinuationEnvironmentUpdateRetriesWhileSynchronizing(t *testing.T) {
	const workspace = "a0000000-0000-4000-8000-000000000001"
	fingerprint := sha256.Sum256([]byte("multica-agents-api-resources-v1\n"))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /api/daemon/tasks/task-a/status":
			_, _ = fmt.Fprint(w, `{"status":"running"}`)
		case "GET /v1/agents-api/sessions/sess_old":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "idle", "agent": map[string]string{"id": "agent_a"},
				"environment_id": "env_a",
				"metadata":       map[string]string{resourcesMetadataKey: hex.EncodeToString(fingerprint[:])},
			})
		case "GET /v1/agents-api/environments/env_a":
			_, _ = fmt.Fprint(w, `{"id":"env_a","config":{"type":"self_hosted"}}`)
		case "POST /v1/agents-api/sessions/sess_old":
			w.WriteHeader(http.StatusConflict)
			_, _ = fmt.Fprint(w, `{"error":{"details":{"error_code":"session_synchronizing"}}}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	bridge, err := New(Config{
		MulticaURL: server.URL, MulticaToken: "multica-test", WorkspaceID: workspace,
		APIURL: server.URL, APIToken: "agents-test",
		StateDir: t.TempDir(), PassTokenViaEnvironment: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	current := &run{
		TaskID: "task-a", AgentID: "agent_a", EnvironmentID: "env_a", PriorSessionID: "sess_old",
		TaskToken: "mat_test", Phase: "prepared",
	}
	bridge.state = &journal{Runs: []*run{current}}
	if err := bridge.stepRun(context.Background(), current); err != nil {
		t.Fatal(err)
	}
	if current.RetryAt.Before(time.Now()) || current.Phase != "prepared" {
		t.Fatalf("synchronizing update must retry without replacing the Session: %+v", current)
	}
}

func TestContinuationNeverCreatesSessionWhenRecoveryIsUnavailable(t *testing.T) {
	for _, tc := range []struct {
		name, status, code string
		httpStatus         int
		failed             bool
	}{
		{"history unavailable", "rescheduling", "runtime_history_unavailable", 409, true},
		{"recovery pending", "rescheduling", "runtime_recovering", 409, false},
		{"remote busy", "running", "", 200, false},
		{"input forbidden", "idle", "", 403, true},
		{"deleted session", "", "", 404, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			created, failed := false, false
			var failedSession string
			fingerprint := sha256.Sum256([]byte("multica-agents-api-resources-v1\n"))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				write := func(body string) { _, _ = fmt.Fprint(w, body) }
				switch r.Method + " " + r.URL.Path {
				case "GET /api/daemon/tasks/task-a/status":
					write(`{"status":"running"}`)
				case "GET /v1/agents-api/sessions/sess_old":
					if tc.status == "" {
						w.WriteHeader(tc.httpStatus)
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"status": tc.status, "agent": map[string]string{"id": "agent_a"}, "environment_id": "env_a", "metadata": map[string]string{resourcesMetadataKey: hex.EncodeToString(fingerprint[:])}})
				case "GET /v1/agents-api/environments/env_a":
					write(`{"id":"env_a","config":{"type":"self_hosted"}}`)
				case "POST /v1/agents-api/sessions/sess_old":
					if tc.status == "running" {
						t.Error("patched the environment of a running session")
					}
					write(`{"id":"sess_old"}`)
				case "POST /v1/agents-api/sessions/sess_old/events":
					w.WriteHeader(tc.httpStatus)
					_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": "private remote details", "details": map[string]string{"error_code": tc.code}}})
				case "POST /v1/agents-api/sessions":
					created = true
					write(`{"id":"sess_new"}`)
				case "POST /api/daemon/tasks/task-a/session":
					write(`{}`)
				case "POST /api/daemon/tasks/task-a/fail":
					var body struct {
						SessionID string `json:"session_id"`
					}
					_ = json.NewDecoder(r.Body).Decode(&body)
					failed, failedSession = true, body.SessionID
					write(`{}`)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			bridge, err := New(Config{MulticaURL: server.URL, MulticaToken: "multica-test", WorkspaceID: "a0000000-0000-4000-8000-000000000001", APIURL: server.URL, APIToken: "agents-test", StateDir: t.TempDir()}, nil)
			if err != nil {
				t.Fatal(err)
			}
			current := &run{TaskID: "task-a", AgentID: "agent_a", EnvironmentID: "env_a", PriorSessionID: "sess_old", Phase: "prepared"}
			bridge.state = &journal{Runs: []*run{current}}
			_ = bridge.stepRun(context.Background(), current)
			if created || failed != tc.failed || (failed && failedSession != "sess_old") {
				t.Fatalf("created=%v failed=%v failedSession=%s", created, failed, failedSession)
			}
		})
	}
}

func TestExhaustedWorkRecoveryEndsRunAndRetainsSession(t *testing.T) {
	for _, code := range []string{"work_recovery_required", "work_resume_waiting_for_input"} {
		t.Run(code, func(t *testing.T) {
			var failure struct {
				SessionID string `json:"session_id"`
				Error     string `json:"error"`
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /v1/agents-api/sessions/sess_old/events":
					_, _ = fmt.Fprintf(w, `{"data":[{"id":"input","type":"user.message"},{"id":"recovery","type":"session.error","error":{"message":"Work stopped; explicit recovery required.","details":{"error_code":"%s"}},"retry_status":{"type":"exhausted","attempt":1}}]}`, code)
				case "POST /api/daemon/tasks/task-a/messages":
					_, _ = fmt.Fprint(w, `{}`)
				case "POST /api/daemon/tasks/task-a/fail":
					if err := json.NewDecoder(r.Body).Decode(&failure); err != nil {
						t.Error(err)
					}
					_, _ = fmt.Fprint(w, `{}`)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			bridge, err := New(Config{MulticaURL: server.URL, MulticaToken: "multica-test", WorkspaceID: "a0000000-0000-4000-8000-000000000001", APIURL: server.URL, APIToken: "agents-test", StateDir: t.TempDir()}, nil)
			if err != nil {
				t.Fatal(err)
			}
			current := &run{TaskID: "task-a", SessionID: "sess_old", ThreadID: "thread_a", Cursor: "input", Phase: "running", InputEventID: "input", Started: code == "work_recovery_required"}
			bridge.state = &journal{Runs: []*run{current}}
			if err := bridge.events(context.Background(), current); err != nil {
				t.Fatal(err)
			}
			if failure.SessionID != "sess_old" || failure.Error == "" || len(bridge.state.Runs) != 0 || len(bridge.state.Cleanup) != 0 {
				t.Fatalf("failure=%+v journal=%+v", failure, bridge.state)
			}
		})
	}
}

func TestCleanupTimeoutRejectsOnlyItsQueuedInput(t *testing.T) {
	b := &Bridge{}
	r := &run{Phase: "running", InputEventID: "mine"}
	e := event{Type: "session.input_status", Status: "rejected", ErrorCode: "work_resume_cleanup_timeout", InputEventID: "other"}
	if err := b.forwardEvent(context.Background(), r, e); err != nil || r.Phase != "running" {
		t.Fatalf("unrelated receipt changed run: %#v, %v", r, err)
	}
	e.InputEventID = "mine"
	if err := b.forwardEvent(context.Background(), r, e); err != nil || r.Outcome != "failed" || !strings.Contains(r.Failure, "not executed") {
		t.Fatalf("missing timeout: %#v, %v", r, err)
	}
}

func TestSendingWaitsForRecoveryWithoutReplacingInput(t *testing.T) {
	requests := 0
	var key string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/agents-api/sessions/sess_old/events" {
			t.Error("unexpected request")
			w.WriteHeader(404)
			return
		}
		requests++
		if key == "" {
			key = r.Header.Get("Idempotency-Key")
		}
		if key == "" || key != r.Header.Get("Idempotency-Key") {
			t.Error("input identity changed")
		}
		if requests == 1 {
			w.WriteHeader(409)
			_, _ = fmt.Fprint(w, `{"error":{"details":{"error_code":"runtime_recovering"}}}`)
			return
		}
		if requests == 2 {
			w.WriteHeader(http.StatusRequestTimeout)
			return
		}
		_, _ = fmt.Fprint(w, `{"data":[{"id":"input","type":"user.message","session_thread_id":"thread_a"}]}`)
	}))
	defer server.Close()
	bridge, err := New(Config{MulticaURL: server.URL, MulticaToken: "multica-test", WorkspaceID: "a0000000-0000-4000-8000-000000000001", APIURL: server.URL, APIToken: "agents-test", StateDir: t.TempDir()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	current := &run{TaskID: "task-a", SessionID: "sess_old", Phase: "sending", Prompt: "continue"}
	bridge.state = &journal{Runs: []*run{current}}
	if err := bridge.sendInput(context.Background(), current); err == nil || current.Phase != "sending" {
		t.Fatalf("expected pending recovery: %v, %s", err, current.Phase)
	}
	if err := bridge.sendInput(context.Background(), current); err == nil || current.Phase != "sending" || current.SessionID != "sess_old" {
		t.Fatalf("timed-out input lost its submission identity: err=%v phase=%s session=%s", err, current.Phase, current.SessionID)
	}
	if err := bridge.sendInput(context.Background(), current); err != nil || current.Phase != "running" || current.Cursor != "input" {
		t.Fatalf("input did not resume: %v, %+v", err, current)
	}
}

func TestBridgeShutdownRetainsInFlightSession(t *testing.T) {
	polled := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /api/daemon/register":
			_, _ = fmt.Fprint(w, `{"runtimes":[{"id":"runtime_a","provider":"agents_api"}]}`)
		case "POST /api/daemon/heartbeat", "POST /api/daemon/tasks/task-a/session":
			_, _ = fmt.Fprint(w, `{}`)
		case "GET /api/daemon/tasks/task-a/status":
			_, _ = fmt.Fprint(w, `{"status":"running"}`)
		case "GET /v1/agents-api/sessions/sess_old/events/stream":
			close(polled)
			<-r.Context().Done()
		default:
			t.Errorf("shutdown must not create, resend or cancel remote work: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	bridge, err := New(Config{MulticaURL: server.URL, MulticaToken: "multica-test", WorkspaceID: "a0000000-0000-4000-8000-000000000001", APIURL: server.URL, APIToken: "agents-test", StateDir: t.TempDir()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := save(bridge.path, &journal{Binding: bridge.binding(), RuntimeID: "runtime_a", Runs: []*run{
		{TaskID: "task-a", SessionID: "sess_old", Phase: "running", Cursor: "input", Started: true, Deadline: time.Now().Add(time.Hour)},
	}}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- bridge.Run(ctx) }()
	select {
	case <-polled:
	case <-time.After(5 * time.Second):
		t.Fatal("bridge never resumed the persisted run")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("bridge did not stop")
	}
	saved, err := readJournal(bridge.path, bridge.binding())
	if err != nil || len(saved.Runs) != 1 || saved.Runs[0].SessionID != "sess_old" || saved.Runs[0].Cursor != "input" || len(saved.Cleanup) != 0 {
		t.Fatalf("in-flight session was lost or cancelled: %+v, %v", saved, err)
	}
}

func TestEventsRestartExpiredPageFromAcknowledgedEvent(t *testing.T) {
	completed, reads := false, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/agents-api/sessions/sess_old/events":
			reads++
			if r.URL.Query().Get("page") != "" {
				w.WriteHeader(400)
				_, _ = fmt.Fprint(w, `{"error":{"type":"invalid_request_error"}}`)
				return
			}
			_, _ = fmt.Fprint(w, `{"data":[{"id":"ack","type":"user.message"},{"id":"answer","type":"agent.message","content":[{"type":"text","text":"done"}]},{"id":"idle","type":"session.status_idle","stop_reason":{"type":"end_turn"}}]}`)
		case "POST /api/daemon/tasks/task-a/messages":
			_, _ = fmt.Fprint(w, `{}`)
		case "POST /api/daemon/tasks/task-a/complete":
			completed = true
			_, _ = fmt.Fprint(w, `{}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	bridge, err := New(Config{MulticaURL: server.URL, MulticaToken: "multica-test", WorkspaceID: "a0000000-0000-4000-8000-000000000001", APIURL: server.URL, APIToken: "agents-test", StateDir: t.TempDir()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	current := &run{TaskID: "task-a", SessionID: "sess_old", Phase: "running", Started: true, Cursor: "ack", Page: "old-filter-snapshot", PageOffset: 1, FoundCursor: true}
	bridge.state = &journal{Runs: []*run{current}}
	if err := bridge.events(context.Background(), current); err == nil || current.Page != "" || current.PageOffset != 0 || current.FoundCursor || current.Cursor != "ack" {
		t.Fatalf("invalid page did not preserve event acknowledgement: %+v, %v", current, err)
	}
	if err := bridge.events(context.Background(), current); err != nil || !completed || reads != 2 {
		t.Fatalf("could not resume from fresh snapshot: %v, complete=%v reads=%d", err, completed, reads)
	}
}
