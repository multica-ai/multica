package telegram

import (
	"regexp"
	"strings"
)

// maxTableColumns is the widest table Telegram accepts in a rich message.
const maxTableColumns = 20

var (
	reTableRule = regexp.MustCompile(`^\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?$`)
	// A code span is matched whole, so a tag written in one stays text.
	reCellBreak = regexp.MustCompile(`(?i)<code>.*?</code>|&lt;br\s*/?&gt;`)
)

// parseTable reads the table whose header is lines[0]. It returns the header
// and the rows, each with the same number of cells, the alignment of each
// column ("" when none is set) and how many lines the table takes, 0 when none
// starts here.
func parseTable(lines []string) ([][]string, []string, int) {
	if len(lines) < 2 || !strings.Contains(lines[0], "|") {
		return nil, nil, 0
	}
	rule := strings.TrimSpace(lines[1])
	if !strings.Contains(rule, "|") || !reTableRule.MatchString(rule) {
		return nil, nil, 0
	}
	header, align := splitRow(lines[0], 0), splitRow(rule, 0)
	if len(header) != len(align) {
		return nil, nil, 0
	}
	for i, cell := range align {
		left, right := strings.HasPrefix(cell, ":"), strings.HasSuffix(cell, ":")
		switch {
		case left && right:
			align[i] = "center"
		case left:
			align[i] = "left"
		case right:
			align[i] = "right"
		default:
			align[i] = ""
		}
	}
	table := [][]string{header}
	end := 2
	for ; end < len(lines) && strings.Contains(lines[end], "|"); end++ {
		row := splitRow(lines[end], len(header))
		table = append(table, append(row, make([]string, len(header)-len(row))...))
	}
	return table, align, end
}

// splitRow returns the cells of a table line. With limit > 0 the last cell
// takes everything that is left, so a row with extra pipes loses no text.
func splitRow(line string, limit int) []string {
	line = strings.TrimPrefix(strings.TrimSpace(line), "|")
	if strings.HasSuffix(line, "|") && !strings.HasSuffix(line, `\|`) {
		line = line[:len(line)-1]
	}
	var cells []string
	var cell strings.Builder
	for i := 0; i < len(line); i++ {
		switch {
		case line[i] == '\\' && i+1 < len(line) && line[i+1] == '|':
			cell.WriteByte('|')
			i++
		case line[i] == '|' && (limit == 0 || len(cells) < limit-1):
			cells = append(cells, strings.TrimSpace(cell.String()))
			cell.Reset()
		default:
			cell.WriteByte(line[i])
		}
	}
	return append(cells, strings.TrimSpace(cell.String()))
}

func renderTable(table [][]string, align []string) string {
	var out strings.Builder
	out.WriteString("<table bordered striped>")
	for r, row := range table {
		tag := "td"
		if r == 0 {
			tag = "th"
		}
		out.WriteString("<tr>")
		for c, cell := range row {
			out.WriteString("<" + tag)
			if align[c] != "" {
				out.WriteString(` align="` + align[c] + `"`)
			}
			out.WriteString(">" + formatCell(cell) + "</" + tag + ">")
		}
		out.WriteString("</tr>")
	}
	out.WriteString("</table>")
	return out.String()
}

// formatCell renders a cell. <br> is the only way to break a line in one, so
// it is the one tag of the agent's that is kept.
func formatCell(cell string) string {
	return reCellBreak.ReplaceAllStringFunc(formatInline(cell), func(match string) string {
		if strings.HasPrefix(match, "<code>") {
			return match
		}
		return "<br>"
	})
}

// tableText is a table Telegram has no room for as lines of text: each row is
// a group of "header: cell" lines.
func tableText(table [][]string) []string {
	var lines []string
	if len(table) == 1 {
		for _, header := range table[0] {
			lines = append(lines, formatCell(header))
		}
	}
	for _, row := range table[1:] {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		for c, cell := range row {
			if cell == "" {
				continue
			}
			label := ""
			if header := strings.Trim(table[0][c], "* "); header != "" {
				label = "<b>" + formatCell(header) + ":</b> "
			}
			lines = append(lines, label+formatCell(cell))
		}
	}
	return lines
}

// tableSpan is where a table sits in a text: its header, the first of its rows
// and the end of the last one. head is the header and the rule under it.
type tableSpan struct {
	start, rows, end int
	head             string
}

// tableSpans finds the tables of text the way formatHTML reads them.
func tableSpans(text string) []tableSpan {
	if !strings.Contains(text, "|") {
		return nil
	}
	lines := strings.Split(text, "\n")
	starts := make([]int, len(lines)+1)
	for i, line := range lines {
		starts[i+1] = min(starts[i]+len(line)+1, len(text))
		lines[i] = strings.TrimSuffix(line, "\r")
	}
	var spans []tableSpan
	var scan func(lines []string, starts []int, allowQuote bool)
	scan = func(lines []string, starts []int, allowQuote bool) {
		for i := 0; i < len(lines); {
			b := nextBlock(lines[i:], allowQuote)
			switch b.kind {
			case quoteBlock:
				scan(b.inner, starts[i:], false)
			case tableBlock:
				spans = append(spans, tableSpan{starts[i], starts[i+2], starts[i+b.lines], text[starts[i]:starts[i+2]]})
			}
			i += b.lines
		}
	}
	scan(lines, starts, true)
	return spans
}

// cutTable settles a cut inside a table: text is to be split at cut, offset is
// where the piece before it starts and newline is the last line start up to
// cut. The cut moves to the end of a row, or in front of the table when none
// of its rows fits, and only a row longer than a message is cut in two. head
// is what the next piece has to repeat to be read as a table.
func cutTable(text string, tables []tableSpan, offset, newline, cut int) (int, string) {
	for _, t := range tables {
		if cut <= t.start || cut >= t.end {
			continue
		}
		switch {
		case newline > max(t.rows, offset):
			return newline, t.head
		case strings.TrimSpace(text[min(offset, t.start):t.start]) != "":
			return t.start, ""
		case cut > t.rows:
			return cut, t.head
		}
	}
	return cut, ""
}
