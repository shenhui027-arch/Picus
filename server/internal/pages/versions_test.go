package pages

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestLegacyInvestigationHeaderUsesVisibleVersionData(t *testing.T) {
	const ref = "report:42"
	const raw = `{"header":{"title":"saved finding","refs":["report:42","E1"]},"blocks":[
		{"type":"stats","refs":["report:42"],"data":{"items":[{"pick":"gap_count","ref":"report:42","value":4}]}}
	]}`
	for _, tc := range []struct {
		name        string
		allowed     []string
		latestCount *int
		wantVerdict string
		wantCount   int
	}{
		{"fixed", []string{ref, "E1"}, nil, "no_fault", 4},
		{"current", []string{ref, "E1"}, new(int), "no_fault", 0},
		{"restricted", []string{ref}, new(int), "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var snapshot Snapshot
			if err := json.Unmarshal([]byte(raw), &snapshot); err != nil {
				t.Fatal(err)
			}
			var page pageDetail
			page.Status = "confirmed"
			page.filterVersion(snapshot, tc.allowed)
			page.projectInvestigationHeader(ref, tc.latestCount, false, true)
			header := page.Snapshot.Header
			if header.Verdict != tc.wantVerdict {
				t.Fatalf("verdict = %q, want %q", header.Verdict, tc.wantVerdict)
			}
			if tc.wantVerdict == "" {
				if header.GapCount != nil {
					t.Fatal("restricted header exposed the gap count")
				}
			} else if header.GapCount == nil || *header.GapCount != tc.wantCount {
				t.Fatalf("projected gap count = %v, want %d", header.GapCount, tc.wantCount)
			}
		})
	}
}

func TestInvestigationTitlePreservesTextAndRestoresMatchingLegacyTitle(t *testing.T) {
	const title = "hadoop101 在 10 分钟内成为 MASTER，虚拟 IP 在主备切换后恢复"
	if got := FromReport(ReportPage{Title: title}, nil, "zh-CN", false).Header.Title; got != title {
		t.Fatalf("saved title = %q", got)
	}
	for _, tc := range []struct {
		saved   string
		visible bool
		want    string
	}{
		{"hadoop101 在 10 分钟内成为 MASTER，虚…", true, title},
		{"另一份调查…", true, "另一份调查…"},
		{"", false, ""},
	} {
		var page pageDetail
		page.Title, page.Snapshot.Header.Title, page.headerVisible = tc.saved, tc.saved, tc.visible
		page.projectInvestigationTitle(title)
		if page.Title != tc.want || page.Snapshot.Header.Title != tc.want {
			t.Errorf("projected %q to %q, want %q", tc.saved, page.Title, tc.want)
		}
	}
}

func TestVersionDiffAlignsVisibleBlocksAndComparesOriginalValues(t *testing.T) {
	metric := func(display, original float64, unit string) ResolvedBlock {
		return ResolvedBlock{Type: "stats", State: "ok", Data: map[string]any{
			"items": []ResolvedField{{Value: display, Unit: unit, OriginalValue: original, OriginalUnit: "ms", State: "ok"}},
		}}
	}
	text := func(id, body string) ResolvedBlock {
		return ResolvedBlock{Key: id, Type: "text", State: "ok", Data: map[string]any{"body": body}}
	}
	before := pageDetail{Version: 3}
	after := pageDetail{Version: 7}
	before.Language, after.Language = "zh-CN", "en"
	before.filterVersion(Snapshot{
		Header: ResolvedHeader{Title: "简报", TitleKey: "pages.brief"},
		Blocks: []ResolvedBlock{metric(1000, 1000, "ms"), text("stay", "original"), text("old", "removed")},
	}, nil)
	after.filterVersion(Snapshot{
		Header: ResolvedHeader{Title: "Brief", TitleKey: "pages.brief"},
		Blocks: []ResolvedBlock{text("new", "inserted"), text("stay", "updated"), metric(1, 1000, "s")},
	}, nil)
	diff := compareVersions(before, after)
	got := map[string][]string{}
	for _, block := range diff.Blocks {
		got[block.Key] = block.Changes
	}
	want := map[string][]string{"old": {"removed"}, "new": {"added"}, "stay": {"moved", "changed"}, "stats-1": {"moved"}}
	if diff.From != 3 || diff.To != 7 || diff.Header != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected diff: %+v, changes: %v", diff, got)
	}
	after.Snapshot.Header.Summary = "new summary"
	after.Snapshot.Blocks[2] = metric(2, 2000, "s")
	after.Snapshot.Blocks[2].Key = "stats-1"
	diff = compareVersions(before, after)
	if diff.Header == nil || len(diff.Blocks) != 4 || !reflect.DeepEqual(diff.Blocks[3].Changes, []string{"moved", "changed"}) {
		t.Fatalf("missing content changes: %+v", diff)
	}
}

