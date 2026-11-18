package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
)

const (
	defaultRestartLookback = 24 * 60 // minutes
	maxRestartItems        = 50
)

const restartsSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "host": {"type": "string", "description": "设备名或主机名（不区分大小写，精确匹配）：看这台主机上所有 systemd 服务、容器和裸进程的重启。"},
    "name": {"type": "string", "description": "对象名称的子串（不区分大小写）：服务单元（如 nginx.service）、容器名、进程名或 Pod 容器所在的 Pod 名。可与 host 同用。"},
    "object": {"type": "string", "description": "对象键，取自之前结果里的 object_key，精确匹配一个对象。"},
    "node_id": {"type": "integer", "minimum": 1, "description": "拓扑节点 ID：看关联到这个节点的对象的重启。"},
    "abnormal_only": {"type": "boolean", "description": "true 只看异常重启（崩溃、信号、OOM、看门狗超时、被放弃拉起），不看人为重启。"},
    "lookback_minutes": {"type": "integer", "minimum": 1, "maximum": 129600, "description": "看最近多少分钟，默认 1440（24 小时）。与 start 二选一。"},
    "start": {"type": "string", "description": "窗口开始，RFC3339。"},
    "end": {"type": "string", "description": "窗口结束，RFC3339，默认现在。"}
  }
}`

func (t *toolset) getRestarts() agent.Tool {
	return tool("get_restarts",
		brief("要确认服务、容器、Pod 或进程在某段时间里是否挂过、被自动拉起过时用：返回重启记录（挂掉时间、拉起时间、原因）；不说明现在是否在运行。"),
		"查询重启记录：systemd 服务、容器、Kubernetes Pod 的容器和没有守护者的监听进程，可查询停止和拉起记录，"+
			"即使几秒内就恢复了。记录可包含挂掉时间 down_at、拉起时间 up_at、中断时长、原因 reason（exit-code 非零退出、signal 被信号终止、core-dump、"+
			"oom-kill、watchdog、timeout、start-limit-hit 被放弃拉起、success 正常退出、stopped 被停止）、退出码与信号、触发方式 trigger（auto 自动拉起、"+
			"manual 人为、unknown）、累计次数、来源 source（passive 被动观察、hook 钩子、backfill 补记、kube）和精度 precision（exact、"+
			"down_upper_bound 挂掉时间只是上界、count_only 只看到次数变化）。coverage 说明这段时间是否在观察中，through 是已追平的时间：observed 时没有记录可确认截至 through 没有重启；"+
			"partial 或 unobservable 时没有记录不代表没有重启，missing 列出哪台主机的哪种对象看不到、为什么。"+
			"遇到服务级或无主机的宕机告警，可省略 host，把服务名或实例名填到 name，在所有 Edge 的记录里按名称子串查找。记录可能只有停止时间（尚未拉起），停止方式看 reason、退出码和信号。"+
			"当前运行状态用指标、存活检查或服务状态确认。"+
			"何时用：告警或故障时间附近，确认相关服务是否崩溃重启过（重启快的话指标和存活检查可能看不出）。",
		restartsSchema, t.runRestarts)
}

// runRestarts resolves host to a device id through GET /api/v1/devices (an unknown host is a
// user error naming it), calls GET /api/v1/restarts with the window and filters, and gives the
// model at most maxRestartItems records (newest first; total and truncated when cut) with times in
// the clock's zone, downtime in seconds, and the coverage. With no records it concludes in one
// sentence: observed coverage confirms no restart, limited to Through when the window ends over
// two minutes later. Missing coverage keeps the conclusion qualified by the host, form and reason;
// unknown coverage says the observation status cannot be determined.
func (t *toolset) runRestarts(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		timeArgs
		Host         string `json:"host"`
		Name         string `json:"name"`
		Object       string `json:"object"`
		NodeID       *int64 `json:"node_id"`
		AbnormalOnly bool   `json:"abnormal_only"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	if a.LookbackMinutes != nil && (*a.LookbackMinutes < 1 || *a.LookbackMinutes > 129600) {
		return agent.ToolResult{}, userError("lookback_minutes 必须在 1 到 129600 之间")
	}
	w, err := t.resolveWindow(a.timeArgs, defaultRestartLookback)
	if err != nil {
		return agent.ToolResult{}, err
	}
	if !w.start.Before(w.end) || w.end.Sub(w.start) > 90*24*time.Hour {
		return agent.ToolResult{}, userError("时间窗口必须为正，且不能超过 90 天")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	q := url.Values{"from": {w.start.Format(time.RFC3339)}, "to": {w.end.Format(time.RFC3339)}, "limit": {strconv.Itoa(maxRestartItems)}}
	var subjects []string
	if host := strings.TrimSpace(a.Host); host != "" {
		var devices struct {
			Items []deviceView `json:"items"`
		}
		if err := t.get(ctx, user, "/api/v1/devices", nil, &devices); err != nil {
			return agent.ToolResult{}, err
		}
		found := false
		for _, d := range devices.Items {
			if strings.EqualFold(host, d.Name) || strings.EqualFold(host, d.Facts.Hostname) {
				q.Set("device_id", strconv.FormatInt(d.ID, 10))
				subjects = append(subjects, "主机「"+d.Name+"」")
				found = true
				break
			}
		}
		if !found {
			return agent.ToolResult{}, userError("没有名为「%s」的设备", host)
		}
	}
	if a.Object != "" {
		q.Set("object", a.Object)
		subjects = append(subjects, "对象「"+a.Object+"」")
	}
	if a.NodeID != nil {
		if *a.NodeID <= 0 {
			return agent.ToolResult{}, userError("node_id 必须是正整数")
		}
		q.Set("node_id", strconv.FormatInt(*a.NodeID, 10))
		subjects = append(subjects, fmt.Sprintf("拓扑节点 %d", *a.NodeID))
	}
	if len(subjects) == 0 {
		subjects = append(subjects, "全部对象")
	}
	subject := strings.Join(subjects, "、")
	if a.Name != "" {
		q.Set("name", a.Name)
		subject += "中名称包含「" + a.Name + "」的对象"
	}
	if a.AbnormalOnly {
		q.Set("abnormal", "true")
		subject += "的异常重启"
	}
	var response struct {
		Items    []map[string]any `json:"items"`
		Total    int              `json:"total"`
		Coverage map[string]any   `json:"coverage"`
	}
	if err := t.get(ctx, user, "/api/v1/restarts", q, &response); err != nil {
		return agent.ToolResult{}, err
	}
	var through time.Time
	if text := kubeStr(response.Coverage, "through"); text != "" {
		if at, err := time.Parse(time.RFC3339, text); err == nil {
			through = at
			response.Coverage["through"] = t.formatTime(at)
		}
	}
	for _, item := range response.Items {
		for key, value := range item {
			item[key] = t.leaf(key, value)
		}
		item["downtime_seconds"] = nil
		if ms, ok := item["downtime_ms"].(float64); ok {
			item["downtime_seconds"] = number(ms / 1000)
		}
		delete(item, "downtime_ms")
	}
	for _, value := range kubeList(response.Coverage, "missing") {
		if gap, ok := value.(map[string]any); ok {
			for _, key := range []string{"from", "to"} {
				if text, ok := gap[key].(string); ok {
					if at, err := time.Parse(time.RFC3339, text); err == nil {
						gap[key] = t.formatTime(at)
					}
				}
			}
		}
	}
	out := map[string]any{"from": t.formatTime(w.start), "to": t.formatTime(w.end), "items": response.Items,
		"total": response.Total, "truncated": response.Total > len(response.Items), "coverage": response.Coverage}
	summary := fmt.Sprintf("%s %s：%d 条重启记录", t.span(w), subject, response.Total)
	if len(response.Items) != 0 || t.verdicts.Off {
		return result(out, summary)
	}
	conclusion := t.span(w) + " " + subject + " 确认没有重启记录（已在观察中）"
	if kubeStr(response.Coverage, "state") != "observed" {
		forms := map[string]string{"systemd": "服务", "container": "容器", "process": "监听进程", "pod": "Pod 容器"}
		reasons := map[string]string{"not_applicable": "不适用", "unsupported_os": "系统不支持", "journal_missing": "缺少 journalctl",
			"journal_denied": "无日志读取权限", "stream_failed": "观察流中断", "events_unsupported": "运行时不支持事件流",
			"runtime_not_found": "未找到容器运行时", "edge_outdated": "Edge 版本过旧", "not_observed_yet": "尚未开始观察", "not_pulled": "记录尚未拉取",
			"read_failed": "读取失败", "list_truncated": "Pod 列表不完整", "retention": "记录已超出保留期",
			"gap:edge_down": "Edge 曾停机", "gap:journal_rotated": "历史日志已轮换", "gap:stream_failed": "观察流曾中断", "gap:buffer_lost": "缓冲记录已丢失",
			"gap:pull_failed": "记录曾拉取失败"}
		var missing []string
		for _, value := range kubeList(response.Coverage, "missing") {
			gap, _ := value.(map[string]any)
			host, form, reason := kubeStr(gap, "host_name"), kubeStr(gap, "form"), kubeStr(gap, "reason")
			if host == "" {
				host = kubeStr(gap, "host")
			}
			if text := forms[form]; text != "" {
				form = text
			}
			if text := reasons[reason]; text != "" {
				reason = text
			}
			missing = append(missing, strings.TrimSpace(host+" "+form+" "+reason))
		}
		why := "无法判断是否在观察中"
		if len(missing) > 0 {
			why = strings.Join(missing, "；")
		}
		conclusion = t.span(w) + " " + subject + " 没有重启记录，但这段时间无法完整观察：" + why
	} else if !through.IsZero() && w.end.After(through) {
		conclusion = t.span(w) + " " + subject + " 截至 " + t.formatTime(through) + " 确认没有重启记录，之后的记录还没取到"
	}
	return concluded(out, summary, conclusion)
}
