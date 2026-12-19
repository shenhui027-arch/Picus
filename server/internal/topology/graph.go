package topology

import (
	"net"
	"sort"
	"strconv"
	"strings"
	"time"

	"picus/internal/devices"
	"picus/internal/telemetry"
	"picus/internal/topology/discover"
)

// Everything in this file is pure: it works on a snapshot already read from the database and on
// the status data already fetched, so it is tested without either. A middleware peer seen in traces
// is joined to the instance an Edge found when they match uniquely (see tracejoin.go).

// Node statuses the console colors.
const (
	statusOK      = "ok"
	statusWarn    = "warn"
	statusBad     = "bad"
	statusOffline = "offline"
	statusIdle    = "idle"
	statusUnknown = "unknown"
)

// Failure ratios of the calls into a middleware or external dependency.
const (
	failedBad  = 0.05
	failedWarn = 0.01
)

const relationCalls, relationDependsOn, relationRunsOn, relationBelongsTo, relationConnects = string(discover.Calls),
	string(discover.DependsOn), string(discover.RunsOn), string(discover.BelongsTo), string(discover.Connects)
const relationTalksTo, relationMonitors = string(discover.TalksTo), string(discover.Monitors)

const reasonTrafficUnknown = "traffic_unknown"

type gnode struct {
	row        *nodeRow
	stale      bool
	discovered bool
	sources    []string
	lastSeen   *time.Time
	status     string
	reason     *reason
	// hints are further reasons worth telling that do not decide the status.
	hints []*reason
	// kubeFresh: a cluster has reported the node recently.
	kubeFresh bool
	presence  presenceView
}

func (n *gnode) kind() string { return n.row.Kind }

type edgeSource struct {
	Source   string     `json:"source"`
	Via      string     `json:"via"`
	Reporter string     `json:"reporter"`
	LastSeen *time.Time `json:"last_seen_at"` // null for a manual edge
	Stale    bool       `json:"stale"`
	row      *edgeRow
}

// gedge is an edge as shown: the stored rows of every source that saw it, interfaces folded.
type gedge struct {
	ID          string
	IDs         []int64
	ManualIDs   []int64
	From        int64
	To          int64
	Relation    string
	Stale       bool
	Manual      bool
	LastSeen    *time.Time
	LastTraffic *time.Time
	FromPort    string
	ToPort      string
	Sources     []edgeSource
	candidate   bool
	presence    presenceView
	objects     []string // the relations (edgeObject) it shows: one, or several where interfaces or containers folded
}

func (e *gedge) other(id int64) int64 {
	if e.From == id {
		return e.To
	}
	return e.From
}

type graph struct {
	now           time.Time
	nodes         map[int64]*gnode
	order         []int64 // node ids ascending
	middlewareIDs []int64 // middleware ids after joins
	edges         []*gedge
	adj           map[int64][]*gedge // every edge touching a node, either end
	// folded maps a folded interface or container to the node it was folded into.
	folded       map[int64]int64
	joins        map[int64]traceJoin
	addressJoins map[int64]traceJoin  // address joins before their targets are folded into services
	joinedRows   map[int64][]*nodeRow // by instance, with each list sorted by id
	aliases      []aliasRow
	containers   map[int64]*gnode
	placements   map[int64]int64 // container or host -> uniquely placed service
}

