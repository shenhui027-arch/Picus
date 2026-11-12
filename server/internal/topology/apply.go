package topology

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"picus/internal/topology/discover"
)

// applyLock serializes every writer of the graph. Sources run concurrently and each one's
// observation is merged in one transaction; resolving identities reads before it writes, so two
// writers interleaving could both create the same machine. One lock is simple and cheap: an apply
// takes milliseconds to a second.
const applyLock = 0x70_69_63_75_73_74_6f_70 // "picustop"

const devicePrefix = "device:"

// applied is what one observation changed.
type applied struct {
	nodes int
	edges int
	ids   map[string]int64 // node Ref -> stored id, after merges
	notes []discover.Note
}

// apply stores one observation: it resolves each node to a stored one (merging machines the
// observation proves to be the same), refreshes when the source saw it, and upserts the edges.
// All or nothing.
func (s *store) apply(ctx context.Context, obs discover.Observation) (applied, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return applied{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(applyLock)); err != nil {
		return applied{}, fmt.Errorf("lock topology: %w", err)
	}
	a := &applier{tx: tx, obs: obs, refs: map[string]int64{}, merged: map[int64]int64{}}
	if err := a.run(ctx); err != nil {
		return applied{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return applied{}, fmt.Errorf("commit observation: %w", err)
	}
	result := applied{edges: a.edges, ids: map[string]int64{}, notes: a.notes}
	seen := map[int64]bool{}
	for ref, id := range a.refs {
		id = a.resolve(id)
		result.ids[ref] = id
		seen[id] = true
	}
	result.nodes = len(seen)
	return result, nil
}

type applier struct {
	tx     pgx.Tx
	obs    discover.Observation
	refs   map[string]int64 // Ref -> id as resolved; may since have been merged away, see resolve
	merged map[int64]int64  // id of a node merged away -> the node it was merged into
	edges  int
	notes  []discover.Note
}

// resolve follows merges to the node that holds id now.
func (a *applier) resolve(id int64) int64 {
	for {
		next, ok := a.merged[id]
		if !ok {
			return id
		}
		id = next
	}
}

func (a *applier) run(ctx context.Context) error {
	source := string(a.obs.Source)
	for _, n := range ownersFirst(a.obs.Nodes) {
		id, err := a.node(ctx, n)
		if err != nil {
			return fmt.Errorf("node %s %q: %w", n.Kind, n.Ref, err)
		}
		a.refs[n.Ref] = id
		if _, err := a.tx.Exec(ctx,
			`INSERT INTO topology_node_sources (node_id, source, weak) VALUES ($1, $2, $3)
			 ON CONFLICT (node_id, source) DO UPDATE SET last_seen_at = now(), weak = topology_node_sources.weak AND EXCLUDED.weak`,
			id, source, n.Weak); err != nil {
			return fmt.Errorf("record source of node %d: %w", id, err)
		}
	}
	for _, e := range a.obs.Edges {
		fromID, toID := a.resolve(a.refs[e.From]), a.resolve(a.refs[e.To])
		if fromID == toID {
			continue // two ends this observation proved to be one machine
		}
		detail := make(map[string]any, len(e.Detail)+1)
		for k, v := range e.Detail {
			detail[k] = v
		}
		if _, ok := detail["reporter"]; !ok && a.obs.Reporter != "" {
			detail["reporter"] = a.obs.Reporter
		}
		if _, err := a.tx.Exec(ctx,
			`INSERT INTO topology_edges (from_id, to_id, relation, source, detail) VALUES ($1, $2, $3, $4, $5)
			 ON CONFLICT (from_id, to_id, relation, source) DO UPDATE SET detail = EXCLUDED.detail, last_seen_at = now()`,
			fromID, toID, string(e.Relation), source, detail); err != nil {
			return fmt.Errorf("upsert edge %d -> %d: %w", fromID, toID, err)
		}
		a.edges++
	}
	return nil
}

// ownersFirst orders nodes so that every owner is resolved before the nodes it owns.
func ownersFirst(nodes []discover.Node) []discover.Node {
	done := map[string]bool{}
	out := make([]discover.Node, 0, len(nodes))
	for progress := true; progress; {
		progress = false
		for _, n := range nodes {
			if done[n.Ref] || (n.Owner != "" && !done[n.Owner]) {
				continue
			}
			done[n.Ref] = true
			out = append(out, n)
			progress = true
		}
	}
	return out
}

func isMachine(kind discover.Kind) bool {
	return kind == discover.KindHost || kind == discover.KindNetworkDevice
}

func (a *applier) node(ctx context.Context, n discover.Node) (int64, error) {
	switch {
	case n.Owner != "":
		owner := a.resolve(a.refs[n.Owner])
		return a.keyed(ctx, n, &owner)
	case isMachine(n.Kind):
		return a.machine(ctx, n)
	default:
		return a.keyed(ctx, n, nil)
	}
}

// keyed resolves a node identified by (owner, kind, key), creating it when it is new.
func (a *applier) keyed(ctx context.Context, n discover.Node, owner *int64) (int64, error) {
	var id int64
	err := a.tx.QueryRow(ctx,
		`SELECT id FROM topology_nodes WHERE kind = $1 AND key = $2 AND owner_id IS NOT DISTINCT FROM $3`,
		string(n.Kind), n.Key, owner).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return a.insert(ctx, n, n.Key, owner)
	}
	if err != nil {
		return 0, err
	}
	if n.Weak {
		return id, nil
	}
	_, err = a.tx.Exec(ctx,
		`UPDATE topology_nodes SET name = COALESCE(NULLIF($2, ''), name), attrs = attrs || $3, updated_at = now() WHERE id = $1`,
		id, n.Name, attrsOf(n))
	return id, err
}

