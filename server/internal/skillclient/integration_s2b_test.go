//go:build linux

package skillclient

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"picus/internal/skillops"
	"picus/internal/skilltool"
)

type s2bITCase struct {
	field    string
	data     string
	input    map[string]any
	optional bool // 允许夹具缺少瞬时或未制造的故障行，仍检查表头和请求成功。
	newOnly  bool
}

var s2bITCases = map[string]map[string]s2bITCase{
	"clickhouse": {
		"version":            {field: "uptime_seconds"},
		"ping":               {field: "Ok."},
		"replicas_status":    {field: "Absolute delay", data: "it_db.r1"},
		"processes":          {field: "peak_memory_usage"},
		"metrics":            {field: "metric\tvalue", data: "Query"},
		"events":             {field: "event\tvalue", data: "FailedQuery"},
		"async_metrics":      {field: "metric\tvalue", data: "Uptime"},
		"parts_summary":      {field: "active_parts", data: "it_db"},
		"merges":             {field: "progress", data: "it_db", optional: true},
		"mutations":          {field: "parts_to_do", data: "it_db\tm1"},
		"replicas":           {field: "absolute_delay", data: "it_db\tr1"},
		"replication_queue":  {field: "num_tries", data: "it_db", optional: true},
		"replicated_fetches": {field: "progress", data: "it_db", optional: true},
		"distribution_queue": {field: "data_files", data: "it_db\tdbad"},
		"disks":              {field: "free_space", data: "default"},
		"errors":             {field: "last_error_message", data: "UNKNOWN_TABLE"},
		"slow_queries":       {field: "query_duration_ms", data: "it_admin"},
		"failed_queries":     {field: "exception_code", data: "\t60\t"},
		"part_failures":      {field: "duration_ms", data: "it_db", optional: true},
		"detached_parts":     {field: "reason", data: "it_db\tdt"},
		"clusters":           {field: "errors_count", data: "it_bad"},
		"settings_changed":   {field: "name\tvalue", data: "max_result_rows"},
		"server_settings":    {field: "name\tvalue\tchanged", newOnly: true},
		"tables_top":         {field: "total_bytes", data: "it_db"},
		"dictionaries":       {field: "last_successful_update_time", data: "it_db\tdic"},
		"ddl_queue":          {field: "query_create_time", data: "it_cluster", optional: true},
		"warnings":           {field: "message"},
		"keeper_connection":  {field: "session_uptime_elapsed_seconds", data: "9181", newOnly: true},
		"keeper_nodes":       {field: "numChildren", data: "01"},
	},
	"nginx": {
		"stub_status": {field: "server accepts handled requests", data: "Writing:"},
	},
	"haproxy": {
		"stats":        {field: "check_status", data: "app,dead1,DOWN"},
		"stats_scope":  {field: "pxname,svname,status", data: "app,up1,UP", input: map[string]any{"scope": "app"}},
		"process_info": {field: "maxconn", data: "uptime"},
	},
}

var s2bSearchMessagingCases = map[string]map[string]s2bITCase{
	"elasticsearch": {
		"info":                {field: "version", data: "cluster_name"},
		"cluster_health":      {field: "unassigned_shards", data: "yellow"},
		"unhealthy_indices":   {field: "health", data: "it-orders"},
		"cat_indices":         {field: "store.size", data: "it-orders"},
		"cat_shards":          {field: "unassigned.reason", data: "UNASSIGNED"},
		"alloc_explain":       {field: "can_allocate", data: "unassigned_info"},
		"cat_nodes":           {field: "heap.percent", data: "version"},
		"cat_allocation":      {field: "disk.percent", data: "shards"},
		"cat_thread_pool":     {field: "rejected", data: "write"},
		"pending_tasks":       {field: "tasks", optional: true},
		"cat_recovery":        {field: "stage", optional: true},
		"cat_segments":        {field: "segment", data: "it-logs-000001", input: map[string]any{"index": "it-logs-000001"}},
		"cat_plugins":         {field: "component", optional: true},
		"cat_templates":       {field: "index_patterns", data: "it-legacy"},
		"cat_aliases":         {field: "alias", data: "it-log-write"},
		"cat_master":          {field: "node", data: "ip"},
		"cluster_blocks":      {field: "cluster_name", data: "master_node"},
		"cluster_stats":       {field: "indices", data: "versions"},
		"cluster_settings":    {field: "persistent", data: "cluster.routing.allocation.disk.watermark.low"},
		"nodes_stats":         {field: "jvm", data: "open_file_descriptors"},
		"nodes_stats_indices": {field: "indices", data: "query_total"},
		"hot_threads":         {field: "Hot threads"},
		"nodes_info":          {field: "mlockall", data: "roles"},
		"ilm_explain":         {field: "phase", data: "it-policy", optional: true, input: map[string]any{"index": "it-ilm-000001"}},
		"ilm_status":          {field: "operation_mode", data: "RUNNING"},
		"slm_status":          {field: "operation_mode", data: "RUNNING"},
		"slm_policy":          {field: "policy", optional: true},
		"ism_explain":         {field: "total_managed_indices"},
		"health_report":       {field: "indicators", data: "shards_availability"},
		"snapshot_repos":      {field: "it-repo", data: "fs"},
		"snapshots":           {field: "status", data: "it-snap-1", input: map[string]any{"repo": "it-repo"}},
		"snapshot_running":    {field: "snapshots", optional: true},
		"tasks":               {field: "action", data: "running_time_in_nanos"},
		"search_backpressure": {field: "search_backpressure", data: "monitor_only"},
	},
	"rabbitmq": {
		"overview":                      {field: "rabbitmq_version", data: "cluster_name"},
		"nodes":                         {field: "mem_used", data: "running"},
		"node_memory":                   {field: "memory", data: "total"},
		"health_alarms":                 {field: "status", data: "ok"},
		"health_local_alarms":           {field: "status", data: "ok"},
		"health_port_listener":          {field: "status", data: "ok"},
		"health_protocol_listener":      {field: "status", data: "ok"},
		"health_virtual_hosts":          {field: "status", data: "ok"},
		"health_certificate_expiration": {field: "status", data: "ok"},
		"health_mirror_sync":            {field: "status", data: "single node cluster"},
		"health_quorum_critical":        {field: "status", data: "single node cluster"},
		"queues":                        {field: "items", data: "q.backlog"},
		"queues_vhost":                  {field: "items", data: "q.backlog", input: map[string]any{"vhost": skilltool.RabbitMQDefaultVhost}},
		"queue_detail":                  {field: "messages_ready", data: "q.backlog", input: map[string]any{"queue": "q.backlog"}},
		"queue_bindings":                {field: "routing_key", data: "it.#", input: map[string]any{"vhost": skilltool.RabbitMQDefaultVhost, "queue": "q.consumed"}},
		"connections":                   {field: "items", data: "it-admin", optional: true},
		"channels":                      {field: "items", data: "prefetch_count", optional: true},
		"consumers":                     {field: "queue", data: "q.shovel-src", optional: true},
		"exchanges":                     {field: "items", data: "ex.it"},
		"vhosts":                        {field: "cluster_state", data: "it-vhost"},
		"policies":                      {field: "definition", data: "it-limit"},
		"shovels":                       {field: "state", data: "it-shovel", optional: true},
		"federation_links":              {field: "status", data: "it-up", optional: true},
		"cluster_name":                  {field: "name", data: "rabbit@"},
		"feature_flags":                 {field: "state", data: "stability"},
	},
}

