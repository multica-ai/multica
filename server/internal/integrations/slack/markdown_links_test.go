package slack

import (
	"strings"
	"testing"
)

func TestNormalizeSlackMarkdownLinks(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "empty string",
			in:   "",
			want: "",
		},
		{
			name: "no urls unchanged",
			in:   "普通中文回复：**加粗**、`code`、[link](mailto:a@b.com)",
			want: "普通中文回复：**加粗**、`code`、[link](mailto:a@b.com)",
		},
		{
			name: "cjk colon before bare http url with port and query",
			in:   "局域网（可评论）：http://192.168.0.236:28490/s/abc?path=%2Fdocument%2F123",
			want: "局域网（可评论）：<http://192.168.0.236:28490/s/abc?path=%2Fdocument%2F123>",
		},
		{
			name: "cjk colon before bare https url",
			in:   "给 AI 只读：https://foo.trycloudflare.com/s/xyz/ai?path=%2Fdoc%2F1",
			want: "给 AI 只读：<https://foo.trycloudflare.com/s/xyz/ai?path=%2Fdoc%2F1>",
		},
		{
			name: "cjk parentheses around bare url",
			in:   "参考（https://example.com/a）",
			want: "参考（<https://example.com/a>）",
		},
		{
			name: "cjk colon and ideographic full stop",
			in:   "详见：https://example.com/a。",
			want: "详见：<https://example.com/a>。",
		},
		{
			name: "multiple bare urls separated by cjk enumeration comma",
			in:   "链接1：https://a.com/x、链接2：https://b.com/y",
			want: "链接1：<https://a.com/x>、链接2：<https://b.com/y>",
		},
		{
			name: "all trailing cjk punctuation excluded",
			in: strings.Join([]string{
				"句号：https://ex.com/1。",
				"顿号：https://ex.com/2、下一个",
				"逗号：https://ex.com/3，继续",
				"分号：https://ex.com/4；继续",
				"冒号：https://ex.com/5：说明",
				"叹号：https://ex.com/6！",
				"问号：https://ex.com/7？",
				"圆括号：https://ex.com/8）",
				"方头括号：https://ex.com/9】",
				"书名号：https://ex.com/10》",
				"单引号角：https://ex.com/11」",
				"双引号角：https://ex.com/12』",
				"双引号：https://ex.com/13”",
				"单引号：https://ex.com/14’",
			}, "\n"),
			want: strings.Join([]string{
				"句号：<https://ex.com/1>。",
				"顿号：<https://ex.com/2>、下一个",
				"逗号：<https://ex.com/3>，继续",
				"分号：<https://ex.com/4>；继续",
				"冒号：<https://ex.com/5>：说明",
				"叹号：<https://ex.com/6>！",
				"问号：<https://ex.com/7>？",
				"圆括号：<https://ex.com/8>）",
				"方头括号：<https://ex.com/9>】",
				"书名号：<https://ex.com/10>》",
				"单引号角：<https://ex.com/11>」",
				"双引号角：<https://ex.com/12>』",
				"双引号：<https://ex.com/13>”",
				"单引号：<https://ex.com/14>’",
			}, "\n"),
		},
		{
			name: "ascii trailing punctuation stripped while balanced parens preserved",
			in:   "See (https://en.wikipedia.org/wiki/Foo_(bar)), https://example.com/a?a=1&b=%2F2#sec; and https://example.com/end.",
			want: "See (<https://en.wikipedia.org/wiki/Foo_(bar)>), <https://example.com/a?a=1&b=%2F2#sec>; and <https://example.com/end>.",
		},
		{
			name: "markdown emphasis wrapping bare url",
			in:   "**详见：https://example.com/a** 和 ~~https://example.com/b~~",
			want: "**详见：<https://example.com/a>** 和 ~~<https://example.com/b>~~",
		},
		{
			name: "markdown table cell keeps pipe delimiter",
			in:   "| 入口 | 详见：https://example.com/a |",
			want: "| 入口 | 详见：<https://example.com/a> |",
		},
		{
			name: "existing markdown links and images preserved",
			in:   "查看 [Foo (bar)](https://en.wikipedia.org/wiki/Foo_(bar))、![图](https://img.example.com/a.png)、[![嵌套](https://img.example.com/b.png)](https://example.com/c) 和 [quoted](<https://example.com/a (1)> \"t\")",
			want: "查看 [Foo (bar)](https://en.wikipedia.org/wiki/Foo_(bar))、![图](https://img.example.com/a.png)、[![嵌套](https://img.example.com/b.png)](https://example.com/c) 和 [quoted](<https://example.com/a (1)> \"t\")",
		},
		{
			name: "plain square bracket label followed by bare url",
			in:   "[测试链接]：https://example.com/a",
			want: "[测试链接]：<https://example.com/a>",
		},
		{
			name: "existing angle autolinks and slack entities preserved",
			in:   "<https://example.com/a> <https://example.com/b|查看 https://c.com> <@U12345> <#C12345> <!subteam^S12345> 另见：https://d.com",
			want: "<https://example.com/a> <https://example.com/b|查看 https://c.com> <@U12345> <#C12345> <!subteam^S12345> 另见：<https://d.com>",
		},
		{
			name: "inline code single and multi backticks preserved",
			in:   "行内 `http://127.0.0.1:27319/api` 与 `` `https://example.com/inner` `` 不动；正文：https://example.com/outer",
			want: "行内 `http://127.0.0.1:27319/api` 与 `` `https://example.com/inner` `` 不动；正文：<https://example.com/outer>",
		},
		{
			name: "unclosed backtick does not swallow following bare url",
			in:   "误打一个 ` 反引号\n\n下一段：https://example.com/after",
			want: "误打一个 ` 反引号\n\n下一段：<https://example.com/after>",
		},
		{
			name: "fenced code blocks backtick tilde nested fences preserved",
			in: strings.Join([]string{
				"前面：https://example.com/before",
				"````markdown",
				"```go",
				"// https://example.com/inside-nested-backtick",
				"```",
				"````",
				"   ~~~bash",
				"curl https://example.com/inside-tilde",
				"   ~~~",
				"后面：https://example.com/after",
			}, "\n"),
			want: strings.Join([]string{
				"前面：<https://example.com/before>",
				"````markdown",
				"```go",
				"// https://example.com/inside-nested-backtick",
				"```",
				"````",
				"   ~~~bash",
				"curl https://example.com/inside-tilde",
				"   ~~~",
				"后面：<https://example.com/after>",
			}, "\n"),
		},
		{
			name: "unclosed fence protects rest of message",
			in:   "```text\n详见：https://example.com/in-unclosed-fence",
			want: "```text\n详见：https://example.com/in-unclosed-fence",
		},
		{
			name: "placeholder and non-standalone schemes left unchanged",
			in:   "示例：`：https://...` 或文字 `https://...` 以及 git+https://github.com/org/repo.git 与 https://... 占位",
			want: "示例：`：https://...` 或文字 `https://...` 以及 git+https://github.com/org/repo.git 与 https://... 占位",
		},
		{
			name: "html entity at end of query preserved",
			in:   "详情：https://example.com/search?a=1&amp;b=2",
			want: "详情：<https://example.com/search?a=1&amp;b=2>",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := normalizeSlackMarkdownLinks(tc.in); got != tc.want {
				t.Errorf("normalizeSlackMarkdownLinks(%q)\n got=%q\nwant=%q", tc.in, got, tc.want)
			}
		})
	}
}

func TestNormalizeSlackMarkdownLinks_WithFormatMrkdwnFallback(t *testing.T) {
	in := "**链接**：https://example.com/a_b?x=1&y=2、参考（http://192.168.0.236:28490/s/abc）"
	normalized := normalizeSlackMarkdownLinks(in)
	wantNormalized := "**链接**：<https://example.com/a_b?x=1&y=2>、参考（<http://192.168.0.236:28490/s/abc>）"
	if normalized != wantNormalized {
		t.Fatalf("normalized = %q, want %q", normalized, wantNormalized)
	}

	fallback := formatMrkdwn(normalized)
	wantFallback := "*链接*：<https://example.com/a_b?x=1&y=2>、参考（<http://192.168.0.236:28490/s/abc>）"
	if fallback != wantFallback {
		t.Fatalf("formatMrkdwn(normalized) = %q, want %q", fallback, wantFallback)
	}
	if strings.Contains(fallback, "&lt;http") || strings.Contains(fallback, "&gt;") {
		t.Fatalf("fallback must not escape autolink angle brackets: %q", fallback)
	}
}
