package daemon

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func longComment(head, tail string, middle int) string {
	half := middle / 2
	return head + strings.Repeat("log line\n", half) + "OMITTED-MIDDLE-MARKER\n" + strings.Repeat("log line\n", middle-half) + tail
}

// TestBuildCommentPromptBoundsLongTriggerComment pins GH #4754: a long
// triggering comment keeps its opening and closing text plus a pointer to the
// full comment, instead of embedding up to 65,536 characters in the prompt.
func TestBuildCommentPromptBoundsLongTriggerComment(t *testing.T) {
	t.Parallel()

	head := "HEAD-MARKER\n"
	tail := "\nTAIL-MARKER: please fix the bug above"
	content := longComment(head, tail, 4000)
	task := Task{
		IssueID:               "issue-1",
		TriggerCommentID:      "comment-trigger",
		TriggerThreadID:       "thread-root",
		TriggerCommentContent: content,
		TriggerAuthorType:     "member",
	}

	prompt := buildCommentPrompt(task, "claude")
	if !strings.Contains(prompt, "HEAD-MARKER") {
		t.Errorf("prompt lost the comment opening")
	}
	if !strings.Contains(prompt, "TAIL-MARKER: please fix the bug above") {
		t.Errorf("prompt lost the comment closing text")
	}
	if strings.Contains(prompt, "OMITTED-MIDDLE-MARKER") {
		t.Errorf("prompt still embeds the long middle of the comment")
	}
	if len(prompt) >= len(content) {
		t.Fatalf("prompt (%d bytes) was not smaller than the original comment (%d bytes)", len(prompt), len(content))
	}
	for _, want := range []string{
		"comment comment-trigger:",
		"bytes omitted",
		"multica issue comment list issue-1 --thread thread-root --full --compact --output json",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt missing %q", want)
		}
	}
}

// TestBuildCommentPromptBoundsLongCoalescedComments pins the same bound for
// folded comments, and that an exhausted budget falls back to a pointer rather
// than embedding every comment in full.
func TestBuildCommentPromptBoundsLongCoalescedComments(t *testing.T) {
	t.Parallel()

	task := Task{
		IssueID:               "issue-1",
		TriggerCommentID:      "comment-trigger",
		TriggerCommentContent: "trigger",
		TriggerAuthorType:     "member",
	}
	for i := range 6 {
		task.CoalescedComments = append(task.CoalescedComments, CoalescedCommentData{
			ID:         fmt.Sprintf("c%d", i),
			ThreadID:   fmt.Sprintf("t%d", i),
			AuthorType: "member",
			Content:    longComment(fmt.Sprintf("HEAD-%d\n", i), fmt.Sprintf("\nTAIL-%d", i), 4000),
		})
	}

	prompt := buildCommentPrompt(task, "claude")
	if !strings.Contains(prompt, "HEAD-0") || !strings.Contains(prompt, "TAIL-0") {
		t.Errorf("first folded comment should keep head and tail")
	}
	if strings.Contains(prompt, "HEAD-5") {
		t.Errorf("an exhausted-budget folded comment still embedded its body")
	}
	if len(prompt) > commentPromptBudgetBytes+8<<10 {
		t.Errorf("prompt = %d bytes, want it bounded near the %d-byte comment budget", len(prompt), commentPromptBudgetBytes)
	}
	if !strings.Contains(prompt, "Bodies of") {
		t.Errorf("prompt missing the consolidated omitted-bodies note")
	}
	if want := "multica issue comment list issue-1 --thread <thread-id> --full --compact --output json"; !strings.Contains(prompt, want) {
		t.Errorf("prompt missing consolidated pointer %q", want)
	}
}

// TestBoundCommentForPromptCutsOnRuneBoundaries makes sure a multibyte comment
// is never cut mid-character when it is truncated.
func TestBoundCommentForPromptCutsOnRuneBoundaries(t *testing.T) {
	t.Parallel()

	content := strings.Repeat("中文日志行\n", 4000)
	budget := commentPromptBudgetBytes
	got := boundCommentForPrompt("issue-1", "comment-1", "", content, &budget)
	if !utf8.ValidString(got) {
		t.Fatalf("truncated comment is not valid UTF-8")
	}
	if budget < 0 {
		t.Fatalf("budget = %d, want non-negative", budget)
	}
}

// TestBoundCommentForPromptShortCommentUnchanged makes sure ordinary comments
// are embedded verbatim.
func TestBoundCommentForPromptShortCommentUnchanged(t *testing.T) {
	t.Parallel()

	budget := commentPromptBudgetBytes
	content := "short request"
	if got := boundCommentForPrompt("issue-1", "c1", "", content, &budget); got != content {
		t.Fatalf("short comment changed: %q", got)
	}
	if budget != commentPromptBudgetBytes-len(content) {
		t.Fatalf("budget = %d, want %d", budget, commentPromptBudgetBytes-len(content))
	}
}
