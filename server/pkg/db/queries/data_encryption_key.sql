-- Shared data encryption keys (migration 760). The key service adds rows;
-- the server only reads them.

-- name: ListDataEncryptionKeys :many
-- Every data key, oldest first. The table only ever holds a handful of rows.
SELECT id, wrapped_key FROM data_encryption_key ORDER BY id;

-- name: CountDataEncryptionKeys :one
SELECT COUNT(*)::bigint FROM data_encryption_key;
