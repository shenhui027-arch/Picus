package pages

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func exportWire(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestVersionExportRankingKeepsOnlyPublicScope(t *testing.T) {
	p := newExportProjection(nil)
	got := p.ranking(map[string]any{
		"requested_scope":  map[string]any{"namespace": "shop", "environment": "prod", "private": "hidden"},
		"scoped":           map[string]any{"namespace": "shop", "query": "hidden"},
		"scope_unverified": true,
	})
	if got["scope_unverified"] != true || record(got["requested_scope"])["environment"] != "prod" ||
		record(got["scoped"])["namespace"] != "shop" || strings.Contains(exportWire(t, got), "hidden") {
		t.Fatalf("unexpected exported scope: %v", got)
	}
}

func TestVersionExportPublicSourceLabels(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "web", "src", "locales", "zh-CN", "reports.json"))
	if err != nil {
		t.Fatal(err)
	}
	var labels struct {
		Evidence struct{ Tools map[string]string }
	}
	if err := json.Unmarshal(raw, &labels); err != nil {
		t.Fatal(err)
	}
	if labels.Evidence.Tools["query_incidents"] == "" {
		t.Fatal("missing incident label")
	}
	snapshot := Snapshot{
		Sources: []Source{
			{Ref: "E1", Kind: "query_incidents", Meta: &SourceMeta{Datasource: "query_incidents", Query: "PRIVATE_QUERY"}},
			{Ref: "E2", Kind: "query_incidents_PRIVATE_TOOL"},
		},
		Blocks: []ResolvedBlock{{Type: "evidence", State: "ok", Data: map[string]any{
			"rows": []map[string]any{{"tool": "query_incidents", "ref": "E1"}, {"tool": "PRIVATE_TOOL", "ref": "E2"}},
		}}},
	}
	for kind := range labels.Evidence.Tools {
		snapshot.Sources = append(snapshot.Sources, Source{Ref: fmt.Sprintf("E%d", len(snapshot.Sources)+1), Kind: kind})
	}
	out := makeVersionExport(pageDetail{Snapshot: snapshot}, time.Now(), "UTC").Snapshot
	for i, source := range snapshot.Sources[2:] {
		if out.Sources[i+2].Kind != source.Kind {
			t.Errorf("lost public source %q", source.Kind)
		}
	}
	rows := list(record(out.Blocks[0].Data)["rows"])
	if out.Sources[0].Meta.Datasource != "query_incidents" || record(rows[0])["tool"] != "query_incidents" ||
		out.Sources[1].Kind != "" || record(rows[1])["tool"] != "" || strings.Contains(exportWire(t, out), "PRIVATE_") {
		t.Fatal("export must preserve the public label without exposing a raw tool or query")
	}
}

func TestVersionExportPreservesGenerationTime(t *testing.T) {
	const stamp = "2026-12-21T08:00:00.123+08:00"
	for _, c := range []struct {
		value any
		want  string
	}{{stamp, stamp}, {"PRIVATE_DATE", ""}, {123, ""}, {nil, ""}} {
		var snapshot Snapshot
		raw := exportWire(t, map[string]any{"header": map[string]any{"generated_at": c.value}})
		if err := json.Unmarshal([]byte(raw), &snapshot); err != nil {
			t.Fatal(err)
		}
		view := makeVersionExport(pageDetail{Snapshot: snapshot}, time.Now(), "UTC")
		if got := string(view.Snapshot.Header.GeneratedAt); got != c.want {
			t.Fatalf("generated_at = %q, want %q", got, c.want)
		}
	}
}

