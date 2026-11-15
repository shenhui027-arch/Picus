package agent

import (
	"context"
	"errors"
	"math/rand/v2"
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
