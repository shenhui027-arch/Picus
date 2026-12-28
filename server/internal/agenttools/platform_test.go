package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"picus/internal/agent"
)

const (
	devicesList   = "GET /api/v1/devices"
	deviceByID    = "GET /api/v1/devices/{id}"
	incidentsList = "GET /api/v1/incidents"
	incidentByID  = "GET /api/v1/incidents/{id}"
	knowledgeFind = "GET /api/v1/knowledge/search"
	symbolDefs    = "GET /api/v1/knowledge/symbols/definitions"
	symbolRefs    = "GET /api/v1/knowledge/symbols/references"
)

const deviceJSON = `{"id":3,"name":"web-01","status":"online","health":"warn","metrics_status":"fresh","warnings":["磁盘"],"primary_ip":"10.0.0.5","edge_runtime":"host","edge_version":"0.1.0",
 "enrolled_at":"2026-10-01T00:00:00Z","last_seen_at":"2026-11-13T01:59:50Z",
 "facts":{"hostname":"web-01.lan","os":"linux","platform":"ubuntu","platform_version":"24.04","kernel_version":"6.8.0","arch":"x86_64","cpu_model":"Xeon","cpu_cores":8,"memory_bytes":17179869184,
  "boot_time":"2026-11-01T00:00:00Z","disks":[{"mountpoint":"/","device":"/dev/sda1","fstype":"ext4","total_bytes":107374182400}],
  "interfaces":[{"name":"eth0","mac":"aa:bb","addrs":["10.0.0.5/24"],"up":true}]},
 "metrics":{"at":"2026-11-13T01:59:50Z","cpu_percent":12.5,"memory_percent":null,"disk_percent":93.2,"disk_mountpoint":"/"}}`

const offlineDeviceJSON = `{"id":4,"name":"db-01","status":"offline","health":"offline","metrics_status":"missing","warnings":[],"primary_ip":"","edge_version":"0.1.0",
 "enrolled_at":"2026-10-01T00:00:00Z","last_seen_at":null,"facts":{"hostname":"db-01","os":"linux","platform":"rocky","platform_version":"9","disks":[],"interfaces":[]},"metrics":null}`

func devicesFake() *fakeModules {
	return newFake(map[string]reply{
		devicesList: ok(`{"items":[` + deviceJSON + `,` + offlineDeviceJSON + `],"total":2,"now":"2026-11-13T02:00:00Z"}`),
		deviceByID:  ok(`{"device":` + deviceJSON + `,"now":"2026-11-13T02:00:00Z"}`),
	})
}

func TestDevicesDetailByIDAndByName(t *testing.T) {
	f := devicesFake()
	res, out := mustRun(t, f, "query_devices", `{"id":3}`)
	if f.only(t).path != "/api/v1/devices/3" {
		t.Errorf("path = %s", f.only(t).path)
	}
	if out["hostname"] != "web-01.lan" || out["edge_runtime"] != "host" || out["cpu_cores"] != float64(8) || out["memory_gb"] != float64(16) || out["kernel"] != "6.8.0" {
		t.Errorf("detail = %v", out)
	}
	disk := asMap(t, asList(t, out["disks"])[0])
	if disk["mountpoint"] != "/" || disk["total_gb"] != float64(100) {
		t.Errorf("disk = %v", disk)
	}
	if m := asMap(t, out["latest_metrics"]); m["at"] != "2026-11-13T09:59:50+08:00" || m["memory_percent"] != nil || m["disk_percent"] != 93.2 {
		t.Errorf("metrics = %v", out["latest_metrics"])
	}
	if res.Summary != "设备 web-01，在线，需要关注：磁盘" {
		t.Errorf("summary = %q", res.Summary)
	}

	f = devicesFake()
	_, byName := mustRun(t, f, "query_devices", `{"name":"WEB-01.LAN"}`)
	if byName["id"] != float64(3) || byName["hostname"] != "web-01.lan" {
		t.Errorf("by host name = %v", byName)
	}
	if f.only(t).path != "/api/v1/devices" {
		t.Error("a lookup by name reads the list once")
	}
}

