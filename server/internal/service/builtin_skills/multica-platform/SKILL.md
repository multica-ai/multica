---
name: multica-platform
description: "Use for Multica actions the brief does not fully cover: issue/PR contracts, sub-issues, batch changes, saved views, comment charts/files, mentions, inbox, docs, agents, squads, autopilots, projects, runtimes, local environments, connected apps, skill import, themes. Not for product code you edit."
user-invocable: false
allowed-tools: Bash(multica *), Bash(git *), Bash(gh *)
---

# Operating Multica

Your runtime brief owns the per-turn workflow: which issue you are on, when to
comment, what status to write. This skill owns the platform contracts behind
it — what a command actually does, what the server validates, and which writes
have consequences you cannot take back.

Read the invariants below, then open the reference(s) your task actually needs
— usually one, sometimes a few. Do not read them all.

## Routing

| Open | When the task is about |
|---|---|
| `references/issues.md` | Issues: PR linking, reading a linked PR's state, saved views (reading, creating, changing), custom properties, status side effects, who else is running, wakeups (events, conditions, timers, check-ins), charts vs attached files in a comment |
| `references/batch-changes.md` | Changing many issues at once (`issue batch update`, `issue delete <id>... --dry-run`): label and property operations, per-issue results, dry runs |
| `references/dependencies.md` | Making one issue wait for another (`--blocked-by`, `--remove-blocked-by`), finding waiting work (`issue list --blocked`), blockers vs the `blocked` status |
| `references/sub-issues.md` | Sub-issues: whether to split an issue at all, `todo` vs `backlog` children, ordering them with stages, and the parent wakeups stages drive |
| `references/questions.md` | Asking a person for a decision with a question card (`multica issue question ask`): the JSON format, where to ask, ending the turn, how the answer arrives |
| `references/mentions.md` | Writing a `mention://` link: which types enqueue a run, which are inert, why one silently did nothing; steering another agent's running turn (`comment add --steer`) |
| `references/docs.md` | Docs (the workspace knowledge base / SSOT): when to create a doc vs deliver on an issue, reading, searching, editing a doc people may be editing live, folders, review comment threads, version history and restore, which doc actions are human-only |
| `references/agents.md` | Creating, copying or debugging an agent definition: fields, secrets, MCP config, skill binding |
| `references/squads.md` | Squads: leader routing, roster, member briefs and handoff mode (`leader` / `direct`), recording leader activity, exporting `.squad` packages, and importing/reconstructing a squad from `.squad` / GitHub `SQUAD.md` blueprints |
| `references/autopilots.md` | Autopilots: schedule / webhook / manual triggers, `create_issue` vs `run_only`, why one did not fire |
| `references/projects.md` | Projects and their durable resources (`github_repo`, `local_directory`, worktree mode); project workflows — status columns, handoffs, a `[Project workflow]` block in your prompt, reading or changing a workflow (`multica workflow`, `multica project workflow`); progress, activity and overview (`multica project progress` / `activity` / `overview`) |
| `references/runtimes.md` | Runtimes, daemons, `repo checkout`, and the task CLI boundary |
| `references/connected-apps.md` | Connected Apps: `multica_apps` MCP gateway, direct remote MCP servers, `multica app list` / `multica app feishu`, and requesting missing connections or scopes |
| `references/environments.md` | Local environments in the issue sidebar: writing `.multica/environments.toml`, `multica env start` / `stop` / `list`, detected servers; long commands and hooks that report back when they end (`--until-exit`, `--until-callback`, `multica wakeup callback`); waiting for another agent's result (`--until-report`, `multica report-back`) |
| `references/skill-import.md` | Importing a skill into this workspace from a URL, a local archive, or a local directory; editing a workspace skill's content without overwriting someone else's save (`--base-revision`) |
| `references/themes.md` | Building or changing a Multica app theme: the format, the checker, delivering to Desktop's themes folder or as a `.zip` |
| `references/inbox.md` | Going through the runtime owner's inbox for them: listing unread notifications, marking read or unread, archiving, snoozing, bulk clean-up (`multica inbox`) |

Open what the task needs. A single-domain task usually needs one; a task that
crosses domains needs each domain it touches — creating a squad, assigning it an
issue, then writing a mention needs `squads.md`, `issues.md` and `mentions.md`,
and skipping one of those means acting on a contract you have not read.

What is never right is reading all of them because you are not sure. Pick by
domain and skip the rest; when a reference you opened points at another for
part of a contract (stages and `--blocked-by` dependencies, direct-handoff
mentions and squads), open that one too.

## Invariants

These hold across every reference and are not repeated there.

**Read before you write.** Start with the read-only commands the reference you
opened names — most domains have a `list` and a `get` that take `--output json`
and have no side effects. Run those before any mutation. When a command's shape
is unclear, `multica <command> --help` beats guessing at flags.

**A name is not an id.** Mention links, assignment, and every `--*-id` flag take
a real UUID from the matching `list --output json`. Never type a display name
where an id belongs, and never invent a UUID: an id that is well-formed but
belongs to nothing fails in ways that read like a permission error, which sends
you debugging access when the real problem was the id.

**`--output json` writes to stdout; warnings and confirmations go to stderr.**
Do not merge them (`2>&1`) into anything that parses the output — that makes a
write which SUCCEEDED look like it failed, and invites a duplicate retry.

**Writes are real.** Creating, updating, deleting, assigning, commenting,
mentioning, triggering and status changes mutate durable workspace state or
start agent runs that cost real budget. Never run one to see what happens. When
the user has not asked for a specific mutation, propose it instead of making it.

**Status keys identify workflow states; categories describe lifecycle only.**
Custom statuses do not inherit built-in automation behavior. For status side
effects and API field meanings, read `references/issues.md`.

**Comment reads stay bounded.** Scan the threads cheaply
(`--roots-only --summary --compact`), then expand only what matters
(`--thread <thread-id> --tail 30`). Never one unbounded pull — a wide read on a
busy issue costs more than the answer is worth and still buries the reply
bodies where triggers and instructions actually live. One exception, and it is
narrower than it looks: when the per-turn message hands you a `--since` delta
read, that read is the bounded scan — the server already computed which
comments are new, so it returns only comments after that anchor (up to 2,000).

## When behavior looks wrong

Classify before concluding: expected behavior, a configuration problem, a
product limitation, or an actual bug. Explain what the platform currently does
rather than defending it; when the behavior is technically correct but bad for
the user, say so and propose a scoped change.

Do not silently alter routing, briefing, or trigger behavior to make a complaint
go away. Those are product contracts, and changing one without confirmation
moves the surprise to somebody else.
