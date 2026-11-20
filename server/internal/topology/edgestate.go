package topology

import (
	"slices"
	"strconv"
	"time"

	"picus/internal/topology/discover"
)

// trafficRelations can carry traffic. Rows with last_traffic_at follow their endpoints and
// when traffic last passed.
var trafficRelations = []string{relationCalls, relationDependsOn, relationTalksTo, relationMonitors}

func trafficRelation(relation string) bool {
	return slices.Contains(trafficRelations, relation)
}

const (
	presencePending = "pending" // an end came back after the last traffic; drawn dashed, still in impact
	presenceDormant = "dormant" // both ends up, no traffic for edge_idle_after; left out of impact
)

const (
	defaultTraceSilence  = 30 * time.Minute
	defaultEdgeIdleAfter = 7 * 24 * time.Hour
)

// life is whether a node is up, as the endpoint of a traffic relation sees it.
type life struct {
	state  string    // lifeUp, lifeDown, lifeUnknown
	since  time.Time // when it last came up; zero when unknown or it has no signal of its own
	basis  string    // what decided: basisContainer, basisKube, basisEdge, basisTraces, basisNone
	reason string    // lifeUnknown: an unknown* code
}

const lifeUp, lifeDown, lifeUnknown = "up", "down", "unknown"
const basisContainer, basisKube, basisEdge, basisTraces, basisNone = "container", "kube", "edge", "traces", "none"

// lives answers the life of each raw node of snap (unfolded ids), memoized.
type lives struct {
	snap       snapshot
	health     *sourceHealth
	byID       map[int64]*nodeRow
	runsOn     map[int64][]int64
	containers map[int64]map[string]int64 // host id -> container key -> node id
	memo       map[int64]life
}

func newLives(snap snapshot, h *sourceHealth) *lives {
	l := &lives{
		snap: snap, health: h, byID: make(map[int64]*nodeRow, len(snap.nodes)),
		runsOn: map[int64][]int64{}, containers: map[int64]map[string]int64{}, memo: map[int64]life{},
	}
	for i := range snap.nodes {
		row := &snap.nodes[i]
		l.byID[row.ID] = row
		if row.Kind == string(discover.KindContainer) && row.OwnerID != 0 {
			if l.containers[row.OwnerID] == nil {
				l.containers[row.OwnerID] = map[string]int64{}
			}
			l.containers[row.OwnerID][row.Key] = row.ID
		}
	}
	for _, row := range snap.edges {
		if row.Relation == relationRunsOn {
			l.runsOn[row.From] = append(l.runsOn[row.From], row.To)
		}
	}
	return l
}

func (l *lives) upSince(row *nodeRow) time.Time {
	p, ok := l.snap.states[nodeObject(row.ID)]
	if !ok {
		return row.CreatedAt
	}
	if p.State == presenceOnline {
		return p.Since
	}
	return l.snap.now
}

