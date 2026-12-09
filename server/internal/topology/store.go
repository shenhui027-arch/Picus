package topology

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/edgeproto"
	"picus/internal/topology/discover"
)

var (
	errNotFound      = errors.New("not found")
	errExists        = errors.New("already exists")
	errNameTaken     = errors.New("name taken")
	errNodeManaged   = errors.New("node is managed")
	errEdgeNotManual = errors.New("edge is not manual")
)

type store struct {
	pool               *pgxpool.Pool
	interval           time.Duration // Edge discovery period, used to recognize short-lived instances.
	previousTraceJoins func() map[int64]traceJoin
}

// nodeRow is a stored node with when each source last saw it.
type nodeRow struct {
	ID        int64
	Kind      string
	Key       string
	OwnerID   int64 // 0: none
	Name      string
	Attrs     map[string]any
	Manual    bool
	CreatedAt time.Time
	Sources   []sourceSeen
}

type sourceSeen struct {
	Source   string
	Weak     bool
	LastSeen time.Time
}

type edgeRow struct {
	ID          int64
	From        int64
	To          int64
	Relation    string
	Source      string
	Detail      map[string]any
	LastSeen    time.Time
	FirstSeen   time.Time
	LastTraffic *time.Time
}

type aliasRow struct {
	NodeID int64
	Type   string `json:"type"`
	Value  string `json:"value"`
}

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

type serviceActivity struct{ lastSpan, activeSince, created time.Time }

func (s *store) serviceActivity(ctx context.Context) (map[string]serviceActivity, error) {
	rows, err := s.pool.Query(ctx, `SELECT key, COALESCE(attrs->>$1::text, ''), COALESCE(attrs->>$2::text, ''), created_at
		FROM topology_nodes WHERE kind = 'service' AND owner_id IS NULL`, discover.AttrLastSpanAt, discover.AttrActiveSince)
	if err != nil {
		return nil, err
	}
	activity := map[string]serviceActivity{}
	var key, span, since string
	var created time.Time
	_, err = pgx.ForEachRow(rows, []any{&key, &span, &since, &created}, func() error {
		lastSpan, _ := time.Parse(time.RFC3339, span)
		activeSince, _ := time.Parse(time.RFC3339, since)
		activity[key] = serviceActivity{lastSpan: lastSpan, activeSince: activeSince, created: created}
		return nil
	})
	return activity, err
}

func (s *store) hasTrafficEdges(ctx context.Context, source string) (bool, error) {
	var has bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM topology_edges WHERE source = $1 AND last_traffic_at IS NOT NULL)`, source).Scan(&has)
	return has, err
}

// pendingCallEnds returns the names of services at either end of a pending call.
func (s *store) pendingCallEnds(ctx context.Context) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT n.name
		FROM topology_presence p
		JOIN topology_nodes n ON n.id IN (p.from_id, p.to_id)
		WHERE p.state = 'pending' AND p.relation = 'calls' AND n.kind = 'service'
		ORDER BY n.name`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// aliases returns the aliases of the given nodes, or of every node when ids is nil.
func (s *store) aliases(ctx context.Context, ids []int64) ([]aliasRow, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT node_id, type, value FROM topology_aliases WHERE $1::bigint[] IS NULL OR node_id = ANY($1) ORDER BY type, value`, ids)
	if err != nil {
		return nil, fmt.Errorf("list aliases: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[aliasRow])
}

type hostSocketsRow struct {
	ID         int64
	Name       string
	Attrs      map[string]any
	ObservedAt *time.Time
	Now        time.Time
	Middleware []hostMiddlewareRow
}

type hostMiddlewareRow struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Subtype string `json:"subtype"`
	Ports   []int  `json:"ports"`
}

type storedInstance struct {
	ID    int64          `json:"id"`
	Name  string         `json:"name"`
	Key   string         `json:"key"`
	Attrs map[string]any `json:"attrs"`
}

// hostSockets reads managed hosts with their Edge sighting, the middleware listening on them and
// the database clock.
func (s *store) hostSockets(ctx context.Context) ([]hostSocketsRow, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT n.id, n.name, n.attrs, s.last_seen_at, now(),
		        COALESCE((SELECT jsonb_agg(jsonb_build_object('id', m.id, 'name', m.name, 'key', m.key, 'attrs', m.attrs) ORDER BY m.id)
		                    FROM topology_nodes m
		                   WHERE m.owner_id = n.id AND m.kind = 'middleware'
		                     AND (m.attrs->>'scope' IS NULL OR (m.attrs->>'scope' = 'host' AND m.attrs->>'protocol' = 'tcp'))), '[]'::jsonb)
		   FROM topology_nodes n
		   LEFT JOIN topology_node_sources s ON s.node_id = n.id AND s.source = 'edge'
		  WHERE n.kind = 'host' AND n.owner_id IS NULL AND n.attrs ? 'device_id'
		  ORDER BY n.id`)
	if err != nil {
		return nil, fmt.Errorf("load host sockets: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (hostSocketsRow, error) {
		var host hostSocketsRow
		var instances []storedInstance
		if err := row.Scan(&host.ID, &host.Name, &host.Attrs, &host.ObservedAt, &host.Now, &instances); err != nil {
			return host, err
		}
		for _, n := range instances {
			socket := instanceSocket(n.Attrs, n.Key)
			if socket.scope == discover.ScopeHost && socket.protocol == "tcp" {
				subtype, _ := n.Attrs[discover.AttrSubtype].(string)
				host.Middleware = append(host.Middleware, hostMiddlewareRow{
					ID: n.ID, Name: n.Name, Subtype: subtype, Ports: socket.reachablePorts(n.Attrs),
				})
			}
		}
		return host, nil
	})
}

