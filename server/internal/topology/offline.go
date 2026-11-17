package topology

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/topology/discover"
)

// What becomes of disconnected nodes and relations (presence.go): the timeline of presence after
// every round, the list of what waits for a person, and their decisions.

const (
	maxConfirm         = 500 // objects one confirm may name
	maxChanges         = 500 // changes one read returns
	maxOfflineIncident = 200 // active incidents looked at for the list
)

// presenceObject is one node or relation as the presence timeline records it.
type presenceObject struct {
	object           string
	nodeID           int64
	from, to         int64
	relation, name   string
	state, reason    string
	lastSeen         *time.Time
	managed, removed bool
}

// rawObjects are every node and relation of the unfolded graph, with their presence.
func rawObjects(g *graph) []presenceObject {
	out := make([]presenceObject, 0, len(g.order)+len(g.edges))
	for _, id := range g.order {
		n := g.nodes[id]
		out = append(out, presenceObject{object: nodeObject(id), nodeID: id, name: n.row.Name, state: n.presence.State,
			reason: n.presence.Reason, lastSeen: n.presence.LastSeen, managed: attrInt(n.row.Attrs, discover.AttrDeviceID) > 0})
	}
	for _, e := range g.edges {
		if len(e.objects) == 0 {
			continue // manual only: nothing to judge
		}
		from, to := g.nodes[e.From], g.nodes[e.To]
		if from == nil || to == nil {
			continue
		}
		out = append(out, presenceObject{object: e.objects[0], from: e.From, to: e.To, relation: e.Relation,
			name: from.row.Name + " → " + to.row.Name, state: e.presence.State, reason: e.presence.Reason, lastSeen: e.presence.LastSeen})
	}
	return out
}

// recordPresence writes what changed since the last round to the presence timeline: objects whose
// state changed, objects new to it, and objects that went (pruned, or gone from a snapshot).
func (m *Module) recordPresence(ctx context.Context) error {
	data, _ := m.statusFor(ctx)
	return m.store.inTx(ctx, func(tx pgx.Tx) error {
		g, snap, err := m.graphIn(ctx, tx, data, false, true)
		if err != nil {
			return err
		}
		batch := &pgx.Batch{}
		current := map[string]bool{}
		for _, o := range rawObjects(g) {
			current[o.object] = true
			// Seen again: the decision to keep it offline is spent, and with it its shelter from pruning.
			if _, kept := snap.acks[o.object]; kept && o.state == presenceOnline {
				batch.Queue(`DELETE FROM topology_offline_acks WHERE object = $1`, o.object)
			}
			prev, known := snap.states[o.object]
			if known && prev.State == o.state && prev.Reason == o.reason {
				continue
			}
			queuePresence(batch, o, prev.State, "")
		}
		for object, prev := range snap.states {
			if current[object] {
				continue
			}
			batch.Queue(`INSERT INTO topology_presence_changes (object, node_id, from_id, to_id, relation, name, from_state, to_state)
				SELECT object, node_id, from_id, to_id, relation,
				       COALESCE((SELECT c.name FROM topology_presence_changes c WHERE c.object = p.object ORDER BY c.id DESC LIMIT 1), p.object),
				       $2, 'removed' FROM topology_presence p WHERE p.object = $1`, object, prev.State)
			batch.Queue(`DELETE FROM topology_presence WHERE object = $1`, object)
		}
		if batch.Len() == 0 {
			return nil
		}
		return tx.SendBatch(ctx, batch).Close()
	})
}

