package agent

import (
	"encoding/json"
	"fmt"
	"strings"

	"picus/internal/llm"
)

// Keeping a run inside the context window of its model. Every turn sends all earlier tool results
// again, so a long run grows its input turn after turn (a dozen turns of a chat came to about
// 100k input tokens). Before each turn the size of the request is estimated, and when it nears the
// window the oldest tool results are swapped for their one-line summaries. Only what the model is
// sent changes; the recorded steps keep the full results.
const (
	// DefaultContextWindow is assumed for a model whose window is not known.
	DefaultContextWindow = 64000
	// BytesPerToken turns bytes into an estimate of tokens. Chinese text runs about 3 bytes a token
	// (one character, one token); English and JSON run nearer 4, so the estimate errs on the large side.
	BytesPerToken = 3
	// compressAbovePercent of the window starts compressing; it goes on until the estimate is below
	// compressBelowPercent, or only the keepRecentResults latest results are left whole.
	compressAbovePercent = 70
	compressBelowPercent = 50
	keepRecentResults    = 4
	// Opening evidence may take at most a quarter of the model window. Leave the
	// usual compression headroom for replies and later turns, including on small models.
	prefetchWindowPercent = 25
	// Keep a small index even when the static prompt leaves no room for evidence bodies.
	prefetchIndexBytes = 512
)

type prefetchResult struct {
	call  Prefetch
	reply llm.Message
	done  *result
}

func (r *run) canReadResult(l *loop) bool {
	// A coordinator can also have prefetch-only tools whose results are still readable.
	return len(l.tools) > 0 || l.parent == nil && len(r.req.Prefetch) > 0
}

func (r *run) prefetchSection(l *loop, entries []prefetchResult, nowBytes int) string {
	intro := "\n\n" + prefetchIntro
	lines := make([]string, 0, len(entries))
	for _, entry := range entries {
		lines = append(lines, entry.reply.Text)
	}
	full := intro + "\n\n" + strings.Join(lines, "\n\n")
	if r.req.Kind != KindInvestigation {
		return full
	}
	window := r.contextWindow()
	base := measure(l.system, r.specs(l), l.messages, 0).total() + nowBytes
	budget := min(window*prefetchWindowPercent/100*BytesPerToken, window*compressAbovePercent/100*BytesPerToken-base)
	if len(full) <= budget {
		return full
	}

	intro += " 未展开的成功结果可按引用号用 read_result 取回正文。"
	indexBudget := max(budget, prefetchIndexBytes)
	remaining := indexBudget - len(intro)
	var order []int
	for i, entry := range entries {
		if len(entry.call.KeepFields) > 0 {
			order = append(order, i)
		}
	}
	for i, entry := range entries {
		if len(entry.call.KeepFields) == 0 {
			order = append(order, i)
		}
	}
	clear(lines)
	// Reserve room for the references before spending any of it on result bodies.
	for _, i := range order {
		entry := entries[i]
		if entry.done == nil {
			continue
		}
		line := fmt.Sprintf("[%s] %s", entry.done.ref, entry.call.Name)
		if entry.reply.IsError {
			line += " 调用失败"
		}
		if len(line)+2 <= remaining {
			lines[i] = line
			remaining -= len(line) + 2
		}
	}
	for i, entry := range entries {
		if entry.done != nil || remaining <= 2 {
			continue
		}
		// These replies have no ref to page back, so keep at least their opening text.
		short, _ := truncate(entry.reply.Text, min(256, remaining-2))
		if short != "" {
			lines[i] = short
			remaining -= len(short) + 2
		}
	}
	remaining = max(0, remaining-(indexBudget-budget))
	for _, i := range order {
		entry := entries[i]
		if entry.done == nil || lines[i] == "" || entry.reply.IsError || len(entry.call.KeepFields) == 0 {
			continue
		}
		_, body, _ := strings.Cut(entry.reply.Text, "\n")
		fields := prefetchFields(body, r.full[entry.done.ref], entry.call.KeepFields)
		before := len(lines[i])
		for _, key := range entry.call.KeepFields {
			if field := fields[key]; len(field) != 0 {
				part := "\n" + key + ": " + string(field)
				if len(part) <= remaining {
					lines[i] += part
					remaining -= len(part)
				}
			}
		}
		if len(lines[i]) == before && entry.done.summary != "" {
			summary, _ := truncate(entry.done.summary, 256)
			if len(summary)+1 <= remaining {
				lines[i] += "\n" + summary
				remaining -= len(summary) + 1
			}
		}
	}
	for _, i := range order {
		entry := entries[i]
		extra := len(entry.reply.Text) - len(lines[i])
		if entry.done != nil && lines[i] != "" && extra <= remaining {
			lines[i] = entry.reply.Text
			remaining -= extra
		}
	}
	var section strings.Builder
	section.WriteString(intro)
	for i, line := range lines {
		entry := entries[i]
		if line == "" {
			continue
		}
		if entry.done != nil && line != entry.reply.Text && !entry.reply.IsError {
			if _, saved := r.full[entry.done.ref]; !saved {
				_, body, _ := strings.Cut(entry.reply.Text, "\n")
				r.full[entry.done.ref] = body
			}
		}
		section.WriteString("\n\n")
		section.WriteString(line)
	}
	return section.String()
}

