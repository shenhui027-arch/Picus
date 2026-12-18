package topology

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/incidents"
	"picus/internal/topology/discover"
)

const agentMaxAmbiguous = 10 // an ambiguous name lists at most this many candidates

const agentPossibleBackend = "possible_backend"

func agentNodeOf(n *gnode, detail bool) map[string]any {
	v := presentNode(n)
	out := map[string]any{"id": v.ID, "name": v.Name, "kind": v.Kind, "status": agentNodeStatus(n), "presence": v.Presence.State}
	if v.Subtype != "" {
		out["subtype"] = v.Subtype
	}
	if v.Reason != nil {
		out["reason_code"] = v.Reason.Code
	}
	if detail {
		out["sources"] = v.Sources
		out["last_seen_at"] = v.Presence.LastSeen
	}
	return out
}

func (g *graph) agentNode(n *gnode, detail bool) map[string]any {
	out := agentNodeOf(n, detail)
	if name := g.instanceDisplayName(n); name != "" {
		out["display_name"] = name
	}
	if owner := g.ownerServiceID(n); owner != 0 {
		out["owner_service_id"] = owner
	}
	return out
}

func agentNodeStatus(n *gnode) string {
	if n.reason != nil && n.reason.Code == reasonTrafficUnknown {
		return reasonTrafficUnknown
	}
	return n.status
}

type agentSource struct {
	Source string `json:"source"`
	Via    string `json:"via,omitempty"`
}

// agentLimits are the caps on what one call returns.
type agentLimits struct{ nodes, edges int }

func (m *Module) agentLimits(q agent.TopologyQuery) agentLimits {
	limits := agentLimits{nodes: m.agentMaxNodes, edges: m.agentMaxEdges}
	if q.Limit != 0 {
		limits.nodes = min(q.Limit, 100)
	} else if limits.nodes == 0 {
		limits.nodes = 30
	}
	if limits.edges == 0 {
		limits.edges = 60
	}
	return limits
}

// Query gives the overview or walks from a named node within the requested limits.
func (m *Module) Query(ctx context.Context, user auth.User, q agent.TopologyQuery) (json.RawMessage, error) {
	g, warnings, id, err := m.agentGraph(ctx, user, q.Node, q.NodeKind, q.Direction == "upstream")
	if err != nil {
		return nil, err
	}
	if id == 0 {
		return json.Marshal(g.agentOverview(warnings))
	}
	return json.Marshal(g.agentQuery(id, q, m.agentLimits(q), warnings))
}

// ReportSubgraph prefers relationships supported by the fault window. A current graph is
// returned as a reference when the stored observations cannot place a graph in that window.
func (m *Module) ReportSubgraph(ctx context.Context, tx pgx.Tx, inc incidents.Incident, start, end time.Time) (raw json.RawMessage, historical bool, err error) {
	service := cmp.Or(inc.Labels["service"], inc.Labels["service_name"], inc.Service)
	if service == inc.Labels["job"] && inc.Labels["service"] == "" && inc.Labels["service_name"] == "" {
		service = ""
	}
	if inc.Object == "" && service == "" && len(incidents.ExactObjectNames(inc.Labels, "")) == 0 {
		return nil, false, nil
	}
	snap, err := m.store.loadIn(ctx, tx)
	if err != nil {
		return nil, false, err
	}
	if !start.IsZero() && !end.Before(start) && !end.After(snap.now) {
		var past snapshot
		if err := pgx.BeginFunc(ctx, tx, func(tx pgx.Tx) error {
			past, err = m.store.reportHistory(ctx, tx, snap, start, end)
			return err
		}); err != nil {
			m.log.Warn("read topology history for report", "incident", inc.ID, "error", err)
		} else {
			g := build(past, m.staleAfterFor, true, true)
			// The stored relationships establish membership, but do not replay health.
			for _, n := range g.nodes {
				n.status = statusUnknown
				n.presence = presenceView{State: presenceUnknown, LastSeen: n.lastSeen}
			}
			for _, e := range g.edges {
				e.presence = presenceView{State: presenceUnknown, LastSeen: e.LastSeen}
			}
			if graph := m.reportWalk(g, past.aliases, inc, service); graph != nil {
				raw, err := json.Marshal(graph)
				return raw, true, err
			}
		}
	}
	graph := m.reportWalk(m.presentGraph(snap, statusData{}, true, true), snap.aliases, inc, service)
	if graph == nil {
		return nil, false, nil
	}
	raw, err = json.Marshal(graph)
	return raw, false, err
}

