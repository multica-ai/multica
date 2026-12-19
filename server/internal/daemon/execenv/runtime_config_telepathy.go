package execenv

import "strings"

// Telepathy: a live run messages the person it works for with `multica
// telepathy send` (or the daemon's telepathy_send tool) and keeps working;
// the reply comes back into the same run. The guidance is written for issue
// and chat runs on a server that takes Telepathy (ctx.TelepathyEnabled, from
// the claim), a server-wide fact that keeps the brief byte-identical run to
// run.

const telepathyCommandLine = "- `multica telepathy send \"<message>\" [--sensitive-reply] [--wait --timeout <dur>]` — message the person this run works for without ending your turn; use it only as `### Telepathy` describes.\n"

func telepathyInBrief(ctx TaskContextForEnv) bool {
	if !ctx.TelepathyEnabled {
		return false
	}
	kind := classifyTask(ctx)
	return kind == kindIssue || kind == kindChat
}

func writeTelepathy(b *strings.Builder) {
	b.WriteString("### Telepathy\n\n")
	b.WriteString("`multica telepathy send \"<message>\"` (or the `telepathy_send` tool, when you have it) messages the person this run works for and returns at once: your turn and your reasoning go on. The message appears in this run's issue thread or in the chat, marked as coming from this live run, and the person is notified.\n\n")
	b.WriteString("- Use it only for something you need from them to go on well (a code shown on their phone, a quick yes or no, a file only they have), or to answer a question they put into this run while you work. It is not for progress updates, and it never replaces your final reply.\n")
	b.WriteString("- Keep working after it returns. Their reply reaches this run at your next step as an added message that starts \"Telepathy reply to your message <id>\". When you cannot go on without the answer, add `--wait --timeout <dur>` and set your shell tool's timeout above it: the command blocks until they reply and prints the reply, or exits 6 when the time passes; the message stays open either way.\n")
	b.WriteString("- For a sign-in code or anything else that must not stay in the history, add `--sensitive-reply`. Use the value, and never repeat it in comments, messages or files.\n")
	b.WriteString("- A line of your reply text that starts with `⟪telepathy⟫ ` followed by the message is sent the same way, once; never inside a code block.\n")
	b.WriteString("- If this run has ended when they reply, the reply starts your next run.\n\n")
}
