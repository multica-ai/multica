package execenv

import "strings"

// Built-in reply actions (MUL-11939): an agent can attach 1 to 3 deterministic
// one-click Multica actions (set status, mark duplicate, assign, set priority,
// resolve thread) to an issue comment via `--action` so a person can apply the
// suggested state change right from the reply without starting another run.

const commentAddCommandLineWithActions = "- `multica issue comment add <issue-id> [--content \"...\" | --content-file <path> | --content-stdin] [--parent <comment-id>] [--attachment <path>] [--action <spec>]` — post a comment. Agent-authored bodies MUST use `--content-file` with a file inside your working directory. Repeat `--action` (up to 3) to attach one-click built-in buttons (`status=<key>`, `duplicate=<issue-id>`, `assign=<name|id|none>`, `priority=<urgent|high|medium|low|none>`, `resolve`); full flags: `multica issue comment add --help`.\n"

func replyActionsInBrief(ctx TaskContextForEnv) bool {
	return ctx.ReplyActionsEnabled && classifyTask(ctx) == kindIssue
}

func writeReplyActionsGuidance(b *strings.Builder) {
	b.WriteString("### Built-in reply actions\n\n")
	b.WriteString("When a person can finish or triage with a direct Multica action and no follow-up agent run is needed, attach 1–3 one-click buttons to your comment with repeatable `--action <spec>` flags on `multica issue comment add` instead of posting a question card:\n\n")
	b.WriteString("- `status=<key>` — e.g. `--action status=done` when work is delivered and ready for the human to close (remember `done` stays human).\n")
	b.WriteString("- `duplicate=<issue-id>` — only when a person has to judge whether this is a duplicate: marks it and closes it in one click (e.g. `--action duplicate=MUL-123`). For a duplicate you have confirmed, follow the issue status rules above instead.\n")
	b.WriteString("- `assign=<name|id|none>` — hand off to a specific member, agent, or squad, or `assign=none` to unassign.\n")
	b.WriteString("- `priority=<urgent|high|medium|low|none>` — suggest a priority change.\n")
	b.WriteString("- `resolve` — resolve the current discussion thread.\n\n")
}
