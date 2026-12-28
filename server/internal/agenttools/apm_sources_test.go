package agenttools

import (
	"testing"

	"picus/internal/agent"
)

func TestAPMToolsPreserveScopeAndServiceMetricSource(t *testing.T) {
	const route = "GET /api/v1/telemetry/apm/capabilities"
	for _, tc := range []struct {
		args   string
		scoped bool
	}{
		{`{"view":"capabilities","service":"worker","namespace":"","environment":"test"}`, true},
		{`{"view":"capabilities","service":"worker"}`, false},
	} {
		f := newFake(map[string]reply{route: ok(`{"metrics_status":"ok"}`)})
		mustRun(t, f, "query_apm", tc.args)
		q := f.only(t).query
		if q.Has("namespace") != tc.scoped || q.Has("environment") != tc.scoped || q.Get("namespace") != "" ||
			(tc.scoped && q.Get("environment") != "test") {
			t.Fatalf("scope changed: %v", q)
		}
	}
	const body = `{"trace_metrics":{"service_label":"service"},"window_seconds":300,"items":[
		{"name":"main","status":"ok","rps":5,"error_rate":0},
		{"name":"worker","status":"degraded","rps":10,"error_rate":0.02,"trace_metrics":{"service_label":"service_name"}}
	]}`
	f := newFake(map[string]reply{servicesAPI: ok(body)})
	_, all := mustRun(t, f, "get_service_overview", `{}`)
	worker := asMap(t, asList(t, all["services"])[1])
	if asMap(t, all["trace_metrics"])["service_label"] != "service" || asMap(t, worker["trace_metrics"])["service_label"] != "service_name" {
		t.Fatalf("mixed sources = %v", all)
	}
	_, one := mustRun(t, f, "get_service_overview", `{"service":"worker"}`)
	if asMap(t, one["trace_metrics"])["service_label"] != "service_name" {
		t.Fatalf("filtered source = %v", one)
	}
	f = newFake(map[string]reply{servicesAPI: ok(`{"items":[],"window_seconds":300,"warnings":[{"code":"trace_probe_unavailable"}]}`)})
	for _, args := range []string{`{}`, `{"service":"worker"}`, `{"top_error_rate":5}`} {
		res, _ := mustRun(t, f, "get_service_overview", args)
		if res.Observation != agent.ObservationPartialScan || res.Conclusion != "" || res.Span == nil {
			t.Fatalf("failed probe produced a conclusive answer: %+v", res)
		}
	}
}
