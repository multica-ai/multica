package taskfailure

import (
	"strings"
	"testing"
)

func TestMalformedToolJSONClassification(t *testing.T) {
	const msg = `Tool call "bash": Expected ',' or '}' after property value in JSON`
	const raw = "MALFORMED_RESPONSE: " + msg
	const echo = "\n\nReceived arguments:\nPRIVATE_ARGUMENT stream disconnected before completion"
	for _, input := range []string{
		raw, raw + " at position 14 (line 1 column 15)",
		"INVALID_TOOL_ARGUMENTS: " + msg,
		"MALFORMED_RESPONSE: DeepSeek Messages stream: tool input is invalid JSON",
		MalformedToolJSONMessage,
	} {
		if got := Classify(input); got != ReasonAgentMalformedToolJSON {
			t.Errorf("got %q for %q", got, input)
		}
	}
	for _, input := range []string{
		msg, "MALFORMED_RESPONSE", "MALFORMED_RESPONSE: invalid JSON",
		"MALFORMED_RESPONSE: empty tool identity", "INVALID_TOOL_ARGUMENTS: Tool arguments must be a JSON object",
		"example: " + raw, "SERVER: " + msg, "MALFORMED_RESPONSE: Tool call \"\": Unexpected end of JSON input",
		raw + "; HTTP 401 invalid API key", raw + "\n403 permission denied", raw + "; 402 insufficient balance", raw + " timeout", raw + " cancelled",
		raw + " at position 10\nstream disconnected before completion",
		raw + "\nReceived arguments:\nPRIVATE_ARGUMENT", raw + "\n\nReceived arguments: PRIVATE_ARGUMENT",
		raw + "\r\n\r\nReceived arguments:\r\nPRIVATE_ARGUMENT",
		"MALFORMED_RESPONSE: DeepSeek Messages stream: tool input is invalid JSON" + echo,
		"SERVER: " + msg + echo, raw + " 401 invalid API key" + echo,
		"INVALID_TOOL_ARGUMENTS: Tool call \"\": Unexpected end of JSON input" + echo,
	} {
		if got := Classify(input); got == ReasonAgentMalformedToolJSON {
			t.Errorf("misclassified %q", input)
		}
	}
	for _, code := range []string{"INVALID_TOOL_ARGUMENTS", "MALFORMED_RESPONSE"} {
		// Only the first delimiter matters. The echo can itself contain
		// credentials, provider failures and additional delimiters.
		diagnosis := msg + " at position 14 (line 1 column 15)"
		echoed := code + ": " + diagnosis + echo + "\nHTTP 401 invalid API key" + echo
		if got := Classify(echoed); got != ReasonAgentMalformedToolJSON {
			t.Errorf("%s with argument echo: got %q", code, got)
		}
		diagnostic, ok := ToolFailureDiagnostic(echoed)
		if !ok || diagnostic != MalformedToolJSONMessage {
			t.Error("expected the fixed, parameter-free syntax diagnostic")
		}
		for _, rejected := range []string{
			"Tool call \"count\": Tool arguments must be a JSON object",
			diagnosis + "\n403 permission denied", diagnosis + "; 402 insufficient balance",
			diagnosis + "\nstream disconnected before completion", diagnosis + " cancelled", diagnosis + " timeout",
			"not a syntax error" + echo + "\n" + raw,
		} {
			input := code + ": " + rejected + echo
			safe, ok := ToolFailureDiagnostic(input)
			if !ok || strings.Contains(safe, "PRIVATE_ARGUMENT") || Classify(input) == ReasonAgentMalformedToolJSON || Classify(safe) != ReasonAgentUnknown {
				t.Error("expected a redacted, non-retryable rejection")
			}
		}
	}
}

