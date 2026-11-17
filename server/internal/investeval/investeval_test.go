package investeval

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/auth"
	"picus/internal/incidents"
	"picus/internal/investigate"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
)

// The rule baseline goes through the whole pipeline on simulated questions: the prefetch, the real
// tools against the stand-ins, submit_report and its check, the score.
func TestSimulatedPipeline(t *testing.T) {
	for _, tc := range []struct {
		class   string
		verdict []string
	}{
		{"c01", []string{VerdictHit, VerdictPartial, VerdictMiss}}, // what the algorithm ranks first decides
		{"c26", []string{VerdictCorrectNone, VerdictFalsePositive}},
	} {
		s, _, err := Simulate(tc.class, 6, SimEnd)
		if err != nil {
			t.Fatal(err)
		}
		r := RunOne(context.Background(), s, Options{Model: NewRules(), ModelName: RulesModel})
		if r.Error != "" {
			t.Fatalf("%s: %s", s.Name, r.Error)
		}
		if r.Usage.Prefetched != 2 || len(r.Calls) < 3 || !r.Calls[0].Prefetch || !r.Calls[1].Prefetch {
			t.Fatalf("%s: the prefetch did not run first: %+v", s.Name, r.Calls)
		}
		if r.Report == nil || r.Report.Status == investigate.StatusFailed {
			t.Fatalf("%s: no report: %+v", s.Name, r.Report)
		}
		if !contains(tc.verdict, r.Score.Verdict) {
			t.Fatalf("%s: verdict %q", s.Name, r.Score.Verdict)
		}
		if r.Score.Conclusion == "root_cause" && (!r.Score.EvidenceValid || r.Score.Agreement != AgreeSame) {
			t.Fatalf("%s: the baseline adopts the first candidate with valid citations: %+v", s.Name, r.Score)
		}
	}
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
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
			"evidence":   []map[string]string{{"ref": "E2", "finding": "C1 是 db-main"}, {"ref": "E3", "finding": "db-main 的 up 为 0"}},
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
	if r.Usage.Unrecorded != 1 || r.Usage.FailedCalls != 1 || r.Usage.ConcludedCalls != 1 || r.Usage.Prefetched != 2 {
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

// A finished run, exported, replays to the same report: every call it made is served from the export.
func TestExportRoundTrip(t *testing.T) {
	var res agent.Result
	var steps []agent.Step
	s := recorded()
	RunOne(context.Background(), s, Options{Model: investigator(), ModelName: "scripted", onSteps: func(r agent.Result, st []agent.Step) {
		res, steps = r, st
	}})
	report := investigate.Settle(res, steps)
	report.ID, report.Status, report.Language, report.ReviewNote = 42, investigate.StatusConfirmed, "zh-CN", "确认，连接串 password=hunter2 已轮换"
	started := replayAt
	report.StartedAt = &started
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
	if c := byQuery[`query_promql {"query":"up"}`]; c.Content != `{"series":[{"labels":{"service":"db-main"},"last":0}]}` || c.Summary != "1 条序列" {
		t.Fatalf("plain call: %+v", c)
	}
	if c := byQuery[`query_promql {"query":"rate(errors[5m])"}`]; !c.Failed || !strings.HasPrefix(c.Content, MsgUnrecorded) {
		t.Fatalf("failed call: %+v", c)
	}
	if len(out.Calls) != 5 || !out.Calls[0].Prefetch || !out.Calls[1].Prefetch || out.Calls[2].Prefetch {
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
	again := RunOne(context.Background(), loaded[0], Options{Model: investigator(), ModelName: "scripted"})
	if again.Error != "" || again.Score.Verdict != VerdictHit || again.Usage.Unrecorded != 0 {
		t.Fatalf("replay of the export: %s %+v %+v", again.Error, again.Score, again.Usage)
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

func TestDefaultRedact(t *testing.T) {
	for in, want := range map[string]string{
		`password=hunter2 user=bob`:                `password=*** user=bob`,
		`{"api_key": "sk-1234", "name": "x"}`:      `{"api_key": "***", "name": "x"}`,
		`Authorization: Bearer abcdefghijkl`:       `Authorization: ***`,
		`curl -H 'X-Token: zzz' https://u:pw@host`: `curl -H 'X-Token: ***' https://u:***@host`,
		`DB_PASSWORD='s3cret' ok`:                  `DB_PASSWORD='***' ok`,
		`nothing secret here`:                      `nothing secret here`,
	} {
		if got := DefaultRedact(in); got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}

func TestScore(t *testing.T) {
	if !mentions("调用 a->b 超时", "a→b") || mentions("order-api-v2 报错", "order-api") || !mentions("根因：Order-API 发布", "order-api") {
		t.Fatal("mentions")
	}
	edge := Scenario{Truth: Truth{Expect: ExpectRootCause, Objects: []string{"web→cart"}, Partial: []string{"cart", "web"}}}
	for object, want := range map[string]string{"web->cart": VerdictHit, "cart": VerdictPartial, "redis": VerdictMiss} {
		sc := score(edge, investigate.Report{Status: investigate.StatusPending, Object: object}, nil)
		if sc.Verdict != want {
			t.Errorf("edge, %s: %s, want %s", object, sc.Verdict, want)
		}
	}
	// No object: the root cause sentence decides.
	if sc := score(edge, investigate.Report{Status: investigate.StatusPending, RootCause: "web 到 cart 之间（web→cart）网络延迟"}, nil); sc.Verdict != VerdictHit {
		t.Errorf("by sentence: %s", sc.Verdict)
	}
	none := Scenario{Truth: Truth{Expect: ExpectNone}}
	if sc := score(none, investigate.Report{Status: investigate.StatusPending, Object: "web"}, nil); sc.Verdict != VerdictFalsePositive || sc.Points != 0 {
		t.Errorf("false positive: %+v", sc)
	}
	if sc := score(none, investigate.Report{Status: investigate.StatusInconclusive}, nil); sc.Verdict != VerdictCorrectNone || sc.Points != 1 {
		t.Errorf("correct none: %+v", sc)
	}
	if sc := score(edge, investigate.Report{Status: investigate.StatusInconclusive}, nil); sc.Verdict != VerdictMiss {
		t.Errorf("inconclusive with a root cause: %+v", sc)
	}
	rejected := Scenario{Truth: Truth{Expect: ExpectUnknown, Rejected: []string{"web"}}}
	if sc := score(rejected, investigate.Report{Status: investigate.StatusPending, Object: "web"}, nil); sc.Verdict != VerdictRejectedAgain {
		t.Errorf("rejected again: %+v", sc)
	}
	if sc := score(rejected, investigate.Report{Status: investigate.StatusPending, Object: "cart"}, nil); sc.Scored {
		t.Errorf("a new answer to a rejection is not scored: %+v", sc)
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