func TestDevicesSeparateConnectionAndSample(t *testing.T) {
	const stale = `{"id":5,"name":"old","status":"online","health":"unknown","metrics_status":"stale",
		"last_seen_at":"2026-11-13T01:59:55Z","metrics":{"at":"2026-11-13T01:45:00Z","disk_percent":99}}`
	f := newFake(map[string]reply{
		devicesList: ok(`{"items":[` + stale + `,` + deviceJSON + `,` + offlineDeviceJSON + `]}`),
		deviceByID:  ok(`{"device":` + stale + `}`),
	})
	_, out := mustRun(t, f, "query_devices", `{}`)
	items := asList(t, out["devices"])
	old, fresh := asMap(t, items[0]), asMap(t, items[1])
	if out["online"] != float64(2) || out["warn"] != float64(1) || old["health"] != "unknown" ||
		old["metrics_status"] != "stale" || old["disk_percent"] != nil || old["metrics_at"] != "2026-11-13T09:45:00+08:00" ||
		old["last_seen_at"] != "2026-11-13T09:59:55+08:00" || fresh["disk_percent"] != 93.2 || fresh["memory_percent"] != nil {
		t.Fatalf("device list mixed connection and sample state: %v", out)
	}
	_, detail := mustRun(t, f, "query_devices", `{"id":5}`)
	if detail["status"] != "online" || detail["health"] != "unknown" || detail["metrics_status"] != "stale" ||
		detail["metrics_at"] != old["metrics_at"] || detail["latest_metrics"] != nil {
		t.Fatalf("stale sample in current readings: %v", detail)
	}
}

func TestDevicesWithSameName(t *testing.T) {
	const kube = `{"id":8,"name":"web-01","edge_runtime":"k8s","status":"offline","last_seen_at":"2026-11-13T01:59:50Z"}`
	f := newFake(map[string]reply{devicesList: ok(`{"items":[` + deviceJSON + `,` + kube + `,` + offlineDeviceJSON + `]}`)})
	_, out := mustRun(t, f, "query_devices", `{"name":"WEB-01"}`)
	items := asList(t, out["devices"])
	if len(items) != 2 {
		t.Fatalf("same-name devices = %v", items)
	}
	host, pod := asMap(t, items[0]), asMap(t, items[1])
	if host["id"] != float64(3) || host["edge_runtime"] != "host" ||
		pod["id"] != float64(8) || pod["edge_runtime"] != "k8s" || pod["status"] != "offline" || pod["last_seen_at"] != "2026-11-13T09:59:50+08:00" {
		t.Fatalf("same-name devices = %v", items)
	}
}

func TestDevicesErrors(t *testing.T) {
	_, err := run(t, devicesFake(), nil, "query_devices", `{"name":"web"}`)
	wantUserError(t, err, "没有名为「web」的设备，名称里包含它的有：web-01")
	_, err = run(t, newFake(map[string]reply{deviceByID: failure(404, "设备不存在，可能已被移除")}), nil, "query_devices", `{"id":99}`)
	wantUserError(t, err, "设备不存在")

	res, _ := mustRun(t, newFake(map[string]reply{devicesList: ok(`{"items":[],"total":0,"now":"x"}`)}), "query_devices", `{}`)
	if res.Summary != "没有接入的设备" {
		t.Errorf("summary = %q", res.Summary)
	}
}

const incidentJSON = `{"id":12,"group_key":"HighErrorRate|checkout","title":"checkout 错误率过高","description":"5xx 比例超过 5%","severity":"P2","status":"firing",
 "service":"checkout","assignee":"","assignee_name":"","labels":{"service":"checkout","alertname":"HighErrorRate"},"alert_count":4,"firing_count":1,
 "started_at":"2026-11-13T01:30:00Z","last_seen_at":"2026-11-13T01:58:00Z","resolved_at":null,"closed_at":null}`

func TestIncidentDetailCountsOnlyNewFiringsInCurrentEpisode(t *testing.T) {
	f := newFake(map[string]reply{incidentByID: ok(`{"incident":` + incidentJSON + `,"timeline":[
		{"id":9,"kind":"system","code":"reopened","at":"2026-11-13T01:58:00Z"},
		{"id":8,"kind":"alert","code":"alert_fired","at":"2026-11-13T01:58:00Z"},
		{"id":7,"kind":"alert","code":"alert_recovered","at":"2026-11-13T01:45:00Z"},
		{"id":6,"kind":"alert","code":"alert_fired_created","at":"2026-11-13T01:30:00Z"}
	]}`)})
	_, out := mustRun(t, f, "query_incidents", `{"id":12}`)
	if out["episode_alert_firings"] != float64(1) || out["alert_count"] != nil || out["timeline_total"] != float64(2) {
		t.Fatalf("query_incidents detail mixes episodes: %v", out)
	}
}

