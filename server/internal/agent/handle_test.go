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

// logResult is a query_logql-shaped answer: a big array in the middle and fields after it, which
// a byte cut used to lose.
func logResult(lines int) string {
	var b strings.Builder
	b.WriteString(`{"query":"{service_name=\"order-api\"}","returned":` + fmt.Sprint(lines) + `,"lines":[`)
	for i := 0; i < lines; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		kind := "连接池已满"
		if i%10 == 7 {
			kind = "支付网关超时"
		}
		fmt.Fprintf(&b, `{"time":"2026-11-13T10:%02d:%02d+08:00","line":"%s，第 %d 行"}`, i/60, i%60, kind, i)
	}
	b.WriteString(`],"lines_clipped":3,"note":"尾部的字段"}`)
	return b.String()
}

// resultBody is the JSON of a tool reply as the model reads it: between the header line and the note.
func resultBody(t *testing.T, reply string) map[string]any {
	t.Helper()
	_, body, _ := strings.Cut(reply, "\n")
	body, _, _ = strings.Cut(body, "\n\n[结果未给全]")
	var out map[string]any
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("the result given to the model is not well-formed JSON: %v\n%s", err, body)
	}
	return out
}

func TestOversizedJSONResultGivesAHeadAndAHandle(t *testing.T) {
	e := newEngine(t)
	full := logResult(120)
	model := script(
		use("", call("query_logql", `{}`)),
		use("", call("read_result", `{"ref":"E1","offset":100}`), call("read_result", `{"ref":"E1","contains":"支付网关"}`)),
		use("", call("read_result", `{"ref":"E9"}`), call("read_result", `{"ref":"E2"}`)),
		say("看完了 [E1][E2]。"),
	)
	res := mustRun(t, e, context.Background(), Request{Model: model, Tools: []Tool{tool("query_logql", "viewer", nil, full)}, Limits: Limits{MaxResultBytes: 2000}})
	if res.Status != StatusCompleted || res.ToolCalls != 5 {
		t.Fatalf("result %+v", res)
	}

	// The model gets whole lines, the fields after the array, and how to get the rest.
	reply := toolMessages(model.request(t, 1))[0].Text
	head := resultBody(t, reply)
	shown := len(head["lines"].([]any))
	if shown == 0 || shown >= 120 || head["note"] != "尾部的字段" || head["lines_clipped"] != float64(3) {
		t.Fatalf("head: %d lines, %v", shown, head)
	}
	if want := fmt.Sprintf(`这次结果共 120 条（%s），这里给了前 %d 条`, formatBytes(len(full)), shown); !strings.Contains(reply, want) ||
		!strings.Contains(reply, fmt.Sprintf(`read_result（ref="E1"，offset=%d）`, shown)) {
		t.Fatalf("note: %q", reply[len(reply)-300:])
	}

	// read_result pages over what was held back, and filters by keyword.
	pages := toolMessages(model.request(t, 2))[1:]
	rest := resultBody(t, pages[0].Text)
	if rest["total"] != float64(120) || rest["offset"] != float64(100) || rest["returned"] != float64(20) || rest["next_offset"] != nil {
		t.Fatalf("page: %v", rest)
	}
	if first := rest["items"].([]any)[0].(map[string]any)["line"]; first != "连接池已满，第 100 行" {
		t.Fatalf("page starts at %v", first)
	}
	filtered := resultBody(t, pages[1].Text)
	if filtered["matched"] != float64(12) || filtered["returned"] != float64(12) {
		t.Fatalf("filtered page: %v", filtered)
	}

	// A reference that does not exist, or whose result was given whole, is a failed call that says so.
	failed := toolMessages(model.request(t, 3))[3:]
	if !failed[0].IsError || !strings.Contains(failed[0].Text, "没有引用号为 E9") ||
		!failed[1].IsError || !strings.Contains(failed[1].Text, "已经完整给出") {
		t.Fatalf("failed pages: %+v", failed)
	}

	// The whole result is kept with the step, for people to check; lists do not carry it.
	got := steps(t, e, res.RunID)
	if !got[1].Truncated || got[1].FullResult != "" {
		t.Fatalf("listed step %+v", got[1])
	}
	one, err := e.Step(context.Background(), got[1].ID)
	if err != nil || one.FullResult != full {
		t.Fatalf("stored full result: %d bytes, err %v", len(one.FullResult), err)
	}
}