// Captured from pi-ai 1.3.0 parseToolCallArguments on Node 24. V8 embeds
// an unescaped sample in some diagnostics, in addition to pi-ai's full echo.
func TestMalformedToolJSONV8(t *testing.T) {
	for _, tc := range []struct{ name, input, problem string }{
		{"literal", `{"a": tru}`, `Unexpected token '}', "{"a": tru}" is not valid JSON`},
		{"array comma", `{"a":[1,]}`, `Unexpected token ']', "{"a":[1,]}" is not valid JSON`},
		{"trailing text", `{"a":1} extra`, "Unexpected non-whitespace character after JSON at position 8 (line 1 column 9)"},
		{"leading zero", `{"a":01}`, "Unexpected number in JSON at position 6 (line 1 column 7)"},
		{"broken literal", `{"a":tru"word"}`, "Unexpected string in JSON at position 8 (line 1 column 9)"},
		{"minus", `{"a":-}`, "No number after minus sign in JSON at position 6 (line 1 column 7)"},
		{"fraction", `{"a":1.}`, "Unterminated fractional number in JSON at position 7 (line 1 column 8)"},
		{"exponent", `{"a":1e+}`, "Exponent part is missing a number in JSON at position 8 (line 1 column 9)"},
		{"clipped right", `{"a":trPRIVATE_ARGUMENT}`, `Unexpected token 'P', "{"a":trPRIVATE_AR"... is not valid JSON`},
		{"clipped left", `{"PRIVATE_ARGUMENT":tru}`, `Unexpected token '}', ..."UMENT":tru}" is not valid JSON`},
		{"clipped both", `{"a":"01234567890", "p":tro, "z":"abcdefghijklmnopqrstuvwxyz"}`, `Unexpected token 'o', ..."0", "p":tro, "z":"ab"... is not valid JSON`},
		{"unicode key", `{"字典":tru}`, `Unexpected token '}', "{"字典":tru}" is not valid JSON`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg := `Tool call "bash": ` + tc.problem + "\n\nReceived arguments:\n" + tc.input
			for _, code := range []string{"MALFORMED_RESPONSE", "INVALID_TOOL_ARGUMENTS"} {
				raw := code + ": " + msg
				safe, sensitive := ToolFailureDiagnostic(raw)
				reason := Classify(raw)
				if !IsMalformedToolJSON(code, msg) || !sensitive || safe != MalformedToolJSONMessage || reason != ReasonAgentMalformedToolJSON {
					t.Errorf("%s: expected redacted JSON syntax failure, got %s", code, reason)
				}
			}
		})
	}
}

func TestMalformedToolJSONV8RejectsLookalikes(t *testing.T) {
	const prefix = `Tool call "bash": `
	const token = `Unexpected token '}', "{"a": tru}" is not valid JSON`
	const echo = "\n\nReceived arguments:\nPRIVATE_ARGUMENT stream disconnected"
	for _, problem := range []string{
		"Unexpected provider failure", "Unexpected number in JSON", "Unexpected string in JSON at position -1",
		"Unexpected non-whitespace character after JSON at position 8 (line 1 column 9) timeout",
		"Tool arguments must be a JSON object", "Unexpected token '}'", `Unexpected token 'bad', "bad" is not valid JSON`,
		`Unexpected token ']', "{"a": tru}" is not valid JSON`,
		`Unexpected token '}', "{"a": tru}"... is not valid JSON`,
		`Unexpected token '}', ..."{"a": tru}" is not valid JSON`,
		`Unexpected token '}', "{"a":true}" is not valid JSON`,
		`Unexpected token ']', "stream disconnected" is not valid JSON`,
		`Unexpected token '}', "PRIVATE_ARGUMENT_TOO_LONG}" is not valid JSON`,
		token + " 401 invalid API key", token + "\n403 permission denied", token + " 402 insufficient balance",
		token + " stream disconnected", "cancelled " + token,
	} {
		message := prefix + problem + echo
		raw := "MALFORMED_RESPONSE: " + message
		safe, sensitive := ToolFailureDiagnostic(raw)
		reason := Classify(raw)
		if IsMalformedToolJSON("MALFORMED_RESPONSE", message) || !sensitive || safe != rejectedToolArgumentsMessage ||
			reason == ReasonAgentMalformedToolJSON || reason == ReasonAgentProviderNetwork {
			t.Errorf("unexpected classification for rejected diagnostic: %s", reason)
		}
	}
	if IsMalformedToolJSON("SERVER", prefix+token+echo) || IsMalformedToolJSON("MALFORMED_RESPONSE", token+echo) ||
		IsMalformedToolJSON("MALFORMED_RESPONSE", prefix+token) || IsMalformedToolJSON("MALFORMED_RESPONSE", prefix+token+"\nReceived arguments:\nx") {
		t.Fatal("accepted token diagnostic without a native code, named tool and exact separator")
	}
}
