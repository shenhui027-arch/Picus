package kube

import (
	"net/netip"
	"time"
)

// The shapes below are what the console, the agent tool and the topology read. They are built
// from the API objects in convert.go and carry only what is shown: no environment variables, no
// annotations, no managed fields, and never the content of a Secret (a pod's reference to one is
// reduced to nothing at all).

// Reason is why something failed or is not available, as a stable code the console words plus
// parameters. Codes of a connection:
//
//	unreachable        detail            the API address did not answer (dial, DNS, timeout)
//	timeout                              the read exceeded the waiting limit
//	tls                detail            the certificate was not accepted
//	unauthorized                         401: the credentials were refused
//	forbidden          resource          403: the account may not list this resource
//	unavailable        status            5xx or 429: the API server is overloaded or failing
//	resource_unsupported resource        404 on a list: this cluster does not serve the resource
//	not_kubernetes     status            the address answered, but not like a Kubernetes API (other
//	                                     4xx, a redirect, a body that does not parse)
//	secret_unreadable                    the saved credentials cannot be opened
//	edge_offline                         the Edge has no tunnel right now
//	edge_outdated                        the Edge lacks kube.get or the required protocol
//	edge_not_configured                  the Edge was started without --kube-api
//	edge_busy                            the Edge is working on its maximum of requests
//	edge_missing                         the device no longer exists
//	too_large                            one answer exceeded the response body limit
//	failed             detail            anything else
type Reason struct {
	Code   string         `json:"code"`
	Params map[string]any `json:"params,omitempty"`
}

func (r *Reason) Error() string { return r.Code }

// Cluster is a configured cluster as the settings page and the cluster switcher show it.
type Cluster struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Mode       string `json:"mode"`                  // "direct" or "edge"
	APIURL     string `json:"api_url"`               // direct: the saved address; edge: what the Edge reports, "" when unknown
	DeviceID   *int64 `json:"device_id,omitempty"`   // edge
	DeviceName string `json:"device_name,omitempty"` // edge; "" when the device is gone
	AuthType   string `json:"auth_type"`             // "kubeconfig", "token" or "" (edge)
	HasSecret  bool   `json:"has_secret"`
	HasCA      bool   `json:"has_ca"`
	TLSVerify  bool   `json:"tls_verify"`
	// The last connection test. Status is "" before the first one, "ok", or a Reason code.
	Status       string         `json:"status"`
	StatusParams map[string]any `json:"status_params,omitempty"`
	Version      string         `json:"version"`
	CheckedAt    *time.Time     `json:"checked_at"`
	UpdatedAt    time.Time      `json:"updated_at"`
	UpdatedBy    string         `json:"updated_by"`
}

// Draft is the settings form. Direct mode takes either a kubeconfig or an address with a token
// (and optionally a CA); an update that brings neither keeps the saved credentials, provided the
// address did not change.
type Draft struct {
	Name string `json:"name"`
	Mode string `json:"mode"`
	// direct
	Kubeconfig string `json:"kubeconfig"`
	Context    string `json:"context"` // which context of the kubeconfig; "" selects current-context
	APIURL     string `json:"api_url"`
	Token      string `json:"token"`
	CA         string `json:"ca"` // PEM
	// edge
	DeviceID int64 `json:"device_id"`
}

// TestResult is the outcome of a connection test.
type TestResult struct {
	OK        bool    `json:"ok"`
	Reason    *Reason `json:"reason,omitempty"`
	Version   string  `json:"version,omitempty"` // "v1.33.1"
	LatencyMS int64   `json:"latency_ms"`
}

// Page is a slice of a cached list. Truncated: the cluster holds more objects of this resource
// than the platform reads at once (maxObjects), so the list and its total are a lower bound.
type Page[T any] struct {
	Items     []T       `json:"items"`
	Total     int       `json:"total"`
	Truncated bool      `json:"truncated"`
	FetchedAt time.Time `json:"fetched_at"`
}

// WorkloadPage is the workloads list: a Page plus the kinds that could not be listed (kind -> why;
// absent when every kind was listed). The other kinds are still in Items.
type WorkloadPage struct {
	Page[Workload]
	Missing map[string]Reason `json:"missing,omitempty"`
}

// EventBucket counts Normal and Warning event occurrences within one time slice.
type EventBucket struct {
	Time    time.Time `json:"time"`
	Normal  int       `json:"normal"`
	Warning int       `json:"warning"`
}

// EventReasonCount aggregates Warning event occurrences by Reason.
type EventReasonCount struct {
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}

