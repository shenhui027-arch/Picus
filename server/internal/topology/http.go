package topology

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"golang.org/x/sync/errgroup"

	"picus/internal/auth"
	"picus/internal/devices"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/telemetry"
	"picus/internal/topology/catalog"
	"picus/internal/topology/discover"
)

const maxNodeName = 120

type catalogRoleView struct {
	Role    string         `json:"role"`
	Display string         `json:"display"`
	Subtype string         `json:"subtype"`
	Ports   []catalog.Port `json:"ports"`
}

type catalogFamilyView struct {
	Family  string            `json:"family"`
	Display string            `json:"display"`
	Kind    string            `json:"kind"`
	Icon    string            `json:"icon"`
	Aliases []string          `json:"aliases"`
	Subtype string            `json:"subtype"`
	Ports   []catalog.Port    `json:"ports"`
	Roles   []catalogRoleView `json:"roles"`
	Metrics []catalog.Metric  `json:"metrics"`
	Skills  []string          `json:"skills"`
}

func (m *Module) catalogHandler(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	families := catalog.Active().Families()
	result := make([]catalogFamilyView, 0, len(families))
	for _, f := range families {
		if f.Kind == catalog.InfraDaemon {
			continue
		}
		view := catalogFamilyView{
			Family: f.Family, Display: f.Display, Kind: f.Kind, Icon: f.Icon, Subtype: f.Family,
			Aliases: append([]string{}, f.Aliases...), Ports: append([]catalog.Port{}, f.Ports...),
			Roles:   make([]catalogRoleView, 0, len(f.Roles)),
			Metrics: append([]catalog.Metric{}, f.Metrics...), Skills: append([]string{}, f.Skills...),
		}
		if view.Display == "" {
			view.Display = f.Family
		}
		if view.Icon == "" {
			view.Icon = "generic"
		}
		for _, role := range f.Roles {
			view.Roles = append(view.Roles, catalogRoleView{
				Role: role.Role, Display: role.Label(), Subtype: role.Subtype(f.Family),
				Ports: append([]catalog.Port{}, role.Ports...),
			})
		}
		result = append(result, view)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Family < result[j].Family })
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"families": result})
}

// nodeView preserves source names for lookups. The console turns kinds,
// subtypes, statuses and reason codes into text in the viewer's language.
type nodeView struct {
	ID          int64        `json:"id"`
	Kind        string       `json:"kind"`
	Name        string       `json:"name"`
	DisplayName string       `json:"display_name,omitempty"`
	Subtype     string       `json:"subtype"`
	Role        string       `json:"role"`
	Namespace   string       `json:"namespace,omitempty"` // the Kubernetes namespace of a workload
	Layer       string       `json:"layer"`
	Status      string       `json:"status"`
	Reason      *reason      `json:"reason"`
	Hints       []*reason    `json:"hints,omitempty"` // more to tell that does not decide the status
	Stale       bool         `json:"stale"`
	Manual      bool         `json:"manual"`
	Discovered  bool         `json:"discovered"`
	Sources     []string     `json:"sources"`
	LastSeenAt  *time.Time   `json:"last_seen_at"`
	Presence    presenceView `json:"presence"`

	Host          *hostView   `json:"host,omitempty"`
	SameMachineAs int64       `json:"same_machine_as,omitempty"`
	Counts        *hostCounts `json:"counts,omitempty"`
}

func presentNode(n *gnode) nodeView {
	subtype, _ := n.row.Attrs[discover.AttrSubtype].(string)
	namespace, _ := n.row.Attrs[discover.AttrKubeNamespace].(string)
	return nodeView{
		ID: n.row.ID, Kind: n.kind(), Name: n.row.Name, Subtype: subtype, Role: mapNodeRole(n), Namespace: namespace, Layer: layers[n.kind()],
		Status: n.status, Reason: n.reason, Hints: n.hints, Stale: n.stale, Manual: n.row.Manual, Discovered: n.discovered,
		Sources: n.sources, LastSeenAt: n.lastSeen, Presence: n.presence,
	}
}

type edgeView struct {
	ID            string       `json:"id"`
	IDs           []int64      `json:"ids"`
	ManualIDs     []int64      `json:"manual_ids,omitempty"`
	From          int64        `json:"from"`
	To            int64        `json:"to"`
	Relation      string       `json:"relation"`
	Stale         bool         `json:"stale"`
	Manual        bool         `json:"manual"`
	LastSeenAt    *time.Time   `json:"last_seen_at"`
	LastTrafficAt *time.Time   `json:"last_traffic_at"`
	FromPort      string       `json:"from_port"`
	ToPort        string       `json:"to_port"`
	Sources       []edgeSource `json:"sources"`
	Presence      presenceView `json:"presence"`
	// Objects are the relations it shows (presence.go), as a confirm names them.
	Objects      []string       `json:"objects"`
	APMSelectors []any          `json:"apm_selectors,omitempty"`
	Detail       map[string]any `json:"detail,omitempty"`
}

