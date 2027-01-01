# Suspending an account

An operator can suspend one account at a time, for example while abuse or a
stolen credential is being investigated. It needs no release and takes effect on
every API node at once. It is reversible, and deletes nothing unless asked to.

## Before you need it

- Set `MAINTENANCE_PORT` on the backend. The command goes through the API
  process so that it can close connections on every node; without the listener
  it cannot run. See [maintenance-jobs.md](maintenance-jobs.md#enable-the-local-entrypoint).
- Finish rolling out a release that contains this command to every node.
  Older nodes do not know about suspensions and keep serving the account.

## Commands

Run them in any one backend container, as the user the server runs as:

```bash
# Kubernetes
kubectl exec -n NAMESPACE POD -c backend -- /app/maintenance account status --email user@example.com
# Compose
docker compose -f docker-compose.selfhost.yml exec -T backend /app/maintenance account status --email user@example.com
```

```bash
/app/maintenance account suspend   --user-id USER_UUID --actor NAME --reason "TEXT"
/app/maintenance account unsuspend --user-id USER_UUID --actor NAME --reason "TEXT"
/app/maintenance account status    --user-id USER_UUID
```

Identify the account with `--user-id` or `--email`. `--actor` and `--reason` are
required for changes: they are stored on the account until it is unsuspended
and written to the server log. Do not put credentials in the reason. Each
command prints the account's resulting state and exits 0, or prints an error
and exits 1. Suspending a suspended account keeps the first record.

Add `--revoke-credentials` to `suspend` when a credential may be in someone
else's hands. It also deletes the account's personal access tokens, daemon
tokens, running tasks' tokens, connected MCP clients, pending CLI logins and
chat app links. Unsuspending does not bring them back. It can be used on an
account that is already suspended. If it reports that revoking failed, the
account is suspended; run the same command again.

## What a suspension does

- Sign-in is refused, by any method.
- Every credential of the account is refused: sessions, personal access tokens,
  daemon tokens, tokens of running tasks, MCP clients, plugin callbacks and
  messages from linked chat apps. The API answers 403 `account disabled`.
- Open app and document connections are closed. An open daemon connection
  gets no more tasks, and stops counting as alive within about a minute.
- Queued tasks that run on the account's behalf, such as those of its
  autopilots, fail when a runtime picks them up instead of starting. They are
  not retried after an unsuspend; run them again if they are still wanted.

## What it does not do

- Memberships, workspaces, issues, agents and autopilots stay as they are, and
  other members can keep using them.
- A task that is already running is not stopped. It can no longer call the API
  with the account's credentials, but what it does on its machine goes on.
- Unsuspending also revives sessions that have not expired yet, and
  `--revoke-credentials` does not end them or remove passkeys and two-step
  verification. Remove those with `/app/reset_two_factor`.

## Notes

- The state is on the `"user"` row: `suspended_at`, `suspended_by` and
  `suspended_reason`. If no backend container can run the command, setting
  `suspended_at` in SQL refuses the account within about a minute, but does not
  close connections that are already open.
- If an account was blocked by setting `"user".deleted_at` by hand, suspend it
  first (with `--user-id`) and then clear `deleted_at`, so that it is never
  open in between. A node that has seen the account as deleted keeps refusing
  it until the node restarts, even after an unsuspend.
