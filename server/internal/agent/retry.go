package agent

import (
	"context"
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
