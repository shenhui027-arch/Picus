package agenttools

import (
	"cmp"
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/anomaly"
	"picus/internal/incidents"
	"picus/internal/investigate/toolsets"
	"picus/internal/rca"
)

const (
	// Keep each brief below its model-facing contract, including caveats about omitted evidence.
	rcaAnomaliesLimit  = 4096
	rcaTracesLimit     = 6144
	rcaCandidatesLimit = 8192
	// Match the log overview's default and widest fault window so all three sources can be compared.
	rcaDefaultMinutes = 30
	rcaMaxMinutes     = 360
	// Long diagnostic prose yields to evidence identities when a brief reaches its byte limit.
	rcaBriefRunes = 120
	// Compact wording leaves room for three candidates and their protected evidence in 8 KiB.
	rcaCompactRunes = 64
	// Two source links per location keep drill-down possible within the brief's byte budget.
	rcaTraceExamples = 2
	// Keep the reviewable top three and enough evidence to support and challenge each one.
	rcaProtectedCandidates = 3
	rcaProtectedSupports   = 2
	rcaProtectedAgainst    = 1
	// Three historical starts retain recurrence context when the 4 KiB metric brief needs compression.
	rcaRecurringEarlierLimit = 3
	rcaAlertRecurringNote    = "告警对象此前也出现过同样的异常，说明这个现象不是这次才开始的；根因仍要以本次的工具结果为准。"
	rcaNote                  = "分数只用于排序，不是概率；这是起点不是结论，需要结合证据人工确认。"
	rcaAmbiguousSummary      = "证据不足：同名服务落在多个作用域"
	// The scope list in the note stays short; the full list is in ambiguous_scope.
	rcaScopeDetailRunes = 160
)

// RCAReasonCodes lists the RCA verdict codes that have console text.
func RCAReasonCodes() []string {
	return []string{rca.VerdictAmbiguousScope, rca.VerdictInsufficientEvidence}
}

const rcaSchema = `{"type":"object","additionalProperties":false,"properties":{
    "service":{"type":"string","description":"告警服务，可省；给出时沿服务图检查上下游依赖。"},
    "namespace":{"type":"string","description":"告警服务的 service namespace，可省；告警带了就照抄，用来区分同名服务。"},
    "environment":{"type":"string","description":"告警服务的部署环境，可省；告警带了就照抄，用来区分同名服务。"},
    "alert_at":{"type":"string","description":"告警触发时刻，RFC3339；调查开场由系统填入，自己调用时可以照抄开场预取结果里的值，不知道就省略。"},
    "start":{"type":"string","description":"故障窗开始，RFC3339，通常是告警前 2 分钟；与 lookback_minutes 二选一。"},
    "end":{"type":"string","description":"故障窗结束，RFC3339，默认现在；恢复后可给恢复时刻。"},
    "lookback_minutes":{"type":"integer","minimum":1,"maximum":360,"default":30}
}}`

type rcaArgs struct {
	Service     string `json:"service"`
	Namespace   string `json:"namespace"`
	Environment string `json:"environment"`
	AlertAt     string `json:"alert_at"`
	timeArgs
	alertAt time.Time
}

type rcaAlertKey struct{}

type rcaAlert struct {
	service, namespace, environment string
	metric                          rca.MetricKind
}

// WithRCAAlert binds the incident's triggering metric to RCA calls for its service and scope.
func WithRCAAlert(ctx context.Context, inc incidents.Incident) context.Context {
	if inc.Service == "" || inc.ObjectKind != "" && inc.ObjectKind != incidents.ObjectService {
		return ctx
	}
	metric := rcaAlertMetric(inc)
	if metric == "" {
		return ctx
	}
	scope := incidents.ScopeOf(inc.Labels)
	return context.WithValue(ctx, rcaAlertKey{}, rcaAlert{inc.Service, scope.ServiceNamespace, scope.Environment, metric})
}

func rcaAlertMetric(inc incidents.Incident) rca.MetricKind {
	name := cmp.Or(inc.Rule, inc.Labels["alertname"])
	// Dependency latency measures a caller's outbound requests.
	if strings.HasPrefix(name, "Dependency") && strings.Contains(name, "Latency") {
		return ""
	}
	if inc.Labels[anomaly.LabelRulePack] == anomaly.RulePackAnomaly {
		switch anomaly.Category(inc.Labels[anomaly.LabelCategory]) {
		case anomaly.CategoryErrorRate:
			return rca.MetricErrorRate
		case anomaly.CategoryLatency:
			return rca.MetricLatency
		}
	}
	if rule, ok := anomaly.RuleForAlert(name); ok {
		switch rule.Profile.OnsetKind {
		case rca.MetricErrorRate, rca.MetricLatency:
			return rule.Profile.OnsetKind
		}
	}
	pattern := toolsets.TracingAlertPattern(name)
	switch {
	case strings.Contains(pattern, "ErrorRate"), strings.Contains(pattern, "5xxRate"):
		return rca.MetricErrorRate
	case strings.Contains(pattern, "Latency"):
		return rca.MetricLatency
	}
	return ""
}

