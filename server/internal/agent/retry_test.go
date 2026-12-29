package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"picus/internal/llm"
)

// noWait records the waits of the engine instead of sleeping them.
func noWait(e *Engine) *[]time.Duration {
	var mu sync.Mutex
	waits := &[]time.Duration{}
	e.wait = func(ctx context.Context, d time.Duration) bool {
		mu.Lock()
		*waits = append(*waits, d)
		mu.Unlock()
		return ctx.Err() == nil
	}
	return waits
}

func fail(err error) turn {
	return func(llm.Request) (llm.Response, error) { return llm.Response{}, err }
}

func TestRetryPassingFailure(t *testing.T) {
	e := newEngine(t)
	waits := noWait(e)
	model := script(fail(&llm.Error{Status: 503}), fail(&llm.Error{Status: 429, RetryAfter: 5 * time.Second}), say("好了。"))
	var events []Event
	res := mustRun(t, e, context.Background(), Request{Model: model, OnEvent: func(ev Event) { events = append(events, ev) }})
	if res.Status != StatusCompleted || res.Text != "好了。" || model.calls() != 3 {
		t.Fatalf("result %+v after %d calls", res, model.calls())
	}
	if len(*waits) != 2 || (*waits)[0] < 900*time.Millisecond || (*waits)[0] > 1100*time.Millisecond || (*waits)[1] != 5*time.Second {
		t.Fatalf("waits %v", *waits)
	}
	var retries []Retry
	for _, ev := range events {
		if ev.Type == EventRetry {
			retries = append(retries, *ev.Retry)
		}
	}
	if len(retries) != 2 || retries[1].Attempt != 2 || retries[1].Max != maxRetries || retries[0].Empty || retries[1].Empty {
		t.Fatalf("retry events %+v", retries)
	}
	// The model step keeps how many times it was sent again, for the console to word.
	got := steps(t, e, res.RunID)
	if len(got) != 1 || got[0].Status != StepOK || got[0].Retries != 2 || !strings.Contains(got[0].Summary, "模型暂时不可用，重试了 2 次") {
		t.Fatalf("steps %+v", got)
	}
}

func TestRetryGivesUp(t *testing.T) {
	e := newEngine(t)
	noWait(e)
	turns := make([]turn, maxRetries+2)
	for i := range turns {
		turns[i] = fail(&llm.Error{Status: 500})
	}
	model := script(turns...)
	res := mustRun(t, e, context.Background(), Request{Model: model})
	if res.Status != StatusFailed || model.calls() != maxRetries+1 || !strings.Contains(res.Error, "已重试 4 次") || res.ErrorReason.Code != "llm.server_error" {
		t.Fatalf("result %+v after %d calls", res, model.calls())
	}
	// The screen words the failure from its code and params, so the retries are among them, beside
	// what the code itself says.
	reason, _ := llm.Explain(&llm.Error{Status: 500})
	for k, v := range reason.Params {
		if res.ErrorReason.Params[k] != v {
			t.Fatalf("params %v lost %s of %v", res.ErrorReason.Params, k, reason.Params)
		}
	}
	if res.ErrorReason.Params[ParamRetries] != maxRetries || res.ErrorReason.Params[ParamRetryAfter] != nil {
		t.Fatalf("params %v", res.ErrorReason.Params)
	}
}

func TestNoRetry(t *testing.T) {
	for name, err := range map[string]error{
		"fatal":           &llm.Error{Status: 401},
		"wait too long":   &llm.Error{Status: 429, RetryAfter: time.Minute},
		"overflow, empty": &llm.Error{Status: 400, Detail: "maximum context length is 8192 tokens"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEngine(t)
			waits := noWait(e)
			model := script(fail(err), say("不该到这里。"))
			res := mustRun(t, e, context.Background(), Request{Model: model})
			if res.Status != StatusFailed || model.calls() != 1 || len(*waits) != 0 {
				t.Fatalf("result %+v after %d calls, waits %v", res, model.calls(), *waits)
			}
			params := res.ErrorReason.Params
			if name == "wait too long" && (!strings.Contains(res.Error, "（服务端要求等待 1 分钟后再试，超过了最多等待的 30 秒，没有再试）") ||
				params[ParamRetryAfter] != int64(60) || params[ParamRetryCap] != int64(30) || params[ParamRetries] != nil) {
				t.Fatalf("error %q, params %v", res.Error, params)
			}
			if name == "fatal" && (params[ParamRetries] != nil || params[ParamRetryAfter] != nil) {
				t.Fatalf("params %v", params)
			}
		})
	}
}

