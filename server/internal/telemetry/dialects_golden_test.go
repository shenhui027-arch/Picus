package telemetry

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"picus/internal/edgeproto"
)

// updateGolden rewrites the expected files under testdata/dialects.
var updateGolden = flag.Bool("update", false, "rewrite golden files")

// checkGolden compares got with testdata/dialects/<name>.json byte for byte.
func checkGolden(t *testing.T, name string, got any) {
	t.Helper()
	data, err := json.MarshalIndent(got, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	path := filepath.Join("testdata", "dialects", name+".json")
	if *updateGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s: %v (run with -update to create)", path, err)
	}
	if !bytes.Equal(want, data) {
		t.Errorf("%s differs from the golden file\n--- got ---\n%s", path, data)
	}
}

// requestLog records every request a fake Prometheus receives, sorted, so concurrent probes compare stably.
type requestLog struct {
	mu   sync.Mutex
	seen []string
}

func (l *requestLog) add(r *http.Request) {
	_ = r.ParseForm()
	l.mu.Lock()
	defer l.mu.Unlock()
	keys := make([]string, 0, len(r.Form))
	for key := range r.Form {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	line := r.URL.Path
	for _, key := range keys {
		for _, value := range r.Form[key] {
			line += " " + key + "=" + value
		}
	}
	l.seen = append(l.seen, line)
}

func (l *requestLog) sorted() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := slices.Clone(l.seen)
	slices.Sort(out)
	return out
}

type probeScenario struct {
	name       string
	failCount  bool
	present    []string
	labels     map[string][]string // labels per metric, without __name__
	failLabels []string            // metrics whose label request fails
	uname      string              // result array of node_uname_info
	hostNames  []string            // values of host_name
	targets    map[string]string   // metric -> result array of its count by (...) target query
	devices    fakeDevices
}

func vectorBody(result string) string {
	if result == "" {
		result = "[]"
	}
	return `{"status":"success","data":{"resultType":"vector","result":` + result + `}}`
}

