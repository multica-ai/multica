package telegram

import (
	"fmt"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestFormatHTMLTables(t *testing.T) {
	const open = "<table bordered striped>"
	cases := []struct {
		name, in, want string
	}{
		{
			name: "table between paragraphs",
			in:   "Costs:\n| Item | Cost |\n|---|---|\n| **a** | `1` |\n| b | 2 |\nDone.",
			want: "<p>Costs:</p>" + open + "<tr><th>Item</th><th>Cost</th></tr>" +
				"<tr><td><b>a</b></td><td><code>1</code></td></tr><tr><td>b</td><td>2</td></tr></table><p>Done.</p>",
		},
		{
			name: "column alignment",
			in:   "a | b | c\n:-- | :-: | --:\n1 | 2 | 3",
			want: open + `<tr><th align="left">a</th><th align="center">b</th><th align="right">c</th></tr>` +
				`<tr><td align="left">1</td><td align="center">2</td><td align="right">3</td></tr></table>`,
		},
		{
			name: "a missing cell is empty and an extra pipe loses no text",
			in:   "| a | b |\n|---|---|\n| 1 |\n| 1 | 2 | 3 |",
			want: open + "<tr><th>a</th><th>b</th></tr><tr><td>1</td><td></td></tr><tr><td>1</td><td>2 | 3</td></tr></table>",
		},
		{
			name: "escaped pipe",
			in:   "| a |\n|---|\n| x \\| y |",
			want: open + "<tr><th>a</th></tr><tr><td>x | y</td></tr></table>",
		},
		{
			name: "literal text in cells",
			in:   "| a | b |\n|---|---|\n| $HOME | <i>x</i> & ==y== |",
			want: open + "<tr><th>a</th><th>b</th></tr><tr><td>$HOME</td><td>&lt;i&gt;x&lt;/i&gt; &amp; ==y==</td></tr></table>",
		},
		{
			name: "line break in a cell, not in its code",
			in:   "| a | b |\n|---|---|\n| **1<br>2**<BR/>3 | `<br>` |",
			want: open + "<tr><th>a</th><th>b</th></tr><tr><td><b>1<br>2</b><br>3</td><td><code>&lt;br&gt;</code></td></tr></table>",
		},
		{
			name: "header and rule only, as a streamed frame may end",
			in:   "| a | b |\n|---|---|",
			want: open + "<tr><th>a</th><th>b</th></tr></table>",
		},
		{
			name: "table in a quote",
			in:   "> | a |\n> |---|\n> | 1 |",
			want: "<blockquote>" + open + "<tr><th>a</th></tr><tr><td>1</td></tr></table></blockquote>",
		},
		{
			name: "table in a code block is code",
			in:   "```\n| a |\n|---|\n| 1 |\n```",
			want: "<pre>| a |\n|---|\n| 1 |</pre>",
		},
		{
			name: "pipes without a rule are text",
			in:   "a | b\nc || d",
			want: "<p>a | b<br>c || d</p>",
		},
		{
			name: "a table sent as text leaves out its empty cells",
			in:   strings.Repeat("|h", 21) + "|\n" + strings.Repeat("|-", 21) + "|\n| 1 | | 3 |",
			want: "<p><b>h:</b> 1<br><b>h:</b> 3</p>",
		},
		{
			name: "a rule of another width is text",
			in:   "| a | b |\n|---|",
			want: "<p>| a | b |<br>|---|</p>",
		},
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

// markdownTable has rows numbered from 1 in its first column.
func markdownTable(columns, rows int) string {
	var b strings.Builder
	for c := range columns {
		fmt.Fprintf(&b, "|h%d", c+1)
	}
	b.WriteString("|\n" + strings.Repeat("|-", columns) + "|\n")
	for r := range rows {
		fmt.Fprintf(&b, "|r%d", r+1)
		b.WriteString(strings.Repeat("|x", columns-1) + "|\n")
	}
	return b.String()
}

// Telegram refuses a table of more than 20 columns and a message of more than
// 500 blocks: the table, its header and each row are one, and so is a quote
// around it. Two are kept for the list of steps under a streamed reply. A table
// past that is sent as text.
func TestFormatHTMLTableLimits(t *testing.T) {
	for _, tc := range []struct {
		name          string
		prefix        string
		columns, rows int
		table         bool
		want          string
	}{
		{"20 columns", "", 20, 2, true, "<th>h20</th>"},
		{"21 columns", "", 21, 2, false, "<b>h1:</b> r1<br><b>h2:</b> x<br>"},
		{"21 columns and no row", "", 21, 0, false, "<p>h1 | h2 | "},
		{"most rows a message holds", "", 1, 496, true, "<td>r1</td>"},
		{"one row too many", "", 1, 497, false, "<b>h1:</b> r1<br><br><b>h1:</b> r2<br><br>"},
		{"most rows in a quote", "> ", 1, 495, true, "<td>r1</td>"},
		{"one row too many in a quote", "> ", 1, 496, false, "<blockquote><p><b>h1:</b> r1<br><br>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			table := strings.TrimSuffix(markdownTable(tc.columns, tc.rows), "\n")
			got := formatHTML(tc.prefix + strings.ReplaceAll(table, "\n", "\n"+tc.prefix))
			assertValidTelegramHTML(t, got)
			if strings.Contains(got, "<table") != tc.table || !strings.Contains(got, tc.want) {
				t.Errorf("table = %v, want %v with %q in %.300q", !tc.table, tc.table, tc.want, got)
			}
			if blocks := strings.Count(got, "<tr>") + strings.Count(got, "<table") + strings.Count(got, "<p>") + strings.Count(got, "<blockquote>"); blocks > 498 {
				t.Errorf("%d blocks, want at most 498", blocks)
			}
			if tc.rows > 0 && !strings.Contains(got, fmt.Sprintf("r%d", tc.rows)) {
				t.Error("the last row is missing")
			}
		})
	}
}

func TestChunkMessageRepeatsTableHeader(t *testing.T) {
	const units = 300
	table := markdownTable(3, 80)
	quoted := "> " + strings.ReplaceAll(strings.TrimSpace(table), "\n", "\n> ")
	for _, tc := range []struct{ name, text string }{
		{"after text", "Intro\n\n" + table + "\nOutro"},
		{"right at the start", table},
		{"in a quote", "Intro\n" + quoted},
		{"with CRLF", strings.ReplaceAll("Intro\n"+table, "\n", "\r\n")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chunks := chunkMessage(tc.text, units)
			if len(chunks) < 3 {
				t.Fatalf("got %d chunks, want a split table", len(chunks))
			}
			var all strings.Builder
			for i, chunk := range chunks {
				if n := utf16Units(chunk); n > units+utf16Units("> |h1|h2|h3|\r\n> |-|-|-|\r\n") {
					t.Errorf("chunk %d has %d units, want at most %d and the header", i, n, units)
				}
				got := formatHTML(chunk)
				assertValidTelegramHTML(t, got)
				if got == "<p>Outro</p>" {
					continue
				}
				if strings.Count(got, "<tr><th>h1</th><th>h2</th><th>h3</th></tr>") != 1 || strings.Contains(got, "|") {
					t.Errorf("chunk %d is not one table with its header: %q", i, got)
				}
				all.WriteString(got)
			}
			for r := 1; r <= 80; r++ {
				if n := strings.Count(all.String(), fmt.Sprintf("<td>r%d</td><td>x</td><td>x</td>", r)); n != 1 {
					t.Errorf("row %d appears %d times", r, n)
				}
			}
		})
	}
}

func TestChunkMessageTableBoundaries(t *testing.T) {
	const header = "| a | b |\n|---|---|\n"
	text := strings.Repeat("x", 280)
	row := "| 1 | " + strings.Repeat("y", 60) + " |"
	for _, tc := range []struct {
		name, text string
		want       []string
	}{
		{"a table whose first row does not fit moves whole",
			text + "\n" + header + row, []string{text, header + row}},
		{"a cut right after a table repeats nothing",
			header + "| 1 | " + strings.Repeat("y", 260) + " |\nafter " + strings.Repeat("z", 60),
			[]string{header + "| 1 | " + strings.Repeat("y", 260) + " |", "after " + strings.Repeat("z", 60)}},
		{"a long last row moves whole even when that leaves a short part",
			header + row + "\n| 2 | " + strings.Repeat("z", 230) + " |",
			[]string{header + row, header + "| 2 | " + strings.Repeat("z", 230) + " |"}},
		{"only a row longer than a message is cut",
			header + "| 1 | " + strings.Repeat("y", 300) + " |\n| 2 | z |",
			[]string{header + "| 1 | " + strings.Repeat("y", 274), header + strings.Repeat("y", 26) + " |\n| 2 | z |"}},
		{"a table in a code block is cut as text",
			"```\n" + header + strings.Repeat(row+"\n", 5) + "```",
			[]string{"```\n" + header + strings.Repeat(row+"\n", 3) + row, "```\n" + row + "\n```"}},
		{"a table in the code block of a quote with CRLF is cut as text",
			"> ```\r\n>\r\n> | a |\r\n> |---|\r\n" + strings.Repeat("> | 1 |\r\n", 50),
			[]string{"> ```\r\n>\r\n> | a |\r\n> |---|\r\n" + strings.Repeat("> | 1 |\r\n", 29) + "> | 1 |\r", "> ```\r\n" + strings.Repeat("> | 1 |\r\n", 19) + "> | 1 |\r"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := chunkMessage(tc.text, 300)
			if strings.Join(got, "\x00") != strings.Join(tc.want, "\x00") {
				t.Errorf("chunks = %q\nwant     %q", got, tc.want)
			}
		})
	}
}

func TestChunkMessageReopensACutCodeBlock(t *testing.T) {
	const units = 300
	code := strings.Repeat("x := *p * 2 * *q\n", 40)
	quote := func(text string) string { return "> " + strings.ReplaceAll(text, "\n", "\n> ") }
	for _, tc := range []struct{ name, text string }{
		{"after text", "Here:\n```go\n" + code + "```\nDone **ok**"},
		{"right at the start", "```go\n" + code + "```\nDone **ok**"},
		{"with a longer fence", "~~~~ go\n" + code + "~~~~\nDone **ok**"},
		{"in a quote", quote("Here:\n```go\n" + code + "```\nDone **ok**")},
		{"with CRLF", strings.ReplaceAll("Here:\n```go\n"+code+"```\nDone **ok**", "\n", "\r\n")},
		{"with lines longer than a message", quote("```go\n" + strings.ReplaceAll(code, "\n", " ") + "\n```\nDone **ok**")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var chunks, sent []string
			for _, span := range chunkSpans(tc.text, units) {
				head, piece := tc.text[span.head.start:span.head.end], tc.text[span.start:span.end]
				chunks = append(chunks, head+piece)
				sent = append(sent, formatHTML(head+span.row+piece))
			}
			if len(chunks) < 3 {
				t.Fatalf("got %d chunks, want a split code block", len(chunks))
			}
			all := 0
			for i, chunk := range chunks {
				if n := utf16Units(chunk); n > units+utf16Units("> ~~~~ go\r\n") {
					t.Errorf("chunk %d has %d units, want at most %d and the opening line", i, n, units)
				}
				got := sent[i]
				assertValidTelegramHTML(t, got)
				outside := reGoBlock.ReplaceAllString(got, "")
				if strings.Contains(outside, "*p") || strings.Contains(outside, "<pre>") || strings.Contains(outside, "```") {
					t.Errorf("chunk %d shows code outside the go code block: %q", i, got)
				}
				if tc.name == "in a quote" && strings.Count(got, "<blockquote>") != 1 {
					t.Errorf("chunk %d is not one quote: %q", i, got)
				}
				all += strings.Count(got, "*p")
			}
			if last := sent[len(sent)-1]; !strings.Contains(last, "Done <b>ok</b></p>") {
				t.Errorf("the text after the code block is not read as Markdown: %q", last)
			}
			if all != 40 {
				t.Errorf("%d of 40 lines of code", all)
			}
		})
	}
}

