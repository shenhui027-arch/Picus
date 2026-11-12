package discover

import (
	"slices"
	"strings"
)

// maxPorts caps a "ports" list on one edge: a busy server talks to a peer on many ports, and the
// first few say what the connection is.
const maxPorts = 20

// builder collects one Observation: nodes by Ref, edges by (From, To, Relation), addresses as a
// set. It keeps the invariants the store relies on: a Ref names one node, no self-loops, one edge
// per (From, To, Relation), and a sorted, therefore repeatable, result.
type builder struct {
	obs   Observation
	nodes map[string]*Node
	edges map[edgeID]*Edge
	addrs map[Address]bool
}

type edgeID struct {
	from, to string
	rel      Relation
}

func newBuilder(src Source, reporter string) *builder {
	return &builder{
		obs:   Observation{Source: src, Reporter: reporter},
		nodes: map[string]*Node{},
		edges: map[edgeID]*Edge{},
		addrs: map[Address]bool{},
	}
}

// node adds n, or folds it into the node already under n.Ref: aliases are united, attributes
// and a name the first sighting lacked are added. It returns the stored node.
func (b *builder) node(n Node) *Node {
	if cur, ok := b.nodes[n.Ref]; ok {
		cur.Aliases = append(cur.Aliases, n.Aliases...)
		if cur.Name == "" {
			cur.Name = n.Name
		}
		for k, v := range n.Attrs {
			if cur.Attrs == nil {
				cur.Attrs = map[string]any{}
			}
			if _, set := cur.Attrs[k]; !set {
				cur.Attrs[k] = v
			}
		}
		return cur
	}
	c := n
	b.nodes[n.Ref] = &c
	return &c
}

func (b *builder) has(ref string) bool { _, ok := b.nodes[ref]; return ok }

// edge adds From -> To, or merges detail into the edge already there. Self-loops are dropped.
func (b *builder) edge(from, to string, rel Relation, detail map[string]any) {
	if from == "" || to == "" || from == to {
		return
	}
	if detail == nil {
		detail = map[string]any{}
	}
	id := edgeID{from, to, rel}
	if cur, ok := b.edges[id]; ok {
		mergeDetail(cur.Detail, detail)
		return
	}
	b.edges[id] = &Edge{From: from, To: to, Relation: rel, Detail: detail}
}

// mergeDetail folds src into dst: port lists are united (sorted, capped), rates add up, any
// other key keeps the value first seen.
func mergeDetail(dst, src map[string]any) {
	for k, v := range src {
		cur, ok := dst[k]
		if !ok {
			dst[k] = v
			continue
		}
		switch c := cur.(type) {
		case []int:
			if s, ok := v.([]int); ok {
				dst[k] = unionPorts(c, s)
			}
		case float64:
			if s, ok := v.(float64); ok {
				dst[k] = c + s
			}
		}
	}
}

func unionPorts(a, b []int) []int {
	out := slices.Concat(a, b)
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) > maxPorts {
		out = out[:maxPorts]
	}
	return out
}

func (b *builder) address(ip, mac string) {
	ip, okIP := normIP(ip)
	mac, okMAC := normMAC(mac)
	if okIP && okMAC {
		b.addrs[Address{IP: ip, MAC: mac}] = true
	}
}

func (b *builder) note(code string, params map[string]any) {
	b.obs.Notes = append(b.obs.Notes, Note{Code: code, Params: params})
}

// finish returns the observation with nodes ordered by Ref, edges by (From, To, Relation) and
// addresses by (IP, MAC).
func (b *builder) finish() Observation {
	o := b.obs
	o.Nodes = make([]Node, 0, len(b.nodes))
	for _, n := range b.nodes {
		n.Aliases = sortAliases(n.Aliases)
		o.Nodes = append(o.Nodes, *n)
	}
	slices.SortFunc(o.Nodes, func(a, b Node) int { return strings.Compare(a.Ref, b.Ref) })
	o.Edges = make([]Edge, 0, len(b.edges))
	for _, e := range b.edges {
		o.Edges = append(o.Edges, *e)
	}
	slices.SortFunc(o.Edges, func(a, b Edge) int {
		if c := strings.Compare(a.From, b.From); c != 0 {
			return c
		}
		if c := strings.Compare(a.To, b.To); c != 0 {
			return c
		}
		return strings.Compare(string(a.Relation), string(b.Relation))
	})
	o.Addresses = make([]Address, 0, len(b.addrs))
	for a := range b.addrs {
		o.Addresses = append(o.Addresses, a)
	}
	slices.SortFunc(o.Addresses, func(a, b Address) int {
		if c := strings.Compare(a.IP, b.IP); c != 0 {
			return c
		}
		return strings.Compare(a.MAC, b.MAC)
	})
	return o
}
