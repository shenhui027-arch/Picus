package telemetry

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"
	"golang.org/x/sync/errgroup"

	"picus/internal/devices"
)

// Object kinds, in the order Capabilities.Objects lists them.
const (
	ObjectHost      = "host"
	ObjectContainer = "container"
	ObjectPod       = "pod"
	ObjectProcess   = "process"
)

const capabilityInterval = time.Hour

// Capabilities is what the metrics source holds for each kind of object, as last probed.
type Capabilities struct {
	ProbedAt time.Time     `json:"probed_at"`
	Source   string        `json:"source"`
	Error    string        `json:"error,omitempty"`
	Objects  []ObjectCaps  `json:"objects"`
	Hosts    []HostBinding `json:"hosts"`
}

type ObjectCaps struct {
	Object string            `json:"object"`
	Status string            `json:"status"` // available, absent or failed
	Schema string            `json:"schema,omitempty"`
	Series []SeriesCaps      `json:"series"`
	Labels map[string]string `json:"labels,omitempty"` // observed label name by role
	Reason string            `json:"reason,omitempty"`
}

type SeriesCaps struct {
	Name    string   `json:"name"`
	Schema  string   `json:"schema"`
	Meaning string   `json:"meaning"`
	Present bool     `json:"present"`
	Labels  []string `json:"labels,omitempty"`
}

// HostBinding is the label and value identifying a Picus device in the metrics, if matched.
type HostBinding struct {
	DeviceID  int64  `json:"device_id"`
	Device    string `json:"device"`
	Schema    string `json:"schema,omitempty"`
	Label     string `json:"label,omitempty"`
	Value     string `json:"value,omitempty"`
	MatchedBy string `json:"matched_by,omitempty"` // hostname or ip
}

// DeviceLister is the devices module, as far as the probe needs it.
type DeviceLister interface {
	Devices(ctx context.Context) ([]devices.Device, error)
}