var reGoBlock = regexp.MustCompile(`(?s)<pre><code class="language-go">.+?</code></pre>`)

func TestChunkMessageCodeBlockBoundaries(t *testing.T) {
	text := strings.Repeat("x", 290)
	code := strings.Repeat("y", 60)
	for _, tc := range []struct {
		name, text string
		want       []string
	}{
		{"the opening line moves to its code",
			text + "\n```go\n" + code + "\n```", []string{text, "```go\n" + code + "\n```"}},
		{"the closing line alone is no part",
			"```go\n" + text + "\n```\n\n", []string{"```go\n" + text}},
		{"an opening line over half a message stays when nothing is before it",
			"```" + strings.Repeat("i", 196) + "\n" + strings.Repeat("y", 200),
			[]string{"```" + strings.Repeat("i", 196), "```" + strings.Repeat("i", 196) + "\n" + strings.Repeat("y", 200)}},
		{"the closing line of a finished block is not sent again",
			"```go\n" + text + "\n```\nDone **ok**", []string{"```go\n" + text, "Done **ok**"}},
		{"nor is it in a quote",
			"> ```go\n> " + text[4:] + "\n> ```\nDone **ok**", []string{"> ```go\n> " + text[4:], "Done **ok**"}},
		{"a table right after it keeps its header",
			"```go\n" + text + "\n```\n|h|\n|-|\n|" + strings.Repeat("z", 300) + "|",
			[]string{"```go\n" + text, "|h|\n|-|\n|" + strings.Repeat("z", 287), "|h|\n|-|\n" + strings.Repeat("z", 13) + "|"}},
		{"a cut right after a code block reopens nothing",
			"```\n" + strings.Repeat("y", 286) + "\n```\nafter " + code,
			[]string{"```\n" + strings.Repeat("y", 286) + "\n```", "after " + code}},
		{"a line cut in two in a quote stays in it",
			"> ```\n> " + strings.Repeat("y", 300) + "\n> ```",
			[]string{"> ```\n> " + strings.Repeat("y", 292), "> ```\n" + strings.Repeat("y", 8) + "\n> ```"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := chunkMessage(tc.text, 300)
			if strings.Join(got, "\x00") != strings.Join(tc.want, "\x00") {
				t.Errorf("chunks = %q\nwant     %q", got, tc.want)
			}
		})
	}
}

