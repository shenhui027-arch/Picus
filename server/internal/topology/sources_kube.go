package topology

import (
	"context"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"time"

	"picus/internal/kube"
	"picus/internal/topology/discover"
)

// A workload sighting folds in its pods and their owners. Only a complete set of those
// lists can establish absence. Other kinds in the same cluster remain independent.
var kubeLists = map[string][]string{
	"nodes": nil, "pods": nil, "services": nil, "replicasets": nil,
	"deployments": {"pods", "replicasets"}, "statefulsets": {"pods"},
	"daemonsets": {"pods"}, "jobs": {"pods"}, "cronjobs": {"pods", "jobs"},
}

func failedKubeCoverage() resourceCoverage {
	out := make(resourceCoverage, len(kubeLists))
	for name := range kubeLists {
		out[name] = resourceRead{State: readFailed}
	}
	return out
}

func kubeCoverage(inv kube.Inventory) resourceCoverage {
	out := make(resourceCoverage, len(kubeLists))
	var knownTruncation bool
	for _, r := range inv.Resources {
		knownTruncation = knownTruncation || r.Truncated
	}
	for name, needs := range kubeLists {
		r := inv.Resources[name]
		switch {
		case inv.Err != nil || r.Failed:
			out[name] = resourceRead{State: readFailed}
		case r.Truncated || r.At.IsZero() || inv.Truncated && !knownTruncation:
			out[name] = resourceRead{State: readPartial}
		default:
			// Cached reads retain the actual age of the oldest contributing list.
			at := r.At
			for _, key := range needs {
				part := inv.Resources[key]
				if part.Failed || part.Truncated || part.At.IsZero() {
					at = time.Time{}
					break
				}
				if part.At.Before(at) {
					at = part.At
				}
			}
			if at.IsZero() {
				out[name] = resourceRead{State: readPartial}
			} else {
				out[name] = resourceRead{State: readComplete, LastCompleteAt: &at}
			}
		}
	}
	return out
}

// An interrupted collection cannot supersede the previous run's counts or timestamps,
// but it must withdraw permission to infer absences from that run.
func (m *Module) failKubeCoverage(ctx context.Context, scopes ...string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	if err := m.store.failKubeCoverage(ctx, scopes); err != nil {
		m.log.Error("record unavailable kubernetes inventories", "error", err)
	}
}

// kubeUnavailable uses the stable cluster id, including for machine nodes that were merged
// with an Edge host. A placement depends on both ends; a workload's membership in the
// cluster, in contrast, does not depend on the node list.
func (l *lives) kubeUnavailable(from, to *nodeRow) string {
	if from == nil {
		return unknownSourcePartial
	}
	var scope string
	var resources []string
	for _, row := range [...]*nodeRow{from, to} {
		if row == nil {
			continue
		}
		if id := attrInt(row.Attrs, discover.AttrKubeClusterID); id > 0 {
			scope = strconv.FormatInt(id, 10)
		}
		switch row.Kind {
		case string(discover.KindHost):
			resources = append(resources, "nodes")
		case string(discover.KindWorkload):
			if kind, _ := row.Attrs[discover.AttrSubtype].(string); kind != "" {
				resources = append(resources, strings.ToLower(kind)+"s")
			}
		}
	}
	if scope != "" {
		return l.health.unavailable(string(discover.SourceKube), scope, "", resources...)
	}
	if scopes := l.kubeHosts[from.ID]; len(scopes) > 0 {
		for _, id := range scopes {
			if why := l.health.unavailable(string(discover.SourceKube), id, "", "nodes"); why != "" {
				return why
			}
		}
		return ""
	}
	return unknownSourceStalled
}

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
