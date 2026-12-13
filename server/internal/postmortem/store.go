package postmortem

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/incidents"
	"picus/internal/knowledge"
)

var errNotFound = errors.New("postmortem not found")

// querier is what a pool and a transaction have in common.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

const columns = `id, incident_id, episode_id, status, version, summary, services, timeline, root_cause, lessons, action_items, ai_fields,
	created_by_name, created_at, updated_by_name, updated_at, confirmed_by_name, confirmed_at`

func scan(row pgx.Row) (Postmortem, error) {
	var p Postmortem
	err := row.Scan(&p.ID, &p.IncidentID, &p.EpisodeID, &p.Status, &p.Version, &p.Summary, &p.Services, &p.Timeline, &p.RootCause, &p.Lessons, &p.ActionItems, &p.AIFields,
		&p.CreatedByName, &p.CreatedAt, &p.UpdatedByName, &p.UpdatedAt, &p.ConfirmedByName, &p.ConfirmedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, errNotFound
	}
	if err != nil {
		return p, fmt.Errorf("scan postmortem: %w", err)
	}
	if p.Services == nil {
		p.Services = []string{}
	}
	if p.Timeline == nil {
		p.Timeline = []TimelineItem{}
	}
	if p.ActionItems == nil {
		p.ActionItems = []ActionItem{}
	}
	if p.AIFields == nil {
		p.AIFields = []string{}
	}
	return p, nil
}

func get(ctx context.Context, db querier, id int64) (Postmortem, error) {
	return scan(db.QueryRow(ctx, `SELECT `+columns+` FROM postmortems WHERE id = $1`, id))
}

// lock reads the postmortem and holds its row until the transaction ends.
func lock(ctx context.Context, tx pgx.Tx, id int64) (Postmortem, error) {
	return scan(tx.QueryRow(ctx, `SELECT `+columns+` FROM postmortems WHERE id = $1 FOR UPDATE`, id))
}

func insert(ctx context.Context, tx pgx.Tx, incidentID int64, episodeID *int64, services []string, timeline []TimelineItem, by string) (Postmortem, error) {
	return scan(tx.QueryRow(ctx,
		`INSERT INTO postmortems (incident_id, episode_id, services, timeline, created_by_name, updated_by_name)
		 VALUES ($1, $2, $3, $4, $5, $5) RETURNING `+columns, incidentID, episodeID, services, timeline, by))
}

type episode struct {
	ID          int64
	StartedAt   time.Time
	EndedAt     *time.Time
	RecoveredAt *time.Time
}

