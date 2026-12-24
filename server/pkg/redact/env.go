package redact

import (
	"regexp"
	"strings"
)

const envName = `(?i:[A-Z0-9_]*(?:` + credentialNames + `))`

var credentialEnvName = regexp.MustCompile(`^` + envName + `$`)

func maskEnvValue(name, value string) string {
	if value != "" && credentialEnvName.MatchString(name) && !IsMarker(value) {
		return "[REDACTED CREDENTIAL]"
	}
	return value
}

type envPattern struct {
	re   *regexp.Regexp
	yaml bool
}

var envPatterns = func() []envPattern {
	var patterns []envPattern
	// Each expression captures just the value, in either field order.
	add := func(start, name, sep, value, end string, yaml bool) {
		patterns = append(patterns,
			envPattern{regexp.MustCompile(start + name + sep + value + end), yaml},
			envPattern{regexp.MustCompile(start + value + sep + name + end), yaml})
	}

	const yamlName = `(?:name|"name"|'name')[ \t]*:[ \t]*(?:` + envName + `|"` + envName + `"|'` + envName + `')[ \t]*(?:#[^\r\n]*)?`
	const yamlValue = `(?:value|"value"|'value')[ \t]*:[ \t]*("(?:[^"\\\r\n]|\\.)*"|'(?:[^'\r\n]|'')*'|[^"'\r\n \t][^\r\n]*?)[ \t]*(?:[ \t]+#[^\r\n]*)?`
	add(`(?m)^[ \t]*(?:-[ \t]+)?`, yamlName, `\r?\n[ \t]*`, yamlValue, `\r?$`, true)

	// Match adjacent fields even in a fragment of a larger transcript. In a
	// JSON string, both the delimiters and the inner escapes have another
	// layer of quoting. Keep that layer intact when replacing the value.
	addJSON := func(q, space, body string) {
		colon := q + space + ":" + space + q
		add("", q+"name"+colon+envName+q, space+","+space,
			q+"value"+colon+"("+body+")"+q, "", false)
	}
	addJSON(`"`, `\s*`, `(?:[^"\\]|\\.)*`)
	addJSON(`\\"`, `(?:\s|\\[rnt])*`, `(?:[^"\\]|\\\\(?:\\["\\]|[^"\\]))*`)
	return patterns
}()

// EnvPairs masks credential values in adjacent name/value fields. Call it
// before clipping tool output, since the name may follow the value.
func EnvPairs(s string) string {
	if !strings.Contains(s, "name") || !strings.Contains(s, "value") {
		return s
	}
	for _, pattern := range envPatterns {
		var b strings.Builder
		last := 0
		for _, m := range pattern.re.FindAllStringSubmatchIndex(s, -1) {
			start, end := m[2], m[3]
			v := s[start:end]
			if pattern.yaml {
				if v == "" || strings.HasPrefix(v, "#") || v == "|" || v == ">" {
					continue
				}
				if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
					start++
					end--
				}
			}
			if start == end || IsMarker(s[start:end]) {
				continue
			}
			b.WriteString(s[last:start])
			b.WriteString("[REDACTED CREDENTIAL]")
			last = end
		}
		if last > 0 {
			b.WriteString(s[last:])
			s = b.String()
		}
	}
	return s
}
