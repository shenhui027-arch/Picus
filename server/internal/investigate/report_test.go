package investigate

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/agent"
)

var runSteps = []agent.Step{
	{ID: 10, Kind: agent.StepModel, Status: agent.StepOK},
	{ID: 11, Kind: agent.StepTool, Name: "query_promql", Status: agent.StepOK, Ref: "E1", Summary: "CPU 98%"},
	{ID: 12, Kind: agent.StepTool, Name: "query_logql", Status: agent.StepError},
	{ID: 13, Kind: agent.StepTool, Name: "query_logql", Status: agent.StepOK, Ref: "E2"},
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
		{"unknown field", args(map[string]any{"confidence": 0.9}), runSteps, "参数不符合要求"},
		{"not JSON object fields", json.RawMessage(`{"conclusion": 1}`), runSteps, "参数不符合要求"},
		{"trailing content", json.RawMessage(string(args(nil)) + `{}`), runSteps, "多余的内容"},
		{"bad conclusion", args(map[string]any{"conclusion": "maybe"}), runSteps, "conclusion 只能是"},
		{"root cause empty", args(map[string]any{"root_cause": " "}), runSteps, "root_cause 不能为空"},
		{"root cause without evidence", args(map[string]any{"evidence": []any{}}), runSteps, "至少要有一条依据"},
		{"unknown ref lists the usable ones", args(map[string]any{"evidence": evidence(1, "E3", "x")}), runSteps, "可用的引用号：E1、E2"},
		{"failed call is not citable", args(map[string]any{"evidence": evidence(1, "", "x")}), runSteps, "可用的引用号：E1、E2"},
		{"no successful call yet", args(nil), failed, "还没有任何成功的工具调用"},
		{"inconclusive evidence is checked too", args(map[string]any{"conclusion": "inconclusive", "evidence": evidence(1, "E7", "x")}), runSteps, "可用的引用号"},
		{"empty finding", args(map[string]any{"evidence": evidence(1, "E1", " ")}), runSteps, "finding 为空"},
		{"window not RFC3339", args(map[string]any{"window_start": "2026-11-13 10:00"}), runSteps, "window_start 不是 RFC3339"},
		{"window without zone", args(map[string]any{"window_end": "2026-11-13T10:00:00"}), runSteps, "window_end 不是 RFC3339"},
		{"window reversed", args(map[string]any{"window_start": "2026-11-13T11:00:00+08:00"}), runSteps, "晚于"},
		{"bad action kind", args(map[string]any{"actions": []map[string]string{{"kind": "execute", "title": "x"}}}), runSteps, "kind 只能是"},
		{"empty action title", args(map[string]any{"actions": []map[string]string{{"kind": "ticket", "title": ""}}}), runSteps, "title 为空"},
		{"too much evidence", args(map[string]any{"evidence": evidence(maxEvidence+1, "E1", "x")}), runSteps, "依据最多"},
		{"too many gaps", args(map[string]any{"gaps": make([]string, maxGaps+1)}), runSteps, "gaps 最多"},
		{"too many actions", args(map[string]any{"actions": func() []map[string]string {
			a := make([]map[string]string, maxActions+1)
			for i := range a {
				a[i] = map[string]string{"kind": "readonly", "title": "x"}
			}
			return a
		}()}), runSteps, "建议操作最多"},
		{"finding too long", args(map[string]any{"evidence": evidence(1, "E1", strings.Repeat("长", maxFinding+1))}), runSteps, "请精简"},
		{"root cause too long", args(map[string]any{"root_cause": strings.Repeat("长", maxRootCause+1)}), runSteps, "请精简"},
	}
	for _, c := range cases {
		err := check(agent.DefaultLanguage, c.args, c.steps)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: unexpected %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: got %v, want %q", c.name, err, c.want)
		}
	}
}

