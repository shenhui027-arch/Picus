package topology

import (
	"context"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/devices"
	"picus/internal/topology/discover"
)

// Presence: whether a node or relation is still being seen. Health (status) says how a thing is
// doing; presence says whether the topology still knows it is there.
//
//   - online: a source saw it within that source's freshness window (Module.staleAfterFor), or a
//     person entered it. The devices source only registers managed hosts; an offline Edge cannot
//     keep its host online without a fresh sighting by another observation source.
//   - disconnected: every source that saw it is still working, and none has seen it within its
//     window. It shows as such at once, with when and by what it was last seen.
//   - unknown: not seen lately, but a source that saw it cannot look now (its Edge is offline, the
//     source's last run failed or is overdue, discovery is off). Not being able to look is not
//     having looked and found nothing.
//   - known_offline: disconnected or unknown, and a person chose to keep it as such. It is no longer asked
//     about, until a source sees it again.
//   - pending and dormant are traffic edge states (edgestate.go).
const (
	presenceOnline       = "online"
	presenceDisconnected = "disconnected"
	presenceUnknown      = "unknown"
	presenceKnownOffline = "known_offline"
)

// Why a presence is unknown.
const (
	unknownEdgeOffline   = "edge_offline"   // the Edge that reported it is offline
	unknownSourceFailed  = "source_failed"  // the source's last run failed
	unknownSourceStalled = "source_stalled" // the source has not run within its window
	unknownSourcePartial = "source_partial" // the source could not read the full list this round
)

// rediscoveredFor is how long something a person removed, once found again, is marked as new.
const rediscoveredFor = 24 * time.Hour

// presenceView is the presence of a node or an edge as the console and the agent see it.
type presenceView struct {
	State string `json:"state"`
	// Since is when it entered this state, as the presence timeline recorded it; null before the
	// first round after it changed.
	Since    *time.Time `json:"since"`
	LastSeen *time.Time `json:"last_seen_at"`
	// Sources are the sources that saw it. A traffic edge lists all its automatic sources.
	Sources []string `json:"sources"`
	Reason  string   `json:"reason,omitempty"` // unknown: one of unknown*; disconnected traffic edge: endpoint_down
	Basis   string   `json:"basis,omitempty"`  // which endpoint signal decided a traffic edge was disconnected
	// New marks a node or relation found again after a person removed it.
	New bool `json:"new,omitempty"`
}

// presenceRow is the state last recorded for an object (topology_presence).
type presenceRow struct {
	State    string
	Reason   string
	Since    time.Time
	LastSeen *time.Time
}

func nodeObject(id int64) string { return "node:" + strconv.FormatInt(id, 10) }

// edgeObject names a relation by its two ends and kind; a connects edge is the same either way round.
func edgeObject(from, to int64, relation string) string {
	if relation == relationConnects && from > to {
		from, to = to, from
	}
	return "edge:" + strconv.FormatInt(from, 10) + ":" + strconv.FormatInt(to, 10) + ":" + relation
}

// nodeRemovalKey and edgeRemovalKey identify what a person removed, so the same thing found
// again (under a new id) is recognized.
func nodeRemovalKey(n *nodeRow) string {
	return removalKey(n.Kind, n.OwnerID, n.Key)
}

func removalKey(kind string, owner int64, key string) string {
	return "node:" + kind + ":" + strconv.FormatInt(owner, 10) + ":" + key
}

func edgeRemovalKey(object string) string { return object }

