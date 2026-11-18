package telemetry

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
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

	"picus/internal/config"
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
	ProbedAt           time.Time      `json:"probed_at"`
	Source             string         `json:"source"`
	Error              string         `json:"error,omitempty"`
	ErrorCode          string         `json:"error_code,omitempty"`
	ErrorParams        map[string]any `json:"error_params,omitempty"`
	DevicesError       string         `json:"devices_error,omitempty"`
	DevicesErrorCode   string         `json:"devices_error_code,omitempty"`
	DevicesErrorParams map[string]any `json:"devices_error_params,omitempty"`
	Objects            []ObjectCaps   `json:"objects"`
	Hosts              []HostBinding  `json:"hosts"`
}

type ObjectCaps struct {
	Object       string            `json:"object"`
	Status       string            `json:"status"` // available, absent or failed
	Schema       string            `json:"schema,omitempty"`
	Series       []SeriesCaps      `json:"series"`
	Labels       map[string]string `json:"labels,omitempty"` // observed label name by role
	Reason       string            `json:"reason,omitempty"`
	ReasonCode   string            `json:"reason_code,omitempty"`
	ReasonParams map[string]any    `json:"reason_params,omitempty"`
}

type SeriesCaps struct {
	Name       string   `json:"name"`
	Schema     string   `json:"schema"`
	Meaning    string   `json:"meaning"`
	MeaningKey string   `json:"meaning_key"`
	Present    bool     `json:"present"`
	Labels     []string `json:"labels,omitempty"`
}

type Selector struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// HostBinding identifies a Picus device in the metrics, if matched.
type HostBinding struct {
	DeviceID  int64     `json:"device_id"`
	Device    string    `json:"device"`
	State     string    `json:"state"`
	Schema    string    `json:"schema,omitempty"`
	Label     string    `json:"label,omitempty"`
	Value     string    `json:"value,omitempty"`
	MatchedBy string    `json:"matched_by,omitempty"` // hostname or ip
	Container *Selector `json:"container,omitempty"`
	Process   *Selector `json:"process,omitempty"`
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
	{ObjectHost, "node_exporter", "node_filesystem_size_bytes", "文件系统总空间"},
	{ObjectHost, "node_exporter", "node_filesystem_files_free", "文件系统空闲 inode 数"},
	{ObjectHost, "node_exporter", "node_filesystem_readonly", "文件系统是否只读"},
	{ObjectHost, "node_exporter", "node_disk_io_time_seconds_total", "磁盘 I/O 累计忙碌时间"},
	{ObjectHost, "node_exporter", "node_disk_read_bytes_total", "磁盘累计读取字节数"},
	{ObjectHost, "node_exporter", "node_disk_written_bytes_total", "磁盘累计写入字节数"},
	{ObjectHost, "node_exporter", "node_network_receive_bytes_total", "网卡累计接收字节数"},
	{ObjectHost, "node_exporter", "node_network_transmit_bytes_total", "网卡累计发送字节数"},
	{ObjectHost, "node_exporter", "node_network_receive_errs_total", "网卡接收错误次数"},
	{ObjectHost, "node_exporter", "node_netstat_Tcp_RetransSegs", "TCP 重传报文段数"},
	{ObjectHost, "node_exporter", "node_nf_conntrack_entries", "连接追踪表项数"},
	{ObjectHost, "node_exporter", "node_filefd_allocated", "已分配文件描述符数"},
	{ObjectHost, "node_exporter", "node_timex_offset_seconds", "系统时钟偏差秒数"},
	{ObjectHost, "node_exporter", "node_pressure_cpu_waiting_seconds_total", "任务等待 CPU 的累计时间"},
	{ObjectHost, "node_exporter", "node_systemd_unit_state", "systemd 单元状态"},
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

	{ObjectProcess, "process_exporter", "namedprocess_namegroup_cpu_seconds_total", "进程组累计 CPU 时间"},
	{ObjectProcess, "process_exporter", "namedprocess_namegroup_memory_bytes", "进程组内存用量"},
	{ObjectProcess, "process_exporter", "namedprocess_namegroup_num_procs", "进程组进程数"},
	{ObjectProcess, "process_exporter", "namedprocess_namegroup_num_threads", "进程组线程数"},
	{ObjectProcess, "process_exporter", "namedprocess_namegroup_open_filedesc", "进程组打开的文件描述符数"},
	{ObjectProcess, "process_exporter", "namedprocess_namegroup_worst_fd_ratio", "组内最高文件描述符使用率"},
	{ObjectProcess, "process_exporter", "namedprocess_namegroup_read_bytes_total", "进程组累计读取字节数"},
	{ObjectProcess, "process_exporter", "namedprocess_namegroup_oldest_start_time_seconds", "组内最早启动进程的时间"},
}

