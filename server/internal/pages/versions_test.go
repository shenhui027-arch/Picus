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