// probeSeries is the fixed catalogue of metric names and their meanings.
var probeSeries = []struct{ object, schema, name, meaning string }{
	{ObjectHost, "node_exporter", "node_uname_info", "主机名与内核信息"},
	{ObjectHost, "node_exporter", "node_cpu_seconds_total", "各模式累计 CPU 时间"},
	{ObjectHost, "node_exporter", "node_load1", "主机一分钟平均负载"},
	{ObjectHost, "node_exporter", "node_memory_MemAvailable_bytes", "主机可用内存"},
	{ObjectHost, "node_exporter", "node_memory_MemTotal_bytes", "主机内存总量"},
	{ObjectHost, "node_exporter", "node_memory_SwapFree_bytes", "主机空闲交换空间"},
	{ObjectHost, "node_exporter", "node_vmstat_oom_kill", "主机 OOM 终止次数"},
	{ObjectHost, "node_exporter", "node_filesystem_avail_bytes", "文件系统可用空间"},
	{ObjectHost, "node_exporter", "node_filesystem_files_free", "文件系统空闲 inode 数"},
	{ObjectHost, "node_exporter", "node_filesystem_readonly", "文件系统是否只读"},
	{ObjectHost, "node_exporter", "node_disk_io_time_seconds_total", "磁盘 I/O 累计忙碌时间"},
	{ObjectHost, "node_exporter", "node_network_receive_errs_total", "网卡接收错误次数"},
	{ObjectHost, "node_exporter", "node_netstat_Tcp_RetransSegs", "TCP 重传报文段数"},
	{ObjectHost, "node_exporter", "node_nf_conntrack_entries", "连接追踪表项数"},
	{ObjectHost, "node_exporter", "node_filefd_allocated", "已分配文件描述符数"},
	{ObjectHost, "node_exporter", "node_timex_offset_seconds", "系统时钟偏差秒数"},
	{ObjectHost, "node_exporter", "node_pressure_cpu_waiting_seconds_total", "任务等待 CPU 的累计时间"},
	{ObjectHost, "otel_hostmetrics", "system_cpu_time_seconds_total", "各状态累计 CPU 时间"},
	{ObjectHost, "otel_hostmetrics", "system_memory_usage_bytes", "各状态的内存用量"},
	{ObjectHost, "otel_hostmetrics", "system_cpu_load_average_1m", "主机一分钟平均负载"},
	{ObjectHost, "otel_hostmetrics", "system_filesystem_usage_bytes", "文件系统各状态空间用量"},
	{ObjectHost, "otel_hostmetrics", "system_disk_io_bytes_total", "磁盘累计读写字节数"},
	{ObjectHost, "otel_hostmetrics", "system_network_io_bytes_total", "网卡累计收发字节数"},

	{ObjectContainer, "cadvisor", "container_cpu_usage_seconds_total", "容器累计 CPU 时间"},
	{ObjectContainer, "cadvisor", "container_cpu_cfs_throttled_periods_total", "容器 CPU 被限流的周期数"},
	{ObjectContainer, "cadvisor", "container_cpu_cfs_throttled_seconds_total", "容器 CPU 被限流的累计时间"},
	{ObjectContainer, "cadvisor", "container_cpu_cfs_periods_total", "容器 CPU 调度周期数"},
	{ObjectContainer, "cadvisor", "container_memory_working_set_bytes", "容器内存工作集大小"},
	{ObjectContainer, "cadvisor", "container_memory_rss", "容器常驻内存大小"},
	{ObjectContainer, "cadvisor", "container_spec_memory_limit_bytes", "容器内存上限"},
	{ObjectContainer, "cadvisor", "container_memory_failcnt", "容器内存触及限制的次数"},
	{ObjectContainer, "cadvisor", "container_oom_events_total", "容器 OOM 事件数"},
	{ObjectContainer, "cadvisor", "container_fs_usage_bytes", "容器文件系统用量"},
	{ObjectContainer, "cadvisor", "container_fs_writes_bytes_total", "容器累计写入字节数"},
	{ObjectContainer, "cadvisor", "container_network_receive_bytes_total", "容器累计接收字节数"},
	{ObjectContainer, "cadvisor", "container_network_receive_errors_total", "容器网络接收错误次数"},
	{ObjectContainer, "cadvisor", "container_processes", "容器进程数"},
	{ObjectContainer, "cadvisor", "container_file_descriptors", "容器打开的文件描述符数"},
	{ObjectContainer, "cadvisor", "container_last_seen", "容器最后观测时间"},

	{ObjectPod, "kube_state_metrics", "kube_pod_info", "Pod 基本信息"},
	{ObjectPod, "kube_state_metrics", "kube_pod_status_phase", "Pod 所处阶段"},
	{ObjectPod, "kube_state_metrics", "kube_pod_container_status_restarts_total", "Pod 容器重启次数"},
	{ObjectPod, "kube_state_metrics", "kube_pod_container_status_last_terminated_reason", "容器上次终止原因"},
	{ObjectPod, "kube_state_metrics", "kube_pod_container_resource_requests", "Pod 容器资源请求量"},
	{ObjectPod, "kube_state_metrics", "kube_pod_container_resource_limits", "Pod 容器资源上限"},
	{ObjectPod, "kube_state_metrics", "kube_deployment_status_replicas_available", "Deployment 可用副本数"},
	{ObjectPod, "kube_state_metrics", "kube_node_status_condition", "Kubernetes 节点状态"},

	{ObjectProcess, "process_exporter", "namedprocess_namegroup_cpu_seconds_total", "进程组累计 CPU 时间"},
	{ObjectProcess, "process_exporter", "namedprocess_namegroup_memory_bytes", "进程组内存用量"},
	{ObjectProcess, "process_exporter", "namedprocess_namegroup_num_procs", "进程组进程数"},
	{ObjectProcess, "process_exporter", "namedprocess_namegroup_num_threads", "进程组线程数"},
	{ObjectProcess, "process_exporter", "namedprocess_namegroup_open_filedesc", "进程组打开的文件描述符数"},
	{ObjectProcess, "process_exporter", "namedprocess_namegroup_worst_fd_ratio", "组内最高文件描述符使用率"},
	{ObjectProcess, "process_exporter", "namedprocess_namegroup_read_bytes_total", "进程组累计读取字节数"},
	{ObjectProcess, "process_exporter", "namedprocess_namegroup_oldest_start_time_seconds", "组内最早启动进程的时间"},
	{ObjectProcess, "node_exporter", "node_systemd_unit_state", "systemd 单元状态"},
}

