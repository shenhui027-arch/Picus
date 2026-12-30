package investigate

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"picus/internal/agent"
	"picus/internal/incidents"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
	"picus/internal/redact"
)

var runSteps = []agent.Step{
	{ID: 10, Kind: agent.StepModel, Status: agent.StepOK},
	{ID: 11, Kind: agent.StepTool, Name: "query_promql", Status: agent.StepOK, Ref: "E1", Summary: "CPU 98%",
		Arguments: json.RawMessage(`{"query":"cpu{service=\"api\"}"}`), Targets: serviceTargetsForTest("api")},
	{ID: 12, Kind: agent.StepTool, Name: "query_logql", Status: agent.StepError},
	{ID: 13, Kind: agent.StepTool, Name: "query_logql", Status: agent.StepOK, Ref: "E2", Result: "api returned 200",
		Arguments: json.RawMessage(`{"query":"{service=\"api\"}"}`), Targets: serviceTargetsForTest("api")},
}

func serviceTargetsForTest(name string) []agent.Target {
	return []agent.Target{{Labels: map[string]string{"service": name}}}
}

func args(over map[string]any) json.RawMessage {
	base := map[string]any{
		"conclusion": "root_cause", "root_cause": "内存耗尽", "object": "api",
		"window_start": "2026-11-13T10:00:00+08:00", "window_end": "2026-11-13T10:30:00+08:00",
		"evidence": []map[string]string{{"ref": "E1", "finding": "CPU 98%"}, {"ref": "E1", "finding": "持续 10 分钟"}},
		"gaps":     []string{}, "actions": []map[string]string{{"kind": "approval", "title": "重启 api", "command": "kubectl rollout restart"}},
	}
	for k, v := range over {
		if v == nil {
			delete(base, k)
		} else {
			base[k] = v
		}
	}
	raw, _ := json.Marshal(base)
	return raw
}

func evidence(n int, ref, finding string) []map[string]string {
	out := make([]map[string]string, n)
	for i := range out {
		out[i] = map[string]string{"ref": ref, "finding": finding}
	}
	return out
}

// check refuses only what leaves a conclusion unfounded; how a report is written (times, kinds,
// empty entries, counts, lengths, unknown fields) is tolerated and never sent back.
func TestCheck(t *testing.T) {
	failed := []agent.Step{{ID: 1, Kind: agent.StepTool, Status: agent.StepError}}
	cases := []struct {
		name  string
		args  json.RawMessage
		steps []agent.Step
		want  string // "" = passes
	}{
		{"valid root cause, one ref cited twice", args(nil), runSteps, ""},
		{"inconclusive without evidence", args(map[string]any{"conclusion": "inconclusive", "root_cause": "", "evidence": []any{}}), nil, ""},
		{"empty window", args(map[string]any{"window_start": "", "window_end": ""}), runSteps, ""},
		{"not a JSON object", json.RawMessage(string(args(nil)) + `{}`), runSteps, "不是合法的 JSON"},
		{"bad conclusion", args(map[string]any{"conclusion": "maybe"}), runSteps, "conclusion 只能是"},
		{"conclusion of the wrong type", json.RawMessage(`{"conclusion": 1}`), runSteps, "conclusion 只能是"},
		{"root cause empty", args(map[string]any{"root_cause": " "}), runSteps, "root_cause 不能为空"},
		{"root cause without evidence", args(map[string]any{"evidence": []any{}}), runSteps, "至少要有一条依据"},
		{"root cause with empty findings only", args(map[string]any{"evidence": evidence(2, "E1", " ")}), runSteps, "至少要有一条依据"},
		{"unknown ref lists the usable ones", args(map[string]any{"evidence": evidence(1, "E3", "x")}), runSteps, "可用的引用号：E1、E2"},
		{"failed call is not citable", args(map[string]any{"evidence": evidence(1, "", "x")}), runSteps, "可用的引用号：E1、E2"},
		{"no successful call yet", args(nil), failed, "还没有任何成功的工具调用"},
		{"inconclusive evidence is checked too", args(map[string]any{"conclusion": "inconclusive", "evidence": evidence(1, "E7", "x")}), runSteps, "可用的引用号"},
		// Tolerated, never sent back.
		{"unknown field", args(map[string]any{"confidence": 0.9}), runSteps, ""},
		{"empty finding next to a real one", args(map[string]any{"evidence": []map[string]string{{"ref": "E1", "finding": "CPU 98%"}, {"ref": "E9", "finding": " "}}}), runSteps, ""},
		{"window not RFC3339", args(map[string]any{"window_start": "2026-11-13 10:00"}), runSteps, ""},
		{"window without zone", args(map[string]any{"window_end": "2026-11-13T10:00:00"}), runSteps, ""},
		{"window reversed", args(map[string]any{"window_start": "2026-11-13T11:00:00+08:00"}), runSteps, ""},
		{"unknown action kind", args(map[string]any{"actions": []map[string]string{{"kind": "execute", "title": "x"}}}), runSteps, ""},
		{"empty action title", args(map[string]any{"actions": []map[string]string{{"kind": "ticket", "title": ""}}}), runSteps, ""},
		{"much evidence", args(map[string]any{"evidence": evidence(maxEvidence+5, "E1", "x")}), runSteps, ""},
		{"many gaps", args(map[string]any{"gaps": make([]string, maxGaps+5)}), runSteps, ""},
		{"long finding", args(map[string]any{"evidence": evidence(1, "E1", strings.Repeat("长", maxText+1))}), runSteps, ""},
		{"long root cause", args(map[string]any{"root_cause": strings.Repeat("长", maxText+1)}), runSteps, ""},
		{"long refutation", args(map[string]any{"refutation": strings.Repeat("查", 801)}), runSteps, ""},
	}
	for _, c := range cases {
		err := check(c.args, c.steps)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: unexpected %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: got %v, want %q", c.name, err, c.want)
		}
	}
}

