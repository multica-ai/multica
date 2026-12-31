package service

import (
	"strings"
	"testing"
)

// TestMikaSystemInstructionsPlainReplyDefault pins the default reply formatting
// guideline so Mika's updates stay scannable without decorative emoji or
// ambiguous check marks unless a member or workspace notes ask for them.
func TestMikaSystemInstructionsPlainReplyDefault(t *testing.T) {
	instructions := collapseSpace(MikaSystemInstructions(MikaDefaultName))

	for _, want := range []string{
		"plain text or standard Markdown bullets",
		"Avoid decorative emoji",
		"check marks",
		"unless the member or workspace notes ask for them",
		"proposed, in-progress, and completed work in words",
	} {
		if !containsUnwrapped(instructions, want) {
			t.Errorf("Mika system instructions missing %q", want)
		}
	}

	if strings.Contains(instructions, "✅") {
		t.Error("Mika system instructions must not embed decorative check mark emoji")
	}
}