func presentEdge(e *gedge) edgeView {
	var selectors []any
	var detail map[string]any
	if e.candidate {
		detail = e.Sources[0].row.Detail
	}
	for _, source := range e.Sources {
		if source.Source == string(discover.SourceTraces) && source.row != nil {
			raw, _ := source.row.Detail[discover.EdgeAPMSelectors].([]any)
			selectors = append(selectors, raw...)
		}
	}
	return edgeView{ID: e.ID, IDs: e.IDs, ManualIDs: e.ManualIDs, From: e.From, To: e.To, Relation: e.Relation, Stale: e.Stale, Manual: e.Manual,
		LastSeenAt: e.LastSeen, LastTrafficAt: e.LastTraffic, FromPort: e.FromPort, ToPort: e.ToPort, Sources: e.Sources, Presence: e.presence,
		Objects: e.objects, APMSelectors: selectors, Detail: detail}
}

func (m *Module) deviceStatuses(ctx context.Context) (map[int64]devices.Device, error) {
	list, err := m.devices.Devices(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]devices.Device, len(list))
	for _, d := range list {
		out[d.ID] = d
	}
	return out, nil
}

// statusFor reads the inputs for topology verdicts. When the caller already has a graph snapshot,
// telemetry uses its liveness evidence directly.
func (m *Module) statusFor(ctx context.Context, snap *snapshot) (statusData, []*reason) {
	devs, devErr := m.deviceStatuses(ctx)
	if snap != nil {
		down := newLives(*snap, m.health(*snap, devs)).serviceLiveness()
		ctx = context.WithValue(ctx, graphLivenessKey{}, down)
	}
	services, telErr := m.telemetry.Services(ctx)
	data := statusData{devices: devs, services: services, tracesOK: telErr == nil}
	warnings := []*reason{}
	if devErr != nil {
		m.log.Warn("list devices for topology status", "error", devErr)
		warnings = append(warnings, because("status_source_unavailable", map[string]any{"source": "devices", "detail": devErr.Error()}))
	}
	if telErr != nil {
		warnings = append(warnings, because("status_source_unavailable", map[string]any{"source": "prometheus", "detail": telErr.Error()}))
	}
	return data, warnings
}

// loadGraph reads the cached graph snapshot, device statuses, and telemetry verdicts concurrently.
func (m *Module) loadGraph(ctx context.Context, fold, containers bool) (*graph, snapshot, []*reason, statusData, error) {
	var (
		snap     snapshot
		devs     map[int64]devices.Device
		services []telemetry.ServiceState
		devErr   error
		telErr   error
	)
	eg, gctx := errgroup.WithContext(ctx)
	eg.Go(func() error {
		reading, err := m.assets.readSnapshot(gctx, m.store.load, m.staleAfterFor)
		if err != nil {
			return err
		}
		snap = reading.snapshot
		return nil
	})
	eg.Go(func() error {
		devs, devErr = m.deviceStatuses(gctx)
		return nil
	})
	eg.Go(func() error {
		services, telErr = m.telemetry.Services(gctx)
		return nil
	})
	if err := eg.Wait(); err != nil {
		return nil, snap, nil, statusData{}, err
	}
	data := statusData{devices: devs, services: services, tracesOK: telErr == nil}
	warnings := []*reason{}
	if devErr != nil {
		m.log.Warn("list devices for topology status", "error", devErr)
		warnings = append(warnings, because("status_source_unavailable", map[string]any{"source": "devices", "detail": devErr.Error()}))
	}
	if telErr != nil {
		warnings = append(warnings, because("status_source_unavailable", map[string]any{"source": "prometheus", "detail": telErr.Error()}))
	}
	return m.presentGraph(snap, data, fold, containers), snap, warnings, data, nil
}

func (m *Module) presentGraph(snap snapshot, data statusData, fold, containers bool) *graph {
	g := build(snap, m.staleAfterFor, fold, containers)
	g.judge(data)
	g.present(snap, m.health(snap, data.devices))
	return g
}

func (m *Module) graphIn(ctx context.Context, tx pgx.Tx, data statusData, fold, containers bool) (*graph, snapshot, error) {
	snap, err := m.store.loadIn(ctx, tx)
	if err != nil {
		return nil, snap, err
	}
	g := build(snap, m.staleAfterFor, fold, containers)
	g.judge(data)
	g.present(snap, m.health(snap, data.devices))
	return g, snap, nil
}