func TestIncidentDetailKeepsTheLatestTimelineEntries(t *testing.T) {
	// The incidents route lists the timeline newest first (ORDER BY id DESC).
	entries := []string{`{"id":54,"at":"2026-11-13T01:59:00Z","kind":"human","actor":"小王","text":"` + strings.Repeat("长", 400) + `"}`}
	for i := 53; i >= 0; i-- {
		entries = append(entries, fmt.Sprintf(`{"id":%d,"at":"2026-11-13T01:%02d:00Z","kind":"alert","actor":"","text":"entry %d"}`, i, i, i))
	}
	const alert = `{"name":"BackendErrors","description":"payments 上游超时","runbook_url":"https://docs.example.com/checkout"}`
	f := newFake(map[string]reply{incidentByID: ok(`{"incident":` + incidentJSON + `,"timeline":[` + strings.Join(entries, ",") + `],"alerts":[` + alert + `]}`)})

	res, out := mustRun(t, f, "query_incidents", `{"id":12}`)

	if f.only(t).path != "/api/v1/incidents/12" {
		t.Errorf("path = %s", f.only(t).path)
	}
	if out["title"] != "checkout 错误率过高" || out["description"] != "5xx 比例超过 5%" || asMap(t, out["labels"])["alertname"] != "HighErrorRate" {
		t.Errorf("out = %v", out)
	}
	notes, runbooks := asList(t, out["alert_notes"]), asList(t, out["runbooks"])
	if len(notes) != 1 || asMap(t, notes[0])["alert"] != "BackendErrors" || asMap(t, notes[0])["description"] != "payments 上游超时" {
		t.Errorf("alert notes = %v", notes)
	}
	if len(runbooks) != 1 || runbooks[0] != "https://docs.example.com/checkout" {
		t.Errorf("runbooks = %v", runbooks)
	}
	timeline := asList(t, out["timeline"])
	if len(timeline) != 40 || out["timeline_total"] != float64(55) || out["timeline_omitted_earliest"] != float64(15) {
		t.Fatalf("timeline %d, total %v, omitted %v", len(timeline), out["timeline_total"], out["timeline_omitted_earliest"])
	}
	if asMap(t, timeline[39])["text"] != "entry 15" {
		t.Errorf("oldest kept = %v", timeline[39])
	}
	latest := asMap(t, timeline[0])
	if latest["actor"] != "小王" || !strings.Contains(latest["text"].(string), "已截断") {
		t.Errorf("latest = %v", latest)
	}
	if !strings.Contains(res.Summary, "#12") || !strings.Contains(res.Summary, "时间线 55 条") {
		t.Errorf("summary = %q", res.Summary)
	}
}

func TestIncidentDetailOmitsEmptyAlertNotes(t *testing.T) {
	f := newFake(map[string]reply{incidentByID: ok(`{"incident":` + incidentJSON + `,"timeline":[]}`)})
	_, out := mustRun(t, f, "query_incidents", `{"id":12}`)
	for _, key := range []string{"alert_notes", "runbooks"} {
		if _, ok := out[key]; ok {
			t.Errorf("unexpected %s in %v", key, out)
		}
	}
}

func TestTopologyNotAvailableSaysSoInsteadOfAnEmptyGraph(t *testing.T) {
	for _, args := range []string{`{}`, `{"node":"checkout"}`, `{"node":"checkout","impact":true}`} {
		_, err := run(t, newFake(nil), nil, "get_topology", args)
		var user *agent.UserError
		if !errors.As(err, &user) || user.Message != "拓扑尚未可用：拓扑模块还没有接入，暂时无法查询依赖关系与影响面" {
			t.Errorf("%s: err = %v", args, err)
		}
	}
}

