package redact

import (
	"regexp"
	"strings"
)

// Prose is Text for a reply people read as Markdown: a chat answer, or the
// comment written for an agent that posted none. It masks the same credential
// formats, but names a value a credential only in an uppercase NAME=value, so
// URL parameters (?link_token=...), code (token := ..., password: string) and
// the Markdown around a masked value stay intact.
func Prose(s string) string {
	return redactText(s, 0, proseRules)
}

var (
	// The name, with the quote that opens right before it, if any.
	proseAssignment = regexp.MustCompile(`(["']?)\b[A-Z0-9_]*(?:` + credentialNames + `)=`)

	// What follows "NAME=" when it is only a string in code, not "NAME="value.
	proseNameOnly    = regexp.MustCompile(`^["'](?:\W|$)`)
	proseQuotedValue = regexp.MustCompile(`^(?:"(?:[^"\\\r\n]|\\.)+"|'[^'\r\n]+')`)

	// The only values left as they are: a marker, or a <your-password> to fill in.
	proseHarmless = regexp.MustCompile(`^(?:` + Marker + `|<[A-Za-z][A-Za-z _-]*>)`)
	proseHTMLTag  = regexp.MustCompile(`(?i)^<(?:br\b|/[a-z][a-z0-9]*>)`)
)

func maskProseAssignments(s string) string {
	var b strings.Builder
	open := ""
	for {
		m := proseAssignment.FindStringSubmatchIndex(s)
		if m == nil {
			b.WriteString(s)
			return b.String()
		}
		name, quote, rest := s[:m[1]], s[m[2]:m[3]], s[m[1]:]
		open = openDelimiters(open, name)
		b.WriteString(name)

		n, closers := 0, open+quote
		noValue := strings.HasPrefix(rest, "=") // NAME== compares
		if quote != "" && strings.HasPrefix(rest, quote) {
			noValue, closers = proseNameOnly.MatchString(rest), open
		}
		if !noValue {
			n = proseValueLen(rest, closers)
		}
		if value := rest[:n]; n == 0 || proseHarmless.FindString(value) == value {
			b.WriteString(value)
		} else {
			b.WriteString("[REDACTED CREDENTIAL]")
		}
		s = rest[n:]
	}
}

// openDelimiters returns the closing delimiters s still waits for on its last
// line, given the ones it started with. Only the outermost few are tracked.
func openDelimiters(open, s string) string {
	for i := 0; i < len(s); i++ {
		if j := strings.LastIndexByte(open, s[i]); j >= 0 {
			open = open[:j]
		} else if s[i] == '\n' {
			open = ""
		} else if k := strings.IndexByte("`([<", s[i]); k >= 0 && len(open) < 16 {
			open += "`)]>"[k : k+1]
		}
	}
	return open
}

// proseValueLen measures the value s starts with: a quoted part, if any, then
// everything up to whitespace, an HTML tag, or a delimiter in closers. Any other
// delimiter is part of the value: cutting there would show the rest of a
// password.
func proseValueLen(s, closers string) int {
	n := len(proseQuotedValue.FindString(s))
	for {
		i := strings.IndexAny(s[n:], " \t\r\n\\<["+closers)
		if i < 0 {
			return len(s)
		}
		n += i
		switch s[n] {
		case '\\': // an escaped delimiter does not end the value
			n++
			if n < len(s) && strings.IndexByte("\\"+closers, s[n]) >= 0 {
				n++
			}
		case '<', '[': // a marker or placeholder may hold spaces
			if proseHTMLTag.MatchString(s[n:]) {
				return n
			}
			n += max(1, len(proseHarmless.FindString(s[n:])))
		default:
			return n
		}
	}
}
