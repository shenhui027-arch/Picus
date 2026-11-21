package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"picus/internal/auth"
	"picus/internal/llm"
)

func TestSpecialistCutByClosingHandsBackItsFindings(t *testing.T) {
	e := newEngine(t)
	tools := fourTools(map[string]*counter{})
	tools[0].Run = func(context.Context, auth.User, json.RawMessage) (ToolResult, error) {
		return ToolResult{Content: "innodb_row_lock_current_waits 2", Summary: "1 条序列"}, nil
	}
	tools[1].Run = func(_ context.Context, _ auth.User, args json.RawMessage) (ToolResult, error) {
		if strings.Contains(string(args), `"fail"`) {
			return ToolResult{}, &UserError{Message: "日志不可用"}
		}
		return ToolResult{Content: "detail", Conclusion: "过去一小时 mysql_up 无异常\n第二行说明", Summary: "正常"}, nil
	}

	var checked [][]Step
	model := script(
		use("", call(delegateToolName, `{"specialist":"database","task":"查过去一小时的数据库行锁等待"}`)),
		func(req llm.Request) (llm.Response, error) {
			resp, err := use("", call("query_promql", `{}`), call("query_logql", `{}`), call("query_logql", `{"fail":true}`))(req)
			resp.Usage.InputTokens = 900
			return resp, err
		},
		use("", call(readResultToolName, `{"ref":"E1"}`)),
		use("", call("submit_report", `{"root_cause":"行锁等待","evidence":["E1","E2"]}`)),
	)
	res := mustRun(t, e, context.Background(), Request{Model: model, Tools: tools, Limits: Limits{MaxInputTokens: 1000}, Final: reportTool(&checked)})
	if model.calls() != 4 || res.Status != StatusCompleted || res.Final == nil || len(checked) != 1 {
		t.Fatalf("result %+v, model calls %d, report checks %d", res, model.calls(), len(checked))
	}
	back := toolMessages(model.request(t, 2))
	if len(back) != 1 || back[0].IsError || !strings.HasPrefix(back[0].Text, "数据库专家 的子任务在结案轮被预算截断") {
		t.Fatalf("delegate result %+v", back)
	}
	for _, want := range []string{"- [E1] query_promql（1 条序列）：innodb_row_lock_current_waits 2", "- [E2] query_logql：过去一小时 mysql_up 无异常", "另有 1 次调用失败，没有结果。"} {
		if !strings.Contains(back[0].Text, want) {
			t.Errorf("delegate result missing %q: %s", want, back[0].Text)
		}
	}
	for _, unwanted := range []string{"detail", "第二行说明", "以上是已查到的内容", "[E3]"} {
		if strings.Contains(back[0].Text, unwanted) {
			t.Errorf("delegate result contains %q: %s", unwanted, back[0].Text)
		}
	}
	read := toolMessages(model.request(t, 3))
	if len(read) != 2 || read[1].IsError || !strings.Contains(read[1].Text, "innodb_row_lock_current_waits 2") {
		t.Fatalf("read_result reply %+v", read)
	}
	for _, step := range steps(t, e, res.RunID) {
		if step.Kind == StepDelegate {
			if step.Status != StepOK || step.Result != back[0].Text || step.Summary != firstLine(back[0].Text) {
				t.Errorf("delegate step %+v", step)
			}
			return
		}
	}
	t.Fatal("no delegate step was recorded")
}

func TestPartialFindingsKeepWithinTheTokenCap(t *testing.T) {
	parent := int64(1)
	var r run
	body := "x  2\n" + strings.Repeat("锁", partialExcerptBytes)
	for i := 1; i <= 40; i++ {
		ref := fmt.Sprintf("E%d", i)
		r.steps = append(r.steps, Step{ParentStepID: &parent, Kind: StepTool, Name: "query_promql", Ref: ref,
			Status: StepOK, Summary: "1 条时间序列", Result: fmt.Sprintf(msgToolResult, ref, "query_promql", ref, body)})
	}
	const healthy = "E41"
	r.steps = append(r.steps, Step{ParentStepID: &parent, Kind: StepTool, Name: "query_promql", Ref: healthy,
		Status: StepOK, Concluded: true, Result: fmt.Sprintf(msgToolConclusion, healthy, "query_promql", healthy, strings.Repeat("正常", 100))})

	back := r.partialFindings(parent, "")
	_, list, ok := strings.Cut(back, "已取得的依据：\n")
	if !ok {
		t.Fatalf("no evidence list: %s", back)
	}
	list, omitted, ok := strings.Cut(list, "\n另有 ")
	if !ok || !strings.Contains(omitted, "次调用未展开：E1、E2、E3") || !strings.Contains(omitted, "、E41（需要时用 read_result") {
		t.Fatalf("omitted refs out of order or missing: %s", omitted)
	}
	// Include one line break per line, including the break between the heading and the first line.
	if bytes := len(list) + 1; bytes > partialFindingsTokens*BytesPerToken {
		t.Errorf("evidence list is %d bytes", bytes)
	}
	lines := strings.Split(list, "\n")
	if last := lines[len(lines)-1]; !strings.HasPrefix(last, "- [E40] query_promql（1 条时间序列）：x 2 锁") || !strings.HasSuffix(last, "…") || !utf8.ValidString(last) {
		t.Errorf("newest finding was not expanded with a valid excerpt: %q", last)
	}
	if !strings.HasSuffix(lines[0], "query_promql（1 条时间序列）") {
		t.Errorf("older finding did not fall back to a short line: %q", lines[0])
	}
	for _, ref := range []string{"E1", "E40"} {
		if r.full[ref] != body {
			t.Errorf("%s did not keep its original body for read_result", ref)
		}
	}
}

func TestSpecialistCutByClosingKeepsTextWithoutRepeatingCitations(t *testing.T) {
	e := newEngine(t)
	const text = "行锁等待升高 [E1]，复查见 E2。后续需对照 E30。"
	tools := fourTools(map[string]*counter{})
	tools[1].Run = func(context.Context, auth.User, json.RawMessage) (ToolResult, error) {
		return ToolResult{Content: "empty detail", Observation: ObservationNoData}, nil
	}
	model := script(
		use("", call(delegateToolName, `{"specialist":"database","task":"核对行锁等待"}`)),
		func(req llm.Request) (llm.Response, error) {
			resp, err := use(text, call("query_promql", `{"n":1}`), call("query_promql", `{"n":2}`), call("query_logql", `{}`))(req)
			resp.Usage.InputTokens = 900
			return resp, err
		},
		say("行锁等待升高。"),
	)
	res := mustRun(t, e, context.Background(), Request{Model: model, Tools: tools, Limits: Limits{MaxInputTokens: 1000}})
	if model.calls() != 3 || res.Status != StatusCompleted {
		t.Fatalf("result %+v after %d model calls", res, model.calls())
	}
	back := toolMessages(model.request(t, 2))
	if len(back) != 1 || back[0].IsError {
		t.Fatalf("delegate result %+v", back)
	}
	if got := back[0].Text; !strings.Contains(got, "\n"+text+"\n已取得的依据：\n- [E3] query_logql：无数据") ||
		strings.Contains(got, "- [E1]") || strings.Contains(got, "- [E2]") || strings.Contains(got, "empty detail") {
		t.Fatalf("delegate result: %s", got)
	}
}