// metricsHosts reads the managed hosts and the endpoint evidence used to match exporter labels.
func (s *store) metricsHosts(ctx context.Context) ([]discover.MetricsHost, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT (n.attrs->>'device_id')::bigint, n.name,
		       ARRAY(SELECT lower(a.value) FROM topology_aliases a
		              WHERE a.node_id = n.id AND a.type IN ('ip', 'hostname') ORDER BY a.type, a.value),
		       COALESCE(n.attrs->'listeners', '[]'::jsonb),
		       COALESCE((SELECT jsonb_agg(jsonb_build_object('key', m.key, 'name', m.name, 'attrs', m.attrs) ORDER BY m.id)
		                   FROM topology_nodes m WHERE m.owner_id = n.id AND m.kind = 'middleware'), '[]'::jsonb),
		       COALESCE((SELECT jsonb_agg(jsonb_build_object('id', c.key, 'name', c.name,
		              'attrs', jsonb_build_object('networks', c.attrs->'networks'), 'ports', c.attrs->'ports') ORDER BY c.id)
		                   FROM topology_nodes c WHERE c.owner_id = n.id AND c.kind = 'container'), '[]'::jsonb),
		       COALESCE((SELECT jsonb_object_agg(w.process, w.instances) FROM (
		                     SELECT substring(p.key FROM 6) AS process, array_agg(DISTINCT m.key) AS instances
		                       FROM topology_edges e
		                       JOIN topology_nodes p ON p.id = e.from_id
		                       JOIN topology_nodes m ON m.id = e.to_id
		                      WHERE e.source = 'edge' AND e.relation IN ('monitors', 'talks_to')
		                        AND p.owner_id = n.id AND p.kind = 'process' AND p.key LIKE 'proc/%'
		                        AND m.owner_id = n.id AND m.kind = 'middleware'
		                      GROUP BY p.key
		                   ) w), '{}'::jsonb)
		  FROM topology_nodes n WHERE n.kind = 'host' AND n.attrs ? 'device_id' ORDER BY n.id`)
	if err != nil {
		return nil, fmt.Errorf("load metrics hosts: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (discover.MetricsHost, error) {
		var host discover.MetricsHost
		var listeners []struct {
			discover.MetricsListener
			Protocol, Address string
		}
		var containers []struct {
			ID, Name string
			Attrs    map[string]any
			Ports    []edgeproto.ContainerPort
		}
		var instances []storedInstance
		if err := row.Scan(&host.DeviceID, &host.Name, &host.Aliases, &listeners, &instances, &containers, &host.Watches); err != nil {
			return host, err
		}
		for _, n := range instances {
			socket := instanceSocket(n.Attrs, n.Key)
			subtype, _ := n.Attrs[discover.AttrSubtype].(string)
			host.Instances = append(host.Instances, discover.MetricsInstance{
				Key: n.Key, Name: n.Name, Subtype: subtype,
				Ports: socket.reachablePorts(n.Attrs), ContainerID: socket.containerID,
				ContainerPorts: instancePorts(n.Attrs, discover.AttrContainerPorts), Inside: socket.scope == discover.ScopeContainer,
			})
		}
		published := make(map[string][]edgeproto.ContainerPort, len(containers))
		for _, c := range containers {
			aliases, networks := containerNetworkNames(c.Attrs)
			host.Containers = append(host.Containers, discover.MetricsContainer{ID: c.ID, Name: c.Name, Aliases: aliases, Networks: networks})
			published[c.ID] = c.Ports
		}
		for _, l := range listeners {
			// A listener in host attrs reports the published port. Container-local targets use
			// the port on the other side of that binding.
			for _, binding := range published[l.Container] {
				address := binding.HostIP
				if address == "" {
					address = "0.0.0.0"
				}
				if int(binding.HostPort) == l.Port && binding.Protocol == l.Protocol && address == l.Address {
					l.ContainerPort = int(binding.ContainerPort)
					break
				}
			}
			host.Listeners = append(host.Listeners, l.MetricsListener)
		}
		return host, nil
	})
}

// unplacedServices excludes both edges from the name fallback so a successful guess stays
// eligible for re-evaluation. Other placement evidence takes precedence.
func (s *store) unplacedServices(ctx context.Context) ([]discover.UnplacedService, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT n.name, COALESCE(n.attrs->>'namespace', ''), COALESCE(n.attrs->>'environment', '')
		  FROM topology_nodes n
		 WHERE n.kind = 'service'
		   AND EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id AND s.source = 'traces')
		   AND NOT EXISTS (
		       SELECT 1 FROM topology_edges e
		        WHERE e.from_id = n.id AND e.relation = 'runs_on'
		          AND e.detail->>'via' IS DISTINCT FROM 'container_name'
		          AND NOT (e.source = 'edge' AND e.detail->>'via' IS NOT DISTINCT FROM 'container'
		                   AND e.detail->>'reporter' IS NOT DISTINCT FROM $1::text))
		 ORDER BY n.id`, discover.PlacementReporter)
	if err != nil {
		return nil, fmt.Errorf("load unplaced services: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[discover.UnplacedService])
}

// knownServices are the services known by an identity of their own: seen in the traces, or placed
// by an Edge from an OpenTelemetry identity or a picus.service label. HostKeys are the hosts they
// run on in the topology; the caller adds the host names from the traces.
func (s *store) knownServices(ctx context.Context) ([]discover.KnownService, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT n.name, COALESCE(n.attrs->>'namespace', ''), COALESCE(n.attrs->>'environment', ''),
		       COALESCE((SELECT array_agg(DISTINCT h.key ORDER BY h.key)
		                   FROM topology_edges e
		                   JOIN topology_nodes t ON t.id = e.to_id
		                   JOIN topology_nodes h ON h.kind = 'host' AND (h.id = t.id OR h.id = t.owner_id)
		                  WHERE e.from_id = n.id AND e.relation = 'runs_on'), '{}'::text[]),
		       '{}'::text[]
		  FROM topology_nodes n
		 WHERE n.kind = 'service'
		   AND (n.attrs->>'identity_source' IN ('otel', 'declared')
		        OR EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id AND s.source = 'traces'))
		 ORDER BY n.id`)
	if err != nil {
		return nil, fmt.Errorf("load known services: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[discover.KnownService])
}

// knownContainers includes containers from unavailable Edges because their names are still ambiguous.
func (s *store) knownContainers(ctx context.Context) ([]discover.KnownContainer, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT COALESCE((h.attrs->>'device_id')::bigint, 0), c.key, c.name, jsonb_build_object('networks', c.attrs->'networks')
		  FROM topology_nodes c
		  LEFT JOIN topology_nodes h ON h.id = c.owner_id AND h.kind = 'host'
		 WHERE c.kind = 'container'`)
	if err != nil {
		return nil, fmt.Errorf("load known containers: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (discover.KnownContainer, error) {
		var c discover.KnownContainer
		var attrs map[string]any
		err := row.Scan(&c.DeviceID, &c.ID, &c.Name, &attrs)
		c.Aliases, _ = containerNetworkNames(attrs)
		return c, err
	})
}

