package incidents

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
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

// fuser reads the topology once for a round of fusion; an unreadable topology leaves relations unknown.
// Call it before taking the fault groups' lock: it may read the database on a connection of its own.
func (s *Service) fuser(ctx context.Context) fuser {
	f := fuser{cfg: s.fusion, delays: s.ruleDelays(ctx)}
	if s.topology == nil {
		return f
	}
	view, err := s.topology.FusionView(ctx)
	if err != nil {
		s.log.Warn("read topology for fault groups", "error", err)
		return f
	}
	f.view = view
	return f
}

// locate finds each item's object in the topology, falling back to the next object its labels name.
// For an alert placed by its host, a known middleware instance gives a more specific location.
func (f fuser) locate(items []*fusionItem) {
	if f.view == nil {
		return
	}
	for _, it := range items {
		if it.placed {
			continue
		}
		it.placed = true
		if it.nodes == nil && it.Object.Kind != "" {
			scope := ScopeOf(it.Labels)
			it.nodes = f.view.Locate(it.Object.Kind, bareName(it.Object, it.Labels), scope)
			if len(it.nodes) == 0 {
				parts := objectParts(it.Labels)
				for _, part := range parts[min(1, len(parts)):] { // the first part is the object itself
					if nodes := f.view.Locate(part.kind, part.value, scope); len(nodes) > 0 {
						it.nodes = nodes
						break
					}
				}
			}
		}
		// Linking a node to itself returns same_node with the node's kind.
		it.onHost = len(it.nodes) > 0 && f.view.Link(it.nodes, it.nodes, 0).NodeKind == ObjectHost
		it.hostNamed = it.onHost
		if it.onHost && strings.TrimSpace(it.Service) != "" && !f.hostFault(it) {
			if nodes := f.view.Component(it.nodes, it.Service, it.Labels["instance"]); len(nodes) == 1 {
				it.nodes, it.onHost = nodes, false
			}
		}
	}
}

// excludedBy is the condition that incident $1 and the member gm.incident_id were taken apart by a person.
const excludedBy = `x.incident_a = LEAST($1, gm.incident_id) AND x.incident_b = GREATEST($1, gm.incident_id)`

func (f fuser) candidates(ctx context.Context, tx pgx.Tx, self *fusionItem) ([]*fusionItem, error) {
	// A group holding any incident a person took apart from this one is never where the rules put it.
	const eligible = `WHERE i.id <> $1 AND m.group_id <> $2
		AND (i.status IN ('firing', 'acknowledged') OR (i.status = 'resolved' AND i.resolved_at > now() - make_interval(secs => $3)))
		AND NOT ` + fullySuppressed + `
		AND ($6::double precision = 0 OR COALESCE(e.started_at, i.started_at) >= $7::timestamptz - make_interval(secs => $6)
		     OR EXISTS (SELECT 1 FROM incident_alert_generations g WHERE g.episode_id = e.id
		                AND g.starts_at BETWEEN $7::timestamptz - make_interval(secs => $3) AND $7::timestamptz))
		AND (e.ended_by = $5 OR EXISTS (SELECT 1 FROM fault_group_members gm JOIN incidents i ON i.id = gm.incident_id
		            WHERE gm.group_id = m.group_id AND i.id <> $1 AND i.status IN ('firing', 'acknowledged')
		              AND NOT ` + fullySuppressed + `))
		AND NOT EXISTS (SELECT 1 FROM fault_group_members gm JOIN fault_group_exclusions x ON ` + excludedBy + `
		                 WHERE gm.group_id = m.group_id)`
	const latest = ` ORDER BY began DESC, i.id DESC LIMIT $4`
	// Read one extra row to distinguish a full result from a truncated one.
	args := []any{self.ID, self.GroupID, seconds(f.cfg.Window), maxCandidates + 1, endedByAlert, seconds(f.cfg.MaxAge), self.StartedAt}
	candidates, err := queryItems(ctx, tx, eligible+latest, args...)
	if err != nil || len(candidates) <= maxCandidates {
		return candidates, err
	}
	candidates = candidates[:maxCandidates]
	if self.Object.Kind == "" {
		return candidates, nil
	}

	scope := make([]string, len(scopeLabels))
	for i, label := range scopeLabels {
		scope[i] = strings.ToLower(strings.TrimSpace(self.Labels[label]))
	}
	scoped := eligible + ` AND i.id <> ALL($10::bigint[]) AND NOT EXISTS (
		SELECT 1 FROM unnest($8::text[], $9::text[]) AS s(label, value)
		WHERE lower(regexp_replace(COALESCE(COALESCE(a.labels, i.labels)->>s.label, ''),
			'^[[:space:]]+|[[:space:]]+$', '', 'g')) <> s.value)`
	args[3] = reservedCandidates
	exact, err := queryItems(ctx, tx, scoped+` AND i.object_kind = $11 AND lower(i.object) = $12`+latest,
		append(args, scopeLabels, scope, ids(candidates), self.Object.Kind, strings.ToLower(self.Object.Name))...)
	if err != nil {
		return nil, err
	}
	for _, item := range exact {
		if self.sameObject(item) {
			candidates = append(candidates, item)
		}
	}

	f.locate([]*fusionItem{self})
	if len(self.nodes) == 0 || f.cfg.Hops < 1 {
		return candidates, nil
	}
	// The topology view can compare two placed objects. Probe a bounded set of other scoped
	// incidents, and reserve only the ones it identifies as direct dependencies or dependents.
	args[3] = maxCandidates
	scopedItems, err := queryItems(ctx, tx, scoped+latest, append(args, scopeLabels, scope, ids(candidates))...)
	if err != nil {
		return nil, err
	}
	limit := len(candidates) + reservedCandidates
	for _, item := range scopedItems {
		f.locate([]*fusionItem{item})
		if len(item.nodes) == 0 {
			continue
		}
		link := f.view.Link(self.nodes, item.nodes, 1)
		if link.Hops == 1 && directed(link.Kind) && link.Toward != 0 {
			candidates = append(candidates, item)
			if len(candidates) == limit {
				break
			}
		}
	}
	return candidates, nil
}

