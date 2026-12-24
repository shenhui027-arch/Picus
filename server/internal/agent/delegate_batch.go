package agent

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"picus/internal/llm"
)

type batchKind uint8

const (
	batchTool batchKind = iota
	batchReadResult
	batchDelegate
)

type batchItem struct {
	kind       batchKind
	order      int
	idx        int
	call       llm.ToolCall
	pending    *pending
	readRef    string
	readOffset int
	readFilter string
	readFull   string
	readArgs   json.RawMessage
	readExists bool
	readSaved  bool
	specialist *specialist
	subLoop    *loop
	parentID   int64
}

type batchShared struct {
	mu      sync.Mutex
	seq     int
	refs    int
	eventMu sync.Mutex
}

func (b *batchShared) next(needRef bool) (seq int, ref string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seq++
	if needRef {
		b.refs++
		ref = fmt.Sprintf("E%d", b.refs)
	}
	return b.seq, ref
}

var activeSubRuns sync.Map // *run -> *batchShared

func batchState(r *run) *batchShared {
	v, ok := activeSubRuns.Load(r)
	if !ok {
		return nil
	}
	return v.(*batchShared)
}

// delegateReadOnly reports whether a delegate_task call only uses read-only tools.
// Invalid arguments or unknown specialists return true so prepareDelegate refuses them synchronously.
func (r *run) delegateReadOnly(l *loop, call llm.ToolCall) bool {
	var in struct {
		Specialist string `json:"specialist"`
	}
	if json.Unmarshal(call.Arguments, &in) != nil {
		return true
	}
	var sp *specialist
	for i := range l.specialists {
		if l.specialists[i].Key == in.Specialist {
			sp = &l.specialists[i]
			break
		}
	}
	if sp == nil {
		return true
	}
	for _, name := range r.specialistTools[sp.Key] {
		tool, ok := r.tools[name]
		if !ok || !tool.ReadOnly || tool.RunWithSteps != nil {
			return false
		}
	}
	return true
}

func (r *run) prepareReadResult(l *loop, call llm.ToolCall) (*batchItem, llm.Message, *outcome) {
	reply := llm.Message{Role: llm.RoleTool, ToolCallID: call.ID}
	r.toolCalls++
	var in struct {
		Ref      string `json:"ref"`
		Offset   int    `json:"offset"`
		Contains string `json:"contains"`
	}
	args, refused, stop := r.arguments(l, call, StepTool, readResultSpec().Schema)
	if refused != nil {
		return nil, *refused, stop
	}
	if json.Unmarshal(args, &in) != nil {
		reply.Text, reply.IsError = fmt.Sprintf("调用 %s 的参数有误，没有执行：offset 应为不小于 0 的整数。", call.Name), true
		step := Step{Kind: StepTool, Name: call.Name, Status: StepError, Error: "参数有误", Result: reply.Text}
		step.Arguments = r.storableArgs(call.Arguments, &step.Redacted)
		return nil, reply, r.record(l, step)
	}
	r.refs++
	reading := Step{Kind: StepTool, Name: readResultToolName, ParentStepID: l.parent, Ref: fmt.Sprintf("E%d", r.refs)}
	reading.Arguments = r.storableArgs(args, &reading.Redacted)
	idx, err := r.begin(reading, true)
	if err != nil {
		out := r.storeFailed(err)
		return nil, reply, &out
	}
	exists := false
	for _, s := range r.steps[:idx] {
		if s.Kind == StepTool && s.Ref != "" && s.Ref == in.Ref {
			exists = true
			break
		}
	}
	full, saved := r.full[in.Ref]
	return &batchItem{
		kind: batchReadResult, idx: idx, call: call,
		readRef: in.Ref, readOffset: in.Offset, readFilter: in.Contains,
		readFull: full, readArgs: args, readExists: exists, readSaved: saved,
	}, reply, nil
}

func (r *run) finishReadResult(l *loop, item *batchItem, content, summary string, took time.Duration) (llm.Message, *result, *outcome) {
	reply := llm.Message{Role: llm.RoleTool, ToolCallID: item.call.ID}
	step := &r.steps[item.idx]
	switch {
	case !item.readExists:
		step.Status, step.Error = StepError, fmt.Sprintf("本次运行里没有引用号为 %s 的工具调用。", item.readRef)
	case !item.readSaved:
		step.Status, step.Error = StepError, fmt.Sprintf("%s 的结果已经完整给出，没有更多内容可取。", item.readRef)
	default:
		l.turnResults = append(l.turnResults, queryFingerprint(item.call.Name, item.readArgs, content, ""))
		step.Status, step.Summary = StepOK, summary
		reply.Text = fmt.Sprintf(msgToolResult, step.Ref, item.call.Name, step.Ref, content)
	}
	done := &result{ref: step.Ref, summary: step.Summary}
	if step.Status != StepOK {
		reply.Text, reply.IsError = fmt.Sprintf(msgToolFailed, step.Ref, item.call.Name, step.Ref, step.Error), true
		done.summary = "调用失败：" + step.Error
	}
	step.Result = reply.Text
	step.DurationMS = took.Milliseconds()
	var stop *outcome
	if err := r.end(item.idx, true); err != nil {
		out := r.storeFailed(err)
		stop = &out
	}
	return reply, done, stop
}

