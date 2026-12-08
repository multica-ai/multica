-- Project folders nest (MUL-10778): parent_id is the folder a folder sits in,
-- NULL at the top level. No foreign key (repo rule): moves reject cycles and
-- deleting a folder moves its subfolders up in the same transaction. Clients
-- treat a parent_id they cannot resolve as the top level.
--
-- Names become unique among a folder's siblings instead of across the
-- workspace: the new index is built in 784 and the old one dropped in 785.
ALTER TABLE project_folder ADD COLUMN IF NOT EXISTS parent_id UUID;