func TestSearchKnowledgeReturnsSectionContent(t *testing.T) {
	text := "先核对指标。😀\n\n再核对日志。\n\n最后提交工单。"
	for _, truncated := range []bool{false, true} {
		t.Run(fmt.Sprintf("truncated=%v", truncated), func(t *testing.T) {
			body := fmt.Sprintf(`{"items":[{"document":{"id":7,"version":"1a2b3c4d5e6f.3","title":"连接池排查","type":"runbook","updated_at":"2026-11-13T02:00:00Z"},
 "chunk":{"ordinal":2,"section":1,"heading":"排查步骤"},"snippet":"再核对日志。",
 "section_body":{"content":%q,"truncated":%v,"first_ordinal":1,"last_ordinal":3,"chunks":3}}],"total":1,"semantic":{"used":true}}`, text, truncated)
			f := newFake(map[string]reply{knowledgeFind: ok(body)})
			_, out := mustRun(t, f, "search_knowledge", `{"query":"日志"}`)
			hits := asList(t, out["hits"])
			if len(hits) != 1 {
				t.Fatalf("hits = %v", hits)
			}
			hit := asMap(t, hits[0])
			if hit["content"] != text || hit["snippet"] != "再核对日志。" || hit["ref"] != "K7:2@1a2b3c4d5e6f.3" || hit["link"] != "/knowledge/documents/7?version=1a2b3c4d5e6f.3&section=1" {
				t.Fatalf("hit = %v", hit)
			}
			if truncated {
				if hit["content_truncated"] != true || hit["read_more"] != "read_knowledge ref=K7:2@1a2b3c4d5e6f.3" ||
					!strings.Contains(out["note"].(string), "部分命中的整节没有全部给出（单节上限或本次结果总量上限），要看全文用 read_knowledge 带上那条的 ref。") {
					t.Fatalf("truncated content = %v", out)
				}
			} else if hit["content_truncated"] != nil || hit["read_more"] != nil || strings.Contains(out["note"].(string), "部分命中") || !strings.Contains(out["note"].(string), "只是参考线索") {
				t.Fatalf("whole content = %v", out)
			}
			if call := f.only(t); call.path != "/api/v1/knowledge/search" || call.query.Get("q") != "日志" {
				t.Errorf("call = %+v", call)
			}
		})
	}
}

func TestSearchKnowledgeSharesTheContentBudgetInRankOrder(t *testing.T) {
	texts := []string{strings.Repeat("甲", knowledgeResultBytes/6), strings.Repeat("乙", knowledgeResultBytes/6), "后续"}
	var items []string
	for i, text := range texts {
		items = append(items, fmt.Sprintf(`{"document":{"id":%d,"version":"1a2b3c4d5e6f.3","title":"排查","type":"runbook","updated_at":"2026-11-13T02:00:00Z"},
 "chunk":{"ordinal":2,"section":1},"snippet":"匹配摘录","section_body":{"content":%q,"truncated":false}}`, i+1, text))
	}
	f := newFake(map[string]reply{knowledgeFind: ok(`{"items":[` + strings.Join(items, ",") + `],"total":3,"semantic":{"used":false,"reason":"not_configured"}}`)})
	res, out := mustRun(t, f, "search_knowledge", `{"query":"排查"}`)
	hits := asList(t, out["hits"])
	if len(hits) != 3 || out["total"] != float64(3) || out["returned"] != float64(3) || res.Summary != "3 篇文档匹配，返回 3 篇" {
		t.Fatalf("counts = %v, summary = %q", out, res.Summary)
	}
	if first := asMap(t, hits[0]); first["content"] != texts[0] || first["content_truncated"] != nil || first["read_more"] != nil {
		t.Fatalf("the best hit = %v", first)
	}
	if second := asMap(t, hits[1]); second["content"] != nil || second["content_truncated"] != true {
		t.Fatalf("the second hit = %v", second)
	}
	if len(res.Content) > 12<<10 {
		t.Fatalf("the result weighs %d bytes, more than the agent passes on", len(res.Content))
	}
	last := asMap(t, hits[2])
	if last["content"] != nil || last["content_truncated"] != true || last["read_more"] != "read_knowledge ref=K3:2@1a2b3c4d5e6f.3" || last["snippet"] != "匹配摘录" {
		t.Fatalf("hit beyond the byte budget = %v", last)
	}
	note, _ := out["note"].(string)
	if !strings.Contains(note, "本次只做了关键词检索，因为未配置向量模型。") ||
		!strings.Contains(note, "部分命中的整节没有全部给出（单节上限或本次结果总量上限），要看全文用 read_knowledge 带上那条的 ref。") {
		t.Fatalf("note = %q", note)
	}
}

