package redact

import (
	"fmt"
	"regexp"
	"strings"
)

var credentialEnvName = regexp.MustCompile(`^(?i:[A-Z0-9_]*(?:` + credentialNames + `))$`)

func maskEnvValue(name, value string) string {
	if value != "" && credentialEnvName.MatchString(name) && !IsMarker(value) {
		return "[REDACTED CREDENTIAL]"
	}
	return value
}

// envSyntax describes name and value fields in one notation.
type envSyntax struct {
	// field has groups for the whole field, its key, then its scalar, which
	// has one group per quoting style.
	field *regexp.Regexp
	// The text allowed between two fields of one entry: from a name to its
	// value, from a value to its name, and from a value to the one replacing
	// it in a diff.
	toValue, toName, toChanged *regexp.Regexp
}

// lineLabel is what a viewer prints before a line: a file listing's number, or
// a grep path and line number. grep ends them with "-" on context lines.
const lineLabel = `[ \t]*(?:\d+(?:→|\t|\\+t))?(?:[^\s:"\\]*[./][^\s:"\\]*[^\s:"\\+-][:-])?(?:\d+[:-])?`

// envSyntaxes[n] matches text that has been encoded as a JSON string n times.
// Some providers report a tool result as its raw JSON, and that result may
// itself hold JSON in a string, such as a manifest annotation.
var envSyntaxes = [][]envSyntax{newEnvSyntaxes(0), newEnvSyntaxes(1), newEnvSyntaxes(2)}

func newEnvSyntaxes(depth int) []envSyntax {
	// Each round of encoding doubles the backslashes and escapes the quotes.
	backslash := strings.Repeat(`\\`, 1<<depth)
	quote := strings.Repeat(`\\`, 1<<depth-1) + `"`
	newline, space, escape := `\r?\n`, `\s*`, ``
	if depth > 0 {
		esc := strings.Repeat(`\\`, 1<<(depth-1))
		newline = `(?:` + esc + `r)?` + esc + `n`
		space = `(?:\s|` + esc + `[rnt])*`
		escape = fmt.Sprintf(`|\\{1,%d}[^"\\nr]`, 1<<depth-1)
	}
	// char is one character of the original text, other than those excluded.
	char := func(except string) string {
		return `(?:[^"\\` + except + `]|` + backslash + `|` + quote + escape + `)`
	}
	// Output clipped inside a quoted scalar ends it early, with the text or with
	// the quote of an enclosing string.
	quoted := quote + `((?:[^"\\\r\n]|` + backslash + `(?:` + backslash + `|` + quote + `|[^"\\\r\n])` + escape + `)*)\\*(?:"|$)`
	// A plain scalar ends at a comment, and never starts with "|" or ">", which
	// introduce a block on the following lines.
	word := char(`\s`) + `*`
	plain := `((?:[^\s'"\\#|>]|` + backslash + `)` + word + `(?:[ \t]+` + char(`\s#`) + word + `)*)`

	gap := func(re string) *regexp.Regexp { return regexp.MustCompile(`^` + re + `$`) }
	comma := space + `,` + space + lineLabel + `[+-]?` + space
	line := `[ \t]*(?:#` + char(`\r\n`) + `*)?` + newline + lineLabel
	return []envSyntax{
		{ // JSON
			field:     regexp.MustCompile(`(` + quote + `(name|value)` + quote + space + `:` + space + quoted + `)`),
			toValue:   gap(comma),
			toName:    gap(comma),
			toChanged: gap(space + `,?` + space + lineLabel + `\+` + space),
		},
		{ // YAML
			field: regexp.MustCompile(`(?:(?m:^)|[^\w.\\-]|\\[nt])[+-]?` +
				`((?:` + quote + `|')?(name|value)(?:` + quote + `|')?[ \t]*:[ \t]*` +
				`(?:` + quoted + `|'((?:` + char(`'\r\n`) + `|'')*)'|` + plain + `))`),
			// "- " starts another list item. Wider, it may also be a removed
			// line, which only matters where a value is expected.
			toValue:   gap(line + `(?:\+?[ \t]*|-(?:[ \t]{2,})?)`),
			toName:    gap(line + `(?:\+?[ \t]*|-)`),
			toChanged: gap(line + `\+[ \t]*`),
		},
	}
}

// EnvPairs masks credential values in adjacent name/value fields. Call it
// before clipping tool output, since the name may follow the value.
func EnvPairs(s string) string {
	if !strings.Contains(s, "name") || !strings.Contains(s, "value") {
		return s
	}
	for depth, syntaxes := range envSyntaxes {
		if !strings.Contains(s, strings.Repeat(`\`, depth)) {
			break
		}
		for _, syntax := range syntaxes {
			s = syntax.mask(s)
		}
	}
	return s
}

func (x envSyntax) mask(s string) string {
	type field struct {
		start, end             int
		scalarStart, scalarEnd int
		isName, credential     bool
	}
	var fields []field
	for _, m := range x.field.FindAllStringSubmatchIndex(s, -1) {
		f := field{start: m[2], end: m[3], isName: s[m[4]:m[5]] == "name"}
		for i := 6; i < len(m); i += 2 {
			if m[i] >= 0 {
				f.scalarStart, f.scalarEnd = m[i], m[i+1]
			}
		}
		f.credential = f.isName && credentialEnvName.MatchString(s[f.scalarStart:f.scalarEnd])
		fields = append(fields, f)
	}
	adjacent := func(gap *regexp.Regexp, i int) bool {
		return gap.MatchString(s[fields[i].end:fields[i+1].start])
	}
	secret := make([]bool, len(fields))
	for i, f := range fields {
		if !f.credential {
			continue
		}
		if v := i + 1; v < len(fields) && !fields[v].isName && adjacent(x.toValue, i) {
			secret[v] = true
			if v+1 < len(fields) && !fields[v+1].isName && adjacent(x.toChanged, v) {
				secret[v+1] = true
			}
		}
		if v := i - 1; v >= 0 && !fields[v].isName && adjacent(x.toName, v) {
			secret[v] = true
			if v > 0 && !fields[v-1].isName && adjacent(x.toChanged, v-1) {
				secret[v-1] = true
			}
		}
	}

	var b strings.Builder
	last := 0
	for i, f := range fields {
		if !secret[i] || f.scalarStart == f.scalarEnd || IsMarker(s[f.scalarStart:f.scalarEnd]) {
			continue
		}
		b.WriteString(s[last:f.scalarStart])
		b.WriteString("[REDACTED CREDENTIAL]")
		last = f.scalarEnd
	}
	return b.String() + s[last:]
}
