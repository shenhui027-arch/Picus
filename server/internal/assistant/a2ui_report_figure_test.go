package assistant

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/genui"
	"picus/internal/pages"
)

func TestFrozenGraphsAndStatsRoundTrip(t *testing.T) {
	const args = `{"components":[
  {"id":"root","component":"Column","children":["arch","top","stat","live"]},
  {"id":"arch","component":"Diagram","direction":"TB","nodes":[{"id":"a","label":"entry","group":"edge"},{"id":"b","label":"store","kind":"database"}],"edges":[{"from":"a","to":"b","dashed":true,"label":"write"}]},
  {"id":"top","component":"Topology","nodes":[{"id":"cache","label":"cache"}],"edges":[]},
  {"id":"stat","component":"Stat","label":"Errors","value":{"@path":"/count"},"hint":"HIDDEN_HINT","unit":"%"},
  {"id":"live","component":"Topology","focus":"live-service","depth":2}],
  "data":{"count":0,"internal":"HIDDEN_DATA"}}`
	panel := finalUIPanels([]agent.Step{{ID: 8, Kind: agent.StepTool, Name: showUITool, Status: agent.StepOK,
		StartedAt: time.Unix(1700000000, 0), Arguments: json.RawMessage(args)}})[0]
	panel.prepareReport()
	doc := pages.Document{Header: pages.Header{Title: "Review"}}
	sources := map[string]pages.Source{}
	p := pageRefs{user: auth.User{ID: 9, Role: "viewer"}, conversation: 3, panels: []uiPanel{panel}}
	if issue := p.appendFigures(&doc, sources); issue != nil {
		t.Fatal(issue)
	}
	snapshot, err := pages.Resolve(doc, "en", sources)
	if err != nil || len(snapshot.Blocks) != 4 {
		t.Fatalf("resolve: %v %+v", err, snapshot.Blocks)
	}
	raw, err := json.Marshal(snapshot)
	if err != nil || strings.Contains(string(raw), "HIDDEN_") {
		t.Fatal("backing data or non-display fields escaped into report")
	}
	var restored pages.Snapshot
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	graph := restored.Blocks[0].Data.(map[string]any)
	figure := graph["figure"].(map[string]any)
	edge := graph["rows"].([]any)[2].(map[string]any)
	if figure["component"] != "Diagram" || figure["direction"] != "TB" || edge["c1"] != "edge" ||
		edge["c4"] != "a" || edge["c5"] != "b" || edge["c6"] != "entry → store · dashed=true" {
		t.Fatalf("graph or edge identity changed: %v", graph)
	}
	top := restored.Blocks[1].Data.(map[string]any)["figure"].(map[string]any)
	if top["component"] != "Topology" || len(top["edges"].([]any)) != 0 {
		t.Fatalf("static topology changed: %v", top)
	}
	stat := restored.Blocks[2].Data.(map[string]any)["rows"].([]any)[0].(map[string]any)
	if stat["c2"] != 0.0 || stat["c3"] != "%" || restored.Blocks[3].State != "missing" || restored.Blocks[3].Data != nil {
		t.Fatalf("lost zero or acquired live data: %v %+v", stat, restored.Blocks[3])
	}
	for _, invalid := range []string{
		`"nodes":[{"id":"n","label":"A"}]`,
		`"nodes":[{"id":"n","label":"A"}],"edges":[],"focus":"A"`,
		`"nodes":[{"id":"n","label":"A"}],"edges":[{"from":"n","to":"unknown"}]`,
		`"nodes":[{"id":"n","label":"A","secret":"HIDDEN"}],"edges":[]`,
	} {
		if _, issues := checkShowUI(json.RawMessage(`{"components":[{"id":"root","component":"Topology",` + invalid + `}]}`)); len(issues) == 0 {
			t.Fatalf("accepted invalid static topology: %s", invalid)
		}
	}
}

