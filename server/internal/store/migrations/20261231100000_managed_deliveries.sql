-- +goose Up
CREATE TABLE managed_targets (
  id           bigserial PRIMARY KEY,
  kind         text NOT NULL CHECK (kind IN ('prometheus_rules','alertmanager')),
  device_id    bigint NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  auto_approve boolean NOT NULL DEFAULT false,
  enabled      boolean NOT NULL DEFAULT true,
  created_by   text NOT NULL,
  created_at   timestamptz NOT NULL DEFAULT now(),
  updated_by   text NOT NULL,
  updated_at   timestamptz NOT NULL DEFAULT now(),
  UNIQUE (kind, device_id)
);

CREATE TABLE managed_deliveries (
  id              bigserial PRIMARY KEY,
  target_id       bigint NOT NULL REFERENCES managed_targets(id) ON DELETE CASCADE,
  sha256          text NOT NULL,
  size            integer NOT NULL,
  sealed          bytea, -- secrets.Box, purpose "managed.delivery"; cleared when the delivery ends
  status          text NOT NULL CHECK (status IN ('pending','approved','running','applied','failed','rejected','superseded')),
  "trigger"       text NOT NULL CHECK ("trigger" IN ('change','manual')),
  requested_by    text NOT NULL,
  requested_at    timestamptz NOT NULL DEFAULT now(),
  decided_by      text NOT NULL DEFAULT '',
  decided_at      timestamptz,
  decision_note   text NOT NULL DEFAULT '',
  auto_approved   boolean NOT NULL DEFAULT false,
  self_approval   boolean NOT NULL DEFAULT false,
  result_code     text NOT NULL DEFAULT '',
  result_message  text NOT NULL DEFAULT '',
  previous_sha256 text NOT NULL DEFAULT '',
  finished_at     timestamptz
);

CREATE INDEX managed_deliveries_target ON managed_deliveries (target_id, id DESC);
CREATE INDEX managed_deliveries_open ON managed_deliveries (target_id) WHERE status IN ('pending','approved','running');

-- +goose Down
DROP TABLE managed_deliveries;
DROP TABLE managed_targets;
