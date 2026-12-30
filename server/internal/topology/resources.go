package topology

import (
	"math"
	"net/http"
	"sync"
	"time"

	"picus/internal/auth"
	"picus/internal/edgeproto"
	"picus/internal/httpapi"
	"picus/internal/topology/discover"
)

// One reading per discovery interval (normally one minute). A fresh series keeps
// up to one hour at the default interval. A restart starts with an empty cache.
const (
	resourceBuckets  = 60
	resourceCapacity = 4096
)

type resourceKey struct {
	device      int64
	runtime, id string
}

type resourcePoint struct {
	At          time.Time `json:"at"`
	CPUCores    *float64  `json:"cpu_cores"`
	MemoryBytes *uint64   `json:"memory_bytes"`
}

type resourceStream struct {
	points []resourcePoint
	// The container was listed again without a reading. The previous sample
	// remains historical evidence but is no longer a current value.
	missed bool
}

type nodeResources struct {
	IntervalMS int64             `json:"interval_ms,omitempty"`
	Total      int               `json:"total"`
	Covered    int               `json:"covered"`
	Points     []resourcePoint   `json:"points"`
	History    *resourceEvidence `json:"history,omitempty"`
}

// Only measured buckets appear in Points. Gaps are starts of closed, empty
// buckets after the first retained observation, never inferred outage times.
type resourceEvidence struct {
	Source        string             `json:"source"`
	Storage       string             `json:"storage"`
	WindowBuckets int                `json:"window_buckets"`
	FreshForMS    int64              `json:"fresh_for_ms"`
	FirstAt       *time.Time         `json:"first_at,omitempty"`
	LastAt        *time.Time         `json:"last_at,omitempty"`
	Gaps          []time.Time        `json:"gaps"`
	MissedLatest  int                `json:"missed_latest"`
	Process       resourceCacheStats `json:"process"`
}

// Process totals, not loss attributed to the selected node. A cache sweep
// removes whole series, while a rejected reading increments one drop counter.
type resourceCacheStats struct {
	CapacityDrops   uint64 `json:"capacity_drops"`
	OutOfOrderDrops uint64 `json:"out_of_order_drops"`
	InvalidDrops    uint64 `json:"invalid_drops"`
	ExpiredSeries   uint64 `json:"expired_series"`
	RestartedSeries uint64 `json:"restarted_series"`
}

type resourceHistory struct {
	sync.RWMutex
	series    map[resourceKey]resourceStream
	nextSweep time.Time
	stats     resourceCacheStats
}

func (m *Module) resourceInterval() time.Duration {
	if m.interval <= 0 {
		return time.Minute
	}
	return m.interval
}

func (m *Module) recordResources(device int64, containers []edgeproto.Container, now time.Time) {
	if device <= 0 || len(containers) == 0 {
		return
	}
	interval := m.resourceInterval()
	cutoff := now.Add(-m.staleAfterFor(string(discover.SourceEdge)))
	h := &m.resources
	h.Lock()
	defer h.Unlock()
	if h.series == nil {
		h.series = make(map[resourceKey]resourceStream)
	}
	if !now.Before(h.nextSweep) {
		for key, stream := range h.series {
			if stream.points[len(stream.points)-1].At.Before(cutoff) {
				delete(h.series, key)
				h.stats.ExpiredSeries++
			}
		}
		h.nextSweep = now.Add(interval)
	}
	for _, c := range containers {
		if c.State != "running" || c.Runtime == "" || c.ID == "" {
			continue
		}
		// Reject bad timestamps before they can change a live stream's state.
		if c.SampledAt == nil && (c.CPUCores != nil || c.MemoryBytes != nil) ||
			c.SampledAt != nil && (c.SampledAt.Before(cutoff) || c.SampledAt.After(now.Add(5*time.Second)) ||
				(c.StartedAt != nil && c.SampledAt.Before(*c.StartedAt))) {
			h.stats.InvalidDrops++
			continue
		}
		key := resourceKey{device, c.Runtime, c.ID}
		stream := h.series[key]
		points := stream.points
		if len(points) > 0 {
			last := points[len(points)-1].At
			switch {
			case last.Before(cutoff):
				// A reconnect may fall just before the next periodic sweep.
				delete(h.series, key)
				h.stats.ExpiredSeries++
				points = nil
			case c.StartedAt != nil && c.StartedAt.After(last) && !c.StartedAt.After(now.Add(5*time.Second)):
				delete(h.series, key)
				h.stats.RestartedSeries++
				points = nil
			case c.SampledAt == nil && now.After(last):
				stream.missed = true
				h.series[key] = stream
			}
		}
		if c.SampledAt == nil {
			continue // no reading was produced
		}
		point := resourcePoint{At: c.SampledAt.UTC()}
		// A slightly fast Edge clock must not lose every sample or create a future bucket.
		if point.At.After(now) {
			point.At = now.UTC()
		}
		if c.CPUCores != nil && *c.CPUCores >= 0 && !math.IsInf(*c.CPUCores, 0) {
			cpu := *c.CPUCores
			point.CPUCores = &cpu
		}
		if c.MemoryBytes != nil {
			memory := *c.MemoryBytes
			point.MemoryBytes = &memory
		}
		if point.CPUCores == nil && point.MemoryBytes == nil {
			h.stats.InvalidDrops++
			continue
		}
		// Never displace a fresh identity for another host arriving later in a round.
		// Over capacity, uncovered replicas count in Total but contribute no sample.
		if len(points) == 0 && len(h.series) >= resourceCapacity {
			h.stats.CapacityDrops++
			continue
		}
		if len(points) > 0 {
			last := points[len(points)-1].At
			if !point.At.After(last) {
				h.stats.OutOfOrderDrops++
				continue
			}
			if point.At.Truncate(interval).Equal(last.Truncate(interval)) {
				points = points[:len(points)-1]
			} else if len(points) == resourceBuckets {
				points = points[:copy(points, points[1:])]
			}
		}
		h.series[key] = resourceStream{points: append(points, point)}
	}
}

