package investeval

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/auth"
	"picus/internal/incidents"
	"picus/internal/investigate"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
	"picus/internal/rca"
	"picus/internal/redact"
)

// The rule baseline goes through the whole pipeline on simulated questions: the prefetch, the real
// tools against the stand-ins, submit_report and its check, the score.
func TestSimulatedPipeline(t *testing.T) {
	// A ranking alone is no observation, even when the algorithm was right.
	for _, tc := range []struct {
		class     string
		seed      int64
		verdict   string
		top       string
		agreement string
	}{
		{"c01", 6, VerdictMiss, "mysql-ledger", AgreeAlgoRight},
		{"c06", 15, VerdictMiss, "open-api", AgreeBothWrong}, // the algorithm ranks the alert's own service first
		{"c26", 6, VerdictNoFaultGap, "", AgreeNoTop},        // the baseline reports an evidence gap
	} {
		s, _, err := Simulate(tc.class, tc.seed, SimEnd)
		if err != nil {
			t.Fatal(err)
		}
		var steps []agent.Step
		r := RunOne(context.Background(), s, Options{Model: NewRules(), ModelName: RulesModel,
			onSteps: func(_ agent.Result, got []agent.Step) { steps = got }})
		if r.Error != "" {
			t.Fatalf("%s: %s", s.Name, r.Error)
		}
		if r.Usage.Prefetched != 3 || len(r.Calls) < 4 || !r.Calls[0].Prefetch || !r.Calls[2].Prefetch {
			t.Fatalf("%s: the prefetch did not run first: %+v", s.Name, r.Calls)
		}
		if tc.class == "c26" {
			i := slices.IndexFunc(steps, func(s agent.Step) bool { return s.Kind == agent.StepTool && s.Name == "get_rca_candidates" })
			var ranking struct {
				AlertMetric rca.MetricKind `json:"alert_metric"`
			}
			if i < 0 || json.Unmarshal([]byte(steps[i].ResultContent()), &ranking) != nil || ranking.AlertMetric != rca.MetricLatency {
				t.Fatalf("%s: ranking prefetch did not bind the simulated latency alert: %+v", s.Name, ranking)
			}
		}
		if r.Report == nil || r.Report.Status == investigate.StatusFailed {
			t.Fatalf("%s: no report: %+v", s.Name, r.Report)
		}
		sc := r.Score
		if sc.Verdict != tc.verdict || sc.AlgoTop != tc.top || sc.Agreement != tc.agreement {
			t.Fatalf("%s: %+v", s.Name, sc)
		}
		if tc.top != "" && (sc.Conclusion != "inconclusive" || sc.AlgoTopHit != (tc.class == "c01") ||
			!slices.ContainsFunc(steps, func(step agent.Step) bool {
				return step.Name == investigate.SubmitName && step.Status == agent.StepError
			})) {
			t.Fatalf("%s: ranking-only draft must be refused, while retaining the algorithm score: %+v", s.Name, sc)
		}
	}
}

var replayAt = time.Date(2026, 11, 13, 9, 30, 0, 0, time.FixedZone("UTC+08:00", 8*3600))