func (m *Module) graphHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := r.URL.Query()
	var only map[string]bool
	if raw := strings.TrimSpace(q.Get("kinds")); raw != "" {
		only = map[string]bool{}
		for _, k := range strings.Split(raw, ",") {
			k = strings.TrimSpace(k)
			if !kinds[k] {
				httpapi.WriteErrorCode(w, http.StatusBadRequest, "topology.invalid_kind", "未知的节点类型："+k)
				return
			}
			only[k] = true
		}
	}
	appID, ok := optionalID(w, q.Get("app"), "应用")
	if !ok {
		return
	}
	focusID, ok := optionalID(w, q.Get("focus"), "节点")
	if !ok {
		return
	}
	incidentID, ok := optionalID(w, q.Get("incident"), "事件")
	if !ok {
		return
	}
	depth := 2
	if raw := q.Get("depth"); raw != "" {
		d, err := strconv.Atoi(raw)
		if err != nil || d < 1 || d > 6 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "topology.invalid_depth", "depth 必须是 1 到 6 的整数")
			return
		}
		depth = d
	}

	var inc *incidents.Incident
	incidentReason := ""
	if incidentID != 0 {
		found, err := m.incidents.Incident(r.Context(), incidentID)
		switch {
		case errors.Is(err, incidents.ErrNotFound):
			incidentReason = "not_found"
		case err != nil:
			httpapi.Fail(m.log, w, r, err)
			return
		default:
			inc = &found
		}
	}

	g, snap, warnings, data, err := m.loadGraph(r.Context(), q.Get("interfaces") != "1", q.Get("containers") == "1")
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	var keep keepSet
	if q.Get("unmanaged") == "0" {
		keep = intersect(keep, g.managedOnly())
	}
	if only != nil {
		keep = intersect(keep, g.byKinds(only))
	}
	if appID != 0 {
		if n := g.nodes[appID]; n == nil || n.kind() != string(discover.KindApplication) {
			httpapi.WriteErrorCode(w, http.StatusNotFound, "topology.app_not_found", "应用不存在")
			return
		}
		keep = intersect(keep, g.application(appID))
	}
	if focusID != 0 {
		focusID = g.visible(focusID)
		if g.nodes[focusID] == nil {
			httpapi.WriteErrorCode(w, http.StatusNotFound, "topology.node_not_found", "节点不存在")
			return
		}
		keep = intersect(keep, g.around(focusID, depth))
	}
	body := m.graphSummary(g, snap, data)
	if incidentID != 0 {
		matched, title := []int64{}, ""
		var translation incidents.TitleTranslation
		if inc != nil {
			aliases, err := m.store.aliases(r.Context(), nil)
			if err != nil {
				httpapi.Fail(m.log, w, r, err)
				return
			}
			matched, title = g.matchIncident(inc.Service, inc.Labels, aliases), inc.Title
			translation = inc.TitleTranslation
			if len(matched) == 0 {
				incidentReason = "no_match"
			}
		}
		keep = intersect(keep, g.incidentView(matched))
		body["incident"] = struct {
			incidents.IncidentRef
			Matched []int64 `json:"matched"`
			Reason  string  `json:"reason"`
		}{incidents.IncidentRef{ID: incidentID, Title: title, TitleTranslation: translation}, matched, incidentReason}
	}

	nodes := graphNodes(g, snap.aliases, data.devices, keep)
	edges := []edgeView{}
	for _, e := range g.edges {
		// What collects what is shown only when asked for (?monitors=1): it would cover the map.
		if (e.Relation != relationMonitors || q.Get("monitors") == "1") && (keep == nil || (keep[e.From] && keep[e.To])) {
			edges = append(edges, presentEdge(e))
		}
	}
	type application struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	apps := []application{}
	for _, id := range g.order {
		n := g.nodes[id]
		if n.kind() == string(discover.KindApplication) {
			apps = append(apps, application{id, n.row.Name})
		}
	}
	sort.SliceStable(apps, func(i, j int) bool { return apps[i].Name < apps[j].Name })
	body["nodes"], body["edges"] = nodes, edges
	body["total_nodes"], body["total_edges"] = len(g.order), len(g.edges)
	body["applications"] = apps
	body["warnings"] = warnings
	httpapi.WriteLargeJSON(w, r, body)
}

