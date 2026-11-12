package discover

import (
	"reflect"
	"testing"
)

// derive runs f twice, requires the same result both times, and checks the invariants every
// observation must keep.
func derive(t *testing.T, f func() Observation) Observation {
	t.Helper()
	o := f()
	if again := f(); !reflect.DeepEqual(o, again) {
		t.Fatalf("same input, different observation:\n%+v\n%+v", o, again)
	}
	checkInvariants(t, o)
	return o
}

func checkInvariants(t *testing.T, o Observation) {
	t.Helper()
	nodes := map[string]Node{}
	for i, n := range o.Nodes {
		if n.Ref == "" {
			t.Errorf("node %d has no Ref", i)
		}
		if _, dup := nodes[n.Ref]; dup {
			t.Errorf("Ref %q used twice", n.Ref)
		}
		nodes[n.Ref] = n
		if i > 0 && o.Nodes[i-1].Ref >= n.Ref {
			t.Errorf("nodes not ordered by Ref: %q before %q", o.Nodes[i-1].Ref, n.Ref)
		}
		if n.Key == "" && n.Owner == "" && len(n.Aliases) == 0 {
			t.Errorf("node %q has no identity (no key, owner or alias)", n.Ref)
		}
		for j, a := range n.Aliases {
			if j > 0 {
				p := n.Aliases[j-1]
				if p.Type > a.Type || (p.Type == a.Type && p.Value >= a.Value) {
					t.Errorf("node %q: aliases not sorted and unique: %v", n.Ref, n.Aliases)
				}
			}
			var canon string
			var ok bool
			switch a.Type {
			case AliasMAC:
				canon, ok = normMAC(a.Value)
			case AliasIP:
				canon, ok = normIP(a.Value)
			case AliasHostname:
				canon, ok = normHostname(a.Value)
			}
			if !ok || canon != a.Value {
				t.Errorf("node %q: alias %v is not valid and canonical", n.Ref, a)
			}
		}
	}
	idents := map[string]string{}
	for _, n := range o.Nodes {
		if n.Owner != "" {
			if _, ok := nodes[n.Owner]; !ok {
				t.Errorf("node %q: owner %q is not in the observation", n.Ref, n.Owner)
			}
		}
		if n.Key != "" {
			id := n.Owner + "|" + string(n.Kind) + "|" + n.Key
			if other, dup := idents[id]; dup {
				t.Errorf("nodes %q and %q share identity %s", other, n.Ref, id)
			}
			idents[id] = n.Ref
		}
	}
	type eid struct{ f, t, r string }
	seen := map[eid]bool{}
	for i, e := range o.Edges {
		if _, ok := nodes[e.From]; !ok {
			t.Errorf("edge %v: From not in the observation", e)
		}
		if _, ok := nodes[e.To]; !ok {
			t.Errorf("edge %v: To not in the observation", e)
		}
		if e.From == e.To {
			t.Errorf("self-loop %v", e)
		}
		k := eid{e.From, e.To, string(e.Relation)}
		if seen[k] {
			t.Errorf("duplicate edge %v", k)
		}
		seen[k] = true
		if i > 0 {
			p := o.Edges[i-1]
			pk := p.From + "\x00" + p.To + "\x00" + string(p.Relation)
			if pk >= e.From+"\x00"+e.To+"\x00"+string(e.Relation) {
				t.Errorf("edges not ordered: %v before %v", p, e)
			}
		}
		if ports, ok := e.Detail["ports"].([]int); ok && len(ports) > maxPorts {
			t.Errorf("edge %v carries %d ports", k, len(ports))
		}
	}
	for i := 1; i < len(o.Addresses); i++ {
		p, a := o.Addresses[i-1], o.Addresses[i]
		if p.IP > a.IP || (p.IP == a.IP && p.MAC >= a.MAC) {
			t.Errorf("addresses not sorted and unique: %v before %v", p, a)
		}
	}
}

func nodeWhere(t *testing.T, o Observation, what string, ok func(Node) bool) Node {
	t.Helper()
	var found []Node
	for _, n := range o.Nodes {
		if ok(n) {
			found = append(found, n)
		}
	}
	if len(found) != 1 {
		t.Fatalf("want exactly one node %s, found %d: %+v", what, len(found), found)
	}
	return found[0]
}

func nodesWhere(o Observation, ok func(Node) bool) []Node {
	var out []Node
	for _, n := range o.Nodes {
		if ok(n) {
			out = append(out, n)
		}
	}
	return out
}

func hasAlias(n Node, typ AliasType, value string) bool {
	for _, a := range n.Aliases {
		if a.Type == typ && a.Value == value {
			return true
		}
	}
	return false
}

func byKey(t *testing.T, o Observation, kind Kind, key string) Node {
	t.Helper()
	return nodeWhere(t, o, string(kind)+" "+key, func(n Node) bool { return n.Kind == kind && n.Key == key })
}

func byAlias(t *testing.T, o Observation, typ AliasType, value string) Node {
	t.Helper()
	return nodeWhere(t, o, string(typ)+" "+value, func(n Node) bool { return hasAlias(n, typ, value) })
}

// iface finds the interface node with this key on the device that has the given alias.
func iface(t *testing.T, o Observation, owner Node, key string) Node {
	t.Helper()
	return nodeWhere(t, o, owner.Name+" "+key, func(n Node) bool {
		return n.Kind == KindInterface && n.Owner == owner.Ref && n.Key == key
	})
}

func findEdge(o Observation, from, to string, rel Relation) (Edge, bool) {
	for _, e := range o.Edges {
		if e.From == from && e.To == to && e.Relation == rel {
			return e, true
		}
	}
	return Edge{}, false
}

func mustEdge(t *testing.T, o Observation, from, to Node, rel Relation) Edge {
	t.Helper()
	e, ok := findEdge(o, from.Ref, to.Ref, rel)
	if !ok {
		t.Fatalf("want edge %s -%s-> %s; edges: %+v", from.Name, rel, to.Name, o.Edges)
	}
	return e
}

func noEdge(t *testing.T, o Observation, from, to Node, rel Relation) {
	t.Helper()
	if _, ok := findEdge(o, from.Ref, to.Ref, rel); ok {
		t.Errorf("unexpected edge %s -%s-> %s", from.Name, rel, to.Name)
	}
}

// linksBetween counts connects edges between two nodes, in either direction.
func linksBetween(o Observation, a, b string) int {
	n := 0
	for _, e := range o.Edges {
		if e.Relation == Connects && ((e.From == a && e.To == b) || (e.From == b && e.To == a)) {
			n++
		}
	}
	return n
}

func edgesOf(o Observation, ref string, rel Relation) []Edge {
	var out []Edge
	for _, e := range o.Edges {
		if e.Relation == rel && (e.From == ref || e.To == ref) {
			out = append(out, e)
		}
	}
	return out
}

// notesWithCode returns the notes of one code.
func notesWithCode(o Observation, code string) []Note {
	var out []Note
	for _, n := range o.Notes {
		if n.Code == code {
			out = append(out, n)
		}
	}
	return out
}

func ptr[T any](v T) *T { return &v }