func TestPrefetchPutsEvidenceInTheFirstMessage(t *testing.T) {
	e := newEngine(t)
	overview := &counter{}
	model := script(say("开场的概览已经够了 [E1]。"))
	history := []llm.Message{{Role: llm.RoleUser, Text: "请调查这个事件。"}}
	res := mustRun(t, e, context.Background(), Request{
		Model: model, History: history,
		Tools: []Tool{tool("log_overview", "viewer", overview, `{"templates":[]}`), tool("admin_only", "admin", nil, "x")},
		Prefetch: []Prefetch{
			{Name: "log_overview", Arguments: json.RawMessage(`{"service":"order-api"}`)},
			{Name: "admin_only", Arguments: json.RawMessage(`{}`)}, // not a tool of this run: skipped
		},
	})
	if res.Status != StatusCompleted || res.ToolCalls != 1 || overview.n() != 1 || overview.args[0] != `{"service":"order-api"}` {
		t.Fatalf("result %+v, overview ran with %v", res, overview.args)
	}
	first := model.request(t, 0).Messages
	if len(first) != 1 || !strings.HasPrefix(first[0].Text, "请调查这个事件。") ||
		!strings.Contains(first[0].Text, "[E1] 工具 log_overview 的结果") || !strings.Contains(first[0].Text, `{"templates":[]}`) {
		t.Fatalf("first message: %+v", first)
	}
	if history[0].Text != "请调查这个事件。" {
		t.Fatal("the caller's history was changed")
	}
	got := steps(t, e, res.RunID)
	if got[0].Kind != StepTool || got[0].Ref != "E1" || got[0].Name != "log_overview" || got[0].Status != StepOK {
		t.Fatalf("prefetch step %+v", got[0])
	}
	// The turn records what its request was made of: the prefetch apart from the rest of the message.
	if u := got[1].Usage; got[1].Kind != StepModel || u == nil || u.ContextParts == nil || u.ContextParts.Prefetch == 0 ||
		u.ContextParts.Prefetch+u.ContextParts.History != len(first[0].Text) {
		t.Fatalf("model step usage %+v", got[1].Usage)
	}
}

func TestInvestigationPrefetchFitsBeforeTheFirstModelTurn(t *testing.T) {
	const window = 8192
	bulk := "skill body marker\n" + strings.Repeat("Ordinary skill text.\n", 540)
	long := tool("load_skill", "viewer", nil, bulk)
	candidates := tool("get_rca_candidates", "viewer", nil,
		`{"verdict":"candidates","candidates":[{"id":"C1","object":"checkout-db","supports":["`+
			strings.Repeat("large evidence ", 650)+`"]}],"blind_spots":["no host metrics"]}`)
	alerts := tool("concurrent_alerts", "viewer", nil, `{"in_group":[{"id":42,"title":"database unavailable"}]}`)
	var first string
	read := use("", call("read_result", `{"ref":"E1","contains":"skill body marker"}`))
	model := checking{script(func(req llm.Request) (llm.Response, error) {
		if EstimateTokens(req.System, req.Tools, req.Messages) >= window {
			return llm.Response{}, &llm.Error{Status: 400, Code: "context_length_exceeded"}
		}
		first = req.Messages[0].Text
		for _, want := range []string{"Checkout alarm", "[E1]", "[E2]", "[E3]", "[E4]", "[E5]", "read_result",
			"checkout-db", "no host metrics", "database unavailable"} {
			if !strings.Contains(first, want) {
				t.Errorf("opening lost %q: %s", want, first)
			}
		}
		if strings.Contains(first, "skill body marker") || strings.Contains(first, "large evidence") {
			t.Error("opening still contains the oversized bodies")
		}
		return read(req)
	}, func(req llm.Request) (llm.Response, error) {
		if req.Messages[0].Text != first {
			t.Error("opening changed between turns")
		}
		if reply := req.Messages[len(req.Messages)-1]; reply.IsError || !strings.Contains(reply.Text, "skill body marker") {
			t.Errorf("read_result did not restore the omitted result: %+v", reply)
		}
		return say("done")(req)
	})}
	res := mustRun(t, NewMemory(nil), context.Background(), Request{
		Kind: KindInvestigation, User: viewer, Model: model, ContextWindow: window,
		History: []llm.Message{{Role: llm.RoleUser, Text: "Checkout alarm"}},
		Tools:   []Tool{long, candidates, alerts},
		Prefetch: []Prefetch{
			{Name: long.Name, Arguments: json.RawMessage(`{}`)},
			{Name: long.Name, Arguments: json.RawMessage(`{}`)},
			{Name: long.Name, Arguments: json.RawMessage(`{}`)},
			{Name: candidates.Name, Arguments: json.RawMessage(`{}`), KeepFields: []string{"verdict", "blind_spots", "candidates"}},
			{Name: alerts.Name, Arguments: json.RawMessage(`{}`), KeepFields: []string{"in_group"}},
		},
	})
	if res.Status != StatusCompleted || model.calls() != 2 {
		t.Fatalf("investigation did not complete: %+v", res)
	}
}

