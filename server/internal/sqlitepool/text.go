//go:build personal

package pgxpool

import (
	"crypto/sha256"
	"database/sql/driver"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"modernc.org/sqlite"
)

func init() {
	scalars := map[string]struct {
		count int32
		call  func([]driver.Value) (driver.Value, error)
	}{
		"lower": {1, func(a []driver.Value) (driver.Value, error) {
			if a[0] == nil {
				return nil, nil
			}
			return strings.ToLower(fmt.Sprint(a[0])), nil
		}},
		"upper": {1, func(a []driver.Value) (driver.Value, error) {
			if a[0] == nil {
				return nil, nil
			}
			return strings.ToUpper(fmt.Sprint(a[0])), nil
		}},
		"left":  {2, func(a []driver.Value) (driver.Value, error) { return takeText(a, false) }},
		"right": {2, func(a []driver.Value) (driver.Value, error) { return takeText(a, true) }},
		"split_part": {3, func(a []driver.Value) (driver.Value, error) {
			if a[0] == nil || a[1] == nil || a[2] == nil {
				return nil, nil
			}
			n, err := strconv.Atoi(fmt.Sprint(a[2]))
			if err != nil || n == 0 {
				return nil, fmt.Errorf("split_part index must be a nonzero integer")
			}
			value, separator := fmt.Sprint(a[0]), fmt.Sprint(a[1])
			parts := []string{value}
			if separator != "" {
				parts = strings.Split(value, separator)
			}
			if n < 0 {
				n = len(parts) + n + 1
			}
			if n < 1 || n > len(parts) {
				return "", nil
			}
			return parts[n-1], nil
		}},
		"string_to_array": {-1, func(a []driver.Value) (driver.Value, error) {
			if len(a) < 2 || len(a) > 3 {
				return nil, fmt.Errorf("string_to_array requires two or three arguments")
			}
			if a[0] == nil {
				return nil, nil
			}
			text := fmt.Sprint(a[0])
			var parts []string
			if text == "" {
				parts = []string{}
			} else if a[1] == nil {
				for _, r := range text {
					parts = append(parts, string(r))
				}
			} else if a[1] == "" {
				parts = []string{text}
			} else {
				parts = strings.Split(text, fmt.Sprint(a[1]))
			}
			values := make([]any, len(parts))
			for i, value := range parts {
				if len(a) == 3 && a[2] != nil && value == a[2] {
					values[i] = nil
				} else {
					values[i] = value
				}
			}
			return jsonText(values)
		}},
		"regexp_replace": {-1, replaceRegexp},
		"regexp_i_like": {2, func(a []driver.Value) (driver.Value, error) {
			if a[0] == nil || a[1] == nil {
				return nil, nil
			}
			matched, err := regexp.MatchString("(?is)"+fmt.Sprint(a[1]), fmt.Sprint(a[0]))
			return integerBool(matched), err
		}},
		"like": {-1, matchLike},
		"sha2": {2, func(a []driver.Value) (driver.Value, error) {
			if a[0] == nil || a[1] == nil {
				return nil, nil
			}
			if fmt.Sprint(a[1]) != "256" {
				return nil, fmt.Errorf("unsupported SHA2 digest length")
			}
			var data []byte
			switch value := a[0].(type) {
			case []byte:
				data = value
			case string:
				data = []byte(value)
			default:
				return nil, fmt.Errorf("SHA2 requires text or bytes")
			}
			sum := sha256.Sum256(data)
			return sum[:], nil
		}},
		"encode": {2, func(a []driver.Value) (driver.Value, error) {
			if a[0] == nil || a[1] == nil {
				return nil, nil
			}
			var data []byte
			switch value := a[0].(type) {
			case []byte:
				data = value
			case string:
				data = []byte(value)
			default:
				return nil, fmt.Errorf("encode requires bytes")
			}
			switch strings.ToLower(fmt.Sprint(a[1])) {
			case "hex":
				return hex.EncodeToString(data), nil
			case "base64":
				return base64.StdEncoding.EncodeToString(data), nil
			}
			return nil, fmt.Errorf("unsupported binary encoding")
		}},
		"decode": {2, func(a []driver.Value) (driver.Value, error) {
			if a[0] == nil || a[1] == nil {
				return nil, nil
			}
			switch strings.ToLower(fmt.Sprint(a[1])) {
			case "hex":
				return hex.DecodeString(fmt.Sprint(a[0]))
			case "base64":
				return base64.StdEncoding.DecodeString(strings.NewReplacer("\n", "", "\r", "", " ", "", "\t", "").Replace(fmt.Sprint(a[0])))
			default:
				return nil, fmt.Errorf("unsupported binary encoding")
			}
		}},
		"native_check_definition": {2, func(a []driver.Value) (driver.Value, error) {
			if a[0] == nil || a[1] == nil {
				return nil, nil
			}
			definition, name := fmt.Sprint(a[0]), fmt.Sprint(a[1])
			pattern := regexp.MustCompile(`(?i)\bCONSTRAINT\s+(?:"` + regexp.QuoteMeta(name) + `"|` + regexp.QuoteMeta(name) + `)\s+CHECK\s*\(`)
			match := pattern.FindStringIndex(definition)
			if match == nil {
				return nil, nil
			}
			start := match[1] - 1
			depth := 0
			quoted := false
			for i := start; i < len(definition); i++ {
				c := definition[i]
				if c == '\'' {
					if quoted && i+1 < len(definition) && definition[i+1] == '\'' {
						i++
						continue
					}
					quoted = !quoted
				}
				if quoted {
					continue
				}
				if c == '(' {
					depth++
				}
				if c == ')' {
					depth--
					if depth == 0 {
						return definition[start : i+1], nil
					}
				}
			}
			return nil, fmt.Errorf("invalid local CHECK definition")
		}},
	}
	for name, definition := range scalars {
		call := definition.call
		if err := sqlite.RegisterFunction(name, &sqlite.FunctionImpl{NArgs: definition.count, Deterministic: true, Scalar: func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) { return call(args) }}); err != nil {
			panic(err)
		}
	}
}

