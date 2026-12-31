# Migration runner operations

## Session timeouts

A `lock_timeout` or `statement_timeout` set on the database or role applies to
ordinary migrations and backfills. It does not apply to `CREATE INDEX
CONCURRENTLY` and `DROP INDEX CONCURRENTLY`, or to a runner queued behind
another one: these wait for as long as they need to. An upgrade that seems
stuck on an index is usually waiting for an open transaction. List the
sessions it is waiting for, then end them if that is safe:

```sql
SELECT waiting.query AS index_statement, blocking.pid, blocking.state,
       blocking.xact_start, blocking.query
FROM pg_stat_activity waiting
JOIN pg_stat_activity blocking
  ON blocking.pid = ANY (pg_blocking_pids(waiting.pid))
WHERE waiting.query ILIKE '%INDEX CONCURRENTLY%';
```

## Prebuild the per-agent active task index

Migration 789 builds `idx_agent_task_queue_agent_active`, a partial index on
the in-flight task statuses. The index itself is small, but a concurrent build
still scans the whole `agent_task_queue` heap twice and waits for every
transaction that started before it. Migration 790 then raises the `status`
column's statistics target to 1000 and runs `ANALYZE agent_task_queue`, which
reads a sample of up to 300k rows.

Both run during backend startup, whose Helm startup probe allows ten minutes.
On a large production table, check for long-running transactions and run the
steps in a low-traffic window before deploying. Run each statement by itself
and outside a transaction:

```sql
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_task_queue_agent_active
    ON agent_task_queue (agent_id) INCLUDE (status)
    WHERE status IN ('dispatched', 'running', 'waiting_local_directory');
```

```sql
ALTER TABLE agent_task_queue ALTER COLUMN status SET STATISTICS 1000;
```

```sql
ANALYZE agent_task_queue;
```

Confirm the index is usable and the planner sees rows in both active-status
partial indexes. `reltuples` should be close to the current number of
in-flight tasks; a value of `0` means the sample missed them and the planner
cannot tell the two indexes apart:

```sql
SELECT c.relname, c.reltuples, i.indisvalid, i.indisready, i.indislive
FROM pg_class c
JOIN pg_index i ON i.indexrelid = c.oid
WHERE c.oid IN (
    to_regclass('idx_agent_task_queue_agent_active'),
    to_regclass('idx_agent_task_queue_runtime_active')
);
```

A per-agent lookup should then use the new index with `agent_id` in its index
condition:

```sql
EXPLAIN (ANALYZE, BUFFERS)
SELECT count(*) FROM agent_task_queue
WHERE agent_id = '<agent-id>'
  AND status IN ('dispatched', 'running', 'waiting_local_directory');
```

Migration 789 then becomes a fast no-op, and 790 repeats the idempotent
`ALTER` and one more `ANALYZE`. If an interrupted manual build leaves the index
invalid, drop it with `DROP INDEX CONCURRENTLY` and retry the standalone build
before deploying; the migration runner also registers invalid-index cleanup
for an interrupted startup build.

Application rollback is compatible with the extra index and the statistics
target, so leave both in place.

## Prebuild the chat-session delete lookup index

Migration 472 builds `idx_agent_task_queue_chat_session`, which keeps the
legacy `chat_session` foreign-key delete action from scanning the global task
queue for every deleted chat. Its ordered keys also continue to cover
`AdvanceCancelledChatSessionPointer` after migration 473 removes the narrower
migration 465 index. The replacement includes every task attached to a chat,
so measure the eligible population before scheduling the build:

```sql
SELECT count(*) AS indexed_rows
FROM agent_task_queue
WHERE chat_session_id IS NOT NULL;
```

Migrations run during backend startup, whose Helm startup probe allows ten
minutes. On a large production table, check for long-running transactions and
prebuild the index in a low-traffic window. Run the statement by itself and
outside a transaction:

```sql
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_task_queue_chat_session
ON agent_task_queue (chat_session_id, created_at DESC)
WHERE chat_session_id IS NOT NULL;
```

Confirm the build is usable before deploying:

```sql
SELECT indexrelid::regclass AS index_name,
       pg_size_pretty(pg_relation_size(indexrelid)) AS size,
       indisvalid,
       indisready,
       indislive
FROM pg_index
WHERE indexrelid = to_regclass('idx_agent_task_queue_chat_session');
```

