package incidents

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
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

	Category Category `json:"-"` // outside the group: the category it is folded into when not listed
}

// Category is what incidents outside the group not listed in detail are summed up by.
type Category struct {
	Rule       string `json:"rule"`
	ObjectKind string `json:"object_kind"`
	Scope      string `json:"scope"` // the host of a process or container, a Pod's cluster and namespace, else the environment
}

// ConcurrentCategory sums up incidents outside the group not listed in detail.
type ConcurrentCategory struct {
	Category
	Severity    string    `json:"severity"` // the most severe
	Count       int       `json:"count"`
	IncidentIDs []int64   `json:"incident_ids"`
	From        time.Time `json:"from"` // the earliest episode start
	To          time.Time `json:"to"`   // the latest episode start
}

// Fold adds it to its category in cats, a new one when none is yet, keeping the largest first.
func Fold(cats []ConcurrentCategory, it ConcurrentItem) []ConcurrentCategory {
	i := slices.IndexFunc(cats, func(c ConcurrentCategory) bool { return c.Category == it.Category })
	if i < 0 {
		cats = append(cats, ConcurrentCategory{Category: it.Category, Severity: it.Severity, From: it.EpisodeStart, To: it.EpisodeStart})
		i = len(cats) - 1
	}
	c := &cats[i]
	c.Count++
	c.IncidentIDs = append(c.IncidentIDs, it.ID)
	c.Severity = min(c.Severity, it.Severity)
	if it.EpisodeStart.Before(c.From) {
		c.From = it.EpisodeStart
	}
	if it.EpisodeStart.After(c.To) {
		c.To = it.EpisodeStart
	}
	slices.SortStableFunc(cats, func(a, b ConcurrentCategory) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Rule, b.Rule), cmp.Compare(a.ObjectKind, b.ObjectKind), cmp.Compare(a.Scope, b.Scope))
	})
	return cats
}

func categoryOf(it ConcurrentItem) Category {
	c := Category{
		Rule:       cmp.Or(it.Rule, ruleOf(it.Labels), strings.TrimSpace(it.Labels["source"])),
		ObjectKind: cmp.Or(it.ObjectKind, strings.TrimSpace(it.Labels["restart_form"])),
	}
	// A restart incident's object key is form/host/name, or pod/cluster/namespace/pod/container.
	if key := strings.Split(it.Labels["restart_object"], "/"); len(key) >= 3 {
		c.Scope = key[1]
		if key[0] == ObjectPod {
			c.Scope = key[1] + "/" + key[2]
		}
		return c
	}
	parts := objectParts(it.Labels)
	if c.ObjectKind == "" && len(parts) > 0 {
		c.ObjectKind = parts[0].kind
	}
	scope := ScopeOf(it.Labels)
	switch c.ObjectKind {
	case ObjectPod:
		c.Scope = strings.TrimRight(scope.Cluster+"/"+scope.Namespace, "/")
	case ObjectProcess, ObjectContainer:
		for _, part := range parts {
			if part.kind == ObjectHost || part.kind == ObjectInstance {
				c.Scope = part.value
				break
			}
		}
	default:
		c.Scope = strings.TrimRight(strings.Join([]string{scope.Cluster, scope.Namespace, scope.ServiceNamespace, scope.Environment}, "/"), "/")
	}
	return c
}

// ConcurrentAlerts is the window around a fault.
type ConcurrentAlerts struct {
	GroupID   int64            `json:"group_id"`
	PrimaryID int64            `json:"primary_id"`
	From      time.Time        `json:"from"`
	To        time.Time        `json:"to"`
	InGroup   []ConcurrentItem `json:"in_group"` // earliest first
	Outside   []ConcurrentItem `json:"outside"`  // earliest first, the most related kept

	OutsideCategories []ConcurrentCategory `json:"outside_categories,omitempty"`
}