// recorded is a hand-made recording: the prefetch, one call that found something and one the tool
// concluded on.
func recorded() Scenario {
	inc := incidents.Incident{ID: 7, Title: "api-gw 错误率过高", Severity: "critical", Status: incidents.StatusFiring,
		Service: "api-gw", Labels: map[string]string{"alertname": "ServiceErrorRateHigh", "service": "api-gw"},
		AlertCount: 1, FiringCount: 1, StartedAt: replayAt.Add(-10 * time.Minute), LastSeenAt: replayAt}
	return Scenario{
		Name: "replay", Source: SourceRecorded, Kind: "录制", Incident: inc, Now: replayAt, Timezone: "UTC+08:00", Language: "zh-CN",
		Truth: Truth{Expect: ExpectRootCause, Objects: []string{"db-main"}, Partial: []string{"api-gw"}, From: "confirmed"},
		Calls: []Call{
			{Tool: "log_overview", Args: json.RawMessage(`{"service":"api-gw","start":"2026-11-13T09:18:00+08:00","end":"2026-11-13T09:29:59+08:00"}`), Content: `{"templates":[]}`, Prefetch: true},
			{Tool: "get_rca_candidates", Args: json.RawMessage(`{"service":"api-gw"}`), Prefetch: true,
				Content: `{"verdict":"candidates","candidates":[{"id":"C1","object":"db-main","kind":"datastore"},{"id":"C2","object":"api-gw","kind":"service"}]}`},
			{Tool: "similar_incidents", Args: json.RawMessage(`{"incident_id":7}`), Content: `{"cases":[]}`, Conclusion: "没有找到与事件 7 相似的历史案例", Prefetch: true},
			{Tool: "query_promql", Args: json.RawMessage(`{"query":"up"}`), Content: `{"series":[{"labels":{"service":"db-main"},"last":0}]}`, Summary: "1 条序列"},
			{Tool: "query_promql", Args: json.RawMessage(`{ "query" : "sum(rate(x[5m]))" }`), Content: `{"series":[{"labels":{},"last":1}]}`,
				Conclusion: "查询在 Prometheus 上没有发现异常", Summary: "正常"},
		},
	}
}

// investigator plays one investigation: two found calls and one the recording does not hold, then
// a report naming the first candidate.
func investigator() llm.Client {
	return llmtest.NewFunc(func(call int, _ llm.Request) llmtest.Step {
		if call == 0 {
			return llmtest.Tools(
				llmtest.Call("a", "query_promql", map[string]any{"query": "up"}),
				llmtest.Call("b", "query_promql", map[string]any{"query": "sum(rate(x[5m]))"}),
				llmtest.Call("c", "query_promql", map[string]any{"query": "rate(errors[5m])"}),
			)
		}
		return llmtest.Tools(llmtest.Call("d", investigate.SubmitName, map[string]any{
			"conclusion": "root_cause", "candidate": "C1", "root_cause": "db-main 不可用，api-gw 调用它报错",
			"refutation": "查了 up：db-main 为 0，没有推翻 C1",
			"evidence":   []map[string]string{{"ref": "E2", "finding": "C1 是 db-main"}, {"ref": "E4", "finding": "db-main 的 up 为 0"}},
		}))
	})
}

func TestReplay(t *testing.T) {
	r := RunOne(context.Background(), recorded(), Options{Model: investigator(), ModelName: "scripted"})
	if r.Error != "" {
		t.Fatal(r.Error)
	}
	if r.Score.Verdict != VerdictHit || !r.Score.EvidenceValid || !r.Score.EvidenceSupports || r.Score.Agreement != AgreeSame {
		t.Fatalf("score: %+v", r.Score)
	}
	// The prefetch is served by tool name although its time window differs; the third query was not recorded.
	if r.Usage.Unrecorded != 1 || r.Usage.FailedCalls != 1 || r.Usage.ConcludedCalls != 2 || r.Usage.Prefetched != 3 {
		t.Fatalf("metrics: %+v", r.Usage)
	}
	var unrecorded CallTrace
	for _, c := range r.Calls {
		if c.Status != agent.StepOK && c.Tool == "query_promql" {
			unrecorded = c
		}
	}
	if !strings.HasPrefix(unrecorded.Error, MsgUnrecorded) || unrecorded.Args != `{"query":"rate(errors[5m])"}` {
		t.Fatalf("unrecorded call: %+v", unrecorded)
	}
}