func TestTightPrefetchBudgetKeepsReferencesAndUnnumberedReplies(t *testing.T) {
	r := &run{
		req:  Request{Kind: KindInvestigation, ContextWindow: 1},
		full: map[string]string{},
	}
	body := strings.Repeat("正文", 300)
	refused := "参数有误"
	entries := []prefetchResult{
		{call: Prefetch{Name: "log_overview"}, reply: llm.Message{Text: "[E1] log_overview\n" + body}, done: &result{ref: "E1"}},
		{call: Prefetch{Name: "get_rca_candidates"}, reply: llm.Message{Text: "[E2] get_rca_candidates\n" + body}, done: &result{ref: "E2"}},
		{reply: llm.Message{Text: refused, IsError: true}},
		{reply: llm.Message{Text: "长错误：" + body, IsError: true}},
	}
	got := r.prefetchSection(&loop{}, entries, 0)
	for _, want := range []string{prefetchIntro, "[E1]", "[E2]", "read_result", refused, "长错误："} {
		if !strings.Contains(got, want) {
			t.Errorf("opening lost %q: %q", want, got)
		}
	}
	if len(got) > prefetchIndexBytes || !utf8.ValidString(got) || strings.Contains(got, body) ||
		r.full["E1"] != body || r.full["E2"] != body {
		t.Fatalf("opening index was not safely bounded or the bodies were lost: %q", got)
	}
}

func TestPrefetchOnlyAndArchivedConclusion(t *testing.T) {
	e := NewMemory(nil)
	const detail = `{"platform_details":[]}`
	changes := tool("recent_changes", "viewer", nil, "")
	changes.Run = func(context.Context, auth.User, json.RawMessage) (ToolResult, error) {
		return ToolResult{Content: detail, Summary: "没有变更", Conclusion: "没有变更", ArchiveOnly: true}, nil
	}
	req := Request{
		Kind: KindInvestigation, Tools: []Tool{changes},
		Prefetch:     []Prefetch{{Name: changes.Name, Arguments: json.RawMessage(`{}`)}},
		PrefetchOnly: true,
	}
	res := mustRun(t, e, t.Context(), req)
	got := steps(t, e, res.RunID)
	if res.Status != StatusCompleted || res.ToolCalls != 1 || len(got) != 1 || got[0].FullResult != detail {
		t.Fatalf("prefetch-only result = %+v, steps = %+v", res, got)
	}
	req.PrefetchOnly = false
	model := script(use("", call("read_result", `{"ref":"E1"}`)), say("知道了"))
	req.Model = model
	res = mustRun(t, e, t.Context(), req)
	got = steps(t, e, res.RunID)
	if len(got) < 3 || got[0].FullResult != detail || got[2].Name != "read_result" || got[2].Status != StepError {
		t.Fatalf("archive-only steps = %+v", got)
	}
	if first := model.request(t, 0).Messages[0].Text; strings.Contains(first, detail) || strings.Contains(first, "read_result") {
		t.Fatalf("archive details were offered to the model: %s", first)
	}
}

// A result that is one long line (compact JSON with no array to page over) used to be readable
// only up to its first cut: read_result has to reach all of it.
func TestOneLongLineIsPagedByBytes(t *testing.T) {
	full := `{"report":"` + strings.Repeat("磁盘使用率正常。", 2000) + `末尾的结论：需要扩容"}`
	text, shown, total, mode := head(full, 6000)
	if mode != "bytes" || shown == 0 || shown >= total || !utf8.ValidString(text) || !strings.HasPrefix(full, text) {
		t.Fatalf("head: mode %s, %d of %d chunks, valid %v", mode, shown, total, utf8.ValidString(text))
	}
	var rebuilt strings.Builder
	for offset := 0; ; {
		content, _ := page(full, "E1", offset, "", readResultBytes, 6000)
		var body struct {
			Mode       string   `json:"mode"`
			Total      int      `json:"total"`
			Returned   int      `json:"returned"`
			NextOffset *int     `json:"next_offset"`
			Items      []string `json:"items"`
		}
		if err := json.Unmarshal([]byte(content), &body); err != nil || body.Mode != "bytes" || body.Returned == 0 || len(content) > readResultBytes {
			t.Fatalf("page at %d: %v %+v (%d bytes)", offset, err, body.Mode, len(content))
		}
		rebuilt.WriteString(strings.Join(body.Items, ""))
		if body.NextOffset == nil {
			break
		}
		offset = *body.NextOffset
	}
	if rebuilt.String() != full {
		t.Fatalf("the pages do not add up to the result: %d bytes of %d", rebuilt.Len(), len(full))
	}
}