// candidatesResult is the result of a get_rca_candidates call numbering the objects C1, C2, ...
func candidatesResult(objects ...string) string {
	var b strings.Builder
	b.WriteString(`[E9] 工具 get_rca_candidates 的结果：{"verdict":"candidates","candidates":[`)
	for i, object := range objects {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"id":"C%d","object":"%s"}`, i+1, object)
	}
	return b.String() + "]}"
}

// The candidate fields only accept IDs of the last successful get_rca_candidates (IDs are numbered
// per call, and the report page shows the last one), and a root cause chosen while candidates
// were given has to say how the first one was challenged. What object the model wrote beside a
// candidate is not checked: the platform fills it in from the candidate.
func TestCheckCandidates(t *testing.T) {
	// The two calls number different objects C1: the earlier C1 is db-a, the last C1 is api.
	steps := append(slices.Clone(runSteps),
		agent.Step{ID: 20, Kind: agent.StepTool, Name: "get_rca_candidates", Status: agent.StepOK, Ref: "E3", Result: candidatesResult("db-a", "cache", "db-b", "queue")},
		agent.Step{ID: 21, Kind: agent.StepTool, Name: "get_rca_candidates", Status: agent.StepOK, Ref: "E4", Result: candidatesResult("api", "db-a", "web-gateway→member-svc")},
		agent.Step{ID: 23, Kind: agent.StepTool, Name: "query_promql", Status: agent.StepOK, Ref: "E6", Result: "db-a on node-2", Targets: []agent.Target{{Labels: map[string]string{"service": "db-a", "host": "node-2"}}}},
	)
	// The last call says the baseline is too short: its candidates are clues only.
	short := append(slices.Clone(steps), agent.Step{ID: 22, Kind: agent.StepTool, Name: "get_rca_candidates", Status: agent.StepOK, Ref: "E5",
		Result: strings.Replace(candidatesResult("api"), `"verdict":"candidates"`, `"verdict":"insufficient_baseline"`, 1)})
	cases := []struct {
		name  string
		over  map[string]any
		want  string
		steps []agent.Step // nil uses steps
	}{
		{"chosen from the last result, challenged", map[string]any{"candidate": "C1", "refutation": "查了 E3 的调用链，没有推翻", "ruled_out": []map[string]string{{"candidate": "C2", "reason": "名次靠后"}}}, "", nil},
		{"only an earlier result had it", map[string]any{"candidate": "C4", "refutation": "查过"}, "最后一次成功的 get_rca_candidates", nil},
		{"ruled out an unknown one", map[string]any{"candidate": "C1", "refutation": "查过", "ruled_out": []map[string]string{{"candidate": "C7", "reason": "x"}}}, "ruled_out", nil},
		{"ruled out without a reason", map[string]any{"candidate": "C1", "refutation": "查过", "ruled_out": []map[string]string{{"candidate": "C2"}}}, "", nil},
		{"no refutation", map[string]any{"candidate": "C1"}, "refutation 不能为空", nil},
		{"an object other than the candidate's", map[string]any{"candidate": "C1", "object": "db-a（上游 checkout）", "refutation": "查过"}, "", nil},
		{"short baseline, root cause without refutation", map[string]any{}, "基线历史不足", short},
		{"short baseline, chosen candidate without refutation", map[string]any{"candidate": "C1"}, "基线历史不足", short},
		{"short baseline, independent evidence given", map[string]any{"candidate": "C1", "refutation": "E1 的 CPU 指标独立显示内存耗尽"}, "", short},
		{"short baseline, independent root with an unresolved clue", map[string]any{
			"object": "node-2", "refutation_checks": []RefutationCheck{{Check: "基线不足，线索待核验", Result: "inconclusive", Refs: []string{}}},
		}, "", short},
		{"short baseline, inconclusive needs none", map[string]any{"conclusion": "inconclusive"}, "", short},
		{"a lower candidate, the first not ruled out", map[string]any{"candidate": "C2", "refutation": "查过"}, "排第一的候选 C1", nil},
		{"a lower candidate, ruled out without evidence", map[string]any{"candidate": "C2", "refutation": "查过", "ruled_out": []map[string]string{{"candidate": "C1", "reason": "不像"}}}, "要带证据", nil},
		{"a lower candidate, ruled out with evidence", map[string]any{"candidate": "C2", "refutation": "查过", "ruled_out": []map[string]string{{"candidate": "C1", "reason": "api 的错误率一直正常 [E1]"}}}, "", nil},
		{"outside, the evidence in the refutation", map[string]any{"candidate": "", "refutation": "E2 的日志显示 api 正常", "ruled_out": []map[string]string{{"candidate": "C1", "reason": "日志正常"}}}, "", nil},
		{"outside, citing a failed call", map[string]any{"candidate": "", "refutation": "查过", "ruled_out": []map[string]string{{"candidate": "C1", "reason": "E7 显示正常"}}}, "要带证据", nil},
		{"outside, a ref only inside a word", map[string]any{"candidate": "", "refutation": "查过 TYPE1", "ruled_out": []map[string]string{{"candidate": "C1", "reason": "STAGE2 正常"}}}, "要带证据", nil},
		{"the first ruled out twice, the last reason empty", map[string]any{"candidate": "C2", "refutation": "查过", "ruled_out": []map[string]string{{"candidate": "C1", "reason": "错误率正常 [E1]"}, {"candidate": "C1", "reason": " "}}}, "", nil},
		{"the first ruled out twice, the evidence in the first", map[string]any{"candidate": "C2", "refutation": "查过", "ruled_out": []map[string]string{{"candidate": "C1", "reason": "错误率正常 [E1]"}, {"candidate": "C1", "reason": "不像"}}}, "", nil},
		{"the first ruled out twice, neither with evidence", map[string]any{"candidate": "C2", "refutation": "查过", "ruled_out": []map[string]string{{"candidate": "C1", "reason": "不像"}, {"candidate": "C1", "reason": ""}}}, "要带证据", nil},
	}
	for _, c := range cases {
		if c.steps == nil {
			c.steps = steps
		}
		if c.over["candidate"] == "C2" || c.over["object"] == "node-2" {
			c.over["evidence"] = evidence(1, "E6", "db-a on node-2")
		}
		err := check(args(c.over), c.steps)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

// Given a candidate, the report's object is the candidate's or one instance of it; without one,
// or when the candidates result gives no object, it is what the model wrote.
func TestObjectComesFromTheCandidate(t *testing.T) {
	steps := append(slices.Clone(runSteps), agent.Step{ID: 20, Kind: agent.StepTool, Name: "get_rca_candidates", Status: agent.StepOK, Ref: "E3",
		Result: candidatesResult("order-api", "mysql-orders")},
		agent.Step{ID: 21, Kind: agent.StepTool, Name: "get_restarts", Status: agent.StepOK, Ref: "E4", Result: `{"items":[{"name":"mysql-orders","attrs":{"host":"node-3"}}]}`})
	steps[1].Arguments = json.RawMessage(`{"query":"error_rate{service=\"order-api\"}"}`)
	steps[1].Targets = serviceTargetsForTest("order-api")
	steps[3].Targets, steps[3].Result = serviceTargetsForTest("checkout-web"), "checkout-web 返回错误"
	// An instance this run never saw is a guess: sent back.
	unseen := args(map[string]any{"candidate": "C2", "object": "mysql-orders@node-99:3306", "refutation": "查过调用链，没有推翻",
		"ruled_out": []map[string]string{{"candidate": "C1", "reason": "错误率正常 [E1]"}}})
	if err := check(unseen, steps); err == nil || !strings.Contains(err.Error(), "node-99") {
		t.Fatalf("unseen instance: %v", err)
	}
	// node-3 is seen, node-3 is not node-30.
	prefix := args(map[string]any{"candidate": "C2", "object": "mysql-orders@node-30:3306", "refutation": "查过调用链，没有推翻",
		"ruled_out": []map[string]string{{"candidate": "C1", "reason": "错误率正常 [E1]"}}})
	if err := check(prefix, steps); err == nil {
		t.Fatal("an instance on a host only named inside another's name passed")
	}
	for _, c := range []struct {
		over   map[string]any
		object string
	}{
		{map[string]any{"candidate": "C1", "object": "order-api（及下游 mysql-orders；告警对象 checkout-web）"}, "order-api"},
		{map[string]any{"candidate": "C2", "object": "order-api"}, "mysql-orders"},
		{map[string]any{"candidate": "C2", "object": nil}, "mysql-orders"},
		{map[string]any{"candidate": "", "object": "checkout-web"}, "checkout-web"},
		// An instance of the candidate is the more precise object (drill H-03: one broker of the queue).
		{map[string]any{"candidate": "C2", "object": "mysql-orders@node-3:3306"}, "mysql-orders@node-3:3306"},
		{map[string]any{"candidate": "C2", "object": "mysql-orders@node-3:3306、order-api"}, "mysql-orders"},
		{map[string]any{"candidate": "C2", "object": "mysql-orders@node-3:99999"}, "mysql-orders"},
		// One instance of the candidate named in the root cause is the object; two leave the candidate.
		{map[string]any{"candidate": "C2", "object": "mysql-orders", "root_cause": "mysql-orders@node-3:3306 被主动停止"}, "mysql-orders@node-3:3306"},
		{map[string]any{"candidate": "C2", "object": nil, "root_cause": "mysql-orders@node-3:3306 与 mysql-orders@node-4:3306 先后停止"}, "mysql-orders"},
		{map[string]any{"candidate": "C2", "object": "mysql-orders@"}, "mysql-orders"},
	} {
		c.over["refutation"] = "查过调用链，没有推翻"
		c.over["ruled_out"] = []map[string]string{{"candidate": "C1", "reason": "错误率正常 [E1]"}}
		if c.over["candidate"] == "C2" {
			c.over["evidence"] = evidence(1, "E4", "mysql-orders 在 node-3 重启")
		} else if c.object == "checkout-web" {
			c.over["evidence"] = evidence(1, "E2", "checkout-web 的日志")
		}
		raw := args(c.over)
		if err := check(raw, steps); err != nil {
			t.Fatalf("%v: %v", c.over, err)
		}
		if out := settle(agent.Result{Status: agent.StatusCompleted, Final: raw}, steps); out.object != c.object {
			t.Errorf("%v: object %q, want %q", c.over, out.object, c.object)
		}
	}
}

// What check tolerates is put right as the report is stored.
func TestSubmittedReportIsTidied(t *testing.T) {
	gaps := []string{" ", "缺日志"}
	for range maxGaps + 2 {
		gaps = append(gaps, "缺一项")
	}
	raw := args(map[string]any{
		"window_start": "2026-11-13T11:00:00+08:00", "window_end": "2026-11-13T10:00:00+08:00",
		"evidence": []map[string]string{{"ref": "E1", "finding": " "}, {"ref": "E1", "finding": "CPU 98%"}},
		"gaps":     gaps,
		"actions":  []map[string]string{{"kind": "readonly", "title": "看曲线"}, {"kind": "ticket", "title": " "}, {"kind": "approval", "title": "重启"}},
	})
	if err := check(raw, runSteps); err != nil {
		t.Fatal(err)
	}
	out := settle(agent.Result{Status: agent.StatusCompleted, Final: raw}, runSteps)
	if out.windowStart == nil || out.windowEnd == nil || !out.windowStart.Before(*out.windowEnd) ||
		!out.windowStart.Equal(time.Date(2026, 11, 13, 2, 0, 0, 0, time.UTC)) {
		t.Fatalf("window %v – %v", out.windowStart, out.windowEnd)
	}
	if len(out.evidence) != 1 || out.evidence[0].Finding != "CPU 98%" {
		t.Fatalf("evidence = %+v", out.evidence)
	}
	if len(out.gaps) != maxGaps || out.gaps[0] != "缺日志" {
		t.Fatalf("gaps = %q", out.gaps)
	}
	if len(out.actions) != 2 || out.actions[0] != (Action{Kind: "readonly", Title: "看曲线"}) || out.actions[1].Kind != "approval" {
		t.Fatalf("actions = %+v", out.actions)
	}
	if !slices.Equal(out.truncated, []string{"gaps"}) {
		t.Fatalf("truncated = %q", out.truncated)
	}

	unreadable := settle(agent.Result{Status: agent.StatusCompleted, Final: args(map[string]any{"window_start": "昨天上午", "window_end": "2026-11-13T10:00:00"})}, runSteps)
	if unreadable.windowStart != nil || unreadable.windowEnd != nil {
		t.Fatalf("unreadable window kept: %v – %v", unreadable.windowStart, unreadable.windowEnd)
	}
}

// legacyActionRow supplies a stored actions column without a database or a rewrite of the row.
type legacyActionRow []byte

func (row legacyActionRow) Scan(dest ...any) error {
	for _, column := range dest {
		if raw, ok := column.(*[]byte); ok {
			*raw = []byte("null")
		}
	}
	*dest[22].(*[]byte) = row // actions in reportColumns
	return nil
}

func TestReportActionCommandRedaction(t *testing.T) {
	original := []Action{
		{Kind: "approval", Title: "Check access", Command: "probe --password " + strings.Repeat("demo9", maxText/5+1) + " --summary", RequestID: 42},
		{Kind: "readonly", Title: "Read state", Command: "probe --status"},
	}
	want := slices.Clone(original)
	want[0].Command = "probe --password " + redact.Placeholder + " --summary"
	raw := args(map[string]any{"actions": original})
	out := settle(agent.Result{Status: agent.StatusCompleted, Final: raw}, runSteps)
	if !slices.Equal(out.actions, want) {
		t.Fatal("report recommendations must be masked before clipping or export")
	}
	if cut := clipFields(&out); len(cut) != 0 || !slices.Equal(out.actions, want) {
		t.Fatal("storing the report must preserve the non-sensitive arguments and approval reference")
	}
	stored, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := scanReport(legacyActionRow(stored))
	if err != nil || !slices.Equal(legacy.Actions, want) {
		t.Fatal("reading a legacy report must mask commands and preserve unrelated fields")
	}
}

// Every text field is cut to what a report keeps as it is stored, and named, so the console can
// mark it as cut.
func TestClipFields(t *testing.T) {
	long := strings.Repeat("长", maxText+3)
	out := outcome{
		rootCause: long, object: "api", refutation: long,
		ruledOut: []RuledOut{{Candidate: "C2", Reason: "短"}, {Candidate: "C3", Reason: long}},
		evidence: []Evidence{{Ref: "E1", Finding: "短"}, {Ref: "E1", Finding: long}},
		gaps:     []string{long},
		actions:  []Action{{Kind: "readonly", Title: "看", Command: long}},
	}
	original := out.evidence
	cut := clipFields(&out)
	want := []string{"root_cause", "refutation", "ruled_out[1].reason", "evidence[1].finding", "gaps[0]", "actions[0].command"}
	if !slices.Equal(cut, want) {
		t.Fatalf("cut = %q, want %q", cut, want)
	}
	for _, s := range []string{out.rootCause, out.refutation, out.ruledOut[1].Reason, out.evidence[1].Finding, out.gaps[0], out.actions[0].Command} {
		if n := utf8.RuneCountInString(s); n != maxText {
			t.Fatalf("kept %d characters", n)
		}
	}
	if original[1].Finding != long {
		t.Fatal("the outcome passed in was changed")
	}
	if clipFields(&outcome{rootCause: strings.Repeat("长", maxText)}) != nil {
		t.Fatal("a field at the limit was cut")
	}
}

// The tool asks for the language specified in the message without checking the submitted text.
func TestBodyLanguageIsOnlyAskedFor(t *testing.T) {
	chinese := args(map[string]any{
		"root_cause": "api 内存耗尽，进程被系统杀掉",
		"evidence":   []map[string]string{{"ref": "E1", "finding": "内存使用率持续升高"}},
	})
	tool := submitTool()
	if err := tool.Check(chinese, runSteps); err != nil {
		t.Fatalf("Chinese report body: %v", err)
	}
	if !strings.Contains(tool.Description, "首条消息指定的回答语言") || !strings.Contains(string(tool.Schema), "按指定的回答语言写") {
		t.Fatal("submit_report lacks the language instruction")
	}
}

// The schema the engine checks a submission against lets through everything check tolerates.
func TestSubmitSchemaIsLenient(t *testing.T) {
	for _, raw := range []string{
		string(args(nil)),
		`{"conclusion":"inconclusive"}`,
		`{"conclusion":"inconclusive","gaps":"只有一条缺口","evidence":{"ref":"E1","finding":"x"}}`,
		`{"conclusion":"inconclusive","actions":[{"kind":"readonly","title":"看"}],"ruled_out":[{"candidate":"C2"}],"confidence":0.5}`,
	} {
		if _, problems := agent.CheckArguments(submitSchema, json.RawMessage(raw)); len(problems) != 0 {
			t.Errorf("%s: %q", raw, problems)
		}
	}
	for raw, want := range map[string]string{
		`{}`:                     "conclusion：缺少这个必填字段",
		`{"conclusion":"maybe"}`: "conclusion：只能取 root_cause、no_fault、inconclusive",
		// A suggestion that needs a change must not pass as a read-only one for want of a kind.
		`{"conclusion":"inconclusive","actions":[{"kind":"execute","title":"重启"}]}`: "actions[0].kind：只能取 readonly、approval、ticket",
		`{"conclusion":"inconclusive","evidence":[{"finding":"x"}]}`:                "evidence[0].ref：缺少这个必填字段",
	} {
		if _, problems := agent.CheckArguments(submitSchema, json.RawMessage(raw)); !slices.ContainsFunc(problems, func(p string) bool { return strings.HasPrefix(p, want) }) {
			t.Errorf("%s: %q, want %q", raw, problems, want)
		}
	}
}

func TestCheckRootCauseNeedsEvidenceBeyondKnowledge(t *testing.T) {
	steps := []agent.Step{
		{ID: 1, Kind: agent.StepTool, Name: "read_knowledge", Status: agent.StepOK, Ref: "E1"},
		{ID: 2, Kind: agent.StepTool, Name: "query_promql", Status: agent.StepOK, Ref: "E2", Result: `{"series":[{"latest":0.98}]}`},
		{ID: 3, Kind: agent.StepTool, Name: "search_knowledge", Status: agent.StepOK, Ref: "E3"},
	}
	want := "根因的依据不能只有知识库或代码，请至少引用一条本次的指标、日志、调用链等工具结果，或把 conclusion 设为 inconclusive"
	for _, ref := range []string{"E1", "E3"} {
		raw := args(map[string]any{"evidence": evidence(1, ref, "文档中的步骤，仅供参考")})
		if err := check(raw, steps); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("knowledge ref %s: %v", ref, err)
		}
	}
	raw := args(map[string]any{"evidence": []map[string]string{
		{"ref": "E1", "finding": "文档中的步骤，仅供参考"},
		{"ref": "E2", "finding": "本次 CPU 98%"},
	}})
	if err := check(raw, steps); err != nil {
		t.Fatalf("telemetry and knowledge: %v", err)
	}
	if err := check(args(map[string]any{"conclusion": "inconclusive", "evidence": evidence(1, "E1", "文档中的步骤，仅供参考")}), steps); err != nil {
		t.Fatalf("inconclusive: %v", err)
	}
}

func TestRootCauseRequiresTargetObservation(t *testing.T) {
	for _, tc := range []struct {
		name, tool, payload, observation string
		observed                         bool
	}{
		{"loaded skill", "load_skill", "instructions", "", false},
		{"metric catalog", "get_metric_capabilities", "metric names", "", false},
		{"loaded tools", "load_tools", "definitions", "", false},
		{"empty query", "query_promql", "no data", agent.ObservationNoData, false},
		{"empty replay", "query_promql", `{"series":[]}`, "", false},
		{"no output", "query_logql", "", "", false},
		{"partial scan", "log_overview", "no changes so far", agent.ObservationPartialScan, false},
		{"snapshot", TransportCheckName, `{"rtt_ms":30}`, ObservationTransportSnapshot, false},
		{"other proxy", TransportCheckName, `{"rtt_ms":30}`, ObservationTransportCorroboration, false},
		{"zero measured", "query_promql", `{"series":[{"latest":0}]}`, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := []agent.Step{
				{Kind: agent.StepTool, Name: tc.tool, Status: agent.StepOK, Ref: "E1", Result: tc.payload, Observation: tc.observation},
				{Kind: agent.StepTool, Name: tc.tool, Status: agent.StepOK, Ref: "E2", Origin: "E1"},
				{Kind: agent.StepTool, Name: "read_result", Status: agent.StepOK, Ref: "E3", Arguments: json.RawMessage(`{"ref":"E2"}`)},
			}
			raw := args(map[string]any{"evidence": evidence(1, "E3", "现场结果")})
			problems := draftProblems(raw, steps)
			if tc.observed {
				if len(problems) != 0 {
					t.Fatalf("measured zero rejected: %+v", problems)
				}
			} else if len(problems) != 1 || problems[0].Code != "root_cause_unobserved" {
				t.Fatalf("unobserved root cause: %+v", problems)
			}
			steps = append(steps, agent.Step{Kind: agent.StepTool, Name: "query_promql", Status: agent.StepOK, Ref: "E4", Result: `{"series":[{"latest":1}]}`})
			raw = args(map[string]any{"evidence": append(evidence(1, "E3", "旁证"), evidence(1, "E4", "实测值")...)})
			if err := check(raw, steps); err != nil {
				t.Fatalf("independent observation rejected: %v", err)
			}
		})
	}
}

func TestCandidatesReuseRestoresOriginalWindow(t *testing.T) {
	const ranking = `{"verdict":"candidates","window":{"start":"2026-11-13T02:00:00Z","end":"2026-11-13T02:30:00Z"},"candidates":[{"id":"C1","object":"api"}],"elevated":[{"object":"db"}]}`
	steps := append(slices.Clone(runSteps),
		agent.Step{Kind: agent.StepTool, Name: "get_rca_candidates", Status: agent.StepOK, Ref: "E3", Result: ranking},
		agent.Step{Kind: agent.StepTool, Name: "get_rca_candidates", Status: agent.StepOK, Ref: "E4", Result: candidatesResult("cache")},
		agent.Step{Kind: agent.StepTool, Name: "get_rca_candidates", Status: agent.StepOK, Ref: "E5", Origin: "E3", Result: "沿用 E3"},
		agent.Step{Kind: agent.StepTool, Name: "get_rca_candidates", Status: agent.StepOK, Ref: "E6", Origin: "E5", Result: "沿用 E5"},
	)
	raw := args(map[string]any{"candidate": "C1", "refutation": "核对过第一候选", "evidence": append(evidence(1, "E6", "候选 C1"), evidence(1, "E1", "CPU 98%")...)})
	if err := check(raw, steps); err != nil {
		t.Fatal(err)
	}
	if out := settle(agent.Result{Final: raw}, steps); out.topObject != "api" || out.object != "api" || out.agreement != AgreementTop {
		t.Fatalf("wrong candidate on reused window: %+v", out)
	}
	if cmp := compareWithCandidates(submission{Conclusion: conclusionRootCause, Candidate: "C1"}, steps); cmp.topCall.ref != "E3" || cmp.topCall.window == nil {
		t.Fatalf("lost original scope: %+v", cmp.topCall)
	}
	if !slices.ContainsFunc(draftProblems(args(noFault(nil)), steps), func(p draftProblem) bool { return p.Code == "no_fault_elevated" }) {
		t.Fatal("reuse lost the elevated baseline")
	}
}

func TestSubmittedKnowledgeEvidenceCarriesItsSource(t *testing.T) {
	steps := append(slices.Clone(runSteps), agent.Step{
		ID: 14, Kind: agent.StepTool, Name: "read_knowledge", Status: agent.StepOK, Ref: "E3",
		Result: `[E3] {"title":"连接池排查","heading":"排查步骤","link":"/knowledge/documents/7?section=1","content":"截断`,
	})
	raw := args(map[string]any{"evidence": []map[string]string{
		{"ref": "E3", "finding": "《连接池排查》的排查步骤建议核对指标，仅供参考"},
		{"ref": "E1", "finding": "本次 CPU 98%"},
	}})
	if err := check(raw, steps); err != nil {
		t.Fatal(err)
	}
	out := settle(agent.Result{Status: agent.StatusCompleted, Final: raw}, steps)
	if len(out.evidence) != 2 || out.evidence[0].Source == nil {
		t.Fatalf("evidence = %+v", out.evidence)
	}
	want := EvidenceSource{Title: "连接池排查", Heading: "排查步骤", Link: "/knowledge/documents/7?section=1"}
	if *out.evidence[0].Source != want || out.evidence[1].Source != nil {
		t.Errorf("sources = %+v / %+v", out.evidence[0].Source, out.evidence[1].Source)
	}
}