func TestVersionExportOnlyStaticAuthorizedPresentation(t *testing.T) {
	var snapshot Snapshot
	raw := `{
		"timezone":"Asia/Shanghai",
		"header":{
			"title":"Incident [orders](/explore?query=PRIVATE_LINK)","summary":"Inspect rate(PRIVATE_QUERY[2m])",
			"badges":[{"label":"P99","ref":"E1","value":30.5,"unit":"ms","state":"ok","labels":{"token":"PRIVATE_LABEL"},"original_value":"PRIVATE_ORIGINAL"}],
			"recommendations":[{"text":"verify password=PRIVATE_SECRET"}],
			"interpolations":[{"text":"PRIVATE_INTERPOLATION"}],
			"related":[{"kind":"PRIVATE_RELATED","page_id":9876}]
		},
		"blocks":[
			{"type":"chart","key":"rate","title":"Error rate","fold":true,"refs":["E1"],"state":"ok",
			 "title_params":{"metric":"errors","query":"PRIVATE_ARG"},"data":{
				"kind":"line","unit":"%","window":[1000,66000],"axis_units":["%","ms"],
				"coverage":{"observed":[1000,66000],"total":3,"partial":1,"source":"PRIVATE_SOURCE"},
				"explore_url":"/explore?query=PRIVATE_QUERY","binding":{"row_keys":["PRIVATE_HASH"]},
				"threshold":{"label":"Budget","value":10,"unit":"%","state":"ok","original_value":"PRIVATE_RAW"},
				"annotations":[{"at":62000,"label":"Deployment","kind":"deploy","params":{"command":"PRIVATE_COMMAND"}}],
				"series":[{"label":"orders","axis":0,"unit":"%","points":[[1000,0],[60000,null],[66000,32.07]],
				 "labels":{"service":"PRIVATE_RAWLABEL"},"label_params":{"prefix":"P99","password":"PRIVATE_PASSWORD"},
				 "coverage":{"queried":[1000,66000],"observed":[1000,66000],"partial":true},
				 "original_points":[[1,"PRIVATE_POINT"]]}],
				"slices":[{"label":"PRIVATE_WRONG_KIND"}]
			}},
			{"type":"evidence","key":"state","refs":["E1"],"state":"ok","data":{"rows":[
				{"ref":"E1","tool":"query_promql","finding":"Error rate rose","state":"abnormal","summary":"PRIVATE_TOOL_RESULT",
				 "observed_counts":{"series":1,"unlisted":"PRIVATE_COUNT"},"observation":{"state":"ok","value":32.07,"unit":"%","labels":{"user":"PRIVATE_USER"}}}
			]}},
			{"type":"log_excerpt","key":"logs","refs":["E1"],"state":"ok","data":{"total":1,"lines":[
				{"index":0,"line":"visible message password=PRIVATE_LOG_SECRET","service":"orders","host":"PRIVATE_HOST","trace_id":"PRIVATE_TRACE","raw":"PRIVATE_LOG"}
			]}},
			{"type":"action_list","key":"actions","refs":["E1"],"state":"ok","data":{"items":[
				{"kind":"approval","title":"Check service","refs":["E1"],"command":"PRIVATE_ACTION","request_id":9876,"path":"PRIVATE_PATH"}
			]}},
			{"type":"future_block","key":"unknown","state":"ok","data":{"items":[{"label":"PRIVATE_FUTURE"}]}},
			{"type":"text","key":"denied","refs":["E2"],"state":"ok","data":{"body":"PRIVATE_INVISIBLE"}}
		],
		"sources":[
			{"ref":"E1","kind":"query_promql","min_role":"admin","owner_id":9876,"source_id":9876,"source_type":"conversation","step_id":9876,
			 "meta":{"title":"PRIVATE_META","query":"rate(PRIVATE_QUERY[2m])","datasource":"prometheus","kind":"PRIVATE_KIND",
			 "step_seconds":60,"samples":3,"captured_at":"2026-12-21T02:00:00Z","window_start":"2026-12-21T01:59:00Z","window_end":"2026-12-21T02:00:00Z"}},
			{"ref":"E2","kind":"get_trace","meta":{"query":"PRIVATE_FORBIDDEN"}}
		]
	}`
	if err := json.Unmarshal([]byte(raw), &snapshot); err != nil {
		t.Fatal(err)
	}
	var page pageDetail
	page.filterVersion(snapshot, []string{"E1"})
	page.Snapshot.Warnings = []Issue{{At: "PRIVATE_LOCATION", Code: "data_missing", Hint: "PRIVATE_WARNING"}}
	before := exportWire(t, page.Snapshot)
	out := makeVersionExport(page, time.Now(), "Europe/London")
	wire := exportWire(t, out)
	for _, forbidden := range []string{"PRIVATE_", "9876", "admin", "E2", "/explore", "original_points", "interpolations", "binding", "command", "request_id"} {
		if strings.Contains(wire, forbidden) {
			t.Errorf("export contains %q", forbidden)
		}
	}
	for _, visible := range []string{"Incident orders", "Error rate rose", "visible message", "Check service", "data_missing", "Budget", "Deployment", "P99", "30.5", "32.07", "prometheus"} {
		if !strings.Contains(wire, visible) {
			t.Errorf("missing public output %q", visible)
		}
	}
	if !out.Partial || out.Timezone != "Asia/Shanghai" || out.Snapshot.Timezone != out.Timezone ||
		len(out.Snapshot.Sources) != 1 || out.Snapshot.Sources[0].Ref != "E1" || out.Snapshot.Sources[0].Meta.Samples != 3 ||
		len(out.Snapshot.Blocks) != 5 || out.Snapshot.Blocks[0].Fold || out.Snapshot.Blocks[4].State != "missing" {
		t.Fatalf("wrong export metadata: %s", wire)
	}
	line := record(list(record(out.Snapshot.Blocks[0].Data)["series"])[0])
	if got := exportWire(t, line["points"]); got != "[[1000,0],[60000,null],[66000,32.07]]" ||
		line["unit"] != "%" || record(line["coverage"])["partial"] != true {
		t.Fatalf("lost values or coverage: %s", exportWire(t, line))
	}
	out.Snapshot.Sources[0].Meta.Samples = 99
	out.Snapshot.Header.Badges[0].Value = "changed"
	out.Snapshot.Blocks[0].Refs[0] = "E9"
	list(list(line["points"])[0])[1] = 123
	if exportWire(t, page.Snapshot) != before {
		t.Fatal("export data aliases or mutates the fixed snapshot")
	}
}