func (a *applier) insert(ctx context.Context, n discover.Node, key string, owner *int64) (int64, error) {
	attrs := attrsOf(n)
	if n.Weak && isMachine(n.Kind) {
		attrs[discover.AttrDiscovered] = true
	}
	name := n.Name
	if name == "" && len(n.Aliases) > 0 {
		name = n.Aliases[0].Value
	}
	if name == "" {
		name = n.Key
	}
	var id int64
	err := a.tx.QueryRow(ctx,
		`INSERT INTO topology_nodes (kind, key, owner_id, name, attrs)
		 VALUES ($1, COALESCE(NULLIF($2, ''), 'auto:' || gen_random_uuid()), $3, $4, $5) RETURNING id`,
		string(n.Kind), key, owner, name, attrs).Scan(&id)
	return id, err
}

func attrsOf(n discover.Node) map[string]any {
	attrs := make(map[string]any, len(n.Attrs)+1)
	for k, v := range n.Attrs {
		attrs[k] = v
	}
	return attrs
}

// machine is a stored host or network device considered for identity.
type machine struct {
	id         int64
	kind       string
	key        string
	name       string
	address    string
	discovered bool
	snmp       bool // walked over SNMP itself, not only heard of
	hasMAC     bool
}

func compatible(group []machine, m machine) bool {
	for _, other := range group {
		if strings.HasPrefix(other.key, devicePrefix) && strings.HasPrefix(m.key, devicePrefix) && other.key != m.key {
			return false
		}
		if other.snmp && m.snmp && other.address != m.address {
			return false
		}
	}
	return true
}

// rank orders who survives a merge: a machine running an Edge, then one SNMP walks directly,
// then one somebody manages, then one only heard of; ties go to the older node.
func (m machine) rank() int {
	switch {
	case strings.HasPrefix(m.key, devicePrefix):
		return 3
	case m.snmp:
		return 2
	case !m.discovered:
		return 1
	}
	return 0
}

func survivorOf(group []machine) machine {
	best := group[0]
	for _, m := range group[1:] {
		if r, br := m.rank(), best.rank(); r > br || (r == br && m.id < best.id) {
			best = m
		}
	}
	return best
}

