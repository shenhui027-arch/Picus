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
)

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
