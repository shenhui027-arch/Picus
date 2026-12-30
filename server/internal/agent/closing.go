package agent

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"time"

	"picus/internal/llm"
)

// The budget of a run and what saves it. A run with Limits.MaxInputTokens set goes into its closing
// turn once closeAtPercent of the budget is spent: the coordinator is told to conclude with what it
// has, and its specialists stop at their next turn and hand back their text and the refs and
// summaries of their findings (partial.go). Only the final tool and read_result may run after
// that. A run with a FinalTool that has spent the whole budget without a final answer ends as
// StopBudget, which the caller settles as it settles a run out of time. Each attempt charges
// reported input or, when absent, the same estimate sent with the request.
//
// A call the same as one already carried out in the run, of a read-only tool, over a window that
// ended before the run began, is answered from that call instead of being carried out again: the
// data of a past window does not change. Calls over a window open to the present are carried out
// as before (repeated reminds of them).

// closeAtPercent of Limits.MaxInputTokens spent starts the closing turn.
const closeAtPercent = 80

const (
	msgClosing        = "（平台提醒）本次调查的 token 预算快用完了，这是结案轮：不要再查新的方向，用已有的证据调用 %s 提交结论，查不到的写进 gaps 并说明是预算所限。"
	msgClosingTurns   = "（平台提醒）本次调查已到取证轮数上限，这是最后一轮。必须用已有证据调用 %s 提交结论，未查明的事项写进 gaps。"
	msgClosingRefused = "（平台）预算已到，结案轮里不再执行新的查询，这个调用没有执行。请用已有的证据调用 %s 提交结论。"
	msgReused         = "这次调用与 [%s] 的工具和参数完全相同，时间窗是已经过去的固定区间，结果不会变，没有重新执行：直接引用 %s 的结果（需要原文用 read_result（ref=\"%s\"）取回）。"
)

// The current response counts towards both thresholds. A submission can arrive
// just before the loop would enter closing, too late for another evidence turn.
func (r *run) tokenClosingDue() bool {
	limit := r.limits.MaxInputTokens
	used := r.usage.budgetInput()
	if r.batch != nil {
		used = r.batch.input.Load()
	}
	return limit > 0 && used >= int64(limit)*closeAtPercent/100
}

func (r *run) turnCount() int { return int(r.attempts.Load()) }

// evidenceLeft excludes the coordinator's closing turn. A parallel branch can
// spend only its reservation, even while the other branches have yet to start.
func (r *run) evidenceLeft() int {
	used, left := r.turnCount(), r.remaining
	if r.limits.MaxTurns > 0 {
		left = min(left, r.limits.MaxTurns-1-used)
	}
	if r.steerDeadline > 0 {
		left = min(left, r.steerDeadline-used)
	}
	return max(left, 0)
}

// budget is asked before every turn of a loop. It starts the closing turn of the run when the
// budget is nearly spent (a MidTurn user message msgClosing for the coordinator, an event notice,
// r.closing set, once). It ends a specialist's loop as closed so the delegation returns the text
// written so far and the refs and summaries of its findings (partial.go). It ends the coordinator's
// loop as StopBudget (r.notice) when the whole budget is spent and it has a final tool. stopped is
// false while the loop goes on.
func (r *run) budget(l *loop) (out outcome, stopped bool) {
	limit := r.limits.MaxInputTokens
	if limit == 0 {
		return outcome{}, false
	}
	// Only the coordinator announces closing. Every specialist sees usage
	// charged by its siblings even before their results have been merged.
	if l.parent != nil {
		if r.closing || r.tokenClosingDue() {
			return outcome{status: StatusCompleted, closed: true}, true
		}
		return outcome{}, false
	}
	if !r.closing && r.tokenClosingDue() {
		r.closing = true
		r.emit(Event{Type: EventNotice, Message: "调查的 token 预算即将用完，已进入结案轮。"})
	}
	if !r.closing {
		return outcome{}, false
	}
	// A specialist may have reached the threshold before the coordinator's next turn.
	const closingPrompt = "closing_prompt"
	if r.usage.budgetInput() >= int64(limit) && l.final != nil {
		// A draft the final tool's check rejected is a conclusion one correction away: it gets one
		// more turn, in which only the final tool and read_result run.
		if r.draft != nil && !r.draftGrace {
			r.draftGrace = true
			return outcome{}, false
		}
		r.notice(l, StopBudget)
		return outcome{status: StatusLimit, stop: StopBudget, inputBudget: limit}, true
	}
	if !r.notified[closingPrompt] {
		r.notified[closingPrompt] = true
		l.messages = append(l.messages, llm.Message{
			Role:    llm.RoleUser,
			Text:    fmt.Sprintf(msgClosing, l.finalName()),
			MidTurn: true,
		})
	}
	return outcome{}, false
}

