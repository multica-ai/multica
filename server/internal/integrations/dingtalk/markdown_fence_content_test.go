package dingtalk

import (
	"strings"
	"testing"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

func TestChunkMarkdownKeepsFenceLikeCodeLines(t *testing.T) {
	for _, literal := range []string{"```go", "``` trailing text", "````python", "    ```", "\t```", "\u00a0```", "```\u00a0"} {
		t.Run(literal, func(t *testing.T) {
			line := strings.Repeat("value ", 80) + "\n"
			code := literal + "\n" + strings.Repeat(line, 40)
			body := "```markdown\n" + code + "```\nAfter the example.\n"
			chunks := chunkMarkdown(body)
			if len(chunks) < 2 {
				t.Fatal("expected the example to span multiple messages")
			}
			var actual strings.Builder
			for _, chunk := range chunks {
				if len(chunk) > markdownByteBudget {
					t.Fatalf("chunk is %d bytes", len(chunk))
				}
				source := []byte(chunk)
				doc := goldmark.DefaultParser().Parse(text.NewReader(source))
				_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
					if fence, ok := n.(*ast.FencedCodeBlock); ok && entering {
						// Each synthetic closing fence adds a separating blank line.
						actual.WriteString(strings.TrimRight(string(fence.Lines().Value(source)), "\n") + "\n")
					}
					return ast.WalkContinue, nil
				})
			}
			if actual.String() != code {
				t.Fatalf("fence-like content did not stay in the code blocks: got %d bytes, want %d", actual.Len(), len(code))
			}
		})
	}
}

func TestBlankChunkKeepsFenceLikeCodeContent(t *testing.T) {
	for _, literal := range []string{"```go", "``` text", "````python", "    ```", "\t```", "\u00a0```", "```\u00a0"} {
		if isBlankChunk("```markdown\n" + literal + "\n```") {
			t.Errorf("a code block containing %q is not blank", literal)
		}
	}
	for _, empty := range []string{"", " \n", "```go\n```", "```go\n\n```\n```text\n```"} {
		if !isBlankChunk(empty) {
			t.Errorf("empty block %q should stay blank", empty)
		}
	}
}

func TestClosingFenceLine(t *testing.T) {
	for _, line := range []string{"```", "````", "```````", " ```", "   ```\t ", "```\r\n"} {
		if !isClosingFenceLine(line) {
			t.Errorf("valid closing fence rejected: %q", line)
		}
	}
	for _, line := range []string{"", "``", "```go", "``` text", "````python", "    ```", "\t```", " \t```", "\u00a0```", "```\u00a0", "```\u2003", "~~~"} {
		if isClosingFenceLine(line) {
			t.Errorf("code content interpreted as closing fence: %q", line)
		}
	}
}