func (a *applier) loadMachines(ctx context.Context, ids []int64) (map[int64]machine, error) {
	rows, err := a.tx.Query(ctx,
		`SELECT n.id, n.kind, n.key, n.name, COALESCE(n.attrs->>'address', ''), COALESCE(n.attrs->'discovered' = 'true'::jsonb, false),
		        EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id AND s.source = 'snmp' AND NOT s.weak),
		        EXISTS (SELECT 1 FROM topology_aliases a WHERE a.node_id = n.id AND a.type = 'mac')
		   FROM topology_nodes n WHERE n.id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	out := map[int64]machine{}
	for rows.Next() {
		var m machine
		if err := rows.Scan(&m.id, &m.kind, &m.key, &m.name, &m.address, &m.discovered, &m.snmp, &m.hasMAC); err != nil {
			rows.Close()
			return nil, err
		}
		out[m.id] = m
	}
	return out, rows.Err()
}

// machine resolves a host or network device:
//   - its Key, when set, finds it directly;
//   - a shared MAC proves two nodes are the same machine;
//   - a shared host name or IP only joins two nodes when one of them has no MAC at all (a node
//     known by its name or address alone is a placeholder for the real one); otherwise the IP or
//     name simply moves to the node that reported it last.
func (a *applier) machine(ctx context.Context, n discover.Node) (int64, error) {
	var keyID int64
	if n.Key != "" {
		err := a.tx.QueryRow(ctx,
			`SELECT id FROM topology_nodes WHERE key = $1 AND kind IN ('host', 'network_device') AND owner_id IS NULL`, n.Key).Scan(&keyID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return 0, err
		}
	}
	types := make([]string, 0, len(n.Aliases))
	values := make([]string, 0, len(n.Aliases))
	obsHasMAC := false
	for _, alias := range n.Aliases {
		types, values = append(types, string(alias.Type)), append(values, alias.Value)
		obsHasMAC = obsHasMAC || alias.Type == discover.AliasMAC
	}
	type hit struct {
		typ   string
		value string
		id    int64
	}
	var hits []hit
	if len(types) > 0 {
		rows, err := a.tx.Query(ctx,
			`SELECT a.type, a.value, a.node_id FROM topology_aliases a JOIN unnest($1::text[], $2::text[]) AS w(type, value)
			   ON a.type = w.type AND a.value = w.value`, types, values)
		if err != nil {
			return 0, err
		}
		for rows.Next() {
			var h hit
			if err := rows.Scan(&h.typ, &h.value, &h.id); err != nil {
				rows.Close()
				return 0, err
			}
			hits = append(hits, h)
		}
		if err := rows.Err(); err != nil {
			return 0, err
		}
	}
	// MAC evidence first, then host names, then IPs; oldest node first within each.
	order := map[string]int{string(discover.AliasMAC): 0, string(discover.AliasHostname): 1, string(discover.AliasIP): 2}
	sort.Slice(hits, func(i, j int) bool {
		if order[hits[i].typ] != order[hits[j].typ] {
			return order[hits[i].typ] < order[hits[j].typ]
		}
		return hits[i].id < hits[j].id
	})
	ids := []int64{}
	if keyID != 0 {
		ids = append(ids, keyID)
	}
	for _, h := range hits {
		ids = append(ids, h.id)
	}
	known, err := a.loadMachines(ctx, ids)
	if err != nil {
		return 0, err
	}

	var group []machine
	inGroup := map[int64]bool{}
	blocked := map[discover.Alias]bool{}
	// The observation itself, for the same checks: a new Edge machine or a newly walked device must
	// not swallow another one it shares a MAC with.
	address, _ := n.Attrs[discover.AttrAddress].(string)
	observed := machine{key: n.Key, snmp: a.obs.Source == discover.SourceSNMP && !n.Weak, address: address}
	groupHasMAC := obsHasMAC
	join := func(m machine) {
		group = append(group, m)
		inGroup[m.id] = true
		groupHasMAC = groupHasMAC || m.hasMAC
	}
	if m, ok := known[keyID]; ok {
		join(m)
	}
	for _, h := range hits {
		m, ok := known[h.id]
		if !ok || inGroup[m.id] {
			continue
		}
		alias := discover.Alias{Type: discover.AliasType(h.typ), Value: h.value}
		if n.Weak && len(group) > 0 {
			blocked[alias] = true
			continue
		}
		if !compatible(group, m) || !compatible([]machine{observed}, m) {
			// A shared MAC between two machines that must stay apart is worth telling a person,
			// and stays where it was. A shared name or address is ordinary (DHCP, twins named
			// alike): it simply moves to whoever reported it last.
			if h.typ == string(discover.AliasMAC) {
				blocked[alias] = true
				a.notes = append(a.notes, discover.Note{Code: "identity_conflict", Params: map[string]any{
					"alias_type": h.typ, "alias_value": h.value, "node": n.Name, "kept": m.name,
				}})
			}
			continue
		}
		switch {
		case h.typ == string(discover.AliasMAC), !groupHasMAC, !m.hasMAC:
			join(m)
		case h.typ == string(discover.AliasIP) && n.Weak && m.discovered:
			// Two hearsay sightings at one address are one unmanaged machine whose network card
			// changed (a container or VM that was recreated), not a second machine.
			join(m)
		}
	}

	var survivor machine
	if len(group) == 0 {
		id, err := a.insert(ctx, n, n.Key, nil)
		if err != nil {
			return 0, err
		}
		survivor = machine{id: id, key: n.Key}
	} else {
		survivor = survivorOf(group)
		for _, m := range group {
			if m.id != survivor.id {
				if err := a.merge(ctx, survivor.id, m.id); err != nil {
					return 0, fmt.Errorf("merge node %d into %d: %w", m.id, survivor.id, err)
				}
			}
		}
		if err := a.refresh(ctx, survivor, n); err != nil {
			return 0, err
		}
	}
	types, values = types[:0], values[:0]
	for _, alias := range n.Aliases {
		if !blocked[alias] {
			types, values = append(types, string(alias.Type)), append(values, alias.Value)
		}
	}
	if len(types) > 0 {
		// Rejected identities must stay with their original node, even when this observation
		// creates a new node or other aliases supplied enough evidence for a merge.
		if _, err := a.tx.Exec(ctx,
			`INSERT INTO topology_aliases (type, value, node_id) SELECT DISTINCT w.type, w.value, $3::bigint FROM unnest($1::text[], $2::text[]) AS w(type, value)
			 ON CONFLICT (type, value) DO UPDATE SET node_id = EXCLUDED.node_id, last_seen_at = now()`,
			types, values, survivor.id); err != nil {
			return 0, fmt.Errorf("upsert aliases: %w", err)
		}
	}
	return survivor.id, nil
}

// refresh applies a non-weak observation to the machine it resolved to. A weak one changes nothing
// but the times it was seen. A source ranking at least as high as the stored node renames it and
// may change its kind; a node only heard of before becomes a managed one.
func (a *applier) refresh(ctx context.Context, stored machine, n discover.Node) error {
	if n.Weak {
		return nil
	}
	observed := machine{key: n.Key, snmp: a.obs.Source == discover.SourceSNMP}
	takeOver := observed.rank() >= stored.rank()
	adoptKey := n.Key != "" && n.Key != stored.key &&
		(strings.HasPrefix(stored.key, "auto:") || (strings.HasPrefix(n.Key, devicePrefix) && !strings.HasPrefix(stored.key, devicePrefix)))
	key := stored.key
	if adoptKey {
		key = n.Key
	}
	_, err := a.tx.Exec(ctx,
		`UPDATE topology_nodes
		    SET name = CASE WHEN $2 AND $3 <> '' THEN $3 ELSE name END,
		        kind = CASE WHEN $2 THEN $4 ELSE kind END,
		        key = $5,
		        attrs = (attrs || $6) - 'discovered',
		        updated_at = now()
		  WHERE id = $1`,
		stored.id, takeOver, n.Name, string(n.Kind), key, attrsOf(n))
	return err
}

// merge folds node loser into node survivor: edges are re-pointed (duplicates folded into one,
// keeping the later sighting), and aliases, sources and owned nodes move over. The survivor keeps
// its own kind, name and key; attributes only the loser had are kept.
func (a *applier) merge(ctx context.Context, survivor, loser int64) error {
	for _, col := range [][2]string{{"from_id", "to_id"}, {"to_id", "from_id"}} {
		end, other := col[0], col[1]
		statements := []string{
			// An edge the survivor already has absorbs the loser's copy.
			`UPDATE topology_edges d
			    SET last_seen_at = greatest(d.last_seen_at, e.last_seen_at),
			        first_seen_at = least(d.first_seen_at, e.first_seen_at),
			        detail = CASE WHEN e.last_seen_at > d.last_seen_at THEN e.detail ELSE d.detail END
			   FROM topology_edges e
			  WHERE e.` + end + ` = $2 AND d.` + end + ` = $1 AND d.` + other + ` = e.` + other + `
			    AND d.relation = e.relation AND d.source = e.source`,
			`DELETE FROM topology_edges e
			  WHERE e.` + end + ` = $2 AND (e.` + other + ` = $1 OR EXISTS (
			        SELECT 1 FROM topology_edges d WHERE d.` + end + ` = $1 AND d.` + other + ` = e.` + other + `
			           AND d.relation = e.relation AND d.source = e.source))`,
			`UPDATE topology_edges SET ` + end + ` = $1 WHERE ` + end + ` = $2`,
		}
		for _, sql := range statements {
			if _, err := a.tx.Exec(ctx, sql, survivor, loser); err != nil {
				return fmt.Errorf("re-point edges: %w", err)
			}
		}
	}
	if _, err := a.tx.Exec(ctx, `UPDATE topology_aliases SET node_id = $1 WHERE node_id = $2`, survivor, loser); err != nil {
		return fmt.Errorf("move aliases: %w", err)
	}
	if _, err := a.tx.Exec(ctx,
		`INSERT INTO topology_node_sources (node_id, source, weak, last_seen_at)
		 SELECT $1, source, weak, last_seen_at FROM topology_node_sources WHERE node_id = $2
		 ON CONFLICT (node_id, source) DO UPDATE
		    SET last_seen_at = greatest(topology_node_sources.last_seen_at, EXCLUDED.last_seen_at),
		        weak = topology_node_sources.weak AND EXCLUDED.weak`, survivor, loser); err != nil {
		return fmt.Errorf("move sources: %w", err)
	}

	// Owned nodes follow their owner; two with the same identity become one.
	rows, err := a.tx.Query(ctx,
		`SELECT l.id, s.id FROM topology_nodes l
		   LEFT JOIN topology_nodes s ON s.owner_id = $1 AND s.kind = l.kind AND s.key = l.key
		  WHERE l.owner_id = $2`, survivor, loser)
	if err != nil {
		return err
	}
	type pair struct {
		child int64
		twin  *int64
	}
	var children []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.child, &p.twin); err != nil {
			rows.Close()
			return err
		}
		children = append(children, p)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, p := range children {
		if p.twin != nil {
			if err := a.merge(ctx, *p.twin, p.child); err != nil {
				return err
			}
			continue
		}
		if _, err := a.tx.Exec(ctx, `UPDATE topology_nodes SET owner_id = $1 WHERE id = $2`, survivor, p.child); err != nil {
			return fmt.Errorf("move owned node: %w", err)
		}
	}

	if _, err := a.tx.Exec(ctx,
		// The survivor ranks at least as high, so it is "discovered" only when both were.
		`UPDATE topology_nodes s
		 SET attrs = (l.attrs - 'discovered') || s.attrs ||
		     CASE WHEN l.attrs ? 'snmp' OR s.attrs ? 'snmp' THEN jsonb_build_object('snmp',
		         COALESCE(l.attrs->'snmp', '{}'::jsonb) || COALESCE(s.attrs->'snmp', '{}'::jsonb))
		     ELSE '{}'::jsonb END,
		     updated_at = now()
		 FROM topology_nodes l WHERE s.id = $1 AND l.id = $2`,
		survivor, loser); err != nil {
		return fmt.Errorf("merge attributes: %w", err)
	}
	if _, err := a.tx.Exec(ctx, `DELETE FROM topology_nodes WHERE id = $1`, loser); err != nil {
		return fmt.Errorf("delete merged node: %w", err)
	}
	a.merged[loser] = survivor
	return nil
}
