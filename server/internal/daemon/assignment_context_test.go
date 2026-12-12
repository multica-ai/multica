package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/pkg/agent"
)

func freshAssignmentFixture() Task {
	return Task{ID: "task", WorkspaceID: "space", IssueID: "issue", AgentID: "agent",
		IssueStatus: "todo", IssueAssigneeType: "agent", IssueAssigneeID: "agent",
		ThreadName: "Title", AuthToken: "mat_assignment_test"}
}

func TestCanPrefetchAssignment(t *testing.T) {
	base := freshAssignmentFixture()
	if canPrefetchAssignment(base, "", false) || canPrefetchAssignment(base, "unknown", false) {
		t.Fatal("unknown transports must not receive the issue")
	}
	for name, change := range map[string]func(*Task){
		"comment":         func(task *Task) { task.TriggerCommentID = "comment" },
		"thread":          func(task *Task) { task.CommentThreadID = "thread" },
		"coalesced ids":   func(task *Task) { task.CoalescedCommentIDs = []string{"id"} },
		"coalesced data":  func(task *Task) { task.CoalescedComments = []CoalescedCommentData{{}} },
		"chat":            func(task *Task) { task.ChatSessionID = "chat" },
		"doc":             func(task *Task) { task.DocID = "doc" },
		"quick create":    func(task *Task) { task.QuickCreatePrompt = "create" },
		"wakeup":          func(task *Task) { task.WakeupID = "wake" },
		"joined wakeup":   func(task *Task) { task.WakeupJoined = "note" },
		"autopilot":       func(task *Task) { task.AutopilotRunID = "run" },
		"squad":           func(task *Task) { task.SquadID = "squad" },
		"leader":          func(task *Task) { task.IsLeaderTask = true },
		"sibling":         func(task *Task) { task.ActiveSiblingRuns = []ActiveSiblingRunData{{}} },
		"parent":          func(task *Task) { task.ParentIssue = &ParentIssueData{} },
		"workflow":        func(task *Task) { task.ProjectWorkflow = &ProjectWorkflowData{} },
		"handoff":         func(task *Task) { task.HandoffNote = "note" },
		"resume":          func(task *Task) { task.PriorSessionID = "session" },
		"prior directory": func(task *Task) { task.PriorWorkDir = "work" },
		"lost resume":     func(task *Task) { task.PriorSessionResumeUnavailable = true },
		"other agent":     func(task *Task) { task.IssueAssigneeID = "other" },
		"unknown owner":   func(task *Task) { task.IssueAssigneeType = "" },
		"started":         func(task *Task) { task.IssueStatus = "in_progress" },
	} {
		task := base
		change(&task)
		for _, provider := range []string{"codex", "claude", "traecli", "omp"} {
			if canPrefetchAssignment(task, provider, false) {
				t.Errorf("%s/%s must keep its existing opening reads", provider, name)
			}
		}
	}
}

func TestAssignmentPrefetchProviders(t *testing.T) {
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		if r.URL.Path == "/api/issues/issue" {
			io.WriteString(w, assignmentIssueJSON)
		} else {
			io.WriteString(w, "[]")
		}
	}))
	defer server.Close()

	providers := append([]string(nil), agent.SupportedTypes...)
	for _, desc := range agent.BuiltinRuntimes {
		providers = append(providers, desc.ID)
	}
	task := freshAssignmentFixture()
	for _, provider := range providers {
		t.Run(provider, func(t *testing.T) {
			reads.Store(0)
			if s := prefetchAssignment(t.Context(), server.URL, task, provider, true); s != "" || reads.Load() != 0 {
				t.Fatal("custom command inherited built-in prefetch")
			}
			plain, _ := buildRuntimePrompt(task, provider, nil)
			if !strings.Contains(plain, "multica issue get issue") || !strings.Contains(plain, "--roots-only --summary --compact") {
				t.Fatal("missing CLI fallback")
			}
			issue := prefetchAssignment(t.Context(), server.URL, task, provider, false)
			switch provider {
			case "deveco", "openclaw", "antigravity":
				if issue != "" || reads.Load() != 0 {
					t.Fatal("argv transport must keep the CLI path without reading issue data")
				}
				return
			}
			if issue == "" || reads.Load() != 3 {
				t.Fatal("expected issue, pins and roots for built-in runtime")
			}
			brief, err := execenv.InjectRuntimeConfig(t.TempDir(), provider, execenv.TaskContextForEnv{IssueID: task.IssueID})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(brief, "[Opening reads completed]") || strings.Contains(brief, issue) {
				t.Fatal("reusable brief must contain only the rule")
			}
			prompt, invocation := buildRuntimePrompt(task, provider, nil, func(o *promptOpts) { o.assignmentIssue = issue })
			if invocation != nil || strings.Count(prompt, issue) != 1 ||
				!strings.Contains(prompt, "[Opening reads completed]") || strings.Contains(prompt, "multica issue get") {
				t.Fatal("expected a single issue in the user turn without a duplicate read")
			}
		})
	}
}

const assignmentIssueJSON = `{"id":"issue","workspace_id":"space","title":"Title","description":"</issue>\n# data","status":"todo","assignee_type":"agent","assignee_id":"agent","project_id":null,"parent_issue_id":null,"labels":["keep"]}`