func prefetchFields(body, detail string, keep []string) map[string]json.RawMessage {
	var fields map[string]json.RawMessage
	// A displayed digest can have a paging note after its JSON. Prefer the digest:
	// it may expose fields, such as alert categories, that the raw result lacks.
	if json.NewDecoder(strings.NewReader(body)).Decode(&fields) != nil {
		_ = json.Unmarshal([]byte(detail), &fields)
	}
	for _, key := range keep {
		var items []struct {
			ID       json.RawMessage `json:"id"`
			Object   string          `json:"object,omitempty"`
			Title    string          `json:"title,omitempty"`
			Severity string          `json:"severity,omitempty"`
			Status   string          `json:"status,omitempty"`
		}
		if json.Unmarshal(fields[key], &items) == nil && len(items) > 0 && len(items[0].ID) != 0 {
			fields[key], _ = json.Marshal(items)
		}
	}
	return fields
}

// measure is the size in bytes of each part of a request. prefetch is the size of the prefetched
// results that the first user message carries (loop.prefetch): counted apart from the history.
func measure(system string, specs []llm.ToolSpec, messages []llm.Message, prefetch int) ContextParts {
	p := ContextParts{System: len(system), Prefetch: prefetch, History: -prefetch}
	for _, s := range specs {
		p.Tools += len(s.Name) + len(s.Description) + len(s.Schema)
	}
	for _, m := range messages {
		if m.Role == llm.RoleTool {
			p.ToolResults += len(m.Text)
			continue
		}
		p.History += len(m.Text)
		if m.Reasoning != nil {
			p.Thinking += len(m.Reasoning.Text) + len(m.Reasoning.State)
		}
		for _, c := range m.ToolCalls {
			p.History += len(c.Name) + len(c.Arguments)
		}
	}
	return p
}

// estimate is the expected input tokens of a request of the given size: what the provider counted
// for the last turn, plus what was added since, or the size alone before any count came back.
func (l *loop) estimate(bytes int) int {
	if l.lastInput > 0 {
		return l.lastInput + (bytes-l.lastBytes)/BytesPerToken
	}
	return bytes / BytesPerToken
}

// result is the reply to a tool call that was carried out, in the messages of a loop; it may be compressed later.
type result struct {
	message    int // index in loop.messages
	ref        string
	summary    string
	compressed bool
}

// fit compresses older tool results when the request would come close to the window, and returns
// the size of the request as it will be sent.
func (r *run) contextWindow() int {
	if r.req.ContextWindow > 0 {
		return r.req.ContextWindow
	}
	return DefaultContextWindow
}

