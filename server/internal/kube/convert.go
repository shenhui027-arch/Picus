package kube

import (
	"fmt"
	"sort"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"picus/internal/textutil"
)

// This file turns API objects into what the cache keeps: the views of views.go plus the few facts
// the details and the ownership links need (the *Item types). An API object is converted as soon
// as its page is read and then dropped, so the cache never holds environment variables, volumes,
// annotations or managed fields. Everything here is pure: no client, no clock.

const (
	maxContainerMessage = 500
	maxEventMessage     = 1000
)

func timePtr(t metav1.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	v := t.Time
	return &v
}

func derefTime(t *metav1.Time) metav1.Time {
	if t == nil {
		return metav1.Time{}
	}
	return *t
}

func copyLabels(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func selectorLabels(s *metav1.LabelSelector) map[string]string {
	if s == nil {
		return map[string]string{}
	}
	return copyLabels(s.MatchLabels)
}

// condition builds one Condition; the API's condition types differ per resource but share these fields.
func condition(typ, status, reason, message string, since metav1.Time) Condition {
	return Condition{Type: typ, Status: status, Reason: reason, Message: textutil.CutRunes(message, maxContainerMessage), Since: timePtr(since)}
}

// controllerOf returns the controller owner reference as kind and name; nil when there is none.
func controllerOf(refs []metav1.OwnerReference) *OwnerRef {
	for i := range refs {
		if refs[i].Controller != nil && *refs[i].Controller {
			return &OwnerRef{Kind: refs[i].Kind, Name: refs[i].Name}
		}
	}
	return nil
}

func namespaceView(n *corev1.Namespace) Namespace {
	return Namespace{Name: n.Name, Phase: string(n.Status.Phase), CreatedAt: n.CreationTimestamp.Time}
}

// nodeItem is a cached node: its view (without PodCount) and what the detail and the totals need.
type nodeItem struct {
	view        Node
	internalIPs []string
	cpuCores    float64
	conditions  []Condition
	taints      []Taint
	labels      map[string]string
}

// nodeItemOf builds a nodeItem. Status follows the Ready condition ("True" -> "ready", "False" ->
// "not_ready", otherwise "unknown"). Roles come from the labels node-role.kubernetes.io/<role>,
// sorted. Hostname is the address of type Hostname, falling back to the label
// kubernetes.io/hostname, then the name.
func nodeItemOf(n *corev1.Node) nodeItem {
	status := "unknown"
	for _, c := range n.Status.Conditions {
		if c.Type == corev1.NodeReady {
			switch c.Status {
			case corev1.ConditionTrue:
				status = "ready"
			case corev1.ConditionFalse:
				status = "not_ready"
			}
		}
	}
	roles := []string{}
	for k := range n.Labels {
		if role, ok := strings.CutPrefix(k, "node-role.kubernetes.io/"); ok && role != "" {
			roles = append(roles, role)
		}
	}
	sort.Strings(roles)

	var hostname string
	ips, internal := []string{}, []string{}
	for _, a := range n.Status.Addresses {
		switch a.Type {
		case corev1.NodeInternalIP:
			internal = append(internal, a.Address)
			ips = append(ips, a.Address)
		case corev1.NodeExternalIP:
			ips = append(ips, a.Address)
		case corev1.NodeHostName:
			if hostname == "" {
				hostname = a.Address
			}
		}
	}
	if hostname == "" {
		hostname = n.Labels["kubernetes.io/hostname"]
	}
	if hostname == "" {
		hostname = n.Name
	}
	internalIP := ""
	if len(internal) > 0 {
		internalIP = internal[0]
	}

	pressures := []string{}
	for _, t := range []corev1.NodeConditionType{corev1.NodeMemoryPressure, corev1.NodeDiskPressure, corev1.NodePIDPressure, corev1.NodeNetworkUnavailable} {
		for _, c := range n.Status.Conditions {
			if c.Type == t && c.Status == corev1.ConditionTrue {
				pressures = append(pressures, string(t))
			}
		}
	}
	conditions := make([]Condition, 0, len(n.Status.Conditions))
	for _, c := range n.Status.Conditions {
		conditions = append(conditions, condition(string(c.Type), string(c.Status), c.Reason, c.Message, c.LastTransitionTime))
	}
	taints := make([]Taint, 0, len(n.Spec.Taints))
	for _, t := range n.Spec.Taints {
		taints = append(taints, Taint{Key: t.Key, Value: t.Value, Effect: string(t.Effect)})
	}

	info := n.Status.NodeInfo
	cpu := n.Status.Capacity[corev1.ResourceCPU]
	memory := n.Status.Capacity[corev1.ResourceMemory]
	pods := n.Status.Capacity[corev1.ResourcePods]
	return nodeItem{
		view: Node{
			Name:          n.Name,
			Status:        status,
			Unschedulable: n.Spec.Unschedulable,
			Roles:         roles,
			Version:       info.KubeletVersion,
			InternalIP:    internalIP,
			Hostname:      hostname,
			IPs:           ips,
			OSImage:       info.OSImage,
			Kernel:        info.KernelVersion,
			Runtime:       info.ContainerRuntimeVersion,
			Arch:          info.Architecture,
			CPU:           cpu.String(),
			MemoryBytes:   memory.Value(),
			PodCapacity:   pods.Value(),
			Pressures:     pressures,
			CreatedAt:     n.CreationTimestamp.Time,
		},
		internalIPs: internal,
		cpuCores:    cpu.AsApproximateFloat64(),
		conditions:  conditions,
		taints:      taints,
		labels:      copyLabels(n.Labels),
	}
}

// owners resolves a pod's owning workload: a ReplicaSet owned by a Deployment leads to the
// Deployment, a Job owned by a CronJob to the CronJob; a ReplicaSet or Job that is not in the maps
// (not listed, or truncated) is reported as itself.
type owners struct {
	replicaSets map[string]OwnerRef // "<namespace>/<replicaset>" -> its Deployment
	jobs        map[string]OwnerRef // "<namespace>/<job>" -> its CronJob
}

func ownersOf(replicaSets []ownerItem, jobs []workloadItem) owners {
	o := owners{replicaSets: map[string]OwnerRef{}, jobs: map[string]OwnerRef{}}
	for _, rs := range replicaSets {
		if rs.controller != nil && rs.controller.Kind == KindDeployment {
			o.replicaSets[rs.namespace+"/"+rs.name] = *rs.controller
		}
	}
	for i := range jobs {
		j := &jobs[i]
		if j.controller != nil && j.controller.Kind == KindCronJob {
			o.jobs[j.view.Namespace+"/"+j.view.Name] = *j.controller
		}
	}
	return o
}

// of returns the workload a pod of namespace with the given controller belongs to; nil when it
// has none (a bare pod, or a static pod whose controller is its Node).
func (o owners) of(namespace string, controller *OwnerRef) *OwnerRef {
	if controller == nil || controller.Kind == "Node" {
		return nil
	}
	key := namespace + "/" + controller.Name
	switch controller.Kind {
	case "ReplicaSet":
		if d, ok := o.replicaSets[key]; ok {
			return &d
		}
	case "Job":
		if c, ok := o.jobs[key]; ok {
			return &c
		}
	}
	ref := *controller
	return &ref
}

// podItem is a cached pod: its view with Owner unset (ownership depends on the replicaset and job
// lists, resolved when the view is served) and the facts the details, services and ownership need.
type podItem struct {
	view       Pod
	uid        string
	controller *OwnerRef
	labels     map[string]string
	conditions []Condition
	ready      bool // the Ready condition is True
}

// withOwner returns the view with Owner resolved through o.
func (it *podItem) withOwner(o owners) Pod {
	v := it.view
	v.Owner = o.of(v.Namespace, it.controller)
	return v
}

// terminal reports whether the pod has ended (succeeded or failed).
func (it *podItem) terminal() bool {
	return it.view.Phase == string(corev1.PodSucceeded) || it.view.Phase == string(corev1.PodFailed)
}

func resourceAmounts(list corev1.ResourceList) ResourceAmounts {
	var out ResourceAmounts
	if cpu, ok := list[corev1.ResourceCPU]; ok {
		out.CPU = cpu.String()
	}
	if memory, ok := list[corev1.ResourceMemory]; ok {
		out.Memory = memory.String()
	}
	return out
}

func containerView(spec corev1.Container, init bool, st *corev1.ContainerStatus) Container {
	c := Container{Name: spec.Name, Image: spec.Image, Init: init,
		Resources: ContainerResources{Requests: resourceAmounts(spec.Resources.Requests), Limits: resourceAmounts(spec.Resources.Limits)}}
	if st == nil {
		return c
	}
	c.Ready = st.Ready
	c.Restarts = st.RestartCount
	switch {
	case st.State.Running != nil:
		c.State = "running"
		c.StartedAt = timePtr(st.State.Running.StartedAt)
	case st.State.Waiting != nil:
		c.State = "waiting"
		c.Reason = st.State.Waiting.Reason
		c.Message = textutil.CutRunes(st.State.Waiting.Message, maxContainerMessage)
	case st.State.Terminated != nil:
		t := st.State.Terminated
		c.State = "terminated"
		c.Reason = t.Reason
		c.Message = textutil.CutRunes(t.Message, maxContainerMessage)
		code := t.ExitCode
		c.ExitCode = &code
		c.StartedAt = timePtr(t.StartedAt)
	}
	if t := st.LastTerminationState.Terminated; t != nil {
		c.LastTermination = &Termination{Reason: t.Reason, ExitCode: t.ExitCode, Signal: t.Signal,
			Message: textutil.CutRunes(t.Message, maxContainerMessage), FinishedAt: timePtr(t.FinishedAt)}
	}
	return c
}

// podItemOf builds a podItem from a pod and the Status cell the API server computed for it in the
// Table answer ("" when the answer had none). Containers lists init containers first (Init: true,
// Sidecar: true when their restart policy is Always) and takes State, Reason, Message, ExitCode,
// StartedAt and LastTermination from the container statuses; messages are cut to 500 characters.
// Environment variables, volumes and anything naming
// a Secret are not copied.
func podItemOf(p *corev1.Pod, status string) podItem {
	statuses := map[string]*corev1.ContainerStatus{}
	for i := range p.Status.InitContainerStatuses {
		statuses["init/"+p.Status.InitContainerStatuses[i].Name] = &p.Status.InitContainerStatuses[i]
	}
	for i := range p.Status.ContainerStatuses {
		statuses[p.Status.ContainerStatuses[i].Name] = &p.Status.ContainerStatuses[i]
	}
	containers := make([]Container, 0, len(p.Spec.InitContainers)+len(p.Spec.Containers))
	for _, c := range p.Spec.InitContainers {
		v := containerView(c, true, statuses["init/"+c.Name])
		v.Sidecar = c.RestartPolicy != nil && *c.RestartPolicy == corev1.ContainerRestartPolicyAlways
		containers = append(containers, v)
	}
	ready := 0
	var restarts int32
	for _, c := range p.Spec.Containers {
		v := containerView(c, false, statuses[c.Name])
		if v.Ready {
			ready++
		}
		restarts += v.Restarts
		containers = append(containers, v)
	}
	view := Pod{
		Namespace:  p.Namespace,
		Name:       p.Name,
		Phase:      string(p.Status.Phase),
		Status:     status,
		Ready:      ready,
		Total:      len(p.Spec.Containers),
		Restarts:   restarts,
		Node:       p.Spec.NodeName,
		PodIP:      p.Status.PodIP,
		HostIP:     p.Status.HostIP,
		Containers: containers,
		QoS:        string(p.Status.QOSClass),
		CreatedAt:  p.CreationTimestamp.Time,
		StartedAt:  timePtr(derefTime(p.Status.StartTime)),
	}
	view.Health = podHealth(&view, p.DeletionTimestamp != nil)

	it := podItem{view: view, uid: string(p.UID), controller: controllerOf(p.OwnerReferences), labels: copyLabels(p.Labels),
		conditions: make([]Condition, 0, len(p.Status.Conditions))}
	for _, c := range p.Status.Conditions {
		it.conditions = append(it.conditions, condition(string(c.Type), string(c.Status), c.Reason, c.Message, c.LastTransitionTime))
		if c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue {
			it.ready = true
		}
	}
	return it
}

// podHealth buckets a pod by the rules on Pod, from its phase, whether it is being deleted, its
// ready containers and its containers' states. It never reads the Status text.
func podHealth(v *Pod, deleting bool) string {
	switch {
	case v.Phase == string(corev1.PodSucceeded):
		return "done"
	case v.Phase == string(corev1.PodFailed):
		return "error"
	case deleting:
		return "warn"
	}
	for _, c := range v.Containers {
		if containerFailing(c) {
			return "error"
		}
	}
	if v.Phase == string(corev1.PodRunning) && v.Total > 0 && v.Ready == v.Total {
		return "ok"
	}
	return "warn"
}

// containerFailing: the container waits for a reason other than being created, or ended with a
// non-zero exit code.
func containerFailing(c Container) bool {
	switch c.State {
	case "waiting":
		return c.Reason != "" && c.Reason != "ContainerCreating" && c.Reason != "PodInitializing"
	case "terminated":
		return c.ExitCode != nil && *c.ExitCode != 0
	}
	return false
}

// tableStatus returns the cell of the column named "Status" in cells, given the table's column
// definitions; "" when there is no such column or the cell is not a string.
func tableStatus(columns []metav1.TableColumnDefinition, cells []any) string {
	for i, col := range columns {
		if col.Name != "Status" {
			continue
		}
		if i < len(cells) {
			if s, ok := cells[i].(string); ok {
				return s
			}
		}
		return ""
	}
	return ""
}

// podStats sums what the pod lists say of each workload: pod names, restarts, pods per node.
type podStats struct {
	pods     []string
	restarts int32
	nodes    map[string]int
}

// statsByOwner groups pods by owning workload, keyed "<Kind>/<namespace>/<name>"; orphans counts
// the pods without one.
func statsByOwner(pods []podItem, o owners) (byOwner map[string]*podStats, orphans int) {
	byOwner = map[string]*podStats{}
	for i := range pods {
		p := &pods[i]
		ref := o.of(p.view.Namespace, p.controller)
		if ref == nil {
			orphans++
			continue
		}
		key := workloadKey(ref.Kind, p.view.Namespace, ref.Name)
		s := byOwner[key]
		if s == nil {
			s = &podStats{nodes: map[string]int{}}
			byOwner[key] = s
		}
		s.pods = append(s.pods, p.view.Name)
		s.restarts += p.view.Restarts
		if p.view.Node != "" {
			s.nodes[p.view.Node]++
		}
	}
	return byOwner, orphans
}

func workloadKey(kind, namespace, name string) string { return kind + "/" + namespace + "/" + name }

// workloadItem is a cached workload: its view (Restarts unset) and what its detail and the
// ownership links need. controller is set for a Job a CronJob owns.
type workloadItem struct {
	view               Workload
	selector, labels   map[string]string
	strategy, revision string
	conditions         []Condition
	controller         *OwnerRef
	updatedAt          *time.Time
	generation         int64
}

// The workload items. Desired is spec.replicas (default 1) for a Deployment or StatefulSet and
// status.desiredNumberScheduled for a DaemonSet; Images are the pod template's container images,
// in order, without duplicates.

func imagesOf(containers []corev1.Container) []string {
	out := make([]string, 0, len(containers))
	seen := map[string]bool{}
	for _, c := range containers {
		if !seen[c.Image] {
			seen[c.Image] = true
			out = append(out, c.Image)
		}
	}
	return out
}

func replicasOf(r *int32) int32 {
	if r == nil {
		return 1
	}
	return *r
}

func deploymentItemOf(d *appsv1.Deployment) workloadItem {
	desired := replicasOf(d.Spec.Replicas)
	it := workloadItem{
		view: Workload{Kind: KindDeployment, Namespace: d.Namespace, Name: d.Name,
			Status: workloadStatus(desired, d.Status.ReadyReplicas), Desired: desired, Ready: d.Status.ReadyReplicas,
			Updated: d.Status.UpdatedReplicas, Available: d.Status.AvailableReplicas,
			Images: imagesOf(d.Spec.Template.Spec.Containers), CreatedAt: d.CreationTimestamp.Time},
		selector: selectorLabels(d.Spec.Selector), labels: copyLabels(d.Labels), strategy: string(d.Spec.Strategy.Type),
		conditions: make([]Condition, 0, len(d.Status.Conditions)), revision: deploymentRevision(d.Annotations), generation: d.Generation,
	}
	for _, c := range d.Status.Conditions {
		it.conditions = append(it.conditions, condition(string(c.Type), string(c.Status), c.Reason, c.Message, c.LastTransitionTime))
		it.updatedAt = newerTimePtr(newerTimePtr(it.updatedAt, c.LastUpdateTime), c.LastTransitionTime)
	}
	return it
}

func statefulSetItemOf(s *appsv1.StatefulSet) workloadItem {
	desired := replicasOf(s.Spec.Replicas)
	it := workloadItem{
		view: Workload{Kind: KindStatefulSet, Namespace: s.Namespace, Name: s.Name,
			Status: workloadStatus(desired, s.Status.ReadyReplicas), Desired: desired, Ready: s.Status.ReadyReplicas,
			Updated: s.Status.UpdatedReplicas, Available: s.Status.AvailableReplicas,
			Images: imagesOf(s.Spec.Template.Spec.Containers), CreatedAt: s.CreationTimestamp.Time},
		selector: selectorLabels(s.Spec.Selector), labels: copyLabels(s.Labels), strategy: string(s.Spec.UpdateStrategy.Type),
		conditions: make([]Condition, 0, len(s.Status.Conditions)), revision: statefulSetRevision(s), generation: s.Generation,
	}
	for _, c := range s.Status.Conditions {
		it.conditions = append(it.conditions, condition(string(c.Type), string(c.Status), c.Reason, c.Message, c.LastTransitionTime))
		it.updatedAt = newerTimePtr(it.updatedAt, c.LastTransitionTime)
	}
	return it
}

func daemonSetItemOf(d *appsv1.DaemonSet) workloadItem {
	desired := d.Status.DesiredNumberScheduled
	it := workloadItem{
		view: Workload{Kind: KindDaemonSet, Namespace: d.Namespace, Name: d.Name,
			Status: workloadStatus(desired, d.Status.NumberReady), Desired: desired, Ready: d.Status.NumberReady,
			Updated: d.Status.UpdatedNumberScheduled, Available: d.Status.NumberAvailable,
			Images: imagesOf(d.Spec.Template.Spec.Containers), CreatedAt: d.CreationTimestamp.Time},
		selector: selectorLabels(d.Spec.Selector), labels: copyLabels(d.Labels), strategy: string(d.Spec.UpdateStrategy.Type),
		conditions: make([]Condition, 0, len(d.Status.Conditions)), revision: daemonSetRevision(d), generation: d.Generation,
	}
	for _, c := range d.Status.Conditions {
		it.conditions = append(it.conditions, condition(string(c.Type), string(c.Status), c.Reason, c.Message, c.LastTransitionTime))
		it.updatedAt = newerTimePtr(it.updatedAt, c.LastTransitionTime)
	}
	return it
}

func jobCondition(j *batchv1.Job, t batchv1.JobConditionType) *batchv1.JobCondition {
	for i := range j.Status.Conditions {
		if c := &j.Status.Conditions[i]; c.Type == t && c.Status == corev1.ConditionTrue {
			return c
		}
	}
	return nil
}

// jobItemOf: Desired is spec.completions (default 1), Ready is status.succeeded. Status: "failed"
// when the Failed condition is true, "complete" when Complete is, "suspended" when spec.suspend,
// "running" when status.active > 0, else "pending".
func jobItemOf(j *batchv1.Job) workloadItem {
	desired := int32(1)
	if j.Spec.Completions != nil {
		desired = *j.Spec.Completions
	}
	failed, complete := jobCondition(j, batchv1.JobFailed), jobCondition(j, batchv1.JobComplete)
	status := "pending"
	switch {
	case failed != nil:
		status = "failed"
	case complete != nil:
		status = "complete"
	case j.Spec.Suspend != nil && *j.Spec.Suspend:
		status = "suspended"
	case j.Status.Active > 0:
		status = "running"
	}
	w := Workload{Kind: KindJob, Namespace: j.Namespace, Name: j.Name, Status: status,
		Desired: desired, Ready: j.Status.Succeeded, Images: imagesOf(j.Spec.Template.Spec.Containers),
		Succeeded: j.Status.Succeeded, Failed: j.Status.Failed, Active: j.Status.Active,
		StartedAt: timePtr(derefTime(j.Status.StartTime)), FinishedAt: timePtr(derefTime(j.Status.CompletionTime)),
		CreatedAt: j.CreationTimestamp.Time}
	if w.FinishedAt == nil && failed != nil {
		w.FinishedAt = timePtr(failed.LastTransitionTime)
	}
	it := workloadItem{view: w, selector: selectorLabels(j.Spec.Selector), labels: copyLabels(j.Labels),
		conditions: make([]Condition, 0, len(j.Status.Conditions)), controller: controllerOf(j.OwnerReferences)}
	for _, c := range j.Status.Conditions {
		it.conditions = append(it.conditions, condition(string(c.Type), string(c.Status), c.Reason, c.Message, c.LastTransitionTime))
	}
	return it
}

func cronJobItemOf(c *batchv1.CronJob) workloadItem {
	status := "scheduled"
	switch {
	case c.Spec.Suspend != nil && *c.Spec.Suspend:
		status = "suspended"
	case len(c.Status.Active) > 0:
		status = "running"
	}
	return workloadItem{
		view: Workload{Kind: KindCronJob, Namespace: c.Namespace, Name: c.Name, Status: status,
			Images: imagesOf(c.Spec.JobTemplate.Spec.Template.Spec.Containers), Active: int32(len(c.Status.Active)),
			Schedule: c.Spec.Schedule, LastSchedule: timePtr(derefTime(c.Status.LastScheduleTime)),
			CreatedAt: c.CreationTimestamp.Time},
		selector: map[string]string{}, labels: copyLabels(c.Labels), conditions: []Condition{},
	}
}

// workloadStatus is the status of a Deployment, StatefulSet or DaemonSet (see Workload).
func workloadStatus(desired, ready int32) string {
	switch {
	case desired == 0:
		return "idle"
	case ready == 0:
		return "down"
	case ready < desired:
		return "degraded"
	}
	return "healthy"
}

// unhealthyStatus reports whether a workload status counts as unhealthy.
func unhealthyStatus(status string) bool {
	return status == "down" || status == "degraded" || status == "failed"
}

func loadBalancerAddresses(ingress []corev1.LoadBalancerIngress) []string {
	out := []string{}
	for _, i := range ingress {
		switch {
		case i.IP != "":
			out = append(out, i.IP)
		case i.Hostname != "":
			out = append(out, i.Hostname)
		}
	}
	return out
}

// serviceView builds a Service without the pod counts.
func serviceView(s *corev1.Service) Service {
	external := loadBalancerAddresses(s.Status.LoadBalancer.Ingress)
	external = append(external, s.Spec.ExternalIPs...)
	ports := make([]ServicePort, 0, len(s.Spec.Ports))
	for _, p := range s.Spec.Ports {
		target := p.TargetPort.String()
		if p.TargetPort.IntValue() == 0 && p.TargetPort.StrVal == "" {
			target = fmt.Sprint(p.Port)
		}
		protocol := string(p.Protocol)
		if protocol == "" {
			protocol = string(corev1.ProtocolTCP)
		}
		ports = append(ports, ServicePort{Name: p.Name, Port: p.Port, TargetPort: target, NodePort: p.NodePort, Protocol: protocol})
	}
	return Service{Namespace: s.Namespace, Name: s.Name, Type: string(s.Spec.Type), ClusterIP: s.Spec.ClusterIP,
		clusterIPs: s.Spec.ClusterIPs, ExternalIPs: external, Ports: ports, Selector: copyLabels(s.Spec.Selector), CreatedAt: s.CreationTimestamp.Time}
}

// selects reports whether the selector (non-empty) matches the labels.
func selects(selector, labels map[string]string) bool {
	if len(selector) == 0 {
		return false
	}
	for k, v := range selector {
		if got, ok := labels[k]; !ok || got != v {
			return false
		}
	}
	return true
}

func ingressView(i *networkingv1.Ingress) Ingress {
	class := ""
	if i.Spec.IngressClassName != nil {
		class = *i.Spec.IngressClassName
	} else {
		class = i.Annotations["kubernetes.io/ingress.class"]
	}
	hosts := []string{}
	seen := map[string]bool{}
	rules := []IngressRule{}
	for _, r := range i.Spec.Rules {
		if r.Host != "" && !seen[r.Host] {
			seen[r.Host] = true
			hosts = append(hosts, r.Host)
		}
		if r.HTTP == nil {
			continue
		}
		for _, p := range r.HTTP.Paths {
			rule := IngressRule{Host: r.Host, Path: p.Path}
			if rule.Path == "" {
				rule.Path = "/"
			}
			if p.PathType != nil {
				rule.PathType = string(*p.PathType)
			}
			if svc := p.Backend.Service; svc != nil {
				rule.Service = svc.Name
				if svc.Port.Name != "" {
					rule.Port = svc.Port.Name
				} else {
					rule.Port = fmt.Sprint(svc.Port.Number)
				}
			} else if res := p.Backend.Resource; res != nil {
				rule.Service = res.Kind + "/" + res.Name
			}
			rules = append(rules, rule)
		}
	}
	tlsHosts := []string{}
	seenTLS := map[string]bool{}
	for _, t := range i.Spec.TLS {
		for _, h := range t.Hosts {
			if !seenTLS[h] {
				seenTLS[h] = true
				tlsHosts = append(tlsHosts, h)
			}
		}
	}
	addresses := []string{}
	for _, l := range i.Status.LoadBalancer.Ingress {
		switch {
		case l.IP != "":
			addresses = append(addresses, l.IP)
		case l.Hostname != "":
			addresses = append(addresses, l.Hostname)
		}
	}
	return Ingress{Namespace: i.Namespace, Name: i.Name, Class: class, Hosts: hosts, Rules: rules, TLSHosts: tlsHosts,
		Addresses: addresses, CreatedAt: i.CreationTimestamp.Time}
}

// eventView builds an Event. LastSeen is lastTimestamp, falling back to eventTime, then
// firstTimestamp, then the creation time; Count defaults to 1 (series.count when the event has a
// series); Source is reportingComponent, falling back to source.component. Message is cut to 1000 characters.
func eventView(e *corev1.Event) Event {
	count := e.Count
	if e.Series != nil && e.Series.Count > 0 {
		count = e.Series.Count
	}
	if count <= 0 {
		count = 1
	}
	source := e.ReportingController
	if source == "" {
		source = e.Source.Component
	}
	first := firstTime(e.FirstTimestamp.Time, e.EventTime.Time, e.CreationTimestamp.Time)
	last := firstTime(e.LastTimestamp.Time, e.EventTime.Time, e.FirstTimestamp.Time, e.CreationTimestamp.Time)
	if e.Series != nil && !e.Series.LastObservedTime.IsZero() {
		last = e.Series.LastObservedTime.Time
	}
	return Event{Namespace: e.Namespace, Type: e.Type, Reason: e.Reason, Message: textutil.CutRunes(e.Message, maxEventMessage),
		Object: EventObject{Kind: e.InvolvedObject.Kind, Name: e.InvolvedObject.Name}, Count: count, Source: source,
		FirstSeen: zeroNil(first), LastSeen: zeroNil(last)}
}

// firstTime returns the first non-zero time.
func firstTime(ts ...time.Time) time.Time {
	for _, t := range ts {
		if !t.IsZero() {
			return t
		}
	}
	return time.Time{}
}

func zeroNil(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// sortEvents orders newest first by LastSeen.
func sortEvents(events []Event) {
	sort.SliceStable(events, func(i, j int) bool {
		a, b := events[i].LastSeen, events[j].LastSeen
		switch {
		case a == nil:
			return false
		case b == nil:
			return true
		}
		return a.After(*b)
	})
}

// eventsOf picks the events about one object (kind and name; for a workload also the events about
// its pods, given by name in podNames), newest first, at most limit.
func eventsOf(events []Event, kind, name string, podNames []string, limit int) []Event {
	pods := make(map[string]bool, len(podNames))
	for _, n := range podNames {
		pods[n] = true
	}
	out := []Event{}
	for _, e := range events {
		if (e.Object.Kind == kind && e.Object.Name == name) || (e.Object.Kind == "Pod" && pods[e.Object.Name]) {
			out = append(out, e)
		}
	}
	sortEvents(out)
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}
