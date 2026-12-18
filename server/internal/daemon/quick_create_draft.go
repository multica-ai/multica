package daemon

import (
	"io"
	"os"
	"path/filepath"
	"strings"
)

// stageQuickCreateRequest writes a verified UTF-8 draft file inside the task's
// isolated workdir so quick-create can pass `--description-file ./<name>`
// directly whenever the user's input should be preserved verbatim.
//
// Only source-context quick-creates are excluded because they carry an attached
// historical snapshot alongside a short branch instruction that the agent may
// still ground into a clearer body. Plain quick-creates, sub-issues opened from
// "Add sub issue", and prompts containing topical `mention://` references all
// benefit from direct verbatim reuse (MUL-11485).
//
// The CLI only accepts files inside the workdir. Use an exclusive random name
// and only advertise the draft after both the write and close succeed.
func stageQuickCreateRequest(dir string, t Task) string {
	if dir == "" || strings.TrimSpace(t.QuickCreatePrompt) == "" || len(t.QuickCreateSourceContext) > 0 {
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