func TestVersionExportTableVisibleCellsAndNoClipping(t *testing.T) {
	long := strings.Repeat("吞吐量", 450)
	columns := []Column{{Key: "name"}, {Key: "value"}, {Key: "nested"}, {Key: "c4", Label: "API key"}, {Key: "query"}}
	rows := []map[string]any{
		{"name": long, "value": json.Number("9007199254740993"), "hidden": "PRIVATE_RAW", "nested": map[string]any{"value": "PRIVATE_NESTED"}, "c4": "PRIVATE_KEY", "query": "PRIVATE_QUERY"},
		{"name": "orders", "value": nil, "nested": []string{"PRIVATE_ARRAY"}},
		{"name": "password", "value": "PRIVATE_CELL"},
	}
	page := pageDetail{Snapshot: Snapshot{Blocks: []ResolvedBlock{
		{Type: "table", State: "ok", Data: map[string]any{"columns": columns, "rows": rows, "total": 3, "metadata": "PRIVATE_META"}},
		{Type: "table", State: "ok", Data: map[string]any{"rows": rows}},
		{Type: "table", State: "ok", Truncated: true, Data: map[string]any{"columns": []Column{{Key: "name"}}, "rows": rows}},
	}}}
	out := makeVersionExport(page, time.Now(), "")
	wire := exportWire(t, out)
	if strings.Contains(wire, "PRIVATE_") || !strings.Contains(wire, long) || !strings.Contains(wire, "9007199254740993") || out.Timezone != "UTC" {
		t.Fatal("table export included private fields, clipped a cell, or rounded its value")
	}
	projected := record(out.Snapshot.Blocks[0].Data)
	if len(list(projected["columns"])) != 3 || len(list(projected["rows"])) != 3 || !out.Snapshot.Blocks[0].Truncated ||
		!out.Snapshot.Blocks[2].Truncated || len(record(list(record(out.Snapshot.Blocks[1].Data)["rows"])[0])) != 0 {
		t.Fatalf("lost column, truncation or row information: %s", wire)
	}
}

