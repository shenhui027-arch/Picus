package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"picus/internal/llm"
)

// Sending a failed model call again. The llm clients do not retry on their own; this is the one
// place that does, for every kind of run alike. What is worth another try is what llm.Classify says
// is passing (throttling, a server error, a dropped or timed-out answer), and an answer with
// neither text nor a tool call. Waits double from retryStart, are cut to retryCap and spread by
// retryJitter either way; a service that asks for a longer wait than retryCap is not waited for.
// Every wait counts against the time of the run and ends with it.
const (
	maxRetries  = 4
	retryStart  = time.Second
	retryCap    = 30 * time.Second
	retryJitter = 0.1
)

// backoff is the wait before retry number n+1.
func backoff(n int) time.Duration {
	d := retryStart << n
	if d > retryCap || d <= 0 {
		d = retryCap
	}
	return time.Duration(float64(d) * (1 + retryJitter*(2*rand.Float64()-1)))
}

// sleep waits d, or until ctx ends; false in that case.
func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// emptyAnswer reports a turn that came back with nothing to act on: no text (streamed counts) and
// no tool call. An answer cut off at the output limit is not empty, whatever it holds.
func emptyAnswer(resp llm.Response, streamed int) bool {
	return streamed == 0 && strings.TrimSpace(resp.Text) == "" && len(resp.ToolCalls) == 0 && resp.StopReason != llm.StopMaxTokens
}

// ErrEmptyAnswer is a model call that came back with neither text nor a tool call, after every retry.
var ErrEmptyAnswer = errors.New("the model gave an empty answer")

// ErrorNoAnswer is Result.ErrorReason.Code of a run that ended on ErrEmptyAnswer.
const ErrorNoAnswer = "no_answer"

// ErrorContextTooLong is Result.ErrorReason.Code of a run that ended because its request was longer
// than the context of the model, even after older tool results were compressed.
const ErrorContextTooLong = "llm.context_too_long"

// retryWait decides about a failed call, err, or an empty answer when err is nil, after retries
// retries: whether it is sent again and after how long. asked is the wait the service asked for
// when it was longer than retryCap, which is not waited for.
func retryWait(err error, retries int) (wait time.Duration, again bool, asked time.Duration) {
	failure := llm.Failure{Kind: llm.FailureRetryable}
	if err != nil {
		failure = llm.Classify(err)
	}
	if failure.Kind != llm.FailureRetryable && failure.Kind != llm.FailureRateLimited || retries == maxRetries {
		return 0, false, 0
	}
	if failure.RetryAfter > retryCap {
		return 0, false, failure.RetryAfter
	}
	if failure.RetryAfter > 0 {
		return failure.RetryAfter, true, 0
	}
	return backoff(retries), true, 0
}

// modelAttempts records what the model step needs across all attempts.
type modelAttempts struct {
	spent      usageTotal
	streamed   string
	retries    int
	unanswered int           // retries sent because the model came back with nothing
	stop       *outcome      // the turn budget prevented another attempt
	tooLong    time.Duration // the service asked to wait longer than retryCap
}