// capabilityState is the last probe, the lock that keeps probes from overlapping, and the request
// for an early probe.
type capabilityState struct {
	mu   sync.Mutex // one probe at a time; reading the last result does not wait for it
	last atomic.Pointer[keyedCapabilities]
	kick chan struct{}
}

// keyedCapabilities is a probe result with the identity of the source it was probed from.
type keyedCapabilities struct {
	key  string
	caps Capabilities
}

// UseDevices supplies the devices to bind. Call it before starting the probe.
func (m *Module) UseDevices(d DeviceLister) { m.devices = d }

// Capabilities returns the last probe for the current source, probing now if needed.
func (m *Module) Capabilities(ctx context.Context) Capabilities {
	caps, _ := m.probe(ctx, false)
	return caps
}

// RefreshCapabilities probes now and keeps the result. Probes never overlap.
func (m *Module) RefreshCapabilities(ctx context.Context) Capabilities {
	caps, _ := m.probe(ctx, true)
	return caps
}

// ProbeSoon asks for a probe in the background after a data source change.
func (m *Module) ProbeSoon() {
	select {
	case m.capabilities.kick <- struct{}{}:
	default:
	}
}

// StartCapabilityProbe probes periodically and retries sooner after a failure.
func (m *Module) StartCapabilityProbe(ctx context.Context) {
	for ctx.Err() == nil {
		caps := m.RefreshCapabilities(ctx)
		interval := capabilityInterval
		if caps.Error != "" {
			interval = time.Minute
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
		case <-timer.C:
		case <-m.capabilities.kick:
		}
		timer.Stop()
	}
}

// capabilityProblem keeps upstream response text in diagnostics and returns the probe's public error.
func (m *Module) capabilityProblem(err error) (code, message string, params map[string]any) {
	_, code, message, params = m.classify(prometheusSource, err)
	var user *userError
	if !errors.As(err, &user) {
		m.log.Warn("telemetry capability probe failed", "source", prometheusSource.name, "error", err)
	}
	switch code {
	case "telemetry.prometheus_not_configured":
		return code, "没有配置 Prometheus 的地址", nil
	case "telemetry.query_timeout":
		return code, "Prometheus 查询超时", params
	case "telemetry.source_unreachable":
		return code, "连不上 Prometheus", params
	case "telemetry.query_invalid":
		return code, "探测查询被拒绝", nil
	case "telemetry.query_rejected":
		return code, "探测查询被拒绝", map[string]any{"source": params["source"]}
	case "telemetry.upstream_error":
		params = map[string]any{"source": params["source"], "upstream_status": params["upstream_status"]}
		switch params["upstream_status"] {
		case http.StatusUnauthorized, http.StatusForbidden:
			return "telemetry.capabilities_auth_rejected", "Prometheus 或 Grafana 拒绝了认证", params
		}
		return code, "Prometheus 返回了无法识别的结果", params
	case "telemetry.bad_response":
		return code, "Prometheus 返回了无法识别的结果", map[string]any{"source": params["source"]}
	default:
		return code, message, params
	}
}

