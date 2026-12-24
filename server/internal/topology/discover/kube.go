package discover

import (
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

// Cluster is what the kube source reads of one Kubernetes cluster.
type Cluster struct {
	ID               int64
	Name             string
	Nodes            []ClusterNode
	Workloads        []Workload
	ServiceEndpoints map[netip.AddrPort]ClusterService
	// Truncated: the cluster holds more objects than were read, so the lists are incomplete.
	Truncated bool
	// Orphans counts the pods no workload owns.
	Orphans int
}

// ClusterService identifies the Kubernetes Service owning a ClusterIP endpoint.
type ClusterService struct {
	Namespace, Name string
}

// ClusterNode is a Kubernetes node: a machine of the cluster.
type ClusterNode struct {
	Name     string
	Hostname string
	// InternalIPs are its InternalIP addresses; external ones are left out, as NAT shares them.
	InternalIPs []string
	Ready       bool
}

// Workload is a Deployment, StatefulSet, DaemonSet, Job or CronJob with its pods folded in.
type Workload struct {
	Kind             string // as Kubernetes spells it: "Deployment", "StatefulSet", ...
	Namespace        string
	Name             string
	Status           string // package kube's verdict, stored as is
	Desired          int32
	Ready            int32
	Restarts         int32
	Pods             []string       // currently running pod names
	RecentPods       []string       // recently retired pod names still mapped to this workload for trace continuity
	Nodes            map[string]int // pods per node name
	ServiceAddresses []netip.AddrPort
}

// ServiceWorkload says a service's spans carry the k8s.* resource attributes of a workload.
// Exactly one of Deployment, StatefulSet and DaemonSet is expected to be set; Cluster is "" when
// the spans do not name their cluster.
type ServiceWorkload struct {
	Service       string
	Namespace     string // service.namespace
	Environment   string // deployment.environment
	Cluster       string // k8s.cluster.name
	KubeNamespace string // k8s.namespace.name
	Deployment    string
	StatefulSet   string
	DaemonSet     string
}

// ServiceHints are what telemetry says about where services run, for tying them to workloads.
type ServiceHints struct {
	Workloads []ServiceWorkload
	// Hosts whose host.name is a pod name: inside a container the host name is the pod's.
	Hosts []ServiceHost
}

// ClusterKey is the identity of a cluster's node.
func ClusterKey(id int64) string { return "kube:" + strconv.FormatInt(id, 10) }

// ClusterNodeKey is the identity of a Kubernetes node's host while it is not known as another machine.
func ClusterNodeKey(clusterID int64, name string) string {
	return ClusterKey(clusterID) + "/node/" + name
}

// WorkloadKey is the identity of a workload's node: cluster, namespace, kind and name.
func WorkloadKey(clusterID int64, namespace, kind, name string) string {
	return joinKey(strconv.FormatInt(clusterID, 10), namespace, kind, name)
}

// FromCluster derives a cluster, its machines and its workloads, and ties traced services to the
// workloads they run in.
//
// A Kubernetes node becomes a strict host: it joins the host an Edge or another source already
// knows only when that host has both one of its host names and one of its internal addresses, and
// is a host of its own, keyed by cluster and node name, otherwise. Pods and namespaces get no
// nodes of their own: a pod is folded into its workload, a namespace is an attribute.
//
// Services are referred to weakly by their key: a hint never renames or re-kinds a service.
func FromCluster(c Cluster, hints ServiceHints) Observation {
	b := newBuilder(SourceKube, c.Name)
	const clusterRef = "cluster"
	b.node(Node{Ref: clusterRef, Kind: KindCluster, Key: ClusterKey(c.ID), Name: c.Name,
		Attrs: map[string]any{AttrSubtype: "kubernetes", AttrKubeClusterID: c.ID}})

	hostRef := map[string]string{} // node name -> Ref
	for _, n := range c.Nodes {
		if n.Name == "" {
			continue
		}
		var aliases []Alias
		for _, name := range []string{n.Hostname, n.Name} {
			if host, ok := normHostname(name); ok {
				aliases = append(aliases, Alias{AliasHostname, host})
			}
		}
		for _, s := range n.InternalIPs {
			if ip, ok := normIP(s); ok {
				aliases = append(aliases, Alias{AliasIP, ip})
			}
		}
		ref := "node:" + n.Name
		b.node(Node{Ref: ref, Kind: KindHost, Key: ClusterNodeKey(c.ID, n.Name), Name: n.Name, Aliases: aliases, Strict: true,
			Attrs: map[string]any{AttrKubeReady: n.Ready}})
		b.edge(ref, clusterRef, BelongsTo, map[string]any{"via": "kube"})
		hostRef[n.Name] = ref
	}

	type workloadID struct{ namespace, kind, name string }
	byID := map[workloadID]string{}
	byPod := map[string]string{} // pod name -> workload Ref
	for _, w := range c.Workloads {
		if w.Name == "" || w.Kind == "" {
			continue
		}
		key := WorkloadKey(c.ID, w.Namespace, w.Kind, w.Name)
		ref := "wl:" + key
		b.node(Node{Ref: ref, Kind: KindWorkload, Key: key, Name: w.Name, Attrs: map[string]any{
			AttrSubtype: strings.ToLower(w.Kind), AttrKubeNamespace: w.Namespace,
			AttrKubeCluster: c.Name, AttrKubeClusterID: c.ID, AttrWorkloadStatus: w.Status,
			"desired": int(w.Desired), "ready": int(w.Ready), "restarts": int(w.Restarts), "pods": len(w.Pods),
		}})
		b.edge(ref, clusterRef, BelongsTo, map[string]any{"via": "kube"})
		for node, pods := range w.Nodes {
			if host, ok := hostRef[node]; ok && pods > 0 {
				b.edge(ref, host, RunsOn, map[string]any{"via": "kube", "pods": pods})
			}
		}
		byID[workloadID{w.Namespace, strings.ToLower(w.Kind), w.Name}] = ref
		for _, pod := range w.Pods {
			if name, ok := normHostname(pod); ok {
				byPod[name] = ref
			}
		}
		for _, pod := range w.RecentPods {
			if name, ok := normHostname(pod); ok {
				if _, exists := byPod[name]; !exists {
					byPod[name] = ref
				}
			}
		}
	}

	service := func(name, namespace, environment string) string {
		key := ServiceKey(namespace, environment, name)
		ref := "svc:" + key
		b.node(Node{Ref: ref, Kind: KindService, Key: key, Name: name, Weak: true,
			Attrs: map[string]any{AttrNamespace: namespace, AttrEnvironment: environment}})
		return ref
	}
	hinted := slices.Clone(hints.Workloads)
	slices.SortFunc(hinted, func(x, y ServiceWorkload) int {
		return strings.Compare(x.Service+"\x00"+x.Namespace+"\x00"+x.Environment, y.Service+"\x00"+y.Namespace+"\x00"+y.Environment)
	})
	for _, h := range hinted {
		if h.Service == "" || h.KubeNamespace == "" || (h.Cluster != "" && h.Cluster != c.Name) {
			continue
		}
		for _, candidate := range []workloadID{
			{h.KubeNamespace, "deployment", h.Deployment},
			{h.KubeNamespace, "statefulset", h.StatefulSet},
			{h.KubeNamespace, "daemonset", h.DaemonSet},
		} {
			if candidate.name == "" {
				continue
			}
			if ref, ok := byID[candidate]; ok {
				b.edge(service(h.Service, h.Namespace, h.Environment), ref, RunsOn, map[string]any{"via": "k8s_attributes"})
			}
		}
	}
	for _, h := range hints.Hosts {
		pod, ok := normHostname(h.Host)
		if !ok || h.Service == "" {
			continue
		}
		if ref, ok := byPod[pod]; ok {
			b.edge(service(h.Service, h.Namespace, h.Environment), ref, RunsOn, map[string]any{"via": "pod_name"})
		}
	}

	if c.Truncated {
		b.note("kube_truncated", nil)
	}
	if c.Orphans > 0 {
		b.note("kube_orphan_pods", map[string]any{"count": c.Orphans})
	}
	return b.finish()
}
