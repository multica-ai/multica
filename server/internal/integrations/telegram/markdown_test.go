package telegram

import (
	"encoding/xml"
	"html"
	"io"
	"strings"
	"testing"
	"time"
)

// strictHTML spells what Telegram's HTML leaves open the way XML wants it.
var strictHTML = strings.NewReplacer("<br>", "<br/>", "<table bordered striped>", "<table>")

func assertValidTelegramHTML(t *testing.T, rendered string) {
	t.Helper()
	dec := xml.NewDecoder(strings.NewReader("<root>" + strictHTML.Replace(rendered) + "</root>"))
	dec.Entity = map[string]string{"nbsp": "\u00a0"}
	var stack []string
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("invalid Telegram HTML %q: %v", rendered, err)
		}
		switch el := tok.(type) {
		case xml.StartElement:
			name := el.Name.Local
			parent := ""
			if len(stack) > 0 {
				parent = stack[len(stack)-1]
			}
			switch name {
			case "root":
			case "blockquote":
				if len(stack) != 1 {
					t.Fatalf("<blockquote> inside <%s> in %q", parent, rendered)
				}
			case "p", "pre", "table":
				if parent != "root" && parent != "blockquote" {
					t.Fatalf("<%s> inside <%s> in %q", name, parent, rendered)
				}
			case "tr":
				if parent != "table" {
					t.Fatalf("<tr> inside <%s> in %q", parent, rendered)
				}
			case "th", "td":
				if parent != "tr" {
					t.Fatalf("<%s> inside <%s> in %q", name, parent, rendered)
				}
			case "b", "i", "s", "a", "code", "br":
				if parent == "root" || parent == "blockquote" || parent == "table" || parent == "tr" {
					t.Fatalf("<%s> outside a paragraph or a cell in %q", name, rendered)
				}
				if parent == "code" {
					t.Fatalf("nested tag <%s> inside <code> in %q", name, rendered)
				}
				if parent == "pre" && name != "code" {
					t.Fatalf("nested tag <%s> inside <pre> in %q", name, rendered)
				}
				if name == "a" {
					for _, ancestor := range stack {
						if ancestor == "a" {
							t.Fatalf("nested <a> inside <a> in %q", rendered)
						}
					}
				}
				if name == "code" {
					for _, attr := range el.Attr {
						if attr.Name.Local == "class" && strings.ContainsAny(attr.Value, " \t\r\n") {
							t.Fatalf("code class attribute contains whitespace %q in %q", attr.Value, rendered)
						}
					}
				}
			default:
				t.Fatalf("unexpected tag <%s> in %q", name, rendered)
			}
			stack = append(stack, name)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		}
	}
}