// The map and graph share the page header and change cursor. Neither needs another inventory read.
func (m *Module) graphSummary(g *graph, snap snapshot, data statusData) map[string]any {
	// Use the same snapshot as the presence cursor.
	var lastFinished *time.Time
	for _, run := range snap.runs {
		if run.FinishedAt != nil && (lastFinished == nil || run.FinishedAt.After(*lastFinished)) {
			lastFinished = run.FinishedAt
		}
	}
	unmanaged := 0
	for _, n := range g.nodes {
		if n.discovered {
			unmanaged++
		}
	}
	// Count everything offlineHandler lists, including folded containers and interfaces.
	var offline map[string]int
	if len(g.folded) == 0 {
		offline = offlineCounts(g)
	} else {
		compute := func() map[string]int {
			raw := build(snap, m.staleAfterFor, false, true)
			raw.present(snap, m.health(snap, data.devices))
			return offlineCounts(raw)
		}
		if cached := m.assets.matchSnapshot(snap); cached != nil {
			offline = cached.offlineCounts(data.devices, compute)
		} else {
			offline = compute()
		}
	}
	return map[string]any{
		"middleware_total": len(g.middlewareIDs),
		"discovery":        map[string]any{"last_finished_at": lastFinished, "running": m.isRunning(), "unmanaged": unmanaged},
		"now":              g.now,
		"offline":          offline,
		"presence_cursor":  snap.cursor,
	}
}

// visible is the node id shows as: a folded interface shows as its owner.
func (g *graph) visible(id int64) int64 {
	if join, ok := g.joins[id]; ok {
		id = join.into // a traced peer joined to the instance it is
	}
	if owner, ok := g.folded[id]; ok {
		return owner
	}
	return id
}

type relationView struct {
	OTLPTargets   []any        `json:"otlp_targets,omitempty"`
	Relation      string       `json:"relation"`
	Direction     string       `json:"direction"`
	Peer          peerView     `json:"peer"`
	FromPort      string       `json:"from_port"`
	ToPort        string       `json:"to_port"`
	Stale         bool         `json:"stale"`
	Manual        bool         `json:"manual"`
	EdgeIDs       []int64      `json:"edge_ids"`
	ManualIDs     []int64      `json:"manual_ids,omitempty"`
	LastTrafficAt *time.Time   `json:"last_traffic_at,omitempty"`
	Sources       []edgeSource `json:"sources"`
	Presence      presenceView `json:"presence"`
}

// Only expose the allowlisted placement field on current, outgoing service
// relations. A configured exporter is not evidence of successful ingestion.
func configuredTargets(n *gnode, e *gedge) []any {
	if n.kind() != string(discover.KindService) || e.Relation != relationRunsOn || e.From != n.row.ID {
		return nil
	}
	var targets []any
	for _, s := range e.Sources {
		if s.Source != string(discover.SourceEdge) || s.Stale || s.row == nil {
			continue
		}
		items, _ := s.row.Detail[discover.AttrOTLPTargets].([]any)
		targets = append(targets, items...)
	}
	return targets
}

type peerView struct {
	ID          int64  `json:"id"`
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	DisplayName string `json:"display_name,omitempty"`
	Subtype     string `json:"subtype,omitempty"`
	Status      string `json:"status"`
	Stale       bool   `json:"stale"`
	// Presence is the peer's presence state.
	Presence string `json:"presence"`
}

func (g *graph) peerOf(n *gnode) peerView {
	return peerView{ID: n.row.ID, Kind: n.kind(), Name: n.row.Name, DisplayName: g.instanceDisplayName(n), Subtype: mapSubtype(n), Status: n.status, Stale: n.stale, Presence: n.presence.State}
}

// summaryItem is one figure of a node's summary; the console labels and formats it.
type summaryItem struct {
	Key   string   `json:"key"`
	Value *float64 `json:"value"` // null when unknown
	Unit  string   `json:"unit"`  // per_second, ratio, seconds, percent, count
	Tone  string   `json:"tone"`  // neutral, warn, bad
}

