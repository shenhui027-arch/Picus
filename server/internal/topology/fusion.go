package topology

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"picus/internal/incidents"
	"picus/internal/topology/discover"
)

// The view fault groups read (package incidents, fusion.go): which node an incident's object is and
// how two sets of nodes relate. It is the stored graph only, with containers and interfaces kept
// apart from their hosts. Presence helps resolve ambiguous names. A view is reused for fusionTTL,
// as an alert storm opens many incidents within seconds, and remembers what it was asked.

const fusionTTL = 30 * time.Second

type fusionCache struct {
	mu    sync.Mutex
	view  *fusionView
	built time.Time
}

// FusionView returns the topology as fault groups read it. The database is read without the cache's
// lock held, so a slow read never holds up the callers that a fresh view would serve; two callers
// finding the view stale at once may both read it.
func (m *Module) FusionView(ctx context.Context) (incidents.TopologyView, error) {
	m.fusion.mu.Lock()
	view, built := m.fusion.view, m.fusion.built
	m.fusion.mu.Unlock()
	if view != nil && time.Since(built) < fusionTTL {
		return view, nil
	}
	snap, err := m.store.load(ctx)
	if err != nil {
		return nil, err
	}
	aliases, err := m.store.aliases(ctx, nil)
	if err != nil {
		return nil, err
	}
	g := build(snap, m.staleAfterFor, true, true)
	g.present(snap, m.health(snap, nil))
	view = newFusionView(g, aliases)
	view.log = m.log
	m.fusion.mu.Lock()
	m.fusion.view, m.fusion.built = view, time.Now()
	m.fusion.mu.Unlock()
	return view, nil
}

// maxMemo is how many answers a view remembers of each kind; past it, it starts over.
const maxMemo = 50000

type fusionView struct {
	g       *graph
	aliases []aliasRow
	log     *slog.Logger
	// dependents counts, per node, the nodes that call or depend on it.
	dependents map[int64]int

	mu      sync.Mutex
	located map[string][]int64
	links   map[string]incidents.Link
	entries map[string][]incidents.ImpactEntry
}

func newFusionView(g *graph, aliases []aliasRow) *fusionView {
	v := &fusionView{g: g, aliases: aliases, dependents: map[int64]int{}}
	seen := map[[2]int64]bool{}
	for _, id := range g.order {
		for _, e := range g.adj[id] {
			if e.To != id || !trafficRelation(e.Relation) || e.excluded() || seen[[2]int64{e.From, e.To}] {
				continue
			}
			seen[[2]int64{e.From, e.To}] = true
			v.dependents[id]++
		}
	}
	return v
}

