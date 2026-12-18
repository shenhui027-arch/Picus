package investigate

import (
	"encoding/json"
	"reflect"
	"testing"

	"picus/internal/agent"
)

func TestDraftProblemsKeepModelWording(t *testing.T) {
	tool := func(name, ref, result string) agent.Step {
		return agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: name, Ref: ref, Result: result}
	}
	ranked := tool("get_rca_candidates", "E1", `{"verdict":"candidates","candidates":[{"id":"C1","object":"service"},{"id":"C2","object":"dependency"}]}`)
	rankedWithoutObject := tool("get_rca_candidates", "E1", `{"verdict":"candidates","candidates":[{"id":"C1"}]}`)
	empty := tool("get_rca_candidates", "E2", `{"verdict":"no_candidates"}`)
	shortBaseline := tool("get_rca_candidates", "E1", `{"verdict":"insufficient_baseline"}`)
	ambiguous := tool("get_rca_candidates", "E1", `{"verdict":"ambiguous_scope","candidates":[]}`)
	elevated := tool("get_rca_candidates", "E1", `{"elevated":[{"object":"service"}]}`)
	metrics := tool("query_prometheus", "E3", "value 1")
	knowledge := tool("read_knowledge", "E4", "guide")

	for _, tc := range []struct {
		code   string
		args   string
		steps  []agent.Step
		params map[string]any
		want   string
	}{
		{
			code: "args_not_object",
			args: `{`,
			want: "参数不是合法的 JSON 对象",
		},
		{
			code: "root_cause_empty",
			args: `{"conclusion":"root_cause"}`,
			want: "conclusion 为 root_cause 时 root_cause 不能为空。请仅补交 root_cause 字段，用证据说明故障机制和影响，不能只写标题或候选编号。证据不足时改为 inconclusive 并说明缺口",
		},
		{
			code: "root_cause_no_evidence",
			args: `{"conclusion":"root_cause","root_cause":"cause"}`,
			want: "conclusion 为 root_cause 时至少要有一条依据",
		},
		{
			code:   "object_unseen",
			args:   `{"conclusion":"root_cause","candidate":"C1","object":"service@unknown-host"}`,
			steps:  []agent.Step{ranked},
			params: map[string]any{"object": "service@unknown-host"},
			want:   "object 写的实例 service@unknown-host 没有出现在本次的工具结果里；写本次查到的实例，或只写候选对象",
		},
		{
			code: "no_fault_empty",
			args: `{"conclusion":"no_fault"}`,
			want: "conclusion 为 no_fault 时 no_fault 不能为空，请用一句话说明为什么不是故障",
		},
		{
			code:  "no_fault_with_candidate",
			args:  `{"conclusion":"no_fault","candidate":"C1"}`,
			steps: []agent.Step{ranked},
			want:  "conclusion 为 no_fault 时不选候选，candidate 留空串；如果某个候选就是原因，请把 conclusion 改为 root_cause",
		},
		{
			code: "no_fault_no_evidence",
			args: `{"conclusion":"no_fault","no_fault":"normal"}`,
			want: "conclusion 为 no_fault 时至少要有一条依据，写出本次工具结果里表明没有故障的事实",
		},
		{
			code:  "no_fault_elevated",
			args:  `{"conclusion":"no_fault","no_fault":"normal"}`,
			steps: []agent.Step{elevated},
			want:  "根因候选带 elevated：有对象的错误率长期偏高，故障可能已经持续占据了基线，不能判为没有故障，请把 conclusion 设为 inconclusive 并在 gaps 里写明",
		},
		{
			code: "conclusion_invalid",
			args: `{}`,
			want: "conclusion 只能是 root_cause、no_fault 或 inconclusive",
		},
		{
			code:   "candidate_unknown",
			args:   `{"conclusion":"inconclusive","candidate":"C9\""}`,
			steps:  []agent.Step{ranked},
			params: map[string]any{"candidate": "C9\"", "available": []string{"C1", "C2"}},
			want:   "candidate \"C9\\\"\" 不是本次运行里最后一次成功的 get_rca_candidates 返回的候选编号，可用的编号：C1、C2",
		},
		{
			code:   "candidate_unknown",
			args:   `{"conclusion":"inconclusive","candidate":"C9"}`,
			params: map[string]any{"candidate": "C9", "available": []string{}},
			want:   "candidate \"C9\" 不是本次运行里最后一次成功的 get_rca_candidates 返回的候选编号，可用的编号：无",
		},
		{
			code:  "refutation_required",
			args:  `{"conclusion":"root_cause"}`,
			steps: []agent.Step{ranked},
			want:  "本次运行已有候选，conclusion 为 root_cause 时 refutation 不能为空，请说明为推翻排第一的候选查了什么、有没有推翻",
		},
		{
			code:  "baseline_needs_evidence",
			args:  `{"conclusion":"root_cause"}`,
			steps: []agent.Step{shortBaseline},
			want:  "基线历史不足，候选只是线索；要认定根因，必须写明本次其它工具结果里的独立证据",
		},
		{
			code:   "ruled_out_unknown",
			args:   `{"conclusion":"inconclusive","ruled_out":[{"candidate":"C1"},{"candidate":"C9"}]}`,
			steps:  []agent.Step{ranked},
			params: map[string]any{"index": 2, "candidate": "C9", "available": []string{"C1", "C2"}},
			want:   "第 2 条 ruled_out 的 candidate \"C9\" 不是本次运行里最后一次成功的 get_rca_candidates 返回的候选编号，可用的编号：C1、C2",
		},
		{
			code:   "evidence_id_unseen",
			args:   `{"conclusion":"inconclusive","evidence":[{"ref":"E3","finding":"value"},{"ref":"E3","finding":"C8"}]}`,
			steps:  []agent.Step{metrics},
			params: map[string]any{"index": 2, "id": "C8", "ref": "E3"},
			want:   "第 2 条依据的编号 C8 没有出现在引用 E3 的结果里",
		},
		{
			code:  "no_fault_unobserved",
			args:  `{"conclusion":"no_fault","evidence":[{"ref":"E4","finding":"guide"}]}`,
			steps: []agent.Step{knowledge},
			want:  "判为没有故障要有本次指标、日志、调用链等工具实际取到数据的结果作依据；知识库、历史案例、根因候选、代码、审批状态、同期告警、没有读全的日志概览、作用域有歧义的结果和没有数据的查询都不算。没查到问题不等于没有故障，证据不足请把 conclusion 设为 inconclusive",
		},
		{
			code:  "root_cause_references_only",
			args:  `{"conclusion":"root_cause","evidence":[{"ref":"E4","finding":"guide"}]}`,
			steps: []agent.Step{knowledge},
			want:  "根因的依据不能只有知识库或代码，请至少引用一条本次的指标、日志、调用链等工具结果，或把 conclusion 设为 inconclusive",
		},
		{
			code:  "baseline_unobserved",
			args:  `{"conclusion":"root_cause","refutation":"checked"}`,
			steps: []agent.Step{shortBaseline},
			want:  "基线历史不足时，根因必须有候选结果之外的依据：请引用本次其它工具（指标、日志、调用链等）实际观测到目标状态的结果，或把 conclusion 设为 inconclusive",
		},
		{
			code:  "scope_unobserved",
			args:  `{"conclusion":"root_cause","root_cause":"服务故障","evidence":[{"ref":"E1","finding":"候选结果未给出根因"}]}`,
			steps: []agent.Step{ambiguous},
			want:  "同名服务落在多个作用域，作用域有歧义的结果只说明覆盖受限，不能作为根因的依据：请按目标作用域补查（例如给 query_promql 带上命名空间或环境标签）并引用取到数据的结果，或把 conclusion 设为 inconclusive",
		},
		{
			code: "no_tool_calls",
			args: `{"conclusion":"root_cause","evidence":[{"ref":"E9","finding":"value"}]}`,
			want: "还没有任何成功的工具调用，不能提交根因，请先取证或把 conclusion 设为 inconclusive",
		},
		{
			code:   "evidence_ref_unknown",
			args:   `{"conclusion":"inconclusive","evidence":[{"ref":"E8","finding":"value"},{"ref":"E9\"","finding":"value"}]}`,
			steps:  []agent.Step{metrics, knowledge},
			params: map[string]any{"refs": []string{"E8", "E9\""}, "available": []string{"E3", "E4"}},
			want:   "依据引用的 \"E8\"、\"E9\\\"\" 不是本次运行里成功工具调用的引用号，可用的引用号：E3、E4",
		},
		{
			code:   "action_request_unknown",
			args:   `{"conclusion":"inconclusive","actions":[{"kind":"readonly","title":"read"},{"kind":"approval","title":"act","request_id":42}]}`,
			params: map[string]any{"index": 2, "request_id": int64(42)},
			want:   "第 2 条建议操作的 request_id 42 不是本次运行里 propose_action 成功返回的审批单号；没有提交就不要填",
		},
		{
			code:   "earlier_top_no_fault",
			args:   `{"conclusion":"no_fault"}`,
			steps:  []agent.Step{ranked, empty},
			params: map[string]any{"top_object": "service"},
			want:   "最后一次 get_rca_candidates 没有给出候选，但本次运行更早的一次给出了，排第一的是 service：判为没有故障，请在 refutation 里说明为什么它不是故障，并带上支撑理由的成功调用的引用号，如 [E3]；这次调用要查的是该对象、时间窗与故障窗重叠、并实际取到了数据；也可引用按名称查该对象、结果为平台里查不到的调用，或该对象带 recurring 且 onset.end 早于故障窗起点的候选结果。复发依据须来自给出第一候选的调用，或告警服务、告警时刻和故障窗都相同的候选调用（候选编号只认最后一次结果，这时 candidate 和 ruled_out 不用写）",
		},
		{
			code:   "earlier_top_root_cause",
			args:   `{"conclusion":"root_cause"}`,
			steps:  []agent.Step{ranked, empty},
			params: map[string]any{"top_object": "service"},
			want:   "最后一次 get_rca_candidates 没有给出候选，但本次运行更早的一次给出了，排第一的是 service：如果根因不是它，请在 refutation 里说明为什么排除，并带上支撑理由的成功调用的引用号，如 [E3]；这次调用要查的是该对象、时间窗与故障窗重叠、并实际取到了数据；也可引用按名称查该对象、结果为平台里查不到的调用，或该对象带 recurring 且 onset.end 早于故障窗起点的候选结果。复发依据须来自给出第一候选的调用，或告警服务、告警时刻和故障窗都相同的候选调用；如果根因就是它，把 object 填成 service（候选编号只认最后一次结果，这时 candidate 和 ruled_out 不用写）",
		},
		{
			code:   "earlier_top_root_cause",
			args:   `{"conclusion":"root_cause"}`,
			steps:  []agent.Step{rankedWithoutObject, empty},
			params: map[string]any{"top_object": ""},
			want:   "最后一次 get_rca_candidates 没有给出候选，但本次运行更早的一次给出了，排第一的候选：如果根因不是它，请在 refutation 里说明为什么排除，并带上支撑理由的成功调用的引用号，如 [E3]；这次调用要查的是该对象、时间窗与故障窗重叠、并实际取到了数据；也可引用按名称查该对象、结果为平台里查不到的调用，或该对象带 recurring 且 onset.end 早于故障窗起点的候选结果。复发依据须来自给出第一候选的调用，或告警服务、告警时刻和故障窗都相同的候选调用（候选编号只认最后一次结果，这时 candidate 和 ruled_out 不用写）",
		},
		{
			code:   "top_not_ruled_out_no_fault",
			args:   `{"conclusion":"no_fault"}`,
			steps:  []agent.Step{ranked},
			params: map[string]any{"top": "C1"},
			want:   "判为没有故障，但算法排第一的候选是 C1：请在 ruled_out 里写一条 {\"candidate\":\"C1\",\"reason\":\"…\"}，说明为什么它不是故障；如果它就是原因，请把 conclusion 改为 root_cause 并把 candidate 填成 C1",
		},
		{
			code:   "top_not_ruled_out",
			args:   `{"conclusion":"root_cause","candidate":"C2"}`,
			steps:  []agent.Step{ranked},
			params: map[string]any{"top": "C1"},
			want:   "根因不是算法排第一的候选 C1：请在 ruled_out 里写一条 {\"candidate\":\"C1\",\"reason\":\"…\"}，说明为什么排除它；如果根因就是 C1，把 candidate 填成 C1",
		},
		{
			code:   "ruled_out_uncited",
			args:   `{"conclusion":"root_cause","ruled_out":[{"candidate":"C1","reason":"not the cause"}]}`,
			steps:  []agent.Step{ranked},
			params: map[string]any{"top": "C1", "top_object": "service"},
			want:   "排除第一候选 C1 的理由要带证据：在它的 ruled_out reason 或 refutation 里写出支撑理由的成功调用的引用号，如 [E3]；这次调用要查的是 service、时间窗与故障窗重叠、并实际取到了数据，普通候选列表、没有数据、作用域有歧义、没有读全的日志概览和查别的对象的结果都不算；也可引用按名称查该对象、结果为平台里查不到的调用，或该对象带 recurring 且 onset.end 早于故障窗起点的候选结果。复发依据须来自给出第一候选的调用，或告警服务、告警时刻和故障窗都相同的候选调用",
		},
		{
			code:   "ruled_out_uncited",
			args:   `{"conclusion":"root_cause","ruled_out":[{"candidate":"C1","reason":"not the cause"}]}`,
			steps:  []agent.Step{rankedWithoutObject},
			params: map[string]any{"top": "C1", "top_object": ""},
			want:   "排除第一候选 C1 的理由要带证据：在它的 ruled_out reason 或 refutation 里写出支撑理由的成功调用的引用号，如 [E3]；这次调用要查的是 该候选的对象、时间窗与故障窗重叠、并实际取到了数据，普通候选列表、没有数据、作用域有歧义、没有读全的日志概览和查别的对象的结果都不算；也可引用按名称查该对象、结果为平台里查不到的调用，或该对象带 recurring 且 onset.end 早于故障窗起点的候选结果。复发依据须来自给出第一候选的调用，或告警服务、告警时刻和故障窗都相同的候选调用",
		},
	} {
		t.Run(tc.code, func(t *testing.T) {
			problems := draftProblems(json.RawMessage(tc.args), tc.steps)
			for _, p := range problems {
				if p.Code != tc.code {
					continue
				}
				if !reflect.DeepEqual(p.Params, tc.params) {
					t.Errorf("params = %#v, want %#v", p.Params, tc.params)
				}
				if got := p.text(); got != tc.want {
					t.Errorf("text = %q, want %q", got, tc.want)
				}
				return
			}
			t.Fatalf("draftProblems() = %+v, missing %q", problems, tc.code)
		})
	}
}

