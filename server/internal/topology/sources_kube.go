package topology

import (
	"net/netip"
	"sort"
	"strings"
	"time"

	"picus/internal/kube"
	"picus/internal/topology/discover"
)

// podRememberTTL keeps retired Kubernetes pod names mapped to their owning workload longer
// than traceWindowMax so recreated pods do not leave orphaned host nodes in trace discovery.
const podRememberTTL = 2 * time.Hour

type rememberedPod struct {
	seenAt   time.Time
	workload string // "<Kind>/<namespace>/<name>"
}

// rememberPods keeps the pod names of the clusters read this round, and forgets clusters no longer
// configured; a cluster that could not be read keeps its last set. Recently retired pods stay
// remembered for podRememberTTL so trace spans still carrying an old pod name stay tied to their
// stable workload instead of creating a disconnected host node.
func (m *Module) rememberPods(inventories []kube.Inventory) {
	m.podsMu.Lock()
	defer m.podsMu.Unlock()
	now := time.Now()
	next := map[int64]map[string]rememberedPod{}
	for _, inv := range inventories {
		if inv.Err != nil {
			if last, ok := m.pods[inv.ClusterID]; ok {
				next[inv.ClusterID] = last
			}
			continue
		}
		pods := map[string]rememberedPod{}
		for name, prev := range m.pods[inv.ClusterID] {
			if now.Sub(prev.seenAt) < podRememberTTL {
				pods[name] = prev
			}
		}
		for _, w := range inv.Workloads {
			wlKey := w.Kind + "/" + w.Namespace + "/" + w.Name
			for _, pod := range w.Pods {
				pods[strings.ToLower(pod)] = rememberedPod{seenAt: now, workload: wlKey}
			}
		}
		next[inv.ClusterID] = pods
	}
	m.pods = next
}

// recentPodsByWorkload returns pod names recently owned by each workload of clusterID.
func (m *Module) recentPodsByWorkload(clusterID int64) map[string][]string {
	m.podsMu.Lock()
	defer m.podsMu.Unlock()
	byWL := map[string][]string{}
	now := time.Now()
	for pod, rec := range m.pods[clusterID] {
		if rec.workload != "" && now.Sub(rec.seenAt) < podRememberTTL {
			byWL[rec.workload] = append(byWL[rec.workload], pod)
		}
	}
	for k := range byWL {
		sort.Strings(byWL[k])
	}
	return byWL
}

func clusterOf(inv kube.Inventory, recentByWorkload ...map[string][]string) discover.Cluster {
	c := discover.Cluster{ID: inv.ClusterID, Name: inv.Cluster, Truncated: inv.Truncated, Orphans: inv.Orphans}
	if len(inv.ServiceEndpoints) > 0 {
		c.ServiceEndpoints = make(map[netip.AddrPort]discover.ClusterService, len(inv.ServiceEndpoints))
		for endpoint, service := range inv.ServiceEndpoints {
			c.ServiceEndpoints[endpoint] = discover.ClusterService{Namespace: service.Namespace, Name: service.Name}
		}
	}
	for _, n := range inv.Nodes {
		c.Nodes = append(c.Nodes, discover.ClusterNode{Name: n.Name, Hostname: n.Hostname, InternalIPs: n.InternalIPs, Ready: n.Ready})
	}
	var recent map[string][]string
	if len(recentByWorkload) > 0 {
		recent = recentByWorkload[0]
	}
	for _, w := range inv.Workloads {
		var recentPods []string
		if recent != nil {
			current := make(map[string]bool, len(w.Pods))
			for _, pod := range w.Pods {
				current[strings.ToLower(pod)] = true
			}
			for _, pod := range recent[w.Kind+"/"+w.Namespace+"/"+w.Name] {
				if !current[pod] {
					recentPods = append(recentPods, pod)
				}
			}
		}
		c.Workloads = append(c.Workloads, discover.Workload{Kind: w.Kind, Namespace: w.Namespace, Name: w.Name, Status: w.Status,
			Desired: w.Desired, Ready: w.Ready, Restarts: w.Restarts, Pods: w.Pods, RecentPods: recentPods, Nodes: w.Nodes, ServiceAddresses: w.ServiceAddresses})
	}
	return c
}
