-- +goose Up
ALTER TABLE managed_deliveries
  DROP CONSTRAINT managed_deliveries_status_check,
  ADD CONSTRAINT managed_deliveries_status_check
    CHECK (status IN ('pending','approved','running','applied','failed','rejected','superseded','cancelled')),
  ADD COLUMN started_before_disable boolean NOT NULL DEFAULT false;

-- +goose Down
UPDATE managed_deliveries SET status = 'rejected' WHERE status = 'cancelled';

ALTER TABLE managed_deliveries
  DROP CONSTRAINT managed_deliveries_status_check,
  ADD CONSTRAINT managed_deliveries_status_check
    CHECK (status IN ('pending','approved','running','applied','failed','rejected','superseded')),
  DROP COLUMN started_before_disable;