func TestPagedKnowledgeEvidenceUsesItsOrigin(t *testing.T) {
	steps := append(slices.Clone(runSteps),
		agent.Step{ID: 14, Kind: agent.StepTool, Name: "read_knowledge", Status: agent.StepOK, Ref: "E3",
			Result: `[E3] {"title":"连接池排查","heading":"排查步骤","link":"/knowledge/documents/7?section=1","content":"截断`},
		agent.Step{ID: 15, Kind: agent.StepTool, Name: "read_result", Status: agent.StepOK, Ref: "E4", Arguments: json.RawMessage(`{"ref":"E3"}`), Result: "文档续页"},
		agent.Step{ID: 16, Kind: agent.StepTool, Name: "read_result", Status: agent.StepOK, Ref: "E5", Arguments: json.RawMessage(`{"ref":"E4"}`), Result: "下一页"},
	)
	raw := args(map[string]any{"evidence": evidence(1, "E5", "文档的建议，仅供参考")})
	if err := check(raw, steps); err == nil || !strings.Contains(err.Error(), "根因的依据不能只有知识库或代码") {
		t.Fatalf("knowledge page: %v", err)
	}
	raw = args(map[string]any{"evidence": []map[string]string{
		{"ref": "E5", "finding": "文档的建议，仅供参考"},
		{"ref": "E1", "finding": "本次 CPU 98%"},
	}})
	if err := check(raw, steps); err != nil {
		t.Fatal(err)
	}
	out := settle(agent.Result{Status: agent.StatusCompleted, Final: raw}, steps)
	item := out.evidence[0]
	want := EvidenceSource{Title: "连接池排查", Heading: "排查步骤", Link: "/knowledge/documents/7?section=1"}
	if item.Tool != "read_result" || item.StepID != 16 || item.Source == nil || *item.Source != want {
		t.Fatalf("paged evidence: %+v", item)
	}
}