Migration 472 then becomes a fast no-op. Migration 473 only drops the narrower
index concurrently and does not scan `agent_task_queue`; migration 474 builds a
single-column index on `dingtalk_bot_identity`, not the global task table. If an
interrupted manual build leaves the replacement index invalid, drop that invalid
index concurrently and retry the standalone build before deploying. The
migration runner also registers invalid-index cleanup so an interrupted startup
build can recover on its next attempt.

Application rollback is compatible with the extra index, so leave it in place.
A full database rollback restores migration 465's narrower index before dropping
the replacement, but returns chat-session deletes to the global task-table scan.

## Issue description search index retirement

Migrations 463 and 464 retire the two historical issue-description search
indexes: `idx_issue_description_bigm` and `idx_issue_description_trgm`.
`SearchIssues` now scans the selected workspace's issue candidates and evaluates
description matches during projection, so neither global description GIN is
read. Fresh installs also skip migration 139's historical trigram build. Do not
repair or recreate these indexes after applying migrations 463 and 464.

The down migrations restore the trigram index everywhere and also restore the
CJK-friendly bigram index where `gin_bigm_ops` is available. Both use
`CREATE INDEX CONCURRENTLY` and retry safely after an interrupted build.

These migrations run during backend startup. A concurrent drop can wait for old
transactions, so for multi-gigabyte production indexes prefer a low-traffic
window: check for long-running transactions, then run each statement separately
and outside a transaction before deploying:

```sql
DROP INDEX CONCURRENTLY IF EXISTS idx_issue_description_bigm;
DROP INDEX CONCURRENTLY IF EXISTS idx_issue_description_trgm;
```

The subsequent migrations become fast no-ops. If startup performs a drop and
is interrupted, `IF EXISTS` makes the next run retry safely; one index may
remain until that retry completes. Rolling back to the current candidate-first
search remains functionally correct without either index, but rolling back to
the legacy search can make description queries much slower or time out until
the database rollback rebuilds the indexes. Rebuilding up to two multi-gigabyte
GIN indexes is not immediate; verify every restored index is live, ready, and
valid before relying on it:

```sql
SELECT indexrelid::regclass AS index_name, indisvalid, indisready, indislive
FROM pg_index
WHERE indexrelid IN (
    to_regclass('idx_issue_description_bigm'),
    to_regclass('idx_issue_description_trgm')
);
```

## Comment content search index retirement

Migrations 454 and 455 retire both historical comment-content search indexes:
`idx_comment_content_bigm` on pg_bigm deployments and the portable
`idx_comment_content_trgm` fallback. `SearchIssues` now scans comments through
`idx_comment_workspace` and evaluates content matches during aggregation, so it
no longer reads either global content GIN. Fresh installs also skip migration
140's historical fallback build. Do not repair or recreate these indexes after
applying migrations 454 and 455.

The down migrations restore exactly one historical index with
`CREATE INDEX CONCURRENTLY`: migration 454 restores the pg_bigm index where
`gin_bigm_ops` is available, while migration 455 restores the pg_trgm fallback
everywhere else.
Both restore the original `LOWER(content)` expression and retry safely after an
interrupted concurrent build.

These migrations run during backend startup. A concurrent drop waits for old
transactions, and the Helm startup probe allows ten minutes before restarting
the pod. For the multi-gigabyte production index, prefer a low-traffic window:
check for long-running transactions, then run each statement separately and
outside a transaction before deploying:

```sql
DROP INDEX CONCURRENTLY IF EXISTS idx_comment_content_bigm;
DROP INDEX CONCURRENTLY IF EXISTS idx_comment_content_trgm;
```

The subsequent migrations become fast no-ops. If startup performs the drop and
is interrupted instead, `IF EXISTS` makes the next run retry safely; one index
may remain until that retry completes. Dropping the large relation can also
produce a short I/O spike as storage is reclaimed.

An application rollback remains functionally correct without either index, but
legacy search can be much slower. Database rollback must rebuild the selected
GIN and is not immediate; verify the restored index is live, ready, and valid
before relying on the old query's performance:

