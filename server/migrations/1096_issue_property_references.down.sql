-- Archived definitions still own values in issue.properties.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM issue_property WHERE type IN ('issue', 'multi_issue')) THEN
        RAISE EXCEPTION 'cannot roll back 1096 while issue reference properties exist'
            USING HINT = 'Convert the definitions and their issue values to a previous type before retrying.';
    END IF;
END
$$;

ALTER TABLE issue_property DROP CONSTRAINT IF EXISTS issue_property_type_check;
ALTER TABLE issue_property ADD CONSTRAINT issue_property_type_check
    CHECK (type IN ('text', 'number', 'select', 'multi_select', 'date', 'checkbox', 'url', 'actor', 'multi_actor', 'multi_text', 'multi_url')) NOT VALID;
ALTER TABLE issue_property VALIDATE CONSTRAINT issue_property_type_check;
