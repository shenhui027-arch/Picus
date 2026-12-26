-- +goose Up
ALTER TABLE config_proposals
    DROP CONSTRAINT config_proposals_status_check,
    ADD CONSTRAINT config_proposals_status_check
        CHECK (status IN ('pending','approved','rejected','applied','failed','uncertain')),
    ADD COLUMN base_version integer CHECK (base_version >= 0),
    ADD COLUMN submitter_evidence jsonb NOT NULL DEFAULT '{}',
    ADD COLUMN execution_id uuid UNIQUE,
    ADD COLUMN execution_started_at timestamptz,
    ADD COLUMN receipt text NOT NULL DEFAULT '',
    ADD COLUMN conflict jsonb;

-- Older rows have no trustworthy provenance or submission-time version. Preserve
-- the original material, but never present it as server-verified evidence.
UPDATE config_proposals
SET submitter_evidence = jsonb_build_object('validation', validation, 'backtest', backtest),
    validation = '{}', backtest = '{}'
WHERE validation <> '{}' OR backtest <> '{}';

-- A receipt must commit in the very same transaction as its catalog history.
ALTER TABLE catalog_versions ADD COLUMN proposal_execution_id uuid;
CREATE UNIQUE INDEX catalog_versions_proposal_execution
    ON catalog_versions (proposal_execution_id) WHERE proposal_execution_id IS NOT NULL;

-- +goose Down
-- Wait for in-flight submissions before testing whether their execution state can be dropped.
LOCK TABLE config_proposals IN ACCESS EXCLUSIVE MODE;
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM config_proposals WHERE status IN ('pending','approved','uncertain')) THEN
        RAISE EXCEPTION 'Resolve outstanding configuration proposals before downgrade (pending, approved or uncertain).';
    END IF;
END $$;
-- +goose StatementEnd
-- Only legacy records lack the server stamp. Restore their original reports
-- byte-for-byte in jsonb terms without replacing any newer verified report.
UPDATE config_proposals
SET validation = submitter_evidence->'validation', backtest = submitter_evidence->'backtest'
WHERE validation = '{}' AND backtest = '{}'
  AND submitter_evidence ? 'validation' AND submitter_evidence ? 'backtest';
ALTER TABLE catalog_versions DROP COLUMN proposal_execution_id;
ALTER TABLE config_proposals
    DROP CONSTRAINT config_proposals_status_check,
    ADD CONSTRAINT config_proposals_status_check
        CHECK (status IN ('pending','approved','rejected','applied','failed')),
    DROP COLUMN base_version, DROP COLUMN submitter_evidence,
    DROP COLUMN execution_id, DROP COLUMN execution_started_at,
    DROP COLUMN receipt, DROP COLUMN conflict;
