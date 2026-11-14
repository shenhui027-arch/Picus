package topology

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"

	"picus/internal/incidents"
	"picus/internal/telemetry"
	"picus/internal/topology/discover"
)

// What the resource pages read of the graph (package assets). It is the graph the console draws,
// folded the same way and judged the same way, loaded once per request and then asked about one
// asset: what runs on a host, the middleware instances, which nodes an incident names.

// Liveness of a middleware instance.
const (
	LivenessUp      = "up"
	LivenessDown    = "down"
	LivenessUnknown = "unknown"

	// Reasons of an unknown liveness that the port check does not have.
	LivenessNoHost = "no_host" // known only from traces: no source says which machine it listens on
	LivenessNotTCP = "not_tcp" // the port check only reads TCP listeners
)

// AssetNode is a node as the resource pages show it.
type AssetNode struct {
	ID      int64   `json:"id"`
	Kind    string  `json:"kind"`
	Name    string  `json:"name"`
	Subtype string  `json:"subtype"`
	Status  string  `json:"status"`
	Reason  *reason `json:"reason"`
	Stale   bool    `json:"stale"`
	// DeviceID is the id in package devices of a host running an Edge, else 0.
	DeviceID int64 `json:"device_id,omitempty"`
}

// AssetRelation is one edge of an asset and the node at its other end.
type AssetRelation struct {
	Node      AssetNode `json:"node"`
	Relation  string    `json:"relation"`
	Direction string    `json:"direction"` // "in": the node points at the asset; "out": the asset points at it
	Stale     bool      `json:"stale"`
	// Via is how the edge's first source knows it ("listen", "trace", ...), "" when it does not say.
	Via        string     `json:"via"`
	LastSeenAt *time.Time `json:"last_seen_at"` // nil for a manual edge
}

// MiddlewareInstance is a database or middleware node with where it runs and who depends on it.
type MiddlewareInstance struct {
	AssetNode
	// Address, Protocol, Port and Process describe the listening socket an Edge found it by; they
	// are "" and 0 for an instance known only from traces.
	Address  string `json:"address"`
	Protocol string `json:"protocol"`
	Port     int    `json:"port"`
	Process  string `json:"process"`
	// Host is the machine it runs on (its runs_on edge), nil when no source says.
	Host *AssetNode `json:"host"`
	// Dependents are the nodes with a depends_on edge to it, by name.
	Dependents []AssetNode `json:"dependents"`
	// Liveness is LivenessUp, LivenessDown or LivenessUnknown, from telemetry.PortChecker on the
	// host and port: "ok" is up; "fail" is down, except that a listener bound to loopback only is
	// up with the reason kept; "unknown" keeps its reason. Without a host it is unknown with
	// LivenessNoHost, on a protocol other than tcp with LivenessNotTCP.
	Liveness       string     `json:"liveness"`
	LivenessReason string     `json:"liveness_reason"`
	Sources        []string   `json:"sources"`
	LastSeenAt     *time.Time `json:"last_seen_at"`
}

// Assets is one reading of the graph for the resource pages.
type Assets struct {
	g       *graph
	aliases []aliasRow // of every node, for IncidentNodes
	// check is telemetry.PortChecker over what the Edges last reported.
	check func(host string, port int) (state, reason string)
}

// Assets loads the graph as the console shows it by default (interfaces and containers folded),
// every alias, and the Edges' listening sockets (HostSockets; a failure there is logged and only
// leaves the liveness unknown).
func (m *Module) Assets(ctx context.Context) (*Assets, error) {
	g, _, _, _, err := m.loadGraph(ctx, true, false)
	if err != nil {
		return nil, err
	}
	aliases, err := m.store.aliases(ctx, nil)
	if err != nil {
		return nil, err
	}
	hosts, err := m.HostSockets(ctx)
	if err != nil {
		m.log.Warn("load host sockets for assets", "error", err)
	}
	return &Assets{g: g, aliases: aliases, check: telemetry.PortChecker(hosts, err)}, nil
}

// Now is the database time the graph was read at.
func (a *Assets) Now() time.Time { return a.g.now }