// build assembles the graph. Unless containers is set, a container folds into its host and its
// call and TCP edges follow a uniquely placed service, if any. With fold, interfaces disappear into
// their owners: an edge ending at an interface ends at the owner and carries the port name, and the interface's
// belongs_to edge goes away. A trace-only middleware peer goes into the Edge-found instance it
// matches uniquely, and a container entry process can go into its service (see tracejoin.go).
func build(snap snapshot, staleAfter func(source string) time.Duration, fold, containers bool) *graph {
	joins, placed := containerJoins(snap, staleAfter)
	addressJoins := map[int64]traceJoin{}
	for id, join := range traceJoins(snap, staleAfter) {
		if join.address {
			addressJoins[id] = join
		}
		if service, ok := joins[join.into]; ok {
			join.into, join.service = service.into, true
		}
		joins[id] = join
	}
	g := &graph{now: snap.now, nodes: map[int64]*gnode{}, adj: map[int64][]*gedge{}, folded: map[int64]int64{},
		joins: joins, addressJoins: addressJoins, joinedRows: map[int64][]*nodeRow{},
		aliases: snap.aliases, containers: map[int64]*gnode{}, placements: placed}
	isStale := func(source string, at time.Time) bool {
		return source != string(discover.SourceManual) && at.Before(snap.now.Add(-staleAfter(source)))
	}
	for i := range snap.nodes {
		row := &snap.nodes[i]
		if join, ok := joins[row.ID]; ok {
			if !join.service {
				g.joinedRows[join.into] = append(g.joinedRows[join.into], row)
			}
			continue
		}
		n := &gnode{row: row, sources: []string{}, stale: !row.Manual}
		n.discovered = isMachine(discover.Kind(row.Kind)) && row.Attrs[discover.AttrDiscovered] == true
		if row.Manual {
			n.sources = append(n.sources, string(discover.SourceManual))
		}
		for _, s := range row.Sources {
			n.sources = append(n.sources, s.Source)
			if n.lastSeen == nil || s.LastSeen.After(*n.lastSeen) {
				at := s.LastSeen
				n.lastSeen = &at
			}
			if !isStale(s.Source, s.LastSeen) {
				n.stale = false
				n.kubeFresh = n.kubeFresh || s.Source == string(discover.SourceKube)
			}
		}
		g.nodes[row.ID] = n
		switch n.kind() {
		case string(discover.KindContainer):
			g.containers[row.ID] = n
		case string(discover.KindMiddleware):
			g.middlewareIDs = append(g.middlewareIDs, row.ID)
		}
		g.order = append(g.order, row.ID)
	}
	sort.Slice(g.order, func(i, j int) bool { return g.order[i] < g.order[j] })

	for _, rows := range g.joinedRows {
		sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	}

	foldedServices := map[int64]int64{}
	if fold || !containers {
		// An interface folds into its owner (a device or a host), a container into its host; neither is nested.
		for _, id := range g.order {
			n := g.nodes[id]
			gone := (fold && n.kind() == string(discover.KindInterface)) || (!containers && n.kind() == string(discover.KindContainer))
			if gone && n.row.OwnerID != 0 {
				g.folded[id] = n.row.OwnerID
				if n.kind() == string(discover.KindContainer) && placed[id] != 0 {
					foldedServices[id] = placed[id]
				}
			}
		}
		for id := range g.folded {
			delete(g.nodes, id)
		}
		kept := g.order[:0]
		for _, id := range g.order {
			if _, gone := g.folded[id]; !gone {
				kept = append(kept, id)
			}
		}
		g.order = kept
	}
	target := func(id int64, relation string) int64 {
		if join, ok := joins[id]; ok {
			id = join.into
		}
		if service := foldedServices[id]; service != 0 &&
			(relation == relationCalls || relation == relationDependsOn || relation == relationTalksTo) {
			return service
		}
		if t, ok := g.folded[id]; ok {
			return t
		}
		return id
	}

	type groupKey struct {
		a, b     int64
		relation string
	}
	type group struct {
		edge               *gedge
		fromPorts, toPorts map[string]bool
	}
	groups := map[groupKey]*group{}
	var ordered []*group
	portName := func(endpoint int64, detail map[string]any, key string) string {
		if _, ok := g.folded[endpoint]; ok {
			return snapName(snap, endpoint)
		}
		s, _ := detail[key].(string)
		return s
	}
	for i := range snap.edges {
		row := &snap.edges[i]
		from, to := target(row.From, row.Relation), target(row.To, row.Relation)
		if from == to {
			continue
		}
		fromPort, toPort := portName(row.From, row.Detail, "from_port"), portName(row.To, row.Detail, "to_port")
		key := groupKey{from, to, row.Relation}
		if row.Relation == relationConnects && from > to {
			key = groupKey{to, from, row.Relation}
		}
		grp := groups[key]
		candidate := row.Detail[discover.EdgeCandidate] == true
		if grp == nil {
			grp = &group{}
			groups[key] = grp
			ordered = append(ordered, grp)
		}
		if grp.edge == nil || (grp.edge.candidate && !candidate) {
			*grp = group{edge: &gedge{ID: "e" + strconv.FormatInt(row.ID, 10), From: from, To: to, Relation: row.Relation,
				Stale: true, candidate: candidate}, fromPorts: map[string]bool{}, toPorts: map[string]bool{}}
		} else if candidate && !grp.edge.candidate {
			continue
		}
		e := grp.edge
		if e.From != from { // a connects reported the other way round
			fromPort, toPort = toPort, fromPort
		}
		if fromPort != "" {
			grp.fromPorts[fromPort] = true
		}
		if toPort != "" {
			grp.toPorts[toPort] = true
		}
		e.IDs = append(e.IDs, row.ID)
		source := edgeSource{Source: row.Source, row: row}
		source.Via, _ = row.Detail["via"].(string)
		if joins[row.From].proxy || joins[row.To].proxy {
			source.Via = "proxy"
		}
		source.Reporter, _ = row.Detail["reporter"].(string)
		if row.Source == string(discover.SourceManual) {
			e.Manual = true
			e.ManualIDs = append(e.ManualIDs, row.ID)
		} else {
			at := row.LastSeen
			source.LastSeen = &at
			source.Stale = isStale(row.Source, row.LastSeen)
			if e.LastSeen == nil || at.After(*e.LastSeen) {
				e.LastSeen = &at
			}
		}
		if !source.Stale {
			e.Stale = false
		}
		e.Sources = append(e.Sources, source)
	}
	for _, grp := range ordered {
		e := grp.edge
		e.FromPort, e.ToPort = joinPorts(grp.fromPorts), joinPorts(grp.toPorts)
		sort.SliceStable(e.Sources, func(i, j int) bool { return e.Sources[i].Source < e.Sources[j].Source })
		g.edges = append(g.edges, e)
		g.adj[e.From] = append(g.adj[e.From], e)
		g.adj[e.To] = append(g.adj[e.To], e)
	}
	return g
}