func TestVersionDiffNormalizesChartPointsAndInterpolatedUnits(t *testing.T) {
	left := ResolvedBlock{Type: "chart", Title: "Latency 1234 ms"}
	right := ResolvedBlock{Type: "chart", Title: "Latency 1.234 s"}
	left.Interpolations = []Interpolation{{At: "title", Text: "1234", Start: 8, End: 12, Value: 1234, Unit: "ms"}}
	right.Interpolations = []Interpolation{{At: "title", Text: "1.234", Start: 8, End: 13, Value: 1.234, Unit: "s"}}
	left.Data = map[string]any{"kind": "line", "unit": "ms", "series": []any{
		map[string]any{"unit": "ms", "points": [][]int{{100000, 1234}}},
	}}
	right.Data = map[string]any{"kind": "line", "unit": "s", "series": []any{
		map[string]any{"unit": "s", "original_unit": "ms", "points": [][]float64{{100000, 1.234}}, "original_points": [][]int{{100000, 1234}}},
	}}
	if !reflect.DeepEqual(diffContent(left, left.Interpolations, true), diffContent(right, right.Interpolations, true)) {
		t.Fatal("display units alone changed the diff")
	}
}

func TestVersionDiffAndExportExcludeRestrictedBlocks(t *testing.T) {
	allowed := ResolvedBlock{Type: "text", Key: "allowed", Data: map[string]any{"body": "visible report"}, State: "ok", Fold: true}
	restricted := ResolvedBlock{Type: "text", Key: "restricted", Title: "restricted title", Refs: []string{"E2"}, State: "ok"}
	hidden := ResolvedBlock{Type: "text", Key: "hidden", Title: "hidden title", State: "hidden"}
	action := ResolvedBlock{Type: "action_list", Key: "actions", State: "ok", Data: map[string]any{"items": []any{
		map[string]any{"kind": "approval", "title": "review the change", "path": "/approvals?id=55", "request_id": 55},
	}}}
	before := pageDetail{Version: 1}
	after := pageDetail{Version: 2}
	earlier := restricted
	earlier.Refs = nil
	before.filterVersion(Snapshot{Blocks: []ResolvedBlock{earlier, allowed, action}}, nil)
	after.filterVersion(Snapshot{
		Header:  ResolvedHeader{Title: "restricted heading", Refs: []string{"E2"}},
		Blocks:  []ResolvedBlock{allowed, hidden, action, restricted},
		Sources: []Source{{Ref: "E2", SourceID: 25}},
	}, nil)

	result := compareVersions(before, after)
	if result.Header != nil || len(result.Blocks) != 0 {
		t.Fatalf("invisible content affected the diff: %+v", result)
	}
	stamp := time.Date(2026, 11, 24, 16, 0, 0, 0, time.UTC)
	export := makeVersionExport(after, stamp, "Asia/Taipei")
	wire, err := json.Marshal(export)
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"restricted", "hidden", "E2", "/approvals", "request_id"} {
		if strings.Contains(string(wire), word) {
			t.Fatalf("export contained %q: %s", word, wire)
		}
	}
	if export.Version != 2 || export.Timezone != "Asia/Taipei" || !export.ExportedAt.Equal(stamp) ||
		len(export.Snapshot.Blocks) != 2 || export.Snapshot.Blocks[0].Fold || !strings.Contains(string(wire), "review the change") {
		t.Fatalf("missing visible export data: %s", wire)
	}
}

