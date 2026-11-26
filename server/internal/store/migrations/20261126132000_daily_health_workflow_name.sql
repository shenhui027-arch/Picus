-- +goose Up
-- Rename the preset that the enable endpoint returns. The preset key was backfilled from
-- version 1 and the original enable audit, so a same-named workflow alone is not a match.
-- Label any other copies individually. All workflows retain their versions and runs.
WITH presets AS (
    SELECT id, row_number() OVER (ORDER BY enabled DESC, id) AS position
    FROM workflows WHERE preset_key = 'daily-health-brief'
)
UPDATE workflows w
SET name = CASE w.name
    WHEN '每日健康简报' THEN CASE WHEN p.position = 1 THEN '每日基础设施健康简报' ELSE w.name || '（预设副本 #' || w.id || '）' END
    WHEN '每日健康簡報' THEN CASE WHEN p.position = 1 THEN '每日基礎設施健康簡報' ELSE w.name || '（預設副本 #' || w.id || '）' END
    WHEN 'Daily health brief' THEN CASE WHEN p.position = 1 THEN 'Daily infrastructure health brief' ELSE w.name || ' (preset copy #' || w.id || ')' END
    END,
    updated_at = GREATEST(clock_timestamp(), w.updated_at + interval '1 microsecond')
FROM presets p
WHERE w.id = p.id AND w.name IN ('每日健康简报', '每日健康簡報', 'Daily health brief');

-- +goose Down
-- The new display name is valid in earlier releases, and may since have been chosen by a user.
SELECT 1;