// queuePresence records o's state now, and the change from prev ("" when o is new) by actor.
func queuePresence(batch *pgx.Batch, o presenceObject, prev, actor string) {
	nodeID, from, to, relation := nullID(o.nodeID), nullID(o.from), nullID(o.to), nullText(o.relation)
	batch.Queue(`INSERT INTO topology_presence (object, node_id, from_id, to_id, relation, state, reason, since, last_seen_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, now(), $8)
		ON CONFLICT (object) DO UPDATE SET state = EXCLUDED.state, reason = EXCLUDED.reason, last_seen_at = EXCLUDED.last_seen_at,
		       since = CASE WHEN topology_presence.state = EXCLUDED.state THEN topology_presence.since ELSE now() END`,
		o.object, nodeID, from, to, relation, o.state, o.reason, o.lastSeen)
	batch.Queue(`INSERT INTO topology_presence_changes (object, node_id, from_id, to_id, relation, name, from_state, to_state, reason, actor)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`, o.object, nodeID, from, to, relation, o.name, prev, o.state, o.reason, actor)
}

func nullID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

func nullText(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// offlineItem is one node or relation that waits for a person, or that a person kept.
type offlineItem struct {
	Object   string       `json:"object"`
	Type     string       `json:"type"` // "node" or "edge"
	ID       int64        `json:"id,omitempty"`
	Kind     string       `json:"kind,omitempty"`     // a node's kind
	Relation string       `json:"relation,omitempty"` // an edge's
	Name     string       `json:"name"`
	From     *peerView    `json:"from,omitempty"`
	To       *peerView    `json:"to,omitempty"`
	Presence presenceView `json:"presence"`
	// With counts what goes with a node: the nodes it holds and the relations that touch them,
	// disconnected too; they are not listed apart.
	With      int           `json:"with"`
	Managed   bool          `json:"managed"` // a machine with an Edge: it can be kept, not removed here
	Incidents []incidentRef `json:"incidents"`
}

type incidentRef struct {
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	Severity string `json:"severity"`
	Status   string `json:"status"`
}

// offline lists the disconnected nodes and relations of g in state (disconnected, or
// known_offline): a node first, with what is disconnected because it is; a relation only when
// neither end is such a node.
func offline(g *graph, state string) []offlineItem {
	pendingNode := func(id int64) bool {
		n := g.nodes[id]
		return n != nil && n.presence.State == state
	}
	// root is the topmost owner in state that holds id, or 0.
	root := func(id int64) int64 {
		top := int64(0)
		for n, hops := g.nodes[id], 0; n != nil && hops < 8; n, hops = g.nodes[n.row.OwnerID], hops+1 {
			if n.presence.State == state {
				top = n.row.ID
			}
		}
		return top
	}
	items := []offlineItem{}
	index := map[int64]int{}
	for _, id := range g.order {
		if !pendingNode(id) {
			continue
		}
		if top := root(id); top != id {
			continue
		}
		n := g.nodes[id]
		index[id] = len(items)
		items = append(items, offlineItem{Object: nodeObject(id), Type: "node", ID: id, Kind: n.kind(), Name: n.row.Name,
			Presence: n.presence, Managed: attrInt(n.row.Attrs, discover.AttrDeviceID) > 0, Incidents: []incidentRef{}})
	}
	for _, id := range g.order {
		if top := root(id); top != 0 && top != id {
			items[index[top]].With++
		}
	}
	for _, e := range g.edges {
		if e.presence.State != state || len(e.objects) == 0 {
			continue
		}
		if a, b := root(e.From), root(e.To); a != 0 || b != 0 {
			if a != 0 {
				items[index[a]].With++
			} else {
				items[index[b]].With++
			}
			continue
		}
		from, to := peerOf(g.nodes[e.From]), peerOf(g.nodes[e.To])
		items = append(items, offlineItem{Object: e.objects[0], Type: "edge", Relation: e.Relation, Name: from.Name + " → " + to.Name,
			From: &from, To: &to, Presence: e.presence, Incidents: []incidentRef{}})
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i].Presence.LastSeen, items[j].Presence.LastSeen
		switch {
		case a == nil || b == nil:
			return a != nil
		default:
			return a.After(*b) // the most recently lost first
		}
	})
	return items
}

