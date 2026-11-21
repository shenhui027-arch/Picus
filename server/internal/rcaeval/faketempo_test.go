package rcaeval

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTempoResourceScope(t *testing.T) {
	t0 := time.Unix(100, 0)
	prod := &node{name: "payments", env: environment, namespace: "checkout", ops: []op{{method: "GET", route: "/pay"}}}
	stg := &node{name: prod.name, env: staging, namespace: "checkout-stg", ops: prod.ops}
	cat := newCatalog(&topo{nodes: []*node{prod, stg}}, []instInfo{{"payments-1", "prod-node-01"}, {"payments-2", "stg-node-01"}}, nil)
	prodSpan := spanRec{node: 0, inst: 0, kind: spanServer, start: 1, end: 2, peer: -1, msg: -1}
	stgSpan := spanRec{node: 1, inst: 1, kind: spanServer, start: 11, end: 12, peer: -1, msg: -1}
	store := &traceStore{catalog: cat, t0: t0, byID: map[string]int{}, traces: []*trace{
		{hex: strings.Repeat("1", 32), start: 1, end: 2, spans: []spanRec{prodSpan}},
		{hex: strings.Repeat("2", 32), start: 11, end: 12, spans: []spanRec{stgSpan}},
	}}
	store.index()
	tempo := &Tempo{store: store}
	scope := serviceScope()
	for _, attr := range scope.Environment.Attributes {
		for _, tc := range []struct {
			op, value string
		}{{"=", environment}, {"!=", staging}, {"=~", "prod.*"}, {"!~", "stag.*"}} {
			q := fmt.Sprintf("{resource.%s %s %q}", attr, tc.op, tc.value)
			conds, err := parseTraceQL(q)
			if err != nil || len(conds) != 1 {
				t.Errorf("parse %s: %v", q, err)
				continue
			}
			if !conds[0].match(store, &prodSpan) || conds[0].match(store, &stgSpan) {
				t.Errorf("%s did not select only production", q)
			}
		}
	}
	for _, attr := range scope.Namespace.Attributes {
		q := fmt.Sprintf("{resource.%s = %q}", attr, stg.namespace)
		conds, err := parseTraceQL(q)
		if err != nil || len(conds) != 1 || conds[0].match(store, &prodSpan) || !conds[0].match(store, &stgSpan) {
			t.Errorf("%s did not select only staging: %v", q, err)
		}
	}

	attr := scope.Environment.Attributes[0]
	var old struct{ TagValues []string }
	getTwinJSON(t, tempo, "/api/search/tag/"+attr+"/values", nil, &old)
	if want := []string{environment, staging}; !slices.Equal(old.TagValues, want) {
		t.Errorf("legacy values = %v, want %v", old.TagValues, want)
	}
	window := url.Values{"start": {"110"}, "end": {"120"}}
	for _, tc := range []struct {
		attr string
		want []string
	}{{attr, []string{staging}}, {scope.Namespace.Attributes[0], []string{stg.namespace}}, {"service.name", []string{prod.name}},
		{"host.name", []string{"stg-node-01"}}, {"unknown", nil}} {
		var response struct {
			TagValues []struct{ Type, Value string }
		}
		getTwinJSON(t, tempo, "/api/v2/search/tag/resource."+tc.attr+"/values", window, &response)
		values := make([]string, 0, len(response.TagValues))
		for _, tag := range response.TagValues {
			if tag.Type != "string" {
				t.Errorf("tag %s: type = %q", tc.attr, tag.Type)
			}
			values = append(values, tag.Value)
		}
		if response.TagValues == nil || !slices.Equal(values, tc.want) {
			t.Errorf("tag %s in window = %v, want %v", tc.attr, values, tc.want)
		}
	}

	for i, n := range []*node{prod, stg} {
		var response struct {
			Batches []struct {
				Resource struct{ Attributes []otlpKV }
			}
		}
		getTwinJSON(t, tempo, "/api/traces/"+store.traces[i].hex, nil, &response)
		if len(response.Batches) != 1 {
			t.Fatalf("trace %d has %d resource batches", i, len(response.Batches))
		}
		attrs := map[string]any{}
		for _, kv := range response.Batches[0].Resource.Attributes {
			attrs[kv.Key] = kv.Value["stringValue"]
		}
		if attrs["service.name"] != n.name || attrs[scope.Namespace.Attributes[0]] != n.namespace || attrs[attr] != n.env {
			t.Errorf("trace %d resource = %v", i, attrs)
		}
	}
}
