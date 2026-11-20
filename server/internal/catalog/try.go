package catalog

import (
	"errors"
	"fmt"
	"time"
)

// ErrTryTimeout means the caller stopped waiting for a trial.
var ErrTryTimeout = errors.New("试运行超时")

// TryInputError identifies an invalid field in the trial input.
type TryInputError struct {
	Field   string
	Message string
}

func (e *TryInputError) Error() string { return e.Message }

// RunTry bounds the wait for an isolated trial. Its worker can finish after a timeout.
func RunTry(timeout time.Duration, fn func() (any, error)) (any, error) {
	type result struct {
		value any
		err   error
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	done := make(chan result, 1)
	go func() {
		var out result
		defer func() {
			if p := recover(); p != nil {
				out.err = fmt.Errorf("试运行异常：%v", p)
			}
			done <- out
		}()
		out.value, out.err = fn()
	}()
	select {
	case out := <-done:
		return out.value, out.err
	case <-timer.C:
		return nil, ErrTryTimeout
	}
}
