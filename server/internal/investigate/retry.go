package investigate

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Queuing an investigation again when it failed for a reason that waiting may cure: the model could
// not be reached, answered with a server error, throttled, broke off its answer or timed out, or the
// server stopped under the run. It goes back to queued with a time it may start again, backing off,
// a few times at most; only when those are used up is it failed. A model that answers but cannot
// conclude (inconclusive) is not tried again, nor is any other failure. A report queued again is the
// same report and counts once against the hourly budget of automatic investigations (loadSettings).

const (
	// DefaultModelRetries and DefaultModelRetryBackoff apply unless SetModelRetries says otherwise.
	DefaultModelRetries      = 2
	DefaultModelRetryBackoff = 2 * time.Minute
	// maxRetryDelay caps the doubling of the backoff.
	maxRetryDelay = time.Hour

	// reasonRetryScheduled is the reason code of a report queued again; its params say which attempt
	// (attempt, max) and why (cause: the code of the model failure, or causeInterrupted).
	reasonRetryScheduled = "retry_scheduled"
	causeInterrupted     = "interrupted"
)

// transientModelFailure reports a failure code of a run (agent.Result.ErrorReason, kept as the
// report's reason code) that waiting may cure.
func transientModelFailure(code string) bool {
	switch code {
	case "llm.unreachable", "llm.connect_timeout", "llm.timeout", "llm.truncated", "llm.server_error", "llm.rate_limited":
		return true
	}
	return false
}

// SetModelRetries sets how often an investigation is queued again after a passing failure, and the
// first wait, doubled for each further retry. Call it before the queue starts.
func (m *Module) SetModelRetries(n int, backoff time.Duration) {
	m.maxRetries = max(n, 0)
	if backoff > 0 {
		m.retryBackoff = backoff
	}
}

// retryDelay is the wait before retry attempt (1 for the first).
func (m *Module) retryDelay(attempt int) time.Duration {
	d := m.retryBackoff
	for i := 1; i < attempt && d < maxRetryDelay; i++ {
		d *= 2
	}
	return min(d, maxRetryDelay)
}

// retryCause says why a finished run is to be tried again: the model failure, or causeInterrupted
// when the server stopped under it; "" when it is not to be.
func retryCause(o outcome, stopping bool) string {
	switch {
	case o.status != StatusFailed:
		return ""
	case transientModelFailure(o.reasonCode):
		return o.reasonCode
	case o.reasonCode == "cancelled" && stopping:
		return causeInterrupted
	}
	return ""
}

// requeue queues the running report id again for cause, when it has retries left, and returns the
// retries it had used before; ok is false when they are used up (or the report is no longer
// running), and nothing is changed then. A run the server stopped is due at once, a model failure
// after the backoff.
func (m *Module) requeue(ctx context.Context, id int64, cause, why string) (used int, ok bool, err error) {
	if err := m.pool.QueryRow(ctx, `SELECT model_retries FROM investigation_reports WHERE id = $1`, id).Scan(&used); err != nil {
		return 0, false, fmt.Errorf("read retries of investigation %d: %w", id, err)
	}
	if used >= m.maxRetries {
		return used, false, nil
	}
	attempt := used + 1
	at := time.Now()
	reason := fmt.Sprintf("服务停止时调查中断，已重新排队（第 %d 次自动重试，最多 %d 次）", attempt, m.maxRetries)
	if cause != causeInterrupted {
		delay := m.retryDelay(attempt)
		at = at.Add(delay)
		reason = fmt.Sprintf("模型暂时不可用（%s），%s后第 %d 次自动重试（最多 %d 次）", why, humanMinutes(delay), attempt, m.maxRetries)
	}
	params, _ := json.Marshal(map[string]any{"attempt": attempt, "max": m.maxRetries, "cause": cause})
	tag, err := m.pool.Exec(ctx,
		`UPDATE investigation_reports
		    SET status = 'queued', reason_code = $2, reason = $3, reason_params = reason_params || $4::jsonb, model_retries = $5, retry_at = $6,
		        started_at = NULL, finished_at = NULL
		  WHERE id = $1 AND status = 'investigating' AND model_retries = $7`,
		id, reasonRetryScheduled, reason, string(params), attempt, at, used)
	if err != nil {
		return used, false, fmt.Errorf("queue investigation %d again: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return used, false, nil
	}
	if err := enqueueAt(ctx, m.queue, id, at); err != nil {
		// The report is queued: the next startup, or the next investigation to end, queues it again.
		m.log.Warn("queue job of investigation retry", "report", id, "error", err)
	}
	return used, true, nil
}

// requeueInterrupted queues again, at once, the reports that were being investigated when the server
// last stopped and have retries left; the rest are failed by the caller.
func (m *Module) requeueInterrupted(ctx context.Context) error {
	_, err := m.pool.Exec(ctx,
		`UPDATE investigation_reports
		    SET status = 'queued', reason_code = $3,
		        reason = format('服务重启时调查中断，已重新排队（第 %s 次自动重试，最多 %s 次）', model_retries + 1, $2::int),
		        reason_params = reason_params || jsonb_build_object('attempt', model_retries + 1, 'max', $2::int, 'cause', $4::text),
		        model_retries = model_retries + 1, retry_at = now(), started_at = NULL
		  WHERE status = 'investigating' AND started_at < $1 AND model_retries < $2`,
		m.booted, m.maxRetries, reasonRetryScheduled, causeInterrupted)
	if err != nil {
		return fmt.Errorf("queue interrupted investigations again: %w", err)
	}
	return nil
}

// queuedReports lists the queued reports, oldest first, with the time each may start (nil: now).
func queuedReports(ctx context.Context, db interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}) ([]queuedReport, error) {
	rows, err := db.Query(ctx, `SELECT id, retry_at FROM investigation_reports WHERE status = 'queued' ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list queued investigations: %w", err)
	}
	queued, err := pgx.CollectRows(rows, pgx.RowToStructByPos[queuedReport])
	if err != nil {
		return nil, fmt.Errorf("list queued investigations: %w", err)
	}
	return queued, nil
}

type queuedReport struct {
	ID      int64
	RetryAt *time.Time
}

// humanMinutes is a backoff in Chinese, in whole minutes when it is one.
func humanMinutes(d time.Duration) string {
	if d >= time.Minute && d%time.Minute == 0 {
		return fmt.Sprintf("%d 分钟", int(d.Minutes()))
	}
	return fmt.Sprintf("%d 秒", int(d.Round(time.Second).Seconds()))
}

// withParam is params with key set, params itself left as it was.
func withParam(params map[string]any, key string, value any) map[string]any {
	out := make(map[string]any, len(params)+1)
	for k, v := range params {
		out[k] = v
	}
	out[key] = value
	return out
}
