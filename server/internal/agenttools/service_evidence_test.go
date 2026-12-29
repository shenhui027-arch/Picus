package agenttools_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/auth"
	"picus/internal/incidents"
	"picus/internal/investigate"
)

func TestServiceObservationNoFaultScope(t *testing.T) {
	now := time.Date(2026, 11, 13, 2, 30, 0, 0, time.UTC)
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/telemetry/apm/endpoints", "/api/v1/telemetry/apm/edges":
			fmt.Fprintf(w, `{"window":[%d,%d],"total":1,"items":[{"requests":3,"error_rate":0}]}`,
				now.Add(-5*time.Minute).UnixMilli(), now.UnixMilli())
		case "/api/v1/telemetry/services":
			fmt.Fprint(w, `{"window_seconds":300,"items":[{"name":"payments","namespace":"shop","environment":"staging","status":"ok","rps":1,"error_rate":0}]}`)
		default:
			t.Fatalf("unexpected request: %s", r.URL)
		}
	})
	tools := map[string]agent.Tool{}
	for _, tool := range agenttools.Builtin(api, nil, func() time.Time { return now }) {
		tools[tool.Name] = tool
	}
	const endpoints = `{"view":"endpoints","service":"payments","namespace":"shop","environment":"staging","lookback_minutes":5}`
	const edges = `{"view":"edges","client":"checkout","client_deployment_environment":"prod","server":"payments","server_service_namespace":"shop","server_deployment_environment":"staging","lookback_minutes":5}`
	const overview = `{"service":"payments","lookback_minutes":60}`
	report := json.RawMessage(`{"conclusion":"no_fault","no_fault":"未见异常","evidence":[{"ref":"E1","finding":"服务请求未见错误"}]}`)
	for _, tc := range []struct {
		tool, args, namespace, environment string
		resolved                           time.Time
		supported                          bool
	}{
		{"query_apm", endpoints, "shop", "prod", now, false},
		{"query_apm", endpoints, "other", "staging", now, false},
		{"query_apm", endpoints, "shop", "staging", now, true},
		{"query_apm", `{"view":"endpoints","service":"payments","namespace":"shop","environment":""}`, "shop", "prod", now, false},
		{"query_apm", `{"view":"endpoints","service":"payments","namespace":"shop"}`, "shop", "prod", now, true},
		{"query_apm", edges, "shop", "prod", now, false},
		{"query_apm", edges, "shop", "staging", now, true},
		{"query_apm", `{"view":"edges","client":"checkout","server":"payments","server_service_namespace":""}`, "shop", "prod", now, false},
		{"get_service_overview", overview, "shop", "staging", now.Add(-20 * time.Minute), false},
		{"get_service_overview", overview, "shop", "staging", now, true},
	} {
		tool, ok := tools[tc.tool]
		if !ok {
			t.Fatalf("%s not registered", tc.tool)
		}
		args := json.RawMessage(tc.args)
		res, err := tool.Run(t.Context(), auth.User{Role: "viewer"}, args)
		if err != nil {
			t.Fatal(err)
		}
		steps := []agent.Step{{
			Kind: agent.StepTool, Status: agent.StepOK, Name: tc.tool, Ref: "E1", Arguments: args,
			FullResult: res.Content, Observation: res.Observation, Span: res.Span, Targets: res.Targets,
		}}
		inc := incidents.Incident{Service: "payments", StartedAt: now.Add(-time.Hour), ResolvedAt: &tc.resolved,
			Labels: map[string]string{"service_name": "payments", "service_namespace": tc.namespace, "deployment_environment": tc.environment}}
		req := investigate.NewRequest(investigate.Setup{Incident: inc, Started: now})
		if err := req.Final.Check(report, steps); (err == nil) != tc.supported {
			t.Errorf("%s, %s/%s resolved %v: check = %v, want supported %v, targets = %v, span = %v",
				tc.args, tc.namespace, tc.environment, tc.resolved, err, tc.supported, res.Targets, res.Span)
		}
	}
}
