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

// tableSize returns how many lines and columns the table whose header is
// lines[0] has, 0 when none starts here. It builds no rows: splitting a long
// reply only asks where its tables are.
func tableSize(lines []string) (n, columns int) {
	if len(lines) < 2 || !strings.Contains(lines[0], "|") {
		return 0, 0
	}
	rule := strings.TrimSpace(lines[1])
	if !strings.Contains(rule, "|") || !reTableRule.MatchString(rule) {
		return 0, 0
	}
	columns = len(splitRow(lines[0], 0))
	if columns != len(splitRow(rule, 0)) {
		return 0, 0
	}
	n = 2
	for n < len(lines) && strings.Contains(lines[n], "|") {
		n++
	}
	return n, columns
}

// parseTable reads lines tableSize found to be a table. It returns the header
// and the rows, which can have fewer cells, and the alignment of each column
// ("" when none is set).
func parseTable(lines []string) ([][]string, []string) {
	header, align := splitRow(lines[0], 0), splitRow(strings.TrimSpace(lines[1]), 0)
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
	for _, line := range lines[2:] {
		table = append(table, splitRow(line, len(header)))
	}
	return table, align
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
		for c, side := range align {
			out.WriteString("<" + tag)
			if side != "" {
				out.WriteString(` align="` + side + `"`)
			}
			out.WriteString(">")
			if c < len(row) {
				out.WriteString(formatCell(row[c]))
			}
			out.WriteString("</" + tag + ">")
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
// a group of "header: cell" lines. When repeating the headers would take more
// than room bytes, each row is one line instead, the headers first, and an
// empty cell keeps its place in it. It also returns how many bytes the repeated
// headers took.
func tableText(table [][]string, room int) ([]string, int) {
	labels := make([]string, len(table[0]))
	for c, header := range table[0] {
		if header = strings.Trim(header, "* "); header != "" {
			labels[c] = "<b>" + formatCell(header) + ":</b> "
		}
	}
	used := 0
	for _, row := range table[1:] {
		for c, cell := range row {
			if cell != "" {
				used += len(labels[c])
			}
		}
	}
	var lines []string
	if len(table) == 1 || used > room {
		for r, row := range table {
			if r > 0 {
				lines = append(lines, "")
			}
			cells := make([]string, len(row))
			for c, cell := range row {
				cells[c] = formatCell(cell)
			}
			lines = append(lines, strings.Join(cells, " | "))
		}
		return lines, 0
	}
	for _, row := range table[1:] {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		for c, cell := range row {
			if cell != "" {
				lines = append(lines, labels[c]+formatCell(cell))
			}
		}
	}
	return lines, used
}

// tableSpan is where a table sits in a text: its header, the first of its rows
// and the end of the last one.
type tableSpan struct {
	start, rows, end int
	columns          int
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
				spans = append(spans, tableSpan{starts[i], starts[i+2], starts[i+b.lines], b.columns})
			}
			i += b.lines
		}
	}
	scan(lines, starts, true)
	return spans
}

// tableCut is how a text is cut where a piece of it is full: the piece ends at
// end and the next one starts at next.
type tableCut struct {
	end, next int
	// head is the header the next piece needs to be read as a table.
	head textRange
	// row starts a row that was cut in two again, in the column it was cut in.
	row string
}

// maxHeadUnits is the longest table header that is repeated. It goes on top of
// a full piece, whose plain text still has to fit in a sendMessage.
const maxHeadUnits = maxPlainUnits - maxMessageUnits

// cutTable settles a cut that may be inside a table. offset is where the piece
// before it starts and newline is the last line start up to cut.
//
// A cut between two lines stays where it is, as do the parts after it: a
// delivery resumes by part number, also in a process of a version that split
// before it knew tables. Only the header moves, when it would be left without
// its rows. A cut inside a row moves to the end of the row before, or in front
// of the table, and only a row longer than a message is cut in two.
func cutTable(text string, tables []tableSpan, offset, newline, cut int) tableCut {
	for _, t := range tables {
		if cut <= t.start || cut >= t.end {
			continue
		}
		head := textRange{t.start, min(cut, t.rows)}
		if utf16Units(text[t.start:t.rows]) > maxHeadUnits {
			head = textRange{}
		}
		textBefore := strings.TrimSpace(text[min(offset, t.start):t.start]) != ""
		switch {
		case cut == newline && cut <= t.rows && head.end > 0 && textBefore:
			return tableCut{end: t.start, next: cut, head: head}
		case cut == newline && cut <= t.rows:
			return tableCut{end: cut, next: cut}
		case newline > max(t.rows, offset):
			return tableCut{end: newline, next: newline, head: head}
		case textBefore:
			return tableCut{end: t.start, next: t.start}
		case cut > t.rows:
			if text[cut-1] == '\\' && text[cut] == '|' && cut-1 > offset {
				cut-- // an escaped pipe stays whole
			}
			c := tableCut{end: cut, next: cut, head: head}
			if head.end > 0 {
				line := text[strings.LastIndexByte(text[:cut], '\n')+1 : cut]
				quote := reQuote.FindString(line)
				// With a character after it, a pipe at the cut opens a cell.
				column := len(splitRow(line[len(quote):]+"x", t.columns)) - 1
				c.row = quote + strings.Repeat("|", column+1)
			}
			return c
		}
	}
	return tableCut{end: cut, next: cut}
}
