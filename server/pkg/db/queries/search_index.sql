-- Local search index sync (MUL-7754). Web and Desktop copy the issue, comment,
-- and project text of a workspace, then catch up through search_index_change.
-- Snapshots are exchanged as pg_snapshot text; see migration 561.

-- name: GetSearchIndexManifest :one
-- Taken before any snapshot page, so every write the pages might miss is newer
-- than this snapshot and reaches the client through the change log. Issue and
-- comment totals come from ListSearchIndexWorkspaceIssueSizes in the same
-- transaction. octet_length reads the stored length, so TOASTed bodies are
-- not decompressed. Projects in hidden_project_ids are left out, as the
-- snapshot leaves them out.
WITH visible_project AS (
    SELECT octet_length(p.title) + COALESCE(octet_length(p.description), 0) AS bytes
    FROM project p
    WHERE p.workspace_id = @workspace_id
      AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL OR NOT (p.id = ANY(sqlc.narg('hidden_project_ids')::uuid[])))
)
SELECT
    pg_current_snapshot()::text AS snapshot,
    (SELECT count(*) FROM visible_project)::bigint AS project_count,
    (SELECT COALESCE(sum(bytes), 0) FROM visible_project)::bigint AS project_bytes;

-- name: GetSearchIndexCurrentSnapshot :one
SELECT pg_current_snapshot()::text AS snapshot;

-- name: ListSearchIndexIssueSizes :many
-- Sizes what a snapshot page would carry for each issue after after_number,
-- in the unique (workspace_id, number) order, without reading any body: the
-- issue's title and description, its jsonb fields, and the count and length
-- of its live comments. The comment lookup is by issue_id alone: adding
-- workspace_id lets the planner AND in the workspace index, which then scans
-- every comment of the workspace once per issue.
SELECT i.id, i.number, i.project_id,
       (octet_length(i.title) + COALESCE(octet_length(i.description), 0))::bigint AS text_bytes,
       (COALESCE(pg_column_size(i.metadata), 0) + COALESCE(pg_column_size(i.properties), 0))::bigint AS field_bytes,
       c.comment_count, c.comment_bytes
FROM issue i
CROSS JOIN LATERAL (
    SELECT count(*)::bigint AS comment_count,
           COALESCE(sum(octet_length(cm.content)), 0)::bigint AS comment_bytes
    FROM comment cm
    WHERE cm.issue_id = i.id AND cm.deleted_at IS NULL
) c
WHERE i.workspace_id = @workspace_id AND i.number > @after_number
ORDER BY i.number
LIMIT @page_limit;

-- name: ListSearchIndexWorkspaceIssueSizes :many
-- The sizes ListSearchIndexIssueSizes reports, for every issue of the
-- workspace at once (in no particular order): the workspace's live comments
-- are read in one pass and grouped by issue, instead of one lookup per issue.
-- Only lengths leave each scan (OFFSET 0 keeps them from being flattened
-- away), so the grouping never holds a body.
SELECT i.id, i.number, i.project_id, i.text_bytes, i.field_bytes,
       COALESCE(c.comment_count, 0)::bigint AS comment_count,
       COALESCE(c.comment_bytes, 0)::bigint AS comment_bytes
FROM (
    SELECT iss.id, iss.number, iss.project_id,
           (octet_length(iss.title) + COALESCE(octet_length(iss.description), 0))::bigint AS text_bytes,
           (COALESCE(pg_column_size(iss.metadata), 0) + COALESCE(pg_column_size(iss.properties), 0))::bigint AS field_bytes
    FROM issue iss
    WHERE iss.workspace_id = @workspace_id
    OFFSET 0
) i
LEFT JOIN (
    SELECT issue_id, count(*)::bigint AS comment_count, sum(len)::bigint AS comment_bytes
    FROM (
        SELECT cm.issue_id, octet_length(cm.content) AS len
        FROM comment cm
        WHERE cm.workspace_id = @workspace_id AND cm.deleted_at IS NULL
        OFFSET 0
    ) cl
    GROUP BY issue_id
) c ON c.issue_id = i.id;

-- name: ListSearchIndexIssuesByIDs :many
SELECT * FROM issue
WHERE workspace_id = @workspace_id AND id = ANY(@ids::uuid[]);

-- name: ListSearchIndexCommentsByIssues :many
SELECT id, issue_id, content, created_at
FROM comment
WHERE workspace_id = @workspace_id
  AND issue_id = ANY(@issue_ids::uuid[])
  AND deleted_at IS NULL;

-- name: ListSearchIndexCommentsByIDs :many
-- Tombstoned comments are returned so the caller can report them as deleted.
SELECT id, issue_id, content, created_at, deleted_at
FROM comment
WHERE workspace_id = @workspace_id AND id = ANY(@ids::uuid[]);

-- name: ListSearchIndexProjects :many
SELECT * FROM project
WHERE workspace_id = @workspace_id
ORDER BY id;

