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
			name: "html entity in middle of query preserved",
			in:   "详情：https://example.com/search?a=1&amp;b=2",
			want: "详情：<https://example.com/search?a=1&amp;b=2>",
		},
		{
			name: "html entity truly at end of url preserved",
			in:   "详情：https://example.com/search?a=1&amp; 和 https://example.com/search?a=1&amp;. 但普通分号剥离：https://example.com/search?a=1;",
			want: "详情：<https://example.com/search?a=1&amp;> 和 <https://example.com/search?a=1&amp;>. 但普通分号剥离：<https://example.com/search?a=1>;",
		},
		{
			name: "indented code block preserved",
			in:   "para\n\n    curl https://a.com",
			want: "para\n\n    curl https://a.com",
		},
		{
			name: "fenced code block inside list item with blank line preserved",
			in:   "- item\n\n    ```\n    curl https://a.com\n\n    wget https://b.com\n    ```",
			want: "- item\n\n    ```\n    curl https://a.com\n\n    wget https://b.com\n    ```",
		},
		{
			name: "fenced code block inside blockquote preserved while prose wrapped",
			in:   "> ~~~\n> curl https://a.com\n> ~~~\n>\n> 另见：https://b.com",
			want: "> ~~~\n> curl https://a.com\n> ~~~\n>\n> 另见：<https://b.com>",
		},
		{
			name: "reference links and definitions preserved",
			in: strings.Join([]string{
				"[https://a.com][1]",
				"",
				"[https://c.com]",
				"",
				"[https://d.com](https://e.com)",
				"",
				"[1]: https://b.com",
				"[https://c.com]: https://f.com",
			}, "\n"),
			want: strings.Join([]string{
				"[https://a.com][1]",
				"",
				"[https://c.com]",
				"",
				"[https://d.com](https://e.com)",
				"",
				"[1]: https://b.com",
				"[https://c.com]: https://f.com",
			}, "\n"),
		},
		{
			name: "raw html inline and block preserved",
			in: strings.Join([]string{
				`<a href="https://a.com">x</a>`,
				"",
				`内联 <a href="https://b.com">x</a> 与 <!-- https://c.com -->，正文：https://d.com`,
				"",
				"<div>",
				"https://e.com",
				"</div>",
			}, "\n"),
			want: strings.Join([]string{
				`<a href="https://a.com">x</a>`,
				"",
				`内联 <a href="https://b.com">x</a> 与 <!-- https://c.com -->，正文：<https://d.com>`,
				"",
				"<div>",
				"https://e.com",
				"</div>",
			}, "\n"),
		},
		{
			name: "odd backslashes before url preserved while even backslashes wrap",
			in: strings.Join([]string{
				`foo\https://a.com`,
				`foo\\https://b.com`,
				`foo\\\https://c.com`,
				`foo\\\\https://d.com`,
				`\https://e.com`,
				`\\https://f.com`,
				"hardbreak\\\nhttps://g.com",
			}, "\n"),
			want: strings.Join([]string{
				`foo\https://a.com`,
				`foo\\<https://b.com>`,
				`foo\\\https://c.com`,
				`foo\\\\<https://d.com>`,
				`\https://e.com`,
				`\\<https://f.com>`,
				"hardbreak\\\n<https://g.com>",
			}, "\n"),
		},
		{
			name: "localhost and ipv4/ipv6 hosts adjacent to cjk wrapped",
			in:   "本地：http://localhost:3000/api、IPv4：http://127.0.0.1:8080/health、IPv6：http://[::1]:8080/v1",
			want: "本地：<http://localhost:3000/api>、IPv4：<http://127.0.0.1:8080/health>、IPv6：<http://[::1]:8080/v1>",
		},
		{
			name: "urls with markdown emphasis and strikethrough markers not split",
			in:   "详情：https://example.com/foo_bar_baz、https://example.com/a*b*c、https://example.com/a~b~c 和 (https://a.com)(https://b.com)",
			want: "详情：<https://example.com/foo_bar_baz>、<https://example.com/a*b*c>、<https://example.com/a~b~c> 和 (<https://a.com>)(<https://b.com>)",
		},
		{
			name: "gfm pipe table cell wrapped without swallowing pipe or double-wrapping slack entity",
			in: strings.Join([]string{
				"| 入口 | 链接 |",
				"| --- | --- |",
				"| 局域网 | 详见：https://example.com/a |",
				"| 实体 | <https://example.com/b|点击查看> |",
				"| 代码 | `https://example.com/code` |",
			}, "\n"),
			want: strings.Join([]string{
				"| 入口 | 链接 |",
				"| --- | --- |",
				"| 局域网 | 详见：<https://example.com/a> |",
				"| 实体 | <https://example.com/b|点击查看> |",
				"| 代码 | `https://example.com/code` |",
			}, "\n"),
		},
		{
			name: "two column table row with slack entity pipe still wraps trailing bare url",
			in: strings.Join([]string{
				"| 类型 | 链接 |",
				"| --- | --- |",
				"| 实体 | <https://example.com/a|查看>（详见：https://example.com/b） |",
			}, "\n"),
			want: strings.Join([]string{
				"| 类型 | 链接 |",
				"| --- | --- |",
				"| 实体 | <https://example.com/a|查看>（详见：<https://example.com/b>） |",
			}, "\n"),
		},
		{
			name: "two column table row with pipe in inline code still wraps bare url",
			in: strings.Join([]string{
				"| 命令 | 链接 |",
				"| --- | --- |",
				"| `a | b` | 详见：https://example.com/b |",
			}, "\n"),
			want: strings.Join([]string{
				"| 命令 | 链接 |",
				"| --- | --- |",
				"| `a | b` | 详见：<https://example.com/b> |",
			}, "\n"),
		},
		{
			name: "three column table row keeps slack entity label intact",
			in: strings.Join([]string{
				"| 类型 | 链接 | 备注 |",
				"| --- | --- | --- |",
				"| 实体 | <https://example.com/a|查看 https://example.com/b> | 无 |",
			}, "\n"),
			want: strings.Join([]string{
				"| 类型 | 链接 | 备注 |",
				"| --- | --- | --- |",
				"| 实体 | <https://example.com/a|查看 https://example.com/b> | 无 |",
			}, "\n"),
		},
		{
			name: "unclosed angle bracket url not double wrapped",
			in:   "未闭合 <https://example.com/a 另见：https://example.com/b",
			want: "未闭合 <https://example.com/a 另见：<https://example.com/b>",
		},
		{
			name: "many unclosed brackets stay linear and wrap trailing url",
			in:   strings.Repeat("[", 5000) + "https://example.com/linear",
			want: strings.Repeat("[", 5000) + "<https://example.com/linear>",
		},
		{
			name: "long trailing semicolon run trimmed in linear time",
			in:   "详见：https://example.com/a?x=1&y=2" + strings.Repeat(";", 20000),
			want: "详见：<https://example.com/a?x=1&y=2>" + strings.Repeat(";", 20000),
		},
		{
			name: "numeric html entity at url end preserved",
			in:   "详见：https://example.com/?q=a&#38;",
			want: "详见：<https://example.com/?q=a&#38;>",
		},
		{
			name: "repeated invalid authority schemes stay linear",
			in:   strings.Repeat("https:///", 5000) + " 另见：https://example.com/ok",
			want: strings.Repeat("https:///", 5000) + " 另见：<https://example.com/ok>",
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