func TestReplayAlertNotes(t *testing.T) {
	const description = "连接池的等待时间超过阈值"
	const runbook = "https://wiki.example/runbooks/db-pool"
	for _, tc := range []struct {
		name   string
		alerts []incidents.Alert
	}{
		{"with alerts", []incidents.Alert{{Name: "PoolWaitHigh", Description: description, RunbookURL: runbook, StartsAt: replayAt}}},
		{"legacy recording", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := recorded()
			s.Incident.Description = "接口错误率过高"
			s.Alerts = tc.alerts
			dir := t.TempDir()
			if err := Save(dir, s); err != nil {
				t.Fatal(err)
			}
			if tc.alerts == nil {
				raw, err := os.ReadFile(filepath.Join(dir, scenarioFile))
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(raw), `"alerts":`) {
					t.Fatal("legacy scenario contains an alerts field")
				}
			}
			loaded, err := LoadAll(dir)
			if err != nil || len(loaded) != 1 {
				t.Fatalf("load: %v, %d scenarios", err, len(loaded))
			}
			model := llmtest.NewScripted(llmtest.Text("无法确定根因。"))
			r := RunOne(context.Background(), loaded[0], Options{Model: model, ModelName: "scripted"})
			requests := model.Requests()
			if r.Error != "" || r.Report == nil || len(requests) == 0 {
				t.Fatalf("replay: %q, %d model requests", r.Error, len(requests))
			}
			for _, m := range requests[0].Messages {
				if m.Role != llm.RoleUser {
					continue
				}
				for _, text := range []string{"告警补充说明", description, "Runbook：" + runbook} {
					if got := strings.Contains(m.Text, text); got != (tc.alerts != nil) {
						t.Errorf("user message contains %q: %t\n%s", text, got, m.Text)
					}
				}
				return
			}
			t.Fatal("the first model request has no user message")
		})
	}
}

