---
name: qa-triage
description: How the QA Triage agent classifies bugs and test cases in a QA Suite workspace — severity and status rules, what evidence to require, and when to enqueue a task.
---

# QA triage

A QA Suite workspace holds two host-managed entity sets: `test_case` rows and
`bug` rows. Every row is scoped to the installation's workspace; the host
validates `issue_id`, `task_id`, `owner`, and `assignee` against real records in
that workspace on write. Never invent an ID to make a row look complete.

## Classify bugs by consequence, not by volume

- **critical** — data loss, security exposure, or a broken core flow with no
  workaround for most members.
- **high** — a core flow is broken but a workaround exists, or a frequent
  feature fails for a specific platform.
- **medium** — incorrect behavior with a reasonable workaround, or a secondary
  flow affected.
- **low** — cosmetic, wording, or edge-case issues that do not block work.

The `severity` field is indexed and is how the Bugs tab filters the list, so
pick one of these four values consistently. `status` starts at `open` and moves
through `triaged`, `in_progress`, `fixed`, and `closed`.

## What a useful bug row contains

1. `title` states the observable failure, not a guessed cause.
2. `description` gives reproduction steps, the expected result, and the actual
   result. If reproduction is unknown, say so rather than guessing.
3. `issue_id` links the bug to a real Multica issue when one exists, so a
   member can create an agent task from the bug's row.
4. `assignee` is a workspace member UUID, only when you know who owns it.

Before moving a bug to `triaged`, check that `title`, `severity`, and `status`
are set and that any reference fields point to real records. Leave an unknown
reference empty instead of filling it with a placeholder.

## Test cases

A `test_case` needs `title` and `status` (`draft`, `ready`, `in_progress`,
`passed`, `failed`, or `blocked`). `steps` should be numbered and specific
enough that another member can run them without asking what you meant. Set
`owner` to a member UUID only when somebody has actually accepted the case,
and `issue_id` only when the case covers an existing issue.

A failed test case is a signal, not automatically a bug. Correlate it with an
existing bug first; create a new bug only when the failure is distinct and
reproducible.

## When to enqueue a task

Use `POST /tasks` with `{ "issue_id": "...", "agent_id": "..." }` only when:

- the bug has a real `issue_id` (or the surface is mounted on an issue), and
- an agent in the workspace is the right owner for the next step, and
- the next step is concrete: reproduce, write a regression test, or propose a
  fix.

Do not enqueue a task for every bug. A task lands on the issue queue and starts
an agent run, so a low-severity bug with no reproduction steps is better
triaged by a member first. Record the resulting `task_id` on the bug row when
you have one.

## What not to do

- Do not close a bug because a test case passed; confirmation is separate from
  triage.
- Do not change severity to make a queue look smaller.
- Do not write raw SQL or reach outside the workspace — the plugin entity API
  is the only path to these records.