func resourceStart(attrs map[string]any) time.Time {
	value, _ := attrs[discover.AttrStartedAt].(string)
	start, _ := time.Parse(time.RFC3339, value)
	return start
}

func (m *Module) latestResource(key resourceKey, start, now time.Time) *resourcePoint {
	h := &m.resources
	h.RLock()
	defer h.RUnlock()
	stream := h.series[key]
	if stream.missed || len(stream.points) == 0 {
		return nil
	}
	point := stream.points[len(stream.points)-1]
	if point.At.Before(start) || point.At.After(now) || now.Sub(point.At) > m.staleAfterFor(string(discover.SourceEdge)) {
		return nil
	}
	return &point
}

// Resolve only currently owned containers. In particular, sharing a host, a
// process name or a Docker short ID is not an attribution of its resource use.
func (g *graph) resourceContainers(n *gnode) map[resourceKey]time.Time {
	keys := make(map[resourceKey]time.Time)
	add := func(c *gnode) {
		if !c.currentForImpact() || c.stale || c.row.Attrs[discover.AttrContainerState] != "running" {
			return
		}
		host := g.ownerHost(c.row.ID)
		if host == nil {
			return
		}
		device := attrInt(host.row.Attrs, discover.AttrDeviceID)
		runtime, _ := c.row.Attrs[discover.AttrRuntime].(string)
		if device > 0 && runtime != "" && c.row.Key != "" {
			key := resourceKey{device, runtime, c.row.Key}
			keys[key] = resourceStart(c.row.Attrs)
		}
	}
	switch n.kind() {
	case string(discover.KindContainer):
		add(n)
	case string(discover.KindService):
		for _, e := range g.adj[n.row.ID] {
			c := g.containers[e.other(n.row.ID)]
			if c != nil && g.ownerServiceID(c) == n.row.ID {
				add(c)
			}
		}
	case string(discover.KindMiddleware):
		id, _ := n.row.Attrs[discover.AttrContainerID].(string)
		host := g.ownerHost(n.row.ID)
		if id != "" && host != nil && n.currentForImpact() && !n.stale {
			for _, c := range g.containers {
				if c.row.Key == id && c.row.OwnerID == host.row.ID {
					add(c)
				}
			}
		}
	}
	return keys
}

// Covered counts replicas that reported either metric in the most recent
// bucket. Each metric needs a complete set in its own bucket before summing.
func (m *Module) resourceSeries(keys map[resourceKey]time.Time, now time.Time) nodeResources {
	out := nodeResources{Total: len(keys), Points: []resourcePoint{}}
	if len(keys) == 0 {
		return out
	}
	type bucket struct {
		at                      time.Time
		covered, cpus, memories int
		cpu                     float64
		memory                  uint64
	}
	var bins [resourceBuckets]bucket
	interval := m.resourceInterval()
	out.IntervalMS = interval.Milliseconds()
	end := now.Truncate(interval)
	freshFor := m.staleAfterFor(string(discover.SourceEdge))
	cutoff := now.Add(-freshFor)
	out.History = &resourceEvidence{
		Source: string(discover.SourceEdge), Storage: "memory", WindowBuckets: resourceBuckets,
		FreshForMS: freshFor.Milliseconds(), Gaps: []time.Time{},
	}
	h := &m.resources
	h.RLock()
	out.History.Process = h.stats
	for key, start := range keys {
		stream := h.series[key]
		points := stream.points
		if len(points) == 0 || points[len(points)-1].At.Before(cutoff) {
			continue
		}
		if last := points[len(points)-1].At; stream.missed && !last.Before(start) && !last.After(now) {
			out.History.MissedLatest++
		}
		for _, p := range points {
			if p.At.Before(start) || p.At.After(now) {
				continue
			}
			age := end.Sub(p.At.Truncate(interval)) / interval
			if age >= resourceBuckets {
				continue
			}
			b := &bins[age]
			if p.At.After(b.at) {
				b.at = p.At
			}
			b.covered++
			if p.CPUCores != nil {
				b.cpu += *p.CPUCores
				b.cpus++
			}
			if p.MemoryBytes != nil && *p.MemoryBytes <= math.MaxUint64-b.memory {
				b.memory += *p.MemoryBytes
				b.memories++
			}
		}
	}
	h.RUnlock()
	for i := len(bins) - 1; i >= 0; i-- {
		b := &bins[i]
		if b.covered == 0 {
			if len(out.Points) > 0 && i > 0 {
				out.History.Gaps = append(out.History.Gaps, end.Add(-time.Duration(i)*interval))
			}
			continue
		}
		point := resourcePoint{At: b.at}
		if b.cpus == out.Total && !math.IsInf(b.cpu, 0) {
			point.CPUCores = &b.cpu
		}
		if b.memories == out.Total {
			point.MemoryBytes = &b.memory
		}
		out.Points = append(out.Points, point)
		out.Covered = b.covered
	}
	if len(out.Points) > 0 {
		out.History.FirstAt = &out.Points[0].At
		out.History.LastAt = &out.Points[len(out.Points)-1].At
	}
	return out
}

func (m *Module) nodeResourcesHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	g, _, _, _, err := m.loadGraph(r.Context(), false, true)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	n := g.nodes[id]
	if n == nil {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "topology.node_not_found", "节点不存在，可能已被删除")
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, m.resourceSeries(g.resourceContainers(n), g.now))
}