func TestVersionDiffFrozenProvenance(t *testing.T) {
	draft := FigureProvenance{Origin: "model", Verification: "unverified", OriginalCount: 10, DisplayedCount: 8}
	bound := FigureProvenance{Origin: "source", Verification: "verified", OriginalCount: 10, DisplayedCount: 8, EvidenceRef: "m42:E4"}
	version := func(n int, provenance *FigureProvenance, allowed ...string) pageDetail {
		d := pageDetail{Version: n}
		d.filterVersion(Snapshot{
			Blocks: []ResolvedBlock{
				{Key: "rank", Type: "chart", State: "ok", Refs: []string{"display:rank"}, Data: map[string]any{
					"kind": "bar", "categories": []any{map[string]any{"label": "api", "value": 1}},
					"binding": map[string]any{"ref": "E4", "row_keys": []string{"PRIVATE_ROW"}, "datasource_id": n},
				}},
				{Key: "private", Type: "table", State: "ok", Refs: []string{"display:private"}},
			},
			Sources: []Source{
				{Ref: "display:rank", Kind: "show_ui", Meta: &SourceMeta{Provenance: provenance, Query: "PRIVATE_QUERY", Title: "PRIVATE_TITLE"}},
				{Ref: "display:private", Kind: "show_ui", Meta: &SourceMeta{Provenance: &FigureProvenance{
					Origin: "source", Verification: "verified", EvidenceRef: "m99:E9",
				}}},
			},
		}, allowed)
		return d
	}
	before := version(1, &draft, "display:rank", "display:private")
	after := version(2, &bound, "display:rank")
	original := exportWire(t, after)
	diff := compareVersions(before, after)
	wire := exportWire(t, diff)
	if !diff.Partial || len(diff.Blocks) != 1 || !reflect.DeepEqual(diff.Blocks[0].Changes, []string{"changed"}) ||
		!reflect.DeepEqual(diff.Blocks[0].Before.Provenance, &draft) || !reflect.DeepEqual(diff.Blocks[0].After.Provenance, &bound) ||
		strings.Contains(wire, "PRIVATE_") || strings.Contains(wire, "m99:E9") || strings.Contains(wire, "display:private") ||
		!strings.Contains(wire, "m42:E4") || exportWire(t, after) != original {
		t.Fatalf("wrong public evidence for matching displays: %s", wire)
	}
	if same := compareVersions(after, version(3, &bound, "display:rank")); len(same.Blocks) != 0 {
		t.Fatal("private binding metadata changed the public comparison")
	}
	invalid := bound
	invalid.EvidenceRef = "PRIVATE_REF"
	if legacy := compareVersions(version(4, nil, "display:rank"), version(5, &invalid, "display:rank")); len(legacy.Blocks) != 0 {
		t.Fatal("a malformed reference was treated as verified evidence")
	}
}