func (m *Module) offlineHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	state := r.URL.Query().Get("state")
	switch state {
	case "":
		state = presenceDisconnected
	case presenceDisconnected, presenceKnownOffline:
	default:
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "topology.invalid_state", "state 只能是 disconnected 或 known_offline")
		return
	}
	g, _, _, _, err := m.loadGraph(r.Context(), false, true)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	items := offline(g, state)
	if err := m.relatedIncidents(r.Context(), g, items); err != nil {
		m.log.Warn("incidents for disconnected topology", "error", err)
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "counts": offlineCounts(g)})
}

// relatedIncidents fills in the active incidents that name each item (a node, or either end of a relation).
func (m *Module) relatedIncidents(ctx context.Context, g *graph, items []offlineItem) error {
	if len(items) == 0 {
		return nil
	}
	list, err := m.incidents.Active(ctx, maxOfflineIncident)
	if err != nil {
		return err
	}
	aliases, err := m.store.aliases(ctx, nil)
	if err != nil {
		return err
	}
	byNode := map[int64][]incidentRef{}
	for _, inc := range list.Items {
		ref := incidentRef{ID: inc.ID, Title: inc.Title, Severity: inc.Severity, Status: inc.Status}
		for _, id := range g.matchIncident(inc.Service, inc.Labels, aliases) {
			byNode[id] = append(byNode[id], ref)
		}
	}
	for i := range items {
		it := &items[i]
		ids := []int64{it.ID}
		if it.Type == "edge" {
			ids = []int64{it.From.ID, it.To.ID}
		}
		seen := map[int64]bool{}
		for _, id := range ids {
			for _, ref := range byNode[id] {
				if !seen[ref.ID] {
					seen[ref.ID] = true
					it.Incidents = append(it.Incidents, ref)
				}
			}
		}
	}
	return nil
}

// offlineCounts is how many nodes and relations wait for a person, as the page's entry shows them.
func offlineCounts(g *graph) map[string]int {
	counts := map[string]int{"nodes": 0, "edges": 0, "unknown": 0, "known_offline": 0}
	for _, item := range offline(g, presenceDisconnected) {
		counts[item.Type+"s"]++
	}
	// Counted as the list of what is kept shows it: a node with what goes with it is one.
	counts["known_offline"] = len(offline(g, presenceKnownOffline))
	for _, id := range g.order {
		if g.nodes[id].presence.State == presenceUnknown {
			counts["unknown"]++
		}
	}
	return counts
}

type confirmRequest struct {
	Action  string   `json:"action"` // "remove" or "keep"
	Objects []string `json:"objects"`
}

type confirmRefusal struct {
	Object string `json:"object"`
	Reason string `json:"reason"` // not_found, not_disconnected, managed
}