// fuse places an incident just opened or reopened into a fault group: the group of the incident it
// is most related to in an active group, with a recently recovered group as a fallback for a delayed
// caller. Otherwise it starts a group of its own. A reopened incident stays
// where it is while its group is still going on, and always when a person put it there. A lone
// member gets a new group if its previous episode ended more than the fusion window before reopening.
// f was made before the transaction took any lock (Service.fuser).
func (s *Service) fuse(ctx context.Context, tx pgx.Tx, f fuser, id int64, reopened bool) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(fusionLock)); err != nil {
		return fmt.Errorf("lock fault groups: %w", err)
	}
	selfs, err := loadItems(ctx, tx, `i.id = $1`, id)
	if err != nil || len(selfs) == 0 {
		return err
	}
	self := selfs[0]
	if self.GroupID != 0 && reopened {
		if self.Source == SourceManual {
			return s.refreshPrimary(ctx, tx, f, self.GroupID)
		}
		var active bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM fault_group_members m JOIN incidents i ON i.id = m.incident_id
			WHERE m.group_id = $1 AND i.id <> $2 AND (i.status IN ('firing', 'acknowledged') OR i.resolved_at > now() - make_interval(secs => $3)))`,
			self.GroupID, id, seconds(s.fusion.Window)).Scan(&active); err != nil {
			return fmt.Errorf("check fault group: %w", err)
		}
		if active {
			return s.refreshPrimary(ctx, tx, f, self.GroupID)
		}
	}

	candidates, err := f.candidates(ctx, tx, self)
	if err != nil {
		return err
	}
	f.locate(append(candidates, self))
	groupStart := map[int64]time.Time{}
	endedGroups := map[int64]bool{}
	if len(candidates) > 0 {
		rows, err := tx.Query(ctx, `SELECT g.id, g.started_at, NOT EXISTS (
			SELECT 1 FROM fault_group_members gm JOIN incidents i ON i.id = gm.incident_id
			WHERE gm.group_id = g.id AND i.status IN ('firing', 'acknowledged') AND NOT `+fullySuppressed+`
		) FROM fault_groups g WHERE g.id IN (SELECT group_id FROM fault_group_members WHERE incident_id = ANY($1))`, ids(candidates))
		if err != nil {
			return fmt.Errorf("load fault groups: %w", err)
		}
		var gid int64
		var at time.Time
		var ended bool
		if _, err := pgx.ForEachRow(rows, []any{&gid, &at, &ended}, func() error {
			groupStart[gid], endedGroups[gid] = at, ended
			return nil
		}); err != nil {
			return fmt.Errorf("load fault groups: %w", err)
		}
	}

	old := self.GroupID
	picks := f.related(self, candidates, groupStart, endedGroups)
	switch {
	case len(picks) > 0:
		// The incident joins the group it relates to most strongly (equal scores: the group that started
		// first, then the smaller ids), not simply the oldest one: a weak tie to an old group must not
		// pull it, and the groups it bridges, away from where it clearly belongs. The other groups it
		// relates to strongly enough, at the merge threshold, are merged into that one, so the order
		// alerts arrive in does not decide which incidents end up together.
		pick := picks[0]
		if err := s.join(ctx, tx, id, pick.groupID, SourceAuto, &pick.relatedTo, pick.rel.score, pick.rel.reasons, "", self.StartedAt); err != nil {
			return err
		}
		for _, other := range picks[1:] {
			if other.rel.score < f.cfg.MergeThreshold {
				continue
			}
			if err := s.merge(ctx, tx, f, self, other, pick.groupID, candidates); err != nil {
				return err
			}
		}
		if err := s.refreshPrimary(ctx, tx, f, pick.groupID); err != nil {
			return err
		}
	case old != 0:
		var others int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM fault_group_members WHERE group_id = $1 AND incident_id <> $2`, old, id).Scan(&others); err != nil {
			return fmt.Errorf("count fault group: %w", err)
		}
		if others == 0 {
			if !reopened {
				return s.refreshPrimary(ctx, tx, f, old)
			}
			var ended *time.Time
			if err := tx.QueryRow(ctx, `SELECT max(ended_at) FROM incident_episodes
				WHERE incident_id = $1 AND ended_at IS NOT NULL AND started_at < $2`, id, self.StartedAt).Scan(&ended); err != nil {
				return fmt.Errorf("load previous episode end: %w", err)
			}
			if ended == nil || self.StartedAt.Sub(*ended) <= s.fusion.Window {
				return s.refreshPrimary(ctx, tx, f, old)
			}
		}
		if _, err := s.newGroup(ctx, tx, f, id, SourceAuto, "", self.StartedAt); err != nil {
			return err
		}
	default:
		_, err := s.newGroup(ctx, tx, f, id, SourceAuto, "", self.StartedAt)
		return err
	}
	return s.leftBehind(ctx, tx, f, old, id, "", nil)
}

