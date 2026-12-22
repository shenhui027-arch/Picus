package pages

import (
	"errors"
	"testing"
)

func TestTakeawayOnlyChangesSelectedCaption(t *testing.T) {
	updateTakeaway := func(s *Snapshot, key, text string) error {
		return ApplyBlockEdits(s, []BlockEdit{{Key: key, Takeaway: &text}}, "en")
	}
	p := pageDetail{Snapshot: Snapshot{Blocks: []ResolvedBlock{
		{Key: "a", Takeaway: "old", Refs: []string{"E3"}, Data: 42, Interpolations: []Interpolation{{At: "takeaway"}, {At: "title"}}},
		{Key: "b", Takeaway: "unchanged"},
	}}, hiddenBlocks: map[string]bool{"b": true}}
	if _, ok := p.lookupBlock("b", BlockSlice{}); ok {
		t.Fatal("hidden block exposed")
	}
	if err := updateTakeaway(&p.Snapshot, "a", "new"); err != nil {
		t.Fatal(err)
	}
	b := p.Snapshot.Blocks[0]
	if b.Takeaway != "new" || b.Data != 42 || b.Refs[0] != "E3" || len(b.Interpolations) != 1 || b.Interpolations[0].At != "title" || p.Snapshot.Blocks[1].Takeaway != "unchanged" {
		t.Fatal(p.Snapshot)
	}
	if !errors.Is(updateTakeaway(&p.Snapshot, "a", "new"), errRevisionConflict) {
		t.Fatal("duplicate revision")
	}
	if !errors.Is(updateTakeaway(&p.Snapshot, "c", "new"), errNotFound) {
		t.Fatal("unknown target")
	}
}

func TestBlockSliceReadsOnlyOriginalRowsAndWindow(t *testing.T) {
	from, to := int64(1000), int64(2000)
	points := []any{[]any{float64(1000), 0}, []any{float64(2000), nil}, []any{float64(3000), 99}}
	chart := ResolvedBlock{Type: "chart", Data: map[string]any{"kind": "line", "series": []any{map[string]any{"points": points}}}}
	part := BlockSlice{Field: "series", Rows: []int{0}, From: &from, To: &to}
	data, ok := part.project(chart)
	if !ok {
		t.Fatal("chart selection rejected")
	}
	vals := list(record(list(data["series"])[0])["points"])
	if len(vals) != 2 || list(vals[0])[1] != 0 || list(vals[1])[1] != nil {
		t.Fatalf("window changed: %v", vals)
	}
	for _, interval := range [][2]int64{{0, 2000}, {1000, 4000}, {1001, 3000}, {2000, 2000}} {
		part.From, part.To = &interval[0], &interval[1]
		if _, ok := part.project(chart); ok {
			t.Errorf("unmatched endpoints or gap-only interval accepted: %v", interval)
		}
	}
	table := ResolvedBlock{Type: "table", Data: map[string]any{"columns": []any{map[string]any{"key": "name"}}, "rows": []any{map[string]any{"name": "first"}, map[string]any{"name": "second", "other": "hidden"}}}}
	for _, indices := range [][]int{{1, 1}, {-1}, {2}} {
		if _, ok := (BlockSlice{Field: "rows", Rows: indices}).project(table); ok {
			t.Errorf("invalid rows accepted: %v", indices)
		}
	}
	result, ok := (BlockSlice{Field: "rows", Rows: []int{1}}).project(table)
	if !ok || len(list(result["rows"])) != 1 || record(list(result["rows"])[0])["name"] != "second" || len(record(list(result["rows"])[0])) != 1 {
		t.Fatal(result)
	}
}
