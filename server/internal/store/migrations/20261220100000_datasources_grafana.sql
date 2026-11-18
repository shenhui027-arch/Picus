-- +goose Up
-- Prometheus, Loki and Tempo may be reached through Grafana's data source proxy instead of their own
-- address: grafana_uid names the Grafana data source; name, type and organization are what Grafana
-- reported when it was chosen, kept for labels and Explore links. An empty uid is a direct address.
ALTER TABLE datasources
    ADD COLUMN grafana_uid text NOT NULL DEFAULT '',
    ADD COLUMN grafana_name text NOT NULL DEFAULT '',
    ADD COLUMN grafana_type text NOT NULL DEFAULT '',
    ADD COLUMN grafana_org_id bigint NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE datasources
    DROP COLUMN grafana_uid,
    DROP COLUMN grafana_name,
    DROP COLUMN grafana_type,
    DROP COLUMN grafana_org_id;