// capabilityState is the last probe, the lock that keeps probes from overlapping, and the request
// for an early probe.
type capabilityState struct {
	mu   sync.Mutex
	last atomic.Pointer[Capabilities]
	kick chan struct{}
}

// UseDevices supplies the devices to bind. Call it before starting the probe.
func (m *Module) UseDevices(d DeviceLister) { m.devices = d }

// Capabilities returns the last probe, probing now when there has been none.
func (m *Module) Capabilities(ctx context.Context) Capabilities {
	if cached := m.capabilities.last.Load(); cached != nil {
		return *cached
	}
	m.capabilities.mu.Lock()
	defer m.capabilities.mu.Unlock()
	if cached := m.capabilities.last.Load(); cached != nil {
		return *cached
	}
	caps := m.probe(ctx)
	if ctx.Err() == nil {
		m.capabilities.last.Store(&caps)
	}
	return caps
}

// RefreshCapabilities probes now and keeps the result. Probes never overlap.
func (m *Module) RefreshCapabilities(ctx context.Context) Capabilities {
	m.capabilities.mu.Lock()
	defer m.capabilities.mu.Unlock()
	if ctx.Err() != nil {
		if cached := m.capabilities.last.Load(); cached != nil {
			return *cached
		}
	}
	caps := m.probe(ctx)
	if ctx.Err() == nil {
		m.capabilities.last.Store(&caps)
	}
	return caps
}

// ProbeSoon asks for a probe in the background after a data source change.
func (m *Module) ProbeSoon() {
	select {
	case m.capabilities.kick <- struct{}{}:
	default:
	}
}

// StartCapabilityProbe probes once and then every capabilityInterval until ctx ends.
func (m *Module) StartCapabilityProbe(ctx context.Context) {
	m.RefreshCapabilities(ctx)
	ticker := time.NewTicker(capabilityInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-m.capabilities.kick:
		}
		m.RefreshCapabilities(ctx)
	}
}

