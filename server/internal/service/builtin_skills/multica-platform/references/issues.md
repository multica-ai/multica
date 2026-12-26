# Issues

Product contracts the runtime brief does not fully encode.

- [PR linking](#pr-linking)
- [Reading a linked PR's real state](#reading-a-linked-prs-real-state)
- [Custom properties: typed workflow state](#custom-properties-typed-workflow-state)
- [Status changes have server side effects](#status-changes-have-server-side-effects)
- [Who else is running right now](#who-else-is-running-right-now)
- [Sub-issues and stages](#sub-issues-and-stages)
- [Charts and files in a comment](#charts-and-files-in-a-comment)
- [Incorrect to correct](#incorrect-to-correct)

To attach a local file to an existing issue description, use `multica issue update <id> --attachment <local-path>`. The CLI appends the file's Markdown reference to the end of the description; to replace an image, also remove the old reference with `multica issue edit-description <id> --old <old reference> --new ""`. Do not put local filesystem paths in the description.

## PR linking

A PR is linked to an issue when its **title** or **branch name** contains a
routable issue key (`PREFIX-NUMBER`, e.g. `MUL-123`), or when its title or body
puts the key **right after a closing keyword** (`Closes` / `Fixes` /
`Resolves`, optional `:` then whitespace). A key that appears in the body as a
bare mention links nothing. People can also link a PR by URL or remove one on
the issue page; a removed PR is not linked again by later webhooks.

```text
MUL-123: add the thing the issue asks for     # key in title  → links
agent/dana/mul-123-add-the-thing              # key in branch → links
Closes MUL-123   (body)                       # key after a keyword → links
Related to MUL-123   (body only)              # no link
```

While a PR is open, its automatic links follow the live title, branch, and
body: removing the key drops the link. After merge or close, existing links stay.

For one issue delivered through PRs opened one after another, pass
`--pr-auto-complete off` to `issue create` or `issue update <id>` before the
first merge. The override keeps only this issue's status; other issues still
follow the workspace's PR merge rule. Restore it with `--pr-auto-complete on`
before the final PR merges, or leave it off and move the issue to `in_review`
yourself. Turning it on takes effect at the next PR event. Inspect the setting
with `issue pull-requests <id>` (JSON: `auto_complete.issue_disabled`). If an
older server creates the issue but rejects the follow-up override, use the
reported issue ID with `issue update`; do not retry `issue create`.

### Default for code-changing issue work

When an issue run changes code in a checked-out GitHub repo, the default handoff
is to open or update a PR before posting the final Multica issue comment, unless
the user explicitly asked for a local-only change or no PR. This is a default, not
an unconditional command: if no code changed, say no PR is needed; if PR creation
is blocked by auth, failing tests, or missing remote state, report that blocker
instead of pretending the run is complete.

To make the PR show on the issue, put a routable issue key in the PR **title**
(preferred) or the **branch**. A key that appears only as a bare mention in the
body links nothing.

```text
MUL-123: fix login redirect        # key in title → links
Part of MUL-123                    # body mention only → no link at all
```

In the final issue comment, include the PR URL when a PR exists. If the task did
not produce a PR because no code changed or the user asked not to create one, say
that explicitly.

## Reading a linked PR's real state

When a step depends on PR state, query Multica's link table — do not infer it
from branch names, GitHub search, memory, or stale values left on the issue by
an earlier run.

```bash
multica issue pull-requests <issue-id> --output json
```

Returns `{"pull_requests": [...], ...}`. Each element of `pull_requests` exposes:

- `number`, `html_url`, `title`
- `link_source` — why the PR is on the issue: `title`, `branch`, `manual`, or
  `auto` (any other automatic link, such as a closing keyword in the body).
- `state` — the PR lifecycle as a **single enum**, one of `merged`, `closed`,
  `draft`, `open`. There is no separate `draft` or `merged` boolean in the
  response; the server folds them into `state` (merged wins, then closed, then
  draft, else open).
- `merged_at` — non-null once merged; a second confirmation of `state: merged`.
- `provider` — `github`, `forgejo`, `gitea`, or `gitlab`.
- `mergeable_state` — mirrors GitHub (`clean` / `dirty` surfaced; other values
  round-trip as unknown; retained for compatibility).
- GitHub API snapshot fields: `snapshot_available`, `mergeable`,
  `merge_state_status`, `checks_rollup`, `checks_total`, `checks_passed`,
  `checks_failed`, `checks_running`, `failed_check_names`,
  `snapshot_fetched_at`, and `snapshot_stale`. `snapshot_available == true`
  means the feature is enabled and the snapshot matches the PR's current head.
  Only then does `checks_rollup == null` mean "no checks"; false means the
  snapshot feature is disabled, has not fetched yet, or only has an old head.
- `checks_conclusion` — coarse CI compatibility status: `passed`, `failed`,
  `pending`, or `null`. GitHub derives it from the current API snapshot;
  Forgejo/Gitea/GitLab derive it from webhook commit statuses. Backed by the
  provider-appropriate check counts.

So "is it merged?" is `state == "merged"` (or `merged_at != null`); "is it still
a draft?" is `state == "draft"`; coarse CI status is `checks_conclusion`.

If the command returns no linked PRs after a PR was opened, check the syntax
first: the key must be in the PR title or branch, or right after a closing
keyword in the body — a bare body mention does not count. When the syntax is the
problem, editing the title re-runs the scan. Otherwise link the synced PR with
`multica issue pull-requests link <issue-id> <pr-url>`; that also restores a PR
someone removed (removed PRs stay off until relinked). `unlink <issue-id> <pr>`
(URL, number, or id) removes one and keeps it removed.

If the key is already written correctly and the list is still empty, stop editing
the PR blind: another no-op edit cannot fix an integration that never received the
event. Check the integration side instead — whether the app is installed on that
repository, whether the installation is bound to this workspace, whether
auto-linking is turned off for the workspace, and whether the event reached the
platform at all. A delivery that failed is not retried on its own, but it can be
redelivered once the receiving side is fixed. Report what you found in the result
comment rather than repeating the edit.

## Listing and ordering issues

`issue list` reads one page at a time, with a server maximum of 100 issues.
Advance `--offset` by the number of issues actually returned. If the server
cannot count matching issues, it returns `failed to count issues` as an error;
do not treat that failure as an empty or complete list. Older servers can
substitute the page length for a failed count, so that value alone is not proof
that all matching issues have been read.

`issue reorder` reads the issue's project-scoped status column before writing
its new position. When a legacy total is unavailable or no larger than its
page, it reads through an empty page. A failed request, malformed page, or
duplicate issue stops the operation before any position write. This protects
against truncated or repeated pages, but does not promise a snapshot across
concurrent edits. There is no CLI bulk-export or `--all` mode.

### Saved views

When a request names a saved view ("the Bugs view", a view link), read it
with `view issues` instead of rebuilding its filters from `issue list` flags:
the server applies every condition the view saves — "is not", the advanced
condition tree, relative due dates, project status — which `issue list`
cannot express.

```bash
multica view list --output json
multica view issues "Bugs" --output json --fields identifier,title,status
```

`<view>` is an ID, ID prefix, or exact name. Pages hold at most 100 issues;
while `has_more` is true, pass `next_cursor` to `--cursor`. Views and their
"me" conditions resolve against the runtime owner, so a member's private view
is only visible when that member owns the runtime.

When asked to set up or change a view, write it yourself instead of
describing the settings for the user to click through. A view written here is
the same view the app saves: it appears in the owner's sidebar and stays
editable in the app.

```bash
multica view create --name "Open bugs" --label Bug --status done,cancelled --negate status --view-mode list
multica view update "Open bugs" --priority urgent,high --visibility workspace
multica view duplicate "Open bugs" --name "Urgent bugs" --priority urgent
multica view delete "Urgent bugs"
```

- Filter flags take names (status, label, project, member, agent) and resolve
  them before writing; `--property` takes the `issue list --property` forms,
  `--negate <filter>` makes a filter "is not". Layout flags (`--view-mode`,
  `--grouping`, `--list-grouping`, `--sort`, ...) live in `view create --help`.
- `--scope` (`workspace` default, `my`, or a project via `--project <name>`)
  is fixed at creation. Views start private and owned by the runtime owner.
- `update` changes only what its flags name; a list flag replaces that
  filter and `--status ""` clears it. A view using the app's advanced
  condition tree refuses filter flags: pass `--clear-filters`, or
  `--definition-file` with JSON edited from `view get`.
- `--dry-run` prints the request unsaved. After saving, check the result with
  `view issues`. "Changed since it was read" saved nothing: re-run; a stale
  `view get` export is refused too, so export again and redo the edits. A
  permission refusal means the runtime owner neither owns the view nor is an
  admin: report it rather than duplicating the view to work around it.

## Custom properties: typed workflow state

Workspaces may define custom issue properties (Severity, Environment, QA
Status, Reviewer, ...). They are the place for durable, typed issue state:
values are validated against the definition (select options, date format,
http(s) URL, member reference, free-form text/URL lists), visible in the
issue sidebar, and addressed by name.

- Read what exists before writing: `multica property list` shows the catalog;
  `multica issue property list <issue-id>` shows values set on the issue.
- Set values by property name and option name — the CLI translates to ids:

```bash
multica issue property set <issue-id> --name Environment --value staging
multica issue property set <issue-id> --name Platforms --value "iOS,Android"
multica issue property set <issue-id> --name Reviewer --value Bohan
multica issue property unset <issue-id> --name Environment
```

- A validation error lists the legal options — fix the value and retry.
- `actor` / `multi_actor` properties (Reviewer, Escalation contact, ...) hold
  workspace members only. `--value` takes a member name, email, UUID, short id,
  or an explicit `member:<uuid>`; `multi_actor` takes a comma-separated list
  (duplicates dropped, order kept, max 20).
- `multi_text` / `multi_url` properties hold free-form lists: `--value` is a
  comma-separated list of strings / http(s) URLs (empty entries skipped,
  duplicates dropped, order kept, max 20). They take no options. An entry that
  itself contains a comma cannot survive that form — pass a JSON array instead:
  `--value '["Smith, John","https://en.wikipedia.org/wiki/Washington,_D.C."]'`.
  The array form is always safe; use it whenever any entry has a comma or the
  input starts with `[`, for example `--value '["[draft] spec"]'`. The same
  forms work during creation: `--property 'Aliases=["Smith, John","[draft] spec"]'`.
- Definitions may include an optional catalog icon for visual identification;
  it does not change the property's type or value validation.
- Agents cannot create or edit property definitions (owner/admin humans only).
  If a needed property does not exist, propose it in a comment instead.
- Where state belongs: workflow state a human should see and filter by goes in
  a property; the stage the issue is at goes in its status; everything else —
  what you did this run, what you found — goes in the result comment.
- `issue list` filters and sorts by property with the same name addressing:

```bash
multica issue list --property "Impact=High" --property "Impact=Medium" --output json
multica issue list --property "QA Status=__none__" --status in_review --output json
multica issue list --property "Effort>=3" --property "Due<2026-10-01" --output json
multica issue list --sort property:Impact --direction desc --output json
```

- `--property` takes one `Name=Value` per flag. Repeating the same property
  matches ANY of its members; different properties must ALL match. Values are
  option names or ids (select types), `true`/`false` (checkbox), a member
  name/email/id (actor types), or the value itself for text, url, number,
  and date (`YYYY-MM-DD`); for `multi_text` / `multi_url` the value matches
  any single element of the list exactly. The reserved value `__none__` matches
  issues where the property is unset (works for every type; it is not
  index-backed, so use it for targeted audits rather than as a default
  listing filter).
- Comparisons use the same flag: `>`, `>=`, `<`, `<=` on number; `>` (after)
  and `<` (before) on date; `~=` (contains, case-insensitive) on text and
  url. Quote the flag so the shell does not read `<` or `>` as redirection.
  `!=` is rejected (the server has no not-equal filter); `>=` and `<=` on a
  date are rejected with an error naming the strict form to use. Two
  comparisons on one property OR, so they do not form a range. Number and
  date comparisons are not index-backed.
- `--sort property:<name-or-id>` orders select properties by option order —
  an ordinal scale (Low < Medium < High) sorts by meaning — and number/date/
  text/url by value; issues without the property sort last either way.
  Archived properties and types without an order (multi_select, checkbox,
  actor kinds, list types) are rejected up front.
- `issue list` and `issue get` return `properties` as a map of definition id
  to stored value. Add `--resolve-properties` in JSON mode to get the rows
  `issue property list` prints instead (name, type, stored value, display
  names); the CLI makes at most one catalog request for the whole page, so
  no `property list` call is needed:

```bash
multica issue list --status in_progress --output json --resolve-properties
multica issue get <issue-id> --resolve-properties
```

  Read `display` for a single value and `display_values` for a multi-value
  property (multi_select, multi_actor, multi_text, multi_url); `value` keeps
  the stored ids / strings.

## Status changes have server side effects

A status change is not cosmetic — the server enqueues or skips agent work based
on it. These are the contracts, not advice.

The rules below name fixed built-in status keys, not category-wide behaviors.
Custom statuses carry lifecycle categories (`unstarted`, `started`, `done`, `closed`);
non-terminal custom statuses (and `backlog`) can toggle agent parking in **Settings → Issue Statuses**.
Custom statuses do not inherit In Review, Blocked, or In Progress automation; built-ins cannot be archived.

Archive a custom status only after moving every issue off it, including
completed/canceled issues. An occupied status returns HTTP 409 with code
`issue_status_in_use` and `issue_count`; it remains active. Use Settings >
View issues to inspect and move its issues, then retry. For terminal-status
replacement, preserve the lifecycle meaning (`done` to `done`, `closed` to
`closed`); do not reopen or cancel completed work just to retire a status.
Archival does not move issues automatically. Historical issues on previously
archived statuses remain readable via an explicit status filter.

- **Parked statuses** (`backlog` when auto-start is off, or any parked custom status)
  hold an agent or squad without starting a run (new workspaces default `backlog` to
  auto-start; existing ones keep it parked unless toggled). Moving out of a parked
  status into an active status enqueues the assignee once blockers/earlier stages end.
  Terminal statuses (`done`, `cancelled`, custom `done`/`closed`) never start runs.
- **`in_progress` / `in_review`** are agent-managed CLI mutations, not automatic
  side effects of a task starting or finishing. The runtime brief asks agents to
  write the state the issue is in whenever their work changes it — not from
  the trigger type or the run's lifecycle, and not gated on being the
  assignee. Writes happen whenever the state changes, mid-turn included: a
  turn that advances the issue's own ask sets `in_progress` as soon as that
  is known, so the board shows the work while it runs; a blocker is recorded
  when it is hit; and the turn must not exit with a stale value — delivered
  the issue's own ask → `in_review`; work continues beyond the turn
  (dispatched sub-issues, partial delivery) → `in_progress`; stuck →
  `blocked`. A turn that produces none of the issue's own deliverable —
  answering a question, consulting on work owned elsewhere — writes nothing
  at any point. The kind of activity never decides this: research, design,
  planning, and review all count as the work exactly when they are what the
  issue asks for (a review-the-PR issue is being worked the moment reviewing
  starts). Questions, discussion, or acknowledgements never move the status.
  Squad leaders: dispatching members is not delivery — a dispatch turn
  leaves the parent `in_progress`, and it moves to `in_review` only when a
  later re-trigger confirms the overall goal is met.
  An issue whose run carries a `[Project workflow]` block is the exception:
  that block is the whole status contract, and none of the moves above
  apply to it.
- **`in_review`** is an accepted issue status. Some workflows use it while a PR
  is open and awaiting review; moving to it is an explicit mutation.
- **`done`** on a child issue, or `in_review` where the parent wakes on delivery, can wake its parent's assignee (see Stages in `references/sub-issues.md`).
- **`cancelled`** is a terminal, user-driven decision to close the issue. Like
  `done` it enqueues no new agent work, but it does **not** stop tasks already in
  flight — a run in progress keeps going. To stop a running task, cancel the
  task itself.
  A cancelled issue may also be marked as a **duplicate** of another issue.
  When you cancel an issue because the work already exists elsewhere, mark it
  with `multica issue status <id> cancelled --duplicate-of <original>` rather
  than cancelling and explaining in a comment: only the mark links the two.
  The original must not itself be a duplicate, and an issue that others are
  marked as duplicates of cannot be marked; the command reports both refusals.
  (`GET /api/issues/<id>/duplicates` shows both sides; issue responses carry
  the original as `duplicate_of` with its id, identifier, title and status
  while the mark counts). Moving it to any
  status other than `cancelled` removes the mark, so reopen a duplicate only
  when it is really separate work. Marking logs `duplicate_marked` on the
  duplicate and `duplicate_added` on the original; removing the mark logs
  `duplicate_unmarked` / `duplicate_removed` (`multica issue timeline --action`).
- **Failed issue-triggered tasks** may roll an issue from `in_progress` back to
  `todo` when no active task / retry remains — that is the main server-owned
  status write on the agent-run path.
- **Project workflows** can limit which statuses an issue takes and turn a
  status change into a handoff to another agent. When the per-turn prompt
  carries a `[Project workflow]` block, read `references/projects.md`.

## Who else is running right now

The issue sidebar's **Include sub-issues** checkbox uses
`GET /api/issues/{id}/task-runs?scope=subtree` to show the current issue and
every descendant at any depth. This is full, uncapped execution history with
per-run usage and owning issue labels, never ancestors or siblings. It drives
the sidebar totals, status indicators, spend chart, and complete Runs timeline.
The Runs dialog inherits the sidebar scope when opened and provides its own
checkbox beside the issue title. Changing it updates only the dialog; reopening
the dialog inherits the sidebar selection again.
The default endpoint still returns only the current issue. The subtree scope
is separate from the active-only family coordination read below.

Nothing about concurrent runs is pushed into your prompt: the answer changes
while a turn is running, and most turns never need it. Ask the server on the
turns that do — before opening a PR against code a sibling issue also touches:

```bash
multica issue runs <issue-id> --active --output json     # in-flight runs on this issue
multica issue runs <issue-id> --siblings --output json   # ...and across the sub-issue family
```

`--active` drops the execution history and returns only `queued` / `dispatched`
/ `running` / `waiting_local_directory` runs. `--siblings` widens the same read
to the issue's family — its parent (or itself, when it has no parent) plus every
child of that parent — and labels each row with the issue it belongs to, which
is how you find another agent already working on a sibling sub-issue before you
open a second PR against the same code.

The family read returns a compact row — task, issue, agent, status, started —
not the full execution-log record. If you need a run's detail, follow the task
id with `multica issue run-messages`.

Rows come back running-first, newest-first within a status, and the family read
is capped at 20. When the cap truncates the answer the CLI prints a warning on
stderr — read it. Without that warning a short list means "nobody else is
there"; with it, the list proves nothing about the runs it did not return.

Both are advisory reads. Nothing here reserves an issue or serialises anything:
a run you see may finish a second later, and one you don't see may start a
second later. Coordinate through the issue's comments — the reads tell you whom
to coordinate with.

## Sub-issues and stages

Whether to split an issue at all, `todo` vs `backlog` children, ordering them
with stages, and the parent wakeups stages drive live in
`references/sub-issues.md`. Read it before creating a sub-issue. Making one
issue wait for another (`--blocked-by`) lives in `references/dependencies.md`.

## Charts and files in a comment

Where content goes decides how it shows:

- **In the body, rendered in place** — a fenced ` ```html ` or ` ```mermaid `
  block in the comment content. It renders inside the comment with a title
  bar (Preview / Source, fullscreen, copy) and takes its content's height;
  anything taller than 480px collapses behind "Show all". Name it with
  `title="..."` on the fence line. HTML runs in a scripts-only sandbox (no
  cookies, storage or parent access; CDN `<script src>` works).
- **An attached file** — `--attachment <path>`. Every non-image file shows as
  a file card that opens in the viewer, **HTML included**: an uploaded
  `report.html` is a deliverable to open, not an inline chart. Use it for
  something the reader keeps or downloads.
- **An attached image at a specific spot** — reference the attached path in
  the body, e.g. `![Option A](./a.png)` with `--attachment ./a.png` in the same
  call. The CLI rewrites that link to the uploaded file before posting, so the
  image shows right there instead of at the end. Code spans and blocks are left
  alone.

For HTML that follows light / dark mode, style it with `var(--background)`,
`var(--foreground)`, `var(--muted)`, `var(--muted-foreground)`, `var(--border)`,
`var(--primary)`, `var(--chart-1)` … `var(--chart-5)`, `var(--font-sans)`. Any
of them opts the block into the app's color scheme, so set the page background
(`body { background: var(--background); color: var(--foreground) }`). Never put
token text on a fixed light fill: it is near-white in dark mode, so a pastel
`background:#fde2e4` needs a fixed dark `color`. HTML that uses no token keeps
its own look. Size to the content: `100vh` has no fixed viewport to fill here.

````markdown
```html title="p95 latency, last 7 days"
<canvas id="c"></canvas>
<script src="https://cdn.jsdelivr.net/npm/chart.js"></script>
<script>/* draw with getComputedStyle(document.documentElement)
  .getPropertyValue("--chart-1") so it follows the theme */</script>
```
````

## Incorrect to correct

PR title (link the issue):

```text
Fix login redirect                  # incorrect — no issue key, won't link
Body-only "Part of MUL-123"         # incorrect — passing mention, won't link
MUL-123: fix login redirect        # correct — links the PR
```

## Issue wakeups

Use `multica issue wakeup` to arrange a future ordinary run, then finish the
current run. A wakeup persists on the issue; it is not a sleeping process.

- `wakeup events` lists supported business facts. These work with plugins disabled.
- `wakeup create <issue> --agent-id <target> --kind event --event task.completed,task.failed,task.cancelled --task-id <run> --instruction-file ./instruction.md` wakes once. Omit `--agent-id` only when acting as the authenticated agent. A specific run must belong to this issue; if already terminal, registration captures its matching state immediately.
- For a continuing subscription use `--mode continuous`. For task events, use `--filter-agent-id` to match that agent's future runs; this does not replay historical runs. For comment/issue/reaction/attachment changes, use `--filter-actor-type member|agent --filter-actor-id <user-or-agent-id>` to match the actual author/editor. Mutation-only `--filter-agent-id` remains a legacy alias for actor=agent; do not combine it with actor flags.
- A condition lets the platform check a stored fact itself and wake the target only when it holds. Pass exactly one `--until-*` flag and no `--event`, `--task-id` or actor/agent filter; the rule stays `kind=event`. The platform checks about every 30 seconds, so a condition that already holds fires on the next check, except `--until-pr checks`, which ignores results that finished before registration. A condition wakes once by default. With `--mode continuous` it fires again only after the predicate turns false or the facts behind it change (a new check result or PR head, another linked PR merging, a resolved conflict coming back, the number of sub-issues changing).

```bash
multica issue wakeup create <issue> --until-status in_review --instruction-file ./instruction.md
multica issue wakeup create <issue> --until-pr checks --expires-in 2h --on-timeout wake --instruction-file ./instruction.md
multica issue wakeup create <issue> --until-pr merged --instruction-file ./instruction.md
multica issue wakeup create <issue> --until-pr conflicts --mode continuous --instruction-file ./instruction.md
multica issue wakeup create <issue> --until-children-done --instruction-file ./instruction.md
multica issue wakeup create <issue> --until-children-done --stage 2 --instruction-file ./instruction.md
multica issue wakeup create <issue> --until-issue <other-issue-id> --until-issue-state done --instruction-file ./instruction.md
multica issue wakeup create <issue> --until-issue <delegated-issue-id> --until-issue-state settled --instruction-file ./instruction.md
multica issue wakeup create <issue> --until-run <run-id> --instruction-file ./instruction.md
```

- `--until-status KEY` — this issue's status is that key (built-in or one of the workspace's statuses).
- `--until-pr checks` — a linked pull request's checks finished, passing or failing, on its current head. `--until-pr merged` — a linked pull request merged. `--until-pr conflicts` — an open linked GitHub pull request has merge conflicts on its current head, for example after another PR merged into its base; with `--mode continuous` it fires again each time a resolved conflict comes back or a new head is still conflicting. With several linked pull requests, any one satisfies it. These conditions inspect only PRs linked directly to this issue; they do not inherit a parent issue's PRs. Checks and conflicts also require server-side GitHub snapshots; conflicts are not detected on Forgejo, Gitea or GitLab pull requests. A missing link or snapshot is recorded in the rule's `last_error` and retried automatically rather than rejecting the rule.
- `--until-children-done` — every sub-issue, staged or not, is closed (`done` or `cancelled`). With `--stage N` it waits only for staged sub-issues up to stage N, and stage N must have at least one. A parent with no sub-issues never fires. The parent's assignee already gets the sub-issue wakeup described under Stages in `references/sub-issues.md`; do not add this condition for the same wake.
- `--until-issue ISSUE` — another issue in this workspace (identifier or UUID) reaches `--until-issue-state`: `done` (default), `ended` (done or cancelled), `in_review`, `blocked`, or `settled` (in review, blocked, done or cancelled, whichever comes first). Use `settled` when you hand work to another assignee and want it back however they finish: it fires on a review request, a blocker or a close, so you do not guess the outcome. This is how a run on this issue gets woken when another issue reaches a state; `--event` rules only see events on the issue they are registered on. To hold this issue's assignee until another issue ends, use `--blocked-by` (`references/dependencies.md`) instead; do not register both for the same wait. Register it on the issue whose run should wake: a squad leader waiting on a sub-issue registers it on the squad's issue, so the run keeps the squad context.
- `--until-run RUN_ID` — one agent run in this workspace, on any issue, completes, fails or is cancelled. Unlike `--event task.completed --task-id`, the run does not have to belong to this issue. The woken run sees the run's outcome, not the issue it ran on.
- The same form also accepts `--until-assignee member|agent|squad:ID`, `--until-label LABEL_ID`, and `--until-property PROPERTY_ID=VALUE` (VALUE may be JSON). `multica issue wakeup create --help` lists them.
- `wakeup create <issue> --kind at --after 10m --instruction-file ./instruction.md` schedules one run. Alternatively use `--at <RFC3339>`.
- `wakeup create <issue> --kind every --every 1h --instruction-file ./instruction.md` schedules a repeating check. Or use `--kind cron --cron '0 * * * *' --timezone Asia/Shanghai`.
- `--max-fires N` (1–1000) caps how many runs a repeating rule starts: every, cron, or `--mode continuous`. A once rule rejects it. Continuous event rules, conditions included, default to 20. The run that reaches the cap is still created, then the rule pauses with `paused_reason=max_fires`. Turning the rule back on clears the pause and restarts the count.
- `wakeup checkin <issue> <wakeup-id> --note "..."` ends a scheduled check (every or cron) or a user-created continuous raw-event wakeup that found nothing worth a reply. Only the running run that rule started may call it, and that run's `[WAKEUP]` block gives the exact command. Once rules, `--until-*` conditions, system rules, `--on-timeout wake` runs, and runs joined by another wakeup must still post a comment. The note (1–500 characters) is kept on the run and shows in the rule's run history and the issue timeline. The run then ends without a comment. When something needs attention, requires a reply, or the rule's work is done, post a comment instead.
- `wakeup list <issue>` / `wakeup get <issue> <id>` show the saved configuration, next time and latest run. `wakeup runs <issue> <id>` lists the rule's latest ten runs with their triggers, check-in notes and whether each commented. Only promise that a reminder is arranged after creation succeeds.
- `wakeup trigger <issue> <id>` queues one run now, as if the rule fired. It is refused on a closed issue, or while the rule is turned off or paused for a loop or burst. `wakeup delete <issue> <id>` removes the rule and its pending inputs and withdraws its runs that have not started.
- `wakeup update <issue> <id>` uses the same flags as create and replaces the whole configuration, explicitly re-enabling it. Supply all intended fields. Old unclaimed work is withdrawn.
- `wakeup disable <issue> <id>` stops future triggers and withdraws unclaimed work. Users can also turn it off in the issue sidebar. Closing/cancelling/completing the issue disables its wakeups; reopening does not restore them.
- `--parent <comment-id>` keeps result delivery in the original thread.
- Give waits an end: `--expires-in 72h` (restarts if the rule is re-enabled) or `--expires-at <RFC3339>`. With `--on-timeout wake`, an event rule runs the target once with a `wakeup.timeout` fact when the deadline passes first; the default `end` stops quietly. Recurring checks should carry an end date.
- Members create the same rules from the issue sidebar. The parent's stage wake (see Stages in `references/sub-issues.md`) appears there as a system rule; a member may choose when it wakes, turn it off for one issue or set its instruction, which your `[WAKEUP]` block then carries.

Read current state with issue get, comment list, and run inspection before
judging business completion. Wait for a linked pull request with `--until-pr`
(`checks`, `merged` or `conflicts`) rather than polling it from a timer. There is no separate
CI event; when the woken run needs check details or logs, use the existing
GitHub tools. A failed run does not imply its business goal is complete.
Automatic retry chains are not followed by event filters; subscribe to a new run
if needed. Once the goal is met, disable any continuous configuration. Every
wakeup runs under ordinary execution and comment delivery rules; the one
exception is a wakeup run whose `[WAKEUP]` block offers `wakeup checkin`.

Self-trigger protection excludes the registering run and runs started by the
same rule when their source identity is available. Your own comments and issue
changes never wake you, and a condition your own unfinished run satisfies does
not wake you when you or the platform set the rule up. A wakeup that fires
while a run of yours for the same person is waiting to start on the issue
joins that run instead of starting another: its instruction and facts appear
in that run's `[WAKEUP — joined this run]` block, so handle them there.

Event rules, conditions included, also have runaway protection. A rule pauses
with `paused_reason=loop` when its trigger chain passes through it a third time
without a person in between, and with `rate` when it has already started 12 runs
in the past hour. A paused rule stays off until someone turns it back on. Still
avoid mutually triggering continuous comment subscriptions; when waiting for a
person's reply, filter that member explicitly.
