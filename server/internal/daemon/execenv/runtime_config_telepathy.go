package execenv

import "strings"

// Telepathy: a live run messages the person it works for with `multica
// telepathy send` (or the daemon's telepathy_send tool) and keeps working;
// the reply comes back into the same run. The guidance is written for issue
// and chat runs on a server that takes Telepathy (ctx.TelepathyEnabled, from
// the claim), a server-wide fact that keeps the brief byte-identical run to
// run.

const telepathyCommandLine = "- `multica telepathy send \"<message>\" [--kind ask|share] [--sensitive-reply] [--wait --timeout <dur>]` — ask or tell the person this run works for something without ending your turn; use it only as `### Telepathy` describes.\n"

func telepathyInBrief(ctx TaskContextForEnv) bool {
	if !ctx.TelepathyEnabled {
		return false
	}
	kind := classifyTask(ctx)
	return kind == kindIssue || kind == kindChat
}

func writeTelepathy(b *strings.Builder) {
	b.WriteString("### Telepathy\n\n")
	b.WriteString("The `telepathy_send` tool, when you have it, or else `multica telepathy send \"<message>\"`, messages the person this run works for and returns at once: your turn and your reasoning go on. The message appears in this run's issue thread or in the chat, marked as coming from this live run, and the person is notified.\n\n")
	b.WriteString("- **Ask** (the default, `--kind ask`): when the work would go better with something only they can give (a value, a choice, a code shown on their phone, a yes, a file), ask, then keep working on everything that does not need it. When the answer arrives, use it from that point on.\n")
	b.WriteString("- **Share** (`--kind share`): when they would want to know something now (a finding, a risk, a heads-up on something you are about to do). A reply is optional.\n")
	b.WriteString("- Also use it to answer a question they put into this run while you work. It is not for routine progress updates, and it never replaces your final reply.\n")
	b.WriteString("- Their reply reaches this run at your next step as an added message that starts \"Telepathy reply to your message <id>\". Only when you truly cannot go further without an answer, add `--wait --timeout <dur>` to an ask and set your shell tool's timeout above it: the command blocks until they reply and prints the reply, or exits 6 when the time passes; the message stays open either way.\n")
	b.WriteString("- For a sign-in code or anything else that must not stay in the history, ask with `--sensitive-reply`. Use the value, and never repeat it in comments, messages or files.\n")
	b.WriteString("- Without the tool or a shell, a line of your written reply text that starts with `⟪telepathy⟫ ` (an ask) or `⟪telepathy:share⟫ ` (a share) followed by the message is sent the same way, once; never inside a code block. Thinking is not read for this.\n")
	b.WriteString("- If this run has ended when they reply, the reply starts your next run.\n\n")
}
