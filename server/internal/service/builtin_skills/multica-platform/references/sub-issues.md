# Sub-issues

Whether to split an issue, and how sub-issues and stages start, order and wake
work.

- [Before splitting: one issue, one PR](#before-splitting-one-issue-one-pr)
- [Sub-issues: auto-start statuses start once unblocked, parked or unassigned waits](#sub-issues-auto-start-statuses-start-once-unblocked-parked-or-unassigned-waits)
- [Incorrect to correct](#incorrect-to-correct)

## Before splitting: one issue, one PR

The default for an issue is one agent and one PR, however large. Sub-issues
cost more than they look: each child run starts without the discussion that
produced it, parallel PRs collide on shared files and migration numbers, and a
contract written before either side exists is only checked once both land.

Split only when every piece passes all of these:

- **It can be merged and verified on its own.** Someone can review and test
  it without the other pieces.
- **It touches separate code**, or another repository, so parallel PRs do not
  conflict.
- **Or it needs a different owner:** a human step (configuring an app,
  approving access), a different agent, a different team.

Slice by user-visible behavior, never by layer. Backend / frontend / API
contract sub-issues of one feature fail the first test. Work that does
parallelize well: unrelated bugs, separate repositories, independent research
directions, and large mechanical changes such as translations.

A PR that is large to review is not a reason to split. Organize it into
reviewable commits and put a review guide in its description.

When you do split, say in the parent comment why each piece is independent.
Each child's run gets a `[Parent issue]` block that points it at the parent,
so the child's description carries its scope and acceptance criteria; it does
not need to restate every decision made on the parent.

## Sub-issues: auto-start statuses start once unblocked, parked or unassigned waits

On an agent-assigned issue, the status's parking configuration decides whether
the assignee fires (configured per status in **Settings → Issue Statuses**).
Any non-parked status (e.g. `todo`, and `backlog` in workspaces where `backlog`
auto-starts) enqueues the agent as soon as every earlier stage and
`--blocked-by` issue it waits on reaches done or closed. A parked status (such
as `backlog` when parking is enabled, or a custom parked status) sets the
assignee without triggering, even after those waits end.

`--no-start` on `issue create` only suppresses a run from that single create
write — it does **not** park the issue, so an assigned staged or blocked child
will still start automatically once earlier stages or blockers close. To require
parent review before a later stage starts, either create it in a real parked
status, or (in workspaces with no parked status) ensure the child remains
unassigned after creation (omit `--assignee` and use a status that has no
project workflow handoff) so the parent is woken to review and assign it when
earlier stages close.

| Need | Create the child with |
|---|---|
| Children that may run in parallel | `--status todo`, no stage; an `in_place` directory still runs them one at a time (below) |
| Children that run in order, each starting on its own | `--stage <N>` and `--status todo` |
| A step the parent reviews results before starting | that step's stage in a parked status (e.g. `--status backlog` only if parked in this workspace), or unassigned in a status with no workflow handoff |
| Skip starting on this `issue create` write only (does not park later unblocks) | `--no-start` |
| A wait on an issue outside this parent, or on one sibling rather than a whole stage | `--blocked-by <issue>` (`references/dependencies.md`) |

Order sub-issues of one parent with stages, not with `--blocked-by` chains.

Parallel children — all are queued now, and overlap as far as agent and runtime
capacity and the project's directory allow:

```bash
multica issue create --title "..." --parent <issue-id> --assignee <agent> --status todo
```

**A `local_directory` in `in_place` mode (the default) runs them one at a
time**, read-only reviews included: each run locks the directory, and the others
wait in `waiting_local_directory` while their issues still show `todo`. Before
you tell anyone the children run in parallel, check the project's resources, and
say so when they will run in sequence:

```bash
multica project resource list <project-id> --output json   # resource_ref.execution_mode; missing means in_place
multica issue runs <child-id> --active --output json       # is this child running or waiting?
```

`worktree` mode lets them overlap, but the path must be a git repository with at
least one commit; a plain folder holding several repositories cannot use it. The
mode is the project owner's choice, so suggest it instead of switching it. See
local_directory execution modes in `references/projects.md`.

### Stages: order sub-issues into barrier groups

`--stage <N>` (N >= 1) groups sub-issues under the same parent into ordered
stages. A staged sub-issue waits until every sub-issue in an earlier stage
reaches a done or closed category (including cancellation); `issue get` lists
those waits in `blocked_by` with `via: stage`. They are computed from the
current siblings and no dependency edges are stored, so moving, restaging or
deleting a sibling immediately changes the wait. A later stage created as
`todo` starts automatically once earlier stages end. Use this as the default.
`in_review` does not end a stage: a delivered sub-issue waits there until
someone moves it to a done or closed status, and only then does the next stage
start.
Create the later stage in a parked status (or leave it unassigned in a status
without a workflow handoff when no parked status exists) when the parent must
review results before promoting it. Manual blockers combine with stage waits; a
manual edge that cycles through a stage is rejected.

The platform's sub-issue wakeup has two timings. People choose one per parent
or as the workspace default.

**After all are closed**, the default in workspaces created before the second
timing existed: it **wakes the parent assignee when a stage closes while the
next stage has parked or unassigned work to promote** — every sub-issue up to
that stage has reached a terminal status (`done`/`cancelled`) — and **once more
when every sub-issue, staged or not, is closed**. A completion that closes
nothing is silent. A sibling set with **no** stages wakes the parent once, when
the *last* sub-issue finishes. A parent in a parked status is not woken; it
catches up once it leaves that parked status. A member assignee gets an inbox
notification instead of a run.

**After all are delivered**, the default in new workspaces: it wakes the parent
assignee **once per round, when nobody is working on a sub-issue any more**.
`in_review` and closed count as delivered. `blocked`, a failed run and a run
that ended without a new status count as stopped without delivering; they do
not hold up the others. Queued and running runs, a member who has not reached
`in_review`, and an agent waiting for its own wakeup or its own sub-issues are
waited for; parked, unassigned and stage-blocked sub-issues are not. The facts
list the sub-issues with their outcome and mark the changed ones, which come
first. A long list is cut: `sub_issues_omitted` counts the rest, and
`multica issue children <parent-id>` shows them. To send one back, comment on
that sub-issue and mention its agent; the parent wakes again when it stops.
Accepting a sub-issue by closing it does not wake the parent again, but
closing a stage still does when the next one needs promoting: delivery never
starts a stage by itself.

```bash
# Stages start in order on their own; the parent reviews before Ship
multica issue create --title "Research A" --parent <id> --assignee <agent> --stage 1 --status todo
multica issue create --title "Research B" --parent <id> --assignee <agent> --stage 1 --status todo
multica issue create --title "Build"      --parent <id> --assignee <agent> --stage 2 --status todo
# If the workspace has a parked status (e.g. backlog when parked, or a custom parked status):
multica issue create --title "Ship"       --parent <id> --assignee <agent> --stage 3 --status <parked-status>
# Otherwise (no parked status): omit --assignee on a status with no workflow handoff, and assign on promotion:
multica issue create --title "Ship"       --parent <id> --stage 3 --status todo
```

Build starts once both Research sub-issues end. When Build ends, you (the parent
assignee) are woken by the sub-issue wakeup because Ship is parked; its
`[WAKEUP]` block lists every stage and names the next one. Inspect the layout,
then promote the next stage:

```bash
multica issue children <parent-id>                    # sub-issues grouped by stage
multica issue status <parked-child-id> todo           # promote a parked child once deps are met
multica issue assign <unassigned-child-id> --to <agent> # start an unassigned todo child (setting status todo again does not start it)
```

`issue children --output json` reports per-stage `done` counts, including custom
statuses in terminal categories. When reading issue JSON, `status` is the exact
key; `status_category` retains the seven-value API enum for installed clients:
`backlog` / `todo` mean unstarted, `in_progress` / `in_review` / `blocked` mean
started, `done` means successful terminal, and `cancelled` means cancelled
terminal (the internal closed category). These values encode lifecycle, not
built-in automation behavior. Check `status_category` for `done` / `cancelled`
(or use the stage counts), not just the concrete `status` key, to recognize
terminal children.

Read each sub-issue's description before promoting and only promote items whose
stated dependencies are met; if a description conflicts with the parent's
breakdown, leave it parked or unassigned and comment to confirm first.

## Incorrect to correct

Splitting one feature:

```text
# incorrect — sliced by layer; no piece can be verified alone
MUL-10 Backend: merge API          MUL-11 Frontend: merge button

# correct — one issue, one PR, reviewable commits
MUL-9: merge PRs from Multica      (api, then UI, then docs as separate commits)
```

Serial / phased sub-issues (don't start the whole chain at once):

```bash
# incorrect — all fire immediately, no ordering
multica issue create --title "Step 2" --parent <issue-id> --assignee <agent> --status todo
multica issue create --title "Step 3" --parent <issue-id> --assignee <agent> --status todo

# correct — stage them; each step starts when the previous one ends
multica issue create --title "Step 1" --parent <issue-id> --assignee <agent> --stage 1 --status todo
multica issue create --title "Step 2" --parent <issue-id> --assignee <agent> --stage 2 --status todo
multica issue create --title "Step 3" --parent <issue-id> --assignee <agent> --stage 3 --status todo
```