// merge moves into target the members of the group other names, which the incident self ties to
// target: each member it relates to directly with that relation, the others as brought along by it.
// A group a person or an investigation put a member into is left whole: the rules do not take apart
// what was decided there. A member a person took apart from any member of target stays where it is.
func (s *Service) merge(ctx context.Context, tx pgx.Tx, f fuser, self *fusionItem, other choice, target int64, candidates []*fusionItem) error {
	var decided bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM fault_group_members WHERE group_id = $1 AND source <> 'auto')`,
		other.groupID).Scan(&decided); err != nil {
		return fmt.Errorf("check merged group: %w", err)
	}
	if decided {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT m.incident_id FROM fault_group_members m WHERE m.group_id = $2
		AND NOT EXISTS (SELECT 1 FROM fault_group_members t JOIN fault_group_exclusions x
		                    ON x.incident_a = LEAST(m.incident_id, t.incident_id) AND x.incident_b = GREATEST(m.incident_id, t.incident_id)
		                 WHERE t.group_id = $1)
		ORDER BY m.incident_id`, target, other.groupID)
	if err != nil {
		return fmt.Errorf("load merged members: %w", err)
	}
	moving, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return fmt.Errorf("load merged members: %w", err)
	}
	if len(moving) == 0 {
		return nil
	}
	byID := map[int64]*fusionItem{}
	for _, c := range candidates {
		byID[c.ID] = c
	}
	for _, id := range moving {
		relatedTo, score := self.ID, 0
		reasons := []Reason{{Code: "bridged", Params: map[string]any{"via": self.ID, "group": other.groupID}}}
		if c := byID[id]; c != nil {
			if rel := f.pair(c, self); rel.score >= f.cfg.Threshold {
				score, reasons = rel.score, rel.reasons
			}
		}
		if err := s.join(ctx, tx, id, target, SourceAuto, &relatedTo, score, reasons, "", time.Time{}); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE fault_groups SET started_at = LEAST(started_at, (SELECT started_at FROM fault_groups WHERE id = $2)) WHERE id = $1`,
		target, other.groupID); err != nil {
		return fmt.Errorf("update fault group: %w", err)
	}
	return s.leftBehind(ctx, tx, f, other.groupID, 0, "", map[string]any{"merged_into": target, "via": self.ID})
}

func ids(items []*fusionItem) []int64 {
	out := make([]int64, 0, len(items))
	for _, it := range items {
		out = append(out, it.ID)
	}
	return out
}

// join makes the incident a member of the group (moving it from any other) and logs why.
func (s *Service) join(ctx context.Context, tx pgx.Tx, id, groupID int64, source string, relatedTo *int64, score int, reasons []Reason, actor string, began time.Time) error {
	if reasons == nil {
		reasons = []Reason{}
	}
	encoded, _ := json.Marshal(reasons)
	if _, err := tx.Exec(ctx, `INSERT INTO fault_group_members (incident_id, group_id, source, related_to, score, reasons)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (incident_id) DO UPDATE SET group_id = $2, source = $3, related_to = $4, score = $5, reasons = $6, joined_at = clock_timestamp()`,
		id, groupID, source, relatedTo, score, string(encoded)); err != nil {
		return fmt.Errorf("join fault group: %w", err)
	}
	// A member brought along by a merge has no start of its own here: the merge keeps the earlier one.
	if !began.IsZero() {
		if _, err := tx.Exec(ctx, `UPDATE fault_groups SET started_at = LEAST(started_at, $2) WHERE id = $1`, groupID, began); err != nil {
			return fmt.Errorf("update fault group: %w", err)
		}
	}
	detail := map[string]any{"source": source, "score": score, "reasons": reasons}
	if relatedTo != nil {
		detail["related_to"] = *relatedTo
	}
	return logGroup(ctx, tx, groupID, "joined", &id, actor, detail)
}

// newGroup puts the incident into a group of its own.
func (s *Service) newGroup(ctx context.Context, tx pgx.Tx, f fuser, id int64, source, actor string, began time.Time) (int64, error) {
	var groupID int64
	if err := tx.QueryRow(ctx, `INSERT INTO fault_groups (primary_incident_id, started_at) VALUES ($1, $2) RETURNING id`, id, began).Scan(&groupID); err != nil {
		return 0, fmt.Errorf("create fault group: %w", err)
	}
	if err := s.join(ctx, tx, id, groupID, source, nil, 0, nil, actor, began); err != nil {
		return 0, err
	}
	if err := logGroup(ctx, tx, groupID, "primary", &id, actor, map[string]any{"reason": Reason{Code: "primary_only"}}); err != nil {
		return 0, err
	}
	// The primary stays; this records whether the new group reaches its users.
	return groupID, s.refreshPrimary(ctx, tx, f, groupID)
}

// leftBehind finishes the group an incident left: deleted when nothing is left in it, otherwise the
// leaving is logged and its primary chosen again.
func (s *Service) leftBehind(ctx context.Context, tx pgx.Tx, f fuser, groupID, incidentID int64, actor string, detail map[string]any) error {
	if groupID == 0 {
		return nil
	}
	tag, err := tx.Exec(ctx, `DELETE FROM fault_groups g WHERE g.id = $1 AND NOT EXISTS (SELECT 1 FROM fault_group_members m WHERE m.group_id = g.id)`, groupID)
	if err != nil {
		return fmt.Errorf("delete empty fault group: %w", err)
	}
	if tag.RowsAffected() == 1 {
		return nil
	}
	var who *int64
	if incidentID != 0 {
		who = &incidentID
	}
	if err := logGroup(ctx, tx, groupID, "left", who, actor, detail); err != nil {
		return err
	}
	return s.refreshPrimary(ctx, tx, f, groupID)
}

// refreshPrimary chooses the group's primary again, unless a person pinned one that is still a member.
func (s *Service) refreshPrimary(ctx context.Context, tx pgx.Tx, f fuser, groupID int64) error {
	var current *int64
	var pinned bool
	if err := tx.QueryRow(ctx, `SELECT primary_incident_id, primary_pinned FROM fault_groups WHERE id = $1`, groupID).Scan(&current, &pinned); err != nil {
		return fmt.Errorf("load fault group %d: %w", groupID, err)
	}
	members, err := loadItems(ctx, tx, `m.group_id = $1`, groupID)
	if err != nil || len(members) == 0 {
		return err
	}
	if len(members) <= maxPairwise {
		f.locate(members)
	}
	if pinned && current != nil {
		for _, m := range members {
			if m.ID == *current {
				return s.refreshImpact(ctx, tx, f, groupID, f.impactMembers(m, members))
			}
		}
	}
	keys := make([]string, len(members))
	for i, m := range members {
		keys[i] = m.GroupKey
	}
	flaps, err := s.loadFlapping(ctx, tx, keys)
	if err != nil {
		return err
	}
	for _, m := range members {
		m.Flap = flaps[m.GroupKey]
	}
	top, why := f.primary(members)
	if err := s.refreshImpact(ctx, tx, f, groupID, f.impactMembers(top, members)); err != nil {
		return err
	}
	if current != nil && *current == top.ID {
		encoded, _ := json.Marshal(why)
		var unchanged bool
		if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT incident_id = $2 AND detail->'reason' = $3::jsonb
			FROM fault_group_log WHERE group_id = $1 AND kind = 'primary' ORDER BY id DESC LIMIT 1), false)`,
			groupID, top.ID, string(encoded)).Scan(&unchanged); err != nil {
			return fmt.Errorf("load last primary decision: %w", err)
		}
		if unchanged {
			return nil
		}
		return logGroup(ctx, tx, groupID, "primary", &top.ID, "", map[string]any{"reason": why})
	}
	if _, err := tx.Exec(ctx, `UPDATE fault_groups SET primary_incident_id = $2, primary_pinned = false WHERE id = $1`, groupID, top.ID); err != nil {
		return fmt.Errorf("set fault group primary: %w", err)
	}
	detail := map[string]any{"reason": why}
	if current != nil {
		detail["from"] = *current
	}
	return logGroup(ctx, tx, groupID, "primary", &top.ID, "", detail)
}

