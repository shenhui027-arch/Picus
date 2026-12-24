package actions

import (
	"errors"
	"testing"
	"time"

	"picus/internal/jobs"
)

func TestExecuteWorkerRetryPolicy(t *testing.T) {
	var w executeWorker
	job := &jobs.Job[executeArgs]{ID: 1, Attempt: 1, MaxAttempts: 10}

	for _, busyErr := range []error{errDeviceBusy, errActionDispatchPending} {
		next := w.NextRetryForError(job, busyErr)
		delay := time.Until(next)
		if delay <= 0 || delay > busyRetry+time.Second {
			t.Fatalf("NextRetryForError(%v) delay = %v, want ~%v", busyErr, delay, busyRetry)
		}
	}

	transient := errors.New("connection reset by peer")
	if next := w.NextRetryForError(job, transient); !next.IsZero() {
		t.Fatalf("NextRetryForError(transient) = %v, want zero time for exponential backoff", next)
	}
}
