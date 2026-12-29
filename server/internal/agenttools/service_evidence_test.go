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
		case "/api/v1/telemetry/apm/profiles":
			fmt.Fprintf(w, `{"window":[%d,%d],"aggregation_scope":"service","has_data":true,"total":3}`,
				now.Add(-5*time.Minute).UnixMilli(), now.UnixMilli())
		case "/api/v1/telemetry/apm/capabilities":
			fmt.Fprintf(w, `{"window":[%d,%d],"metrics_status":"unconfigured"}`,
				now.Add(-5*time.Minute).UnixMilli(), now.UnixMilli())
		case "/api/v1/telemetry/apm/alert-templates":
			fmt.Fprint(w, `{"scope":"service","labels":{"service_name":"payments"},"total":1,"items":[{"name":"APMErrorRateHigh"}]}`)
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
		{"query_apm", `{"view":"capabilities","service":"payments","namespace":"shop","environment":"prod"}`, "shop", "prod", now, false},
		{"query_apm", `{"view":"alert-templates","service":"payments","namespace":"shop","environment":"prod"}`, "shop", "prod", now, false},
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
		if tc.tool == "query_apm" {
			// Replay a legacy step whose view survives only in its short result.
			steps[0].Arguments, steps[0].Observation = nil, ""
			steps[0].Result, steps[0].FullResult = res.Content, ""
			if err := req.Final.Check(report, steps); (err == nil) != tc.supported {
				t.Errorf("replay %s: check = %v, want supported %v", tc.args, err, tc.supported)
			}
		}
	}
	t.Run("APM_instance", func(t *testing.T) {
		setup := investigate.Setup{Started: now, Incident: incidents.Incident{
			Service: "payments", StartedAt: now.Add(-time.Hour), ResolvedAt: &now,
			Labels: map[string]string{"service": "payments", "service_instance_id": "pod-a", "instance": "collector:9090"},
		}}
		scope := setup.ReportEvidenceScope(investigate.Report{NoFault: "未见异常"}, nil)
		for _, tc := range []struct {
			args              string
			compatible, known bool
		}{
			{`{"view":"endpoints","service":"payments","instance":"pod-a"}`, true, true},
			{`{"view":"endpoints","service":"payments","instance":"pod-b"}`, false, true},
			{`{"view":"endpoints","service":"payments"}`, true, false},
			{`{"view":"profiles","service":"payments","instance":"pod-a"}`, true, false},
		} {
			raw := json.RawMessage(tc.args)
			res, err := tools["query_apm"].Run(t.Context(), auth.User{Role: "viewer"}, raw)
			if err != nil {
				t.Fatal(err)
			}
			step := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: "query_apm", Ref: "E1", Arguments: raw,
				FullResult: res.Content, Observation: res.Observation, Span: res.Span, Targets: res.Targets}
			if ok, known := scope.Supports(step); ok != tc.compatible || known != tc.known {
				t.Errorf("%s: compatible=%v known=%v targets=%v", tc.args, ok, known, step.Targets)
			}
			if err := investigate.NewRequest(setup).Final.Check(report, []agent.Step{step}); (err == nil) != tc.compatible {
				t.Errorf("%s: check = %v, compatible=%v", tc.args, err, tc.compatible)
			}
		}
	})
}
