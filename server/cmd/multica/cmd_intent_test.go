package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"
)

const (
	testIntentA = "aaaaaaaa-1111-4111-8111-111111111111"
	testIntentB = "bbbbbbbb-2222-4222-8222-222222222222"
	testOwnerID = "cccccccc-3333-4333-8333-333333333333"
)

// intentTestServer answers the intent routes the CLI calls and records every
// write it receives.
type intentTestServer struct {
	mu     sync.Mutex
	writes []intentTestWrite
}

type intentTestWrite struct {
	Method string
	Path   string
	Body   map[string]any
}

func (s *intentTestServer) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.Method != http.MethodGet && r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&body)
			s.mu.Lock()
			s.writes = append(s.writes, intentTestWrite{r.Method, r.URL.Path, body})
			s.mu.Unlock()
		}
		switch {
		case r.URL.Path == "/api/config":
			_ = json.NewEncoder(w).Encode(map[string]any{})
		case r.Method == http.MethodGet && r.URL.Path == "/api/intents":
			_ = json.NewEncoder(w).Encode(map[string]any{"intents": []map[string]any{
				{"id": testIntentA, "title": "Checkout converts on mobile", "status": "on_track"},
				{"id": testIntentB, "title": "Docs answer setup questions", "status": "at_risk", "parent_intent_id": testIntentA},
			}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/workspaces/ws-1/members":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"user_id": testOwnerID, "name": "Dana Rivers", "email": "dana@example.com"},
			})
		case r.URL.Path == "/api/intents" && r.Method == http.MethodPost:
			body["id"] = testIntentB
			_ = json.NewEncoder(w).Encode(body)
		case strings.HasPrefix(r.URL.Path, "/api/intents/") && r.Method == http.MethodPatch:
			body["id"] = strings.TrimPrefix(r.URL.Path, "/api/intents/")
			_ = json.NewEncoder(w).Encode(body)
		case r.Method == http.MethodPost && r.URL.Path == "/api/issues":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "issue-1", "identifier": "DEMO-7", "title": body["title"]})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/issues/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "dddddddd-4444-4444-8444-444444444444", "identifier": "DEMO-7", "title": "t"})
		case r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/intent"):
			_ = json.NewEncoder(w).Encode(map[string]any{"intent_id": body["intent_id"], "explicit": body["intent_id"] != nil})
		case r.Method == http.MethodGet && r.URL.Path == "/api/intents/war-table":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"intents": []map[string]any{{
					"intent":        map[string]any{"id": testIntentA, "title": "Checkout converts on mobile", "status": "on_track"},
					"counts":        map[string]any{"open": 5, "in_review": 2, "blocked": 1},
					"active_runs":   []any{map[string]any{"task_id": "t1"}},
					"waiting":       []any{map[string]any{"for_viewer": true}},
					"last_movement": map[string]any{"kind": "pr_merged", "issue_identifier": "DEMO-3"},
				}},
				"unassigned": map[string]any{"counts": map[string]any{"open": 0}},
			})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})
}

func newIntentWriteTestCmd(use string) *cobra.Command {
	cmd := &cobra.Command{Use: use}
	for _, f := range []string{"title", "measure", "status", "owner", "target-date", "parent"} {
		cmd.Flags().String(f, "", "")
	}
	cmd.Flags().String("output", "json", "")
	return cmd
}

func TestRunIntentCreateResolvesOwnerAndParent(t *testing.T) {
	s := &intentTestServer{}
	srv := httptest.NewServer(s.handler(t))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)

	cmd := newIntentWriteTestCmd("create")
	_ = cmd.Flags().Set("title", "Docs answer setup questions")
	_ = cmd.Flags().Set("measure", "No setup tickets for a month")
	_ = cmd.Flags().Set("owner", "dana@example.com")
	_ = cmd.Flags().Set("parent", "checkout converts on mobile")
	_ = cmd.Flags().Set("target-date", "2027-03-31")
	if _, err := captureStdout(t, func() error { return runIntentCreate(cmd, nil) }); err != nil {
		t.Fatalf("runIntentCreate: %v", err)
	}
	if len(s.writes) != 1 {
		t.Fatalf("writes = %+v", s.writes)
	}
	got := s.writes[0].Body
	if got["owner_id"] != testOwnerID || got["parent_intent_id"] != testIntentA || got["target_date"] != "2027-03-31" ||
		got["measure"] != "No setup tickets for a month" {
		t.Fatalf("create body = %#v", got)
	}
	if _, present := got["status"]; present {
		t.Fatalf("status was not given and must not be sent: %#v", got)
	}
}

func TestRunIntentCreateRequiresTitleAndValidStatus(t *testing.T) {
	cmd := newIntentWriteTestCmd("create")
	if err := runIntentCreate(cmd, nil); err == nil || !strings.Contains(err.Error(), "--title") {
		t.Fatalf("missing title: %v", err)
	}
	s := &intentTestServer{}
	srv := httptest.NewServer(s.handler(t))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	cmd = newIntentWriteTestCmd("create")
	_ = cmd.Flags().Set("title", "x")
	_ = cmd.Flags().Set("status", "done")
	if err := runIntentCreate(cmd, nil); err == nil || !strings.Contains(err.Error(), "on_track") {
		t.Fatalf("bad status: %v", err)
	}
	if len(s.writes) != 0 {
		t.Fatalf("a refused flag must not write: %+v", s.writes)
	}
}

