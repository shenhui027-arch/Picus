package discover

import "testing"

func TestFromCluster(t *testing.T) {
	c := Cluster{
		ID: 3, Name: "prod",
		Nodes: []ClusterNode{
			{Name: "node-a", Hostname: "Node-A.example.com", InternalIPs: []string{"10.0.0.11", "127.0.0.1"}, Ready: true},
			{Name: "node-b", InternalIPs: []string{"10.0.0.12"}},
		},
		Workloads: []Workload{
			{Kind: "Deployment", Namespace: "shop", Name: "order-api", Status: "degraded", Desired: 3, Ready: 2, Restarts: 4,
				Pods: []string{"order-api-pod-a", "order-api-pod-b", "order-api-pod-c"}, Nodes: map[string]int{"node-a": 2, "node-b": 1}},
			{Kind: "StatefulSet", Namespace: "shop", Name: "pay-db", Status: "healthy", Desired: 1, Ready: 1,
				Pods: []string{"pay-db-0"}, Nodes: map[string]int{"node-b": 1}},
			{Kind: "Deployment", Namespace: "ops", Name: "order-api", Status: "healthy", Desired: 1, Ready: 1,
				Pods: []string{"order-api-55c4-zzzzz"}, Nodes: map[string]int{"node-a": 1}},
		},
		Truncated: true, Orphans: 2,
	}
	hints := ServiceHints{
		Workloads: []ServiceWorkload{
			{Service: "order-api", Namespace: "shop", Environment: "prod", Cluster: "prod", KubeNamespace: "shop", Deployment: "order-api"},
			{Service: "ops-order", KubeNamespace: "ops", Deployment: "order-api"}, // no cluster name: matches by namespace and name
			{Service: "other", Cluster: "staging", KubeNamespace: "shop", Deployment: "order-api"},
			{Service: "ghost", KubeNamespace: "shop", Deployment: "missing"},
		},
		Hosts: []ServiceHost{
			{Service: "pay", Namespace: "shop", Environment: "prod", Host: "pay-db-0"},
			{Service: "plain", Host: "node-a"}, // a machine, not a pod
		},
	}
	o := derive(t, func() Observation { return FromCluster(c, hints) })
	if o.Source != SourceKube || o.Reporter != "prod" {
		t.Fatalf("source %q reporter %q", o.Source, o.Reporter)
	}

	cluster := byKey(t, o, KindCluster, "kube:3")
	if cluster.Name != "prod" || cluster.Attrs[AttrSubtype] != "kubernetes" {
		t.Errorf("cluster = %+v", cluster)
	}

	a := byAlias(t, o, AliasHostname, "node-a.example.com")
	if a.Kind != KindHost || a.Key != ClusterNodeKey(3, "node-a") || !a.Strict || a.Weak || !hasAlias(a, AliasHostname, "node-a") || !hasAlias(a, AliasIP, "10.0.0.11") || hasAlias(a, AliasIP, "127.0.0.1") {
		t.Errorf("node-a = %+v", a)
	}
	bNode := byAlias(t, o, AliasIP, "10.0.0.12")
	mustEdge(t, o, a, cluster, BelongsTo)
	mustEdge(t, o, bNode, cluster, BelongsTo)

	order := byKey(t, o, KindWorkload, WorkloadKey(3, "shop", "Deployment", "order-api"))
	db := byKey(t, o, KindWorkload, WorkloadKey(3, "shop", "StatefulSet", "pay-db"))
	opsOrder := byKey(t, o, KindWorkload, WorkloadKey(3, "ops", "Deployment", "order-api"))
	if order.Attrs[AttrKubeNamespace] != "shop" || order.Attrs[AttrSubtype] != "deployment" || order.Attrs[AttrWorkloadStatus] != "degraded" ||
		order.Attrs["ready"] != 2 || order.Attrs["desired"] != 3 || order.Attrs["restarts"] != 4 || order.Attrs["pods"] != 3 {
		t.Errorf("workload attrs = %v", order.Attrs)
	}
	mustEdge(t, o, order, cluster, BelongsTo)
	if e := mustEdge(t, o, order, a, RunsOn); e.Detail["pods"] != 2 || e.Detail["via"] != "kube" {
		t.Errorf("runs_on detail = %v", e.Detail)
	}
	mustEdge(t, o, order, bNode, RunsOn)
	mustEdge(t, o, db, bNode, RunsOn)
	noEdge(t, o, db, a, RunsOn)

	// Pods are folded into their workloads: no node is named after one.
	if pods := nodesWhere(o, func(n Node) bool { return n.Name == "pay-db-0" || n.Name == "order-api-pod-a" }); len(pods) != 0 {
		t.Errorf("pods became nodes: %+v", pods)
	}

	svc := byKey(t, o, KindService, ServiceKey("shop", "prod", "order-api"))
	if !svc.Weak {
		t.Error("a hinted service must be weak")
	}
	if e := mustEdge(t, o, svc, order, RunsOn); e.Detail["via"] != "k8s_attributes" {
		t.Errorf("k8s attributes edge = %v", e.Detail)
	}
	noEdge(t, o, svc, opsOrder, RunsOn)
	mustEdge(t, o, byKey(t, o, KindService, ServiceKey("", "", "ops-order")), opsOrder, RunsOn)
	if e := mustEdge(t, o, byKey(t, o, KindService, ServiceKey("shop", "prod", "pay")), db, RunsOn); e.Detail["via"] != "pod_name" {
		t.Errorf("pod name edge = %v", e.Detail)
	}
	for _, name := range []string{"other", "ghost", "plain"} {
		if found := nodesWhere(o, func(n Node) bool { return n.Kind == KindService && n.Name == name }); len(found) != 0 {
			t.Errorf("service %s should not be tied to the cluster: %+v", name, found)
		}
	}

	if len(notesWithCode(o, "kube_truncated")) != 1 {
		t.Error("want a kube_truncated note")
	}
	if n := notesWithCode(o, "kube_orphan_pods"); len(n) != 1 || n[0].Params["count"] != 2 {
		t.Errorf("orphan notes = %+v", n)
	}
}
