package investigate

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/incidents"
)

func coverageSetup() Setup {
	now := time.Date(2026, 4, 2, 15, 20, 0, 0, time.UTC)
	b := Setup{Started: now, Incident: incidents.Incident{
		Status: incidents.StatusFiring, StartedAt: now.Add(-5 * time.Minute),
		Title: "接口响应时间升高", Service: "orders", ObjectKind: incidents.ObjectService,
		Labels: map[string]string{"deployment_environment": "live"},
	}}
	for _, name := range []string{"get_tcp_info", "get_trace", "query_traces", "query_promql", overviewTool, "query_logql", "run_skill_tool"} {
		b.Tools = append(b.Tools, agent.Tool{Name: name, MinRole: "viewer", Source: "builtin", ReadOnly: true})
	}
	b.Tools[len(b.Tools)-1].Source = "skill"
	return b
}

func TestEvidenceHintTransport(t *testing.T) {
	b := coverageSetup()
	hint := evidenceHint(b)
	script := agent.Step{Kind: agent.StepTool, Name: "run_skill_tool", Ref: "E1", Status: agent.StepError,
		Arguments: json.RawMessage(`{"skill":"service-latency","tool":"transport_check","host":"node","args":{"direction":"client","remote_ip":"2001:db8::5","port":9090}}`),
		Error:     "untrusted text"}
	prefetch := agent.Step{Kind: agent.StepTool, Name: TransportCheckName, Ref: "E2", Status: agent.StepOK,
		Arguments:  json.RawMessage(`{"host":"node","direction":"client","remote_ip":"2001:db8::5","port":9090}`),
		FullResult: `{"status":"rtt_unavailable","matched":2,"extra":"untrusted text"}`, Observation: agent.ObservationNoData}
	tcp := agent.Step{Kind: agent.StepTool, Name: "get_tcp_info", Ref: "E3", Status: agent.StepOK, Observation: agent.ObservationNoData,
		Arguments: json.RawMessage(`{"host":"node","remote":"[2001:db8::5]:9090"}`)}
	other := tcp
	other.Arguments = json.RawMessage(`{"host":"other","remote":"[2001:db8::5]:9090"}`)
	previous := tcp
	previous.Observation, previous.Result = "", `{"observed_at":"2026-04-02T14:19:00Z","matched":1}`
	portOnly := script
	portOnly.Arguments = json.RawMessage(`{"skill":"service-latency","tool":"transport_check","host":"node","args":{"direction":"client","port":9090}}`)
	for _, steps := range [][]agent.Step{{script}, {prefetch}, {other, script}, {previous, script}, {portOnly}} {
		if got := hint(steps, nil); !strings.Contains(got, "get_tcp_info") || strings.Contains(got, "untrusted text") {
			t.Errorf("missing independent observation or untrusted output in hint %q", got)
		}
	}
	history := prefetch
	history.Observation, history.Span = "", &agent.Span{Start: b.Incident.StartedAt, End: b.Started}
	stale := history
	stale.Span = &agent.Span{Start: b.Started.Add(-time.Hour), End: b.Started.Add(-time.Hour / 2)}
	if got := hint([]agent.Step{stale, script}, nil); !strings.Contains(got, "get_tcp_info") {
		t.Errorf("prior episode masked current gap: %q", got)
	}
	snapshot := prefetch
	snapshot.Observation = ObservationTransportSnapshot
	inactive := prefetch
	inactive.Observation, inactive.Summary = transportInactive, "inactive"
	if got := transportHistoryGap(inactive); got != inactive.Summary {
		t.Fatalf("lost reason for skipping the live measurement: %q", got)
	}
	none := prefetch
	none.FullResult = `{"status":"no_connections","matched":0}`
	success := script
	success.Status, success.FullResult = agent.StepOK, "header\n\n"+`{"source":"ss","status":"ok","matched":1,"rtt_ms":15}`
	if !observes(success) {
		t.Fatal("measured skill result was lost")
	}
	empty := success
	empty.FullResult = "header\n\n" + `{"source":"proc","status":"rtt_unavailable","matched":1}`
	if observes(empty) || !strings.Contains(hint([]agent.Step{empty}, nil), "get_tcp_info") {
		t.Fatal("successful process without an RTT sample masked the gap")
	}
	denied := tcp
	denied.Status, denied.Ref = agent.StepDenied, ""
	failed := other
	failed.Status = agent.StepError
	other2, other3 := other, other
	other2.Ref, other3.Ref = "E4", "E5"
	for name, steps := range map[string][]agent.Step{
		"already queried": {script, tcp}, "denied": {script, denied}, "failed": {script, failed},
		"prefetch no longer confirms firing": {script, inactive},
		"unknown peer after attempt":         {portOnly, tcp},
		"quota":                              {script, other, other2, other3}, "history": {script, history}, "snapshot": {script, snapshot},
		"no matching socket": {none}, "script RTT": {prefetch, success},
		"repair": {script, {Kind: agent.StepTool, Name: submitName, Status: agent.StepError}},
	} {
		if got := hint(steps, nil); got != "" {
			t.Errorf("%s: unexpected hint %q", name, got)
		}
	}
	for _, tool := range []agent.Tool{
		{Name: "get_tcp_info", Source: "builtin", MinRole: "operator", ReadOnly: true},
		{Name: "get_tcp_info", Source: "builtin", MinRole: "viewer"},
		{Name: "get_tcp_info", Source: "mcp:custom", MinRole: "viewer", ReadOnly: true},
	} {
		b.Tools[0] = tool
		if got := evidenceHint(b)([]agent.Step{prefetch}, nil); got != "" {
			t.Errorf("unsafe recommendation for %+v: %q", tool, got)
		}
	}
}

