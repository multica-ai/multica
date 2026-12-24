package execenv

import "strings"

// Agent questions (MUL-7067): an agent that needs a person's decision posts a
// structured question with `multica issue question ask` and ends its turn;
// the answer arrives as that person's reply and starts the next run. The
// guidance is written only for issue tasks on a server that takes questions
// (ctx.AgentQuestionsEnabled, from the claim), a server-wide fact that is
// stable across a session's runs, so it keeps the brief byte-identical run to
// run.

const askQuestionCommandLine = "- `multica issue question ask <issue-id> --file <questions.json> [--content-file <path>] [--attachment <path>] [--parent <comment-id>]` — ask the people on the issue for a decision they answer with a click; `### Asking for a decision` says when to ask. JSON format and an example: `multica issue question ask --help`.\n"

// askQuestionStep4Line points step 4 at the card: an agent reading the
// workflow in order has otherwise settled on a plain comment before it reaches
// the question section.
const askQuestionStep4Line = "   When the result hinges on a choice `### Asking for a decision` covers, a question card is this reply.\n"

// askQuestionFileDeliveryLine replaces the file line of `## Output` when the
// reply can be a card. The plain line calls the comment command the only way a
// file reaches the reader, which sends an agent back to a second comment for
// the proposal's screenshots (MUL-12055).
const askQuestionFileDeliveryLine = "**Delivering files here:** files go on the reply itself, with `--attachment <path>` (repeatable) on the command that posts it: `multica issue comment add` for a comment, `multica issue question ask` for a question card — the only way a screenshot or artifact reaches the reader.\n"

func askQuestionsInBrief(ctx TaskContextForEnv) bool {
	return ctx.AgentQuestionsEnabled && classifyTask(ctx) == kindIssue
}

// The trigger is whose choice it is, not whether the agent could make or undo
// it. The earlier wording stacked four conditions, let any safe reversible
// default settle the decision, and closed with "keep working", so cards were
// almost never posted (MUL-11705). Prose asks such as "please confirm" are the
// observable signal that a card was due.
func writeAskingForDecision(b *strings.Builder) {
	b.WriteString("### Asking for a decision\n\n")
	b.WriteString("Ask with a question card when the result hinges on a choice that is the people's to make — scope, user-visible behavior, wording, or a trade-off between reasonable options — and the issue and its comments don't settle it. Anything you would write as \"please confirm\" or \"I assumed X\" belongs on a card. If they asked to be consulted step by step, ask at their pace.\n\n")
	b.WriteString("- First finish what doesn't depend on the answer and summarize it in `--content-file`, with its screenshots and files on the same card via `--attachment`, never in a separate comment before it. Ask under the `--parent` your reply would use, with everything this thread needs decided on one card; say what each option changes and mark your recommendation.\n")
	b.WriteString("- Ask only what changes the result: usually 1–4 questions, 2–6 options each. Go up to 10 only when they asked to be interviewed or to settle many points at once. Leave a question that depends on another answer for the next card.\n")
	b.WriteString("- A posted question IS your reply for that thread: it satisfies step 4 and `## Output`, and for this decision it replaces the `blocked` route. Then end your turn — in a run that answers several threads, once every thread has its reply in the listed order: no other comment in that thread, no status change, no waiting, no acting on a guessed or recommended answer.\n")
	b.WriteString("- The answer arrives as a reply under your question and starts your next run; continue from it without re-asking. People may leave questions unanswered: go with your recommended option or your own judgment on those and say what you chose, but that is not approval, so ask again before anything that needs a go-ahead. A plain follow-up reply or annotation under an open question also starts you while leaving the card open: answer their follow-up first, and if they already settled the choice or changed direction, carry on without mechanically re-prompting for the old card.\n\n")
}