func (t *toolset) rcaRequest(raw json.RawMessage) (rcaArgs, window, url.Values, error) {
	var a rcaArgs
	if err := decodeArgs(raw, &a); err != nil {
		return a, window{}, nil, err
	}
	w, err := t.logWindow(a.timeArgs, rcaDefaultMinutes, rcaMaxMinutes)
	if err != nil {
		return a, w, nil, err
	}
	if w.end.Sub(w.start) > time.Duration(rcaMaxMinutes)*time.Minute {
		return a, w, nil, userError("故障时间窗不能超过 6 小时，请缩短或分段查看")
	}
	a.alertAt = w.start.Add(rca.DefaultAlertLead)
	if a.AlertAt != "" {
		a.alertAt, err = parseTime("alert_at", a.AlertAt)
		if err != nil {
			return a, w, nil, err
		}
	}
	if a.alertAt.Before(w.start) {
		a.alertAt = w.start
	}
	if a.alertAt.After(w.end) {
		a.alertAt = w.end
	}
	q := url.Values{}
	if a.Service != "" {
		q.Set("service", a.Service)
	}
	if a.Namespace = strings.TrimSpace(a.Namespace); a.Namespace != "" {
		q.Set("namespace", a.Namespace)
	}
	if a.Environment = strings.TrimSpace(a.Environment); a.Environment != "" {
		q.Set("environment", a.Environment)
	}
	if a.AlertAt != "" {
		q.Set("alert_at", strconv.FormatInt(a.alertAt.Unix(), 10))
	}
	w.values(q)
	return a, w, q, nil
}

func (t *toolset) serviceAnomalies() agent.Tool {
	return tool("service_anomalies", "指标", []string{"异常检测", "基线", "anomalies", "metrics"},
		brief("要找告警服务及其上下游哪项指标先异常时用：返回故障前后请求量、错误率、延迟和资源的变化起点。"),
		"比较告警服务及其上下游依赖在故障前后的指标：请求量、错误率、P99、边与资源的异常起点区间、形状和状态变化。缺数据列为 missing；预算不足先缩短基线，保留故障窗。先用它找何处先变化，再用调用链或日志补查。分数只用于排序，不是概率；这是起点不是结论。", rcaSchema, t.runServiceAnomalies)
}

func (t *toolset) traceErrorSummary() agent.Tool {
	return tool("trace_error_summary", "调用链", []string{"慢调用", "终止错误", "tracing", "spans"},
		brief("要看故障窗内的调用链错在哪、慢在哪时用：返回错误终止位置和自耗时集中处，并与基线对比。"),
		"汇总故障窗内分片抽样的出错和慢调用链，与避开异常回溯区间的等长基线比较：终止错误的位置及占比，以及自耗时集中的位置。baseline 给出实际对照窗，缺少基线时对照未知。旁支单列，不计作根因支持；每处保留至多两个调用链编号，可用 get_trace 补查。sampling、incomplete、missing 说明覆盖范围，未采到不等于正常。分数只用于排序，不是概率；这是起点不是结论。", rcaSchema, t.runTraceErrorSummary)
}

func (t *toolset) getRCACandidates() agent.Tool {
	return tool("get_rca_candidates", "根因分析", []string{"故障归因", "下游依赖", "RCA", "root cause"},
		brief("要知道一次告警最可能是哪个下游依赖导致时用：合并指标、调用链和日志，返回带支持与反证的根因候选。", agent.RoleInvestigation),
		"从告警服务出发，合并指标异常起点、调用链终止错误与自耗时、受影响范围的日志模板，按确定性规则列出根因候选、各信号名次、支持与反证、被排除对象和盲区。任何一路不可用都列为未知，不当作正常。候选的 sample_refs 可直接交给本次运行的 log_samples，trace_ids 可交给 get_trace。先尝试推翻首位候选，再决定结论。分数只用于排序，不是概率；这是起点不是结论。", rcaSchema, t.runRCACandidates)
}