func TestEvidenceHintLatencySubmission(t *testing.T) {
	b := coverageSetup()
	hint := evidenceHint(b)
	draft := json.RawMessage(`{"conclusion":"inconclusive"}`)
	trace := agent.Step{Kind: agent.StepTool, Name: "get_trace", Ref: "E1", Status: agent.StepOK,
		Result: `{"start":"2026-04-02T15:19:00Z","duration_ms":95,"spans":[{"service":"orders","duration_ms":95}]}`}
	early := []agent.Step{
		{Kind: agent.StepTool, Name: overviewTool, Ref: "E2", Status: agent.StepError},
		{Kind: agent.StepTool, Name: "query_logql", Ref: "E3", Status: agent.StepError},
	}
	if got := hint(early, nil); got != "" {
		t.Errorf("generic hint consumed the only opportunity before latency breakdown: %q", got)
	}
	if got := hint(append(early, trace), draft); !strings.Contains(got, "get_tcp_info") {
		t.Errorf("early errors masked more specific gap: %q", got)
	}
	if got := hint([]agent.Step{trace}, draft); !strings.Contains(got, "get_tcp_info") {
		t.Fatalf("missing conditional transport check: %q", got)
	}
	for _, args := range []json.RawMessage{nil, json.RawMessage(`{"conclusion":"root_cause"}`), json.RawMessage(`{"conclusion":"no_fault"}`), json.RawMessage(`{"conclusion":"inconclusive","gaps":123}`)} {
		if got := hint([]agent.Step{trace}, args); got != "" {
			t.Errorf("interrupted %s with %q", args, got)
		}
	}
	wait := trace
	wait.Ref = "E2"
	wait.FullResult = `{"start":"2026-04-02T15:18:00Z","duration_ms":95,"spans":[
		{"service":"orders","operation":"pool.wait","parent_id":"p","duration_ms":75},
		{"service":"orders","kind":"client","parent_id":"p","offset_ms":75,"duration_ms":20}]}`
	if got := hint([]agent.Step{trace, wait}, draft); got != "" {
		t.Errorf("wait already isolated: %q", got)
	}
	for _, irrelevant := range []string{
		strings.ReplaceAll(wait.FullResult, "orders", "unrelated"),
		strings.ReplaceAll(wait.FullResult, "15:18", "14:18"),
		strings.Replace(wait.FullResult, `"parent_id":"p"`, `"parent_id":"other"`, 1),
	} {
		wait.FullResult = irrelevant
		if got := hint([]agent.Step{trace, wait}, draft); got == "" {
			t.Errorf("unrelated wait masked target: %s", irrelevant)
		}
	}
	b.Incident.ResolvedAt = &b.Started
	if got := evidenceHint(b)([]agent.Step{trace}, draft); got != "" {
		t.Errorf("requested a live snapshot after recovery: %q", got)
	}
}

func TestEvidenceHintIndependentSource(t *testing.T) {
	b := coverageSetup()
	b.Incident.Title = "请求错误率升高"
	hint := evidenceHint(b)
	first := agent.Step{Kind: agent.StepTool, Name: "query_logql", Ref: "E1", Status: agent.StepError}
	next := agent.Step{Kind: agent.StepTool, Name: overviewTool, Ref: "E2", Status: agent.StepOK, Observation: agent.ObservationNoData}
	if got := hint([]agent.Step{first, next}, nil); !strings.Contains(got, "query_promql") {
		t.Errorf("repeated failure: %q", got)
	}
	if got := hint([]agent.Step{first}, json.RawMessage(`{"conclusion":"inconclusive"}`)); !strings.Contains(got, "query_promql") {
		t.Errorf("unresolved failure at submission: %q", got)
	}
	for _, change := range []func(*agent.Step){
		func(s *agent.Step) { s.Origin = "E1" },
		func(s *agent.Step) { s.Observation = "" },
		func(s *agent.Step) { s.Arguments = json.RawMessage(`{"environment":"stage"}`) },
		func(s *agent.Step) { s.Arguments = json.RawMessage(`{"end":"2026-04-02T15:00:00Z"}`) },
		func(s *agent.Step) { s.Targets = []agent.Target{{Labels: map[string]string{"service": "billing"}}} },
	} {
		other := next
		change(&other)
		if got := hint([]agent.Step{first, other}, nil); got != "" {
			t.Errorf("unrelated or resolved failure triggered %q", got)
		}
	}
}
