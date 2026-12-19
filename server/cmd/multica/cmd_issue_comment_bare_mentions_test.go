package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBareCommentMentionDiagnostics(t *testing.T) {
	const id = "22222222-2222-4222-8222-222222222222"
	for _, tc := range []struct {
		name, content string
		want          []string
	}{
		{"plain Unicode names and duplicates", "@Builder, @构建者 and @Builder.", []string{"@Builder", "@构建者"}},
		{"malformed full-width link", "@Builder（mention://agent/" + id + "）", []string{"@Builder"}},
		{"canonical links", "[@Builder](mention://agent/" + id + ") [@Team](mention://squad/" + id + ")", nil},
		{"code", "`@inline`\n\n~~~\n@fenced\n~~~\n\n    @indented", nil},
		{"other links and images", "[@GitHub](https://example.com/@path) ![@alt](image.png) <https://example.com/@path>", nil},
		{"bare URLs", "see https://example.org/issues?q=@Builder and www.example.org/search?q=@Reviewer", nil},
		{"email and packages", "name@example.com <name@example.com> @scope/package path/@file", nil},
		{"escaped text", `\@literal`, nil},
		{"mixed actionable and prose", "[@Builder](mention://agent/" + id + ") then @Reviewer", []string{"@Reviewer"}},
		{"quote and emphasis", "> **@Reviewer** please review", []string{"@Reviewer"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var report strings.Builder
			warnBareCommentMentions(&report, tc.content)
			if got := strings.Count(report.String(), "Warning:"); got != len(tc.want) {
				t.Fatalf("warnings = %d, want %d: %s", got, len(tc.want), report.String())
			}
			for _, name := range tc.want {
				if !strings.Contains(report.String(), `"`+name+`" is plain text`) {
					t.Errorf("missing diagnostic for %q: %s", name, report.String())
				}
			}
		})
	}
}

func TestCommentAddWarnsAboutBareMentionsWithoutChangingDelivery(t *testing.T) {
	const issueID = "11111111-1111-4111-8111-111111111111"
	for _, output := range []string{"table", "json"} {
		t.Run(output, func(t *testing.T) {
			const content = "Please review @Builder（mention://agent/not-an-id）"
			posts := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/api/issues/"+issueID:
					_ = json.NewEncoder(w).Encode(map[string]any{"id": issueID})
				case r.Method == http.MethodPost && r.URL.Path == "/api/issues/"+issueID+"/comments":
					posts++
					var body map[string]any
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["content"] != content {
						t.Errorf("comment content changed: %v (%v)", body, err)
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"id": "comment-1"})
				default:
					t.Errorf("unexpected API request: %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			setCLITestServerEnv(t, server.URL)
			t.Setenv("MULTICA_TASK_ID", "")
			cmd := newIssueCommentAddTestCmd()
			_ = cmd.Flags().Set("content", content)
			_ = cmd.Flags().Set("output", output)
			stderr := captureStderr(t)
			defer stderr.restore()
			stdout, err := captureStdout(t, func() error { return runIssueCommentAdd(cmd, []string{issueID}) })
			if err != nil || posts != 1 {
				t.Fatalf("comment delivery = %d posts, %v", posts, err)
			}
			if report := stderr.read(); !strings.Contains(report, "@Builder") || !strings.Contains(report, "plain text") || !strings.Contains(report, "mention://") {
				t.Fatalf("missing bare-mention diagnostic: %s", report)
			}
			if output == "table" && stdout != "" {
				t.Fatalf("table stdout changed: %q", stdout)
			}
			if output == "json" {
				var result map[string]any
				if err := json.Unmarshal([]byte(stdout), &result); err != nil || len(result) != 1 || result["id"] != "comment-1" {
					t.Fatalf("JSON stdout changed: %q (%v)", stdout, err)
				}
			}
		})
	}
}
