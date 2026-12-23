package agent

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"picus/internal/llm"
)

// callTool carries out one call of a run tool. done carries the executed step's ref and summary
// for compression; refused calls and a failed begin leave it nil. The caller sets its message index.
// stop is set when the run has to end.
func (r *run) callTool(l *loop, call llm.ToolCall) (reply llm.Message, done *result, stop *outcome) {
	// Prefetch uses this entry point too; a run tool cannot replace the engine's reader.
	if call.Name == readResultToolName && r.canReadResult(l) {
		return r.readResult(l, call)
	}
	p, reply, stop := r.prepare(l, call)
	if p == nil {
		return reply, nil, stop
	}
	started := time.Now()
	res, runErr, timedOut, approvalUnknown := r.execute(p.tool, p.args)
	return r.finish(l, p, res, runErr, timedOut, approvalUnknown, time.Since(started))
}

// pending is a call of a run tool that passed every check and has its step and ref, about to run.
type pending struct {
	call  llm.ToolCall
	tool  Tool
	args  json.RawMessage
	idx   int // of its step in run.steps
	order int // of the call in its turn
}

// prepare counts the call, refuses it when the run is closing, the tool is unavailable or the
// arguments do not pass, then gives it a ref and a step. p is nil when the call is refused or
// answered from an earlier step. reply then answers it, and stop is set when the run has to end.
func (r *run) prepare(l *loop, call llm.ToolCall) (p *pending, reply llm.Message, stop *outcome) {
	if reply, stop, refused := r.refuseClosing(l, call); refused {
		return nil, reply, stop
	}
	reply = llm.Message{Role: llm.RoleTool, ToolCallID: call.ID}
	r.toolCalls++
	tool, inRun := r.tools[call.Name]
	if !inRun || !l.allows(call.Name) || call.Name == readResultToolName {
		hint := ""
		if l.hasLoadable() {
			hint = msgLoadableHint
		}
		reply.Text, reply.IsError = fmt.Sprintf(msgNoSuchTool, call.Name, strings.Join(r.available(l), "、"), hint), true
		step := Step{Kind: StepTool, Name: call.Name, Status: StepDenied, Error: "本次运行没有这个工具", Result: reply.Text}
		step.Arguments = r.storableArgs(call.Arguments, &step.Redacted)
		return nil, reply, r.record(l, step)
	}
	if l.waiting(call.Name) {
		reply.Text, reply.IsError = fmt.Sprintf(msgNotLoaded, call.Name, call.Name), true
		step := Step{Kind: StepTool, Name: call.Name, Status: StepError, Error: "工具还没有加载", Result: reply.Text}
		step.Arguments = r.storableArgs(call.Arguments, &step.Redacted)
		return nil, reply, r.record(l, step)
	}
	args := call.Arguments
	if tool.RunWithSteps == nil {
		var refused *llm.Message
		args, refused, stop = r.arguments(l, call, StepTool, tool.Schema)
		if refused != nil {
			return nil, *refused, stop
		}
	}
	r.refs++
	step := Step{Kind: StepTool, Name: call.Name, ParentStepID: l.parent, Ref: fmt.Sprintf("E%d", r.refs)}
	step.Arguments = r.storableArgs(args, &step.Redacted)
	idx, err := r.begin(step, true)
	if err != nil {
		out := r.storeFailed(err)
		return nil, reply, &out
	}
	p = &pending{call: call, tool: tool, args: args, idx: idx}
	if tool.RunWithSteps == nil {
		if reply, stop, reused := r.reuse(l, p); reused {
			return nil, reply, stop
		}
	}
	return p, reply, nil
}

// concurrent reports whether the calls of a turn may run at the same time: there are at least two,
// the engine runs more than one at once, and every one is a read-only tool of the run. Anything
// else (the final tool, a delegation, load_tools, read_result, which may read a result of the same
// turn, a tool not marked read-only) has the whole turn run in order. A name the run does not have
// holds nothing back: it is refused before anything runs.
func (r *run) concurrent(l *loop, calls []llm.ToolCall) bool {
	if r.e.concurrency <= 1 || len(calls) < 2 {
		return false
	}
	for _, call := range calls {
		switch {
		case l.final != nil && call.Name == l.final.Name,
			len(l.specialists) > 0 && call.Name == delegateToolName,
			call.Name == LoadToolsName, call.Name == SearchToolsName, call.Name == readResultToolName:
			return false
		}
		if tool, ok := r.tools[call.Name]; ok && (!tool.ReadOnly || tool.RunWithSteps != nil) {
			return false
		}
	}
	return true
}