func (m *Module) reportWalk(g *graph, aliases []aliasRow, inc incidents.Incident, service string) map[string]any {
	view := newFusionView(g, aliases)
	ids := incidents.LocateHistoryIncident(view, inc)
	if len(ids) == 0 && inc.ObjectKind == "" && inc.Object != "" {
		if id, err := g.resolveNode(inc.Object, ""); err == nil {
			ids = []int64{id}
		}
	}
	if len(ids) == 0 && service != "" {
		ids = view.Locate(incidents.ObjectService, service, incidents.ScopeOf(inc.Labels))
	}
	if len(ids) != 1 {
		return nil
	}
	q := agent.TopologyQuery{Direction: "both", Hops: 2, Detail: true}
	graph := g.agentQuery(ids[0], q, m.agentLimits(q), nil)
	if len(graph["nodes"].([]map[string]any)) < 2 ||
		len(graph["edges"].([]map[string]any))+len(graph["pending_edges"].([]map[string]any)) == 0 {
		return nil
	}
	return graph
}

// Impact returns what is affected when node is unavailable, nearest first.
func (m *Module) Impact(ctx context.Context, user auth.User, node string) (json.RawMessage, error) {
	g, _, id, err := m.agentGraph(ctx, user, node, "", true)
	if err != nil {
		return nil, err
	}
	return json.Marshal(g.agentImpact(id, m.agentLimits(agent.TopologyQuery{}).nodes))
}

type reached struct {
	redundant bool
	id        int64
	hops      int
	parent    int64   // 0 for start
	via       string  // the relation it was reached by
	path      []int64 // upstream can reach a parent through a different impact state
}

// walk is the nodes reached from start within hops, nearest first (ties by name, then id), each with
// how it was reached. Upstream skips edges excluded from impact. Dormant edges without a manual
// declaration and unrequested monitoring edges are skipped in all directions. Each node is
// reported once, at its fewest hops.
func (g *graph) walk(start int64, direction string, relations map[string]bool, hops int) []reached {
	return g.walkWhere(start, direction, relations, hops, nil)
}

