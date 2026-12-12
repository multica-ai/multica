package telegram

import (
	"html"
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/width"
)

// maxTableWidth is about what a phone shows on one line of a code block. A
// wider row would wrap and lose its alignment.
const maxTableWidth = 36

var (
	reTableRule = regexp.MustCompile(`^\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?$`)
	reLineBreak = regexp.MustCompile(`(?i)<br\s*/?>`)
	reHTMLTag   = regexp.MustCompile(`<[^>]+>`)
)

// layoutTables rewrites the Markdown tables in md, which Telegram's HTML parse
// mode has no tag for, as Markdown formatHTML can render. It makes the text
// longer, so it must run before the text is split into messages.
func layoutTables(md string) string {
	if !strings.Contains(md, "|") {
		return md
	}
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	inCode := false
	var fenceChar byte
	var fenceLen int
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if inCode {
			inCode = !isFenceClose(trimmed, fenceChar, fenceLen)
		} else if ch, n, _, ok := parseFenceOpen(trimmed); ok {
			inCode, fenceChar, fenceLen = true, ch, n
		} else if table, end := parseTable(lines, i); table != nil {
			out = append(out, renderTable(table))
			if i = end - 1; end < len(lines) && strings.TrimSpace(lines[end]) != "" && !strings.HasSuffix(out[len(out)-1], "```") {
				out = append(out, "")
			}
			continue
		}
		out = append(out, lines[i])
	}
	return strings.Join(out, "\n")
}

// parseTable reads the table whose header is lines[start]. It returns the
// header and rows, each with the same number of cells, and the index of the
// line after the table, or nil when no table with at least one row starts here.
func parseTable(lines []string, start int) ([][]string, int) {
	if start+2 >= len(lines) || !strings.Contains(lines[start], "|") {
		return nil, 0
	}
	rule := strings.TrimSpace(lines[start+1])
	if !strings.Contains(rule, "|") || !reTableRule.MatchString(rule) {
		return nil, 0
	}
	header := splitRow(lines[start], 0)
	if len(header) != len(splitRow(rule, 0)) {
		return nil, 0
	}
	table := [][]string{header}
	end := start + 2
	for ; end < len(lines) && strings.Contains(lines[end], "|"); end++ {
		row := splitRow(lines[end], len(header))
		table = append(table, append(row, make([]string, len(header)-len(row))...))
	}
	if len(table) == 1 {
		return nil, 0
	}
	return table, end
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

// renderTable aligns the columns in a code block when the table is narrow.
// Otherwise, and when a cell has a link or a line break, which a code block
// cannot show, each row becomes a block of "header: cell" lines.
func renderTable(table [][]string) string {
	widths := make([]int, len(table[0]))
	plain := make([][]string, len(table))
	for r, row := range table {
		plain[r] = make([]string, len(row))
		for c, cell := range row {
			rendered := formatInline(cell)
			if strings.Contains(rendered, "<a ") || strings.Contains(cell, "://") || strings.Contains(cell, "```") || reLineBreak.MatchString(cell) {
				return renderTableRows(table)
			}
			plain[r][c] = html.UnescapeString(reHTMLTag.ReplaceAllString(rendered, ""))
			widths[c] = max(widths[c], displayWidth(plain[r][c]))
		}
	}
	total := 2 * (len(widths) - 1)
	rule := make([]string, len(widths))
	for c, w := range widths {
		total += w
		rule[c] = strings.Repeat("-", w)
	}
	if total > maxTableWidth {
		return renderTableRows(table)
	}
	lines := []string{"```"}
	for r, row := range plain {
		var line strings.Builder
		for c, cell := range row {
			line.WriteString(cell + strings.Repeat(" ", widths[c]-displayWidth(cell)+2))
		}
		lines = append(lines, strings.TrimRight(line.String(), " "))
		if r == 0 {
			lines = append(lines, strings.Join(rule, "  "))
		}
	}
	return strings.Join(append(lines, "```"), "\n")
}

func renderTableRows(table [][]string) string {
	blocks := make([]string, 0, len(table)-1)
	for _, row := range table[1:] {
		var lines []string
		for c, cell := range row {
			if cell == "" {
				continue
			}
			cell = reLineBreak.ReplaceAllString(cell, "\n")
			if label := strings.Trim(table[0][c], "* "); label != "" {
				cell = "**" + label + ":** " + cell
			}
			lines = append(lines, cell)
		}
		if len(lines) > 0 {
			blocks = append(blocks, strings.Join(lines, "\n"))
		}
	}
	return strings.Join(blocks, "\n\n")
}

// displayWidth counts the columns s takes in a monospaced font, where East
// Asian characters and emoji take two.
func displayWidth(s string) int {
	n := 0
	for _, r := range s {
		switch k := width.LookupRune(r).Kind(); {
		case unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf):
		case k == width.EastAsianWide || k == width.EastAsianFullwidth:
			n += 2
		default:
			n++
		}
	}
	return n
}