func TestEmptyAnswerRetried(t *testing.T) {
	e := newEngine(t)
	noWait(e)
	empty := func(llm.Request) (llm.Response, error) { return llm.Response{StopReason: llm.StopEnd}, nil }
	model := script(empty, say("有内容了。"))
	var events []Event
	res := mustRun(t, e, context.Background(), Request{Model: model, OnEvent: func(ev Event) { events = append(events, ev) }})
	if res.Status != StatusCompleted || res.Text != "有内容了。" || model.calls() != 2 {
		t.Fatalf("result %+v after %d calls", res, model.calls())
	}
	// Nothing failed: the model gave no answer, and the retry and the step say that.
	var retry *Event
	for i := range events {
		if events[i].Type == EventRetry {
			retry = &events[i]
		}
	}
	if retry == nil || !retry.Retry.Empty || !strings.HasPrefix(retry.Message, "模型没有给出回答，1 秒后第 1 次重试") {
		t.Fatalf("retry event %+v", retry)
	}
	got := steps(t, e, res.RunID)
	if len(got) != 1 || got[0].Retries != 1 || got[0].Summary != "模型没有给出回答，重试了 1 次" {
		t.Fatalf("steps %+v", got)
	}
}

func TestModelStepRecordsUsageAcrossRetries(t *testing.T) {
	e := newEngine(t)
	noWait(e)
	ctx := context.Background()
	model := script(
		func(llm.Request) (llm.Response, error) {
			return llm.Response{StopReason: llm.StopEnd, StopReasonRaw: "end_turn",
				Usage: llm.Usage{InputTokens: 100, CacheRead: intPtr(40)}}, nil
		},
		func(llm.Request) (llm.Response, error) {
			return llm.Response{Text: "有内容了。", StopReason: llm.StopEnd, StopReasonRaw: "stop_sequence",
				Usage: llm.Usage{InputTokens: 200, OutputTokens: 10, CacheRead: intPtr(150)}}, nil
		},
	)
	res := mustRun(t, e, ctx, Request{Model: model})
	if res.Status != StatusCompleted || res.Usage.InputTokens != 300 || res.Usage.CacheRead == nil || *res.Usage.CacheRead != 190 || res.ContextTokens != 200 {
		t.Fatalf("result %+v", res)
	}
	var in, cache int
	if err := testPool.QueryRow(ctx,
		`SELECT input_tokens, cache_read_tokens FROM agent_runs WHERE id = $1`, res.RunID).Scan(&in, &cache); err != nil {
		t.Fatal(err)
	}
	if in != 300 || cache != 190 {
		t.Fatalf("run input tokens %d, cached %d", in, cache)
	}
	got := steps(t, e, res.RunID)
	if len(got) != 1 || got[0].Kind != StepModel || got[0].Status != StepOK || got[0].Retries != 1 {
		t.Fatalf("steps %+v", got)
	}
	u := got[0].Usage
	if u == nil || u.InputTokens == nil || *u.InputTokens != 300 || u.OutputTokens == nil || *u.OutputTokens != 10 ||
		u.CacheReadTokens == nil || *u.CacheReadTokens != 190 || u.StopReason == nil || *u.StopReason != llm.StopEnd ||
		u.StopReasonRaw == nil || *u.StopReasonRaw != "stop_sequence" {
		t.Fatalf("step usage %+v", u)
	}
	var total int
	if err := testPool.QueryRow(ctx,
		`SELECT sum(input_tokens) FROM agent_steps WHERE run_id = $1`, res.RunID).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total != 300 {
		t.Fatalf("steps sum to %d input tokens, want 300", total)
	}
}

