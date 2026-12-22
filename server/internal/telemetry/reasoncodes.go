package telemetry

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"picus/internal/textutil"
)

// ReasonCodes lists the reason codes of services, components and page warnings, for checking
// that the console words each one.
func ReasonCodes() (services, components, warnings []string) {
	return []string{"metrics_stale", "error_rate", "error_rate_unavailable", "error_rate_missing", "request_rate_unavailable", "no_requests", "no_recent_samples", "no_inbound_requests", "service_offline", "slow_p99", "slow_p99_unconfirmed", "downstream_down"},
		[]string{"liveness_up", "liveness_partial", "liveness_down", "logs_only", "liveness_process_seen"},
		[]string{"no_trace_metrics", "trace_probe_unavailable", "trace_metrics_stale", "ambiguous_callers", "loki_failed", "history_unreadable", "error_rate_unavailable", "error_trend_unavailable"}
}

// CapabilityCodes lists the reason codes of the capability probe, for checking that
// the console words each one.
func CapabilityCodes() []string {
	return []string{
		"telemetry.prometheus_not_configured",
		"telemetry.prometheus_url_invalid",
		"telemetry.query_timeout",
		"telemetry.source_unreachable",
		"telemetry.query_invalid",
		"telemetry.query_rejected",
		"telemetry.capabilities_auth_rejected",
		"telemetry.upstream_error",
		"telemetry.bad_response",
		"telemetry.response_too_large",
		"telemetry.capabilities_pod_labels_unavailable",
		"telemetry.capabilities_devices_unavailable",
		"telemetry.capabilities_source_changed",
		"telemetry.capabilities_probe_timeout",
	}
}

// ReasonText words a reason code of a service, a component or a page warning in Chinese, as the
// agent's tools give it to the model; the console words the same codes itself.
func ReasonText(code string, params map[string]any) string {
	const staleCause = "（Tempo 的 metrics-generator 可能已停止、它到 Prometheus 的写入中断，或所有服务都已长时间没有上报调用链）；请求量、错误率和延迟暂时未知"
	switch code {
	case "metrics_stale":
		return "调用链指标缺失或已停止更新"
	case "service_offline":
		at, _ := params["since"].(string)
		if at == "" {
			return "服务已下线"
		}
		return "服务已下线（" + at + "）"
	case "error_rate":
		percent, _ := params["percent"].(string)
		return "错误率 " + percent + "%"
	case "error_rate_unavailable":
		return "错误率查询失败或只返回了部分数据"
	case "error_trend_unavailable":
		return "错误率趋势查询失败或只返回了部分数据"
	case "error_rate_missing":
		return "本服务有请求，缺少可用的错误率指标"
	case "request_rate_unavailable":
		return "有近期样本，暂时无法计算请求速率"
	case "slow_p99":
		seconds, _ := params["seconds"].(string)
		return "P99 延迟 " + seconds + " 秒"
	case "slow_p99_unconfirmed":
		seconds, _ := params["seconds"].(string)
		return "P99 延迟 " + seconds + " 秒，操作级样本不足以确认服务变慢"
	case "downstream_down":
		var names []string
		switch values := params["names"].(type) {
		case []string:
			names = values
		case []any:
			names = make([]string, len(values))
			for i, value := range values {
				names[i], _ = value.(string)
			}
		}
		return "下游 " + strings.Join(names, "、") + " 故障"
	case "no_inbound_requests":
		return "只发出调用，没有收到请求"
	case "no_requests", "no_recent_samples", "trace_metrics_stale":
		minutes, hasMinutes := 0, true
		switch value := params["minutes"].(type) {
		case int:
			minutes = value
		case float64:
			minutes = int(value)
		default:
			hasMinutes = false
		}
		if code == "no_requests" {
			return fmt.Sprintf("最近 %d 分钟没有请求", minutes)
		}
		if code == "no_recent_samples" {
			const reason = "近期没有样本，流量未知"
			if hasMinutes {
				return fmt.Sprintf("%s（上次样本在 %d 分钟前）", reason, minutes)
			}
			return reason
		}
		if over, _ := params["over"].(bool); over {
			return fmt.Sprintf("调用链指标已经超过 %d 分钟没有更新", minutes) + staleCause
		}
		return fmt.Sprintf("调用链指标已经 %d 分钟没有更新", minutes) + staleCause
	case "trace_probe_unavailable":
		return "无法识别调用链指标方言，已按默认方言查询，部分服务可能缺失"
	case "no_trace_metrics":
		return "还没有调用链指标：Prometheus 中还没有可用的 span 指标，或还没有服务上报调用链"
	case "ambiguous_callers":
		return "存在同名服务，而调用关系指标缺少命名空间 / 环境标签，无法区分调用方，这些调用没有列入依赖；请在 Tempo 的 service_graphs 里配置 dimensions 并开启 enable_client_server_prefix"
	case "loki_failed":
		message, _ := params["error"].(string)
		return "Loki 查询失败，只有日志的组件没有列出：" + message
	case "history_unreadable":
		message, _ := params["error"].(string)
		return fmt.Sprintf("读不到 %v 天内更早的调用链指标，只列出当前时间范围里有请求的服务，之前出现过、现在没有请求的服务可能没有列出：", params["days"]) + message
	case "liveness_up":
		return "只有存活检查：存活"
	case "liveness_partial":
		return "只有存活检查：部分异常"
	case "liveness_down":
		return "只有存活检查：抓取失败"
	case "logs_only":
		return "只有日志，未接入调用链"
	case "liveness_process_seen":
		return "只有日志；在装了 Edge 的主机上看到同名进程在监听，但无法确认就是这个服务"
	default:
		return ""
	}
}

