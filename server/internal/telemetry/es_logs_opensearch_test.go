package telemetry

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"picus/internal/config"
)

func TestESLogOpenSearch219ShardTies(t *testing.T) {
	base := fixedNow.Add(-time.Minute)
	doc := func(index, id string, localDoc int64, offset time.Duration) fakeESDoc {
		return makeDoc(index, id, localDoc, base.Add(offset), index == "logs-ms", "svc", "info", "", "", "", index+"/"+id)
	}
	// A Lucene doc number can repeat across shards. Even the same _id can
	// occur in two indices. Make the group larger than a one-row page plus its lookahead.
	cluster := newFakeESCluster("opensearch", "2.19.0", []fakeESDoc{
		doc("logs-ns", "later", 1, time.Nanosecond),
		doc("logs-ms", "b", 0, 0),
		doc("logs-ns", "b", 0, 0),
		doc("logs-ms", "a", 0, 0),
		doc("logs-ns", "earlier", 2, -time.Nanosecond),
	})
	defer cluster.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/_search" {
			data, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(data))
			var req struct {
				Sort []map[string]any `json:"sort"`
			}
			if err := json.Unmarshal(data, &req); err != nil || len(req.Sort) != 2 {
				http.Error(w, "missing sort", http.StatusBadRequest)
				return
			}
			stamp, _ := req.Sort[0]["@timestamp"].(map[string]any)
			if _, hasFormat := stamp["format"]; hasFormat || stamp["numeric_type"] != "date_nanos" || req.Sort[1]["_doc"] != stamp["order"] {
				http.Error(w, "unsupported OpenSearch 2.19 sort", http.StatusBadRequest)
				return
			}
			// Change the merge order of ties on every request within the same PIT.
			cluster.mu.Lock()
			for _, docs := range cluster.pits {
				slices.Reverse(docs)
			}
			cluster.mu.Unlock()
		}
		cluster.serve(w, r)
	}))
	defer server.Close()
	m := newESTestModule(config.Component{
		Name: "OpenSearch", URL: server.URL,
		LogSource: &config.LogSourceConfig{Engine: "opensearch", Indices: []string{"logs-*"}},
	})
	store, err := m.resolveESStore("opensearch", "")
	if err != nil {
		t.Fatal(err)
	}
	f := esQueryFilter{Start: base.Add(-time.Second), End: base.Add(time.Second)}
	want := []string{"logs-ns/earlier", "logs-ms/a", "logs-ms/b", "logs-ns/b", "logs-ns/later"}
	for _, order := range []string{"asc", "desc"} {
		cursor := ""
		for i, line := range want {
			page, err := m.searchESPage(t.Context(), store, f, 1, order, cursor, true)
			if err != nil || len(page.Items) != 1 || page.Items[0].Line != line || page.HitsTotal != int64(len(want)) {
				t.Fatalf("%s page %d: want %s, got %+v (%v)", order, i, line, page, err)
			}
			cursor = page.NextCursor
			if (cursor == "") != (i == len(want)-1) {
				t.Fatalf("%s page %d: wrong end of snapshot", order, i)
			}
		}
		slices.Reverse(want)
	}
	rec, err := m.fetchESRecord(t.Context(), store, "logs-ms", "b", "")
	if err != nil || !rec.Available {
		t.Fatalf("anchor unavailable: %+v (%v)", rec, err)
	}
	ctx, err := m.fetchESContext(t.Context(), store, *rec.Item, 2, 2, 10)
	if err != nil || len(ctx.Before) != 1 || ctx.Before[0].Line != want[0] ||
		len(ctx.SameTime) != 2 || ctx.SameTime[0].Line != want[1] || ctx.SameTime[1].Line != want[3] ||
		len(ctx.After) != 1 || ctx.After[0].Line != want[4] || ctx.SameTimeTruncated {
		t.Fatalf("wrong neighbors: %+v (%v)", ctx, err)
	}
}