func TestCacheReadCoverageAcrossRetriesAndTurns(t *testing.T) {
	for _, mode := range []string{"retry", "turns"} {
		for _, tc := range []struct {
			name          string
			first, second *int
			want          int
		}{
			{"missing", nil, intPtr(50), 50},
			{"complete", intPtr(0), intPtr(50), 50},
			{"zero", intPtr(0), intPtr(0), 0},
		} {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				e := NewMemory(nil)
				noWait(e)
				cache := func(read *int) llm.Usage { return llm.Usage{InputTokens: 100, CacheRead: read} }
				first := func(req llm.Request) (llm.Response, error) {
					if mode == "retry" {
						return llm.Response{StopReason: llm.StopEnd, Usage: cache(tc.first)}, nil
					}
					resp, err := use("", call("probe", "{}"))(req)
					resp.Usage = cache(tc.first)
					return resp, err
				}
				second := func(llm.Request) (llm.Response, error) {
					return llm.Response{Text: "done", StopReason: llm.StopEnd, Usage: cache(tc.second)}, nil
				}
				res := mustRun(t, e, context.Background(), Request{Model: script(first, second),
					Tools: []Tool{tool("probe", "viewer", nil, "ok")}})
				if res.Status != StatusCompleted || res.Usage.InputTokens != 200 || res.Usage.CacheRead == nil ||
					*res.Usage.CacheRead != tc.want || res.cacheReadComplete != (tc.first != nil) {
					t.Fatalf("usage %+v; cache read complete=%t", res.Usage, res.cacheReadComplete)
				}
				got := steps(t, e, res.RunID)
				firstUsage := got[0].Usage
				if firstUsage == nil || firstUsage.cacheReadComplete != (tc.first != nil) ||
					(mode == "retry" && (got[0].Retries != 1 || firstUsage.InputTokens == nil || *firstUsage.InputTokens != 200)) {
					t.Fatalf("first model step: %+v", got[0])
				}
			})
		}
	}
}