// RefreshLegacyPrimaryReasons re-evaluates groups whose latest recorded decision still describes
// a single member. The original decisions are retained in the log.
func (s *Service) RefreshLegacyPrimaryReasons(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, `SELECT g.id FROM fault_groups g
		WHERE NOT g.primary_pinned AND g.primary_incident_id IS NOT NULL
		  AND EXISTS (SELECT 1 FROM fault_group_members m
		              WHERE m.group_id = g.id AND m.incident_id <> g.primary_incident_id)
		  AND (SELECT detail->'reason'->>'code' FROM fault_group_log
		       WHERE group_id = g.id AND kind = 'primary' ORDER BY id DESC LIMIT 1) = 'primary_only'
		ORDER BY g.id`)
	if err != nil {
		return fmt.Errorf("find fault groups with stale primary reasons: %w", err)
	}
	groups, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil || len(groups) == 0 {
		return err
	}
	f := s.fuser(ctx)
	for _, id := range groups {
		if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(fusionLock)); err != nil {
				return fmt.Errorf("lock fault groups: %w", err)
			}
			err := s.refreshPrimary(ctx, tx, f, id)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil // the group was merged or removed
			}
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}

// Each member contributes at most the first MaxImpactEntries+1 destinations.
// The extra destination proves truncation even when members share paths.
func (f fuser) impact(members []*fusionItem) *Impact {
	if f.view == nil {
		return nil
	}
	var entries []ImpactEntry
	for _, it := range members {
		if len(it.nodes) == 0 {
			continue
		}
		var first string
		if it.onHost && !f.hostFault(it) {
			first = strings.TrimSpace(it.Service)
			if first == "" {
				continue
			}
		}
		for _, entry := range f.view.Entries(it.nodes, f.cfg.Hops, first) {
			entry.Member = it.ID
			entries = append(entries, entry)
		}
	}
	if len(entries) == 0 {
		return nil
	}
	slices.SortFunc(entries, func(a, b ImpactEntry) int {
		return cmp.Or(cmp.Compare(len(a.Path), len(b.Path)), cmp.Compare(a.Member, b.Member), cmp.Compare(a.NodeID, b.NodeID))
	})
	result := &Impact{Member: entries[0].Member, Path: entries[0].Path}
	seen := map[int64]bool{}
	for _, e := range entries {
		if seen[e.NodeID] {
			continue
		}
		if len(result.Entries) == MaxImpactEntries {
			result.Truncated = true
			break
		}
		seen[e.NodeID] = true
		result.Entries = append(result.Entries, e)
	}
	return result
}

