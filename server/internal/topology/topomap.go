package topology

import (
	"net/http"

	"picus/internal/auth"
)

// The component map: one model behind the flow (链路) and architecture (架构) views, and the
// component layer of the deployment (部署) view (docs/设计/拓扑三视图重设计.md §5.3).
//
//	GET /api/v1/topology/map?app=<system id>   -> MapView
//
// A component is a service (by namespace, environment and name) or a logical unit of middleware
// (units.go). Links are the calls, dependencies and TCP connections between components, with the
// strongest evidence kept. Read-only over the existing graph; nothing is stored.

type MapView struct {
	Systems    []MapSystem    `json:"systems"`
	Components []MapComponent `json:"components"`
	Links      []MapLink      `json:"links"`
	Orphans    []MapOrphan    `json:"orphans"`  // components with no link at all
	Coverage   MapCoverage    `json:"coverage"` // components with health data / all
	Hosts      []MapHost      `json:"hosts"`    // a fixed order for the deployment view
}

// MapSystem is a business system: an application node, or derived (B4) from an entry service and
// the weakly connected part of the call graph it reaches.
type MapSystem struct {
	ID       string   `json:"id"` // "app:<id>" or "derived:<entry component key>"
	Name     string   `json:"name"`
	Derived  bool     `json:"derived"`
	EntryIDs []string `json:"entry_ids"` // component keys
}

// Component kinds, tiers, roles and statuses.
const (
	MapKindService    = "service"
	MapKindMiddleware = "middleware"
	MapKindExternal   = "external"
	MapKindWorkload   = "workload"

	MapTierAccess        = "access"
	MapTierApp           = "app"
	MapTierMiddleware    = "middleware"
	MapTierData          = "data"
	MapTierObservability = "observability"

	MapRoleEntry   = "entry"
	MapRoleGateway = "gateway"
	MapRoleShared  = "shared"
)

type MapComponent struct {
	Key       string   `json:"key"` // "service:<ns>/<env>/<name>" or "unit:<smallest instance id>"
	Name      string   `json:"name"`
	Kind      string   `json:"kind"`
	Family    string   `json:"family"`
	Abbr      string   `json:"abbr"`
	Tier      string   `json:"tier"`
	Role      string   `json:"role"`       // entry | gateway | shared | ""
	SystemIDs []string `json:"system_ids"` // empty: shared by several systems (or none)
	Depth     int      `json:"depth"`      // longest path from an entry, after breaking cycles
	Instances int      `json:"instances"`
	Topology  string   `json:"topology"` // unit shape code: single | primary_replica | cluster | split (e.g. FE+CN)
	HostIDs   []int64  `json:"host_ids"`
	NodeIDs   []int64  `json:"node_ids"`
	Status    string   `json:"status"` // ok | warn | bad | unknown
	Reason    *reason  `json:"reason,omitempty"`
}

// Link modes and evidence, strongest evidence first.
const (
	MapModeSync  = "sync"
	MapModeAsync = "async" // messaging: From is the producer side of the data flow

	MapEvidenceManual   = "manual"
	MapEvidenceTrace    = "trace"
	MapEvidenceDeclared = "declared"
	MapEvidenceTCP      = "tcp"
)

type MapLink struct {
	From     string   `json:"from"`
	To       string   `json:"to"`
	Mode     string   `json:"mode"`
	Evidence string   `json:"evidence"`
	Protocol string   `json:"protocol"` // from the target family and port, e.g. mysql, kafka, http
	Port     int      `json:"port,omitempty"`
	RPS      *float64 `json:"rps,omitempty"`
	ErrRate  *float64 `json:"err_rate,omitempty"`
	P95Ms    *float64 `json:"p95_ms,omitempty"`
	Status   string   `json:"status"`
	EdgeIDs  []string `json:"edge_ids"` // the /topology/graph edges it stands for
}

// Orphan reasons.
const (
	OrphanNoTraffic      = "no_traffic"      // traced, but no call seen in the window
	OrphanNotTraced      = "not_traced"      // found by Edge only, no trace or TCP evidence
	OrphanInfraOnly      = "infra_only"      // monitoring, exporters, collectors
	OrphanUnresolvedPeer = "unresolved_peer" // a trace peer that matched no instance
)

type MapOrphan struct {
	Key    string `json:"key"`
	Reason string `json:"reason"`
}

type MapCoverage struct {
	WithHealth int `json:"with_health"`
	Total      int `json:"total"`
}

type MapHost struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func (m *Module) mapHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	// TODO(codex): app filter like graphHandler (404 topology.app_not_found); loadGraph as the
	// graph's default; write buildMap.
}

// buildMap derives the component map from the graph (keep limits it; nil = all). Steps, each a
// separate function with its own tests:
//  1. units: buildUnits (units.go) for middleware; services keyed by namespace/env/name;
//  2. links: calls, depends_on and talks_to between components, strongest evidence, self-links dropped;
//     messaging targets give async links in data-flow direction;
//  3. systems: application nodes, else derived from entry services (B4); middleware used by
//     several systems is shared (SystemIDs empty, Role shared);
//  4. tier from the catalog family's Tier (empty: middleware); services app; exporters and
//     collectors observability; role entry from AttrEntry, gateway for proxy families;
//  5. depth: longest path from entries after breaking cycles deterministically;
//  6. orphans and coverage; hosts in name order.
//
// Output order is deterministic (sorted keys) so the console layout is stable.
func buildMap(g *graph, keep keepSet) MapView {
	return MapView{Systems: []MapSystem{}, Components: []MapComponent{}, Links: []MapLink{}, Orphans: []MapOrphan{}, Hosts: []MapHost{}} // TODO(codex)
}