```sql
SELECT indexrelid::regclass AS index_name, indisvalid, indisready, indislive
FROM pg_index
WHERE indexrelid IN (
    to_regclass('idx_comment_content_bigm'),
    to_regclass('idx_comment_content_trgm')
);
```

## Title search trigram fallback retirement

Migrations 870–872 drop `idx_issue_title_trgm`, `idx_project_title_trgm`, and
`idx_project_description_trgm`. Each is a pg_trgm copy of a pg_bigm index on
the same expression (`idx_issue_title_bigm`, `idx_project_title_bigm`,
`idx_project_description_bigm`), and title and description search only use
`LOWER(...) LIKE`, which either index serves. The runner drops a fallback only
when its bigram twin is a live, ready, valid GIN index with the exact shape;
pg_bigm-less databases record the migrations with their SQL skipped and keep
the fallbacks.

After the drop, search terms of three or more characters are served by the
bigram index instead of the trigram one. Results are the same, but bigrams are
less selective than trigrams, so those searches read more index postings and
can be slower. Terms of one or two characters already used the bigram index.

`idx_issue_title_trgm` is large on big databases. To keep the drop out of
backend startup, check for long-running transactions and run it outside a
transaction before deploying:

```sql
DROP INDEX CONCURRENTLY IF EXISTS idx_issue_title_trgm;
```

Migration 870 then becomes a no-op. The down migrations rebuild the fallbacks
with `CREATE INDEX CONCURRENTLY` everywhere and retry safely after an
interrupted build. If a database later loses its bigram index (for example,
pg_bigm is removed), these migrations do not recreate the fallback. Rebuild it
by hand from the down migration's statement.

## Build the issue properties bigram index after installing pg_bigm

Migration 446 builds `idx_issue_properties_bigm`, the index behind the prefilter
that scalar `contains` property filtering puts in front of its per-key ILIKE.
The runner only executes it where the `gin_bigm_ops` operator class is
installed; everywhere else the version is recorded with its SQL skipped, and the
filter keeps working without index acceleration.

That record is permanent, so a database that gains `pg_bigm` later never builds
the index on its own. Check first:

```sql
SELECT indexrelid::regclass AS index_name, indisvalid, indisready, indislive
FROM pg_index
WHERE indexrelid = to_regclass('idx_issue_properties_bigm');
```

If the index is missing, create it out of band. Run each statement separately
and outside a transaction so the concurrent build is valid:

```sql
CREATE EXTENSION IF NOT EXISTS pg_bigm;
DROP INDEX CONCURRENTLY IF EXISTS idx_issue_properties_bigm;
CREATE INDEX CONCURRENTLY idx_issue_properties_bigm
    ON issue USING gin (LOWER(properties::text) gin_bigm_ops);
ANALYZE issue;
```

The `ANALYZE` is not optional and not a formality. Building an expression index
does not collect statistics for its expression, and until they exist the
planner has nothing to judge the index by: it falls back to a pattern-length
heuristic that estimates a single-character needle at 5% of the table and
leaves `contains` on a sequential scan, with the index built, valid and unused.
Migration 447 does this after 446; an out-of-band build has to do it itself.

Keep the expression exactly as written: the predicate is
`LOWER(properties::text) LIKE LOWER(...)`, and an `ILIKE`-shaped or
non-lowered index would never be used (pg_bigm 1.2 on RDS has no ILIKE index
scan — the constraint migration 036 hit).

Confirm the statistics landed:

```sql
SELECT count(*) FROM pg_statistic WHERE starelid = 'idx_issue_properties_bigm'::regclass;
```

## Drop the legacy foreign keys to workspace

Migrations 908–935 drop the 28 legacy foreign keys that point at `workspace`
(MUL-11574), one referencing table each. Workspace teardown deletes those rows
and detaches feedback itself, and every insert into those tables takes the
workspace write fence, so the keys no longer do anything the application
relies on. Deploy these migrations only after a release with that teardown
and fence is fully rolled out.