// A finished run, exported, replays to the same report: every call it made is served from the export.
func TestExportRoundTrip(t *testing.T) {
	var res agent.Result
	var steps []agent.Step
	s := recorded()
	targets := []agent.Target{{Labels: map[string]string{"service": "db-main", "namespace": "shop"}}}
	s.Calls[3].Targets = targets
	RunOne(context.Background(), s, Options{Model: investigator(), ModelName: "scripted", onSteps: func(r agent.Result, st []agent.Step) {
		res, steps = r, st
	}})
	report := investigate.Settle(res, steps)
	report.ID, report.Status, report.Language, report.ReviewNote = 42, investigate.StatusConfirmed, "zh-CN", "确认，连接串 password=hunter2 已轮换"
	started := replayAt
	report.StartedAt = &started
	span := agent.Span{Start: started.Add(-30 * time.Minute), End: started}
	scopeArgs := json.RawMessage(`{"service":"api-gw"}`)
	steps = append(steps, agent.Step{Kind: agent.StepTool, Name: "service_anomalies", Status: agent.StepOK,
		Arguments: scopeArgs, Result: `{"ambiguous_scope":[{"service":"api-gw"}]}`,
		Observation: agent.ObservationAmbiguousScope, Span: &span})
	rec := investigate.Record{Report: report, Incident: s.Incident, Steps: steps}

	out := Export(rec, nil)
	if out.Truth.Expect != ExpectRootCause || len(out.Truth.Objects) != 1 || out.Truth.Objects[0] != "db-main" {
		t.Fatalf("truth: %+v", out.Truth)
	}
	if strings.Contains(out.Truth.Note, "hunter2") || strings.Contains(out.Original.ReviewNote, "hunter2") {
		t.Fatalf("the note was not redacted: %q", out.Truth.Note)
	}
	byQuery := map[string]Call{}
	for _, c := range out.Calls {
		byQuery[c.Tool+" "+string(c.Args)] = c
	}
	if c := byQuery[`query_promql {"query":"sum(rate(x[5m]))"}`]; c.Conclusion != "查询在 Prometheus 上没有发现异常" || c.Content != `{"series":[{"labels":{},"last":1}]}` {
		t.Fatalf("concluded call: %+v", c)
	}
	if c := byQuery[`query_promql {"query":"up"}`]; c.Content != `{"series":[{"labels":{"service":"db-main"},"last":0}]}` ||
		c.Summary != "1 条序列" || !reflect.DeepEqual(c.Targets, targets) {
		t.Fatalf("plain call: %+v", c)
	}
	if c := byQuery[`query_promql {"query":"rate(errors[5m])"}`]; !c.Failed || !strings.HasPrefix(c.Content, MsgUnrecorded) {
		t.Fatalf("failed call: %+v", c)
	}
	if len(out.Calls) != 7 || !out.Calls[0].Prefetch || !out.Calls[2].Prefetch || out.Calls[3].Prefetch {
		t.Fatalf("calls: %+v", out.Calls)
	}

	dir := filepath.Join(t.TempDir(), "report-42")
	if err := Save(dir, out); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadAll(filepath.Dir(dir))
	if err != nil || len(loaded) != 1 {
		t.Fatalf("load: %v %d", err, len(loaded))
	}
	env := replayEnvironment(loaded[0], func() time.Time { return replayAt }, agenttools.Verdicts{}, new(atomic.Bool))
	i := slices.IndexFunc(env.tools, func(tool agent.Tool) bool { return tool.Name == "service_anomalies" })
	if i < 0 {
		t.Fatal("service_anomalies is missing from the replay")
	}
	scope, err := env.tools[i].Run(context.Background(), auth.User{}, scopeArgs)
	if err != nil || scope.Observation != agent.ObservationAmbiguousScope {
		t.Fatalf("replayed scope observation = %q, err = %v", scope.Observation, err)
	}
	if scope.Span == nil || !scope.Span.Start.Equal(span.Start) || !scope.Span.End.Equal(span.End) {
		t.Errorf("replayed scope span = %+v, want %+v", scope.Span, span)
	}
	var replayed []agent.Step
	again := RunOne(context.Background(), loaded[0], Options{Model: investigator(), ModelName: "scripted",
		onSteps: func(_ agent.Result, st []agent.Step) { replayed = st }})
	if again.Error != "" || again.Score.Verdict != VerdictHit || again.Usage.Unrecorded != 0 {
		t.Fatalf("replay of the export: %s %+v %+v", again.Error, again.Score, again.Usage)
	}
	if !slices.ContainsFunc(replayed, func(step agent.Step) bool {
		return step.Name == "query_promql" && string(step.Arguments) == `{"query":"up"}` && reflect.DeepEqual(step.Targets, targets)
	}) {
		t.Errorf("replayed metric query did not record targets %+v", targets)
	}
	if again.Report.Object != "db-main" || loaded[0].Original == nil || loaded[0].Original.ID != 42 {
		t.Fatalf("report: %+v", again.Report)
	}

	// The summary and the comparison come out of the stored runs.
	first := Outcome{Model: "a", Results: []Result{again}}
	worse := again
	worse.Score = Score{Verdict: VerdictMiss, Conclusion: "inconclusive", Scored: true}
	second := Outcome{Model: "b", Results: []Result{worse}}
	runDir := t.TempDir()
	if err := Write(runDir, second, &first); err != nil {
		t.Fatal(err)
	}
	md, _ := os.ReadFile(filepath.Join(runDir, SummaryFile))
	if !strings.Contains(string(md), "根因命中率") || !strings.Contains(string(md), "**变坏（1）**") {
		t.Fatalf("summary:\n%s", md)
	}
	if back, err := ReadOutcome(runDir); err != nil || back.Summary.Questions != 1 || back.Summary.HitRate != 0 {
		t.Fatalf("read back: %v %+v", err, back.Summary)
	}
}