func TestChunkMessageSurvivesAnEndlessClosingLine(t *testing.T) {
	chunks := chunkMessage("```\n"+strings.Repeat("x", 290)+"\n"+strings.Repeat("`", 400)+"\nDone", 300)
	if last := formatHTML(chunks[len(chunks)-1]); last != "<p>Done</p>" {
		t.Errorf("last part = %q", last)
	}
}

// A header is repeated only when the plain text of the part still fits in a
// message with it.
func TestChunkMessageSkipsAnOverlongTableHeader(t *testing.T) {
	for _, tc := range []struct {
		units   int
		repeats bool
	}{{596, true}, {597, false}} {
		header := "|" + strings.Repeat("h", tc.units-len("||\n|-|\n")) + "|\n|-|\n"
		chunks := chunkMessage(header+strings.Repeat("|"+strings.Repeat("x", 97)+"|\n", 80), maxMessageUnits)
		if len(chunks) != 3 {
			t.Fatalf("chunks = %d, want 3", len(chunks))
		}
		for i, chunk := range chunks {
			if n := utf16Units(chunk); n > 4096 {
				t.Errorf("header of %d units: chunk %d has %d", tc.units, i, n)
			}
			if got := strings.HasPrefix(chunk, header); got != (i == 0 || tc.repeats) {
				t.Errorf("header of %d units: chunk %d starts with it = %v", tc.units, i, got)
			}
		}
	}
}