func testS2BSearchMessaging(t *testing.T) {
	for _, fixture := range []struct {
		component, env, series, flavor string
	}{
		{"elasticsearch", "ES717", "7.17", "elasticsearch"},
		{"elasticsearch", "ES819", "8.19", "elasticsearch"},
		{"elasticsearch", "OPENSEARCH13", "1.3", "opensearch"},
		{"elasticsearch", "OPENSEARCH219", "2.19", "opensearch"},
		{"rabbitmq", "RABBITMQ38", "3.8", ""},
		{"rabbitmq", "RABBITMQ312", "3.12", ""},
		{"rabbitmq", "RABBITMQ41", "4.1", ""},
	} {
		t.Run(fixture.env, func(t *testing.T) {
			address := itEnv(t, "PICUS_IT_"+fixture.env+"_ADDR")
			target := func() *Target {
				client := testTarget(fixture.component, address)
				switch fixture.component {
				case "rabbitmq":
					client.Username = itEnv(t, "PICUS_IT_RABBITMQ_USER")
					client.Password = itEnv(t, "PICUS_IT_RABBITMQ_PASSWORD")
				case "elasticsearch":
					client.Username = os.Getenv("PICUS_IT_" + fixture.env + "_USER")
					client.Password = os.Getenv("PICUS_IT_" + fixture.env + "_PASSWORD")
				}
				return client
			}
			detected := itVersion(t, target(), fixture.series, fixture.flavor)
			itProbe(t, target(), "")
			ops := skillops.Ops(fixture.component)
			cases := s2bSearchMessagingCases[fixture.component]
			if len(ops) != len(cases) {
				t.Fatalf("%s has %d operations and %d fixture cases", fixture.component, len(ops), len(cases))
			}
			for _, op := range ops {
				t.Run(op.Name, func(t *testing.T) {
					tc, ok := cases[op.Name]
					if !ok {
						t.Fatalf("no fixture case for %s", op.ID)
					}
					client := target()
					switch op.ID {
					case "rabbitmq.node_memory":
						ctx, cancel := context.WithTimeout(t.Context(), client.Timeout)
						defer cancel()
						reply, err := getHTTP(ctx, client, &skilltool.HTTPRequest{Path: "/api/nodes"}, 128<<10)
						var nodes []struct{ Name string }
						if err != nil || !decodeHTTPJSON(reply.body, &nodes) || len(nodes) == 0 || nodes[0].Name == "" {
							t.Fatalf("cannot find fixture node: %v", err)
						}
						tc.input = map[string]any{"node": nodes[0].Name}
					case "elasticsearch.ilm_explain":
						tc.optional = fixture.series == "7.17"
					}
					output, variant, attempts, err := itOperation(t, client, op, detected, tc.input)
					wantVariant := ">=" + fixture.series + " <" + seriesCeiling(fixture.series)
					if fixture.flavor != "" {
						wantVariant += " flavor=" + fixture.flavor
					}
					if !s2bSearchMessagingApplies(op.ID, fixture.series, fixture.flavor) {
						requireKind(t, err, KindNoVariant)
						if attempts != 0 || variant != "" {
							t.Fatalf("unexpected variant %q, attempts=%d", variant, attempts)
						}
						itRecord(t, op.Component, detected.Raw, op.Name, "", "版本不适用", "")
						return
					}
					if err != nil || variant != wantVariant || attempts != 1 {
						detail := client.Redact(fmt.Sprintf("variant=%q want=%q attempts=%d error=%v output=%q", variant, wantVariant, attempts, err, output))
						itRecord(t, op.Component, detected.Raw, op.Name, variant, "失败", detail)
						t.Fatal(detail)
					}
					for _, secret := range []string{client.Password, "it-business-name", "it-card-0000", "it-secret-payload", "it-fedsecret", "client_properties", "input_arguments"} {
						if secret != "" && strings.Contains(output, secret) {
							t.Fatal("result exposed sensitive fixture data")
						}
					}
					if !strings.Contains(output, tc.field) || tc.data != "" && !strings.Contains(output, tc.data) {
						if !tc.optional {
							t.Fatalf("missing %q or %q in %q", tc.field, tc.data, output)
						}
						itRecord(t, op.Component, detected.Raw, op.Name, variant, "查询通过，未产生夹具数据", "")
						return
					}
					itRecord(t, op.Component, detected.Raw, op.Name, variant, "通过", "")
				})
			}
			t.Run("diagnostic", func(t *testing.T) {
				client := target()
				if fixture.component == "rabbitmq" {
					runS2BDiagnostic(t, client, s2bHTTP("/api/health/checks/port-listener/1234", nil), `"http_status":503`)
					runS2BDiagnostic(t, client, s2bHTTP("/api/whoami", nil), "monitoring")
					return
				}
				runS2BDiagnostic(t, client, s2bHTTP("/", nil), detected.Raw)
			})
		})
	}
}