Each `DROP CONSTRAINT` is catalog-only, but it takes ACCESS EXCLUSIVE on both
the referencing table and `workspace`, which almost every request reads, and
`agent`, `agent_runtime`, `comment`, and `issue` are hot themselves. The
migrations wait at most two seconds for each lock and fail otherwise; the next
backend start retries them. Locked tables queue traffic while a migration
waits, so on a busy database run the same statements by hand in a low-traffic
window before deploying. Run each transaction on its own, in this order, and
repeat one whose lock wait times out. Do not merge transactions: one that
already holds `workspace` would block every query on it while it waits for the
next table's lock, and can deadlock with a query that reads that table and
then `workspace`. Once they have all run, each migration finds no key to drop
and no longer locks `workspace`; it still briefly locks its own table.

```sql
BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE activity_log DROP CONSTRAINT IF EXISTS activity_log_workspace_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE agent DROP CONSTRAINT IF EXISTS agent_workspace_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE agent_runtime DROP CONSTRAINT IF EXISTS agent_runtime_workspace_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE attachment DROP CONSTRAINT IF EXISTS attachment_workspace_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE autopilot DROP CONSTRAINT IF EXISTS autopilot_workspace_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE chat_session DROP CONSTRAINT IF EXISTS chat_session_workspace_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE comment DROP CONSTRAINT IF EXISTS comment_workspace_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE comment_reaction DROP CONSTRAINT IF EXISTS comment_reaction_workspace_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE daemon_token DROP CONSTRAINT IF EXISTS daemon_token_workspace_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE feedback DROP CONSTRAINT IF EXISTS feedback_workspace_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE github_installation DROP CONSTRAINT IF EXISTS github_installation_workspace_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE github_pull_request DROP CONSTRAINT IF EXISTS github_pull_request_workspace_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE inbox_item DROP CONSTRAINT IF EXISTS inbox_item_workspace_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE issue DROP CONSTRAINT IF EXISTS issue_workspace_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE issue_label DROP CONSTRAINT IF EXISTS issue_label_workspace_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE issue_reaction DROP CONSTRAINT IF EXISTS issue_reaction_workspace_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE lark_binding_token DROP CONSTRAINT IF EXISTS lark_binding_token_workspace_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE lark_installation DROP CONSTRAINT IF EXISTS lark_installation_workspace_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE member DROP CONSTRAINT IF EXISTS member_workspace_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE notification_preference DROP CONSTRAINT IF EXISTS notification_preference_workspace_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE pinned_item DROP CONSTRAINT IF EXISTS pinned_item_workspace_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE project DROP CONSTRAINT IF EXISTS project_workspace_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE project_resource DROP CONSTRAINT IF EXISTS project_resource_workspace_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE skill DROP CONSTRAINT IF EXISTS skill_workspace_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE squad DROP CONSTRAINT IF EXISTS squad_workspace_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE task_token DROP CONSTRAINT IF EXISTS task_token_workspace_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE webhook_delivery DROP CONSTRAINT IF EXISTS webhook_delivery_workspace_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE workspace_invitation DROP CONSTRAINT IF EXISTS workspace_invitation_workspace_id_fkey;
COMMIT;
```

## Drop the legacy foreign keys to hot tables

Migrations 936–950 drop 20 legacy foreign keys (MUL-11571): the 15 that point
at `"user"` (936–948, one referencing table each),
`agent_task_queue.autopilot_run_id` (949), and four on cold tables whose
parent rows only workspace teardown deletes (950). Each `DROP CONSTRAINT` is
catalog-only, but it takes ACCESS EXCLUSIVE on both the referencing and the
referenced table, and `"user"`, `agent`, `agent_runtime`, and
`agent_task_queue` are read on almost every request. The migrations wait at
most two seconds for each lock and fail otherwise; the next backend start
retries them. Locked tables queue traffic while a migration waits, so on a
busy database run the same statements by hand in a low-traffic window before
deploying. Run each transaction on its own, in this order, and repeat one
whose lock wait times out. Do not merge the `"user"` transactions: one that
already holds `"user"` would block every query on it while it waits for the
next table's lock, and can deadlock with a query that reads that table and
then `"user"`.

