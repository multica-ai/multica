package agentsapiruntime

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestExpiredContinuationPostsOneRunMessageBeforeFailing(t *testing.T) {
	var key, content string
	var posts, failures int
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /api/daemon/tasks/task-a/messages":
			var input struct {
				Messages []struct {
					Content string `json:"content"`
					Key     string `json:"idempotency_key"`
				} `json:"messages"`
			}
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil || len(input.Messages) != 1 {
				t.Errorf("unexpected run messages: %#v, %v", input, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			posts++
			key, content = input.Messages[0].Key, input.Messages[0].Content
		case "POST /api/daemon/tasks/task-a/fail":
			failures++
			if failures == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		case "GET /api/daemon/tasks/task-a/status":
			fmt.Fprint(w, `{"status":"running"}`)
			return
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprint(w, "{}")
	}))
	defer s.Close()
	b, err := New(Config{
		MulticaURL: s.URL, MulticaToken: "test", WorkspaceID: "a0000000-0000-4000-8000-000000000001",
		APIURL: s.URL, APIToken: "test", StateDir: t.TempDir(), RunTimeout: 2 * time.Hour,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := &run{TaskID: "task-a", Phase: "prepared", PriorSessionID: "sess_old", Deadline: time.Now().Add(-time.Second)}
	b.state = &journal{Runs: []*run{r}}
	_ = b.stepRun(t.Context(), r)
	if err := b.stepRun(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	if posts != 1 || failures != 2 || key == "" || !strings.Contains(content, "not submitted") ||
		!strings.Contains(content, "time limit") || len(b.state.Cleanup) != 0 {
		t.Fatalf("posts=%d failures=%d key=%q content=%q cleanup=%v", posts, failures, key, content, b.state.Cleanup)
	}
}