// An object with a short array beside a long field: the array used to be the only thing
// read_result paged over, so the field's tail past the first screen could not be read at all.
func TestFieldsBesideAnArrayStayReachable(t *testing.T) {
	const budget = 12 << 10
	full := `{"items":[1,2],"report":"` + strings.Repeat("诊断文本。", 1400) + `末尾的结论：需要扩容"}`
	text, shown, total, mode := head(full, budget)
	if mode != "bytes" || shown == 0 || shown >= total || !strings.HasPrefix(full, text) {
		t.Fatalf("head: mode %s, %d of %d", mode, shown, total)
	}
	type pageBody struct {
		Mode       string   `json:"mode"`
		NextOffset *int     `json:"next_offset"`
		Items      []string `json:"items"`
	}
	rebuilt := text
	for offset := shown; ; {
		content, _ := page(full, "E1", offset, "", readResultBytes, budget)
		var body pageBody
		if err := json.Unmarshal([]byte(content), &body); err != nil || body.Mode != mode || len(body.Items) == 0 {
			t.Fatalf("page at %d: %v %s", offset, err, content)
		}
		rebuilt += strings.Join(body.Items, "")
		if body.NextOffset == nil {
			break
		}
		offset = *body.NextOffset
	}
	if rebuilt != full {
		t.Fatalf("the first screen and the pages do not add up to the result: %d bytes of %d", len(rebuilt), len(full))
	}
	content, _ := page(full, "E1", 0, "需要扩容", readResultBytes, budget)
	var found pageBody
	if err := json.Unmarshal([]byte(content), &found); err != nil || len(found.Items) != 1 {
		t.Fatalf("contains: %v %s", err, content)
	}
	// When the fields beside the array fit, the array is still what is paged.
	if _, _, _, mode := head(`{"note":"ok","items":[`+strings.Repeat(`{"line":"`+strings.Repeat("x", 500)+`"},`, 40)+`{}]}`, budget); mode != "items" {
		t.Fatalf("small fields beside a long array: mode %s", mode)
	}
}

// A result left out of later requests to save context is still there: its summary line says how to
// get it back, and read_result pages over what the model was first given.
func TestCompressedResultsCanBeReadBack(t *testing.T) {
	e := newEngine(t)
	original := strings.Repeat("checkout 连接池等待超时\n", 100)
	// No usage reported: the size of the request is estimated from its bytes alone.
	uncounted := func(next turn) turn {
		return func(req llm.Request) (llm.Response, error) {
			resp, err := next(req)
			resp.Usage = llm.Usage{}
			return resp, err
		}
	}
	var turns []turn
	for i := range keepRecentResults + 2 {
		turns = append(turns, uncounted(use("", call("query_logs", fmt.Sprintf(`{"n":%d}`, i)))))
	}
	var compressed string
	turns = append(turns, func(req llm.Request) (llm.Response, error) {
		compressed = toolMessages(req)[0].Text
		return uncounted(use("", call(readResultToolName, `{"ref":"E1"}`)))(req)
	}, say("好。"))
	model := script(turns...)
	res := mustRun(t, e, context.Background(), Request{Model: model, ContextWindow: 3000,
		Tools: []Tool{tool("query_logs", "viewer", nil, original)}})
	if res.Status != StatusCompleted {
		t.Fatalf("result %+v", res)
	}
	if !strings.Contains(compressed, "已省略") || !strings.Contains(compressed, `read_result（ref="E1"）`) {
		t.Fatalf("the oldest result as sent: %q", compressed)
	}
	replies := toolMessages(model.request(t, model.calls()-1))
	back := replies[len(replies)-1]
	page := resultBody(t, back.Text)
	if back.IsError || page["ref"] != "E1" || page["mode"] != "lines" || page["total"] != float64(100) ||
		!strings.Contains(back.Text, "checkout 连接池等待超时") {
		t.Fatalf("read back: %q", back.Text)
	}
}

func TestEvidenceResultDistinguishesSavedArchiveFromModelPreview(t *testing.T) {
	digest := "summary" + fmt.Sprintf(msgDigested, "16 KB", "E1")
	for _, c := range []struct {
		step Step
		cut  bool
	}{
		{Step{Truncated: true, Result: "first rows", FullResult: "all rows"}, false},
		{Step{Truncated: true, Result: "first rows"}, true},
		{Step{Truncated: true, Result: digest}, false},
		{Step{Truncated: true, Concluded: true, Result: "conclusion"}, false},
		{Step{Truncated: true, Result: "first rows", FullResult: strings.Repeat("x", maxFullResult-2)}, true},
		{Step{FullResult: strings.Repeat("字", maxFullResult/3+1)}, true},
	} {
		preview, saved, cut := c.step.EvidenceResult(c.step.Result, c.step.FullResult)
		if cut != c.cut || preview != c.step.Result || len(saved) > maxFullResult || !utf8.ValidString(saved) {
			t.Fatalf("preview %q, saved %d bytes, cut %v, want %v", preview, len(saved), cut, c.cut)
		}
	}
}
