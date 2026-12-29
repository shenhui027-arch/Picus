package kube

import (
	"context"
	"net/netip"
	"slices"
	"sort"

	"golang.org/x/sync/errgroup"
	corev1 "k8s.io/api/core/v1"
)

// Inventories returns, for every configured cluster, its nodes and its workloads (Deployments,
// StatefulSets, DaemonSets, Jobs that no CronJob owns, CronJobs) with their pods folded in: names,
// restarts and how many run on each node. The topology module builds its cluster source from it.
//
// Clusters are read side by side through the same cached lists the console uses, each under
// viewTimeout. A cluster that cannot be read (nodes or pods fail) comes back with Err set and no
// nodes or workloads. Resources distinguishes a missing or truncated list from a successful empty
// list. Only a failure to read the cluster table is returned as an error.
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

func inventoryResource[T any](r *result[T]) InventoryResource {
	return InventoryResource{At: r.l.at, Truncated: r.l.truncated, Failed: r.err != nil}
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
	nodes := fetch(&g, func() (listing[nodeItem], error) { return m.listNodes(ctx, c) })
	pods := fetch(&g, func() (listing[podItem], error) { return m.listPods(ctx, c, "") })
	services := fetch(&g, func() (listing[Service], error) { return m.listServices(ctx, c, "") })
	rs := fetch(&g, func() (listing[ownerItem], error) { return m.listReplicaSets(ctx, c, "") })
	jobs := fetch(&g, func() (listing[workloadItem], error) { return m.listJobs(ctx, c, "") })
	deployments := fetch(&g, func() (listing[workloadItem], error) { return m.listDeployments(ctx, c, "") })
	statefulSets := fetch(&g, func() (listing[workloadItem], error) { return m.listStatefulSets(ctx, c, "") })
	daemonSets := fetch(&g, func() (listing[workloadItem], error) { return m.listDaemonSets(ctx, c, "") })
	cronJobs := fetch(&g, func() (listing[workloadItem], error) { return m.listCronJobs(ctx, c, "") })
	_ = g.Wait()

	inv.Resources = map[string]InventoryResource{
		resNodes:        inventoryResource(nodes),
		resPods:         inventoryResource(pods),
		resServices:     inventoryResource(services),
		resReplicaSets:  inventoryResource(rs),
		resJobs:         inventoryResource(jobs),
		resDeployments:  inventoryResource(deployments),
		resStatefulSets: inventoryResource(statefulSets),
		resDaemonSets:   inventoryResource(daemonSets),
		resCronJobs:     inventoryResource(cronJobs),
	}
	for _, resource := range inv.Resources {
		inv.Truncated = inv.Truncated || resource.Truncated
	}
	if nodes.err != nil {
		inv.Err = reasonOf(nodes.err, resNodes)
		return inv
	}
	if pods.err != nil {
		inv.Err = reasonOf(pods.err, resPods)
		return inv
	}
	for i := range nodes.l.items {
		n := &nodes.l.items[i]
		inv.Nodes = append(inv.Nodes, InventoryNode{Name: n.view.Name, Hostname: n.view.Hostname, IPs: n.view.IPs,
			InternalIPs: n.internalIPs, Ready: n.view.Status == "ready", Version: n.view.Version})
	}

	o := ownersOf(rs.l.items, jobs.l.items)
	stats, orphans := statsByOwner(pods.l.items, o)
	inv.Orphans = orphans
	add := func(items []workloadItem, keep func(*workloadItem) bool) {
		for i := range items {
			it := &items[i]
			if keep != nil && !keep(it) {
				continue
			}
			w := &it.view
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
	}

	// A Deployment's pods are only found through its replicasets, a CronJob's through its jobs; a
	// kind whose link cannot be listed would show pod-less workloads, so it is left out.
	if deployments.err == nil && rs.err == nil {
		add(deployments.l.items, nil)
	}
	if statefulSets.err == nil {
		add(statefulSets.l.items, nil)
	}
	if daemonSets.err == nil {
		add(daemonSets.l.items, nil)
	}
	if jobs.err == nil {
		add(jobs.l.items, func(j *workloadItem) bool {
			_, owned := o.jobs[j.view.Namespace+"/"+j.view.Name]
			return !owned
		})
		if cronJobs.err == nil {
			add(cronJobs.l.items, nil)
		}
	}
	if services.err == nil {
		inv.ServiceEndpoints = addServiceAddresses(inv.Workloads, services.l.items, pods.l.items, o)
	}
	return inv
}

func addServiceAddresses(workloads []InventoryWorkload, services []Service, pods []podItem, owners owners) map[netip.AddrPort]InventoryService {
	serviceEndpoints := map[netip.AddrPort]InventoryService{}
	byKey := make(map[string]*InventoryWorkload, len(workloads))
	for i := range workloads {
		w := &workloads[i]
		byKey[workloadKey(w.Kind, w.Namespace, w.Name)] = w
	}
	podsByNamespace := make(map[string][]*podItem)
	for i := range pods {
		p := &pods[i]
		podsByNamespace[p.view.Namespace] = append(podsByNamespace[p.view.Namespace], p)
	}
	for _, service := range services {
		if len(service.Selector) == 0 || (service.Type != string(corev1.ServiceTypeClusterIP) && service.Type != string(corev1.ServiceTypeLoadBalancer)) {
			continue
		}
		ips := service.clusterIPs
		if len(ips) == 0 {
			ips = []string{service.ClusterIP}
		}
		var endpoints []netip.AddrPort
		for _, address := range ips {
			ip, err := netip.ParseAddr(address)
			if err != nil || ip.IsUnspecified() {
				continue
			}
			for _, p := range service.Ports {
				if p.Protocol == string(corev1.ProtocolTCP) && p.Port > 0 && p.Port <= 65535 {
					endpoints = append(endpoints, netip.AddrPortFrom(ip.Unmap(), uint16(p.Port)))
				}
			}
		}
		if len(endpoints) == 0 {
			continue
		}
		for _, pod := range podsByNamespace[service.Namespace] {
			if pod.view.Phase != string(corev1.PodRunning) || !selects(service.Selector, pod.labels) {
				continue
			}
			owner := owners.of(service.Namespace, pod.controller)
			if owner == nil {
				continue
			}
			if w := byKey[workloadKey(owner.Kind, service.Namespace, owner.Name)]; w != nil {
				for _, endpoint := range endpoints {
					serviceEndpoints[endpoint] = InventoryService{Namespace: service.Namespace, Name: service.Name}
					if !slices.Contains(w.ServiceAddresses, endpoint) {
						w.ServiceAddresses = append(w.ServiceAddresses, endpoint)
					}
				}
			}
		}
	}
	return serviceEndpoints
}
