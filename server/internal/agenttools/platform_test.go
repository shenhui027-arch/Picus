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
	"picus/internal/auth"
)

const (
	devicesList   = "GET /api/v1/devices"
	deviceByID    = "GET /api/v1/devices/{id}"
	incidentsList = "GET /api/v1/incidents"
	incidentByID  = "GET /api/v1/incidents/{id}"
	knowledgeFind = "GET /api/v1/knowledge/search"
)

const deviceJSON = `{"id":3,"name":"web-01","status":"online","health":"warn","warnings":["磁盘"],"primary_ip":"10.0.0.5","edge_version":"1.2.0",
 "enrolled_at":"2026-10-01T00:00:00Z","last_seen_at":"2026-11-13T01:59:50Z",
 "facts":{"hostname":"web-01.lan","os":"linux","platform":"ubuntu","platform_version":"24.04","kernel_version":"6.8.0","arch":"x86_64","cpu_model":"Xeon","cpu_cores":8,"memory_bytes":17179869184,
  "boot_time":"2026-11-01T00:00:00Z","disks":[{"mountpoint":"/","device":"/dev/sda1","fstype":"ext4","total_bytes":107374182400}],
  "interfaces":[{"name":"eth0","mac":"aa:bb","addrs":["10.0.0.5/24"],"up":true}]},
 "metrics":{"at":"2026-11-13T01:59:50Z","cpu_percent":12.5,"memory_percent":null,"disk_percent":93.2,"disk_mountpoint":"/"}}`

const offlineDeviceJSON = `{"id":4,"name":"db-01","status":"offline","health":"offline","warnings":[],"primary_ip":"","edge_version":"1.2.0",
 "enrolled_at":"2026-10-01T00:00:00Z","last_seen_at":null,"facts":{"hostname":"db-01","os":"linux","platform":"rocky","platform_version":"9","disks":[],"interfaces":[]},"metrics":null}`

func devicesFake() *fakeModules {
	return newFake(map[string]reply{
		devicesList: ok(`{"items":[` + deviceJSON + `,` + offlineDeviceJSON + `],"total":2,"now":"2026-11-13T02:00:00Z"}`),
		deviceByID:  ok(`{"device":` + deviceJSON + `,"now":"2026-11-13T02:00:00Z"}`),
	})
}

func TestDevicesListIsCompact(t *testing.T) {
	f := devicesFake()
	res, out := mustRun(t, f, "query_devices", `{}`)
	if call := f.only(t); call.path != "/api/v1/devices" {
		t.Errorf("path = %s", call.path)
	}
	devices := asList(t, out["devices"])
	web := asMap(t, devices[0])
	if web["name"] != "web-01" || web["health"] != "warn" || web["cpu_percent"] != 12.5 || web["memory_percent"] != nil || web["disk_percent"] != 93.2 ||
		web["system"] != "ubuntu 24.04" || web["last_seen_at"] != "2026-11-13T09:59:50+08:00" {
		t.Errorf("web-01 = %v", web)
	}
	if web["facts"] != nil || web["interfaces"] != nil {
		t.Error("the list must not carry the full facts")
	}
	db := asMap(t, devices[1])
	if db["status"] != "offline" || db["cpu_percent"] != nil || db["last_seen_at"] != nil {
		t.Errorf("db-01 = %v", db)
	}
	if res.Summary != "2 台设备，1 台在线，1 台资源告警" {
		t.Errorf("summary = %q", res.Summary)
	}
}

