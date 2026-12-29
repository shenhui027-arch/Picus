package investigate

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/incidents"
)

func TestEvidenceScopeReplay(t *testing.T) {
	start := time.Date(2026, 11, 13, 2, 0, 0, 0, time.UTC)
	end := start.Add(30 * time.Minute)
	current := &agent.Span{Start: start, End: end}
	previous := &agent.Span{Start: start.Add(-time.Hour), End: end.Add(-time.Hour)}
	target := func(service, instance string) agent.Target {
		return agent.Target{Labels: map[string]string{"service": service, "instance": instance, "namespace": "shop"}}
	}
	api := target("api", "node-1:8080")
	db := target("db", "node-2:3306")
	main := incidents.Incident{StartedAt: start, ResolvedAt: &end, Labels: api.Labels, Object: "api"}
	other := incidents.Incident{StartedAt: start.Add(time.Minute), ResolvedAt: &end, Labels: db.Labels, Object: "db"}
	b := Setup{Incident: main, Started: end}
	request := NewRequest(b)
	for _, tc := range []struct {
		name   string
		target agent.Target
		span   *agent.Span
		want   bool
	}{
		{"wrong_object", target("api-shadow", "node-1:8080"), current, false},
		{"wrong_window", api, previous, false},
		{"stale_instance", target("api", "node-10:8080"), current, false},
		{"valid_control", api, current, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Neither an old instance seen elsewhere nor a newer page timestamp
			// can supply what is missing in the cited observation.
			steps := []agent.Step{
				{Kind: agent.StepTool, Status: agent.StepOK, Ref: "E1", Name: "query_promql", Span: tc.span,
					Targets: []agent.Target{tc.target, db}, Result: `{"series":[{"latest":0}],"note":"api@node-1:8080"}`},
				{Kind: agent.StepTool, Status: agent.StepOK, Ref: "E2", Name: "query_promql", Origin: "E1"},
				{Kind: agent.StepTool, Status: agent.StepOK, Ref: "E3", Name: "read_result", Arguments: json.RawMessage(`{"ref":"E2"}`),
					Span: current, Targets: []agent.Target{api, db}, Result: "api@node-1:8080"},
				{Kind: agent.StepTool, Status: agent.StepOK, Ref: "E4", Name: "get_restarts", Span: previous,
					Targets: []agent.Target{api}, Result: "api@node-1:8080"},
			}
			byRef, _ := citable(steps)
			for _, ref := range []string{"E1", "E2", "E3"} {
				observed := observedEvidence([]string{ref}, byRef, other, main)
				if (observed != nil) != tc.want {
					t.Fatalf("%s: unexpected group evidence %+v", ref, observed)
				}
				for _, conclusion := range []string{conclusionRootCause, conclusionNoFault} {
					fields := map[string]any{"conclusion": conclusion, "object": "api@node-1:8080", "evidence": evidence(1, ref, "已核对实例状态")}
					if conclusion == conclusionNoFault {
						fields["no_fault"], fields["object"] = "基线无变化", ""
					}
					raw := args(fields)
					if err := request.Final.Check(raw, steps); (err == nil) != tc.want {
						t.Fatalf("%s %s: check = %v", conclusion, ref, err)
					}
					report, _, _ := b.Settle(agent.Result{Status: agent.StatusCompleted, Final: raw}, steps)
					if tc.want {
						if report.Status != StatusAwaitingReview || (report.NoFault != "") != (conclusion == conclusionNoFault) {
							t.Fatalf("%s %s: valid observation rejected: %+v", conclusion, ref, report)
						}
						continue
					}
					if report.Status != StatusInconclusive || report.RootCause != "" || report.NoFault != "" ||
						len(report.Evidence) != 1 || report.Evidence[0].Origin != originDraft {
						t.Fatalf("%s %s: wrong observation survived replay: %+v", conclusion, ref, report)
					}
					rejected := append(slices.Clone(steps), agent.Step{Kind: agent.StepTool, Name: submitName, Status: agent.StepError, Arguments: raw})
					if request.Final.Check(raw, rejected) == nil {
						t.Fatalf("%s %s: repeated draft bypassed evidence check", conclusion, ref)
					}
				}
			}
		})
	}
}

func TestEvidenceScopeUsesCurrentEpisode(t *testing.T) {
	start := time.Date(2026, 11, 13, 2, 0, 0, 0, time.UTC)
	end := start.Add(30 * time.Minute)
	b := Setup{Incident: incidents.Incident{Service: "api", StartedAt: start.Add(-2 * time.Hour)},
		Timeline: []incidents.TimelineEntry{{Kind: "system", Code: incidents.TimelineReopened, At: start}}, Started: end}
	obs := agent.Step{Kind: agent.StepTool, Name: "query_promql", Status: agent.StepOK, Ref: "E1", Targets: serviceTargetsForTest("api"),
		Result: `{"series":[{"latest":0}]}`, Span: &agent.Span{Start: start.Add(-time.Hour), End: start.Add(-time.Minute)}}
	raw := args(noFault(map[string]any{"window_start": "", "window_end": ""}))
	err := NewRequest(b).Final.Check(raw, []agent.Step{obs})
	if err == nil {
		t.Fatal("omitting the window let an older episode justify no_fault")
	}
	rejected := agent.Step{Kind: agent.StepTool, Name: submitName, Status: agent.StepError, Arguments: raw, Error: err.Error()}
	r, _, _ := b.Settle(agent.Result{Status: agent.StatusLimit, StopReason: agent.StopFinalRejected}, []agent.Step{obs, rejected})
	if !slices.ContainsFunc(r.SystemGaps, func(g Gap) bool {
		problems, _ := g.Params["problems"].([]draftProblem)
		return g.Code == "draft_rejected" && slices.ContainsFunc(problems, func(p draftProblem) bool { return p.Code == "no_fault_unobserved" })
	}) {
		t.Fatalf("replay lost the reason for rejecting the stale observation: %+v", r.SystemGaps)
	}
	obs.Span = &agent.Span{Start: start, End: start}
	if err := NewRequest(b).Final.Check(raw, []agent.Step{obs}); err != nil {
		t.Fatalf("observation on the episode boundary: %v", err)
	}
	obs.Span = nil
	if ok, known := b.ReportEvidenceScope(Report{NoFault: "正常"}, nil).Supports(obs); !ok || known {
		t.Fatalf("legacy observation must remain unverified, got compatible=%v known=%v", ok, known)
	}
}

