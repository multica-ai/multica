package daemon

import (
	"context"
	"fmt"
	"sort"

	"github.com/multica-ai/multica/server/pkg/agent"
)

var discoverAmpPersonalSkills = agent.DiscoverAmpPersonalSkills

// listAmpSkills adds the effective Amp-hosted personal inventory to the
// existing local inventory. Hosted entries are read-only: Amp, not Multica,
// owns them and its CLI does not guarantee their files are materialized.
func (d *Daemon) listAmpSkills(ctx context.Context, rt Runtime) ([]runtimeLocalSkillSummary, bool, error) {
	local, supported, err := listRuntimeLocalSkills(rt.Provider)
	if err != nil || !supported {
		return nil, supported, err
	}
	var command agent.Command
	if spec, ok := d.customProfileLaunchForRuntime(rt.ID); ok {
		command = agent.NewCommand(spec.path, agent.FilterLaunchPrefix(rt.Provider, spec.fixedArgs, d.logger))
	} else {
		if rt.ProfileID != "" {
			return nil, true, fmt.Errorf("Amp runtime profile command is unavailable")
		}
		entry, ok := d.agents()[rt.Provider]
		if !ok {
			return nil, true, fmt.Errorf("no agent configured for provider %q", rt.Provider)
		}
		entry, _ = d.resolveAgentEntry(ctx, rt.Provider, entry)
		command = agent.NewCommand(entry.Path, nil)
	}
	hosted, err := discoverAmpPersonalSkills(ctx, command)
	if err != nil {
		return nil, true, err
	}
	seen := make(map[string]bool, len(local))
	for _, skill := range local {
		seen[skill.Name] = true
	}
	for _, skill := range hosted {
		if seen[skill.Name] {
			continue
		}
		local = append(local, runtimeLocalSkillSummary{
			Key: "amp-hosted:" + skill.Name, Name: skill.Name, Description: skill.Description,
			SourcePath: "Amp personal skills", Provider: rt.Provider, Root: "hosted",
		})
		seen[skill.Name] = true
	}
	sort.Slice(local, func(i, j int) bool { return local[i].Key < local[j].Key })
	return local, true, nil
}