// confirmHandler applies a person's decision to disconnected nodes and relations: remove them
// from the topology (found again, they come back marked as new), or keep them as known offline
// (shown, no longer asked about). A node takes what it holds and the relations touching it along.
// Each object decided leaves an audit row and a presence change.
func (m *Module) confirmHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	var req confirmRequest
	if !httpapi.ReadJSON(w, r, &req) {
		return
	}
	if req.Action != "remove" && req.Action != "keep" {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "topology.invalid_action", "action 只能是 remove 或 keep")
		return
	}
	if len(req.Objects) == 0 || len(req.Objects) > maxConfirm {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "topology.invalid_objects", fmt.Sprintf("一次确认 1 到 %d 个对象", maxConfirm))
		return
	}
	data, _ := m.statusFor(r.Context())
	done := []string{}
	refused := []confirmRefusal{}
	err := m.store.inTx(r.Context(), func(tx pgx.Tx) error {
		g, _, err := m.graphIn(r.Context(), tx, data, false, true)
		if err != nil {
			return err
		}
		objects := map[string]presenceObject{}
		for _, o := range rawObjects(g) {
			objects[o.object] = o
		}
		batch := &pgx.Batch{}
		kept := map[string]presenceObject{}
		seen := map[string]bool{}
		for _, object := range req.Objects {
			if seen[object] {
				continue
			}
			seen[object] = true
			o, ok := objects[object]
			switch {
			case !ok:
				refused = append(refused, confirmRefusal{object, "not_found"})
				continue
			case o.state != presenceDisconnected && !(req.Action == "remove" && o.state == presenceKnownOffline):
				refused = append(refused, confirmRefusal{object, "not_disconnected"})
				continue
			case req.Action == "remove" && o.managed:
				refused = append(refused, confirmRefusal{object, "managed"})
				continue
			}
			done = append(done, object)
			target, detail := "topology_edge/"+object, map[string]any{"name": o.name, "last_seen_at": o.lastSeen, "relation": o.relation}
			if o.nodeID != 0 {
				n := g.nodes[o.nodeID]
				target, detail = fmt.Sprintf("topology_node/%d", o.nodeID), map[string]any{"name": o.name, "kind": n.kind(), "last_seen_at": o.lastSeen}
			}
			if req.Action == "remove" {
				queueRemoval(batch, g, o, user.Username)
			} else {
				for _, k := range keptWith(g, o) {
					kept[k.object] = k
				}
			}
			if err := auth.AuditDetailIn(r.Context(), tx, user.Username, "topology.offline."+req.Action, target, detail); err != nil {
				return err
			}
		}
		for _, k := range kept {
			queueKeep(batch, k, user.Username)
		}
		if batch.Len() == 0 {
			return nil
		}
		return tx.SendBatch(r.Context(), batch).Close()
	})
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"done": done, "refused": refused})
}

// keptWith is o and, for a node, what is disconnected with it: the nodes it holds and the
// relations touching any of them.
func keptWith(g *graph, o presenceObject) []presenceObject {
	if o.nodeID == 0 {
		return []presenceObject{o}
	}
	held := map[int64]bool{o.nodeID: true}
	for changed := true; changed; {
		changed = false
		for _, id := range g.order {
			if n := g.nodes[id]; !held[id] && held[n.row.OwnerID] {
				held[id], changed = true, true
			}
		}
	}
	var out []presenceObject
	for _, x := range rawObjects(g) {
		switch {
		case x.state != presenceDisconnected:
		case x.nodeID != 0 && held[x.nodeID]:
			out = append(out, x)
		case x.nodeID == 0 && (held[x.from] || held[x.to]):
			out = append(out, x)
		}
	}
	return out
}

func queueKeep(batch *pgx.Batch, o presenceObject, actor string) {
	batch.Queue(`INSERT INTO topology_offline_acks (object, node_id, from_id, to_id, relation, last_seen_at, acked_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (object) DO UPDATE SET last_seen_at = EXCLUDED.last_seen_at, acked_by = EXCLUDED.acked_by, acked_at = now()`,
		o.object, nullID(o.nodeID), nullID(o.from), nullID(o.to), nullText(o.relation), o.lastSeen, actor)
	prev := o.state
	o.state, o.reason = presenceKnownOffline, ""
	queuePresence(batch, o, prev, actor)
}

