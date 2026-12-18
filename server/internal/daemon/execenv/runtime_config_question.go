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

func writeAskingForDecision(b *strings.Builder) {
	b.WriteString("### Asking for a decision\n\n")
	b.WriteString("When a decision only a person can make would materially change the result, and neither the issue, its comments, the code, nor a safe and reversible default settles it, ask instead of guessing. When the person asked to be consulted step by step, ask at the pace they set. Otherwise keep working: a question interrupts someone.\n\n")
	b.WriteString("- Write the questions to a JSON file inside your working directory and run `multica issue question ask` with the same `--parent` your reply would use; put any explanation in `--content-file`. Put everything this thread needs decided on one card (at most 4 questions, 2–6 concrete options each), say what each option changes, and mark the option you recommend when you have one.\n")
	b.WriteString("- A posted question IS your reply for that thread: it satisfies step 4 and `## Output`, and when the missing piece is that decision it replaces the `blocked` route. Once the command succeeds, end your turn: post no other comment in that thread, leave the status as it is, do not wait or poll for the answer, and do not continue on a guessed or recommended answer.\n")
	b.WriteString("- The answer arrives as the person's reply under your question and starts your next run, naming each question and the chosen option ids. Continue the task from there without asking again what was answered.\n\n")
}