// callBatch carries out the read-only calls of one turn at the same time, Engine.concurrency at
// most. Everything that has to be in order is: each call is checked, given its ref and its step in
// the order the model asked, and the replies come back in that order too. Only the running is
// concurrent, and each step is closed (and announced) as its call finishes. A call that fails, times
// out or panics fails alone; when the run is cancelled or out of time every call still running is
// told through its context. stop is the first, in the order of the calls, that ends the run.
// Calls that need turn state wait for every call that sets it before taking a slot.
func (r *run) callBatch(l *loop, calls []llm.ToolCall) (replies []llm.Message, dones []*result, stop *outcome) {
	replies, dones = make([]llm.Message, len(calls)), make([]*result, len(calls))
	var ready []*pending
	for i, call := range calls {
		p, reply, stop := r.prepare(l, call)
		if stop != nil {
			// The record failed before anything ran: the steps begun so far are closed as not carried out.
			for _, p := range ready {
				r.steps[p.idx].Status, r.steps[p.idx].Error = StepError, msgStoreFailed
				_ = r.end(p.idx, true)
			}
			return nil, nil, stop
		}
		if p == nil {
			replies[i] = reply
			continue
		}
		p.order = i
		ready = append(ready, p)
	}

	var setCount int
	var hasNeeds bool
	for _, p := range ready {
		switch p.tool.TurnState {
		case TurnStateSets:
			setCount++
		case TurnStateNeeds:
			hasNeeds = true
		}
	}
	var setsDone chan struct{}
	var sets sync.WaitGroup
	if setCount > 0 && hasNeeds {
		setsDone = make(chan struct{})
		sets.Add(setCount)
		go func() {
			sets.Wait()
			close(setsDone)
		}()
	}

	type ran struct {
		p               *pending
		res             ToolResult
		err             error
		timedOut        bool
		approvalUnknown bool
		took            time.Duration
	}
	finished := make(chan ran, len(ready))
	slots := make(chan struct{}, r.e.concurrency)
	for _, p := range ready {
		go func() {
			if setsDone != nil {
				switch p.tool.TurnState {
				case TurnStateSets:
					defer sets.Done()
				case TurnStateNeeds:
					<-setsDone
				}
			}
			slots <- struct{}{}
			defer func() { <-slots }()
			started := time.Now()
			res, err, timedOut, approvalUnknown := r.execute(p.tool, p.args)
			finished <- ran{p, res, err, timedOut, approvalUnknown, time.Since(started)}
		}()
	}
	stops := make([]*outcome, len(calls))
	// Steps are closed here, one at a time, as their calls come back: only this goroutine writes the
	// record and sends events.
	for range ready {
		f := <-finished
		replies[f.p.order], dones[f.p.order], stops[f.p.order] = r.finish(l, f.p, f.res, f.err, f.timedOut, f.approvalUnknown, f.took)
	}
	for _, s := range stops {
		if s != nil {
			return replies, dones, s
		}
	}
	return replies, dones, nil
}

