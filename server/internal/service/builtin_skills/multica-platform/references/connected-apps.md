# Connected Apps

External integrations (such as Discord, Gmail, Notion, Mobbin, or Feishu / Lark) are attached per agent and resolved per run for the triggering user or workspace team account. Only touch an external app when the task asks to read or act in it.

## Inspecting available apps

- On a fresh session, the turn message lists attached apps in a compact summary under `## Connected Apps`. On resumed turns, unchanged app state is omitted and only changes are announced.
- To inspect the current run's apps at any time (for example after long conversation compaction), call `apps_list` on the `multica_apps` MCP server, or run `multica app list --output json` in the shell.

## MCP gateway apps (`multica_apps`)

1. Find tools with `apps_search_tools` (pass the app slug and an optional query).
2. Read the exact input schema with `apps_get_tool`.
3. Invoke the tool with `apps_run_tool`.

Allowed calls run immediately and return their result. Never try to work around a blocked call; report what you would have done instead.

## Direct remote MCP apps

Apps listed under their own MCP server name (for example `mobbin`) expose their tools directly on that server — call them directly instead of through `apps_run_tool`.

## CLI apps (`multica app feishu`)

CLI-backed apps activate lazily through Multica's managed local proxy on first real use when a Feishu / Lark Connected App is attached to the run:

- When a Feishu / Lark Connected App is attached to the run, invoke Feishu / Lark with `multica app feishu <args...>` (using the daemon-provided `MULTICA_CLI_PATH`). Never invoke `lark-cli` directly from `PATH` in that state.
- When **no** Feishu / Lark Connected App is attached to the run, you may invoke the local `lark-cli` from `PATH` directly with its own login state. If you are unsure whether an app is attached, run `multica app list --output json` first.
- Inspect built-in Feishu / Lark guides with `multica app feishu skills list` and `multica app feishu skills read <skill>`.
- When the managed proxy is active, Multica manages authentication and proxy routing centrally: `config`, `auth`, and `event +subscribe` are disabled and blocked by the CLI wrapper.

## Requesting connections or missing permissions

- If the task needs an app whose account is `not connected`, whose sign-in has expired, or that reports missing Feishu / Lark scopes, call `apps_request_connection` on `multica_apps` (passing `scopes` when requesting additional Feishu / Lark permissions) and end your turn.
- If the task does **not** require that app, ignore the missing connection and continue the task normally.
- If the runtime cannot load Multica-managed MCP servers, MCP-backed apps are unavailable in this run; say so in your reply if the task requires one. CLI apps still work via `multica app feishu`, and any missing connection or scopes should be reported directly to the person who triggered the run instead of calling `apps_request_connection`.
