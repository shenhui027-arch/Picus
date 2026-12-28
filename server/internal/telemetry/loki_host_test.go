package telemetry

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
)

func TestLokiHostScopeAcrossPagesAndAggregations(t *testing.T) {
	const (
		rangePath   = "/loki/api/v1/query_range"
		instantPath = "/loki/api/v1/query"
		query       = `{service_name=~".+"} | host_name="node-2"`
		// A stream's explicit host_name takes precedence over the collector's host.
		scoped  = `{service_name=~".+"} | (host_name="node-2" or (host_name="" and host="node-2"))`
		streams = `{"data":{"resultType":"streams","result":[
			{"stream":{"service_name":"api","host":"node-2"},"values":[["1790000002000000000","alloy"]]},
			{"stream":{"service_name":"api","host_name":"node-2","host":"collector"},"values":[["1790000002000000000","otel"]]}
		]}}`
	)
	logs := newFakeStore(map[string]canned{rangePath: {200, streams}})
	defer logs.Close()
	m := newModule("", logs.URL, "")
	native := "/?query=" + url.QueryEscape(query) + rangeQuery + "&limit=1"
	target := native + "&loki_host_scope=1"
	first := readTelemetryPage(t, m.logQuery, target, "")
	cursor := first["next_cursor"].(string)
	next := readTelemetryPage(t, m.logQuery, target, cursor)
	item := func(page map[string]any) map[string]any { return page["items"].([]any)[0].(map[string]any) }
	if cursor == "" || next["next_cursor"] != "" || item(first)["line"] != "alloy" || item(next)["line"] != "otel" {
		t.Fatalf("pages: %v then %v", first, next)
	}
	for _, page := range []map[string]any{first, next} {
		if host := item(page)["host"]; host != "node-2" {
			t.Fatalf("host in returned log = %v", host)
		}
	}
	if labels := item(next)["labels"].(map[string]any); labels["host"] != "collector" {
		t.Fatalf("unexpected change to source labels: %v", labels)
	}
	// A matching editor string or matching upstream expression alone is insufficient.
	for _, other := range []string{native, "/?query=" + url.QueryEscape(scoped) + rangeQuery + "&limit=1"} {
		if rec := call(m.logQuery, other+"&cursor="+url.QueryEscape(cursor)); rec.Code != http.StatusBadRequest || decode(t, rec)["code"] != "telemetry.invalid_cursor" {
			t.Fatalf("cursor reused with a different query scope: %d %s", rec.Code, rec.Body.String())
		}
	}
	readTelemetryPage(t, m.logQuery, native, "")
	readTelemetryPage(t, m.logSearch, native+"&host=node-2", "")
	readTelemetryPage(t, m.logSearch, "/?source=loki&host=node-2&trace_id=abc"+rangeQuery, "")
	if body := readTelemetryPage(t, m.logSamples, target, ""); body["query"] != query {
		t.Fatalf("sample replay changed the caller's query: %v", body)
	}
	// Sample retrieval may perform extra lookups for multiline continuations.
	want := []string{scoped, scoped, query, query, scoped + ` | trace_id="abc"`, scoped}
	if got := logs.queries(rangePath); len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
		t.Fatalf("log/sample requests = %q", got)
	} else if len(got) == len(want) || !strings.HasSuffix(got[len(want)], strings.TrimPrefix(scoped, `{service_name=~".+"}`)) {
		t.Fatalf("sample continuation missing its host scope: %q", got[len(want):])
	}

	for request, expected := range map[string]string{target: scoped, native: query} {
		metrics := newFakeStore(map[string]canned{
			rangePath:   {200, `{"data":{"resultType":"matrix","result":[]}}`},
			instantPath: {200, `{"data":{"resultType":"vector","result":[]}}`},
		})
		defer metrics.Close()
		m := newModule("", metrics.URL, "")
		for _, h := range []handlerFunc{m.logVolume, m.logFacets, m.logStats} {
			readTelemetryPage(t, h, request, "")
		}
		queries := append(metrics.queries(rangePath), metrics.queries(instantPath)...)
		if len(queries) != 5 {
			t.Fatalf("volume, facets and stats requests = %q", queries)
		}
		for _, q := range queries {
			if !strings.Contains(q, "count_over_time(("+expected+")[") {
				t.Errorf("wrong aggregation for %s: %s", request, q)
			}
		}
	}
}

