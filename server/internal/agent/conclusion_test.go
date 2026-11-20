package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"picus/internal/auth"
)

// concluding is a tool that sums its result up in a conclusion, keeping the detail as its content.
func concluding(name, conclusion, detail string) Tool {
	return Tool{
		Name: name, Description: "test tool " + name, Schema: json.RawMessage(`{"type":"object"}`), MinRole: "viewer", Source: "builtin",
		Run: func(context.Context, auth.User, json.RawMessage) (ToolResult, error) {
			return ToolResult{Content: detail, Summary: name + " 正常", Conclusion: conclusion}, nil
		},
	}
}

// A tool that judged its result gives the model the sentence only: the detail stays with the step,
// readable with read_result, and the call is a successful one the final tool can cite.
func TestConclusionGoesToModelDetailStaysWithStep(t *testing.T) {
	e := newEngine(t)
	detail := `{"series":[` + strings.Repeat(`{"labels":{"instance":"a"},"points":[1,1,1]},`, 40) + `{"x":1}]}`
	const conclusion = "query_promql：`up` 在 2026-11-13 09:00:00–10:00:00 +08:00（Prometheus）无异常：41 条序列均平稳。"
	var checked []Step
	final := &FinalTool{Name: "submit_report", Description: "submit", Schema: json.RawMessage(`{"type":"object","properties":{"evidence":{"type":"string"}},"required":["evidence"]}`),
		Check: func(args json.RawMessage, steps []Step) error {
			checked = steps
			var in struct{ Evidence string }
			_ = json.Unmarshal(args, &in)
			for _, s := range steps {
				if s.Ref == in.Evidence && s.Status == StepOK {
					return nil
				}
			}
			return errors.New("evidence is not a successful call")
		}}
	model := script(
		use("", call("query_promql", `{"query":"up"}`)),
		use("", call(readResultToolName, `{"ref":"E1","contains":"\"x\""}`)),
		use("", call("submit_report", `{"evidence":"E1"}`)),
	)
	res := mustRun(t, e, context.Background(), Request{Kind: KindInvestigation, Model: model, Final: final,
		Tools: []Tool{concluding("query_promql", conclusion, detail)}})
	if res.Status != StatusCompleted || res.Final == nil {
		t.Fatalf("status %s/%s, final %s", res.Status, res.StopReason, res.Final)
	}

	reply := toolMessages(model.request(t, 1))[0]
	if !strings.Contains(reply.Text, conclusion) || strings.Contains(reply.Text, `"labels"`) || reply.IsError {
		t.Fatalf("the model was not given the conclusion alone: %q", reply.Text)
	}
	if !strings.Contains(reply.Text, "[E1]") || !strings.Contains(reply.Text, "结论") || !strings.Contains(reply.Text, `read_result（ref="E1"）`) {
		t.Fatalf("the conclusion does not say what it is and how to get the detail: %q", reply.Text)
	}
	if len(reply.Text) > 600 {
		t.Fatalf("a conclusion of %d bytes", len(reply.Text))
	}

	page := toolMessages(model.request(t, 2))[1]
	if page.IsError || !strings.Contains(page.Text, `{"x":1}`) {
		t.Fatalf("read_result did not give back the detail: %q", page.Text)
	}

	got := steps(t, e, res.RunID)
	var step Step
	for _, s := range got {
		if s.Ref == "E1" {
			step = s
		}
	}
	// A list of the run's steps leaves the detail out; the step read on its own, or by ID, has it.
	if !step.Concluded || step.Status != StepOK || step.Result != reply.Text || step.FullResult != "" || step.Truncated {
		t.Fatalf("stored step %+v", step)
	}
	if page, err := e.FindSteps(context.Background(), res.RunID, StepQuery{IDs: []int64{step.ID}}); err != nil || len(page.Items) != 1 || page.Items[0].FullResult != detail {
		t.Fatalf("by id: %+v %v", page, err)
	}
	if one, err := e.Step(context.Background(), step.ID); err != nil || !one.Concluded || one.FullResult != detail {
		t.Fatalf("Step: %+v %v", one, err)
	}
	for _, s := range checked {
		if s.Ref == "E1" && (!s.Concluded || s.FullResult != detail) {
			t.Fatalf("the final check saw %+v", s)
		}
	}
}

// A tool that does not conclude is given in full, as before.
func TestNoConclusionGivesWholeResult(t *testing.T) {
	e := newEngine(t)
	model := script(use("", call("query_logql", `{}`)), say("好"))
	res := mustRun(t, e, context.Background(), Request{Model: model, Tools: []Tool{tool("query_logql", "viewer", nil, `{"lines":["timeout"]}`)}})
	reply := toolMessages(model.request(t, 1))[0]
	if !strings.Contains(reply.Text, `{"lines":["timeout"]}`) || strings.Contains(reply.Text, "结论") {
		t.Fatalf("reply %q", reply.Text)
	}
	if s := steps(t, e, res.RunID)[1]; s.Concluded || s.FullResult != "" {
		t.Fatalf("step %+v", s)
	}
}

// The prompt tells the model what a conclusion is and how to get its detail back.
func TestPromptExplainsConclusions(t *testing.T) {
	if !strings.Contains(promptRules, "结论") || !strings.Contains(promptRules, "read_result") || !strings.Contains(promptRules, "「无数据」不等于没有问题") {
		t.Fatal("the rules do not explain conclusions")
	}
	if !strings.Contains(readResultSpec().Description, "结论") {
		t.Fatal("read_result does not say it fetches the detail of a conclusion")
	}
}

// A tool that boils its result down (Tool.Digest) has the model read the digest, with the way to
// page the whole; read_result pages over the whole. A digest that is a conclusion counts as one.
func TestDigestGoesToModelWholePagesBack(t *testing.T) {
	e := newEngine(t)
	whole := `{"items":[` + strings.Repeat(`{"line":"重复的一行"},`, 50) + `{"line":"最后一行"}]}`
	digested := tool("query_logql", "viewer", nil, whole)
	digested.Digest = func(content string) (string, string, bool) { return `{"patterns":1}`, "", true }
	empty := tool("search_knowledge", "viewer", nil, `{"total":0}`)
	empty.Digest = func(string) (string, string, bool) { return "", "知识库里没有匹配的文档。", true }
	model := script(
		use("", call("query_logql", `{}`), call("search_knowledge", `{}`)),
		use("", call(readResultToolName, `{"ref":"E1","contains":"最后一行"}`)),
		say("好。"),
	)
	mustRun(t, e, context.Background(), Request{Model: model, Tools: []Tool{digested, empty}})
	replies := toolMessages(model.request(t, 1))
	if r := replies[0].Text; !strings.Contains(r, `{"patterns":1}`) || strings.Contains(r, "重复的一行") || !strings.Contains(r, `read_result（ref="E1"`) {
		t.Fatalf("digested reply %q", r)
	}
	if r := replies[1].Text; !strings.Contains(r, "知识库里没有匹配的文档。") || !strings.Contains(r, "的结论") {
		t.Fatalf("concluded reply %q", r)
	}
	if r := toolMessages(model.request(t, 2)); !strings.Contains(r[len(r)-1].Text, "最后一行") {
		t.Fatalf("read_result answered %q", r[len(r)-1].Text)
	}
}
