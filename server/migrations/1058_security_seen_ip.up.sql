-- First/last time a user was seen from an address, per workspace (MUL-10297).
--
-- ip_key is the exact address for IPv4 and the /64 prefix for IPv6, so a
-- privacy-rotating IPv6 client does not look like a new location on every
-- request. Account-level sightings (sign-ins) use the all-zero UUID as
-- workspace_id so the primary key stays a plain composite key.
--
-- No foreign keys; rows for a deleted user or workspace are harmless and are
-- removed with the account or workspace teardown.
--
-- A server that connects as a role other than the owner (migration 1055)
-- also needs, once this migration has run:
--   GRANT SELECT, INSERT, UPDATE, DELETE ON security_seen_ip TO <role>;
-- Without it, address checks fail, and with them every audit write that
-- consults the history (tokens, runtimes, agent runs, env reveals).
CREATE TABLE IF NOT EXISTS security_seen_ip (
    user_id       UUID NOT NULL,
    workspace_id  UUID NOT NULL,
    ip_key        TEXT NOT NULL,
    first_seen_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, workspace_id, ip_key)
);
