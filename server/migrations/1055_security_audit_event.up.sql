-- Security audit trail (MUL-10297).
--
-- One row per security-relevant action: sign-ins, credential changes,
-- membership and role changes, runtime registration, agent configuration
-- changes and agent invocations. Rows are written by the API server through
-- internal/securityaudit. workspace_id is NULL for account-level rows.
--
-- details holds key names, prefixes, counts and similar metadata only. Secret
-- values are never written to this table.
--
-- No foreign keys: the trail must outlive the workspace, user, agent or
-- runtime it describes, until the retention job removes it.
CREATE TABLE IF NOT EXISTS security_audit_event (
    id              UUID PRIMARY KEY,
    occurred_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    workspace_id    UUID,
    actor_type      TEXT NOT NULL CHECK (actor_type IN ('member', 'agent', 'system', 'anonymous')),
    actor_id        UUID,
    actor_email     TEXT,
    credential_type TEXT,
    credential_ref  TEXT,
    action          TEXT NOT NULL,
    target_type     TEXT,
    target_id       TEXT,
    target_label    TEXT,
    outcome         TEXT NOT NULL DEFAULT 'success' CHECK (outcome IN ('success', 'failure', 'denied')),
    severity        TEXT NOT NULL DEFAULT 'info' CHECK (severity IN ('info', 'medium', 'high')),
    client_ip       INET,
    remote_addr     INET,
    user_agent      TEXT,
    client_platform TEXT,
    client_version  TEXT,
    request_id      TEXT,
    details         JSONB NOT NULL DEFAULT '{}'::jsonb
);

COMMENT ON TABLE security_audit_event IS
    'Append-only security audit trail. Rows are removed or anonymized only by security_audit_prune, security_audit_forget_user and the account deletion trigger.';

-- Retention lives in the database, not in server configuration, so the
-- append-only guard can hold the pruning path to it: rows younger than
-- retention_days cannot be deleted by anyone but the table owner disabling
-- the guard. Change it as the owner:
--   UPDATE security_audit_policy SET retention_days = 180;
CREATE TABLE IF NOT EXISTS security_audit_policy (
    id             BOOLEAN PRIMARY KEY DEFAULT true CHECK (id),
    retention_days INTEGER NOT NULL DEFAULT 365 CHECK (retention_days >= 30)
);
INSERT INTO security_audit_policy (id) VALUES (true) ON CONFLICT (id) DO NOTHING;

-- The retention in force; 365 days if the policy row is missing.
CREATE OR REPLACE FUNCTION security_audit_retention() RETURNS interval AS $$
    SELECT make_interval(days => GREATEST(30, COALESCE(
        (SELECT p.retention_days FROM security_audit_policy p WHERE p.id), 365)));
$$ LANGUAGE sql STABLE;

-- Whether the current role has the privileges of the owner of table rel:
-- the owner itself, a superuser, or code running inside one of the SECURITY
-- DEFINER maintenance functions below.
CREATE OR REPLACE FUNCTION security_audit_is_owner(rel regclass) RETURNS boolean AS $$
    SELECT pg_has_role(current_user, c.relowner, 'USAGE') FROM pg_class c WHERE c.oid = rel;
$$ LANGUAGE sql STABLE;

