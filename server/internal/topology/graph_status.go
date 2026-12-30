package topology

import (
	"picus/internal/devices"
	"picus/internal/telemetry"
	"picus/internal/topology/discover"
)

// reason says why a node has its status, as a stable code and its parameters; the console words it.
type reason struct {
	Code   string         `json:"code"`
	Params map[string]any `json:"params"`
}

func because(code string, params map[string]any) *reason {
	if params == nil {
		params = map[string]any{}
	}
	return &reason{Code: code, Params: params}
}

// statusData is what node statuses are judged from. A nil map or slice means the source could not
// be read: the affected nodes are unknown, never ok.
type statusData struct {
	devices  map[int64]devices.Device
	services []telemetry.ServiceState
	tracesOK bool
}

// judge sets every node's status and reason.
func (g *graph) judge(data statusData) {
	type serviceKey struct{ name, namespace, environment string }
	exact := map[serviceKey]telemetry.ServiceState{}
	for _, s := range data.services {
		exact[serviceKey{s.Name, s.Namespace, s.Environment}] = s
	}
	for _, id := range g.order {
		n := g.nodes[id]
		n.status, n.reason, n.hints = statusUnknown, nil, nil
		attrs := n.row.Attrs
		switch {
		case n.discovered:
			n.reason = because("unmanaged", nil)
		case n.kind() == string(discover.KindService):
			if !data.tracesOK {
				n.reason = because("source_unavailable", map[string]any{"source": "prometheus"})
				break
			}
			namespace, _ := attrs[discover.AttrNamespace].(string)
			environment, _ := attrs[discover.AttrEnvironment].(string)
			s, ok := exact[serviceKey{n.row.Name, namespace, environment}]
			if !ok {
				n.reason = because("not_traced", nil)
				break
			}
			n.status, n.reason = serviceStatus(s)
		case n.kind() == string(discover.KindMiddleware) || n.kind() == string(discover.KindExternal):
			n.status, n.reason = g.callStatus(id)
		case n.kind() == string(discover.KindHost) && attrs[discover.AttrDeviceID] != nil:
			n.status, n.reason = deviceStatus(data.devices, attrInt(attrs, discover.AttrDeviceID))
			n.kubeHint()
		case n.kind() == string(discover.KindHost) || n.kind() == string(discover.KindNetworkDevice):
			n.status, n.reason = snmpStatus(attrs)
			_, polled := attrs["snmp"]
			ready, known := attrs[discover.AttrKubeReady].(bool)
			switch {
			case polled || n.kind() != string(discover.KindHost):
				n.kubeHint()
			case known && ready:
				n.status = statusOK
			case known:
				// NotReady means the kubelet stopped reporting, not that the machine is down.
				n.status, n.reason = statusWarn, because("node_not_ready", nil)
			}
		case n.kind() == string(discover.KindWorkload):
			n.status, n.reason = workloadStatus(attrs)
		case n.kind() == string(discover.KindContainer):
			n.status, n.reason = containerStatus(attrs)
		}
	}
	// Applications and clusters last: they summarize their services and workloads.
	for _, id := range g.order {
		switch n := g.nodes[id]; n.kind() {
		case string(discover.KindApplication):
			n.status, n.reason = g.membersStatus(id, discover.KindService, "members_unhealthy")
		case string(discover.KindCluster):
			n.status, n.reason = g.membersStatus(id, discover.KindWorkload, "workloads_unhealthy")
		}
	}
}

// kubeHint adds node_not_ready to a machine whose status another source decides (its Edge, an
// SNMP poll) while a cluster currently reports it NotReady.
func (n *gnode) kubeHint() {
	if ready, ok := n.row.Attrs[discover.AttrKubeReady].(bool); ok && !ready && n.kubeFresh {
		n.hints = append(n.hints, because("node_not_ready", nil))
	}
}

// workloadStatus maps package kube's verdict. A state that is neither healthy nor failing (scaled
// to zero, a finished or suspended job, a scheduled cron job) is told, not judged.
func workloadStatus(attrs map[string]any) (string, *reason) {
	state, _ := attrs[discover.AttrWorkloadStatus].(string)
	replicas := map[string]any{"ready": attrInt(attrs, "ready"), "desired": attrInt(attrs, "desired")}
	switch state {
	case "healthy":
		return statusOK, nil
	case "degraded":
		return statusWarn, because("replicas_ready", replicas)
	case "down":
		return statusBad, because("replicas_ready", replicas)
	case "failed":
		return statusBad, because("job_failed", nil)
	case "idle", "complete", "suspended", "scheduled", "running", "pending":
		return statusUnknown, because("workload_"+state, nil)
	}
	return statusUnknown, nil
}

// containerStatus maps the runtime's state: running is ok, a container stuck restarting or dead
// is a warning, and a stopped, created or paused one is told, not judged.
func containerStatus(attrs map[string]any) (string, *reason) {
	state, _ := attrs[discover.AttrContainerState].(string)
	switch state {
	case "running":
		return statusOK, nil
	case "restarting", "dead":
		return statusWarn, because("container_state", map[string]any{"state": state})
	case "":
		state = "unknown"
	}
	return statusUnknown, because("container_state", map[string]any{"state": state})
}

