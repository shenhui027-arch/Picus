-- +goose Up
CREATE TABLE alertmanager_residual (
    id         BIGSERIAL PRIMARY KEY,
    sealed     BYTEA NOT NULL,
    report     JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_by TEXT NOT NULL
);

-- +goose Down
DROP TABLE alertmanager_residual;
