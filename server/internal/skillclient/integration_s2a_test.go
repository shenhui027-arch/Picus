//go:build linux

package skillclient

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"picus/internal/skillops"
	"picus/internal/skilltool"
)

type observabilityITCase struct {
	want     string
	input    map[string]any
	optional bool // the fixture may not start the module exposing this route
}

var observabilityITRings = map[string][]struct {
	role     string
	optional bool
	want     string
}{
	"loki": {
		{role: "ingester"},
		{role: "distributor", optional: true},
		{role: "ruler", optional: true, want: "Ruler"},
		{role: "compactor", optional: true},
		{role: "indexgateway", optional: true},
	},
	"tempo": {
		{role: "ingester"},
		{role: "distributor", optional: true},
		{role: "compactor", optional: true},
		{role: "metrics-generator", optional: true},
	},
}

var observabilityITCases = map[string]map[string]observabilityITCase{
	"prometheus": {
		"targets":       {want: "activeTargets"},
		"rules":         {want: "groups"},
		"alerts":        {want: "alerts"},
		"alertmanagers": {want: "activeAlertmanagers"},
		"runtime_info":  {want: "startTime"},
		"build_info":    {want: "version"},
		"flags":         {want: "config.file"},
		"config":        {want: "scrape_configs"},
		"tsdb_status":   {want: "headStats"},
		"walreplay":     {want: "current"},
		"scrape_pools":  {want: "scrapePools"},
		"query":         {want: "resultType", input: map[string]any{"query": "up"}},
	},
	"alertmanager": {
		"status":       {want: "versionInfo"},
		"receivers":    {want: "name"},
		"alerts":       {},
		"alert_groups": {},
		"silences":     {input: map[string]any{"state": "active"}},
		"ready":        {want: "OK"},
		"healthy":      {want: "OK"},
	},
	"grafana": {
		"health":            {want: "database"},
		"datasources":       {want: "picus-prometheus"},
		"datasource_health": {want: "status", input: map[string]any{"uid": "picus-prometheus"}},
		"admin_stats":       {want: "orgs"},
		"settings":          {want: "database"},
		"search":            {},
		"alert_rules":       {want: "groups"},
		"alert_instances":   {},
		"service_accounts":  {want: "serviceAccounts"},
		"org":               {want: "Main Org."},
	},
	"loki": {
		"ready":        {want: "ready"},
		"buildinfo":    {want: "version"},
		"services":     {want: "Running"},
		"config":       {want: "target"},
		"ring":         {want: "Ring Status"},
		"labels":       {want: "success"},
		"index_stats":  {want: "streams", input: map[string]any{"query": `{job="picus"}`}},
		"index_volume": {want: "resultType", input: map[string]any{"query": `{job="picus"}`}},
		"rules":        {want: "picus_fixture:log_entries:rate5m"},
	},
	"tempo": {
		"ready":       {want: "ready"},
		"buildinfo":   {want: "version"},
		"services":    {want: "Running"},
		"endpoints":   {want: "/ready"},
		"config":      {want: "storage"},
		"overrides":   {want: "Overrides: tenants"},
		"ring":        {want: "Ring Status"},
		"echo":        {want: "echo"},
		"search_tags": {},
	},
	"otel-collector": {
		"metrics":    {want: "otelcol_"},
		"health":     {want: "status"},
		"servicez":   {want: "service"},
		"pipelinez":  {want: "pipeline"},
		"extensionz": {want: "extension"},
		"featurez":   {want: "feature", optional: true},
	},
	"docker": {
		"ping":              {want: "OK"},
		"version":           {want: "ApiVersion"},
		"info":              {want: "LoggingDriver"},
		"containers":        {want: "picus-flap"},
		"container_inspect": {want: "RestartCount", input: map[string]any{"id": "picus-secret"}},
		"container_stats":   {want: "memory_stats", input: map[string]any{"id": "picus-secret"}},
		"container_top":     {want: "Processes", input: map[string]any{"id": "picus-secret"}},
		"container_logs":    {want: "token=***", input: map[string]any{"id": "picus-secret"}},
		"container_changes": {input: map[string]any{"id": "picus-secret"}},
		"events":            {want: "container"},
		"disk_usage":        {want: "LayersSize"},
		"images":            {want: "alpine"},
		"volumes":           {want: "Volumes"},
		"networks":          {want: "bridge"},
	},
	"keepalived": {
		"process": {want: "pid_files"},
		"vip":     {want: "\"present\":true"},
		"config":  {want: "auth_pass ***"},
		"log":     {want: "MASTER", input: map[string]any{"filter": "state"}},
	},
}

