package agent

import (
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
)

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
			p.Reasoning += len(m.Reasoning.Text) + len(m.Reasoning.State)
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
func (r *run) fit(l *loop, system string, specs []llm.ToolSpec) ContextParts {
	window := r.req.ContextWindow
	if window <= 0 {
		window = DefaultContextWindow
	}
	parts := measure(system, specs, l.messages, l.prefetch)
	if l.estimate(parts.total()) <= window*compressAbovePercent/100 {
		return parts
	}
	r.compress(l, &parts, func() bool { return l.estimate(parts.total()) < window*compressBelowPercent/100 })
	return parts
}

// compress swaps older tool results for their one-line summaries, oldest first, until enough says
// so or only the keepRecentResults latest are left whole, and keeps parts up to date. It reports
// whether it swapped anything.
func (r *run) compress(l *loop, parts *ContextParts, enough func() bool) bool {
	if llm.FixedPrefix(r.req.Model) {
		// A result rewritten in the middle of a run voids the thinking of every turn after it, the
		// open one included, which has to go back as it was: nothing is rewritten. A request that
		// still does not fit fails as too long.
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
		// What the model was given stays readable with read_result, paged like a result that was
		// too long; one that was cut on arrival already has its whole text kept.
		if _, kept := r.full[res.ref]; !kept {
			_, given, _ := strings.Cut(msg.Text, "\n") // past the line that names the call
			r.full[res.ref] = given
		}
		short := fmt.Sprintf(msgCompressed, res.ref, summary, res.ref)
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