func (g *graph) walkWhere(start int64, direction string, relations map[string]bool, hops int, allowed func(*gedge) bool) []reached {
	out := []reached{{id: start}}
	if direction == "upstream" {
		for _, hit := range g.walkImpact(start, relations, max(0, hops)) {
			out = append(out, reached{id: hit.id, hops: hit.hops, parent: hit.path[hit.hops-1], via: hit.via, path: hit.path, redundant: hit.redundant})
		}
		return out
	}
	seen := keepSet{start: true}
	canWalk := func(from int64, e *gedge) bool {
		return (allowed == nil || allowed(e)) && (e.presence.State != presenceDormant || e.Manual) &&
			(len(relations) == 0 && e.Relation != relationMonitors || relations[e.Relation]) &&
			(direction != "downstream" || e.From == from || e.Relation == relationConnects)
	}
	for i := 0; i < len(out); i++ {
		x := out[i]
		if x.hops >= hops {
			break
		}
		for _, e := range g.adj[x.id] {
			if e.candidate || !canWalk(x.id, e) {
				continue
			}
			y := e.other(x.id)
			if seen[y] {
				continue
			}
			seen[y] = true
			out = append(out, reached{id: y, hops: x.hops + 1, parent: x.id, via: e.Relation})
		}
	}
	// A possible backend is visible as a terminal hop and cannot imply further dependencies.
	for _, x := range out {
		if x.hops >= hops {
			break
		}
		for _, e := range g.adj[x.id] {
			if y := e.other(x.id); e.candidate && !seen[y] && canWalk(x.id, e) {
				seen[y] = true
				out = append(out, reached{id: y, hops: x.hops + 1, parent: x.id, via: agentPossibleBackend})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.hops != b.hops {
			return a.hops < b.hops
		}
		if x, y := g.nodes[a.id].row.Name, g.nodes[b.id].row.Name; x != y {
			return x < y
		}
		return a.id < b.id
	})
	return out
}

func (g *graph) agentQuery(start int64, q agent.TopologyQuery, limits agentLimits, warnings []*reason) map[string]any {
	relations := make(map[string]bool, len(q.Relations))
	for _, relation := range q.Relations {
		relations[relation] = true
	}
	nodes := []map[string]any{}
	byID := map[int64]reached{}
	kept := map[int64]int{} // node id to hops
	omittedNodes := map[string]int{}
	for _, hit := range g.walk(start, q.Direction, relations, q.Hops) {
		byID[hit.id] = hit
		n := g.nodes[hit.id]
		if hit.id != start && len(q.Kinds) > 0 && !slices.Contains(q.Kinds, n.kind()) {
			continue
		}
		if len(nodes) >= limits.nodes {
			omittedNodes[n.kind()]++
			continue
		}
		path := make([]string, hit.hops+1)
		if hit.path != nil {
			for i, id := range hit.path {
				path[i] = g.displayName(g.nodes[id])
			}
		} else {
			for step := hit; ; step = byID[step.parent] {
				path[step.hops] = g.displayName(g.nodes[step.id])
				if step.hops == 0 {
					break
				}
			}
		}
		item := g.agentNode(n, q.Detail)
		if hit.redundant {
			item["redundant"] = true
		}
		item["hops"], item["path"] = hit.hops, path
		if hit.via == agentPossibleBackend {
			item["via"] = agentPossibleBackend
		}
		nodes = append(nodes, item)
		kept[hit.id] = hit.hops
	}

	var candidates []*gedge
	for id := range kept {
		for _, e := range g.adj[id] {
			if e.From != id || (q.Direction == "upstream" && !g.impactEdgeFrom(e, start)) || (e.presence.State == presenceDormant && !e.Manual) ||
				(len(relations) == 0 && e.Relation == relationMonitors) ||
				(len(relations) > 0 && !relations[e.Relation]) {
				continue
			}
			if _, ok := kept[e.To]; ok {
				candidates = append(candidates, e)
			}
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		x, y := min(kept[a.From], kept[a.To]), min(kept[b.From], kept[b.To])
		if x != y {
			return x < y
		}
		return a.ID < b.ID
	})
	count := min(len(candidates), limits.edges)
	edges, pending := []map[string]any{}, []map[string]any{}
	for _, e := range candidates[:count] {
		item := map[string]any{
			"from": g.nodes[e.From].row.Name, "to": g.nodes[e.To].row.Name,
			"relation": e.Relation, "state": e.presence.State,
		}
		if e.candidate {
			item["relation"], item["candidate"], item["label"] = agentPossibleBackend, true, "可能的后端"
		}
		if e.Manual {
			item["manual"] = true
		}
		switch e.presence.State {
		case presenceDisconnected, presencePending, presenceDormant:
			if e.LastTraffic != nil {
				item["last_traffic_at"] = e.LastTraffic
			}
		}
		if q.Detail || g.nodes[e.From].kind() == string(discover.KindMiddleware) || g.nodes[e.To].kind() == string(discover.KindMiddleware) {
			item["from_id"], item["to_id"] = e.From, e.To
		}
		if q.Detail {
			sources := make([]agentSource, 0, len(e.Sources))
			for _, s := range e.Sources {
				sources = append(sources, agentSource{Source: s.Source, Via: s.Via})
			}
			item["sources"], item["last_seen_at"] = sources, e.presence.LastSeen
		}
		if e.presence.State == presencePending {
			pending = append(pending, item)
		} else {
			edges = append(edges, item)
		}
	}
	out := map[string]any{
		"node": g.agentNode(g.nodes[start], q.Detail), "direction": q.Direction, "hops": q.Hops,
		"nodes": nodes, "edges": edges, "pending_edges": pending, "warnings": warnings,
	}
	if omittedEdges := len(candidates) - count; len(omittedNodes) > 0 || omittedEdges > 0 {
		out["omitted"] = map[string]any{"nodes": omittedNodes, "edges": omittedEdges}
		out["hint"] = "结果已按距离截断；要看被省掉的部分，用上面某个节点的 id 作为 node 继续展开，或用 kinds、relations 缩小范围"
	}
	return out
}

func (g *graph) agentOverview(warnings []*reason) map[string]any {
	const listLimit = 10
	kinds := map[string]int{}
	entries, abnormal, notOnline := []map[string]any{}, []map[string]any{}, []map[string]any{}
	omitted := map[string]int{}
	for _, id := range g.order {
		n := g.nodes[id]
		kind, name := n.kind(), g.displayName(n)
		kinds[kind]++
		if kind == string(discover.KindService) && n.row.Attrs[discover.AttrEntry] == true {
			if len(entries) < listLimit {
				entries = append(entries, map[string]any{"id": id, "name": name})
			} else {
				omitted["entries_omitted"]++
			}
		}
		switch n.status {
		case statusWarn, statusBad, statusOffline:
			if len(abnormal) < listLimit {
				code := ""
				if n.reason != nil {
					code = n.reason.Code
				}
				abnormal = append(abnormal, map[string]any{"id": id, "name": name, "kind": kind, "status": n.status, "reason_code": code})
			} else {
				omitted["abnormal_omitted"]++
			}
		}
		if n.presence.State != presenceOnline {
			if len(notOnline) < listLimit {
				notOnline = append(notOnline, map[string]any{
					"id": id, "name": name, "kind": kind, "presence": n.presence.State, "last_seen_at": n.presence.LastSeen,
				})
			} else {
				omitted["not_online_omitted"]++
			}
		}
	}
	out := map[string]any{
		"total_nodes": len(g.order), "total_edges": len(g.edges), "kinds": kinds,
		"entries": entries, "abnormal": abnormal, "not_online": notOnline, "warnings": warnings,
		"hint": "这是概览；用 node 指定节点查它的上下游",
	}
	for key, count := range omitted {
		out[key] = count
	}
	return out
}

func (g *graph) agentImpact(start int64, limit int) map[string]any {
	type item struct {
		ID             int64    `json:"id"`
		Name           string   `json:"name"`
		DisplayName    string   `json:"display_name,omitempty"`
		OwnerServiceID int64    `json:"owner_service_id,omitempty"`
		Kind           string   `json:"kind"`
		Status         string   `json:"status"`
		Hops           int      `json:"hops"`
		Via            string   `json:"via"`
		PathNames      []string `json:"path_names"`
		Stale          bool     `json:"stale"`
		Redundant      bool     `json:"redundant"`
		Presence       string   `json:"presence"`
	}
	counts := newImpactCounts()
	items := []item{}
	omitted := map[string]int{}
	for _, x := range g.impact(start) {
		n := g.nodes[x.id]
		if bucket := impactBucket(n.kind()); bucket != "" {
			counts[bucket]++
			counts["total"]++
		}
		if len(items) >= limit {
			omitted[n.kind()]++
			continue
		}
		names := make([]string, 0, len(x.path))
		for _, p := range x.path {
			names = append(names, g.displayName(g.nodes[p]))
		}
		items = append(items, item{ID: n.row.ID, Name: n.row.Name, DisplayName: g.instanceDisplayName(n), OwnerServiceID: g.ownerServiceID(n),
			Kind: n.kind(), Status: agentNodeStatus(n), Hops: x.hops, Via: x.via, PathNames: names, Stale: x.stale, Redundant: x.redundant, Presence: n.presence.State})
	}
	out := map[string]any{"node": g.agentNode(g.nodes[start], false), "counts": counts, "items": items}
	if len(omitted) > 0 {
		out["omitted"] = omitted
	}
	return out
}

// NodeNotFoundError reports that no topology node matched the requested name or ID.
type NodeNotFoundError struct{ Name, Kind string }

func (e *NodeNotFoundError) Error() string {
	if e.Kind != "" {
		return fmt.Sprintf("没有找到名为或 ID 为「%s」、类型为 %s 的节点", e.Name, e.Kind)
	}
	return fmt.Sprintf("没有找到名为或 ID 为「%s」的节点；不带 node 调用可以先看概览里有哪些节点", e.Name)
}

func (e *NodeNotFoundError) Unwrap() error {
	return &agent.UserError{Message: e.Error()}
}

// NodeCandidate is one of the nodes sharing an ambiguous name, with what tells them apart.
type NodeCandidate struct {
	ID       int64
	Kind     string
	Host     string   // the host it sits on, "" when unknown
	Presence string   // presence state
	Sources  []string // distinct, sorted
}

// AmbiguousNodeError reports that several topology nodes match the requested name.
type AmbiguousNodeError struct {
	Name       string          // as requested
	Total      int             // how many matched
	Candidates []NodeCandidate // at most agentMaxAmbiguous, sorted by kind, host, then id
}

func (e *AmbiguousNodeError) Error() string {
	return fmt.Sprintf("有 %d 个节点匹配「%s」：%s；请改用 ID，或用「名称@主机」和 kind（起点类型）缩小范围", e.Total, e.Name, candidateList(e.Candidates, e.Total))
}

func (e *AmbiguousNodeError) Unwrap() error {
	return &agent.UserError{Message: e.Error()}
}

// NodeHostUnknownError reports that a "name@host" query found nodes of that name whose host is
// unknown or conflicting, and none confirmed on that host: the node may well be there, so this is
// no evidence that it is missing.
type NodeHostUnknownError struct {
	Name       string          // the name part
	Host       string          // the host part
	Total      int             // how many nodes of that name have an unknown host
	Candidates []NodeCandidate // at most agentMaxAmbiguous, sorted like AmbiguousNodeError's
}

func (e *NodeHostUnknownError) Error() string {
	return fmt.Sprintf("无法确认「%s」是否在主机「%s」上：有 %d 个同名节点归属未知：%s；请改用 ID 查看", e.Name, e.Host, e.Total, candidateList(e.Candidates, e.Total))
}

func (e *NodeHostUnknownError) Unwrap() error {
	return &agent.UserError{Message: e.Error()}
}

// candidateList is the one-line listing both errors show, noting how many matched when cut short.
func candidateList(candidates []NodeCandidate, total int) string {
	list := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		host := "主机未知"
		if candidate.Host != "" {
			host = "主机 " + candidate.Host
		}
		presence := candidate.Presence
		if presence == "" {
			presence = presenceUnknown
		}
		sources := ""
		if len(candidate.Sources) > 0 {
			sources = "，来源 " + strings.Join(candidate.Sources, "+")
		}
		list = append(list, fmt.Sprintf("ID %d（%s，%s，%s%s）", candidate.ID, candidate.Kind, host, presence, sources))
	}
	summary := strings.Join(list, "、")
	if total > len(candidates) {
		summary += fmt.Sprintf("等，共 %d 个", total)
	}
	return summary
}

