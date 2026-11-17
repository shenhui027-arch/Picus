package topology

import (
	"context"
	"strings"
	"sync"
	"time"

	"picus/internal/incidents"
	"picus/internal/topology/discover"
)

// The view fault groups read (package incidents, fusion.go): which nodes an incident names and how
// two sets of nodes relate. It is the stored graph only, with containers and interfaces kept apart
// from their hosts and no statuses: fusion asks what is connected, not what is healthy. A view is
// reused for fusionTTL, as an alert storm opens many incidents within seconds.

const fusionTTL = 30 * time.Second

type fusionCache struct {
	mu    sync.Mutex
	view  *fusionView
	built time.Time
}

// FusionView returns the topology as fault groups read it.
func (m *Module) FusionView(ctx context.Context) (incidents.TopologyView, error) {
	m.fusion.mu.Lock()
	defer m.fusion.mu.Unlock()
	if m.fusion.view != nil && time.Since(m.fusion.built) < fusionTTL {
		return m.fusion.view, nil
	}
	snap, err := m.store.load(ctx)
	if err != nil {
		return nil, err
	}
	aliases, err := m.store.aliases(ctx, nil)
	if err != nil {
		return nil, err
	}
	m.fusion.view = &fusionView{g: build(snap, m.staleAfterFor, true, true), aliases: aliases}
	m.fusion.built = time.Now()
	return m.fusion.view, nil
}

type fusionView struct {
	g       *graph
	aliases []aliasRow
}

// workloadKeys are the labels that name a workload.
var workloadKeys = []string{"deployment", "statefulset", "daemonset"}

// hostKeys name a machine besides those matchIncident reads.
var hostKeys = []string{"nodename", "node"}

func (v *fusionView) Locate(service string, labels map[string]string) []int64 {
	found := v.g.matchIncident(service, labels, v.aliases)
	seen := map[int64]bool{}
	for _, id := range found {
		seen[id] = true
	}
	extra := map[string]bool{}
	for _, key := range append(append([]string{}, workloadKeys...), hostKeys...) {
		if value := strings.ToLower(strings.TrimSpace(labels[key])); value != "" {
			extra[value] = true
		}
	}
	if len(extra) > 0 {
		for _, id := range v.g.order {
			n := v.g.nodes[id]
			switch n.kind() {
			case string(discover.KindWorkload), string(discover.KindHost):
				if extra[strings.ToLower(n.row.Name)] && !seen[id] {
					seen[id] = true
					found = append(found, id)
				}
			}
		}
		for _, a := range v.aliases {
			if extra[strings.ToLower(a.Value)] && v.g.nodes[a.NodeID] != nil && !seen[a.NodeID] {
				seen[a.NodeID] = true
				found = append(found, a.NodeID)
			}
		}
	}
	return found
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
		case relationCalls, relationDependsOn, relationRunsOn:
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

// Link walks out from a, shortest walks first, until it reaches a node of b. A walk may go up (toward
// what the objects depend on) and then down, meeting at a common dependency, but not down and up:
// two things depended on by one caller are not related through it.
func (v *fusionView) Link(a, b []int64, maxHops int) incidents.Link {
	target := map[int64]bool{}
	for _, id := range b {
		target[id] = true
	}
	var frontier []path
	visited := map[int64]bool{}
	for _, id := range a {
		if v.g.nodes[id] == nil || visited[id] {
			continue
		}
		if target[id] {
			return incidents.Link{Kind: incidents.LinkSameNode, Path: []string{v.g.nodes[id].row.Name}}
		}
		visited[id] = true
		frontier = append(frontier, path{nodes: []int64{id}})
	}
	for hop := 1; hop <= maxHops && len(frontier) > 0; hop++ {
		var next []path
		for _, p := range frontier {
			x := p.nodes[len(p.nodes)-1]
			if len(p.nodes) > 1 && hub(v.g.nodes[x].kind()) {
				continue
			}
			for _, s := range v.steps(x) {
				if visited[s.to] || (p.down && s.dir == 1) {
					continue
				}
				q := path{
					nodes:     append(append([]int64{}, p.nodes...), s.to),
					relations: append(append([]string{}, p.relations...), s.relation),
					dirs:      append(append([]int{}, p.dirs...), s.dir),
					down:      p.down || s.dir == -1,
				}
				if target[s.to] {
					return v.describe(q)
				}
				next = append(next, q)
			}
		}
		// Marked after the hop, so two walks of the same length to one node both go on.
		for _, p := range next {
			visited[p.nodes[len(p.nodes)-1]] = true
		}
		frontier = next
	}
	return incidents.Link{}
}

// describe names the kind of a walk found from a to b.
func (v *fusionView) describe(p path) incidents.Link {
	link := incidents.Link{Hops: len(p.relations)}
	for _, id := range p.nodes {
		link.Path = append(link.Path, v.g.nodes[id].row.Name)
	}
	up, down, network, calls := false, false, false, true
	for i, rel := range p.relations {
		switch p.dirs[i] {
		case 1:
			up = true
		case -1:
			down = true
		}
		if rel == relationConnects {
			network = true
		}
		if rel != relationCalls && rel != relationDependsOn {
			calls = false
		}
	}
	switch {
	case up && !down:
		link.Toward = 1
	case down && !up:
		link.Toward = -1
	}
	switch {
	case network:
		link.Kind = incidents.LinkNetwork
	case up && down:
		// Both depend on the node they meet at.
		link.Kind = incidents.LinkSharedDependency
		for i, dir := range p.dirs[:len(p.dirs)-1] {
			if dir == 1 && p.dirs[i+1] == -1 {
				switch v.g.nodes[p.nodes[i+1]].kind() {
				case string(discover.KindHost), string(discover.KindContainer):
					link.Kind = incidents.LinkCoLocated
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
