package daemon

import (
	"io"
	"os"
	"path/filepath"
	"strings"
)

// stageQuickCreateRequest writes a verified UTF-8 draft file inside the task's
// isolated workdir so quick-create can pass `--description-file ./<name>`
// directly when the user's input is already a complete description.
//
// The CLI only accepts files inside the workdir. Use an exclusive random name
// and only advertise the draft after both the write and close succeed.
func stageQuickCreateRequest(dir string, t Task) string {
	if dir == "" || strings.TrimSpace(t.QuickCreatePrompt) == "" || t.ParentIssueID != "" ||
		len(t.QuickCreateSourceContext) > 0 || strings.Contains(t.QuickCreatePrompt, "mention://") {
		return ""
	}
	f, err := os.CreateTemp(dir, ".multica-request-*.md")
	if err != nil {
		return ""
	}
	_, writeErr := io.WriteString(f, t.QuickCreatePrompt)
	if closeErr := f.Close(); writeErr != nil || closeErr != nil {
		os.Remove(f.Name())
		return ""
	}
	return filepath.Base(f.Name())
}