func (r *run) newSubRun(baseSteps []Step, baseFull map[string]string, baseHashes map[string]queryResult, baseInput, baseTurns int, shared *batchShared, origOnEvent func(Event)) *run {
	reqCopy := r.req
	if origOnEvent != nil {
		reqCopy.OnEvent = func(ev Event) {
			shared.eventMu.Lock()
			defer shared.eventMu.Unlock()
			origOnEvent(ev)
		}
	}
	sub := &run{
		e: r.e, req: reqCopy, limits: r.limits, id: r.id,
		callerCtx: r.callerCtx, ctx: r.ctx,
		tools: r.tools, specialistTools: r.specialistTools,
		full: maps.Clone(baseFull), queryHashes: maps.Clone(baseHashes),
		steps: slices.Clone(baseSteps), refs: shared.refs,
		turns: baseTurns, started: r.started,
		closing: r.closing, steerDeadline: r.steerDeadline, closingTurn: r.closingTurn,
		usage:    usageTotal{Usage: llm.Usage{InputTokens: baseInput}},
		notified: maps.Clone(r.notified),
	}
	if sub.full == nil {
		sub.full = map[string]string{}
	}
	if sub.queryHashes == nil {
		sub.queryHashes = map[string]queryResult{}
	}
	if sub.notified == nil {
		sub.notified = map[string]bool{}
	}
	return sub
}

func (r *run) mergeSubRuns(subs []*run, baseStepsLen, baseInput, baseTurns int, shared *batchShared) {
	var extraSteps []Step
	for _, sub := range subs {
		if len(sub.steps) > baseStepsLen {
			extraSteps = append(extraSteps, sub.steps[baseStepsLen:]...)
		}
		for k, v := range sub.full {
			if _, exists := r.full[k]; !exists {
				if r.full == nil {
					r.full = map[string]string{}
				}
				r.full[k] = v
			}
		}
		for k, v := range sub.queryHashes {
			if _, exists := r.queryHashes[k]; !exists {
				if r.queryHashes == nil {
					r.queryHashes = map[string]queryResult{}
				}
				r.queryHashes[k] = v
			}
		}
		r.turns += sub.turns - baseTurns
		r.toolCalls += sub.toolCalls
		delta := sub.usage.Usage
		delta.InputTokens -= baseInput
		if delta.InputTokens > 0 || delta.OutputTokens > 0 || delta.CacheRead != nil || delta.CacheWrite != nil || delta.Thinking != nil {
			addUsage(&r.usage, delta)
		}
		r.usage.cacheReadIncomplete = r.usage.cacheReadIncomplete || sub.usage.cacheReadIncomplete
		if sub.closing {
			r.closing = true
		}
		if sub.closingTurn > 0 && (r.closingTurn == 0 || sub.closingTurn < r.closingTurn) {
			r.closingTurn = sub.closingTurn
		}
		for k, v := range sub.notified {
			if v {
				r.notified[k] = true
			}
		}
	}
	slices.SortFunc(extraSteps, func(a, b Step) int { return cmp.Compare(a.Seq, b.Seq) })
	r.steps = append(r.steps, extraSteps...)
	r.refs = shared.refs
}

func (r *run) prepareBatch(l *loop, calls []llm.ToolCall) (ready []*batchItem, replies []llm.Message, hasDelegates bool, stop *outcome) {
	replies = make([]llm.Message, len(calls))
	abort := func(s *outcome) ([]*batchItem, []llm.Message, bool, *outcome) {
		for _, item := range ready {
			r.steps[item.idx].Status, r.steps[item.idx].Error = StepError, msgStoreFailed
			_ = r.end(item.idx, true)
		}
		return nil, nil, false, s
	}
	for i, call := range calls {
		switch {
		case call.Name == readResultToolName && r.canReadResult(l):
			item, reply, s := r.prepareReadResult(l, call)
			if s != nil {
				return abort(s)
			}
			if item == nil {
				replies[i] = reply
				continue
			}
			item.order = i
			ready = append(ready, item)
		case len(l.specialists) > 0 && call.Name == delegateToolName:
			item, reply, s := r.prepareDelegate(l, call)
			if s != nil {
				return abort(s)
			}
			if item == nil {
				replies[i] = reply
				continue
			}
			item.order = i
			hasDelegates = true
			ready = append(ready, item)
		default:
			p, reply, s := r.prepare(l, call)
			if s != nil {
				return abort(s)
			}
			if p == nil {
				replies[i] = reply
				continue
			}
			p.order = i
			ready = append(ready, &batchItem{kind: batchTool, order: i, idx: p.idx, call: call, pending: p})
		}
	}
	return ready, replies, hasDelegates, nil
}

