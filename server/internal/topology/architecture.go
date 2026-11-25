package topology

import (
	"cmp"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/topology/catalog"
	"picus/internal/topology/discover"
)

// The architecture view: the whole system as one diagram, by responsibility rather than by machine
// (docs/设计/架构视图.md). Instances of the same component are one box; links between boxes add up
// the calls between their instances. It is drawn from the same graph as /topology/graph.
//
//	GET /api/v1/topology/architecture?app=<application id>   -> ArchView
//
// app limits the view to one application (business system), like the graph's filter.

// Tier keys, top to bottom. Every component is in exactly one tier.
const (
	TierEntry         = "entry"         // users and entry points: applications' ways in
	TierAccess        = "access"        // proxies and gateways (catalog trait service_entry or icon proxy)
	TierApp           = "app"           // services, workloads and processes, grouped by application
	TierMiddleware    = "middleware"    // queues, caches, coordination, search, workflow, other middleware
	TierData          = "data"          // databases, document stores, object and file storage
	TierObservability = "observability" // monitoring and collection components
	TierInfra         = "infra"         // hosts and clusters, one compact row
)

// TierOrder is the drawing order.
var TierOrder = []string{TierEntry, TierAccess, TierApp, TierMiddleware, TierData, TierObservability, TierInfra}

// ArchView is the response of /topology/architecture.
type ArchView struct {
	App   *ArchApp   `json:"app,omitempty"` // the application filter, when given
	Tiers []ArchTier `json:"tiers"`         // in TierOrder; tiers without components are left out
	Links []ArchLink `json:"links"`
}

type ArchApp struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// ArchTier is one horizontal band.
type ArchTier struct {
	Key    string      `json:"key"`
	Groups []ArchGroup `json:"groups"`
}

// ArchGroup is a box inside a tier. In TierApp there is one group per application (plus one with an
// empty Title for services that belong to none); every other tier has a single group with an empty Title.
type ArchGroup struct {
	Key        string          `json:"key"`
	Title      string          `json:"title"`
	AppID      int64           `json:"app_id,omitempty"`
	Components []ArchComponent `json:"components"`
}

// ArchComponent is one box: every instance of one component kind (a catalog family such as redis,
// or one named service). Status is the worst of its instances (ok, warn, bad, unknown).
type ArchComponent struct {
	Key       string   `json:"key"`    // stable: "family:<family>" for catalog families, "service:<appID>:<name>" in TierApp
	Name      string   `json:"name"`   // display name: catalog display or service name
	Kind      string   `json:"kind"`   // node kind of its instances
	Family    string   `json:"family"` // catalog family; empty for services
	Icon      string   `json:"icon"`   // catalog icon; empty for services
	Instances int      `json:"instances"`
	Hosts     []string `json:"hosts"` // host names its instances run on, sorted, at most 8
	Status    string   `json:"status"`
	NodeIDs   []int64  `json:"node_ids"` // the graph nodes it stands for, so the console can focus them
}

// ArchLink is the calls between two components, summed over their instances' edges.
type ArchLink struct {
	From   string   `json:"from"` // ArchComponent.Key
	To     string   `json:"to"`
	Edges  int      `json:"edges"`         // graph edges it stands for
	RPS    *float64 `json:"rps,omitempty"` // summed request rate when the edges carry one; omitted otherwise
	Status string   `json:"status"`        // worst of the edges: ok, warn, bad
}

// TierOf places a component by its node kind and catalog data. This is the product rule; keep it here.
func TierOf(kind, icon string, traits []string) string {
	switch kind {
	case "application":
		return TierEntry
	case "host", "cluster", "network_device":
		return TierInfra
	case "service", "workload", "process", "container":
		return TierApp
	}
	if slices.Contains(traits, "service_entry") || icon == "proxy" {
		return TierAccess
	}
	switch icon {
	case "database", "document-db", "storage":
		return TierData
	case "monitoring":
		return TierObservability
	}
	return TierMiddleware
}

