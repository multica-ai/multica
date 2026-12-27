package execenv

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func renderProjectContext(ctx TaskContextForEnv) string {
	var b strings.Builder
	writeProjectContext(&b, ctx)
	return b.String()
}

// TestWriteProjectContextBoundsLongDescription pins GH #6144: a multi-megabyte
// project description is not embedded whole in the runtime brief every
// session; the brief keeps a head and tail preview and points at the CLI.
func TestWriteProjectContextBoundsLongDescription(t *testing.T) {
	t.Parallel()

	head := "HEAD-PROJECT-MARKER\n"
	middle := strings.Repeat("project detail line\n", 4000)
	tail := "\nTAIL-PROJECT-MARKER"
	desc := head + middle[:len(middle)/2] + "OMITTED-PROJECT-MIDDLE\n" + middle[len(middle)/2:] + tail

	out := renderProjectContext(TaskContextForEnv{
		ProjectID:          "proj-123",
		ProjectTitle:       "Big Project",
		ProjectDescription: desc,
	})
	if !strings.Contains(out, "HEAD-PROJECT-MARKER") {
		t.Errorf("brief lost the project description opening")
	}
	if !strings.Contains(out, "TAIL-PROJECT-MARKER") {
		t.Errorf("brief lost the project description closing text")
	}
	if strings.Contains(out, "OMITTED-PROJECT-MIDDLE") {
		t.Errorf("brief still embeds the long middle of the project description")
	}
	if len(out) > projectDescriptionBriefBudget+4<<10 {
		t.Errorf("brief = %d bytes, want it bounded near %d bytes", len(out), projectDescriptionBriefBudget)
	}
	if want := "multica project get proj-123 --output json"; !strings.Contains(out, want) {
		t.Errorf("brief missing pointer %q", want)
	}
	if !utf8.ValidString(out) {
		t.Errorf("brief is not valid UTF-8")
	}
}

// TestWriteProjectContextKeepsShortDescription pins that ordinary project
// descriptions stay verbatim.
func TestWriteProjectContextKeepsShortDescription(t *testing.T) {
	t.Parallel()

	desc := "Always write copy in British English."
	out := renderProjectContext(TaskContextForEnv{ProjectID: "proj-1", ProjectDescription: desc})
	if !strings.Contains(out, desc) {
		t.Errorf("short project description was not embedded verbatim: %s", out)
	}
	if strings.Contains(out, "bytes omitted") {
		t.Errorf("short project description was unexpectedly truncated: %s", out)
	}
}