func (m *Module) probe(ctx context.Context) Capabilities {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	var devs []devices.Device
	if m.devices != nil {
		if listed, err := m.devices.Devices(ctx); err == nil {
			devs = listed
		}
	}

	prom, base, err := m.promAPI()
	out := Capabilities{Source: base.Label}
	series := make([]SeriesCaps, len(probeSeries))
	names := make([]string, len(probeSeries))
	for i, entry := range probeSeries {
		names[i] = entry.name
		series[i] = SeriesCaps{Name: entry.name, Schema: entry.schema, Meaning: entry.meaning}
	}

	now := m.now()
	present := make(map[string]bool)
	if err == nil {
		query := `count by (__name__) ({__name__=~"` + strings.Join(names, "|") + `"})`
		queryCtx, stop := context.WithTimeout(ctx, m.timeout)
		value, _, queryErr := prom.Query(queryCtx, query, now)
		stop()
		if vector, ok := value.(model.Vector); queryErr == nil && ok {
			for _, sample := range vector {
				present[string(sample.Metric[model.MetricNameLabel])] = true
			}
		} else if queryErr != nil {
			err = queryErr
		} else {
			err = &badResponseError{errors.New("指标清单查询未返回瞬时向量")}
		}
	}
	if err != nil {
		var upstream *v1.Error
		if errors.As(err, &upstream) {
			clean := *upstream
			clean.Msg = redactAuth(clean.Msg, base.AuthHeader)
			clean.Detail = redactAuth(clean.Detail, base.AuthHeader)
			err = &clean
		}
		_, _, out.Error, _ = m.classify(prometheusSource, err)
	}

	labelFailed := make([]bool, len(series))
	var nodeHosts model.Vector
	var otelHosts []string
	var nodeReason, otelReason string
	if err == nil {
		var probes errgroup.Group
		probes.SetLimit(4)

		nodeAvailable, otelAvailable := false, false
		for _, entry := range probeSeries {
			if entry.object == ObjectHost && present[entry.name] {
				nodeAvailable = nodeAvailable || entry.schema == "node_exporter"
				otelAvailable = otelAvailable || entry.schema == "otel_hostmetrics"
			}
		}
		if len(devs) > 0 && nodeAvailable {
			probes.Go(func() error {
				const hostLimit = 5000
				value, _, err := prom.Query(ctx, "node_uname_info", now, v1.WithLimit(hostLimit))
				vector, ok := value.(model.Vector)
				if err != nil || !ok {
					nodeReason = "查询 node_uname_info 失败，未能核对设备的主机标签"
				} else {
					nodeHosts = vector[:min(len(vector), hostLimit)]
				}
				return nil
			})
		}
		// A device may report only through OTel while others run node_exporter: both are looked at.
		if len(devs) > 0 && otelAvailable {
			probes.Go(func() error {
				params := url.Values{"match[]": {"system_cpu_time_seconds_total"}}
				var response struct {
					Status string   `json:"status"`
					Data   []string `json:"data"`
				}
				if err := m.getJSON(ctx, base, "/api/v1/label/host_name/values", params, &response); err != nil || response.Status != "success" {
					otelReason = "查询 host_name 标签值失败，未能核对设备的主机标签"
				} else {
					otelHosts = response.Data
				}
				return nil
			})
		}

		start, end := now.Add(-time.Hour).Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)
		for i, entry := range probeSeries {
			if !present[entry.name] {
				continue
			}
			series[i].Present = true
			probes.Go(func() error {
				params := url.Values{"match[]": {entry.name}, "start": {start}, "end": {end}}
				var response struct {
					Status string   `json:"status"`
					Data   []string `json:"data"`
				}
				if err := m.getJSON(ctx, base, "/api/v1/labels", params, &response); err != nil || response.Status != "success" {
					labelFailed[i] = true
					return nil
				}
				labels := slices.DeleteFunc(response.Data, func(label string) bool { return label == "__name__" })
				slices.Sort(labels)
				series[i].Labels = labels
				return nil
			})
		}
		_ = probes.Wait()
	}

	for _, kind := range []string{ObjectHost, ObjectContainer, ObjectPod, ObjectProcess} {
		obj := ObjectCaps{Object: kind, Status: "absent", Labels: map[string]string{}}
		if out.Error != "" {
			obj.Status = "failed"
		}
		var schemas []string
		seenLabels := map[string]bool{}
		failedLabels := 0
		for i, entry := range probeSeries {
			s := series[i]
			podUsage := kind == ObjectPod && (s.Name == "container_cpu_usage_seconds_total" ||
				s.Name == "container_memory_working_set_bytes") && slices.Contains(s.Labels, "pod")
			if entry.object != kind && !podUsage {
				continue
			}
			obj.Series = append(obj.Series, s)
			if !s.Present {
				continue
			}
			obj.Status = "available"
			if !slices.Contains(schemas, s.Schema) {
				schemas = append(schemas, s.Schema)
			}
			if labelFailed[i] {
				failedLabels++
			}
			for _, label := range s.Labels {
				seenLabels[label] = true
			}
			if s.Name == "node_systemd_unit_state" && slices.Contains(s.Labels, "name") {
				obj.Labels["unit"] = "name"
			}
		}
		obj.Schema = strings.Join(schemas, "+")
		if failedLabels > 0 {
			obj.Reason = fmt.Sprintf("有 %d 个指标的标签查询失败", failedLabels)
		}
		setLabel := func(role, label string) {
			if seenLabels[label] {
				obj.Labels[role] = label
			}
		}
		switch kind {
		case ObjectHost:
			if seenLabels["host_name"] {
				setLabel("host", "host_name")
			} else {
				setLabel("host", "instance")
			}
			for _, reason := range []string{nodeReason, otelReason} {
				if reason == "" {
					continue
				}
				if obj.Reason != "" {
					obj.Reason += "。"
				}
				obj.Reason += reason
			}
		case ObjectContainer:
			setLabel("container_id", "id")
			if seenLabels["container"] {
				setLabel("container", "container")
			} else {
				setLabel("container", "name")
			}
			for _, label := range []string{"image", "pod", "namespace", "node"} {
				setLabel(label, label)
			}
			if !seenLabels["node"] {
				setLabel("host", "instance")
			}
		case ObjectPod:
			for _, label := range []string{"namespace", "pod", "node", "container", "cluster"} {
				setLabel(label, label)
			}
		case ObjectProcess:
			setLabel("group", "groupname")
			setLabel("host", "instance")
		}
		out.Objects = append(out.Objects, obj)
	}
	out.Hosts = bindHosts(devs, nodeHosts, otelHosts)
	out.ProbedAt = time.Now()
	return out
}