// chatWithRetries charges each request just before sending it. The loop checked
// the first turn's budget. A retry may use the coordinator's closing turn, in
// which case the prompt and its size change together.
func (r *run) chatWithRetries(l *loop, specs []llm.ToolSpec, parts *ContextParts) (resp llm.Response, calls modelAttempts, err error) {
	var partial strings.Builder
	var overflowRetried bool
	for {
		if err = r.ctx.Err(); err != nil {
			break
		}
		r.remaining--
		l.turn = int(r.attempts.Add(1))
		partial.Reset()
		estimate := max(1, l.estimate(parts.total()))
		resp, err = r.req.Model.Chat(r.ctx, llm.Request{System: l.system, Messages: slices.Clone(l.messages), Tools: specs, Reasoning: r.req.Reasoning, InputTokens: estimate,
			OnToolInput: r.displayInput(l),
			OnReasoning: func(delta string) { r.emit(Event{Type: EventThinking, Delta: delta, ParentStepID: l.parent}) }},
			func(delta string) {
				partial.WriteString(delta)
				r.emit(Event{Type: EventText, Delta: delta, ParentStepID: l.parent})
			})
		attempt := attemptUsage(resp.Usage, estimate)
		calls.spent.merge(attempt)
		r.usage.merge(attempt)
		if r.batch != nil {
			r.batch.input.Add(attempt.budgetInput())
		}
		if r.ctx.Err() != nil {
			// A caller can cancel just before a client returns a successful response.
			err = cmp.Or(err, r.ctx.Err())
			break
		}
		empty := err == nil && emptyAnswer(resp, partial.Len())
		if err == nil && !empty {
			break
		}
		overflow := llm.Classify(err).Kind == llm.FailureOverflow
		wait, again, asked := retryWait(err, calls.retries)
		if overflow {
			again = !overflowRetried && r.compress(l, parts, func() bool { return false })
		}
		if !again {
			calls.tooLong = asked
			break
		}
		before := len(l.messages)
		if out, stopped := r.budget(l); stopped {
			calls.stop = &out
			break
		}
		if out, stopped := r.turnBudget(l); stopped {
			calls.stop = &out
			break
		}
		if len(l.messages) != before {
			*parts = r.fit(l, l.system, specs) // the retry is now the coordinator's closing turn
		}
		if overflow {
			overflowRetried = true
			r.emit(Event{Type: EventRetry, ParentStepID: l.parent, Message: "请求超过模型的上下文窗口，已压缩较早的工具结果并重试",
				Retry: &Retry{Attempt: 1, Max: 1, Discard: true, Kind: "context_tools"}})
			continue
		}
		why := "模型暂时不可用"
		if empty {
			calls.unanswered++
			why = "模型没有给出回答"
		}
		r.emit(Event{Type: EventRetry, ParentStepID: l.parent,
			Message: fmt.Sprintf("%s，%s后第 %d 次重试（最多 %d 次）", why, humanDuration(wait.Round(time.Second)), calls.retries+1, maxRetries),
			Retry:   &Retry{Attempt: calls.retries + 1, Max: maxRetries, WaitMS: wait.Milliseconds(), Discard: partial.Len() > 0, Empty: empty}})
		partial.Reset() // void, whatever comes next
		if !r.e.wait(r.ctx, wait) {
			err = cmp.Or(err, r.ctx.Err())
			break
		}
		// A sibling may have spent the remaining token budget during backoff.
		if l.parent != nil && r.tokenClosingDue() {
			calls.stop = &outcome{status: StatusCompleted, closed: true}
			break
		}
		calls.retries++
	}

	if err == nil && emptyAnswer(resp, partial.Len()) {
		err = ErrEmptyAnswer // empty every time it was asked
	}
	calls.streamed = partial.String()
	return resp, calls, err
}

// pause is how Chat waits; tests replace it.
var pause = sleep

// Chat makes one model call outside a run (a conversation summary, a postmortem draft) the way a
// turn of a run is made: a passing failure is sent again, with the same waits, within ctx. Nothing
// is streamed. An empty answer is not sent again but returned with ErrEmptyAnswer; what else the
// answer holds, and a request longer than the context, are the caller's to judge.
func Chat(ctx context.Context, client llm.Client, req llm.Request) (llm.Response, error) {
	for retries := 0; ; retries++ {
		resp, err := client.Chat(ctx, req, nil)
		if err == nil {
			if emptyAnswer(resp, 0) {
				return resp, ErrEmptyAnswer
			}
			return resp, nil
		}
		wait, again, _ := retryWait(err, retries)
		if !again || ctx.Err() != nil || !pause(ctx, wait) {
			return resp, err
		}
	}
}