func snapName(snap snapshot, id int64) string {
	i := sort.Search(len(snap.nodes), func(i int) bool { return snap.nodes[i].ID >= id })
	if i < len(snap.nodes) && snap.nodes[i].ID == id {
		return snap.nodes[i].Name
	}
	return ""
}

func joinPorts(ports map[string]bool) string {
	list := make([]string, 0, len(ports))
	for p := range ports {
		list = append(list, p)
	}
	sort.Strings(list)
	return strings.Join(list, ", ")
}

// reason says why a node has its status, as a stable code and its parameters; the console words it.
type reason struct {
	Code   string         `json:"code"`
	Params map[string]any `json:"params"`
}

func because(code string, params map[string]any) *reason {
	if params == nil {
		params = map[string]any{}
	}
	return &reason{Code: code, Params: params}
}

// statusData is what node statuses are judged from. A nil map or slice means the source could not
// be read: the affected nodes are unknown, never ok.
type statusData struct {
	devices  map[int64]devices.Device
	services []telemetry.ServiceState
	tracesOK bool
}

// judge sets every node's status and reason.
func (g *graph) judge(data statusData) {
	type serviceKey struct{ name, namespace, environment string }
	exact := map[serviceKey]telemetry.ServiceState{}
	for _, s := range data.services {
		exact[serviceKey{s.Name, s.Namespace, s.Environment}] = s
	}
	for _, id := range g.order {
		n := g.nodes[id]
		n.status, n.reason, n.hints = statusUnknown, nil, nil
		attrs := n.row.Attrs
		switch {
		case n.discovered:
			n.reason = because("unmanaged", nil)
		case n.kind() == string(discover.KindService):
			if !data.tracesOK {
				n.reason = because("source_unavailable", map[string]any{"source": "prometheus"})
				break
			}
			namespace, _ := attrs[discover.AttrNamespace].(string)
			environment, _ := attrs[discover.AttrEnvironment].(string)
			s, ok := exact[serviceKey{n.row.Name, namespace, environment}]
			if !ok {
				n.reason = because("not_traced", nil)
				break
			}
			n.status, n.reason = serviceStatus(s)
		case n.kind() == string(discover.KindMiddleware) || n.kind() == string(discover.KindExternal):
			n.status, n.reason = g.callStatus(id)
		case n.kind() == string(discover.KindHost) && attrs[discover.AttrDeviceID] != nil:
			n.status, n.reason = deviceStatus(data.devices, attrInt(attrs, discover.AttrDeviceID))
			n.kubeHint()
		case n.kind() == string(discover.KindHost) || n.kind() == string(discover.KindNetworkDevice):
			n.status, n.reason = snmpStatus(attrs)
			_, polled := attrs["snmp"]
			ready, known := attrs[discover.AttrKubeReady].(bool)
			switch {
			case polled || n.kind() != string(discover.KindHost):
				n.kubeHint()
			case known && ready:
				n.status = statusOK
			case known:
				// NotReady means the kubelet stopped reporting, not that the machine is down.
				n.status, n.reason = statusWarn, because("node_not_ready", nil)
			}
		case n.kind() == string(discover.KindWorkload):
			n.status, n.reason = workloadStatus(attrs)
		case n.kind() == string(discover.KindContainer):
			n.status, n.reason = containerStatus(attrs)
		}
	}
	// Applications and clusters last: they summarize their services and workloads.
	for _, id := range g.order {
		switch n := g.nodes[id]; n.kind() {
		case string(discover.KindApplication):
			n.status, n.reason = g.membersStatus(id, discover.KindService, "members_unhealthy")
		case string(discover.KindCluster):
			n.status, n.reason = g.membersStatus(id, discover.KindWorkload, "workloads_unhealthy")
		}
	}
}