func (m *Module) nodeHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	g, snap, data, ok := m.graphFor(w, r, id)
	if !ok {
		return
	}
	if g.nodes[id] == nil {
		g = m.presentGraph(snap, data, false, true)
	}
	n := g.nodes[id]
	aliases, err := m.store.aliases(r.Context(), []int64{id})
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	type aliasView struct {
		Type  string `json:"type"`
		Value string `json:"value"`
	}
	aliasList := make([]aliasView, 0, len(aliases))
	for _, a := range aliases {
		aliasList = append(aliasList, aliasView{a.Type, a.Value})
	}
	var owner any
	if o := g.nodes[n.row.OwnerID]; o != nil {
		owner = map[string]any{"id": o.row.ID, "name": o.row.Name, "kind": o.kind()}
	}
	attrs := n.row.Attrs
	if attrs == nil {
		attrs = map[string]any{}
	}
	view := struct {
		nodeView
		Attrs   map[string]any `json:"attrs"`
		Aliases []aliasView    `json:"aliases"`
		Owner   any            `json:"owner"`
	}{presentNode(n), attrs, aliasList, owner}
	view.DisplayName = g.instanceDisplayName(n)

	relations := []relationView{}
	for _, e := range g.adj[id] {
		peer := g.nodes[e.other(id)]
		direction := "out"
		if e.To == id {
			direction = "in"
		}
		relations = append(relations, relationView{
			OTLPTargets: configuredTargets(n, e),
			Relation:    e.Relation, Direction: direction, Peer: g.peerOf(peer), FromPort: e.FromPort, ToPort: e.ToPort,
			Stale: e.Stale, Manual: e.Manual, EdgeIDs: e.IDs, ManualIDs: e.ManualIDs, LastTrafficAt: e.LastTraffic,
			Sources: e.Sources, Presence: e.presence,
		})
	}
	links := map[string]any{}
	if deviceID := attrInt(attrs, discover.AttrDeviceID); deviceID > 0 {
		links["device_id"] = deviceID
	}
	if n.kind() == string(discover.KindService) {
		links["service"] = n.row.Name
	}
	if clusterID := attrInt(attrs, discover.AttrKubeClusterID); clusterID > 0 {
		links["kube_cluster_id"] = clusterID
	}
	if n.kind() == string(discover.KindMiddleware) {
		var labels [2]string
		for _, e := range snap.edges {
			if e.To != id || e.Source != string(discover.SourceMetrics) || e.Relation != string(discover.Monitors) {
				continue
			}
			via, _ := e.Detail["via"].(string)
			job, _ := e.Detail["job"].(string)
			instance, _ := e.Detail["instance"].(string)
			if (via != "scrape" && via != "exporter") || job == "" || instance == "" {
				continue
			}
			pair := [2]string{job, instance}
			ambiguous, _ := e.Detail["metric_labels_ambiguous"].(bool)
			if ambiguous || (labels[0] != "" && labels != pair) {
				links["metric_labels_ambiguous"] = true
				labels = [2]string{}
				break
			}
			labels = pair
		}
		if labels[0] != "" {
			links["metric_labels"] = map[string]string{"job": labels[0], "instance": labels[1]}
		}
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{
		"node": view, "auto_checks": m.autoChecks(n, g.now), "summary": summary(g, n, data), "relations": relations, "links": links, "now": g.now,
	})
}

// graphFor loads the default view and checks that the node exists, including folded nodes.
func (m *Module) graphFor(w http.ResponseWriter, r *http.Request, id int64) (*graph, snapshot, statusData, bool) {
	g, snap, _, data, err := m.loadGraph(r.Context(), true, false)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return nil, snap, data, false
	}
	if g.nodes[id] == nil && g.folded[id] == 0 {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "topology.node_not_found", "节点不存在，可能已被删除")
		return nil, snap, data, false
	}
	return g, snap, data, true
}

// summary is up to three figures that say how a node is doing.
func summary(g *graph, n *gnode, data statusData) []summaryItem {
	out := []summaryItem{}
	item := func(key string, value *float64, unit string) summaryItem {
		return summaryItem{Key: key, Value: value, Unit: unit, Tone: "neutral"}
	}
	switch n.kind() {
	case string(discover.KindService):
		var s telemetry.ServiceState
		namespace, _ := n.row.Attrs[discover.AttrNamespace].(string)
		environment, _ := n.row.Attrs[discover.AttrEnvironment].(string)
		for _, candidate := range data.services {
			if candidate.Name == n.row.Name && candidate.Namespace == namespace && candidate.Environment == environment {
				s = candidate
				break
			}
		}
		rps, errRate, p99 := item("rps", s.RPS, "per_second"), item("error_rate", s.ErrorRate, "ratio"), item("latency_p99", s.P99Seconds, "seconds")
		if s.ErrorRate != nil {
			errRate.Tone = tone(*s.ErrorRate, failedWarn, failedBad)
		}
		if s.P99Seconds != nil && *s.P99Seconds >= telemetry.P99DegradedSeconds {
			p99.Tone = "warn"
		}
		out = append(out, rps, errRate, p99)
	case string(discover.KindHost):
		deviceID := attrInt(n.row.Attrs, discover.AttrDeviceID)
		if deviceID == 0 {
			break
		}
		var metrics [3]*float64
		if d, ok := data.devices[deviceID]; ok && d.Status == "online" && d.Metrics != nil {
			metrics = [3]*float64{d.Metrics.CPUPercent, d.Metrics.MemoryPercent, d.Metrics.DiskPercent}
		}
		for i, key := range []string{"cpu", "memory", "disk"} {
			it := item(key, metrics[i], "percent")
			if v := metrics[i]; v != nil && *v >= devices.WarnPercent {
				it.Tone = "warn"
			}
			out = append(out, it)
		}
	case string(discover.KindMiddleware), string(discover.KindExternal):
		total, failed, seen := g.callRates(n.row.ID)
		calls, ratio := item("calls", nil, "per_second"), item("failure_rate", nil, "ratio")
		if seen {
			calls.Value = &total
			if total > 0 {
				r := failed / total
				ratio.Value, ratio.Tone = &r, tone(r, failedWarn, failedBad)
			}
		}
		out = append(out, calls, ratio)
	case string(discover.KindWorkload):
		count := func(key string) *float64 {
			v, ok := n.row.Attrs[key].(float64)
			if !ok {
				return nil
			}
			return &v
		}
		ready, restarts := item("ready", count("ready"), "count"), item("restarts", count("restarts"), "count")
		if desired := count("desired"); ready.Value != nil && desired != nil && *ready.Value < *desired {
			ready.Tone = "warn"
		}
		if restarts.Value != nil && *restarts.Value > 0 {
			restarts.Tone = "warn"
		}
		out = append(out, ready, item("pods", count("pods"), "count"), restarts)
	case string(discover.KindNetworkDevice):
		interfaces := item("interfaces", nil, "count")
		if v, ok := n.row.Attrs["interface_count"].(float64); ok {
			interfaces.Value = &v
		}
		neighbours := map[int64]bool{}
		for _, e := range g.adj[n.row.ID] {
			if e.Relation == relationConnects {
				neighbours[e.other(n.row.ID)] = true
			}
		}
		count := float64(len(neighbours))
		out = append(out, interfaces, item("neighbors", &count, "count"))
	}
	return out
}