// EventSummary summarizes all cached events in the requested namespace scope.
type EventSummary struct {
	Buckets []EventBucket      `json:"buckets"`
	Reasons []EventReasonCount `json:"reasons"`
}

// EventPage is the events list: a Page plus an additive summary over cached events in scope.
type EventPage struct {
	Page[Event]
	Summary *EventSummary `json:"summary,omitempty"`
}

type Namespace struct {
	Name      string    `json:"name"`
	Phase     string    `json:"phase"` // "Active", "Terminating"
	CreatedAt time.Time `json:"created_at"`
}

type Condition struct {
	Type    string     `json:"type"`
	Status  string     `json:"status"` // "True", "False", "Unknown"
	Reason  string     `json:"reason,omitempty"`
	Message string     `json:"message,omitempty"`
	Since   *time.Time `json:"since,omitempty"`
}

type Node struct {
	Name          string   `json:"name"`
	Status        string   `json:"status"` // "ready", "not_ready", "unknown"
	Unschedulable bool     `json:"unschedulable"`
	Roles         []string `json:"roles"`
	Version       string   `json:"version"` // kubelet
	InternalIP    string   `json:"internal_ip"`
	Hostname      string   `json:"hostname"`
	IPs           []string `json:"ips"` // every InternalIP and ExternalIP
	OSImage       string   `json:"os_image"`
	Kernel        string   `json:"kernel"`
	Runtime       string   `json:"runtime"`
	Arch          string   `json:"arch"`
	CPU           string   `json:"cpu"`          // capacity as the API writes it: "8"
	MemoryBytes   int64    `json:"memory_bytes"` // capacity
	PodCapacity   int64    `json:"pod_capacity"`
	// PodCount is nil when the pods could not be listed.
	PodCount *int `json:"pod_count"`
	// Pressures names the pressure conditions that are true: "MemoryPressure", "DiskPressure", "PIDPressure", "NetworkUnavailable".
	Pressures []string  `json:"pressures"`
	CreatedAt time.Time `json:"created_at"`
}

type Taint struct {
	Key    string `json:"key"`
	Value  string `json:"value,omitempty"`
	Effect string `json:"effect"`
}

type NodeDetail struct {
	Node
	Conditions []Condition       `json:"conditions"`
	Taints     []Taint           `json:"taints"`
	Labels     map[string]string `json:"labels"`
	Pods       []Pod             `json:"pods"`
	Events     []Event           `json:"events"`
}

// Workload kinds, as the API spells them.
const (
	KindDeployment  = "Deployment"
	KindStatefulSet = "StatefulSet"
	KindDaemonSet   = "DaemonSet"
	KindJob         = "Job"
	KindCronJob     = "CronJob"
)

// Workload is one Deployment, StatefulSet, DaemonSet, Job or CronJob.
//
// Status:
//
//	Deployment / StatefulSet / DaemonSet: "healthy" (ready == desired > 0), "idle" (desired == 0),
//	  "down" (ready == 0 < desired), "degraded" (0 < ready < desired)
//	Job: "complete", "failed", "running", "suspended", "pending"
//	CronJob: "suspended", "running" (a job is active), "scheduled"
type Workload struct {
	Kind      string   `json:"kind"`
	Namespace string   `json:"namespace"`
	Name      string   `json:"name"`
	Status    string   `json:"status"`
	Desired   int32    `json:"desired"`
	Ready     int32    `json:"ready"`
	Updated   int32    `json:"updated"`
	Available int32    `json:"available"`
	Images    []string `json:"images"`
	// Restarts sums the container restarts of the workload's pods; nil when the pods could not be listed.
	Restarts *int32 `json:"restarts"`
	// Job
	Succeeded  int32      `json:"succeeded,omitempty"`
	Failed     int32      `json:"failed,omitempty"`
	Active     int32      `json:"active,omitempty"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	// CronJob
	Schedule     string     `json:"schedule,omitempty"`
	LastSchedule *time.Time `json:"last_schedule,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
}

type WorkloadDetail struct {
	Workload
	Selector   map[string]string `json:"selector"`
	Labels     map[string]string `json:"labels"`
	Strategy   string            `json:"strategy,omitempty"` // "RollingUpdate", "Recreate", "OnDelete"
	Conditions []Condition       `json:"conditions"`
	Pods       []Pod             `json:"pods"`
	Events     []Event           `json:"events"`
}