func takeText(args []driver.Value, right bool) (driver.Value, error) {
	if args[0] == nil || args[1] == nil {
		return nil, nil
	}
	text := []rune(fmt.Sprint(args[0]))
	n, err := strconv.Atoi(fmt.Sprint(args[1]))
	if err != nil {
		return nil, err
	}
	if n < 0 {
		n = len(text) + n
	}
	if n < 0 {
		n = 0
	}
	if n > len(text) {
		n = len(text)
	}
	if right {
		return string(text[len(text)-n:]), nil
	}
	return string(text[:n]), nil
}

func matchLike(args []driver.Value) (driver.Value, error) {
	if len(args) < 2 || len(args) > 3 {
		return nil, fmt.Errorf("LIKE requires two or three arguments")
	}
	if args[0] == nil || args[1] == nil {
		return nil, nil
	}
	escape := '\\'
	if len(args) == 3 {
		if args[2] == nil {
			return nil, nil
		}
		value := fmt.Sprint(args[2])
		if value == "" {
			escape = 0
		} else if utf8.RuneCountInString(value) != 1 {
			return nil, fmt.Errorf("LIKE escape must be one character")
		} else {
			escape, _ = utf8.DecodeRuneInString(value)
		}
	}
	var pattern strings.Builder
	pattern.WriteString("(?s)^")
	escaped := false
	for _, r := range fmt.Sprint(args[0]) {
		if escaped {
			pattern.WriteString(regexp.QuoteMeta(string(r)))
			escaped = false
			continue
		}
		switch {
		case escape != 0 && r == escape:
			escaped = true
		case r == '%':
			pattern.WriteString(".*")
		case r == '_':
			pattern.WriteByte('.')
		default:
			pattern.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	if escaped {
		return nil, fmt.Errorf("LIKE pattern ends with escape")
	}
	pattern.WriteByte('$')
	matched, err := regexp.MatchString(pattern.String(), fmt.Sprint(args[1]))
	return integerBool(matched), err
}

func replaceRegexp(args []driver.Value) (driver.Value, error) {
	if len(args) < 3 || len(args) > 4 {
		return nil, fmt.Errorf("regexp_replace requires three or four arguments")
	}
	for _, arg := range args {
		if arg == nil {
			return nil, nil
		}
	}
	flags := ""
	if len(args) == 4 {
		flags = fmt.Sprint(args[3])
	}
	prefix := "(?s)"
	if strings.ContainsAny(flags, "mn") {
		prefix = "(?m)"
	}
	if strings.Contains(flags, "i") {
		prefix += "(?i)"
	}
	re, err := regexp.Compile(prefix + fmt.Sprint(args[1]))
	if err != nil {
		return nil, err
	}
	var replacement strings.Builder
	escaped := false
	for _, r := range fmt.Sprint(args[2]) {
		if escaped {
			switch {
			case r >= '0' && r <= '9':
				replacement.WriteString("${" + string(r) + "}")
			case r == '&':
				replacement.WriteString("${0}")
			default:
				replacement.WriteRune(r)
			}
			escaped = false
			continue
		}
		if r == '\\' {
			escaped = true
		} else if r == '$' {
			replacement.WriteString("$$")
		} else {
			replacement.WriteRune(r)
		}
	}
	if escaped {
		replacement.WriteByte('\\')
	}
	text := fmt.Sprint(args[0])
	template := replacement.String()
	if strings.Contains(flags, "g") {
		return re.ReplaceAllString(text, template), nil
	}
	match := re.FindStringSubmatchIndex(text)
	if match == nil {
		return text, nil
	}
	result := append([]byte{}, text[:match[0]]...)
	result = re.ExpandString(result, template, text, match)
	result = append(result, text[match[1]:]...)
	return string(result), nil
}