// removeInfrastructureServices checks for work before locking, then rechecks placement and
// provenance under the same lock as discovery so a service that gained evidence stays in the graph.
func (s *store) removeInfrastructureServices(ctx context.Context) error {
	type candidate struct {
		ID        int64
		Name      string
		Processes []string
	}
	load := func(query func(context.Context, string, ...any) (pgx.Rows, error), ids []int64) ([]candidate, error) {
		rows, err := query(ctx, `
			SELECT n.id, n.name, ARRAY(
			       SELECT CASE WHEN e.detail->>'via' = 'otel' THEN COALESCE(e.detail->>'process', '') ELSE '' END
			         FROM topology_edges e WHERE e.from_id = n.id AND e.relation = 'runs_on')
			  FROM topology_nodes n
			 WHERE ($1::bigint[] IS NULL OR n.id = ANY($1))
			   AND n.kind = 'service' AND NOT n.manual
			   AND EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id AND s.source = 'edge')
			   AND NOT EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id AND s.source <> 'edge')
			   AND NOT EXISTS (SELECT 1 FROM topology_offline_acks a WHERE a.object = 'node:' || n.id)
			   AND NOT EXISTS (SELECT 1 FROM topology_edges e WHERE e.source = 'manual'
			       AND (e.from_id = n.id OR e.to_id = n.id))`, ids)
		if err != nil {
			return nil, err
		}
		candidates, err := pgx.CollectRows(rows, pgx.RowToStructByPos[candidate])
		if err != nil {
			return nil, err
		}
		return slices.DeleteFunc(candidates, func(c candidate) bool {
			return len(c.Processes) == 0 || slices.ContainsFunc(c.Processes, func(process string) bool {
				return !discover.InfrastructureProcess(process)
			})
		}), nil
	}
	candidates, err := load(s.pool.Query, nil)
	if err != nil || len(candidates) == 0 {
		return err
	}
	ids := make([]int64, 0, len(candidates))
	for _, c := range candidates {
		ids = append(ids, c.ID)
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		candidates, err := load(tx.Query, ids)
		if err != nil {
			return err
		}
		for _, c := range candidates {
			if _, err := tx.Exec(ctx, `DELETE FROM topology_nodes WHERE id = $1`, c.ID); err != nil {
				return err
			}
			if err := auth.AuditIn(ctx, tx, "system", "topology.node.delete",
				fmt.Sprintf("topology_node/%d service %s", c.ID, c.Name)); err != nil {
				return err
			}
		}
		return nil
	})
}