func queueRemoval(batch *pgx.Batch, g *graph, o presenceObject, actor string) {
	if o.nodeID != 0 {
		n := g.nodes[o.nodeID]
		batch.Queue(`INSERT INTO topology_removals (kind, key, name, removed_by) VALUES ($1, $2, $3, $4)`,
			n.kind(), nodeRemovalKey(n.row), o.name, actor)
		batch.Queue(`INSERT INTO topology_removals (kind, key, name, removed_by)
			SELECT $2, 'alias:' || type || ':' || value, $3, $4 FROM topology_aliases WHERE node_id = $1`,
			o.nodeID, n.kind(), o.name, actor)
		batch.Queue(`DELETE FROM topology_nodes WHERE id = $1 AND NOT manual`, o.nodeID)
	} else {
		batch.Queue(`INSERT INTO topology_removals (kind, key, name, removed_by) VALUES ('edge', $1, $2, $3)`, edgeRemovalKey(o.object), o.name, actor)
		batch.Queue(`DELETE FROM topology_edges WHERE source <> 'manual' AND relation = $3
			AND ((from_id = $1 AND to_id = $2) OR ($3 = 'connects' AND from_id = $2 AND to_id = $1))`, o.from, o.to, o.relation)
	}
	batch.Queue(`INSERT INTO topology_presence_changes (object, node_id, from_id, to_id, relation, name, from_state, to_state, actor)
		VALUES ($1, $2, $3, $4, $5, $6, $7, 'removed', $8)`, o.object, nullID(o.nodeID), nullID(o.from), nullID(o.to), nullText(o.relation), o.name, o.state, actor)
	batch.Queue(`DELETE FROM topology_presence WHERE object = $1`, o.object)
}

// presenceChange is one entry of the presence timeline.
type presenceChange struct {
	ID        int64     `json:"id"`
	Object    string    `json:"object"`
	NodeID    *int64    `json:"node_id"`
	FromID    *int64    `json:"from_id"`
	ToID      *int64    `json:"to_id"`
	Relation  *string   `json:"relation"`
	Name      string    `json:"name"`
	FromState string    `json:"from_state"`
	ToState   string    `json:"to_state"`
	Reason    string    `json:"reason"`
	Actor     string    `json:"actor"`
	At        time.Time `json:"at"`
}

// changesHandler reads the presence timeline: after a change id (what the console polls for, to
// refresh at once when a round changed something), for one object or node, newest last.
func (m *Module) changesHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := r.URL.Query()
	after, err := strconv.ParseInt(cmpOr(q.Get("after"), "0"), 10, 64)
	if err != nil || after < 0 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "topology.invalid_after", "after 必须是非负整数")
		return
	}
	limit, err := strconv.Atoi(cmpOr(q.Get("limit"), "100"))
	if err != nil || limit < 1 || limit > maxChanges {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "topology.invalid_limit", fmt.Sprintf("limit 必须是 1 到 %d 的整数", maxChanges))
		return
	}
	node, ok := optionalID(w, q.Get("node"), "节点")
	if !ok {
		return
	}
	object := strings.TrimSpace(q.Get("object"))
	var changes []presenceChange
	var cursor int64
	err = pgx.BeginTxFunc(r.Context(), m.store.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		changes, err = m.store.presenceChanges(r.Context(), tx, after, node, object, limit)
		if err != nil {
			return err
		}
		cursor, err = m.store.presenceCursor(r.Context(), tx)
		return err
	})
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"changes": changes, "cursor": cursor})
}