func tone(v, warn, bad float64) string {
	switch {
	case v >= bad:
		return "bad"
	case v >= warn:
		return "warn"
	}
	return "neutral"
}

func newImpactCounts() map[string]int {
	counts := map[string]int{"total": 0}
	for _, kind := range discover.Kinds {
		counts[string(kind)] = 0
	}
	return counts
}

// impactBucket is the figure an affected node of kind is counted under; "" for none.
func impactBucket(kind string) string {
	if kinds[kind] {
		return kind
	}
	return ""
}

func (m *Module) impactHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	const maxLimit = 100
	limit := maxLimit
	if q := r.URL.Query(); q.Has("limit") {
		var err error
		if limit, err = strconv.Atoi(q.Get("limit")); err != nil || limit < 1 || limit > maxLimit {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "topology.invalid_limit", fmt.Sprintf("limit 必须是 1 到 %d 的整数", maxLimit))
			return
		}
	}
	view, snap, data, ok := m.graphFor(w, r, id)
	if !ok {
		return
	}
	g := m.presentGraph(snap, data, true, true)
	visibleEdges := map[int64]string{}
	for _, e := range view.edges {
		for _, rowID := range e.IDs {
			visibleEdges[rowID] = e.ID
		}
	}
	type itemView struct {
		Node           peerView `json:"node"`
		Hops           int      `json:"hops"`
		Via            string   `json:"via"`
		Path           []int64  `json:"path"`
		PathNames      []string `json:"path_names"`
		Stale          bool     `json:"stale"`
		Redundant      bool     `json:"redundant"`
		OwnerServiceID int64    `json:"owner_service_id,omitempty"`
	}
	counts := newImpactCounts()
	items := []itemView{}
	omitted := map[string]int{}
	edgeIDs := []string{}
	seenEdge := map[string]bool{}
	for _, item := range g.impact(g.visible(id)) {
		n := g.nodes[item.id]
		if bucket := impactBucket(n.kind()); bucket != "" {
			counts[bucket]++
			counts["total"]++
		}
		if len(items) >= limit {
			omitted[n.kind()]++
			continue
		}
		names := make([]string, 0, len(item.path))
		for _, p := range item.path {
			names = append(names, g.displayName(g.nodes[p]))
		}
		items = append(items, itemView{Node: g.peerOf(n), Hops: item.hops, Via: item.via, Path: item.path, PathNames: names, Stale: item.stale, Redundant: item.redundant, OwnerServiceID: g.ownerServiceID(n)})
		for _, e := range item.edges {
			for _, rowID := range e.IDs {
				if visible := visibleEdges[rowID]; visible != "" && !seenEdge[visible] {
					seenEdge[visible] = true
					edgeIDs = append(edgeIDs, visible)
				}
			}
		}
	}
	out := map[string]any{"node_id": id, "counts": counts, "items": items, "edge_ids": edgeIDs, "limit": limit}
	if len(omitted) > 0 {
		out["omitted"] = omitted
	}
	httpapi.WriteJSON(w, http.StatusOK, out)
}

type nodeRequest struct {
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Subtype     string `json:"subtype"`
	Description string `json:"description"`
}

