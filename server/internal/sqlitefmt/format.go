//go:build personal

// Package sqlitefmt formats build-time SQLite plans without interpolating
// unescaped SQL text into the plan's JSON representation.
package sqlitefmt

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

type Formatter func(string, ...any) string

func Sprintf(format Formatter, query string, args ...any) string {
	if query == "/*native-noop*/SELECT 1" {
		return "SELECT 1"
	}
	const prefix = "-- native-sqlite:"
	if !strings.HasPrefix(query, prefix) {
		return format(query, args...)
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(query, prefix))
	if err != nil {
		panic(fmt.Errorf("invalid native SQL template: %w", err))
	}
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		panic(fmt.Errorf("invalid native SQL template: %w", err))
	}
	part := func(text string) string {
		if !strings.Contains(text, "%") {
			return text
		}
		if len(args) == 0 {
			return format(text)
		}
		// Each field uses explicit argument positions. Consume the final
		// argument so formatting a subset does not append EXTRA diagnostics.
		suffix := format("%T", args[len(args)-1])
		result := format(text+fmt.Sprintf("%%[%d]T", len(args)), args...)
		return strings.TrimSuffix(result, suffix)
	}
	var walk func(any) any
	walk = func(value any) any {
		switch item := value.(type) {
		case string:
			return part(item)
		case []any:
			for i := range item {
				item[i] = walk(item[i])
			}
			return item
		case map[string]any:
			result := make(map[string]any, len(item))
			for key, field := range item {
				result[part(key)] = walk(field)
			}
			return result
		default:
			return item
		}
	}
	data, err = json.Marshal(walk(value))
	if err != nil {
		panic(err)
	}
	return prefix + base64.StdEncoding.EncodeToString(data)
}
