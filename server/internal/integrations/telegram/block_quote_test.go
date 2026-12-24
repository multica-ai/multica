package telegram

import (
	"strings"
	"testing"
)

func TestFormatHTMLBlockQuotes(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "consecutive lines share one quote",
			in:   "Ada wrote:\n> ship it **today**\n>\n> - not `main`\nDone.",
			want: "<p>Ada wrote:</p><blockquote><p>ship it <b>today</b></p><p>• not <code>main</code></p></blockquote><p>Done.</p>",
		},
		{
			name: "a line between two quotes keeps them apart",
			in:   "> one\n\n> two",
			want: "<blockquote><p>one</p></blockquote><blockquote><p>two</p></blockquote>",
		},
		{
			name: "code block inside a quote",
			in:   "> ```go\n> x < 1\n> ```\n> after",
			want: "<blockquote><pre><code class=\"language-go\">x &lt; 1</code></pre><p>after</p></blockquote>",
		},
		{
			name: "unclosed code block ends with its quote",
			in:   "> ```\n> a\nb",
			want: "<blockquote><pre>a</pre></blockquote><p>b</p>",
		},
		{
			name: "nested quote keeps its inner marker",
			in:   "> outer\n> > inner",
			want: "<blockquote><p>outer<br>&gt; inner</p></blockquote>",
		},
		{
			name: "quote with no content stays text",
			in:   ">\n> ",
			want: "<p>&gt;<br>&gt; </p>",
		},
		{
			name: "quote with only a code fence stays text",
			in:   "> ```",
			want: "<p>&gt; ```</p>",
		},
		{
			name: "quote with only a code fence and a language stays text",
			in:   "> ```go",
			want: "<p>&gt; ```go</p>",
		},
		{
			name: "quote with an empty code block stays text",
			in:   "> ```go\n> \n> ```",
			want: "<p>&gt; ```go<br>&gt; <br>&gt; ```</p>",
		},
		{
			name: "quote with an empty heading stays text",
			in:   "> # ",
			want: "<p>&gt; # </p>",
		},
		{
			name: "quote with a lone tilde is a quote",
			in:   "> ~",
			want: "<blockquote><p>~</p></blockquote>",
		},
		{
			name: "marker inside a code block is code",
			in:   "```\n> x\n```",
			want: "<pre>&gt; x</pre>",
		},
		{
			name: "comparison is not a quote",
			in:   ">= 3 retries\n>50% of runs",
			want: "<p>&gt;= 3 retries<br>&gt;50% of runs</p>",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := formatHTML(tc.in)
			assertValidTelegramHTML(t, got)
			if got != tc.want {
				t.Errorf("formatHTML(%q)\n got: %q\nwant: %q", tc.in, got, tc.want)
			}
		})
	}
}

// Each message of a long reply is converted on its own, so a quote cut at the
// limit has to be a quote in both.
func TestFormatHTMLBlockQuoteAcrossChunks(t *testing.T) {
	chunks := chunkMessage(strings.Repeat("> quoted line\n", 40), 300)
	if len(chunks) < 2 {
		t.Fatalf("got %d chunks, want a split", len(chunks))
	}
	for i, chunk := range chunks {
		got := formatHTML(chunk)
		assertValidTelegramHTML(t, got)
		if !strings.HasPrefix(got, "<blockquote><p>quoted line<br>") || !strings.HasSuffix(got, "quoted line</p></blockquote>") {
			t.Errorf("chunk %d = %q, want one quote", i, got)
		}
	}
}
