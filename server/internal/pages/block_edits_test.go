package pages

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
)

// Exercise the two decoding modes of detail (float64) and publication (UseNumber).
func TestBlockEditsAreAtomicAndKeepOnlyFrozenValues(t *testing.T) {
	const frozen = `{"blocks":[
{"type":"chart","key":"latency","state":"ok","width":"half","refs":["E4"],"takeaway":"old scope","subject":{"object":"catalog","window":"all"},"data":{"kind":"line","annotations":[{}],"series":[{"label":"p95","points":[[1000,8],[2000,10]]},{"label":"p99","points":[[1000,11],[2000,null],[3000,18]]}]}},
{"type":"table","key":"slow","state":"ok","width":"half","refs":["E7"],"data":{"columns":[{"key":"duration"}],"rows":[{"duration":2},{"duration":null},{"duration":10}]}}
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
			`[{"key":"slow","title":"OK"},{"key":"latency","series":[99]}]`,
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
		lines, _ := json.Marshal(data["series"])
		if string(lines) != `[{"label":"p99","points":[[1000,11],[2000,null]]}]` {
			t.Fatal(string(lines))
		}
		rows, _ := json.Marshal(record(table.Data)["rows"])
		if table.Title != "慢请求" || string(rows) != `[{"duration":10},{"duration":2},{"duration":null}]` {
			t.Fatal(string(rows))
		}
	}
}
