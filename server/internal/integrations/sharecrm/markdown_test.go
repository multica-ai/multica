package sharecrm

import (
	"strings"
	"testing"
)

func TestStripMarkdown_RichCases(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "preserves snake_case identifiers and URL underscores",
			in:   "Check `my_var_name` and foo_bar_baz at https://example.com/foo_bar_baz",
			want: "Check my_var_name and foo_bar_baz at https://example.com/foo_bar_baz",
		},
		{
			name: "fenced code block stays verbatim",
			in:   "Run:\n```go\nfunc foo_bar() { _ = 1 }\n```",
			want: "Run:\n\nfunc foo_bar() { _ = 1 }",
		},
		{
			name: "lists headings and blockquote",
			in:   "## Title\n\n- one\n- two\n\n> quoted line",
			want: "Title\n\n- one\n- two\n\n> quoted line",
		},
		{
			name: "unresolved mention link keeps label",
			in:   "Assigned to [@Alice](mention://member/abc) on [MUL-12](https://app.multica.ai/ws/issues/MUL-12)",
			want: "Assigned to @Alice on MUL-12 (https://app.multica.ai/ws/issues/MUL-12)",
		},
		{
			name: "table renders rows",
			in:   "| A | B |\n|---|---|\n| 1 | 2 |",
			want: "A | B\n1 | 2",
		},
		{
			name: "multi-paragraph list item preserves paragraph breaks",
			in:   "1. First\n\n   Second\n\n   Third",
			want: "1. First\n\n  Second\n\n  Third",
		},
		{
			name: "list item with code block followed by paragraph",
			in:   "- Step 1\n\n  ```sh\n  echo hi\n  ```\n\n  Done",
			want: "- Step 1\n\necho hi\n\n  Done",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := stripMarkdown(tc.in)
			if strings.TrimSpace(got) != tc.want {
				t.Fatalf("got:\n%q\nwant:\n%q", got, tc.want)
			}
		})
	}
}