func TestVersionDiffAndDetailOnlyExposeDeclaredTableCells(t *testing.T) {
	table := func(key, name, private string) ResolvedBlock {
		return ResolvedBlock{Key: key, State: "ok", Type: "table", Interpolations: []Interpolation{{At: "rows[0].aux", Text: private}}, Data: map[string]any{
			"columns": []any{map[string]any{"key": "name", "label": "Service", "legend": private},
				Column{Key: "status"}, Column{Key: "error_rate"}, Column{Key: "ready"}, Column{Key: "owner"}},
			"rows": []any{map[string]any{"name": name, "status": "warning", "error_rate": 0, "ready": false,
				"owner": map[string]any{"raw": private}, "aux": private}},
			"total": 1, "kind": private, "legend": private, "binding": map[string]any{"filter": private},
		}}
	}
	figure := func(private string) ResolvedBlock {
		return ResolvedBlock{Key: "graph", Type: "table", State: "ok", Data: map[string]any{
			"columns": []Column{{Key: "c1", Label: "label"}, {Key: "c2", Label: "value"}},
			"rows":    []map[string]any{{"c1": "orders", "c2": 12, "extra": private}},
			"figure":  map[string]any{"component": "KeyValue", "legend": private, "rows": []string{private}},
		}}
	}
	before := pageDetail{Version: 1, Snapshot: Snapshot{Blocks: []ResolvedBlock{
		table("removed", "old", "PRIVATE_BEFORE"), table("moved", "same", "PRIVATE_BEFORE"), figure("PRIVATE_BEFORE"),
		table("changed", "left", "PRIVATE_BEFORE"), table("stable", "unchanged", "PRIVATE_BEFORE"),
	}}}
	after := pageDetail{Version: 2, Snapshot: Snapshot{Blocks: []ResolvedBlock{
		figure("PRIVATE_AFTER"), table("added", "new", "PRIVATE_AFTER"), table("moved", "same", "PRIVATE_AFTER"),
		table("changed", "right", "PRIVATE_AFTER"), table("stable", "unchanged", "PRIVATE_AFTER"),
	}}}
	original := exportWire(t, before)
	diff := compareVersions(before, after)
	got := map[string][]string{}
	for _, b := range diff.Blocks {
		got[b.Key] = b.Changes
	}
	want := map[string][]string{"removed": {"removed"}, "added": {"added"}, "changed": {"changed"}, "moved": {"moved"}, "graph": {"moved"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("auxiliary changes affected visible differences: %v", got)
	}
	wire := exportWire(t, diff)
	for _, visible := range []string{`"old"`, `"new"`, `"left"`, `"right"`, `"component":"KeyValue"`, `"status":"warning"`, `"ready":false`, `"error_rate":0`} {
		if !strings.Contains(wire, visible) {
			t.Fatalf("missing visible table value %s", visible)
		}
	}
	if strings.Contains(wire, "PRIVATE_") || exportWire(t, before) != original {
		t.Fatal("table comparison disclosed auxiliary fields or changed the saved version")
	}

	// A separately persisted cover and an interactive detail must each enforce
	// the declared schema. Only the detail needs row identities for linking.
	detail := pageDetail{Version: 1}
	graph := figure("PRIVATE_GRAPH")
	graph.Refs = []string{"display:graph"}
	hash := strings.Repeat("a", 64)
	record(graph.Data)["binding"] = map[string]any{
		"ref": "E1", "tool": "query_promql", "metric": "max", "origin": "source",
		"start": 100.0, "end": 200.0, "inputs": 1.0, "row_keys": []any{hash}, "filter": "PRIVATE_FILTER", "datasource_id": strings.Repeat("b", 64),
	}
	detail.filterVersion(Snapshot{Blocks: []ResolvedBlock{graph, before.Snapshot.Blocks[0]}, Sources: []Source{{
		Ref: "display:graph", Kind: "show_ui", Meta: &SourceMeta{Datasource: "query_promql"},
	}}}, graph.Refs)
	rawCover := exportWire(t, makeCover(detail.Snapshot.Blocks, ""))
	cover, err := reportCover([]byte(rawCover), map[string]bool{"graph": true, "removed": true})
	if err != nil || len(cover) != 2 {
		t.Fatalf("could not project the gallery cover: %v", err)
	}
	if thumb := exportWire(t, cover); strings.Contains(thumb, "PRIVATE_") || strings.Contains(thumb, "row_keys") || !strings.Contains(thumb, "warning") {
		t.Fatal("the gallery thumbnail exposed an auxiliary field or lost the service status")
	}
	detail.Cover = cover
	projectVisibleTables(detail.Snapshot.Blocks, &detail)
	wire = exportWire(t, detail)
	if strings.Contains(wire, "PRIVATE_") || !strings.Contains(wire, hash) || !strings.Contains(wire, `"component":"KeyValue"`) ||
		!strings.Contains(wire, `"datasource_id"`) || !strings.Contains(wire, `"start":100`) || !strings.Contains(wire, `"end":200`) {
		t.Fatal("interactive detail lost its authorized link or included private table data")
	}
	if detail.tableBinding(graph, 2) != nil {
		t.Fatal("a link no longer matched its rows")
	}
	binding := record(record(graph.Data)["binding"])
	binding["row_keys"] = []any{"PRIVATE_RAW_LABELS"}
	if detail.tableBinding(graph, 1) != nil {
		t.Fatal("the detail accepted raw labels in place of opaque row identities")
	}
	binding["row_keys"] = []any{hash}
	detail.Snapshot.Sources[0].Meta.Datasource = "different"
	if detail.tableBinding(graph, 1) != nil {
		t.Fatal("a link outlived its source")
	}
	logs := map[string]any{
		"columns": []Column{{Key: "c1", Label: "level"}, {Key: "c2", Label: "line"}},
		"rows":    []map[string]any{{"c1": "error", "c2": "visible message", "extra": "PRIVATE_ROW"}},
		"figure": map[string]any{"component": "OpsView", "operation": map[string]any{
			"kind": "logs", "tool": "query_logql", "ref": "E2", "captured_at": "2026-12-21T09:00:00Z",
			"items": []map[string]any{{"level": "error", "line": "visible message", "service": "PRIVATE_SERVICE", "query": "PRIVATE_QUERY"}},
		}},
	}
	if view := exportWire(t, visibleTableData(logs)); strings.Contains(view, "PRIVATE_") || strings.Count(view, "visible message") != 2 {
		t.Fatal("the log row and its operation must retain the same declared message only")
	}
	p := newExportProjection(nil)
	var data map[string]any
	if !exportDecode(logs, &data) || strings.Contains(exportWire(t, p.table(data)), "visible message") {
		t.Fatal("the file export must still redact interactive log lines")
	}
}

func TestVersionDiffReportsPartialResults(t *testing.T) {
	snapshot := Snapshot{Blocks: []ResolvedBlock{
		{Type: "text", Key: "restricted", Title: "restricted title", Refs: []string{"E2"}, State: "ok"},
	}}
	var complete, partial pageDetail
	complete.filterVersion(snapshot, []string{"E2"})
	partial.filterVersion(snapshot, nil)

	for _, tc := range []struct {
		name          string
		before, after pageDetail
		wantPartial   bool
	}{
		{"complete", complete, complete, false},
		{"partial before", partial, complete, true},
		{"partial after", complete, partial, true},
		{"both partial", partial, partial, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			diff := compareVersions(tc.before, tc.after)
			if diff.Header != nil || len(diff.Blocks) != 0 {
				t.Fatalf("visibility alone affected the diff: %+v", diff)
			}
			wire, err := json.Marshal(diff)
			if err != nil {
				t.Fatal(err)
			}
			var result struct {
				Partial *bool `json:"partial"`
			}
			if err := json.Unmarshal(wire, &result); err != nil {
				t.Fatal(err)
			}
			if tc.wantPartial && (result.Partial == nil || !*result.Partial) {
				t.Fatalf("expected partial: true in %s", wire)
			}
			if !tc.wantPartial && result.Partial != nil {
				t.Fatalf("expected partial to be omitted in %s", wire)
			}
		})
	}
}

func TestVersionExportUsesFrozenPublicationTime(t *testing.T) {
	publishedAt := time.Date(2026, 11, 24, 2, 0, 0, 0, time.UTC)
	exportedAt := publishedAt.Add(24 * time.Hour)
	page := pageDetail{PublishedAt: publishedAt}
	wire, err := json.Marshal(makeVersionExport(page, exportedAt, "Asia/Taipei"))
	if err != nil {
		t.Fatal(err)
	}
	var times struct {
		PublishedAt time.Time `json:"published_at"`
		ExportedAt  time.Time `json:"exported_at"`
	}
	if err := json.Unmarshal(wire, &times); err != nil {
		t.Fatal(err)
	}
	if !times.PublishedAt.Equal(publishedAt) || !times.ExportedAt.Equal(exportedAt) {
		t.Fatalf("got published_at %v and exported_at %v, want %v and %v", times.PublishedAt, times.ExportedAt, publishedAt, exportedAt)
	}
}