// Node returns the node with this id as shown (a folded interface shows as its owner).
func (a *Assets) Node(id int64) (AssetNode, bool) {
	id = a.g.visible(id)
	n := a.g.nodes[id]
	if n == nil {
		return AssetNode{}, false
	}
	v := presentNode(n)
	return AssetNode{
		ID: v.ID, Kind: v.Kind, Name: v.Name, Subtype: v.Subtype,
		Status: v.Status, Reason: v.Reason, Stale: v.Stale,
		DeviceID: attrInt(n.row.Attrs, discover.AttrDeviceID),
	}, true
}

// HostNode returns the host node of the device with this id.
func (a *Assets) HostNode(deviceID int64) (AssetNode, bool) {
	for _, id := range a.g.order {
		n := a.g.nodes[id]
		if n.kind() == string(discover.KindHost) && attrInt(n.row.Attrs, discover.AttrDeviceID) == deviceID {
			return a.Node(id)
		}
	}
	return AssetNode{}, false
}

// Relations returns every edge touching the node, in the graph's edge order.
func (a *Assets) Relations(id int64) []AssetRelation {
	items := []AssetRelation{}
	for _, e := range a.g.adj[id] {
		node, _ := a.Node(e.other(id))
		direction := "out"
		if e.To == id {
			direction = "in"
		}
		via := ""
		if len(e.Sources) > 0 {
			via = e.Sources[0].Via
		}
		items = append(items, AssetRelation{
			Node: node, Relation: e.Relation, Direction: direction,
			Stale: e.Stale, Via: via, LastSeenAt: e.LastSeen,
		})
	}
	return items
}

// Middleware returns every middleware node, by name and then id.
func (a *Assets) Middleware() []MiddlewareInstance {
	items := []MiddlewareInstance{}
	for _, id := range a.g.order {
		if instance, ok := a.MiddlewareByID(id); ok {
			items = append(items, instance)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Name != items[j].Name {
			return items[i].Name < items[j].Name
		}
		return items[i].ID < items[j].ID
	})
	return items
}

// MiddlewareByID returns one middleware node.
func (a *Assets) MiddlewareByID(id int64) (MiddlewareInstance, bool) {
	n := a.g.nodes[id]
	if n == nil || n.kind() != string(discover.KindMiddleware) {
		return MiddlewareInstance{}, false
	}
	node, _ := a.Node(id)
	instance := MiddlewareInstance{
		AssetNode: node, Dependents: []AssetNode{}, Liveness: LivenessUnknown,
		Sources: n.sources, LastSeenAt: n.lastSeen,
	}
	instance.Address, _ = n.row.Attrs[discover.AttrAddress].(string)
	if n.row.OwnerID != 0 {
		if protocol, raw, ok := strings.Cut(n.row.Key, "/"); ok && protocol != "" {
			if port, err := strconv.Atoi(raw); err == nil {
				instance.Protocol, instance.Port = protocol, port
			}
		}
	}
	seen := map[int64]bool{}
	for _, e := range a.g.adj[id] {
		switch {
		case e.From == id && e.Relation == relationRunsOn && instance.Host == nil:
			host, _ := a.Node(e.To)
			if host.Kind == string(discover.KindHost) {
				instance.Host = &host
				for _, source := range e.Sources {
					if process, _ := source.row.Detail["process"].(string); process != "" {
						instance.Process = process
						break
					}
				}
			}
		case e.To == id && e.Relation == relationDependsOn && !seen[e.From]:
			dependent, _ := a.Node(e.From)
			instance.Dependents = append(instance.Dependents, dependent)
			seen[e.From] = true
		}
	}
	sort.SliceStable(instance.Dependents, func(i, j int) bool {
		return instance.Dependents[i].Name < instance.Dependents[j].Name
	})
	switch {
	case instance.Host == nil:
		instance.LivenessReason = LivenessNoHost
	case instance.Protocol != "tcp":
		instance.LivenessReason = LivenessNotTCP
	default:
		state, reason := a.check(instance.Host.Name, instance.Port)
		instance.LivenessReason = reason
		switch state {
		case "ok":
			instance.Liveness = LivenessUp
		case "fail":
			instance.Liveness = LivenessDown
			if reason == "loopback_only" {
				instance.Liveness = LivenessUp
			}
		}
	}
	return instance, true
}

// IncidentNodes returns the ids of the nodes an incident names (graph.matchIncident), ascending.
func (a *Assets) IncidentNodes(inc incidents.Incident) []int64 {
	return a.g.matchIncident(inc.Service, inc.Labels, a.aliases)
}
