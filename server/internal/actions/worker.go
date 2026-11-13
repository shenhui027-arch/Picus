package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/jobs"
)

const (
	// callTimeout outlasts the Edge's own 45s limit for an action, so the Edge reports a timeout
	// first, and stays inside the job queue's one-minute attempt.
	callTimeout = 50 * time.Second
	// writeTimeout bounds recording the outcome; it runs even when the attempt's context has ended.
	writeTimeout   = 10 * time.Second
	maxOutput      = 64 << 10 // bytes kept of a run's output
	maxErrorText   = 2000     // bytes kept of an Edge error
	errInterrupted = "interrupted"
)

type executeArgs struct {
	RequestID int64 `json:"request_id"`
}

func (executeArgs) Kind() string { return "action_execute" }

// A failed attempt is retried only to record an outcome that could not be written; the retry
// finds the request running and marks it interrupted without running it again.
var executeOpts = &jobs.InsertOpts{MaxAttempts: 3}

type executeWorker struct{ m *Module }

func (w executeWorker) Work(ctx context.Context, job *jobs.Job[executeArgs]) error {
	return w.m.execute(ctx, job.Args.RequestID)
}

type expireArgs struct{}

func (expireArgs) Kind() string { return "action_expire" }

type expireWorker struct{ m *Module }

func (w expireWorker) Work(ctx context.Context, _ *jobs.Job[expireArgs]) error {
	return w.m.expireDue(ctx)
}

// execute runs an approved request at most once. Jobs may repeat, so the run is claimed by moving
// the request from approved to running; a repeat that finds it running cannot know whether the
// commands ran, and marks it failed as interrupted instead of running it again.
func (m *Module) execute(ctx context.Context, id int64) error {
	var req struct {
		deviceID int64
		action   string
		params   map[string]string
		commands [][]string
	}
	err := m.pool.QueryRow(ctx,
		`UPDATE action_requests SET status = 'running', started_at = now() WHERE id = $1 AND status = 'approved'
		 RETURNING device_id, action, params, commands`, id).Scan(&req.deviceID, &req.action, &req.params, &req.commands)
	if errors.Is(err, pgx.ErrNoRows) {
		return m.interruptIfRunning(ctx, id)
	}
	if err != nil {
		return fmt.Errorf("claim action request: %w", err)
	}

	callCtx, cancel := context.WithTimeout(ctx, callTimeout)
	raw, callErr := m.devs.Call(callCtx, req.deviceID, edgeproto.MethodActionRun,
		edgeproto.ActionRunParams{Action: req.action, Params: req.params, Commands: req.commands})
	cancel()
	o := classify(raw, callErr)

	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
	defer cancel()
	return m.record(writeCtx, id, o)
}

// interruptIfRunning handles a repeated job: a request still running was left by an attempt that
// died midway.
func (m *Module) interruptIfRunning(ctx context.Context, id int64) error {
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var status string
		err := tx.QueryRow(ctx, `SELECT status FROM action_requests WHERE id = $1 FOR UPDATE`, id).Scan(&status)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && status != StatusRunning) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("check action request: %w", err)
		}
		_, detail, err := finish(ctx, tx, id, outcome{status: StatusFailed, errorCode: errInterrupted,
			errorText: "执行过程中断，结果未知，未重新执行"})
		if err != nil {
			return err
		}
		return auth.AuditDetailIn(ctx, tx, actorSystem, "action.fail", target(id), detail)
	})
}

// record writes the outcome and its audit record together.
func (m *Module) record(ctx context.Context, id int64, o outcome) error {
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		written, detail, err := finish(ctx, tx, id, o)
		if err != nil || !written {
			return err
		}
		auditAction := "action.fail"
		if o.status == StatusSucceeded {
			auditAction = "action.succeed"
		}
		return auth.AuditDetailIn(ctx, tx, actorSystem, auditAction, target(id), detail)
	})
}

// classify turns the Edge's answer into an outcome.
func classify(raw json.RawMessage, callErr error) outcome {
	failed := outcome{status: StatusFailed}
	switch {
	case errors.Is(callErr, devices.ErrNotConnected):
		failed.errorCode, failed.errorText = "device_offline", "设备不在线"
		return failed
	case errors.Is(callErr, context.DeadlineExceeded):
		failed.errorCode, failed.errorText = "timeout", "等待 Edge 返回结果超时"
		return failed
	case errors.Is(callErr, context.Canceled):
		failed.errorCode, failed.errorText = errInterrupted, "服务停止，执行结果未知"
		return failed
	case callErr != nil:
		failed.errorCode, failed.errorText = "edge_refused", clean(callErr.Error(), maxErrorText)
		return failed
	}
	var res edgeproto.ActionResult
	if err := json.Unmarshal(raw, &res); err != nil {
		failed.errorCode, failed.errorText = "edge_refused", "Edge 返回的结果无法解析"
		return failed
	}
	o := outcome{exitCode: &res.ExitCode, output: clean(res.Output, maxOutput), truncated: res.Truncated}
	if len(o.output) < len(res.Output) {
		o.truncated = true
	}
	switch {
	case res.TimedOut:
		o.status, o.errorCode, o.errorText = StatusFailed, "timeout", "执行超时，已终止"
	case res.ExitCode != 0:
		o.status, o.errorCode, o.errorText = StatusFailed, "exit_nonzero", fmt.Sprintf("命令退出码 %d", res.ExitCode)
	default:
		o.status = StatusSucceeded
	}
	return o
}

// clean makes text storable: valid UTF-8 without NUL bytes, at most limit bytes, not splitting a character.
func clean(s string, limit int) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "�"), "\x00", "")
	if len(s) <= limit {
		return s
	}
	s = s[:limit]
	// The input was valid, so a RuneError of width 1 at the end can only be a character cut short.
	for i := 0; i < utf8.UTFMax-1 && len(s) > 0; i++ {
		if r, size := utf8.DecodeLastRuneInString(s); r != utf8.RuneError || size != 1 {
			break
		}
		s = s[:len(s)-1]
	}
	return s
}
