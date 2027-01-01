-- Remove the persisted active-bridge binding. The runtime-side gates that
-- read it (heartbeat flip gate, claim and reclaim fences) ship in the same
-- change; after this downgrade the registration-time fence alone enforces
-- the single-active-bridge invariant, as before the fence was introduced.
ALTER TABLE runtime_profile DROP COLUMN IF EXISTS active_daemon_id;
