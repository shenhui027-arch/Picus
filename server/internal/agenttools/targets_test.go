package agenttools

import (
	"reflect"
	"testing"

	"picus/internal/agent"
)

func TestPromQLSelectorTargets(t *testing.T) {
	for _, tc := range []struct {
		query string
		want  []agent.Target
	}{
		{`up{service="api",service!="db"}`, []agent.Target{{Labels: map[string]string{"service": "api"}}}},
		{`up{service=~"api|db"}`, []agent.Target{
			{Labels: map[string]string{"service": "api"}}, {Labels: map[string]string{"service": "db"}},
		}},
		{`up{service=~"ap.*"}`, nil},
		{`sum(up{service="api",namespace=~"shop|data",namespace!="data"})`,
			[]agent.Target{{Labels: map[string]string{"service": "api", "namespace": "shop"}}}},
		{`sum(up{service="api",instance="node-10:8080",namespace="shop"}) + sum(up{service="db",instance="node-1:3306"})`, []agent.Target{
			{Labels: map[string]string{"service": "api", "instance": "node-10:8080", "namespace": "shop"}},
			{Labels: map[string]string{"service": "db", "instance": "node-1:3306"}},
		}},
		{`up{service=~"api|db",host="node-1"}`, []agent.Target{
			{Labels: map[string]string{"service": "api", "host": "node-1"}},
			{Labels: map[string]string{"service": "db", "host": "node-1"}},
		}},
		{`sum(up{service=~"api|db",instance=~"node-10|node-11"})`, []agent.Target{
			{Labels: map[string]string{"service": "api", "instance": "node-10"}},
			{Labels: map[string]string{"service": "db", "instance": "node-10"}},
			{Labels: map[string]string{"service": "api", "instance": "node-11"}},
			{Labels: map[string]string{"service": "db", "instance": "node-11"}},
		}},
		{`sum(up{service=~"api|db",service!="db",instance=~"node-10|node-11",instance!="node-11"})`,
			[]agent.Target{{Labels: map[string]string{"service": "api", "instance": "node-10"}}}},
		{`up{service=~"a|b|c|d|e|f|g",instance=~"a|b|c|d|e|f|g",pod=~"a|b|c|d|e|f|g"}`, nil},
		{`up{service="api",service!="api"}`, nil},
		{`sum(rate(x{service!="db"}[5m]))`, nil},
		{`up{service="api",namespace="shop"} + up{service="db",namespace="data"}`, []agent.Target{
			{Labels: map[string]string{"service": "db", "namespace": "data"}},
			{Labels: map[string]string{"service": "api", "namespace": "shop"}},
		}},
	} {
		t.Run(tc.query, func(t *testing.T) {
			got := dedupeTargets(promQLTargets(tc.query, nil))
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("targets = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestQueryPromQLTargets(t *testing.T) {
	const query = `{"query":"up{service=\"api\",service!=\"db\"}"}`
	api := []agent.Target{{Labels: map[string]string{"service": "api"}}}
	for _, tc := range []struct {
		name, route, args, body string
		want                    []agent.Target
	}{
		{"range labels", promRange, query, `{"items":[` + flatSeries(`{"service":"api"}`, 1, 0, 1) + `],"step":15}`, api},
		{"range selector", promRange, query, `{"items":[` + flatSeries(`{}`, 1, 0, 1) + `],"step":15}`, api},
		{"aggregate selector", promRange, `{"query":"sum(up{service=\"api\",instance=\"node-10:8080\"})"}`,
			`{"items":[` + flatSeries(`{}`, 1, 0, 1) + `],"step":15}`,
			[]agent.Target{{Labels: map[string]string{"service": "api", "instance": "node-10:8080"}}}},
		{"range empty", promRange, query, `{"items":[],"step":15}`, nil},
		{"instant labels win", promInstant, `{"query":"up{service=~\"api|db\"}","instant":true}`,
			`{"items":[{"labels":{"service":"api"},"value":1}]}`, api},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := runWith(t, newFake(map[string]reply{tc.route: ok(tc.body)}), Verdicts{Off: true}, "query_promql", tc.args)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(res.Targets, tc.want) {
				t.Errorf("targets = %+v, want %+v", res.Targets, tc.want)
			}
		})
	}
}

func TestQueryLogQLTargets(t *testing.T) {
	for _, tc := range []struct {
		name, query, body string
		labels            map[string]string
	}{
		{"stream labels", `{"query":"{service_name=\"api\"} |= \"db\""}`,
			`{"items":[{"service":"api","labels":{"service_name":"api"},"line":"db connection failed"}]}`,
			map[string]string{"service_name": "api"}},
		{"selector with a quoted brace", `{"query":"{service_name=\"api\",namespace=\"shop}floor\"} != \"db\""}`,
			`{"items":[{"line":"request finished"}]}`,
			map[string]string{"service_name": "api", "namespace": "shop}floor"}},
		{"selector constraints stay together", `{"query":"{service_name=\"api\",pod_name=\"api-10\",namespace=\"shop\"} |= \"api-1\""}`,
			`{"items":[{"line":"api-1 refused"}]}`,
			map[string]string{"service_name": "api", "pod_name": "api-10", "namespace": "shop"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(map[string]reply{lokiQuery: ok(tc.body)})
			res, err := runWith(t, f, Verdicts{Off: true}, "query_logql", tc.query)
			if err != nil {
				t.Fatal(err)
			}
			want := []agent.Target{{Labels: tc.labels}}
			if !reflect.DeepEqual(res.Targets, want) {
				t.Errorf("targets = %+v, want %+v", res.Targets, want)
			}
		})
	}
}
