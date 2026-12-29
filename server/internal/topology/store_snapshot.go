package topology

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/topology/discover"
)

// snapshot is the whole graph as stored at one moment, with the database time it was read at.
type snapshot struct {
	nodes     []nodeRow
	edges     []edgeRow
	aliases   []aliasRow // aliases of host nodes
	now       time.Time
	prevJoins map[int64]traceJoin
	// What presence is judged from (presence.go): the sources' runs, people's decisions to keep
	// disconnected objects, the states last recorded, and what people removed.
	runs      []run
	acks      map[string]*time.Time // object -> the last sighting it was acknowledged at
	states    map[string]presenceRow
	removals  map[string]time.Time // removalKey -> when it was last removed
	cursor    int64
	aliasKeys map[int64][]string // node -> alias removal keys for recently created nodes
}

// load reads the nodes, source sightings, edges, host aliases and presence in one consistent snapshot.
func (s *store) load(ctx context.Context) (snapshot, error) {
	var snap snapshot
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		snap, err = s.loadIn(ctx, tx)
		return err
	})
	if err != nil {
		return snap, fmt.Errorf("load topology: %w", err)
	}
	return snap, nil
}

func (s *store) loadIn(ctx context.Context, tx pgx.Tx) (snapshot, error) {
	var snap snapshot
	if s.previousTraceJoins != nil {
		snap.prevJoins = s.previousTraceJoins()
	}
	if err := tx.QueryRow(ctx, `SELECT now()`).Scan(&snap.now); err != nil {
		return snap, err
	}
	rows, err := tx.Query(ctx, `SELECT id, kind, key, COALESCE(owner_id, 0), name, attrs, manual, created_at FROM topology_nodes ORDER BY id`)
	if err != nil {
		return snap, err
	}
	snap.nodes, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (nodeRow, error) {
		var n nodeRow
		err := row.Scan(&n.ID, &n.Kind, &n.Key, &n.OwnerID, &n.Name, &n.Attrs, &n.Manual, &n.CreatedAt)
		return n, err
	})
	if err != nil {
		return snap, err
	}
	index := make(map[int64]int, len(snap.nodes))
	for i, n := range snap.nodes {
		index[n.ID] = i
	}
	rows, err = tx.Query(ctx, `SELECT node_id, source, weak, last_seen_at FROM topology_node_sources ORDER BY node_id, source`)
	if err != nil {
		return snap, err
	}
	var nodeID int64
	var seen sourceSeen
	if _, err := pgx.ForEachRow(rows, []any{&nodeID, &seen.Source, &seen.Weak, &seen.LastSeen}, func() error {
		if i, ok := index[nodeID]; ok {
			snap.nodes[i].Sources = append(snap.nodes[i].Sources, seen)
		}
		return nil
	}); err != nil {
		return snap, err
	}
	rows, err = tx.Query(ctx, `SELECT id, from_id, to_id, relation, source, detail, last_seen_at, first_seen_at, last_traffic_at FROM topology_edges ORDER BY id`)
	if err != nil {
		return snap, err
	}
	if snap.edges, err = pgx.CollectRows(rows, pgx.RowToStructByPos[edgeRow]); err != nil {
		return snap, err
	}
	rows, err = tx.Query(ctx, `SELECT a.node_id, a.type, a.value FROM topology_aliases a JOIN topology_nodes n ON n.id = a.node_id WHERE n.kind = 'host'`)
	if err != nil {
		return snap, err
	}
	if snap.aliases, err = pgx.CollectRows(rows, pgx.RowToStructByPos[aliasRow]); err != nil {
		return snap, err
	}
	if err := loadPresence(ctx, tx, &snap); err != nil {
		return snap, err
	}
	return snap, nil
}

type reportPresence struct {
	ID          int64
	Object      string
	From, To    int64
	Relation    string
	State       string
	At          time.Time
	RemovedNext bool
}

