package telemetry

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"picus/internal/config"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/catalog"
	"picus/internal/catalog/catalogtest"
)

func readBuiltinDialects(t *testing.T) []catalog.File[Dialect] {
	t.Helper()
	files, err := catalog.Load[Dialect](builtinDialects, dialectPattern)
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestMeaningKeys(t *testing.T) {
	keys := MeaningKeys()
	if len(keys) == 0 || !slices.IsSorted(keys) || !slices.Contains(keys, "node_load1") {
		t.Fatalf("expected sorted meaning keys including node_load1, got %v", keys)
	}
	for i, key := range keys {
		if strings.ContainsAny(key, ".:") {
			t.Errorf("meaning key %q contains an i18next separator", key)
		}
		if i > 0 && key == keys[i-1] {
			t.Errorf("duplicate meaning key %q", key)
		}
	}
}

func TestDialectSamples(t *testing.T) {
	type sampleCase struct {
		kind string
		DialectSample
	}
	catalogtest.RunSamples(t, readBuiltinDialects(t), func(d Dialect) []sampleCase {
		out := make([]sampleCase, 0, len(d.Samples))
		if len(d.Samples) < 2 {
			t.Errorf("%s: expected at least two samples", d.Dialect)
		}
		for _, sample := range d.Samples {
			out = append(out, sampleCase{d.Object, sample})
		}
		return out
	}, func(sample sampleCase) error {
		observed := make(map[string]*seriesObservation)
		for _, name := range sample.Present {
			observed[name] = &seriesObservation{labels: sample.Labels[name]}
		}
		obj, err := activeDialects.Load().deriveObjectCaps(sample.kind, observed, false, nil)
		if err != nil {
			return err
		}
		want := sample.Expect
		if want.Status == "" {
			want.Status = "available"
		}
		if obj.Status != want.Status || obj.Schema != want.Schema || !maps.Equal(obj.Labels, want.Labels) {
			return fmt.Errorf("status/schema/labels = %s/%s/%v, want %s/%s/%v",
				obj.Status, obj.Schema, obj.Labels, want.Status, want.Schema, want.Labels)
		}
		set := panelsFor(sample.kind, Capabilities{Objects: []ObjectCaps{obj}})
		var ids []string
		for _, item := range set.Items {
			ids = append(ids, item.ID)
		}
		if !slices.Equal(ids, want.Capabilities) {
			return fmt.Errorf("panels = %v, want %v", ids, want.Capabilities)
		}
		return nil
	})
}

func TestPanelsFollowSchema(t *testing.T) {
	caps := Capabilities{Objects: []ObjectCaps{{
		Object: ObjectHost, Status: "available", Schema: "node_exporter+otel_hostmetrics",
		Labels: map[string]string{"host": "host_name"},
		LabelsBySchema: map[string]map[string]string{
			"node_exporter":    {},
			"otel_hostmetrics": {"host": "host_name"},
		},
		Series: []SeriesCaps{
			{Name: "node_cpu_seconds_total", Present: true},
			{Name: "system_cpu_time_seconds_total", Present: true},
		},
	}}}
	checkOTel := func(set panelSet) {
		t.Helper()
		if set.Schema != "otel_hostmetrics" || set.HostLabel != "host_name" ||
			set.HostMetric != "system_cpu_time_seconds_total" || len(set.Items) == 0 {
			t.Errorf("OTel panels: %+v", set)
		}
	}
	checkOTel(panelsFor(ObjectHost, caps))
	if set := panelsForSchema(ObjectHost, "node_exporter", caps); set.Schema != "node_exporter" ||
		set.HostLabel != "" || set.HostMetric != "node_uname_info" || len(set.Items) != 0 {
		t.Errorf("node panels without a host label: %+v", set)
	}

	caps.Objects[0].LabelsBySchema["node_exporter"] = map[string]string{"host": "instance"}
	if set := panelsFor(ObjectHost, caps); set.Schema != "node_exporter" || set.HostLabel != "instance" ||
		len(set.Items) != 1 || !strings.Contains(set.Items[0].Query, "by (instance)") {
		t.Errorf("node panels with a host label: %+v", set)
	}
	checkOTel(panelsForSchema(ObjectHost, "otel_hostmetrics", caps))
}

func TestInvalidDialects(t *testing.T) {
	cases := []struct {
		name, dialect, path, message string
		change                       func(*Dialect)
	}{
		{"duplicate series", "node_exporter", "series[1].name", "指标名重复", func(d *Dialect) {
			d.Series[1].Name = d.Series[0].Name
		}},
		{"unknown token", "node_exporter", "capabilities[0].query", "未知占位符 $unknown", func(d *Dialect) {
			d.Capabilities[0].Query = "$unknown " + d.Capabilities[0].Query
		}},
		{"bad PromQL", "node_exporter", "capabilities[0].query", "parse error", func(d *Dialect) {
			d.Capabilities[0].Query += " +"
		}},
		{"misplaced window", "node_exporter", "capabilities[0].query", "此处不能使用占位符 $window", func(d *Dialect) {
			d.Capabilities[0].Query = strings.ReplaceAll(d.Capabilities[0].Query, "$__rate_interval", "$window")
		}},
		{"duplicate scrape source", "otel_hostmetrics", "scrape.source_label", "采样源标签重复", func(d *Dialect) {
			d.Scrape.SourceLabel = "instance"
		}},
		{"unknown RCA id", "node_exporter", "capabilities[7].id", "未知 RCA 能力", func(d *Dialect) {
			d.Capabilities[7].ID = "unknown"
		}},
		{"unknown borrow dialect", "kube_state_metrics", "borrow[0].from", "未知被借口径", func(d *Dialect) {
			d.Borrow[0].From = "unknown"
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var docs []dialectDocument
			for _, file := range readBuiltinDialects(t) {
				if file.Value.Dialect == tc.dialect {
					tc.change(&file.Value)
				}
				docs = append(docs, dialectDocument{value: file.Value, origin: dialectLocation{file: file.Name}})
			}
			_, err := compileDialects(docs)
			if err == nil || !strings.Contains(err.Error(), tc.dialect+".yaml:"+tc.path) || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("error = %v, want %s and %q", err, tc.path, tc.message)
			}
		})
	}
}