func TestVersionExportPrivateAliasesAndPairs(t *testing.T) {
	var snapshot Snapshot
	if err := json.Unmarshal([]byte(`{"sources":[{"ref":"E7","kind":"query_promql"}],"blocks":[
		{"type":"table","key":"aliases","state":"ok","refs":["E7"],"data":{
			"columns":[{"key":"c1","label":"Service"},{"key":"c2","label":"Query "},{"key":"c3","label":" Arguments"},
				{"key":"c4","label":" SQL "},{"key":"c5","label":"Command "},{"key":"c6","label":"API Key"},
				{"key":"client_secret"},{"key":"access_token"},{"key":"cookie"},{"key":"query_latency_ms","label":" SQL latency "},{"key":"role"}],
			"rows":[{"c1":"token-service","c2":"QAZ101","c3":"QAZ102","c4":"QAZ103","c5":"QAZ104","c6":"QAZ201",
				"client_secret":"QAZ202","access_token":"QAZ203","cookie":"QAZ204","query_latency_ms":0,"role":"viewer"}],
			"binding":{"tool":"QAZ401"},"figure":{"component":"KeyValue","items":[{"value":"QAZ402"}]}}},
		{"type":"table","key":"pairs","state":"ok","data":{
			"columns":[{"key":"c1","label":"label"},{"key":"c2","label":"value"}],"figure":{"component":"KeyValue"},
			"rows":[{"c1":"token","c2":"QAZ301"},{"c1":"Query ","c2":"QAZ302"},{"c1":"client_secret","c2":"QAZ303"},
				{"c1":"SQL latency","c2":24.019},{"c1":"Service","c2":"token-service"}]}},
		{"type":"table","key":"named","state":"ok","data":{
			"columns":[{"key":"c1","label":" Name "},{"key":"c2","label":"VALUE"}],
			"rows":[{"c1":"\u3000sql\u3000","c2":"QAZ304"},{"c1":"Query latency","c2":false}]}},
		{"type":"kv","key":"typed","state":"ok","data":{"pairs":[{"key":" args ","text":"QAZ305"},
			{"key":"Timing","field":{"label":" Query ","value":"QAZ306"}},{"key":"SQL latency","text":"34 ms"}]}}
	]}`), &snapshot); err != nil {
		t.Fatal(err)
	}
	before := exportWire(t, snapshot)
	out := makeVersionExport(pageDetail{Snapshot: snapshot}, time.Now(), "UTC")
	b := out.Snapshot.Blocks
	wire := exportWire(t, out)
	if strings.Contains(wire, "QAZ") || strings.Contains(wire, "binding") || len(b) != 4 {
		t.Fatalf("private export payload: %s", wire)
	}
	if got := exportWire(t, record(b[0].Data)["columns"]); got != `[{"key":"c1","label":"Service"},{"key":"query_latency_ms","label":" SQL latency "},{"key":"role"}]` {
		t.Fatalf("public columns changed: %s", got)
	}
	for i, block := range b {
		if !block.Truncated || record(block.Data)["figure"] != nil {
			t.Errorf("block %d did not signal unavailable fields or retained its figure", i)
		}
	}
	for _, want := range []string{`"refs":["E7"]`, `"role":"viewer"`, `"query_latency_ms":0`, `"c2":false`,
		`"c1":"SQL latency","c2":24.019`, `"c1":"Service","c2":"token-service"`, `"text":"34 ms"`} {
		if !strings.Contains(wire, want) {
			t.Errorf("lost public data %s", want)
		}
	}
	if before != exportWire(t, snapshot) {
		t.Fatal("export changed the saved snapshot")
	}
}

func TestVersionExportLocalizedNameValuePairs(t *testing.T) {
	for _, labels := range [][2]string{{"名称", "值"}, {" 名稱 ", " 數值 "}, {"键", "数值"}, {"鍵", "值"}, {"标签", "Value"}, {"標籤", "值"}} {
		data := map[string]any{
			"columns": []Column{{Key: "c1", Label: labels[0]}, {Key: "c2", Label: labels[1]}},
			"rows":    []map[string]any{{"c1": "密鑰", "c2": "PRIVATE_VALUE"}, {"c1": "延迟", "c2": 0}},
		}
		page := pageDetail{Snapshot: Snapshot{Blocks: []ResolvedBlock{{Type: "table", State: "ok", Data: data}}}}
		got := makeVersionExport(page, time.Now(), "UTC").Snapshot.Blocks[0]
		wire := exportWire(t, got)
		if !got.Truncated || strings.Contains(wire, "PRIVATE_VALUE") || !strings.Contains(wire, `"c2":0`) {
			t.Errorf("invalid localized name/value export: %s", wire)
		}
	}
}

