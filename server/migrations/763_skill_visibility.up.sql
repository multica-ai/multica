-- Who may view a skill (MUL-6205). 'workspace' is every member, as before.
-- 'members' is the members listed in visible_to plus the skill's creator and
-- workspace owners/admins. Agents bound to the skill keep loading it either
-- way: visibility governs who can read it through the API, not execution.
ALTER TABLE skill
    ADD COLUMN IF NOT EXISTS visibility TEXT NOT NULL DEFAULT 'workspace'
        CHECK (visibility IN ('workspace', 'members')),
    ADD COLUMN IF NOT EXISTS visible_to UUID[] NOT NULL DEFAULT '{}';

COMMENT ON COLUMN skill.visibility IS
    'workspace: every member may view the skill. members: only visible_to, the creator and workspace owners/admins.';
COMMENT ON COLUMN skill.visible_to IS
    'User ids granted view access when visibility = members; never includes the creator, empty for workspace. Pruned when a member leaves the workspace.';