func (s *Service) refreshImpact(ctx context.Context, tx pgx.Tx, f fuser, groupID int64, members []*fusionItem) error {
	impact := f.impact(members)
	var encoded []byte
	if impact != nil {
		encoded, _ = json.Marshal(impact)
	}
	if _, err := tx.Exec(ctx, `UPDATE fault_groups SET impact = $2 WHERE id = $1 AND impact IS DISTINCT FROM $2`, groupID, encoded); err != nil {
		return fmt.Errorf("set fault group impact: %w", err)
	}
	return nil
}

func logGroup(ctx context.Context, tx pgx.Tx, groupID int64, kind string, incidentID *int64, actor string, detail map[string]any) error {
	encoded, _ := json.Marshal(detail)
	if _, err := tx.Exec(ctx, `INSERT INTO fault_group_log (group_id, kind, incident_id, actor, detail) VALUES ($1, $2, $3, $4, $5)`,
		groupID, kind, incidentID, actor, string(encoded)); err != nil {
		return fmt.Errorf("log fault group: %w", err)
	}
	return nil
}

// Corrections by people.

var errGroupNotFound = errors.New("fault group not found")

// regroup runs a person's correction of an incident's group: "remove" takes it out into a group of
// its own, "move" puts it into group target, "primary" makes it its group's primary. The rules
// respect it afterwards: an incident taken out of a group is never put together with its members
// again by them, one a person placed is not moved by them, and a primary a person chose stays while
// it is a member.
func (s *Service) regroup(ctx context.Context, id int64, action string, target, expected int64, user auth.User) error {
	f := s.fuser(ctx) // before the transaction: see Service.fuser
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return s.regroupIn(ctx, tx, f, id, action, target, expected, user)
	})
}