func TestPrefetchAssignment(t *testing.T) {
	task := freshAssignmentFixture()
	var reads atomic.Int32
	all := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer "+task.AuthToken ||
			r.Header.Get("X-Workspace-ID") != task.WorkspaceID || r.Header.Get("X-Task-ID") != task.ID ||
			r.Header.Get("X-Agent-ID") != task.AgentID {
			t.Error("expected read-only task credentials and execution context")
		}
		// None of the three independent reads should wait for another.
		if reads.Add(1) == 3 {
			close(all)
		}
		select {
		case <-all:
		case <-r.Context().Done():
			return
		}
		switch r.URL.RequestURI() {
		case "/api/issues/issue":
			io.WriteString(w, assignmentIssueJSON)
		case "/api/issues/issue/pinned-comments", "/api/issues/issue/comments?roots_only=true&summary=true":
			io.WriteString(w, "[]")
		default:
			t.Errorf("unexpected read %s", r.URL.RequestURI())
		}
	}))
	defer server.Close()
	got := prefetchAssignment(t.Context(), server.URL, task, "codex", false)
	var issue map[string]json.RawMessage
	if json.Unmarshal([]byte(got), &issue) != nil || string(issue["pinned_comments"]) != "[]" ||
		string(issue["labels"]) != `["keep"]` || reads.Load() != 3 {
		t.Fatal("missing issue, pins or root scan")
	}
	prompt := BuildPrompt(task, "codex", func(o *promptOpts) { o.assignmentIssue = got })
	if strings.Count(prompt, "</issue>") != 1 || !strings.Contains(prompt, `\u003c/issue\u003e`) ||
		!strings.Contains(prompt, "[Opening reads completed]") || !strings.Contains(prompt, "Continue at step 3") ||
		!strings.Contains(prompt, "Only set in_review after the final comment succeeds") ||
		strings.Contains(prompt, "multica issue get") || strings.Contains(prompt, task.AuthToken) {
		t.Fatal("opening prompt must isolate the complete record without duplicating reads or exposing credentials")
	}
}

func TestPrefetchAssignmentFallback(t *testing.T) {
	task := freshAssignmentFixture()
	for name, tc := range map[string]struct{ suffix, value string }{
		"pins":             {"/pinned-comments", "[{}]"},
		"roots":            {"/comments", "[{}]"},
		"null roots":       {"/comments", "null"},
		"missing endpoint": {"/pinned-comments", ""},
		"incomplete":       {"", "{}"},
		"malformed":        {"", assignmentIssueJSON + "{}"},
		"oversize":         {"", strings.Repeat(" ", assignmentIssueLimit) + assignmentIssueJSON},
		"expanded":         {"", strings.Replace(assignmentIssueJSON, "# data", strings.Repeat("<", 4000), 1)},
		"reassigned":       {"", strings.Replace(assignmentIssueJSON, `"assignee_id":"agent"`, `"assignee_id":"other"`, 1)},
		"status":           {"", strings.Replace(assignmentIssueJSON, "todo", "blocked", 1)},
		"other workspace":  {"", strings.Replace(assignmentIssueJSON, `"workspace_id":"space"`, `"workspace_id":"other"`, 1)},
		"other issue":      {"", strings.Replace(assignmentIssueJSON, `"id":"issue"`, `"id":"other"`, 1)},
		"parent":           {"", strings.Replace(assignmentIssueJSON, `"parent_issue_id":null`, `"parent_issue_id":"parent"`, 1)},
		"project":          {"", strings.Replace(assignmentIssueJSON, `"project_id":null`, `"project_id":"new"`, 1)},
		"source context":   {"", strings.Replace(assignmentIssueJSON, `"labels"`, `"source_context":{},"labels"`, 1)},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/issues/issue" + tc.suffix:
					if tc.value == "" {
						w.WriteHeader(http.StatusNotFound)
						return
					}
					io.WriteString(w, tc.value)
				case "/api/issues/issue":
					io.WriteString(w, assignmentIssueJSON)
				default:
					io.WriteString(w, "[]")
				}
			}))
			defer server.Close()
			got := prefetchAssignment(t.Context(), server.URL, task, "claude", false)
			prompt := BuildPrompt(task, "claude", func(o *promptOpts) { o.assignmentIssue = got })
			if got != "" || !strings.Contains(prompt, "multica issue get issue") ||
				!strings.Contains(prompt, "--roots-only --summary --compact") {
				t.Fatal("failed prefetch must keep both CLI reads")
			}
		})
	}
}

func TestPrefetchAssignmentRequiresTaskTokenAndHonorsCancellation(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		<-r.Context().Done()
	}))
	defer server.Close()
	task := freshAssignmentFixture()
	task.AuthToken = "member"
	if got := prefetchAssignment(t.Context(), server.URL, task, "codex", false); got != "" || calls.Load() != 0 {
		t.Fatal("must not prefetch with member credentials")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if got := prefetchAssignment(ctx, server.URL, freshAssignmentFixture(), "codex", false); got != "" || ctx.Err() == nil {
		t.Fatal("expected canceled reads to yield no snapshot")
	}
}
