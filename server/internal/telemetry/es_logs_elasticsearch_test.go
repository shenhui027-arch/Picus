package telemetry

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"picus/internal/config"
)

func TestESLogElasticsearchRotatedPIT(t *testing.T) {
	var closed atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /logs-*/_pit":
			_, _ = io.WriteString(w, `{"id":"opened","_shards":{"total":2,"successful":1,"failed":1}}`)
		case "POST /_search":
			var req struct {
				PIT   map[string]string `json:"pit"`
				Sort  []map[string]any  `json:"sort"`
				After []json.RawMessage `json:"search_after"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Sort) != 2 || req.Sort[1]["_shard_doc"] != "asc" {
				http.Error(w, "expected Elasticsearch PIT sort", http.StatusBadRequest)
				return
			}
			stamp, _ := req.Sort[0]["@timestamp"].(map[string]any)
			if stamp["numeric_type"] != "date_nanos" || stamp["format"] != "strict_date_optional_time_nanos" {
				http.Error(w, "expected a single date/date_nanos format", http.StatusBadRequest)
				return
			}
			if req.PIT["id"] == "opened" && len(req.After) == 0 {
				_, _ = io.WriteString(w, `{"pit_id":"page-one","_shards":{"total":1,"successful":1},"hits":{"hits":[
					{"_index":"logs-1","_id":"a","sort":["2026-09-21T14:30:00.123000000Z",4294967297]},
					{"_index":"logs-1","_id":"b","sort":["2026-09-21T14:30:00.123000001Z",4294967298]}
				]}}`)
				return
			}
			if req.PIT["id"] != "page-one" || len(req.After) != 2 || string(req.After[0]) != `"2026-09-21T14:30:00.123000000Z"` || string(req.After[1]) != "4294967297" {
				http.Error(w, "wrong PIT or search_after", http.StatusBadRequest)
				return
			}
			_, _ = io.WriteString(w, `{"pit_id":"page-two","_shards":{"total":1,"successful":1},"hits":{"hits":[{"_index":"logs-1","_id":"b","sort":["2026-09-21T14:30:00.123000001Z",4294967298]}]}}`)
		case "DELETE /_pit":
			var body map[string]string
			closed.Store(json.NewDecoder(r.Body).Decode(&body) == nil && body["id"] == "page-two")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	m := newESTestModule(config.Component{
		Name: "Elasticsearch", URL: server.URL,
		LogSource: &config.LogSourceConfig{Indices: []string{"logs-*"}},
	})
	store, err := m.resolveESStore("", "")
	if err != nil {
		t.Fatal(err)
	}
	base := time.Unix(1790001000, 123000001)
	f := esQueryFilter{Start: base.Add(-time.Second), End: base.Add(time.Second)}
	first, err := m.searchESPage(t.Context(), store, f, 1, "asc", "", true)
	if err != nil || first.NextCursor == "" || first.Coverage.ShardsFailed != 1 {
		t.Fatalf("first page: %+v (%v)", first, err)
	}
	last, err := m.searchESPage(t.Context(), store, f, 1, "asc", first.NextCursor, true)
	if err != nil || last.NextCursor != "" || last.Coverage.ShardsFailed != 1 || !closed.Load() {
		t.Fatalf("last page: %+v (%v), closed latest PIT: %t", last, err, closed.Load())
	}
	if len(first.Items) != 1 || len(last.Items) != 1 || first.Items[0].ns != base.UnixNano()-1 || last.Items[0].ns != base.UnixNano() {
		t.Fatal("formatted sort lost nanosecond precision")
	}
}