// finish closes the step of a call that was carried out, from what it returned, and makes the reply
// the model is given. done carries the step's ref and summary for compression; stop is set when the
// run has to end.
func (r *run) finish(l *loop, p *pending, res ToolResult, runErr error, timedOut, approvalUnknown bool, took time.Duration) (reply llm.Message, done *result, stop *outcome) {
	call := p.call
	reply = llm.Message{Role: llm.RoleTool, ToolCallID: call.ID}
	step := &r.steps[p.idx]
	step.DurationMS = took.Milliseconds()

	// Credentials in what the tool returned, its failure message included, are masked here, before
	// the model reads any of it and before the step is stored: every tool goes through here,
	// built-in or external, the first calls made for the run (Prefetch) too.
	if len(res.Presentation) != 0 && runErr == nil {
		masked := r.e.redact(string(res.Presentation), &step.Redacted)
		if !json.Valid([]byte(masked)) {
			runErr = &UserError{Message: "展示数据脱敏后格式无效，请精简查询后重试"}
		} else {
			res.Presentation = json.RawMessage(masked)
		}
	}
	var userErr *UserError
	res.Content = r.e.redact(res.Content, &step.Redacted)
	res.Conclusion = r.e.redact(res.Conclusion, &step.Redacted)
	res.Summary = r.e.redact(res.Summary, &step.Redacted)
	if errors.As(runErr, &userErr) {
		masked := *userErr
		masked.Message = r.e.redact(masked.Message, &step.Redacted)
		runErr = &masked
	}
	// What the tool did not conclude itself it may boil down (Tool.Digest): a conclusion goes the way
	// of one the tool gave, a shorter content is what the model reads with the whole kept to page.
	var digest string
	if runErr == nil && !timedOut && strings.TrimSpace(res.Conclusion) == "" && p.tool.Digest != nil {
		if short, conclusion, ok := p.tool.Digest(res.Content); ok {
			if strings.TrimSpace(conclusion) != "" {
				res.Conclusion = r.e.redact(conclusion, &step.Redacted)
			} else {
				digest = short
			}
		}
	}
	switch {
	case r.callerCtx.Err() != nil:
		stop = &outcome{status: StatusCancelled}
	case r.ctx.Err() != nil:
		r.notice(l, StopMaxDuration)
		stop = &outcome{status: StatusLimit, stop: StopMaxDuration}
	}
	switch {
	case approvalUnknown:
		step.Status, step.Error = StepError, "审批单可能已提交，请在审批中心核对"
		reply.Text, reply.IsError = fmt.Sprintf(msgToolFailed, step.Ref, call.Name, step.Ref, step.Error), true
	case stop != nil && !(p.tool.FilesApproval && runErr == nil):
		step.Status, step.Error = StepError, msgCancelled
		if stop.status == StatusLimit {
			step.Error = msgDurationHit
		}
	case timedOut:
		step.Status = StepError
		step.Error = fmt.Sprintf("工具在 %s 内没有返回", seconds(r.limits.ToolTimeout))
		reply.Text, reply.IsError = fmt.Sprintf(msgToolFailed, step.Ref, call.Name, step.Ref, step.Error+"，结果未知。可以缩小时间窗或范围后重试，或改用其他工具。"), true
	case errors.As(runErr, &userErr):
		message := clean(userErr.Message)
		content, cut := truncate(message, r.limits.MaxResultBytes)
		step.Status, step.Error, step.Truncated = StepError, message, cut
		if utf8.RuneCountInString(message) > 500 {
			step.Error = string([]rune(message)[:500])
		}
		reply.Text, reply.IsError = formatResult(msgToolFailed, step.Ref, call.Name, content, cut, len(message)), true
	case runErr != nil:
		r.e.log.Error("agent tool failed", "run", r.id, "tool", call.Name, "err", r.e.redact(runErr.Error(), new(int)))
		step.Status, step.Error = StepError, "工具内部出错"
		reply.Text, reply.IsError = fmt.Sprintf(msgToolFailed, step.Ref, call.Name, step.Ref, msgInternalToolError), true
	case res.Rejected:
		step.Status, step.Error = StepError, "工具提交未通过校验"
		step.Summary = clean(res.Summary)
		reply.Text, reply.IsError = clean(res.Content), true
		step.Result = clean(r.e.redact(res.RejectedResult, &step.Redacted))
		l.textOnly = res.TextOnly
		if l.textOnly {
			l.fallbackText = cmp.Or(r.e.redact(res.FallbackText, &step.Redacted), "已结束报告生成，但没有可供总结的观测结果。")
		}
	case strings.TrimSpace(res.Conclusion) != "":
		// The tool judged the result: the model gets the sentence, the detail stays readable.
		step.Status, step.Summary, step.Concluded = StepOK, res.Summary, true
		step.Observation = res.Observation
		step.Span = res.Span
		step.Targets = res.Targets
		if detail := clean(res.Content); detail != "" {
			full, cut := truncate(detail, maxFullResult)
			if !res.ArchiveOnly {
				if r.full == nil {
					r.full = map[string]string{}
				}
				r.full[step.Ref] = full
			}
			step.FullResult = full
			step.Truncated = cut
		}
		conclusion, _ := truncate(clean(strings.TrimSpace(res.Conclusion)), r.limits.MaxResultBytes)
		reply.Text = fmt.Sprintf(msgToolConclusion, step.Ref, call.Name, step.Ref, conclusion)
		if step.FullResult != "" && !res.ArchiveOnly {
			reply.Text += fmt.Sprintf(msgConclusionDetail, step.Ref)
		}
		if step.Truncated {
			reply.Text += "（原始结果超过 2 MB，只保存了前 2 MB。）"
		}
	case digest != "":
		// The model reads the digest; the whole pages back like a result too long to give.
		full, cut := truncate(clean(res.Content), maxFullResult)
		if r.full == nil {
			r.full = map[string]string{}
		}
		r.full[step.Ref], step.FullResult = full, full
		step.Status, step.Summary, step.Truncated = StepOK, res.Summary, cut
		step.Observation = res.Observation
		step.Span = res.Span
		step.Targets = res.Targets
		short, _ := truncate(clean(digest), r.limits.MaxResultBytes)
		reply.Text = fmt.Sprintf(msgToolResult, step.Ref, call.Name, step.Ref, short) + fmt.Sprintf(msgDigested, formatBytes(len(full)), step.Ref)
	default:
		content := clean(res.Content)
		step.Status, step.Summary = StepOK, res.Summary
		step.Observation = res.Observation
		step.Span = res.Span
		step.Targets = res.Targets
		if len(content) > r.limits.MaxResultBytes {
			full, cut := truncate(content, maxFullResult)
			if r.full == nil {
				r.full = map[string]string{}
			}
			r.full[step.Ref], step.FullResult = full, full
			budget := r.limits.MaxResultBytes // the note below comes on top, as the old cut notice did
			text, shown, total, mode := head(full, budget)
			var note string
			if shown == 0 {
				text, _ = truncate(content, budget)
				note = fmt.Sprintf("\n\n[结果未给全] 原始结果 %s，这里只给了前 %s。需要其余的，调用 read_result（ref=\"%s\"，offset=0，加 contains 按关键字筛选）；也可以缩小查询范围后重查。",
					formatBytes(len(content)), formatBytes(len(text)), step.Ref)
			} else {
				unit := resultUnit(mode)
				suffix := ""
				if mode == "items" {
					suffix = "，其余字段完整"
				}
				note = fmt.Sprintf("\n\n[结果未给全] 这次结果共 %d %s（%s），这里给了前 %d %s%s。需要其余的，调用 read_result（ref=\"%s\"，offset=%d），可加 contains 按关键字筛选；也可以缩小查询范围后重查。",
					total, unit, formatBytes(len(content)), shown, unit, suffix, step.Ref, shown)
			}
			if cut {
				note += "（原始结果超过 2 MB，只保存了前 2 MB。）"
			}
			content, step.Truncated = text+note, true
		}
		reply.Text = fmt.Sprintf(msgToolResult, step.Ref, call.Name, step.Ref, content)
	}
	if step.Result == "" {
		step.Result = reply.Text
	}
	if p.tool.FilesApproval && !approvalUnknown {
		if step.Status == StepOK {
			step.Approval = ApprovalAwaiting
		} else {
			step.Approval = ApprovalNotFiled
		}
	}
	done = &result{ref: step.Ref, summary: step.Summary}
	if step.Status != StepOK {
		done.summary = "调用失败：" + step.Error
	} else {
		step.Presentation = res.Presentation
		fingerprint := queryFingerprint(call.Name, p.args, res.Content, res.Conclusion)
		l.turnResults = append(l.turnResults, fingerprint)
		if p.tool.ReadOnly {
			if r.queryHashes == nil {
				r.queryHashes = make(map[string]queryResult)
			}
			r.queryHashes[step.Ref] = fingerprint
		}
	}
	if err := r.end(p.idx, true); err != nil && stop == nil {
		out := r.storeFailed(err)
		stop = &out
	}
	if stop == nil && step.Status == StepOK && res.EndRun && l.parent == nil {
		stop = &outcome{status: StatusCompleted}
	}
	return reply, done, stop
}