// Every argument name in a schema must be one the tool really accepts, and the other way round:
// a schema that advertises a parameter the decoder rejects would make the model fail at random.
func TestSchemasMatchWhatTheToolsAccept(t *testing.T) {
	// Each tool gets enough samples to use every parameter in its schema at least once.
	samples := map[string][]string{
		"query_promql":        {`{"query":"up","instant":false,"lookback_minutes":5}`, `{"query":"up","start":"2026-11-13T09:00:00+08:00","end":"2026-11-13T09:30:00+08:00"}`},
		"query_logql":         {`{"query":"{a=\"b\"}","lookback_minutes":5,"limit":5}`, `{"query":"{a=\"b\"}","start":"2026-11-13T09:00:00+08:00","end":"2026-11-13T09:30:00+08:00"}`},
		"log_stats":           {`{"service":"a","lookback_minutes":5}`, `{"services":["a","b"],"start":"2026-11-13T09:00:00+08:00","end":"2026-11-13T09:30:00+08:00"}`, `{"selector":"{a=\"b\"}"}`, `{"all":true}`},
		"similar_incidents":   {`{"incident_id":12}`},
		"log_overview":        {`{"service":"a","lookback_minutes":5}`, `{"service":"a","environment":"prod"}`, `{"services":["a"],"start":"2026-11-13T09:00:00+08:00","end":"2026-11-13T09:30:00+08:00","baseline_start":"2026-11-13T08:00:00+08:00","baseline_end":"2026-11-13T08:30:00+08:00"}`, `{"selector":"{a=\"b\"}"}`, `{"all":true}`},
		"log_samples":         {`{"ref":"S0123456789abcdef:T-0a1b2c","order":"peak","limit":5,"window":"baseline"}`},
		"service_anomalies":   {`{"service":"a","lookback_minutes":5}`, `{"start":"2026-11-13T09:00:00+08:00","end":"2026-11-13T09:30:00+08:00","alert_at":"2026-11-13T09:05:00+08:00"}`, `{"service":"a","namespace":"shop","environment":"prod"}`},
		"trace_error_summary": {`{"service":"a","lookback_minutes":5}`, `{"start":"2026-11-13T09:00:00+08:00","end":"2026-11-13T09:30:00+08:00","alert_at":"2026-11-13T09:05:00+08:00"}`, `{"service":"a","namespace":"shop","environment":"prod"}`},
		"get_rca_candidates":  {`{"service":"a","lookback_minutes":5}`, `{"start":"2026-11-13T09:00:00+08:00","end":"2026-11-13T09:30:00+08:00","alert_at":"2026-11-13T09:05:00+08:00"}`, `{"service":"a","namespace":"shop","environment":"prod"}`},
		"query_traces": {
			`{"service":"a","status":"ok","min_duration_ms":1,"lookback_minutes":5,"limit":5}`,
			`{"start":"2026-11-13T09:00:00+08:00","end":"2026-11-13T09:30:00+08:00"}`,
			`{"endpoint":"GET /orders","root_name":"GET /orders","instance":"pod-1","namespace":"shop","environment":"prod","max_duration_ms":500,"duration_scope":"trace","tags":["span.http.status_code:int=500"]}`,
		},
		"query_apm": {
			`{"view":"endpoints","service":"orders","endpoint":"GET /orders","instance":"pod-1","namespace":"shop","environment":"prod","lookback_minutes":10,"sort":"p99","limit":3}`,
			`{"view":"latency","client":"gateway","server":"orders","client_service_namespace":"shop","server_service_namespace":"shop","client_deployment_environment":"prod","server_deployment_environment":"prod","connection_type":"","virtual_node":"","client_db_system":"","client_server_address":"","client_server_port":"","start":"2026-11-13T09:00:00+08:00","end":"2026-11-13T09:30:00+08:00"}`,
			`{"view":"compare","service":"orders","endpoint":"GET /orders","slow_trace_id":"0af7651916cd43dd8448eb211c80319c","normal_trace_id":"0af7651916cd43dd8448eb211c80319d"}`,
			`{"view":"trace-logs","trace_id":"0af7651916cd43dd8448eb211c80319c","span_id":"12345678ab"}`,
			`{"view":"profiles","service":"orders","profile_type":"process_cpu:cpu:nanoseconds:cpu:nanoseconds"}`,
		},
		"get_trace":            {`{"trace_id":"0af7651916cd43dd8448eb211c80319c"}`},
		"get_service_overview": {`{"lookback_minutes":5,"service":"a"}`, `{"top_error_rate":5}`},
		"query_devices":        {`{"name":"a"}`, `{"id":1}`},
		"query_incidents":      {`{"status":["firing"],"severity":["P1"],"limit":5,"page":1}`, `{"id":1}`},
		"search_knowledge":     {`{"query":"a","type":"sop","limit":5}`, `{"query":"a","source":"case"}`, `{"query":"a","service":"orders","environment":"生产"}`, `{"query":"a","neighbors":true}`},
		"read_knowledge":       {`{"ref":"K7:1@1a2b3c4d5e6f.3","from":1,"offset":0}`},
		"find_definition":      {`{"name":"Start","repo":"","limit":5}`, `{"name":"Start","repo":"core","path":"pool","rev":"1.0.1"}`},
		"find_references":      {`{"name":"Start","repo":"","limit":5}`, `{"name":"Start","repo":"core","path":"pool","rev":"1.0.1"}`},
		"read_code":            {`{"repo":"core","path":"pool/pool.go","rev":"1.0.1","line":10,"lines":50,"offset":0}`},
		"search_code":          {`{"repo":"core","query":"exhausted","regex":true,"case_sensitive":true,"path":"pool","lang":"go","rev":"1.0.1","limit":5,"from":"pool/a.go","from_line":3}`},
		"code_calls":           {`{"repo":"core","name":"Get","path":"pool/pool.go","line":3,"direction":"callers","depth":2,"rev":"1.0.1"}`},
		"code_imports":         {`{"repo":"core","path":"pool/pool.go","direction":"imported_by","rev":"1.0.1"}`},
		"compare_versions":     {`{"repo":"core","from":"1.0.0","to":"1.0.1","path":"pool"}`},
		"repo_versions":        {`{"repo":"core"}`},
		"version_commits":      {`{"repo":"core","to":"1.0.1","from":"1.0.0","offset":0,"limit":5}`},
		"commit_detail":        {`{"repo":"core","commit":"0123456789abcdef0123456789abcdef01234567"}`},
		"trace_versions":       {`{"repo":"core","direction":"back","path":"pool","keyword":"leak","symbol":"reuseConn"}`, `{"repo":"core","cursor":"abc"}`},
		"get_topology": {`{"node":"a","depth":2,"impact":false}`, `{"node":"a@h","kind":"container"}`,
			`{"node":"a","direction":"upstream","relations":["calls"],"kinds":["service"],"hops":3,"limit":10,"detail":true}`},
		"get_metric_capabilities": {`{}`, `{"device":"web-1"}`},
		"query_kube": {
			`{"action":"list","cluster":"prod","resource":"pods","namespace":"a","q":"x","health":"unhealthy","node":"n","limit":5}`,
			`{"action":"list","resource":"workloads","kind":"Deployment","status":"unhealthy"}`,
			`{"action":"list","resource":"events","type":"Warning"}`,
			`{"action":"get","resource":"pod","namespace":"a","name":"b"}`,
			`{"action":"logs","namespace":"a","name":"b","container":"c","tail":10,"previous":true}`,
		},
		"get_restarts":      {`{"host":"a","name":"nginx","abnormal_only":true,"lookback_minutes":60}`, `{"object":"systemd/1/a.service","node_id":3,"start":"2026-11-13T09:00:00+08:00","end":"2026-11-13T09:30:00+08:00"}`},
		"get_host_security": {`{"host":"a","status":"all","level":"high","rule":"ssh_authorized_keys","category":"security"}`},
	}
	for _, tool := range Builtin(newFake(nil).handler(), nil, nil) {
		var schema struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		_ = json.Unmarshal(tool.Schema, &schema)
		used := map[string]bool{}
		for _, sample := range samples[tool.Name] {
			var args map[string]json.RawMessage
			_ = json.Unmarshal([]byte(sample), &args)
			for name := range args {
				used[name] = true
				if _, ok := schema.Properties[name]; !ok {
					t.Errorf("%s: %s is accepted but not in the schema", tool.Name, name)
				}
			}
			// Whatever the module says, the arguments themselves must never be rejected as malformed.
			_, err := tool.Run(context.Background(), viewer, json.RawMessage(sample))
			var user *agent.UserError
			if errors.As(err, &user) && strings.HasPrefix(user.Message, "参数有误") {
				t.Errorf("%s rejected its own sample %s: %v", tool.Name, sample, err)
			}
		}
		for name := range schema.Properties {
			if !used[name] {
				t.Errorf("%s: %s is in the schema but no sample uses it", tool.Name, name)
			}
		}
	}
}