// kubeHint adds node_not_ready to a machine whose status another source decides (its Edge, an
// SNMP poll) while a cluster currently reports it NotReady.
func (n *gnode) kubeHint() {
	if ready, ok := n.row.Attrs[discover.AttrKubeReady].(bool); ok && !ready && n.kubeFresh {
		n.hints = append(n.hints, because("node_not_ready", nil))
	}
}

// workloadStatus maps package kube's verdict. A state that is neither healthy nor failing (scaled
// to zero, a finished or suspended job, a scheduled cron job) is told, not judged.
func workloadStatus(attrs map[string]any) (string, *reason) {
	state, _ := attrs[discover.AttrWorkloadStatus].(string)
	replicas := map[string]any{"ready": attrInt(attrs, "ready"), "desired": attrInt(attrs, "desired")}
	switch state {
	case "healthy":
		return statusOK, nil
	case "degraded":
		return statusWarn, because("replicas_ready", replicas)
	case "down":
		return statusBad, because("replicas_ready", replicas)
	case "failed":
		return statusBad, because("job_failed", nil)
	case "idle", "complete", "suspended", "scheduled", "running", "pending":
		return statusUnknown, because("workload_"+state, nil)
	}
	return statusUnknown, nil
}

// containerStatus maps the runtime's state: running is ok, a container stuck restarting or dead
// is a warning, and a stopped, created or paused one is told, not judged.
func containerStatus(attrs map[string]any) (string, *reason) {
	state, _ := attrs[discover.AttrContainerState].(string)
	switch state {
	case "running":
		return statusOK, nil
	case "restarting", "dead":
		return statusWarn, because("container_state", map[string]any{"state": state})
	case "":
		state = "unknown"
	}
	return statusUnknown, because("container_state", map[string]any{"state": state})
}

// serviceStatus maps telemetry's verdict and explains it from the figures behind it, in the order
// telemetry judges them.
func serviceStatus(s telemetry.ServiceState) (string, *reason) {
	switch s.Status {
	case "ok":
		return statusOK, nil
	case "idle":
		if telemetry.IsTrafficUnknown(s.ReasonCode) {
			return statusIdle, because(reasonTrafficUnknown, nil)
		}
		return statusIdle, because("no_traffic", nil)
	case "unknown":
		return statusUnknown, because("metrics_stale", nil)
	case "untraced":
		return statusUnknown, because("not_traced", nil)
	}
	status := statusWarn
	if s.Status == "down" {
		status = statusBad
		if s.ReasonCode == "service_offline" {
			return status, because(s.ReasonCode, s.ReasonParams)
		}
	}
	switch {
	case s.ErrorRate != nil && *s.ErrorRate >= telemetry.ErrorRateDegraded:
		return status, because("error_rate", map[string]any{"value": *s.ErrorRate})
	case s.P99Seconds != nil && *s.P99Seconds >= telemetry.P99DegradedSeconds:
		return status, because("latency_p99", map[string]any{"seconds": *s.P99Seconds})
	case len(s.DownDependencies) > 0:
		return status, because("downstream_down", map[string]any{"names": s.DownDependencies})
	}
	return status, nil
}