func (m *Module) createNodeHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	var body nodeRequest
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	name := strings.TrimSpace(body.Name)
	if !kinds[body.Kind] {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "topology.invalid_kind", "节点类型不正确")
		return
	}
	if name == "" || utf8.RuneCountInString(name) > maxNodeName {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "topology.invalid_name", fmt.Sprintf("名称不能为空，且不超过 %d 个字", maxNodeName))
		return
	}
	if utf8.RuneCountInString(body.Subtype) > maxNodeName || utf8.RuneCountInString(body.Description) > 1000 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "topology.text_too_long", "类型说明或描述太长")
		return
	}
	attrs := map[string]any{}
	if s := strings.TrimSpace(body.Subtype); s != "" {
		attrs[discover.AttrSubtype] = s
	}
	if s := strings.TrimSpace(body.Description); s != "" {
		attrs[discover.AttrDescription] = s
	}
	id, err := m.store.createNode(r.Context(), user.Username, body.Kind, name, attrs)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	m.assets.invalidate()
	n := &gnode{row: &nodeRow{ID: id, Kind: body.Kind, Name: name, Attrs: attrs, Manual: true},
		sources: []string{string(discover.SourceManual)}, status: statusUnknown}
	httpapi.WriteJSON(w, http.StatusCreated, presentNode(n))
}

func (m *Module) deleteNodeHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	switch err := m.deleteNode(r.Context(), user.Username, id); {
	case errors.Is(err, errNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "topology.node_not_found", "节点不存在，可能已被删除")
	case errors.Is(err, errNodeManaged):
		httpapi.WriteErrorCode(w, http.StatusConflict, "topology.node_managed", "不能删除已纳管的节点")
	case err != nil:
		httpapi.Fail(m.log, w, r, err)
	default:
		m.assets.invalidate()
		w.WriteHeader(http.StatusNoContent)
	}
}

type edgeRequest struct {
	From     int64  `json:"from"`
	To       int64  `json:"to"`
	Relation string `json:"relation"`
}

func (m *Module) createEdgeHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	var body edgeRequest
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	valid := false
	for _, rel := range discover.Relations {
		valid = valid || string(rel) == body.Relation
	}
	switch {
	case !valid:
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "topology.invalid_relation_kind", "关系类型不正确")
		return
	case body.From <= 0 || body.To <= 0 || body.From == body.To:
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "topology.invalid_relation_nodes", "请选择两个不同的节点")
		return
	}
	e, err := m.store.createEdge(r.Context(), user.Username, body.From, body.To, body.Relation)
	switch {
	case errors.Is(err, errNotFound):
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "topology.node_not_found", "节点不存在，可能已被删除")
		return
	case errors.Is(err, errExists):
		httpapi.WriteErrorCode(w, http.StatusConflict, "topology.relation_exists", "这条关系已经存在")
		return
	case err != nil:
		httpapi.Fail(m.log, w, r, err)
		return
	}
	m.assets.invalidate()
	httpapi.WriteJSON(w, http.StatusCreated, presentEdge(&gedge{
		ID: "e" + strconv.FormatInt(e.ID, 10), IDs: []int64{e.ID}, From: e.From, To: e.To, Relation: e.Relation, Manual: true,
		ManualIDs: []int64{e.ID}, Sources: []edgeSource{{Source: e.Source, Via: "manual"}},
	}))
}

func (m *Module) deleteEdgeHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := m.store.deleteEdge(r.Context(), user.Username, id); errors.Is(err, errNotFound) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "topology.relation_not_found", "关系不存在，可能已被删除")
		return
	} else if errors.Is(err, errEdgeNotManual) {
		httpapi.WriteErrorCode(w, http.StatusConflict, "topology.relation_not_manual", "自动发现的关系不能删除")
		return
	} else if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	m.assets.invalidate()
	w.WriteHeader(http.StatusNoContent)
}

type containerView struct {
	ID          int64          `json:"id"`
	ContainerID string         `json:"container_id"`
	Name        string         `json:"name"`
	Image       string         `json:"image"`
	State       string         `json:"state"`
	Runtime     string         `json:"runtime"`
	StartedAt   *string        `json:"started_at"`
	Ports       any            `json:"ports"` // null when the runtime does not expose them
	Pod         string         `json:"pod"`
	Namespace   string         `json:"namespace"`
	Sample      *resourcePoint `json:"sample,omitempty"`
}

