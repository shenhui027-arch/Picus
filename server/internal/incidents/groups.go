package incidents

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// fusionLock serializes every change of fault groups, so two incidents opened at once see each other.
// It is taken after an incident's own row lock and never before one: people's corrections take only
// this lock, and the incident rows are locked FOR NO KEY UPDATE, which the foreign keys of the rows
// written under this lock do not wait for.
const fusionLock = 0x70_69_63_75_73_66_75_73 // "picusfus"

// Membership sources.
const (
	SourceAuto          = "auto"
	SourceManual        = "manual"
	SourceInvestigation = "investigation"
)

// MaxImpactEntries bounds the stored paths and the detail and list responses.
const MaxImpactEntries = 8

type ImpactEntry struct {
	Member      int64    `json:"member"`
	Path        []string `json:"path"`
	NodeID      int64    `json:"node_id,omitempty"`
	Namespace   string   `json:"namespace,omitempty"`
	Environment string   `json:"environment,omitempty"`
}

// Impact keeps the nearest entry at the top level for older readers.
type Impact struct {
	Member    int64         `json:"member"`
	Path      []string      `json:"path"`
	Entries   []ImpactEntry `json:"entries,omitempty"`
	Truncated bool          `json:"truncated"`
}

// Group is a fault group: the incidents of one fault, and which of them is the primary.
type Group struct {
	ID            int64         `json:"id"`
	PrimaryID     int64         `json:"primary_id"` // 0 while it has none (its primary was deleted)
	PrimaryPinned bool          `json:"primary_pinned"`
	StartedAt     time.Time     `json:"started_at"`
	Severity      string        `json:"severity"` // the most severe member's
	Status        string        `json:"status"`   // the liveliest member's: firing, acknowledged, resolved, closed
	EndedAt       *time.Time    `json:"ended_at"` // when the last member recovered or closed; nil while going on
	Impact        *Impact       `json:"impact"`
	MemberCount   int           `json:"member_count"`
	Members       []GroupMember `json:"members"` // the primary first, then by start
	Log           []GroupLog    `json:"log,omitempty"`

	FlappingDuration time.Duration `json:"-"` // how long to give a flapping episode to recover
}

// GroupMember is one incident of a group, and why it is there.
type GroupMember struct {
	Incident
	Source           string     `json:"source"`
	RelatedTo        *int64     `json:"related_to"` // the member it was found related to
	Score            int        `json:"score"`
	Reasons          []Reason   `json:"reasons"`
	JoinedAt         time.Time  `json:"joined_at"`
	Flapping         Flapping   `json:"flapping"`
	EpisodeStartedAt *time.Time `json:"episode_started_at,omitempty"`
}

// GroupLog is one change of a group.
type GroupLog struct {
	ID         int64          `json:"id"`
	At         time.Time      `json:"at"`
	Kind       string         `json:"kind"` // joined, left, primary
	IncidentID *int64         `json:"incident_id"`
	Actor      string         `json:"actor"`
	Detail     map[string]any `json:"detail"`
}

// itemColumns read an incident as fusion weighs it: its service and labels from its latest alert
// (an incident recorded before a rule named its service still matches it this round), both times
// from its latest episode.
const itemColumns = `i.id, COALESCE(m.group_id, 0), COALESCE(m.source, ''), i.group_key, i.object_kind, i.object,
	COALESCE(NULLIF(a.labels->>'service', ''), NULLIF(a.labels->>'job', ''), i.service),
	COALESCE(a.labels, i.labels), i.severity, i.status, COALESCE(e.started_at, i.started_at) AS began,
	CASE WHEN e.started_at IS NULL THEN COALESCE(i.resolved_at, i.closed_at) ELSE e.ended_at END`

func scanItems(rows pgx.Rows) ([]*fusionItem, error) {
	defer rows.Close()
	var out []*fusionItem
	for rows.Next() {
		var it fusionItem
		if err := rows.Scan(&it.ID, &it.GroupID, &it.Source, &it.GroupKey, &it.Object.Kind, &it.Object.Name, &it.Service,
			&it.Labels, &it.Severity, &it.Status, &it.StartedAt, &it.EndedAt); err != nil {
			return nil, fmt.Errorf("scan fusion item: %w", err)
		}
		it.derive()
		out = append(out, &it)
	}
	return out, rows.Err()
}

// queryItems reads the incidents the rest of the statement (WHERE, ORDER BY, LIMIT) picks.
func queryItems(ctx context.Context, q db, rest string, args ...any) ([]*fusionItem, error) {
	rows, err := q.Query(ctx, `SELECT `+itemColumns+` FROM incidents i
		LEFT JOIN fault_group_members m ON m.incident_id = i.id
		LEFT JOIN LATERAL (
			SELECT id, started_at, ended_at, ended_by FROM incident_episodes
			WHERE incident_id = i.id ORDER BY started_at DESC, id DESC LIMIT 1
		) e ON true
		LEFT JOIN LATERAL (
			SELECT labels FROM incident_alerts
			WHERE incident_id = i.id ORDER BY starts_at DESC LIMIT 1
		) a ON true `+rest, args...)
	if err != nil {
		return nil, fmt.Errorf("load fusion items: %w", err)
	}
	return scanItems(rows)
}

func loadItems(ctx context.Context, q db, where string, args ...any) ([]*fusionItem, error) {
	return queryItems(ctx, q, `WHERE `+where+` ORDER BY i.id`, args...)
}

// Keep the latest incidents, plus separate slots for related objects displaced by a storm.
const (
	maxCandidates      = 500
	reservedCandidates = 50
)

func seconds(d time.Duration) float64 { return d.Seconds() }

// loadFlapping counts short episodes that recovered by alert within the current lookback.
func (s *Service) loadFlapping(ctx context.Context, q db, keys []string) (map[string]Flapping, error) {
	rows, err := q.Query(ctx, `SELECT group_key, count(*),
		percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM ended_at - started_at))
		FROM incident_episodes WHERE group_key = ANY($1)
		  AND started_at > statement_timestamp() - make_interval(secs => $2)
		  AND started_at <= statement_timestamp()
		  AND ended_at IS NOT NULL AND ended_by = 'alert'
		  AND ended_at - started_at < make_interval(secs => $3)
		GROUP BY group_key`, keys, seconds(s.fusion.FlappingLookback), seconds(s.fusion.FlappingDuration))
	if err != nil {
		return nil, fmt.Errorf("count episodes: %w", err)
	}
	defer rows.Close()
	found := map[string]Flapping{}
	for rows.Next() {
		var key string
		var count int
		var typical float64
		if err := rows.Scan(&key, &count, &typical); err != nil {
			return nil, fmt.Errorf("count episodes: %w", err)
		}
		found[key] = flapping(s.fusion, count, typical)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("count episodes: %w", err)
	}
	return found, nil
}
