package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"picus/internal/llm"
)

// maxFullResult bounds what is kept of one tool result for read_result.
const maxFullResult = 2 << 20

// readResultBytes is the size of one read_result answer.
const readResultBytes = 8 << 10

// split cuts a tool result into the items read_result pages over. The largest top-level array
// of an object is used when it has at least two elements and the surrounding fields fit outside;
// a top-level array is used as it is. Other results use lines or bounded chunks so long lines
// remain reachable through paging. The first screen and read_result must pass the same outside.
func split(content string, outside int) (before string, items []string, after string, mode string) {
	text := func() (string, []string, string, string) {
		items := strings.Split(content, "\n")
		if items[len(items)-1] == "" {
			items = items[:len(items)-1]
		}
		longest := 0
		for _, item := range items {
			longest = max(longest, len(item))
		}
		if len(items) != 1 && longest <= 4096 {
			return "", items, "", "lines"
		}
		var chunks []string
		for remaining := content; remaining != ""; {
			chunk, _ := truncate(remaining, 4096)
			// Escaping can expand a chunk; leave room for page metadata so it stays reachable whole.
			for len(resultJSON(chunk)) > readResultBytes-1024 {
				chunk, _ = truncate(chunk, len(chunk)/2)
			}
			chunks = append(chunks, chunk)
			remaining = remaining[len(chunk):]
		}
		return "", chunks, "", "bytes"
	}
	if !json.Valid([]byte(content)) {
		return text()
	}
	d := json.NewDecoder(strings.NewReader(content))
	token, _ := d.Token()
	switch token {
	case json.Delim('['):
		start := int(d.InputOffset()) - 1
		end := len(strings.TrimRight(content, " \t\r\n"))
		before, items, after = arrayParts(content, start, end)
		return before, items, after, "items"
	case json.Delim('{'):
		largest := 0
		for d.More() {
			_, _ = d.Token()
			var value json.RawMessage
			_ = d.Decode(&value)
			if len(value) <= largest || value[0] != '[' {
				continue
			}
			end := int(d.InputOffset())
			prefix, elements, suffix := arrayParts(content, end-len(value), end)
			if len(elements) >= 2 {
				before, items, after = prefix, elements, suffix
				largest = len(value)
			}
		}
		if largest > 0 && len(before)+len(after) <= outside {
			return before, items, after, "items"
		}
	}
	return text()
}

// arrayParts keeps the surrounding document verbatim; only whitespace between elements may
// change when they are joined. split has already validated the JSON, so decoding cannot fail.
func arrayParts(content string, start, end int) (string, []string, string) {
	d := json.NewDecoder(strings.NewReader(content[start:end]))
	_, _ = d.Token()
	first, last := start+1, start+1
	items := []string{}
	for d.More() {
		var value json.RawMessage
		_ = d.Decode(&value)
		last = start + int(d.InputOffset())
		if len(items) == 0 {
			first = last - len(value)
		}
		items = append(items, string(value))
	}
	return content[:first], items, content[last:]
}

// head keeps whole leading items within max, including the surrounding JSON fields.
// A zero shown count tells the caller to fall back to a plain cut.
func head(content string, max int) (text string, shown, total int, mode string) {
	before, items, after, mode := split(content, max)
	total = len(items)
	separator := "\n"
	switch mode {
	case "items":
		separator = ","
	case "bytes":
		separator = ""
	}
	size := len(before) + len(after)
	for _, item := range items {
		next := size + len(item)
		if shown > 0 {
			next += len(separator)
		}
		if next > max {
			break
		}
		size = next
		shown++
	}
	return before + strings.Join(items[:shown], separator) + after, shown, total, mode
}

func resultUnit(mode string) string {
	switch mode {
	case "items":
		return "条"
	case "bytes":
		return "段"
	default:
		return "行"
	}
}

// resultJSON only encodes known fields, strings and validated raw elements, so it cannot fail.
// Keeping HTML characters readable also makes the byte budget match what the model receives.
func resultJSON(value any) string {
	var out strings.Builder
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(value)
	return strings.TrimSuffix(out.String(), "\n")
}

