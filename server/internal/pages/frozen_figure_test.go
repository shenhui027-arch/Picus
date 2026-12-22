package pages

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestFrozenFigureThroughRevisionExportAndSelection(t *testing.T) {
	const key, ref = "ui-17-0", "display:ui-17-0"
	const when = "2026-12-21T09:00:00Z"
	columns := []Column{{Key: "c1", Label: "label"}, {Key: "c2", Label: "value"}}
	block := Block{Type: "table", Pick: "frozen", Key: key, Ref: ref, Columns: columns}
	source := Source{Kind: "show_ui", Ref: ref, Meta: &SourceMeta{Datasource: "get_service_overview", CapturedAt: when, Query: "PRIVATE_QUERY"}}
	data := map[string]any{"rows": []any{
		map[string]any{"c1": "sibling", "c2": 42.0},
		map[string]any{"c1": "selected", "c2": 0.0, "extra": "PRIVATE_EXTRA"},
	}, "figure": map[string]any{"component": "PRIVATE_FORGED"}}
	unsealed, _, _, err := table(block, source, data)
	if err != nil || record(unsealed)["figure"] != nil {
		t.Fatalf("a raw result supplied a renderer: %v, %v", unsealed, err)
	}
	source.SetFrozenTableFigure(columns, 2, map[string]any{"component": "KeyValue"}, map[string]any{
		"tool": "get_service_overview", "ref": "E9", "metric": "error_rate",
		"filter": "PRIVATE_FILTER", "row_keys": []string{"PRIVATE_KEY1", "PRIVATE_KEY2"},
	})
	view, _, _, err := table(block, source, data)
	if err != nil {
		t.Fatal(err)
	}
	saved := Snapshot{Sources: []Source{source}, Blocks: []ResolvedBlock{{
		Type: "table", Key: key, Refs: []string{ref}, State: "ok", Data: view,
	}}}
	wire, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	var restored Snapshot
	if err := json.Unmarshal(wire, &restored); err != nil {
		t.Fatal(err)
	}
	caption := "revised"
	if err := ApplyBlockEdits(&restored, []BlockEdit{{Key: key, Takeaway: &caption}}, "en"); err != nil {
		t.Fatal(err)
	}
	var page pageDetail
	page.filterVersion(restored, []string{ref})
	out := makeVersionExport(page, time.Now(), "UTC")
	exported := out.Snapshot.Blocks[0]
	if exported.Takeaway != "revised" || record(record(exported.Data)["figure"])["component"] != "KeyValue" {
		t.Fatalf("revised snapshot lost its figure: %+v", exported)
	}
	part := BlockSlice{Field: "rows", Rows: []int{1}}
	answer, ok := page.lookupBlock(key, part)
	if !ok {
		t.Fatal("visible row rejected")
	}
	body, _ := json.Marshal(answer)
	for _, private := range []string{"sibling", "PRIVATE_", "figure", "revised"} {
		if strings.Contains(string(body), private) {
			t.Fatalf("selection included %s: %s", private, body)
		}
	}
	selected := record(answer.(map[string]any)["block"].(ResolvedBlock).Data)
	binding := record(selected["binding"])
	if len(list(selected["rows"])) != 1 || exportWire(t, record(list(selected["rows"])[0])["c2"]) != "0" ||
		binding["ref"] != "E9" || binding["captured_at"] != when || binding["metric"] != "error_rate" {
		t.Fatalf("lost value or provenance: %s", body)
	}
	page.Snapshot.Sources[0].Meta.Datasource = "different"
	answer, _ = page.lookupBlock(key, part)
	if record(answer.(map[string]any)["block"].(ResolvedBlock).Data)["binding"] != nil {
		t.Fatal("kept binding with a mismatched source")
	}
	var hidden pageDetail
	hidden.filterVersion(restored, nil)
	if _, ok := hidden.lookupBlock(key, part); ok || len(makeVersionExport(hidden, time.Now(), "UTC").Snapshot.Blocks) > 0 {
		t.Fatal("lost access but kept the figure")
	}
}

func TestReportQuestionsReadOnlyVisibleFigureCells(t *testing.T) {
	var saved Snapshot
	if err := json.Unmarshal([]byte(`{"blocks":[{"type":"table","key":"graph","state":"ok","title":"Graph",
		"interpolations":[{"at":"rows[0].c6","text":"PRIVATE_AUX"}],
		"data":{"columns":[{"key":"c1","label":"type"},{"key":"c2","label":"id"},{"key":"c3","label":"label"},
			{"key":"c4","label":"from"},{"key":"c5","label":"to"},{"key":"c6","label":"details"}],
			"rows":[{"c1":"node","c2":"a","c3":"orders","c6":"kind=service · hidden=PRIVATE_DETAIL"}],
			"figure":{"component":"Topology","nodes":[{"id":"a","label":"orders","kind":"service"}],"edges":[]}}}]}`), &saved); err != nil {
		t.Fatal(err)
	}
	var page pageDetail
	page.filterVersion(saved, nil)
	initial := exportWire(t, saved)
	for _, part := range []BlockSlice{{}, {Field: "rows", Rows: []int{0}}} {
		reply, ok := page.lookupBlock("graph", part)
		wire := exportWire(t, reply)
		if !ok || strings.Contains(wire, "PRIVATE_") || !strings.Contains(wire, "kind=service") || !strings.Contains(wire, "orders") {
			t.Fatalf("question diverged from displayed cells: %s", wire)
		}
	}
	if initial != exportWire(t, saved) {
		t.Fatal("question mutated the saved table")
	}
}