// CapabilityText words a capability probe's problem code in Chinese, as the agent's tool gives
// it to the model (and as Capabilities.Error keeps it).
func CapabilityText(code string, params map[string]any) string {
	switch code {
	case "telemetry.prometheus_not_configured":
		return "没有配置 Prometheus 的地址"
	case "telemetry.prometheus_url_invalid":
		return "Prometheus 的地址不合法，请到「设置 → 数据源」修改"
	case "telemetry.query_timeout":
		return "Prometheus 查询超时"
	case "telemetry.source_unreachable":
		return "连接 Prometheus 异常"
	case "telemetry.query_invalid", "telemetry.query_rejected":
		return "探测查询被拒绝"
	case "telemetry.capabilities_auth_rejected":
		return "Prometheus 或 Grafana 拒绝了认证"
	case "telemetry.upstream_error", "telemetry.bad_response":
		return "Prometheus 返回了无法识别的结果"
	case "telemetry.response_too_large":
		return "结果太大（超过 32 MB），请缩小时间范围或加筛选条件"
	case "telemetry.capabilities_pod_labels_unavailable":
		return "标签查询失败，无法判断是否有 Pod 维度"
	case "telemetry.capabilities_devices_unavailable":
		return "读取设备列表失败"
	case "telemetry.capabilities_source_changed":
		return "探测期间指标数据源已切换，请重试"
	case "telemetry.capabilities_probe_timeout":
		if cached, _ := params["cached"].(bool); cached {
			return "本次探测超时，显示的是上一次的结果"
		}
		return "本次探测超时"
	default:
		const fallback = "无法完成指标能力探测"
		if code == "" {
			return fallback
		}
		var fields []string
		for _, key := range slices.Sorted(maps.Keys(params)) {
			fields = append(fields, key+"="+fmt.Sprint(params[key]))
		}
		if len(fields) > 0 {
			code += "：" + strings.Join(fields, ", ")
		}
		message := fallback + "（" + code + "）"
		const maxRunes = 300
		if utf8.RuneCountInString(message) > maxRunes {
			return textutil.ClipRunes(message, maxRunes-1) // Leave room for the ellipsis.
		}
		return message
	}
}