```sql
BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE chat_session DROP CONSTRAINT IF EXISTS chat_session_creator_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE feedback DROP CONSTRAINT IF EXISTS feedback_user_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE github_installation DROP CONSTRAINT IF EXISTS github_installation_connected_by_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE lark_installation DROP CONSTRAINT IF EXISTS lark_installation_installer_user_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE member DROP CONSTRAINT IF EXISTS member_user_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE notification_preference DROP CONSTRAINT IF EXISTS notification_preference_user_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE personal_access_token DROP CONSTRAINT IF EXISTS personal_access_token_user_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE pinned_item DROP CONSTRAINT IF EXISTS pinned_item_user_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE skill DROP CONSTRAINT IF EXISTS skill_created_by_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE task_token DROP CONSTRAINT IF EXISTS task_token_user_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE workspace_invitation DROP CONSTRAINT IF EXISTS workspace_invitation_invitee_user_id_fkey;
ALTER TABLE workspace_invitation DROP CONSTRAINT IF EXISTS workspace_invitation_inviter_id_fkey;
COMMIT;
```

```sql
BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE agent DROP CONSTRAINT IF EXISTS agent_archived_by_fkey;
ALTER TABLE agent DROP CONSTRAINT IF EXISTS agent_owner_id_fkey;
COMMIT;
```

```sql
BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE agent_runtime DROP CONSTRAINT IF EXISTS agent_runtime_owner_id_fkey;
COMMIT;
```

```sql
BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE agent_task_queue DROP CONSTRAINT IF EXISTS agent_task_queue_autopilot_run_id_fkey;
COMMIT;
```

```sql
BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE webhook_delivery DROP CONSTRAINT IF EXISTS webhook_delivery_autopilot_run_id_fkey;
ALTER TABLE autopilot_run DROP CONSTRAINT IF EXISTS autopilot_run_squad_id_fkey;
ALTER TABLE github_pull_request_check_suite DROP CONSTRAINT IF EXISTS github_pull_request_check_suite_pr_id_fkey;
ALTER TABLE issue_pull_request DROP CONSTRAINT IF EXISTS issue_pull_request_pull_request_id_fkey;
COMMIT;
```

This query then returns no rows, and migrations 936–950 become no-ops:

```sql
SELECT conrelid::regclass AS table_name, conname
FROM pg_constraint
WHERE contype = 'f'
  AND conname IN (
    'chat_session_creator_id_fkey', 'feedback_user_id_fkey',
    'github_installation_connected_by_id_fkey', 'lark_installation_installer_user_id_fkey',
    'member_user_id_fkey', 'notification_preference_user_id_fkey',
    'personal_access_token_user_id_fkey', 'pinned_item_user_id_fkey',
    'skill_created_by_fkey', 'task_token_user_id_fkey',
    'workspace_invitation_invitee_user_id_fkey', 'workspace_invitation_inviter_id_fkey',
    'agent_archived_by_fkey', 'agent_owner_id_fkey', 'agent_runtime_owner_id_fkey',
    'agent_task_queue_autopilot_run_id_fkey', 'autopilot_run_squad_id_fkey',
    'webhook_delivery_autopilot_run_id_fkey', 'github_pull_request_check_suite_pr_id_fkey',
    'issue_pull_request_pull_request_id_fkey'
  );
```

The down migrations leave the keys dropped. Application rollback is
compatible: no code path relies on these keys.

## Drop the legacy foreign keys to chat sessions, comments and other small aggregates

Migrations 966–981 drop the 16 legacy foreign keys that point at
`chat_session`, `chat_message`, `comment`, `project`, `skill` and `member`
(MUL-11576), one key each. Every path that deletes one of these parents
already clears its children in code, and every child write locks its parent
itself (MUL-11572, MUL-11573, MUL-11575). Deploy these migrations only after a
release with that code is fully rolled out.

Each `DROP CONSTRAINT` is catalog-only, but it takes ACCESS EXCLUSIVE on both
the referencing and the referenced table, and `agent_task_queue`,
`attachment`, `chat_message`, `comment` and `issue` are read on almost every
request. The migrations wait at most two seconds for each lock and fail
otherwise; the next backend start retries them. Locked tables queue traffic
while a migration waits, so on a busy database run the same statements by hand
in a low-traffic window before deploying. Run each transaction on its own, in
this order, and repeat one whose lock wait times out. Do not merge
transactions: one that already holds a hot table would block every query on it
while it waits for the next table's lock, and can deadlock with a query that
reads the two tables in the other order. Once they have all run, each
migration finds no key to drop and no longer locks the parent; it still
briefly locks its own table.