func TestEveryRequestToTheModulesIsAGETAsTheCaller(t *testing.T) {
	all := map[string]reply{
		promRange: ok(`{"items":[],"total":0,"step":15}`), promInstant: ok(`{"items":[]}`), lokiQuery: ok(`{"items":[]}`),
		traceSearch: ok(`{"items":[]}`), traceByID: ok(traceBody(nil)), servicesAPI: ok(`{"items":[],"window_seconds":300}`),
		devicesList: ok(`{"items":[]}`), deviceByID: ok(`{"device":` + deviceJSON + `}`), incidentsList: ok(`{"items":[],"total":0}`),
		incidentByID: ok(`{"incident":` + incidentJSON + `,"timeline":[]}`), knowledgeFind: ok(`{"items":[],"total":0}`),
		symbolDefs: ok(`{"items":[],"total":0}`), symbolRefs: ok(`{"items":[],"total":0,"files":0}`),
		"GET /api/v1/restarts":                   ok(`{"items":[],"total":0,"coverage":{"state":"unknown","missing":[]}}`),
		"GET /api/v1/host-security/findings":     ok(`{"items":[],"total":0}`),
		"GET /api/v1/host-security/rules":        ok(`{"enabled":true,"items":[]}`),
		"GET /api/v1/telemetry/capabilities":     ok(`{"source":"prom","objects":[],"hosts":[]}`),
		"GET /api/v1/telemetry/apm/capabilities": ok(`{"metrics_status":"ok","window":[1790003600000,1790007200000]}`),
	}
	all[knowledgeReadRoute] = ok(`{"document":{"id":7,"title":"处置步骤","updated_at":"2026-11-13T02:00:00Z"},"section":1,"content":"核对指标","section_runes":4}`)
	f := newFake(all)
	tools := Builtin(f.handler(), nil, func() time.Time { return testNow })
	calls := map[string]string{
		"query_promql": `{"query":"up"}`, "query_logql": `{"query":"{a=\"b\"}"}`, "query_traces": `{}`,
		"get_trace": `{"trace_id":"0af7651916cd43dd8448eb211c80319c"}`, "get_service_overview": `{}`, "query_devices": `{"id":3}`,
		"query_incidents": `{"id":12}`, "search_knowledge": `{"query":"x"}`, "similar_incidents": `{"incident_id":12}`,
		"read_knowledge": `{"ref":"K7:1@1a2b3c4d5e6f.3"}`,
		"get_restarts":   `{}`, "get_metric_capabilities": `{}`,
		"query_apm": `{"view":"capabilities"}`,
	}
	for _, tool := range tools {
		if tool.Name == "get_topology" || tool.Name == "query_kube" || strings.HasPrefix(tool.Name, "log_") ||
			tool.Name == "service_anomalies" || tool.Name == "trace_error_summary" || tool.Name == "get_rca_candidates" ||
			tool.Name == "repo_versions" || tool.Name == "version_commits" || tool.Name == "commit_detail" || tool.Name == "trace_versions" ||
			tool.Name == "find_definition" || tool.Name == "find_references" || codeTools[tool.Name] { // not backed by the fake modules here (the version history tools are tested through the real routes in knowledge); the log and RCA tools go through the real routes in logeval_test.go and rcaeval_test.go
			continue
		}
		if _, err := tool.Run(context.Background(), viewer, json.RawMessage(calls[tool.Name])); err != nil {
			t.Fatalf("%s: %v", tool.Name, err)
		}
	}
	seen := f.all()
	if len(seen) != 16 { // similar_incidents reads the incident, then searches
		t.Fatalf("%d calls reached the modules, want 16", len(seen))
	}
	for _, c := range seen {
		if c.method != http.MethodGet {
			t.Errorf("%s %s is not a GET", c.method, c.path)
		}
		if c.user != viewer {
			t.Errorf("%s was made as %+v, want the caller", c.path, c.user)
		}
	}
}