func (m *Module) architectureHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	appID, ok := optionalID(w, r.URL.Query().Get("app"), "应用")
	if !ok {
		return
	}
	g, _, _, _, err := m.loadGraph(r.Context(), true, false)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	var app *ArchApp
	var keep keepSet
	if appID != 0 {
		n := g.nodes[appID]
		if n == nil || n.kind() != string(discover.KindApplication) {
			httpapi.WriteErrorCode(w, http.StatusNotFound, "topology.app_not_found", "应用不存在")
			return
		}
		app = &ArchApp{ID: appID, Name: n.row.Name}
		keep = g.application(appID)
	}
	view := buildArchitecture(g, keep)
	view.App = app
	httpapi.WriteJSON(w, http.StatusOK, view)
}

// buildArchitecture turns the graph (already limited to keep, nil = all) into the view:
//   - nodes that are stale, offline (presence not online) or interfaces are left out;
//   - middleware, data, access and observability nodes are grouped by catalog family; services by name;
//     hosts and clusters each stay one component;
//   - TierApp groups by application membership (g.application); a service in several applications
//     appears in each of them;
//   - links come from call/depends_on edges between kept nodes (not runs_on, belongs_to, monitors),
//     summed per card pair, self-links dropped. Two TierApp cards must be in the same group;
//   - order: tiers by TierOrder, groups by title, components by status (bad, warn first) then name.
func buildArchitecture(g *graph, keep keepSet) ArchView {
	view := ArchView{Tiers: []ArchTier{}, Links: []ArchLink{}}
	visible := func(n *gnode) bool {
		return !n.stale && n.presence.State == presenceOnline
	}
	var nodeIDs []int64
	memberships := map[int64][]int64{}
	for _, id := range g.order {
		n := g.nodes[id]
		if (keep != nil && !keep[id]) || !visible(n) || n.kind() == string(discover.KindInterface) {
			continue
		}
		nodeIDs = append(nodeIDs, id)
		if n.kind() == string(discover.KindApplication) {
			for memberID := range g.application(id) {
				memberships[memberID] = append(memberships[memberID], id)
			}
		}
	}

	components := catalog.Active()
	families := map[string]catalog.Family{}
	for _, f := range components.Families() {
		families[f.Family] = f
	}
	severity := map[string]int{statusOK: 0, statusUnknown: 1, statusWarn: 2, statusBad: 3}
	hostsOf := func(id int64) []string {
		var hosts []string
		seen := keepSet{id: true}
		queue := []int64{id}
		for len(queue) > 0 {
			current := queue[0]
			queue = queue[1:]
			n := g.nodes[current]
			if n.kind() == string(discover.KindHost) {
				if visible(n) {
					hosts = append(hosts, n.row.Name)
				}
				continue
			}
			if host := g.ownerHost(current); host != nil && visible(host) {
				hosts = append(hosts, host.row.Name)
			}
			for _, e := range g.adj[current] {
				if e.From == current && e.Relation == relationRunsOn && !e.Stale && !seen[e.To] && g.nodes[e.To] != nil {
					seen[e.To] = true
					queue = append(queue, e.To)
				}
			}
		}
		return hosts
	}

	type group struct {
		view       ArchGroup
		components map[string]*ArchComponent
	}
	type card struct {
		key   string
		appID int64
	}
	type nodeCards struct {
		inAppTier bool
		cards     []card
	}
	byTier := map[string]map[int64]*group{}
	cardsByNode := map[int64]nodeCards{}
	for _, id := range nodeIDs {
		n := g.nodes[id]
		kind, name := n.kind(), n.row.Name
		subtype, _ := n.row.Attrs[discover.AttrSubtype].(string)
		family := families[components.RoleFamily(strings.ToLower(subtype))]
		tier := TierOf(kind, family.Icon, family.Traits)
		component := ArchComponent{Key: kind + ":" + strconv.FormatInt(id, 10), Name: name, Kind: kind, Hosts: []string{}}
		switch tier {
		case TierApp, TierEntry, TierInfra:
		default:
			if family.Family != "" {
				component.Key, component.Name = "family:"+family.Family, family.Display
				component.Family, component.Icon = family.Family, family.Icon
			}
		}
		status := n.status
		switch status {
		case statusOffline:
			status = statusBad
		case statusIdle:
			status = statusOK
		default:
			if _, ok := severity[status]; !ok {
				status = statusUnknown
			}
		}

		appIDs := []int64{0}
		if tier == TierApp && len(memberships[id]) > 0 {
			appIDs = memberships[id]
		}
		groups := byTier[tier]
		if groups == nil {
			groups = map[int64]*group{}
			byTier[tier] = groups
		}
		hosts := hostsOf(id)
		refs := nodeCards{inAppTier: tier == TierApp, cards: make([]card, 0, len(appIDs))}
		for _, appID := range appIDs {
			if refs.inAppTier {
				component.Key = "service:" + strconv.FormatInt(appID, 10) + ":" + name
			}
			refs.cards = append(refs.cards, card{key: component.Key, appID: appID})
			grp := groups[appID]
			if grp == nil {
				grp = &group{view: ArchGroup{Key: tier}, components: map[string]*ArchComponent{}}
				if appID != 0 {
					grp.view = ArchGroup{Key: "app:" + strconv.FormatInt(appID, 10), Title: g.nodes[appID].row.Name, AppID: appID}
				}
				groups[appID] = grp
			}
			c := grp.components[component.Key]
			if c == nil {
				initial := component
				initial.Status = status
				c = &initial
				grp.components[c.Key] = c
			}
			c.Instances++
			c.NodeIDs = append(c.NodeIDs, id)
			c.Hosts = append(c.Hosts, hosts...)
			if severity[status] > severity[c.Status] {
				c.Status = status
			}
		}
		cardsByNode[id] = refs
	}

	for _, tier := range TierOrder {
		groups := byTier[tier]
		if len(groups) == 0 {
			continue
		}
		out := ArchTier{Key: tier, Groups: make([]ArchGroup, 0, len(groups))}
		for _, grp := range groups {
			for _, c := range grp.components {
				slices.Sort(c.Hosts)
				c.Hosts = slices.Compact(c.Hosts)
				c.Hosts = c.Hosts[:min(8, len(c.Hosts))]
				grp.view.Components = append(grp.view.Components, *c)
			}
			slices.SortFunc(grp.view.Components, func(a, b ArchComponent) int {
				return cmp.Or(cmp.Compare(severity[b.Status], severity[a.Status]), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Key, b.Key))
			})
			out.Groups = append(out.Groups, grp.view)
		}
		slices.SortFunc(out.Groups, func(a, b ArchGroup) int {
			return cmp.Or(cmp.Compare(a.Title, b.Title), cmp.Compare(a.AppID, b.AppID))
		})
		view.Tiers = append(view.Tiers, out)
	}

	type componentPair struct{ from, to string }
	links := map[componentPair]*ArchLink{}
	for _, e := range g.edges {
		if e.Relation != relationCalls && e.Relation != relationDependsOn {
			continue
		}
		from, to := cardsByNode[e.From], cardsByNode[e.To]
		if len(from.cards) == 0 || len(to.cards) == 0 {
			continue
		}
		var total, failed float64
		var measured bool
		for _, source := range e.Sources {
			if source.Stale || source.row == nil || source.Source != string(discover.SourceTraces) {
				continue
			}
			detail := source.row.Detail
			// Tempo parent-child observations establish a call without measuring its rate.
			if detail["via"] == "trace_parent" {
				continue
			}
			if rate, ok := detail["rate"].(float64); ok {
				failure, _ := detail["failed_rate"].(float64)
				total, failed, measured = total+rate, failed+failure, true
			}
		}
		status := statusOK
		if e.presence.State == presenceDisconnected || e.presence.State == presenceKnownOffline {
			status = statusBad
		} else if total > 0 {
			status = tone(failed/total, failedWarn, failedBad)
		}
		for _, source := range from.cards {
			for _, target := range to.cards {
				if source.key == target.key || (from.inAppTier && to.inAppTier && source.appID != target.appID) {
					continue
				}
				pair := componentPair{source.key, target.key}
				link := links[pair]
				if link == nil {
					link = &ArchLink{From: source.key, To: target.key, Status: statusOK}
					links[pair] = link
				}
				link.Edges++
				if measured {
					if link.RPS == nil {
						link.RPS = new(float64)
					}
					*link.RPS += total
				}
				if severity[status] > severity[link.Status] {
					link.Status = status
				}
			}
		}
	}
	for _, link := range links {
		view.Links = append(view.Links, *link)
	}
	slices.SortFunc(view.Links, func(a, b ArchLink) int {
		return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To))
	})
	return view
}