```sql
BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE agent_task_queue DROP CONSTRAINT IF EXISTS agent_task_queue_chat_session_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE attachment DROP CONSTRAINT IF EXISTS attachment_chat_session_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE chat_message DROP CONSTRAINT IF EXISTS chat_message_chat_session_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE lark_chat_session_binding DROP CONSTRAINT IF EXISTS lark_chat_session_binding_chat_session_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE lark_outbound_card_message DROP CONSTRAINT IF EXISTS lark_outbound_card_message_chat_session_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE attachment DROP CONSTRAINT IF EXISTS attachment_chat_message_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE agent_task_queue DROP CONSTRAINT IF EXISTS agent_task_queue_trigger_comment_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE attachment DROP CONSTRAINT IF EXISTS attachment_comment_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE comment DROP CONSTRAINT IF EXISTS comment_parent_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE comment_reaction DROP CONSTRAINT IF EXISTS comment_reaction_comment_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE autopilot DROP CONSTRAINT IF EXISTS autopilot_project_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE issue DROP CONSTRAINT IF EXISTS issue_project_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE project_resource DROP CONSTRAINT IF EXISTS project_resource_project_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE agent_skill DROP CONSTRAINT IF EXISTS agent_skill_skill_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE skill_file DROP CONSTRAINT IF EXISTS skill_file_skill_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE lark_user_binding DROP CONSTRAINT IF EXISTS lark_user_binding_member_fk;
COMMIT;
```

This query then returns no rows, and migrations 966–981 become no-ops:

```sql
SELECT conrelid::regclass AS table_name, conname
FROM pg_constraint
WHERE contype = 'f'
  AND conname IN (
    'agent_task_queue_chat_session_id_fkey', 'attachment_chat_session_id_fkey',
    'chat_message_chat_session_id_fkey', 'lark_chat_session_binding_chat_session_id_fkey',
    'lark_outbound_card_message_chat_session_id_fkey', 'attachment_chat_message_id_fkey',
    'agent_task_queue_trigger_comment_id_fkey', 'attachment_comment_id_fkey',
    'comment_parent_id_fkey', 'comment_reaction_comment_id_fkey',
    'autopilot_project_id_fkey', 'issue_project_id_fkey',
    'project_resource_project_id_fkey', 'agent_skill_skill_id_fkey',
    'skill_file_skill_id_fkey', 'lark_user_binding_member_fk'
  );
```

The down migrations leave the keys dropped. Application rollback to a release
that has the cleanup code is compatible: no code path there relies on these
keys.

## Drop the last legacy foreign keys

Migrations 993–1026 drop the last 39 legacy foreign keys (MUL-11577), after
which the database has none. They point at `issue`, `agent`, `agent_runtime`,
`agent_task_queue` and `lark_installation`, plus the five MUL-11571 kept until
their writers were fenced (`autopilot`, `squad`, `issue_label`). Every path
that deletes one of these parents already clears its children in code, and
every child write locks its parent itself (MUL-11571, MUL-11573, MUL-11575;
the Lead Agent swap's move of a queued chat task took its lock in a separate,
earlier MUL-11577 change). Deploy these migrations only after a release with
all of that code is fully rolled out.

Each `DROP CONSTRAINT` is catalog-only, but it takes ACCESS EXCLUSIVE on both
the referencing and the referenced table, and `issue`, `agent`,
`agent_runtime`, `agent_task_queue`, `comment` and `task_message` are read on
almost every request. Each migration drops the keys of one referencing table
to one parent; only 993 groups five cold Lark tables that nothing writes. The
migrations wait at most two seconds for each lock and fail otherwise; the next
backend start retries them. Locked tables queue traffic while a migration
waits, so on a busy database run the same statements by hand in a low-traffic
window before deploying. Run each transaction on its own, in this order, and
repeat one whose lock wait times out. The nine that lock `agent_task_queue`
(999–1007) come one after another, so that window can be kept short; the
twelve that lock `issue` (1001, 1008–1018) are the next largest group. Do not
merge transactions: one that already holds a hot table would block every
query on it while it waits for the next table's lock, and can deadlock with a
query that reads the two tables in the other order. Once they have all run,
each migration finds no key to drop and no longer locks the parent; it still
briefly locks its own table.