// turnBudget reserves the last allowed turn for the coordinator and stops further turns after it.
func (r *run) turnBudget(l *loop) (out outcome, stopped bool) {
	if l.parent != nil {
		if r.closingTurn > 0 || r.evidenceLeft() == 0 {
			return outcome{status: StatusCompleted, closed: true}, true
		}
		return outcome{}, false
	}
	if r.closingTurn > 0 && r.turnCount() >= r.closingTurn {
		r.notice(l, StopMaxTurns)
		return outcome{status: StatusLimit, stop: StopMaxTurns}, true
	}
	if r.closingTurn == 0 {
		if r.evidenceLeft() > 0 {
			return outcome{}, false
		}
		r.closingTurn = r.turnCount() + 1
		r.emit(Event{Type: EventNotice, Message: "已到调查取证轮数上限，进入结案轮。"})
	}
	const closingTurnsPrompt = "closing_turns_prompt"
	if !r.notified[closingTurnsPrompt] {
		r.notified[closingTurnsPrompt] = true
		text := "（平台提醒）这是最后一轮。请直接用文字回答，说明已有依据和仍未查明的事项，不要再调用工具。"
		if l.final != nil {
			text = fmt.Sprintf(msgClosingTurns, l.final.Name)
		}
		l.messages = append(l.messages, llm.Message{
			Role:    llm.RoleUser,
			Text:    text,
			MidTurn: true,
		})
	}
	return outcome{}, false
}

func (l *loop) finalName() string {
	if l.final == nil {
		return "回答"
	}
	return l.final.Name
}

// refuseClosing refuses a call of the coordinator while the run is closing: every call but the final
// tool and read_result, recorded as a failed step (Error "结案轮，未执行") with msgClosingRefused as
// its reply. refused is false when the call goes ahead.
func (r *run) refuseClosing(l *loop, call llm.ToolCall) (reply llm.Message, stop *outcome, refused bool) {
	if (!r.closing && r.closingTurn == 0) || l.parent != nil {
		return llm.Message{}, nil, false
	}
	r.toolCalls++
	reply = llm.Message{
		Role:       llm.RoleTool,
		ToolCallID: call.ID,
		Text:       fmt.Sprintf(msgClosingRefused, l.finalName()),
		IsError:    true,
	}
	step := Step{Kind: StepTool, Name: call.Name, Status: StepError, Error: "结案轮，未执行", Result: reply.Text}
	step.Arguments = r.storableArgs(call.Arguments, &step.Redacted)
	return reply, r.record(l, step), true
}

// reuse answers p from an earlier call of the run with the same tool and arguments (sameCall) that
// succeeded and has a ref, when p's tool is read-only and its arguments name a window that ended
// before the run began (fixedWindow): the step of p is ended as successful with msgReused as its
// result and "沿用 <ref>" as its summary. Origin points to the original call so that the report
// treats both steps as the same observation. The full result for p's ref is the earlier result
// (its whole result when kept, else what the model was given). reused is false when p is to be
// carried out.
func (r *run) reuse(l *loop, p *pending) (reply llm.Message, stop *outcome, reused bool) {
	if !p.tool.ReadOnly || !fixedWindow(p.args, r.started) {
		return llm.Message{}, nil, false
	}
	key := sameCall(p.call.Name, p.args)
	for _, earlier := range r.steps[:p.idx] {
		if earlier.Kind != StepTool || earlier.Status != StepOK || earlier.Ref == "" ||
			sameCall(earlier.Name, earlier.Arguments) != key {
			continue
		}
		step := &r.steps[p.idx]
		step.Status = StepOK
		step.Origin = cmp.Or(earlier.Origin, earlier.Ref)
		if fingerprint, ok := r.queryHashes[step.Origin]; ok {
			l.turnResults = append(l.turnResults, fingerprint)
		}
		step.Summary = "沿用 " + earlier.Ref
		step.Result = fmt.Sprintf(msgReused, earlier.Ref, earlier.Ref, step.Ref)
		full, ok := r.full[earlier.Ref]
		if !ok {
			full = earlier.Result
		}
		if r.full == nil {
			r.full = map[string]string{}
		}
		r.full[step.Ref] = full
		reply = llm.Message{Role: llm.RoleTool, ToolCallID: p.call.ID, Text: step.Result}
		if err := r.end(p.idx, true); err != nil {
			out := r.storeFailed(err)
			return reply, &out, true
		}
		return reply, nil, true
	}
	return llm.Message{}, nil, false
}

// fixedWindow reports whether args, a JSON object, have "start" and "end" in RFC3339 with end at
// or before before.
func fixedWindow(args json.RawMessage, before time.Time) bool {
	var window map[string]json.RawMessage
	if json.Unmarshal(args, &window) != nil {
		return false
	}
	var start, end string
	if json.Unmarshal(window["start"], &start) != nil || json.Unmarshal(window["end"], &end) != nil {
		return false
	}
	if _, err := time.Parse(time.RFC3339, start); err != nil {
		return false
	}
	ended, err := time.Parse(time.RFC3339, end)
	return err == nil && !ended.After(before)
}

// mergeDraft lays next over prev, both JSON objects: the fields of next replace those of prev, the
// others stay. next as it is when either is not an object, or next has every field of prev.
func mergeDraft(prev, next json.RawMessage) json.RawMessage {
	var draft, patch map[string]json.RawMessage
	if json.Unmarshal(prev, &draft) != nil || draft == nil || json.Unmarshal(next, &patch) != nil || patch == nil {
		return next
	}
	whole := true
	for field := range draft {
		if _, ok := patch[field]; !ok {
			whole = false
			break
		}
	}
	if whole {
		return next
	}
	maps.Copy(draft, patch)
	merged, err := json.Marshal(draft)
	if err != nil {
		return next
	}
	return merged
}
