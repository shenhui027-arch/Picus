package skilltool

import (
	"strings"
	"testing"
)

func TestObservabilityReadOnlyRequests(t *testing.T) {
	for _, tc := range []struct {
		component, path string
		query           map[string]string
		want            bool
	}{
		{"prometheus", "/api/v1/query", map[string]string{"query": `up{job="sample"}`, "timeout": "5s", "limit": "100"}, true},
		{"prometheus", "/api/v1/query", map[string]string{"query": strings.Repeat("a", 501), "timeout": "5s", "limit": "1"}, false},
		{"prometheus", "/api/v1/query", map[string]string{"query": "up", "limit": "1"}, false},
		{"prometheus", "/-/reload", nil, false},
		{"prometheus", "/api/v1/query_range", nil, false},
		{"alertmanager", "/api/v2/silences", map[string]string{"state": "pending"}, true},
		{"alertmanager", "/api/v2/silences", map[string]string{"state": "all"}, false},
		{"alertmanager", "/-/reload", nil, false},
		{"grafana", "/api/datasources/uid/sample-ds/health", nil, true},
		{"grafana", "/api/datasources/uid/sample%2fhealth/health", nil, false},
		{"grafana", "/api/datasources/proxy/1", nil, false},
		{"grafana", "/api/admin/provisioning/datasources/reload", nil, false},
		{"loki", "/loki/api/v1/index/stats", map[string]string{"query": `{job="sample"}`, "start": "60", "end": "0"}, true},
		{"loki", "/loki/api/v1/index/stats", map[string]string{"query": `{job="sample"}`, "start": "0", "end": "60"}, false},
		{"loki", "/loki/api/v1/index/stats", map[string]string{"query": `{job="sample"} |= "sensitive"`, "start": "60", "end": "0"}, false},
		{"loki", "/ingester/shutdown", nil, false},
		{"loki", "/ring", nil, true},
		{"loki", "/ring", map[string]string{"forget": "instance"}, false},
		{"tempo", "/metrics-generator/ring", nil, true},
		{"tempo", "/metrics-generator/ring", map[string]string{"forget": "instance"}, false},
		{"tempo", "/ingester/flush", nil, false},
		{"otel-collector", "/debug/pipelinez", nil, true},
		{"otel-collector", "/debug/pipelinez", map[string]string{"cmd": "dump"}, false},
		{"otel-collector", "/debug/tracez", nil, false},
		{"otel-collector", "/config", nil, false},
		{"docker", "/containers/picus/json", nil, true},
		{"docker", "/containers/picus/stats", map[string]string{"stream": "false", "one-shot": "true"}, true},
		{"docker", "/containers/picus/stats", map[string]string{"stream": "false"}, false},
		{"docker", "/containers/picus/top", map[string]string{"ps_args": "-ef"}, false},
		{"docker", "/containers/picus/logs", map[string]string{"stdout": "true", "tail": "200"}, true},
		{"docker", "/containers/picus/logs", map[string]string{"stderr": "false", "tail": "20"}, false},
		{"docker", "/containers/picus/logs", map[string]string{"stdout": "true", "tail": "20", "follow": "false"}, false},
		{"docker", "/containers/picus/logs", map[string]string{"stdout": "true", "tail": "201"}, false},
		{"docker", "/containers/picus/start", nil, false},
		{"docker", "/containers/picus/archive", nil, false},
		{"docker", "/containers/json", map[string]string{"filters": `{"status":["restarting"],"name":["picus"]}`}, true},
		{"docker", "/containers/json", map[string]string{"filters": `{"label":["secret"]}`}, false},
		{"docker", "/containers/json", map[string]string{"filters": `{"status":["restarting"],"status":["running"]}`}, false},
		{"docker", "/events", map[string]string{"since": "-86400", "until": "now"}, true},
		{"docker", "/events", map[string]string{"since": "-86401", "until": "now"}, false},
		{"docker", "/events", map[string]string{"since": "-5"}, false},
	} {
		t.Run(tc.component+tc.path, func(t *testing.T) {
			v := CheckRequest(tc.component, Request{HTTP: &HTTPRequest{Path: tc.path, Query: tc.query}})
			if (v == nil) != tc.want {
				t.Fatalf("result for %v = %v, want allowed=%v", tc.query, v, tc.want)
			}
		})
	}
}

func TestKeepalivedReadOnlyRequests(t *testing.T) {
	for _, tc := range []struct {
		req  KeepalivedRequest
		want bool
	}{
		{KeepalivedRequest{Type: "process"}, true},
		{KeepalivedRequest{Type: "vip"}, true},
		{KeepalivedRequest{Type: "log", Lines: "200", Filter: "errors"}, true},
		{KeepalivedRequest{Type: "log", Lines: "201", Filter: "all"}, false},
		{KeepalivedRequest{Type: "log", Lines: "1", Filter: "follow"}, false},
		{KeepalivedRequest{Type: "config", Lines: "1"}, false},
		{KeepalivedRequest{Type: "signal"}, false},
	} {
		if v := CheckRequest("keepalived", Request{Keepalived: &tc.req}); (v == nil) != tc.want {
			t.Errorf("result for %+v = %v, want allowed=%v", tc.req, v, tc.want)
		}
	}
}