func (s *Service) regroupIn(ctx context.Context, tx pgx.Tx, f fuser, id int64, action string, target, expected int64, user auth.User) error {
	actor := cmp.Or(user.DisplayName, user.Username)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(fusionLock)); err != nil {
		return fmt.Errorf("lock fault groups: %w", err)
	}
	selfs, err := loadItems(ctx, tx, `i.id = $1`, id)
	if err != nil {
		return err
	}
	if len(selfs) == 0 {
		return errNotFound
	}
	self := selfs[0]
	if expected != 0 && self.GroupID != expected {
		return conflictError{code: "group_changed", text: "事件已不在故障组里，这条建议已过时"}
	}
	if self.GroupID == 0 {
		return errGroupNotFound
	}
	var others int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM fault_group_members WHERE group_id = $1 AND incident_id <> $2`, self.GroupID, id).Scan(&others); err != nil {
		return fmt.Errorf("count fault group: %w", err)
	}
	var code string
	var params map[string]any
	to := self.GroupID // the group it is in afterwards, for the audit
	switch action {
	case "remove":
		if others == 0 {
			return conflictError{code: "group_alone", text: "事件已经单独成组"}
		}
		if err := exclude(ctx, tx, id, self.GroupID); err != nil {
			return err
		}
		newID, err := s.newGroup(ctx, tx, f, id, SourceManual, actor, self.StartedAt)
		if err != nil {
			return err
		}
		if err := s.leftBehind(ctx, tx, f, self.GroupID, id, actor, map[string]any{"to": newID}); err != nil {
			return err
		}
		to = newID
		code, params = TimelineGroupRemoved, map[string]any{"group": self.GroupID}
	case "move":
		if target == self.GroupID {
			return conflictError{code: "group_same", text: "事件已经在这个故障组里"}
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM fault_groups WHERE id = $1)`, target).Scan(&exists); err != nil {
			return fmt.Errorf("find fault group: %w", err)
		}
		if !exists {
			return errGroupNotFound
		}
		if others > 0 {
			if err := exclude(ctx, tx, id, self.GroupID); err != nil {
				return err
			}
		}
		// A person putting it together with the members of target undoes taking it apart from them.
		if _, err := tx.Exec(ctx, `DELETE FROM fault_group_exclusions x USING fault_group_members gm
			WHERE gm.group_id = $2 AND `+excludedBy, id, target); err != nil {
			return fmt.Errorf("clear exclusion: %w", err)
		}
		if err := s.join(ctx, tx, id, target, SourceManual, nil, 0, []Reason{{Code: "manual"}}, actor, self.StartedAt); err != nil {
			return err
		}
		if err := s.refreshPrimary(ctx, tx, f, target); err != nil {
			return err
		}
		if err := s.leftBehind(ctx, tx, f, self.GroupID, id, actor, map[string]any{"to": target}); err != nil {
			return err
		}
		to = target
		code, params = TimelineGroupMoved, map[string]any{"group": target}
	case "primary":
		if _, err := tx.Exec(ctx, `UPDATE fault_groups SET primary_incident_id = $2, primary_pinned = true WHERE id = $1`, self.GroupID, id); err != nil {
			return fmt.Errorf("set fault group primary: %w", err)
		}
		if err := s.refreshPrimary(ctx, tx, f, self.GroupID); err != nil {
			return err
		}
		if err := logGroup(ctx, tx, self.GroupID, "primary", &id, actor, map[string]any{"reason": Reason{Code: "primary_manual"}}); err != nil {
			return err
		}
		code, params = TimelineGroupPrimary, map[string]any{"group": self.GroupID}
	default:
		return fmt.Errorf("unknown group action %q", action)
	}
	if err := addTimeline(ctx, tx, id, "human", actor, code, params, ""); err != nil {
		return err
	}
	auditTarget := fmt.Sprintf("incident:%d group:%d", id, self.GroupID)
	if to != self.GroupID {
		auditTarget = fmt.Sprintf("incident:%d group:%d->%d", id, self.GroupID, to)
	}
	if err := auth.AuditDetailIn(ctx, tx, user.Username, "incident.group_"+action, auditTarget,
		map[string]any{"from_group": self.GroupID, "to_group": to}); err != nil {
		return err
	}
	if action == "move" || action == "remove" {
		inc, err := getIncident(ctx, tx, id)
		if err != nil {
			return err
		}
		for _, hook := range s.regroupHooks {
			if err := hook(ctx, tx, Change{Kind: ChangeRegrouped, Incident: inc}); err != nil {
				return err
			}
		}
	}
	return nil
}

