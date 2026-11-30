package slack

import (
	"strings"
	"unicode/utf8"
)

// normalizeSlackMarkdownLinks wraps bare http/https URLs outside code and
// existing link constructs in CommonMark angle-bracket autolinks (<url>).
//
// Slack's Block Kit markdown parser fails to recognize bare URLs that touch
// adjacent CJK characters or full-width punctuation (for example "：https://...")
// as clickable link elements. Wrapping bare URLs in <...> satisfies CommonMark
// autolink syntax for markdown blocks while also matching formatMrkdwn's
// reSlackEntity rule so the plain-text notification fallback preserves them as
// clickable Slack mrkdwn links without escaping angle brackets.
func normalizeSlackMarkdownLinks(text string) string {
	if text == "" || (!strings.Contains(text, "http://") && !strings.Contains(text, "https://")) {
		return text
	}

	var out strings.Builder
	var prose strings.Builder
	out.Grow(len(text) + 16)

	var fenceChar byte
	var fenceLen int

	flushProse := func() {
		if prose.Len() == 0 {
			return
		}
		out.WriteString(normalizeMarkdownProseLinks(prose.String()))
		prose.Reset()
	}

	offset := 0
	for offset < len(text) {
		nlIdx := strings.IndexByte(text[offset:], '\n')
		var lineWithNL, lineBody string
		if nlIdx >= 0 {
			lineEnd := offset + nlIdx + 1
			lineWithNL = text[offset:lineEnd]
			lineBody = strings.TrimSuffix(text[offset:offset+nlIdx], "\r")
			offset = lineEnd
		} else {
			lineWithNL = text[offset:]
			lineBody = strings.TrimSuffix(lineWithNL, "\r")
			offset = len(text)
		}

		if fenceLen > 0 {
			out.WriteString(lineWithNL)
			if isClosingFence(lineBody, fenceChar, fenceLen) {
				fenceChar = 0
				fenceLen = 0
			}
			continue
		}

		if ch, n, ok := parseOpeningFence(lineBody); ok {
			flushProse()
			out.WriteString(lineWithNL)
			fenceChar = ch
			fenceLen = n
			continue
		}

		prose.WriteString(lineWithNL)
	}

	flushProse()
	return out.String()
}

func normalizeMarkdownProseLinks(s string) string {
	if !strings.Contains(s, "http://") && !strings.Contains(s, "https://") {
		return s
	}

	var out strings.Builder
	out.Grow(len(s) + 16)

	i := 0
	for i < len(s) {
		switch s[i] {
		case '\\':
			if i+1 < len(s) && isASCIIPunct(s[i+1]) {
				out.WriteString(s[i : i+2])
				i += 2
				continue
			}
		case '`':
			tickLen, end, ok := scanInlineCodeSpan(s, i)
			if ok {
				out.WriteString(s[i:end])
				i = end
			} else {
				out.WriteString(s[i : i+tickLen])
				i += tickLen
			}
			continue
		case '<':
			if end, ok := scanProtectedAngleBracket(s, i); ok {
				out.WriteString(s[i:end])
				i = end
				continue
			}
		case '!', '[':
			if end, ok := scanMarkdownLinkOrImage(s, i); ok {
				out.WriteString(s[i:end])
				i = end
				continue
			}
		case 'h':
			if (strings.HasPrefix(s[i:], "https://") || strings.HasPrefix(s[i:], "http://")) && isBareURLPrefixAllowed(s, i) {
				if end, ok := scanBareURL(s, i); ok {
					out.WriteByte('<')
					out.WriteString(s[i:end])
					out.WriteByte('>')
					i = end
					continue
				}
			}
		}

		_, size := utf8.DecodeRuneInString(s[i:])
		if size <= 0 {
			size = 1
		}
		out.WriteString(s[i : i+size])
		i += size
	}

	return out.String()
}

func scanInlineCodeSpan(s string, start int) (tickLen int, end int, ok bool) {
	for start+tickLen < len(s) && s[start+tickLen] == '`' {
		tickLen++
	}
	j := start + tickLen
	for j < len(s) {
		if s[j] == '\n' {
			if isBlankLineAfterNewline(s, j) {
				return tickLen, 0, false
			}
			j++
			continue
		}
		if s[j] == '`' {
			n := 0
			for j+n < len(s) && s[j+n] == '`' {
				n++
			}
			if n == tickLen {
				return tickLen, j + n, true
			}
			j += n
			continue
		}
		j++
	}
	return tickLen, 0, false
}

