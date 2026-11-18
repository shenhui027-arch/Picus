package incidents

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
)

// Concurrent alerts: everything that fired around an incident's fault, split into its fault group
// and the rest, each with how its object relates to the primary's in the topology and why the rules
// grouped it (or would not). An investigation reads it to tell symptoms from the cause and from noise.

// ConcurrentItem is one incident that fired in the window.
type ConcurrentItem struct {
	Incident
	EpisodeStart time.Time  `json:"episode_start"` // the start of its episode in the window (the latest that began by To)
	EpisodeEnd   *time.Time `json:"episode_end"`
	Episodes     int        `json:"episodes"` // how many times it started firing, this one included
	InGroup      bool       `json:"in_group"`
	Primary      bool       `json:"primary"`
	// Link is how its object relates to the primary's; nil when the topology does not know either,
	// or for the primary itself. LinkKnown tells "no relation found" (true, Link nil) from "unknown".
	Link      *Link    `json:"link"`
	LinkKnown bool     `json:"link_known"`
	Reasons   []Reason `json:"reasons"`    // a member's grounds of membership; for the rest, what the rules found
	RelatedTo *int64   `json:"related_to"` // a member: the member it was found related to
	Score     int      `json:"score"`      // the rules' score against the primary (the rest only)
	Flapping  Flapping `json:"flapping"`
}

// ConcurrentAlerts is the window around a fault.
type ConcurrentAlerts struct {
	GroupID   int64            `json:"group_id"`
	PrimaryID int64            `json:"primary_id"`
	From      time.Time        `json:"from"`
	To        time.Time        `json:"to"`
	InGroup   []ConcurrentItem `json:"in_group"` // earliest first
	Outside   []ConcurrentItem `json:"outside"`  // earliest first, the most related kept
	// OutsideOmitted counts the incidents outside the group left out over the limit, the least related first.
	OutsideOmitted int `json:"outside_omitted"`
}

