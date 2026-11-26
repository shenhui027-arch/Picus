-- +goose Up
UPDATE page_templates
SET template_key = CASE template_key
        WHEN 'before-after' THEN 'post-release-verify'
        WHEN 'capacity-waterline' THEN 'capacity-forecast'
        ELSE 'service-health'
    END,
    template_version = CASE template_key
        WHEN 'capacity-waterline' THEN 2
        ELSE template_version
    END
WHERE template_key IN ('service-error-spike', 'latency-degradation', 'error-latency-dual-axis',
                       'before-after', 'capacity-waterline');

-- +goose Down
-- Several old keys map to the same key. The originating template cannot be inferred.
SELECT 1;