// formatResult keeps the old truncation wording for user-facing tool failures; only successful
// results are saved for read_result.
func formatResult(format, ref, name, content string, cut bool, original int) string {
	text := fmt.Sprintf(format, ref, name, ref, content)
	if cut {
		text += fmt.Sprintf("\n\n[结果已截断] 原始结果 %s，这里只保留了前 %s。请缩小查询范围（缩短时间窗、增加过滤条件、减少返回条数）后再查，或基于已看到的部分作答并说明数据不完整。",
			formatBytes(original), formatBytes(len(content)))
	}
	return text
}

type panicError struct{ value any }

func (p panicError) Error() string { return fmt.Sprintf("tool panicked: %v", p.value) }

// execute runs a tool under its timeout. It does not wait past the timeout for a tool that ignores
// its context; the call is abandoned and its result dropped when it finally returns.
func (r *run) execute(tool Tool, args json.RawMessage) (ToolResult, error, bool, bool) {
	if err := r.ctx.Err(); err != nil {
		return ToolResult{}, err, false, false // the call never started
	}
	tctx, cancel := context.WithTimeout(r.ctx, r.limits.ToolTimeout)
	defer cancel()
	type answer struct {
		res ToolResult
		err error
	}
	done := make(chan answer, 1)
	var steps []Step
	if tool.RunWithSteps != nil {
		steps = slices.Clone(r.steps)
	}
	go func() {
		defer func() {
			if v := recover(); v != nil {
				done <- answer{err: panicError{v}}
			}
		}()
		ctx := WithRunID(tctx, r.id)
		if tool.RunWithSteps != nil {
			res, err := tool.RunWithSteps(ctx, r.req.User, args, steps)
			done <- answer{res, err}
			return
		}
		res, err := tool.Run(ctx, r.req.User, args)
		done <- answer{res, err}
	}()
	var a answer
	select {
	case a = <-done:
	case <-tctx.Done():
		if !tool.FilesApproval {
			return ToolResult{}, tctx.Err(), errors.Is(tctx.Err(), context.DeadlineExceeded), false
		}
		// A ready receipt takes precedence over cancellation.
		select {
		case a = <-done:
		default:
			return ToolResult{}, tctx.Err(), errors.Is(tctx.Err(), context.DeadlineExceeded), true
		}
	}
	var refusal *UserError
	unknown := tool.FilesApproval && a.err != nil && !errors.As(a.err, &refusal) &&
		(tctx.Err() != nil || errors.Is(a.err, context.Canceled) || errors.Is(a.err, context.DeadlineExceeded))
	return a.res, a.err, errors.Is(tctx.Err(), context.DeadlineExceeded) && a.err != nil, unknown
}

