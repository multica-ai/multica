package daemon

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/multica-ai/multica/server/pkg/agent"
)

// traeProjectDocLimit is TraeX's default project_doc_max_bytes, documented as
// 32 KB. TraeX reads AGENTS.md only up to that size.
const traeProjectDocLimit = 32_000

func probeTraeLaunchVersion(ctx context.Context, executable string, prefix []string) (string, string) {
	path, err := exec.LookPath(executable)
	if err != nil || !filepath.IsAbs(path) {
		return "", ""
	}
	target, err := canonicalPath(path)
	// A name-dispatching shim can pick a different executable in the task's
	// working directory than it would in the isolated probe directory.
	if err != nil || isNameDispatchingAgentShim(target) {
		return "", ""
	}
	version, err := detectAgentVersion(ctx, agent.NewCommand(target, prefix).ForVersionProbe("traecli"))
	if err != nil {
		return "", ""
	}
	return target, version
}

// traeRuntimeBriefPrompt returns the turn prompt and the brief to send inline.
// The brief stays inline unless TraeX can read all of the task's AGENTS.md,
// which may also hold the repository's own instructions.
func traeRuntimeBriefPrompt(prompt, brief, workDir string, fileWritten bool) (string, string) {
	if !fileWritten {
		return prompt, brief
	}
	info, err := os.Stat(filepath.Join(workDir, "AGENTS.md"))
	if err != nil || info.Size() > traeProjectDocLimit {
		return prompt, brief
	}
	// Project instructions can be overridden or have a lower configured limit.
	const reference = "Follow the Multica runtime brief in the task's `AGENTS.md`. " +
		"If the `MULTICA-RUNTIME` block is missing or incomplete in your context, read the block before acting."
	return reference + "\n\n" + prompt, ""
}
