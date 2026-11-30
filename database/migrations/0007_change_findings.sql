-- A change proposal can be a fix for a code quality finding. The finding is
-- copied at request time; finding_check records whether the rules still
-- match the changed file.
ALTER TABLE code_changes
    ADD COLUMN finding       jsonb,
    ADD COLUMN finding_check jsonb;
