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
	"picus/internal/restarts"
)

const (
	defaultRestartLookback = 24 * 60 // minutes
	maxRestartItems        = 50
)

const restartsSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "host": {"type": "string", "description": "设备名或主机名，忽略大小写、精确匹配。省略时可跨 Edge 查询。"},
    "name": {"type": "string", "description": "服务单元、容器、进程或 Pod 名的子串，忽略大小写。无主机的告警可只给服务名或实例名。"},
    "object": {"type": "string", "description": "用结果的 object_key 精确查单个对象。"},
    "node_id": {"type": "integer", "minimum": 1, "description": "筛选关联到此拓扑节点的对象。"},
    "abnormal_only": {"type": "boolean", "description": "true 只查崩溃、信号、OOM、看门狗超时、放弃拉起等异常重启。"},
    "lookback_minutes": {"type": "integer", "minimum": 1, "maximum": 129600, "description": "回看分钟数，默认 1440（24 小时）。与 start 二选一。"},
    "start": {"type": "string", "description": "开始时间，RFC3339。"},
    "end": {"type": "string", "description": "结束时间，RFC3339，默认现在。"}
  }
}`

func (t *toolset) getRestarts() agent.Tool {
	return tool("get_restarts", "主机", []string{"进程重启", "崩溃", "restart", "systemd", "OOM"},
		brief("要确认服务、容器、Pod 或进程在某段时间里是否挂过、被自动拉起过时用：返回重启记录（挂掉时间、拉起时间、原因）；不说明现在是否在运行。"),
		"查告警前后 systemd 服务、容器、Pod 容器或无守护的监听进程的停止和拉起，即使几秒内恢复。当前状态查指标、存活检查或服务状态。"+
			"down_at 是停止时间，up_at 是拉起时间（可能缺失），downtime_seconds 是中断秒数。reason 含 exit-code（非零退出）、signal（信号终止）、core-dump、oom-kill、watchdog、timeout、start-limit-hit（放弃拉起）、success（正常退出）、stopped（被停止），结合退出码和信号判断。"+
			"trigger 区分 auto 自动、manual 人为、unknown 未知。source 区分 passive 被动观察、hook 钩子、backfill 补记、kube。precision 为 exact 精确、down_upper_bound 停止时间上界或 count_only 只观察到次数变化。"+
			"coverage.state 为 observed 且无记录时，可确认截至 through 无重启。partial 或 unobservable 时重启情况可能未知，missing 列主机、对象类型和原因。truncated=true 表示只返回部分记录。",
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
	// Keep the tool result compact. The console also receives the per-form interval history.
	delete(response.Coverage, "forms")
	var through time.Time
	if text := kubeStr(response.Coverage, "through"); text != "" {
		if at, err := time.Parse(time.RFC3339, text); err == nil {
			through = at
			response.Coverage["through"] = t.formatTime(at)
		}
	}
	var targets []agent.Target
	for _, item := range response.Items {
		labels := map[string]string{}
		attrs, _ := item["attrs"].(map[string]any)
		for _, fields := range []map[string]any{attrs, item} {
			for key, value := range fields {
				if name, ok := value.(string); ok && name != "" {
					labels[key] = name
				}
			}
		}
		var objectLabel string
		switch labels["form"] {
		case restarts.FormSystemd:
			objectLabel = "unit"
		case restarts.FormContainer:
			objectLabel = "container"
		case restarts.FormProcess:
			objectLabel = "groupname"
		case restarts.FormPod:
			// The restart record's attrs.host names the cluster for a pod.
			if cluster := kubeStr(attrs, "host"); cluster != "" {
				labels["cluster"] = cluster
				if kubeStr(item, "host") == "" {
					delete(labels, "host")
				}
			}
		}
		if objectLabel != "" && labels[objectLabel] == "" {
			labels[objectLabel] = labels["name"]
		}
		targets = appendTarget(targets, labels)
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
		return w.withTargets(targets)(result(out, summary))
	}
	conclusion := t.span(w) + " " + subject + " 确认没有重启记录（已在观察中）"
	if kubeStr(response.Coverage, "state") != "observed" {
		forms := map[string]string{"systemd": "服务", "container": "容器", "process": "监听进程", "pod": "Pod 容器"}
		reasons := map[string]string{"not_applicable": "不适用", "unsupported_os": "系统不支持", "journal_missing": "缺少 journalctl",
			"journal_denied": "无日志读取权限", "stream_failed": "观察流中断", "events_unsupported": "运行时不支持事件流",
			"runtime_not_found": "未找到容器运行时", "edge_outdated": "Edge 版本过旧", "not_observed_yet": "尚未开始观察", "not_pulled": "记录尚未拉取",
			"read_failed": "读取失败", "list_truncated": "Pod 列表不完整", "retention": "记录已超出保留期",
			"gap:edge_down": "Edge 曾停机", "gap:journal_rotated": "历史日志已轮换", "gap:stream_failed": "观察流曾中断", "gap:buffer_lost": "缓冲记录已丢失",
			"gap:state_reset": "Edge 重启观察状态曾重置，之前的缺口未覆盖",
			"gap:read_failed": "部分时段采集失败", "gap:list_truncated": "部分时段 Pod 列表不完整",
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
	return w.withSpan(concluded(out, summary, conclusion))
}