func TestOriginStopsOnMissingReferencesAndCycles(t *testing.T) {
	first := agent.Step{ID: 1, Name: "read_result", Ref: "E1", Arguments: json.RawMessage(`{"ref":"E2"}`)}
	second := agent.Step{ID: 2, Name: "read_result", Ref: "E2", Arguments: json.RawMessage(`{"ref":"E1"}`)}
	for _, byRef := range []map[string]agent.Step{nil, {"E1": first, "E2": second}} {
		if got, traced := origin(first, byRef); got.ID != first.ID || traced {
			t.Fatalf("broken chain returned step %d", got.ID)
		}
	}
}

func TestInsufficientBaselineNeedsCitedIndependentEvidence(t *testing.T) {
	steps := []agent.Step{
		{ID: 1, Kind: agent.StepTool, Name: "get_rca_candidates", Status: agent.StepOK, Ref: "E1", Result: `{"verdict":"insufficient_baseline"}`},
		{ID: 2, Kind: agent.StepTool, Name: "read_result", Status: agent.StepOK, Ref: "E2", Arguments: json.RawMessage(`{"ref":"E1"}`)},
		{ID: 3, Kind: agent.StepTool, Name: "read_knowledge", Status: agent.StepOK, Ref: "E3"},
	}
	over := map[string]any{"refutation": "已查候选，但不足以独立确认", "evidence": evidence(1, "E1", "候选线索")}
	want := "基线历史不足时，根因必须有候选结果之外的依据"
	if err := check(args(over), steps); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("candidates alone: %v", err)
	}
	over["evidence"] = []map[string]string{{"ref": "E2", "finding": "候选续页"}, {"ref": "E3", "finding": "文档建议，仅供参考"}}
	if err := check(args(over), steps); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("candidates page and knowledge: %v", err)
	}
	steps = append(steps,
		agent.Step{ID: 4, Kind: agent.StepTool, Name: "query_logql", Status: agent.StepOK, Ref: "E4", Result: "OOMKilled"},
		agent.Step{ID: 5, Kind: agent.StepTool, Name: "read_result", Status: agent.StepOK, Ref: "E5", Arguments: json.RawMessage(`{"ref":"E4"}`)},
	)
	for _, ref := range []string{"E4", "E5"} {
		over["evidence"] = []map[string]string{{"ref": "E2", "finding": "候选线索"}, {"ref": ref, "finding": "本次日志确认 OOMKilled"}}
		if err := check(args(over), steps); err != nil {
			t.Fatalf("with logs %s: %v", ref, err)
		}
	}
}

func TestSettle(t *testing.T) {
	collectedRefs := []string{"E1", "E2"}
	cases := []struct {
		name      string
		res       agent.Result
		status    string
		rootCause string
		evidence  []string
		reason    string
		code      string
	}{
		{"root cause", agent.Result{Status: agent.StatusCompleted, Final: args(nil)}, StatusAwaitingReview, "内存耗尽", []string{"E1", "E1"}, "", ""},
		{"inconclusive drops its root cause", agent.Result{Status: agent.StatusCompleted, Final: args(map[string]any{"conclusion": "inconclusive"})},
			StatusInconclusive, "", []string{"E1", "E1"}, "证据不足", "model_inconclusive"},
		{"text answer", agent.Result{Status: agent.StatusLimit, StopReason: agent.StopNoFinalAnswer, Text: "根因是内存"},
			StatusInconclusive, "", collectedRefs, "只给出了文字回答", agent.StopNoFinalAnswer},
		{"time limit", agent.Result{Status: agent.StatusLimit, StopReason: agent.StopMaxDuration}, StatusInconclusive, "", collectedRefs, "总时长上限", agent.StopMaxDuration},
		{"cut off", agent.Result{Status: agent.StatusLimit, StopReason: agent.StopMaxTokens}, StatusInconclusive, "", collectedRefs, "截断", agent.StopMaxTokens},
		{"model failed", agent.Result{Status: agent.StatusFailed, StopReason: agent.StopModelError, Error: "连接模型服务异常"}, StatusFailed, "", collectedRefs, "连接模型服务异常", "run_failed"},
		{"server stopped", agent.Result{Status: agent.StatusCancelled}, StatusFailed, "", collectedRefs, "服务停止", "cancelled"},
	}
	for _, c := range cases {
		out := settle(c.res, runSteps)
		var got []string
		for _, e := range out.evidence {
			got = append(got, e.Ref)
		}
		if out.status != c.status || out.rootCause != c.rootCause || strings.Join(got, ",") != strings.Join(c.evidence, ",") ||
			!strings.Contains(out.reason, c.reason) || out.reasonCode != c.code {
			t.Errorf("%s: %+v", c.name, out)
		}
		if c.res.Final == nil && out.object != "" {
			t.Errorf("%s: object %q on a report without a root cause", c.name, out.object)
		}
	}

	// Evidence collected by the system points at the real steps and never leaves a finding empty.
	out := settle(agent.Result{Status: agent.StatusLimit, StopReason: agent.StopMaxDuration}, runSteps)
	if e := out.evidence; e[0] != (Evidence{Ref: "E1", StepID: 11, Tool: "query_promql", Finding: "CPU 98%", Origin: originPlatform}) ||
		e[1] != (Evidence{Ref: "E2", StepID: 13, Tool: "query_logql", Finding: noSummary, Origin: originPlatform}) {
		t.Fatalf("collected = %+v", e)
	}
	// Submitted evidence gets the step and tool of the call it cites; the window is parsed.
	out = settle(agent.Result{Status: agent.StatusCompleted, Final: args(nil)}, runSteps)
	if out.evidence[0].StepID != 11 || out.evidence[0].Tool != "query_promql" || out.evidence[0].Origin != "" || out.windowStart == nil ||
		!out.windowStart.Equal(time.Date(2026, 11, 13, 2, 0, 0, 0, time.UTC)) || len(out.actions) != 1 {
		t.Fatalf("submitted = %+v", out)
	}
}