// createNode adds a node a person entered; it never goes stale.
func (s *store) createNode(ctx context.Context, actor, kind, name string, attrs map[string]any) (int64, error) {
	var id int64
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx,
			`INSERT INTO topology_nodes (kind, key, name, attrs, manual) VALUES ($1, 'manual:' || gen_random_uuid(), $2, $3, true) RETURNING id`,
			kind, name, attrs).Scan(&id); err != nil {
			return err
		}
		return auth.AuditIn(ctx, tx, actor, "topology.node.create", fmt.Sprintf("topology_node/%d %s %s", id, kind, name))
	})
	return id, err
}

func (m *Module) deleteNode(ctx context.Context, actor string, id int64) error {
	return m.store.inTx(ctx, func(tx pgx.Tx) error {
		n := nodeRow{ID: id}
		o := presenceObject{object: nodeObject(id), nodeID: id}
		err := tx.QueryRow(ctx,
			`SELECT n.kind, n.key, COALESCE(n.owner_id, 0), n.name, n.attrs, n.manual, COALESCE(p.state, '')
			 FROM topology_nodes n LEFT JOIN topology_presence p ON p.object = $2 WHERE n.id = $1`, id, o.object).
			Scan(&n.Kind, &n.Key, &n.OwnerID, &n.Name, &n.Attrs, &n.Manual, &o.state)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if attrInt(n.Attrs, discover.AttrDeviceID) > 0 {
			return errNodeManaged
		}

		o.name = n.Name
		batch := &pgx.Batch{}
		if n.Manual {
			batch.Queue(`DELETE FROM topology_nodes WHERE id = $1`, id)
			if o.state != "" {
				batch.Queue(`INSERT INTO topology_presence_changes (object, node_id, name, from_state, to_state, actor)
					VALUES ($1, $2, $3, $4, 'removed', $5)`, o.object, id, o.name, o.state, actor)
				batch.Queue(`DELETE FROM topology_presence WHERE object = $1`, o.object)
			}
		} else {
			g := &graph{nodes: map[int64]*gnode{id: {row: &n}}}
			queueRemoval(batch, g, o, actor)
		}
		if err := tx.SendBatch(ctx, batch).Close(); err != nil {
			return err
		}
		return auth.AuditIn(ctx, tx, actor, "topology.node.delete", fmt.Sprintf("topology_node/%d %s %s", id, n.Kind, n.Name))
	})
}

