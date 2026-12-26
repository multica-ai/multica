-- Remove "substrate" from the runtime_profile protocol_family whitelist
-- before downgrading the daemon.
--
-- Enforced precondition: substrate rows must not survive the downgrade. The
-- pre-683 CHECK whitelist is enforced on every later INSERT/UPDATE even when
-- created NOT VALID (which only exempts rows that already exist at creation
-- time), so a surviving substrate profile would break rename, description
-- edit and enable/disable, and the API delete path would fail on the UPDATE
-- it performs before the DELETE. Fail the migration loudly instead of
-- freezing those rows: the operator deletes substrate profiles (and their
-- runtime instances) explicitly, then re-runs the downgrade.
DO $$
DECLARE
    substrate_rows integer;
BEGIN
    SELECT count(*) INTO substrate_rows
    FROM runtime_profile
    WHERE protocol_family = 'substrate';

    IF substrate_rows > 0 THEN
        RAISE EXCEPTION
            'cannot downgrade 683_runtime_profile_add_substrate: % substrate runtime_profile row(s) still exist; delete them first (this protects rename/description/enable-disable from failing on the restored pre-683 whitelist)',
            substrate_rows;
    END IF;
END
$$;

ALTER TABLE runtime_profile
    DROP CONSTRAINT IF EXISTS runtime_profile_protocol_family_check,
    ADD CONSTRAINT runtime_profile_protocol_family_check
    CHECK (protocol_family IN (
        'claude',
        'codebuddy',
        'codex',
        'copilot',
        'opencode',
        'codearts',
        'openclaw',
        'hermes',
        'pi',
        'cursor',
        'kimi',
        'reasonix',
        'dsh',
        'kiro',
        'antigravity',
        'qoder',
        'qoderclicn',
        'traecli',
        'deveco',
        'grok',
        'qwen',
        'qwenpaw',
        'mcode',
        'muse',
        'dim',
        'zeroclaw',
        'devin',
        'zcode',
        'droid',
        'amp'
    )) NOT VALID;
