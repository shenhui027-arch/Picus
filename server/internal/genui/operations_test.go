package genui

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestOperationPreservesSourceAndRestrictsPayload(t *testing.T) {
	raw := `{"trace_id":"abc","omitted_spans":2,"spans":[{"service":"cart","duration_ms":0.002,"offset_ms":0,"attributes":{"secret":"forbidden"},"span_id":"10","operation":"get"}]}`
	at := time.Unix(1734300012, 0)
	projected := EvidenceOperation("get_trace", "E3", at, raw)
	var op Operation
	if json.Unmarshal(projected, &op) != nil || op.Ref != "E3" || op.Kind != "trace" || op.TraceID != "abc" || !op.Partial || !op.Captured.Equal(at) || len(op.Items) != 1 || op.Items[0]["duration_ms"] != 0.002 || strings.Contains(string(projected), "forbidden") {
		t.Fatal(string(projected))
	}
	for _, tc := range []struct{ kind, tool, raw string }{
		{"logs", "get_trace", raw}, {"trace", "query_logql", raw}, {"trace", "get_trace", raw[:30]},
		{"forecast", "query_promql", `{"query":"up","mode":"instant","items":[{"value":0}]}`},
		{"resources", "query_promql", `{"mode":"range","series":[]}`},
	} {
		if _, err := ProjectOperation(tc.kind, tc.tool, "E2", at, tc.raw); err == nil {
			t.Fatal(tc)
		}
	}
}
