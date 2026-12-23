package daemon

import (
	"strings"
	"testing"
)

func TestBuildPromptDocCommentNamesDiscussionAndReplyCommand(t *testing.T) {
	t.Parallel()

	task := Task{
		ID: "task-1", AgentID: "agent-1",
		DocID: "doc-1", DocThreadID: "thread-1", DocCommentID: "comment-2",
		DocTitle:             "Launch plan",
		DocThreadQuote:       "We ship on Friday.",
		DocCommentContent:    "Can you move this to Monday?\nAnd say why.",
		DocCommentAuthorName: "Bohan",
	}
	prompt := BuildPrompt(task, "claude")
	for _, want := range []string{
		`"Launch plan"`,
		"> We ship on Friday.",
		"[NEW COMMENT] Bohan",
		"> Can you move this to Monday?\n> And say why.",
		"multica doc get doc-1 --output content",
		"multica doc comment list doc-1 --thread thread-1 --output json",
		"multica doc comment add doc-1 --parent thread-1 --content-file ./reply.md --output table && rm ./reply.md",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "multica issue") {
		t.Fatalf("doc prompt must not send the agent to issue commands:\n%s", prompt)
	}
	// Rules that hold for every turn live once in the brief
	// (writeWorkflowDocComment, Output); the per-turn prompt carries only what
	// changes per turn.
	for _, stable := range []string{"doc's history", "left to people", "progress updates", "multica doc edit", "multica doc update"} {
		if strings.Contains(prompt, stable) {
			t.Fatalf("doc prompt repeats the brief's stable rule %q:\n%s", stable, prompt)
		}
	}

	task.DocCommentContent = ""
	if prompt := BuildPrompt(task, "claude"); !strings.Contains(prompt, "has been deleted") {
		t.Fatalf("prompt for a deleted trigger should say so:\n%s", prompt)
	}

	task.DocThreadQuote = ""
	task.DocCommentContent = "Expand section 3 with pricing tiers."
	docLevelPrompt := BuildPrompt(task, "claude")
	if !strings.Contains(docLevelPrompt, "document-level discussion") {
		t.Fatalf("prompt for a document-level discussion should state its scope:\n%s", docLevelPrompt)
	}
	if strings.Contains(docLevelPrompt, "about this text in the doc") {
		t.Fatalf("document-level prompt must not claim a text anchor:\n%s", docLevelPrompt)
	}
}