// loadPresence reads, within the snapshot's transaction, what presence is judged from.
func loadPresence(ctx context.Context, tx pgx.Tx, snap *snapshot) error {
	if err := tx.QueryRow(ctx, `SELECT COALESCE(max(id), 0) FROM topology_presence_changes`).Scan(&snap.cursor); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT source, scope, label, started_at, finished_at, ok, error_code, last_success_at,
		CASE WHEN source = 'kube' THEN resources END FROM topology_runs`)
	if err != nil {
		return err
	}
	var r run
	var code string
	if _, err := pgx.ForEachRow(rows, []any{&r.Source, &r.Scope, &r.Label, &r.StartedAt, &r.FinishedAt, &r.OK, &code, &r.LastSuccessAt, &r.Resources}, func() error {
		item := r
		r.Resources = nil
		if code != "" {
			item.Error = &failure{Code: code}
		}
		snap.runs = append(snap.runs, item)
		return nil
	}); err != nil {
		return err
	}
	snap.acks = map[string]*time.Time{}
	rows, err = tx.Query(ctx, `SELECT object, last_seen_at FROM topology_offline_acks`)
	if err != nil {
		return err
	}
	var object string
	var at *time.Time
	if _, err := pgx.ForEachRow(rows, []any{&object, &at}, func() error {
		snap.acks[object] = at
		return nil
	}); err != nil {
		return err
	}
	snap.states = map[string]presenceRow{}
	rows, err = tx.Query(ctx, `SELECT object, state, reason, since, last_seen_at FROM topology_presence`)
	if err != nil {
		return err
	}
	var p presenceRow
	if _, err := pgx.ForEachRow(rows, []any{&object, &p.State, &p.Reason, &p.Since, &p.LastSeen}, func() error {
		snap.states[object] = p
		return nil
	}); err != nil {
		return err
	}
	snap.removals = map[string]time.Time{}
	rows, err = tx.Query(ctx, `SELECT key, max(removed_at) FROM topology_removals WHERE removed_at > now() - interval '30 days' GROUP BY key`)
	if err != nil {
		return err
	}
	var removed time.Time
	if _, err := pgx.ForEachRow(rows, []any{&object, &removed}, func() error {
		snap.removals[object] = removed
		return nil
	}); err != nil {
		return err
	}
	snap.aliasKeys = map[int64][]string{}
	rows, err = tx.Query(ctx, `SELECT a.node_id, 'alias:' || a.type || ':' || a.value
		FROM topology_aliases a JOIN topology_nodes n ON n.id = a.node_id
		WHERE n.created_at > now() - interval '24 hours'`)
	if err != nil {
		return err
	}
	var nodeID int64
	_, err = pgx.ForEachRow(rows, []any{&nodeID, &object}, func() error {
		snap.aliasKeys[nodeID] = append(snap.aliasKeys[nodeID], object)
		return nil
	})
	return err
}

// sourceHealth says whether a source could look at what it reports, from its runs and, for the
// Edge source, the devices' connection state.
type sourceHealth struct {
	now       time.Time
	window    func(source string) time.Duration
	runs      map[string][]run  // by source
	edgeIndex map[string]int    // scope -> row in runs["edge"]
	edgeScope map[string]string // reporter -> scope
	devices   map[int64]devices.Device
	silence   time.Duration
	idleAfter time.Duration
}

func newSourceHealth(snap snapshot, window func(string) time.Duration, devs map[int64]devices.Device) *sourceHealth {
	h := &sourceHealth{now: snap.now, window: window, runs: map[string][]run{}, devices: devs,
		edgeIndex: map[string]int{}, edgeScope: map[string]string{}}
	for _, r := range snap.runs {
		if r.Source == string(discover.SourceEdge) {
			h.edgeIndex[r.Scope] = len(h.runs[r.Source])
			if _, exists := h.edgeScope[r.Label]; !exists {
				h.edgeScope[r.Label] = r.Scope
			}
		}
		h.runs[r.Source] = append(h.runs[r.Source], r)
	}
	return h
}

// unavailable is why source cannot look at what scope (a device, cluster or profile id; "" for any) or
// reporter (the label of the run: a device, cluster or profile name; "" for any) reported, or "".
func (h *sourceHealth) unavailable(source, scope, reporter string, resources ...string) string {
	// An Edge named by its reporter is the device of its run, so its connection state counts too.
	if source == string(discover.SourceEdge) && scope == "" && reporter != "" {
		scope = h.edgeScope[reporter]
		if scope == "" {
			return unknownSourceStalled
		}
	}
	if source == string(discover.SourceEdge) && scope != "" && h.devices != nil {
		if id, err := strconv.ParseInt(scope, 10, 64); err == nil {
			if d, ok := h.devices[id]; !ok || d.Status != "online" {
				return unknownEdgeOffline
			}
		}
	}
	matched := h.runs[source]
	if source == string(discover.SourceEdge) && scope != "" {
		i, ok := h.edgeIndex[scope]
		if !ok {
			return unknownSourceStalled // an online device can still be awaiting its first poll
		}
		matched = matched[i : i+1]
		reporter = ""
	}
	window := h.window(source)
	reason := unknownSourceStalled
	for _, r := range matched {
		if (scope != "" && r.Scope != scope) || (reporter != "" && r.Label != reporter) {
			continue
		}
		recent := r.FinishedAt != nil && !r.FinishedAt.Before(h.now.Add(-window))
		if recent && r.OK {
			if source == string(discover.SourceEdge) {
				if r.StartedAt.After(*r.FinishedAt) {
					return unknownSourcePartial
				}
				if r.LastSuccessAt != nil && r.LastSuccessAt.Before(h.now.Add(-window)) {
					continue
				}
			}
			if source == string(discover.SourceKube) {
				// A run in progress may already have applied its sightings, but has not yet
				// committed the list coverage that would allow an absence decision.
				if r.StartedAt.After(*r.FinishedAt) {
					return unknownSourcePartial
				}
				if len(resources) == 0 && len(r.Resources) > 0 && r.Resources.state() != readComplete {
					return unknownSourcePartial
				}
				for _, name := range resources {
					seen := r.Resources[name]
					if seen.State != readComplete || seen.LastCompleteAt == nil {
						return unknownSourcePartial
					}
					if seen.LastCompleteAt.Before(h.now.Add(-window)) {
						return unknownSourceStalled
					}
				}
			}
			return ""
		}
		if recent && !r.OK {
			reason = unknownSourceFailed
			if r.Error != nil && r.Error.Code == "device_offline" {
				reason = unknownEdgeOffline
			} else if source == string(discover.SourceEdge) && r.Error != nil && r.Error.Code == edgeNotScheduled {
				reason = unknownSourcePartial
			}
		}
	}
	return reason
}

// A registration is not a sighting. A successful self-report always includes
// the managed host, so no fresh sighting cannot by itself prove the host down.
func (h *sourceHealth) unobservedHost(id int64) string {
	if why := h.unavailable(string(discover.SourceEdge), strconv.FormatInt(id, 10), ""); why != "" {
		return why
	}
	return unknownSourcePartial
}

// A missing child can be judged only against the corresponding full list from
// the host that owns it. Positive sightings remain usable in a partial report.
func (l *lives) edgeRead(row *nodeRow) (scope string, partial bool) {
	for host, hops := row, 0; host != nil && hops < 8; host, hops = l.byID[host.OwnerID], hops+1 {
		if id := attrInt(host.Attrs, discover.AttrDeviceID); id > 0 {
			switch row.Kind {
			case string(discover.KindMiddleware):
				container, _ := row.Attrs[discover.AttrContainerID].(string)
				partial = !completeListeners(host.Attrs) || container != "" && !completeContainers(host.Attrs)
			case string(discover.KindContainer):
				partial = !completeContainers(host.Attrs)
			}
			return strconv.FormatInt(id, 10), partial
		}
	}
	return "", false
}

func (l *lives) edgeRelationUnavailable(s edgeSource) string {
	from, to := l.byID[s.row.From], l.byID[s.row.To]
	fromScope, fromPartial := l.edgeRead(from)
	toScope, toPartial := l.edgeRead(to)
	// A placement's target identifies the reporting device even after a rename
	// and for inferred placements whose reporter is the synthetic "placement".
	scope := ""
	if s.row.Relation == relationRunsOn {
		scope = toScope
		if scope == "" {
			scope = fromScope
		}
	}
	if why := l.health.unavailable(s.Source, scope, s.Reporter); why != "" {
		return why
	}
	if fromPartial || toPartial {
		return unknownSourcePartial
	}
	if s.row.Relation == relationRunsOn && from != nil && to != nil &&
		from.Kind == string(discover.KindService) && to.Kind == string(discover.KindHost) {
		if s.Via == "container" && !completeContainers(to.Attrs) ||
			s.Via != "container" && !completeListeners(to.Attrs) {
			return unknownSourcePartial
		}
	}
	return ""
}

// present judges the presence of every node and edge of g. Managed hosts ignore registration by
// devices and are unknown while their device is offline unless another source besides Edge sees them.
// Registration never advances their last sighting or invalidates an offline acknowledgement.
func (g *graph) present(snap snapshot, h *sourceHealth) {
	l := newLives(snap, h)
	byID := l.byID
	for _, id := range g.order {
		n := g.nodes[id]
		p := presenceView{Sources: []string{}, LastSeen: n.lastSeen}
		deviceID := attrInt(n.row.Attrs, discover.AttrDeviceID)
		fresh, otherFresh := !n.stale, false
		if deviceID > 0 {
			fresh = false
			p.LastSeen = nil
			for _, s := range n.row.Sources {
				if s.Source == string(discover.SourceDevices) {
					continue
				}
				if p.LastSeen == nil || s.LastSeen.After(*p.LastSeen) {
					lastSeen := s.LastSeen
					p.LastSeen = &lastSeen
				}
				if !s.LastSeen.Before(snap.now.Add(-h.window(s.Source))) {
					fresh = true
					otherFresh = otherFresh || s.Source != string(discover.SourceEdge)
				}
			}
		}
		switch {
		case !n.row.Manual && deviceID > 0 && h.devices != nil && h.devices[deviceID].Status != "online" && !otherFresh:
			p.State, p.Reason = presenceUnknown, unknownEdgeOffline
			p.Sources = append(p.Sources, string(discover.SourceEdge))
		case n.row.Manual || fresh:
			p.State = presenceOnline
			for _, s := range n.row.Sources {
				if deviceID > 0 && s.Source == string(discover.SourceDevices) {
					continue
				}
				if !s.LastSeen.Before(snap.now.Add(-h.window(s.Source))) {
					p.Sources = append(p.Sources, s.Source)
				}
			}
		case deviceID > 0:
			p.State, p.Reason = presenceUnknown, h.unobservedHost(deviceID)
			p.Sources = append(p.Sources, string(discover.SourceEdge))
		default:
			p.State = presenceDisconnected
			for _, s := range n.row.Sources {
				if deviceID > 0 && s.Source == string(discover.SourceDevices) {
					continue
				}
				p.Sources = append(p.Sources, s.Source)
				scopes := []string{""}
				why := ""
				partial := false
				switch s.Source {
				case string(discover.SourceEdge):
					scopes[0], partial = l.edgeRead(n.row)
				case string(discover.SourceKube):
					why = l.kubeUnavailable(n.row, nil)
					scopes = nil
				case string(discover.SourceSNMP):
					if profiles, _ := n.row.Attrs["snmp"].(map[string]any); len(profiles) > 0 {
						scopes = scopes[:0]
						for profileID := range profiles {
							scopes = append(scopes, profileID)
						}
						sort.Strings(scopes)
					}
				}
				for _, scope := range scopes {
					why = h.unavailable(s.Source, scope, "")
					if why == "" {
						break
					}
				}
				if why == "" && partial {
					why = unknownSourcePartial
				}
				if why != "" && (p.Reason == "" || why == unknownSourcePartial) {
					p.State, p.Reason = presenceUnknown, why
				}
			}
		}
		if n.kind() == string(discover.KindService) {
			end := l.of(id)
			if end.observedPlacement() {
				// A confirmed stop takes precedence over trace sightings.
				switch end.state {
				case lifeDown:
					p.State, p.Reason = presenceDisconnected, "service_offline"
				case lifeUnknown:
					// Fresh traces still prove the service is present when instances cannot be checked.
					if p.State != presenceOnline || !slices.Contains(p.Sources, string(discover.SourceTraces)) {
						p.State, p.Reason = presenceUnknown, end.reason
					}
				case lifeUp:
					p.State, p.Reason = presenceOnline, ""
				}
			}
		}
		object := nodeObject(id)
		if (p.State == presenceDisconnected || p.State == presenceUnknown) && acked(snap.acks, object, p.LastSeen) {
			p.State = presenceKnownOffline
		}
		for _, key := range append([]string{nodeRemovalKey(n.row)}, snap.aliasKeys[id]...) {
			if removed, ok := snap.removals[key]; ok && n.row.CreatedAt.After(removed) && snap.now.Sub(n.row.CreatedAt) < rediscoveredFor {
				p.New = true
				break
			}
		}
		p.Since = since(snap.states[object], p.State)
		n.presence = p
	}
	for _, e := range g.edges {
		p := presenceView{Sources: []string{}, LastSeen: e.LastSeen}
		e.LastTraffic = nil
		if e.candidate {
			p.State = presenceUnknown
			e.presence = p
			e.objects = []string{}
			continue
		}
		objects := []string{}
		var hasTraffic bool
		for _, s := range e.Sources {
			if s.row != nil {
				hasTraffic = hasTraffic || (s.row.LastTraffic != nil && s.row.Source != string(discover.SourceManual))
				if o := edgeObject(s.row.From, s.row.To, s.row.Relation); len(objects) == 0 || objects[len(objects)-1] != o {
					objects = append(objects, o)
				}
			}
		}
		e.objects = objects
		switch {
		case trafficRelation(e.Relation) && hasTraffic:
			p.State, p.Reason, p.Basis, e.LastTraffic = trafficState(e, l, snap.now, h.idleAfter)
			for _, s := range e.Sources {
				if s.Source != string(discover.SourceManual) {
					p.Sources = append(p.Sources, s.Source)
				}
			}
			// A declared dependency stays fresh until an endpoint is confirmed down.
			// For automatic edges, unknown keeps the source's own freshness.
			e.Stale = p.State == presenceDisconnected ||
				(!e.Manual && (p.State == presenceDormant || (p.State == presenceUnknown && e.Stale)))
		case e.Manual || !e.Stale:
			p.State = presenceOnline
			for _, s := range e.Sources {
				if !s.Stale && s.Source != string(discover.SourceManual) {
					p.Sources = append(p.Sources, s.Source)
				}
			}
		default:
			p.State = presenceDisconnected
			for _, s := range e.Sources {
				p.Sources = append(p.Sources, s.Source)
				var why string
				switch {
				case s.Source == string(discover.SourceKube) && s.row != nil:
					why = l.kubeUnavailable(byID[s.row.From], byID[s.row.To])
				case s.Source == string(discover.SourceEdge) && s.row != nil:
					why = l.edgeRelationUnavailable(s)
				default:
					why = h.unavailable(s.Source, "", s.Reporter)
				}
				if why != "" && (p.Reason == "" || why == unknownSourcePartial) {
					p.State, p.Reason = presenceUnknown, why
				}
			}
		}
		if (p.State == presenceDisconnected || p.State == presenceUnknown) && len(objects) > 0 {
			all := true
			for _, o := range objects {
				all = all && acked(snap.acks, o, p.LastSeen)
			}
			if all {
				p.State = presenceKnownOffline
			}
		}
		for _, s := range e.Sources {
			if s.row == nil {
				continue
			}
			if removed, ok := snap.removals[edgeRemovalKey(edgeObject(s.row.From, s.row.To, s.row.Relation))]; ok &&
				s.row.FirstSeen.After(removed) && snap.now.Sub(s.row.FirstSeen) < rediscoveredFor {
				p.New = true
			}
		}
		if len(objects) == 1 {
			p.Since = since(snap.states[objects[0]], p.State)
		}
		e.presence = p
	}
}

// acked says whether a person kept object as known offline at a last sighting no older than lastSeen.
func acked(acks map[string]*time.Time, object string, lastSeen *time.Time) bool {
	at, ok := acks[object]
	if !ok {
		return false
	}
	return lastSeen == nil || (at != nil && !at.Before(*lastSeen))
}

func since(row presenceRow, state string) *time.Time {
	if row.State != state || row.Since.IsZero() {
		return nil
	}
	at := row.Since
	return &at
}
