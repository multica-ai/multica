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
	"time"
)

func TestAssignmentOpening(t *testing.T) {
	const issue = `{"id":"i","workspace_id":"w","title":"Review","status":"todo","description":"read\nthis","pinned_comments":[]}`
	for _, tc := range []struct {
		name, record, roots string
		paged, truncated    bool
		ok                  bool
	}{
		{"complete", issue, "[]", false, false, true},
		{"comments", issue, "[{}]", false, false, false},
		{"null", issue, "null", false, false, false},
		{"paged", issue, "[]", true, false, false},
		{"truncated", issue, "[]", false, true, false},
		{"missing pins", strings.Replace(issue, `,"pinned_comments":[]`, "", 1), "[]", false, false, false},
		{"pin", strings.Replace(issue, "[]", "[{}]", 1), "[]", false, false, false},
		{"wrong issue", strings.Replace(issue, `"i"`, `"j"`, 1), "[]", false, false, false},
		{"wrong workspace", strings.Replace(issue, `"w"`, `"x"`, 1), "[]", false, false, false},
		{"too large", issue + strings.Repeat(" ", openingLimit), "[]", false, false, false},
		{"malformed", issue + "!", "[]", false, false, false},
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
					if tc.truncated {
						w.Header().Set("X-Comments-Truncated", "true")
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

func TestAssignmentOpeningCancelsSlowCommentsOnFastIssueFailure(t *testing.T) {
	commentsStarted := make(chan struct{})
	commentsDone := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.RequestURI() {
		case "/api/issues/i?include=pinned_comments":
			<-commentsStarted
			w.WriteHeader(http.StatusInternalServerError)
		case "/api/issues/i/comments?roots_only=true&summary=true":
			close(commentsStarted)
			<-r.Context().Done()
			close(commentsDone)
		default:
			t.Errorf("unexpected URI %s", r.URL)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	task := Task{ID: "t", IssueID: "i", AgentID: "a", WorkspaceID: "w", AuthToken: "mat_test"}
	start := time.Now()
	if got := c.assignmentOpening(t.Context(), task); got != "" {
		t.Fatalf("unexpected opening %q", got)
	}
	if elapsed := time.Since(start); elapsed >= 750*time.Millisecond {
		t.Fatalf("expected early cancel on fast issue failure, took %v", elapsed)
	}
	select {
	case <-commentsDone:
	case <-time.After(time.Second):
		t.Fatal("expected in-flight comments request to be cancelled")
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
		func(t *Task) { t.AuthToken = "owner" },
		func(t *Task) { t.PriorSessionID = "session" },
		func(t *Task) { t.PriorSessionResumeUnavailable = true },
		func(t *Task) { t.ChatSessionID = "chat" },
		func(t *Task) { t.WakeupID = "wake" },
		func(t *Task) { t.TriggerCommentID = "comment" },
		func(t *Task) { t.IssueStateDeltaKnown = true },
		func(t *Task) { t.AutopilotRunID = "auto" },
		func(t *Task) { t.NewCommentsDeltaKnown = true },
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

func TestFreshOpeningGuidanceDecoupledFromPreload(t *testing.T) {
	repos := []RepoData{{URL: "https://github.com/multica-ai/multica"}}
	// Fresh assignment WITHOUT preloaded opening (e.g., issue already has comments)
	// must still receive repo-search batching and Antigravity guidance.
	freshNoPreload := Task{ID: "t", IssueID: "i", AgentID: "a", WorkspaceID: "w", Repos: repos}
	prompt := BuildPrompt(freshNoPreload, "antigravity")
	if !strings.Contains(prompt, "use the listed checkout command directly with --ref") {
		t.Fatalf("expected repo guidance for non-preloaded fresh assignment: %s", prompt)
	}
	if !strings.Contains(prompt, "bounded foreground run_command") {
		t.Fatalf("expected antigravity guidance for non-preloaded fresh assignment: %s", prompt)
	}

	// Resumed, comment-triggered, quick-create, and worktree runs must NOT get it.
	for _, tc := range []struct {
		name string
		task Task
		opts []PromptOption
	}{
		{"resumed", Task{ID: "t", IssueID: "i", PriorSessionID: "s", Repos: repos}, nil},
		{"resume_unavailable", Task{ID: "t", IssueID: "i", PriorSessionResumeUnavailable: true, Repos: repos}, nil},
		{"comment", Task{ID: "t", IssueID: "i", TriggerCommentID: "c", Repos: repos}, nil},
		{"quick_create", Task{ID: "t", QuickCreatePrompt: "hello", Repos: repos}, nil},
		{"worktree", freshNoPreload, []PromptOption{WithWorktreeBranch("b", "abc")}},
		{"shared_local", freshNoPreload, []PromptOption{WithSharedLocalDirectory()}},
	} {
		got := BuildPrompt(tc.task, "antigravity", tc.opts...)
		if strings.Contains(got, "bounded foreground run_command") {
			t.Errorf("%s unexpectedly received fresh opening guidance", tc.name)
		}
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
	for _, unsafe := range []Task{
		{QuickCreatePrompt: "   \n\t  "},
		{QuickCreatePrompt: "a", ParentIssueID: "p"},
		{QuickCreatePrompt: "mention://member/123"},
		{QuickCreatePrompt: "b", QuickCreateSourceContext: []byte("{}")},
	} {
		if stageQuickCreateRequest(dir, unsafe) != "" {
			t.Fatal("unexpected draft for routed or blank input")
		}
	}
}