// callRates sums the call and failure rates the service graph reported on fresh edges into id.
func (g *graph) callRates(id int64) (total, failed float64, seen bool) {
	for _, e := range g.adj[id] {
		if e.To != id || (e.Relation != relationDependsOn && e.Relation != relationCalls) {
			continue
		}
		for _, s := range e.Sources {
			if s.Stale || s.Source != string(discover.SourceTraces) {
				continue
			}
			rate, ok := s.row.Detail["rate"].(float64)
			if !ok {
				continue
			}
			failure, _ := s.row.Detail["failed_rate"].(float64)
			total, failed, seen = total+rate, failed+failure, true
		}
	}
	return total, failed, seen
}

func (g *graph) callStatus(id int64) (string, *reason) {
	total, failed, seen := g.callRates(id)
	if !seen || total <= 0 {
		return statusUnknown, because("no_calls", nil)
	}
	ratio := failed / total
	switch {
	case ratio >= failedBad:
		return statusBad, because("call_failures", map[string]any{"value": ratio})
	case ratio >= failedWarn:
		return statusWarn, because("call_failures", map[string]any{"value": ratio})
	}
	return statusOK, nil
}

// membersStatus summarizes the members of kind that belong to node id: an application's services,
// a cluster's workloads.
func (g *graph) membersStatus(id int64, kind discover.Kind, code string) (string, *reason) {
	members, known, unhealthy, bad := 0, 0, 0, 0
	for _, e := range g.adj[id] {
		if e.To != id || e.Relation != relationBelongsTo || g.nodes[e.From].kind() != string(kind) {
			continue
		}
		members++
		switch g.nodes[e.From].status {
		case statusBad:
			bad++
			unhealthy++
			known++
		case statusWarn:
			unhealthy++
			known++
		case statusOK, statusIdle:
			known++
		}
	}
	params := map[string]any{"count": unhealthy, "total": members}
	switch {
	case known == 0:
		return statusUnknown, nil
	case bad == members:
		return statusBad, because(code, params)
	case unhealthy > 0:
		return statusWarn, because(code, params)
	}
	return statusOK, nil
}

func deviceStatus(list map[int64]devices.Device, id int64) (string, *reason) {
	if list == nil {
		return statusUnknown, because("source_unavailable", map[string]any{"source": "devices"})
	}
	d, ok := list[id]
	if !ok {
		return statusUnknown, nil // removed from the device list; the node goes stale
	}
	switch d.Health {
	case "ok":
		return statusOK, nil
	case "warn":
		return statusWarn, because("high_usage", map[string]any{"metrics": highUsage(d)})
	}
	return statusOffline, because("offline", nil)
}

// highUsage lists the figures at or over the threshold.
func highUsage(d devices.Device) []map[string]any {
	out := []map[string]any{}
	for _, f := range []struct {
		name  string
		value *float64
	}{{"cpu", d.Metrics.CPUPercent}, {"memory", d.Metrics.MemoryPercent}, {"disk", d.Metrics.DiskPercent}} {
		if f.value != nil && *f.value >= devices.WarnPercent {
			out = append(out, map[string]any{"name": f.name, "percent": *f.value})
		}
	}
	return out
}

func snmpStatus(attrs map[string]any) (string, *reason) {
	polls, _ := attrs["snmp"].(map[string]any)
	if len(polls) == 0 {
		return statusUnknown, nil
	}
	walkFailed := false
	for _, raw := range polls {
		poll, _ := raw.(map[string]any)
		if ok, _ := poll["ok"].(bool); ok {
			return statusOK, nil
		}
		code, _ := poll["reason_code"].(string)
		if code == "snmp_no_probe_answer" {
			continue
		}
		walkFailed = true
	}
	if walkFailed {
		return statusOffline, because("snmp_walk_failed", map[string]any{"detail": "未能读取设备的 SNMP 数据"})
	}
	return statusOffline, because("snmp_no_probe_answer", nil)
}

// attrInt reads a whole number from attrs, which come back from JSONB as float64.
func attrInt(attrs map[string]any, key string) int64 {
	v, _ := attrs[key].(float64)
	return int64(v)
}

