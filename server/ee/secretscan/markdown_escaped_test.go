package secretscan

import (
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/handler"
)

// The web editor serializes a plain-text underscore as \_, so a GitHub token
// typed into a comment is stored as ghp\_.... Secret scanning must still see it.
func TestMarkdownEscapedSecretInCommentIsDetected(t *testing.T) {
	escaped := strings.ReplaceAll(githubToken, "_", `\_`)

	t.Run("findInWrite", func(t *testing.T) {
		ms := findInWrite(handler.CommentWrite{Content: "token " + escaped})
		if len(ms) != 1 || ms[0].Value != githubToken {
			t.Fatalf("findInWrite(%q) = %+v, want the unescaped token", "token "+escaped, ms)
		}
	})

	t.Run("notify", func(t *testing.T) {
		e := newEnv(t)
		c := e.comment(t, e.authorID, "token "+escaped)
		if got := e.issueFindings(t, e.authorID); len(got) != 1 || got[0].CommentID != c.ID {
			t.Fatalf("author findings = %+v, want 1 for the escaped token", got)
		}
	})

	t.Run("redact", func(t *testing.T) {
		e := newEnv(t)
		e.setMode(t, ModeRedact)
		c := e.comment(t, e.authorID, "token "+escaped)
		if got := e.content(t, c.ID); strings.Contains(got, "7Hq2LmZx9VbR4tKp1sWcY8nDf3GjU6aE0oQi") {
			t.Fatalf("redact mode stored the escaped token: %q", got)
		}
	})
}
