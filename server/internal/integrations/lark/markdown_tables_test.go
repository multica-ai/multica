package lark

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
)

const testTable = "| a | b |\n| --- | --- |\n| 1 | 2 |\n"

func countMarkdownTables(markdown string) int {
	n := 0
	_ = ast.Walk(gfmTableParser.Parse(text.NewReader([]byte(markdown))), func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if _, ok := node.(*east.Table); ok && entering {
			n++
		}
		return ast.WalkContinue, nil
	})
	return n
}

func TestDowngradeExcessMarkdownTables(t *testing.T) {
	four := strings.Repeat(testTable+"\n", larkCardMaxTables)
	for _, tc := range []struct {
		name, in, want string
	}{
		{"within the limit stays native", four, four},
		{"pipes inside code do not count", four + "```\n" + testTable + "```\n", four + "```\n" + testTable + "```\n"},
		{
			"over the limit downgrades every table",
			four + testTable,
			strings.Repeat("```text\n"+testTable+"```\n\n", larkCardMaxTables) + "```text\n" + testTable + "```\n",
		},
		{
			"table inside a list item keeps the list",
			four + "- item\n  | x | y |\n  |---|---|\n",
			strings.Repeat("```text\n"+testTable+"```\n\n", larkCardMaxTables) + "- item\n  ```text\n  | x | y |\n  |---|---|\n  ```\n",
		},
		{
			"table on a list marker line",
			four + "1. | x | y |\n   |---|---|\n   | 3 | 4 |",
			strings.Repeat("```text\n"+testTable+"```\n\n", larkCardMaxTables) + "1. ```text\n   | x | y |\n   |---|---|\n   | 3 | 4 |\n   ```",
		},
		{
			"table inside a quote keeps the quote",
			four + "> | x | y |\n> |---|---|\n> | 3 | 4 |\n",
			strings.Repeat("```text\n"+testTable+"```\n\n", larkCardMaxTables) + "> ```text\n> | x | y |\n> |---|---|\n> | 3 | 4 |\n> ```\n",
		},
		{
			"CRLF line endings",
			strings.Repeat("| a |\r\n| - |\r\n\r\n", larkCardMaxTables+1),
			strings.Repeat("```text\n| a |\r\n| - |\n```\r\n\r\n", larkCardMaxTables+1),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := downgradeExcessMarkdownTables(tc.in)
			if got != tc.want {
				t.Fatalf("got:\n%s\nwant:\n%s", got, tc.want)
			}
			if n := countMarkdownTables(got); n > larkCardMaxTables {
				t.Fatalf("%d tables left, over the card limit", n)
			}
		})
	}
}

func TestMarkdownCardContentAppliesTableLimit(t *testing.T) {
	// The report in #12635 had thirteen tables and one fenced code block.
	const code = "```go\nfunc f() {}\n```"
	const chart = "![chart](https://example.com/chart.png)"
	for _, tables := range []int{4, 5, 13} {
		report := strings.Repeat("## Section\n\n"+testTable+"\n", tables) + code + "\n\n" + chart
		for _, tc := range []struct {
			images []uploadedCardImage
			want   string
		}{
			{nil, "[chart](https://example.com/chart.png)"},
			{[]uploadedCardImage{{id: "a1", url: "https://example.com/chart.png", key: "img_fake"}}, "![chart](img_fake)"},
		} {
			body, err := markdownCardContent(report, "", tc.images)
			if err != nil {
				t.Fatal(err)
			}
			var card struct {
				Body struct{ Elements []struct{ Content string } }
			}
			if err := json.Unmarshal([]byte(body), &card); err != nil {
				t.Fatal(err)
			}
			content := card.Body.Elements[0].Content
			want := tables
			if tables > larkCardMaxTables {
				want = 0
			}
			if got := countMarkdownTables(content); got != want || !strings.HasSuffix(content, code+"\n\n"+tc.want) {
				t.Fatalf("%d tables: card has %d native tables, want %d:\n%s", tables, got, want, content)
			}
		}
	}
}
