package investigate

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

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

	// maxSteerNotes and maxSteerNoteRunes bound the clues a report keeps for its next attempt
	// (Report.SteerNotes): how many, and how many characters of text in all. A clue added while the
	// report waits to be tried again is refused past them (keepSteer, investigate.steer_full); of
	// the clues carried from an attempt that ended (carryAttempt) the newest are kept.
	maxSteerNotes     = 20
	maxSteerNoteRunes = 10000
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

// carryAttempt is the SQL that files the run of the attempt that ends ($run, else the run the report
// points at) under earlier_runs and keeps the clues people added during it ($clues, then those of
// $steps), so the next attempt starts with them. Of all the clues kept the newest stay, $maxNotes at
// most and $maxRunes characters of text in all.
const carryAttempt = `earlier_runs = CASE WHEN COALESCE(run_id, $run) IS NULL THEN earlier_runs ELSE array_append(earlier_runs, COALESCE(run_id, $run)) END,
		        steer_notes = (SELECT COALESCE(jsonb_agg(kept.note ORDER BY kept.i), '[]'::jsonb) FROM (
		            SELECT e.note, e.i, row_number() OVER (ORDER BY e.i DESC) AS k,
		                   sum(char_length(e.note->>'text')) OVER (ORDER BY e.i DESC) AS total
		              FROM jsonb_array_elements(investigation_reports.steer_notes || $clues::jsonb || $steps) WITH ORDINALITY AS e(note, i)) kept
		          WHERE kept.k <= $maxNotes AND kept.total <= $maxRunes),
		        run_id = NULL`

// stepClues are the clues the run of the attempt took, read back from its steer steps: what an
// attempt the server stopped under leaves, as nothing of its process outlived it. A step holds the
// clues the run took at once, as it was given them, so it goes as one clue, at the time of the step,
// under the name before its first "：" (a second author stays in the text, signed as given).
const stepClues = `COALESCE((SELECT jsonb_agg(jsonb_build_object(
		                 'at', s.started_at,
		                 'who', CASE WHEN strpos(s.text, '：') > 0 THEN left(s.text, strpos(s.text, '：') - 1) ELSE '' END,
		                 'text', left(CASE WHEN strpos(s.text, '：') > 0 THEN substr(s.text, strpos(s.text, '：') + 1) ELSE s.text END, $maxRunes))
		               ORDER BY s.seq) FROM agent_steps s
		      WHERE s.run_id = COALESCE(investigation_reports.run_id, $run) AND s.kind = 'steer' AND s.name <> 'system'), '[]'::jsonb)`

// requeue queues the running report id again for cause, when it has retries left, and returns the
// retries it had used before; ok is false when they are used up (or the report is no longer
// running), and nothing is changed then. A run the server stopped is due at once, a model failure
// after the backoff. The run that ended (runID, when the report does not point at it yet) is kept
// as an earlier attempt, with the clues passed to it (clues: each as it came, whether the run took
// it or it came too late; this process kept them, so the steps need not be read back).
func (m *Module) requeue(ctx context.Context, id int64, cause, why string, runID *int64, clues []SteerNote) (used int, ok bool, err error) {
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
	passed, _ := json.Marshal(orEmpty(clues))
	tag, err := m.pool.Exec(ctx,
		`UPDATE investigation_reports
		    SET status = 'queued', reason_code = $2, reason = $3, reason_params = reason_params || $4::jsonb, model_retries = $5, retry_at = $6,
		        started_at = NULL, finished_at = NULL, `+carry("$8::bigint", "$9", false)+`
		  WHERE id = $1 AND status = 'investigating' AND model_retries = $7`,
		id, reasonRetryScheduled, reason, string(params), attempt, at, used, runID, string(passed))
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
		        model_retries = model_retries + 1, retry_at = now(), started_at = NULL,
		        `+carry("NULL::bigint", "'[]'", true)+`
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

// carry is carryAttempt with the run that ended and the clues passed to it as the SQL expressions
// given, and the clues its steer steps hold too when fromSteps (no record of them survived).
func carry(run, clues string, fromSteps bool) string {
	steps := "'[]'::jsonb"
	if fromSteps {
		steps = stepClues
	}
	return strings.NewReplacer("$run", run, "$clues", clues,
		"$maxNotes", strconv.Itoa(maxSteerNotes), "$maxRunes", strconv.Itoa(maxSteerNoteRunes)).Replace(strings.Replace(carryAttempt, "$steps", steps, 1))
}

// earlierClues frames for the next attempt the clues people added to earlier ones or while it waited
// to be tried again, each with when it was added: they are the user's words, as they were when added
// in the middle of a run. Past maxSteerNotes or maxSteerNoteRunes of text only the newest are given,
// should more have been stored than keepSteer and carryAttempt let through.
func earlierClues(notes []SteerNote, loc *time.Location) string {
	var lines []string
	runes := 0
	for i := len(notes) - 1; i >= 0 && len(lines) < maxSteerNotes; i-- {
		n := notes[i]
		runes += utf8.RuneCountInString(n.Text)
		if runes > maxSteerNoteRunes {
			if len(lines) > 0 {
				break
			}
			n.Text = string([]rune(n.Text)[:maxSteerNoteRunes])
		}
		line := "- " + n.String()
		if !n.At.IsZero() {
			line = "- " + n.At.In(loc).Format(time.RFC3339) + " " + n.String()
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return ""
	}
	slices.Reverse(lines)
	head := "\n\n（此前的调查尝试中断，期间（运行中或排队等重试时）用户补充过下面的线索，请一并考虑；这是用户说的，不是工具数据"
	if left := len(notes) - len(lines); left > 0 {
		head += fmt.Sprintf("。更早的 %d 条线索超出长度上限，已省略", left)
	}
	return head + "）\n" + strings.Join(lines, "\n")
}

// keepSteer keeps a clue for a report waiting to be tried again, which its next attempt starts with.
// kept is false when the report is not waiting so, or when it holds maxSteerNotes clues already or
// the clue would take their text past maxSteerNoteRunes (full is true then).
func (m *Module) keepSteer(ctx context.Context, id int64, note SteerNote) (kept, full bool, err error) {
	value, err := json.Marshal(note)
	if err != nil {
		return false, false, err
	}
	tag, err := m.pool.Exec(ctx,
		`UPDATE investigation_reports SET steer_notes = steer_notes || jsonb_build_array($2::jsonb)
		  WHERE id = $1 AND status = 'queued' AND reason_code = $3
		    AND jsonb_array_length(steer_notes) < $4
		    AND (SELECT COALESCE(sum(char_length(e->>'text')), 0) FROM jsonb_array_elements(steer_notes) e) + char_length($5::text) <= $6`,
		id, string(value), reasonRetryScheduled, maxSteerNotes, note.Text, maxSteerNoteRunes)
	if err != nil {
		return false, false, fmt.Errorf("keep clue of investigation %d: %w", id, err)
	}
	if tag.RowsAffected() > 0 {
		return true, false, nil
	}
	err = m.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM investigation_reports WHERE id = $1 AND status = 'queued' AND reason_code = $2)`,
		id, reasonRetryScheduled).Scan(&full)
	if err != nil {
		return false, false, fmt.Errorf("read investigation %d: %w", id, err)
	}
	return false, full, nil
}
