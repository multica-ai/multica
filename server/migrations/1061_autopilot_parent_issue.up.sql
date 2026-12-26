-- Keep the configured id even if the issue is deleted. Dispatch must fail
-- closed until a writer explicitly clears or replaces a missing parent.
ALTER TABLE autopilot ADD COLUMN parent_issue_id uuid;
