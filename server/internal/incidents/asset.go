package incidents

import (
	"context"
	"fmt"
	"time"
	"unicode"
)

// AssetScope is a superset of the labels that can name a node in an asset's neighbourhood.
// The topology snapshot resolves ambiguous identities after the bounded candidate read.
type AssetScope struct {
	Names   []string
	Devices []string
}

type AssetCursor struct {
	Recent    bool
	Severity  string
	StartedAt time.Time
	ID        int64
}

var assetWhitespace = func() string {
	// Go's Unicode White_Space characters are all in the BMP.
	var whitespace []rune
	for _, space := range unicode.White_Space.R16 {
		for r := space.Lo; r <= space.Hi; r += space.Stride {
			whitespace = append(whitespace, rune(r))
		}
	}
	return string(whitespace)
}()

// AssetCandidates reads one keyset window in a single statement, active first, then
// recovered or closed since the cutoff. Both groups follow Search's ordering.
func (s *Service) AssetCandidates(ctx context.Context, scope AssetScope, since time.Time, after *AssetCursor, limit int) ([]Incident, error) {
	const query = `WITH candidates AS MATERIALIZED (
		SELECT i.*, rank.recent
		FROM incidents i
		CROSS JOIN LATERAL (VALUES (NOT (` + ongoingIncident + `))) AS rank(recent)
		CROSS JOIN LATERAL (VALUES (i.labels->>'device')) AS device(raw)
		CROSS JOIN LATERAL (VALUES (btrim(device.raw, $9::text))) AS device_trim(value)
		CROSS JOIN (VALUES (ARRAY['service', 'service_name', 'job', 'host', 'hostname', 'host_name', 'nodename', 'node', 'instance'])) AS identity_labels(keys)
		WHERE (NOT rank.recent OR (i.status IN ('resolved', 'closed')
			AND COALESCE(i.closed_at, i.resolved_at, i.last_seen_at) >= $3))
		AND ($4::boolean IS NULL
			OR (rank.recent, i.severity) > ($4, $5::text)
			OR ((rank.recent, i.severity) = ($4, $5)
				AND (i.started_at, i.id) < ($6::timestamptz, $7::bigint)))
		AND CASE
			WHEN device.raw = ANY($2::text[]) THEN true
			WHEN cardinality($2) > 0
				AND (left(device.raw, 1) IN ('+', '0') OR device_trim.value <> device.raw)
				AND device_trim.value ~ '^[+]?[0-9]+$'
				AND ltrim(device_trim.value, '+0') = ANY($2) THEN true
			WHEN lower(device_trim.value) = ANY($1::text[])
				OR lower(btrim(i.service, $9)) = ANY($1) THEN true
			WHEN cardinality($1) > 0 AND i.labels ?| identity_labels.keys THEN EXISTS (
				SELECT 1 FROM unnest(identity_labels.keys) AS label(key)
				CROSS JOIN LATERAL (VALUES (btrim(i.labels->>label.key, $9))) AS trimmed(value)
				WHERE lower(trimmed.value) = ANY($1)
					OR (label.key = 'instance' AND ARRAY[
						lower(btrim(substring(trimmed.value FROM E'^\\[([^]]*)\\]:'), $9)),
						lower(btrim(substring(trimmed.value FROM '^([^:]+):[^:]*$'), $9))
					] && $1)
			)
			ELSE false
		END
		ORDER BY rank.recent, i.severity, i.started_at DESC, i.id DESC
		LIMIT $8
	)
	SELECT ` + incidentColumns + ` FROM candidates i
	ORDER BY i.recent, i.severity, i.started_at DESC, i.id DESC`

	var recent, severity, startedAt, id any
	if after != nil {
		recent, severity, startedAt, id = after.Recent, after.Severity, after.StartedAt, after.ID
	}
	rows, err := s.pool.Query(ctx, query, scope.Names, scope.Devices, since, recent, severity, startedAt, id, limit, assetWhitespace)
	if err != nil {
		return nil, fmt.Errorf("list asset incident candidates: %w", err)
	}
	defer rows.Close()

	items := []Incident{}
	for rows.Next() {
		inc, err := scanIncident(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, inc)
	}
	return items, rows.Err()
}