-- name: ListSearchIndexProjectsByIDs :many
SELECT * FROM project
WHERE workspace_id = @workspace_id AND id = ANY(@ids::uuid[]);

-- name: SearchIndexCursorExpired :one
-- True when the client must rebuild instead of catching up from the cursor.
--
-- Retention pruning may have removed a change the client has not seen yet: a
-- pruned xid at or above the since snapshot's xmin could be one it has not
-- consumed.
--
-- Or the cursor is ahead of this database: its newest snapshot (the target
-- while a catch-up spans pages, else since) has an xmax above the current
-- one, which only grows on one database. Such a cursor was issued under
-- transaction ids this database does not share: before a logical dump was
-- restored into it, or on a timeline that a point-in-time recovery or a
-- failover dropped. Its xids say nothing about this database's changes.
--
-- Every stored xid that a committed write left here is below the current
-- snapshot's xmax, so a prune mark at or above it came over in a logical
-- dump from a database further along in xids. It is ignored rather than
-- rejecting every cursor this database issues; the prune job resets it
-- (ResetSearchIndexPruneMarkAhead).
SELECT (
    pg_snapshot_xmax((@newest_snapshot::text)::pg_snapshot) > pg_snapshot_xmax(pg_current_snapshot())
    OR EXISTS (
        SELECT 1 FROM search_index_prune_mark
        WHERE singleton
          AND pruned_through_xid >= pg_snapshot_xmin((@since_snapshot::text)::pg_snapshot)
          AND pruned_through_xid < pg_snapshot_xmax(pg_current_snapshot())
    )
)::bool AS expired;

-- name: ListSearchIndexChanges :many
-- Changes committed in the target snapshot but not in the since snapshot, in
-- keyset order. An entity rewritten after the target snapshot carries a newer
-- xid, drops out of this range, and is returned by the next catch-up instead.
--
-- An xid is missing from the since snapshot exactly when it is at or above the
-- snapshot's xmax or is one of its in-progress xids (pg_snapshot_xip, always
-- below xmax). The query reads three disjoint parts, each a direct index seek:
-- the rest of the keyset's own xid, later xids from xmax up, and later
-- in-progress xids. A catch-up so skips [xmin, xmax), which the caller has
-- already consumed and which spans every xid assigned while the oldest open
-- transaction ran, and a page that ends inside one xid's changes resumes
-- where it stopped.
--
-- No part compares (change_xid, entity_type, entity_id) as one row: btree
-- would start the scan at that row's bound rather than at the change_xid
-- bound, and a first page, whose keyset starts at zero, would walk every
-- change the workspace has ever logged.
--
-- stored_bytes sizes the entity's text so the caller can cut the page before
-- reading any body: octet_length reads the stored length without
-- decompressing TOAST, and jsonb columns count their stored size. A deleted
-- entity counts zero.
SELECT c.entity_type, c.entity_id, c.change_xid::text AS change_xid,
       COALESCE(CASE c.entity_type
           WHEN 'issue' THEN (
               SELECT octet_length(i.title) + COALESCE(octet_length(i.description), 0)
                    + COALESCE(pg_column_size(i.metadata), 0) + COALESCE(pg_column_size(i.properties), 0)
               FROM issue i WHERE i.id = c.entity_id AND i.workspace_id = c.workspace_id)
           WHEN 'comment' THEN (
               SELECT octet_length(cm.content)
               FROM comment cm WHERE cm.id = c.entity_id AND cm.workspace_id = c.workspace_id)
           WHEN 'project' THEN (
               SELECT octet_length(p.title) + COALESCE(octet_length(p.description), 0)
               FROM project p WHERE p.id = c.entity_id AND p.workspace_id = c.workspace_id)
       END, 0)::bigint AS stored_bytes
FROM (
    (SELECT sic.workspace_id, sic.entity_type, sic.entity_id, sic.change_xid
     FROM search_index_change sic
     WHERE sic.workspace_id = @workspace_id
       AND sic.change_xid = (@after_xid::text)::xid8
       AND (sic.entity_type, sic.entity_id) > (@after_type::text, @after_id::uuid)
       AND NOT pg_visible_in_snapshot((@after_xid::text)::xid8, (@since_snapshot::text)::pg_snapshot)
       AND pg_visible_in_snapshot((@after_xid::text)::xid8, (@target_snapshot::text)::pg_snapshot)
     ORDER BY sic.change_xid, sic.entity_type, sic.entity_id
     LIMIT @page_limit)
    UNION ALL
    (SELECT sic.workspace_id, sic.entity_type, sic.entity_id, sic.change_xid
     FROM search_index_change sic
     WHERE sic.workspace_id = @workspace_id
       AND sic.change_xid > (@after_xid::text)::xid8
       AND sic.change_xid >= pg_snapshot_xmax((@since_snapshot::text)::pg_snapshot)
       AND sic.change_xid < pg_snapshot_xmax((@target_snapshot::text)::pg_snapshot)
       AND pg_visible_in_snapshot(sic.change_xid, (@target_snapshot::text)::pg_snapshot)
     ORDER BY sic.change_xid, sic.entity_type, sic.entity_id
     LIMIT @page_limit)
    UNION ALL
    (SELECT sic.workspace_id, sic.entity_type, sic.entity_id, sic.change_xid
     FROM search_index_change sic
     WHERE sic.workspace_id = @workspace_id
       AND sic.change_xid = ANY(ARRAY(
           SELECT xip.x FROM pg_snapshot_xip((@since_snapshot::text)::pg_snapshot) AS xip(x)
           WHERE xip.x > (@after_xid::text)::xid8
             AND pg_visible_in_snapshot(xip.x, (@target_snapshot::text)::pg_snapshot)))
     ORDER BY sic.change_xid, sic.entity_type, sic.entity_id
     LIMIT @page_limit)
) c
ORDER BY c.change_xid, c.entity_type, c.entity_id
LIMIT @page_limit;