// Concurrent lists the incidents that fired between from and to (any episode overlapping it), and
// every member of the incident's group whenever it fired. At most limit incidents outside the group
// are kept: the most related to the primary, then the closest in time.
func (s *Service) Concurrent(ctx context.Context, incidentID int64, from, to time.Time, limit int) (ConcurrentAlerts, error) {
	out := ConcurrentAlerts{From: from, To: to, InGroup: []ConcurrentItem{}, Outside: []ConcurrentItem{}}
	group, err := s.groupOf(ctx, s.pool, incidentID)
	if err != nil {
		return out, err
	}
	members := map[int64]GroupMember{}
	if group != nil {
		out.GroupID, out.PrimaryID = group.ID, group.PrimaryID
	} else {
		out.PrimaryID = incidentID
	}
	if out.PrimaryID == 0 {
		out.PrimaryID = incidentID
	}
	rows, err := s.pool.Query(ctx, `SELECT `+incidentColumns+`, m.related_to, COALESCE(m.reasons, '[]'::jsonb)
		FROM incidents i LEFT JOIN fault_group_members m ON m.incident_id = i.id
		WHERE m.group_id = $1 OR ($1 = 0 AND i.id = $2)`, out.GroupID, incidentID)
	if err != nil {
		return out, fmt.Errorf("list concurrent group members: %w", err)
	}
	found, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Incident, error) {
		var m GroupMember
		var reasons []byte
		inc, err := scanIncident(rowFunc(func(dest ...any) error {
			return row.Scan(append(dest, &m.RelatedTo, &reasons)...)
		}))
		if err != nil {
			return inc, err
		}
		if err := json.Unmarshal(reasons, &m.Reasons); err != nil {
			return inc, err
		}
		members[inc.ID] = m
		return inc, nil
	})
	if err != nil {
		return out, fmt.Errorf("list concurrent group members: %w", err)
	}
	memberIDs := ids2(found)
	rows, err = s.pool.Query(ctx, `SELECT `+incidentColumns+` FROM incidents i
		WHERE NOT (i.id = ANY($1)) AND EXISTS (SELECT 1 FROM incident_episodes e WHERE e.incident_id = i.id
		      AND e.started_at <= $3 AND COALESCE(e.ended_at, 'infinity') >= $2)
		ORDER BY i.id DESC LIMIT 2000`, memberIDs, from, to)
	if err != nil {
		return out, fmt.Errorf("list concurrent incidents: %w", err)
	}
	outside, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Incident, error) { return scanIncident(row) })
	if err != nil {
		return out, fmt.Errorf("list concurrent incidents: %w", err)
	}
	found = append(found, outside...)
	if len(found) == 0 {
		return out, nil
	}
	ids := ids2(found)
	rows, err = s.pool.Query(ctx, `SELECT i.id, COALESCE(e.started_at, i.started_at), e.ended_at, COALESCE(e.episodes, 0)
		FROM incidents i LEFT JOIN LATERAL (
			SELECT started_at, ended_at, count(*) OVER () AS episodes FROM incident_episodes
			WHERE incident_id = i.id AND started_at <= $2 ORDER BY started_at DESC, id DESC LIMIT 1
		) e ON true WHERE i.id = ANY($1)`, ids, to)
	if err != nil {
		return out, fmt.Errorf("read concurrent episodes: %w", err)
	}
	episodes := map[int64]ConcurrentItem{}
	var episode ConcurrentItem
	if _, err := pgx.ForEachRow(rows, []any{&episode.ID, &episode.EpisodeStart, &episode.EpisodeEnd, &episode.Episodes}, func() error {
		episodes[episode.ID] = episode
		return nil
	}); err != nil {
		return out, fmt.Errorf("read concurrent episodes: %w", err)
	}
	items, err := loadItems(ctx, s.pool, `i.id = ANY($1)`, ids)
	if err != nil {
		return out, err
	}
	keys := make([]string, len(items))
	byID := map[int64]*fusionItem{}
	for i, it := range items {
		episode := episodes[it.ID]
		it.StartedAt, it.EndedAt = episode.EpisodeStart, episode.EpisodeEnd
		it.Status = "" // score the selected episode using its times
		keys[i] = it.GroupKey
		byID[it.ID] = it
	}
	flaps, err := s.loadFlapping(ctx, s.pool, keys)
	if err != nil {
		return out, err
	}
	f := s.fuser(ctx)
	f.locate(items)
	primary := byID[out.PrimaryID]
	for _, inc := range found {
		it := byID[inc.ID]
		if it == nil {
			continue
		}
		c := episodes[inc.ID]
		c.Incident, c.Primary, c.Flapping, c.Reasons = inc, inc.ID == out.PrimaryID, flaps[it.GroupKey], []Reason{}
		if primary != nil && !c.Primary {
			if f.view != nil && len(it.nodes) > 0 && len(primary.nodes) > 0 {
				c.LinkKnown = true
				if link := f.view.Link(it.nodes, primary.nodes, f.cfg.Hops); link.Kind != "" {
					c.Link = &link
				}
			}
		}
		if m, ok := members[inc.ID]; ok {
			c.InGroup, c.Reasons, c.RelatedTo = true, m.Reasons, m.RelatedTo
			out.InGroup = append(out.InGroup, c)
			continue
		}
		if primary != nil {
			rel := f.pair(it, primary)
			c.Score = rel.score
			if rel.reasons != nil {
				c.Reasons = rel.reasons
			}
		}
		out.Outside = append(out.Outside, c)
	}
	// The most related outside the group first, then the closest in time to the primary.
	anchor := from
	if episode, ok := episodes[out.PrimaryID]; ok {
		anchor = episode.EpisodeStart
	}
	slices.SortStableFunc(out.Outside, func(a, b ConcurrentItem) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), cmp.Compare(gap(a.EpisodeStart, anchor), gap(b.EpisodeStart, anchor)), cmp.Compare(a.ID, b.ID))
	})
	if len(out.Outside) > limit {
		out.OutsideOmitted = len(out.Outside) - limit
		out.Outside = out.Outside[:limit]
	}
	byStart := func(a, b ConcurrentItem) int {
		return cmp.Or(a.EpisodeStart.Compare(b.EpisodeStart), cmp.Compare(a.ID, b.ID))
	}
	slices.SortStableFunc(out.InGroup, byStart)
	slices.SortStableFunc(out.Outside, byStart)
	return out, nil
}

func gap(a, b time.Time) time.Duration { return a.Sub(b).Abs() }

func ids2(incs []Incident) []int64 {
	out := make([]int64, 0, len(incs))
	for _, inc := range incs {
		out = append(out, inc.ID)
	}
	return out
}

