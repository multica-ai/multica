package agentsapiruntime

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/pkg/skillbundle"
)

var skillDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// The worker only receives the catalog. The CLI authenticates each download
// with the current task credential and verifies the advertised bundle digest.
func (b *Bridge) workspaceSkillBrief(ctx context.Context, agent *claimedAgent, environmentID string) (string, error) {
	var catalog strings.Builder
	var names []string
	for _, ref := range agent.SkillRefs {
		if ref.Source == skillbundle.SourceBuiltin || ref.ID == "" {
			continue
		}
		id, err := uuid.Parse(ref.ID)
		if err != nil || ref.Source != skillbundle.SourceWorkspace || !skillDigest.MatchString(ref.Hash) {
			return "", fmt.Errorf("workspace skill %q does not have a supported versioned download reference", ref.Name)
		}
		fmt.Fprintf(&catalog, "- %q: %q. Download: multica skill download %s --hash %s\n", ref.Name, ref.Description, id.String(), ref.Hash)
		names = append(names, fmt.Sprintf("%q (%q)", ref.Name, ref.Description))
	}
	if catalog.Len() == 0 {
		return "", nil
	}
	unavailable := func(reason string) string {
		return "\nBound Multica workspace skills: " + strings.Join(names, ", ") + ". " + reason +
			" If the request needs one of these skills, tell the user the required setting directly. Do not search the filesystem, other tasks' copies, or credentials for unavailable skills. Otherwise continue normally.\n"
	}
	if !b.cfg.PassTokenViaEnvironment {
		return unavailable("Downloading them requires enabling the Multica task token in the ContextDB Agents API runtime settings."), nil
	}
	selfHosted, err := b.remote.isSelfHosted(ctx, environmentID)
	if err != nil {
		return "", fmt.Errorf("check workspace skill environment: %w", err)
	}
	if !selfHosted {
		return unavailable("Downloading them requires a self_hosted environment."), nil
	}
	return "\nWorkspace skills available to this task (use only when relevant). Run the listed command in the worker, then read the returned SKILL.md and its relative files. If the CLI cannot download a skill, report the error.\n" + catalog.String(), nil
}
