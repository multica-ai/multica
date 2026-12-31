package agent

import (
	"log/slog"
	"strings"
	"testing"
)

// The JSON-event CLIs expose the same boundary as the ACP runtimes: text before
// a tool call is narration, and Result.Output — which becomes the issue comment
// when the agent posted none — carries only the text after the latest one.
// Joining the whole run's text instead pushed long runs past the server's
// comment cap, so the issue showed a notice in place of the answer (#14304).
func TestJSONEventBackendsDeliverFinalAnswerWithoutNarration(t *testing.T) {
	t.Parallel()

	const answer = "Fixed the login bug."
	narration := strings.Repeat("Let me check the next file. ", 20)
	text := func(s string) string {
		return `{"type":"text","sessionID":"ses","part":{"type":"text","text":"` + s + `"}}`
	}
	step := func(reason string, lines ...string) []string {
		out := append([]string{`{"type":"step_start","sessionID":"ses","part":{"type":"step-start"}}`}, lines...)
		return append(out, `{"type":"step_finish","sessionID":"ses","part":{"type":"step-finish","reason":"`+reason+`","tokens":{"input":1,"output":1}}}`)
	}
	const tool = `{"type":"tool_use","sessionID":"ses","part":{"type":"tool","tool":"bash","callID":"c1","state":{"status":"completed","input":{"command":"ls"},"output":"ok"}}}`

	var longRun []string
	for range 30 {
		longRun = append(longRun, step("tool-calls", text(narration), tool)...)
	}
	endsOnTool := append(append([]string{}, longRun...), step("tool-calls", text(answer), tool)...)
	endsOnTool = append(endsOnTool, step("stop")...)
	longRun = append(longRun, step("stop", text(answer))...)

	cfg := Config{Logger: slog.Default()}
	backends := map[string]func(string, chan<- Message) (string, string){
		"opencode": func(in string, ch chan<- Message) (string, string) {
			r := (&opencodeBackend{cfg: cfg}).processEvents(strings.NewReader(in), ch)
			return r.status, r.output
		},
		"codearts": func(in string, ch chan<- Message) (string, string) {
			r := (&codeartsBackend{cfg: cfg}).processEvents(strings.NewReader(in), ch)
			return r.status, r.output
		},
		"deveco": func(in string, ch chan<- Message) (string, string) {
			r := (&devecoBackend{cfg: cfg}).processEvents(strings.NewReader(in), ch)
			return r.status, r.output
		},
	}
	for name, run := range backends {
		for shape, lines := range map[string][]string{"ends on the answer": longRun, "ends on a tool call": endsOnTool} {
			t.Run(name+"/"+shape, func(t *testing.T) {
				t.Parallel()
				ch := make(chan Message, 1024)
				status, output := run(strings.Join(lines, "\n"), ch)
				if status != "completed" || output != answer {
					t.Fatalf("status = %q, output = %d bytes %.80q, want completed with only %q", status, len(output), output, answer)
				}
				close(ch)
				texts := 0
				for msg := range ch {
					if msg.Type == MessageText {
						texts++
					}
				}
				if texts != 31 {
					t.Fatalf("transcript has %d text messages, want all 31", texts)
				}
			})
		}
	}
}