func s2bSearchMessagingApplies(id, series, flavor string) bool {
	switch id {
	case "elasticsearch.ilm_explain", "elasticsearch.ilm_status", "elasticsearch.slm_status", "elasticsearch.slm_policy":
		return flavor == "elasticsearch"
	case "elasticsearch.ism_explain":
		return flavor == "opensearch"
	case "elasticsearch.health_report":
		return series == "8.19"
	case "elasticsearch.search_backpressure":
		return series == "2.19"
	case "rabbitmq.health_mirror_sync":
		return series != "4.1"
	case "rabbitmq.federation_links", "rabbitmq.feature_flags":
		return series == "4.1"
	default:
		return true
	}
}

func TestITS2B(t *testing.T) {
	testS2BMySQLTopology(t)
	testS2BGalera(t)
	testS2BSearchMessaging(t)
	testS2BDiscoveryScheduler(t)
	for _, fixture := range []struct {
		component, env, series, variant string
	}{
		{"clickhouse", "CLICKHOUSE228", "22.8", ">=22.8 <25.8"},
		{"clickhouse", "CLICKHOUSE258", "25.8", ">=25.8"},
		{"nginx", "NGINX120", "1.20", ">=1.20 <1.28"},
		{"nginx", "NGINX128", "1.28", ">=1.28 <2"},
		{"haproxy", "HAPROXY22", "2.2", ">=2.2 <2.3"},
		{"haproxy", "HAPROXY30", "3.0", ">=3.0 <3.1"},
		{"haproxy", "HAPROXY31", "3.1", ">=3.1 <3.2"},
	} {
		t.Run(fixture.env, func(t *testing.T) {
			address := itEnv(t, "PICUS_IT_"+fixture.env+"_ADDR")
			target := func() *Target {
				target := testTarget(fixture.component, address)
				if fixture.component == "clickhouse" {
					target.Username = itEnv(t, "PICUS_IT_CLICKHOUSE_USER")
					target.Password = itEnv(t, "PICUS_IT_CLICKHOUSE_PASSWORD")
				}
				return target
			}
			raw := itVersion(t, target(), fixture.series, "")
			cases := s2bITCases[fixture.component]
			ops := skillops.Ops(fixture.component)
			if len(ops) != len(cases) {
				t.Fatalf("%s has %d operations and %d fixture cases", fixture.component, len(ops), len(cases))
			}
			for _, op := range ops {
				t.Run(op.Name, func(t *testing.T) {
					tc, ok := cases[op.Name]
					if !ok {
						t.Fatalf("no fixture case for %s", op.ID)
					}
					wantVariant := fixture.variant
					if fixture.component == "clickhouse" {
						switch op.Name {
						case "replicas", "replication_queue", "replicated_fetches":
							wantVariant += " replicated=yes"
						}
					}
					client := target()
					out, variant, attempts, err := itOperation(t, client, op, raw, tc.input)
					if tc.newOnly && fixture.series == "22.8" {
						requireKind(t, err, KindNoVariant)
						if attempts != 0 || variant != "" {
							t.Fatalf("old version selected %q, attempts=%d", variant, attempts)
						}
						itRecord(t, op.Component, raw.Raw, op.Name, "", "版本不适用", "")
						return
					}
					if err != nil || variant != wantVariant || attempts != 1 || !strings.Contains(out, tc.field) {
						detail := client.Redact(fmt.Sprintf("variant=%q want=%q attempts=%d error=%v output=%q", variant, wantVariant, attempts, err, out))
						itRecord(t, op.Component, raw.Raw, op.Name, variant, "失败", detail)
						t.Fatal(detail)
					}
					for _, secret := range []string{client.Password, "it-business-data", "it-dict-secret"} {
						if secret != "" && strings.Contains(out, secret) {
							itRecord(t, op.Component, raw.Raw, op.Name, variant, "失败", "结果含夹具敏感数据")
							t.Fatal("result exposed sensitive fixture data")
						}
					}
					if tc.data != "" && !strings.Contains(out, tc.data) {
						if tc.optional {
							itRecord(t, op.Component, raw.Raw, op.Name, variant, "查询通过，未产生故障行", "")
							return
						}
						t.Fatalf("missing %q in %q", tc.data, out)
					}
					if op.ID == "haproxy.stats_scope" && strings.Contains(out, "failing,") {
						t.Fatalf("scope did not filter proxy rows: %q", out)
					}
					itRecord(t, op.Component, raw.Raw, op.Name, variant, "通过", "")
				})
			}
			if fixture.component == "clickhouse" {
				t.Run("readonly_profile", func(t *testing.T) {
					client := target()
					client.Username = itEnv(t, "PICUS_IT_CLICKHOUSE_RO_USER")
					client.Password = itEnv(t, "PICUS_IT_CLICKHOUSE_RO_PASSWORD")
					detected := itVersion(t, client, fixture.series, "")
					if detected.Traits["session_readonly"] != "1" {
						t.Fatalf("unexpected readonly trait: %v", detected.Traits)
					}
					runS2BDiagnostic(t, client, Call{Traits: detected.Traits, Request: skilltool.Request{
						SQL: &skilltool.SQLRequest{Statement: "SELECT name, free_space FROM system.disks LIMIT 1"},
					}}, "free_space")
				})
			}
		})
	}

	t.Run("NGINX_HIDDEN", func(t *testing.T) {
		client := testTarget("nginx", itEnv(t, "PICUS_IT_NGINX_HIDDEN_ADDR"))
		client.StatusPath = "/fixture_status"
		checkS2BHiddenVersion(t, client)
		runS2BDiagnostic(t, client, s2bHTTP(skilltool.NginxStatusRoute, nil), "Active connections:")
	})
	t.Run("HAPROXY_HIDDEN", func(t *testing.T) {
		client := testTarget("haproxy", itEnv(t, "PICUS_IT_HAPROXY_HIDDEN_ADDR"))
		checkS2BHiddenVersion(t, client)
		runS2BDiagnostic(t, client, s2bHTTP(skilltool.HAProxyProcessRoute, nil), "maxconn")
		runS2BDiagnostic(t, client, s2bHTTP(skilltool.HAProxyCSVRoute, nil), "app,dead1,DOWN")
	})
	t.Run("HAPROXY_AUTH", func(t *testing.T) {
		client := testTarget("haproxy", itEnv(t, "PICUS_IT_HAPROXY_RO_ADDR"))
		itProbe(t, client, KindAuth)
		client.Username = itEnv(t, "PICUS_IT_HAPROXY_USER")
		client.Password = itEnv(t, "PICUS_IT_HAPROXY_PASSWORD")
		itVersion(t, client, "3.1", "")
		runS2BDiagnostic(t, client, s2bHTTP(skilltool.HAProxyCSVRoute, nil), "app,up1,UP")
	})
	t.Run("HAPROXY_ALT", func(t *testing.T) {
		client := testTarget("haproxy", itEnv(t, "PICUS_IT_HAPROXY_ALT_ADDR"))
		client.StatsURI = "/haproxy?stats"
		itVersion(t, client, "3.1", "")
		runS2BDiagnostic(t, client, s2bHTTP(skilltool.HAProxyCSVRoute, map[string]string{"scope": "app"}), "app,up1,UP")
	})
}