func (m *Module) probe(ctx context.Context, refresh bool) (Capabilities, bool) {
	state := m.capabilities
	sourceKey := func(base config.Component) string {
		sum := sha256.Sum256([]byte(base.URL + "\x00" + base.AuthHeader))
		return hex.EncodeToString(sum[:])
	}
	if last := state.last.Load(); !refresh && last != nil && last.key == sourceKey(m.source(prometheusSource.name)) {
		return last.caps, true
	}
	state.mu.Lock()
	defer state.mu.Unlock()

	base := m.source(prometheusSource.name)
	key := sourceKey(base)
	last := state.last.Load()
	sameSource := last != nil && last.key == key
	if !refresh && sameSource {
		return last.caps, ctx.Err() == nil
	}

	now := m.now()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out := Capabilities{ProbedAt: now, Source: base.Label}

	var devs []devices.Device
	if m.devices != nil {
		if listed, err := m.devices.Devices(ctx); err == nil {
			devs = listed
		} else {
			out.DevicesError = "读取设备列表失败"
			out.DevicesErrorCode = "telemetry.capabilities_devices_unavailable"
		}
	}

	// Use the same source snapshot for the client, label lookups, and cache key.
	probeModule := *m
	probeModule.source = func(string) config.Component { return base }
	prom, _, err := probeModule.promAPI()
	series := make([]SeriesCaps, len(probeSeries))
	names := make([]string, len(probeSeries))
	for i, entry := range probeSeries {
		names[i] = entry.name
		series[i] = SeriesCaps{Name: entry.name, Schema: entry.schema, Meaning: entry.meaning, MeaningKey: entry.name}
	}

	present := make(map[string]bool)
	if err == nil {
		query := `count by (__name__) ({__name__=~"` + strings.Join(names, "|") + `"})`
		queryCtx, stop := context.WithTimeout(ctx, m.timeout)
		value, warnings, queryErr := prom.Query(queryCtx, query, now)
		stop()
		if vector, ok := value.(model.Vector); queryErr == nil && ok && len(warnings) == 0 {
			for _, sample := range vector {
				present[string(sample.Metric[model.MetricNameLabel])] = true
			}
		} else if queryErr != nil {
			err = queryErr
		} else {
			err = &badResponseError{errors.New("指标清单查询未返回完整的瞬时向量")}
		}
	}
	if err != nil {
		out.ErrorCode, out.Error, out.ErrorParams = m.capabilityProblem(err)
	}

	labelErrors := make([]error, len(series))
	var nodeHosts model.Vector
	var otelHosts []string
	var nodeErr, otelErr error
	var containerTargets, processTargets model.Vector
	if err == nil {
		var probes errgroup.Group
		probes.SetLimit(4)

		start, end := now.Add(-15*time.Minute).Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)
		labelValues := func(label string, metrics []string) ([]string, error) {
			params := url.Values{"match[]": metrics, "start": {start}, "end": {end}}
			var response struct {
				Status string   `json:"status"`
				Data   []string `json:"data"`
			}
			if err := m.getJSON(ctx, base, "/api/v1/label/"+label+"/values", params, &response); err != nil {
				return nil, err
			}
			if response.Status != "success" {
				return nil, &badResponseError{errors.New("标签值查询未成功")}
			}
			return response.Data, nil
		}
		nodeAvailable := false
		var otelSeries []string
		for _, entry := range probeSeries {
			if entry.object == ObjectHost && present[entry.name] {
				switch entry.schema {
				case "node_exporter":
					nodeAvailable = true
				case "otel_hostmetrics":
					otelSeries = append(otelSeries, entry.name)
				}
			}
		}
		if len(devs) > 0 && nodeAvailable {
			probes.Go(func() error {
				const hostLimit = 5000
				value, warnings, err := prom.Query(ctx, "node_uname_info", now, v1.WithLimit(hostLimit))
				if err != nil {
					nodeErr = err
					return nil
				}
				vector, ok := value.(model.Vector)
				if !ok || len(warnings) > 0 || len(vector) >= hostLimit {
					nodeErr = &badResponseError{errors.New("主机清单查询未返回完整的瞬时向量")}
				}
				nodeHosts = vector[:min(len(vector), hostLimit)]
				return nil
			})
		}
		// A device may report only through OTel while others run node_exporter: both are looked at.
		if len(devs) > 0 && len(otelSeries) > 0 {
			probes.Go(func() error {
				otelHosts, otelErr = labelValues("host_name", otelSeries)
				return nil
			})
		}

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
				labelErrors[i] = m.getJSON(ctx, base, "/api/v1/labels", params, &response)
				if labelErrors[i] == nil {
					if response.Status == "success" {
						labels := slices.DeleteFunc(response.Data, func(label string) bool { return label == "__name__" })
						slices.Sort(labels)
						series[i].Labels = labels
					} else {
						labelErrors[i] = &badResponseError{errors.New("标签查询未成功")}
					}
				}
				if len(devs) == 0 {
					return nil
				}
				grouping := "instance"
				var target *model.Vector
				switch entry.name {
				case "container_cpu_usage_seconds_total":
					if labelErrors[i] != nil {
						return nil
					}
					target = &containerTargets
					if slices.Contains(series[i].Labels, "node") {
						grouping += ", node"
					}
				case "namedprocess_namegroup_cpu_seconds_total":
					target = &processTargets
				default:
					return nil
				}
				value, warnings, err := prom.Query(ctx, "count by ("+grouping+") ("+entry.name+")", now)
				if vector, ok := value.(model.Vector); err == nil && ok && len(warnings) == 0 {
					*target = vector
				}
				return nil
			})
		}
		_ = probes.Wait()
	}

	nodeLabel := "instance"
	for i, s := range series {
		if s.Name != "node_cpu_seconds_total" {
			continue
		}
		if labelErrors[i] != nil {
			nodeLabel = ""
			nodeHosts = nil
			if nodeErr == nil {
				nodeErr = labelErrors[i]
			}
		} else if s.Present {
			nodeLabel = ""
			for _, label := range []string{"host_name", "instance", "nodename"} {
				if slices.Contains(s.Labels, label) {
					nodeLabel = label
					break
				}
			}
		}
		break
	}

	for _, kind := range []string{ObjectHost, ObjectContainer, ObjectPod, ObjectProcess} {
		obj := ObjectCaps{Object: kind, Status: "absent", Labels: map[string]string{}}
		if out.Error != "" {
			obj.Status = "failed"
			obj.ReasonCode, obj.Reason, obj.ReasonParams = out.ErrorCode, out.Error, out.ErrorParams
		}
		var schemas []string
		seenLabels := map[string]bool{}
		podLabelsFailed := false
		for i, entry := range probeSeries {
			s := series[i]
			podUsage := kind == ObjectPod && s.Present && (s.Name == "container_cpu_usage_seconds_total" ||
				s.Name == "container_memory_working_set_bytes" || s.Name == "container_cpu_cfs_throttled_periods_total" ||
				s.Name == "container_cpu_cfs_periods_total")
			if podUsage {
				podLabelsFailed = podLabelsFailed || labelErrors[i] != nil
				podUsage = slices.Contains(s.Labels, "pod")
			}
			if entry.object != kind && !podUsage {
				continue
			}
			obj.Series = append(obj.Series, s)
			if !s.Present {
				continue
			}
			if kind != ObjectPod || podUsage || strings.HasPrefix(s.Name, "kube_pod_") {
				obj.Status = "available"
			}
			if !slices.Contains(schemas, s.Schema) {
				schemas = append(schemas, s.Schema)
			}
			if labelErrors[i] != nil && obj.Reason == "" {
				obj.ReasonCode, obj.Reason, obj.ReasonParams = m.capabilityProblem(labelErrors[i])
			}
			for _, label := range s.Labels {
				seenLabels[label] = true
			}
			if s.Name == "node_systemd_unit_state" && slices.Contains(s.Labels, "name") {
				obj.Labels["unit"] = "name"
			}
		}
		obj.Schema = strings.Join(schemas, "+")
		setLabel := func(role, label string) {
			if seenLabels[label] {
				obj.Labels[role] = label
			}
		}
		switch kind {
		case ObjectHost:
			if len(schemas) > 0 {
				if schemas[0] == "otel_hostmetrics" {
					obj.Labels["host"] = "host_name"
				} else if nodeLabel != "" {
					obj.Labels["host"] = nodeLabel
				}
			}
			if obj.Reason == "" {
				if nodeErr != nil {
					obj.ReasonCode, obj.Reason, obj.ReasonParams = m.capabilityProblem(nodeErr)
				} else if otelErr != nil {
					obj.ReasonCode, obj.Reason, obj.ReasonParams = m.capabilityProblem(otelErr)
				}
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
			if obj.Status == "absent" && podLabelsFailed {
				obj.Status = "failed"
				obj.Reason = "标签查询失败，无法判断是否有 Pod 维度"
				obj.ReasonCode, obj.ReasonParams = "telemetry.capabilities_pod_labels_unavailable", nil
			}
			for _, label := range []string{"namespace", "pod", "node", "container", "cluster"} {
				setLabel(label, label)
			}
		case ObjectProcess:
			setLabel("group", "groupname")
			setLabel("host", "instance")
		}
		out.Objects = append(out.Objects, obj)
	}
	out.Hosts = bindHosts(devs, nodeHosts, otelHosts, nodeLabel, err != nil || nodeErr != nil || otelErr != nil,
		containerTargets, processTargets)
	current := m.source(prometheusSource.name)
	currentKey := sourceKey(current)
	complete := ctx.Err() == nil
	if currentKey != key {
		if latest := state.last.Load(); latest != nil && latest.key == currentKey {
			return latest.caps, complete
		}
		return Capabilities{
			Source: current.Label, Error: "探测期间指标数据源已切换，请重试",
			ErrorCode: "telemetry.capabilities_source_changed",
			Objects:   []ObjectCaps{}, Hosts: []HostBinding{},
		}, complete
	}
	if !complete {
		if sameSource {
			out = last.caps
		}
		out.Error = "本次探测超时"
		out.ErrorCode = "telemetry.capabilities_probe_timeout"
		out.ErrorParams = map[string]any{"cached": sameSource}
		if sameSource {
			out.Error += "，显示的是上一次的结果"
			return out, false
		}
	}
	state.last.Store(&keyedCapabilities{key: key, caps: out})
	return out, complete
}