// arguments checks the arguments of a call against schema (see CheckArguments) and returns them as
// the call is to be carried out with. When they do not pass, nothing is carried out: the call is
// recorded as a refused step of the given kind with masked arguments, and refused is the
// reply that tells the model, field by field, what to correct. stop is set when the run has to end.
func (r *run) arguments(l *loop, call llm.ToolCall, kind string, schema json.RawMessage) (args json.RawMessage, refused *llm.Message, stop *outcome) {
	args, problems := CheckArguments(schema, call.Arguments)
	if len(problems) == 0 {
		return args, nil, nil
	}
	received := strings.TrimSpace(string(call.Arguments))
	if received == "" {
		received = "（空）"
	}
	for i := range problems {
		problems[i] = r.e.redact(problems[i], new(int))
	}
	received = r.e.redact(received, new(int))
	received, _ = truncate(clean(received), r.limits.MaxResultBytes)
	reply := llm.Message{Role: llm.RoleTool, ToolCallID: call.ID, IsError: true,
		Text: fmt.Sprintf(msgBadArguments, call.Name, strings.Join(problems, "\n"), received)}
	why := "参数没有通过校验：" + strings.Join(problems, "；")
	if utf8.RuneCountInString(why) > 500 {
		why = string([]rune(why)[:500])
	}
	step := Step{Kind: kind, Name: call.Name, Status: StepError, Error: why, Result: reply.Text}
	step.Arguments = r.storableArgs(call.Arguments, &step.Redacted)
	return nil, &reply, r.record(l, step)
}

// storableArgs masks arguments for the step and quotes text that cannot be kept as JSON.
func (r *run) storableArgs(raw json.RawMessage, n *int) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	masked := r.e.redact(string(raw), n)
	if json.Valid(raw) && json.Valid([]byte(masked)) {
		return json.RawMessage(masked)
	}
	quoted, _ := json.Marshal(clean(masked))
	return quoted
}

