package daemon

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAssignmentOpening(t *testing.T) {
	const issue = `{"id":"i","workspace_id":"w","title":"Review","status":"todo","description":"read\nthis","pinned_comments":[]}`
	for _, tc := range []struct {
		name, record, roots string
		paged, ok           bool
	}{
		{"complete", issue, "[]", false, true},
		{"comments", issue, "[{}]", false, false},
		{"null", issue, "null", false, false},
		{"paged", issue, "[]", true, false},
		{"missing pins", strings.Replace(issue, `,"pinned_comments":[]`, "", 1), "[]", false, false},
		{"pin", strings.Replace(issue, "[]", "[{}]", 1), "[]", false, false},
		{"wrong issue", strings.Replace(issue, `"i"`, `"j"`, 1), "[]", false, false},
		{"wrong workspace", strings.Replace(issue, `"w"`, `"x"`, 1), "[]", false, false},
		{"too large", issue + strings.Repeat(" ", openingLimit), "[]", false, false},
		{"malformed", issue + "!", "[]", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer mat_test" || r.Header.Get("X-Workspace-ID") != "w" || r.Header.Get("X-Agent-ID") != "a" || r.Header.Get("X-Task-ID") != "t" {
					t.Error("incorrect read identity")
				}
				switch r.URL.RequestURI() {
				case "/api/issues/i?include=pinned_comments":
					fmt.Fprint(w, tc.record)
				case "/api/issues/i/comments?roots_only=true&summary=true":
					if tc.paged {
						w.Header().Set("X-Multica-Next-Before", "more")
					}
					fmt.Fprint(w, tc.roots)
				default:
					t.Errorf("unexpected URI %s", r.URL)
				}
			}))
			defer srv.Close()
			c := NewClient(srv.URL)
			c.SetToken("owner")
			task := Task{ID: "t", IssueID: "i", AgentID: "a", WorkspaceID: "w", AuthToken: "mat_test"}
			opening := c.assignmentOpening(t.Context(), task)
			if (opening != "") != tc.ok {
				t.Fatalf("unexpected opening %q", opening)
			}
			prompt := BuildPrompt(task, "codex", func(o *promptOpts) { o.assignmentOpening = opening })
			if strings.Contains(prompt, "multica issue get i") == tc.ok || strings.Contains(prompt, "multica issue comment list i") == tc.ok || strings.Contains(prompt, "> "+issue) != tc.ok {
				t.Fatalf("wrong prompt: %s", prompt)
			}
		})
	}
}

func TestOpeningGuards(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Redirect(w, r, "/outside", http.StatusFound)
	}))
	defer srv.Close()
	c := NewClient(srv.URL)
	base := Task{ID: "t", IssueID: "i", AgentID: "a", WorkspaceID: "w", AuthToken: "mat_test"}
	for _, edit := range []func(*Task){
		func(t *Task) { t.AuthToken = "owner" }, func(t *Task) { t.PriorSessionID = "session" }, func(t *Task) { t.ChatSessionID = "chat" },
		func(t *Task) { t.WakeupID = "wake" }, func(t *Task) { t.TriggerCommentID = "comment" }, func(t *Task) { t.IssueStateDeltaKnown = true },
		func(t *Task) { t.AutopilotRunID = "auto" }, func(t *Task) { t.NewCommentsDeltaKnown = true },
	} {
		task := base
		edit(&task)
		if c.assignmentOpening(t.Context(), task) != "" || calls.Load() != 0 {
			t.Fatal("unexpected opening request")
		}
	}
	if c.assignmentOpening(t.Context(), base) != "" || calls.Load() != 2 {
		t.Fatal("followed redirect or used invalid result")
	}
}

func TestQuickCreateDraft(t *testing.T) {
	dir := t.TempDir()
	task := Task{QuickCreatePrompt: "Check a $variable\n'file' and $(date) verbatim"}
	draft := stageQuickCreateRequest(dir, task)
	data, err := os.ReadFile(filepath.Join(dir, draft))
	if err != nil || string(data) != task.QuickCreatePrompt {
		t.Fatalf("invalid draft: %q %v", data, err)
	}
	prompt := BuildPrompt(task, "codex", func(o *promptOpts) { o.requestDraft = draft })
	if !strings.Contains(prompt, "--description-file ./"+draft) || !strings.Contains(prompt, "--assignee-picker") {
		t.Fatal(prompt)
	}
	if stageQuickCreateRequest(filepath.Join(dir, "absent"), task) != "" {
		t.Fatal("advertised a failed write")
	}
	for _, unsafe := range []Task{{QuickCreatePrompt: "a", ParentIssueID: "p"}, {QuickCreatePrompt: "mention://member/123"}, {QuickCreatePrompt: "b", QuickCreateSourceContext: []byte("{}")}} {
		if stageQuickCreateRequest(dir, unsafe) != "" {
			t.Fatal("unexpected draft for routed input")
		}
	}
}
