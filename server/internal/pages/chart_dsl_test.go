package pages

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestChartDSLWhitelist(t *testing.T) {
	for _, extra := range []string{
		`"option":{"series":[]}`, `"xAxis":{}`, `"tooltip":{"formatter":"function(){}"}`,
		`"series":[{"by":"pod","formatter":"x"}]`, `"highlight":{"ids":["api"],"formatter":"x"}`,
		`"threshold_ref":{"ref":"E2","pick":"value","of":{"ref":"E3","pick":"value"}}`,
	} {
		t.Run(extra, func(t *testing.T) {
			raw := `{"header":{"title":"用量"},"blocks":[{"type":"chart","kind":"bar","ref":"E5","pick":"vector.topk",` + extra + `}]}`
			var d Document
			err := json.Unmarshal([]byte(raw), &d)
			if err == nil {
				_, err = Validate(d, "zh-CN")
			}
			if err == nil || !strings.Contains(err.Error(), "schema_invalid") {
				t.Fatalf("accepted %s: %v", extra, err)
			}
		})
	}
}

func TestChartDSLResolvesPromQLAndRegisteredTable(t *testing.T) {
	var d Document
	if err := json.Unmarshal([]byte(`{
		"header":{"title":"用量"},
		"blocks":[
			{"type":"chart","kind":"line","ref":"m42:E1","pick":"series","series":[{"by":"pod"}],"unit":"KiB"},
			{"type":"chart","kind":"bar","ref":"E2","pick":"rows","series":[{"by":"status"}],"stack":true},
			{"type":"chart","kind":"line","ref":"E2","pick":"rows","series":[{"by":"host"}]}
		]}`), &d); err != nil {
		t.Fatal(err)
	}
	src := map[string]Source{
		"m42:E1": {Kind: "query_promql", MinRole: "viewer", SourceType: "conversation", SourceID: 1,
			Result: json.RawMessage(`{"mode":"range","series":[{"labels":{"pod":"api"},"unit":"bytes","samples":[[1763956800000,2048],[1763956860000,null],[1763956920000,4096]]}]}`)},
		"E2": {Kind: "platform", MinRole: "viewer", Result: json.RawMessage(`{"rows":[
			{"label":"api","status":"fail","host":"h1","at":"2025-11-24T04:00:00Z","value":7,"unit":"count"},
			{"label":"api","status":"pass","host":"h1","at":"2025-11-24T04:01:00Z","value":3,"unit":"count"}]}`)},
	}
	out, err := Resolve(d, "zh-CN", src)
	if err != nil {
		t.Fatal(err)
	}
	wants := [][]string{
		{`"label":"api"`, `"points":[[1763956800000,2],[1763956860000,null],[1763956920000,4]]`, `"original_unit":"bytes"`},
		{`"stack":true`, `"series":"fail"`, `"series":"pass"`, `"value":7`},
		{`"label":"h1"`, `"points":[[1763956800000,7],[1763956860000,3]]`},
	}
	for i, block := range out.Blocks {
		wire, _ := json.Marshal(block.Data)
		for _, want := range wants[i] {
			if block.State != "ok" || !strings.Contains(string(wire), want) {
				t.Fatalf("block %d: want %s in %s (state=%s)", i, want, wire, block.State)
			}
		}
	}
	wire, _ := json.Marshal(out)
	if strings.Contains(string(wire), `"samples"`) || !strings.Contains(string(wire), `"ref":"m42:E1"`) {
		t.Fatalf("snapshot did not freeze the projected result: %s", wire)
	}
}

func TestTemplateDraftUsesBoundSources(t *testing.T) {
	d, issues := DecodeDraft(json.RawMessage(`{"template_key":"service-error-spike","bindings":{
		"scope":"E1","error_rate":"m2:E17","qps":"E3","error_groups":"E4"}}`))
	if len(issues) != 0 {
		t.Fatal(issues)
	}
	rangeResult := json.RawMessage(`{"mode":"range","series":[{"labels":{"pod":"api"},"last":7,"samples":[[1763956800000,7]]}]}`)
	src := map[string]Source{
		"E1":     {Kind: "platform", MinRole: "viewer", Result: json.RawMessage(`{"scope":"api"}`)},
		"m2:E17": {Kind: "query_promql", MinRole: "viewer", Result: rangeResult},
		"E3":     {Kind: "query_promql", MinRole: "viewer", Result: rangeResult},
		"E4":     {Kind: "query_promql", MinRole: "viewer", Result: json.RawMessage(`{"mode":"instant","items":[{"value":7}]}`)},
	}
	_, doc, dropped, _, issues := ExpandDraft(d, src, false)
	if len(issues) != 0 || !slices.Equal(dropped, []string{"topology", "trace", "logs"}) || len(doc.Blocks) != 4 ||
		slices.ContainsFunc(doc.Blocks, func(b Block) bool { return b.Type == "callout" }) {
		t.Fatalf("bad layout: blocks=%+v, dropped=%v, issues=%v", doc.Blocks, dropped, issues)
	}
	snapshot, err := Resolve(doc, "zh-CN", src)
	if err != nil {
		t.Fatal(err)
	}
	for key, ref := range map[string]string{"error_rate": "m2:E17", "error_groups": "E4"} {
		if !slices.ContainsFunc(snapshot.Blocks, func(b ResolvedBlock) bool {
			return b.Key == key && b.Type == "chart" && b.State == "ok" && slices.Contains(b.Refs, ref)
		}) {
			t.Errorf("bound chart %s from %s was not resolved: %+v", key, ref, snapshot.Blocks)
		}
	}
}