// A run that ends without a submission that passed check still leaves a report: the findings of the
// last draft whose citations hold up come first, then every other successful call; the draft's gaps
// are kept, with why it was sent back; it shows no root cause and no object.
func TestUnsubmittedReportUsesTheLastDraft(t *testing.T) {
	steps := append(slices.Clone(runSteps),
		agent.Step{ID: 14, Kind: agent.StepTool, Name: "get_rca_candidates", Status: agent.StepOK, Ref: "E3", Result: candidatesResult("api")},
		// An earlier draft, superseded by the last one.
		agent.Step{ID: 15, Kind: agent.StepTool, Name: submitName, Status: agent.StepError, Error: "早先的问题",
			Arguments: args(map[string]any{"gaps": []string{"早先的缺口"}})},
		agent.Step{ID: 16, Kind: agent.StepTool, Name: submitName, Status: agent.StepError, Error: strings.Repeat("依据引用的 \"E9\" 不对；", 30),
			Arguments: args(map[string]any{
				"candidate": "C1", "object": "api（上游 web）",
				"evidence": []map[string]string{
					{"ref": "E2", "finding": "日志里有 OOMKilled"},
					{"ref": "E9", "finding": "不存在的引用"},
					{"ref": "E1", "finding": "C2 的指标"}, // names a candidate its result does not hold
					{"ref": "E3", "finding": "C1 排第一"},
				},
				"gaps": "缺少内存曲线", // a single value where a list is expected, as the engine would have taken it
			})},
	)
	out := settle(agent.Result{Status: agent.StatusLimit, StopReason: agent.StopMaxDuration}, steps)
	var got []string
	for _, e := range out.evidence {
		got = append(got, e.Origin+":"+e.Ref+":"+e.Finding)
	}
	want := []string{"draft:E2:日志里有 OOMKilled", "draft:E3:C1 排第一", "platform:E1:CPU 98%"}
	if !slices.Equal(got, want) {
		t.Fatalf("evidence = %q, want %q", got, want)
	}
	if out.status != StatusInconclusive || out.reasonCode != agent.StopMaxDuration || out.rootCause != "" || out.object != "" || out.candidate != "" {
		t.Fatalf("report = %+v", out)
	}
	if gaps := gapLines(out.gaps, out.systemGaps); len(out.gaps) != 1 || len(gaps) != 2 || gaps[0] != "缺少内存曲线" || !strings.HasPrefix(gaps[1], "报告草稿未通过校验：依据引用的 \"E9\"") ||
		utf8.RuneCountInString(strings.TrimPrefix(gaps[1], "报告草稿未通过校验：")) != 200 {
		t.Fatalf("gaps = %q", gaps)
	}

	// A draft cut off at the output limit is kept as text, not JSON: there is no draft, only why.
	cutOff := append(slices.Clone(runSteps), agent.Step{ID: 17, Kind: agent.StepTool, Name: submitName, Status: agent.StepError,
		Error: "输出被截断，未执行", Arguments: json.RawMessage(`"{\"conclusion\":\"root_cause\",\"evidence\":[{\"ref\":\"E1\""`)})
	out = settle(agent.Result{Status: agent.StatusLimit, StopReason: agent.StopMaxTokens}, cutOff)
	if !slices.Equal(refs(out.evidence), []string{"E1", "E2"}) || !slices.Equal(gapLines(out.gaps, out.systemGaps), []string{"报告草稿未通过校验：输出被截断，未执行"}) {
		t.Fatalf("cut-off draft: evidence %+v gaps %q %+v", out.evidence, out.gaps, out.systemGaps)
	}

	// No draft at all: the evidence of the run, and no gap about a draft.
	out = settle(agent.Result{Status: agent.StatusLimit, StopReason: agent.StopNoFinalAnswer}, runSteps)
	if !slices.Equal(refs(out.evidence), []string{"E1", "E2"}) || len(out.gaps)+len(out.systemGaps) != 0 {
		t.Fatalf("no draft: %+v", out)
	}
}

// The draft a report falls back on is the last one that can be read: a later draft cut off at the
// output limit does not hide it, though why it was sent back is the one of the draft used.
func TestFallbackLooksPastACutOffDraft(t *testing.T) {
	steps := append(slices.Clone(runSteps),
		agent.Step{ID: 14, Kind: agent.StepTool, Name: submitName, Status: agent.StepError, Error: "依据引用不对",
			Arguments: args(map[string]any{"evidence": []map[string]string{{"ref": "E2", "finding": "日志里有 OOMKilled"}}, "gaps": []string{"缺少内存曲线"}})},
		agent.Step{ID: 15, Kind: agent.StepTool, Name: submitName, Status: agent.StepError, Error: "输出被截断，未执行",
			Arguments: json.RawMessage(`"{\"conclusion\":\"root_cause\",\"evidence\":[{\"ref\":\"E1\""`)},
	)
	out := settle(agent.Result{Status: agent.StatusLimit, StopReason: agent.StopMaxTokens}, steps)
	if !slices.Equal(refs(out.evidence), []string{"E2", "E1"}) || out.evidence[0].Origin != originDraft || out.evidence[1].Origin != originPlatform ||
		!slices.Equal(gapLines(out.gaps, out.systemGaps), []string{"缺少内存曲线", "报告草稿未通过校验：依据引用不对"}) {
		t.Fatalf("evidence %+v gaps %q", out.evidence, out.gaps)
	}
}

// A run that failed, a single model call timing out say, keeps what its last draft found as well;
// the report stays failed, with the reason of the failure.
func TestFailedRunKeepsTheDraft(t *testing.T) {
	steps := append(slices.Clone(runSteps), agent.Step{ID: 14, Kind: agent.StepTool, Name: submitName, Status: agent.StepError, Error: "依据引用不对",
		Arguments: args(map[string]any{"evidence": []map[string]string{{"ref": "E2", "finding": "日志里有 OOMKilled"}}, "gaps": []string{"缺少内存曲线"}})})
	for _, c := range []struct {
		res          agent.Result
		code, reason string
	}{
		{agent.Result{Status: agent.StatusFailed, StopReason: agent.StopModelError, Error: "模型调用超时"}, "run_failed", "模型调用超时"},
		{agent.Result{Status: agent.StatusCancelled}, "cancelled", "服务停止"},
	} {
		out := settle(c.res, steps)
		if out.status != StatusFailed || out.reasonCode != c.code || !strings.Contains(out.reason, c.reason) || out.rootCause != "" ||
			!slices.Equal(refs(out.evidence), []string{"E2", "E1"}) || out.evidence[0].Origin != originDraft ||
			!slices.Equal(gapLines(out.gaps, out.systemGaps), []string{"缺少内存曲线", "报告草稿未通过校验：依据引用不对"}) {
			t.Fatalf("%s: %+v", c.code, out)
		}
	}
}

// What a fallback report keeps is bounded: the draft's lists as a submitted report's are, the tool
// calls the platform lists at maxCollected; what is cut is named in truncated_fields.
func TestFallbackReportSaysWhatItCut(t *testing.T) {
	steps := []agent.Step{{ID: 1, Kind: agent.StepModel, Status: agent.StepOK}}
	for i := 1; i <= maxEvidence+maxCollected+5; i++ {
		steps = append(steps, agent.Step{ID: int64(i + 1), Kind: agent.StepTool, Name: "query_promql", Status: agent.StepOK, Ref: fmt.Sprintf("E%d", i),
			Arguments: json.RawMessage(fmt.Sprintf(`{"query":"q%d"}`, i)), Summary: fmt.Sprintf("ok %d", i)})
	}
	var many []map[string]string
	for i := 1; i <= maxEvidence+3; i++ {
		many = append(many, map[string]string{"ref": fmt.Sprintf("E%d", i), "finding": "看到了"})
	}
	gaps := make([]string, maxGaps+1)
	for i := range gaps {
		gaps[i] = "缺口"
	}
	steps = append(steps, agent.Step{ID: 999, Kind: agent.StepTool, Name: submitName, Status: agent.StepError, Error: "不对",
		Arguments: args(map[string]any{"evidence": many, "gaps": gaps})})
	out := settle(agent.Result{Status: agent.StatusLimit, StopReason: agent.StopMaxDuration}, steps)
	draft, platform := 0, 0
	for _, e := range out.evidence {
		switch e.Origin {
		case originDraft:
			draft++
		case originPlatform:
			platform++
		}
	}
	if draft != maxEvidence || platform != maxCollected || !slices.Equal(out.truncated, []string{"evidence", "gaps"}) || len(out.gaps) != maxGaps || len(out.systemGaps) != 1 {
		t.Fatalf("%d from the draft, %d listed, truncated %q, %d gaps, %d of the platform", draft, platform, out.truncated, len(out.gaps), len(out.systemGaps))
	}

	// Only the platform's list past its bound: still said.
	out = settle(agent.Result{Status: agent.StatusLimit, StopReason: agent.StopMaxDuration}, steps[:len(steps)-1])
	if len(out.evidence) != maxCollected || !slices.Equal(out.truncated, []string{"evidence"}) {
		t.Fatalf("%d listed, truncated %q", len(out.evidence), out.truncated)
	}
	// Within the bounds, nothing is said to be cut.
	out = settle(agent.Result{Status: agent.StatusLimit, StopReason: agent.StopMaxDuration}, runSteps)
	if len(out.truncated) != 0 {
		t.Fatalf("truncated %q", out.truncated)
	}
}

