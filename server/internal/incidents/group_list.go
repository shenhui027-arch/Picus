package incidents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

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