```sql
BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE lark_binding_token DROP CONSTRAINT IF EXISTS lark_binding_token_installation_id_fkey;
ALTER TABLE lark_chat_session_binding DROP CONSTRAINT IF EXISTS lark_chat_session_binding_installation_id_fkey;
ALTER TABLE lark_inbound_audit DROP CONSTRAINT IF EXISTS lark_inbound_audit_installation_id_fkey;
ALTER TABLE lark_inbound_message_dedup DROP CONSTRAINT IF EXISTS lark_inbound_message_dedup_installation_id_fkey;
ALTER TABLE lark_user_binding DROP CONSTRAINT IF EXISTS lark_user_binding_installation_fk;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE autopilot_run DROP CONSTRAINT IF EXISTS autopilot_run_autopilot_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE autopilot_trigger DROP CONSTRAINT IF EXISTS autopilot_trigger_autopilot_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE webhook_delivery DROP CONSTRAINT IF EXISTS webhook_delivery_autopilot_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE squad_member DROP CONSTRAINT IF EXISTS squad_member_squad_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE issue_to_label DROP CONSTRAINT IF EXISTS issue_to_label_label_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE agent_task_queue DROP CONSTRAINT IF EXISTS agent_task_queue_parent_task_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE agent_task_queue DROP CONSTRAINT IF EXISTS agent_task_queue_agent_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE agent_task_queue DROP CONSTRAINT IF EXISTS agent_task_queue_issue_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE agent_task_queue DROP CONSTRAINT IF EXISTS agent_task_queue_runtime_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE autopilot_run DROP CONSTRAINT IF EXISTS autopilot_run_task_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE lark_outbound_card_message DROP CONSTRAINT IF EXISTS lark_outbound_card_message_task_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE task_message DROP CONSTRAINT IF EXISTS task_message_task_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE task_token DROP CONSTRAINT IF EXISTS task_token_task_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE task_usage DROP CONSTRAINT IF EXISTS task_usage_task_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE activity_log DROP CONSTRAINT IF EXISTS activity_log_issue_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE attachment DROP CONSTRAINT IF EXISTS attachment_issue_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE autopilot_run DROP CONSTRAINT IF EXISTS autopilot_run_issue_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE comment DROP CONSTRAINT IF EXISTS comment_issue_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE inbox_item DROP CONSTRAINT IF EXISTS inbox_item_issue_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE issue DROP CONSTRAINT IF EXISTS issue_parent_issue_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE issue_dependency DROP CONSTRAINT IF EXISTS issue_dependency_issue_id_fkey;
ALTER TABLE issue_dependency DROP CONSTRAINT IF EXISTS issue_dependency_depends_on_issue_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE issue_pull_request DROP CONSTRAINT IF EXISTS issue_pull_request_issue_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE issue_reaction DROP CONSTRAINT IF EXISTS issue_reaction_issue_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE issue_subscriber DROP CONSTRAINT IF EXISTS issue_subscriber_issue_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE issue_to_label DROP CONSTRAINT IF EXISTS issue_to_label_issue_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE agent_skill DROP CONSTRAINT IF EXISTS agent_skill_agent_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE chat_session DROP CONSTRAINT IF EXISTS chat_session_agent_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE daemon_connection DROP CONSTRAINT IF EXISTS daemon_connection_agent_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE lark_installation DROP CONSTRAINT IF EXISTS lark_installation_agent_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE squad DROP CONSTRAINT IF EXISTS squad_leader_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE task_token DROP CONSTRAINT IF EXISTS task_token_agent_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE agent DROP CONSTRAINT IF EXISTS agent_runtime_id_fkey;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '2s';
ALTER TABLE chat_session DROP CONSTRAINT IF EXISTS chat_session_runtime_id_fkey;
COMMIT;
```

This query then returns no rows, and migrations 993–1026 become no-ops:

```sql
SELECT conrelid::regclass AS table_name, conname
FROM pg_constraint
WHERE contype = 'f';
```

The down migrations leave the keys dropped. Application rollback to a release
that has the cleanup code is compatible: no code path there relies on these
keys.