// OwnerRef names the workload a pod belongs to after following ReplicaSet -> Deployment and
// Job -> CronJob; a pod nobody owns has none.
type OwnerRef struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// Termination is how a container last ended.
type Termination struct {
	Reason     string     `json:"reason"` // "OOMKilled", "Error", "Completed"
	ExitCode   int32      `json:"exit_code"`
	Signal     int32      `json:"signal,omitempty"`
	Message    string     `json:"message,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

type Container struct {
	Name     string `json:"name"`
	Image    string `json:"image"`
	Init     bool   `json:"init,omitempty"`
	Sidecar  bool   `json:"sidecar,omitempty"`
	Ready    bool   `json:"ready"`
	Restarts int32  `json:"restarts"`
	State    string `json:"state"` // "running", "waiting", "terminated", "" when the kubelet has not reported yet
	// Reason and Message explain a waiting or terminated State: "CrashLoopBackOff", "ImagePullBackOff", "OOMKilled".
	Reason    string     `json:"reason,omitempty"`
	Message   string     `json:"message,omitempty"`
	ExitCode  *int32     `json:"exit_code,omitempty"` // of a terminated State
	StartedAt *time.Time `json:"started_at,omitempty"`
	// LastTermination is the previous run of the container, when it has restarted.
	LastTermination *Termination `json:"last_termination,omitempty"`
	// Resources holds the CPU and memory quantities configured on the container spec.
	Resources ContainerResources `json:"resources,omitzero"`
}

type ContainerResources struct {
	Requests ResourceAmounts `json:"requests,omitzero"`
	Limits   ResourceAmounts `json:"limits,omitzero"`
}

type ResourceAmounts struct {
	CPU    string `json:"cpu,omitempty"`
	Memory string `json:"memory,omitempty"`
}

// Pod is one pod. Status is the status column the API server computes for its table view (the
// pod list is asked for as a meta.k8s.io/v1 Table), the same text kubectl get pods shows:
// "Running", "CrashLoopBackOff", "Init:1/2", ...; "" when the answer carried no such column.
//
// Health is Picus's own bucket for colour, from phase, deletion, readiness and container states
// (never from Status), first rule that applies:
//
//	done   phase Succeeded
//	error  phase Failed
//	warn   being deleted (deletionTimestamp set)
//	error  a container (init included) waits for a reason other than ContainerCreating /
//	       PodInitializing, or ended with a non-zero exit code
//	ok     phase Running and every container ready
//	warn   anything else (pending, not ready, unknown)
type Pod struct {
	Namespace  string      `json:"namespace"`
	Name       string      `json:"name"`
	Phase      string      `json:"phase"`
	Status     string      `json:"status"`
	Health     string      `json:"health"`
	Ready      int         `json:"ready"` // ready containers
	Total      int         `json:"total"` // containers, init containers not counted
	Restarts   int32       `json:"restarts"`
	Node       string      `json:"node"`
	PodIP      string      `json:"pod_ip"`
	HostIP     string      `json:"host_ip"`
	Owner      *OwnerRef   `json:"owner"`
	Containers []Container `json:"containers"`
	QoS        string      `json:"qos"`
	CreatedAt  time.Time   `json:"created_at"`
	StartedAt  *time.Time  `json:"started_at"`
}

type PodDetail struct {
	Pod
	Labels     map[string]string `json:"labels"`
	Conditions []Condition       `json:"conditions"`
	Events     []Event           `json:"events"`
}

type ServicePort struct {
	Name       string `json:"name,omitempty"`
	Port       int32  `json:"port"`
	TargetPort string `json:"target_port"`
	NodePort   int32  `json:"node_port,omitempty"`
	Protocol   string `json:"protocol"`
}

type Service struct {
	Namespace   string `json:"namespace"`
	Name        string `json:"name"`
	Type        string `json:"type"` // "ClusterIP", "NodePort", "LoadBalancer", "ExternalName"
	ClusterIP   string `json:"cluster_ip"`
	clusterIPs  []string
	ExternalIPs []string          `json:"external_ips"` // load balancer addresses and spec.externalIPs
	Ports       []ServicePort     `json:"ports"`
	Selector    map[string]string `json:"selector"`
	// PodsReady / PodsTotal count the pods the selector matches; nil for a service without a
	// selector or when the pods could not be listed.
	PodsReady *int      `json:"pods_ready"`
	PodsTotal *int      `json:"pods_total"`
	CreatedAt time.Time `json:"created_at"`
}

type IngressRule struct {
	Host     string `json:"host"`
	Path     string `json:"path"`
	PathType string `json:"path_type,omitempty"`
	Service  string `json:"service"`
	Port     string `json:"port"`
}

type Ingress struct {
	Namespace string        `json:"namespace"`
	Name      string        `json:"name"`
	Class     string        `json:"class"`
	Hosts     []string      `json:"hosts"`
	Rules     []IngressRule `json:"rules"`
	TLSHosts  []string      `json:"tls_hosts"`
	Addresses []string      `json:"addresses"`
	CreatedAt time.Time     `json:"created_at"`
}

type EventObject struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

type Event struct {
	Namespace string      `json:"namespace"`
	Type      string      `json:"type"` // "Normal", "Warning"
	Reason    string      `json:"reason"`
	Message   string      `json:"message"`
	Object    EventObject `json:"object"`
	Count     int32       `json:"count"`
	Source    string      `json:"source"` // reporting component
	FirstSeen *time.Time  `json:"first_seen"`
	LastSeen  *time.Time  `json:"last_seen"`
}

// Tally counts things and how many of them are fine.
type Tally struct {
	Total   int `json:"total"`
	Healthy int `json:"healthy"`
}

// Overview summarizes one cluster. A section whose resource could not be listed is nil and named
// in Missing with the reason, so a partial answer is shown as partial.
type Overview struct {
	Version     string            `json:"version"`
	Nodes       *Tally            `json:"nodes"`
	Namespaces  *int              `json:"namespaces"`
	Pods        *PodTally         `json:"pods"`
	Workloads   map[string]*Tally `json:"workloads"` // by kind; a kind that could not be listed is absent
	CPUCores    *float64          `json:"cpu_cores"` // capacity of all nodes
	MemoryBytes *int64            `json:"memory_bytes"`
	// Unhealthy, Restarting and Warnings are nil, not empty, when what they are built from could not
	// be listed (every workload kind, pods, events): unknown is not the same as none.
	//
	// Unhealthy lists the workloads that are down, degraded or failed, worst first, at most 10.
	Unhealthy []Workload `json:"unhealthy"`
	// Restarting lists the pods with the most restarts (restarts > 0) or in an error state, at most 10.
	Restarting []Pod `json:"restarting"`
	// Warnings are the latest Warning events, newest first, at most 10; WarningCount counts all of the last hour.
	Warnings     []Event           `json:"warnings"`
	WarningCount *int              `json:"warning_count"`
	Missing      map[string]Reason `json:"missing,omitempty"` // resource -> why it could not be listed
	// Truncated names the resources whose list was cut at maxObjects (sorted). Every count taken
	// from such a resource is a lower bound, and the health tallies and the Unhealthy, Restarting
	// and Warnings lists built from it are partial.
	Truncated []string  `json:"truncated,omitempty"`
	FetchedAt time.Time `json:"fetched_at"`
}

type PodTally struct {
	Total     int `json:"total"`
	Running   int `json:"running"`
	Pending   int `json:"pending"`
	Failed    int `json:"failed"`
	Succeeded int `json:"succeeded"`
	// Unhealthy counts pods whose Health is "error" or "warn".
	Unhealthy int `json:"unhealthy"`
}

// Logs is the tail of one container's log.
type Logs struct {
	Container string `json:"container"`
	Text      string `json:"text"`
	Lines     int    `json:"lines"`
	// Truncated: the tail was cut at maxLogBytes, so fewer lines than asked came back.
	Truncated bool `json:"truncated"`
}

// Inventory is what the topology reads of one cluster: its nodes and its workloads with where
// their pods run. Pods are not listed one by one; they are folded into their workload.
type Inventory struct {
	ClusterID int64
	Cluster   string
	// Err is set when the cluster could not be read; Nodes and Workloads are then empty.
	Err       *Reason
	Truncated bool
	// Resources describes the actual lists used, including cached reads and owner lookups.
	Resources map[string]InventoryResource
	Nodes     []InventoryNode
	Workloads []InventoryWorkload
	// ServiceEndpoints identifies the Service owning each workload's TCP ClusterIP endpoint.
	ServiceEndpoints map[netip.AddrPort]InventoryService `json:"-"`
	// Orphans counts the pods no workload owns.
	Orphans int
}

type InventoryResource struct {
	At        time.Time
	Truncated bool
	Failed    bool
}

type InventoryService struct {
	Namespace, Name string
}

type InventoryNode struct {
	Name     string
	Hostname string
	IPs      []string
	// InternalIPs are only the addresses of type InternalIP.
	InternalIPs []string
	Ready       bool
	Version     string
}

type InventoryWorkload struct {
	Kind      string
	Namespace string
	Name      string
	Status    string
	Desired   int32
	Ready     int32
	Restarts  int32
	// Pods are the names of its pods; a telemetry source naming a pod as host.name leads here.
	Pods []string
	// Nodes counts its pods per node name.
	Nodes map[string]int
	// ServiceAddresses are the TCP ClusterIP endpoints selecting this workload's pods.
	ServiceAddresses []netip.AddrPort
}