var (
	kinds  = map[string]bool{}
	layers = map[string]string{
		"application": "application", "service": "service", "workload": "workload",
		"middleware": "middleware", "external": "middleware", "cluster": "middleware",
		"host": "device", "container": "device", "process": "service", "network_device": "network", "interface": "network",
	}
)

func init() {
	for _, k := range discover.Kinds {
		kinds[string(k)] = true
	}
}

// keepSet is a set of node ids a view keeps; nil keeps everything.
type keepSet map[int64]bool

func intersect(a, b keepSet) keepSet {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	out := keepSet{}
	for id := range a {
		if b[id] {
			out[id] = true
		}
	}
	return out
}

func (g *graph) byKinds(kinds map[string]bool) keepSet {
	out := keepSet{}
	for id, n := range g.nodes {
		if kinds[n.kind()] {
			out[id] = true
		}
	}
	return out
}

func (g *graph) managedOnly() keepSet {
	out := keepSet{}
	for id, n := range g.nodes {
		if !n.discovered {
			out[id] = true
		}
	}
	return out
}

// application keeps an application, its services and what they reach downstream through calls,
// dependencies and the machines they run on; a machine's network neighbours are included but not
// followed further, or one switch would pull in the whole network.
func (g *graph) application(appID int64) keepSet {
	out := keepSet{appID: true}
	var queue []int64
	for _, e := range g.adj[appID] {
		if e.To == appID && e.Relation == relationBelongsTo && !out[e.From] {
			out[e.From] = true
			queue = append(queue, e.From)
		}
	}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		for _, e := range g.adj[id] {
			switch {
			case e.Relation == relationConnects:
				out[e.other(id)] = true
			case e.From == id && (e.Relation == relationCalls || e.Relation == relationDependsOn || e.Relation == relationTalksTo || e.Relation == relationRunsOn):
				if !out[e.To] {
					out[e.To] = true
					queue = append(queue, e.To)
				}
			}
		}
	}
	return out
}

// around keeps the nodes within depth hops of id, in either direction.
func (g *graph) around(id int64, depth int) keepSet {
	out := keepSet{id: true}
	frontier := []int64{id}
	for hop := 0; hop < depth && len(frontier) > 0; hop++ {
		var next []int64
		for _, x := range frontier {
			for _, e := range g.adj[x] {
				if e.Relation == relationMonitors {
					continue
				}
				if y := e.other(x); !out[y] {
					out[y] = true
					next = append(next, y)
				}
			}
		}
		frontier = next
	}
	return out
}

// downstream keeps what the nodes depend on within depth hops: outgoing edges, and network links either way.
func (g *graph) downstream(start []int64, depth int) keepSet {
	out := keepSet{}
	for _, id := range start {
		out[id] = true
	}
	frontier := start
	for hop := 0; hop < depth && len(frontier) > 0; hop++ {
		var next []int64
		for _, x := range frontier {
			for _, e := range g.adj[x] {
				if e.candidate || e.Relation == relationMonitors || (e.From != x && e.Relation != relationConnects) {
					continue
				}
				if y := e.other(x); !out[y] {
					out[y] = true
					next = append(next, y)
				}
			}
		}
		frontier = next
	}
	return out
}

// impacted is one node that would be affected, and how.
type impacted struct {
	id          int64
	hops        int
	via         string
	path        []int64
	edges       []*gedge
	stale       bool
	redundant   bool
	unavailable bool
}

// impact walks who is affected when node start is unavailable.
func (g *graph) impact(start int64) []impacted {
	return g.walkImpact(start, nil, -1)
}

// impactEdge is deliberately stricter than excluded: connection evidence remains
// available to discovery and historical queries without implying a dependency.
func (g *graph) impactEdge(e *gedge) bool {
	return g.impactEdgeFrom(e, 0)
}

// At the fault under investigation the endpoint itself may already be down.
// Its links still need current evidence, as do all other nodes on the path.
func (g *graph) impactEdgeFrom(e *gedge, start int64) bool {
	if e.excluded() || e.Relation == relationTalksTo || e.Stale {
		return false
	}
	// A manually declared dependency still applies while its traffic is idle.
	if state := e.presence.State; state != "" && state != presenceOnline && !(e.Manual && state == presenceDormant) {
		return false
	}
	for _, id := range [...]int64{e.From, e.To} {
		n := g.nodes[id]
		if n == nil || (id != start && !n.currentForImpact()) {
			return false
		}
	}
	return true
}

