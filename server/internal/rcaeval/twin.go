package rcaeval

import (
	"fmt"
	"slices"
)

const staging = "staging"

var twinRecipes = map[string]recipe{
	"s01": {kind: "同一命名空间的两个环境有同名服务，仅一个环境发布后出错", plan: planTwin(false)},
	"s02": {kind: "不同命名空间的两个环境有同名服务，仅一个环境发布后出错", plan: planTwin(true)},
}

// TwinNames lists the two-environment classes in order.
func TwinNames() []string { return []string{"s01", "s02"} }

func planTwin(distinctNamespace bool) func(*plan) {
	return func(p *plan) {
		t := p.t
		ns := t.entry.namespace
		if distinctNamespace {
			i := slices.Index(namespaces, ns)
			ns = namespaces[(i+1+p.r.IntN(len(namespaces)-1))%len(namespaces)]
		}
		clones := t.twin(staging, ns, uniform(p.r, 0.5, 0.9))
		for original, clone := range clones {
			if p.app[original.id] {
				p.app[clone.id] = true
			}
		}
		services, _ := p.critical()
		root := pick(p.r, services)
		healthy := clones[t.entry]
		if p.seed%2 == 0 {
			p.alert, p.alertOn = "node", clones[t.entry]
			root, healthy = clones[root], t.entry
		}

		// The extra call makes leaked dependencies visible even when no trace was sampled.
		db := t.datastore(p.r, "redis")
		db.env = root.env
		extra := t.call(p.r, root, db, 1)
		extra.fromOp, extra.fallback = -1, true
		p.twin = &Twin{Namespace: healthy.namespace, Environment: healthy.env, FaultyOnly: []string{db.name}, FaultText: root.bugText}
		p.setRootNode(root, "deploy")
		m := p.mag(0.05, 0.35)
		p.root(Fault{Kind: fDeploy, Effect: "error", Target: root.id, Mag: m})
		p.note("%s 的 %s 新版本失败概率 %.0f%%", root.env, root.name, m*100)
	}
}

// twin copies only the graph reachable from the main entry, including optional calls.
func (t *topo) twin(env, ns string, traffic float64) map[*node]*node {
	reachable := map[*node]bool{}
	var visit func(*node)
	visit = func(n *node) {
		if reachable[n] {
			return
		}
		reachable[n] = true
		for _, e := range n.calls {
			visit(e.to)
		}
	}
	visit(t.entry)

	clones := map[*node]*node{}
	hosts := map[string]string{}
	for _, n := range t.nodes {
		if !reachable[n] {
			continue
		}
		clone := *n
		clone.id, clone.env = n.name+"@"+env, env
		clone.ops, clone.calls, clone.slots = slices.Clone(n.ops), nil, nil
		if !n.store {
			clone.namespace = ns
		}
		if n.entry {
			clone.rps *= traffic
		}
		for _, sl := range n.slots {
			host := hosts[sl.host]
			if host == "" {
				host = fmt.Sprintf("stg-node-%02d", len(hosts)+1)
				hosts[sl.host] = host
				t.hosts = append(t.hosts, host)
			}
			clone.slots = append(clone.slots, &slot{host: host})
		}
		clones[n] = t.add(&clone)
	}
	for _, e := range t.edges {
		from := clones[e.from]
		if from == nil {
			continue
		}
		clone := *e
		clone.idx, clone.from, clone.to = len(t.edges), from, clones[e.to]
		from.calls = append(from.calls, &clone)
		t.edges = append(t.edges, &clone)
	}
	for n, clone := range clones {
		if p := n.pool; p != nil {
			clone.pool = &pool{store: clones[p.store], name: p.name, size: p.size, timeout: p.timeout}
		}
	}
	return clones
}
