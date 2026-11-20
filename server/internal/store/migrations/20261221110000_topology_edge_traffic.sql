-- +goose Up
ALTER TABLE topology_edges ADD COLUMN last_traffic_at TIMESTAMPTZ;
COMMENT ON COLUMN topology_edges.last_traffic_at IS '流量最后一次出现的时刻（数据本身的时间），只有承载流量的关系有。';

UPDATE topology_edges
   SET last_traffic_at = last_seen_at
 WHERE relation IN ('calls', 'depends_on') AND source <> 'manual';

ALTER TABLE topology_presence DROP CONSTRAINT topology_presence_state_check;
ALTER TABLE topology_presence ADD CONSTRAINT topology_presence_state_check
    CHECK (state IN ('online', 'disconnected', 'unknown', 'known_offline', 'pending', 'dormant'));

-- +goose Down
DELETE FROM topology_presence WHERE state IN ('pending', 'dormant');
ALTER TABLE topology_presence DROP CONSTRAINT topology_presence_state_check;
ALTER TABLE topology_presence ADD CONSTRAINT topology_presence_state_check
    CHECK (state IN ('online', 'disconnected', 'unknown', 'known_offline'));

ALTER TABLE topology_edges DROP COLUMN last_traffic_at;