func TestFrozenBindingOrderAndScope(t *testing.T) {
	b := genui.Binding{Ref: "E7", Tool: "get_service_overview", Metric: "rps", Filter: map[string]string{"env": "PRIVATE_ENV"},
		RowKeys: []string{"PRIVATE_A", "PRIVATE_B"}}
	items := []any{map[string]any{"label": "API"}, map[string]any{"label": "DB"}}
	c := map[string]any{"component": "BarList", "items": items}
	full := reportBinding(b, c, map[string]any{"categories": []figureValue{{Label: "API"}, {Label: "DB"}}})
	limited := reportBinding(b, c, map[string]any{"categories": []figureValue{{Label: "DB"}}})
	raw, _ := json.Marshal(limited)
	if strings.Contains(string(raw), "PRIVATE_") || limited["filtered"] != true ||
		len(limited["row_keys"].([]string)) != 1 || limited["row_keys"].([]string)[0] != full["row_keys"].([]string)[1] {
		t.Fatalf("displayed order or privacy changed: %s", raw)
	}
	items[1] = items[0]
	if bad := reportBinding(b, c, map[string]any{"categories": []figureValue{{Label: "API"}}}); bad["row_keys"] != nil {
		t.Fatal("ambiguous labels inherited row identities")
	}
	labels := map[string]string{"service": "checkout"}
	if reportSeriesIdentity(labels) != "" {
		t.Fatal("short service name linked across environments")
	}
	labels["cluster"] = "east"
	id := reportSeriesIdentity(labels)
	labels["__name__"] = "errors"
	if len(id) != 64 || reportSeriesIdentity(labels) != id {
		t.Fatal("identity changed across metrics of the same object")
	}
	labels["cluster"] = "west"
	if reportSeriesIdentity(labels) == id {
		t.Fatal("identity crossed cluster boundary")
	}
}

func TestFrozenOperationPreservesAllVisibleRows(t *testing.T) {
	const args = `{"components":[{"id":"root","component":"OpsView","source":"E4","kind":"trace"}]}`
	var spans []map[string]any
	for i := range 24 {
		spans = append(spans, map[string]any{"service": "api", "operation": fmt.Sprintf("read-%d", i),
			"offset_ms": i, "duration_ms": 0, "span_id": fmt.Sprint(i), "parent_id": "p", "status": "ok", "hidden": "PRIVATE"})
	}
	op, _ := json.Marshal(genui.Operation{Kind: "trace", Tool: "get_trace", Ref: "E4", Captured: time.Unix(1700000000, 0), TraceID: "PRIVATE_TRACE", Items: spans})
	presentation, _ := json.Marshal(uiPresentation{Version: genui.PresentationVersion, uiBindings: uiBindings{
		Operations: map[string]json.RawMessage{"root": op}, Bindings: map[string]genui.Binding{"root": {Tool: "get_trace", Ref: "E4"}},
	}})
	panel := finalUIPanels([]agent.Step{{ID: 9, Kind: agent.StepTool, Name: showUITool, Status: agent.StepOK,
		Arguments: json.RawMessage(args), Presentation: presentation}})[0]
	panel.prepareReport()
	var doc pages.Document
	doc.Header.Title = "Review"
	sources := map[string]pages.Source{}
	p := pageRefs{user: auth.User{ID: 9, Role: "viewer"}, conversation: 3, panels: []uiPanel{panel}}
	if issue := p.appendFigures(&doc, sources); issue != nil {
		t.Fatal(issue)
	}
	snap, err := pages.Resolve(doc, "en", sources)
	if err != nil || len(snap.Blocks) != 1 || snap.Blocks[0].Truncated {
		t.Fatalf("dropped operations: %v %+v", err, snap.Blocks)
	}
	view := snap.Blocks[0].Data.(map[string]any)
	original := view["figure"].(map[string]any)["operation"].(genui.Operation)
	wire, _ := json.Marshal(snap)
	if len(original.Items) != len(spans) || len(view["rows"].([]map[string]any)) != len(spans) ||
		original.Items[23]["operation"] != "read-23" || strings.Contains(string(wire), "PRIVATE") {
		t.Fatalf("operation re-projection failed: %s", wire)
	}
	doc.Blocks[0].Columns = doc.Blocks[0].Columns[:1]
	snap, err = pages.Resolve(doc, "en", sources)
	if err != nil {
		t.Fatal(err)
	}
	wire, _ = json.Marshal(snap.Blocks[0].Data)
	if strings.Contains(string(wire), "read-23") || strings.Contains(string(wire), "figure") || strings.Contains(string(wire), "binding") {
		t.Fatalf("column restriction leaked a figure: %s", wire)
	}
}
