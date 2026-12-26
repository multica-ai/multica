package agentsapiruntime

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUnrecoverableIssueSessionReplacedOnlyOnce(t *testing.T) {
	const old = "sess_old"
	fingerprint := sha256.Sum256([]byte("multica-agents-api-resources-v1\n"))
	var creates, oldInputs, newInputs, notices int
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/status"):
			fmt.Fprint(w, `{"status":"running"}`)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/sessions/"+old):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "terminated", "agent": map[string]string{"id": "agent_a"},
				"environment_id": "env_a", "metadata": map[string]string{resourcesMetadataKey: hex.EncodeToString(fingerprint[:])},
			})
		case strings.HasSuffix(r.URL.Path, "/sessions/"+old+"/threads"):
			fmt.Fprint(w, `{"data":[{"status":"terminated"}],"has_more":false}`)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sessions"):
			creates++
			fmt.Fprint(w, `{"id":"sess_new"}`)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sessions/"+old+"/events"):
			oldInputs++
			w.WriteHeader(400)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sessions/sess_new/events"):
			newInputs++
			fmt.Fprint(w, `{"data":[{"id":"input","type":"user.message"}]}`)
		case strings.HasSuffix(r.URL.Path, "/messages"):
			notices++
			fmt.Fprint(w, "{}")
		case strings.HasSuffix(r.URL.Path, "/session"), strings.HasSuffix(r.URL.Path, "/fail"):
			fmt.Fprint(w, "{}")
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/events"):
			fmt.Fprint(w, `{"data":[{"type":"user.message","id":"input"}],"has_more":false}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer s.Close()
	b, err := New(Config{MulticaURL: s.URL, APIURL: s.URL, MulticaToken: "test", APIToken: "test",
		WorkspaceID: "a0000000-0000-4000-8000-000000000001", StateDir: t.TempDir()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	newRun := func(id string) *run {
		return &run{TaskID: id, Phase: "prepared", AgentID: "agent_a", EnvironmentID: "env_a", MulticaAgentID: "agent-1",
			PriorSessionID: old, Prompt: "Full confirmed issue context", IssueContext: &issueContextDigest{IssueID: "issue-1"}}
	}
	current, second := newRun("first"), newRun("second")
	b.state = &journal{Runs: []*run{current, second}}
	if err := b.stepRun(t.Context(), current); err != nil {
		t.Fatal(err)
	}
	if err := b.stepRun(t.Context(), second); err != nil {
		t.Fatal(err)
	}
	if creates != 1 || oldInputs != 0 || newInputs != 1 || notices != 1 || current.SessionID != "sess_new" {
		t.Fatalf("creations=%d old inputs=%d new inputs=%d notices=%d session=%q", creates, oldInputs, newInputs, notices, current.SessionID)
	}
}

func TestUnconfirmedReplacementRemainsBlockedAfterReload(t *testing.T) {
	var creates int
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/daemon/tasks/new/status":
			fmt.Fprint(w, `{"status":"running"}`)
		case "/api/daemon/tasks/new/fail":
			fmt.Fprint(w, "{}")
		default:
			creates++
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer s.Close()
	b, err := New(Config{MulticaURL: s.URL, APIURL: s.URL, MulticaToken: "test", APIToken: "test",
		WorkspaceID: "a0000000-0000-4000-8000-000000000001", StateDir: t.TempDir()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := &run{TaskID: "new", Phase: "prepared", AgentID: "agent_a", EnvironmentID: "env_a", MulticaAgentID: "agent-1",
		PriorSessionID: "sess_old", Prompt: "Full issue", IssueContext: &issueContextDigest{IssueID: "issue-1"}}
	old := journal{Runs: []*run{r}, SessionFallbacks: map[string]sessionFallback{
		r.replacementScope(): {Old: "sess_old", TaskID: "previous"},
	}}
	data, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	b.state, err = decodeJournal(data, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.stepRun(t.Context(), b.state.Runs[0]); err != nil {
		t.Fatal(err)
	}
	if creates != 0 || len(b.state.Runs) != 0 {
		t.Fatalf("ambiguous replacement was retried: requests=%d remaining=%d", creates, len(b.state.Runs))
	}
}