var s2bDiscoveryCases = map[string]map[string]s2bITCase{
	"nacos": {
		"readiness":         {field: "ok"},
		"liveness":          {field: "ok"},
		"server_state":      {field: "version"},
		"cluster_nodes":     {field: "state", data: "UP"},
		"cluster_self":      {field: "state", data: "UP"},
		"node_health":       {field: "UP"},
		"naming_metrics":    {field: "serviceCount"},
		"services":          {field: "healthyInstanceCount", data: "inventory"},
		"service_names":     {field: "doms", data: "inventory"},
		"instances":         {field: "healthy", data: "10.0.2.1", input: map[string]any{"service": "inventory"}},
		"catalog_instances": {field: "healthy", data: "10.0.2.1", input: map[string]any{"service": "inventory"}},
		"service_detail":    {field: "protectThreshold", input: map[string]any{"service": "inventory"}},
		"switches":          {field: "healthCheckEnabled"},
		"connections":       {field: "conCount"},
		"clients":           {field: "data", data: "10.0.2.1", optional: true},
		"subscribers":       {field: "subscribers", data: "10.0.2.1", optional: true, input: map[string]any{"service": "inventory"}},
		"namespaces":        {field: "namespaceShowName"},
		"actuator_health":   {field: "status", data: "UP"},
	},
	"eureka": {
		"health":    {field: "status"},
		"apps":      {field: "apps__hashcode", data: "OUT_OF_SERVICE"},
		"app":       {field: "instance", data: "orders-2", input: map[string]any{"app": "ORDERS"}},
		"instance":  {field: "lastRenewalTimestamp", data: "orders-1", input: map[string]any{"app": "ORDERS", "instance": "orders-1"}},
		"delta":     {field: "applications", data: "ADDED", optional: true},
		"vip":       {field: "applications", data: "orders-1", input: map[string]any{"vip": "orders"}},
		"status":    {field: "registered-replicas", data: "server-uptime"},
		"dashboard": {field: "lease_expiration_enabled", data: "renews_threshold"},
		"metrics":   {field: "measurements", data: "jvm.memory.used"},
	},
	"dolphinscheduler": {
		"health":                {field: "status"},
		"monitor_masters":       {field: "data", data: "cpuUsage", optional: true},
		"monitor_workers":       {field: "data", data: "serverStatus", optional: true},
		"monitor_alert_servers": {field: "data", data: "host", optional: true},
		"monitor_databases":     {field: "state", data: "maxConnections"},
		"worker_groups":         {field: "totalList", data: "default", optional: true},
		"queue_count":           {field: "taskQueue", data: "taskKill"},
		"command_state_count":   {field: "normalCount", data: "errorCount"},
		"task_state_count":      {field: "data"},
		"workflow_state_count":  {field: "data"},
		"metric":                {field: "measurements", data: "hikaricp.connections.pending"},
		"prometheus_subset":     {field: "hikaricp_connections_pending"},
	},
}