// hostContainersHandler lists the containers the Edge of one device last reported, with how
// collection stands there. A host never discovered is "unknown", not an error.
func (m *Module) hostContainersHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	deviceID, err := strconv.ParseInt(r.PathValue("device_id"), 10, 64)
	if err != nil || deviceID <= 0 {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "topology.not_found", "记录不存在")
		return
	}
	host, err := m.store.hostContainers(r.Context(), deviceID)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	text := func(attrs map[string]any, key string) string { s, _ := attrs[key].(string); return s }
	state := text(host.containers, "state")
	if state == "" {
		state = discover.ContainersUnknown
	}
	stale := false
	if host.observedAt != nil {
		stale = host.now.Sub(*host.observedAt) > m.staleAfterFor(string(discover.SourceEdge))
	}
	items := make([]containerView, 0, len(host.items))
	for _, n := range host.items {
		v := containerView{ID: n.ID, ContainerID: n.Key, Name: n.Name, Image: text(n.Attrs, discover.AttrImage),
			State: text(n.Attrs, discover.AttrContainerState), Runtime: text(n.Attrs, discover.AttrRuntime),
			Ports: n.Attrs[discover.AttrPorts], Pod: text(n.Attrs, discover.AttrPod), Namespace: text(n.Attrs, discover.AttrNamespace)}
		if s := text(n.Attrs, discover.AttrStartedAt); s != "" {
			v.StartedAt = &s
		}
		if !stale && state == discover.ContainersCollected && v.State == "running" {
			v.Sample = m.latestResource(resourceKey{deviceID, v.Runtime, v.ContainerID}, resourceStart(n.Attrs), host.now)
		}
		items = append(items, v)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if a, b := items[i].State == "running", items[j].State == "running"; a != b {
			return a
		}
		return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
	})
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{
		"state": state, "reason": text(host.containers, "reason"), "detail": text(host.containers, "detail"),
		"observed_at": host.observedAt, "stale": stale, "dropped": attrInt(host.containers, "dropped"),
		"items": items, "total": len(items),
	})
}

func (m *Module) discoveryHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	runs, err := m.store.runs(r.Context())
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	profiles, err := m.store.profiles(r.Context(), 0)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	profileIDs := map[string]bool{}
	for _, p := range profiles {
		profileIDs[strconv.FormatInt(p.ID, 10)] = true
	}
	// Only Edges online now are listed; without the device list every recorded one is.
	var online map[string]bool
	if list, err := m.devices.Devices(r.Context()); err == nil {
		online = map[string]bool{}
		for _, d := range list {
			if d.Status == "online" {
				online[strconv.FormatInt(d.ID, 10)] = true
			}
		}
	}
	var now time.Time
	if err := m.store.pool.QueryRow(r.Context(), `SELECT now()`).Scan(&now); err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	type sourceView struct {
		Source          string `json:"source"`
		IntervalSeconds int    `json:"interval_seconds"`
		Runs            []run  `json:"runs"`
	}
	views := make([]sourceView, 0, len(sources))
	for _, source := range sources {
		if source == string(discover.SourceKube) && m.kubeSource() == nil {
			continue
		}
		interval := m.interval
		if source == string(discover.SourceSNMP) {
			interval = m.snmpInterval
		}
		view := sourceView{Source: source, IntervalSeconds: int(interval.Seconds()), Runs: []run{}}
		for _, rn := range runs {
			if rn.Source != source {
				continue
			}
			if (rn.Source == string(discover.SourceEdge) && online != nil && !online[rn.Scope]) ||
				(rn.Source == string(discover.SourceSNMP) && !profileIDs[rn.Scope]) {
				continue
			}
			view.Runs = append(view.Runs, rn)
		}
		views = append(views, view)
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"running": m.isRunning(), "now": now, "sources": views})
}

// runHandler starts a round of every source, SNMP included, unless one is already running.
func (m *Module) runHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		httpapi.WriteErrorCode(w, http.StatusServiceUnavailable, "topology.stopping", "服务正在停止，稍后再试")
		return
	}
	if m.running {
		m.mu.Unlock()
		httpapi.WriteErrorCode(w, http.StatusConflict, "topology.scan_running", "正在扫描，请稍候")
		return
	}
	m.running = true
	m.wg.Add(1)
	m.mu.Unlock()
	if err := m.auth.Audit(r.Context(), user.Username, "topology.discovery.run", "topology"); err != nil {
		m.log.Error("write audit log", "action", "topology.discovery.run", "error", err)
		m.end()
		m.wg.Done()
		httpapi.Fail(m.log, w, r, err)
		return
	}
	go func() {
		defer m.wg.Done()
		defer m.end()
		m.round(m.ctx, true, true, true)
	}()
	httpapi.WriteJSON(w, http.StatusAccepted, map[string]bool{"started": true})
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	return httpapi.PathID(w, r, "id", "topology.not_found", "记录不存在")
}

func optionalID(w http.ResponseWriter, raw, what string) (int64, bool) {
	if raw == "" {
		return 0, true
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "topology.invalid_id", what+" id 不正确")
		return 0, false
	}
	return id, true
}
