package daemon

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// TestBuildAutopilotPromptBoundsLongPayloadAndDescription pins GH #8532/#3292:
// a 256 KiB trigger payload and 64k description are not pasted whole into
// every run-only autopilot prompt; each keeps a head and tail preview and
// names the CLI command that returns the full value.
func TestBuildAutopilotPromptBoundsLongPayloadAndDescription(t *testing.T) {
	t.Parallel()

	payload := `{"head":"HEAD-PAYLOAD"}` + strings.Repeat("payload log line\n", 4000) + `{"tail":"TAIL-PAYLOAD"}`
	description := "HEAD-DESCRIPTION\n" + strings.Repeat("instruction line\n", 3000) + "\nTAIL-DESCRIPTION"
	prompt := buildAutopilotPrompt(Task{
		AutopilotID:             "autopilot-1",
		AutopilotRunID:          "run-1",
		AutopilotTitle:          "Watch deployments",
		AutopilotSource:         "webhook",
		AutopilotDescription:    description,
		AutopilotTriggerPayload: []byte(payload),
	})

	for _, want := range []string{
		"HEAD-PAYLOAD", "TAIL-PAYLOAD",
		"multica autopilot run autopilot-1 run-1 --output json",
		"HEAD-DESCRIPTION", "TAIL-DESCRIPTION",
		"multica autopilot get autopilot-1 --output json",
		"bytes omitted",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt missing %q", want)
		}
	}
	if len(prompt) > autopilotPromptPayloadLimit+autopilotPromptDescriptionLimit+4<<10 {
		t.Errorf("prompt = %d bytes, want it bounded near %d bytes", len(prompt), autopilotPromptPayloadLimit+autopilotPromptDescriptionLimit)
	}
	if !utf8.ValidString(prompt) {
		t.Errorf("prompt is not valid UTF-8")
	}
	if n := strings.Count(prompt, "</trigger_payload>"); n != 1 {
		t.Errorf("closing tag count = %d, want 1", n)
	}
	if strings.Index(prompt, "</trigger_payload>") > strings.Index(prompt, "Autopilot instructions:") {
		t.Errorf("autopilot instructions must follow the payload")
	}
	closeIdx := strings.Index(prompt, "</trigger_payload>")
	noteIdx := strings.Index(prompt, "Trigger payload note:")
	if noteIdx < 0 || noteIdx < closeIdx {
		t.Errorf("recovery note must be emitted after the untrusted payload block (note=%d close=%d)", noteIdx, closeIdx)
	}
}

// TestBuildAutopilotPromptBoundsAfterHTMLEscape pins that <, > and & expansion
// is counted against the prompt budget.
func TestBuildAutopilotPromptBoundsAfterHTMLEscape(t *testing.T) {
	t.Parallel()

	payload := `{"text":"` + strings.Repeat("<", 20000) + `"}`
	prompt := buildAutopilotPrompt(Task{
		AutopilotID:             "autopilot-1",
		AutopilotRunID:          "run-1",
		AutopilotTriggerPayload: []byte(payload),
	})
	if len(prompt) > autopilotPromptPayloadLimit+4<<10 {
		t.Errorf("prompt = %d bytes, want it bounded near %d after HTML escaping", len(prompt), autopilotPromptPayloadLimit)
	}
	if !strings.Contains(prompt, "bytes omitted") {
		t.Errorf("prompt missing omitted-bytes note")
	}
	if !utf8.ValidString(prompt) {
		t.Errorf("prompt is not valid UTF-8")
	}
}

// TestBuildAutopilotPromptKeepsShortInputs verifies normal payloads and
// descriptions stay verbatim.
func TestBuildAutopilotPromptKeepsShortInputs(t *testing.T) {
	t.Parallel()

	prompt := buildAutopilotPrompt(Task{
		AutopilotID:             "autopilot-1",
		AutopilotRunID:          "run-1",
		AutopilotDescription:    "Check dependencies.",
		AutopilotTriggerPayload: []byte(`{"action":"opened"}`),
	})
	if !strings.Contains(prompt, `{"action":"opened"}`) {
		t.Errorf("short payload was not embedded verbatim")
	}
	if !strings.Contains(prompt, "Check dependencies.") {
		t.Errorf("short description was not embedded verbatim")
	}
	if strings.Contains(prompt, "bytes omitted") {
		t.Errorf("short autopilot input was unexpectedly truncated")
	}
}