-- Append-only guard. TRUNCATE is always rejected. UPDATE and DELETE are
-- rejected unless they run with the table owner's privileges AND with
-- multica.audit_maintenance = 'on', which is how the maintenance functions
-- below run. A role that merely holds UPDATE/DELETE on the table can change
-- nothing; the owner (who could disable this trigger anyway) is held to the
-- shape maintenance needs, so a stray statement cannot rewrite evidence:
--
--   * DELETE only of rows older than the retention policy;
--   * UPDATE only clearing personal snapshots: actor_email, user_agent and
--     target_label may become NULL and the invitee_email key may be removed
--     from details; every other column and details key stays as it was.
CREATE OR REPLACE FUNCTION security_audit_event_append_only() RETURNS trigger AS $$
BEGIN
    IF TG_OP = 'TRUNCATE'
       OR current_setting('multica.audit_maintenance', true) IS DISTINCT FROM 'on'
       OR NOT security_audit_is_owner(TG_RELID) THEN
        RAISE EXCEPTION 'security_audit_event is append-only';
    END IF;
    IF TG_OP = 'DELETE' THEN
        IF OLD.occurred_at >= now() - security_audit_retention() THEN
            RAISE EXCEPTION 'security_audit_event: only rows older than the retention policy can be pruned';
        END IF;
        RETURN OLD;
    END IF;
    IF NEW.id IS DISTINCT FROM OLD.id
       OR NEW.occurred_at IS DISTINCT FROM OLD.occurred_at
       OR NEW.workspace_id IS DISTINCT FROM OLD.workspace_id
       OR NEW.actor_type IS DISTINCT FROM OLD.actor_type
       OR NEW.actor_id IS DISTINCT FROM OLD.actor_id
       OR NEW.credential_type IS DISTINCT FROM OLD.credential_type
       OR NEW.credential_ref IS DISTINCT FROM OLD.credential_ref
       OR NEW.action IS DISTINCT FROM OLD.action
       OR NEW.target_type IS DISTINCT FROM OLD.target_type
       OR NEW.target_id IS DISTINCT FROM OLD.target_id
       OR NEW.outcome IS DISTINCT FROM OLD.outcome
       OR NEW.severity IS DISTINCT FROM OLD.severity
       OR NEW.client_ip IS DISTINCT FROM OLD.client_ip
       OR NEW.remote_addr IS DISTINCT FROM OLD.remote_addr
       OR NEW.client_platform IS DISTINCT FROM OLD.client_platform
       OR NEW.client_version IS DISTINCT FROM OLD.client_version
       OR NEW.request_id IS DISTINCT FROM OLD.request_id
       OR (NEW.actor_email IS NOT NULL AND NEW.actor_email IS DISTINCT FROM OLD.actor_email)
       OR (NEW.user_agent IS NOT NULL AND NEW.user_agent IS DISTINCT FROM OLD.user_agent)
       OR (NEW.target_label IS NOT NULL AND NEW.target_label IS DISTINCT FROM OLD.target_label)
       OR (NEW.details - 'invitee_email') IS DISTINCT FROM (OLD.details - 'invitee_email')
       OR (NEW.details ? 'invitee_email'
           AND NEW.details -> 'invitee_email' IS DISTINCT FROM OLD.details -> 'invitee_email') THEN
        RAISE EXCEPTION 'security_audit_event: maintenance may only clear personal snapshots';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS security_audit_event_no_update_delete ON security_audit_event;
CREATE TRIGGER security_audit_event_no_update_delete
    BEFORE UPDATE OR DELETE ON security_audit_event
    FOR EACH ROW EXECUTE FUNCTION security_audit_event_append_only();

DROP TRIGGER IF EXISTS security_audit_event_no_truncate ON security_audit_event;
CREATE TRIGGER security_audit_event_no_truncate
    BEFORE TRUNCATE ON security_audit_event
    FOR EACH STATEMENT EXECUTE FUNCTION security_audit_event_append_only();

-- Only the owner changes the retention policy.
CREATE OR REPLACE FUNCTION security_audit_policy_owner_only() RETURNS trigger AS $$
BEGIN
    IF NOT security_audit_is_owner(TG_RELID) THEN
        RAISE EXCEPTION 'security_audit_policy can only be changed by its owner';
    END IF;
    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS security_audit_policy_owner_only ON security_audit_policy;
CREATE TRIGGER security_audit_policy_owner_only
    BEFORE INSERT OR UPDATE OR DELETE ON security_audit_policy
    FOR EACH ROW EXECUTE FUNCTION security_audit_policy_owner_only();

DROP TRIGGER IF EXISTS security_audit_policy_no_truncate ON security_audit_policy;
CREATE TRIGGER security_audit_policy_no_truncate
    BEFORE TRUNCATE ON security_audit_policy
    FOR EACH STATEMENT EXECUTE FUNCTION security_audit_policy_owner_only();

-- Maintenance entry points. They run as the table owner (SECURITY DEFINER),
-- so the server can keep the trail tidy without holding UPDATE or DELETE on
-- it, and each one decides its own scope instead of trusting its caller.

-- Retention: deletes up to batch_size rows older than the policy. Ids are
-- uuidv7, so the id bound walks the primary key; the occurred_at check keeps
-- the delete exact.
CREATE OR REPLACE FUNCTION security_audit_prune(batch_size integer) RETURNS bigint
SECURITY DEFINER SET multica.audit_maintenance = 'on' AS $$
DECLARE
    cutoff    timestamptz := now() - security_audit_retention();
    ms_hex    text := lpad(to_hex(floor(extract(epoch FROM cutoff) * 1000)::bigint), 12, '0');
    cutoff_id uuid := (substr(ms_hex, 1, 8) || '-' || substr(ms_hex, 9, 4) || '-7000-8000-000000000000')::uuid;
    deleted   bigint;
BEGIN
    DELETE FROM security_audit_event
    WHERE id IN (
        SELECT s.id FROM security_audit_event s
        WHERE s.id < cutoff_id AND s.occurred_at < cutoff
        ORDER BY s.id
        LIMIT batch_size
    );
    GET DIAGNOSTICS deleted = ROW_COUNT;
    RETURN deleted;
END;
$$ LANGUAGE plpgsql;

-- Account deletion cleanup: clears the personal snapshots of a deleted
-- account's rows and of rows about it, keeping the ids. Rows it acted in
-- lose its email and user agent; rows naming it as the target (member
-- events, invitations it accepted) lose the email label. Refused unless the
-- account is deleted.
CREATE OR REPLACE FUNCTION security_audit_forget_user(p_user uuid) RETURNS bigint
SECURITY DEFINER SET multica.audit_maintenance = 'on' AS $$
DECLARE
    cleared bigint;
