package kube

import (
	"context"
	"sort"

	"golang.org/x/sync/errgroup"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
)

// Inventories returns, for every configured cluster, its nodes and its workloads (Deployments,
// StatefulSets, DaemonSets, Jobs that no CronJob owns, CronJobs) with their pods folded in: names,
// restarts and how many run on each node. The topology module builds its cluster source from it.
//
// Clusters are read side by side through the same cached lists the console uses, each under
// viewTimeout. A cluster that cannot be read (nodes or pods fail) comes back with Err set and no
// nodes or workloads; a workload kind that alone cannot be listed is simply absent. Only a failure
// to read the cluster table is returned as an error.
func (m *Module) Inventories(ctx context.Context) ([]Inventory, error) {
	rows, err := m.store.list(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Inventory, len(rows))
	var g errgroup.Group
	g.SetLimit(4)
	for i, r := range rows {
		g.Go(func() error {
			out[i] = m.inventory(ctx, r)
			return nil
		})
	}
	_ = g.Wait()
	return out, nil
}

func (m *Module) inventory(ctx context.Context, r row) Inventory {
	inv := Inventory{ClusterID: r.ID, Cluster: r.Name, Nodes: []InventoryNode{}, Workloads: []InventoryWorkload{}}
	ctx, cancel := context.WithTimeout(ctx, viewTimeout)
	defer cancel()
	c, err := m.clients.of(r)
	if err != nil {
		inv.Err = reasonOf(err, "")
		return inv
	}

	var g errgroup.Group
	nodes := fetch(&g, func() (listing[corev1.Node], error) { return m.listNodes(ctx, c) })
	pods := fetch(&g, func() (listing[corev1.Pod], error) { return m.listPods(ctx, c, "") })
	rs := fetch(&g, func() (listing[appsv1.ReplicaSet], error) { return m.listReplicaSets(ctx, c, "") })
	jobs := fetch(&g, func() (listing[batchv1.Job], error) { return m.listJobs(ctx, c, "") })
	deployments := fetch(&g, func() (listing[appsv1.Deployment], error) { return m.listDeployments(ctx, c, "") })
	statefulSets := fetch(&g, func() (listing[appsv1.StatefulSet], error) { return m.listStatefulSets(ctx, c, "") })
	daemonSets := fetch(&g, func() (listing[appsv1.DaemonSet], error) { return m.listDaemonSets(ctx, c, "") })
	cronJobs := fetch(&g, func() (listing[batchv1.CronJob], error) { return m.listCronJobs(ctx, c, "") })
	_ = g.Wait()

	if nodes.err != nil {
		inv.Err = reasonOf(nodes.err, resNodes)
		return inv
	}
	if pods.err != nil {
		inv.Err = reasonOf(pods.err, resPods)
		return inv
	}
	inv.Truncated = nodes.l.truncated || pods.l.truncated

	for i := range nodes.l.items {
		v := nodeView(&nodes.l.items[i])
		inv.Nodes = append(inv.Nodes, InventoryNode{Name: v.Name, Hostname: v.Hostname, IPs: v.IPs, Ready: v.Status == "ready", Version: v.Version})
	}

	o := ownersOf(rs.l.items, jobs.l.items)
	stats, orphans := statsByOwner(pods.l.items, o)
	inv.Orphans = orphans
	add := func(w Workload) {
		iw := InventoryWorkload{Kind: w.Kind, Namespace: w.Namespace, Name: w.Name, Status: w.Status,
			Desired: w.Desired, Ready: w.Ready, Pods: []string{}, Nodes: map[string]int{}}
		if s := stats[workloadKey(w.Kind, w.Namespace, w.Name)]; s != nil {
			iw.Restarts = s.restarts
			iw.Pods = append(iw.Pods, s.pods...)
			sort.Strings(iw.Pods)
			for node, n := range s.nodes {
				iw.Nodes[node] = n
			}
		}
		inv.Workloads = append(inv.Workloads, iw)
	}

	// A Deployment's pods are only found through its replicasets, a CronJob's through its jobs; a
	// kind whose link cannot be listed would show pod-less workloads, so it is left out.
	if deployments.err == nil && rs.err == nil {
		inv.Truncated = inv.Truncated || deployments.l.truncated
		for i := range deployments.l.items {
			add(deploymentView(&deployments.l.items[i], nil))
		}
	}
	if statefulSets.err == nil {
		inv.Truncated = inv.Truncated || statefulSets.l.truncated
		for i := range statefulSets.l.items {
			add(statefulSetView(&statefulSets.l.items[i], nil))
		}
	}
	if daemonSets.err == nil {
		inv.Truncated = inv.Truncated || daemonSets.l.truncated
		for i := range daemonSets.l.items {
			add(daemonSetView(&daemonSets.l.items[i], nil))
		}
	}
	if jobs.err == nil {
		inv.Truncated = inv.Truncated || jobs.l.truncated
		for i := range jobs.l.items {
			j := &jobs.l.items[i]
			if _, owned := o.jobs[j.Namespace+"/"+j.Name]; !owned {
				add(jobView(j, nil))
			}
		}
		if cronJobs.err == nil {
			inv.Truncated = inv.Truncated || cronJobs.l.truncated
			for i := range cronJobs.l.items {
				add(cronJobView(&cronJobs.l.items[i]))
			}
		}
	}
	return inv
}