// page answers one read_result call over the full text of a result.
func page(full string, ref string, offset int, contains string, max int, outside int) (content string, summary string) {
	_, items, _, mode := split(full, outside)
	body := struct {
		Ref        string            `json:"ref"`
		Mode       string            `json:"mode"`
		Total      int               `json:"total"`
		Matched    *int              `json:"matched,omitempty"`
		Offset     int               `json:"offset"`
		Returned   int               `json:"returned"`
		NextOffset *int              `json:"next_offset,omitempty"`
		Items      []json.RawMessage `json:"items"`
	}{Ref: ref, Mode: mode, Total: len(items), Offset: offset, Items: []json.RawMessage{}}
	unit := resultUnit(mode)
	if contains != "" {
		needle := strings.ToLower(contains)
		var kept []string
		for _, item := range items {
			if strings.Contains(strings.ToLower(item), needle) {
				kept = append(kept, item)
			}
		}
		items = kept
		matched := len(items)
		body.Matched = &matched
	}
	if offset < 0 {
		offset = 0
	}
	body.Offset = offset
	encode := func() string {
		body.Returned = len(body.Items)
		body.NextOffset = nil
		if next := offset + body.Returned; next < len(items) {
			body.NextOffset = &next
		}
		return resultJSON(body)
	}
	for i := offset; i < len(items); i++ {
		item := items[i]
		raw := json.RawMessage(item)
		if mode != "items" {
			raw = json.RawMessage(resultJSON(item))
		}
		body.Items = append(body.Items, raw)
		if len(encode()) <= max {
			continue
		}
		if len(body.Items) > 1 {
			body.Items = body.Items[:len(body.Items)-1]
			break
		}
		// A partial JSON value must become a string to keep the page itself valid JSON. Search
		// the encoded size because quotes, control characters and metadata also use the budget.
		marker := "…[这一" + unit + "已截断]"
		best := json.RawMessage(resultJSON(marker))
		low, high := 0, min(len(item), max)
		for low <= high {
			mid := low + (high-low)/2
			cut, _ := truncate(item, mid)
			body.Items[0] = json.RawMessage(resultJSON(cut + marker))
			if len(encode()) <= max {
				best = body.Items[0]
				low = mid + 1
			} else {
				high = mid - 1
			}
		}
		body.Items[0] = best
		break
	}
	content = encode()
	switch {
	case len(items) == 0:
		summary = fmt.Sprintf("%s 里没有匹配的内容", ref)
	case body.Returned == 0:
		summary = fmt.Sprintf("%s 已没有更多内容，共 %d %s", ref, body.Total, unit)
	default:
		summary = fmt.Sprintf("%s 的第 %d–%d %s，共 %d %s", ref, offset+1, offset+body.Returned, unit, body.Total, unit)
	}
	return content, summary
}

func readResultSpec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        readResultToolName,
		Description: "取回某次工具结果里没给全或已省略的部分：结果开头注明「结果未给全」，较早的结果被省略只留了摘要，或工具只给了「结论」而你确实需要明细时用。参数：ref 是那次调用的引用号（如 E3）；offset 从第几条、行或段开始，从 0 数（mode 为 items、lines 或 bytes）；contains 可选，只要包含这个关键字的条目、行或段。bytes 模式的段按原文顺序切分，无分隔符拼接即可还原原文。每次最多返回约 8 KB，next_offset 不为空时说明还有后续。",
		Schema:      json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"ref":{"type":"string"},"offset":{"type":"integer","minimum":0},"contains":{"type":"string"}},"required":["ref"]}`),
	}
}

// readResult shares the run's reference sequence; its calls are tool calls like any other.
func (r *run) readResult(l *loop, call llm.ToolCall) (reply llm.Message, done *result, stop *outcome) {
	reply = llm.Message{Role: llm.RoleTool, ToolCallID: call.ID}
	r.countToolCall(l)
	var in struct {
		Ref      string `json:"ref"`
		Offset   int    `json:"offset"`
		Contains string `json:"contains"`
	}
	args, refused, stop := r.arguments(l, call, StepTool, readResultSpec().Schema)
	if refused != nil {
		return *refused, nil, stop
	}
	if json.Unmarshal(args, &in) != nil { // a number beyond what an int holds
		reply.Text, reply.IsError = fmt.Sprintf("调用 %s 的参数有误，没有执行：offset 应为不小于 0 的整数。", call.Name), true
		step := Step{Kind: StepTool, Name: call.Name, Status: StepError, Error: "参数有误", Result: reply.Text}
		step.Arguments = r.storableArgs(call.Arguments, &step.Redacted)
		return reply, nil, r.record(l, step)
	}
	r.refs++
	reading := Step{Kind: StepTool, Name: readResultToolName, ParentStepID: l.parent, Ref: fmt.Sprintf("E%d", r.refs)}
	reading.Arguments = r.storableArgs(args, &reading.Redacted)
	idx, err := r.begin(reading, true)
	if err != nil {
		out := r.storeFailed(err)
		return reply, nil, &out
	}
	started := time.Now()
	exists := false
	for _, s := range r.steps {
		if s.Kind == StepTool && s.Ref != "" && s.Ref == in.Ref {
			exists = true
			break
		}
	}
	step := &r.steps[idx]
	full, saved := r.full[in.Ref]
	switch {
	case !exists:
		step.Status, step.Error = StepError, fmt.Sprintf("本次运行里没有引用号为 %s 的工具调用。", in.Ref)
	case !saved:
		step.Status, step.Error = StepError, fmt.Sprintf("%s 的结果已经完整给出，没有更多内容可取。", in.Ref)
	default:
		content, summary := page(full, in.Ref, in.Offset, in.Contains, readResultBytes, r.limits.MaxResultBytes)
		step.Status, step.Summary = StepOK, summary
		reply.Text = fmt.Sprintf(msgToolResult, step.Ref, call.Name, step.Ref, content)
	}
	done = &result{ref: step.Ref, summary: step.Summary}
	if step.Status != StepOK {
		reply.Text, reply.IsError = fmt.Sprintf(msgToolFailed, step.Ref, call.Name, step.Ref, step.Error), true
		done.summary = "调用失败：" + step.Error
	}
	step.Result = reply.Text
	step.DurationMS = time.Since(started).Milliseconds()
	if err := r.end(idx, true); err != nil {
		out := r.storeFailed(err)
		stop = &out
	}
	return reply, done, stop
}
