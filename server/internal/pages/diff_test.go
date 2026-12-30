package pages

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func TestVersionDiffReportAndExportMeasurements(t *testing.T) {
	for _, tc := range []struct {
		query, requested, original, display string
		raw, shown                          float64
	}{
		{"rpc_latency_seconds", "", "s", "ms", 0.9, 900},
		{"rpc_latency_seconds", "ms", "s", "s", 1.1, 1.1},
		{"custom_share", "ratio", "ratio", "%", 0.125, 12.5},
	} {
		t.Run(fmt.Sprintf("%s/%g", tc.query, tc.raw), func(t *testing.T) {
			doc := Document{Header: Header{Title: "Report"}, Blocks: []Block{{
				Key: "trend", Type: "chart", Kind: "line", Ref: "E1", Pick: "series", Unit: tc.requested, ChartStats: true,
			}}}
			data := fmt.Sprintf(`{"mode":"range","query":%q,"series":[{"samples":[[1000,%g],[2000,null]]}]}`, tc.query, tc.raw)
			snapshot, err := Resolve(doc, "en", map[string]Source{"E1": testSource("query_promql", data)})
			if err != nil {
				t.Fatal(err)
			}
			export := makeVersionExport(pageDetail{Snapshot: snapshot}, time.Time{}, "UTC")
			for name, view := range map[string]Snapshot{"report": snapshot, "export": export.Snapshot} {
				var saved Snapshot
				if err := json.Unmarshal([]byte(exportWire(t, view)), &saved); err != nil {
					t.Fatal(err)
				}
				if len(saved.Blocks) != 2 || saved.Blocks[0].Type != "stats" || saved.Blocks[1].Type != "chart" {
					t.Fatalf("%s blocks: %+v", name, saved.Blocks)
				}
				latest := record(list(record(saved.Blocks[0].Data)["items"])[0])
				chart := record(saved.Blocks[1].Data)
				line := record(list(chart["series"])[0])
				points := list(line["points"])
				if chart["unit"] != tc.display || line["unit"] != tc.display || latest["unit"] != tc.display ||
					latest["value"] != tc.shown || list(points[0])[1] != tc.shown || list(points[1])[1] != nil {
					t.Fatalf("%s has inconsistent measurements: %v, %v", name, latest, chart)
				}
				if name == "report" {
					raw := list(line["original_points"])
					if line["original_unit"] != tc.original || list(raw[0])[1] != tc.raw || list(raw[1])[1] != nil ||
						latest["original_unit"] != tc.original || latest["original_value"] != tc.raw {
						t.Fatalf("original readings: %v, %v", latest, line)
					}
				} else if line["original_points"] != nil || latest["original_value"] != nil {
					t.Fatal("raw observations leaked into the public export")
				}
			}
		})
	}
}

func TestVersionDiffOnlyUsesMatchingOriginalSamples(t *testing.T) {
	version := func(n int, unit, points string) pageDetail {
		var snapshot Snapshot
		wire := fmt.Sprintf(`{"blocks":[{"key":"chart","type":"chart","state":"ok","data":{"kind":"line","unit":"%%",
			"axis_units":["%%",%q],"series":[{"label":"P99 (%s)","axis":1,"original_unit":"s",%s}]}}]}`, unit, unit, points)
		if err := json.Unmarshal([]byte(wire), &snapshot); err != nil {
			t.Fatal(err)
		}
		return pageDetail{Version: n, Snapshot: snapshot}
	}
	before := version(2, "ms", `"points":[[1000,900],[2000,null]],"original_points":[[500,4],[2000,5]]`)
	same := version(5, "s", `"points":[[1000,0.9],[2000,null]]`)
	if diff := compareVersions(before, same); len(diff.Blocks) != 0 {
		t.Fatalf("a stale original overrode the visible samples: %+v", diff)
	}
	after := version(7, "s", `"points":[[1000,1.1],[2000,null]]`)
	if diff := compareVersions(before, after); diff.From != 2 || diff.To != 7 || len(diff.Blocks) != 1 ||
		len(diff.Blocks[0].Changes) != 1 || diff.Blocks[0].Changes[0] != "changed" {
		t.Fatalf("a real latency change was lost: %+v", diff)
	}
}