func (s probeScenario) server(log *requestLog) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.add(r)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v1/query":
			query := r.Form.Get("query")
			switch {
			case strings.HasPrefix(query, "count by (__name__)"):
				if s.failCount {
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = io.WriteString(w, `{"status":"error","errorType":"unavailable","error":"overloaded"}`)
					return
				}
				var items []string
				for _, name := range s.present {
					items = append(items, `{"metric":{"__name__":"`+name+`"},"value":[1,"1"]}`)
				}
				_, _ = io.WriteString(w, vectorBody("["+strings.Join(items, ",")+"]"))
			case strings.HasSuffix(query, "node_uname_info") && !strings.Contains(query, "("): // with or without a site prefix
				_, _ = io.WriteString(w, vectorBody(s.uname))
			default:
				for metric, result := range s.targets {
					if strings.HasSuffix(query, "("+metric+")") {
						_, _ = io.WriteString(w, vectorBody(result))
						return
					}
				}
				_, _ = io.WriteString(w, vectorBody(""))
			}
		case r.URL.Path == "/api/v1/labels":
			metric := r.Form.Get("match[]")
			if slices.Contains(s.failLabels, metric) {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = io.WriteString(w, `{"status":"error","errorType":"unavailable","error":"overloaded"}`)
				return
			}
			labels := s.labels[metric]
			if labels == nil {
				labels = []string{"instance", "job"}
			}
			data, _ := json.Marshal(append([]string{"__name__"}, labels...))
			_, _ = io.WriteString(w, `{"status":"success","data":`+string(data)+`}`)
		case r.URL.Path == "/api/v1/label/host_name/values":
			data, _ := json.Marshal(s.hostNames)
			if s.hostNames == nil {
				data = []byte("[]")
			}
			_, _ = io.WriteString(w, `{"status":"success","data":`+string(data)+`}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

var (
	goldenNodeSeries = []string{"node_uname_info", "node_cpu_seconds_total", "node_load1", "node_memory_MemAvailable_bytes",
		"node_memory_MemTotal_bytes", "node_memory_SwapFree_bytes", "node_vmstat_oom_kill", "node_filesystem_avail_bytes",
		"node_filesystem_size_bytes", "node_filesystem_files_free", "node_filesystem_readonly", "node_disk_io_time_seconds_total",
		"node_disk_read_bytes_total", "node_disk_written_bytes_total", "node_network_receive_bytes_total",
		"node_network_transmit_bytes_total", "node_network_receive_errs_total", "node_netstat_Tcp_RetransSegs",
		"node_nf_conntrack_entries", "node_filefd_allocated", "node_timex_offset_seconds",
		"node_pressure_cpu_waiting_seconds_total", "node_systemd_unit_state"}
	goldenOtelSeries = []string{"system_cpu_time_seconds_total", "system_memory_usage_bytes", "system_cpu_load_average_1m",
		"system_filesystem_usage_bytes", "system_disk_io_bytes_total", "system_network_io_bytes_total"}
	goldenCadvisorSeries = []string{"container_cpu_usage_seconds_total", "container_cpu_cfs_throttled_periods_total",
		"container_cpu_cfs_throttled_seconds_total", "container_cpu_cfs_periods_total", "container_memory_working_set_bytes",
		"container_memory_rss", "container_spec_memory_limit_bytes", "container_memory_failcnt", "container_oom_events_total",
		"container_fs_usage_bytes", "container_fs_writes_bytes_total", "container_network_receive_bytes_total",
		"container_network_receive_errors_total", "container_processes", "container_file_descriptors", "container_last_seen"}
	goldenKSMSeries = []string{"kube_pod_info", "kube_pod_status_phase", "kube_pod_container_status_restarts_total",
		"kube_pod_container_status_last_terminated_reason", "kube_pod_container_resource_requests",
		"kube_pod_container_resource_limits", "kube_deployment_status_replicas_available"}
	goldenProcessSeries = []string{"namedprocess_namegroup_cpu_seconds_total", "namedprocess_namegroup_memory_bytes",
		"namedprocess_namegroup_num_procs", "namedprocess_namegroup_num_threads", "namedprocess_namegroup_open_filedesc",
		"namedprocess_namegroup_worst_fd_ratio", "namedprocess_namegroup_read_bytes_total",
		"namedprocess_namegroup_oldest_start_time_seconds"}
)

func labelsFor(names []string, labels []string, out map[string][]string) map[string][]string {
	if out == nil {
		out = map[string][]string{}
	}
	for _, name := range names {
		out[name] = labels
	}
	return out
}

func concat(lists ...[]string) []string {
	var out []string
	for _, list := range lists {
		out = append(out, list...)
	}
	return out
}

var goldenDevices = fakeDevices{
	{ID: 1, Name: "web-1", Facts: edgeproto.HostFacts{Hostname: "web-1.example.com"}},
	{ID: 2, Name: "db", Facts: edgeproto.HostFacts{Hostname: "db", Interfaces: []edgeproto.Interface{{Addrs: []string{"10.0.0.9/24"}}}}},
	{ID: 3, Name: "node-a", Facts: edgeproto.HostFacts{Hostname: "node-a"}, PrimaryIP: "10.0.0.20"},
	{ID: 4, Name: "cache", Facts: edgeproto.HostFacts{Hostname: "cache"}},
}

func goldenProbeScenarios() []probeScenario {
	k8sLabels := labelsFor(goldenNodeSeries, []string{"cpu", "device", "instance", "job", "mode", "mountpoint"}, nil)
	k8sLabels["node_uname_info"] = []string{"instance", "job", "nodename", "release"}
	k8sLabels["node_systemd_unit_state"] = []string{"instance", "job", "name", "state"}
	labelsFor(goldenCadvisorSeries, []string{"cluster", "container", "id", "image", "instance", "name", "namespace", "node", "pod"}, k8sLabels)
	labelsFor(goldenKSMSeries, []string{"cluster", "container", "namespace", "node", "pod", "resource"}, k8sLabels)
	labelsFor(goldenProcessSeries, []string{"groupname", "instance", "job", "memtype"}, k8sLabels)

	dockerLabels := labelsFor(goldenOtelSeries, []string{"device", "direction", "host_name", "mountpoint", "service_name", "state"}, nil)
	labelsFor(goldenCadvisorSeries[:8], []string{"id", "image", "instance", "name"}, dockerLabels)

	mixedLabels := map[string][]string{
		"node_cpu_seconds_total":         {"cpu", "host_name", "instance", "job", "mode"},
		"node_uname_info":                {"host_name", "instance", "nodename"},
		"node_memory_MemAvailable_bytes": {"host_name", "instance"},
		"node_memory_MemTotal_bytes":     {"host_name", "instance"},
		"node_systemd_unit_state":        {"host_name", "instance", "name", "state"},
	}
	labelsFor(goldenOtelSeries[:2], []string{"host_name", "state"}, mixedLabels)
	labelsFor(goldenProcessSeries, []string{"groupname", "instance"}, mixedLabels)

	borrowLabels := map[string][]string{
		"container_cpu_usage_seconds_total":         {"container", "cpu", "id", "image", "instance", "namespace", "pod"},
		"container_memory_working_set_bytes":        {"container", "id", "image", "instance", "pod"},
		"container_spec_memory_limit_bytes":         {"container", "id", "image", "instance", "namespace", "pod"},
		"container_cpu_cfs_throttled_periods_total": {"container", "id", "instance"},
		"container_cpu_cfs_periods_total":           {"container", "id", "instance", "pod"},
		"container_oom_events_total":                {"container", "id", "instance", "namespace"},
		"container_fs_usage_bytes":                  {"container", "device", "id", "instance"},
	}

	return []probeScenario{
		{
			name:    "k8s_full",
			present: concat(goldenNodeSeries, goldenCadvisorSeries, goldenKSMSeries, goldenProcessSeries),
			labels:  k8sLabels,
			uname: `[{"metric":{"__name__":"node_uname_info","nodename":"web-1","instance":"10.0.0.5:9100"},"value":[1,"1"]},
				{"metric":{"__name__":"node_uname_info","nodename":"ip-10-0-0-9","instance":"10.0.0.9:9100"},"value":[1,"1"]},
				{"metric":{"__name__":"node_uname_info","nodename":"node-a","instance":"10.0.0.20:9100"},"value":[1,"1"]}]`,
			targets: map[string]string{
				"container_cpu_usage_seconds_total": `[{"metric":{"instance":"10.0.0.20:10250","node":"node-a"},"value":[1,"4"]},
					{"metric":{"instance":"10.0.0.40:8080","node":"node-c"},"value":[1,"2"]},
					{"metric":{"instance":"10.0.0.40:8080","node":"node-d"},"value":[1,"2"]},
					{"metric":{"instance":"10.0.0.5:8080","node":"web-1"},"value":[1,"3"]}]`,
				"namedprocess_namegroup_cpu_seconds_total": `[{"metric":{"instance":"10.0.0.5:9256"},"value":[1,"5"]},
					{"metric":{"instance":"10.0.0.9:9256"},"value":[1,"2"]}]`,
			},
			devices: goldenDevices,
		},
		{
			name:      "otel_docker",
			present:   concat(goldenOtelSeries, goldenCadvisorSeries[:8]),
			labels:    dockerLabels,
			hostNames: []string{"db.example.com", "web-1"},
			targets: map[string]string{
				"container_cpu_usage_seconds_total": `[{"metric":{"instance":"10.0.0.5:8080"},"value":[1,"3"]}]`,
			},
			devices: goldenDevices,
		},
		{
			name: "node_otel_mixed",
			present: concat([]string{"node_uname_info", "node_cpu_seconds_total", "node_memory_MemAvailable_bytes",
				"node_memory_MemTotal_bytes", "node_systemd_unit_state"}, goldenOtelSeries[:2],
				[]string{"kube_deployment_status_replicas_available"}, goldenProcessSeries[:4]),
			labels: mixedLabels,
			uname: `[{"metric":{"__name__":"node_uname_info","host_name":"web-1","nodename":"web-1","instance":"10.0.0.5:9100"},"value":[1,"1"]},
				{"metric":{"__name__":"node_uname_info","host_name":"node-a","nodename":"node-a","instance":"10.0.0.20:9100"},"value":[1,"1"]}]`,
			hostNames: []string{"cache", "web-1"},
			targets: map[string]string{
				"namedprocess_namegroup_cpu_seconds_total": `[{"metric":{"instance":"node-a:9256"},"value":[1,"5"]}]`,
			},
			devices: goldenDevices,
		},
		{
			name: "uname_only_pods_from_cadvisor",
			present: []string{"node_uname_info", "container_cpu_usage_seconds_total", "container_memory_working_set_bytes",
				"container_spec_memory_limit_bytes", "container_cpu_cfs_throttled_periods_total", "container_cpu_cfs_periods_total",
				"container_oom_events_total", "container_fs_usage_bytes"},
			labels: borrowLabels,
			uname:  `[{"metric":{"__name__":"node_uname_info","nodename":"db","instance":"10.0.0.9:9100"},"value":[1,"1"]}]`,
			targets: map[string]string{
				"container_cpu_usage_seconds_total": `[{"metric":{"instance":"10.0.0.9:8080"},"value":[1,"3"]}]`,
			},
			devices: goldenDevices,
		},
		{
			name: "labels_fail",
			present: []string{"node_uname_info", "node_cpu_seconds_total", "node_load1", "container_cpu_usage_seconds_total",
				"container_memory_working_set_bytes", "namedprocess_namegroup_cpu_seconds_total"},
			failLabels: []string{"node_cpu_seconds_total", "container_cpu_usage_seconds_total", "container_memory_working_set_bytes",
				"namedprocess_namegroup_cpu_seconds_total"},
			uname: `[{"metric":{"__name__":"node_uname_info","nodename":"web-1","instance":"10.0.0.5:9100"},"value":[1,"1"]}]`,
			targets: map[string]string{
				"container_cpu_usage_seconds_total":        `[{"metric":{"instance":"10.0.0.5:8080"},"value":[1,"3"]}]`,
				"namedprocess_namegroup_cpu_seconds_total": `[{"metric":{"instance":"10.0.0.5:9256"},"value":[1,"5"]}]`,
			},
			devices: goldenDevices,
		},
		{
			name:    "node_without_host_label",
			present: concat(goldenNodeSeries[:6], goldenProcessSeries),
			labels: labelsFor(goldenProcessSeries, []string{"groupname"},
				labelsFor(goldenNodeSeries[:6], []string{"cpu", "job", "mode"}, nil)),
			uname:   `[{"metric":{"__name__":"node_uname_info","nodename":"web-1"},"value":[1,"1"]}]`,
			devices: goldenDevices,
		},
		{
			name:    "pods_without_usage",
			present: concat(goldenKSMSeries, goldenProcessSeries[:2]),
			labels:  labelsFor(goldenKSMSeries, []string{"container", "namespace", "pod"}, nil),
		},
		{
			// cluster is on the kube-state-metrics series only; cAdvisor's usage series lack it.
			name: "pods_cluster_partial",
			present: concat([]string{"container_cpu_usage_seconds_total", "container_memory_working_set_bytes",
				"container_cpu_cfs_throttled_periods_total", "container_cpu_cfs_periods_total"}, goldenKSMSeries),
			labels: labelsFor([]string{"container_cpu_usage_seconds_total", "container_memory_working_set_bytes",
				"container_cpu_cfs_throttled_periods_total", "container_cpu_cfs_periods_total"},
				[]string{"container", "id", "image", "instance", "namespace", "pod"},
				labelsFor(goldenKSMSeries, []string{"cluster", "container", "namespace", "node", "pod", "resource"}, nil)),
			targets: map[string]string{
				"container_cpu_usage_seconds_total": `[{"metric":{"instance":"10.0.0.20:10250"},"value":[1,"4"]}]`,
			},
			devices: goldenDevices,
		},
		{
			// node_exporter and OTel together, node_exporter without any host label candidate.
			name: "node_otel_no_host_label",
			present: concat([]string{"node_uname_info", "node_cpu_seconds_total", "node_memory_MemAvailable_bytes",
				"node_memory_MemTotal_bytes"}, goldenOtelSeries[:2]),
			labels: labelsFor(goldenOtelSeries[:2], []string{"host_name", "state"},
				labelsFor([]string{"node_uname_info", "node_cpu_seconds_total", "node_memory_MemAvailable_bytes",
					"node_memory_MemTotal_bytes"}, []string{"cpu", "job", "mode"}, nil)),
			uname:     `[{"metric":{"__name__":"node_uname_info","nodename":"web-1"},"value":[1,"1"]}]`,
			hostNames: []string{"cache", "web-1"},
			devices:   goldenDevices,
		},
		{name: "count_fails", failCount: true, devices: goldenDevices},
		{name: "empty"},
	}
}

// Golden snapshot of the probe: the capabilities it reports, every request it makes, and the panels
// each object then gets. Any change to the metric catalog must keep these byte for byte.
func TestGoldenProbeAndPanels(t *testing.T) {
	for _, s := range goldenProbeScenarios() {
		t.Run(s.name, func(t *testing.T) {
			log := &requestLog{}
			prom := s.server(log)
			defer prom.Close()
			m := newModule(prom.URL, "", "")
			if s.devices != nil {
				m.UseDevices(s.devices)
			}
			caps := m.RefreshCapabilities(t.Context())
			panels := map[string]panelSet{}
			for _, object := range []string{ObjectHost, ObjectContainer, ObjectPod, ObjectProcess} {
				panels[object] = panelsFor(object, caps)
			}
			golden := map[string]any{"capabilities": caps, "requests": log.sorted(), "panels": panels}
			addGoldenPanelsBySchema(golden, caps)
			checkGolden(t, "probe_"+s.name, golden)
		})
	}
}

func addGoldenPanelsBySchema(golden map[string]any, caps Capabilities) {
	if !slices.ContainsFunc(caps.Objects, func(obj ObjectCaps) bool {
		return obj.Object == ObjectHost && strings.Contains(obj.Schema, "+")
	}) {
		return
	}
	schemas := map[string]struct{}{}
	for _, binding := range caps.Hosts {
		if binding.Schema != "" {
			schemas[binding.Schema] = struct{}{}
		}
	}
	panels := make(map[string]panelSet, len(schemas))
	for _, schema := range slices.Sorted(maps.Keys(schemas)) {
		panels[schema] = panelsForSchema(ObjectHost, schema, caps)
	}
	golden["panels_by_schema"] = panels
}

// Golden snapshot of panels for hand-written capabilities, the shapes existing tests build.
func TestGoldenPanelsFromCapabilities(t *testing.T) {
	series := func(names []string, labels ...string) []SeriesCaps {
		var out []SeriesCaps
		for _, name := range names {
			out = append(out, SeriesCaps{Name: name, Present: true, Labels: labels})
		}
		return out
	}
	cases := map[string]Capabilities{
		"node_instance": {Objects: []ObjectCaps{{Object: ObjectHost, Status: "available", Schema: "node_exporter",
			Labels: map[string]string{"host": "instance"}, Series: series(goldenNodeSeries, "instance")}}},
		"node_and_otel_nodename": {Objects: []ObjectCaps{{Object: ObjectHost, Status: "available", Schema: "node_exporter+otel_hostmetrics",
			Labels: map[string]string{"host": "nodename"}, Series: series(concat(goldenNodeSeries, goldenOtelSeries), "nodename")}}},
		"otel_only": {Objects: []ObjectCaps{{Object: ObjectHost, Status: "available", Schema: "otel_hostmetrics",
			Labels: map[string]string{"host": "host_name"}, Series: series(goldenOtelSeries, "host_name")}}},
		"container_name_label": {Objects: []ObjectCaps{{Object: ObjectContainer, Status: "available", Schema: "cadvisor",
			Labels: map[string]string{"container": "name"}, Series: series(goldenCadvisorSeries, "name", "namespace")}}},
		"container_without_label": {Objects: []ObjectCaps{{Object: ObjectContainer, Status: "available", Schema: "cadvisor",
			Labels: map[string]string{}, Series: series(goldenCadvisorSeries, "id")}}},
		"pod_cluster": {Objects: []ObjectCaps{{Object: ObjectPod, Status: "available", Schema: "cadvisor+kube_state_metrics",
			Labels: map[string]string{"cluster": "cluster", "container": "container"},
			Series: series(concat(goldenCadvisorSeries[:5], goldenKSMSeries), "cluster", "container", "pod")}}},
		"absent_objects": {Objects: []ObjectCaps{{Object: ObjectHost, Status: "absent"}, {Object: ObjectProcess, Status: "failed"}}},
	}
	names := make([]string, 0, len(cases))
	for name := range cases {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			panels := map[string]panelSet{}
			for _, object := range []string{ObjectHost, ObjectContainer, ObjectPod, ObjectProcess} {
				panels[object] = panelsFor(object, cases[name])
			}
			checkGolden(t, "panels_"+name, panels)
		})
	}
}

// Golden snapshot of the RCA metrics route's requests: the host scrape probe and every family's
// queries, for each host schema the probe can find.
func TestGoldenRCAQueries(t *testing.T) {
	const start, end = 1790003300, 1790003600
	stream := func(label, value string, step int) string {
		var values []string
		for i := 0; i < 20; i++ {
			at := start - 600 + i*step
			values = append(values, fmt.Sprintf(`[%d,"%d"]`, at, at))
		}
		return `{"metric":{"` + label + `":"` + value + `"},"values":[` + strings.Join(values, ",") + `]}`
	}
	cases := []struct {
		name    string
		streams []string
	}{
		{"node", []string{stream("instance", "10.0.0.5:9100", 15), stream("instance", "10.0.0.9:9100", 15)}},
		{"node_slow", []string{stream("instance", "10.0.0.5:9100", 60)}},
		{"otel", []string{stream("host_name", "web-1", 30)}},
		{"node_and_otel", []string{stream("host_name", "web-1", 10), stream("instance", "10.0.0.5:9100", 15)}},
		{"none", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			log := &requestLog{}
			prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				log.add(r)
				w.Header().Set("Content-Type", "application/json")
				query := r.Form.Get("query")
				if r.URL.Path == "/api/v1/query" && strings.Contains(query, "timestamp(node_cpu_seconds_total") {
					_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"matrix","result":[`+strings.Join(c.streams, ",")+`]}}`)
					return
				}
				_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"matrix","result":[]}}`)
			}))
			defer prom.Close()
			rec := call(newModule(prom.URL, closedServerURL(), closedServerURL()).rcaAnomalies,
				fmt.Sprintf("/api/v1/telemetry/rca/anomalies?service=checkout-web&start=%d&end=%d", start, end))
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
			}
			var body struct {
				Missing []string  `json:"missing"`
				Budget  RCABudget `json:"budget"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			// Compare baseline instants independently of the test machine's time zone.
			body.Budget.Baseline.Start = body.Budget.Baseline.Start.UTC()
			body.Budget.Baseline.End = body.Budget.Baseline.End.UTC()
			checkGolden(t, "rca_"+c.name, map[string]any{"requests": log.sorted(), "missing": body.Missing, "budget": body.Budget})
		})
	}
}

