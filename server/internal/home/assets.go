package home

import (
	"context"
	"net/http"
	"sort"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"picus/internal/auth"
	"picus/internal/devices"
	"picus/internal/httpapi"
	"picus/internal/kube"
	"picus/internal/telemetry"
	"picus/internal/topology"
)

// The asset classes, in the order the page lists them.
const (
	AssetHosts    = "hosts"
	AssetClusters = "clusters"
	AssetNodes    = "nodes"
	AssetPods     = "pods"
	AssetNetwork  = "network"
	AssetServices = "services"
)

// Asset is the health of one class of assets. Total = OK + Warn + Bad + Unknown + Idle. With a state
// other than StateOK the counts are zero and mean nothing: the page shows "not connected" or
// "couldn't load", never 0.
//
//	hosts     OK healthy · Warn online with high usage · Bad offline
//	clusters  OK readable · Bad unreadable
//	nodes     OK ready · Bad not ready · Unknown ready condition unknown
//	pods      OK running fine or done · Bad unhealthy (kube's own warn + error)
//	network   OK answering SNMP · Bad not answering · Unknown never polled
//	services  traced services and applications awaiting tracing · OK · Warn degraded · Bad down · Unknown no tracing or metrics stale · Idle no traffic or traffic unknown
type Asset struct {
	Kind    string `json:"kind"`
	State   string `json:"state"`
	Health  string `json:"health"`
	Total   int    `json:"total"`
	OK      int    `json:"ok"`
	Warn    int    `json:"warn"`
	Bad     int    `json:"bad"`
	Unknown int    `json:"unknown"`
	Idle    int    `json:"idle"`
	// TrafficUnknown is the subset of Idle without recent traffic samples.
	TrafficUnknown int `json:"traffic_unknown"`
	// Partial marks unreadable or truncated cluster resources so incomplete counts are not totals.
	Partial bool `json:"partial"`
	// Focus is the cluster to open for this row: the one with the most trouble, else the first. 0 when
	// the class is not about clusters or there is none.
	Focus int64 `json:"focus"`
	// Issues names the worst few (at most maxIssues), bad before warn, so the row can say what is wrong.
	Issues []Issue `json:"issues"`
}

// Issue is one asset that is not healthy.
type Issue struct {
	Name   string `json:"name"`
	Status string `json:"status"` // "bad" | "warn" | "unknown"
}

const maxIssues = 3

// servicesTTL is how long one read of the services stands for everyone looking at the page: the
// read is a dozen Prometheus queries, and the page asks again every few seconds per viewer.
const servicesTTL = 15 * time.Second

type serviceCache struct {
	mu     sync.Mutex
	items  []telemetry.ServiceState
	at     time.Time
	flight singleflight.Group
}

