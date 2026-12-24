package telegram

import (
	"fmt"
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
		{"21 columns and no row", "", 21, 0, false, "h1<br>h2<br>"},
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
				if n := utf16Units(chunk); n > units {
					t.Errorf("chunk %d has %d units, want at most %d", i, n, units)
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
			[]string{"```\n" + header + strings.Repeat(row+"\n", 3) + row, row + "\n```"}},
		{"a table in the code block of a quote with CRLF is cut as text",
			"> ```\r\n>\r\n> | a |\r\n> |---|\r\n" + strings.Repeat("> | 1 |\r\n", 50),
			[]string{"> ```\r\n>\r\n> | a |\r\n> |---|\r\n" + strings.Repeat("> | 1 |\r\n", 29) + "> | 1 |\r", strings.Repeat("> | 1 |\r\n", 19) + "> | 1 |\r"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := chunkMessage(tc.text, 300)
			if strings.Join(got, "\x00") != strings.Join(tc.want, "\x00") {
				t.Errorf("chunks = %q\nwant     %q", got, tc.want)
			}
		})
	}
}

// A header too long to repeat must not leave a part without room for rows.
func TestChunkMessageSkipsAnOverlongTableHeader(t *testing.T) {
	text := "| " + strings.Repeat("h", 200) + " |\n|---|\n" + strings.Repeat("| row |\n", 60)
	chunks := chunkMessage(text, 300)
	rows := 0
	for i, chunk := range chunks {
		rows += strings.Count(chunk, "| row |")
		if i > 0 && strings.Contains(chunk, "h") {
			t.Errorf("chunk %d repeats the header: %q", i, chunk)
		}
	}
	if rows != 60 {
		t.Errorf("rows = %d, want 60", rows)
	}
}