func testS2BDiscoveryScheduler(t *testing.T) {
	for _, fixture := range []struct {
		component, env, series string
	}{
		{"nacos", "NACOS14", "1.4"},
		{"nacos", "NACOS24", "2.4"},
		{"nacos", "NACOS30", "3.0"},
		{"eureka", "EUREKA110", "1.10"},
		{"eureka", "EUREKA20", "2.0"},
		{"dolphinscheduler", "DS31", "3.1"},
		{"dolphinscheduler", "DS32", "3.2"},
		{"dolphinscheduler", "DS33", "3.3"},
	} {
		t.Run(fixture.env, func(t *testing.T) {
			env := "PICUS_IT_" + fixture.env
			client := testTarget(fixture.component, itEnv(t, env+"_ADDR"))
			client.Username, client.Password = os.Getenv(env+"_USER"), os.Getenv(env+"_PASSWORD")
			detected := itVersion(t, client, fixture.series, "")
			itProbe(t, client, "")
			cases, ops := s2bDiscoveryCases[fixture.component], skillops.Ops(fixture.component)
			if len(cases) != len(ops) {
				t.Fatalf("%s has %d operations and %d fixture cases", fixture.component, len(ops), len(cases))
			}
			for _, op := range ops {
				t.Run(op.Name, func(t *testing.T) {
					tc, ok := cases[op.Name]
					if !ok {
						t.Fatalf("no fixture case for %s", op.ID)
					}
					out, variant, attempts, err := itOperation(t, client, op, detected, tc.input)
					if !s2bDiscoveryApplies(op.ID, fixture.series) {
						requireKind(t, err, KindNoVariant)
						if variant != "" || attempts != 0 {
							t.Fatalf("unexpected variant %q, attempts=%d", variant, attempts)
						}
						itRecord(t, op.Component, detected.Raw, op.Name, "", "版本不适用", "")
						return
					}
					want := ">=" + fixture.series + " <" + seriesCeiling(fixture.series)
					if err != nil || variant != want || attempts != 1 {
						detail := client.Redact(fmt.Sprintf("variant=%q want=%q attempts=%d error=%v output=%q", variant, want, attempts, err, out))
						itRecord(t, op.Component, detected.Raw, op.Name, variant, "失败", detail)
						t.Fatal(detail)
					}
					for _, secret := range []string{client.Password, "it-meta-secret", "it-probe-secret"} {
						if secret != "" && strings.Contains(out, secret) {
							t.Fatal("result exposed sensitive fixture data")
						}
					}
					if (op.ID == "nacos.readiness" || op.ID == "nacos.liveness") && fixture.series != "3.0" {
						tc.field = "OK"
					}
					if op.ID == "nacos.services" && fixture.series == "3.0" {
						tc.field = "pageItems"
					}
					if op.ID == "nacos.subscribers" && fixture.series == "3.0" {
						tc.field = "data"
					}
					if !strings.Contains(out, tc.field) {
						t.Fatalf("missing %q in %q", tc.field, out)
					}
					if tc.data != "" && !strings.Contains(out, tc.data) {
						if !tc.optional {
							t.Fatalf("missing %q in %q", tc.data, out)
						}
						itRecord(t, op.Component, detected.Raw, op.Name, variant, "查询通过，未产生夹具数据", "")
						return
					}
					itRecord(t, op.Component, detected.Raw, op.Name, variant, "通过", "")
				})
			}
			t.Run("diagnostic", func(t *testing.T) {
				switch fixture.component {
				case "nacos":
					path := skilltool.NacosLegacyState
					if fixture.series == "3.0" {
						path = skilltool.NacosAdminState
					}
					runS2BDiagnostic(t, client, s2bHTTP(path, nil), detected.Raw)
				case "eureka":
					runS2BDiagnostic(t, client, s2bHTTP("/eureka/svips/payments", nil), "pay-1")
				case "dolphinscheduler":
					runS2BDiagnostic(t, client, s2bHTTP(skilltool.DolphinSchedulerContext+"/worker-groups/all", nil), "default")
				}
			})
		})
	}
}

func s2bDiscoveryApplies(id, series string) bool {
	switch id {
	case "nacos.cluster_self", "nacos.connections", "nacos.clients":
		return series != "1.4"
	case "nacos.node_health":
		return series == "2.4"
	case "nacos.service_names", "nacos.catalog_instances", "nacos.actuator_health":
		return series != "3.0"
	case "dolphinscheduler.monitor_alert_servers":
		return series != "3.1"
	default:
		return true
	}
}

func s2bHTTP(path string, query map[string]string) Call {
	return Call{Request: skilltool.Request{HTTP: &skilltool.HTTPRequest{Path: path, Query: query}}}
}