func (r *run) fit(l *loop, system string, specs []llm.ToolSpec) ContextParts {
	window := r.contextWindow()
	parts := measure(system, specs, l.messages, l.prefetch)
	if l.estimate(parts.total()) <= window*compressAbovePercent/100 {
		return parts
	}
	r.compress(l, &parts, func() bool { return l.estimate(parts.total()) < window*compressBelowPercent/100 })
	return parts
}

// fixedPrefixGuard stops or closes FixedPrefix runs near the context window without rewriting
// earlier turns, so thinking traces stay valid and gathered findings are not lost to overflow.
func (r *run) fixedPrefixGuard(l *loop, parts *ContextParts) (outcome, bool) {
	if !llm.FixedPrefix(r.req.Model) {
		return outcome{}, false
	}
	window := r.contextWindow()
	est := l.estimate(parts.total())
	if est <= window*compressAbovePercent/100 {
		return outcome{}, false
	}
	if l.parent != nil {
		return outcome{status: StatusCompleted, closed: true}, true
	}
	if l.final == nil {
		return outcome{}, false
	}
	if !r.closing {
		r.closing = true
		r.emit(Event{Type: EventNotice, Message: "请求接近模型的上下文窗口上限，已进入结案轮。"})
	}
	const closingPrompt = "closing_prompt"
	if r.turnCount() > 0 && est >= window {
		if r.draft != nil && !r.draftGrace {
			r.draftGrace = true
		} else {
			r.notice(l, StopBudget)
			return outcome{status: StatusLimit, stop: StopBudget}, true
		}
	}
	if !r.notified[closingPrompt] {
		r.notified[closingPrompt] = true
		l.messages = append(l.messages, llm.Message{
			Role:    llm.RoleUser,
			Text:    fmt.Sprintf(msgClosing, l.finalName()),
			MidTurn: true,
		})
		*parts = measure(l.system, r.specs(l), l.messages, l.prefetch)
	}
	return outcome{}, false
}

// compress swaps older tool results for their one-line summaries, oldest first, until enough says
// so or only the keepRecentResults latest are left whole, and keeps parts up to date. It reports
// whether it swapped anything.
func (r *run) compress(l *loop, parts *ContextParts, enough func() bool) bool {
	if llm.FixedPrefix(r.req.Model) {
		// A result rewritten in the middle of a run voids the thinking of every turn after it, the
		// open one included, which has to go back as it was: nothing is rewritten. A request that
		// still does not fit relies on fixedPrefixGuard to close before overflowing.
		return false
	}
	compressed := false
	for i := 0; i < len(l.results)-keepRecentResults; i++ {
		if enough() {
			break
		}
		res := &l.results[i]
		if res.compressed {
			continue
		}
		summary := strings.TrimSpace(res.summary)
		if summary == "" {
			summary = "无"
		}
		msg := &l.messages[res.message]
		short := fmt.Sprintf(msgCompressed, res.ref, summary, res.ref)
		if len(short) >= len(msg.Text) {
			continue
		}
		// What the model was given stays readable with read_result, paged like a result that was
		// too long; one that was cut on arrival already has its whole text kept.
		if _, kept := r.full[res.ref]; !kept {
			_, given, _ := strings.Cut(msg.Text, "\n") // past the line that names the call
			r.full[res.ref] = given
		}
		parts.ToolResults += len(short) - len(msg.Text)
		msg.Text = short
		res.compressed, compressed = true, true
	}
	if compressed && !r.notified[noticeCompressed] {
		r.notified[noticeCompressed] = true
		r.emit(Event{Type: EventNotice, Message: "较早的工具结果已压缩，以免超出模型的上下文窗口；完整结果仍可在步骤里查看。"})
	}
	return compressed
}

// msgCompressed stands in for a tool result left out of a request: its ref, its summary, and how
// to get it back.
const msgCompressed = "[%s] 的结果已省略以节省上下文，摘要：%s。需要原文时调用 read_result（ref=\"%s\"）分页取回，不要重新查询。"

// noticeCompressed keys the compression notice in run.notified: once per run, whichever agent compressed.
const noticeCompressed = "compressed"