// callFinal handles a call of the final tool. final is set when the arguments passed the schema and
// Check; otherwise the reply says why and the model may correct itself, until Limits.MaxFinalRejections
// calls were sent back, or one is sent back with the same arguments as the one sent back before it:
// then the run ends as StopFinalRejected, that call recorded as sent back like the others.
// A checked draft held for an evidence hint (held) is neither accepted nor rejected.
// Submissions are not counted as tool calls.
func (r *run) callFinal(l *loop, call llm.ToolCall) (reply llm.Message, final json.RawMessage, held bool, stop *outcome) {
	// Only tolerate a repeated closing brace on a checked investigation report
	// after evidence was collected. All other malformed submissions stay refused.
	raw := bytes.TrimSpace(call.Arguments)
	if r.req.Kind == KindInvestigation && l.final.Check != nil && len(raw) > 2 &&
		raw[0] == '{' && raw[len(raw)-1] == '}' && !json.Valid(raw) && slices.ContainsFunc(r.steps, Step.Citable) {
		if obj := bytes.TrimSpace(raw[:len(raw)-1]); json.Valid(obj) {
			call.Arguments = obj
		}
	}
	if r.draft != nil {
		call.Arguments = mergeDraft(r.draft, call.Arguments)
	}
	reject := func(args json.RawMessage, stop *outcome) *outcome {
		if stop != nil {
			return stop
		}
		key := sameCall(call.Name, args)
		r.finalRejections++
		if key == r.lastRejected || r.finalRejections >= r.limits.MaxFinalRejections {
			stop = &outcome{status: StatusLimit, stop: StopFinalRejected}
		}
		r.lastRejected = key
		return stop
	}
	args, refused, stop := r.arguments(l, call, StepTool, l.final.Schema)
	if refused != nil {
		var draft map[string]json.RawMessage
		if json.Unmarshal(call.Arguments, &draft) == nil && draft != nil {
			r.draft = call.Arguments
		}
		return *refused, nil, false, reject(call.Arguments, stop)
	}
	reply = llm.Message{Role: llm.RoleTool, ToolCallID: call.ID}
	err := r.check(l.final, args)
	step := Step{Kind: StepTool, Name: call.Name}
	step.Arguments = r.storableArgs(args, &step.Redacted)
	if err != nil {
		r.draft = args
		reply.Text, reply.IsError = fmt.Sprintf("结论未通过校验：%s。请改正后重新调用 %s，只写要改的字段，没写的沿用这一稿。", err.Error(), call.Name), true
		step.Status, step.Error, step.Result = StepError, err.Error(), reply.Text
		return reply, nil, false, reject(args, r.record(l, step))
	}
	r.draft = nil
	if hint := r.evidenceHint(l, args); hint != "" {
		reply.Text, reply.IsError = "结论尚未提交，请结合以下提示再提交完整结论。\n"+hint, true
		return reply, nil, true, nil
	}
	reply.Text = "结论已提交。"
	step.Status, step.Summary, step.Result = StepOK, "提交结论", reply.Text
	if stop := r.record(l, step); stop != nil {
		return reply, nil, false, stop
	}
	return reply, args, false, nil
}

func (r *run) check(f *FinalTool, args json.RawMessage) (err error) {
	if f.Check == nil {
		return nil
	}
	defer func() {
		if v := recover(); v != nil {
			r.e.log.Error("final tool check panicked", "run", r.id, "panic", v)
			err = errors.New("校验时出现内部错误")
		}
	}()
	return f.Check(args, slices.Clone(r.steps))
}