-- name: PruneSearchIndexChanges :one
-- Deletes one bounded batch of rows older than the cutoff and raises the prune
-- mark to the highest xid removed, in the same statement. A row whose xid is
-- at or above the current snapshot's xmax came over in a logical dump (see
-- SearchIndexCursorExpired): every snapshot this database issues already
-- includes its change, so removing it raises nothing. Raising the mark to it
-- would expire every cursor until this database's xids pass it.
WITH doomed AS (
    SELECT sic.entity_type, sic.entity_id
    FROM search_index_change sic
    WHERE sic.changed_at < @cutoff
    ORDER BY sic.changed_at
    LIMIT @batch_size
    FOR UPDATE SKIP LOCKED
), deleted AS (
    DELETE FROM search_index_change c
    USING doomed d
    WHERE c.entity_type = d.entity_type
      AND c.entity_id = d.entity_id
      AND c.changed_at < @cutoff
    RETURNING c.change_xid
), marked AS (
    INSERT INTO search_index_prune_mark (singleton, pruned_through_xid)
    SELECT TRUE, deleted.change_xid FROM deleted
    WHERE deleted.change_xid < pg_snapshot_xmax(pg_current_snapshot())
    ORDER BY deleted.change_xid DESC LIMIT 1
    ON CONFLICT (singleton) DO UPDATE
        SET pruned_through_xid = GREATEST(search_index_prune_mark.pruned_through_xid, EXCLUDED.pruned_through_xid)
    RETURNING 1
)
SELECT count(*)::bigint AS deleted_count FROM deleted;

-- name: ResetSearchIndexPruneMarkAhead :execrows
-- Resets a prune mark at or above the current snapshot's xmax, which came
-- over in a logical dump (see SearchIndexCursorExpired). While it stood,
-- GREATEST kept it over every xid this database pruned, so which ones is
-- unknown. They all committed before the oldest transaction still running,
-- so the mark becomes the xid just below the current snapshot's xmin: every
-- cursor issued before that transaction began rebuilds once, a cursor issued
-- now does not, and pruning is recorded again.
UPDATE search_index_prune_mark
SET pruned_through_xid = (pg_snapshot_xmin(pg_current_snapshot())::text::numeric - 1)::text::xid8
WHERE singleton
  AND pruned_through_xid >= pg_snapshot_xmax(pg_current_snapshot());

-- name: DeleteWorkspaceSearchIndexChanges :exec
DELETE FROM search_index_change WHERE workspace_id = $1;

-- name: MarkSearchAccessChanged :exec
-- Records that this transaction changed what the user can see in the
-- workspace without rewriting the content (MUL-9420), so local search copies
-- built before it are rebuilt.
INSERT INTO member_search_access (workspace_id, user_id, changed_xid, changed_at)
VALUES (@workspace_id, @user_id, pg_current_xact_id(), now())
ON CONFLICT (workspace_id, user_id) DO UPDATE
    SET changed_xid = EXCLUDED.changed_xid,
        changed_at = EXCLUDED.changed_at;

-- name: SearchAccessChangedAfter :one
-- Whether the user's access in the workspace was changed by a transaction the
-- since snapshot does not include.
SELECT EXISTS (
    SELECT 1 FROM member_search_access
    WHERE workspace_id = @workspace_id
      AND user_id = @user_id
      AND NOT pg_visible_in_snapshot(changed_xid, (@since_snapshot::text)::pg_snapshot)
      -- A marker at or above the current snapshot's xmax came over in a
      -- logical dump (see SearchIndexCursorExpired); every snapshot this
      -- database issues already reflects the change it records.
      AND changed_xid < pg_snapshot_xmax(pg_current_snapshot())
)::bool AS changed;

-- name: DeleteWorkspaceMemberSearchAccess :exec
DELETE FROM member_search_access WHERE workspace_id = $1;