// A run that went round in circles: the platform's list keeps one line per call that says something
// new (the same tool with the same arguments, in any key order, or the same summary, counts once),
// takes the newest, gives every tool a place before one tool gets a second, and says it left calls out.
func TestFallbackEvidenceSkipsRepeatsAndCoversTools(t *testing.T) {
	var steps []agent.Step
	n := 0
	call := func(tool, arguments, summary string) {
		n++
		steps = append(steps, agent.Step{ID: int64(100 + n), Seq: n, Kind: agent.StepTool, Name: tool, Status: agent.StepOK,
			Ref: fmt.Sprintf("E%d", n), Arguments: json.RawMessage(arguments), Summary: summary})
	}
	call("log_overview", `{}`, "3 个服务有错误日志")
	call("get_rca_candidates", `{"incident_id":1}`, "2 个候选")
	for i := 0; i < 500; i++ {
		if i%2 == 0 {
			call("query_promql", `{"query":"up","range":"15m"}`, "5 条序列，最新值最大 1")
		} else {
			call("query_promql", `{ "range": "15m", "query": "up" }`, "5 条序列，最新值最大 1")
		}
		if i%100 == 0 {
			// Other arguments, the same answer: a repeat as well.
			call("query_promql", fmt.Sprintf(`{"query":"up","range":"%dm"}`, 16+i), "5 条序列，最新值最大 1")
		}
	}
	call("query_logql", `{"query":"{app=\"api\"}"}`, "12 条错误")
	call("query_promql", `{"query":"rate(errors[5m])"}`, "错误率 3%")
	call("log_overview", `{}`, "3 个服务有错误日志") // the same call as the first one, newer
	steps = append(steps, agent.Step{ID: 9999, Seq: n + 1, Kind: agent.StepModel, Status: agent.StepError, Error: "已到本次运行的总时长上限"})

	out := settle(agent.Result{Status: agent.StatusLimit, StopReason: agent.StopMaxDuration}, steps)
	type line struct{ tool, finding string }
	seen := map[line]bool{}
	tools := map[string]string{}
	lastSeq := 0
	for _, e := range out.evidence {
		if seen[line{e.Tool, e.Finding}] {
			t.Fatalf("listed twice: %s %s (%+v)", e.Tool, e.Finding, out.evidence)
		}
		seen[line{e.Tool, e.Finding}] = true
		tools[e.Tool] = e.Ref
		seq := int(e.StepID - 100)
		if seq <= lastSeq {
			t.Fatalf("not in the order the calls happened: %+v", out.evidence)
		}
		lastSeq = seq
	}
	if len(out.evidence) != 5 || len(tools) != 4 {
		t.Fatalf("evidence = %+v", out.evidence)
	}
	// The newest of each repeated call: the last log_overview, the last "up" query.
	if tools["log_overview"] != fmt.Sprintf("E%d", n) || !slices.Contains(refs(out.evidence), fmt.Sprintf("E%d", n-3)) {
		t.Fatalf("not the newest calls: %+v", out.evidence)
	}
	if !slices.Equal(out.truncated, []string{"evidence"}) {
		t.Fatalf("truncated = %q", out.truncated)
	}

	// More different calls than the list keeps: every tool still has a place, the newest calls are kept.
	steps, n = nil, 0
	call("log_overview", `{}`, "3 个服务有错误日志")
	call("get_rca_candidates", `{"incident_id":1}`, "2 个候选")
	for i := 0; i < maxCollected*2; i++ {
		call("query_promql", fmt.Sprintf(`{"query":"q%d"}`, i), fmt.Sprintf("结果 %d", i))
	}
	out = settle(agent.Result{Status: agent.StatusLimit, StopReason: agent.StopMaxDuration}, steps)
	got := refs(out.evidence)
	want := []string{"E1", "E2"}
	for i := n - (maxCollected - 2) + 1; i <= n; i++ {
		want = append(want, fmt.Sprintf("E%d", i))
	}
	if !slices.Equal(got, want) || !slices.Equal(out.truncated, []string{"evidence"}) {
		t.Fatalf("evidence %q, want %q; truncated %q", got, want, out.truncated)
	}
}

// A run that failed on the model keeps the code and params it gave the failure, so the console words
// it in the reader's language; its text stays beside them. A failure without a code is run_failed.
func TestFailedRunKeepsItsReasonCode(t *testing.T) {
	for _, c := range []struct {
		name   string
		res    agent.Result
		code   string
		params map[string]any
	}{
		{"no answer", agent.Result{Status: agent.StatusFailed, Error: "模型没有给出回答（已重试 4 次）",
			ErrorReason: llm.Reason{Code: agent.ErrorNoAnswer, Params: map[string]any{agent.ParamRetries: 4}}},
			agent.ErrorNoAnswer, map[string]any{"retries": 4}},
		{"throttled, retried", agent.Result{Status: agent.StatusFailed, Error: "对方限流（429），请稍后重试：slow down（已重试 4 次）",
			ErrorReason: llm.Reason{Code: "llm.rate_limited", Params: map[string]any{"status": 429, "detail": "slow down", agent.ParamRetries: 4}}},
			"llm.rate_limited", map[string]any{"status": 429, "detail": "slow down", "retries": 4}},
		{"asked to wait too long", agent.Result{Status: agent.StatusFailed, Error: "对方限流（429），请稍后重试（服务端要求等待 2 分钟后再试，超过了最多等待的 30 秒，没有再试）",
			ErrorReason: llm.Reason{Code: "llm.rate_limited", Params: map[string]any{"status": 429, agent.ParamRetryAfter: int64(120), agent.ParamRetryCap: int64(30)}}},
			"llm.rate_limited", map[string]any{"status": 429, "retry_after_s": int64(120), "retry_cap_s": int64(30)}},
		{"no code", agent.Result{Status: agent.StatusFailed, Error: "连接模型服务异常"}, "run_failed", nil},
	} {
		out := settle(c.res, runSteps)
		if out.status != StatusFailed || out.reasonCode != c.code || out.reason != c.res.Error || fmt.Sprint(out.reasonParams) != fmt.Sprint(c.params) {
			t.Errorf("%s: code %q, params %v, reason %q", c.name, out.reasonCode, out.reasonParams, out.reason)
		}
	}
}

// A call the tool reduced to a conclusion ("nothing wrong found") is a successful call: the report
// may cite it as ruled out, and IDs from its detail count as held by it once the model read them.
func TestConcludedCallIsCitable(t *testing.T) {
	steps := []agent.Step{
		{ID: 10, Seq: 1, Kind: agent.StepModel, Status: agent.StepOK},
		{ID: 11, Seq: 2, Kind: agent.StepTool, Name: "query_promql", Status: agent.StepOK, Ref: "E1", Summary: "CPU 98%"},
		{ID: 12, Seq: 3, Kind: agent.StepTool, Name: "log_overview", Status: agent.StepOK, Ref: "E2", Concluded: true,
			Result:     "[E2] 工具 log_overview 的结论（引用号 E2）：\nlog_overview：服务 db 在 … 无异常。",
			FullResult: `{"templates":[{"id":"T-0a1b2c","change":"steady"}]}`},
	}
	submission := args(map[string]any{"evidence": []map[string]string{
		{"ref": "E1", "finding": "CPU 98%"},
		{"ref": "E2", "finding": "db 的日志与基线相比无变化，已排除；模板 T-0a1b2c 一直存在"},
	}})
	// The model never fetched the detail: the template ID could only be a guess.
	if err := submitTool().Check(submission, steps); err == nil || !strings.Contains(err.Error(), "T-0a1b2c") {
		t.Fatalf("an ID of an unread detail was taken: %v", err)
	}
	read := func(id int64, seq int, ref, result string) agent.Step {
		return agent.Step{ID: id, Seq: seq, Kind: agent.StepTool, Name: "read_result", Status: agent.StepOK, Ref: fmt.Sprintf("E%d", seq),
			Arguments: json.RawMessage(`{"ref":"` + ref + `"}`), Result: result}
	}
	// A read of another ref does not count.
	if err := submitTool().Check(submission, append(slices.Clone(steps), read(13, 4, "E1", `T-0a1b2c`))); err == nil {
		t.Fatal("a read of another ref made the ID count")
	}
	// Read after the call: the ID counts, and the conclusion alone stands as evidence.
	if err := submitTool().Check(submission, append(slices.Clone(steps), read(13, 4, "E2", `{"templates":[{"id":"T-0a1b2c"}]}`))); err != nil {
		t.Fatalf("a concluded call was refused as evidence after its detail was read: %v", err)
	}
	plain := args(map[string]any{"evidence": []map[string]string{{"ref": "E1", "finding": "CPU 98%"}, {"ref": "E2", "finding": "db 的日志与基线相比无变化，已排除"}}})
	if err := submitTool().Check(plain, steps); err != nil {
		t.Fatalf("a concluded call was refused as evidence: %v", err)
	}
}

