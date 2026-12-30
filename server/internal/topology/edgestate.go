package topology

import (
	"context"
	"slices"
	"strconv"
	"sync"
	"time"

	"picus/internal/telemetry"
	"picus/internal/topology/discover"
)

// trafficRelations can carry traffic. Rows with last_traffic_at follow their endpoints and
// when traffic last passed.
var trafficRelations = []string{relationCalls, relationDependsOn, relationTalksTo, relationMonitors}

func trafficRelation(relation string) bool {
	return slices.Contains(trafficRelations, relation)
}

const (
	presencePending = "pending" // an end came back after the last traffic; observation only until seen again
	presenceDormant = "dormant" // both ends up, no traffic for edge_idle_after; left out of impact
)

const (
	defaultTraceSilence  = 30 * time.Minute
	defaultEdgeIdleAfter = 7 * 24 * time.Hour
)

// life is whether a node is up, as the endpoint of a traffic relation sees it.
type life struct {
	state  string    // lifeUp, lifeDown, lifeUnknown
	since  time.Time // when it last changed state; zero when unknown or there is no signal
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
	runsOn     map[int64][]edgeRow
	kubeHosts  map[int64][]string         // a merged machine can belong to more than one cluster
	containers map[int64]map[string]int64 // host id -> container key -> node id
	memo       map[int64]life
}