func (s *store) createEdge(ctx context.Context, actor string, from, to int64, relation string) (edgeRow, error) {
	e := edgeRow{From: from, To: to, Relation: relation, Source: string(discover.SourceManual), Detail: map[string]any{"via": "manual"}}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var found int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM topology_nodes WHERE id = ANY($1)`, []int64{from, to}).Scan(&found); err != nil {
			return err
		}
		if found != 2 {
			return errNotFound
		}
		err := tx.QueryRow(ctx,
			`INSERT INTO topology_edges (from_id, to_id, relation, source, detail) VALUES ($1, $2, $3, $4, $5)
			 ON CONFLICT (from_id, to_id, relation, source) DO NOTHING RETURNING id, last_seen_at`,
			from, to, relation, e.Source, e.Detail).Scan(&e.ID, &e.LastSeen)
		if errors.Is(err, pgx.ErrNoRows) {
			return errExists
		}
		if err != nil {
			return err
		}
		return auth.AuditIn(ctx, tx, actor, "topology.edge.create", fmt.Sprintf("topology_edge/%d %d %s %d", e.ID, from, relation, to))
	})
	return e, err
}

func (s *store) deleteEdge(ctx context.Context, actor string, id int64) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		var from, to int64
		var relation string
		err := tx.QueryRow(ctx,
			`DELETE FROM topology_edges WHERE id = $1 AND source = $2 RETURNING from_id, to_id, relation`,
			id, string(discover.SourceManual)).Scan(&from, &to, &relation)
		if errors.Is(err, pgx.ErrNoRows) {
			var exists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM topology_edges WHERE id = $1)`, id).Scan(&exists); err != nil {
				return err
			}
			if exists {
				return errEdgeNotManual
			}
			return errNotFound
		}
		if err != nil {
			return err
		}
		return auth.AuditIn(ctx, tx, actor, "topology.edge.delete", fmt.Sprintf("topology_edge/%d %d %s %d", id, from, relation, to))
	})
}

// inTx runs fn in a transaction that also holds the apply lock, so a person's change never
// interleaves with a source merging nodes.
func (s *store) inTx(ctx context.Context, fn func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(applyLock)); err != nil {
			return err
		}
		return fn(tx)
	})
}

// prune deletes automatic non-traffic edges and unmanaged automatic nodes unseen for olderThan.
// It also forgets orphaned device hosts and their topology without waiting for them to age.
// An automatic traffic edge is retained for retention after going idle for idleAfter or losing an endpoint.
// Manual objects and acknowledged offline objects are exempt.
// Nodes with manual relations and all their ancestors along the owner chain are also exempt.
func (s *store) prune(ctx context.Context, olderThan, retention, idleAfter time.Duration) (nodes, edges int64, err error) {
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `WITH device_hosts AS MATERIALIZED (
			SELECT DISTINCT substring(key from 8)::bigint AS device_id
			FROM topology_nodes WHERE kind = 'host' AND owner_id IS NULL AND key ~ '^device:[0-9]{1,18}$'
		)
		SELECT device_id FROM device_hosts h WHERE NOT EXISTS (SELECT 1 FROM devices d WHERE d.id = h.device_id)`)
		if err != nil {
			return fmt.Errorf("find orphaned device hosts: %w", err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return fmt.Errorf("find orphaned device hosts: %w", err)
		}
		for _, id := range ids {
			removed, _, err := forgetDevice(ctx, tx, "system", id)
			if err != nil {
				return err
			}
			nodes += int64(removed)
		}

		tag, err := tx.Exec(ctx,
			`DELETE FROM topology_edges e WHERE e.source <> 'manual'
			 AND e.last_seen_at < now() - $1::double precision * interval '1 second'
			 AND (e.relation <> ALL($2::text[]) OR e.last_traffic_at IS NULL)
			 AND NOT EXISTS (SELECT 1 FROM topology_offline_acks a WHERE a.relation = e.relation
			     AND ((a.from_id = e.from_id AND a.to_id = e.to_id)
			          OR (e.relation = 'connects' AND a.from_id = e.to_id AND a.to_id = e.from_id)))`, olderThan.Seconds(), trafficRelations)
		if err != nil {
			return err
		}
		edges = tag.RowsAffected()
		tag, err = tx.Exec(ctx,
			`DELETE FROM topology_edges e WHERE e.source <> 'manual'
			 AND e.relation = ANY($1::text[])
			 AND e.last_traffic_at IS NOT NULL
			 AND (e.last_traffic_at < now() - $2::double precision * interval '1 second'
			      OR EXISTS (SELECT 1 FROM topology_presence p WHERE p.node_id IN (e.from_id, e.to_id)
			          AND p.state IN ('disconnected', 'known_offline')
			          AND p.since < now() - $3::double precision * interval '1 second'))
			 AND NOT EXISTS (SELECT 1 FROM topology_offline_acks a WHERE a.relation = e.relation
			     AND a.from_id = e.from_id AND a.to_id = e.to_id)`, trafficRelations, idleAfter.Seconds()+retention.Seconds(), retention.Seconds())
		if err != nil {
			return err
		}
		edges += tag.RowsAffected()
		tag, err = tx.Exec(ctx,
			`WITH RECURSIVE related AS (
			     SELECT n.id, n.owner_id FROM topology_nodes n
			      WHERE EXISTS (SELECT 1 FROM topology_edges e WHERE e.source = 'manual'
			          AND (e.from_id = n.id OR e.to_id = n.id))
			     UNION
			     SELECT o.id, o.owner_id FROM topology_nodes o JOIN related r ON o.id = r.owner_id
			 )
			 DELETE FROM topology_nodes n
			 WHERE NOT n.manual
			   AND NOT EXISTS (SELECT 1 FROM topology_offline_acks a WHERE a.node_id = n.id)
			   AND NOT EXISTS (SELECT 1 FROM related r WHERE r.id = n.id)
			   AND ((n.owner_id IS NULL
			         AND ((n.attrs->'discovered' = 'true'::jsonb AND n.key LIKE 'auto:%')
			              OR n.kind IN ('workload', 'cluster')
			              OR (n.kind = 'host' AND (n.key LIKE 'auto:%' OR n.key LIKE 'kube:%')
			                  AND EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id)
			                  AND NOT EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id AND s.source <> 'kube'))))
			        OR (n.owner_id IS NOT NULL AND n.kind IN ('container', 'process')))
			   AND NOT EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id
			       AND s.last_seen_at >= now() - $1::double precision * interval '1 second')`, olderThan.Seconds())
		if err != nil {
			return err
		}
		nodes += tag.RowsAffected()
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	return nodes, edges, nil
}