func (n *gnode) currentForImpact() bool {
	if n.status == statusOffline {
		return false
	}
	if n.kind() == string(discover.KindContainer) {
		if state, _ := n.row.Attrs[discover.AttrContainerState].(string); state != "" && state != "running" {
			return false
		}
	}
	// A service can be online by placement even when its last span is old.
	// A raw snapshot without presence judgments uses the source freshness.
	return n.presence.State == presenceOnline || (n.presence.State == "" && !n.stale)
}

// walkImpact reports the shortest current path to each affected node.
// A later unavailable path can still propagate where a degraded path could not.
func (g *graph) walkImpact(start int64, relations map[string]bool, maxHops int) []impacted {
	return g.walkImpactWhere(start, relations, maxHops, nil)
}

// Incident entry searches may additionally restrict the first service and stop at hubs.
func (g *graph) walkImpactWhere(start int64, relations map[string]bool, maxHops int, allow func(hop int, n *gnode) bool) []impacted {
	type state struct {
		id          int64
		unavailable bool
		redundant   bool
	}
	visited := map[state]bool{}
	best := map[int64]*impacted{}
	frontier := []*impacted{{id: start, path: []int64{start}, unavailable: true}}
	for hop := 1; len(frontier) > 0 && (maxHops < 0 || hop <= maxHops); hop++ {
		next := map[state]*impacted{}
		for _, parent := range frontier {
			x := parent.id
			xn := g.nodes[x]
			if xn == nil || parent.redundant || (x != start && xn.kind() == string(discover.KindApplication)) {
				continue
			}
			for _, e := range g.adj[x] {
				if !g.impactEdgeFrom(e, start) || (len(relations) > 0 && !relations[e.Relation]) {
					continue
				}
				y, ok := g.affected(x, parent.unavailable, e)
				key := state{y.id, y.unavailable, y.redundant}
				if !ok || y.id == start || visited[key] || next[key] != nil || (allow != nil && !allow(hop, g.nodes[y.id])) {
					continue
				}
				next[key] = &impacted{
					id: y.id, hops: hop, via: e.Relation,
					path:        append(append([]int64{}, parent.path...), y.id),
					edges:       append(append([]*gedge{}, parent.edges...), e),
					redundant:   y.redundant,
					unavailable: y.unavailable,
				}
			}
		}
		frontier = frontier[:0]
		for key, item := range next {
			visited[key] = true
			frontier = append(frontier, item)
		}
		sort.Slice(frontier, func(i, j int) bool {
			a, b := frontier[i], frontier[j]
			if a.id != b.id {
				return a.id < b.id
			}
			if a.redundant != b.redundant {
				return !a.redundant
			}
			return a.unavailable && !b.unavailable
		})
		for _, item := range frontier {
			if prev := best[item.id]; prev == nil || (prev.redundant && !item.redundant) {
				best[item.id] = item
			}
		}
	}
	out := make([]impacted, 0, len(best))
	for _, item := range best {
		out = append(out, *item)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].hops != out[j].hops {
			return out[i].hops < out[j].hops
		}
		if a, b := g.nodes[out[i].id].row.Name, g.nodes[out[j].id].row.Name; a != b {
			return a < b
		}
		return out[i].id < out[j].id
	})
	return out
}

type impactTarget struct {
	id          int64
	unavailable bool
	redundant   bool
}

