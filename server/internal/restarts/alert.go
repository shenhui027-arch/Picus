package restarts

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/edgeproto"
	"picus/internal/incidents"
)

// Incidents for abnormal restarts. Every abnormal record raises one, however fast the object came
// back, because that is the restart nobody would otherwise see:
//
//   - a single one: a "single" incident of its own (group key "restarts:<record id>"), at
//     Config.Single's severity, resolved at once by the system (the object is up again; a record
//     without an up time stays open);
//   - a crash loop (LoopCount abnormal records of the object within LoopWindow, Missed counted) or
//     a give-up: a "loop" incident at Config.Loop's severity, left open. While the object's last
//     loop incident is firing or acknowledged, later records add to its timeline (Open with its
//     group key); otherwise a new one is opened (group key "restarts:loop:<object key>:<record id>").
//
// Notify false opens the incident quietly (no notification). Records older than incidentAge when
// they arrive, and manual or clean ones, raise nothing.

// raiseOrSettle raises a new record; for one already stored it resolves the single incident it
// raised while it had not come back yet, once a report says it did.
func (m *Module) raiseOrSettle(ctx context.Context, tx pgx.Tx, r Record, fresh bool) error {
	if fresh {
		return m.raise(ctx, tx, r)
	}
	if r.UpAt == nil || r.IncidentKind != "single" || r.IncidentID == nil {
		return nil
	}
	return m.incidents.ResolveSystem(ctx, tx, *r.IncidentID, "对象已恢复运行，事件自动恢复", !m.opts.Config.Single.Notify)
}

// raise opens the incident record r calls for, inside tx, and links it to r. r is stored (ID set).
func (m *Module) raise(ctx context.Context, tx pgx.Tx, r Record) error {
	if !r.Abnormal || r.At().Before(time.Now().Add(-incidentAge)) {
		return nil
	}
	count, err := abnormalSince(ctx, tx, r.ObjectKey, r.At().Add(-m.opts.Config.LoopWindow))
	if err != nil {
		return err
	}
	loop := r.GaveUp || count >= m.opts.Config.LoopCount
	group := ""
	last, err := lastLoopIncident(ctx, tx, r.ObjectKey)
	if err != nil {
		return err
	}
	if last != 0 {
		readCtx, cancel := context.WithTimeout(ctx, callTimeout)
		inc, err := m.incidents.Incident(readCtx, last)
		cancel()
		if err != nil && !errors.Is(err, incidents.ErrNotFound) {
			return err
		}
		if errors.Is(err, incidents.ErrNotFound) {
			// A loop opened by an earlier record in this transaction is not visible through the pool.
			var first int64
			if err := tx.QueryRow(ctx, `SELECT min(id) FROM restart_records
				WHERE object_key = $1 AND incident_id = $2 AND incident_kind = 'loop'`, r.ObjectKey, last).Scan(&first); err != nil {
				return err
			}
			loop, group = true, fmt.Sprintf("restarts:loop:%s:%d", r.ObjectKey, first)
		} else if inc.Status == incidents.StatusFiring || inc.Status == incidents.StatusAcknowledged {
			loop, group = true, inc.GroupKey
		}
	}
	in := incidentFor(r, loop, count, m.opts.Config.LoopWindow, m.opts.Location)
	kind, cfg := "single", m.opts.Config.Single
	in.GroupKey = fmt.Sprintf("restarts:%d", r.ID)
	if loop {
		kind, cfg = "loop", m.opts.Config.Loop
		in.GroupKey = group
		if group == "" {
			in.GroupKey = fmt.Sprintf("restarts:loop:%s:%d", r.ObjectKey, r.ID)
		}
	}
	in.Severity, in.Quiet = cfg.Severity, !cfg.Notify
	inc, err := m.incidents.Open(ctx, tx, in)
	if err != nil {
		return err
	}
	if loop && (inc.Status == incidents.StatusResolved || inc.Status == incidents.StatusClosed) {
		in.GroupKey = fmt.Sprintf("restarts:loop:%s:%d", r.ObjectKey, r.ID)
		inc, err = m.incidents.Open(ctx, tx, in)
		if err != nil {
			return err
		}
	}
	if !loop && r.UpAt != nil {
		if err := m.incidents.ResolveSystem(ctx, tx, inc.ID, "对象已恢复运行，事件自动恢复", in.Quiet); err != nil {
			return err
		}
	}
	return linkIncident(ctx, tx, r.ID, inc.ID, kind)
}