// syncContainers makes the containers of host match a complete Edge list: those not in keep
// (runtime ids) go. An empty keep removes them all. A truncated list (dropped > 0) deletes nothing.
func (s *store) syncContainers(ctx context.Context, hostID int64, keep []string, dropped int) error {
	if dropped > 0 {
		return nil
	}
	if keep == nil {
		keep = []string{}
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`DELETE FROM topology_nodes WHERE owner_id = $1 AND kind = 'container' AND NOT manual AND NOT (key = ANY($2))`, hostID, keep)
		return err
	})
}

// containers returns the runtime ids, and the pod names and own host names, of the containers the Edges listed.
func (s *store) containers(ctx context.Context) (ids, names []string, err error) {
	rows, err := s.pool.Query(ctx,
		`SELECT key, COALESCE(attrs->>'pod', ''), COALESCE(attrs->>'hostname', '') FROM topology_nodes WHERE kind = 'container' AND owner_id IS NOT NULL AND NOT manual`)
	if err != nil {
		return nil, nil, fmt.Errorf("list containers: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, pod, hostname string
		if err := rows.Scan(&id, &pod, &hostname); err != nil {
			return nil, nil, fmt.Errorf("list containers: %w", err)
		}
		ids, names = append(ids, id), append(names, pod, hostname)
	}
	return ids, names, rows.Err()
}

// forgetTracedContainerHosts deletes the machines only the traces source made, under a name or
// host name alias containers says is a container's: made before the container was known. A machine
// another source knows, or one a person decided to keep, stays. So does one a person drew a relation
// to, which deleting would take along: it is returned in kept, and once its spans are old it goes
// disconnected and waits for a person among the offline objects, to be removed or kept there.
// Each one deleted leaves an audit row; the presence timeline records it as removed at the end of the round.
func (s *store) forgetTracedContainerHosts(ctx context.Context, containers discover.ContainerNames) (removed int, kept []string, err error) {
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT n.id, n.key, n.name, ARRAY(
			       SELECT a.value FROM topology_aliases a WHERE a.node_id = n.id AND a.type = 'hostname'),
			       EXISTS (SELECT 1 FROM topology_edges e WHERE e.source = 'manual'
			       AND (e.from_id = n.id OR e.to_id = n.id))
			  FROM topology_nodes n
			 WHERE n.kind = 'host' AND n.owner_id IS NULL AND NOT n.manual AND n.key LIKE 'auto:%'
			   AND EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id AND s.source = 'traces')
			   AND NOT EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id AND s.source <> 'traces')
			   AND NOT EXISTS (SELECT 1 FROM topology_offline_acks a WHERE a.node_id = n.id)`)
		if err != nil {
			return err
		}
		var n nodeRow
		var hostnames []string
		var hasManualRelation bool
		var ids []int64
		if _, err := pgx.ForEachRow(rows, []any{&n.ID, &n.Key, &n.Name, &hostnames, &hasManualRelation}, func() error {
			if containers.Has(n.Name) || slices.ContainsFunc(hostnames, containers.Has) {
				if hasManualRelation {
					kept = append(kept, n.Name)
				} else {
					ids = append(ids, n.ID)
				}
			}
			return nil
		}); err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}

		rows, err = tx.Query(ctx, `
			DELETE FROM topology_nodes n
			 WHERE n.id = ANY($1)
			   AND n.kind = 'host' AND n.owner_id IS NULL AND NOT n.manual AND n.key LIKE 'auto:%'
			   AND EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id AND s.source = 'traces')
			   AND NOT EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id AND s.source <> 'traces')
			   AND NOT EXISTS (SELECT 1 FROM topology_offline_acks a WHERE a.node_id = n.id)
			   AND NOT EXISTS (SELECT 1 FROM topology_edges e WHERE e.source = 'manual'
			       AND (e.from_id = n.id OR e.to_id = n.id))
			 RETURNING n.id, n.key, n.name`, ids)
		if err != nil {
			return err
		}
		deleted, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (nodeRow, error) {
			var n nodeRow
			err := row.Scan(&n.ID, &n.Key, &n.Name)
			return n, err
		})
		if err != nil {
			return err
		}
		for _, n := range deleted {
			detail := map[string]any{"kind": "host", "name": n.Name, "key": n.Key, "reason": "its host.name names a known container"}
			if err := auth.AuditDetailIn(ctx, tx, "system", "topology.traced_host_removed", fmt.Sprintf("topology_node/%d", n.ID), detail); err != nil {
				return err
			}
		}
		removed = len(deleted)
		return nil
	})
	if err != nil {
		return 0, nil, fmt.Errorf("forget traced container hosts: %w", err)
	}
	return removed, kept, nil
}

// hostContainersRow is a managed host as its container list needs it.
type hostContainersRow struct {
	found      bool
	containers map[string]any // the host's AttrContainers, nil when never recorded
	observedAt *time.Time     // when its Edge last reported, nil before the first time
	now        time.Time      // the database clock, to judge observedAt by
	items      []nodeRow
}

// hostContainers reads the host node of a managed device and the containers it owns.
func (s *store) hostContainers(ctx context.Context, deviceID int64) (hostContainersRow, error) {
	var out hostContainersRow
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var hostID int64
		err := tx.QueryRow(ctx,
			`SELECT n.id, n.attrs->'containers',
			        (SELECT s.last_seen_at FROM topology_node_sources s WHERE s.node_id = n.id AND s.source = 'edge'), now()
			   FROM topology_nodes n WHERE n.key = $1 AND n.kind = 'host' AND n.owner_id IS NULL`,
			discover.DeviceKey(deviceID)).Scan(&hostID, &out.containers, &out.observedAt, &out.now)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		out.found = true
		rows, err := tx.Query(ctx,
			`SELECT id, kind, key, COALESCE(owner_id, 0), name, attrs, manual FROM topology_nodes
			  WHERE owner_id = $1 AND kind = 'container' ORDER BY name, id`, hostID)
		if err != nil {
			return err
		}
		out.items, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (nodeRow, error) {
			var n nodeRow
			err := row.Scan(&n.ID, &n.Kind, &n.Key, &n.OwnerID, &n.Name, &n.Attrs, &n.Manual)
			return n, err
		})
		return err
	})
	if err != nil {
		return out, fmt.Errorf("load host containers: %w", err)
	}
	return out, nil
}

// forgetRuns deletes the runs of source whose scope is not in keep: clusters since removed.
func (s *store) forgetRuns(ctx context.Context, source string, keep []string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM topology_runs WHERE source = $1 AND NOT (scope = ANY($2))`, source, keep)
	return err
}