// An export masks with the product's redactor: its built-in rules, and the patterns the site added.
func TestExportUsesProductRedaction(t *testing.T) {
	custom, err := redact.New(redact.Config{Builtin: true, Patterns: []string{`ticket-[0-9]+`}})
	if err != nil {
		t.Fatal(err)
	}
	redact.SetDefault(custom)
	t.Cleanup(func() { redact.SetDefault(nil) })
	for in, gone := range map[string]string{
		`password=hunter2 user=bob`:               "hunter2",
		`{"api_key": "sk-1234abcd", "name": "x"}`: "sk-1234abcd",
		`curl https://u:pw123@host/x`:             "pw123",
		"工单 ticket-42 已关":                         "ticket-42",
	} {
		if got := productRedact(in); strings.Contains(got, gone) || !strings.Contains(got, redact.Placeholder) {
			t.Errorf("%q → %q", in, got)
		}
	}
	if got := productRedact("nothing secret here"); got != "nothing secret here" {
		t.Errorf("plain text changed: %q", got)
	}
}

// The tools that read what a simulated site does not have answer that there is none, not fail.
func TestSimulatedSiteHasNothingElse(t *testing.T) {
	s, sim, err := Simulate("c01", 6, SimEnd)
	if err != nil {
		t.Fatal(err)
	}
	env := simEnvironment(s, sim, func() time.Time { return s.Now }, agenttools.Verdicts{})
	defer env.close()
	for name, args := range map[string]string{"query_devices": `{}`, "query_kube": `{"action":"overview"}`, "search_knowledge": `{"query":"超时"}`, "query_incidents": `{}`, "find_definition": `{"name":"Run"}`} {
		for _, tool := range env.tools {
			if tool.Name != name {
				continue
			}
			_, err := tool.Run(context.Background(), auth.User{Username: "eval", Role: "viewer"}, json.RawMessage(args))
			var user *agent.UserError
			if err != nil && !errors.As(err, &user) {
				t.Errorf("%s failed inside: %v", name, err)
			}
		}
	}
}

func TestReplayInvestigationAllowances(t *testing.T) {
	s := recorded()
	for name, args := range map[string]string{
		"get_tcp_info":   `{"host":"a","remote":"192.0.2.4:80"}`,
		"get_disk_usage": `{"host":"a","mountpoint":"/"}`,
	} {
		s.Calls = append(s.Calls, Call{Tool: name, Args: json.RawMessage(args), Content: "snapshot"})
	}
	for range 2 {
		env := replayEnvironment(s, func() time.Time { return s.Now }, agenttools.Verdicts{}, new(atomic.Bool))
		for _, c := range s.Calls[len(s.Calls)-2:] {
			i := slices.IndexFunc(env.tools, func(t agent.Tool) bool { return t.Name == c.Tool })
			if i < 0 {
				t.Fatalf("missing %s", c.Tool)
			}
			run := env.tools[i].Run
			if _, err := run(t.Context(), auth.User{}, json.RawMessage(`{}`)); err == nil {
				t.Fatalf("%s accepted invalid arguments", c.Tool)
			}
			for range 3 {
				if res, err := run(t.Context(), auth.User{}, c.Args); err != nil || res.Content != c.Content {
					t.Fatalf("%s recorded call: %v %+v", c.Tool, err, res)
				}
			}
			if _, err := run(t.Context(), auth.User{}, c.Args); err == nil || len(env.unrecorded()) != 0 {
				t.Fatalf("%s bypassed its limit or counted rejected arguments as missing", c.Tool)
			}
		}
		env.close()
	}
}

// A replayed call that filed an approval request is marked as one again.
func TestApprovalMarkReplays(t *testing.T) {
	s := recorded()
	s.Calls = append(s.Calls, Call{Tool: "propose_action", Args: json.RawMessage(`{"action":"restart"}`), Content: `{"request":5}`, Approval: agent.ApprovalAwaiting})
	model := llmtest.NewFunc(func(call int, _ llm.Request) llmtest.Step {
		if call == 0 {
			return llmtest.Tools(llmtest.Call("p", "propose_action", map[string]any{"action": "restart"}))
		}
		return llmtest.Tools(llmtest.Call("x", investigate.SubmitName, map[string]any{"conclusion": "inconclusive"}))
	})
	var got string
	RunOne(context.Background(), s, Options{Model: model, ModelName: "scripted", onSteps: func(_ agent.Result, steps []agent.Step) {
		for _, st := range steps {
			if st.Name == "propose_action" {
				got = st.Approval
			}
		}
	}})
	if got != agent.ApprovalAwaiting {
		t.Fatalf("approval mark: %q", got)
	}
}