// delegate hands a sub-task to a specialist and returns its conclusion to the coordinator, or its
// partial findings if the run enters the closing turn. The specialist works within the time of the
// run and has no allowance of its own; an answer in text without tool calls is its conclusion.
func (r *run) delegate(l *loop, call llm.ToolCall) (llm.Message, *outcome) {
	r.toolCalls++
	_, schema := delegateSpec(l.specialists)
	args, refused, stop := r.arguments(l, call, StepDelegate, schema)
	if refused != nil {
		return *refused, stop
	}
	reply := llm.Message{Role: llm.RoleTool, ToolCallID: call.ID}
	refuse := func(name, why, toModel string) (llm.Message, *outcome) {
		reply.Text, reply.IsError = toModel, true
		step := Step{Kind: StepDelegate, Name: name, Status: StepError, Error: why, Result: reply.Text}
		step.Arguments = r.storableArgs(call.Arguments, &step.Redacted)
		return reply, r.record(l, step)
	}
	var in struct {
		Specialist string `json:"specialist"`
		Task       string `json:"task"`
	}
	if json.Unmarshal(args, &in) != nil {
		return refuse(delegateToolName, "参数不是合法的 JSON 对象", "delegate_task 的参数不是合法的 JSON 对象，没有执行。")
	}
	var sp *specialist
	for i := range l.specialists {
		if l.specialists[i].Key == in.Specialist {
			sp = &l.specialists[i]
		}
	}
	if sp == nil {
		keys := make([]string, len(l.specialists))
		for i, s := range l.specialists {
			keys[i] = s.Key
		}
		return refuse(delegateToolName, "没有这位专家："+in.Specialist,
			fmt.Sprintf("没有名为 %q 的专家，可选：%s。", in.Specialist, strings.Join(keys, "、")))
	}
	if strings.TrimSpace(in.Task) == "" {
		return refuse(sp.Name, "子任务为空", "子任务不能为空：请写明要查的对象、时间范围和要回答的问题。")
	}

	delegation := Step{Kind: StepDelegate, Name: sp.Name}
	delegation.Arguments = r.storableArgs(args, &delegation.Redacted)
	idx, err := r.begin(delegation, true)
	if err != nil {
		out := r.storeFailed(err)
		return reply, &out
	}
	started := time.Now()
	parent := r.steps[idx].ID
	tools := r.specialistTools[sp.Key]
	var skillNote string
	if len(r.req.RoutedSkills) > 0 && slices.Contains(tools, skillToolName) {
		skillNote = "本次路由技能：" + strings.Join(r.req.RoutedSkills, "、") + "。需要时按名 load_skill。"
	}
	var systemLanguage, taskLanguage string
	if r.req.Kind == KindInvestigation {
		taskLanguage = cmp.Or(r.req.AnswerLanguage, AnswerLanguage(DefaultLanguage))
	} else {
		systemLanguage = AnswerLanguage(DefaultLanguage)
		answerLines := slices.Collect(maps.Values(answerLanguages))
		for section := range strings.SplitSeq(r.req.Instructions, "\n\n") {
			if slices.Contains(answerLines, section) {
				systemLanguage = section
			}
		}
	}
	sub := &loop{
		parent:   &parent,
		label:    sp.Name,
		system:   joinPrompt(promptRules, sp.Prompt, promptSpecialistTail, systemLanguage),
		messages: []llm.Message{{Role: llm.RoleUser, Text: joinPrompt(in.Task, r.req.DelegateBrief, skillNote, taskLanguage, promptNow(r.e.now()))}},
		tools:    tools,
	}
	out := r.loop(sub)
	step := &r.steps[idx]
	step.DurationMS = time.Since(started).Milliseconds()

	switch {
	case out.status == StatusCancelled:
		step.Status, step.Error = StepError, msgCancelled
		stop = &outcome{status: StatusCancelled}
	case out.status == StatusFailed && out.errReason.Code != ErrorNoAnswer:
		// A specialist that says nothing has no conclusion (below); any other failure ends the run.
		step.Status, step.Error = StepError, out.err
		stop = &outcome{status: StatusFailed, stop: out.stop, err: out.err, errReason: out.errReason}
	case out.stop == StopMaxDuration:
		// The time is shared: the run ends here, with what the coordinator has so far.
		step.Status, step.Error = StepError, msgDurationHit
		stop = &outcome{status: StatusLimit, stop: StopMaxDuration}
	default:
		text := strings.TrimSpace(out.text)
		step.Status = StepOK
		if out.closed {
			reply.Text = fmt.Sprintf(msgPartialFindings, sp.Name) + r.partialFindings(parent, text)
			step.Summary = firstLine(reply.Text)
		} else {
			if text == "" || out.errReason.Code == ErrorNoAnswer {
				// Text of an earlier turn is not a conclusion.
				text = msgNoConclusion
			}
			if out.stop == StopMaxTokens {
				text += "\n\n（注意：专家的回答达到长度上限被截断。）"
			}
			step.Summary = firstLine(text)
			reply.Text = fmt.Sprintf("%s 的结论（其中的引用号对应它取得的依据，可直接引用）：\n%s", sp.Name, text)
		}
	}
	step.Result = reply.Text
	if err := r.end(idx, true); err != nil && stop == nil {
		out := r.storeFailed(err)
		stop = &out
	}
	return reply, stop
}

// msgNoConclusion is handed to the coordinator for a specialist that ended without a word.
const msgNoConclusion = "专家没有给出结论。"

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	line = strings.TrimLeft(line, "#*- ")
	if utf8.RuneCountInString(line) > 80 {
		line = string([]rune(line)[:80]) + "…"
	}
	return line
}

// begin records a step that has started. It returns the index of the step in r.steps.
func (r *run) begin(s Step, announce bool) (int, error) {
	s.RunID = r.id
	s.Seq = len(r.steps) + 1
	s.Status = StepRunning
	s.StartedAt = r.e.now()
	if err := r.e.insertStep(r.callerCtx, &s); err != nil {
		return 0, err
	}
	r.steps = append(r.steps, s)
	if announce {
		r.emitStep(EventStepStart, s)
	}
	return len(r.steps) - 1, nil
}