func TestRunIntentUpdateClearsWithEmptyFlags(t *testing.T) {
	s := &intentTestServer{}
	srv := httptest.NewServer(s.handler(t))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)

	cmd := newIntentWriteTestCmd("update")
	_ = cmd.Flags().Set("owner", "")
	_ = cmd.Flags().Set("parent", "")
	_ = cmd.Flags().Set("status", "stuck")
	if _, err := captureStdout(t, func() error { return runIntentUpdate(cmd, []string{"bbbbbbbb"}) }); err != nil {
		t.Fatalf("runIntentUpdate: %v", err)
	}
	w := s.writes[0]
	if w.Method != http.MethodPatch || w.Path != "/api/intents/"+testIntentB {
		t.Fatalf("write = %+v", w)
	}
	if v, ok := w.Body["owner_id"]; !ok || v != nil {
		t.Fatalf("owner should be cleared with null: %#v", w.Body)
	}
	if v, ok := w.Body["parent_intent_id"]; !ok || v != nil {
		t.Fatalf("parent should be cleared with null: %#v", w.Body)
	}
	if w.Body["status"] != "stuck" {
		t.Fatalf("status: %#v", w.Body)
	}

	empty := newIntentWriteTestCmd("update")
	if err := runIntentUpdate(empty, []string{testIntentA}); err == nil || !strings.Contains(err.Error(), "nothing to update") {
		t.Fatalf("empty update: %v", err)
	}
}

func TestResolveIntentRefRefusesAmbiguousAndUnknown(t *testing.T) {
	s := &intentTestServer{}
	srv := httptest.NewServer(s.handler(t))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	cmd := newIntentWriteTestCmd("update")
	_ = cmd.Flags().Set("status", "met")
	if err := runIntentUpdate(cmd, []string{"no such outcome"}); err == nil || !strings.Contains(err.Error(), "no intent matches") {
		t.Fatalf("unknown: %v", err)
	}
	// Three characters are too short to count as an id prefix.
	if err := runIntentUpdate(cmd, []string{"aaa"}); err == nil {
		t.Fatalf("a three-character prefix must not resolve")
	}
}

func TestIssueCreateAndUpdateSetTheIntent(t *testing.T) {
	s := &intentTestServer{}
	srv := httptest.NewServer(s.handler(t))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)

	t.Chdir(t.TempDir())
	create := newIssueCreateTestCmd()
	create.Flags().String("intent", "", "")
	_ = create.Flags().Set("title", "Write the install page")
	_ = create.Flags().Set("intent", "Docs answer setup questions")
	out, err := captureStdout(t, func() error { return runIssueCreate(create, nil) })
	if err != nil {
		t.Fatalf("issue create: %v", err)
	}
	if !strings.Contains(out, testIntentB) {
		t.Fatalf("printed issue should carry its intent: %s", out)
	}
	last := s.writes[len(s.writes)-1]
	if last.Method != http.MethodPut || last.Path != "/api/issues/issue-1/intent" || last.Body["intent_id"] != testIntentB {
		t.Fatalf("intent write = %+v", last)
	}

	update := newIssueUpdateTestCmd()
	update.Flags().String("intent", "", "")
	_ = update.Flags().Set("intent", "none")
	before := len(s.writes)
	if _, err := captureStdout(t, func() error { return runIssueUpdate(update, []string{"dddddddd-4444-4444-8444-444444444444"}) }); err != nil {
		t.Fatalf("issue update: %v", err)
	}
	writes := s.writes[before:]
	if len(writes) != 1 || writes[0].Method != http.MethodPut || !strings.HasSuffix(writes[0].Path, "/intent") {
		t.Fatalf("update with only --intent should make one intent write: %+v", writes)
	}
	if v, ok := writes[0].Body["intent_id"]; !ok || v != nil {
		t.Fatalf("--intent none clears with null: %#v", writes[0].Body)
	}

	// A typo fails before anything is created.
	typo := newIssueCreateTestCmd()
	typo.Flags().String("intent", "", "")
	_ = typo.Flags().Set("title", "Another")
	_ = typo.Flags().Set("intent", "no such outcome")
	before = len(s.writes)
	if err := runIssueCreate(typo, nil); err == nil || !strings.Contains(err.Error(), "--intent") {
		t.Fatalf("typo: %v", err)
	}
	if len(s.writes) != before {
		t.Fatalf("a bad --intent must not create the issue: %+v", s.writes[before:])
	}
}

func TestRunIntentWarTablePrintsOneRowPerIntent(t *testing.T) {
	s := &intentTestServer{}
	srv := httptest.NewServer(s.handler(t))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	cmd := &cobra.Command{Use: "war-table"}
	cmd.Flags().String("output", "table", "")
	out, err := captureStdout(t, func() error { return runIntentWarTable(cmd, nil) })
	if err != nil {
		t.Fatalf("war-table: %v", err)
	}
	if !strings.Contains(out, "Checkout converts on mobile") || !strings.Contains(out, "pr_merged DEMO-3") {
		t.Fatalf("war table output: %s", out)
	}
	if strings.Contains(out, "(no intent)") {
		t.Fatalf("an empty unassigned bucket is left out: %s", out)
	}
}