func newLives(snap snapshot, h *sourceHealth) *lives {
	l := &lives{
		snap: snap, health: h, byID: make(map[int64]*nodeRow, len(snap.nodes)),
		runsOn: map[int64][]edgeRow{}, kubeHosts: map[int64][]string{}, containers: map[int64]map[string]int64{}, memo: map[int64]life{},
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
			l.runsOn[row.From] = append(l.runsOn[row.From], row)
		}
		if row.Relation == relationBelongsTo && row.Source == string(discover.SourceKube) {
			host, cluster := l.byID[row.From], l.byID[row.To]
			if host != nil && host.Kind == string(discover.KindHost) && cluster != nil {
				if id := attrInt(cluster.Attrs, discover.AttrKubeClusterID); id > 0 {
					l.kubeHosts[host.ID] = append(l.kubeHosts[host.ID], strconv.FormatInt(id, 10))
				}
			}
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

// serviceLivenessCache is for standalone service monitoring requests. Graph requests pass their
// own snapshot so their status verdict and presence use the same observation.
type serviceLivenessCache struct {
	mu    sync.Mutex
	until time.Time
	down  map[string]telemetry.Liveness
}

type graphLivenessKey struct{}

// ServiceLiveness reports confirmed outages for the requested service identities.
func (m *Module) ServiceLiveness(ctx context.Context, keys []telemetry.ServiceID) map[telemetry.ServiceID]telemetry.Liveness {
	down, present := ctx.Value(graphLivenessKey{}).(map[string]telemetry.Liveness)
	if !present {
		cache := &m.serviceLiveness
		cache.mu.Lock()
		defer cache.mu.Unlock()
		if !time.Now().Before(cache.until) {
			snap, err := m.store.load(ctx)
			if err != nil {
				return nil
			}
			devs, err := m.deviceStatuses(ctx)
			if err != nil {
				return nil
			}
			cache.down = newLives(snap, m.health(snap, devs)).serviceLiveness()
			cache.until = time.Now().Add(20 * time.Second)
		}
		down = cache.down
	}
	out := make(map[telemetry.ServiceID]telemetry.Liveness)
	for _, id := range keys {
		if end, ok := down[discover.ServiceKey(id.Namespace, id.Environment, id.Name)]; ok {
			out[id] = end
		}
	}
	return out
}

func (l *lives) serviceLiveness() map[string]telemetry.Liveness {
	out := make(map[string]telemetry.Liveness)
	for _, row := range l.snap.nodes {
		if row.Kind != string(discover.KindService) {
			continue
		}
		end := l.of(row.ID)
		if end.state != lifeDown || !end.observedPlacement() {
			continue
		}
		p := l.snap.states[nodeObject(row.ID)]
		if p.Reason == "service_offline" && (p.State == presenceDisconnected || p.State == presenceKnownOffline) &&
			!p.Since.IsZero() && (end.since.IsZero() || p.Since.Before(end.since)) {
			end.since = p.Since
		}
		out[row.Key] = telemetry.Liveness{DownSince: end.since}
	}
	return out
}

func (end life) observedPlacement() bool {
	return end.basis == basisContainer || end.basis == basisKube || end.basis == basisEdge
}

// servicePlacement combines all known instance locations. An unverified location prevents a
// confirmed outage, and a single observed running instance is sufficient to keep the service up.
func (l *lives) servicePlacement(service *nodeRow) life {
	var best life
	record := func(end life) {
		switch {
		case best.state == "",
			end.state == lifeUp && (best.state != lifeUp || end.since.Before(best.since)),
			end.state == lifeUnknown && best.state == lifeDown,
			end.state == lifeDown && best.state == lifeDown && (end.since.IsZero() || (!best.since.IsZero() && end.since.After(best.since))):
			best = end
		}
	}
	containerHosts := map[int64]bool{}
	workloadHosts := map[int64]bool{}
	explicitHosts := map[int64]bool{}
	var otherHosts []*nodeRow
	for _, edge := range l.runsOn[service.ID] {
		target := l.byID[edge.To]
		if target == nil {
			continue
		}
		switch target.Kind {
		case string(discover.KindContainer):
			containerHosts[target.OwnerID] = true
			record(l.of(target.ID))
		case string(discover.KindWorkload):
			for _, placement := range l.runsOn[target.ID] {
				if placement.Source == string(discover.SourceKube) {
					workloadHosts[placement.To] = true
				}
			}
			record(l.of(target.ID))
		case string(discover.KindHost):
			if edge.Source == string(discover.SourceEdge) &&
				(edge.Detail["via"] == "otel" || edge.Detail[discover.AttrServiceListeners] != nil || edge.Detail[discover.AttrServiceProcesses] != nil) {
				explicitHosts[target.ID] = true
				record(l.hostProcessLife(service, target, edge))
			}
			otherHosts = append(otherHosts, target)
		}
	}
	for _, edge := range l.runsOn[service.ID] {
		if edge.Source != string(discover.SourceEdge) || edge.Detail["via"] != "container" || containerHosts[edge.To] {
			continue
		}
		host := l.byID[edge.To]
		if host == nil || host.Kind != string(discover.KindHost) {
			continue
		}
		explicitHosts[host.ID] = true
		observed := l.freshOnlineEdge(host)
		end := life{state: lifeUnknown, basis: basisContainer, reason: unknownSourcePartial}
		if observed.After(edge.LastSeen) && completeContainers(host.Attrs) {
			end = life{state: lifeDown, basis: basisContainer}
		}
		record(end)
	}
	// An additional managed host known only from traces cannot confirm the absence of a process.
	if best.state == lifeDown {
		for _, host := range otherHosts {
			if attrInt(host.Attrs, discover.AttrDeviceID) > 0 && !explicitHosts[host.ID] && !containerHosts[host.ID] && !workloadHosts[host.ID] {
				return life{state: lifeUnknown, basis: basisEdge, reason: unknownSourcePartial}
			}
		}
	}
	return best
}

func (l *lives) freshOnlineEdge(host *nodeRow) time.Time {
	source := string(discover.SourceEdge)
	deviceID := attrInt(host.Attrs, discover.AttrDeviceID)
	if deviceID == 0 || l.health.devices[deviceID].Status != "online" ||
		l.health.unavailable(source, strconv.FormatInt(deviceID, 10), "") != "" {
		return time.Time{}
	}
	for _, s := range host.Sources {
		if s.Source == source && !s.Weak && !s.LastSeen.IsZero() && l.snap.now.Sub(s.LastSeen) <= l.health.window(source) {
			return s.LastSeen
		}
	}
	return time.Time{}
}

func placementStrings(value any) []string {
	items, _ := value.([]any)
	out := make([]string, 0, len(items))
	for _, item := range items {
		if s, ok := item.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

func (l *lives) hostProcessLife(service, host *nodeRow, edge edgeRow) life {
	unknown := life{state: lifeUnknown, basis: basisEdge, reason: unknownSourcePartial}
	observed := l.freshOnlineEdge(host)
	if observed.IsZero() || host.Attrs[discover.AttrListenersMissing] != false {
		return unknown
	}
	listeners, ok := host.Attrs["listeners"].([]any)
	if !ok {
		return unknown
	}
	processes := placementStrings(edge.Detail[discover.AttrServiceProcesses])
	if process, _ := edge.Detail["process"].(string); process != "" && !slices.Contains(processes, process) {
		processes = append(processes, process)
	}
	ports := placementStrings(edge.Detail[discover.AttrServiceListeners])
	if len(processes) == 0 && len(ports) == 0 {
		return unknown
	}
	var ownerUnknown bool
	for _, raw := range listeners {
		listener, _ := raw.(map[string]any)
		if container, _ := listener["container"].(string); container != "" {
			continue
		}
		identity, _ := listener[discover.AttrListenerService].(string)
		protocol, _ := listener["protocol"].(string)
		process, _ := listener["process"].(string)
		socket := protocol + "/" + strconv.Itoa(int(attrInt(listener, "port")))
		if identity == service.Key || identity == "" && (slices.Contains(processes, process) || slices.Contains(ports, socket)) {
			return life{state: lifeUp, basis: basisEdge, since: l.upSince(host)}
		}
		// With legacy process-only evidence, an unreadable listener owner leaves the instance unknown.
		ownerUnknown = ownerUnknown || identity == "" && process == "" && len(ports) == 0
	}
	if ownerUnknown || observed.Before(edge.LastSeen) || !completeListeners(host.Attrs) {
		return unknown
	}
	return life{state: lifeDown, basis: basisEdge}
}

func (l *lives) downSince(row *nodeRow, source string) time.Time {
	p := l.snap.states[nodeObject(row.ID)]
	if (p.State == presenceDisconnected || p.State == presenceKnownOffline) && !p.Since.IsZero() {
		return p.Since
	}
	for _, s := range row.Sources {
		if s.Source == source && !s.LastSeen.IsZero() {
			if expires := s.LastSeen.Add(l.health.window(source)); !expires.After(l.snap.now) {
				return expires
			}
			return s.LastSeen
		}
	}
	return time.Time{}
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
		if placement := l.servicePlacement(row); placement.state != "" {
			value = placement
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
		value = life{state: lifeDown, basis: basisKube}
		if why := l.kubeUnavailable(row, nil); why != "" {
			value.state, value.reason = lifeUnknown, why
			break
		}
		var expired bool
		for _, sighting := range row.Sources {
			if sighting.Source == string(discover.SourceKube) && now.Sub(sighting.LastSeen) > h.window(sighting.Source) {
				expired = true
				break
			}
		}
		if expired {
			value.since = l.downSince(row, string(discover.SourceKube))
			break
		}
		switch row.Attrs[discover.AttrWorkloadStatus] {
		case "healthy", "degraded":
			value.state, value.since = lifeUp, l.upSince(row)
		case "down":
			value.since = l.downSince(row, string(discover.SourceKube))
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
		scope, partial := l.edgeRead(row)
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
			} else if state, _ := row.Attrs[discover.AttrContainerState].(string); fresh && (state == "" || state == "unknown") {
				value.state, value.reason = lifeUnknown, unknownSourcePartial
			}
		} else if fresh {
			value.state, value.since = lifeUp, l.upSince(row)
		} else if why := h.unavailable(source, scope, ""); why != "" {
			value.state, value.reason = lifeUnknown, why
		}
		if value.state == lifeDown && !fresh && partial {
			value.state, value.reason = lifeUnknown, unknownSourcePartial
		}
		if value.state == lifeDown {
			value.since = l.downSince(row, source)
		}
	case string(discover.KindProcess):
		// Seen only through its connections, which a snapshot may miss: it is up while its machine is.
		if row.OwnerID != 0 {
			value = l.of(row.OwnerID)
		}
	case string(discover.KindHost):
		value = life{state: lifeDown, basis: basisEdge}
		deviceID := attrInt(row.Attrs, discover.AttrDeviceID)
		for _, s := range row.Sources {
			if s.Source == string(discover.SourceEdge) && deviceID > 0 && h.devices != nil && h.devices[deviceID].Status != "online" {
				continue
			}
			if s.Source != string(discover.SourceDevices) && now.Sub(s.LastSeen) <= h.window(s.Source) {
				value = life{state: lifeUp, basis: basisEdge, since: l.upSince(row)}
				break
			}
			if s.Source == string(discover.SourceKube) {
				if why := l.kubeUnavailable(row, nil); why != "" {
					value = life{state: lifeUnknown, basis: basisKube, reason: why}
				}
			}
		}
		if deviceID > 0 && value.state != lifeUp {
			value = life{state: lifeUnknown, basis: basisEdge, reason: h.unobservedHost(deviceID)}
		} else if value.state == lifeDown {
			value.since = l.downSince(row, string(discover.SourceEdge))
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

// excluded skips possible backends, monitoring and inactive traffic without a declared dependency.
func (e *gedge) excluded() bool {
	// present sets LastTraffic only for edges that used the traffic state machine.
	// A declared dependency still matters while its traffic is dormant.
	return e.candidate || e.Relation == relationMonitors ||
		(e.LastTraffic != nil && (e.presence.State == presenceDisconnected || (e.presence.State == presenceDormant && !e.Manual)))
}
