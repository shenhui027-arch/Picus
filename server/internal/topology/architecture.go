package topology

import (
	"net/http"
	"slices"

	"picus/internal/auth"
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
	Key       string   `json:"key"`    // stable: "family:<family>" for middleware, "service:<name>" for services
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
	// TODO(codex): parse app like graphHandler (optionalID, 404 topology.app_not_found), load the
	// graph with m.loadGraph exactly as graphHandler does by default, then write buildArchitecture.
}

// buildArchitecture turns the graph (already limited to keep, nil = all) into the view:
//   - nodes that are stale, offline (presence not online) or interfaces are left out;
//   - middleware, data, access and observability nodes are grouped by catalog family; services by name;
//     hosts and clusters each stay one component;
//   - TierApp groups by application membership (g.application); a service in several applications
//     appears in each of them;
//   - links come from call/depends_on edges between kept nodes (not runs_on, belongs_to, monitors),
//     summed per component pair, self-links dropped;
//   - order: tiers by TierOrder, groups by title, components by status (bad, warn first) then name.
func buildArchitecture(g *graph, keep keepSet) ArchView {
	return ArchView{Tiers: []ArchTier{}, Links: []ArchLink{}} // TODO(codex)
}
