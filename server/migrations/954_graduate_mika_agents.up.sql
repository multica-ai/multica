-- Data migration marker: cmd/migrate runs mikamigration.Hook as a pre-migration
-- hook before recording this version. The hook graduates all legacy Mika agents
-- (kind='user', system_key='mika') into ordinary user agents in short
-- primary-key batches, materializing their Chief of Staff instructions into
-- agent.instructions and clearing system_key, then runs an independent
-- message_kind drain pass to delete hidden onboarding_kickoff rows and convert
-- onboarding_opening rows to ordinary 'message' rows.
SELECT 1;
