-- Shared data encryption keys for application-level encryption at rest.
--
-- Each row holds one 256-bit data key wrapped by AWS KMS. Rows are added by
-- the key management service, never by the API server: the server only reads
-- this table, unwraps the keys with kms:Decrypt and keeps them in memory.
-- Any encrypted column may use these keys; the first user is the agent
-- settings in server/internal/agentsecret. New values are sealed with the key
-- that has the highest id; every sealed value carries the id of the key that
-- sealed it, so older keys stay in the table for as long as any value still
-- uses them.
--
-- Contract for writers (see docs/agent-secret-encryption.md):
--   wrapped_key = CiphertextBlob of kms:GenerateDataKeyWithoutPlaintext
--                 (KeySpec AES_256) under the KMS key the server is pinned to,
--                 with encryption context
--                   multica:purpose = data-encryption-key
--                   multica:key_id  = <id as a decimal string>
--   id          = strictly greater than every existing id
--   rows are never updated or deleted (enforced by the trigger below): every
--   value sealed with a key stays readable for as long as it exists.
CREATE TABLE IF NOT EXISTS data_encryption_key (
    id          INTEGER PRIMARY KEY CHECK (id > 0),
    wrapped_key BYTEA NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

COMMENT ON TABLE data_encryption_key IS
    'KMS-wrapped data keys shared by encrypted columns. Written by the key service only; the newest id seals new values.';

CREATE OR REPLACE FUNCTION data_encryption_key_append_only() RETURNS trigger AS $$
BEGIN
    RAISE EXCEPTION 'data_encryption_key is append-only: keys are never updated or deleted';
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS data_encryption_key_no_update_delete ON data_encryption_key;
CREATE TRIGGER data_encryption_key_no_update_delete
    BEFORE UPDATE OR DELETE ON data_encryption_key
    FOR EACH ROW EXECUTE FUNCTION data_encryption_key_append_only();

DROP TRIGGER IF EXISTS data_encryption_key_no_truncate ON data_encryption_key;
CREATE TRIGGER data_encryption_key_no_truncate
    BEFORE TRUNCATE ON data_encryption_key
    FOR EACH STATEMENT EXECUTE FUNCTION data_encryption_key_append_only();
