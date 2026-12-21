package agentsapiruntime

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestStepRunKeepsStopUntilRemoteConfirmation(t *testing.T) {
	var step atomic.Int32
	var posts atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.Method + " " + req.URL.Path {
		case "POST /sessions/session-a/cancel":
			posts.Add(1)
			if req.Header.Get("Idempotency-Key") != "multica:task-a:cancel" {
				t.Error("provider stop must use the same key across retries")
			}
			if step.Load() == 0 {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
		case "GET /sessions/session-a":
			if step.Load() < 2 {
				fmt.Fprint(w, `{"status":"running"}`)
			} else {
				fmt.Fprint(w, `{"status":"idle"}`)
			}
		default:
			t.Errorf("unexpected remote request %s %s", req.Method, req.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(remote.Close)
	var reports = make(chan map[string]string, 8)
	multica := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.Method + " " + req.URL.Path {
		case "GET /api/daemon/tasks/task-a/status":
			fmt.Fprint(w, `{"status":"running","agents_api_stop":"stopping"}`)
		case "POST /api/daemon/tasks/task-a/cancel-ack":
			var report map[string]string
			if err := json.NewDecoder(req.Body).Decode(&report); err != nil {
				t.Error(err)
			}
			reports <- report
			if step.Load() == 2 {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
		default:
			t.Errorf("unexpected Multica request %s %s", req.Method, req.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(multica.Close)
	bridge := newStopTestBridge(t, multica.URL, remote.URL, &run{
		TaskID: "task-a", SessionID: "session-a", Phase: "running", Deadline: time.Now().Add(time.Hour),
	})
	for _, tc := range []struct {
		step           int32
		wantReport     string
		wantPostCount  int32
		wantRunPresent bool
	}{
		{0, "unconfirmed", 1, true},
		{1, "", 2, true},
		{2, "confirmed", 2, true},
		{3, "confirmed", 2, false},
	} {
		step.Store(tc.step)
		if tc.step == 2 {
			// An expired run deadline cannot interrupt a stop already in progress.
			bridge.state.Runs[0].Deadline = time.Now().Add(-time.Second)
		}
		_ = bridge.stepRun(t.Context(), bridge.state.Runs[0])
		state, err := readJournal(bridge.path, "")
		if err != nil || (len(state.Runs) == 1) != tc.wantRunPresent {
			t.Fatalf("step %d: persisted state %+v, %v", tc.step, state, err)
		}
		if tc.wantRunPresent && state.Runs[0].SessionID != "session-a" {
			t.Fatalf("step %d: lost original session: %+v", tc.step, state.Runs[0])
		}
		if count := posts.Load(); count != tc.wantPostCount {
			t.Fatalf("step %d: cancel POSTs = %d, want %d", tc.step, count, tc.wantPostCount)
		}
		select {
		case report := <-reports:
			if report["agents_api_stop"] != tc.wantReport || report["session_id"] != "session-a" {
				t.Fatalf("step %d: wrong report: %v", tc.step, report)
			}
		default:
			if tc.wantReport != "" {
				t.Fatalf("step %d: missing %s report", tc.step, tc.wantReport)
			}
		}
		// Exercise journal recovery after every provider or Multica interruption.
		bridge.state = state
	}
}

func TestStepRunStopsUnsubmittedContinuationWithoutCancellingSession(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.Method + " " + req.URL.Path {
		case "GET /api/daemon/tasks/task-a/status":
			fmt.Fprint(w, `{"status":"running","agents_api_stop":"stopping"}`)
		case "POST /api/daemon/tasks/task-a/cancel-ack":
			var report map[string]string
			if err := json.NewDecoder(req.Body).Decode(&report); err != nil || report["agents_api_stop"] != "confirmed" {
				t.Errorf("invalid stop report %v, %v", report, err)
			}
		default:
			t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	bridge := newStopTestBridge(t, server.URL, server.URL, &run{
		TaskID: "task-a", PriorSessionID: "old-session", SessionID: "old-session", Continued: true,
		Phase: "created", Deadline: time.Now().Add(time.Hour),
	})
	if err := bridge.stepRun(t.Context(), bridge.state.Runs[0]); err != nil || len(bridge.state.Runs) != 0 {
		t.Fatalf("unsubmitted stop did not settle: %v, %+v", err, bridge.state.Runs)
	}
}

func newStopTestBridge(t *testing.T, multicaURL, remoteURL string, r *run) *Bridge {
	t.Helper()
	multica, err := newAPI(multicaURL, "multica-test", "workspace")
	if err != nil {
		t.Fatal(err)
	}
	remote, err := newAPI(remoteURL, "agents-test", "")
	if err != nil {
		t.Fatal(err)
	}
	b := &Bridge{multica: multica, remote: remote, path: filepath.Join(t.TempDir(), "journal.json"), state: &journal{Runs: []*run{r}}}
	if err := b.persist(); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestArchivedSessionDoesNotConfirmStoppedExecution(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		switch request.Method + " " + request.URL.Path {
		case "POST /v1/agents-api/sessions/sess_a/cancel":
			w.WriteHeader(http.StatusConflict)
		case "GET /v1/agents-api/sessions/sess_a":
			fmt.Fprint(w, `{"id":"sess_a","status":"terminated","archived_at":"2026-12-09T01:02:03Z"}`)
		default:
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	bridge, err := New(Config{MulticaURL: server.URL, APIURL: server.URL, MulticaToken: "test", APIToken: "test",
		WorkspaceID: "a0000000-0000-4000-8000-000000000001", StateDir: t.TempDir()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	confirmed, err := bridge.confirmRemoteStop(t.Context(), &run{TaskID: "task-a", SessionID: "sess_a"}, false)
	if confirmed || err == nil {
		t.Fatalf("archive was treated as a confirmed stop: confirmed=%v err=%v", confirmed, err)
	}
}
