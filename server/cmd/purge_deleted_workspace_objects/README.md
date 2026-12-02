# Deleted-workspace object cleanup runbook

Deleting a workspace purges its stored objects (everything under
`workspaces/<workspace_id>/`): the delete records a `workspace_object_purge`
row in its transaction, runs a first pass right after it commits, and the
server's purge worker retries failures and runs one more pass an hour later.

Workspaces deleted before that existed left their objects behind. This command
finds `workspaces/<workspace_id>/` prefixes whose workspace no longer exists
and deletes them.

1. Run it with the same storage environment as the servers of the target
   deployment (`S3_BUCKET`, `S3_REGION`, `AWS_ENDPOINT_URL`, credentials; or
   `LOCAL_UPLOAD_DIR` for local storage) and an explicit `DATABASE_URL` for
   that deployment's database. The command has no default for either.

   **The bucket and the database must belong to the same deployment.** Every
   prefix whose workspace is missing from `DATABASE_URL` counts as deleted, so
   pointing it at another deployment's database would select that bucket's
   live workspaces. The first output line names the storage it scanned.

2. From `server/`, report first, then delete, then verify:

   ```bash
   go run ./cmd/purge_deleted_workspace_objects            # report only
   go run ./cmd/purge_deleted_workspace_objects --apply    # delete
   go run ./cmd/purge_deleted_workspace_objects            # verify: no deleted-workspace prefixes left
   ```

   The report counts live workspace prefixes, prefixes that are not a
   workspace id (left alone), and deleted-workspace prefixes with their object
   count and total bytes. `-v` adds one line per deleted-workspace prefix.

   A prefix whose newest object is younger than `--min-age` (default `24h`) is
   skipped and reported separately; the purge worker owns recently deleted
   workspaces. Each prefix is deleted in pages of up to 1000 objects, so the
   command is safe to interrupt and rerun.