func cmpOr(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

// presenceChanges reads the timeline after id, of a node (its own changes and its relations') or
// of one object, or all; the last limit of them when a node or object is asked, else the first.
func (s *store) presenceChanges(ctx context.Context, tx pgx.Tx, after, node int64, object string, limit int) ([]presenceChange, error) {
	query := `SELECT id, object, node_id, from_id, to_id, relation, name, from_state, to_state, reason, actor, at
		FROM topology_presence_changes WHERE id > $1
		  AND ($2::bigint = 0 OR node_id = $2 OR from_id = $2 OR to_id = $2)
		  AND ($3 = '' OR object = $3)`
	if node != 0 || object != "" {
		query = `SELECT * FROM (` + query + ` ORDER BY id DESC LIMIT $4) recent ORDER BY id`
	} else {
		query += ` ORDER BY id LIMIT $4`
	}
	rows, err := tx.Query(ctx, query, after, node, object, limit)
	if err != nil {
		return nil, fmt.Errorf("list presence changes: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[presenceChange])
}

// presenceCursor is the id of the latest presence change, 0 before the first.
func (s *store) presenceCursor(ctx context.Context, tx pgx.Tx) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx, `SELECT COALESCE(max(id), 0) FROM topology_presence_changes`).Scan(&id)
	return id, err
}

// Relation is a relation of the topology as it was at a moment (RelationsAt).
type Relation struct {
	FromID   int64    `json:"from_id"`
	From     string   `json:"from"`
	ToID     int64    `json:"to_id"`
	To       string   `json:"to"`
	Relation string   `json:"relation"`
	Sources  []string `json:"sources"`
	// Recorded is true for a deleted relation that the presence timeline had online then; false
	// when the remaining edge rows' first and last sightings say it held.
	Recorded bool `json:"recorded"`
}

// RelationsAt is the topology's relations as they held at a moment, for telling whether two
// things were related when something happened. A relation held then when a source saw it within
// its freshness window of that moment (between its first and last sighting). The last timeline
// entry by then can rule it out as disconnected, kept offline or removed only when that entry is
// no earlier than the edge rows' latest sighting; an online entry does not override remaining
// rows. A deleted relation is listed only if its last entry by then was online. Manual relations
// always hold.
//
// Limits: the first and last sightings do not say whether a relation went away in between and
// came back, and before the timeline began (this version) only they speak; relations removed
// before then are not known at all.
func (m *Module) RelationsAt(ctx context.Context, at time.Time) ([]Relation, error) {
	snap, err := m.store.load(ctx)
	if err != nil {
		return nil, err
	}
	names := make(map[int64]string, len(snap.nodes))
	for _, n := range snap.nodes {
		names[n.ID] = n.Name
	}
	type held struct {
		rel           Relation
		valid, manual bool
		lastSeen      time.Time
	}
	byObject := map[string]*held{}
	var order []string
	for _, e := range snap.edges {
		object := edgeObject(e.From, e.To, e.Relation)
		h := byObject[object]
		if h == nil {
			h = &held{rel: Relation{FromID: e.From, From: names[e.From], ToID: e.To, To: names[e.To], Relation: e.Relation, Sources: []string{}}}
			byObject[object] = h
			order = append(order, object)
		}
		if e.FirstSeen.After(at) {
			continue
		}
		if e.LastSeen.After(h.lastSeen) {
			h.lastSeen = e.LastSeen
		}
		h.manual = h.manual || e.Source == string(discover.SourceManual)
		if e.Source == string(discover.SourceManual) || !e.LastSeen.Before(at.Add(-m.staleAfterFor(e.Source))) {
			h.valid = true
			h.rel.Sources = append(h.rel.Sources, e.Source)
		}
	}
	// Remaining rows need an offline entry at least as new as their last sighting; deleted ones need an online entry.
	rows, err := m.store.pool.Query(ctx, `SELECT DISTINCT ON (object) object, from_id, to_id, relation, name, to_state, at
		FROM topology_presence_changes WHERE from_id IS NOT NULL AND at <= $1 ORDER BY object, id DESC`, at)
	if err != nil {
		return nil, fmt.Errorf("read presence timeline: %w", err)
	}
	var object, relation, name, state string
	var from, to int64
	var changedAt time.Time
	if _, err := pgx.ForEachRow(rows, []any{&object, &from, &to, &relation, &name, &state, &changedAt}, func() error {
		h := byObject[object]
		switch state {
		case presenceOnline:
			if h == nil {
				a, b, _ := strings.Cut(name, " → ")
				h = &held{rel: Relation{FromID: from, From: a, ToID: to, To: b, Relation: relation, Sources: []string{}}}
				byObject[object] = h
				order = append(order, object)
				h.valid, h.rel.Recorded = true, true
			}
		case presenceDisconnected, presenceKnownOffline, "removed":
			if h != nil && !h.manual && !changedAt.Before(h.lastSeen) {
				h.valid = false
			}
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("read presence timeline: %w", err)
	}
	out := []Relation{}
	for _, object := range order {
		if h := byObject[object]; h.valid {
			out = append(out, h.rel)
		}
	}
	return out, nil
}
