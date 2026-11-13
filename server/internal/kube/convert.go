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
)

// This file turns API objects into the views of views.go. Everything here is pure: no client, no
// clock. The field comments in views.go say what each view field means.

const (
	maxContainerMessage = 500
	maxEventMessage     = 1000
)

// cut shortens s to at most n characters.
func truncateText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func timePtr(t metav1.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	v := t.Time
	return &v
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

func namespaceView(n *corev1.Namespace) Namespace {
	return Namespace{Name: n.Name, Phase: string(n.Status.Phase), CreatedAt: n.CreationTimestamp.Time}
}

// nodeView builds a Node without PodCount. Status follows the Ready condition ("True" -> "ready",
// "False" -> "not_ready", otherwise "unknown"). Roles come from the labels
// node-role.kubernetes.io/<role>, sorted. Hostname is the address of type Hostname, falling back
// to the label kubernetes.io/hostname, then the name.
func nodeView(n *corev1.Node) Node {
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

	var internalIP, hostname string
	ips := []string{}
	for _, a := range n.Status.Addresses {
		switch a.Type {
		case corev1.NodeInternalIP:
			if internalIP == "" {
				internalIP = a.Address
			}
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

	pressures := []string{}
	for _, t := range []corev1.NodeConditionType{corev1.NodeMemoryPressure, corev1.NodeDiskPressure, corev1.NodePIDPressure, corev1.NodeNetworkUnavailable} {
		for _, c := range n.Status.Conditions {
			if c.Type == t && c.Status == corev1.ConditionTrue {
				pressures = append(pressures, string(t))
			}
		}
	}

	info := n.Status.NodeInfo
	cpu := n.Status.Capacity[corev1.ResourceCPU]
	memory := n.Status.Capacity[corev1.ResourceMemory]
	pods := n.Status.Capacity[corev1.ResourcePods]
	return Node{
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
	}
}

func nodeConditions(n *corev1.Node) []Condition {
	out := make([]Condition, 0, len(n.Status.Conditions))
	for _, c := range n.Status.Conditions {
		out = append(out, Condition{Type: string(c.Type), Status: string(c.Status), Reason: c.Reason,
			Message: truncateText(c.Message, maxContainerMessage), Since: timePtr(c.LastTransitionTime)})
	}
	return out
}

func nodeTaints(n *corev1.Node) []Taint {
	out := make([]Taint, 0, len(n.Spec.Taints))
	for _, t := range n.Spec.Taints {
		out = append(out, Taint{Key: t.Key, Value: t.Value, Effect: string(t.Effect)})
	}
	return out
}

// owners resolves a pod's owning workload: a ReplicaSet owned by a Deployment leads to the
// Deployment, a Job owned by a CronJob to the CronJob; a ReplicaSet or Job that is not in the maps
// (not listed, or truncated) is reported as itself.
type owners struct {
	replicaSets map[string]OwnerRef // "<namespace>/<replicaset>" -> its Deployment
	jobs        map[string]OwnerRef // "<namespace>/<job>" -> its CronJob
}

func controllerOf(refs []metav1.OwnerReference) *metav1.OwnerReference {
	for i := range refs {
		if refs[i].Controller != nil && *refs[i].Controller {
			return &refs[i]
		}
	}
	return nil
}

func ownersOf(replicaSets []appsv1.ReplicaSet, jobs []batchv1.Job) owners {
	o := owners{replicaSets: map[string]OwnerRef{}, jobs: map[string]OwnerRef{}}
	for i := range replicaSets {
		rs := &replicaSets[i]
		if ref := controllerOf(rs.OwnerReferences); ref != nil && ref.Kind == KindDeployment {
			o.replicaSets[rs.Namespace+"/"+rs.Name] = OwnerRef{Kind: KindDeployment, Name: ref.Name}
		}
	}
	for i := range jobs {
		j := &jobs[i]
		if ref := controllerOf(j.OwnerReferences); ref != nil && ref.Kind == KindCronJob {
			o.jobs[j.Namespace+"/"+j.Name] = OwnerRef{Kind: KindCronJob, Name: ref.Name}
		}
	}
	return o
}

// of returns the workload the pod belongs to, from its controller owner reference; nil when it has
// none (a static or bare pod).
func (o owners) of(p *corev1.Pod) *OwnerRef {
	ref := controllerOf(p.OwnerReferences)
	if ref == nil || ref.Kind == "Node" {
		return nil
	}
	key := p.Namespace + "/" + ref.Name
	switch ref.Kind {
	case "ReplicaSet":
		if d, ok := o.replicaSets[key]; ok {
			return &d
		}
	case "Job":
		if c, ok := o.jobs[key]; ok {
			return &c
		}
	}
	return &OwnerRef{Kind: ref.Kind, Name: ref.Name}
}

// podStatus is the STATUS column of kubectl get pods.
func podStatus(p *corev1.Pod) string {
	reason := string(p.Status.Phase)
	if p.Status.Reason != "" {
		reason = p.Status.Reason
	}

	sidecars := map[string]bool{}
	for _, c := range p.Spec.InitContainers {
		if c.RestartPolicy != nil && *c.RestartPolicy == corev1.ContainerRestartPolicyAlways {
			sidecars[c.Name] = true
		}
	}
	initializing := false
	for i := range p.Status.InitContainerStatuses {
		cs := &p.Status.InitContainerStatuses[i]
		switch {
		case cs.State.Terminated != nil && cs.State.Terminated.ExitCode == 0:
			continue
		case sidecars[cs.Name] && cs.State.Running != nil:
			continue
		case cs.State.Terminated != nil:
			t := cs.State.Terminated
			switch {
			case t.Reason != "":
				reason = "Init:" + t.Reason
			case t.Signal != 0:
				reason = fmt.Sprintf("Init:Signal:%d", t.Signal)
			default:
				reason = fmt.Sprintf("Init:ExitCode:%d", t.ExitCode)
			}
			initializing = true
		case cs.State.Waiting != nil && cs.State.Waiting.Reason != "" && cs.State.Waiting.Reason != "PodInitializing":
			reason = "Init:" + cs.State.Waiting.Reason
			initializing = true
		default:
			reason = fmt.Sprintf("Init:%d/%d", i, len(p.Spec.InitContainers))
			initializing = true
		}
		break
	}

	if !initializing {
		hasRunning := false
		for i := len(p.Status.ContainerStatuses) - 1; i >= 0; i-- {
			cs := &p.Status.ContainerStatuses[i]
			switch {
			case cs.State.Waiting != nil && cs.State.Waiting.Reason != "":
				reason = cs.State.Waiting.Reason
			case cs.State.Terminated != nil && cs.State.Terminated.Reason != "":
				reason = cs.State.Terminated.Reason
			case cs.State.Terminated != nil && cs.State.Terminated.Signal != 0:
				reason = fmt.Sprintf("Signal:%d", cs.State.Terminated.Signal)
			case cs.State.Terminated != nil:
				reason = fmt.Sprintf("ExitCode:%d", cs.State.Terminated.ExitCode)
			case cs.Ready && cs.State.Running != nil:
				hasRunning = true
			}
		}
		if reason == "Completed" && hasRunning {
			reason = "NotReady"
			for _, c := range p.Status.Conditions {
				if c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue {
					reason = "Running"
				}
			}
		}
		if reason == "Succeeded" {
			reason = "Completed"
		}
	}

	terminal := p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed
	if p.DeletionTimestamp != nil && !terminal {
		if p.Status.Reason == "NodeLost" {
			return "Unknown"
		}
		return "Terminating"
	}
	return reason
}

// errorStatus reports whether a status word names a failing pod or container.
func errorStatus(status string) bool {
	status = strings.TrimPrefix(status, "Init:")
	switch status {
	case "CrashLoopBackOff", "ImagePullBackOff", "ErrImagePull", "InvalidImageName", "ErrImageNeverPull",
		"CreateContainerConfigError", "CreateContainerError", "RunContainerError", "ImageInspectError",
		"RegistryUnavailable", "OOMKilled", "Error", "ContainerCannotRun", "DeadlineExceeded", "Evicted", "StartError":
		return true
	}
	return strings.HasPrefix(status, "ExitCode:") || strings.HasPrefix(status, "Signal:")
}

func podHealth(p *corev1.Pod, status string, ready, total int) string {
	switch {
	case status == "Terminating" || status == "Unknown":
		return "warn"
	case p.Status.Phase == corev1.PodSucceeded || status == "Completed":
		return "done"
	case p.Status.Phase == corev1.PodFailed || errorStatus(status):
		return "error"
	case status == "Running" && ready == total:
		return "ok"
	}
	return "warn"
}

func containerView(name, image string, init bool, st *corev1.ContainerStatus) Container {
	c := Container{Name: name, Image: image, Init: init}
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
		c.Message = truncateText(st.State.Waiting.Message, maxContainerMessage)
	case st.State.Terminated != nil:
		t := st.State.Terminated
		c.State = "terminated"
		c.Reason = t.Reason
		c.Message = truncateText(t.Message, maxContainerMessage)
		code := t.ExitCode
		c.ExitCode = &code
		c.StartedAt = timePtr(t.StartedAt)
	}
	if t := st.LastTerminationState.Terminated; t != nil {
		c.LastTermination = &Termination{Reason: t.Reason, ExitCode: t.ExitCode, Signal: t.Signal,
			Message: truncateText(t.Message, maxContainerMessage), FinishedAt: timePtr(t.FinishedAt)}
	}
	return c
}

// podView builds a Pod. Status is computed the way kubectl prints its STATUS column (terminating
// when a deletion timestamp is set; "Init:<done>/<total>" or an init container's waiting /
// terminated reason while initializing; otherwise the reason of a waiting or terminated container
// when there is one, "Completed" for a succeeded pod, else the phase or status.reason). Health: see
// Pod. Containers lists init containers first (Init: true) and takes State, Reason, Message,
// ExitCode, StartedAt and LastTermination from the container statuses; messages are cut to 500
// characters. Environment variables, volumes and anything naming a Secret are not copied.
func podView(p *corev1.Pod, o owners) Pod {
	statuses := map[string]*corev1.ContainerStatus{}
	for i := range p.Status.InitContainerStatuses {
		statuses["init/"+p.Status.InitContainerStatuses[i].Name] = &p.Status.InitContainerStatuses[i]
	}
	for i := range p.Status.ContainerStatuses {
		statuses[p.Status.ContainerStatuses[i].Name] = &p.Status.ContainerStatuses[i]
	}
	containers := make([]Container, 0, len(p.Spec.InitContainers)+len(p.Spec.Containers))
	for _, c := range p.Spec.InitContainers {
		containers = append(containers, containerView(c.Name, c.Image, true, statuses["init/"+c.Name]))
	}
	ready := 0
	var restarts int32
	for _, c := range p.Spec.Containers {
		v := containerView(c.Name, c.Image, false, statuses[c.Name])
		if v.Ready {
			ready++
		}
		restarts += v.Restarts
		containers = append(containers, v)
	}
	total := len(p.Spec.Containers)
	status := podStatus(p)
	return Pod{
		Namespace:  p.Namespace,
		Name:       p.Name,
		Phase:      string(p.Status.Phase),
		Status:     status,
		Health:     podHealth(p, status, ready, total),
		Ready:      ready,
		Total:      total,
		Restarts:   restarts,
		Node:       p.Spec.NodeName,
		PodIP:      p.Status.PodIP,
		HostIP:     p.Status.HostIP,
		Owner:      o.of(p),
		Containers: containers,
		QoS:        string(p.Status.QOSClass),
		CreatedAt:  p.CreationTimestamp.Time,
		StartedAt:  timePtr(derefTime(p.Status.StartTime)),
	}
}

func derefTime(t *metav1.Time) metav1.Time {
	if t == nil {
		return metav1.Time{}
	}
	return *t
}

func podConditions(p *corev1.Pod) []Condition {
	out := make([]Condition, 0, len(p.Status.Conditions))
	for _, c := range p.Status.Conditions {
		out = append(out, Condition{Type: string(c.Type), Status: string(c.Status), Reason: c.Reason,
			Message: truncateText(c.Message, maxContainerMessage), Since: timePtr(c.LastTransitionTime)})
	}
	return out
}

// podRestarts sums the restarts of a pod's containers, init containers not counted.
func podRestarts(p *corev1.Pod) int32 {
	var n int32
	for i := range p.Status.ContainerStatuses {
		n += p.Status.ContainerStatuses[i].RestartCount
	}
	return n
}

// podStats sums what the pod lists say of each workload: pod names, restarts, pods per node.
type podStats struct {
	pods     []string
	restarts int32
	nodes    map[string]int
}

// statsByOwner groups pods by owning workload, keyed "<Kind>/<namespace>/<name>"; orphans counts
// the pods without one.
func statsByOwner(pods []corev1.Pod, o owners) (byOwner map[string]*podStats, orphans int) {
	byOwner = map[string]*podStats{}
	for i := range pods {
		p := &pods[i]
		ref := o.of(p)
		if ref == nil {
			orphans++
			continue
		}
		key := workloadKey(ref.Kind, p.Namespace, ref.Name)
		s := byOwner[key]
		if s == nil {
			s = &podStats{nodes: map[string]int{}}
			byOwner[key] = s
		}
		s.pods = append(s.pods, p.Name)
		s.restarts += podRestarts(p)
		if p.Spec.NodeName != "" {
			s.nodes[p.Spec.NodeName]++
		}
	}
	return byOwner, orphans
}

func workloadKey(kind, namespace, name string) string { return kind + "/" + namespace + "/" + name }

// The workload views. Desired is spec.replicas (default 1) for a Deployment or StatefulSet and
// status.desiredNumberScheduled for a DaemonSet; Images are the pod template's container images,
// in order, without duplicates. restarts is the figure from statsByOwner, nil when pods were not listed.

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

func deploymentView(d *appsv1.Deployment, restarts *int32) Workload {
	desired := replicasOf(d.Spec.Replicas)
	return Workload{Kind: KindDeployment, Namespace: d.Namespace, Name: d.Name,
		Status: workloadStatus(desired, d.Status.ReadyReplicas), Desired: desired, Ready: d.Status.ReadyReplicas,
		Updated: d.Status.UpdatedReplicas, Available: d.Status.AvailableReplicas,
		Images: imagesOf(d.Spec.Template.Spec.Containers), Restarts: restarts, CreatedAt: d.CreationTimestamp.Time}
}

func statefulSetView(s *appsv1.StatefulSet, restarts *int32) Workload {
	desired := replicasOf(s.Spec.Replicas)
	return Workload{Kind: KindStatefulSet, Namespace: s.Namespace, Name: s.Name,
		Status: workloadStatus(desired, s.Status.ReadyReplicas), Desired: desired, Ready: s.Status.ReadyReplicas,
		Updated: s.Status.UpdatedReplicas, Available: s.Status.AvailableReplicas,
		Images: imagesOf(s.Spec.Template.Spec.Containers), Restarts: restarts, CreatedAt: s.CreationTimestamp.Time}
}

func daemonSetView(d *appsv1.DaemonSet, restarts *int32) Workload {
	desired := d.Status.DesiredNumberScheduled
	return Workload{Kind: KindDaemonSet, Namespace: d.Namespace, Name: d.Name,
		Status: workloadStatus(desired, d.Status.NumberReady), Desired: desired, Ready: d.Status.NumberReady,
		Updated: d.Status.UpdatedNumberScheduled, Available: d.Status.NumberAvailable,
		Images: imagesOf(d.Spec.Template.Spec.Containers), Restarts: restarts, CreatedAt: d.CreationTimestamp.Time}
}

func jobCondition(j *batchv1.Job, t batchv1.JobConditionType) *batchv1.JobCondition {
	for i := range j.Status.Conditions {
		if c := &j.Status.Conditions[i]; c.Type == t && c.Status == corev1.ConditionTrue {
			return c
		}
	}
	return nil
}

// jobView: Desired is spec.completions (default 1), Ready is status.succeeded. Status: "failed"
// when the Failed condition is true, "complete" when Complete is, "suspended" when spec.suspend,
// "running" when status.active > 0, else "pending".
func jobView(j *batchv1.Job, restarts *int32) Workload {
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
		Restarts: restarts, Succeeded: j.Status.Succeeded, Failed: j.Status.Failed, Active: j.Status.Active,
		StartedAt: timePtr(derefTime(j.Status.StartTime)), FinishedAt: timePtr(derefTime(j.Status.CompletionTime)),
		CreatedAt: j.CreationTimestamp.Time}
	if w.FinishedAt == nil && failed != nil {
		w.FinishedAt = timePtr(failed.LastTransitionTime)
	}
	return w
}

func cronJobView(c *batchv1.CronJob) Workload {
	status := "scheduled"
	switch {
	case c.Spec.Suspend != nil && *c.Spec.Suspend:
		status = "suspended"
	case len(c.Status.Active) > 0:
		status = "running"
	}
	return Workload{Kind: KindCronJob, Namespace: c.Namespace, Name: c.Name, Status: status,
		Images: imagesOf(c.Spec.JobTemplate.Spec.Template.Spec.Containers), Active: int32(len(c.Status.Active)),
		Schedule: c.Spec.Schedule, LastSchedule: timePtr(derefTime(c.Status.LastScheduleTime)),
		CreatedAt: c.CreationTimestamp.Time}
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

func deploymentConditions(d *appsv1.Deployment) []Condition {
	out := make([]Condition, 0, len(d.Status.Conditions))
	for _, c := range d.Status.Conditions {
		out = append(out, Condition{Type: string(c.Type), Status: string(c.Status), Reason: c.Reason,
			Message: truncateText(c.Message, maxContainerMessage), Since: timePtr(c.LastTransitionTime)})
	}
	return out
}

func statefulSetConditions(s *appsv1.StatefulSet) []Condition {
	out := make([]Condition, 0, len(s.Status.Conditions))
	for _, c := range s.Status.Conditions {
		out = append(out, Condition{Type: string(c.Type), Status: string(c.Status), Reason: c.Reason,
			Message: truncateText(c.Message, maxContainerMessage), Since: timePtr(c.LastTransitionTime)})
	}
	return out
}

func daemonSetConditions(d *appsv1.DaemonSet) []Condition {
	out := make([]Condition, 0, len(d.Status.Conditions))
	for _, c := range d.Status.Conditions {
		out = append(out, Condition{Type: string(c.Type), Status: string(c.Status), Reason: c.Reason,
			Message: truncateText(c.Message, maxContainerMessage), Since: timePtr(c.LastTransitionTime)})
	}
	return out
}

func jobConditions(j *batchv1.Job) []Condition {
	out := make([]Condition, 0, len(j.Status.Conditions))
	for _, c := range j.Status.Conditions {
		out = append(out, Condition{Type: string(c.Type), Status: string(c.Status), Reason: c.Reason,
			Message: truncateText(c.Message, maxContainerMessage), Since: timePtr(c.LastTransitionTime)})
	}
	return out
}

func loadBalancerAddresses(s corev1.LoadBalancerStatus) []string {
	out := []string{}
	for _, i := range s.Ingress {
		switch {
		case i.IP != "":
			out = append(out, i.IP)
		case i.Hostname != "":
			out = append(out, i.Hostname)
		}
	}
	return out
}

func ingressAddresses(i *networkingv1.Ingress) []string {
	out := []string{}
	for _, l := range i.Status.LoadBalancer.Ingress {
		switch {
		case l.IP != "":
			out = append(out, l.IP)
		case l.Hostname != "":
			out = append(out, l.Hostname)
		}
	}
	return out
}

// serviceView builds a Service without the pod counts.
func serviceView(s *corev1.Service) Service {
	external := loadBalancerAddresses(s.Status.LoadBalancer)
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
		ExternalIPs: external, Ports: ports, Selector: copyLabels(s.Spec.Selector), CreatedAt: s.CreationTimestamp.Time}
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
	return Ingress{Namespace: i.Namespace, Name: i.Name, Class: class, Hosts: hosts, Rules: rules, TLSHosts: tlsHosts,
		Addresses: ingressAddresses(i), CreatedAt: i.CreationTimestamp.Time}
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
	return Event{Namespace: e.Namespace, Type: e.Type, Reason: e.Reason, Message: truncateText(e.Message, maxEventMessage),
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
func eventsOf(events []corev1.Event, kind, name string, podNames []string, limit int) []Event {
	pods := make(map[string]bool, len(podNames))
	for _, n := range podNames {
		pods[n] = true
	}
	out := []Event{}
	for i := range events {
		e := &events[i]
		obj := e.InvolvedObject
		if (obj.Kind == kind && obj.Name == name) || (obj.Kind == "Pod" && pods[obj.Name]) {
			out = append(out, eventView(e))
		}
	}
	sortEvents(out)
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}