// Of a result cut short the model saw the head; IDs past it count once it read further with
// read_result, as with a concluded call.
func TestTruncatedCallCountsPagesRead(t *testing.T) {
	steps := []agent.Step{
		{ID: 10, Seq: 1, Kind: agent.StepModel, Status: agent.StepOK},
		{ID: 11, Seq: 2, Kind: agent.StepTool, Name: "log_overview", Status: agent.StepOK, Ref: "E1", Truncated: true,
			Result:     `{"templates":[{"id":"T-0a1b2c","change":"new"}` + "\n…（结果过长已截断，用 read_result 读取后续）",
			FullResult: `{"templates":[{"id":"T-0a1b2c","change":"new"},{"id":"T-9f8e7d","change":"surge"}]}`},
	}
	submission := args(map[string]any{"evidence": []map[string]string{
		{"ref": "E1", "finding": "模板 T-0a1b2c 新出现，模板 T-9f8e7d 突增"},
	}})
	if err := submitTool().Check(submission, steps); err == nil || !strings.Contains(err.Error(), "T-9f8e7d") {
		t.Fatalf("an ID past the head was taken unread: %v", err)
	}
	read := agent.Step{ID: 12, Seq: 3, Kind: agent.StepTool, Name: "read_result", Status: agent.StepOK, Ref: "E2",
		Arguments: json.RawMessage(`{"ref":"E1"}`), Result: `{"id":"T-9f8e7d","change":"surge"}`}
	if err := submitTool().Check(submission, append(slices.Clone(steps), read)); err != nil {
		t.Fatalf("an ID read with read_result after a truncated call was refused: %v", err)
	}
}

// A report says how its root cause stands to the algorithm's candidates, ranked C1 first.
func TestAgreementWithTheCandidates(t *testing.T) {
	ids := []string{"C1", "C2", "C3"}
	for _, c := range []struct {
		conclusion, candidate string
		candidates            []string
		want                  string
	}{
		{conclusionRootCause, "C1", ids, AgreementTop},
		{conclusionRootCause, "C3", ids, AgreementLower},
		{conclusionRootCause, "", ids, AgreementOutside},
		{conclusionRootCause, "", nil, AgreementNoCandidates},
		{conclusionInconclusive, "C1", ids, ""},
	} {
		if got := agreementOf(c.conclusion, c.candidate, c.candidates); got != c.want {
			t.Errorf("%s %q of %v: %q, want %q", c.conclusion, c.candidate, c.candidates, got, c.want)
		}
	}
	// What a submission settles to carries it, with the first candidate's object.
	steps := append(slices.Clone(runSteps), agent.Step{ID: 20, Kind: agent.StepTool, Name: "get_rca_candidates", Status: agent.StepOK, Ref: "E3",
		Result: candidatesResult("order-api", "mysql-orders")})
	steps[1].Arguments = json.RawMessage(`{"query":"error_rate{service=\"order-api\"}"}`)
	steps[3].Arguments = json.RawMessage(`{"query":"{service=\"order-api\"}"}`)
	steps[1].Targets, steps[3].Targets = serviceTargetsForTest("order-api"), serviceTargetsForTest("order-api")
	steps = append(steps, agent.Step{ID: 22, Kind: agent.StepTool, Name: "query_promql", Status: agent.StepOK,
		Ref: "E5", Result: "mysql-orders and api", Targets: append(serviceTargetsForTest("mysql-orders"), serviceTargetsForTest("api")...)})
	// Called again, the tool found nothing: the report is still compared with the earlier candidates.
	again := append(slices.Clone(steps), agent.Step{ID: 21, Kind: agent.StepTool, Name: "get_rca_candidates", Status: agent.StepOK, Ref: "E4",
		Result: strings.Replace(candidatesResult(), `"verdict":"candidates"`, `"verdict":"no_anomaly"`, 1)})
	lower := args(map[string]any{"candidate": "C2", "refutation": "查过", "evidence": evidence(1, "E5", "mysql-orders 连接数升高"), "ruled_out": []map[string]string{{"candidate": "C1", "reason": "order-api 指标正常 [E1]"}}})
	for _, c := range []struct {
		name      string
		raw       json.RawMessage
		steps     []agent.Step
		agreement string
		topObject string
	}{
		{"a lower candidate", lower, steps, AgreementLower, "order-api"},
		{"the first candidate", args(map[string]any{"candidate": "C1", "refutation": "查过"}), steps, AgreementTop, "order-api"},
		{"inconclusive", args(map[string]any{"conclusion": "inconclusive"}), steps, "", ""},
		{"no candidates", args(map[string]any{}), runSteps, AgreementNoCandidates, ""},
		{"none in the last call, some earlier", args(map[string]any{"refutation": "E2 的日志显示 order-api 正常", "evidence": evidence(1, "E5", "api 连接数升高")}), again, AgreementOutside, "order-api"},
	} {
		if err := check(c.raw, c.steps); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		out := settle(agent.Result{Status: agent.StatusCompleted, Final: c.raw}, c.steps)
		if out.agreement != c.agreement || out.topObject != c.topObject {
			t.Errorf("%s: settled %q / %q, want %q / %q", c.name, out.agreement, out.topObject, c.agreement, c.topObject)
		}
	}
}

// When the last candidates call found none but an earlier one did, the report is compared with the
// first candidate of the latest earlier call that found some (payment-db here). Its IDs cannot be
// named any more, so the report's object stands for the choice: the same object agrees and needs no
// ruling out; any other is outside and rules that candidate out in refutation, citing a successful call.
func TestCandidatesGoneOnTheLastCall(t *testing.T) {
	steps := append(slices.Clone(runSteps),
		agent.Step{ID: 20, Kind: agent.StepTool, Name: "get_rca_candidates", Status: agent.StepOK, Ref: "E3", Result: candidatesResult("db-a", "cache")},
		agent.Step{ID: 21, Kind: agent.StepTool, Name: "get_rca_candidates", Status: agent.StepOK, Ref: "E4", Result: candidatesResult("payment-db", "db-a")},
		agent.Step{ID: 22, Kind: agent.StepTool, Name: "get_rca_candidates", Status: agent.StepOK, Ref: "E5",
			Result: strings.Replace(candidatesResult(), `"verdict":"candidates"`, `"verdict":"no_anomaly"`, 1)},
		agent.Step{ID: 23, Kind: agent.StepTool, Name: "get_rca_candidates", Status: agent.StepError, Ref: "", Result: "超时"},
	)
	steps[3].Arguments = json.RawMessage(`{"query":"{service=\"payment-db\"}"}`)
	steps[3].Targets = serviceTargetsForTest("payment-db")
	other := func(over map[string]any) map[string]any { over["object"] = "api"; return over }
	for _, c := range []struct {
		name      string
		over      map[string]any
		want      string
		agreement string
	}{
		// The root cause is on the earlier first candidate: it agrees, nothing to rule out.
		{"the same object", map[string]any{"object": "payment-db", "evidence": evidence(1, "E2", "payment-db 记录错误")}, "", AgreementTop},
		{"the same object, written in another case and spacing", map[string]any{"object": "  Payment-DB ", "evidence": evidence(1, "E2", "payment-db 记录错误")}, "", AgreementTop},
		// Another object: outside, and the earlier first candidate is ruled out with evidence.
		{"another object, no refutation", other(map[string]any{}), "更早的一次给出了，排第一的是 payment-db：如果根因不是它", ""},
		{"another object, the way to agree named", other(map[string]any{}), "把 object 填成 payment-db", ""},
		{"an object only containing it", map[string]any{"object": "payment-db-replica"}, "引用号", ""},
		{"a refutation without a ref", other(map[string]any{"refutation": "payment-db 看起来正常"}), "引用号", ""},
		{"a refutation citing an unknown ref", other(map[string]any{"refutation": "E9 显示 payment-db 正常"}), "引用号", ""},
		{"a refutation whose ref is part of a word", other(map[string]any{"refutation": "TYPE1 与 STAGE2 都正常"}), "引用号", ""},
		{"a refutation citing a call", other(map[string]any{"refutation": "payment-db 的日志未见异常 [E2]"}), "", AgreementOutside},
		{"ruled_out names the earlier IDs", other(map[string]any{"refutation": "E2 显示 payment-db 正常", "ruled_out": []map[string]string{{"candidate": "C1", "reason": "正常 [E2]"}}}), "ruled_out", ""},
		{"inconclusive needs none", map[string]any{"conclusion": "inconclusive"}, "", ""},
	} {
		raw := args(c.over)
		err := check(raw, steps)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
			continue
		}
		if err != nil {
			continue
		}
		out := settle(agent.Result{Status: agent.StatusCompleted, Final: raw}, steps)
		wantTop := "payment-db"
		if c.agreement == "" {
			wantTop = ""
		}
		if out.agreement != c.agreement || out.topObject != wantTop {
			t.Errorf("%s: settled %q / %q, want %q / %q", c.name, out.agreement, out.topObject, c.agreement, wantTop)
		}
	}
}

// A ref counts only standing on its own: TYPE1, STAGE2, CODE3 or PE12 name no call.
func TestRefutesDelimitedRefs(t *testing.T) {
	byRef, _ := citable(append(slices.Clone(runSteps),
		agent.Step{ID: 14, Kind: agent.StepTool, Name: "query_promql", Status: agent.StepOK, Ref: "E3", Targets: serviceTargetsForTest("api"), Result: `{"series":[{"latest":0}]}`},
		agent.Step{ID: 15, Kind: agent.StepTool, Name: "query_promql", Status: agent.StepOK, Ref: "E12", Targets: serviceTargetsForTest("api"), Result: `{"series":[{"latest":0}]}`}))
	for text, want := range map[string]bool{
		"[E1]":                true,
		"见 E2 的日志":            true,
		"E3、E12":              true,
		"（E12）显示正常":           true,
		"E1的错误率":              true,
		"TYPE1 正常":            false,
		"STAGE2 已完成":          false,
		"CODE3 未出现":           false,
		"PE12 偏高":             false,
		"E12a 与 E1x":          false,
		"E7 显示正常":             false, // not a successful call
		"type1 与 stage2，无引用号": false,
	} {
		if got := refutes(text, comparison{topObject: "api"}, byRef); got != want {
			t.Errorf("%q: %v, want %v", text, got, want)
		}
	}
}

