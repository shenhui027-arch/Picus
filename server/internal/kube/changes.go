package kube

import (
	"context"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const deploymentRevisionAnnotation = "deployment.kubernetes.io/revision"

// ownerItem is a cached ReplicaSet: what links a pod to its Deployment and tracks rollout revisions.
type ownerItem struct {
	namespace, name, revision string
	controller                *OwnerRef
	images                    []string
	createdAt                 time.Time
	replicas                  int32
}

func replicaSetItemOf(rs *appsv1.ReplicaSet) ownerItem {
	return ownerItem{
		namespace: rs.Namespace, name: rs.Name, revision: deploymentRevision(rs.Annotations),
		controller: controllerOf(rs.OwnerReferences), images: imagesOf(rs.Spec.Template.Spec.Containers),
		createdAt: rs.CreationTimestamp.Time, replicas: rs.Status.Replicas,
	}
}

func deploymentRevision(annotations map[string]string) string {
	rev := strings.TrimSpace(annotations[deploymentRevisionAnnotation])
	if rev == "" || len(rev) > 32 {
		return ""
	}
	for _, r := range rev {
		if r < '0' || r > '9' {
			return ""
		}
	}
	return rev
}

func statefulSetRevision(s *appsv1.StatefulSet) string {
	if rev := strings.TrimSpace(s.Status.UpdateRevision); rev != "" {
		return rev
	}
	return strings.TrimSpace(s.Status.CurrentRevision)
}

func daemonSetRevision(d *appsv1.DaemonSet) string {
	if d.Generation > 0 {
		return strconv.FormatInt(d.Generation, 10)
	}
	return ""
}

func newerTimePtr(current *time.Time, candidate metav1.Time) *time.Time {
	if candidate.IsZero() {
		return current
	}
	t := candidate.Time
	if current == nil || t.After(*current) {
		return &t
	}
	return current
}

// WorkloadChange is a read-only summary of a recent Kubernetes workload rollout or image update
// extracted from existing cached workload, ReplicaSet and Pod metadata.
type WorkloadChange struct {
	Cluster      string    `json:"cluster"`
	Namespace    string    `json:"namespace"`
	Kind         string    `json:"kind"`
	Name         string    `json:"name"`
	Revision     string    `json:"revision,omitempty"`
	FromRevision string    `json:"from_revision,omitempty"`
	FromImages   []string  `json:"from_images,omitempty"`
	ToImages     []string  `json:"to_images,omitempty"`
	ChangedAt    time.Time `json:"changed_at"`
	Status       string    `json:"status"`
	Nodes        []string  `json:"nodes,omitempty"`
	Reason       string    `json:"reason,omitempty"`
}

// WorkloadChanges returns recent Deployment, StatefulSet and DaemonSet rollout/image changes
// across all configured clusters whose timestamps fall within [start, end]. Unreachable clusters
// are skipped so one unavailable cluster never blocks RCA change visibility.
func (m *Module) WorkloadChanges(ctx context.Context, start, end time.Time) ([]WorkloadChange, error) {
	if m == nil || m.store == nil {
		return nil, nil
	}
	rows, err := m.store.list(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	perCluster := make([][]WorkloadChange, len(rows))
	var g errgroup.Group
	g.SetLimit(4)
	for i, r := range rows {
		g.Go(func() error {
			perCluster[i] = m.clusterWorkloadChanges(ctx, r, start, end)
			return nil
		})
	}
	_ = g.Wait()
	var out []WorkloadChange
	for _, list := range perCluster {
		out = append(out, list...)
	}
	sortWorkloadChanges(out)
	return out, nil
}

func (m *Module) clusterWorkloadChanges(ctx context.Context, r row, start, end time.Time) []WorkloadChange {
	ctx, cancel := context.WithTimeout(ctx, viewTimeout)
	defer cancel()
	c, err := m.clients.of(r)
	if err != nil {
		return nil
	}
	var g errgroup.Group
	nodes := fetch(&g, func() (listing[nodeItem], error) { return m.listNodes(ctx, c) })
	pods := fetch(&g, func() (listing[podItem], error) { return m.listPods(ctx, c, "") })
	rs := fetch(&g, func() (listing[ownerItem], error) { return m.listReplicaSets(ctx, c, "") })
	deployments := fetch(&g, func() (listing[workloadItem], error) { return m.listDeployments(ctx, c, "") })
	statefulSets := fetch(&g, func() (listing[workloadItem], error) { return m.listStatefulSets(ctx, c, "") })
	daemonSets := fetch(&g, func() (listing[workloadItem], error) { return m.listDaemonSets(ctx, c, "") })
	_ = g.Wait()

	var nodeList []nodeItem
	if nodes.err == nil {
		nodeList = nodes.l.items
	}
	var podList []podItem
	if pods.err == nil {
		podList = pods.l.items
	}
	var rsList []ownerItem
	if rs.err == nil {
		rsList = rs.l.items
	}
	var depList, stsList, dsList []workloadItem
	if deployments.err == nil {
		depList = deployments.l.items
	}
	if statefulSets.err == nil {
		stsList = statefulSets.l.items
	}
	if daemonSets.err == nil {
		dsList = daemonSets.l.items
	}
	return extractWorkloadChanges(r.Name, depList, rsList, stsList, dsList, podList, nodeList, start, end)
}

func inWindow(t time.Time, start, end time.Time) bool {
	return !t.IsZero() && !t.Before(start) && !t.After(end)
}

func workloadHostLookup(pods []podItem, nodes []nodeItem, o owners) (func(kind, namespace, name string) []string, map[string]time.Time) {
	stats, _ := statsByOwner(pods, o)
	nodeAliases := make(map[string][]string, len(nodes))
	for i := range nodes {
		n := &nodes[i].view
		names := []string{}
		for _, candidate := range []string{n.Name, n.Hostname} {
			candidate = strings.TrimSpace(candidate)
			if candidate != "" && !slices.Contains(names, candidate) {
				names = append(names, candidate)
			}
		}
		nodeAliases[n.Name] = names
	}
	hostsOf := func(kind, namespace, name string) []string {
		s := stats[workloadKey(kind, namespace, name)]
		if s == nil || len(s.nodes) == 0 {
			return nil
		}
		seen := map[string]bool{}
		var out []string
		for nodeName := range s.nodes {
			aliases := nodeAliases[nodeName]
			if len(aliases) == 0 {
				aliases = []string{nodeName}
			}
			for _, a := range aliases {
				if !seen[a] {
					seen[a] = true
					out = append(out, a)
				}
			}
		}
		sort.Strings(out)
		return out
	}
	newestPod := map[string]time.Time{}
	for i := range pods {
		p := &pods[i]
		ref := o.of(p.view.Namespace, p.controller)
		if ref == nil || p.view.CreatedAt.IsZero() {
			continue
		}
		key := workloadKey(ref.Kind, p.view.Namespace, ref.Name)
		if prev, ok := newestPod[key]; !ok || p.view.CreatedAt.After(prev) {
			newestPod[key] = p.view.CreatedAt
		}
	}
	return hostsOf, newestPod
}

func groupDeploymentReplicaSets(replicaSets []ownerItem) map[string][]ownerItem {
	rsByDeploy := map[string][]ownerItem{}
	for _, rs := range replicaSets {
		if rs.controller == nil || rs.controller.Kind != KindDeployment {
			continue
		}
		key := rs.namespace + "/" + rs.controller.Name
		rsByDeploy[key] = append(rsByDeploy[key], rs)
	}
	for key := range rsByDeploy {
		list := rsByDeploy[key]
		sort.SliceStable(list, func(i, j int) bool {
			ai, errA := strconv.Atoi(list[i].revision)
			aj, errB := strconv.Atoi(list[j].revision)
			if errA == nil && errB == nil && ai != aj {
				return ai < aj
			}
			return list[i].createdAt.Before(list[j].createdAt)
		})
		rsByDeploy[key] = list
	}
	return rsByDeploy
}

func extractDeploymentChanges(cluster string, deployments []workloadItem, rsByDeploy map[string][]ownerItem,
	hostsOf func(kind, namespace, name string) []string, start, end time.Time) []WorkloadChange {
	var changes []WorkloadChange
	for i := range deployments {
		d := &deployments[i]
		hosts := hostsOf(KindDeployment, d.view.Namespace, d.view.Name)
		history := rsByDeploy[d.view.Namespace+"/"+d.view.Name]
		emitted := false
		for idx, rs := range history {
			if !inWindow(rs.createdAt, start, end) {
				continue
			}
			emitted = true
			toImages := rs.images
			if len(toImages) == 0 {
				toImages = d.view.Images
			}
			wc := WorkloadChange{
				Cluster: cluster, Namespace: d.view.Namespace, Kind: KindDeployment, Name: d.view.Name,
				Revision: rs.revision, ToImages: slices.Clone(toImages), ChangedAt: rs.createdAt,
				Status: d.view.Status, Nodes: hosts, Reason: "rollout",
			}
			if idx > 0 {
				wc.FromRevision = history[idx-1].revision
				wc.FromImages = slices.Clone(history[idx-1].images)
			}
			changes = append(changes, wc)
		}
		if !emitted {
			var ts time.Time
			if d.updatedAt != nil && inWindow(*d.updatedAt, start, end) {
				ts = *d.updatedAt
			} else if inWindow(d.view.CreatedAt, start, end) {
				ts = d.view.CreatedAt
			}
			if !ts.IsZero() {
				changes = append(changes, WorkloadChange{
					Cluster: cluster, Namespace: d.view.Namespace, Kind: KindDeployment, Name: d.view.Name,
					Revision: d.revision, ToImages: slices.Clone(d.view.Images), ChangedAt: ts,
					Status: d.view.Status, Nodes: hosts, Reason: "workload_update",
				})
			}
		}
	}
	return changes
}

func extractTemplateWorkloadChanges(cluster, kind string, items []workloadItem, newestPod map[string]time.Time,
	hostsOf func(kind, namespace, name string) []string, start, end time.Time) []WorkloadChange {
	var changes []WorkloadChange
	for i := range items {
		w := &items[i]
		var ts time.Time
		reason := "workload_update"
		switch {
		case w.updatedAt != nil && inWindow(*w.updatedAt, start, end):
			ts = *w.updatedAt
		case inWindow(w.view.CreatedAt, start, end):
			ts = w.view.CreatedAt
			reason = "rollout"
		case w.generation > 1:
			if podAt := newestPod[workloadKey(kind, w.view.Namespace, w.view.Name)]; inWindow(podAt, start, end) {
				ts = podAt
				reason = "rollout"
			}
		}
		if ts.IsZero() {
			continue
		}
		changes = append(changes, WorkloadChange{
			Cluster: cluster, Namespace: w.view.Namespace, Kind: kind, Name: w.view.Name,
			Revision: w.revision, ToImages: slices.Clone(w.view.Images), ChangedAt: ts,
			Status: w.view.Status, Nodes: hostsOf(kind, w.view.Namespace, w.view.Name), Reason: reason,
		})
	}
	return changes
}

func extractWorkloadChanges(cluster string, deployments []workloadItem, replicaSets []ownerItem,
	statefulSets, daemonSets []workloadItem, pods []podItem, nodes []nodeItem, start, end time.Time) []WorkloadChange {
	hostsOf, newestPod := workloadHostLookup(pods, nodes, ownersOf(replicaSets, nil))
	changes := extractDeploymentChanges(cluster, deployments, groupDeploymentReplicaSets(replicaSets), hostsOf, start, end)
	changes = append(changes, extractTemplateWorkloadChanges(cluster, KindStatefulSet, statefulSets, newestPod, hostsOf, start, end)...)
	changes = append(changes, extractTemplateWorkloadChanges(cluster, KindDaemonSet, daemonSets, newestPod, hostsOf, start, end)...)
	sortWorkloadChanges(changes)
	return changes
}

func sortWorkloadChanges(list []WorkloadChange) {
	sort.SliceStable(list, func(i, j int) bool {
		if !list[i].ChangedAt.Equal(list[j].ChangedAt) {
			return list[i].ChangedAt.After(list[j].ChangedAt)
		}
		if list[i].Cluster != list[j].Cluster {
			return list[i].Cluster < list[j].Cluster
		}
		if list[i].Namespace != list[j].Namespace {
			return list[i].Namespace < list[j].Namespace
		}
		return list[i].Name < list[j].Name
	})
}