func TestLokiHostScopeSingleLabelStreams(t *testing.T) {
	const (
		path   = "/loki/api/v1/query_range"
		scoped = `{service_name="api"} | (host_name="node-2" or (host_name="" and host="node-2")) |= "timeout"`
	)
	for _, label := range []string{"host_name", "host"} {
		t.Run(label, func(t *testing.T) {
			streams := `{"data":{"resultType":"streams","result":[{"stream":{"service_name":"api","` + label + `":"node-2"},"values":[["1790000002000000000","timeout"]]}]}}`
			logs := newFakeStore(map[string]canned{path: {200, streams}})
			defer logs.Close()
			m := newModule("", logs.URL, "")
			body := readTelemetryPage(t, m.logSearch, "/?source=loki&service=api&host=node-2&q=timeout"+rangeQuery, "")
			items := body["items"].([]any)
			if len(items) != 1 || items[0].(map[string]any)["host"] != "node-2" || body["next_cursor"] != "" {
				t.Fatalf("unexpected host page: %v", body)
			}
			if got := logs.queries(path); !slices.Equal(got, []string{scoped}) {
				t.Fatalf("unexpected Loki requests: %q", got)
			}
		})
	}
}

func TestLokiHostScopeEmptyResultsDoNotRetryOrBroaden(t *testing.T) {
	const (
		path   = "/loki/api/v1/query_range"
		query  = `{service_name=~".+"} | host_name="node-2"`
		scoped = `{service_name=~".+"} | (host_name="node-2" or (host_name="" and host="node-2"))`
	)
	logs := newFakeStore(map[string]canned{path: {200, `{"data":{"resultType":"streams","result":[]}}`}})
	defer logs.Close()
	m := newModule("", logs.URL, "")
	target := "/?query=" + url.QueryEscape(query) + rangeQuery
	for _, body := range []map[string]any{
		readTelemetryPage(t, m.logQuery, target, ""),
		readTelemetryPage(t, m.logSearch, "/?source=loki&host=node-2"+rangeQuery, ""),
		readTelemetryPage(t, m.logSamples, target, ""),
		readTelemetryPage(t, m.logSamples, target+"&loki_host_scope=1", ""),
	} {
		if body["total"] != float64(0) || len(body["items"].([]any)) != 0 {
			t.Fatalf("expected an empty result: %v", body)
		}
	}
	if got := logs.queries(path); !slices.Equal(got, []string{query, scoped, query, scoped}) {
		t.Fatalf("unexpected Loki requests: %q", got)
	}
}

func TestLokiHostScopePreservesNativeLogQL(t *testing.T) {
	const path = "/loki/api/v1/query_range"
	logs := newFakeStore(map[string]canned{path: {200, lokiStreams}})
	defer logs.Close()
	m := newModule("", logs.URL, "")
	queries := []string{
		`{service_name="api"} | host_name="node-2"`,
		`{service_name="api"} | host_name="node-2" |= "timeout"`,
		`{service_name="api",host_name="node-2"}`,
		`{service_name="api"} | host="node-2"`,
		`{service_name="api"} | host_name=~"node-.*"`,
		`{service_name="api"} |= " | host_name=\"node-2\""`,
		`{service_name="api"} | json | host_name="node-2"`,
		`{service_name="api"} | host_name="node-2" or host_name="node-3"`,
	}
	for _, q := range queries {
		readTelemetryPage(t, m.logQuery, "/?query="+url.QueryEscape(q)+rangeQuery, "")
	}
	if got := logs.queries(path); !slices.Equal(got, queries) {
		t.Errorf("native LogQL changed: %q", got)
	}
}