func scanProtectedAngleBracket(s string, start int) (end int, ok bool) {
	if start+1 >= len(s) || s[start] != '<' {
		return 0, false
	}
	rest := s[start+1:]
	hasProtectedPrefix := rest[0] == '@' || rest[0] == '#' || rest[0] == '!' ||
		strings.HasPrefix(rest, "https://") ||
		strings.HasPrefix(rest, "http://") ||
		strings.HasPrefix(rest, "mailto:") ||
		strings.HasPrefix(rest, "tel:")
	if !hasProtectedPrefix {
		return 0, false
	}
	for j := start + 1; j < len(s); j++ {
		switch s[j] {
		case '>':
			if j == start+1 {
				return 0, false
			}
			return j + 1, true
		case '\n', '\r', '<':
			return 0, false
		}
	}
	return 0, false
}

func scanMarkdownLinkOrImage(s string, start int) (end int, ok bool) {
	pos := start
	if s[pos] == '!' {
		pos++
	}
	if pos >= len(s) || s[pos] != '[' {
		return 0, false
	}

	closeBracket := -1
	bracketDepth := 1
	for j := pos + 1; j < len(s); {
		if s[j] == '\n' && isBlankLineAfterNewline(s, j) {
			return 0, false
		}
		if s[j] == '\\' && j+1 < len(s) && isASCIIPunct(s[j+1]) {
			j += 2
			continue
		}
		if s[j] == '`' {
			tickLen, codeEnd, codeOK := scanInlineCodeSpan(s, j)
			if codeOK {
				j = codeEnd
			} else {
				j += tickLen
			}
			continue
		}
		if s[j] == '[' {
			bracketDepth++
			j++
			continue
		}
		if s[j] == ']' {
			bracketDepth--
			if bracketDepth == 0 {
				closeBracket = j
				break
			}
			j++
			continue
		}
		j++
	}
	if closeBracket < 0 || closeBracket+1 >= len(s) || s[closeBracket+1] != '(' {
		return 0, false
	}

	k, ok := skipInlineWhitespace(s, closeBracket+2)
	if !ok || k >= len(s) {
		return 0, false
	}
	if s[k] == ')' {
		return k + 1, true
	}

	if s[k] == '<' {
		k++
		for k < len(s) {
			if s[k] == '\n' || s[k] == '\r' || s[k] == '<' {
				return 0, false
			}
			if s[k] == '\\' && k+1 < len(s) && isASCIIPunct(s[k+1]) {
				k += 2
				continue
			}
			if s[k] == '>' {
				k++
				break
			}
			k++
		}
		if k > len(s) || s[k-1] != '>' {
			return 0, false
		}
	} else {
		parenDepth := 0
		for k < len(s) {
			b := s[k]
			if b == '\\' && k+1 < len(s) && isASCIIPunct(s[k+1]) {
				k += 2
				continue
			}
			if b == '(' {
				parenDepth++
				k++
				continue
			}
			if b == ')' {
				if parenDepth == 0 {
					return k + 1, true
				}
				parenDepth--
				k++
				continue
			}
			if b == ' ' || b == '\t' || b == '\n' || b == '\r' {
				break
			}
			if b < 0x20 || b == 0x7F {
				return 0, false
			}
			k++
		}
	}

	k, ok = skipInlineWhitespace(s, k)
	if !ok || k >= len(s) {
		return 0, false
	}
	if s[k] == ')' {
		return k + 1, true
	}

	// Optional link title enclosed in "...", '...', or (...).
	var closeTitle byte
	switch s[k] {
	case '"':
		closeTitle = '"'
	case '\'':
		closeTitle = '\''
	case '(':
		closeTitle = ')'
	default:
		return 0, false
	}
	k++
	for k < len(s) {
		if s[k] == '\n' && isBlankLineAfterNewline(s, k) {
			return 0, false
		}
		if s[k] == '\\' && k+1 < len(s) && isASCIIPunct(s[k+1]) {
			k += 2
			continue
		}
		if s[k] == closeTitle {
			k++
			break
		}
		k++
	}
	if k > len(s) || s[k-1] != closeTitle {
		return 0, false
	}

	k, ok = skipInlineWhitespace(s, k)
	if !ok || k >= len(s) || s[k] != ')' {
		return 0, false
	}
	return k + 1, true
}