// The candidate fields only accept IDs of the last successful get_rca_candidates (IDs are numbered
// per call, and the report page shows the last one), and a root cause chosen while candidates
// were given has to say how the first one was challenged.
func TestCheckCandidates(t *testing.T) {
	result := func(objects ...string) string {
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
	// The two calls number different objects C1: the earlier C1 is db-a, the last C1 is api (the
	// object of the base arguments).
	steps := append(slices.Clone(runSteps),
		agent.Step{ID: 20, Kind: agent.StepTool, Name: "get_rca_candidates", Status: agent.StepOK, Ref: "E3", Result: result("db-a", "cache", "db-b", "queue")},
		agent.Step{ID: 21, Kind: agent.StepTool, Name: "get_rca_candidates", Status: agent.StepOK, Ref: "E4", Result: result("api", "db-a", "web-gateway→member-svc")},
	)
	// The last call says the baseline is too short: its candidates are clues only.
	short := append(slices.Clone(steps), agent.Step{ID: 22, Kind: agent.StepTool, Name: "get_rca_candidates", Status: agent.StepOK, Ref: "E5",
		Result: strings.Replace(result("api"), `"verdict":"candidates"`, `"verdict":"insufficient_baseline"`, 1)})
	cases := []struct {
		name  string
		over  map[string]any
		want  string
		steps []agent.Step // nil uses steps
	}{
		{"chosen from the last result, challenged", map[string]any{"candidate": "C1", "refutation": "查了 E3 的调用链，没有推翻", "ruled_out": []map[string]string{{"candidate": "C2", "reason": "名次靠后"}}}, "", nil},
		{"only an earlier result had it", map[string]any{"candidate": "C4", "refutation": "查过"}, "最后一次成功的 get_rca_candidates", nil},
		{"ruled out an unknown one", map[string]any{"candidate": "C1", "refutation": "查过", "ruled_out": []map[string]string{{"candidate": "C7", "reason": "x"}}}, "ruled_out", nil},
		{"no refutation", map[string]any{"candidate": "C1"}, "refutation 不能为空", nil},
		{"C1 read off the earlier call", map[string]any{"candidate": "C1", "object": "db-a", "refutation": "查过"}, "而 object 写成了", nil},
		{"the earlier C1's object under its last ID", map[string]any{"candidate": "C2", "object": "db-a", "refutation": "查过"}, "", nil},
		{"a longer name sharing its prefix", map[string]any{"candidate": "C2", "object": "db-a2", "refutation": "查过"}, "而 object 写成了", nil},
		{"one of the objects a path names", map[string]any{"candidate": "C2", "object": "api → db-a", "refutation": "查过"}, "", nil},
		{"an edge written with spaces and ->", map[string]any{"candidate": "C3", "object": "web-gateway -> member-svc", "refutation": "查过"}, "", nil},
		{"short baseline, root cause without refutation", map[string]any{}, "基线历史不足", short},
		{"short baseline, chosen candidate without refutation", map[string]any{"candidate": "C1"}, "基线历史不足", short},
		{"short baseline, independent evidence given", map[string]any{"candidate": "C1", "refutation": "E1 的 CPU 指标独立显示内存耗尽"}, "", short},
		{"short baseline, inconclusive needs none", map[string]any{"conclusion": "inconclusive"}, "", short},
	}
	for _, c := range cases {
		if c.steps == nil {
			c.steps = steps
		}
		err := check(agent.DefaultLanguage, args(c.over), c.steps)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

// A field over its limit is sent back with its name, its length and the limit, so the model knows
// what to shorten and by how much.
func TestCheckNamesTheFieldOverItsLimit(t *testing.T) {
	over := map[string]any{
		"refutation": strings.Repeat("查", maxRefutation+1),
		"evidence":   []map[string]string{{"ref": "E1", "finding": "CPU 98%"}, {"ref": "E2", "finding": strings.Repeat("长", maxFinding+5)}},
		"gaps":       []string{strings.Repeat("缺", maxGap+2)},
	}
	err := check(agent.DefaultLanguage, args(over), runSteps)
	if err == nil {
		t.Fatal("accepted")
	}
	for _, want := range []string{
		fmt.Sprintf("refutation 共 %d 字，上限 %d 字", maxRefutation+1, maxRefutation),
		fmt.Sprintf("evidence[2].finding 共 %d 字，上限 %d 字", maxFinding+5, maxFinding),
		fmt.Sprintf("gaps[1] 共 %d 字，上限 %d 字", maxGap+2, maxGap),
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("lacks %q: %v", want, err)
		}
	}
}

// A note in parentheses after the object is not part of its name: the object is compared without it.
func TestCheckObjectWithANoteInParentheses(t *testing.T) {
	steps := append(slices.Clone(runSteps), agent.Step{ID: 20, Kind: agent.StepTool, Name: "get_rca_candidates", Status: agent.StepOK, Ref: "E3",
		Result: `[E3] 工具 get_rca_candidates 的结果：{"verdict":"candidates","candidates":[{"id":"C1","object":"order-api"},{"id":"C2","object":"mysql-orders"}]}`})
	for _, c := range []struct {
		object string
		ok     bool
	}{
		{"order-api（及下游 mysql-orders）", true},
		{"order-api (and mysql-orders downstream)", true},
		{"mysql-orders（上游 order-api）", false},
	} {
		err := check(agent.DefaultLanguage, args(map[string]any{"candidate": "C1", "object": c.object, "refutation": "查过调用链，没有推翻"}), steps)
		if (err == nil) != c.ok {
			t.Errorf("%s: %v", c.object, err)
		}
	}
}

// An English report has to be written in English; a mostly Chinese body is sent back. Other
// languages are not checked.
func TestCheckBodyLanguage(t *testing.T) {
	chinese := args(map[string]any{
		"root_cause": "api 内存耗尽，进程被系统杀掉",
		"evidence":   []map[string]string{{"ref": "E1", "finding": "内存使用率持续升高"}, {"ref": "E1", "finding": "持续十分钟没有回落"}},
	})
	english := args(map[string]any{
		"root_cause": "api ran out of memory (OOMKilled)",
		"evidence":   []map[string]string{{"ref": "E1", "finding": "CPU at 98%"}, {"ref": "E1", "finding": "for 10 minutes"}},
		"actions":    []map[string]string{{"kind": "approval", "title": "Restart api", "command": "kubectl rollout restart"}},
	})
	if err := check("en", chinese, runSteps); err == nil || !strings.Contains(err.Error(), "正文要用英文写") || !strings.Contains(err.Error(), "root_cause") {
		t.Fatalf("Chinese body in an English report: %v", err)
	}
	if err := check("en", english, runSteps); err != nil {
		t.Fatalf("English body: %v", err)
	}
	for _, body := range []json.RawMessage{chinese, english} {
		if err := check("zh-TW", body, runSteps); err != nil {
			t.Fatalf("zh-TW is not checked: %v", err)
		}
	}
}

func TestCheckRootCauseNeedsEvidenceBeyondKnowledge(t *testing.T) {
	steps := []agent.Step{
		{ID: 1, Kind: agent.StepTool, Name: "read_knowledge", Status: agent.StepOK, Ref: "E1"},
		{ID: 2, Kind: agent.StepTool, Name: "query_promql", Status: agent.StepOK, Ref: "E2"},
		{ID: 3, Kind: agent.StepTool, Name: "search_knowledge", Status: agent.StepOK, Ref: "E3"},
	}
	want := "根因的依据不能只有知识库内容：知识库只是参考，请至少引用一条本次的指标、日志、调用链等工具结果，或把 conclusion 设为 inconclusive"
	for _, ref := range []string{"E1", "E3"} {
		raw := args(map[string]any{"evidence": evidence(1, ref, "文档中的步骤，仅供参考")})
		if err := check(agent.DefaultLanguage, raw, steps); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("knowledge ref %s: %v", ref, err)
		}
	}
	raw := args(map[string]any{"evidence": []map[string]string{
		{"ref": "E1", "finding": "文档中的步骤，仅供参考"},
		{"ref": "E2", "finding": "本次 CPU 98%"},
	}})
	if err := check(agent.DefaultLanguage, raw, steps); err != nil {
		t.Fatalf("telemetry and knowledge: %v", err)
	}
	if err := check(agent.DefaultLanguage, args(map[string]any{"conclusion": "inconclusive", "evidence": evidence(1, "E1", "文档中的步骤，仅供参考")}), steps); err != nil {
		t.Fatalf("inconclusive: %v", err)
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
	if err := check(agent.DefaultLanguage, raw, steps); err != nil {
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
	if err := check(agent.DefaultLanguage, raw, steps); err == nil || !strings.Contains(err.Error(), "根因的依据不能只有知识库内容") {
		t.Fatalf("knowledge page: %v", err)
	}
	raw = args(map[string]any{"evidence": []map[string]string{
		{"ref": "E5", "finding": "文档的建议，仅供参考"},
		{"ref": "E1", "finding": "本次 CPU 98%"},
	}})
	if err := check(agent.DefaultLanguage, raw, steps); err != nil {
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
		if got := origin(first, byRef); got.ID != first.ID {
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
	if err := check(agent.DefaultLanguage, args(over), steps); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("candidates alone: %v", err)
	}
	over["evidence"] = []map[string]string{{"ref": "E2", "finding": "候选续页"}, {"ref": "E3", "finding": "文档建议，仅供参考"}}
	if err := check(agent.DefaultLanguage, args(over), steps); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("candidates page and knowledge: %v", err)
	}
	steps = append(steps,
		agent.Step{ID: 4, Kind: agent.StepTool, Name: "query_logql", Status: agent.StepOK, Ref: "E4", Result: "OOMKilled"},
		agent.Step{ID: 5, Kind: agent.StepTool, Name: "read_result", Status: agent.StepOK, Ref: "E5", Arguments: json.RawMessage(`{"ref":"E4"}`)},
	)
	for _, ref := range []string{"E4", "E5"} {
		over["evidence"] = []map[string]string{{"ref": "E2", "finding": "候选线索"}, {"ref": ref, "finding": "本次日志确认 OOMKilled"}}
		if err := check(agent.DefaultLanguage, args(over), steps); err != nil {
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
		gap       string
	}{
		{"root cause", agent.Result{Status: agent.StatusCompleted, Final: args(nil)}, StatusPending, "内存耗尽", []string{"E1", "E1"}, "", ""},
		{"root cause in the wrap-up turn", agent.Result{Status: agent.StatusLimit, StopReason: agent.StopMaxSteps, Final: args(nil)},
			StatusPending, "内存耗尽", []string{"E1", "E1"}, "", gapAfterLimit},
		{"inconclusive drops its root cause", agent.Result{Status: agent.StatusCompleted, Final: args(map[string]any{"conclusion": "inconclusive"})},
			StatusInconclusive, "", []string{"E1", "E1"}, "证据不足", ""},
		{"no submission", agent.Result{Status: agent.StatusLimit, StopReason: agent.StopNoFinalAnswer, Text: "根因是内存"},
			StatusInconclusive, "", collectedRefs, "没有按要求提交", ""},
		{"tool call limit", agent.Result{Status: agent.StatusLimit, StopReason: agent.StopMaxToolCalls}, StatusInconclusive, "", collectedRefs, "工具调用次数上限", ""},
		{"time limit", agent.Result{Status: agent.StatusLimit, StopReason: agent.StopMaxDuration}, StatusInconclusive, "", collectedRefs, "总时长上限", ""},
		{"cut off", agent.Result{Status: agent.StatusLimit, StopReason: agent.StopMaxTokens}, StatusInconclusive, "", collectedRefs, "截断", ""},
		{"model failed", agent.Result{Status: agent.StatusFailed, StopReason: agent.StopModelError, Error: "连不上模型服务"}, StatusFailed, "", collectedRefs, "连不上模型服务", ""},
		{"server stopped", agent.Result{Status: agent.StatusCancelled}, StatusFailed, "", collectedRefs, "服务停止", ""},
	}
	for _, c := range cases {
		out := settle(c.res, runSteps)
		var got []string
		for _, e := range out.evidence {
			got = append(got, e.Ref)
		}
		if out.status != c.status || out.rootCause != c.rootCause || strings.Join(got, ",") != strings.Join(c.evidence, ",") || !strings.Contains(out.reason, c.reason) {
			t.Errorf("%s: %+v", c.name, out)
		}
		if c.gap != "" && (len(out.gaps) == 0 || out.gaps[len(out.gaps)-1] != c.gap) {
			t.Errorf("%s: gaps %v", c.name, out.gaps)
		}
	}

	// Evidence collected by the system points at the real steps and never leaves a finding empty.
	out := settle(agent.Result{Status: agent.StatusLimit, StopReason: agent.StopMaxSteps}, runSteps)
	if e := out.evidence; e[0] != (Evidence{Ref: "E1", StepID: 11, Tool: "query_promql", Finding: "CPU 98%"}) ||
		e[1] != (Evidence{Ref: "E2", StepID: 13, Tool: "query_logql", Finding: noSummary}) {
		t.Fatalf("collected = %+v", e)
	}
	// Submitted evidence gets the step and tool of the call it cites; the window is parsed.
	out = settle(agent.Result{Status: agent.StatusCompleted, Final: args(nil)}, runSteps)
	if out.evidence[0].StepID != 11 || out.evidence[0].Tool != "query_promql" || out.windowStart == nil ||
		!out.windowStart.Equal(time.Date(2026, 11, 13, 2, 0, 0, 0, time.UTC)) || len(out.actions) != 1 {
		t.Fatalf("submitted = %+v", out)
	}
}
