package genui

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestOperationRowsUseOnlyObservedValues(t *testing.T) {
	at := time.Unix(1_760_000_000, 0)
	project := func(kind, tool, raw string) Operation {
		t.Helper()
		data, err := ProjectOperation(kind, tool, "E3", at, raw)
		if err != nil {
			t.Fatal(err)
		}
		var op Operation
		d := json.NewDecoder(bytes.NewReader(data))
		d.UseNumber()
		if err := d.Decode(&op); err != nil {
			t.Fatal(err)
		}
		frozen, ok := ReprojectOperation(op)
		replayed, _ := json.Marshal(frozen)
		if !ok || string(replayed) != string(data) || strings.Contains(string(replayed), "PRIVATE") {
			t.Fatalf("projection changed on replay: %s / %s", data, replayed)
		}
		return op
	}
	op := project("comparison", "query_apm", `{"view":"baseline","unit":"incorrect","items":[
		{"metric":"rps","current":0,"baseline":7},
		{"metric":"error_rate","current":0.002,"baseline":null},
		{"metric":"p95_ms","current":16},{"metric":"other","current":0}]}`)
	if op.Unit != "" || op.Items[0]["unit"] != "req/s" || op.Items[0]["current"] != json.Number("0") ||
		op.Items[1]["unit"] != "ratio" || op.Items[1]["baseline"] != nil || op.Items[2]["unit"] != "ms" || op.Items[3]["unit"] != nil {
		t.Fatalf("mixed dimensions: %+v", op)
	}
	op = project("forecast", "query_promql", `{"query":"predict_linear(total[1h], 300)","mode":"range","series":[
		{"unit":"bytes","labels":{"cluster":"blue"},"last":42,"lower":0,"upper":49,"samples":[["2026-12-21T00:00:00Z",42]],
		"data_gaps":[{"start":"2026-12-21T00:00:15Z","end":"2026-12-21T00:00:15Z","secret":"PRIVATE"}]},
		{"unit":"seconds","last":6}]}`)
	if op.Items[0]["unit"] != "bytes" || op.Items[0]["lower"] != json.Number("0") || op.Items[0]["upper"] != json.Number("49") ||
		op.Items[1]["unit"] != "seconds" || op.Items[1]["lower"] != nil || op.Items[1]["upper"] != nil {
		t.Fatalf("forecast invented or lost data: %+v", op)
	}
	op = project("distribution", "query_apm", `{"view":"latency","heatmap":[{"upper_ms":10,"points":[[1000,0],[2000,null]]},{"upper_ms":null,"points":[[1000,12]]}]}`)
	if v, ok := op.Items[1]["upper_ms"]; !ok || v != nil || op.Items[0]["unit"] != "requests" {
		t.Fatalf("wrong open bucket: %+v", op)
	}
	op = project("evidence", "get_rca_candidates", `{"candidates":[{"id":"a","supports":[{"signal":"cpu","text":"busy","query":"PRIVATE","trace_ids":["PRIVATE"]}],"against":["idle",{"text":"PRIVATE"}]}]}`)
	if op.Items[0]["supports"] == nil || op.Items[0]["against"] == nil {
		t.Fatal(op)
	}
	op = project("timeline", "get_restarts", `{"items":[{"host":"host","object_key":"systemd/app","precision":"count_only","down_at":"2026-12-21T00:00:00Z","attrs":{"secret":"PRIVATE"}}]}`)
	if op.Items[0]["precision"] != "count_only" || op.Items[0]["down_at"] == nil || op.Items[0]["up_at"] != nil {
		t.Fatal(op)
	}
	for _, raw := range []string{
		`{"query":"up{job=\"predict_linear(\"}","mode":"instant","items":[{"value":1}]}`,
		`{"query":"predict_linear(up[1h],60)","mode":"instant","items":[{"value":1,"lower":10,"upper":9}]}`,
		`{"query":"predict_linear(up[1h],60)","mode":"range","series":[{"last":1,"samples":[["2026-12-21T00:00:00Z",{"secret":"PRIVATE"}]]}]}`,
	} {
		if _, err := ProjectOperation("forecast", "query_promql", "E1", at, raw); err == nil {
			t.Fatal("accepted invalid forecast", raw)
		}
	}
	op.Captured = time.Time{}
	if _, ok := ReprojectOperation(op); ok {
		t.Fatal("invented a capture time")
	}
}
