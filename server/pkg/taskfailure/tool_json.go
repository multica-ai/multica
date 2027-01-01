package taskfailure

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf16"
)

// MalformedToolJSONMessage is the complete, parameter-free diagnostic sent
// over the wire. A label or a parser message alone never authorizes replay.
const MalformedToolJSONMessage = "DSH rejected invalid JSON in tool arguments. Check the run for earlier actions before retrying."

const rejectedToolArgumentsMessage = "DSH reported a tool argument error. Inspect the run before retrying."

// DSH's pi-ai adapter names the tool before a V8 JSON.parse diagnostic.
// Match only complete syntax errors. A schema rejection, a quoted example,
// or an additional provider error must not qualify.
const namedToolCall = `^Tool call "[A-Za-z0-9_.-]+": `

var toolJSONSyntax = regexp.MustCompile(
	namedToolCall + `(?:` +
		`Expected ',' or '}' after property value in JSON|Expected ',' or '\]' after array element in JSON|` +
		`Expected double-quoted property name in JSON|Expected property name or '}' in JSON|` +
		`Expected ':' after property name in JSON|Unterminated string in JSON|` +
		`Bad escaped character in JSON|Unexpected end of JSON input` +
		`)(?: at position [0-9]+(?: \(line [0-9]+ column [0-9]+\))?)?$`)

// Node 24 reports these errors with a position, line and column.
var locatedToolJSONSyntax = regexp.MustCompile(
	namedToolCall + `(?:Unexpected non-whitespace character after JSON|Unexpected (?:number|string) in JSON|` +
		`No number after minus sign in JSON|Unterminated fractional number in JSON|Exponent part is missing a number in JSON` +
		`) at position [0-9]+ \(line [1-9][0-9]* column [1-9][0-9]*\)$`)

// V8 quotes up to 20 UTF-16 code units without escaping embedded quotes.
// Check the offending token in that bounded excerpt, never the full echo.
var toolJSONToken = regexp.MustCompile(
	namedToolCall + `Unexpected token '([^\r\n])', (\.\.\.)?"([^\r\n]{1,20})"(\.\.\.)? is not valid JSON$`)

func isToolJSONTokenError(diagnostic string) bool {
	m := toolJSONToken.FindStringSubmatch(diagnostic)
	if m == nil {
		return false
	}
	token, excerpt := m[1], m[3]
	window := utf16.Encode([]rune(excerpt))
	if len(window) > 20 {
		return false
	}
	if m[2] != "" {
		// With a clipped start the parser context is lost. V8 places the
		// offending token exactly ten code units into this window.
		return len(window) > 10 && string(rune(window[10])) == token && (m[4] == "" || len(window) == 20)
	}
	var value json.RawMessage
	syntax, ok := json.Unmarshal([]byte(excerpt), &value).(*json.SyntaxError)
	if !ok || syntax.Offset < 1 || syntax.Offset > int64(len(excerpt)) {
		return false
	}
	// A clipped end retains ten code units starting at the offending token.
	tail := excerpt[syntax.Offset-1:]
	return strings.HasPrefix(tail, token) && (m[4] == "" || len(utf16.Encode([]rune(tail))) == 10)
}

// IsMalformedToolJSON checks both fields of a native DSH terminal error.
func IsMalformedToolJSON(code, message string) bool {
	if code == "MALFORMED_RESPONSE" && message == "DeepSeek Messages stream: tool input is invalid JSON" {
		return true
	}
	if code != "MALFORMED_RESPONSE" && code != "INVALID_TOOL_ARGUMENTS" {
		return false
	}
	// pi-ai and newer Messages adapters append the model's raw arguments.
	// Only the first exact separator ends the diagnostic. Everything after
	// it is untrusted, even if it looks like another failure or delimiter.
	diagnostic, _, echoed := strings.Cut(message, "\n\nReceived arguments:\n")
	return toolJSONSyntax.MatchString(diagnostic) ||
		echoed && (locatedToolJSONSyntax.MatchString(diagnostic) || isToolJSONTokenError(diagnostic))
}

// ToolFailureDiagnostic also protects old daemon reports and rejected
// candidates. Parse errors can contain an excerpt or all the arguments.
func ToolFailureDiagnostic(raw string) (string, bool) {
	// Redacted frames must stay sensitive through duplicate/exit handling.
	if raw == MalformedToolJSONMessage || raw == rejectedToolArgumentsMessage {
		return raw, true
	}
	code, message, _ := strings.Cut(raw, ": ")
	if IsMalformedToolJSON(code, message) {
		return MalformedToolJSONMessage, true
	}
	if containsAny(raw, "\nReceived arguments:", "INVALID_TOOL_ARGUMENTS:", "MALFORMED_RESPONSE: Tool call ",
		"MALFORMED_RESPONSE: DeepSeek Messages stream: tool input", MalformedToolJSONMessage) {
		return rejectedToolArgumentsMessage, true
	}
	return raw, false
}