// exclude records that a person took the incident apart from every other member of the group, one
// pair each (the smaller id first): the rules never put it together with any of them again, in
// whatever group either ends up.
func exclude(ctx context.Context, tx pgx.Tx, id, groupID int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO fault_group_exclusions (incident_a, incident_b)
		SELECT LEAST($1, incident_id), GREATEST($1, incident_id) FROM fault_group_members
		 WHERE group_id = $2 AND incident_id <> $1
		ON CONFLICT DO NOTHING`, id, groupID)
	if err != nil {
		return fmt.Errorf("record exclusion: %w", err)
	}
	return nil
}

// Reading groups.

// groupFilter narrows the group list: a group matches when any member has one of the statuses and its
// most severe member has one of the severities.
type groupFilter struct {
	statuses   []string
	severities []string
	limit      int
	offset     int
}

// maxListedMembers is how many members of each group the list carries; the detail has them all.
const maxListedMembers = 50

func (s *Service) listGroups(ctx context.Context, q db, f groupFilter) ([]Group, int, error) {
	const where = ` FROM fault_groups g
		JOIN LATERAL (SELECT min(i.severity) AS severity, max(COALESCE(e.began, i.started_at)) AS latest, count(*) AS n
		                FROM fault_group_members m JOIN incidents i ON i.id = m.incident_id
		                LEFT JOIN LATERAL (SELECT max(started_at) AS began FROM incident_episodes WHERE incident_id = i.id) e ON true
		               WHERE m.group_id = g.id) s ON s.n > 0
		WHERE ($1::text[] IS NULL OR EXISTS (SELECT 1 FROM fault_group_members m JOIN incidents i ON i.id = m.incident_id
		                                      WHERE m.group_id = g.id AND i.status = ANY($1)))
		  AND ($2::text[] IS NULL OR s.severity = ANY($2))`
	var total int
	if err := q.QueryRow(ctx, `SELECT count(*)`+where, f.statuses, f.severities).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count fault groups: %w", err)
	}
	rows, err := q.Query(ctx, `SELECT g.id`+where+` ORDER BY s.latest DESC, g.id DESC LIMIT $3 OFFSET $4`,
		f.statuses, f.severities, f.limit, f.offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list fault groups: %w", err)
	}
	groupIDs, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, 0, fmt.Errorf("list fault groups: %w", err)
	}
	groups, err := s.loadGroups(ctx, q, groupIDs, maxListedMembers)
	return groups, total, err
}

// loadGroups reads the groups in the order given, each with up to limit members.
func (s *Service) loadGroups(ctx context.Context, q db, groupIDs []int64, limit int) ([]Group, error) {
	out := make([]Group, 0, len(groupIDs))
	if len(groupIDs) == 0 {
		return out, nil
	}
	byID := map[int64]*Group{}
	rows, err := q.Query(ctx, `SELECT id, COALESCE(primary_incident_id, 0), primary_pinned, started_at, impact FROM fault_groups WHERE id = ANY($1)`, groupIDs)
	if err != nil {
		return nil, fmt.Errorf("load fault groups: %w", err)
	}
	var g Group
	var impact []byte
	if _, err := pgx.ForEachRow(rows, []any{&g.ID, &g.PrimaryID, &g.PrimaryPinned, &g.StartedAt, &impact}, func() error {
		copied := g
		if impact != nil {
			if err := json.Unmarshal(impact, &copied.Impact); err != nil {
				return fmt.Errorf("decode fault group impact: %w", err)
			}
		}
		copied.Members = []GroupMember{}
		byID[g.ID] = &copied
		return nil
	}); err != nil {
		return nil, fmt.Errorf("load fault groups: %w", err)
	}
	rows, err = q.Query(ctx, selectGroupMembers+` WHERE m.group_id = ANY($1)
		ORDER BY m.group_id, i.started_at, i.id`, groupIDs)
	if err != nil {
		return nil, fmt.Errorf("load fault group members: %w", err)
	}
	var members []GroupMember
	var groupOf []int64
	for rows.Next() {
		gid, gm, err := scanGroupMember(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		members = append(members, gm)
		groupOf = append(groupOf, gid)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("load fault group members: %w", err)
	}
	keys := make([]string, len(members))
	for i, gm := range members {
		keys[i] = gm.GroupKey
	}
	flaps, err := s.loadFlapping(ctx, q, keys)
	if err != nil {
		return nil, err
	}
	for i := range members {
		members[i].Flapping = flaps[members[i].GroupKey]
		grp := byID[groupOf[i]]
		if grp == nil {
			continue
		}
		grp.MemberCount++
		summarize(grp, members[i].Incident)
		if members[i].ID == grp.PrimaryID {
			grp.Members = append([]GroupMember{members[i]}, grp.Members...)
		} else {
			grp.Members = append(grp.Members, members[i])
		}
	}
	for _, id := range groupIDs {
		grp := byID[id]
		if grp == nil {
			continue
		}
		if len(grp.Members) > limit {
			grp.Members = grp.Members[:limit]
		}
		if grp.Status == StatusFiring || grp.Status == StatusAcknowledged {
			grp.EndedAt = nil // going on; otherwise it ended at the last recovery or close among the members
		}
		out = append(out, *grp)
	}
	return out, nil
}

const selectGroupMembers = `SELECT m.group_id, m.source, m.related_to, m.score, m.reasons, m.joined_at,
	(SELECT e.started_at FROM incident_episodes e WHERE e.incident_id = i.id ORDER BY e.id DESC LIMIT 1), ` + incidentColumns + `
	FROM fault_group_members m JOIN incidents i ON i.id = m.incident_id`

func scanGroupMember(row pgx.Row) (int64, GroupMember, error) {
	var gm GroupMember
	var gid int64
	var reasons []byte
	inc, err := scanIncident(rowFunc(func(dest ...any) error {
		return row.Scan(append([]any{&gid, &gm.Source, &gm.RelatedTo, &gm.Score, &reasons, &gm.JoinedAt, &gm.EpisodeStartedAt}, dest...)...)
	}))
	if err != nil {
		return 0, GroupMember{}, err
	}
	gm.Incident = inc
	if err := json.Unmarshal(reasons, &gm.Reasons); err != nil {
		return 0, GroupMember{}, fmt.Errorf("decode reasons: %w", err)
	}
	return gid, gm, nil
}

// GroupMember returns the incident's membership in this fault group, or nil if it is not a member.
func (s *Service) GroupMember(ctx context.Context, groupID, incidentID int64) (*GroupMember, error) {
	return s.groupMember(ctx, s.pool, groupID, incidentID)
}

// GroupMemberIn looks up the membership within the caller's transaction.
func (s *Service) GroupMemberIn(ctx context.Context, tx pgx.Tx, groupID, incidentID int64) (*GroupMember, error) {
	return s.groupMember(ctx, tx, groupID, incidentID)
}

func (s *Service) groupMember(ctx context.Context, q db, groupID, incidentID int64) (*GroupMember, error) {
	_, gm, err := scanGroupMember(q.QueryRow(ctx, selectGroupMembers+` WHERE m.group_id = $1 AND m.incident_id = $2`, groupID, incidentID))
	if errors.Is(err, errNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load fault group member: %w", err)
	}
	flaps, err := s.loadFlapping(ctx, q, []string{gm.GroupKey})
	if err != nil {
		return nil, err
	}
	gm.Flapping = flaps[gm.GroupKey]
	return &gm, nil
}

var statusRank = map[string]int{StatusFiring: 4, StatusAcknowledged: 3, StatusResolved: 2, StatusClosed: 1}

// summarize folds a member into the group's severity, status and end.
func summarize(g *Group, inc Incident) {
	if g.Severity == "" || inc.Severity < g.Severity {
		g.Severity = inc.Severity
	}
	if statusRank[inc.Status] > statusRank[g.Status] {
		g.Status = inc.Status
	}
	end := inc.ResolvedAt
	if end == nil {
		end = inc.ClosedAt
	}
	if end != nil && (g.EndedAt == nil || end.After(*g.EndedAt)) {
		at := *end
		g.EndedAt = &at
	}
}

// rowFunc lets scanIncident read the incident columns that follow others in a row.
type rowFunc func(dest ...any) error

func (f rowFunc) Scan(dest ...any) error { return f(dest...) }

// groupOf returns the group of an incident with all its members and its log.
func (s *Service) groupOf(ctx context.Context, q db, incidentID int64) (*Group, error) {
	var groupID int64
	err := q.QueryRow(ctx, `SELECT group_id FROM fault_group_members WHERE incident_id = $1`, incidentID).Scan(&groupID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find fault group: %w", err)
	}
	return s.groupByID(ctx, q, groupID)
}

func (s *Service) groupByID(ctx context.Context, q db, groupID int64) (*Group, error) {
	groups, err := s.loadGroups(ctx, q, []int64{groupID}, 1000)
	if err != nil || len(groups) == 0 {
		return nil, err
	}
	g := groups[0]
	g.FlappingDuration = s.fusion.FlappingDuration
	rows, err := q.Query(ctx, `SELECT id, at, kind, incident_id, actor, detail FROM fault_group_log WHERE group_id = $1 ORDER BY id DESC LIMIT 200`, groupID)
	if err != nil {
		return nil, fmt.Errorf("load fault group log: %w", err)
	}
	g.Log, err = pgx.CollectRows(rows, pgx.RowToStructByPos[GroupLog])
	if err != nil {
		return nil, fmt.Errorf("load fault group log: %w", err)
	}
	return &g, nil
}
