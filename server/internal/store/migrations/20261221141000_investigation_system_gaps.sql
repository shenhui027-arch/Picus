-- +goose Up
-- What the platform itself adds to a report's gaps, as codes with their params the console words;
-- gaps keeps only what the model wrote. Reports written before this keep those sentences in gaps.
ALTER TABLE investigation_reports ADD COLUMN system_gaps JSONB NOT NULL DEFAULT '[]';
-- A judgment the platform recorded for a member the model did not account for has a code instead
-- of a reason in words; reason keeps only what the model wrote.
ALTER TABLE investigation_related ADD COLUMN reason_code TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE investigation_related DROP COLUMN reason_code;
ALTER TABLE investigation_reports DROP COLUMN system_gaps;
