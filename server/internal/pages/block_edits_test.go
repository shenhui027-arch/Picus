package pages

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

// Exercise the two decoding modes of detail (float64) and publication (UseNumber).
func TestBlockEditsAreAtomicAndKeepOnlyFrozenValues(t *testing.T) {
	const frozen = `{"blocks":[
{"type":"chart","key":"latency","state":"ok","width":"half","refs":["E4"],"takeaway":"old scope","subject":{"object":"catalog","window":"all"},"data":{"kind":"line","binding":{"tool":"query_promql","ref":"E4","start":1,"end":3},"annotations":[{}],"series":[{"label":"p95","points":[[1000,8],[2000,10]]},{"label":"p99","labels":{"picus_identity":"line-2"},"original_points":[[1000,11000],[2000,null],[3000,18000]],"points":[[1000,11],[2000,null],[3000,18]]}]}},
{"type":"table","key":"slow","state":"ok","width":"half","refs":["E7"],"data":{"columns":[{"key":"duration"}],"rows":[{"duration":2},{"duration":null},{"duration":10},{"duration":2}],"binding":{"ref":"E7","row_keys":["first","missing","highest","tied"],"inputs":4}}}
]}`
	encoded := func(s Snapshot) string {
		raw, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	for _, numbers := range []bool{false, true} {
		var s Snapshot
		decoder := json.NewDecoder(bytes.NewBufferString(frozen))
		if numbers {
			decoder.UseNumber()
		}
		if err := decoder.Decode(&s); err != nil {
			t.Fatal(err)
		}
		old := s
		initial := encoded(s)
		edits := func(raw string) []BlockEdit {
			var out []BlockEdit
			if err := json.Unmarshal([]byte(raw), &out); err != nil {
				t.Fatal(err)
			}
			return out
		}
		for _, invalid := range []string{
			`[{"key":"slow","title":"OK","sort":{"field":"duration"}},{"key":"latency","series":[99]}]`,
			`[{"key":"latency","series":[]}]`,
			`[{"key":"latency","series":[1,1]}]`,
			`[{"key":"latency","kind":"pie"}]`,
			`[{"key":"latency","window":{"from_ms":1000}}]`,
			`[{"key":"latency","window":{"from_ms":0,"to_ms":1666}}]`,
			`[{"key":"latency","window":{"from_ms":2000,"to_ms":2000},"series":[1]}]`,
			`[{"key":"latency","takeaway":"bad [E9]"}]`,
			`[{"key":"slow","title":"ok"},{"key":"slow","title":"duplicate"}]`,
			`[{"key":"slow","sort":{"field":"hidden","desc":true}}]`,
			`[{"key":"slow","before":"slow"}]`,
		} {
			if err := ApplyBlockEdits(&s, edits(invalid), "en"); !errors.Is(err, errInvalidEdit) || encoded(s) != initial {
				t.Fatalf("invalid edit accepted or leaked: %q, %v", invalid, err)
			}
		}
		batch := edits(`[{"key":"latency","kind":"area","series":[1],"window":{"from_ms":1000,"to_ms":2000},"width":"full"},{"key":"slow","sort":{"field":"duration","desc":true},"before":"latency","title":"慢请求"}]`)
		if err := ApplyBlockEdits(&s, batch, "en"); err != nil {
			t.Fatal(err)
		}
		if initial != encoded(old) {
			t.Fatal("changed base publication")
		}
		table, chart := s.Blocks[0], s.Blocks[1]
		data := record(chart.Data)
		if chart.Key != "latency" || data["kind"] != "area" || chart.Takeaway != "" || chart.Refs[0] != "E4" || chart.Width != "full" || data["annotations"] != nil || data["window"] == nil {
			t.Fatal(encoded(s))
		}
		source, _ := json.Marshal(data["binding"])
		if string(source) != `{"end":3,"ref":"E4","start":1,"tool":"query_promql"}` {
			t.Errorf("a display window changed the source query: %s", source)
		}
		lines, _ := json.Marshal(data["series"])
		if string(lines) != `[{"label":"p99","labels":{"picus_identity":"line-2"},"original_points":[[1000,11000],[2000,null]],"points":[[1000,11],[2000,null]]}]` {
			t.Errorf("projected series: %s", lines)
		}
		rows, _ := json.Marshal(record(table.Data)["rows"])
		binding, _ := json.Marshal(record(table.Data)["binding"])
		if table.Title != "慢请求" || string(rows) != `[{"duration":10},{"duration":2},{"duration":2},{"duration":null}]` ||
			string(binding) != `{"inputs":4,"ref":"E7","row_keys":["highest","first","tied","missing"]}` {
			t.Errorf("sorted rows: %s, binding: %s", rows, binding)
		}
		// Even a consumer mutating the new projection cannot overwrite the pinned version.
		line := record(list(data["series"])[0])
		record(data["binding"])["ref"] = "changed"
		record(line["labels"])["picus_identity"] = "changed"
		list(list(line["points"])[0])[1] = 0
		list(list(line["original_points"])[0])[1] = 0
		record(list(record(table.Data)["rows"])[0])["duration"] = 0
		list(record(record(table.Data)["binding"])["row_keys"])[0] = "changed"
		if initial != encoded(old) {
			t.Fatal("projected rows, evidence keys or samples share writes with the base publication")
		}
	}
}

func TestBlockEditsRejectAmbiguousFrozenData(t *testing.T) {
	from, to := int64(1000), int64(1000)
	sortRows := BlockEdit{Sort: &EditSort{Field: "n"}}
	crop := BlockEdit{Window: &EditWindow{FromMS: &from, ToMS: &to}}
	for _, tc := range []struct {
		kind string
		data string
		edit BlockEdit
	}{
		{"table", `{"columns":[{"key":"n"}],"rows":[null,{"n":1}]}`, sortRows},
		{"table", `{"columns":[{"key":"n"}],"rows":[{"n":2},{"n":1}],"binding":{"row_keys":["a"]}}`, sortRows},
		{"table", `{"columns":[{"key":"n"}],"rows":[{"n":2},{"n":1}],"binding":{"row_keys":["a","a"]}}`, sortRows},
		{"chart", `{"kind":"line","series":[{"points":[[1000,1]]},{"points":[[1000,2]]}],"binding":{"row_keys":["a","b"]}}`, BlockEdit{Series: []int{1}}},
		{"chart", `{"kind":"line","series":[{"points":[[1000,1],[2000,2]]}],"binding":{"aggregate":"avg","denominator":2}}`, crop},
		{"chart", `{"kind":"line","series":[{"points":[[1000,1],[2000,2]],"original_points":[[1000,1000],[3000,3000]]}]}`, crop},
	} {
		var data map[string]any
		if err := json.Unmarshal([]byte(tc.data), &data); err != nil {
			t.Fatal(err)
		}
		tc.edit.Key = "block"
		s := Snapshot{Blocks: []ResolvedBlock{{Key: "block", Type: tc.kind, State: "ok", Data: data}}}
		before, _ := json.Marshal(s)
		err := ApplyBlockEdits(&s, []BlockEdit{tc.edit}, "en")
		after, _ := json.Marshal(s)
		if !errors.Is(err, errInvalidEdit) || !bytes.Equal(before, after) {
			t.Errorf("ambiguous projection accepted or leaked: %s, %v", tc.data, err)
		}
	}
}

func TestBlockEditSeriesRequiresExplicitIndices(t *testing.T) {
	for _, indices := range []string{`[null]`, `[1,null]`, `null`} {
		var e BlockEdit
		if json.Unmarshal([]byte(`{"key":"chart","series":`+indices+`}`), &e) == nil {
			t.Errorf("decoded %s as series %v", indices, e.Series)
		}
	}
	var e BlockEdit
	if err := json.Unmarshal([]byte(`{"key":"chart","series":[1,0]}`), &e); err != nil || len(e.Series) != 2 || e.Series[0] != 1 || e.Series[1] != 0 {
		t.Fatalf("lost explicit series order: %v, %v", e.Series, err)
	}
}

func TestBlockEditsPreserveEquivalentSelections(t *testing.T) {
	const chart = `{"kind":"line","series":[{"points":[[1000,1],[2000,null],[3000,3]],"original_points":[[1000,10],[2000,null],[3000,30]],"coverage":{"partial":true}}],"coverage":{"partial":1},"highlight":{"text":"peak"},"annotations":[{"at":"1970-01-01T00:00:01Z"}]}`
	const lines = `{"kind":"area","series":[{"label":"first","points":[[1000,1]]},{"label":"second","points":[[1000,3]]}]}`
	const table = `{"columns":[{"key":"n"}],"rows":[{"n":1},{"n":1},{"n":null}],"binding":{"row_keys":["a","b","c"]}}`
	start, end := int64(1000), int64(3000)
	window := &EditWindow{FromMS: &start, ToMS: &end}
	for _, tc := range []struct {
		name, kind, data string
		bounds           any
		edit             BlockEdit
	}{
		{"single series", "chart", chart, nil, BlockEdit{Series: []int{0}}},
		{"ordered series", "chart", lines, nil, BlockEdit{Series: []int{0, 1}}},
		{"observed window", "chart", chart, nil, BlockEdit{Window: window}},
		{"query window", "chart", chart, map[string]any{"start": chartTime(1000), "end": chartTime(3000)}, BlockEdit{Series: []int{0}, Window: window}},
		{"numeric window", "chart", chart, []any{float64(1000), float64(3000)}, BlockEdit{Window: window}},
		{"stable sort", "table", table, nil, BlockEdit{Sort: &EditSort{Field: "n"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var data map[string]any
			if err := json.Unmarshal([]byte(tc.data), &data); err != nil {
				t.Fatal(err)
			}
			if tc.bounds != nil {
				data["window"] = tc.bounds
			}
			block := ResolvedBlock{Key: "trend", Type: tc.kind, State: "ok", Width: "full", Data: data,
				Subject: &BlockSubject{Window: "original window"}, Takeaway: "peak 3",
				Interpolations: []Interpolation{{At: "takeaway", Text: "3", Value: 3}}}
			edit := tc.edit
			edit.Key = block.Key
			s := Snapshot{Blocks: []ResolvedBlock{block}}
			if err := ApplyBlockEdits(&s, []BlockEdit{edit}, "en"); !errors.Is(err, errRevisionConflict) {
				t.Errorf("an unchanged selection should not create a revision: %v", err)
			}
			block.Width = "half"
			want, _ := json.Marshal(block)
			edit.Width = &block.Width
			if err := ApplyBlockEdits(&s, []BlockEdit{edit}, "en"); err != nil {
				t.Fatal(err)
			}
			if got, _ := json.Marshal(s.Blocks[0]); !bytes.Equal(got, want) {
				t.Errorf("width edit changed the frozen selection: %s", got)
			}
			if len(edit.Series) == 2 {
				edit.Series = []int{1, 0}
				if err := ApplyBlockEdits(&s, []BlockEdit{edit}, "en"); err != nil {
					t.Fatal(err)
				}
				if b := s.Blocks[0]; b.Takeaway != "" || len(b.Interpolations) != 0 || record(list(record(b.Data)["series"])[0])["label"] != "second" {
					t.Errorf("reordered series did not invalidate the old caption: %+v", b)
				}
			}
		})
	}
	// A narrower query window is a real change even if the same points remain.
	for _, numbers := range []bool{false, true} {
		var data map[string]any
		decoder := json.NewDecoder(bytes.NewBufferString(chart))
		if numbers {
			decoder.UseNumber()
		}
		if err := decoder.Decode(&data); err != nil {
			t.Fatal(err)
		}
		data["window"] = map[string]any{"start": float64(0), "end": float64(4000)}
		if numbers {
			data["window"] = map[string]any{"start": json.Number("0"), "end": json.Number("4000")}
		}
		s := Snapshot{Blocks: []ResolvedBlock{{Key: "trend", Type: "chart", State: "ok", Data: data, Takeaway: "full window"}}}
		if err := ApplyBlockEdits(&s, []BlockEdit{{Key: "trend", Window: window}}, "en"); err != nil {
			t.Fatal(err)
		}
		got := record(s.Blocks[0].Data)
		if s.Blocks[0].Takeaway != "" || got["coverage"] != nil || got["annotations"] != nil || got["highlight"] != nil || !s.Blocks[0].Truncated {
			t.Errorf("narrower window retained whole-window facts: %+v", s.Blocks[0])
		}
	}
}

func TestBlockEditsHiddenSectionAfterAndOrder(t *testing.T) {
	base := Snapshot{
		Blocks: []ResolvedBlock{
			{Key: "summary", Type: "callout", Width: "full", State: "ok", Refs: []string{"E1"}, Data: map[string]any{"points": []string{"ok"}}},
			{Key: "latency", Type: "chart", Width: "half", State: "ok", Refs: []string{"E2"}, Data: map[string]any{"kind": "line"}},
			{Key: "notes", Type: "text", Width: "half", State: "ok", Refs: []string{"E3"}, Data: map[string]any{"body": "auxiliary note"}},
		},
	}

	// Hide auxiliary block without losing evidence or altering State, then verify VersionDiff and export exclusion.
	hiddenTrue := true
	sec := "核心指标"
	half := "half"
	afterSummary := "summary"
	s1 := Snapshot{Blocks: append([]ResolvedBlock(nil), base.Blocks...)}
	if err := ApplyBlockEdits(&s1, []BlockEdit{
		{Key: "notes", Hidden: &hiddenTrue, Section: &sec, After: &afterSummary},
		{Key: "summary", Width: &half},
	}, "zh-CN"); err != nil {
		t.Fatalf("apply hidden/section/after failed: %v", err)
	}
	if s1.Blocks[1].Key != "notes" || !s1.Blocks[1].Hidden || s1.Blocks[1].State != "ok" || s1.Blocks[1].Section != "核心指标" || len(s1.Blocks[1].Refs) != 1 {
		t.Fatalf("unexpected hidden/section/after result: %+v", s1.Blocks)
	}
	diff := compareVersions(pageDetail{Version: 1, Snapshot: base}, pageDetail{Version: 2, Snapshot: s1})
	if len(diff.Blocks) < 2 {
		t.Fatalf("expected version diff entries for edited/moved blocks, got %+v", diff.Blocks)
	}
	exported := makeVersionExport(pageDetail{Snapshot: s1}, time.Now(), "UTC")
	if len(exported.Snapshot.Blocks) != 2 {
		t.Fatalf("export should omit user-hidden blocks, got %d blocks", len(exported.Snapshot.Blocks))
	}
	cover := makeCover(s1.Blocks, "")
	for _, cb := range cover {
		if cb.Key == "notes" {
			t.Fatalf("cover should skip hidden block: %+v", cover)
		}
	}

	// Reversibly unhide and clear section + batch Order drag-and-drop in one commit.
	hiddenFalse := false
	emptySec := ""
	s2 := Snapshot{Blocks: append([]ResolvedBlock(nil), s1.Blocks...)}
	if err := ApplyBlockEditsWithOrder(&s2, []BlockEdit{
		{Key: "notes", Hidden: &hiddenFalse, Section: &emptySec},
	}, []string{"latency", "summary", "notes"}, "zh-CN"); err != nil {
		t.Fatalf("unhide + order failed: %v", err)
	}
	if s2.Blocks[0].Key != "latency" || s2.Blocks[1].Key != "summary" || s2.Blocks[2].Key != "notes" ||
		s2.Blocks[2].Hidden || s2.Blocks[2].Section != "" {
		t.Fatalf("unexpected unhide/order state: %+v", s2.Blocks)
	}
	orderDiff := compareVersions(pageDetail{Version: 2, Snapshot: s1}, pageDetail{Version: 3, Snapshot: s2})
	moved := false
	for _, bc := range orderDiff.Blocks {
		for _, ch := range bc.Changes {
			if ch == "moved" {
				moved = true
			}
		}
	}
	if !moved {
		t.Fatalf("expected moved diff after batch Order, got %+v", orderDiff.Blocks)
	}

	// Standalone order-only revision works without edits.
	s3 := Snapshot{Blocks: append([]ResolvedBlock(nil), base.Blocks...)}
	if err := ApplyBlockEditsWithOrder(&s3, nil, []string{"notes", "latency", "summary"}, "zh-CN"); err != nil {
		t.Fatalf("order-only revision failed: %v", err)
	}
	if s3.Blocks[0].Key != "notes" || s3.Blocks[2].Key != "summary" {
		t.Fatalf("unexpected order-only result: %+v", s3.Blocks)
	}

	// Reject invalid combinations and malformed inputs atomically.
	beforeSummary := "summary"
	badHTML := "<script>x</script>"
	for _, tc := range []struct {
		name  string
		edits []BlockEdit
		order []string
		want  error
	}{
		{"noop order", nil, []string{"summary", "latency", "notes"}, errRevisionConflict},
		{"short order", nil, []string{"summary", "latency"}, errInvalidEdit},
		{"duplicate order", nil, []string{"summary", "summary", "notes"}, errInvalidEdit},
		{"unknown key in order", nil, []string{"summary", "latency", "missing"}, errNotFound},
		{"order plus before", []BlockEdit{{Key: "notes", Before: &beforeSummary}}, []string{"notes", "summary", "latency"}, errInvalidEdit},
		{"before plus after", []BlockEdit{{Key: "notes", Before: &beforeSummary, After: &afterSummary}}, nil, errInvalidEdit},
		{"after self", []BlockEdit{{Key: "summary", After: &afterSummary}}, nil, errInvalidEdit},
		{"html in section", []BlockEdit{{Key: "notes", Section: &badHTML}}, nil, errInvalidEdit},
		{"empty edits and order", nil, nil, errInvalidEdit},
	} {
		snap := Snapshot{Blocks: append([]ResolvedBlock(nil), base.Blocks...)}
		if err := ApplyBlockEditsWithOrder(&snap, tc.edits, tc.order, "zh-CN"); !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, err, tc.want)
		}
	}
}
