package kube

import (
	"context"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
)

const (
	// summaryWait is how long Summaries waits for one cluster. Shorter than the overview page's own
	// limit for a source, so a slow cluster is reported as slow instead of failing the whole read.
	summaryWait = 3 * time.Second
	// summaryKeep is how long the last good summary of a cluster stands in while a fresh one is
	// still being read.
	summaryKeep = 2 * time.Minute
)

// ClusterSummary is the health of one connected cluster in a few numbers.
type ClusterSummary struct {
	ID        int64
	Name      string
	Err       *Reason
	Unchecked bool
	// A failed list is unknown, rather than an empty resource.
	NodesKnown                      bool
	Nodes, NodesReady, NodesUnknown int
	NotReady, UnknownNodes          []string
	PodsKnown                       bool
	Pods, PodsUnhealthy             int
	UnhealthyPods                   []string
	// Truncated is set when the cluster has more nodes or pods than one read takes in: the counts
	// then cover only the part that was read.
	Truncated bool
}

type summaryCache struct {
	mu      sync.Mutex
	entries map[int64]*summaryEntry
	wait    time.Duration // summaryWait, shorter in tests
	bg      *bgTracker
}

func (c *summaryCache) forget(cluster int64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	delete(c.entries, cluster)
	c.mu.Unlock()
}

type summaryEntry struct {
	revision time.Time
	last     ClusterSummary
	at       time.Time
	reading  *summaryRead
}

type summaryRead struct {
	done  chan struct{}
	value ClusterSummary
}

func (m *Module) Summaries(ctx context.Context) ([]ClusterSummary, error) {
	rows, err := m.store.list(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ClusterSummary, len(rows))
	var g errgroup.Group
	for i, r := range rows {
		g.Go(func() error {
			out[i] = m.summaryHealth(r, m.summaries.of(ctx, r, m.summary))
			return nil
		})
	}
	_ = g.Wait()
	return out, nil
}

func (m *Module) summaryHealth(r row, summary ClusterSummary) ClusterSummary {
	current := m.health.latest(r)
	summary.Err = nil
	summary.Unchecked = current.Status == ""
	if current.Status != "" && current.Status != "ok" {
		summary.Err = newReason(current.Status, current.StatusParams)
	}
	return summary
}

// of returns the summary of one cluster, waiting at most c.wait for read. A read that takes longer
// goes on in the background, away from the caller's cancellation, so that the next call finds its
// result; meanwhile the last good summary stands in, and without one the cluster is reported as
// timed out. Callers asking while a read is under way share it.
func (c *summaryCache) of(ctx context.Context, r row, read func(context.Context, row) ClusterSummary) ClusterSummary {
	c.mu.Lock()
	e := c.entries[r.ID]
	if e == nil || !e.revision.Equal(r.UpdatedAt) {
		previous := e
		e = &summaryEntry{revision: r.UpdatedAt}
		if previous == nil || r.UpdatedAt.After(previous.revision) {
			c.entries[r.ID] = e
		}
	}
	pending := e.reading
	if pending == nil {
		pending = &summaryRead{done: make(chan struct{})}
		e.reading = pending
		started := c.bg.start(viewTimeout, func(readCtx context.Context) {
			value := read(readCtx, r)
			c.mu.Lock()
			pending.value = value
			if value.Err == nil {
				e.last, e.at = value, time.Now()
			} else {
				e.at = time.Time{}
			}
			e.reading = nil
			close(pending.done)
			c.mu.Unlock()
		})
		if !started {
			e.reading = nil
			close(pending.done)
			c.mu.Unlock()
			return ClusterSummary{ID: r.ID, Name: r.Name, Err: &Reason{Code: "timeout"}}
		}
	}
	c.mu.Unlock()

	timer := time.NewTimer(c.wait)
	defer timer.Stop()
	select {
	case <-pending.done:
		return pending.value
	case <-timer.C:
	case <-ctx.Done():
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !e.at.IsZero() && time.Since(e.at) < summaryKeep {
		return e.last
	}
	return ClusterSummary{ID: r.ID, Name: r.Name, Err: &Reason{Code: "timeout"}}
}

func (m *Module) summary(ctx context.Context, r row) ClusterSummary {
	out := ClusterSummary{ID: r.ID, Name: r.Name, NotReady: []string{}}
	c, err := m.clients.of(r)
	if err != nil {
		out.Err = reasonOf(err, "")
		m.recordHealth(ctx, r, probeTime(), TestResult{Reason: out.Err}, false)
		return out
	}
	var g errgroup.Group
	nodes := fetch(&g, func() (listing[nodeItem], error) { return m.listNodes(ctx, c) })
	pods := fetch(&g, func() (listing[podItem], error) { return m.listPods(ctx, c, "") })
	_ = g.Wait()
	out.Truncated = nodes.l.truncated || pods.l.truncated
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
				if len(out.UnknownNodes) < 3 {
					out.UnknownNodes = append(out.UnknownNodes, n.view.Name)
				}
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
				if len(out.UnhealthyPods) < 3 {
					out.UnhealthyPods = append(out.UnhealthyPods, p.view.Namespace+"/"+p.view.Name)
				}
			}
		}
	}
	return out
}
