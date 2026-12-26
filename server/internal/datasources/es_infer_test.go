package datasources

import (
	"fmt"
	"maps"
	"testing"
)

func TestInferESPreviewKeepsMappedFieldsBeforeTruncation(t *testing.T) {
	doc := map[string]any{
		"timestamp": "2026-12-26T00:00:00Z", "msg": "example log line", "severity": "info",
		"service": map[string]any{"name": "orders", "environment": "prod"},
		"host":    map[string]any{"name": "nested"}, "host.name": "literal",
		"trace_id": "0123456789abcdef",
	}
	want := map[string]any{
		"timestamp": doc["timestamp"], "msg": doc["msg"], "severity": doc["severity"],
		"service.name": "orders", "service.environment": "prod", "host.name": "literal", "trace_id": doc["trace_id"],
	}
	for i := range 15 {
		key := fmt.Sprintf("a%02d", i)
		doc[key] = i
		if i < 5 {
			want[key] = i
		}
	}
	for range 30 {
		_, _, _, _, rows := inferESFieldsFromDocs([]map[string]any{doc, {"other": 1}})
		if len(rows) != 2 || !maps.Equal(rows[0], want) || !maps.Equal(rows[1], map[string]any{"other": 1}) {
			t.Fatalf("unexpected sample preview: %v", rows)
		}
	}
}