// end records how a step ended.
func (r *run) end(idx int, announce bool) error {
	s := r.steps[idx]
	err := r.e.updateStep(r.callerCtx, s)
	if err != nil && s.Kind == StepTool && s.Name == DisplayToolName && s.Status == StepOK {
		// Close the running row, without broadcasting an unrecorded panel or
		// misreporting the outcome of other tools that may have side effects.
		s.Status, s.Error, s.ErrorCode = StepError, msgStoreFailed, "store_failed"
		s.Presentation, s.Arguments = nil, nil
		s.Summary, s.Result, s.FullResult = "", "", ""
		r.steps[idx] = s
	}
	if announce {
		r.emitStep(EventStepEnd, s)
	}
	return err
}

// record stores a step that ended as soon as it began (a refused call). It returns a stop when
// the record could not be written.
func (r *run) record(l *loop, s Step) *outcome {
	status, errText, summary, result := s.Status, s.Error, s.Summary, s.Result
	s.ParentStepID = l.parent
	idx, err := r.begin(s, true)
	if err != nil {
		out := r.storeFailed(err)
		return &out
	}
	step := &r.steps[idx]
	step.Status, step.Error, step.Summary, step.Result = status, errText, summary, result
	if err := r.end(idx, true); err != nil {
		out := r.storeFailed(err)
		return &out
	}
	return nil
}

func (r *run) storeFailed(err error) outcome {
	r.e.log.Error("agent run record failed", "run", r.id, "err", err)
	return outcome{status: StatusFailed, err: msgStoreFailed, errReason: llm.Reason{Code: "store_failed"}}
}

// Only a live console coordinator may preview a display. Keep interleaved
// calls separate and start fresh on every model attempt. The raw prefix
// never enters an event, the audit record, or the next model turn.
func (r *run) displayInput(l *loop) func(int, string, string) {
	tool := r.tools[DisplayToolName]
	if r.req.Kind != KindChat || r.req.OnEvent == nil || l.parent != nil || r.closing ||
		!l.allows(DisplayToolName) || l.waiting(DisplayToolName) || tool.Preview == nil {
		return nil
	}
	var previous string
	call, offset := -1, 0
	return func(index int, name, prefix string) {
		if name != DisplayToolName || (call != -1 && call != index) || len(prefix) <= offset {
			return
		}
		call = index
		delta := prefix[offset:]
		offset = len(prefix)
		// A closed table row is an array. Before the first paint a field
		// boundary can also provide the type of the surface being built.
		// Avoid rescanning a large leading data model at every comma.
		if !strings.ContainsAny(delta, "}]") && !(previous == "" && len(prefix) <= 512 && strings.Contains(delta, ",")) {
			return
		}
		panel := tool.Preview(prefix, r.steps)
		if len(panel) == 0 || string(panel) == previous {
			return
		}
		var masked int
		raw := r.e.redact(string(panel), &masked)
		if masked != 0 || !json.Valid([]byte(raw)) {
			return
		}
		previous = raw
		r.emit(Event{Type: EventUIPreview, Preview: json.RawMessage(raw)})
	}
}

func (r *run) emit(ev Event) {
	if r.req.OnEvent != nil {
		r.req.OnEvent(ev)
	}
}

func (r *run) emitStep(kind string, s Step) {
	r.emit(Event{Type: kind, Step: &s})
}

// notice tells the viewer once per agent and reason why it stopped short of a normal end.
func (r *run) notice(l *loop, reason string) {
	key := l.label + "/" + reason
	if r.notified[key] {
		return
	}
	r.notified[key] = true
	var message string
	switch reason {
	case StopBudget:
		message = "调查的 token 预算已用完，已停止运行并保留已取得的证据。"
	case StopMaxTurns:
		message = "已达到调查轮数上限，已停止运行并保留已取得的证据。"
	case StopMaxDuration:
		message = fmt.Sprintf("已达到总时长上限（%s），运行已停止，已取得的步骤保留。", humanDuration(r.limits.MaxDuration))
	case StopMaxTokens:
		message = "模型的回答达到长度上限被截断，内容可能不完整。"
	case StopNoFinalAnswer:
		message = "模型没有按要求提交结构化结论，只给出了文字回答。"
	}
	if l.parent != nil {
		if reason == StopMaxDuration {
			// The deadline is shared: one notice for the run, whoever hit it first.
			if r.notified["协调者/"+reason] {
				return
			}
			r.notified["协调者/"+reason] = true
		} else {
			message = l.label + "：" + message
		}
	}
	r.emit(Event{Type: EventNotice, Message: message})
}