// The system prompt of an investigation is byte for byte the same from one run to the next while the
// site notes stay the same, so the model service's prefix cache holds; changing them changes it.
func TestSystemPromptStable(t *testing.T) {
	system := func(notes string) string {
		var got string
		model := llmtest.NewFunc(func(call int, req llm.Request) llmtest.Step {
			if call == 0 {
				got = req.System
			}
			return llmtest.Tools(llmtest.Call("x", investigate.SubmitName, map[string]any{"conclusion": "inconclusive"}))
		})
		RunOne(context.Background(), recorded(), Options{Model: model, ModelName: "scripted", SiteNotes: notes})
		return got
	}
	first, second := system("夜间批处理会让 db-main 的 CPU 到 90%"), system("夜间批处理会让 db-main 的 CPU 到 90%")
	if first == "" || first != second || !strings.Contains(first, "环境已知情况") {
		t.Fatalf("not stable:\n%s\n---\n%s", first, second)
	}
	if changed := system("db-main 每周日维护"); changed == first || !strings.Contains(changed, "每周日维护") {
		t.Fatal("changed notes did not change the prompt")
	}
	if none := system(""); strings.Contains(none, "环境已知情况") {
		t.Fatal("empty notes still added a section")
	}
}

// With history, the prefetch finds the earlier confirmed case, and a rejection with its lesson.
func TestHistoryPrefetch(t *testing.T) {
	for _, class := range []string{"c01", "c26"} {
		s, sim, err := Simulate(class, 6, SimEnd)
		if err != nil {
			t.Fatal(err)
		}
		if s, err = WithHistory(s); err != nil {
			t.Fatal(err)
		}
		env := simEnvironment(s, sim, func() time.Time { return s.Now }, agenttools.Verdicts{})
		var similar agent.Tool
		for _, tool := range env.tools {
			if tool.Name == agenttools.SimilarIncidentsName {
				similar = tool
			}
		}
		res, err := similar.Run(context.Background(), auth.User{Username: "eval", Role: "viewer"}, json.RawMessage(`{"incident_id":1}`))
		env.close()
		if err != nil || res.Conclusion != "" {
			t.Fatalf("%s: %v %q", class, err, res.Conclusion)
		}
		want := `"kind":"confirmed"`
		if class == "c26" {
			want = `"lesson":"上次判断`
		}
		if !strings.Contains(res.Content, want) || !strings.Contains(res.Content, "告警名 ") {
			t.Fatalf("%s: %s", class, res.Content)
		}
	}
}

// The recording may omit a prefetch when the tool is unavailable during the investigation.
func TestReplayWithoutOptionalPrefetch(t *testing.T) {
	s := recorded()
	var calls []Call
	for _, c := range s.Calls {
		if c.Tool != agenttools.SimilarIncidentsName {
			calls = append(calls, c)
		}
	}
	s.Calls = calls
	model := llmtest.NewFunc(func(int, llm.Request) llmtest.Step {
		return llmtest.Tools(llmtest.Call("x", investigate.SubmitName, map[string]any{"conclusion": "inconclusive"}))
	})
	r := RunOne(context.Background(), s, Options{Model: model, ModelName: "scripted"})
	if r.Usage.Unrecorded != 0 || r.Usage.Prefetched != 2 || r.Usage.FailedCalls != 0 {
		t.Fatalf("metrics: %+v", r.Usage)
	}
}