func TestDevicesDetailByIDAndByName(t *testing.T) {
	f := devicesFake()
	res, out := mustRun(t, f, "query_devices", `{"id":3}`)
	if f.only(t).path != "/api/v1/devices/3" {
		t.Errorf("path = %s", f.only(t).path)
	}
	if out["hostname"] != "web-01.lan" || out["cpu_cores"] != float64(8) || out["memory_gb"] != float64(16) || out["kernel"] != "6.8.0" {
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

func TestDevicesOfflineDetailHasNoMetricsAndSaysSo(t *testing.T) {
	_, out := mustRun(t, devicesFake(), "query_devices", `{"name":"db-01"}`)
	if out["latest_metrics"] != nil || !strings.Contains(out["note"].(string), "还没有上报过使用率") {
		t.Errorf("out = %v", out)
	}
}

func TestDevicesErrors(t *testing.T) {
	_, err := run(t, devicesFake(), nil, "query_devices", `{"name":"web"}`)
	wantUserError(t, err, "没有名为「web」的设备，名称里包含它的有：web-01")
	_, err = run(t, devicesFake(), nil, "query_devices", `{"name":"zzz"}`)
	wantUserError(t, err, "没有名为「zzz」的设备")
	_, err = run(t, devicesFake(), nil, "query_devices", `{"id":3,"name":"web-01"}`)
	wantUserError(t, err, "只能给一个")
	_, err = run(t, newFake(map[string]reply{deviceByID: failure(404, "设备不存在，可能已被移除")}), nil, "query_devices", `{"id":99}`)
	wantUserError(t, err, "设备不存在")
	_, err = run(t, devicesFake(), nil, "query_devices", `{"id":0}`)
	wantUserError(t, err, "id 需要是正整数")

	res, _ := mustRun(t, newFake(map[string]reply{devicesList: ok(`{"items":[],"total":0,"now":"x"}`)}), "query_devices", `{}`)
	if res.Summary != "没有接入的设备" {
		t.Errorf("summary = %q", res.Summary)
	}
}

const incidentJSON = `{"id":12,"group_key":"HighErrorRate|checkout","title":"checkout 错误率过高","description":"5xx 比例超过 5%","severity":"P2","status":"firing",
 "service":"checkout","assignee":"","assignee_name":"","labels":{"service":"checkout","alertname":"HighErrorRate"},"alert_count":4,"firing_count":1,
 "started_at":"2026-11-13T01:30:00Z","last_seen_at":"2026-11-13T01:58:00Z","resolved_at":null,"closed_at":null}`

func TestIncidentsListParamsAndShape(t *testing.T) {
	f := newFake(map[string]reply{incidentsList: ok(`{"items":[` + incidentJSON + `],"total":45}`)})
	res, out := mustRun(t, f, "query_incidents", `{"status":["firing","acknowledged"],"severity":["P1","P2"],"limit":10,"page":2}`)

	q := f.only(t).query
	if q.Get("status") != "firing,acknowledged" || q.Get("severity") != "P1,P2" || q.Get("page_size") != "10" || q.Get("page") != "2" {
		t.Errorf("params = %v", q)
	}
	inc := asMap(t, asList(t, out["incidents"])[0])
	if inc["id"] != float64(12) || inc["severity"] != "P2" || inc["service"] != "checkout" || inc["started_at"] != "2026-11-13T09:30:00+08:00" ||
		inc["alert_count"] != float64(4) || inc["resolved_at"] != nil {
		t.Errorf("incident = %v", inc)
	}
	if out["total"] != float64(45) || out["note"] == nil {
		t.Errorf("out = %v", out)
	}
	if res.Summary != "共 45 个事件，返回 1 个" {
		t.Errorf("summary = %q", res.Summary)
	}
}

func TestIncidentsDefaultsEmptyAndValidation(t *testing.T) {
	f := newFake(map[string]reply{incidentsList: ok(`{"items":[],"total":0}`)})
	res, _ := mustRun(t, f, "query_incidents", `{}`)
	q := f.only(t).query
	if q.Get("page_size") != "20" || q.Get("page") != "1" || q.Has("status") || q.Has("severity") {
		t.Errorf("params = %v", q)
	}
	if res.Summary != "没有符合条件的事件" {
		t.Errorf("summary = %q", res.Summary)
	}
	for _, c := range []struct{ args, want string }{
		{`{"status":["open"]}`, "status 的取值只能是"},
		{`{"severity":["P0"]}`, "severity 的取值只能是"},
		{`{"limit":500}`, "limit 需要在 1 到 100 之间"},
		{`{"page":0}`, "page"},
		{`{"id":5,"status":["firing"]}`, "给了 id 就只看这一个事件"},
		{`{"keyword":"cpu"}`, "参数有误"},
	} {
		f := newFake(map[string]reply{incidentsList: ok(`{}`)})
		_, err := run(t, f, nil, "query_incidents", c.args)
		wantUserError(t, err, c.want)
		if len(f.all()) != 0 {
			t.Errorf("%s reached the module", c.args)
		}
	}
}

func TestIncidentDetailKeepsTheLatestTimelineEntries(t *testing.T) {
	var entries []string
	for i := 0; i < 55; i++ {
		entries = append(entries, fmt.Sprintf(`{"id":%d,"at":"2026-11-13T01:%02d:00Z","kind":"alert","actor":"","text":"entry %d"}`, i, i, i))
	}
	entries[54] = `{"id":54,"at":"2026-11-13T01:59:00Z","kind":"human","actor":"小王","text":"` + strings.Repeat("长", 400) + `"}`
	f := newFake(map[string]reply{incidentByID: ok(`{"incident":` + incidentJSON + `,"timeline":[` + strings.Join(entries, ",") + `]}`)})

	res, out := mustRun(t, f, "query_incidents", `{"id":12}`)

	if f.only(t).path != "/api/v1/incidents/12" {
		t.Errorf("path = %s", f.only(t).path)
	}
	if out["title"] != "checkout 错误率过高" || out["description"] != "5xx 比例超过 5%" || asMap(t, out["labels"])["alertname"] != "HighErrorRate" {
		t.Errorf("out = %v", out)
	}
	timeline := asList(t, out["timeline"])
	if len(timeline) != 40 || out["timeline_total"] != float64(55) || out["timeline_omitted_earliest"] != float64(15) {
		t.Fatalf("timeline %d, total %v, omitted %v", len(timeline), out["timeline_total"], out["timeline_omitted_earliest"])
	}
	if asMap(t, timeline[0])["text"] != "entry 15" {
		t.Errorf("first kept = %v", timeline[0])
	}
	last := asMap(t, timeline[39])
	if last["actor"] != "小王" || !strings.Contains(last["text"].(string), "已截断") {
		t.Errorf("last = %v", last)
	}
	if !strings.Contains(res.Summary, "#12") || !strings.Contains(res.Summary, "时间线 55 条") {
		t.Errorf("summary = %q", res.Summary)
	}
}

func TestIncidentDetailNotFound(t *testing.T) {
	f := newFake(map[string]reply{incidentByID: failure(404, "事件不存在")})
	_, err := run(t, f, nil, "query_incidents", `{"id":404}`)
	wantUserError(t, err, "事件不存在")
}

func TestKnowledgeSearch(t *testing.T) {
	f := newFake(map[string]reply{knowledgeFind: ok(`{"items":[
	 {"document":{"id":9,"title":"支付超时处理","type":"runbook","source":"wiki","path":"runbooks/pay.md","updated_at":"2026-10-20T00:00:00Z","needs_review":true},
	  "chunk":{"id":1,"ordinal":2,"heading":"排查步骤","section":1},"snippet":"先检查 网关\n日志 ","highlights":[[0,2]],"more_hits":2,"score":1.5}
	 ],"total":3,"facets":{"runbook":3},"match":"any","terms":["支付","超时"],"ignored_keywords":0,"took_ms":2,"semantic":{"available":false}}`)})

	res, out := mustRun(t, f, "search_knowledge", `{"query":"支付 超时","type":"runbook","limit":3}`)

	q := f.only(t).query
	if q.Get("q") != "支付 超时" || q.Get("type") != "runbook" || q.Get("page_size") != "3" || q.Get("page") != "1" {
		t.Errorf("params = %v", q)
	}
	hit := asMap(t, asList(t, out["hits"])[0])
	if hit["title"] != "支付超时处理" || hit["heading"] != "排查步骤" || hit["snippet"] != "先检查 网关 日志" || hit["path"] != "runbooks/pay.md" ||
		hit["needs_review"] != true || hit["more_hits_in_document"] != float64(2) || hit["updated_at"] != "2026-10-20T08:00:00+08:00" {
		t.Errorf("hit = %v", hit)
	}
	if !strings.Contains(out["note"].(string), "没有文档同时包含全部关键词") {
		t.Errorf("note = %v", out["note"])
	}
	if res.Summary != "3 篇文档匹配，返回 1 篇" {
		t.Errorf("summary = %q", res.Summary)
	}
}

func TestKnowledgeDefaultsEmptyAndValidation(t *testing.T) {
	f := newFake(map[string]reply{knowledgeFind: ok(`{"items":[],"total":0,"facets":{},"match":"all","terms":["x"]}`)})
	res, out := mustRun(t, f, "search_knowledge", `{"query":"x"}`)
	if q := f.only(t).query; q.Get("page_size") != "5" || q.Has("type") {
		t.Errorf("params = %v", q)
	}
	if res.Summary != "没有匹配的文档" || out["note"] == nil {
		t.Errorf("summary = %q, out = %v", res.Summary, out)
	}
	for _, c := range []struct{ args, want string }{
		{`{}`, "query 不能为空"},
		{`{"query":"x","type":"wiki"}`, "type 只能是"},
		{`{"query":"x","limit":11}`, "limit 需要在 1 到 10 之间"},
	} {
		f := newFake(map[string]reply{knowledgeFind: ok(`{}`)})
		_, err := run(t, f, nil, "search_knowledge", c.args)
		wantUserError(t, err, c.want)
		if len(f.all()) != 0 {
			t.Errorf("%s reached the module", c.args)
		}
	}
	_, err := run(t, newFake(map[string]reply{knowledgeFind: failure(400, "请输入关键词")}), nil, "search_knowledge", `{"query":"。"}`)
	wantUserError(t, err, "请输入关键词")
}

type fakeTopology struct {
	subgraphs []string
	impacts   []string
	user      auth.User
	err       error
}

func (f *fakeTopology) Subgraph(_ context.Context, user auth.User, node string, depth int) (json.RawMessage, error) {
	f.user = user
	f.subgraphs = append(f.subgraphs, fmt.Sprintf("%s/%d", node, depth))
	return json.RawMessage("{\n \"nodes\": [\"a\"],\n \"edges\": []\n}"), f.err
}

func (f *fakeTopology) Impact(_ context.Context, user auth.User, node string) (json.RawMessage, error) {
	f.user = user
	f.impacts = append(f.impacts, node)
	return json.RawMessage(`{"upstream":["gateway"]}`), f.err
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

func TestTopologySubgraphAndImpact(t *testing.T) {
	topo := &fakeTopology{}
	res, err := run(t, newFake(nil), topo, "get_topology", `{"node":"checkout","depth":3}`)
	if err != nil {
		t.Fatal(err)
	}
	if res.Content != `{"nodes":["a"],"edges":[]}` || res.Summary != "「checkout」周围的拓扑子图" {
		t.Errorf("result = %+v", res)
	}
	if len(topo.subgraphs) != 1 || topo.subgraphs[0] != "checkout/3" || topo.user != viewer {
		t.Errorf("subgraph calls = %v as %+v", topo.subgraphs, topo.user)
	}

	res, err = run(t, newFake(nil), topo, "get_topology", `{"node":"redis","impact":true}`)
	if err != nil || res.Content != `{"upstream":["gateway"]}` || res.Summary != "「redis」的影响面" {
		t.Errorf("impact = %+v, %v", res, err)
	}
	if len(topo.impacts) != 1 || topo.impacts[0] != "redis" {
		t.Errorf("impact calls = %v", topo.impacts)
	}

	if _, err = run(t, newFake(nil), topo, "get_topology", `{}`); err != nil || topo.subgraphs[1] != "/2" {
		t.Errorf("whole graph: %v, calls %v (depth defaults to 2)", err, topo.subgraphs)
	}
}

func TestTopologyValidationAndFailure(t *testing.T) {
	topo := &fakeTopology{}
	_, err := run(t, newFake(nil), topo, "get_topology", `{"impact":true}`)
	wantUserError(t, err, "查影响面需要用 node")
	_, err = run(t, newFake(nil), topo, "get_topology", `{"node":"a","depth":9}`)
	wantUserError(t, err, "depth 需要在 1 到 5 之间")
	if len(topo.subgraphs)+len(topo.impacts) != 0 {
		t.Error("invalid arguments reached the topology")
	}

	topo.err = &agent.UserError{Message: "没有名为 zzz 的节点"}
	_, err = run(t, newFake(nil), topo, "get_topology", `{"node":"zzz"}`)
	wantUserError(t, err, "没有名为 zzz 的节点")
}

func TestBuiltinToolsAreDescribedForTheModel(t *testing.T) {
	want := []string{"query_promql", "query_logql", "query_traces", "get_trace", "get_service_overview", "query_devices", "query_incidents", "search_knowledge", "get_topology"}
	tools := Builtin(newFake(nil).handler(), nil, nil)
	if len(tools) != len(want) {
		t.Fatalf("%d tools, want %d", len(tools), len(want))
	}
	for i, tool := range tools {
		if tool.Name != want[i] {
			t.Errorf("tool %d = %s, want %s", i, tool.Name, want[i])
		}
		if tool.MinRole != "viewer" || tool.Source != "builtin" || tool.Run == nil {
			t.Errorf("%s: role %q source %q", tool.Name, tool.MinRole, tool.Source)
		}
		if len([]rune(tool.Description)) < 60 {
			t.Errorf("%s: description too thin: %q", tool.Name, tool.Description)
		}
		var schema struct {
			Type                 string                     `json:"type"`
			AdditionalProperties *bool                      `json:"additionalProperties"`
			Properties           map[string]json.RawMessage `json:"properties"`
			Required             []string                   `json:"required"`
		}
		if err := json.Unmarshal(tool.Schema, &schema); err != nil {
			t.Fatalf("%s: schema is not JSON: %v", tool.Name, err)
		}
		if schema.Type != "object" || schema.AdditionalProperties == nil || *schema.AdditionalProperties {
			t.Errorf("%s: schema must be a closed object", tool.Name)
		}
		for _, name := range schema.Required {
			if _, ok := schema.Properties[name]; !ok {
				t.Errorf("%s: required %q is not a property", tool.Name, name)
			}
		}
		for name, prop := range schema.Properties {
			if !strings.Contains(string(prop), `"description"`) {
				t.Errorf("%s: parameter %s has no description", tool.Name, name)
			}
		}
	}
}

// Every argument name in a schema must be one the tool really accepts, and the other way round:
// a schema that advertises a parameter the decoder rejects would make the model fail at random.
func TestSchemasMatchWhatTheToolsAccept(t *testing.T) {
	// Each tool gets enough samples to use every parameter in its schema at least once.
	samples := map[string][]string{
		"query_promql":         {`{"query":"up","instant":false,"lookback_minutes":5,"step_seconds":15}`, `{"query":"up","start":"2026-11-13T09:00:00+08:00","end":"2026-11-13T09:30:00+08:00"}`},
		"query_logql":          {`{"query":"{a=\"b\"}","lookback_minutes":5,"limit":5}`, `{"query":"{a=\"b\"}","start":"2026-11-13T09:00:00+08:00","end":"2026-11-13T09:30:00+08:00"}`},
		"query_traces":         {`{"service":"a","status":"ok","min_duration_ms":1,"lookback_minutes":5,"limit":5}`, `{"start":"2026-11-13T09:00:00+08:00","end":"2026-11-13T09:30:00+08:00"}`},
		"get_trace":            {`{"trace_id":"0af7651916cd43dd8448eb211c80319c"}`},
		"get_service_overview": {`{"lookback_minutes":5,"service":"a"}`},
		"query_devices":        {`{"name":"a"}`, `{"id":1}`},
		"query_incidents":      {`{"status":["firing"],"severity":["P1"],"limit":5,"page":1}`, `{"id":1}`},
		"search_knowledge":     {`{"query":"a","type":"sop","limit":5}`},
		"get_topology":         {`{"node":"a","depth":2,"impact":false}`},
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
	}
	f := newFake(all)
	topo := &fakeTopology{}
	tools := Builtin(f.handler(), topo, func() time.Time { return testNow })
	calls := map[string]string{
		"query_promql": `{"query":"up"}`, "query_logql": `{"query":"{a=\"b\"}"}`, "query_traces": `{}`,
		"get_trace": `{"trace_id":"0af7651916cd43dd8448eb211c80319c"}`, "get_service_overview": `{}`, "query_devices": `{"id":3}`,
		"query_incidents": `{"id":12}`, "search_knowledge": `{"query":"x"}`, "get_topology": `{}`,
	}
	for _, tool := range tools {
		if _, err := tool.Run(context.Background(), viewer, json.RawMessage(calls[tool.Name])); err != nil {
			t.Fatalf("%s: %v", tool.Name, err)
		}
	}
	seen := f.all()
	if len(seen) != 8 { // get_topology goes to the Topology, not to the modules
		t.Fatalf("%d calls reached the modules, want 8", len(seen))
	}
	for _, c := range seen {
		if c.method != http.MethodGet {
			t.Errorf("%s %s is not a GET", c.method, c.path)
		}
		if c.user != viewer {
			t.Errorf("%s was made as %+v, want the caller", c.path, c.user)
		}
	}
	if topo.user != viewer {
		t.Errorf("topology saw %+v", topo.user)
	}
}

func TestCancelledContextStopsTheCall(t *testing.T) {
	f := newFake(map[string]reply{promRange: ok(`{"items":[],"total":0,"step":15}`)})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	tool := toolNamed(t, Builtin(f.handler(), nil, func() time.Time { return testNow }), "query_promql")
	_, err := tool.Run(ctx, viewer, json.RawMessage(`{"query":"up"}`))
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}
