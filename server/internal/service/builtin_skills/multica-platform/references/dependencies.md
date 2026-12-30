# Dependencies

How one issue waits for others with `--blocked-by`, and what the wait does and
does not change.

## Waiting on other issues

`issue create` and `issue update` take repeatable `--blocked-by <issue>` flags
(UUID or identifier) that make an issue wait for other issues in the workspace.
An issue in a non-parked, non-terminal status enqueues its agent or squad
assignee once every blocker enters a done or closed category (including
cancellation), or is removed; an issue in a parked status (such as `backlog`
when parking is enabled, or a custom parked status) stays parked until moved
out. `issue update --remove-blocked-by <issue>` removes a manual
dependency. `issue get` lists `blocked_by` references, each with
`via: manual|stage`, and `issue list --blocked` finds waiting work. An edge that
would form a cycle is rejected.

Blockers never change issue status; use the manual `blocked` status for missing
information or external conditions. Comments, replies, and explicit mentions still run.

To wake a run on this issue when another issue reaches a state, without holding
its assignee, use a `--until-issue` wakeup (Issue wakeups in
`references/issues.md`) instead; do not register both for the same wait.

To order sub-issues of one parent, use stages instead: earlier stages already
appear as `via: stage` blockers. See `references/sub-issues.md`.