// AttachByInvestigation puts an incident into a group because an investigation judged it related.
// It is done only while the incident has no group or is alone in an automatic group (taking one out
// of another fault would break that one) and a person has not taken it out of this group; attached
// says whether it was.
// A person undoes it like any membership: by taking the incident out again.
// then runs in the same transaction and receives the old group if attached, so what the caller
// records of it commits or rolls back together with the move.
func (s *Service) AttachByInvestigation(ctx context.Context, incidentID, groupID, reportID int64, relation string,
	then func(tx pgx.Tx, attached bool, fromGroup int64) error) (attached bool, err error) {
	f := s.fuser(ctx)
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(fusionLock)); err != nil {
			return fmt.Errorf("lock fault groups: %w", err)
		}
		selfs, err := loadItems(ctx, tx, `i.id = $1`, incidentID)
		if err != nil {
			return err
		}
		if len(selfs) == 0 {
			return then(tx, false, 0)
		}
		self := selfs[0]
		if self.GroupID == groupID || self.GroupID != 0 && self.Source != SourceAuto {
			return then(tx, false, 0)
		}
		var others, excluded int
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM fault_group_members WHERE group_id = $1 AND incident_id <> $2),
			(SELECT count(*) FROM fault_group_members gm JOIN fault_group_exclusions x
			   ON x.incident_a = LEAST($2::bigint, gm.incident_id) AND x.incident_b = GREATEST($2::bigint, gm.incident_id)
			  WHERE gm.group_id = $3),
			EXISTS (SELECT 1 FROM fault_groups WHERE id = $3)`, self.GroupID, incidentID, groupID).Scan(&others, &excluded, &exists); err != nil {
			return fmt.Errorf("check fault groups: %w", err)
		}
		if others > 0 || excluded > 0 || !exists {
			return then(tx, false, 0)
		}
		reasons := []Reason{{Code: "investigation", Params: map[string]any{"report": reportID, "relation": relation}}}
		if err := s.join(ctx, tx, incidentID, groupID, SourceInvestigation, nil, 0, reasons, "", self.StartedAt); err != nil {
			return err
		}
		if err := s.refreshPrimary(ctx, tx, f, groupID); err != nil {
			return err
		}
		if err := s.leftBehind(ctx, tx, f, self.GroupID, incidentID, "", nil); err != nil {
			return err
		}
		if err := addTimeline(ctx, tx, incidentID, "ai", "", fmt.Sprintf("调查报告 #%d 判断它与故障组 #%d 相关，已并入（可移出）", reportID, groupID)); err != nil {
			return err
		}
		attached = true
		return then(tx, true, self.GroupID)
	})
	return attached, err
}

// RemoveFromGroup takes an incident out of its group for a person, as the console's "remove" does.
func (s *Service) RemoveFromGroup(ctx context.Context, incidentID, expectedGroup int64, user auth.User) error {
	return s.regroup(ctx, incidentID, "remove", 0, expectedGroup, user)
}

// RemoveFromGroupIn is RemoveFromGroup inside the caller's transaction. It does not read the
// topology (the caller holds a connection): the new primaries are chosen by severity and time.
func (s *Service) RemoveFromGroupIn(ctx context.Context, tx pgx.Tx, incidentID, expectedGroup int64, user auth.User) error {
	return s.regroupIn(ctx, tx, fuser{cfg: s.fusion}, incidentID, "remove", 0, expectedGroup, user)
}

// MoveToGroup puts an incident into another group for a person, as the console's "move" does.
func (s *Service) MoveToGroup(ctx context.Context, incidentID, groupID int64, user auth.User) error {
	return s.regroup(ctx, incidentID, "move", groupID, 0, user)
}

// MoveToGroupIn is MoveToGroup inside the caller's transaction, likewise.
func (s *Service) MoveToGroupIn(ctx context.Context, tx pgx.Tx, incidentID, groupID, expectedGroup int64, user auth.User) error {
	return s.regroupIn(ctx, tx, fuser{cfg: s.fusion}, incidentID, "move", groupID, expectedGroup, user)
}

// GroupByID returns a fault group by its id with all its members; nil when it no longer exists.
func (s *Service) GroupByID(ctx context.Context, groupID int64) (*Group, error) {
	return s.groupByID(ctx, s.pool, groupID)
}

// GroupByIDIn is GroupByID inside the caller's transaction.
func (s *Service) GroupByIDIn(ctx context.Context, tx pgx.Tx, groupID int64) (*Group, error) {
	return s.groupByID(ctx, tx, groupID)
}

// LockGroupsIn serializes fault group changes inside the caller's transaction.
func (s *Service) LockGroupsIn(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(fusionLock)); err != nil {
		return fmt.Errorf("lock fault groups: %w", err)
	}
	return nil
}
