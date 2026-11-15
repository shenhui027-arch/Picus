package main

import (
	"fmt"
	"strings"
	"testing"
)

// gatherMessages is a conversation in which the model queried every service; left marks the
// services whose results the platform has since left out, with the read_result hint when hint.
func gatherMessages(left map[string]bool, hint bool, reminder string) []map[string]any {
	msgs := []map[string]any{{"role": "system", "content": "你是助手"}, {"role": "user", "content": "逐个服务查错误率，汇总成表"}}
	for i, svc := range gatherServices {
		id := fmt.Sprintf("c%d", i)
		ref := fmt.Sprintf("E%d", i+1)
		msgs = append(msgs, map[string]any{"role": "assistant", "content": "", "tool_calls": []map[string]any{{"id": id, "type": "function",
			"function": map[string]any{"name": toolPromQL, "arguments": fmt.Sprintf(`{"query":%q}`, errorRateQuery(svc))}}}})
		body := fmt.Sprintf("[%s] 工具 %s 的结果：\n0.1", ref, toolPromQL)
		if left[svc] {
			body = fmt.Sprintf("[%s] %s，摘要：无", ref, compressedMark)
			if hint {
				body += fmt.Sprintf("。需要原文时调用 read_result（ref=%q）分页取回，不要重新查询。", ref)
			}
		}
		if i == len(gatherServices)-1 {
			body += reminder
		}
		msgs = append(msgs, map[string]any{"role": "tool", "tool_call_id": id, "content": body})
	}
	return msgs
}

func TestGatherScenario(t *testing.T) {
	_, ts := testServer(t)
	tools := []string{toolPromQL, toolReadResult}
	first, second := gatherServices[0], gatherServices[1]

	// From scratch it queries the first service.
	r := ask(t, ts, modelGather, tools, gatherMessages(nil, false, "")[:2])
	if len(r.Calls) != 1 || r.Calls[0].Name != toolPromQL || !strings.Contains(r.Calls[0].Args, first) {
		t.Fatalf("first round %+v", r)
	}
	// A left-out result is read back when the line says how, and queried again when it does not.
	left := map[string]bool{first: true, second: true}
	if r := ask(t, ts, modelGather, tools, gatherMessages(left, true, "")); len(r.Calls) != 1 || r.Calls[0].Name != toolReadResult || r.Calls[0].Args != `{"ref":"E1"}` {
		t.Fatalf("with the hint %+v", r)
	}
	if r := ask(t, ts, modelGather, tools, gatherMessages(left, false, "")); len(r.Calls) != 1 || r.Calls[0].Name != toolPromQL || !strings.Contains(r.Calls[0].Args, first) {
		t.Fatalf("without the hint %+v", r)
	}
	// Told it is repeating itself, it answers with what is in front of it.
	r = ask(t, ts, modelGather, tools, gatherMessages(left, false, "\n\n（提醒：这次运行里你已经第 3 次用相同的参数调用这个工具。）"))
	if len(r.Calls) != 0 || !strings.Contains(r.Text, "| "+first+" | 结果已不在眼前") || !strings.Contains(r.Text, "| "+gatherServices[2]+" | 已取得 [E3] |") {
		t.Fatalf("after a reminder %+v", r)
	}
	// With every result in front of it, the table.
	r = ask(t, ts, modelGather, tools, gatherMessages(nil, false, ""))
	if len(r.Calls) != 0 || strings.Count(r.Text, "已取得") != len(gatherServices) {
		t.Fatalf("all in front %+v", r)
	}
}