func runS2BDiagnostic(t *testing.T, target *Target, call Call, want string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), target.Timeout)
	defer cancel()
	var out strings.Builder
	if err := itDriver(t, target.Component).Run(ctx, target, call, &out); err != nil || !strings.Contains(out.String(), want) {
		t.Fatalf("%s diagnostic: error=%v output=%q, want %q", target.Component, err, out.String(), want)
	}
}

func checkS2BHiddenVersion(t *testing.T, target *Target) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), target.Timeout)
	defer cancel()
	detected, err := itDriver(t, target.Component).Version(ctx, target)
	if err != nil || detected.Raw != "" {
		t.Fatalf("%s hidden version=%q, err=%v", target.Component, detected.Raw, err)
	}
}

var s2bRouterCases = map[string]s2bITCase{
	"status":              {field: "timeStarted"},
	"routes":              {field: "bootstrap_rw"},
	"route_status":        {field: "activeConnections", input: map[string]any{"route": "bootstrap_rw"}},
	"route_config":        {field: "bindPort", input: map[string]any{"route": "bootstrap_rw"}},
	"route_health":        {field: "\"isAlive\":true", input: map[string]any{"route": "bootstrap_rw"}},
	"route_destinations":  {field: "port", input: map[string]any{"route": "bootstrap_rw"}},
	"route_connections":   {field: "bytesFromServer", input: map[string]any{"route": "bootstrap_rw"}},
	"route_blocked_hosts": {field: "items", input: map[string]any{"route": "it_static"}},
	"routing_status":      {field: "maxTotalConnections"},
	"metadata_list":       {field: "bootstrap"},
	"metadata_status":     {field: "refreshSucceeded", input: map[string]any{"meta": "bootstrap"}},
	"metadata_config":     {field: "nodes", input: map[string]any{"meta": "bootstrap"}},
	"pool_list":           {field: "main"},
	"pool_status":         {field: "idleServerConnections", input: map[string]any{"pool": "main"}},
	"pool_config":         {field: "maxIdleServerConnections", input: map[string]any{"pool": "main"}},
	"guidelines":          {field: "destinations"},
}

func s2bOrchestratorCases() map[string]s2bITCase {
	cluster := map[string]any{"cluster": "s2b-orc-m:3306"}
	instance := map[string]any{"host": "s2b-orc-m"}
	return map[string]s2bITCase{
		"clusters":                       {field: "s2b-orc-m:3306"},
		"clusters_info":                  {field: "CountInstances"},
		"cluster_info":                   {field: "CountInstances", input: cluster},
		"topology":                       {field: "s2b-orc-m", input: cluster},
		"cluster_instances":              {field: "IsLastCheckValid", input: cluster},
		"cluster_master":                 {field: "ReadOnly", input: cluster},
		"instance":                       {field: "Slave_IO_Running", input: instance},
		"instance_replicas":              {field: "MasterKey", input: instance},
		"problems":                       {field: "Problems", optional: true},
		"replication_analysis":           {field: "Details"},
		"replication_analysis_cluster":   {field: "Details", input: cluster},
		"replication_analysis_instance":  {field: "Details", input: instance},
		"replication_analysis_changelog": {field: "Changelog", optional: true},
		"audit_recovery":                 {field: "IsSuccessful", optional: true},
		"audit_recovery_cluster":         {field: "IsSuccessful", optional: true, input: cluster},
		"audit_recovery_id":              {field: "IsSuccessful", optional: true, input: map[string]any{"id": json.Number("1")}},
		"audit_recovery_steps":           {field: "Message", optional: true, input: map[string]any{"uid": "1700000000:" + strings.Repeat("0", 64)}},
		"audit_failure_detection":        {field: "AnalysisEntry", optional: true},
		"blocked_recoveries":             {field: "Recovery", optional: true},
		"active_recovery":                {field: "IsActive", optional: true, input: cluster},
		"recent_recovery":                {field: "IsSuccessful", optional: true, input: cluster},
		"global_recovery_state":          {field: "enabled"},
		"recovery_filters":               {field: "RecoverMasterClusterFilters"},
		"downtimed":                      {field: "Downtime", optional: true},
		"maintenance":                    {field: "Maintenance", optional: true},
		"in_maintenance":                 {field: "false", input: instance},
		"node_health":                    {field: "Healthy"},
		"leader_check":                   {field: "OK"},
		"raft_state":                     {field: "Leader"},
		"raft_leader":                    {field: "10008"},
		"raft_peers":                     {field: "10008"},
		"raft_health":                    {field: "healthy"},
		"raft_status":                    {field: "IsPartOfQuorum"},
		"discovery_metrics":              {field: "{"},
		"discovery_queue_metrics":        {field: "{"},
		"backend_query_metrics":          {field: "{"},
		"write_buffer_metrics":           {field: "{"},
		"search":                         {field: "ClusterName", input: map[string]any{"text": "s2b-orc-m"}},
	}
}

