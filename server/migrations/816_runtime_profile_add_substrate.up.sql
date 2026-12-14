-- admit the cloud-only "substrate" protocol
-- family. It is profile-addressable but has no local CLI backend — a
-- server-side bridge claims its runs over the daemon HTTP boundary, so the
-- instance is registered with runtime_mode "cloud" (the qoder-runtime
-- precedent). agent.SupportedTypes is unchanged: no local backend exists to
-- construct.
--
-- Expand the current whitelist without scanning historical rows. Replacing
-- both parts in one ALTER keeps the constraint present atomically. NOT VALID
-- keeps the change non-blocking; a later migration may validate it.
--
-- Downgrade note: the down migration refuses to run while substrate rows
-- survive (DO-block exception). The restored pre-683 whitelist is enforced on
-- every later INSERT/UPDATE — NOT VALID only exempts rows existing at
-- creation time — so a surviving substrate profile would freeze its rename,
-- description edit and enable/disable.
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
        'amp',
        'substrate'
    )) NOT VALID;