// Locate finds the node that is the object itself, not everything the alert's labels mention: an
// alert about a pod carries its node and its scraping instance too, and two unrelated pods on one
// node are not one fault because of that. Pods are not located: the stored graph does not hold
// them, so their relations are unknown rather than guessed.
func (v *fusionView) Locate(kind, name string, scope incidents.Scope) []int64 {
	key := kind + "\x00" + name + "\x00" + scope.Cluster + "\x00" + scope.Namespace + "\x00" + scope.ServiceNamespace + "\x00" + scope.Environment
	v.mu.Lock()
	found, ok := v.located[key]
	v.mu.Unlock()
	if ok {
		return found
	}
	lower := func(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
	found = v.locate(kind, lower(name), incidents.Scope{
		Cluster:          lower(scope.Cluster),
		Namespace:        lower(scope.Namespace),
		ServiceNamespace: lower(scope.ServiceNamespace),
		Environment:      lower(scope.Environment),
	})
	v.mu.Lock()
	if v.located == nil || len(v.located) >= maxMemo {
		v.located = map[string][]int64{}
	}
	v.located[key] = found
	v.mu.Unlock()
	return found
}

func (v *fusionView) locate(kind, name string, scope incidents.Scope) []int64 {
	if name == "" {
		return nil
	}
	switch kind {
	case incidents.ObjectWorkload:
		found := v.byName(name, func(n *gnode) bool {
			cluster, _ := n.row.Attrs[discover.AttrKubeCluster].(string)
			return n.kind() == string(discover.KindWorkload) && sameNamespace(n, discover.AttrKubeNamespace, scope.Namespace) &&
				(scope.Cluster == "" || strings.EqualFold(cluster, scope.Cluster))
		})
		if scope.Cluster == "" && len(found) > 1 {
			found = preferOnline(v.g, found)
			if len(found) > 1 {
				if v.log != nil {
					v.log.Info("fusion locate ambiguous", "kind", kind, "name", name, "nodes", found)
				}
				return nil
			}
		}
		return found
	case incidents.ObjectService:
		namespace := scope.ServiceNamespace
		if namespace == "" {
			namespace = scope.Namespace
		}
		return v.byName(name, func(n *gnode) bool {
			environment, _ := n.row.Attrs[discover.AttrEnvironment].(string)
			return n.kind() == string(discover.KindService) && sameNamespace(n, discover.AttrNamespace, namespace) &&
				(scope.Environment == "" || strings.EqualFold(environment, scope.Environment))
		})
	case incidents.ObjectHost:
		return preferOnline(v.g, v.hosts(name))
	case incidents.ObjectInstance:
		host, port := splitInstance(name)
		if found := v.middlewareAt(name, host, port); len(found) > 0 {
			return preferOnline(v.g, found)
		}
		return preferOnline(v.g, v.hosts(host))
	case incidents.ObjectDevice:
		id, err := strconv.ParseInt(name, 10, 64)
		if err != nil || id <= 0 {
			return nil
		}
		var out []int64
		for _, nid := range v.g.order {
			if attrInt(v.g.nodes[nid].row.Attrs, discover.AttrDeviceID) == id {
				out = append(out, nid)
			}
		}
		return out
	}
	return nil
}

// preferOnline narrows several nodes found for one name to those online, when any is: a node left
// over beside the current one (an old copy of a machine) is disconnected.
func preferOnline(g *graph, ids []int64) []int64 {
	if len(ids) <= 1 {
		return ids
	}
	var online []int64
	for _, id := range ids {
		if g.nodes[id].presence.State == presenceOnline {
			online = append(online, id)
		}
	}
	if len(online) > 0 {
		return online
	}
	return ids
}

// sameNamespace is whether the node may be in the namespace: it names none, or the same one.
func sameNamespace(n *gnode, attr, namespace string) bool {
	ns, _ := n.row.Attrs[attr].(string)
	return namespace == "" || ns == "" || strings.EqualFold(ns, namespace)
}

func (v *fusionView) byName(name string, keep func(*gnode) bool) []int64 {
	var out []int64
	for _, id := range v.g.order {
		if n := v.g.nodes[id]; keep(n) && strings.ToLower(n.row.Name) == name {
			out = append(out, id)
		}
	}
	return out
}

// hosts are the machines a host name or address names: by node name or by alias.
func (v *fusionView) hosts(name string) []int64 {
	if name == "" {
		return nil
	}
	isHost := func(n *gnode) bool { return n != nil && n.kind() == string(discover.KindHost) }
	out := v.byName(name, isHost)
	for _, a := range v.aliases {
		if strings.ToLower(a.Value) == name && isHost(v.g.nodes[a.NodeID]) && !contains(out, a.NodeID) {
			out = append(out, a.NodeID)
		}
	}
	return out
}

// middlewareAt is the middleware listening at an instance address: by its own address, or by the
// port it listens on of the host the address names.
func (v *fusionView) middlewareAt(instance, host string, port int) []int64 {
	if port == 0 {
		return nil
	}
	machines := v.hosts(host)
	var out []int64
	for _, id := range v.g.order {
		n := v.g.nodes[id]
		if n.kind() != string(discover.KindMiddleware) {
			continue
		}
		addr, _ := n.row.Attrs[discover.AttrAddress].(string)
		_, at := splitInstance(strings.ToLower(addr))
		if strings.ToLower(addr) == instance || (at == port && contains(machines, n.row.OwnerID)) {
			out = append(out, id)
		}
	}
	return out
}

// splitInstance takes the port off an instance address; port is 0 when it has none.
func splitInstance(instance string) (string, int) {
	if host, p, err := net.SplitHostPort(instance); err == nil {
		port, _ := strconv.Atoi(p)
		return host, port
	}
	if i := strings.LastIndex(instance, ":"); i > 0 && !strings.Contains(instance[:i], ":") {
		port, _ := strconv.Atoi(instance[i+1:])
		return instance[:i], port
	}
	return instance, 0
}

func contains(ids []int64, id int64) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

// hub kinds tie together too much to pass through: an application holds every service of it, a
// cluster every workload, a network device every machine on it. Two objects meeting only there are
// not related; a hub is related to what links to it directly.
func hub(kind string) bool {
	switch kind {
	case string(discover.KindApplication), string(discover.KindCluster), string(discover.KindNetworkDevice):
		return true
	}
	return false
}

// maxSharedDependents is the most callers a node may have and still be where two objects meet as
// sharing a dependency: what nearly everything calls (a registry, a gateway, a shared database)
// says nothing about two of its callers failing together.
const maxSharedDependents = 20

// step is one edge walked from x: dir 1 when x depends on the next node, -1 when the next node depends on x.
type step struct {
	to       int64
	dir      int
	relation string
}

func (v *fusionView) steps(x int64) []step {
	var out []step
	xn := v.g.nodes[x]
	for _, e := range v.g.adj[x] {
		if e.excluded() {
			continue
		}
		y := e.other(x)
		yn := v.g.nodes[y]
		if yn == nil {
			continue
		}
		dir := 1
		if e.From != x {
			dir = -1
		}
		switch e.Relation {
		case relationCalls, relationDependsOn, relationTalksTo, relationRunsOn:
		case relationBelongsTo:
			if xn.kind() == string(discover.KindApplication) || yn.kind() == string(discover.KindApplication) {
				continue
			}
		case relationConnects:
			// A machine depends on the network device it is linked to; between two machines neither does.
			switch {
			case yn.kind() == string(discover.KindNetworkDevice) && xn.kind() != string(discover.KindNetworkDevice):
				dir = 1
			case xn.kind() == string(discover.KindNetworkDevice) && yn.kind() != string(discover.KindNetworkDevice):
				dir = -1
			default:
				dir = 0
			}
		default:
			continue
		}
		out = append(out, step{to: y, dir: dir, relation: e.Relation})
	}
	return out
}

// path is a walk from a node of a, with how it went so far.
type path struct {
	nodes     []int64
	relations []string
	dirs      []int
	down      bool // it went toward something depending on where it came from; it may not go up again
}

// visit is a node as a walk reaches it: a walk that has gone down may go on to fewer places than one
// that has not, so reaching a node one way does not stand for reaching it the other.
type visit struct {
	id   int64
	down bool
}

// Link walks out from a, shortest walks first, until it reaches a node of b. A walk may go up (toward
// what the objects depend on) and then down, meeting at a common dependency, but not down and up:
// two things depended on by one caller are not related through it. A host meeting at the same
// distance is included alongside the first other relation found.
func (v *fusionView) Link(a, b []int64, maxHops int) incidents.Link {
	key := fmt.Sprint(a, b, maxHops)
	v.mu.Lock()
	link, ok := v.links[key]
	v.mu.Unlock()
	if ok {
		return link
	}
	link = v.link(a, b, maxHops)
	v.mu.Lock()
	if v.links == nil || len(v.links) >= maxMemo {
		v.links = map[string]incidents.Link{}
	}
	v.links[key] = link
	v.mu.Unlock()
	return link
}

// Entries walks against calls, dependencies and placement. Sorting each
// frontier also fixes the predecessor when several shortest paths tie.
func (v *fusionView) Entries(nodes []int64, maxHops int, firstService string) []incidents.ImpactEntry {
	key := fmt.Sprint(nodes, maxHops, ":", firstService)
	v.mu.Lock()
	result, cached := v.entries[key]
	v.mu.Unlock()
	if cached {
		return result
	}

	parents := map[int64]int64{}
	var frontier []int64
	for _, id := range nodes {
		if n := v.g.nodes[id]; n == nil || hub(n.kind()) {
			continue
		}
		if _, seen := parents[id]; !seen {
			parents[id] = id
			frontier = append(frontier, id)
		}
	}
	for hop := 0; len(frontier) > 0; hop++ {
		slices.Sort(frontier)
		for _, id := range frontier {
			n := v.g.nodes[id]
			if hop == 0 && firstService != "" || n.kind() != string(discover.KindService) || n.row.Attrs[discover.AttrEntry] != true {
				continue
			}
			path := make([]string, hop+1)
			for i, x := hop, id; i >= 0; i-- {
				path[i] = v.g.nodes[x].row.Name
				x = parents[x]
			}
			namespace, _ := n.row.Attrs[discover.AttrNamespace].(string)
			environment, _ := n.row.Attrs[discover.AttrEnvironment].(string)
			result = append(result, incidents.ImpactEntry{NodeID: id, Path: path, Namespace: namespace, Environment: environment})
			if len(result) > incidents.MaxImpactEntries {
				break
			}
		}
		if len(result) > incidents.MaxImpactEntries {
			break
		}
		if hop >= maxHops {
			break
		}
		var next []int64
		for _, x := range frontier {
			for _, e := range v.g.adj[x] {
				if e.To != x || e.excluded() {
					continue
				}
				switch e.Relation {
				case relationCalls, relationDependsOn, relationRunsOn:
				default:
					continue
				}
				y := e.other(x)
				if _, seen := parents[y]; seen {
					continue
				}
				if n := v.g.nodes[y]; n == nil || hub(n.kind()) {
					continue
				}
				if hop == 0 && firstService != "" && !strings.EqualFold(firstService, strings.TrimSpace(v.g.nodes[y].row.Name)) {
					continue
				}
				parents[y] = x
				next = append(next, y)
			}
		}
		frontier = next
	}
	v.mu.Lock()
	if v.entries == nil || len(v.entries) >= maxMemo {
		v.entries = map[string][]incidents.ImpactEntry{}
	}
	v.entries[key] = result
	v.mu.Unlock()
	return result
}

func (v *fusionView) link(a, b []int64, maxHops int) incidents.Link {
	const (
		plainVisit uint8 = 1 << iota
		hostVisit
		networkUpVisit
		networkFlatVisit
	)
	const hostKind = string(discover.KindHost)
	target := map[int64]bool{}
	for _, id := range b {
		target[id] = true
	}
	var frontier []path
	visited := map[visit]bool{}
	for _, id := range a {
		node := v.g.nodes[id]
		if node == nil || visited[visit{id, false}] {
			continue
		}
		if target[id] {
			return incidents.Link{Kind: incidents.LinkSameNode, NodeKind: node.kind(), Path: []string{node.row.Name}}
		}
		visited[visit{id, false}] = true
		frontier = append(frontier, path{nodes: []int64{id}})
	}
	for hop := 1; hop <= maxHops && len(frontier) > 0; hop++ {
		var link, hostLink incidents.Link
		var next []path
		// Equal-length walks can reach the same node and still lead to different relations.
		nextVisits := map[visit]uint8{}
		for _, p := range frontier {
			x := p.nodes[len(p.nodes)-1]
			kind := v.g.nodes[x].kind()
			if len(p.nodes) > 1 && hub(kind) {
				continue
			}
			viaHost, viaNetwork := false, false
			for i, rel := range p.relations {
				if rel == relationConnects {
					viaNetwork = true
					break
				}
				if i > 0 && p.dirs[i-1] == 1 && p.dirs[i] == -1 {
					viaHost = v.g.nodes[p.nodes[i]].kind() == hostKind
				}
			}
			// Going down after coming up meets at x: both depend on it.
			meets := len(p.dirs) > 0 && p.dirs[len(p.dirs)-1] == 1 && !p.down
			for _, s := range v.steps(x) {
				down := p.down || s.dir == -1
				walk := visit{s.to, down}
				if visited[walk] || (p.down && s.dir == 1) {
					continue
				}
				if meets && s.dir == -1 && v.dependents[x] > maxSharedDependents {
					continue
				}
				usesNetwork := viaNetwork || s.relation == relationConnects
				state := plainVisit
				// Before descending, a network walk can have a different next turn.
				switch {
				case usesNetwork && !down && s.dir == 0:
					state = networkFlatVisit
				case usesNetwork && !down:
					state = networkUpVisit
				case !usesNetwork && (viaHost || meets && s.dir == -1 && kind == hostKind):
					state = hostVisit
				}
				if nextVisits[walk]&state != 0 {
					continue
				}
				q := path{
					nodes:     append(append([]int64{}, p.nodes...), s.to),
					relations: append(append([]string{}, p.relations...), s.relation),
					dirs:      append(append([]int{}, p.dirs...), s.dir),
					down:      down,
				}
				if target[s.to] {
					switch {
					case state == hostVisit && hostLink.Kind == "":
						hostLink = v.describe(q)
					case state != hostVisit && link.Kind == "":
						link = v.describe(q)
					}
					if link.Kind != "" && hostLink.Kind != "" {
						link.Host = &hostLink
						return link
					}
					continue
				}
				nextVisits[walk] |= state
				next = append(next, q)
			}
		}
		if link.Kind != "" {
			return link
		}
		if hostLink.Kind != "" {
			return hostLink
		}
		for walk := range nextVisits {
			visited[walk] = true
		}
		frontier = next
	}
	return incidents.Link{}
}

// describe names the kind of a walk found from a to b. A walk mixing calls and runs-on counts as
// calls, the weaker of the two: it is only as close as its loosest step.
// Dependency direction follows directed relations only. Any connects step makes Toward zero,
// regardless of the direction used to walk that step.
func (v *fusionView) describe(p path) incidents.Link {
	link := incidents.Link{Hops: len(p.relations)}
	for _, id := range p.nodes {
		link.Path = append(link.Path, v.g.nodes[id].row.Name)
	}
	up, down, network, calls := false, false, false, false
	for i, rel := range p.relations {
		switch p.dirs[i] {
		case 1:
			up = true
		case -1:
			down = true
		}
		switch rel {
		case relationConnects:
			network = true
		case relationCalls, relationDependsOn, relationTalksTo:
			calls = true
		}
	}
	if network {
		link.Kind = incidents.LinkNetwork
		return link
	}
	switch {
	case up && !down:
		link.Toward = 1
	case down && !up:
		link.Toward = -1
	}
	switch {
	case up && down:
		// Both depend on the node they meet at.
		link.Kind = incidents.LinkSharedDependency
		for i, dir := range p.dirs[:len(p.dirs)-1] {
			if dir == 1 && p.dirs[i+1] == -1 {
				kind := v.g.nodes[p.nodes[i+1]].kind()
				switch kind {
				case string(discover.KindHost), string(discover.KindContainer):
					link.Kind = incidents.LinkCoLocated
					link.NodeKind = kind
				}
			}
		}
	case calls:
		link.Kind = incidents.LinkCalls
	default:
		link.Kind = incidents.LinkRunsOn
	}
	return link
}