// affected says whom edge e passes the impact on x to, and whether they become unavailable.
func (g *graph) affected(x int64, unavailable bool, e *gedge) (impactTarget, bool) {
	kind := discover.Kind(g.nodes[x].kind())
	switch e.Relation {
	case relationCalls, relationDependsOn:
		if from := g.nodes[e.From]; e.To == x && from != nil && !isMachine(discover.Kind(from.kind())) {
			return impactTarget{id: e.From}, true
		}
	case relationRunsOn:
		if e.To != x || (!unavailable && !processLevel(kind)) {
			return impactTarget{}, false
		}
		// Something that also runs elsewhere loses instances, not all of itself.
		y := impactTarget{id: e.From, unavailable: unavailable}
		for _, other := range g.adj[e.From] {
			if other.Relation == relationRunsOn && other.From == e.From && other.To != x &&
				g.impactEdge(other) && g.independentPlacement(x, other.To) {
				y.redundant, y.unavailable = true, false
				break
			}
		}
		return y, true
	case relationBelongsTo:
		if e.To == x && unavailable && kind != discover.KindApplication {
			return impactTarget{id: e.From, unavailable: true}, true
		}
		if to := g.nodes[e.To]; e.From == x && to != nil && to.kind() == string(discover.KindApplication) {
			return impactTarget{id: e.To}, true
		}
	case relationConnects:
		if !unavailable || kind != discover.KindNetworkDevice {
			return impactTarget{}, false
		}
		y := e.other(x)
		yn := g.nodes[y]
		if yn == nil || (yn.kind() != string(discover.KindHost) && yn.kind() != string(discover.KindContainer)) {
			return impactTarget{}, false
		}
		for _, other := range g.adj[y] {
			if z := other.other(y); other.Relation == relationConnects && z != x && g.impactEdge(other) &&
				g.nodes[z].kind() == string(discover.KindNetworkDevice) && g.nodes[z].status != statusBad {
				return impactTarget{id: y, redundant: true}, true
			}
		}
		return impactTarget{id: y, unavailable: true}, true
	}
	return impactTarget{}, false
}

// A container and its host can describe the same deployment. An alternative
// placement needs a different, live host before it can be counted as redundancy.
func (g *graph) independentPlacement(current, other int64) bool {
	host := func(id int64) *gnode {
		n := g.nodes[id]
		if n.kind() == string(discover.KindHost) {
			return n
		}
		return g.hostOf(id)
	}
	a, b := host(current), host(other)
	return a != nil && b != nil && a != b && b.currentForImpact() && b.status != statusBad
}

func processLevel(kind discover.Kind) bool {
	switch kind {
	case discover.KindContainer, discover.KindWorkload, discover.KindProcess, discover.KindService, discover.KindMiddleware:
		return true
	}
	return false
}

// incidentKeys are the label names whose values may name a node an incident is about.
var incidentKeys = []string{"service", "service_name", "job", "host", "hostname", "host_name", "instance", "device"}

// matchIncident finds the nodes an incident names: services by name, machines by name, host name
// or IP alias, managed hosts by device id.
func (g *graph) matchIncident(service string, labels map[string]string, aliases []aliasRow) []int64 {
	names := map[string]bool{}
	add := func(v string) {
		if v = strings.ToLower(strings.TrimSpace(v)); v != "" {
			names[v] = true
		}
	}
	add(service)
	for _, key := range incidentKeys {
		value := labels[key]
		if key == "instance" {
			if host, _, err := net.SplitHostPort(value); err == nil {
				value = host
			} else if i := strings.LastIndex(value, ":"); i > 0 && !strings.Contains(value[:i], ":") {
				value = value[:i]
			}
		}
		add(value)
	}
	deviceID, _ := strconv.ParseInt(labels["device"], 10, 64)
	matched := map[int64]bool{}
	for _, a := range aliases {
		if names[strings.ToLower(a.Value)] {
			if n := g.nodes[a.NodeID]; n != nil {
				matched[a.NodeID] = true
			}
		}
	}
	for _, id := range g.order {
		n := g.nodes[id]
		switch n.kind() {
		case string(discover.KindService), string(discover.KindHost), string(discover.KindNetworkDevice),
			string(discover.KindMiddleware), string(discover.KindContainer):
			if names[strings.ToLower(n.row.Name)] {
				matched[id] = true
			}
		}
		if deviceID > 0 && n.kind() == string(discover.KindHost) && attrInt(n.row.Attrs, discover.AttrDeviceID) == deviceID {
			matched[id] = true
		}
	}
	out := make([]int64, 0, len(matched))
	for id := range matched {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// incidentView keeps the matched nodes, everything they affect, and what they depend on within two hops.
func (g *graph) incidentView(matched []int64) keepSet {
	out := g.downstream(matched, 2)
	for _, id := range matched {
		for _, item := range g.impact(id) {
			out[item.id] = true
		}
	}
	return out
}