func TestEvidenceScopeStandaloneRanking(t *testing.T) {
	ranked := agent.Step{Kind: agent.StepTool, Name: "get_rca_candidates", Ref: "E2", Status: agent.StepOK,
		Result: `{"verdict":"candidates","window":{"start":"2026-11-13T02:00:00Z","end":"2026-11-13T02:30:00Z"},"candidates":[{"id":"C1","object":"api"}]}`}
	old := time.Date(2026, 11, 12, 2, 0, 0, 0, time.UTC)
	obs := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: "query_promql", Ref: "E1",
		Result: `{"series":[{"latest":0}]}`, Targets: serviceTargetsForTest("api"), Span: &agent.Span{Start: old, End: old.Add(time.Minute)}}
	raw := args(map[string]any{"candidate": "C1", "refutation": "核对过第一候选",
		"window_start": old.Format(time.RFC3339), "window_end": obs.Span.End.Format(time.RFC3339)})
	if err := check(raw, []agent.Step{obs, ranked}); err == nil {
		t.Fatal("a self-declared window replaced the original ranking's fault window")
	}
}

func TestEvidenceScopeQualifiedTargets(t *testing.T) {
	start := time.Date(2026, 11, 13, 2, 0, 0, 0, time.UTC)
	end := start.Add(30 * time.Minute)
	main := incidents.Incident{Object: "shop/api", ObjectKind: incidents.ObjectService, StartedAt: start, ResolvedAt: &end,
		Labels: map[string]string{"service": "api", "namespace": "shop", "host": "node-1", "pod": "api-1"}}
	b := Setup{Incident: main, Started: end}
	for _, tc := range []struct {
		name, object, service, namespace, host, pod string
		want                                        bool
	}{
		{"other_namespace", "shop/api", "api", "dev", "node-1", "api-1", false},
		{"namespace_is_not_an_object", "shop/api", "shop", "shop", "node-1", "api-1", false},
		{"different_host_alias", "shop/api", "api", "shop", "node-10", "api-1", false},
		{"different_pod_alias", "api", "api", "shop", "node-1", "api-10", false},
		{"same_target_with_aliases", "shop/api", "api", "shop", "node-1", "api-1", true},
		{"cross_namespace_dependency", "data/db", "db", "data", "node-2", "db-1", true},
		{"wrong_dependency_namespace", "data/db", "db", "shop", "node-2", "db-1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := agent.Target{Labels: map[string]string{"service_name": tc.service, "namespace": tc.namespace,
				"hostname": tc.host, "pod_name": tc.pod}}
			step := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: "query_promql", Ref: "E1",
				Result: `{"series":[{"latest":0}]}`, Span: &agent.Span{Start: start, End: end}, Targets: []agent.Target{target}}
			// An irrelevant no_fault field cannot redirect root-cause validation back to the alert.
			raw := args(map[string]any{"object": tc.object, "no_fault": "额外字段"})
			if err := NewRequest(b).Final.Check(raw, []agent.Step{step}); (err == nil) != tc.want {
				t.Fatalf("check = %v, want supported %v", err, tc.want)
			}
			ok, known := b.ReportEvidenceScope(Report{Object: tc.object}, nil).Supports(step)
			if !known || ok != tc.want {
				t.Fatalf("scored support = %v, known %v", ok, known)
			}
			// A matched dependency alone still cannot count as observing the alert.
			byRef, _ := citable([]agent.Step{step})
			reason := observedEvidence([]string{"E1"}, byRef, main, incidents.Incident{})
			if (reason != nil) != (tc.want && tc.service == "api") {
				t.Fatalf("unexpected group support: %+v", reason)
			}
		})
	}
}

func TestEvidenceScopeLegacyEndpoint(t *testing.T) {
	const object = "api@node-1:8080"
	scope := Setup{}.ReportEvidenceScope(Report{Object: object}, nil)
	for result, want := range map[string]bool{
		"api@node-1:8081": false, "api@node-10:8080": false, "other@node-1:8080": false,
		"api@node-1:8080": true, `{"host":"node-1"}`: true,
	} {
		step := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Ref: "E1", Name: "get_restarts", Result: result}
		if ok, known := scope.Supports(step); ok != want || ok && known {
			t.Errorf("%q: compatible=%v known=%v", result, ok, known)
		}
		if err := check(args(map[string]any{"object": object}), []agent.Step{step}); (err == nil) != want {
			t.Errorf("%q: submission check %v", result, err)
		}
	}
}
