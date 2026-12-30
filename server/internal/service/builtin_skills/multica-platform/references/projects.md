# Projects and resources

A project groups work and carries durable resources. A resource is not just
display metadata; it is context later injected into task briefs and
`.multica/project/resources.json`.

- [Core model](#core-model)
- [CLI](#cli)
- [local_directory execution modes](#local_directory-execution-modes)
- [Archived projects](#archived-projects)
- [Referring to a project in a comment](#referring-to-a-project-in-a-comment)
- [When to add a resource](#when-to-add-a-resource)
- [Debugging wrong context](#debugging-wrong-context)
- [Side effects](#side-effects)
- [Project workflows](#project-workflows)
- [Reading and changing workflows](#reading-and-changing-workflows)

## Core model

Projects are durable context containers. Resources attached to a project can
affect future agent tasks.

For inspection commands, see **CLI** below.

Project progress counts issues: `scope` leaves out cancelled issues, `completed`
is the done category, and `started` issues are tracked separately without adding
to `percent`. Read it from `progress` on the project, or from
`multica project progress` for the weekly history, forecast and the
per-assignee or per-label breakdown. `multica project activity` lists what
changed on the project's issues, newest first.

Project resources are mutated through project resource commands/endpoints. Issue
comments do not create durable project resources.

A project's `description` is also durable context: when an issue (or a
quick-create task) is bound to a project, the project description is injected
into the agent's brief under `## Project Context` and written to
`.multica/project/resources.json` as `project_description`. Use it for
project-wide rules/context that should apply to every task in the project.
Point at docs, issues and projects with mention links
(`[Doc Title](mention://doc/<doc-id>)`, `[MUL-123](mention://issue/<uuid>)`),
not bare IDs: the project page renders them as links, and agents read the same
ID out of the link.

Common resource types:

- `github_repo` — durable GitHub repo context, with `resource_ref.url`, optional
  checkout `ref`, and optional prompt-only `default_branch_hint`;
- `local_directory` — daemon-local path context, with `resource_ref.local_path`,
  `daemon_id`, optional label, and optional `execution_mode` (`in_place`, the
  default, or `worktree`).

## CLI

```bash
multica project list --output json
multica project get <project-id> --output json
multica project overview <project-id>                 # project + progress + resources + working agents + recent activity
multica project progress <project-id> --output json   # scope/completed/started, weekly history, forecast, by assignee and label
multica project progress <project-id> --by label      # per-label breakdown table
multica project activity <project-id> --output json   # issue changes in the project, newest first; page with --before <next_cursor>
multica project create --title "<title>" --repo <github-url> --output json
multica project create --title "<title>" --lead-agent <agent> --output json
multica project create --title "<title>" --lead-agent <agent> --kickoff --checkin-every 1h --output json
multica project create --title "<title>" --start-date 2026-03-01 --due-date 2026-03-31 --output json
multica project update <project-id> --title "<title>" --output json
multica project update <project-id> --lead-agent <agent> --output json
multica project update <project-id> --clear-lead-agent --output json
multica project update <project-id> --due-date 2026-04-15 --output json
multica project update <project-id> --start-date "" --output json   # clear the start date
multica project checkin get <project-id>                            # human-only: check-in status & next run
multica project checkin run <project-id>                            # human-only: trigger a manual check-in now
multica project checkin set <project-id> --enabled --every 1h --quiet-hours 23:00-08:00 --timezone Asia/Shanghai
multica project checkin set <project-id> --no-quiet-hours
multica project checkin set <project-id> --disabled
multica project checkin silent <project-id> --note "<brief reason>" # during [PROJECT CHECK-IN] turns (alias: checkin-silent)
multica project list --lead-agent <agent|none> --output json
multica project status <project-id> in_progress --output json
multica project list --archived --output json
multica project archive <project-id> --output json
multica project restore <project-id> --output json
multica project resource list <project-id> --output json
multica project resource add <project-id> --type github_repo --url <github-url> --output json
multica project resource add <project-id> --type github_repo --url <github-url> --ref <branch-or-sha> --output json
multica project resource add <project-id> --type local_directory --local-path <abs-path> --daemon-id <daemon-id> --output json
multica project resource add <project-id> --type local_directory --local-path <abs-path> --daemon-id <daemon-id> --execution-mode worktree --output json
multica project resource update <project-id> <resource-id> --execution-mode in_place --output json
multica project resource update <project-id> <resource-id> --url <new-github-url> --output json
multica project resource update <project-id> <resource-id> --ref <branch-or-sha> --output json
multica project resource remove <project-id> <resource-id> --output json
```

For `github_repo`, non-JSON `--ref` sets `resource_ref.ref`, the default
checkout branch/tag/SHA for future tasks in that project. JSON `--ref '<json>'`
remains the escape hatch for full payloads or resource types not covered by
shortcuts. `project resource update` merges shortcut edits with the existing
`resource_ref`, so a partial edit does not clobber required fields.

`--start-date` / `--due-date` are optional calendar days (`YYYY-MM-DD`, like
issue dates). On `project update`, pass an empty string (`--start-date ""`) to
clear a date; an unset flag leaves it untouched.

`--lead-agent` is distinct from legacy `--lead` (project lead metadata):
`--lead-agent` binds a Lead Agent and its private project chat (requires the
workspace's `new_project` or `multica_v1` workbench feature flag). Every member
has their own Lead Agent, chat and check-in in a project; these flags and
`project checkin` touch only those of the member the CLI runs as. Opening
kickoff turns are off by default in the CLI; `--kickoff` triggers one only for
the project's first such chat, on creation or later, and does nothing for a
member who joins after that. Unbinding requires `--clear-lead-agent`, which
archives that member's chat, cancels its queued tasks, and disables their
check-in. Proactive check-in presets are `30m`, `1h`, `4h`, and `1d`;
`project checkin get` and `project checkin run` require a human credential.

## local_directory execution modes

`--execution-mode` decides how tasks share a `local_directory`.

`in_place` (default) runs the agent in the user's directory, one task at a time;
a second task waits in `waiting_local_directory`.

`worktree` gives each task its own git worktree of that repo, so tasks run
concurrently and each delivers its work as a branch in the user's repo instead
of editing the working copy. Every task of one conversation shares that branch —
`agent/<agent>/<issue>` for an issue, `agent/<agent>/chat-<session>` for a chat
— and each turn's worktree starts from the previous turn's work rather than from
`HEAD`; a task with no conversation behind it gets `agent/<agent>/<task>`.

Continuation is decided by an ownership record
(`refs/multica/local-state/<branch>`, which holds the owning conversation, the
snapshot of the user's directory the branch already carries, and the branch tip
it was recorded at), never by the branch name. A same-named branch the user
created — or one that no longer contains the recorded commit, i.e. deleted and
recreated or force-moved — is left alone and the task falls back to
`agent/<agent>/<issue>-<id>`.

A turn replays only what the user changed since that snapshot; when those edits
conflict with the branch's own work the worktree is handed to the agent
mid-merge and the run delivers nothing until the agent resolves it.

`worktree` requires the path to be a git repository with at least one commit;
tasks fail with an explicit error otherwise. The gate is the `local-worktree-v1`
capability the daemon advertises — not its version string — and it is checked
twice: at save time, and again against the daemon that claims each task, so a
machine whose runtime cannot do worktrees gets its tasks cancelled rather than
run in place. Saving `worktree` is refused (HTTP 422, code
`daemon_version_unsupported`) while the daemon on that machine does not
advertise the capability — the fix is updating the Multica app there, then
retrying. Pass an empty value to clear it back to the default.

## Archived projects

Archiving is separate from status: a `completed` or `cancelled` project can be
archived or not, and restoring it keeps its status. An archived project has a
non-null `archived_at` (plus `archived_by_type` / `archived_by_id`).

- `project list` hides archived projects; `--archived` lists only them.
  `project get`, `project restore` and `issue list --project` still reach
  them. An ID prefix resolves to a live project first and to an archived one
  only when nothing live matches; `--project` on `issue create` and
  `autopilot create` refuses an archived-only match and prints the restore
  command. Updates resolve it normally and leave the decision to the server.
- It accepts no new issues. Creating an issue with `--project` set to it, or
  moving an issue into it, fails with HTTP 409 code `project_archived`. Issues
  already in it stay readable and editable, and sub-issues of those issues
  inherit the project as before.
- Archiving pauses every active autopilot that files issues into the project
  (`pause_reason: project_archived`; `project archive` lists them). Restoring
  does not resume them, and an autopilot cannot be resumed or pointed at the
  project while it stays archived.
- When your task's project is archived, the brief says so. Finish the work at
  hand; restore the project only when the user asks.

Archive and restore need the same permission as editing the project.

## Referring to a project in a comment

A project has no `MUL-123`-style identifier, so writing its title as prose
produces dead text — there is nothing for the reader's client to autolink. Use
the mention-link form instead, with the project UUID from
`multica project list --output json`:

    [Roadmap](mention://project/<project-id>)

Every client makes it navigable, with different presentation: web and desktop
render a chip carrying the project's icon and current title, while mobile
renders an ordinary link that opens the project on tap. Unlike `@agent` /
`@squad`, it is a pure link: the mention parser does not recognize `project` at
all, so it enqueues nothing and notifies nobody — the same no-side-effect
contract as an `issue` mention.

Prefer this form over pasting the project's URL. Web and desktop do unfurl a
bare in-app project URL into that same chip, but mobile does not — there a
pasted URL is handed to the system browser and takes the reader out of the app.

## When to add a resource

Add/update a project resource when the user asks for durable project context:
"把这个 GitHub repo 绑到项目上", "以后都用这个 repo", "agent 总是拿不到这个项目的
仓库", or "这个项目要在我的本地目录里跑".

Project resources are durable and affect future tasks. `multica repo checkout`
is task-local checkout state.

## Debugging wrong context

1. `multica project get <project-id> --output json`.
2. `multica project resource list <project-id> --output json`.
3. Check `github_repo.resource_ref.url`, optional `ref`, `default_branch_hint`,
   and `local_directory.resource_ref.daemon_id`.
4. Updating resources is a durable mutation. After an update, listing the
   resource is the verification path.
5. If resources match the expected task context, inspect runtime/repo checkout
   path next.

## Side effects

Project create/update/delete/status/archive/restore and project resource
add/update/remove mutate durable workspace state and affect future tasks. Ask before changing
`local_directory` unless the user explicitly requested that exact local path.

## Project workflows

A project can use a workflow: its ordered status columns, where a column may
hand the issue off to a handler — a fixed agent, squad or member, the project
lead, or the issue's creator. When the issue's project uses one, the per-turn
prompt carries a `[Project workflow]` block. Its statuses are the whole
status contract for this issue: the built-in moves in the issues
reference (`in_progress` on start, `in_review` on delivery) do not apply.

- **The step's scope is its instructions.** A step that hands off carries the
  instructions its owner wrote; that is the work for this run. A step
  without them asks for nothing beyond the issue itself. Do not infer a stage
  from a column's name — `todo` is not "research" and `in_progress` is not
  "build" unless the instructions say so.

- **Only the workflow's keys.** A named workflow accepts only its own
  statuses; any other status write fails with `status_not_in_workflow`, and
  the error lists the allowed keys. The workspace Default workflow accepts
  every status, so issues on statuses it no longer lists keep working.
- **Changing the status is the handoff.** Entering a column that hands off
  reassigns the issue to that column's handler and starts their run; a member
  handler is assigned and runs nothing. Nothing advances the status when a run
  ends: finishing a step means moving the issue to the next status yourself.
  The block is a status map — each status's category, meaning, handler and
  where its author routes finished work ("Routes") — and you set the
  status that matches where the issue stands; an older runtime gets the
  commands to run instead. A column can also name a "needs changes" status
  that sends the issue back.
- **Entering a step you handle starts your run.** Even when your own run makes
  the move, a run for the new step queues behind the current one, and the
  write skips your own event wakeups so one change starts one run. Do not add
  a wakeup to catch it.
- **A step without a handler starts nothing.** Entering it keeps the
  assignee and queues no run. If you move the issue into such a step and its
  work is still yours, keep working in this run; ending the run there leaves
  the issue waiting for someone to pick it up.
- **A run works one step.** A run is bound to the status the issue was at when
  it was queued, and moves along with your own status changes. If someone else
  moves the issue while you work, your status changes are refused with
  `workflow_step_moved`, naming who moved it. Do not retry; comment if
  something still needs attention.
- **The assignee owns the step.** Only the issue's assignee gets the step's
  instructions and is told to move it. Any other agent on the issue — mentioned in a
  comment, say — sees the statuses and leaves them to the assignee unless
  explicitly asked to change them.
- **No `blocked` column.** When the workflow has none, comment why you cannot
  proceed, then use the "needs changes" status if the step has one, or leave
  the status as it is.

## Reading and changing workflows

Use these only when the task is about the workflow itself: who handles a
status, a step's instructions, or which workflow a project uses. Working an
issue inside a workflow needs none of them.

- Read first: `multica workflow list`, `multica workflow get <workflow>`
  (an ID, ID prefix, exact name, or `default`), and
  `multica project workflow get <project-id>`, which returns the effective
  workflow with `uses_default: true` when the project has none set.
- One step: `multica workflow handoff set <workflow> <status-key>` with
  `--handler` (`none`, `project_lead`, `creator`, or a member/agent/squad),
  `--instructions` / `--instructions-file`, `--next`, `--back`, or
  `--route-by-instructions`. Flags you do not pass keep their current value,
  except for routing. `--route-by-instructions` lets the handler pick the
  next status from the instructions, which reference a status as
  `{{status:<key>}}`. Only agent and squad handlers support it; a step saved
  with any other handler loses it. Turning it on clears next and back;
  passing `--next` or `--back` without it switches the step back to fixed
  routes. The change applies to every project on that workflow;
  `--copy-for-project <project-id>` saves it on a copy only that project uses.
- Whole workflow: `multica workflow create|update --steps-file <json>`
  replaces all steps; `multica workflow delete` is refused for Default and for
  a workflow a project still uses.
- Status catalog: a step's `new_status` may carry `icon` (`dotted`, `circle`,
  `half`, `three_quarters`, `check`, `slash`, `cross`; empty keeps the category
  default), so a definition applied in a fresh workspace renders the glyph its
  author declared. The field applies only when the status is created — a
  status that already exists by name is reused unchanged. Repair an existing
  catalog row, including on a workspace that synced before the field was
  declared, with `multica issue-status update <key-or-name> --icon <value>`
  (`--icon ""` resets it), and read the catalog with `multica issue-status
  list`. These commands edit the workspace catalog, not a workflow, and need
  workspace owner/admin.
- Switching: `multica project workflow set <project-id> <workflow|default>`.
  Run it with `--dry-run` first. Issues on statuses the target lacks need
  `--map old=new`; a missing mapping fails with
  `workflow_status_mapping_required` and the plan. Pick each target from the
  plan or ask; never guess. The move neither reassigns issues nor starts runs.
- Permissions are the server's: editing or deleting a workflow needs its owner
  or a workspace admin, switching a project needs an admin or the project
  lead. A 403 is the answer, not something to work around.

All of these except the reads change what every later issue in those projects
does. Ask before running one the user did not request.