func TestChunkMessageSkipsAnOverlongOpeningLine(t *testing.T) {
	for _, tc := range []struct {
		units   int
		repeats bool
	}{{596, true}, {597, false}} {
		opening := "```" + strings.Repeat("i", tc.units-len("```\n")) + "\n"
		for i, chunk := range chunkMessage(opening+strings.Repeat(strings.Repeat("x", 99)+"\n", 80), maxMessageUnits) {
			if n := utf16Units(chunk); n > 4096 {
				t.Errorf("opening line of %d units: chunk %d has %d", tc.units, i, n)
			}
			if got := strings.HasPrefix(chunk, opening); got != (i == 0 || tc.repeats) {
				t.Errorf("opening line of %d units: chunk %d starts with it = %v", tc.units, i, got)
			}
		}
	}
}

// startsWithoutTables is where the parts of text started before tables and code
// blocks were split on their own terms. A delivery resumes by part number, also in a
// process of another version.
func startsWithoutTables(text string) []int {
	var starts []int
	for offset := 0; offset < len(text); {
		starts = append(starts, offset)
		end := min(offset+maxMessageUnits, len(text))
		if newline := strings.LastIndexByte(text[offset:end], '\n'); newline > maxMessageUnits/2 {
			end = offset + newline + 1
		}
		offset = end
	}
	return starts
}