// callBatch carries out the read-only calls of one turn at the same time, Engine.concurrency at
// most. Regular read-only tools, read_result calls, and read-only delegate_task sub-loops can
// share a batch while preserving deterministic result ordering matching calls.
func (r *run) callBatch(l *loop, calls []llm.ToolCall) (replies []llm.Message, dones []*result, stop *outcome) {
	ready, replies, hasDelegates, stop := r.prepareBatch(l, calls)
	if stop != nil {
		return nil, nil, stop
	}
	dones = make([]*result, len(calls))

	var setCount int
	var hasNeeds bool
	for _, item := range ready {
		if item.kind != batchTool {
			continue
		}
		switch item.pending.tool.TurnState {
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

	var (
		shared      *batchShared
		baseSteps   []Step
		baseFull    map[string]string
		baseHashes  map[string]queryResult
		baseInput   int
		baseTurns   int
		origOnEvent func(Event)
	)
	if hasDelegates {
		shared = &batchShared{seq: len(r.steps), refs: r.refs}
		baseSteps = slices.Clone(r.steps)
		baseFull = maps.Clone(r.full)
		baseHashes = maps.Clone(r.queryHashes)
		baseInput = r.usage.InputTokens
		baseTurns = r.turns
		origOnEvent = r.req.OnEvent
		if origOnEvent != nil {
			r.req.OnEvent = func(ev Event) {
				shared.eventMu.Lock()
				defer shared.eventMu.Unlock()
				origOnEvent(ev)
			}
			defer func() { r.req.OnEvent = origOnEvent }()
		}
	}

	type ran struct {
		item            *batchItem
		res             ToolResult
		err             error
		timedOut        bool
		approvalUnknown bool
		readContent     string
		readSummary     string
		delegateOut     outcome
		subRun          *run
		took            time.Duration
	}
	finished := make(chan ran, len(ready))
	slots := make(chan struct{}, r.e.concurrency)
	for _, item := range ready {
		go func() {
			if setsDone != nil && item.kind == batchTool {
				switch item.pending.tool.TurnState {
				case TurnStateSets:
					defer sets.Done()
				case TurnStateNeeds:
					<-setsDone
				}
			}
			slots <- struct{}{}
			defer func() { <-slots }()
			started := time.Now()
			switch item.kind {
			case batchReadResult:
				var content, summary string
				if item.readExists && item.readSaved {
					content, summary = page(item.readFull, item.readRef, item.readOffset, item.readFilter, readResultBytes, r.limits.MaxResultBytes)
				}
				finished <- ran{item: item, readContent: content, readSummary: summary, took: time.Since(started)}
			case batchDelegate:
				sub := r.newSubRun(baseSteps, baseFull, baseHashes, baseInput, baseTurns, shared, origOnEvent)
				activeSubRuns.Store(sub, shared)
				out := sub.loop(item.subLoop)
				activeSubRuns.Delete(sub)
				finished <- ran{item: item, delegateOut: out, subRun: sub, took: time.Since(started)}
			default:
				res, err, timedOut, approvalUnknown := r.execute(item.pending.tool, item.pending.args)
				finished <- ran{item: item, res: res, err: err, timedOut: timedOut, approvalUnknown: approvalUnknown, took: time.Since(started)}
			}
		}()
	}

	stops := make([]*outcome, len(calls))
	var completedSubs []*run
	for range ready {
		f := <-finished
		switch f.item.kind {
		case batchReadResult:
			replies[f.item.order], dones[f.item.order], stops[f.item.order] = r.finishReadResult(l, f.item, f.readContent, f.readSummary, f.took)
		case batchDelegate:
			replies[f.item.order], stops[f.item.order] = r.finishDelegate(f.item, f.delegateOut, f.took, f.subRun)
			completedSubs = append(completedSubs, f.subRun)
		default:
			replies[f.item.order], dones[f.item.order], stops[f.item.order] = r.finish(l, f.item.pending, f.res, f.err, f.timedOut, f.approvalUnknown, f.took)
		}
	}
	if hasDelegates {
		r.mergeSubRuns(completedSubs, len(baseSteps), baseInput, baseTurns, shared)
	}
	for _, s := range stops {
		if s != nil {
			return replies, dones, s
		}
	}
	return replies, dones, nil
}