func testS2BMySQLTopology(t *testing.T) {
	for _, tc := range []struct{ env, series, variant string }{
		{"MYSQLROUTER80", "8.0", ">=8.0 <8.4"},
		{"MYSQLROUTER84", "8.4", ">=8.4 <9.0"},
		{"MYSQLROUTER95", "9.5", ">=9.0 <10"},
	} {
		t.Run(tc.env, func(t *testing.T) {
			target := s2bFixtureTarget(t, "mysqlrouter", tc.env)
			raw := itVersion(t, target, tc.series, "")
			if raw.Traits["rest_connection_pool"] != "yes" {
				t.Fatalf("Router connection pool trait: %v", raw.Traits)
			}
			itProbe(t, target, "")
			checkS2BTopologyOperations(t, target, raw, s2bRouterCases, func(op string) string {
				switch op {
				case "pool_list", "pool_status", "pool_config":
					return tc.variant + " rest_connection_pool=yes"
				case "guidelines":
					if tc.series != "9.5" {
						return ""
					}
				}
				return tc.variant
			})
			runS2BDiagnostic(t, target, s2bHTTP(skilltool.MySQLRouterStatus, nil), raw.Raw)
		})
	}
	t.Run("MYSQLROUTER95_DOWN", func(t *testing.T) {
		target := s2bFixtureTarget(t, "mysqlrouter", "MYSQLROUTER95_DOWN")
		raw := itVersion(t, target, "9.5", "")
		op := catalogOp(t, "mysqlrouter", "route_health")
		out, variant, attempts, err := itOperation(t, target, op, raw, map[string]any{"route": "bootstrap_rw"})
		if err != nil || variant != ">=9.0 <10" || attempts != 1 ||
			!strings.Contains(out, `"http_status":500`) || !strings.Contains(out, `"isAlive":false`) {
			t.Fatalf("Router without backends: output=%q variant=%q attempts=%d error=%v", out, variant, attempts, err)
		}
		itRecord(t, op.Component, raw.Raw, op.Name+"/no_backends", variant, "通过", "")
	})
	for _, tc := range []struct{ env, imageVersion, variant string }{
		{"ORCHESTRATOR31", "3.1.4", ">=3.1 <3.2"},
		{"ORCHESTRATOR32", "3.2.4", ">=3.2 <4"},
	} {
		t.Run(tc.env, func(t *testing.T) {
			target := s2bFixtureTarget(t, "orchestrator", tc.env)
			ctx, cancel := context.WithTimeout(t.Context(), target.Timeout)
			defer cancel()
			raw, err := itDriver(t, target.Component).Version(ctx, target)
			if err != nil || raw.Traits["raft"] != "yes" {
				t.Fatalf("version=%q traits=%v error=%v", raw.Raw, raw.Traits, err)
			}
			if raw.Raw == "" && tc.imageVersion == "3.1.4" {
				// 旧镜像可能不给 AppVersion。先验证未知版本可查询，再按镜像版本验变体。
				runS2BDiagnostic(t, target, s2bHTTP(skilltool.OrchestratorHealth, nil), "Healthy")
				raw.Raw = tc.imageVersion
			} else if raw.Raw != tc.imageVersion {
				t.Fatalf("version=%q want=%q", raw.Raw, tc.imageVersion)
			}
			checkS2BTopologyOperations(t, target, raw, s2bOrchestratorCases(), func(op string) string {
				if tc.imageVersion == "3.1.4" && (op == "raft_status" || op == "audit_recovery_steps") {
					return ""
				}
				if strings.HasPrefix(op, "raft_") {
					return tc.variant + " raft=yes"
				}
				return tc.variant
			})
			runS2BDiagnostic(t, target, s2bHTTP("/api/search", map[string]string{"s": "s2b-orc-m"}), "s2b-orc-m")
		})
	}
}

func testS2BGalera(t *testing.T) {
	for _, tc := range []struct{ env, series, flavor, variant, statusVariant string }{
		{"GALERA106", "10.6", "mariadb", ">=10.6 <10.7", ">=10.5"},
		{"GALERA114", "11.4", "mariadb", ">=11.4 <11.5", ">=10.5"},
		{"PXC80", "8.0", "percona", ">=8.0 <8.1", ">=5.7"},
	} {
		t.Run(tc.env, func(t *testing.T) {
			target := s2bFixtureTarget(t, "mysql", tc.env)
			target.TLS = "disable" // 夹具只在隔离的 Docker 网络中提供 SQL 端口。
			raw := itVersion(t, target, tc.series, tc.flavor)
			if raw.Traits["cluster"] != "galera" {
				t.Fatalf("Galera trait: %v", raw.Traits)
			}
			pxc := tc.flavor == "percona"
			flavor := tc.flavor
			if pxc {
				flavor = "mysql"
			}
			excluded := s2bGaleraExcludedValues(t, target, pxc)
			for _, name := range []string{
				"galera_status", "galera_cluster", "galera_replication", "galera_settings", "galera_provider_tuning", "pxc_cluster_view",
			} {
				t.Run(name, func(t *testing.T) {
					op := catalogOp(t, "mysql", name)
					out, variant, attempts, err := itOperation(t, target, op, raw, nil)
					if name == "pxc_cluster_view" && !pxc {
						requireKind(t, err, KindNoVariant)
						if out != "" || variant != "" || attempts != 0 {
							t.Fatalf("inapplicable operation produced output or selected variant %q, attempts=%d", variant, attempts)
						}
						itRecord(t, op.Component, raw.Raw, op.Name, "", "版本不适用", "")
						return
					}
					for _, value := range excluded {
						if strings.Contains(out, value) || strings.Contains(out, batchEscape.Replace(value)) {
							t.Fatal("Galera result exposed an excluded fixture value")
						}
					}
					lower := strings.ToLower(out)
					for _, forbidden := range []string{"wsrep_provider_options", "wsrep_sst_auth", "wsrep_provider_socket_ssl_"} {
						if strings.Contains(lower, forbidden) {
							t.Fatalf("Galera result exposed excluded field %q", forbidden)
						}
					}
					versions := tc.variant
					if name == "galera_status" {
						versions = tc.statusVariant
					}
					want := versions + " cluster=galera flavor=" + flavor
					if err != nil || variant != want || attempts != 1 {
						t.Fatalf("output=%q variant=%q want=%q attempts=%d error=%v", out, variant, want, attempts, err)
					}
					for _, field := range itExpectedFields[op.ID] {
						if !strings.Contains(lower, strings.ToLower(field)) {
							t.Fatalf("missing %q in %q", field, out)
						}
					}
					switch name {
					case "galera_status":
						if !strings.Contains(lower, "wsrep_ready\ton\n") || !strings.Contains(lower, "wsrep_cluster_size\t1\n") ||
							!strings.Contains(lower, "wsrep_cluster_status\tprimary\n") || !strings.Contains(lower, "wsrep_local_state_comment\tsynced\n") {
							t.Fatalf("expected a ready, synced single-node primary cluster: %q", out)
						}
					case "galera_cluster":
						_, row, _ := strings.Cut(lower, "\nwsrep_incoming_addresses\t")
						address, _, _ := strings.Cut(row, "\n")
						if address == "" || address == "null" {
							t.Fatalf("missing cluster member address in %q", out)
						}
					}
					itRecord(t, op.Component, raw.Raw, op.Name, variant, "通过", "")
				})
			}
		})
	}
}

