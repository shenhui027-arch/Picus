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
		if r.URL.Path != "/api/v1/telemetry/rca/traces" || q.Get("service") != "payments" || q.Get("environment") != "staging" {
			t.Fatalf("unexpected trace request: %s", r.URL)
		}
		threshold := 100.0
		httpapi.WriteJSON(w, http.StatusOK, telemetry.RCATracesResponse{
			FaultKnown: 3, Normal: 1, Sampling: telemetry.RCASampling{SlowThresholdMS: &threshold},
			Scoped:   &telemetry.RCAScope{Environment: "staging"},
			Services: []string{"payments", "baseline-only"},
		})
	})
	tools := agenttools.Builtin(api, nil, func() time.Time { return now })
	i := slices.IndexFunc(tools, func(tool agent.Tool) bool { return tool.Name == "trace_error_summary" })
	if i < 0 {
		t.Fatal("trace_error_summary not registered")
	}
	args := json.RawMessage(`{"service":"payments","environment":"staging","lookback_minutes":10}`)
	res, err := tools[i].Run(t.Context(), auth.User{Role: "viewer"}, args)
	if err != nil {
		t.Fatal(err)
	}
	steps := []agent.Step{{
		Kind: agent.StepTool, Status: agent.StepOK, Name: tools[i].Name, Ref: "E1", Arguments: args,
		FullResult: res.Content, Observation: res.Observation, Span: res.Span, Targets: res.Targets,
	}}
	report := json.RawMessage(`{"conclusion":"no_fault","no_fault":"抽样未见异常","evidence":[{"ref":"E1","finding":"故障窗内三条请求均成功"}]}`)
	for _, tc := range []struct {
		service, environment string
		supported            bool
	}{
		{"payments", "prod", false},
		{"baseline-only", "staging", false},
		{"payments", "staging", true},
	} {
		inc := incidents.Incident{Service: tc.service, StartedAt: now.Add(-time.Minute),
			Labels: map[string]string{"service_name": tc.service, "deployment_environment": tc.environment}}
		req := investigate.NewRequest(investigate.Setup{Incident: inc, Started: now})
		if err := req.Final.Check(report, steps); (err == nil) != tc.supported {
			t.Errorf("%s/%s: check = %v, want supported %v, targets = %v", tc.environment, tc.service, err, tc.supported, res.Targets)
		}
	}
}
