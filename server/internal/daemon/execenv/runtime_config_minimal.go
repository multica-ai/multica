package execenv

import (
	"fmt"
	"strings"
)

// The minimal brief exists to measure what the full brief costs. An agent
// whose runtime_config sets `"runtime_brief": "minimal"` gets, on issue runs,
// only what a run cannot work without:
//
//   - one sentence saying Multica is reached through the `multica` CLI;
//   - the agent's own instructions, which its owner wrote;
//   - the repository list, because the working directory starts without a
//     checkout.
//
// Workflow, status, comment formatting, mentions, sub-issues, question cards,
// the command catalogue and the output rules are all left out. A run that
// posts no comment still delivers: the server posts its final output for it.
//
// Running the same issues through two agents that differ only in this setting
// compares the two briefs on one daemon, one machine and one CLI.

// buildMinimalBriefSegments builds the minimal brief and reports the spans
// that make it up, as buildMetaSkillSegments does for the full brief.
func buildMinimalBriefSegments(ctx TaskContextForEnv) (string, []briefSegment) {
	var b strings.Builder
	var segments []briefSegment
	start := 0
	closeSegment := func(kind briefSegmentKind) {
		if b.Len() > start {
			segments = append(segments, briefSegment{kind: kind, text: b.String()[start:]})
		}
		start = b.Len()
	}

	b.WriteString("# Multica Agent Runtime\n\n")
	fmt.Fprintf(&b, "When you need to interact with Multica, use the `multica` CLI: wherever a `multica ...` command is shown, run it as `%s ...`.\n\n", multicaCLICommand())
	closeSegment(briefSegmentRules)

	if strings.TrimSpace(ctx.AgentInstructions) != "" {
		writeAgentIdentity(&b, ctx)
	}
	closeSegment(briefSegmentIdentity)

	if len(ctx.Repos) > 0 {
		b.WriteString("## Repositories\n\n")
		b.WriteString("Fetch a repository with `multica repo checkout <url>`:\n\n")
		for _, repo := range ctx.Repos {
			line, _, _ := repositoryBriefLine(repo)
			b.WriteString(line + "\n")
		}
		b.WriteString("\n")
	}
	closeSegment(briefSegmentContext)

	return b.String(), segments
}