func TestITObservabilityHTTP(t *testing.T) {
	for _, fixture := range []struct {
		component, env, series string
	}{
		{"prometheus", "PROMETHEUS2", "2.45"},
		{"prometheus", "PROMETHEUS3", "3.5"},
		{"alertmanager", "ALERTMANAGER25", "0.25"},
		{"alertmanager", "ALERTMANAGER28", "0.28"},
		{"grafana", "GRAFANA9", "9.5"},
		{"grafana", "GRAFANA11", "11.0"},
		{"loki", "LOKI29", "2.9"},
		{"loki", "LOKI34", "3.4"},
		{"tempo", "TEMPO23", "2.3"},
		{"tempo", "TEMPO27", "2.7"},
		{"otel-collector", "OTEL96", "0.96"},
		{"otel-collector", "OTEL158", "0.158"},
	} {
		t.Run(fixture.env, func(t *testing.T) {
			prefix := "PICUS_IT_" + fixture.env
			address := itEnv(t, prefix+"_ADDR")
			target := func(address string) *Target {
				result := testTarget(fixture.component, address)
				if fixture.component == "grafana" {
					result.Username = itEnv(t, "PICUS_IT_GRAFANA_USER")
					result.Password = itEnv(t, "PICUS_IT_GRAFANA_PASSWORD")
				}
				return result
			}
			var raw Detected
			if fixture.env == "OTEL96" {
				// The old exporter may not expose service_version. Use the fixture's pinned version
				// to exercise its catalog variant even when the runtime would try unknown versions.
				ctx, cancel := context.WithTimeout(t.Context(), target(address).Timeout)
				defer cancel()
				probe := target(address)
				if label, err := itDriver(t, fixture.component).Probe(ctx, probe); err != nil || label == "" {
					t.Fatalf("collector probe: %q, %v", label, err)
				}
				raw = probe.ProbedVersion()
				if raw.Raw == "" {
					raw.Raw = "0.96.0"
				}
			} else {
				raw = itVersion(t, target(address), fixture.series, "")
			}
			runObservabilityIT(t, fixture.component, raw, func(name string) *Target {
				if fixture.component == "otel-collector" {
					switch name {
					case "health":
						return target(itEnv(t, prefix+"_HEALTH_ADDR"))
					case "servicez", "pipelinez", "extensionz", "featurez":
						return target(itEnv(t, prefix+"_ZPAGES_ADDR"))
					}
				}
				return target(address)
			})
		})
	}
}

func TestITDockerLocal(t *testing.T) {
	series := itEnv(t, "PICUS_IT_DOCKER_SERIES")
	target := func(string) *Target { return testTarget("docker", skilltool.DockerSocket) }
	raw := itVersion(t, target(""), series, "")
	runObservabilityIT(t, "docker", raw, target)
}

func TestITKeepalivedLocal(t *testing.T) {
	series := itEnv(t, "PICUS_IT_KEEPALIVED_SERIES")
	target := func(string) *Target { return testTarget("keepalived", "") }
	raw := itVersion(t, target(""), series, "")
	runObservabilityIT(t, "keepalived", raw, target)
}

func runObservabilityIT(t *testing.T, component string, raw Detected, target func(string) *Target) {
	t.Helper()
	cases := observabilityITCases[component]
	ops := skillops.Ops(component)
	if len(ops) != len(cases) {
		t.Fatalf("%s has %d operations and %d fixture cases", component, len(ops), len(cases))
	}
	for _, op := range ops {
		t.Run(op.Name, func(t *testing.T) {
			tc, ok := cases[op.Name]
			if !ok {
				t.Fatalf("no fixture for %s", op.ID)
			}
			order := selectVariants(component, raw, op.Variants)
			if len(order) == 0 {
				itRecord(t, component, raw.Raw, op.Name, "", "版本不适用", "")
				t.Skip("operation has no variant for this version")
			}
			want := variantName(op.Variants[order[0]])
			if op.Name == "ring" {
				for _, ring := range observabilityITRings[component] {
					t.Run(ring.role, func(t *testing.T) {
						ringCase := observabilityITCase{want: tc.want, input: map[string]any{"ring": ring.role}, optional: ring.optional}
						if ring.want != "" {
							ringCase.want = ring.want
						}
						checkObservabilityIT(t, op, raw, target(op.Name), ringCase, want, op.Name+"/"+ring.role)
					})
				}
				return
			}
			checkObservabilityIT(t, op, raw, target(op.Name), tc, want, op.Name)
		})
	}
}

func checkObservabilityIT(t *testing.T, op skillops.Op, raw Detected, client *Target, tc observabilityITCase, want, name string) {
	t.Helper()
	out, variant, attempts, err := itOperation(t, client, op, raw, tc.input)
	if tc.optional && err != nil && strings.Contains(err.Error(), "HTTP 404") {
		itRecord(t, op.Component, raw.Raw, name, want, "夹具未提供路由", client.Redact(err.Error()))
		t.Skip("fixture does not expose route")
	}
	if err != nil || variant != want || attempts != 1 {
		detail := client.Redact(fmt.Sprintf("variant=%q want=%q attempts=%d error=%v", variant, want, attempts, err))
		itRecord(t, op.Component, raw.Raw, name, variant, "失败", detail)
		t.Fatal(detail)
	}
	if !strings.Contains(strings.ToLower(out), strings.ToLower(tc.want)) {
		itRecord(t, op.Component, raw.Raw, name, variant, "失败", "缺少字段 "+tc.want)
		t.Fatalf("missing %q in %q", tc.want, out)
	}
	for _, secret := range []string{"picus-it-env-secret", "picus-it-log-secret", "ItSecret"} {
		if strings.Contains(out, secret) {
			itRecord(t, op.Component, raw.Raw, name, variant, "失败", "未遮蔽夹具凭据")
			t.Fatal("result exposed a fixture credential")
		}
	}
	itRecord(t, op.Component, raw.Raw, name, variant, "通过", "")
}