func TestFormatHTMLStrictNestingAndEdgeCases(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "bold italic triple stars nests cleanly",
			in:   "***bold italic***",
			want: "<p><b><i>bold italic</i></b></p>",
		},
		{
			name: "italic nested inside bold closing together",
			in:   "**bold *and italic***",
			want: "<p><b>bold <i>and italic</i></b></p>",
		},
		{
			name: "bold nested inside italic closing together",
			in:   "*italic **and bold***",
			want: "<p><i>italic <b>and bold</b></i></p>",
		},
		{
			name: "bold closing inside italic opening together",
			in:   "***bold** and italic*",
			want: "<p><i><b>bold</b> and italic</i></p>",
		},
		{
			name: "italic closing inside bold opening together",
			in:   "***italic* and bold**",
			want: "<p><b><i>italic</i> and bold</b></p>",
		},
		{
			name: "crossing bold and strikethrough stays validly nested",
			in:   "**bold ~~both** strike~~",
			want: "<p><b>bold ~~both</b> strike~~</p>",
		},
		{
			name: "crossing italic and strikethrough stays validly nested",
			in:   "*italic ~~both* strike~~",
			want: "<p><i>italic ~~both</i> strike~~</p>",
		},
		{
			name: "space-surrounded asterisks are not italic",
			in:   "2 * 3 * 4 = 24",
			want: "<p>2 * 3 * 4 = 24</p>",
		},
		{
			name: "markdown link with balanced parentheses in URL",
			in:   "[Go](https://en.wikipedia.org/wiki/Go_(programming_language))",
			want: `<p><a href="https://en.wikipedia.org/wiki/Go_(programming_language)">Go</a></p>`,
		},
		{
			name: "markdown link with inline code and bold inside label",
			in:   "[**read** `doc`](https://example.com/a)",
			want: `<p><a href="https://example.com/a"><b>read</b> <code>doc</code></a></p>`,
		},
		{
			name: "multi-backtick inline code preserves inner backticks",
			in:   "use ``a `b` c`` here",
			want: "<p>use <code>a `b` c</code> here</p>",
		},
		{
			name: "inline triple-backtick code span does not open fenced block",
			in:   "```foo``` and **bold**",
			want: "<p><code>foo</code> and <b>bold</b></p>",
		},
		{
			name: "four-backtick fence preserves inner triple-backtick fence",
			in:   "````markdown\n```go\nx < 1\n```\n````\nafter **bold**",
			want: "<pre><code class=\"language-markdown\">```go\nx &lt; 1\n```</code></pre><p>after <b>bold</b></p>",
		},
		{
			name: "closing fence with info string stays inside code block",
			in:   "```\n```go\n```\nafter",
			want: "<pre>```go</pre><p>after</p>",
		},
		{
			name: "fence info string uses first language token only",
			in:   "```go title=\"main.go\"\nx < 1\n```",
			want: `<pre><code class="language-go">x &lt; 1</code></pre>`,
		},
		{
			name: "tilde code fence renders pre block",
			in:   "~~~sh\necho a & b\n~~~",
			want: `<pre><code class="language-sh">echo a &amp; b</code></pre>`,
		},
		{
			name: "unterminated fence closes cleanly mid-stream",
			in:   "```go\nfmt.Println(1 < 2)",
			want: `<pre><code class="language-go">fmt.Println(1 &lt; 2)</code></pre>`,
		},
		{
			name: "CRLF input leaves no carriage returns in HTML",
			in:   "# Title\r\n- **item**\r\n```go\r\nx := 1\r\n```\r\n",
			want: "<p><b>Title</b><br>• <b>item</b></p><pre><code class=\"language-go\">x := 1</code></pre>",
		},
		{
			name: "literal placeholder-like strings do not collide with code or link spans",
			in:   "before \x00CODE\x00 \x00LINK\x00 and `real` and [x](https://e.co)",
			want: "<p>before \x00CODE\x00 \x00LINK\x00 and <code>real</code> and <a href=\"https://e.co\">x</a></p>",
		},
		{
			name: "bold containing code span with stars stays balanced",
			in:   "**bold `x ** y` end**",
			want: "<p><b>bold <code>x ** y</code> end</b></p>",
		},
		{
			name: "unclosed inner italic does not break enclosing bold",
			in:   "**bold *unclosed**",
			want: "<p><b>bold *unclosed</b></p>",
		},
		{
			name: "unclosed inner bold does not break enclosing italic",
			in:   "*italic **unclosed*",
			want: "<p><i>italic **unclosed</i></p>",
		},
		{
			name: "crossing strikethrough and bold stays validly nested",
			in:   "~~strike **cross~~ bold**",
			want: "<p><s>strike **cross</s> bold**</p>",
		},
		{
			name: "angle-bracketed link URL with spaces",
			in:   "[doc](<https://example.com/a b>)",
			want: `<p><a href="https://example.com/a%20b">doc</a></p>`,
		},
		{
			name: "link label containing code span with closing bracket",
			in:   "[`a]b`](https://example.com)",
			want: `<p><a href="https://example.com"><code>a]b</code></a></p>`,
		},
		{
			name: "nested markdown link inside link label does not emit nested anchor tags",
			in:   "[see [inner](https://a.example)](https://b.example)",
			want: `<p><a href="https://b.example">see [inner](https://a.example)</a></p>`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := formatHTML(tc.in)
			if !strings.Contains(tc.in, "\x00") {
				assertValidTelegramHTML(t, got)
			}
			if got != tc.want {
				t.Errorf("formatHTML(%q)\n got: %q\nwant: %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestFormatHTMLUnderscoreItalics(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"whole line", "_Posted by an agent._", "<i>Posted by an agent.</i>"},
		{"one word and a full stop", "this is _very_ slow, _really_.", "this is <i>very</i> slow, <i>really</i>."},
		{"in brackets and quotes", `(_a_) "_b_"`, "(<i>a</i>) &#34;<i>b</i>&#34;"},
		{"beside Chinese punctuation", "说明：_重点_。", "说明：<i>重点</i>。"},
		{"around a name with an underscore", "_see user_id first_", "<i>see user_id first</i>"},
		{"around bold, code and a link", "_a **b** `c_d` [e_f](https://example.com/_g_)_",
			`<i>a <b>b</b> <code>c_d</code> <a href="https://example.com/_g_">e_f</a></i>`},
		{"inside bold", "**a _b_ c** *d*", "<b>a <i>b</i> c</b> <i>d</i>"},
		{"inside a link label", "[_a_ b](https://example.com)", `<a href="https://example.com"><i>a</i> b</a>`},
		{"nearest opener wins", "_id and _x_", "_id and <i>x</i>"},
		{"crossing bold stays as text", "**a _b** c_", "<b>a _b</b> c_"},
		{"heading and bullet", "# _a_\n- _b_", "<b><i>a</i></b><br>• <i>b</i>"},

		{"snake case", "set user_id and max_run_count", "set user_id and max_run_count"},
		{"leading underscores", "for _, x := range y and _private", "for _, x := range y and _private"},
		{"dunder names", "__init__.py and src/__tests__/a.ts", "__init__.py and src/__tests__/a.ts"},
		{"paths and URLs", "/_next_/a https://example.com/_a_/b?c=_d_", "/_next_/a https://example.com/_a_/b?c=_d_"},
		{"file names", "_a_.py _b_/c", "_a_.py _b_/c"},
		{"code", "`_a_`", "<code>_a_</code>"},
		{"escaped", `\_a\_`, `\_a\_`},
		{"spaces inside", "_ a _ and ____", "_ a _ and ____"},
		{"brackets in a URL", "https://example.com/(_draft_)/a", "https://example.com/(_draft_)/a"},
		{"brackets in a path", "app/(_auth_)/page.tsx and (_auth_)/page.tsx", "app/(_auth_)/page.tsx and (_auth_)/page.tsx"},
		{"opener before a URL", "_id 对应 https://example.com/_id_", "_id 对应 https://example.com/_id_"},
		{"after a path and Chinese punctuation", "见 src/a.ts，_注意_", "见 src/a.ts，<i>注意</i>"},
		{"path opener with a later name", "_data/users.yml 中的字段 class_", "_data/users.yml 中的字段 class_"},
		{"path closer with a later name", "(_auth_)/page.tsx 中的 class_", "(_auth_)/page.tsx 中的 class_"},
		// Known limits: text right after a closing mark, or a word with a
		// slash, stays as typed rather than risk changing a name or path.
		{"text right after a closing mark", "(_a_)b (_重点_)请注意", "(_a_)b (_重点_)请注意"},
		{"slash inside italics", "_CI/CD_ and _I/O_", "_CI/CD_ and _I/O_"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := formatHTML(tc.in)
			assertValidTelegramHTML(t, got)
			if want := "<p>" + tc.want + "</p>"; got != want {
				t.Errorf("formatHTML(%q)\n got %q\nwant %q", tc.in, got, want)
			}
		})
	}
}