// The summary trace_versions writes at a batch's end is the one TraceStoppedAtBatch reads.
func TestTraceSummaryReadsBack(t *testing.T) {
	f := newFake(map[string]reply{
		"GET /api/v1/knowledge/repos":            ok(`{"items":[{"id":1,"name":"pool","status":"ok"}]}`),
		"GET /api/v1/knowledge/repos/{id}/trace": ok(`{"direction":"back","in_use":"1.0.4","intervals":[],"looked":5,"planned":7,"stop":"batch","cursor":"c"}`),
	})
	res, err := toolNamed(t, Builtin(f.handler(), nil, nil), "trace_versions").Run(context.Background(), viewer, json.RawMessage(`{"repo":"pool","direction":"back","keyword":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	if looked, ok := TraceStoppedAtBatch(res.Summary); !ok || looked != 5 {
		t.Fatalf("summary %q read back as %d %v", res.Summary, looked, ok)
	}
	if _, ok := TraceStoppedAtBatch("pool 从在用版本 1.0.4 向 back 追溯 2 个区间，累计 7/7：追溯计划已走完"); ok {
		t.Fatal("an ended trace was read as stopped at a batch")
	}
	cut := strings.Index(res.Content, `,"in_use"`)
	if cut < 0 {
		t.Fatal("trace resume fields must precede in_use")
	}
	for _, text := range []string{res.Content, "[E4] " + res.Content[:cut]} {
		repo, direction, cursor, _, looked, planned, ok := TraceResume(text)
		if !ok || repo != "pool" || direction != "back" || cursor != "c" || looked != 5 || planned != 7 {
			t.Fatalf("resume = %q %q %q %d/%d %v", repo, direction, cursor, looked, planned, ok)
		}
	}
	for _, text := range []string{
		strings.Replace(res.Content, `"stop":"batch"`, `"stop":"end"`, 1),
		strings.Replace(res.Content, `"cursor":"c"`, `"cursor":""`, 1),
		res.Content[:strings.Index(res.Content, `,"planned"`)],
	} {
		if _, _, _, _, _, _, ok := TraceResume(text); ok {
			t.Fatalf("unusable resume accepted: %s", text)
		}
	}
}

func TestTraceVersionsPassesCoverageAndOmittedReferences(t *testing.T) {
	f := newFake(map[string]reply{
		"GET /api/v1/knowledge/repos":            ok(`{"items":[{"id":1,"name":"pool","status":"ok"}]}`),
		"GET /api/v1/knowledge/repos/{id}/trace": ok(`{"direction":"back","in_use":"1.0.1","stop":"end","intervals":[{"linear":true,"symbol_candidates":7,"symbol_checked":5,"hits":[{"refs":["#1"],"refs_omitted":true}]}]}`),
	})
	_, out := mustRun(t, f, "trace_versions", `{"repo":"pool","direction":"back","symbol":"reuseConn"}`)
	interval := asMap(t, asList(t, out["intervals"])[0])
	if interval["symbol_candidates"] != float64(7) || interval["symbol_checked"] != float64(5) ||
		!strings.Contains(interval["note"].(string), "符号只检查了 5 / 7 个候选提交的 diff，其余没有检查。") ||
		asMap(t, asList(t, interval["hits"])[0])["refs_omitted"] != true {
		t.Fatalf("interval = %v", interval)
	}
}

// Every tool that reads the knowledge base says so, and no other does: where a person switches the
// knowledge base off, these are the tools that go.
func TestKnowledgeToolsDeclareTheirCapability(t *testing.T) {
	want := map[string]bool{"search_knowledge": true, "read_knowledge": true, "find_definition": true, "find_references": true,
		"read_code": true, "search_code": true, "code_calls": true, "code_imports": true, "compare_versions": true,
		"repo_versions": true, "version_commits": true, "commit_detail": true, "trace_versions": true, "similar_incidents": true}
	for _, tool := range Builtin(newFake(nil).handler(), nil, nil) {
		if got := tool.Capability == agent.CapabilityKnowledge; got != want[tool.Name] {
			t.Errorf("%s: knowledge capability %v, want %v", tool.Name, got, want[tool.Name])
		}
	}
}

// codeTools read repositories through the knowledge module's real routes (knowledge/code_tools_test.go).
var codeTools = map[string]bool{"read_code": true, "search_code": true, "code_calls": true, "code_imports": true, "compare_versions": true}