func (l *lives) of(id int64) life {
	if value, ok := l.memo[id]; ok {
		return value
	}
	row := l.byID[id]
	if row == nil {
		return life{state: lifeUnknown, basis: basisNone, reason: unknownSourcePartial}
	}
	h, now := l.health, l.snap.now
	value := life{state: lifeUp, basis: basisNone}
	switch row.Kind {
	case string(discover.KindService):
		// Edge process evidence takes priority over kube once PR-4/PR-7 provide it.
		for _, kind := range [...]discover.Kind{discover.KindContainer, discover.KindWorkload} {
			var best life
			for _, to := range l.runsOn[id] {
				if target := l.byID[to]; target == nil || target.Kind != string(kind) {
					continue
				}
				end := l.of(to)
				switch {
				case best.state == "",
					end.state == lifeUp && (best.state != lifeUp || end.since.Before(best.since)),
					end.state == lifeUnknown && best.state == lifeDown:
					best = end
				}
			}
			if best.state != "" {
				value = best
				break
			}
		}
		if value.basis != basisNone {
			break
		}
		source := string(discover.SourceTraces)
		value = life{state: lifeDown, basis: basisTraces}
		spanAt, _ := row.Attrs[discover.AttrLastSpanAt].(string)
		lastSpan, _ := time.Parse(time.RFC3339, spanAt)
		if lastSpan.IsZero() {
			for _, s := range row.Sources {
				if s.Source == source {
					lastSpan = s.LastSeen
					break
				}
			}
		}
		silence := h.silence
		if silence == 0 {
			silence = defaultTraceSilence
		}
		if !lastSpan.IsZero() && now.Sub(lastSpan) <= silence {
			activeSince, _ := row.Attrs[discover.AttrActiveSince].(string)
			since, _ := time.Parse(time.RFC3339, activeSince)
			if since.IsZero() {
				since = row.CreatedAt
			}
			value.state, value.since = lifeUp, since
		} else if why := h.unavailable(source, "", ""); why != "" {
			// Silent, but the source cannot look: a failed query is no proof the service went away.
			value.state, value.reason = lifeUnknown, why
		}
	case string(discover.KindWorkload):
		scope := ""
		if clusterID := attrInt(row.Attrs, discover.AttrKubeClusterID); clusterID > 0 {
			scope = strconv.FormatInt(clusterID, 10)
		}
		value = life{state: lifeDown, basis: basisKube}
		if why := h.unavailable(string(discover.SourceKube), scope, ""); why != "" {
			value.state, value.reason = lifeUnknown, why
			break
		}
		switch row.Attrs[discover.AttrWorkloadStatus] {
		case "healthy", "degraded":
			value.state, value.since = lifeUp, l.upSince(row)
		case "down", "idle":
		default:
			value.state, value.reason = lifeUnknown, unknownSourcePartial
		}
	case string(discover.KindContainer), string(discover.KindMiddleware):
		source := string(discover.SourceEdge)
		var lastSeen time.Time
		var hasEdge bool
		for _, s := range row.Sources {
			if s.Source == source {
				lastSeen, hasEdge = s.LastSeen, true
				break
			}
		}
		container := row.Kind == string(discover.KindContainer)
		if !container {
			if !hasEdge {
				break
			}
			if key, _ := row.Attrs[discover.AttrContainerID].(string); key != "" {
				if containerID, ok := l.containers[row.OwnerID][key]; ok {
					value = l.of(containerID)
					break
				}
			}
		}
		scope := ""
		for n, hops := l.byID[row.OwnerID], 0; n != nil && hops < 8; n, hops = l.byID[n.OwnerID], hops+1 {
			if deviceID := attrInt(n.Attrs, discover.AttrDeviceID); deviceID > 0 {
				scope = strconv.FormatInt(deviceID, 10)
				break
			}
		}
		fresh := hasEdge && now.Sub(lastSeen) <= h.window(source)
		value = life{state: lifeDown, basis: basisEdge}
		if container {
			value.basis = basisContainer
			if why := h.unavailable(source, scope, ""); why != "" {
				value.state, value.reason = lifeUnknown, why
			} else if fresh && row.Attrs[discover.AttrContainerState] == "running" {
				startedAt, _ := row.Attrs[discover.AttrStartedAt].(string)
				since, _ := time.Parse(time.RFC3339, startedAt)
				if since.IsZero() {
					since = l.upSince(row)
				}
				value.state, value.since = lifeUp, since
			}
		} else if fresh {
			value.state, value.since = lifeUp, l.upSince(row)
		} else if why := h.unavailable(source, scope, ""); why != "" {
			value.state, value.reason = lifeUnknown, why
		}
	case string(discover.KindProcess):
		// Seen only through its connections, which a snapshot may miss: it is up while its machine is.
		if row.OwnerID != 0 {
			value = l.of(row.OwnerID)
		}
	case string(discover.KindHost):
		value = life{state: lifeDown, basis: basisEdge}
		for _, s := range row.Sources {
			if s.Source != string(discover.SourceDevices) && now.Sub(s.LastSeen) <= h.window(s.Source) {
				value.state, value.since = lifeUp, l.upSince(row)
				break
			}
		}
		if value.state == lifeDown {
			if deviceID := attrInt(row.Attrs, discover.AttrDeviceID); deviceID > 0 && h.devices != nil && h.devices[deviceID].Status != "online" {
				value.state, value.reason = lifeUnknown, unknownEdgeOffline
			}
		}
	}
	l.memo[id] = value
	return value
}

// trafficState judges an edge from observed traffic and its unfolded ends, including edges declared manually.
func trafficState(e *gedge, l *lives, now time.Time, idleAfter time.Duration) (state, reason, basis string, lastTraffic *time.Time) {
	var cut time.Time
	for _, object := range e.objects {
		p := l.snap.states[object]
		if (p.State == presenceDisconnected || p.State == presenceKnownOffline) &&
			!p.Since.IsZero() && (cut.IsZero() || p.Since.Before(cut)) {
			cut = p.Since
		}
	}

	var latest *edgeRow
	for _, s := range e.Sources {
		row := s.row
		if row == nil || row.LastTraffic == nil || row.Source == string(discover.SourceManual) {
			continue
		}
		at := row.LastTraffic
		if !cut.IsZero() && at.After(cut) {
			from, to := l.of(row.From), l.of(row.To)
			// Window overlap can report traffic during an outage. Only traffic since both
			// ends came back is evidence of recovery.
			if from.state != lifeUp || to.state != lifeUp || at.Before(from.since) || at.Before(to.since) {
				at = &cut
			}
		}
		if lastTraffic == nil || at.After(*lastTraffic) ||
			at.Equal(*lastTraffic) && row.LastTraffic.After(*latest.LastTraffic) {
			latest, lastTraffic = row, at
		}
	}
	if latest == nil {
		return presenceUnknown, unknownSourcePartial, "", nil
	}
	from, to := l.of(latest.From), l.of(latest.To)
	for _, end := range [...]life{from, to} {
		if end.state == lifeDown {
			return presenceDisconnected, "endpoint_down", end.basis, lastTraffic
		}
	}
	for _, end := range [...]life{from, to} {
		if end.state == lifeUnknown {
			return presenceUnknown, end.reason, "", lastTraffic
		}
	}
	if idleAfter == 0 {
		idleAfter = defaultEdgeIdleAfter
	}
	if now.Sub(*lastTraffic) > idleAfter {
		return presenceDormant, "", "", lastTraffic
	}
	if lastTraffic.Before(from.since) || lastTraffic.Before(to.since) {
		return presencePending, "", "", lastTraffic
	}
	return presenceOnline, "", "", lastTraffic
}

// excluded skips monitoring, disconnected traffic and dormant traffic without a declared dependency.
func (e *gedge) excluded() bool {
	// present sets LastTraffic only for edges that used the traffic state machine.
	// A declared dependency still matters while its traffic is dormant.
	return e.Relation == relationMonitors ||
		(e.LastTraffic != nil && (e.presence.State == presenceDisconnected || (e.presence.State == presenceDormant && !e.Manual)))
}