// incidentFor words the incident for record r. loop says which kind; count is the abnormal
// restarts of the object within the loop window (r included). Times are written in loc as
// "2006-01-02 15:04:05". The title names the object and its host ("nginx.service 异常重启（web-01）",
// "… 崩溃循环（…）", "… 被放弃拉起（…）"); the description has one line each for 挂掉时间, 拉起时间
// (未拉起 when nil), 中断时长, 原因 (reason, exit code, signal), 触发方式, 累计重启次数 (when known), 来源与精度,
// and, for a loop, the count within the window. Labels: source=restarts, restart_form,
// restart_object, host; Service the object's name. TimelineText is one line: down → up, reason.
//
// Words: reasons exit-code 非零退出, signal 被信号终止, core-dump 被信号终止并转储, oom-kill 内存不足被杀（OOM）,
// watchdog 看门狗超时, timeout 启停超时, start-limit-hit 重启过于频繁被放弃, success 正常退出, stopped 被停止,
// unknown 未知; triggers auto 自动拉起, manual 人为, unknown 未知; sources passive 被动观察, hook 钩子, backfill
// 补记, kube Kubernetes; precisions exact 精确, down_upper_bound 挂掉时间为上界, count_only 仅见重启次数变化.
func incidentFor(r Record, loop bool, count int, window time.Duration, loc *time.Location) incidents.NewIncident {
	host, _ := r.Attrs["host"].(string)
	title := r.Name + " 异常重启"
	if loop {
		title = r.Name + " 崩溃循环"
	}
	if r.GaveUp {
		title = r.Name + " 被放弃拉起"
	}
	if host != "" {
		title += "（" + host + "）"
	}
	down, up, downtime := "未知", "未拉起", "未知"
	if r.DownAt != nil {
		down = r.DownAt.In(loc).Format("2006-01-02 15:04:05")
	}
	if r.UpAt != nil {
		up = r.UpAt.In(loc).Format("2006-01-02 15:04:05")
		if r.DownAt != nil {
			downtime = fmt.Sprintf("%.3f 秒", r.UpAt.Sub(*r.DownAt).Seconds())
		}
	}
	reasons := map[string]string{edgeproto.ReasonExitCode: "非零退出", edgeproto.ReasonSignal: "被信号终止",
		edgeproto.ReasonCoreDump: "被信号终止并转储", edgeproto.ReasonOOMKill: "内存不足被杀（OOM）",
		edgeproto.ReasonWatchdog: "看门狗超时", edgeproto.ReasonTimeout: "启停超时", edgeproto.ReasonStartLimit: "重启过于频繁被放弃",
		edgeproto.ReasonSuccess: "正常退出", edgeproto.ReasonStopped: "被停止", edgeproto.ReasonUnknown: "未知"}
	reason := reasons[r.Reason]
	if reason == "" {
		reason = "未知"
	}
	if r.ExitCode != nil {
		reason += fmt.Sprintf("，退出码 %d", *r.ExitCode)
	}
	if r.Signal != "" {
		reason += "，信号 " + r.Signal
	}
	trigger := map[string]string{"auto": "自动拉起", "manual": "人为", "unknown": "未知"}[r.Trigger]
	source := map[string]string{"passive": "被动观察", "hook": "钩子", "backfill": "补记", SourceKube: "Kubernetes"}[r.Source]
	precision := map[string]string{"exact": "精确", "down_upper_bound": "挂掉时间为上界", "count_only": "仅见重启次数变化"}[r.Precision]
	lines := []string{"挂掉时间：" + down, "拉起时间：" + up, "中断时长：" + downtime, "原因：" + reason, "触发方式：" + trigger}
	if r.Restarts != nil {
		lines = append(lines, fmt.Sprintf("累计重启次数：%d", *r.Restarts))
	}
	lines = append(lines, "来源与精度："+source+"，"+precision)
	if loop {
		lines = append(lines, fmt.Sprintf("%s 内异常重启：%d 次", window, count))
	}
	return incidents.NewIncident{Title: title, Description: strings.Join(lines, "\n"), Service: r.Name,
		Labels:       map[string]string{"source": "restarts", "restart_form": r.Form, "restart_object": r.ObjectKey, "host": host},
		TimelineText: down + " → " + up + "，" + reason}
}