// An object name with characters JSON escapes is read as it is, so the report compares the real name.
func TestCandidateObjectsAreDecoded(t *testing.T) {
	result := `[E3] 工具 get_rca_candidates 的结果：{"verdict":"candidates","candidates":[{"id":"C1","object":"svc\"blue"},{"id":"C2","object":"db"}]}` + "\n（附加说明）"
	ids, objects, verdict := readCandidates(result)
	if len(ids) != 2 || objects["C1"] != `svc"blue` || verdict != "candidates" {
		t.Fatalf("ids %v, objects %v, verdict %q", ids, objects, verdict)
	}
	// Cut short, the JSON does not decode: the fallback unquotes the name too.
	if _, objects, _ := readCandidates(result[:strings.Index(result, `"db"`)]); objects["C1"] != `svc"blue` {
		t.Fatalf("cut short: %v", objects)
	}
}

// An action of the report may point at a request only one the run's propose_action filed.
func TestActionRequestIDMustBeFiled(t *testing.T) {
	steps := append(slices.Clone(runSteps), agent.Step{ID: 30, Kind: agent.StepTool, Name: "propose_action", Status: agent.StepOK, Ref: "E5",
		Result: `[E5] 工具 propose_action 的结果：{"request_id": 12, "status": "pending"}`})
	with := func(id int64) json.RawMessage {
		return args(map[string]any{"actions": []map[string]any{{"kind": "approval", "title": "重启 api", "request_id": id}}})
	}
	if err := check(with(12), steps); err != nil {
		t.Fatalf("a filed request was refused: %v", err)
	}
	if err := check(with(13), steps); err == nil || !strings.Contains(err.Error(), "request_id 13") {
		t.Fatalf("a request the run did not file was taken: %v", err)
	}
	out := settle(agent.Result{Status: agent.StatusCompleted, Final: with(12)}, steps)
	if len(out.actions) != 1 || out.actions[0].RequestID != 12 {
		t.Fatalf("actions %+v", out.actions)
	}
}

// The request a propose_action result names is read from its JSON: one given back as the same
// proposal still waiting (existing) is the run's too, and a request id elsewhere in the result (a
// step's command) is not taken for it. A result cut short is still read.
func TestProposedRequestsReadTheResult(t *testing.T) {
	step := func(id int64, ref, result string) agent.Step {
		return agent.Step{ID: id, Kind: agent.StepTool, Name: "propose_action", Status: agent.StepOK, Ref: ref, Result: result}
	}
	steps := []agent.Step{
		step(1, "E1", `[E1] 工具 propose_action 的结果：{"request_id": 12, "existing": true, "steps": [{"exec": ["echo", "\"request_id\": 99"]}], "note": "同样的候选已经在等待审批"}`),
		step(2, "E2", `[E2] 工具 propose_action 的结果：{"request_id": 14, "status": "pen`),
		{ID: 3, Kind: agent.StepTool, Name: "propose_action", Status: agent.StepError, Ref: "E3", Result: `{"request_id": 15}`},
	}
	if got := proposedRequests(steps); !slices.Equal(got, []int64{12, 14}) {
		t.Fatalf("proposed %v", got)
	}
}

// What monitoring wrote into an alert is masked before the model reads it.
func TestIncidentMessageIsRedacted(t *testing.T) {
	d := incidentDetail{Incident: incidents.Incident{ID: 7, Title: "db down", Severity: "critical", Status: "firing",
		Description: "connection postgres://app:hunter2@db:5432/x refused", Labels: map[string]string{"api_key": "k-998877", "service": "db"}}}
	got := incidentMessage(d, time.UTC)
	if strings.Contains(got, "hunter2") || strings.Contains(got, "k-998877") || !strings.Contains(got, "service=db") || !strings.Contains(got, "db down") {
		t.Fatalf("message %s", got)
	}
}

func TestInvestigationMasksGroupDataBeforeClippingAndDelegation(t *testing.T) {
	gm := incidents.GroupMember{Incident: incidents.Incident{
		ID: 7, Title: "连接失败 postgres://app:group-marker" + strings.Repeat("x", 90) + "@db/db", Service: "token=service-marker",
		AssigneeName: "assignee-marker",
	}}
	d := incidentDetail{Incident: incidents.Incident{ID: 6}, Group: &incidents.Group{
		ID: 4, PrimaryID: 6, MemberCount: 2, Members: []incidents.GroupMember{{Incident: incidents.Incident{ID: 6}}, gm},
	}}
	tools := slices.Clone(fakeTools)
	traces := tools[0]
	traces.Name = "query_traces"
	req := NewRequest(Setup{Incident: d.Incident, Location: time.UTC, Tools: append(tools, traces),
		Context: groupMessage(d, time.UTC) + "\n上次结论 password=prior-marker", DelegateBrief: delegateBrief(d)})
	joined := joinedNote(d.Group, gm, incidents.ChangeCreated, time.UTC)
	concurrent := alertViewOf(incidents.ConcurrentItem{Incident: gm.Incident}, time.UTC)
	for name, text := range map[string]string{"opening": req.History[0].Text, "specialist": req.DelegateBrief, "joined": joined, "concurrent": concurrent.Title} {
		if strings.Contains(text, "-marker") || !strings.Contains(text, "连接失败") || !strings.Contains(text, redact.Placeholder) {
			t.Errorf("%s lost the useful title or exposed a synthetic marker", name)
		}
	}
	if !slices.Equal(joinedNoteIDs(joined), []int64{7}) {
		t.Fatal("masking broke the system note's coverage identity")
	}
	// Capture the real coordinator and specialist inputs. Authorship stays on site.
	req.History[0].Text += earlierClues([]SteerNote{{Who: "author-marker", Text: "补查连接池 token=clue-marker"}}, time.UTC)
	model := llmtest.NewScripted(
		llmtest.Tools(llmtest.Call("delegate", "delegate_task", map[string]string{"specialist": "sre", "task": "核验同组连接"})),
		llmtest.Text("没有足够数据。"), submit(conclusionInconclusive, ""),
	)
	req.Model = model
	if _, err := agent.NewMemory(nil).Run(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	requests := model.Requests()
	if len(requests) < 2 || !strings.Contains(allText(requests[0]), "补查连接池") || strings.Contains(allText(requests[0]), "-marker") {
		t.Fatal("the coordinator did not receive only the unsigned, masked clue")
	}
	specialist := allText(requests[1])
	if !strings.Contains(specialist, "核验同组连接") || !strings.Contains(specialist, "连接失败") ||
		!strings.Contains(specialist, redact.Placeholder) || strings.Contains(specialist, "-marker") || strings.Contains(specialist, "补查连接池") {
		t.Fatal("the specialist received a raw marker, signed history or an incomplete brief")
	}
}

func TestIncidentMessageGivesActualAlertFiringsForThisEpisode(t *testing.T) {
	start := time.Date(2026, 11, 25, 6, 1, 0, 0, time.UTC)
	low := start.Add(8 * time.Minute)
	setup := Setup{
		Incident: incidents.Incident{StartedAt: start.Add(-2 * time.Hour), LastSeenAt: low.Add(time.Minute)},
		Timeline: []incidents.TimelineEntry{{Kind: "system", Code: incidents.TimelineReopened, At: start}},
		Alerts: []incidents.Alert{
			{Name: "OldDiskAlert", StartsAt: start.Add(-2 * time.Hour)},
			{Name: "HostDiskSpaceCritical", StartsAt: start},
			{Name: "HostDiskSpaceLow", StartsAt: low},
		},
		Location: time.UTC,
	}
	got := NewRequest(setup).History[0].Text
	const firings = `[{"name":"HostDiskSpaceCritical","starts_at":"2026-11-25T06:01:00Z"},{"name":"HostDiskSpaceLow","starts_at":"2026-11-25T06:09:00Z"}]`
	if !strings.Contains(got, firings) || strings.Contains(got, "OldDiskAlert") ||
		!strings.Contains(got, "最近收到告警："+low.Add(time.Minute).Format(time.RFC3339)) {
		t.Fatalf("message = %s", got)
	}
}

func TestIncidentMessageAddsAlertNotes(t *testing.T) {
	setup := Setup{
		Incident: incidents.Incident{Description: "磁盘将满", Labels: map[string]string{"service": "db"}},
		Location: time.UTC,
		Alerts: []incidents.Alert{
			{Name: "DiskFull", Summary: "告警标题", Description: " 磁盘将满 "},
			{Name: "DiskSpaceLow", Description: "复制盘\n 只剩 5%", RunbookURL: "https://docs.example.com/disk"},
			{Name: "DiskSpaceLowAgain", Description: "复制盘 只剩 5%"},
		},
	}
	got := NewRequest(setup).History[0].Text
	want := "描述：磁盘将满\n告警补充说明：\n  - DiskSpaceLow：复制盘 只剩 5%\nRunbook：https://docs.example.com/disk\n标签：\n"
	if !strings.Contains(got, want) || strings.Contains(got, "告警标题") {
		t.Fatalf("message = %s", got)
	}

	setup.Alerts = setup.Alerts[:1]
	got = NewRequest(setup).History[0].Text
	if strings.Contains(got, "告警补充说明") || strings.Contains(got, "Runbook") {
		t.Fatalf("message with no extra notes = %s", got)
	}
}