func TestFrozenDistributionPreservesOpenBucket(t *testing.T) {
	data := map[string]any{
		"columns": []Column{{Key: "c1", Label: "points"}, {Key: "c2", Label: "unit"}, {Key: "c3", Label: "upper_ms"}},
		"rows":    []map[string]any{{"c1": "[[1000,0],[2000,null]]", "c2": "requests", "c3": nil}},
		"figure": map[string]any{"component": "OpsView", "operation": map[string]any{
			"kind": "distribution", "tool": "query_apm", "ref": "E2", "captured_at": "2026-12-21T09:00:00Z",
			"items": []map[string]any{{"points": [][]any{{1000, 0}, {2000, nil}}, "unit": "requests", "upper_ms": nil}},
		}},
	}
	page := pageDetail{Snapshot: Snapshot{Blocks: []ResolvedBlock{{Type: "table", State: "ok", Data: data}}}}
	for _, projection := range []any{visibleTableData(data), makeVersionExport(page, time.Now(), "UTC").Snapshot.Blocks[0].Data} {
		wire := exportWire(t, record(projection)["figure"])
		if !strings.Contains(wire, `"upper_ms":null`) || !strings.Contains(wire, `"points":[[1000,0],[2000,null]]`) {
			t.Errorf("lost open bucket, zero, or missing sample: %s", wire)
		}
	}
	delete(data["rows"].([]map[string]any)[0], "c3")
	if visibleTableData(data)["figure"] != nil {
		t.Fatal("an omitted cell cannot stand for a verified open bucket")
	}
}

func TestVersionExportFrozenFiguresOnlyWithMatchingTable(t *testing.T) {
	graph := map[string]any{
		"component": "Topology", "direction": "LR", "unknown": "PRIVATE_FIGURE",
		"nodes": []map[string]any{{"id": "a", "label": "orders", "kind": "service", "extra": "PRIVATE_NODE"}, {"id": "b", "label": "payment"}},
		"edges": []map[string]any{{"from": "a", "to": "b", "label": "calls", "dashed": true, "query": "PRIVATE_EDGE"}},
	}
	table := func(labels []string, rows []map[string]any, figure map[string]any) ResolvedBlock {
		var columns []Column
		for i, label := range labels {
			columns = append(columns, Column{Key: fmt.Sprintf("c%d", i+1), Label: label})
		}
		return ResolvedBlock{Type: "table", State: "ok", Data: map[string]any{"columns": columns, "rows": rows, "total": len(rows), "figure": figure}}
	}
	labels := []string{"type", "id", "label", "from", "to", "details"}
	rows := []map[string]any{{"c1": "node", "c2": "a", "c3": "orders", "c6": "kind=service · hidden=PRIVATE_DETAIL"}, {"c1": "node", "c2": "b", "c3": "payment"}, {"c1": "edge", "c3": "calls", "c4": "a", "c5": "b", "c6": "orders → payment · dashed=true"}}
	op := map[string]any{"component": "OpsView", "operation": map[string]any{
		"kind": "matrix", "tool": "get_service_overview", "ref": "E9", "captured_at": "2026-12-21T00:00:00Z", "trace_id": "PRIVATE_TRACE",
		"items": []map[string]any{{"name": "orders", "error_rate": 0.3207, "rps": 12, "status": "ok", "namespace": "prod", "instances": 2, "token": "PRIVATE_TOKEN", "environment": "PRIVATE_NOT_A_COLUMN"}},
	}}
	ops := table([]string{"name", "status", "error_rate", "rps", "namespace", "details"}, []map[string]any{
		{"c1": "orders", "c2": "ok", "c3": 0.3207, "c4": 12, "c5": "prod", "c6": "instances=2 · token=PRIVATE_DETAIL"},
	}, op)
	page := pageDetail{Snapshot: Snapshot{Blocks: []ResolvedBlock{table(labels, rows, graph), table(labels, rows[:1], graph), ops}}}
	before := exportWire(t, page.Snapshot)
	out := makeVersionExport(page, time.Now(), "UTC")
	if wire := exportWire(t, out); strings.Contains(wire, "PRIVATE_") || !strings.Contains(wire, "instances=2") || !strings.Contains(wire, "0.3207") {
		t.Fatalf("unexpected data in frozen figure: %s", wire)
	}
	for i, want := range []string{"Topology", "", "OpsView"} {
		block := out.Snapshot.Blocks[i]
		figure := record(record(block.Data)["figure"])
		if str(figure["component"]) != want || block.Truncated != (want == "") {
			t.Fatalf("invalid figure or truncation at %d: %s", i, exportWire(t, block))
		}
	}
	if before != exportWire(t, page.Snapshot) {
		t.Fatal("safety projection changed the underlying graph")
	}
}