func bindHosts(devs []devices.Device, nodeHosts model.Vector, otelHosts []string) []HostBinding {
	shortHost := func(name string) string {
		short, _, _ := strings.Cut(name, ".")
		return strings.ToLower(short)
	}
	bindings := make([]HostBinding, 0, len(devs))
	for _, d := range devs {
		binding := HostBinding{DeviceID: d.ID, Device: d.Name}
		hostname, name := shortHost(d.Facts.Hostname), shortHost(d.Name)
		matchesName := func(value string) bool {
			short := shortHost(value)
			return short != "" && (short == hostname || short == name)
		}
		ips := map[netip.Addr]bool{}
		for _, iface := range d.Facts.Interfaces {
			for _, addr := range iface.Addrs {
				host, _, _ := strings.Cut(addr, "/")
				if ip, err := netip.ParseAddr(host); err == nil {
					ips[ip.Unmap()] = true
				}
			}
		}
		for _, sample := range nodeHosts {
			instance := string(sample.Metric["instance"])
			host := instance
			if h, _, err := net.SplitHostPort(instance); err == nil {
				host = h
			}
			ip, ipErr := netip.ParseAddr(host)
			hostName := string(sample.Metric["host_name"])
			switch {
			case matchesName(hostName):
				binding.Label, binding.Value, binding.MatchedBy = "host_name", hostName, "hostname"
			case instance != "" && matchesName(string(sample.Metric["nodename"])):
				binding.Label, binding.Value, binding.MatchedBy = "instance", instance, "hostname"
			case ipErr == nil && ips[ip.Unmap()]:
				binding.Label, binding.Value, binding.MatchedBy = "instance", instance, "ip"
			case ipErr != nil && matchesName(host):
				binding.Label, binding.Value, binding.MatchedBy = "instance", instance, "hostname"
			default:
				continue
			}
			binding.Schema = "node_exporter"
			break
		}
		if binding.Label == "" {
			for _, hostName := range otelHosts {
				if matchesName(hostName) {
					binding.Schema = "otel_hostmetrics"
					binding.Label, binding.Value, binding.MatchedBy = "host_name", hostName, "hostname"
					break
				}
			}
		}
		bindings = append(bindings, binding)
	}
	slices.SortFunc(bindings, func(a, b HostBinding) int { return cmp.Compare(a.DeviceID, b.DeviceID) })
	return bindings
}
