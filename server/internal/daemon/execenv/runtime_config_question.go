package execenv

import "strings"

// Agent questions (MUL-7067): an agent that needs a person's decision posts a
// structured question with `multica issue question ask` and ends its turn;
// the answer arrives as that person's reply and starts the next run. The
// guidance is written only for issue tasks on a server that takes questions
// (ctx.AgentQuestionsEnabled, from the claim), a server-wide fact that is
// stable across a session's runs, so it keeps the brief byte-identical run to
// run.

const askQuestionCommandLine = "- `multica issue question ask <issue-id> --file <questions.json> [--content-file <path>] [--parent <comment-id>]` — ask the people on the issue for a decision they answer with a click; use it only as `### Asking for a decision` describes. JSON format and an example: `multica issue question ask --help`.\n"

func askQuestionsInBrief(ctx TaskContextForEnv) bool {
	return ctx.AgentQuestionsEnabled && classifyTask(ctx) == kindIssue
}

// cannotProceedSuffix extends the "cannot proceed" status rule, in each of
// its three forms, when the brief teaches questions. That rule is read before
// `### Asking for a decision`, and an agent that lacks a person's decision used
// to take its `blocked` route (prose question, status flip) without ever
// reaching the card. Empty when the server takes no questions, so the rule
// never points at a section the brief does not have.
func cannotProceedSuffix(ctx TaskContextForEnv) string {
	if !askQuestionsInBrief(ctx) {
		return ""
	}
	return " A decision a person must make is not a blocker: ask it on a card (`### Asking for a decision`) and leave the status alone."
}

func writeAskingForDecision(b *strings.Builder) {
	b.WriteString("### Asking for a decision\n\n")
	b.WriteString("Ask when a decision only a person can make would change what you deliver and nothing on the issue, in its comments, or in the code settles it; ask too when the person wants to be consulted step by step, at the pace they set. Guess instead only when a wrong guess is cheap to redo, and state the assumption in your reply. Any question you would otherwise have typed in prose — \"A or B?\", \"should I also…?\" — goes on a card, not into comment text. Asking does not stall the issue: the card ends your run, and the answer starts the next one.\n\n")
	b.WriteString("- Write the questions to a JSON file inside your working directory and run `multica issue question ask` with the same `--parent` your reply would use; put any explanation in `--content-file`. Put everything this thread needs decided on one card (at most 4 questions, 2–6 concrete options each), say what each option changes, and mark the option you recommend when you have one.\n")
	b.WriteString("- A posted question IS your reply for that thread: it satisfies step 4 and `## Output`, and when the missing piece is that decision it replaces the `blocked` route. Once the command succeeds, end your turn: post no other comment in that thread, leave the status as it is, do not wait or poll for the answer, and do not continue on a guessed or recommended answer.\n")
	b.WriteString("- The answer arrives as the person's reply under your question and starts your next run, naming each question and the chosen option ids. Continue the task from there without asking again what was answered.\n\n")
}