BEGIN
    IF NOT EXISTS (SELECT 1 FROM "user" u WHERE u.id = p_user AND u.deleted_at IS NOT NULL) THEN
        RAISE EXCEPTION 'security_audit_forget_user: the account is not deleted';
    END IF;
    UPDATE security_audit_event
    SET actor_email = CASE WHEN actor_id = p_user THEN NULL ELSE actor_email END,
        user_agent = CASE WHEN actor_id = p_user THEN NULL ELSE user_agent END,
        target_label = CASE
            WHEN (target_type = 'member' AND target_id = p_user::text)
              OR details->>'user_id' = p_user::text
            THEN NULL ELSE target_label END,
        details = CASE
            WHEN details->>'user_id' = p_user::text
            THEN details - 'invitee_email' ELSE details END
    WHERE (
            actor_id = p_user
            OR (target_type = 'member' AND target_id = p_user::text)
            OR details->>'user_id' = p_user::text
        )
      AND (actor_email IS NOT NULL OR user_agent IS NOT NULL OR target_label IS NOT NULL OR details ? 'invitee_email');
    GET DIAGNOSTICS cleared = ROW_COUNT;
    RETURN cleared;
END;
$$ LANGUAGE plpgsql;

-- Account deletion: clears every snapshot of the address the account had,
-- including sign-in attempts made before the account existed (with their user
-- agent) and invitations sent to it. It runs as a trigger, in the statement
-- that deletes the account, because that is the only moment the row still
-- says which address was its own: nothing passes an address in, so deleting
-- one account cannot clear another's.
CREATE OR REPLACE FUNCTION security_audit_user_deleted() RETURNS trigger
SECURITY DEFINER SET multica.audit_maintenance = 'on' AS $$
DECLARE
    addr text := lower(btrim(OLD.email));
BEGIN
    IF addr <> '' THEN
        UPDATE security_audit_event
        SET actor_email = CASE WHEN lower(actor_email) = addr THEN NULL ELSE actor_email END,
            user_agent = CASE WHEN lower(actor_email) = addr THEN NULL ELSE user_agent END,
            target_label = CASE WHEN lower(target_label) = addr THEN NULL ELSE target_label END,
            details = CASE WHEN lower(details->>'invitee_email') = addr THEN details - 'invitee_email' ELSE details END
        WHERE lower(actor_email) = addr
           OR lower(target_label) = addr
           OR lower(details->>'invitee_email') = addr;
    END IF;
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

-- A SECURITY DEFINER function must not resolve names through a search path
-- its caller controls (a temporary table named "user" would otherwise
-- answer the deletion checks), so pin it to this schema, temporary schema
-- last. The guards are pinned too: they look the owner check up by name.
DO $$
DECLARE
    fn text;
BEGIN
    FOREACH fn IN ARRAY ARRAY[
        'security_audit_prune(integer)',
        'security_audit_forget_user(uuid)',
        'security_audit_user_deleted()',
        'security_audit_event_append_only()',
        'security_audit_policy_owner_only()',
        'security_audit_retention()',
        'security_audit_is_owner(regclass)'
    ] LOOP
        EXECUTE format('ALTER FUNCTION %s SET search_path = %I, pg_catalog, pg_temp', fn, current_schema());
    END LOOP;
END;
$$;

-- Functions are executable by PUBLIC unless revoked. Only the owner may run
-- maintenance; a server that connects as another role is granted exactly
-- what it needs:
--   GRANT SELECT, INSERT ON security_audit_event TO <role>;
--   GRANT SELECT ON security_audit_policy TO <role>;
--   GRANT EXECUTE ON FUNCTION security_audit_prune(integer),
--       security_audit_forget_user(uuid) TO <role>;
-- and, for the address history, the grant in migration 1058.
-- Migrations still have to run as the owner. The container entrypoint runs
-- them and the server on one DATABASE_URL, so such a deployment runs
-- "migrate up" separately and starts the server binary directly.
-- Running the server as a role that does not own these tables keeps the
-- trail out of its reach beyond what the functions above allow.
REVOKE UPDATE, DELETE, TRUNCATE ON security_audit_event FROM PUBLIC;
REVOKE INSERT, UPDATE, DELETE, TRUNCATE ON security_audit_policy FROM PUBLIC;
REVOKE EXECUTE ON FUNCTION
    security_audit_prune(integer),
    security_audit_forget_user(uuid),
    security_audit_user_deleted()
FROM PUBLIC;

-- Last, because it takes a lock on "user" until the migration commits.
DROP TRIGGER IF EXISTS security_audit_user_deleted ON "user";
CREATE TRIGGER security_audit_user_deleted
    AFTER UPDATE OF deleted_at ON "user"
    FOR EACH ROW
    WHEN (OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL)
    EXECUTE FUNCTION security_audit_user_deleted();