// run is the last run of one source in one scope.
type run struct {
	Source     string          `json:"-"`
	Scope      string          `json:"scope"`
	Label      string          `json:"label"` // a device or profile name: data, not interface text
	StartedAt  time.Time       `json:"started_at"`
	FinishedAt *time.Time      `json:"finished_at"`
	OK         bool            `json:"ok"`
	Error      *failure        `json:"error"`
	Notes      []discover.Note `json:"notes"`
	Nodes      int             `json:"nodes"`
	Edges      int             `json:"edges"`
}

func (s *store) startRun(ctx context.Context, source, scope, label string) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO topology_runs (source, scope, label) VALUES ($1, $2, $3)
		 ON CONFLICT (source, scope) DO UPDATE SET label = EXCLUDED.label, started_at = now()`, source, scope, label)
	return err
}

// finishRun stores a run's outcome; fail is nil for a run that succeeded.
func (s *store) finishRun(ctx context.Context, source, scope string, fail *failure, notes []discover.Note, nodes, edges int) error {
	var code, detail string
	params := map[string]any{}
	if fail != nil {
		code, detail = fail.Code, fail.Detail
		if fail.Params != nil {
			params = fail.Params
		}
	}
	if notes == nil {
		notes = []discover.Note{}
	}
	_, err := s.pool.Exec(ctx,
		`UPDATE topology_runs SET finished_at = now(), ok = $3, error_code = $4, error_detail = $5, error_params = $6, notes = $7,
		        nodes = $8, edges = $9
		  WHERE source = $1 AND scope = $2`,
		source, scope, fail == nil, code, detail, params, notes, nodes, edges)
	return err
}

func (s *store) runs(ctx context.Context) ([]run, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT source, scope, label, started_at, finished_at, ok, error_code, error_detail, error_params, notes, nodes, edges
		   FROM topology_runs ORDER BY source, label, scope`)
	if err != nil {
		return nil, fmt.Errorf("list runs: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (run, error) {
		var r run
		var code, detail string
		var params map[string]any
		err := row.Scan(&r.Source, &r.Scope, &r.Label, &r.StartedAt, &r.FinishedAt, &r.OK, &code, &detail, &params, &r.Notes, &r.Nodes, &r.Edges)
		if code != "" {
			r.Error = &failure{Code: code, Detail: detail}
			if len(params) > 0 {
				r.Error.Params = params
			}
		}
		return r, err
	})
}