// Telegram cannot place an image or a file card inside a text message, so both
// snippets become a link named after the image or file.
func TestFormatHTMLImageAndFileSnippets(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "image becomes a link without the mark",
			in:   "See ![login page](https://x.com/a.png) first",
			want: `See <a href="https://x.com/a.png">login page</a> first`,
		},
		{
			name: "file card becomes a link without the mark",
			in:   "!file[report.pdf](https://x.com/r.pdf)",
			want: `<a href="https://x.com/r.pdf">report.pdf</a>`,
		},
		{
			name: "escaped file name is shown as the file is called",
			in:   `![shot \(1\) \[v2\] a\\b.png](https://x.com/a.png)`,
			want: `<a href="https://x.com/a.png">shot (1) [v2] a\b.png</a>`,
		},
		{
			name: "file name is plain text, not formatting",
			in:   "![a *b* <c>.png](https://x.com/a.png)",
			want: `<a href="https://x.com/a.png">a *b* &lt;c&gt;.png</a>`,
		},
		{
			name: "image inside bold",
			in:   "**![a](https://x.com/a.png)**",
			want: `<b><a href="https://x.com/a.png">a</a></b>`,
		},
		{
			name: "exclamation mark before other text stays",
			in:   "Done! [docs](https://x.com) !important ![not a link]",
			want: `Done! <a href="https://x.com">docs</a> !important ![not a link]`,
		},
		{
			name: "snippet inside code stays as written",
			in:   "`![a](https://x.com/a.png)`",
			want: "<code>![a](https://x.com/a.png)</code>",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := formatHTML(tc.in)
			if want := "<p>" + tc.want + "</p>"; got != want {
				t.Fatalf("formatHTML(%q)\n got: %s\nwant: %s", tc.in, got, want)
			}
			assertValidTelegramHTML(t, got)
		})
	}
}