func TestMarkInterruptedRecoversUsageAcrossRetries(t *testing.T) {
	e := newEngine(t)
	noWait(e)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	runCtx, cancelRun := context.WithCancel(context.Background())
	var runID int64
	blocked := make(chan struct{})
	model := script(
		func(llm.Request) (llm.Response, error) {
			return llm.Response{StopReason: llm.StopEnd, Usage: llm.Usage{InputTokens: 100}}, nil
		},
		func(llm.Request) (llm.Response, error) {
			return llm.Response{ToolCalls: []llm.ToolCall{call("query_devices", `{}`)}, StopReason: llm.StopToolUse,
				Usage: llm.Usage{InputTokens: 200}}, nil
		},
		func(llm.Request) (llm.Response, error) {
			close(blocked)
			<-runCtx.Done()
			return llm.Response{}, runCtx.Err()
		},
	)
	req := Request{Kind: KindChat, User: viewer, History: history("看看主机状态"), Model: model, ModelName: "fake",
		Tools:   []Tool{tool("query_devices", "viewer", nil, `{"hosts":3}`)},
		OnStart: func(id int64) { runID = id }}
	done := make(chan struct{})
	var runErr error
	go func() {
		defer close(done)
		_, runErr = e.Run(runCtx, req)
	}()
	defer func() {
		cancelRun()
		<-done
	}()
	select {
	case <-blocked:
	case <-done:
		t.Fatalf("run returned before the third model call: %v", runErr)
	case <-ctx.Done():
		t.Fatal("third model call did not start")
	}
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		var saved bool
		if err := testPool.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM agent_steps WHERE run_id = $1 AND seq = 1 AND kind = 'model' AND status = 'ok')`, runID).Scan(&saved); err != nil {
			t.Fatal(err)
		}
		if saved {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("first model step was not recorded")
		case <-ticker.C:
		}
	}
	// Read the startup recovery result while the third call is still blocked.
	if err := e.MarkInterrupted(ctx); err != nil {
		t.Fatal(err)
	}
	var in int
	var status, stop string
	if err := testPool.QueryRow(ctx,
		`SELECT input_tokens, status, stop_reason FROM agent_runs WHERE id = $1`, runID).Scan(&in, &status, &stop); err != nil {
		t.Fatal(err)
	}
	if in != 300 || status != StatusFailed || stop != StopInterrupted {
		t.Fatalf("interrupted run input tokens %d, status %s, stop reason %s", in, status, stop)
	}
}

// A duration is joined to the Chinese word after it without a space, whichever unit it ends in.
func TestHumanDurationJoinsWithoutSpace(t *testing.T) {
	for d, want := range map[time.Duration]string{2 * time.Minute: "2 分钟后", 30 * time.Second: "30 秒后", 500 * time.Millisecond: "500 毫秒后", 90 * time.Second: "90 秒后"} {
		if got := humanDuration(d) + "后"; got != want {
			t.Errorf("%v: %q, want %q", d, got, want)
		}
	}
}

func TestOverflowCompressesOnce(t *testing.T) {
	e := newEngine(t)
	waits := noWait(e)
	overflow := fail(&llm.Error{Status: 400, Code: "context_length_exceeded"})
	turns := []turn{}
	for i := 0; i <= keepRecentResults; i++ {
		turns = append(turns, use("", call("query_logs", `{"n":`+string(rune('0'+i))+`}`)))
	}
	turns = append(turns, overflow, overflow)
	model := script(turns...)
	res := mustRun(t, e, context.Background(), Request{Model: model, Tools: []Tool{tool("query_logs", "viewer", nil, strings.Repeat("日志", 100))}})
	if res.Status != StatusFailed || res.ErrorReason.Code != "llm.context_too_long" || len(*waits) != 0 {
		t.Fatalf("result %+v, waits %v", res, *waits)
	}
	n := model.calls()
	if n != keepRecentResults+3 {
		t.Fatalf("%d calls", n)
	}
	before, after := model.request(t, n-2), model.request(t, n-1)
	if strings.Contains(before.Messages[2].Text, "已省略") || !strings.Contains(after.Messages[2].Text, "已省略") {
		t.Fatalf("oldest result before %q, after %q", before.Messages[2].Text, after.Messages[2].Text)
	}
}

func TestSpentInputBudgetPreventsEmptyAnswerRetry(t *testing.T) {
	e := NewMemory(nil)
	waits := noWait(e)
	model := script(func(llm.Request) (llm.Response, error) {
		return llm.Response{Usage: llm.Usage{InputTokens: 1030}}, nil
	}, say("unexpected retry"))
	var checked [][]Step
	res := mustRun(t, e, t.Context(), Request{Model: model, Final: reportTool(&checked), Limits: Limits{MaxInputTokens: 1000}})
	if res.StopReason != StopBudget || res.ExhaustedInputBudget != 1000 || res.Usage.InputTokens != 1030 || model.calls() != 1 || len(*waits) != 0 {
		t.Fatalf("result %+v, calls=%d waits=%v", res, model.calls(), *waits)
	}
}

func TestCancellationBeforeSuccessfulModelReturn(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	model := &routedModel{handle: func(_ string, _ int, req llm.Request) (llm.Response, error) {
		cancel(ErrUserCancelled)
		return say("late reply")(req)
	}}
	res := mustRun(t, NewMemory(nil), ctx, Request{Model: model})
	if res.Status != StatusCancelled || res.StopReason != StopUserCancelled || res.Usage.InputTokens != 10 {
		t.Fatalf("late reply after cancellation: %+v", res)
	}
}

func TestTurnBudgetIncludesOverflowRetry(t *testing.T) {
	calls := make([]llm.ToolCall, keepRecentResults+1)
	for i := range calls {
		calls[i] = call("read", "{}")
	}
	for _, limit := range []int{2, 3} {
		model := script(use("", calls...), fail(&llm.Error{Status: 400, Code: "context_length_exceeded"}), say("已根据现有记录汇总。"))
		res := mustRun(t, NewMemory(nil), t.Context(), Request{Model: model, Limits: Limits{MaxTurns: limit},
			Tools: []Tool{tool("read", "viewer", nil, strings.Repeat("日志", 100))}})
		last := model.request(t, limit-1).Messages
		if model.calls() != limit || res.Steps != limit || !last[len(last)-1].MidTurn ||
			limit == 2 && res.StopReason != StopMaxTurns ||
			limit == 3 && (res.Status != StatusCompleted || res.Text != "已根据现有记录汇总。") {
			t.Fatalf("limit %d: result %+v after %d calls", limit, res, model.calls())
		}
	}
}

// streamingFailure streams a piece of text and then breaks off.
type streamingFailure struct{ calls int }

func (s *streamingFailure) Chat(_ context.Context, _ llm.Request, onText func(string)) (llm.Response, error) {
	s.calls++
	if s.calls == 1 {
		onText("写到一半")
		return llm.Response{}, errors.Join(errors.New("stream broke"), &llm.Error{Status: 502})
	}
	onText("完整的回答。")
	return llm.Response{Text: "完整的回答。", StopReason: llm.StopEnd}, nil
}

func TestRetryDiscardsStreamedText(t *testing.T) {
	e := newEngine(t)
	noWait(e)
	var retry *Retry
	res := mustRun(t, e, context.Background(), Request{Model: &streamingFailure{}, OnEvent: func(ev Event) {
		if ev.Type == EventRetry {
			retry = ev.Retry
		}
	}})
	if res.Status != StatusCompleted || res.Text != "完整的回答。" || retry == nil || !retry.Discard {
		t.Fatalf("result %+v, retry %+v", res, retry)
	}
	if got := steps(t, e, res.RunID); got[0].Text != "完整的回答。" {
		t.Fatalf("step text %q", got[0].Text)
	}
}

func TestBackoff(t *testing.T) {
	for n, base := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 30 * time.Second, 30 * time.Second} {
		for range 20 {
			d := backoff(n)
			if d < base*9/10 || d > base*11/10 {
				t.Fatalf("backoff(%d) = %s, want %s ±10%%", n, d, base)
			}
		}
	}
}

// Stopped while waiting to retry: the run is cancelled, and what the failed call streamed is gone.
func TestStopWhileWaitingToRetry(t *testing.T) {
	for name, first := range map[string]llm.Client{
		"after a failure":       &streamingFailure{},
		"after an empty answer": script(func(llm.Request) (llm.Response, error) { return llm.Response{StopReason: llm.StopEnd}, nil }),
	} {
		t.Run(name, func(t *testing.T) {
			e := newEngine(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			e.wait = func(context.Context, time.Duration) bool { cancel(); return false }
			res := mustRun(t, e, ctx, Request{Model: first})
			if res.Status != StatusCancelled || res.Text != "" {
				t.Fatalf("result %+v", res)
			}
			if got := steps(t, e, res.RunID); got[0].Status != StepError || got[0].Text != "" {
				t.Fatalf("step %+v", got[0])
			}
		})
	}
}

// A call outside a run is sent again the same way; it needs no database.
func TestChatOutsideARun(t *testing.T) {
	saved := pause
	defer func() { pause = saved }()
	var waits []time.Duration
	pause = func(_ context.Context, d time.Duration) bool { waits = append(waits, d); return true }

	model := script(fail(&llm.Error{Status: 529}), fail(&llm.Error{Status: 429}), say("摘要。"))
	resp, err := Chat(context.Background(), model, llm.Request{})
	if err != nil || resp.Text != "摘要。" || model.calls() != 3 || len(waits) != 2 {
		t.Fatalf("resp %+v, err %v, %d calls, waits %v", resp, err, model.calls(), waits)
	}
	fatal := script(fail(&llm.Error{Status: 401}), say("不该到这里。"))
	if _, err := Chat(context.Background(), fatal, llm.Request{}); err == nil || fatal.calls() != 1 {
		t.Fatalf("fatal: err %v after %d calls", err, fatal.calls())
	}
}

// An answer that stays empty through every retry fails the run; it is not taken for an answer.
func TestEmptyAnswersFailTheRun(t *testing.T) {
	e := newEngine(t)
	noWait(e)
	empty := func(llm.Request) (llm.Response, error) { return llm.Response{StopReason: llm.StopEnd}, nil }
	turns := []turn{use("先查一下。", call("query_promql", `{}`))}
	for range maxRetries + 1 {
		turns = append(turns, empty)
	}
	model := script(turns...)
	res := mustRun(t, e, context.Background(), Request{Model: model, Tools: []Tool{tool("query_promql", "viewer", nil, "{}")}})
	if res.Status != StatusFailed || res.ErrorReason.Code != ErrorNoAnswer || model.calls() != maxRetries+2 {
		t.Fatalf("result %+v after %d calls", res, model.calls())
	}
	got := steps(t, e, res.RunID)
	if last := got[len(got)-1]; last.Kind != StepModel || last.Status != StepError {
		t.Fatalf("last step %+v", last)
	}
	if _, err := Chat(context.Background(), script(empty), llm.Request{}); !errors.Is(err, ErrEmptyAnswer) {
		t.Fatalf("Chat on an empty answer: %v", err)
	}
}