func dialectSite(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	base := filepath.Join(root, dialectSiteDir)
	if err := os.Mkdir(base, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(base, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestInvalidSiteDialects(t *testing.T) {
	cases := []struct{ name, input, field string }{
		{"unknown capability", "- dialect: node_exporter\n  capabilities: [{id: missing, query: up}]\n", "$[0].capabilities[0].id"},
		{"forbidden object", "dialect: node_exporter\nobject: pod\n", "$.object"},
		{"forbidden capability field", "dialect: node_exporter\ncapabilities: [{id: cpu, title: CPU}]\n", "$.capabilities[0].title"},
		{"unknown field", "dialect: node_exporter\nmetric_prefx: site_\n", "$"},
		{"invalid overridden query", "- dialect: cadvisor\n  metric_prefix: ignored_\n- dialect: node_exporter\n  capabilities: [{id: cpu, query: 'node_load1{$sel} +'}]\n", "$[1].capabilities[0].query"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			current := activeDialects.Load()
			activate, err := buildDialects(dialectSite(t, map[string]string{"bad.yaml": tc.input}))
			if err == nil || !strings.Contains(err.Error(), "bad.yaml:"+tc.field) || activate != nil {
				t.Fatalf("error = %v, want bad.yaml:%s", err, tc.field)
			}
			if activeDialects.Load() != current {
				t.Fatal("failed build changed the active catalog")
			}
		})
	}
}

func TestSiteDialects(t *testing.T) {
	root := dialectSite(t, map[string]string{
		"10-local.yaml": `- dialect: node_exporter
  metric_prefix: obsolete_
- dialect: cadvisor
  capabilities:
    - id: cpu
      requires: [container_cpu_usage_seconds_total, container_memory_working_set_bytes]
      query: 'sum by ($by) (rate(container_cpu_usage_seconds_total{$container_matchers,$sel}[$__rate_interval]))'
`,
		"20-local.yaml": `- dialect: node_exporter
  metric_prefix: site_
  series:
    - {name: node_site_cpu_usage, meaning: Site CPU usage}
- dialect: cadvisor
  capabilities:
    - id: cpu
      requires: [container_cpu_usage_seconds_total]
- dialect: categraf_host
  display: Categraf
  object: host
  priority: 30
  series:
    - {name: categraf_cpu_usage, meaning: CPU usage}
  labels:
    host: {default: machine}
`,
	})
	builtin := activeDialects.Load()
	builtinKeys := MeaningKeys()
	activate, err := buildDialects(root)
	if err != nil {
		var warnings catalog.Errors
		if !errors.As(err, &warnings) {
			t.Fatal(err)
		}
		for _, warning := range warnings {
			var w catalog.Warning
			if !errors.As(warning, &w) {
				t.Fatal(warning)
			}
		}
	}
	if activate == nil {
		t.Fatal("build did not return an activation function")
	}
	if activeDialects.Load() != builtin {
		t.Fatal("build changed the active catalog before activation")
	}
	t.Cleanup(func() { activeDialects.Store(builtin) })
	activate()
	dir := activeDialects.Load()
	if got := MeaningKeys(); !slices.Equal(got, builtinKeys) {
		t.Errorf("site catalog changed meaning keys: %v", got)
	}

	scenario := probeScenario{
		present: []string{"site_node_cpu_seconds_total", "system_cpu_time_seconds_total", "container_cpu_usage_seconds_total", "categraf_cpu_usage"},
		labels: map[string][]string{
			"site_node_cpu_seconds_total":       {"instance"},
			"system_cpu_time_seconds_total":     {"host_name"},
			"container_cpu_usage_seconds_total": {"name"},
			"categraf_cpu_usage":                {"machine"},
		},
		devices: goldenDevices,
	}
	log := &requestLog{}
	prom := scenario.server(log)
	defer prom.Close()
	m := newModule(prom.URL, "", "")
	m.UseDevices(scenario.devices)
	caps := m.RefreshCapabilities(t.Context())
	if caps.Error != "" {
		t.Fatal(caps.Error)
	}
	host := caps.Objects[0]
	if host.Schema != "node_exporter+otel_hostmetrics+categraf_host" || host.Status != "available" {
		t.Fatalf("host capability = %+v", host)
	}
	if !slices.ContainsFunc(host.Series, func(s SeriesCaps) bool {
		return s.Present && s.Name == "site_node_cpu_seconds_total" && s.MeaningKey == "node_cpu_seconds_total"
	}) || !slices.ContainsFunc(host.Series, func(s SeriesCaps) bool {
		return s.Present && s.Name == "categraf_cpu_usage" && s.Schema == "categraf_host" && s.MeaningKey == "" && s.Meaning != ""
	}) || !slices.ContainsFunc(host.Series, func(s SeriesCaps) bool {
		return s.Name == "site_node_site_cpu_usage" && s.MeaningKey == "" && s.Meaning == "Site CPU usage"
	}) {
		t.Fatalf("unexpected prefixed or site series: %+v", host.Series)
	}
	if !slices.Equal(HostSeriesPatterns(), []string{"site_node_*", "system_*", "categraf_cpu_*"}) {
		t.Errorf("host series patterns = %v", HostSeriesPatterns())
	}
	requests := strings.Join(log.sorted(), "\n")
	for _, want := range []string{
		`count by (__name__) ({__name__=~"site_node_uname_info|site_node_cpu_seconds_total|`,
		"system_network_io_bytes_total|categraf_cpu_usage|container_cpu_usage_seconds_total",
		"/api/v1/labels end=", "match[]=site_node_cpu_seconds_total",
		"match[]=categraf_cpu_usage", "match[]=container_cpu_usage_seconds_total",
		"match[]=system_cpu_time_seconds_total", "/api/v1/query limit=5000 query=site_node_uname_info",
	} {
		if !strings.Contains(requests, want) {
			t.Errorf("missing %q in requests:\n%s", want, requests)
		}
	}
	if strings.Contains(requests, "match[]=node_cpu_seconds_total") || strings.Contains(requests, "obsolete_") {
		t.Errorf("found an inactive name in requests:\n%s", requests)
	}
	if !slices.ContainsFunc(log.sorted(), func(request string) bool {
		return strings.HasPrefix(request, "/api/v1/label/host_name/values ") &&
			strings.Contains(request, " match[]=system_cpu_time_seconds_total ")
	}) {
		t.Errorf("missing OTel inventory request:\n%s", requests)
	}

	hostPanels := panelsFor(ObjectHost, caps)
	if hostPanels.HostMetric != "site_node_uname_info" || len(hostPanels.Items) != 1 ||
		hostPanels.Items[0].Query != `100 * (1 - avg by (instance) (rate(site_node_cpu_seconds_total{mode="idle",$sel}[$__rate_interval])))` {
		t.Errorf("host panels = %+v", hostPanels)
	}
	container := panelsFor(ObjectContainer, caps)
	if len(container.Items) != 1 || container.Items[0].Query != `sum by (name) (rate(container_cpu_usage_seconds_total{name!="",$sel}[$__rate_interval]))` {
		t.Errorf("overridden container panels = %+v", container)
	}

	probe := dir.hostScrapeQuery("", time.Unix(1790003300, 0), 300, 5)
	if !strings.Contains(probe, `max by (instance) (timestamp(site_node_cpu_seconds_total{instance!=""})) or max by (host_name) (timestamp(system_cpu_time_seconds_total{host_name!=""}))`) {
		t.Errorf("scrape query = %s", probe)
	}
	var ids []string
	for _, q := range dir.rcaQueries(map[string]int{"host": 15}, dir.byName["node_exporter"], newModule("", "", "").traceMetricProbe(t.Context(), nil, config.Component{}), nil, RCAScope{}) {
		if q.family != "host" {
			continue
		}
		ids = append(ids, q.id)
		if !strings.Contains(q.query, "site_node_") || strings.Contains(strings.ReplaceAll(q.query, "site_node_", ""), "node_") ||
			!strings.Contains(q.query, `"$1"`) {
			t.Errorf("host RCA query %s = %s", q.id, q.query)
		}
	}
	if !slices.Equal(ids, rcaHostResourceIDs) {
		t.Errorf("host RCA queries = %v, want %v", ids, rcaHostResourceIDs)
	}
}

func TestSiteDialectWarnings(t *testing.T) {
	const host = `- dialect: categraf_host
  display: Categraf
  object: host
  priority: 30
  series:
    - {name: categraf_cpu_usage, meaning: CPU usage}
  labels:
    host: {default: machine}
`
	complete := host + `  scrape: {metric: categraf_cpu_usage, source_label: machine}
  inventory: {label_values: machine}
  capabilities:
`
	for _, id := range rcaHostResourceIDs {
		complete += fmt.Sprintf("    - {id: %s, use: rca, query: 'sum by (machine) (categraf_cpu_usage)'}\n", id)
	}
	for _, tc := range []struct {
		name, input string
		paths       []string
	}{
		{"missing scrape and inventory", host, []string{"bad.yaml:$[0].scrape", "bad.yaml:$[0].inventory"}},
		{"complete host dialect", complete, nil},
		{"existing dialect patch", "dialect: node_exporter\nmetric_prefix: site_\n", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			activate, err := buildDialects(dialectSite(t, map[string]string{"bad.yaml": tc.input}))
			if activate == nil {
				t.Fatalf("build did not return an activation function: %v", err)
			}
			if len(tc.paths) == 0 {
				if err != nil {
					t.Fatalf("build returned unexpected warnings or errors: %v", err)
				}
				return
			}
			var warnings catalog.Errors
			if !errors.As(err, &warnings) || len(warnings) != len(tc.paths) {
				t.Fatalf("build returned %v, want %d warnings", err, len(tc.paths))
			}
			for i, warning := range warnings {
				var w catalog.Warning
				if !errors.As(warning, &w) || !strings.Contains(warning.Error(), tc.paths[i]) {
					t.Errorf("problem = %v, want a warning at %s", warning, tc.paths[i])
				}
			}
		})
	}
}