// Concurrent lists the incidents that fired between from and to (any episode overlapping it), and
// every member of the incident's group whenever it fired. It lists up to limit outside incidents in
// detail (the most related, then the closest in time) and groups the rest into categories.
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
	for i := range out.Outside {
		out.Outside[i].Category = categoryOf(out.Outside[i])
		if i >= limit {
			out.OutsideCategories = Fold(out.OutsideCategories, out.Outside[i])
		}
	}
	out.Outside = out.Outside[:min(len(out.Outside), limit)]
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

// EvidenceObserved is the code of the evidence an investigation observed for an attach: a cited call of
// its run that observed the system and named the incident's object (checked by the investigation module).
const EvidenceObserved = "observed"

// AttachByInvestigation puts an incident into a group when an investigation judged it related and
// fusion finds a structural relation to a member or observed carries EvidenceObserved.
// The incident must have no group or be alone in an automatic group, and a person must not have
// taken it out of this group.
// A person undoes it like any membership: by taking the incident out again.
// then runs in the same transaction and receives the old group and evidence if attached, so what the caller
// records of it commits or rolls back together with the move.
func (s *Service) AttachByInvestigation(ctx context.Context, incidentID, groupID, reportID int64, relation string,
	observed *Reason, then func(tx pgx.Tx, attached bool, fromGroup int64, evidence Reason) error) (attached bool, err error) {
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
			return then(tx, false, 0, Reason{})
		}
		self := selfs[0]
		if self.GroupID == groupID || self.GroupID != 0 && self.Source != SourceAuto {
			return then(tx, false, 0, Reason{})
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
			return then(tx, false, 0, Reason{})
		}
		members, err := loadItems(ctx, tx, `i.id IN (SELECT incident_id FROM fault_group_members WHERE group_id = $1) AND i.id <> $2`, groupID, incidentID)
		if err != nil {
			return err
		}
		f.locate(append([]*fusionItem{self}, members...))
		var evidence Reason
		var relatedTo *int64
		var score int
		for _, m := range members {
			rel := f.pair(self, m)
			if rel.score > 0 && (relatedTo == nil || rel.score > score || rel.score == score && m.ID < *relatedTo) {
				evidence, relatedTo, score = rel.reasons[0], &m.ID, rel.score
			}
		}
		if relatedTo == nil {
			if observed == nil || observed.Code != EvidenceObserved {
				return then(tx, false, 0, Reason{})
			}
			evidence = *observed
		}
		reasons := []Reason{evidence, {Code: "investigation", Params: map[string]any{"report": reportID, "relation": relation}}}
		if err := s.join(ctx, tx, incidentID, groupID, SourceInvestigation, relatedTo, score, reasons, "", self.StartedAt); err != nil {
			return err
		}
		if err := s.refreshPrimary(ctx, tx, f, groupID); err != nil {
			return err
		}
		if err := s.leftBehind(ctx, tx, f, self.GroupID, incidentID, "", nil); err != nil {
			return err
		}
		if err := addTimeline(ctx, tx, incidentID, "ai", "", TimelineGroupAttached, map[string]any{"report": reportID, "group": groupID, "evidence": evidence.Code}, ""); err != nil {
			return err
		}
		attached = true
		return then(tx, true, self.GroupID, evidence)
	})
	return attached, err
}

// RemoveFromGroupIn removes an incident from its group in the caller's transaction. It does not read the
// topology (the caller holds a connection): the new primaries are chosen by severity and time.
func (s *Service) RemoveFromGroupIn(ctx context.Context, tx pgx.Tx, incidentID, expectedGroup int64, user auth.User) error {
	return s.regroupIn(ctx, tx, fuser{cfg: s.fusion, delays: s.cachedRuleDelays()}, incidentID, "remove", 0, expectedGroup, user)
}

// MoveToGroupIn moves an incident to another group in the caller's transaction.
func (s *Service) MoveToGroupIn(ctx context.Context, tx pgx.Tx, incidentID, groupID, expectedGroup int64, user auth.User) error {
	return s.regroupIn(ctx, tx, fuser{cfg: s.fusion, delays: s.cachedRuleDelays()}, incidentID, "move", groupID, expectedGroup, user)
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
