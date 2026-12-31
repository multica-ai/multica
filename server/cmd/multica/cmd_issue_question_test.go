package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

const questionFileJSON = `{
  "questions": [{
    "id": "scope",
    "title": "Which orders should the export include?",
    "options": [
      {"id": "filtered", "label": "Current filter", "recommended": true},
      {"id": "all", "label": "All orders"}
    ]
  }]
}`

func newIssueQuestionAskTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "ask"}
	cmd.Flags().String("file", "", "")
	cmd.Flags().String("content", "", "")
	cmd.Flags().Bool("content-stdin", false, "")
	cmd.Flags().String("content-file", "", "")
	cmd.Flags().Bool("allow-external-file", false, "")
	cmd.Flags().StringArray("attachment", nil, "")
	cmd.Flags().String("parent", "", "")
	cmd.Flags().Bool("replace-pending", false, "")
	cmd.Flags().String("idempotency-key", "", "")
	cmd.Flags().String("output", "json", "")
	return cmd
}

func TestRunIssueQuestionAskPostsQuestion(t *testing.T) {
	const (
		issueID  = "11111111-1111-4111-8111-111111111111"
		taskID   = "22222222-2222-4222-8222-222222222222"
		parentID = "33333333-3333-4333-8333-333333333333"
	)
	t.Chdir(t.TempDir())
	if err := os.WriteFile("questions.json", []byte(questionFileJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("why.md", []byte("The filter decides how this is built.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var gotBody map[string]any
	var keys []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/"+issueID:
			_ = json.NewEncoder(w).Encode(map[string]any{"id": issueID, "identifier": "TST-1"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/issues/"+issueID+"/comments":
			keys = append(keys, r.Header.Get("Idempotency-Key"))
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "comment-1", "question": gotBody["question"]})
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	t.Setenv("MULTICA_TOKEN", "mat_test-token")
	t.Setenv("MULTICA_TASK_ID", taskID)

	run := func(output string) (string, string) {
		t.Helper()
		cmd := newIssueQuestionAskTestCmd()
		_ = cmd.Flags().Set("file", "questions.json")
		_ = cmd.Flags().Set("content-file", "why.md")
		_ = cmd.Flags().Set("parent", parentID)
		_ = cmd.Flags().Set("output", output)
		stderr := captureStderr(t)
		stdout, err := captureStdout(t, func() error { return runIssueQuestionAsk(cmd, []string{issueID}) })
		errOut := stderr.read()
		stderr.restore()
		if err != nil {
			t.Fatalf("runIssueQuestionAsk: %v", err)
		}
		return stdout, errOut
	}

	// The receipt must not end a multi-thread run at the first card
	// (MUL-11802): both outputs send the agent to the remaining threads first.
	stdout, errOut := run("table")
	if !strings.Contains(errOut, questionPostedNextStep) || strings.Contains(errOut, "End your turn now") {
		t.Errorf("stderr should send the agent to the remaining threads before ending, got %q", errOut)
	}
	if strings.TrimSpace(stdout) != "" {
		t.Errorf("table output should print nothing on stdout, got %q", stdout)
	}
	if gotBody["content"] != "The filter decides how this is built." || gotBody["parent_id"] != parentID {
		t.Fatalf("unexpected body: %+v", gotBody)
	}
	question, _ := gotBody["question"].(map[string]any)
	questions, _ := question["questions"].([]any)
	if len(questions) != 1 {
		t.Fatalf("question not sent: %+v", gotBody["question"])
	}
	first, _ := questions[0].(map[string]any)
	if first["type"] != "single" || first["allow_other"] != true {
		t.Errorf("question not normalized before sending: %+v", first)
	}

	stdout, errOut = run("json")
	var printed map[string]any
	if err := json.Unmarshal([]byte(stdout), &printed); err != nil {
		t.Fatalf("json output: %v (%q)", err, stdout)
	}
	if printed["next_action"] != questionNextAction || questionNextAction == "end_turn" {
		t.Errorf("json next_action = %v, want %q", printed["next_action"], questionNextAction)
	}
	if !strings.Contains(errOut, questionPostedNextStep) {
		t.Errorf("json run stderr missing next step, got %q", errOut)
	}
	if len(keys) != 2 || keys[0] == "" || keys[0] != keys[1] || !strings.HasPrefix(keys[0], "cli-question-v1:") {
		t.Fatalf("a rerun in the same run must send the same derived key, got %q", keys)
	}
}

// A question carries its own screenshots, so the text, the images and the card
// are one comment and the inbox opens at its start (MUL-12055).
func TestRunIssueQuestionAskCarriesAttachments(t *testing.T) {
	const (
		issueID     = "11111111-1111-4111-8111-111111111111"
		markdownURL = "https://app.example/api/attachments/att-1/download"
	)
	workdir := withWorkdir(t)
	for name, data := range map[string]string{
		"questions.json": questionFileJSON,
		"why.md":         "Today\n\n![Today](./today.png)\n",
		"absolute.md":    "![Today](" + workdir + "/today.png)\n",
		"today.png":      "png",
	} {
		if err := os.WriteFile(name, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var posted map[string]any
	var key string
	uploads, posts := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/"+issueID:
			_ = json.NewEncoder(w).Encode(map[string]any{"id": issueID, "identifier": "TST-1"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/"+issueID+"/comments/idempotent":
			if posted == nil || r.Header.Get("Idempotency-Key") != key {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Idempotent-Replayed", "true")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "comment-1", "question": posted["question"]})
		case r.Method == http.MethodPost && r.URL.Path == "/api/upload-file":
			uploads++
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "att-1", "filename": "today.png", "content_type": "image/png", "markdown_url": markdownURL})
		case r.Method == http.MethodPost && r.URL.Path == "/api/issues/"+issueID+"/comments":
			posts++
			key = r.Header.Get("Idempotency-Key")
			_ = json.NewDecoder(r.Body).Decode(&posted)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "comment-1", "question": posted["question"]})
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	t.Setenv("MULTICA_TOKEN", "mat_test-token")
	t.Setenv("MULTICA_TASK_ID", "22222222-2222-4222-8222-222222222222")

	run := func(contentFile string, attachments ...string) (string, error) {
		t.Helper()
		cmd := newIssueQuestionAskTestCmd()
		_ = cmd.Flags().Set("file", "questions.json")
		_ = cmd.Flags().Set("content-file", contentFile)
		_ = cmd.Flags().Set("output", "table")
		for _, path := range attachments {
			_ = cmd.Flags().Set("attachment", path)
		}
		stderr := captureStderr(t)
		defer stderr.restore()
		err := runIssueQuestionAsk(cmd, []string{issueID})
		return stderr.read(), err
	}

	if _, err := run("absolute.md"); err == nil || !strings.Contains(err.Error(), "Attach the file with `--attachment <path>`") {
		t.Fatalf("a local image that is not attached should name --attachment, got %v", err)
	}
	if _, err := run("why.md", "today.png", "missing.png"); err == nil || uploads != 0 || posts != 0 {
		t.Fatalf("a bad path must stop before any upload: err %v, uploads %d, posts %d", err, uploads, posts)
	}

	if _, err := run("why.md", "today.png"); err != nil {
		t.Fatalf("runIssueQuestionAsk: %v", err)
	}
	if want := "Today\n\n![Today](" + markdownURL + ")"; posted["content"] != want {
		t.Errorf("content = %q, want %q", posted["content"], want)
	}
	if ids, _ := posted["attachment_ids"].([]any); len(ids) != 1 || ids[0] != "att-1" {
		t.Errorf("attachment_ids = %#v, want [att-1]", posted["attachment_ids"])
	}
	if posted["question"] == nil {
		t.Error("the card must travel with its attachments")
	}

	// A rerun finds the saved question before it uploads anything.
	report, err := run("why.md", "today.png")
	if err != nil {
		t.Fatalf("rerun: %v", err)
	}
	if uploads != 1 || posts != 1 || !strings.Contains(report, "already posted") || !strings.Contains(report, questionPostedNextStep) {
		t.Errorf("rerun: uploads %d, posts %d, stderr %q; want 1, 1 and the already-posted notice", uploads, posts, report)
	}

	// An edited screenshot is a different question.
	if err := os.WriteFile("today.png", []byte("png-v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	firstKey := key
	if _, err := run("why.md", "today.png"); err != nil {
		t.Fatalf("edited rerun: %v", err)
	}
	if posts != 2 || key == firstKey {
		t.Errorf("edited file: posts %d, key changed %v; want 2 and true", posts, key != firstKey)
	}
}

func TestRunIssueQuestionAskRejectsInvalidFileBeforeSending(t *testing.T) {
	t.Chdir(t.TempDir())
	bad := strings.Replace(questionFileJSON, `{"id": "all", "label": "All orders"}`, `{"id": "filtered", "label": "Again"}`, 1)
	if err := os.WriteFile("questions.json", []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("no request expected, got %s %s", r.Method, r.URL.Path)
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	cmd := newIssueQuestionAskTestCmd()
	_ = cmd.Flags().Set("file", "questions.json")
	err := runIssueQuestionAsk(cmd, []string{"TST-1"})
	if err == nil || !strings.Contains(err.Error(), "options[1].id") {
		t.Fatalf("expected the duplicate option id to be named, got %v", err)
	}
}

func TestRunIssueQuestionAskRejectsExternalFile(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(outside+"/questions.json", []byte(questionFileJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	cmd := newIssueQuestionAskTestCmd()
	_ = cmd.Flags().Set("file", outside+"/questions.json")
	if err := runIssueQuestionAsk(cmd, []string{"TST-1"}); err == nil || !strings.Contains(err.Error(), "outside the current working directory") {
		t.Fatalf("expected the workdir guard, got %v", err)
	}
}

// A server without agent questions drops the unknown field and would post
// only the text; the CLI must say so instead of reporting success.
func TestRunIssueQuestionAskDetectsServerWithoutQuestions(t *testing.T) {
	const issueID = "11111111-1111-4111-8111-111111111111"
	t.Chdir(t.TempDir())
	if err := os.WriteFile("questions.json", []byte(questionFileJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/"+issueID:
			_ = json.NewEncoder(w).Encode(map[string]any{"id": issueID, "identifier": "TST-1"})
		case r.Method == http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "comment-1"})
		}
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	cmd := newIssueQuestionAskTestCmd()
	_ = cmd.Flags().Set("file", "questions.json")
	_ = cmd.Flags().Set("content", "context")
	stderr := captureStderr(t)
	defer stderr.restore()
	if err := runIssueQuestionAsk(cmd, []string{issueID}); err == nil || !strings.Contains(err.Error(), "does not support questions") {
		t.Fatalf("expected an unsupported-server error, got %v", err)
	}
}
