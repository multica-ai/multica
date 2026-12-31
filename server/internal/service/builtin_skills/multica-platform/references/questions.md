# Questions

Asking a person for a decision with a question card (MUL-7067).

When the brief offers `multica issue question ask`, a choice that is the
people's to make (scope, user-visible behavior, wording, a trade-off between
reasonable options) becomes a question card instead of prose: anything you
would write as "please confirm" or "I assumed X" belongs on a card. People pick
options or write their own answer and submit the card once; the first answer
wins. They can leave any question unanswered.

```bash
multica issue question ask <issue-id> --file questions.json --content-file why.md --parent <comment-id>
```

```json
{"questions": [{"id": "scope", "type": "single", "title": "Which orders should the export include?",
  "options": [{"id": "filtered", "label": "Current filter", "description": "Downloads right away", "recommended": true},
              {"id": "all", "label": "All orders", "description": "Built in the background"}]}]}
```

- Ask only what changes the result: usually 1–4 related questions per card, and
  up to 10 when the person asked to be interviewed or to settle many points at
  once. Leave a question that depends on another answer for the next card.
- 2–6 options per question; `type` is `single` (default) or `multiple`;
  `allow_other` (default true) offers a written answer. Question ids are unique
  on the card and option ids unique within their question: 1–64 ASCII letters,
  digits, `_`, `.` or `-`, starting with a letter or digit. `--help` has the
  full rules.
- Ask under the same `--parent` your reply in that thread would use. A
  comment-triggered run asks under its trigger comment; a run that answers
  several threads asks under the `--parent` listed for that thread.
- Finish what doesn't depend on the answer first and summarize it in
  `--content-file`.
- Screenshots and files go on the card itself: `--attachment <path>`
  (repeatable), with `![shot](./shot.png)` in the text where an image belongs.
  Do not post them in a separate comment first: the inbox opens at the
  question, so the reader would have to scroll up for them. A CLI that answers
  `unknown flag: --attachment` predates this: post the files with
  `multica issue comment add --attachment` first, then ask under the same
  `--parent`.
- Everyone you @mention in `--content-file` gets the card in their inbox. When
  the choice belongs to a particular person, mention them, above all in a run an
  autopilot started, which has no person waiting for it. Without a mention the
  card goes to the author of the comment you reply to, then whoever asked for
  the work, then the issue's member assignee or creator.
- The question is your reply for that thread. End the turn after it succeeds
  and, in a run that answers several threads, every other thread has its reply
  in the listed order: no second comment in that thread, no status change, no
  waiting or polling.
- The answer arrives as the person's reply directly under the question and
  starts your next run. It names each question title and the chosen option
  labels and ids (`- Current filter (`filtered`)`), or `- Other: ...` for a
  written answer. Passages the person quoted in the thread come under
  `Annotations:`, each a `>` quote followed by their note on it.
  `- Not answered` marks a question the person left to you: go with your
  recommended option or your own judgment and say what you chose. It is not
  approval, so ask again before anything that needs a person's
  go-ahead, such as a merge, a deploy or a deletion. A plain reply or quoted
  annotation sent under an open question also starts you (leaving the card
  open so the person can still submit or dismiss it): address their follow-up
  directly, and if their reply already settled the choice or changed direction, carry on from the discussion
  without mechanically re-asking the old card. Only someone who may start you
  can answer; if the answer is deleted, the question opens again.
- `multica issue comment list` tells you where a question stands in every read
  mode: `question_open: true` still waits, `question_answer_comment_id` names
  the answer.
- People can also dismiss a question without answering it. It then shows
  `question_dismissed: true`, takes no answer, and does not start you: carry
  on from the discussion, and ask a new card if the choice is still theirs
  to make.
- Questions and answers cannot be edited; delete and ask again.