func readEpisodes(ctx context.Context, db querier, incidentID int64) ([]episode, error) {
	// A manual end can also be a closure. A subsequent reopen proves the previous round resolved,
	// and the incident's resolution flag tells the two cases apart for the latest round.
	rows, err := db.Query(ctx, `SELECT e.id, e.started_at, e.ended_at,
		CASE WHEN (e.ended_by = 'alert' AND NOT `+incidents.EpisodeRecoveryInferredSQL+`) OR (e.ended_by = 'manual' AND
			(e.id < max(e.id) OVER () OR i.resolved_at IS NOT NULL)) THEN e.ended_at END
		FROM incident_episodes e JOIN incidents i ON i.id = e.incident_id
		WHERE e.incident_id = $1 ORDER BY e.id`, incidentID)
	if err != nil {
		return nil, fmt.Errorf("read postmortem episodes: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[episode])
}

func readEpisodeSummaries(ctx context.Context, db querier, incidentID int64) ([]EpisodeSummary, error) {
	rows, err := db.Query(ctx, `
		SELECT e.id AS episode_id, row_number() OVER (ORDER BY e.id), e.started_at, e.ended_at,
			p.id AS postmortem_id, p.status
		FROM incident_episodes e
		LEFT JOIN postmortems p ON p.incident_id = e.incident_id AND p.episode_id = e.id
		WHERE e.incident_id = $1
		UNION ALL
		SELECT NULL, NULL, NULL, NULL, p.id, p.status
		FROM postmortems p
		WHERE p.incident_id = $1 AND NOT EXISTS (
			SELECT 1 FROM incident_episodes e WHERE e.incident_id = p.incident_id AND e.id = p.episode_id
		)
		ORDER BY episode_id NULLS LAST, postmortem_id DESC`, incidentID)
	if err != nil {
		return nil, fmt.Errorf("read postmortem episode summaries: %w", err)
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[EpisodeSummary])
	if err != nil {
		return nil, fmt.Errorf("read postmortem episode summaries: %w", err)
	}
	if items == nil {
		items = []EpisodeSummary{}
	}
	return items, nil
}

func update(ctx context.Context, tx pgx.Tx, id int64, e Editable, by string) (Postmortem, error) {
	return scan(tx.QueryRow(ctx,
		`UPDATE postmortems SET summary = $2, services = $3, timeline = $4, root_cause = $5, lessons = $6,
		        action_items = $7, ai_fields = $8, updated_by_name = $9, updated_at = now(), version = version + 1
		  WHERE id = $1 RETURNING `+columns,
		id, e.Summary, e.Services, e.Timeline, e.RootCause, e.Lessons, e.ActionItems, e.AIFields, by))
}

// confirm marks the postmortem confirmed; what is in it is now someone's own.
func confirm(ctx context.Context, tx pgx.Tx, id int64, by string) (Postmortem, error) {
	return scan(tx.QueryRow(ctx,
		`UPDATE postmortems SET status = 'confirmed', ai_fields = '{}', confirmed_by_name = $2, confirmed_at = now(),
		        updated_by_name = $2, updated_at = now(), version = version + 1
		  WHERE id = $1 RETURNING `+columns, id, by))
}

type statusItem struct {
	IncidentID   int64  `json:"incident_id"`
	PostmortemID int64  `json:"postmortem_id"`
	Status       string `json:"status"`
	Previous     bool   `json:"previous"`
}

func statuses(ctx context.Context, db querier, incidentIDs []int64) ([]statusItem, error) {
	rows, err := db.Query(ctx, `
		SELECT DISTINCT ON (p.incident_id) p.incident_id, p.id, p.status, EXISTS (
			SELECT 1 FROM incident_episodes later
			WHERE later.incident_id = p.incident_id AND (e.id IS NULL OR later.id > e.id)
		)
		FROM postmortems p
		LEFT JOIN incident_episodes e ON e.incident_id = p.incident_id AND e.id = p.episode_id
		WHERE p.incident_id = ANY($1)
		ORDER BY p.incident_id, e.id DESC NULLS LAST, p.id DESC`, incidentIDs)
	if err != nil {
		return nil, fmt.Errorf("list postmortem statuses: %w", err)
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[statusItem])
	if err != nil {
		return nil, fmt.Errorf("list postmortem statuses: %w", err)
	}
	if items == nil {
		items = []statusItem{}
	}
	return items, nil
}

func readActionItems(ctx context.Context, db querier, filter actionFilter) ([]actionRow, int, actionSummary, error) {
	// Use the same whitespace as strings.TrimSpace for persisted owners.
	const ownerWhitespace = " \t\n\v\f\r\u0085\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000"
	// Use the same observation boundaries for the summary and the page details.
	const recurrenceWindow = `later.incident_id = p.incident_id AND later.id > p.episode_id
		AND later.started_at > p.completed_at AND later.started_at <= LEAST(p.ends_at, $9::timestamptz)`
	today := filter.Today.Format(time.DateOnly)
	weekEnd := filter.Today.AddDate(0, 0, 7).Format(time.DateOnly)
	midnight := time.Date(filter.Today.Year(), filter.Today.Month(), filter.Today.Day(), 0, 0, 0, 0, filter.Today.Location())
	var dateFrom, dateUntil *time.Time
	if filter.DateField == "completed" || filter.DateField == "observation_end" || filter.DateField == "reviewed" {
		if filter.DateFrom != "" {
			start, _ := time.Parse(time.DateOnly, filter.DateFrom)
			local := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, filter.Today.Location())
			dateFrom = &local
		}
		if filter.DateTo != "" {
			last, _ := time.Parse(time.DateOnly, filter.DateTo)
			until := time.Date(last.Year(), last.Month(), last.Day()+1, 0, 0, 0, 0, filter.Today.Location())
			dateUntil = &until
		}
	}
	var items []actionRow
	var total int
	var summary actionSummary
	err := db.QueryRow(ctx, `
		WITH items AS (
			SELECT p.incident_id, p.id AS postmortem_id, e.id AS episode_id,
				i.title, i.service, a.item, a.ordinal, a.item->>'status' AS status,
				NULLIF(a.item->>'due', '') COLLATE "C" AS due, completed.at AS completed_at,
				completed.at + CASE COALESCE(NULLIF(a.item->>'observation_days', '0'), '7')
					WHEN '7' THEN interval '168 hours'
					WHEN '14' THEN interval '336 hours'
					WHEN '30' THEN interval '720 hours'
				END AS ends_at
			FROM postmortems p
			JOIN incidents i ON i.id = p.incident_id
			LEFT JOIN incident_episodes e ON e.id = p.episode_id AND e.incident_id = p.incident_id
			CROSS JOIN LATERAL jsonb_array_elements(p.action_items) WITH ORDINALITY AS a(item, ordinal)
			CROSS JOIN LATERAL (
				SELECT CASE WHEN a.item->>'status' = 'done' AND e.id IS NOT NULL
					THEN NULLIF(NULLIF(a.item->>'completed_at', '')::timestamptz, '0001-01-01T00:00:00Z'::timestamptz)
				END AS at
			) completed
			WHERE p.status = 'confirmed'
				AND ($11::text = '' OR i.service COLLATE "C" = $11)
				AND CASE
					WHEN $12::text = 'user' THEN
						a.item->>'owner_kind' = 'user' AND a.item->'owner_user_id' = to_jsonb($13::bigint)
					WHEN $12::text IN ('team', 'text') THEN
						COALESCE(a.item->>'owner_kind', '') = CASE WHEN $12 = 'team' THEN 'team' ELSE '' END
						AND btrim(a.item->>'owner', $7::text) COLLATE "C" = $2::text
					WHEN $8::bigint > 0 AND COALESCE(a.item->>'owner_kind', '') <> '' THEN
						a.item->>'owner_kind' = 'user' AND a.item->'owner_user_id' = to_jsonb($8::bigint)
					WHEN $8::bigint > 0 OR $5::boolean THEN btrim(a.item->>'owner', $7::text) COLLATE "C" = $2::text
					ELSE $2::text = '' OR strpos(lower(a.item->>'owner'), lower($2)) > 0
				END
		), dated AS (
			SELECT p.*
			FROM items p
			CROSS JOIN LATERAL (
				SELECT CASE $14::text
					WHEN 'completed' THEN NULLIF(item->>'completed_at', '')::timestamptz
					WHEN 'observation_end' THEN ends_at
					WHEN 'reviewed' THEN NULLIF(item->>'reviewed_at', '')::timestamptz
				END AS at
			) date_value
			WHERE CASE
				WHEN $15::text = '' AND $16::text = '' THEN true
				WHEN $14 IN ('completed', 'observation_end', 'reviewed') THEN
					date_value.at <> '0001-01-01T00:00:00Z'::timestamptz
					AND ($17::timestamptz IS NULL OR date_value.at >= $17)
					AND ($18::timestamptz IS NULL OR date_value.at < $18)
				ELSE due IS NOT NULL AND ($15 = '' OR due >= $15) AND ($16 = '' OR due <= $16)
			END
		), flagged AS (
			SELECT p.*, observable, review_due, COALESCE(status = 'open' AND due < $3::text, false) AS overdue,
				COALESCE(status = 'open' AND due BETWEEN $3::text AND $6::text, false) AS due_soon,
				review_due AND ends_at < $10::timestamptz AS review_overdue,
				CASE WHEN observable THEN item->>'effect' END AS effect,
				observable AND EXISTS (
					SELECT 1 FROM incident_episodes later WHERE `+recurrenceWindow+`
				) AS recurring,
				status = 'done' AND NOT observable AS unavailable
			FROM dated p
			CROSS JOIN LATERAL (
				SELECT ends_at IS NOT NULL AND completed_at <= $9::timestamptz AS observable,
					COALESCE(ends_at <= $9::timestamptz AND COALESCE(item->>'effect', '') = '', false) AS review_due
			) review
		), matching AS (
			SELECT *
			FROM flagged
			WHERE CASE $1::text
				WHEN '' THEN true
				WHEN 'overdue' THEN overdue
				WHEN 'due_soon' THEN due_soon
				WHEN 'review_due' THEN review_due
				WHEN 'review_overdue' THEN review_overdue
				WHEN 'effective' THEN effect = $1
				WHEN 'ineffective' THEN effect = $1
				WHEN 'inconclusive' THEN effect = $1
				WHEN 'recurring' THEN recurring
				WHEN 'unavailable' THEN unavailable
				ELSE status = $1
			END
		), page AS (
			SELECT *
			FROM matching
			ORDER BY (status = 'open') DESC NULLS LAST, due NULLS LAST, postmortem_id DESC, ordinal
			LIMIT 50 OFFSET $4
		), numbered_episodes AS (
			SELECT e.incident_id, e.id, e.started_at, e.ended_at,
				row_number() OVER (PARTITION BY e.incident_id ORDER BY e.id) AS episode_number
			FROM (SELECT DISTINCT incident_id FROM page WHERE episode_id IS NOT NULL) p
			JOIN incident_episodes e ON e.incident_id = p.incident_id
		)
		SELECT COALESCE(jsonb_agg(jsonb_build_object(
			'incident_id', p.incident_id, 'postmortem_id', p.postmortem_id, 'episode_id', p.episode_id,
			'episode_number', original.episode_number,
			'title', p.title, 'service', p.service, 'item', p.item, 'overdue', p.overdue, 'due_soon', p.due_soon,
			'observation', CASE WHEN p.observable THEN (
				SELECT jsonb_build_object(
					'ends_at', p.ends_at, 'finished', p.ends_at <= $9::timestamptz,
					'review_due', p.review_due, 'review_overdue', p.review_overdue,
					'count', count(*), 'latest_at', max(r.started_at),
					'recurrences', COALESCE(jsonb_agg(jsonb_build_object(
						'episode_id', r.id, 'episode_number', r.episode_number, 'started_at', r.started_at, 'ended_at', r.ended_at
					) ORDER BY r.started_at DESC, r.id DESC) FILTER (WHERE r.recurrence_order <= 5), '[]'::jsonb)
				)
				FROM (
					SELECT later.*, row_number() OVER (ORDER BY later.started_at DESC, later.id DESC) AS recurrence_order
					FROM numbered_episodes later
					WHERE `+recurrenceWindow+`
				) r
			) END
		) ORDER BY (p.status = 'open') DESC NULLS LAST, p.due NULLS LAST, p.postmortem_id DESC, p.ordinal), '[]'::jsonb),
			(SELECT count(*) FROM matching),
			(SELECT jsonb_build_object(
				'total', count(*),
				'review_due', count(*) FILTER (WHERE review_due),
				'review_overdue', count(*) FILTER (WHERE review_overdue),
				'effective', count(*) FILTER (WHERE effect = 'effective'),
				'ineffective', count(*) FILTER (WHERE effect = 'ineffective'),
				'inconclusive', count(*) FILTER (WHERE effect = 'inconclusive'),
				'recurring', count(*) FILTER (WHERE recurring),
				'unavailable', count(*) FILTER (WHERE unavailable)
			) FROM flagged)
		FROM page p
		LEFT JOIN numbered_episodes original ON original.incident_id = p.incident_id AND original.id = p.episode_id`,
		filter.Status, filter.Owner, today, filter.Offset, filter.ExactOwner, weekEnd, ownerWhitespace,
		filter.UserID, filter.Today, midnight, filter.Service, filter.OwnerKind, filter.OwnerUserID,
		filter.DateField, filter.DateFrom, filter.DateTo, dateFrom, dateUntil).Scan(&items, &total, &summary)
	if err != nil {
		return nil, 0, actionSummary{}, fmt.Errorf("read postmortem action items: %w", err)
	}
	return items, total, summary, nil
}

// readHistory returns earlier confirmed rounds in the view's read-only snapshot.
func readHistory(ctx context.Context, tx pgx.Tx, incidentID, episodeID int64, service string, startedAt time.Time, loc *time.Location) ([]HistoryItem, error) {
	rows, err := tx.Query(ctx, `
		WITH candidates AS (
			SELECT p.incident_id, p.id AS postmortem_id, e.id AS episode_id, p.version,
				i.id = $1 AS same_incident, CASE WHEN i.id = $1 THEN e.id END AS same_incident_episode_id,
				i.service, i.title, e.started_at, p.root_cause, p.action_items
			FROM postmortems p
			JOIN incident_episodes e ON e.id = p.episode_id AND e.incident_id = p.incident_id
			JOIN incidents i ON i.id = p.incident_id
			WHERE p.status = 'confirmed' AND (
				(i.id = $1 AND e.id < $2) OR
				($5 AND i.id <> $1 AND i.service = $3 AND e.started_at < $4)
			)
			ORDER BY same_incident DESC, same_incident_episode_id DESC, e.started_at DESC, e.id DESC
			LIMIT 6
		)
		SELECT c.incident_id, c.postmortem_id, c.episode_id,
			(SELECT count(*) FROM incident_episodes e WHERE e.incident_id = c.incident_id AND e.id <= c.episode_id),
			c.same_incident, c.service, c.title, c.started_at, c.root_cause, c.action_items,
			CASE WHEN d.id IS NOT NULL THEN jsonb_build_object(
				'document_id', d.id, 'title', d.title, 'saved_at', d.imported_at,
				'stale', d.case_version IS DISTINCT FROM c.version
			) END
		FROM candidates c
		LEFT JOIN (`+knowledge.PostmortemCaseSQL+`) d ON d.incident_id = c.incident_id AND d.postmortem_id = c.postmortem_id
		ORDER BY c.same_incident DESC, c.same_incident_episode_id DESC, c.started_at DESC, c.episode_id DESC`,
		incidentID, episodeID, service, startedAt, strings.TrimSpace(service) != "")
	if err != nil {
		return nil, fmt.Errorf("read postmortem history: %w", err)
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[HistoryItem])
	if err != nil {
		return nil, fmt.Errorf("read postmortem history: %w", err)
	}
	for i := range items {
		item := &items[i]
		item.StartedAt = item.StartedAt.In(loc)
		if item.ActionItems == nil {
			item.ActionItems = []ActionItem{}
		}
		if item.Case != nil {
			item.Case.SavedAt = item.Case.SavedAt.In(loc)
		}
	}
	return items, nil
}