// reportHistory combines retained sightings with the presence journal. A deleted edge can
// only be shown if the journal places it in the window and both endpoint identities remain.
func (s *store) reportHistory(ctx context.Context, tx pgx.Tx, snap snapshot, start, end time.Time) (snapshot, error) {
	rows, err := tx.Query(ctx, `WITH before_window AS (
		SELECT DISTINCT ON (object) id, object, from_id, to_id, relation, to_state, at
		FROM topology_presence_changes WHERE at <= $1 ORDER BY object, at DESC, id DESC
	), online_in_window AS (
		SELECT DISTINCT ON (object) id, object, from_id, to_id, relation, to_state, at
		FROM topology_presence_changes WHERE at > $1 AND at <= $2 AND to_state = 'online' AND from_id IS NOT NULL
		ORDER BY object, at DESC, id DESC
	)
	SELECT b.id, b.object, COALESCE(b.from_id, 0), COALESCE(b.to_id, 0), COALESCE(b.relation, ''), b.to_state, b.at,
		b.from_id IS NOT NULL AND b.to_state = 'online' AND EXISTS (
			SELECT 1 FROM topology_presence_changes c WHERE c.object = b.object AND c.at > $1 AND c.to_state = 'removed'
		)
	FROM before_window b
	UNION ALL SELECT id, object, from_id, to_id, relation, to_state, at, false FROM online_in_window
	ORDER BY 1`, start, end)
	if err != nil {
		return snapshot{}, err
	}
	changes, err := pgx.CollectRows(rows, pgx.RowToStructByPos[reportPresence])
	if err != nil {
		return snapshot{}, err
	}
	past := topologyInWindow(snap, changes, start, end)
	rows, err = tx.Query(ctx, `SELECT a.node_id, a.type, a.value FROM topology_aliases a
		JOIN topology_nodes n ON n.id = a.node_id WHERE n.kind = 'host' AND a.last_seen_at <= $1`, end)
	if err != nil {
		return snapshot{}, err
	}
	past.aliases, err = pgx.CollectRows(rows, pgx.RowToStructByPos[aliasRow])
	return past, err
}

func topologyInWindow(snap snapshot, changes []reportPresence, start, end time.Time) snapshot {
	past := snapshot{now: end}
	nodes := make(map[int64]time.Time, len(snap.nodes))
	for _, n := range snap.nodes {
		if !n.CreatedAt.IsZero() && !n.CreatedAt.After(end) {
			nodes[n.ID] = n.CreatedAt
		}
	}
	for _, n := range snap.nodes {
		if _, ok := nodes[n.ID]; !ok {
			continue
		}
		if _, ok := nodes[n.OwnerID]; !ok {
			n.OwnerID = 0
		}
		n.Sources = slices.DeleteFunc(slices.Clone(n.Sources), func(source sourceSeen) bool {
			return source.LastSeen.After(end)
		})
		past.nodes = append(past.nodes, n)
	}
	prior := map[string]reportPresence{}
	for _, change := range changes {
		if !change.At.After(start) {
			prior[change.Object] = change
		}
	}
	absent := func(object string) bool {
		p, known := prior[object]
		return known && p.State != presenceOnline
	}
	inWindow := func(at time.Time) bool { return !at.Before(start) && !at.After(end) }
	endpointsExist := func(from, to int64, at time.Time) bool {
		a, aOK := nodes[from]
		b, bOK := nodes[to]
		return aOK && bOK && !a.After(at) && !b.After(at)
	}
	included := map[string]bool{}
	for _, e := range snap.edges {
		if e.FirstSeen.IsZero() || e.LastSeen.Before(e.FirstSeen) || e.FirstSeen.After(end) {
			continue
		}
		object := edgeObject(e.From, e.To, e.Relation)
		at := e.FirstSeen
		switch {
		case inWindow(e.LastSeen):
			at = e.LastSeen
		case e.LastTraffic != nil && inWindow(*e.LastTraffic):
			at = *e.LastTraffic
		case inWindow(e.FirstSeen):
		default:
			p, known := prior[object]
			known = known && !p.At.Before(e.FirstSeen)
			// The row may span several presence states. A later sighting cannot bridge a
			// recorded absence at the start of this window.
			if (known && p.State != presenceOnline) || absent(nodeObject(e.From)) || absent(nodeObject(e.To)) ||
				(e.LastSeen.Before(start) && e.Source != string(discover.SourceManual) && !known) {
				continue
			}
			at = start
		}
		if !endpointsExist(e.From, e.To, at) {
			continue
		}
		if e.LastSeen.After(end) {
			e.LastSeen = e.FirstSeen
		}
		past.edges = append(past.edges, e)
		included[object] = true
	}
	for _, change := range changes {
		if change.From == 0 || change.State != presenceOnline || included[change.Object] {
			continue
		}
		at := change.At
		if at.Before(start) {
			if !change.RemovedNext || absent(nodeObject(change.From)) || absent(nodeObject(change.To)) {
				continue
			}
			at = start
		}
		if endpointsExist(change.From, change.To, at) {
			past.edges = append(past.edges, edgeRow{
				ID: -change.ID, From: change.From, To: change.To, Relation: change.Relation,
				Source: "presence", FirstSeen: change.At, LastSeen: change.At,
			})
			included[change.Object] = true
		}
	}
	return past
}