// deferRun records that source skipped scope this round and will try again: the last outcome, its
// counts and notes stand, with a retry_later note added. A scope never run before is left unfinished.
func (s *store) deferRun(ctx context.Context, source, scope, label, reason string) error {
	note := []discover.Note{{Code: "retry_later", Params: map[string]any{"reason": reason}}}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO topology_runs (source, scope, label, notes) VALUES ($1, $2, $3, $4)
		 ON CONFLICT (source, scope) DO UPDATE SET label = EXCLUDED.label,
		     notes = COALESCE((SELECT jsonb_agg(n) FROM jsonb_array_elements(topology_runs.notes) AS n
		                        WHERE n->>'code' <> 'retry_later'), '[]'::jsonb) || EXCLUDED.notes`,
		source, scope, label, note)
	return err
}

// lastFinished is when any source last finished a run, nil before the first.
func (s *store) lastFinished(ctx context.Context) (*time.Time, error) {
	var at *time.Time
	err := s.pool.QueryRow(ctx, `SELECT max(finished_at) FROM topology_runs`).Scan(&at)
	return at, err
}

// markSNMP records the outcome of this round's poll of the network devices in ids.
func (s *store) markSNMP(ctx context.Context, ids []int64, profileID int64, problem *reason) error {
	if len(ids) == 0 {
		return nil
	}
	var code string
	if problem != nil {
		code = problem.Code
	}
	_, err := s.pool.Exec(ctx,
		`UPDATE topology_nodes SET attrs = jsonb_set(attrs, '{snmp}',
		 COALESCE(attrs->'snmp', '{}'::jsonb) || jsonb_build_object($2::text, jsonb_build_object('ok', $3::boolean, 'reason_code', $4::text)))
		 WHERE id = ANY($1)`, ids, strconv.FormatInt(profileID, 10), problem == nil, code)
	return err
}

// snmpNodes maps the management address ("ip:port") of every node a profile walked before to its id.
func (s *store) snmpNodes(ctx context.Context, profileID int64) (map[string]int64, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT attrs->>'address', id FROM topology_nodes WHERE attrs->'snmp' ? $1 AND attrs ? 'address'`,
		strconv.FormatInt(profileID, 10))
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	var address string
	var id int64
	_, err = pgx.ForEachRow(rows, []any{&address, &id}, func() error {
		out[address] = id
		return nil
	})
	return out, err
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