func bindHosts(devs []devices.Device, nodeHosts model.Vector, otelHosts []string, nodeLabel string, lookupFailed bool, containerTargets, processTargets model.Vector) []HostBinding {
	const (
		shortMatch = 1
		exactMatch = 2
	)
	shortHost := func(name string) string {
		short, _, _ := strings.Cut(name, ".")
		return short
	}
	// A shared scrape endpoint cannot narrow a container query to one node.
	nodesByInstance := map[model.LabelValue]model.LabelValue{}
	sharedInstances := map[model.LabelValue]bool{}
	for _, sample := range containerTargets {
		instance, node := sample.Metric["instance"], sample.Metric["node"]
		if instance == "" || node == "" {
			continue
		}
		if previous := nodesByInstance[instance]; previous != "" && previous != node {
			sharedInstances[instance] = true
		}
		nodesByInstance[instance] = node
	}
	// Reject a short-name fallback when the prefix belongs to multiple devices.
	shortNameOwner := map[string]int{}
	for i, d := range devs {
		for _, alias := range []string{d.Facts.Hostname, d.Name} {
			if _, err := netip.ParseAddr(alias); alias == "" || err == nil {
				continue
			}
			short := shortHost(strings.ToLower(alias))
			if owner, exists := shortNameOwner[short]; exists && owner != i {
				shortNameOwner[short] = -1
			} else {
				shortNameOwner[short] = i
			}
		}
	}
	bindings := make([]HostBinding, 0, len(devs))
	for i, d := range devs {
		binding := HostBinding{DeviceID: d.ID, Device: d.Name}
		hostname, name := strings.ToLower(d.Facts.Hostname), strings.ToLower(d.Name)
		ips := map[netip.Addr]bool{}
		shortNames := map[string]bool{}
		for _, alias := range []string{hostname, name} {
			if ip, err := netip.ParseAddr(alias); err == nil {
				ips[ip.Unmap()] = true
			} else if short := shortHost(alias); short != "" {
				shortNames[short] = true
			}
		}
		if ip, err := netip.ParseAddr(d.PrimaryIP); err == nil {
			ips[ip.Unmap()] = true
		}
		for _, iface := range d.Facts.Interfaces {
			for _, addr := range iface.Addrs {
				host, _, _ := strings.Cut(addr, "/")
				if ip, err := netip.ParseAddr(host); err == nil {
					ips[ip.Unmap()] = true
				}
			}
		}

		match := func(aliases ...string) (int, string) {
			level, matchedBy := 0, ""
			for _, alias := range aliases {
				if alias == "" {
					continue
				}
				if ip, err := netip.ParseAddr(alias); err == nil {
					if ips[ip.Unmap()] {
						level, matchedBy = exactMatch, "ip"
					}
					continue
				}
				alias = strings.ToLower(alias)
				if alias == hostname || alias == name {
					level, matchedBy = exactMatch, "hostname"
					break
				}
				if level == 0 && shortNames[shortHost(alias)] {
					level, matchedBy = shortMatch, "hostname"
				}
			}
			return level, matchedBy
		}
		best := binding
		bestLevel, missingLevel := 0, 0
		ambiguous := false
		consider := func(schema, label, value string, aliases ...string) {
			level, matchedBy := match(aliases...)
			if level == 0 {
				return
			}
			if value == "" {
				missingLevel = max(missingLevel, level)
				return
			}
			if level > bestLevel {
				best.Schema, best.Label, best.Value, best.MatchedBy = schema, label, value, matchedBy
				bestLevel, ambiguous = level, false
			} else if level == bestLevel && value != best.Value {
				ambiguous = true
			}
		}
		for _, sample := range nodeHosts {
			instance := string(sample.Metric["instance"])
			host := instance
			if h, _, err := net.SplitHostPort(instance); err == nil {
				host = h
			}
			consider("node_exporter", nodeLabel, string(sample.Metric[model.LabelName(nodeLabel)]),
				string(sample.Metric["host_name"]), string(sample.Metric["nodename"]), host)
		}
		for _, hostName := range otelHosts {
			consider("otel_hostmetrics", "host_name", hostName, hostName)
		}

		switch {
		case bestLevel > missingLevel && !ambiguous && (bestLevel == exactMatch || !lookupFailed):
			binding = best
			binding.State = "bound"
		case lookupFailed || missingLevel > 0 && missingLevel >= bestLevel:
			binding.State = "unknown"
		case ambiguous:
			binding.State = "ambiguous"
		default:
			binding.State = "unmatched"
		}
		selectFor := func(targets model.Vector, shared map[model.LabelValue]bool) *Selector {
			var best *Selector
			bestLevel := 0
			for _, sample := range targets {
				for _, label := range []string{"instance", "node"} {
					value := sample.Metric[model.LabelName(label)]
					if value == "" || label == "instance" && shared[value] {
						continue
					}
					alias := string(value)
					if label == "instance" {
						if host, _, err := net.SplitHostPort(alias); err == nil {
							alias = host
						}
					}
					level, matchedBy := match(alias)
					if label == "node" && matchedBy == "ip" {
						continue
					}
					if level == shortMatch && shortNameOwner[shortHost(strings.ToLower(alias))] != i {
						continue
					}
					if level == exactMatch && label == "instance" {
						level++
					}
					candidate := Selector{Label: label, Value: string(value)}
					if level > bestLevel {
						best, bestLevel = &candidate, level
					} else if best != nil && level == bestLevel && *best != candidate {
						best = nil
					}
				}
			}
			return best
		}
		binding.Container = selectFor(containerTargets, sharedInstances)
		binding.Process = selectFor(processTargets, nil)
		bindings = append(bindings, binding)
	}
	slices.SortFunc(bindings, func(a, b HostBinding) int { return cmp.Compare(a.DeviceID, b.DeviceID) })
	return bindings
}