func TestDraftProblemCodesAreUniqueAndWorded(t *testing.T) {
	seen := map[string]bool{}
	for _, code := range DraftProblemCodes() {
		if seen[code] {
			t.Errorf("draft problem code %q is repeated", code)
		}
		seen[code] = true
		if (draftProblem{Code: code}).text() == "" {
			t.Errorf("draft problem code %q has no Chinese text", code)
		}
	}
}

func TestFromDraftRejectionProblems(t *testing.T) {
	args := json.RawMessage(`{"conclusion":"inconclusive","evidence":[{"ref":"E2","finding":"value"}]}`)
	steps := []agent.Step{
		{Kind: agent.StepTool, Status: agent.StepOK, Name: "query_prometheus", Ref: "E1"},
		{Kind: agent.StepTool, Status: agent.StepError, Name: submitName, Arguments: args},
		{Kind: agent.StepTool, Status: agent.StepOK, Name: "query_prometheus", Ref: "E2"},
	}
	err := check(args, steps[:1])
	if err == nil {
		t.Fatal("check accepted a citation to a later tool call")
	}
	for _, tc := range []struct {
		name   string
		args   json.RawMessage
		detail string
		match  bool
	}{
		{name: "matching check error", args: args, detail: err.Error(), match: true},
		{name: "different error", args: args, detail: "different error"},
		{name: "schema rejection", args: json.RawMessage(`{"conclusion":"inconclusive","object":{},"evidence":[{"ref":"E2","finding":"value"}]}`), detail: err.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps[1].Arguments, steps[1].Error = tc.args, tc.detail
			var out outcome
			fromDraft(&out, steps)
			if len(out.systemGaps) != 1 || out.systemGaps[0].Code != "draft_rejected" {
				t.Fatalf("system gaps = %+v, want one draft_rejected gap", out.systemGaps)
			}
			want := map[string]any{"detail": tc.detail}
			if tc.match {
				want["problems"] = []draftProblem{{
					Code:   "evidence_ref_unknown",
					Params: map[string]any{"refs": []string{"E2"}, "available": []string{"E1"}},
				}}
			}
			if got := out.systemGaps[0].Params; !reflect.DeepEqual(got, want) {
				t.Errorf("gap params = %#v, want %#v", got, want)
			}
		})
	}
}