func TestVersionExportRejectsHiddenOrMismatchedFigureData(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"invalid operation", `{"columns":[{"key":"c1","label":"service"},{"key":"c2","label":"details"}],"rows":[{"c1":"masked","c2":"trace_id=PRIVATE_RAW"}],"figure":{"component":"OpsView","operation":{"kind":"unsupported","items":[{"name":"PRIVATE_OLD"}]}}}`},
		{"mismatched operation", `{"columns":[{"key":"c1","label":"name"},{"key":"c2","label":"status"}],"rows":[{"c1":"masked","c2":"ok"}],"figure":{"component":"OpsView","operation":{"kind":"matrix","tool":"get_service_overview","ref":"E1","captured_at":"2026-12-21T00:00:00Z","items":[{"name":"PRIVATE_OLD","status":"ok"}]}}}`},
		{"hidden graph details", `{"columns":[{"key":"c1","label":"type"},{"key":"c2","label":"id"},{"key":"c3","label":"label"},{"key":"c4","label":"from"},{"key":"c5","label":"to"},{"key":"c6","label":"details"}],"rows":[{"c1":"node","c2":"A","c3":"masked","c6":"status=ok"}],"figure":{"component":"Diagram","nodes":[{"id":"A","label":"masked","status":"ok","sub":"PRIVATE_OLD"}],"edges":[]}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			page := pageDetail{Snapshot: Snapshot{Blocks: []ResolvedBlock{{Type: "table", State: "ok", Data: json.RawMessage(tc.raw)}}}}
			out := makeVersionExport(page, time.Now(), "UTC")
			wire := exportWire(t, out)
			if !strings.Contains(wire, "masked") || strings.Contains(wire, "PRIVATE_") || !out.Snapshot.Blocks[0].Truncated || record(out.Snapshot.Blocks[0].Data)["figure"] != nil {
				t.Fatalf("unsafe or missing table fallback: %s", wire)
			}
		})
	}
}

func TestVersionExportRetainsFrozenOperationGapsAndPublicIdentity(t *testing.T) {
	samples := []any{[]any{"2026-12-21T00:00:00Z", 2}, []any{"2026-12-21T00:01:00Z", nil}, []any{"2026-12-21T00:02:00Z", 4}}
	labels := map[string]string{"service": "backup", "cluster": "west", "private": "PRIVATE_LABEL"}
	op := map[string]any{
		"kind": "resources", "tool": "query_promql", "ref": "E1", "unit": "ms", "captured_at": "2026-12-21T00:03:00Z", "partial": true,
		"items": []map[string]any{{"last": 4, "samples": samples, "labels": labels}},
	}
	tbl := map[string]any{
		"columns": []Column{{Key: "c1", Label: "labels"}, {Key: "c2", Label: "last"}, {Key: "c3", Label: "samples"}},
		"rows":    []map[string]any{{"c1": exportWire(t, labels), "c2": 4, "c3": exportWire(t, samples)}},
		"figure":  map[string]any{"component": "OpsView", "operation": op},
	}
	s := Snapshot{Sources: []Source{{Ref: "E1", Kind: "query_promql", Meta: &SourceMeta{Query: "up"}}}, Blocks: []ResolvedBlock{{Type: "table", State: "ok", Data: tbl, Truncated: true}}}
	out := makeVersionExport(pageDetail{Snapshot: s}, time.Now(), "UTC")
	wire := exportWire(t, out)
	if strings.Contains(wire, "PRIVATE_") || !strings.Contains(wire, "backup") || !strings.Contains(wire, "west") || !strings.Contains(wire, exportWire(t, samples)) ||
		!strings.Contains(wire, "OpsView") || !out.Snapshot.Blocks[0].Truncated {
		t.Fatalf("incomplete or unsafe operation: %s", wire)
	}
}

func TestVersionExportNestedBlockPayloads(t *testing.T) {
	for _, tc := range []struct{ kind, data, visible string }{
		{"stats", `{"items":[{"ref":"E1","label":"Orders","unit":"ms","value":16,"original_value":{"raw":"PRIVATE_CELL"},"compare":{"kind":"baseline","ref":"E1","value":12,"unit":"ms","params":{"raw":"PRIVATE_ARG"}}},{"label":"password","value":"PRIVATE_CREDENTIAL"}]}`, "baseline"},
		{"comparison", `{"items":[{"before":{"label":"Prior","value":0},"after":{"label":"Now","value":2,"labels":{"role":"PRIVATE_ROLE"}},"command":"PRIVATE_COMMAND"}]}`, "Prior"},
		{"kv", `{"pairs":[{"key":"Owner","text":"Operations"},{"key":"API key","text":"PRIVATE_VALUE"},{"key":"Nested","field":{"value":{"id":"PRIVATE_CELL"}}}]}`, "Operations"},
		{"checklist", `{"items":[{"result":"unknown","text":"Review alerts","label_params":{"args":"PRIVATE_ARGS"},"refs":["E1","PRIVATE_REF"]}]}`, "Review alerts"},
		{"ranking", `{"items":[{"object":"gateway","supports":[{"text":"Timed out","query":"PRIVATE_QUERY","trace_ids":["PRIVATE_ID"]}],"against":["all healthy"],"ranks":{"log":1,"hidden":"PRIVATE_RANK"},"rca_messages":{"tool":"PRIVATE_TOOL"}}]}`, "Timed out"},
		{"topology", `{"center":"api","nodes":[{"id":"api","name":"Catalog","presence":{"private":"PRIVATE_PRESENCE"}}],"path":"/topology?node=PRIVATE_LINK"}`, "Catalog"},
		{"waterfall", `{"pick":"spans","trace_id":"PRIVATE_ID","rows":[{"service":"Payments","attributes":{"private":"PRIVATE_ATTRIBUTE"},"status_message":"PRIVATE_STATUS","operation":"read"}]}`, "Payments"},
		{"timeline", `{"events":[{"at":1234,"kind":"deploy","label":"Restart","label_params":{"params":{"raw":"PRIVATE_PARAMS"}},"log":"PRIVATE_LOG"}]}`, "Restart"},
		{"scorecard", `{"score":75,"dimensions":[{"key":"hosts","unknown":2,"meta":{"secret":"PRIVATE_SECRET"}}],"coverage":{"passed":3,"trace":"PRIVATE_TRACE"}}`, "hosts"},
		{"callout", `{"points":["Urgent","/explore?query=PRIVATE_URL",{"nested":"PRIVATE_NESTED"}],"tone":"warn"}`, "Urgent"},
		{"chart", `{"kind":"bar","categories":[{"label":"west","value":5,"labels":{"token":"PRIVATE_LABEL"}}],"highlight":{"ids":["west","PRIVATE_ID"],"text":"Marked","query":"PRIVATE_QUERY"}}`, "Marked"},
		{"text", `{"body":"Raw call {\"query\":\"PRIVATE_JSON\"}","args":"PRIVATE_ARGS"}`, "[REDACTED]"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			page := pageDetail{Snapshot: Snapshot{Blocks: []ResolvedBlock{{Type: tc.kind, State: "ok", Refs: []string{"E1"}, Data: json.RawMessage(tc.data)}}}}
			got := exportWire(t, makeVersionExport(page, time.Now(), "UTC"))
			if strings.Contains(got, "PRIVATE_") || !strings.Contains(got, tc.visible) {
				t.Fatalf("unexpected export %s", got)
			}
		})
	}
}

func TestVersionExportEvidenceNumbersDoNotMergeDisplaySources(t *testing.T) {
	var snapshot Snapshot
	for i, ref := range []string{"E1", "E1", "m12:E1", "E9 PRIVATE_TITLE", "display:PRIVATE_SOURCE", "E0"} {
		source := fmt.Sprintf("display:ui-%d", i)
		snapshot.Sources = append(snapshot.Sources, Source{Kind: "show_ui", Ref: source, Meta: &SourceMeta{Title: "PRIVATE_OLD_TITLE [E9]"}})
		snapshot.Blocks = append(snapshot.Blocks, ResolvedBlock{Type: "chart", State: "ok", Refs: []string{source}, Data: map[string]any{
			"kind": "bar", "binding": map[string]any{"ref": ref, "inputs": "PRIVATE_ARGS", "row_keys": []string{"PRIVATE_HASH"}},
			"categories": []map[string]any{{"label": "orders", "value": 10}},
		}})
	}
	out := makeVersionExport(pageDetail{Snapshot: snapshot}, time.Now(), "UTC")
	if wire := exportWire(t, out); strings.Contains(wire, "PRIVATE_") || strings.Contains(wire, "binding") {
		t.Fatal("private source information crossed export boundary")
	}
	for i, expected := range []string{"E1", "E1", "m12:E1", "", "", ""} {
		source := out.Snapshot.Sources[i]
		if source.Meta.Title != expected || source.Ref != snapshot.Sources[i].Ref || out.Snapshot.Blocks[i].Refs[0] != source.Ref {
			t.Fatalf("incorrect source association at %d: %+v", i, source)
		}
	}
}

func TestVersionExportFrozenProvenance(t *testing.T) {
	s := Snapshot{}
	for i, p := range []*FigureProvenance{
		{Origin: "model", Verification: "unverified", OriginalCount: 10, DisplayedCount: 8},
		{Origin: "source", Verification: "verified", OriginalCount: 10, DisplayedCount: 10, EvidenceRef: "m42:E4"},
		{Origin: "source", Verification: "verified", EvidenceRef: "PRIVATE_BAD_REF"},
		{Origin: "model", Verification: "verified", EvidenceRef: "E4"},
		{Origin: "PRIVATE_ORIGIN", Verification: "PRIVATE_STATE"},
		nil,
	} {
		ref := fmt.Sprintf("display:ui-%d", i)
		s.Sources = append(s.Sources, Source{Ref: ref, Kind: "show_ui", Meta: &SourceMeta{
			Provenance: p, Query: "PRIVATE_QUERY", Title: "PRIVATE_TITLE",
		}})
		s.Blocks = append(s.Blocks, ResolvedBlock{Type: "chart", State: "ok", Refs: []string{ref}, Truncated: i == 0, Data: map[string]any{
			"kind": "bar", "categories": []map[string]any{{"label": "api", "value": 7}},
			"binding": map[string]any{"ref": "E4", "row_keys": []string{"PRIVATE_HASH"}},
		}})
	}
	view := makeVersionExport(pageDetail{Snapshot: s}, time.Now(), "UTC").Snapshot
	if wire := exportWire(t, view); strings.Contains(wire, "PRIVATE_") || !view.Blocks[0].Truncated {
		t.Fatalf("export changed scope or exposed private metadata: %s", wire)
	}
	for i, src := range view.Sources {
		p := src.Meta.Provenance
		if i < 2 && (p == nil || *p != *s.Sources[i].Meta.Provenance) || i >= 2 && p != nil {
			t.Fatalf("incorrect verification for source %d: %+v", i, p)
		}
	}
	if view.Sources[0].Meta.Title != "" || view.Sources[1].Meta.Title != "m42:E4" || view.Sources[2].Meta.Title != "" || view.Sources[5].Meta.Title != "E4" {
		t.Fatal("confused old public references with verified evidence")
	}
}

func TestVersionExportNeverRebucketsOrBridgesMissingSamples(t *testing.T) {
	values := make([][]any, 1203)
	for i := range values {
		values[i] = []any{int64(1700000000000 + i*30000), i}
	}
	values[500][1] = nil
	values[700][1] = map[string]any{"raw": "PRIVATE_SAMPLE"}
	values[999] = append(values[999], map[string]any{"args": "PRIVATE_POINT"})
	src := map[string]any{"kind": "area", "series": []map[string]any{{"unit": "ms", "points": values}}}
	page := pageDetail{Snapshot: Snapshot{Blocks: []ResolvedBlock{{Type: "chart", State: "ok", Data: src}}}}
	b := makeVersionExport(page, time.Now(), "UTC").Snapshot.Blocks[0]
	series := record(list(record(b.Data)["series"])[0])
	points := list(series["points"])
	if !b.Truncated || len(points) != len(values) || list(points[500])[1] != nil || list(points[700])[1] != nil ||
		exportWire(t, points[999]) != exportWire(t, values[999][:2]) || exportWire(t, points[1202]) != exportWire(t, values[1202]) ||
		strings.Contains(exportWire(t, points), "PRIVATE_") {
		t.Fatal("time series lost its original spacing, values, missing markers, or omission warning")
	}
}