// Golden snapshot of a site catalog layered on the built-in one: node_exporter under a site prefix
// next to unprefixed OTel, and a site query for a cAdvisor panel. Probe requests, panels, and the
// RCA metrics route's requests.
func TestGoldenSiteDialects(t *testing.T) {
	root := dialectSite(t, map[string]string{"10-site.yaml": `- dialect: node_exporter
  metric_prefix: site_
- dialect: cadvisor
  capabilities:
    - id: cpu
      query: 'topk(20, sum by ($by) (rate(container_cpu_usage_seconds_total{$container_matchers,$sel}[$__rate_interval])))'
`})
	builtin := activeDialects.Load()
	activate, err := buildDialects(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { activeDialects.Store(builtin) })
	activate()

	nodeSeries := []string{"node_uname_info", "node_cpu_seconds_total", "node_load1", "node_memory_MemAvailable_bytes",
		"node_memory_MemTotal_bytes", "node_filesystem_avail_bytes", "node_filesystem_size_bytes", "node_systemd_unit_state"}
	var present []string
	labels := map[string][]string{}
	for _, name := range nodeSeries {
		present = append(present, "site_"+name)
		labels["site_"+name] = []string{"instance", "job", "mode"}
	}
	labels["site_node_systemd_unit_state"] = []string{"instance", "name", "state"}
	present = append(present, goldenOtelSeries[:2]...)
	labelsFor(goldenOtelSeries[:2], []string{"host_name", "state"}, labels)
	present = append(present, goldenCadvisorSeries[:5]...)
	labelsFor(goldenCadvisorSeries[:5], []string{"id", "image", "instance", "name"}, labels)
	s := probeScenario{
		present: present, labels: labels, devices: goldenDevices, hostNames: []string{"web-1"},
		uname: `[{"metric":{"__name__":"site_node_uname_info","nodename":"db","instance":"10.0.0.9:9100"},"value":[1,"1"]}]`,
		targets: map[string]string{
			"container_cpu_usage_seconds_total": `[{"metric":{"instance":"10.0.0.9:8080"},"value":[1,"3"]}]`,
		},
	}
	log := &requestLog{}
	prom := s.server(log)
	defer prom.Close()
	m := newModule(prom.URL, "", "")
	m.UseDevices(s.devices)
	caps := m.RefreshCapabilities(t.Context())
	panels := map[string]panelSet{}
	for _, object := range []string{ObjectHost, ObjectContainer, ObjectPod, ObjectProcess} {
		panels[object] = panelsFor(object, caps)
	}

	const start, end = 1790003300, 1790003600
	var values []string
	for i := 0; i < 20; i++ {
		at := start - 600 + i*15
		values = append(values, fmt.Sprintf(`[%d,"%d"]`, at, at))
	}
	rcaLog := &requestLog{}
	rcaProm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rcaLog.add(r)
		w.Header().Set("Content-Type", "application/json")
		result := ""
		if strings.Contains(r.Form.Get("query"), "timestamp(site_node_cpu_seconds_total") {
			result = `{"metric":{"instance":"10.0.0.9:9100"},"values":[` + strings.Join(values, ",") + `]}`
		}
		_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"matrix","result":[`+result+`]}}`)
	}))
	defer rcaProm.Close()
	rec := call(newModule(rcaProm.URL, closedServerURL(), closedServerURL()).rcaAnomalies,
		fmt.Sprintf("/api/v1/telemetry/rca/anomalies?service=checkout-web&start=%d&end=%d", start, end))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	golden := map[string]any{
		"capabilities": caps, "requests": log.sorted(), "panels": panels, "rca_requests": rcaLog.sorted(),
	}
	addGoldenPanelsBySchema(golden, caps)
	checkGolden(t, "site_prefix_with_builtin", golden)
}