// agentGraph resolves the starting node before collapsing containers for the ordinary walk.
func (m *Module) agentGraph(ctx context.Context, user auth.User, node, kind string, showContainers bool) (*graph, []*reason, int64, error) {
	if !user.Can("viewer") {
		return nil, nil, 0, &agent.UserError{Message: "没有权限查看拓扑"}
	}
	node = strings.TrimSpace(node)
	fold := kind != string(discover.KindInterface)
	g, snap, warnings, data, err := m.loadGraph(ctx, fold, node != "")
	if err != nil {
		return nil, nil, 0, err
	}
	if node == "" {
		return g, warnings, 0, nil
	}
	id, err := g.resolveNode(node, kind)
	if err != nil {
		return nil, nil, 0, err
	}
	if !showContainers && g.nodes[id].kind() != string(discover.KindContainer) &&
		slices.ContainsFunc(snap.nodes, func(n nodeRow) bool { return n.Kind == string(discover.KindContainer) && n.OwnerID != 0 }) {
		g = m.presentGraph(snap, data, fold, false)
	}
	return g, warnings, id, nil
}

// resolveNode finds the node a query names: a node id, an exact name (case-insensitive), or, for a
// name no node of the requested kind has, "name@host" picking a node of that name on that host.
// If matching nodes have an unknown host and none is confirmed there, it reports NodeHostUnknownError.
func (g *graph) resolveNode(node, kind string) (int64, error) {
	// An id wins over a name; a node may well be named "443", so a number that is no id falls through.
	if n, err := strconv.ParseInt(node, 10, 64); err == nil {
		if id := g.visible(n); g.nodes[id] != nil {
			if kind != "" && g.nodes[id].kind() != kind {
				return 0, &NodeNotFoundError{Name: node, Kind: kind}
			}
			return id, nil
		}
	}
	var found []*gnode
	for _, id := range g.order {
		n := g.nodes[id]
		if (kind == "" || n.kind() == kind) && strings.EqualFold(n.row.Name, node) {
			found = append(found, n)
		}
	}
	// A label shown by the console is also usable in a follow-up. Original names keep priority.
	if len(found) == 0 && strings.Contains(node, " · ") {
		for _, id := range g.order {
			n := g.nodes[id]
			if (kind == "" || n.kind() == kind) && strings.EqualFold(g.instanceDisplayName(n), node) {
				found = append(found, n)
			}
		}
	}
	if i := strings.LastIndexByte(node, '@'); len(found) == 0 && i > 0 && i < len(node)-1 {
		name, host := strings.TrimSpace(node[:i]), strings.TrimSpace(node[i+1:])
		var unknown []*gnode
		for _, id := range g.order {
			n := g.nodes[id]
			if (kind != "" && n.kind() != kind) || !strings.EqualFold(n.row.Name, name) {
				continue
			}
			if h := g.hostOf(id); h == nil {
				unknown = append(unknown, n)
			} else if strings.EqualFold(h.row.Name, host) {
				found = append(found, n)
			}
		}
		if len(found) == 0 && len(unknown) > 0 {
			return 0, &NodeHostUnknownError{
				Name: name, Host: host, Total: len(unknown), Candidates: g.candidates(unknown),
			}
		}
	}
	switch len(found) {
	case 0:
		return 0, &NodeNotFoundError{Name: node, Kind: kind}
	case 1:
		return found[0].row.ID, nil
	default:
		return 0, &AmbiguousNodeError{Name: node, Total: len(found), Candidates: g.candidates(found)}
	}
}