// Telegram reads newlines and spaces in the HTML the way a browser does, so
// what the agent's own spacing meant has to be written out.
func TestFormatHTMLSpacing(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"line breaks", "one\ntwo", "<p>one<br>two</p>"},
		{"blank lines separate paragraphs", "one\n\n \ntwo\n", "<p>one</p><p>two</p>"},
		{"nested bullets keep their indent", "- a\n  - b\n\t- c", "<p>• a<br>&nbsp;&nbsp;• b<br>&nbsp;&nbsp;&nbsp;&nbsp;• c</p>"},
		{"an empty heading is a blank line", "a\n# \nb", "<p>a</p><p>b</p>"},
		{"tabs and lines in code", "```\nif a {\n\tb()\n}\n```", "<pre>if a {\n    b()\n}</pre>"},
		{"an empty code block shows nothing", "a\n```go\n```\nb", "<p>a<br>b</p>"},
		{"no text at all", "\n# \n", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := formatHTML(tc.in)
			assertValidTelegramHTML(t, got)
			if got != tc.want {
				t.Errorf("formatHTML(%q)\n got %q\nwant %q", tc.in, got, tc.want)
			}
		})
	}
}

// Rich Markdown would read these as a formula, marked text, a spoiler and
// tags. The converter must hand them over as the characters they are.
func TestFormatHTMLKeepsRichMarkdownSyntaxAsText(t *testing.T) {
	const in = "echo $HOME and $PATH || exit 1, ==x== ||y|| <details>z</details> <br>"
	const want = "<p>echo $HOME and $PATH || exit 1, ==x== ||y|| &lt;details&gt;z&lt;/details&gt; &lt;br&gt;</p>"
	if got := formatHTML(in); got != want {
		t.Errorf("formatHTML(%q)\n got %q\nwant %q", in, got, want)
	}
}

func TestFormatHTMLLinkAddresses(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"mail and phone", "[a](mailto:a@example.com) [b](tel:+123)", `<a href="mailto:a@example.com">a</a> <a href="tel:+123">b</a>`},
		{"characters Telegram drops a link over", "[a](<https://example.com/?q=\"b c\"\u3000d>)",
			`<a href="https://example.com/?q=%22b%20c%22%E3%80%80d">a</a>`},
		{"other text stays readable", "[a](https://example.com/日本?a=1&b=2)", `<a href="https://example.com/日本?a=1&amp;b=2">a</a>`},
		{"a domain without a scheme", "[docs](example.com) [a](Example.com?q=1#b)",
			`<a href="http://example.com">docs</a> <a href="http://Example.com?q=1#b">a</a>`},
		{"a domain with a path or a port", "[a](docs.example.co.uk/x/README.md) [b](example.com:8080) [c](example.com:8080/x)",
			`<a href="http://docs.example.co.uk/x/README.md">a</a> <a href="http://example.com:8080">b</a> <a href="http://example.com:8080/x">c</a>`},
		{"a domain in another script", "[a](例子.中国) [b](<münchen.de/a b>)",
			`<a href="http://例子.中国">a</a> <a href="http://münchen.de/a%20b">b</a>`},
		{"an IP address", "[a](10.0.0.5:3000/x)", `<a href="http://10.0.0.5:3000/x">a</a>`},
		{"a site on a shared domain", "[a](octocat.github.io)", `<a href="http://octocat.github.io">a</a>`},
		{"a domain that ends like a file, with a path", "[a](docs.rs/serde)", `<a href="http://docs.rs/serde">a</a>`},
		{"file names", "[a](README.md) [b](main.go) [c](install.sh#L3) [d](app.py:12) [e](main.go:42) [f](notes.txt)", "a b c d e f"},
		{"paths", "[a](docs/a.md) [b](./example.com) [c](../example.com) [d](.github/x.yml) [e](/example.com/a) [f](v1.2/a.md)", "a b c d e f"},
		{"not a host", "[a](a..com) [b](com) [c](.com) [d](example.com:99999) [e](example.com:0) [f](my_host.com) [g](me@example.com) [h](2001:db8::1)", "a b c d e f g h"},
		{"an unlinked mention", "[**MUL-12**](mention://issue/x)", "<b>MUL-12</b>"},
		{"a relative path", "[main.go](server/main.go) ![a](/a.png)", "main.go a"},
		{"an anchor", "[top](#top)", "top"},
		{"a script", "[a](javascript:alert(1))", "a"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := formatHTML(tc.in)
			assertValidTelegramHTML(t, got)
			if want := "<p>" + tc.want + "</p>"; got != want {
				t.Errorf("formatHTML(%q)\n got %q\nwant %q", tc.in, got, want)
			}
		})
	}
}