func skipInlineWhitespace(s string, idx int) (int, bool) {
	seenNewline := false
	for idx < len(s) {
		switch s[idx] {
		case ' ', '\t', '\r':
			idx++
		case '\n':
			if seenNewline {
				return 0, false
			}
			seenNewline = true
			idx++
		default:
			return idx, true
		}
	}
	return idx, true
}

func isBlankLineAfterNewline(s string, nlIdx int) bool {
	j := nlIdx + 1
	for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\r') {
		j++
	}
	return j < len(s) && s[j] == '\n'
}

func isBareURLPrefixAllowed(s string, start int) bool {
	if start == 0 {
		return true
	}
	prev := s[start-1]
	if (prev >= 'a' && prev <= 'z') || (prev >= 'A' && prev <= 'Z') || (prev >= '0' && prev <= '9') {
		return false
	}
	return prev != '_' && prev != '+'
}

func scanBareURL(s string, start int) (int, bool) {
	schemeLen := len("http://")
	if strings.HasPrefix(s[start:], "https://") {
		schemeLen = len("https://")
	}

	j := start + schemeLen
	for j < len(s) && isBareURLScanByte(s[j]) {
		j++
	}
	end := trimTrailingBareURLPunct(s, start, j)
	if end <= start+schemeLen {
		return 0, false
	}
	if !hasValidURLAuthority(s[start+schemeLen : end]) {
		return 0, false
	}
	return end, true
}

func isBareURLScanByte(b byte) bool {
	if b <= 0x20 || b >= 0x7F {
		return false
	}
	switch b {
	case '<', '>', '"', '\\', '`', '|':
		return false
	default:
		return true
	}
}

func trimTrailingBareURLPunct(s string, start, end int) int {
	for end > start {
		last := s[end-1]
		switch last {
		case '?', '!', '.', ',', ':', '*', '_', '~', '\'', '"':
			end--
			continue
		case ';':
			if endsWithHTMLEntity(s[start:end]) {
				return end
			}
			end--
			continue
		case ')':
			if countByte(s[start:end], ')') > countByte(s[start:end], '(') {
				end--
				continue
			}
		case ']':
			if countByte(s[start:end], ']') > countByte(s[start:end], '[') {
				end--
				continue
			}
		case '}':
			if countByte(s[start:end], '}') > countByte(s[start:end], '{') {
				end--
				continue
			}
		}
		break
	}
	return end
}

func endsWithHTMLEntity(u string) bool {
	amp := strings.LastIndexByte(u, '&')
	if amp < 0 || len(u)-amp < 3 {
		return false
	}
	body := u[amp+1 : len(u)-1]
	for i := 0; i < len(body); i++ {
		c := body[i]
		isValid := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || (i == 0 && c == '#')
		if !isValid {
			return false
		}
	}
	return true
}

func countByte(s string, target byte) int {
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] == target {
			n++
		}
	}
	return n
}

func hasValidURLAuthority(afterScheme string) bool {
	authority := afterScheme
	if cut := strings.IndexAny(authority, "/?#"); cut >= 0 {
		authority = authority[:cut]
	}
	if at := strings.LastIndexByte(authority, '@'); at >= 0 {
		authority = authority[at+1:]
	}
	if authority == "" {
		return false
	}
	host := authority
	if strings.HasPrefix(host, "[") {
		if closeBracket := strings.IndexByte(host, ']'); closeBracket > 1 {
			host = host[1:closeBracket]
		} else {
			return false
		}
	} else if colon := strings.IndexByte(host, ':'); colon >= 0 {
		host = host[:colon]
	}
	if host == "" {
		return false
	}
	for i := 0; i < len(host); i++ {
		c := host[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			return true
		}
	}
	return false
}

func isASCIIPunct(b byte) bool {
	return (b >= '!' && b <= '/') ||
		(b >= ':' && b <= '@') ||
		(b >= '[' && b <= '`') ||
		(b >= '{' && b <= '~')
}