// candidates describes found for the model: sorted by kind, host, then id, at most agentMaxAmbiguous.
func (g *graph) candidates(found []*gnode) []NodeCandidate {
	candidates := make([]NodeCandidate, 0, len(found))
	for _, n := range found {
		sources := slices.Clone(n.sources)
		slices.Sort(sources)
		candidate := NodeCandidate{
			ID: n.row.ID, Kind: n.kind(), Presence: n.presence.State, Sources: slices.Compact(sources),
		}
		if host := g.hostOf(n.row.ID); host != nil {
			candidate.Host = host.row.Name
		}
		candidates = append(candidates, candidate)
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.Host != b.Host {
			return a.Host < b.Host
		}
		return a.ID < b.ID
	})
	return candidates[:min(len(candidates), agentMaxAmbiguous)]
}

// hostOf is the host a node sits on: first by ownership, else the only host it runs on, directly
// or in a container. nil when neither says.
func (g *graph) hostOf(id int64) *gnode {
	if host := g.ownerHost(id); host != nil {
		return host
	}
	var host *gnode
	for _, e := range g.adj[id] {
		if e.From != id || e.Relation != relationRunsOn {
			continue
		}
		n := g.nodes[e.To]
		if n != nil && n.kind() == string(discover.KindContainer) {
			n = g.ownerHost(e.To)
		}
		if n == nil || n.kind() != string(discover.KindHost) {
			continue
		}
		if host != nil && host != n {
			return nil
		}
		host = n
	}
	return host
}

func (g *graph) ownerHost(id int64) *gnode {
	for owner, hops := g.nodes[id].row.OwnerID, 0; owner != 0 && owner != id && hops < 8; hops++ {
		if n := g.nodes[owner]; n != nil {
			if n.kind() == string(discover.KindHost) {
				return n
			}
			owner = n.row.OwnerID
		} else {
			owner = g.folded[owner]
		}
	}
	return nil
}