func (m *Module) services(ctx context.Context) ([]telemetry.ServiceState, error) {
	c := &m.servicesCache
	c.mu.Lock()
	if !c.at.IsZero() && time.Since(c.at) < servicesTTL {
		items := c.items
		c.mu.Unlock()
		return items, nil
	}
	c.mu.Unlock()

	ch := c.flight.DoChan("services", func() (any, error) {
		c.mu.Lock()
		if !c.at.IsZero() && time.Since(c.at) < servicesTTL {
			items := c.items
			c.mu.Unlock()
			return items, nil
		}
		c.mu.Unlock()

		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sourceTimeout)
		defer cancel()
		items, err := m.deps.Telemetry.Services(loadCtx)
		if err != nil {
			return nil, err
		}
		c.mu.Lock()
		c.items, c.at = items, time.Now()
		c.mu.Unlock()
		return items, nil
	})
	select {
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		return res.Val.([]telemetry.ServiceState), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type assetsResponse struct {
	Items []Asset   `json:"items"`
	Now   time.Time `json:"now"`
}

// assets reads the four sources (devices, kube, topology, telemetry) at the same time, each under
// sourceTimeout, and always answers 200 with all six classes in order. A source that fails turns its
// classes to StateError; kube feeds clusters, nodes and pods.
//
// Absent means: no device enrolled (hosts), no cluster added (clusters, nodes, pods), no network
// device in the topology (network), Prometheus has no address (services; checked with
// Sources.Source("Prometheus").URL before calling Telemetry, which is then not called at all).
func (m *Module) assets(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var hosts []devices.Device
	var clusters []kube.ClusterSummary
	var network topology.NetworkSummary
	var services []telemetry.ServiceState
	var hostsOK, kubeOK, networkOK, servicesOK, servicesAbsent bool
	var wg sync.WaitGroup
	wg.Add(4)
	go func() {
		defer wg.Done()
		hostsOK = m.read(r.Context(), "devices", func(ctx context.Context) error {
			var err error
			hosts, err = m.deps.Devices.Devices(ctx)
			return err
		})
	}()
	go func() {
		defer wg.Done()
		kubeOK = m.read(r.Context(), "kube", func(ctx context.Context) error {
			var err error
			clusters, err = m.deps.Kube.Summaries(ctx)
			return err
		})
	}()
	go func() {
		defer wg.Done()
		networkOK = m.read(r.Context(), "topology", func(ctx context.Context) error {
			var err error
			network, err = m.deps.Topology.NetworkDevices(ctx)
			return err
		})
	}()
	go func() {
		defer wg.Done()
		servicesOK = m.read(r.Context(), "telemetry", func(ctx context.Context) error {
			servicesAbsent = m.deps.Sources.Source("Prometheus").URL == ""
			if servicesAbsent {
				return nil
			}
			var err error
			services, err = m.services(ctx)
			return err
		})
	}()
	wg.Wait()

	host := asset(AssetHosts, hostsOK, len(hosts) == 0)
	if host.State == StateOK {
		for _, d := range hosts {
			host.Total++
			switch d.Health {
			case "offline":
				host.Bad++
				host.Issues = append(host.Issues, Issue{d.Name, "bad"})
			case "warn":
				host.Warn++
				host.Issues = append(host.Issues, Issue{d.Name, "warn"})
			case "ok":
				host.OK++
			default:
				host.Unknown++
				host.Issues = append(host.Issues, Issue{d.Name, "unknown"})
			}
		}
	}
	cluster, node, pod := clusterAssets(clusters, kubeOK)
	net := asset(AssetNetwork, networkOK, network.Total == 0)
	if net.State == StateOK {
		net.Total, net.OK, net.Bad, net.Unknown = network.Total, network.OK, network.Offline, network.Unknown
		for _, name := range network.Down {
			net.Issues = append(net.Issues, Issue{name, "bad"})
		}
		for _, name := range network.UnknownNames {
			net.Issues = append(net.Issues, Issue{name, "unknown"})
		}
	}
	service := asset(AssetServices, servicesOK, servicesAbsent)
	if service.State == StateOK {
		for _, s := range services {
			if s.Status == "untraced" && s.Role != "application" {
				continue
			}
			service.Total++
			switch s.Status {
			case "ok":
				service.OK++
			case "down":
				service.Bad++
				service.Issues = append(service.Issues, Issue{s.Name, "bad"})
			case "degraded":
				service.Warn++
				service.Issues = append(service.Issues, Issue{s.Name, "warn"})
			case "idle":
				service.Idle++
				if telemetry.IsTrafficUnknown(s.ReasonCode) {
					service.TrafficUnknown++
				}
			default:
				service.Unknown++
				service.Issues = append(service.Issues, Issue{s.Name, "unknown"})
			}
		}
	}
	items := []Asset{host, cluster, node, pod, net, service}
	for i := range items {
		items[i].Health = items[i].health()
		trimIssues(&items[i])
	}
	httpapi.WriteJSON(w, http.StatusOK, assetsResponse{Items: items, Now: time.Now()})
}

// health 用完整计数判断状态，异常明细截断或缺少名称时也能准确显示。
func (a Asset) health() string {
	switch {
	case a.State != StateOK:
		return a.State
	case a.Unknown > a.Total/2:
		return "unknown_majority"
	case a.Bad > 0:
		return "bad"
	case a.Warn > 0:
		return "warn"
	case a.Partial:
		return "partial"
	case a.Unknown > 0:
		return "unknown"
	case a.Idle > 0:
		return "idle"
	case a.Total == 0:
		return "empty"
	default:
		return "healthy"
	}
}

func asset(kind string, ok, absent bool) Asset {
	a := Asset{Kind: kind, State: StateOK, Issues: []Issue{}}
	if !ok {
		a.State = StateError
	} else if absent {
		a.State = StateAbsent
	}
	return a
}

func clusterAssets(clusters []kube.ClusterSummary, ok bool) (Asset, Asset, Asset) {
	c := asset(AssetClusters, ok, len(clusters) == 0)
	n := asset(AssetNodes, ok, len(clusters) == 0)
	p := asset(AssetPods, ok, len(clusters) == 0)
	if c.State != StateOK {
		return c, n, p
	}
	c.Focus, n.Focus, p.Focus = clusters[0].ID, clusters[0].ID, clusters[0].ID
	var nodesKnown, podsKnown, worstNodes, worstPods int
	for _, s := range clusters {
		c.Total++
		if s.Unchecked {
			c.Unknown++
			c.Issues = append(c.Issues, Issue{s.Name, "unknown"})
			n.Partial, p.Partial = true, true
			continue
		}
		if s.Err != nil {
			if c.Bad == 0 {
				c.Focus = s.ID
			}
			c.Bad++
			c.Issues = append(c.Issues, Issue{s.Name, "bad"})
			n.Partial, p.Partial = true, true
			continue
		}
		c.OK++
		if s.Truncated {
			n.Partial, p.Partial = true, true
		}
		if s.NodesKnown {
			nodesKnown++
			n.Total += s.Nodes
			n.OK += s.NodesReady
			n.Unknown += s.NodesUnknown
			bad := s.Nodes - s.NodesReady - s.NodesUnknown
			n.Bad += bad
			if bad > worstNodes {
				worstNodes, n.Focus = bad, s.ID
			}
			for _, name := range s.NotReady {
				if len(clusters) > 1 {
					name = s.Name + "/" + name
				}
				n.Issues = append(n.Issues, Issue{name, "bad"})
			}
			for _, name := range s.UnknownNodes {
				if len(clusters) > 1 {
					name = s.Name + "/" + name
				}
				n.Issues = append(n.Issues, Issue{name, "unknown"})
			}
		} else {
			n.Partial = true
		}
		if s.PodsKnown {
			podsKnown++
			p.Total += s.Pods
			p.Bad += s.PodsUnhealthy
			p.OK += s.Pods - s.PodsUnhealthy
			if s.PodsUnhealthy > worstPods {
				worstPods, p.Focus = s.PodsUnhealthy, s.ID
			}
			for _, name := range s.UnhealthyPods {
				if len(clusters) > 1 {
					name = s.Name + "/" + name
				}
				p.Issues = append(p.Issues, Issue{name, "bad"})
			}
		} else {
			p.Partial = true
		}
	}
	if nodesKnown == 0 {
		n.State = StateError
	}
	if podsKnown == 0 {
		p.State = StateError
	}
	return c, n, p
}

func trimIssues(a *Asset) {
	rank := map[string]int{"bad": 0, "warn": 1, "unknown": 2}
	sort.SliceStable(a.Issues, func(i, j int) bool { return rank[a.Issues[i].Status] < rank[a.Issues[j].Status] })
	if len(a.Issues) > maxIssues {
		a.Issues = a.Issues[:maxIssues]
	}
}