// serviceStatus maps telemetry's verdict and explains it from the figures behind it, in the order
// telemetry judges them.
func serviceStatus(s telemetry.ServiceState) (string, *reason) {
	switch s.Status {
	case "ok":
		return statusOK, nil
	case "idle":
		if telemetry.IsTrafficUnknown(s.ReasonCode) {
			return statusIdle, because(reasonTrafficUnknown, nil)
		}
		return statusIdle, because("no_traffic", nil)
	case "unknown":
		if s.ReasonCode == "slow_p99_unconfirmed" {
			return statusUnknown, because(s.ReasonCode, nil)
		}
		return statusUnknown, because("metrics_stale", nil)
	case "untraced":
		return statusUnknown, because("not_traced", nil)
	}
	status := statusWarn
	if s.Status == "down" {
		status = statusBad
		if s.ReasonCode == "service_offline" {
			return status, because(s.ReasonCode, s.ReasonParams)
		}
	}
	switch {
	case s.ErrorRate != nil && *s.ErrorRate >= telemetry.ErrorRateDegraded:
		return status, because("error_rate", map[string]any{"value": *s.ErrorRate})
	case s.ReasonCode == "slow_p99" && s.P99Seconds != nil:
		return status, because("latency_p99", map[string]any{"seconds": *s.P99Seconds})
	case len(s.DownDependencies) > 0:
		return status, because("downstream_down", map[string]any{"names": s.DownDependencies})
	}
	return status, nil
}

// callRates sums the call and failure rates the service graph reported on fresh edges into id.
func (g *graph) callRates(id int64) (total, failed float64, seen bool) {
	for _, e := range g.adj[id] {
		if e.To != id || (e.Relation != relationDependsOn && e.Relation != relationCalls) {
			continue
		}
		for _, s := range e.Sources {
			if s.Stale || s.Source != string(discover.SourceTraces) {
				continue
			}
			rate, ok := s.row.Detail["rate"].(float64)
			if !ok {
				continue
			}
			failure, _ := s.row.Detail["failed_rate"].(float64)
			total, failed, seen = total+rate, failed+failure, true
		}
	}
	return total, failed, seen
}

func (g *graph) callStatus(id int64) (string, *reason) {
	total, failed, seen := g.callRates(id)
	if !seen || total <= 0 {
		return statusUnknown, because("no_calls", nil)
	}
	ratio := failed / total
	switch {
	case ratio >= failedBad:
		return statusBad, because("call_failures", map[string]any{"value": ratio})
	case ratio >= failedWarn:
		return statusWarn, because("call_failures", map[string]any{"value": ratio})
	}
	return statusOK, nil
}

// membersStatus summarizes the members of kind that belong to node id: an application's services,
// a cluster's workloads.
func (g *graph) membersStatus(id int64, kind discover.Kind, code string) (string, *reason) {
	members, known, unhealthy, bad := 0, 0, 0, 0
	for _, e := range g.adj[id] {
		if e.To != id || e.Relation != relationBelongsTo || g.nodes[e.From].kind() != string(kind) {
			continue
		}
		members++
		switch g.nodes[e.From].status {
		case statusBad:
			bad++
			unhealthy++
			known++
		case statusWarn:
			unhealthy++
			known++
		case statusOK, statusIdle:
			known++
		}
	}
	params := map[string]any{"count": unhealthy, "total": members}
	switch {
	case known == 0:
		return statusUnknown, nil
	case bad == members:
		return statusBad, because(code, params)
	case unhealthy > 0:
		return statusWarn, because(code, params)
	}
	return statusOK, nil
}

func deviceStatus(list map[int64]devices.Device, id int64) (string, *reason) {
	if list == nil {
		return statusUnknown, because("source_unavailable", map[string]any{"source": "devices"})
	}
	d, ok := list[id]
	if !ok {
		return statusUnknown, nil // removed from the device list; the node goes stale
	}
	switch d.Health {
	case "ok":
		return statusOK, nil
	case "warn":
		return statusWarn, because("high_usage", map[string]any{"metrics": highUsage(d)})
	case "offline":
		return statusOffline, because("offline", nil)
	}
	return statusUnknown, nil
}

// highUsage lists the figures at or over the threshold.
func highUsage(d devices.Device) []map[string]any {
	out := []map[string]any{}
	for _, f := range []struct {
		name  string
		value *float64
	}{{"cpu", d.Metrics.CPUPercent}, {"memory", d.Metrics.MemoryPercent}, {"disk", d.Metrics.DiskPercent}} {
		if f.value != nil && *f.value >= devices.WarnPercent {
			out = append(out, map[string]any{"name": f.name, "percent": *f.value})
		}
	}
	return out
}

func snmpStatus(attrs map[string]any) (string, *reason) {
	polls, _ := attrs["snmp"].(map[string]any)
	if len(polls) == 0 {
		return statusUnknown, nil
	}
	walkFailed := false
	for _, raw := range polls {
		poll, _ := raw.(map[string]any)
		if ok, _ := poll["ok"].(bool); ok {
			return statusOK, nil
		}
		code, _ := poll["reason_code"].(string)
		if code == "snmp_no_probe_answer" {
			continue
		}
		walkFailed = true
	}
	if walkFailed {
		return statusOffline, because("snmp_walk_failed", map[string]any{"detail": "未能读取设备的 SNMP 数据"})
	}
	return statusOffline, because("snmp_no_probe_answer", nil)
}
