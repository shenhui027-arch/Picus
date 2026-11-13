package kube

import (
	"context"

	"golang.org/x/sync/errgroup"
)

// ClusterSummary is the health of one connected cluster in a few numbers.
type ClusterSummary struct {
	ID   int64
	Name string
	Err  *Reason
	// A failed list is unknown, rather than an empty resource.
	NodesKnown                      bool
	Nodes, NodesReady, NodesUnknown int
	NotReady                        []string
	PodsKnown                       bool
	Pods, PodsUnhealthy             int
}

func (m *Module) Summaries(ctx context.Context) ([]ClusterSummary, error) {
	rows, err := m.store.list(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ClusterSummary, len(rows))
	var g errgroup.Group
	g.SetLimit(4)
	for i, r := range rows {
		g.Go(func() error {
			if ctx.Err() == nil {
				out[i] = m.summary(ctx, r)
			}
			return nil
		})
	}
	_ = g.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (m *Module) summary(ctx context.Context, r row) ClusterSummary {
	out := ClusterSummary{ID: r.ID, Name: r.Name, NotReady: []string{}}
	ctx, cancel := context.WithTimeout(ctx, viewTimeout)
	defer cancel()
	c, err := m.clients.of(r)
	if err != nil {
		out.Err = reasonOf(err, "")
		return out
	}
	var g errgroup.Group
	nodes := fetch(&g, func() (listing[nodeItem], error) { return m.listNodes(ctx, c) })
	pods := fetch(&g, func() (listing[podItem], error) { return m.listPods(ctx, c, "") })
	_ = g.Wait()
	if nodes.err != nil && pods.err != nil {
		// Missing permissions or resource kinds do not make the cluster unreachable.
		for _, reason := range []*Reason{reasonOf(nodes.err, resNodes), reasonOf(pods.err, resPods)} {
			if reason.Code != "forbidden" && reason.Code != "resource_unsupported" {
				out.Err = reason
				break
			}
		}
		return out
	}
	if nodes.err == nil {
		out.NodesKnown = true
		out.Nodes = len(nodes.l.items)
		for _, n := range nodes.l.items {
			switch n.view.Status {
			case "ready":
				out.NodesReady++
			case "unknown":
				out.NodesUnknown++
			case "not_ready":
				if len(out.NotReady) < 3 {
					out.NotReady = append(out.NotReady, n.view.Name)
				}
			}
		}
	}
	if pods.err == nil {
		out.PodsKnown = true
		out.Pods = len(pods.l.items)
		for _, p := range pods.l.items {
			if p.view.Health == "error" || p.view.Health == "warn" {
				out.PodsUnhealthy++
			}
		}
	}
	return out
}