func TestPartsStartWhereTheyAlwaysDid(t *testing.T) {
	check := func(t *testing.T, text string) {
		t.Helper()
		var starts []int
		for _, span := range chunkSpans(text, maxMessageUnits) {
			starts = append(starts, span.start)
		}
		want := startsWithoutTables(text)
		for i, start := range want {
			if strings.HasPrefix(text[start:], "```\n") {
				want[i] += len("```\n") // the closing line is left out
			}
		}
		if !slices.Equal(starts, want) {
			t.Fatalf("parts start at %v, want %v", starts, want)
		}
	}
	header := "|" + strings.Repeat("h", 46) + "|" + strings.Repeat("h", 39) + "|\n|----|--|\n"
	rows := strings.Repeat("|"+strings.Repeat("a", 48)+"|"+strings.Repeat("b", 48)+"|\n", 80)
	t.Run("a table over several parts", func(t *testing.T) {
		check(t, header+rows)
		chunks := chunkMessage(header+rows, maxMessageUnits)
		if a, b := strings.Count(chunks[0], "|a"), strings.Count(chunks[1], "|a"); utf16Units(header) != 99 || a != 34 || b != 35 {
			t.Errorf("the first parts hold %d and %d rows, want 34 and 35", a, b)
		}
	})
	t.Run("a cut anywhere in a code block", func(t *testing.T) {
		code := "```go\n" + strings.Repeat("a := *b\n", 5) + "```\n" + strings.Repeat("after\n", 800)
		for before := 3400; before <= maxMessageUnits; before++ {
			text := strings.Repeat("x", before-1) + "\n" + code
			check(t, text)
			for i, chunk := range chunkMessage(text, maxMessageUnits) {
				if html := formatHTML(chunk); i > 0 && (strings.Contains(html, "```") || !strings.Contains(html, "<p>after")) {
					t.Fatalf("text of %d: chunk %d = %.200q", before, i, html)
				}
			}
		}
	})
	t.Run("a cut anywhere in the header or the first row", func(t *testing.T) {
		for before := 3300; before <= maxMessageUnits; before++ {
			text := strings.Repeat("x", before-1) + "\n" + header + rows
			check(t, text)
			table := false
			for i, chunk := range chunkMessage(text, maxMessageUnits) {
				if utf16Units(chunk) > 4096 {
					t.Fatalf("text of %d: chunk %d has %d units", before, i, utf16Units(chunk))
				}
				table = table || strings.Contains(chunk, "|")
				if table && strings.Count(chunk, header) != 1 {
					t.Fatalf("text of %d: chunk %d has the header %d times", before, i, strings.Count(chunk, header))
				}
			}
		}
	})
}

// Splitting reads only where a table is. Filling every row up to the width of
// the header took 257 MiB for this one.
func TestChunkSpansOfAWideTableStaySmall(t *testing.T) {
	text := strings.Repeat("|h", 4096) + "|\n" + strings.Repeat("|-", 4096) + "|\n" + strings.Repeat("|x\n", 4096)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	chunkSpans(text, maxMessageUnits)
	runtime.ReadMemStats(&after)
	if used := after.TotalAlloc - before.TotalAlloc; used > 4<<20 {
		t.Errorf("splitting %d bytes allocated %d", len(text), used)
	}
}

// Telegram reads the first 35,000 bytes of the HTML and drops the rest without
// an error.
func TestFormatHTMLTableSize(t *testing.T) {
	long := strings.Repeat("h", 1000)
	for _, tc := range []struct {
		name, text, want string
		cells            int
	}{
		{"a long header is shown once, not for every cell",
			"|" + long + "|\n|-|\n" + strings.Repeat("|x|\n", 500), "<p>" + long + "<br><br>x<br><br>x", 500},
		{"a value stays in its column under headers shown once",
			"|" + long[:40] + "|" + long[:40] + "|\n|-|-|\n" + strings.Repeat("|x||\n||x|\n", 250),
			"<p>" + long[:40] + " | " + long[:40] + "<br><br>x | <br><br> | x<br><br>x | <br>", 500},
		{"tables share the room for headers",
			strings.Repeat(strings.Repeat("|", 20)+"|"+long[:200]+"|\n"+strings.Repeat("|-", 21)+"|\n"+strings.Repeat(strings.Repeat("|", 20)+"|x|\n", 60)+"\n", 3),
			"<b>" + long[:200] + ":</b> x<br>", 180},
		{"tables in quotes share it too",
			strings.Repeat(strings.ReplaceAll("\n"+strings.Repeat("|", 20)+"|"+long[:200]+"|\n"+strings.Repeat("|-", 21)+"|\n"+strings.Repeat(strings.Repeat("|", 20)+"|x|\n", 60), "\n", "\n> ")+"\n\n", 3),
			"<b>" + long[:200] + ":</b> x<br>", 180},
		{"short rows of a wide table are not padded past it",
			strings.Repeat("|h", 20) + "|\n" + strings.Repeat("|:-:", 20) + "|\n" + strings.Repeat("|x|\n", 490), "<b>h:</b> x<br><br><b>h:</b> x", 490},
		{"a table with too many rows leaves the one before it a table",
			"|h|\n|-|\n|x|\n\n|h|\n|-|\n" + strings.Repeat("|x|\n", 500), "<td>x</td></tr></table><p><b>h:</b> x<br>", 501},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := formatHTML(tc.text)
			assertValidTelegramHTML(t, got)
			if len(got) > 32000 {
				t.Errorf("%d bytes of HTML", len(got))
			}
			if n := strings.Count(got, "x"); n != tc.cells || !strings.Contains(got, tc.want) {
				t.Errorf("%d cells, want %d, and %q in %.400q", n, tc.cells, tc.want, got)
			}
		})
	}
}