func s2bGaleraExcludedValues(t *testing.T, target *Target, pxc bool) []string {
	t.Helper()
	conn, err := connectMySQL(itFixtureContext(t), target)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// 直接读取夹具配置作为对照，避免只检查变量名而漏掉无表头的值。
	options, ok := mysqlTraitValue(conn, "SELECT @@GLOBAL.wsrep_provider_options", 0)
	if !ok || options == "" {
		t.Fatal("could not read fixture wsrep_provider_options")
	}
	excluded := []string{target.Password, "it-sst-user", "it-galera-sst-pass", options}
	pathCount := 0
	for option := range strings.SplitSeq(options, ";") {
		key, value, _ := strings.Cut(option, "=")
		switch strings.TrimSpace(key) {
		case "socket.ssl_ca", "socket.ssl_cert", "socket.ssl_key", "socket.ssl_password_file":
			if path := strings.TrimSpace(value); path != "" {
				excluded = append(excluded, path)
				pathCount++
			}
		}
	}
	if pxc && pathCount == 0 {
		t.Fatal("PXC fixture has no provider TLS paths to check")
	}
	result, err := conn.Execute(`SHOW GLOBAL VARIABLES WHERE Variable_name IN ('wsrep_provider_socket_ssl_ca',
		'wsrep_provider_socket_ssl_cert', 'wsrep_provider_socket_ssl_key', 'wsrep_provider_socket_ssl_password_file')`)
	if err != nil {
		t.Fatal(err)
	}
	defer result.Close()
	for i := 0; i < result.RowNumber(); i++ {
		path, err := result.GetString(i, 1)
		if err != nil {
			t.Fatal(err)
		}
		if path != "" {
			excluded = append(excluded, path)
		}
	}
	return excluded
}

func s2bFixtureTarget(t *testing.T, component, env string) *Target {
	t.Helper()
	prefix := "PICUS_IT_" + env
	target := testTarget(component, itEnv(t, prefix+"_ADDR"))
	target.Username, target.Password = itEnv(t, prefix+"_USER"), itEnv(t, prefix+"_PASSWORD")
	return target
}

func checkS2BTopologyOperations(t *testing.T, target *Target, raw Detected, cases map[string]s2bITCase, expected func(string) string) {
	t.Helper()
	ops := skillops.Ops(target.Component)
	if len(ops) != len(cases) {
		t.Fatalf("%s has %d operations and %d fixture cases", target.Component, len(ops), len(cases))
	}
	for _, op := range ops {
		t.Run(op.Name, func(t *testing.T) {
			tc, ok := cases[op.Name]
			if !ok {
				t.Fatalf("no fixture case for %s", op.ID)
			}
			want := expected(op.Name)
			out, variant, attempts, err := itOperation(t, target, op, raw, tc.input)
			if want == "" {
				requireKind(t, err, KindNoVariant)
				if variant != "" || attempts != 0 {
					t.Fatalf("unexpected variant %q, attempts=%d", variant, attempts)
				}
				itRecord(t, op.Component, raw.Raw, op.Name, "", "版本不适用", "")
				return
			}
			if err != nil || variant != want || attempts != 1 || !json.Valid([]byte(out)) {
				t.Fatalf("output=%q variant=%q want=%q attempts=%d error=%v", out, variant, want, attempts, err)
			}
			for _, secret := range []string{target.Password, "it-orcpass", "it-replpass", "it-repl@"} {
				if secret != "" && strings.Contains(out, secret) {
					t.Fatal("result exposed sensitive fixture data")
				}
			}
			if strings.Contains(out, `"Code":"ERROR"`) && op.Name != "audit_recovery_id" && op.Name != "audit_recovery_steps" {
				t.Fatalf("unexpected business error: %s", out)
			}
			if !strings.Contains(out, tc.field) {
				if !tc.optional {
					t.Fatalf("missing %q in %q", tc.field, out)
				}
				itRecord(t, op.Component, raw.Raw, op.Name, variant, "查询通过，未产生夹具数据", "")
				return
			}
			itRecord(t, op.Component, raw.Raw, op.Name, variant, "通过", "")
		})
	}
}
