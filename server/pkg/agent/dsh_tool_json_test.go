package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"runtime"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

func TestDshMalformedToolJSONHistory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	const ready = `{"v":1,"type":"ready","runtime":"dsh","plugin_version":"0.2.1-private.1","capabilities":{"tools":true,"usage":true}}` + "\n"
	const session = `{"v":1,"type":"session","request_id":"t","session_id":"s","resumed":false}` + "\n"
	const problem = "Unterminated string in JSON at position 64 (line 1 column 65)"
	const separator = `\n\nReceived arguments:\n`
	const diagnostic = problem + separator + `{\"value\":\"PRIVATE_ARGUMENT stream disconnected before completion`
	const failure = `{"v":1,"type":"result","request_id":"t","status":"failed","stop_reason":"error","output":"","session_id":"s","resume_rejected":false,"error":{"code":"MALFORMED_RESPONSE","message":"Tool call \"bash\": ` + diagnostic + `"}}` + "\n"
	const start = `{"v":1,"type":"tool_call","request_id":"t","call_id":"1","name":"bash","arguments":"{}"}` + "\n"
	const done = `{"v":1,"type":"tool_result","request_id":"t","call_id":"1","name":"bash","output":"done"}` + "\n"
	const prefix = ready + session
	const clean = prefix + failure
	const secret = "PRIVATE_ARGUMENT"
	replace := func(old, new string) string { return strings.Replace(clean, old, new, 1) }
	// V8's quoted excerpt includes part of the argument before pi-ai's echo.
	const token = `Unexpected token 'P', \"{\"a\":trPRIVATE_AR\"... is not valid JSON`
	const echoed = separator + `{\"a\":trPRIVATE_ARGUMENT}`
	tokenFrames := replace(diagnostic, token+echoed)
	// Frame sizes include the encoded echo and exclude the line terminator.
	padded := func(size int) string {
		return replace(secret, secret+strings.Repeat("x", size-len(strings.TrimSpace(failure))))
	}
	for _, tc := range []struct {
		name, frames, after string
		want                bool
	}{
		{"pi-ai with echo", clean, "", true},
		{"typed error with echo", replace("MALFORMED_RESPONSE", "INVALID_TOOL_ARGUMENTS"), "", true},
		{"token with excerpt", tokenFrames, "", true},
		{"token missing session", strings.Replace(tokenFrames, session, "", 1), "", false},
		{"token after tool", strings.Replace(tokenFrames, prefix, prefix+start, 1), "", false},
		{"token mixed with auth", replace(diagnostic, token+" 401 invalid API key"+echoed), "", false},
		{"token mixed with network", replace(diagnostic, token+" stream disconnected"+echoed), "", false},
		{"empty echo", replace(diagnostic, "Unexpected end of JSON input"+separator), "", true},
		{"echo at frame limit", padded(4096), "", true},
		{"echo exceeds frame limit", padded(4097), "", false},
		{"no ready", session + failure, "", false},
		{"no tools capability", replace(`"tools":true`, `"tools":false`), "", false},
		{"duplicate capability", replace(`"tools":true`, `"tools":false,"tools":true`), "", false},
		{"no session", ready + failure, "", false},
		{"resumed", replace(`"resumed":false`, `"resumed":true`), "", false},
		{"other session", prefix + strings.Replace(failure, `"session_id":"s"`, `"session_id":"other"`, 1), "", false},
		{"other request", replace(`"request_id":"t"`, `"request_id":"other"`), "", false},
		{"resume rejected", replace(`"resume_rejected":false`, `"resume_rejected":true`), "", false},
		{"output", replace(`"output":""`, `"output":"PRIVATE_ARGUMENT"`), "", false},
		{"unknown activity", prefix + `{"v":1,"type":"activity"}` + "\n" + failure, "", false},
		{"unknown result field", replace(`"status":`, `"tool":"bash","status":`), "", false},
		{"duplicate type", replace(`"type":"session"`, `"type":"tool_call","type":"session"`), "", false},
		{"malformed", prefix + "{\n" + failure, "", false},
		{"truncated tail", clean + "{", "", false},
		{"unterminated result", strings.TrimSuffix(clean, "\n"), "", false},
		{"protocol error", prefix + `{"v":1,"type":"protocol_error","code":"oops"}` + "\n" + failure, "", false},
		{"wrong version", replace(`"v":1`, `"v":2`), "", false},
		{"started", prefix + start + failure, "", false},
		{"completed", prefix + start + done + failure, "", false},
		{"orphan result", prefix + done + failure, "", false},
		{"late tool", clean + start, "", false},
		{"duplicate result", clean + failure, "", false},
		{"conflicting result", clean + `{"v":1,"type":"result","request_id":"t","status":"failed","error":{"code":"SERVER","message":"stream disconnected before completion"}}` + "\n", "", false},
		{"invalid tool payload", prefix + strings.Replace(start, "{}", secret, 1) + failure, "", false},
		{"error on stderr only", prefix, "echo 'INVALID_TOOL_ARGUMENTS: PRIVATE_ARGUMENT' >&2", false},
		{"clipped echo", prefix, "printf 'INVALID_TOOL_ARGUMENTS: %3000sPRIVATE_ARGUMENT' x >&2", false},
		{"lossy display buffer", prefix + strings.Repeat(`{"v":1,"type":"text","request_id":"t","content":"x"}`+"\n", 270) + start + failure, "", false},
		{"stderr", clean, "echo '401 invalid API key PRIVATE_ARGUMENT' >&2", false},
		{"abnormal exit", clean, "exit 2", false},
		{"unexpected success", clean, "exit 0", false},
		{"cancelled stop", replace(`"stop_reason":"error"`, `"stop_reason":"cancelled"`), "", false},
		{"mixed", replace("in JSON", "in JSON: 403 permission denied PRIVATE_ARGUMENT"), "", false},
		{"mixed network", replace(`\n\nReceived`, `\nstream disconnected before completion\n\nReceived`), "", false},
		{"wrong delimiter", replace(`\n\nReceived`, `\nReceived`), "", false},
		{"wrong shape", replace(problem, "Tool arguments must be a JSON object"), "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			path := writeDshFixture(t, "IFS= read -r execute\nprintf '%s' \"$FRAMES\"\n"+tc.after+"\nexit 1\n")
			b, err := New("dsh", Config{ExecutablePath: path, TaskID: "t", Env: map[string]string{"FRAMES": tc.frames}, Logger: slog.New(slog.NewTextHandler(&logs, nil))})
			if err != nil {
				t.Fatal(err)
			}
			s, err := b.Execute(t.Context(), "test", ExecOptions{Timeout: testFallbackTimeout})
			if err != nil {
				t.Fatal(err)
			}
			result := <-s.Result
			if result.NoToolCallsStarted != tc.want {
				t.Errorf("no tools=%v, want %v", result.NoToolCallsStarted, tc.want)
			}
			if tc.want && result.Error != taskfailure.MalformedToolJSONMessage {
				t.Error("missing parameter-free syntax diagnostic")
			}
			if strings.Contains(result.Error, "stream disconnected") {
				t.Fatal("tool failure became a network error")
			}
			for msg := range s.Messages {
				if data, err := json.Marshal(msg); err != nil || bytes.Contains(data, []byte("PRIVATE_AR")) {
					t.Error("raw tool argument forwarded")
				}
			}
			if strings.Contains(result.Error+result.Output+logs.String(), "PRIVATE_AR") {
				t.Error("argument leaked")
			}
		})
	}
	// Hold the pipe open after result until the adapter sends cancel. An
	// otherwise complete transcript cannot override either context outcome.
	for _, timeout := range []bool{false, true} {
		name := "cancel"
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		if timeout {
			name = "timeout"
			expired := newExpirableContext()
			ctx, cancel = expired, expired.expire
		}
		t.Run(name, func(t *testing.T) {
			path := writeDshFixture(t, "IFS= read -r execute\ncat <<'END'\n"+clean+"END\nIFS= read -r cancel\nexit 1\n")
			b, err := New("dsh", Config{ExecutablePath: path, TaskID: "t", Logger: slog.Default()})
			if err != nil {
				t.Fatal(err)
			}
			s, err := b.Execute(ctx, "test", ExecOptions{Timeout: testFallbackTimeout})
			if err != nil {
				t.Fatal(err)
			}
			<-s.Messages
			cancel()
			if result := <-s.Result; result.NoToolCallsStarted {
				t.Fatal("cancelled prompt certified")
			}
		})
	}
}
