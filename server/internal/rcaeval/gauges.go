package rcaeval

import (
	"math"
	"math/rand/v2"
	"sort"
)

// gauges writes the host and application metrics a scenario has, sampled by a collector every step
// seconds (not aligned with the trace metrics), up to now. They come from the same state the
// simulation used: the CPU, disk and heap curves, and the pool's acquisitions.
func (s *sim) gauges(st *store, r *rand.Rand, step, now float64, hostMetrics bool, app map[string]bool) {
	off := step * r.Float64()
	var grid []int64
	var at []float64
	for t := off; t <= now; t += step {
		grid = append(grid, s.t0.UnixMilli()+int64(math.Round(t*1000)))
		at = append(at, t)
	}
	if len(grid) == 0 {
		return
	}
	gauge := func(lbl labels, vals []float64) { st.add(&series{labels: lbl, ts: grid, vals: vals}) }
	if hostMetrics {
		hosts := append([]string(nil), s.t.hosts...)
		sort.Strings(hosts)
		for _, host := range hosts {
			cores := float64(int(4) << r.IntN(3))
			memTotal := float64(int64(16)<<r.IntN(3)) * (1 << 30)
			memBase := 0.3 + 0.2*r.Float64()
			diskTotal := float64(200+100*r.IntN(4)) * (1 << 30)
			states := []struct {
				name  string
				share func(u float64) float64
			}{
				{"user", func(u float64) float64 { return u * 0.74 }},
				{"system", func(u float64) float64 { return u * 0.21 }},
				{"iowait", func(u float64) float64 { return u * 0.05 }},
				{"idle", func(u float64) float64 { return 1 - u }},
			}
			cum := make([][]float64, len(states))
			for i := range cum {
				cum[i] = make([]float64, len(at))
			}
			used, free, cached := make([]float64, len(at)), make([]float64, len(at)), make([]float64, len(at))
			dUsed, dFree := make([]float64, len(at)), make([]float64, len(at))
			rUsed, rFree := make([]float64, len(at)), make([]float64, len(at))
			run := make([]float64, len(states))
			base := 1e6 * (1 + r.Float64())
			for k, t := range at {
				u := math.Min(0.999, math.Max(0, s.cpu(host, t-step/2)+0.02*r.NormFloat64()))
				for i, state := range states {
					run[i] += cores * step * state.share(u)
					cum[i][k] = base + run[i]
				}
				heap := 0.0
				for _, n := range s.t.nodes {
					for _, sl := range n.slots {
						if sl.host != host {
							continue
						}
						if inc := sl.at(t); inc != nil {
							heap += s.heapBytes(sl, inc, t)
						}
					}
				}
				u2 := math.Min(0.97, memBase+0.02*math.Sin(t/900)+heap/memTotal)
				used[k] = u2 * memTotal
				cached[k] = math.Min(0.2, 0.97-u2) * memTotal
				free[k] = memTotal - used[k] - cached[k]
				d := s.disk(host, t)
				dUsed[k], dFree[k] = d*diskTotal, (1-d)*diskTotal
				rUsed[k], rFree[k] = 0.41*20*(1<<30), 0.59*20*(1<<30)
			}
			for i, state := range states {
				gauge(newLabels("__name__", "system_cpu_time_seconds_total", "host_name", host, "state", state.name, "job", "otel-hostmetrics"), cum[i])
			}
			for _, m := range []struct {
				state string
				vals  []float64
			}{{"used", used}, {"free", free}, {"cached", cached}} {
				gauge(newLabels("__name__", "system_memory_usage_bytes", "host_name", host, "state", m.state, "job", "otel-hostmetrics"), m.vals)
			}
			for _, m := range []struct {
				mount, state string
				vals         []float64
			}{{"/data", "used", dUsed}, {"/data", "free", dFree}, {"/", "used", rUsed}, {"/", "free", rFree}} {
				gauge(newLabels("__name__", "system_filesystem_usage_bytes", "host_name", host, "mountpoint", m.mount, "state", m.state, "job", "otel-hostmetrics"), m.vals)
			}
		}
	}
	scope := serviceScope()
	nsLabel, envLabel := scope.Namespace.Labels[0], scope.Environment.Labels[0]
	for _, n := range s.t.nodes {
		if !app[n.id] {
			continue
		}
		if p := n.pool; p != nil {
			used, idle, maxv := make([]float64, len(at)), make([]float64, len(at)), make([]float64, len(at))
			for k, t := range at {
				leaked := 0.0
				if p.leak != nil {
					leaked = p.size * p.leak.level(t)
				}
				inUse, sat, hold := 0.0, false, p.hold
				for sec := int(t) - 10; sec < int(t); sec++ {
					if sec >= 0 && sec < len(p.perSec) {
						inUse += float64(p.perSec[sec])
						sat = sat || p.satSec[sec]
						if p.holdSec[sec] > 0 {
							hold = float64(p.holdSec[sec])
						}
					}
				}
				u := leaked + inUse/10*hold + math.Abs(r.NormFloat64())*0.6
				if sat {
					u = p.size
				}
				u = math.Min(p.size, math.Round(u))
				used[k], idle[k], maxv[k] = u, p.size-u, p.size
			}
			gauge(newLabels("__name__", "db_client_connections_usage", "service_name", n.name, nsLabel, n.namespace, envLabel, n.env, "pool_name", p.name, "state", "used", "job", n.name), used)
			gauge(newLabels("__name__", "db_client_connections_usage", "service_name", n.name, nsLabel, n.namespace, envLabel, n.env, "pool_name", p.name, "state", "idle", "job", n.name), idle)
			gauge(newLabels("__name__", "db_client_connections_max", "service_name", n.name, nsLabel, n.namespace, envLabel, n.env, "pool_name", p.name, "job", n.name), maxv)
		}
		for _, sl := range n.slots {
			byID := map[string]*series{}
			var order []string
			for k, t := range at {
				inc := sl.at(t)
				if inc == nil {
					continue
				}
				sr := byID[inc.id]
				if sr == nil {
					sr = &series{labels: newLabels("__name__", "process_memory_usage_bytes", "service_name", n.name, nsLabel, n.namespace, envLabel, n.env, "service_instance_id", inc.id, "job", n.name)}
					byID[inc.id] = sr
					order = append(order, inc.id)
				}
				sr.ts = append(sr.ts, grid[k])
				sr.vals = append(sr.vals, s.heapBytes(sl, inc, t)*(1+0.01*r.NormFloat64()))
			}
			for _, id := range order {
				st.add(byID[id])
			}
		}
	}
}

// heapBytes is the resident memory of an instance.
func (s *sim) heapBytes(sl *slot, inc *incarnation, t float64) float64 {
	if m := s.memory[sl]; m != nil {
		return m.limit * math.Min(1, m.frac(inc, t))
	}
	return float64(300<<20) + float64(len(inc.id)%7)*(20<<20)
}
