package agenttools_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/investigate"
	"picus/internal/telemetry"
)

func TestTraceSummaryNoFaultScope(t *testing.T) {
	now := time.Date(2026, 11, 13, 2, 30, 0, 0, time.UTC)
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/api/v1/telemetry/rca/traces" || q.Get("service") != "payments" {
			t.Fatalf("unexpected trace request: %s", r.URL)
		}
		var scoped *telemetry.RCAScope
		if q.Get("environment") == "staging" {
			scoped = &telemetry.RCAScope{Environment: "staging"}
		}
		threshold := 100.0
		httpapi.WriteJSON(w, http.StatusOK, telemetry.RCATracesResponse{
			FaultKnown: 3, Normal: 1, Sampling: telemetry.RCASampling{SlowThresholdMS: &threshold},
			Scoped:   scoped,
			Services: []string{"payments", "baseline-only"},
		})
	})
	tools := agenttools.Builtin(api, nil, func() time.Time { return now })
	i := slices.IndexFunc(tools, func(tool agent.Tool) bool { return tool.Name == "trace_error_summary" })
	if i < 0 {
		t.Fatal("trace_error_summary not registered")
	}
	const scoped = `{"service":"payments","environment":"staging","lookback_minutes":10}`
	const unscoped = `{"service":"payments","lookback_minutes":10}`
	report := json.RawMessage(`{"conclusion":"no_fault","no_fault":"抽样未见异常","evidence":[{"ref":"E1","finding":"故障窗内三条请求均成功"}]}`)
	for _, tc := range []struct {
		args, service, environment string
		supported, known           bool
	}{
		{scoped, "payments", "prod", false, true},
		{scoped, "baseline-only", "staging", false, true},
		{scoped, "payments", "staging", true, true},
		{unscoped, "payments", "prod", true, false},
	} {
		args := json.RawMessage(tc.args)
		res, err := tools[i].Run(t.Context(), auth.User{Role: "viewer"}, args)
		if err != nil {
			t.Fatal(err)
		}
		steps := []agent.Step{{
			Kind: agent.StepTool, Status: agent.StepOK, Name: tools[i].Name, Ref: "E1", Arguments: args,
			FullResult: res.Content, Observation: res.Observation, Span: res.Span, Targets: res.Targets,
		}}
		inc := incidents.Incident{Service: tc.service, StartedAt: now.Add(-time.Minute),
			Labels: map[string]string{"service_name": tc.service, "deployment_environment": tc.environment}}
		setup := investigate.Setup{Incident: inc, Started: now}
		req := investigate.NewRequest(setup)
		if err := req.Final.Check(report, steps); (err == nil) != tc.supported {
			t.Errorf("%s/%s: check = %v, want supported %v, targets = %v", tc.environment, tc.service, err, tc.supported, res.Targets)
		}
		scope := setup.ReportEvidenceScope(investigate.Report{NoFault: "抽样未见异常"}, steps)
		if ok, known := scope.Supports(steps[0]); ok != tc.supported || known != tc.known {
			t.Errorf("%s, %s/%s: compatible=%v known=%v, targets=%v", tc.args, tc.environment, tc.service, ok, known, res.Targets)
		}
	}
}