func unfinishedMarkdownLine(targetLen int) string {
	const pattern = "***a [b ~~c `d "
	n := (targetLen + len(pattern) - 1) / len(pattern)
	return strings.Repeat(pattern, n)[:targetLen]
}

func distinctBackticksLine(targetLen int) string {
	var b strings.Builder
	for n := 1; b.Len()+n+2 <= targetLen; n++ {
		b.WriteString(strings.Repeat("`", n))
		b.WriteString("a ")
	}
	return b.String()
}

// A marker that never closes must not make the renderer scan the rest of the
// line again: rendering holds a lock that all Telegram streams share. A time
// limit would fail on a busy machine, so the test compares a line with one 4
// times as long. That takes about 4 times as long when the line is read once,
// 16 times when every marker reads on to the end, and 64 times when each of
// those reads does the same again.
func TestFormatHTMLUnfinishedMarkdown(t *testing.T) {
	repeated := func(unit string) func(int) string {
		return func(n int) string { return strings.Repeat(unit, n/len(unit)) }
	}
	cases := []struct {
		name string
		in   func(n int) string
		// maxGrowth is 8 when not set.
		maxGrowth int
	}{
		{name: "mixed unfinished emphasis links strike and code", in: unfinishedMarkdownLine},
		{name: "repeated unclosed single stars", in: repeated("*a ")},
		{name: "repeated unclosed triple stars with links", in: repeated("***a [b ")},
		{name: "repeated unclosed strikethrough with links", in: repeated("~~a [b ")},
		{name: "repeated unclosed underscores with links", in: repeated("_a [b ")},
		{name: "repeated unclosed distinct-length backtick runs", in: distinctBackticksLine},
		{name: "repeated unclosed link destinations", in: repeated("[a](b")},
		{name: "repeated unclosed angle-bracket destinations", in: repeated("[a](<b")},
		{
			// Every bracket does read on to the end here. The line is shorter
			// to keep a single run short.
			name:      "repeated escaped open brackets with single closing bracket",
			in:        func(n int) string { return strings.Repeat(`\[`, n/8) + "]" },
			maxGrowth: 32,
		},
		{
			name: "unclosed bold before many closed italics",
			in: func(n int) string {
				return strings.Repeat("**a ", n/8) + strings.Repeat("*b* ", n/8)
			},
		},
	}

	// The only markup in these lines that closes. The rest shows as typed.
	closedMarkup := strings.NewReplacer(
		"*b*", "<i>b</i>",
		"`d ***a [b ~~c `", "<code>d ***a [b ~~c </code>",
	)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			short, long := tc.in(maxMessageUnits/4), tc.in(maxMessageUnits)
			got := formatHTML(long)
			assertValidTelegramHTML(t, got)
			want := "<p>" + closedMarkup.Replace(html.EscapeString(long)) + "</p>"
			if got != want {
				t.Errorf("formatHTML mismatch:\n got len=%d\nwant len=%d", len(got), len(want))
			}

			maxGrowth := tc.maxGrowth
			if maxGrowth == 0 {
				maxGrowth = 8
			}
			fastest := func(best time.Duration, in string) time.Duration {
				start := time.Now()
				formatHTML(in)
				return min(best, time.Since(start))
			}
			// The fastest run of each is the one the machine did not interrupt.
			shortTime, longTime := time.Hour, time.Hour
			for i := range 50 {
				shortTime, longTime = fastest(shortTime, short), fastest(longTime, long)
				if i >= 10 && longTime <= time.Duration(maxGrowth)*shortTime {
					return
				}
			}
			t.Errorf("a line 4 times as long took %v instead of %v, over %d times as long", longTime, shortTime, maxGrowth)
		})
	}
}

func BenchmarkFormatHTMLUnfinishedMarkdown(b *testing.B) {
	cases := []struct {
		name string
		in   string
	}{
		{name: "mixed_3500", in: unfinishedMarkdownLine(3500)},
		{name: "stars_links_3500", in: strings.Repeat("*a [b ", 584)[:3500]},
		{name: "triple_stars_links_3500", in: strings.Repeat("***a [b ", 438)[:3500]},
		{name: "unclosed_link_dest_3500", in: strings.Repeat("[a](b", 700)},
		{name: "unclosed_strike_3500", in: strings.Repeat("~~a ", 875)},
		{name: "bold_before_italics_3500", in: strings.Repeat("**a ", 437) + strings.Repeat("*b* ", 438)},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = formatHTML(tc.in)
			}
		})
	}
}
