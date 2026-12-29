package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/telemetry"
)

const serviceOverviewSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "lookback_minutes": {"type": "integer", "minimum": 1, "maximum": 44640, "description": "查询范围的分钟数，默认 60。服务发现至少回看 24 小时，请求量、错误率和延迟固定取最近 5 分钟。"},
    "service": {"type": "string", "description": "按名称精确查一个服务或组件，忽略大小写。"},
    "top_error_rate": {"type": "integer", "minimum": 1, "maximum": 20, "description": "近 5 分钟入站请求错误率前 N 名。全量降序，排除无请求和缺失值，与 service 互斥。"}
  }
}`

func (t *toolset) getServiceOverview() agent.Tool {
	return tool("get_service_overview", "应用性能", []string{"服务错误率排行", "服务健康", "故障总览", "service health", "RED"},
		brief("当前服务错误率排行用 top_error_rate。查服务健康时返回状态、请求量、错误率、P99 和下游依赖的状态。", agent.RoleAssistant, agent.RoleInvestigation),
		"当前服务错误率排行必须传 top_error_rate，直接取前 N 名，用 service_label 展示，勿合并命名空间或环境。默认只列一份排行；如需明细，共用本次证据与顺序。排行只返回服务身份、status、rps、error_rate（0–1），total 是筛选前的服务数。"+
			"调查起步时查服务当前健康和异常下游。services 是有调用链的服务，含状态和原因、rps（次/秒）、error_rate（0–1）、p99_seconds（秒）、实例数和下游状态。"+
			"状态 ok 正常，degraded 降级，down 故障，unknown 指标停更或缺失。idle 需结合原因和 rps 判断：rps 为 0 是确认零请求，为 null 是近期没有可用样本或速率、流量未知。无请求时错误率和延迟为 null。warnings 说明指标缺失。trace_metrics 给出当前指标名、延迟单位和查询匹配器。"+
			"status_counts 单独计数：idle 是确认零请求，traffic_unknown 是局部流量未知。"+
			"components 是从日志或 Prometheus 抓取发现的组件，含总数、角色计数 role_counts 和存活计数 liveness_counts（up 存活、partial 部分异常、down 无响应、unknown 未知）。"+
			"角色有 application（业务应用，待接入调用链）、middleware（中间件）、observability（观测或平台组件）、system（系统组件）。listed 默认只列 down 和 partial，详情含 role、checks、主机和中间件实例；scrape 检查的 fail 表示 Prometheus 抓取失败，业务是否可用需要其他证据。",
		serviceOverviewSchema, t.runServiceOverview)
}

// overviewCheck is one piece of evidence behind a component's liveness.
type overviewCheck struct {
	Kind     string `json:"kind"`
	State    string `json:"state"`
	Instance string `json:"instance,omitempty"`
	Host     string `json:"host,omitempty"`
	Port     int    `json:"port,omitempty"`
	Process  string `json:"process,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// overviewComponent is a component as /telemetry/services lists it.
type overviewComponent struct {
	Name         string          `json:"name"`
	Environment  string          `json:"environment"`
	Evidence     []string        `json:"evidence"`
	Liveness     string          `json:"liveness"`
	Checks       []overviewCheck `json:"checks"`
	ReasonCode   string          `json:"reason_code"`
	ReasonParams map[string]any  `json:"reason_params"`
	Runtime      string          `json:"runtime"`
	Role         string          `json:"role"`
	Places       []struct {
		Name string `json:"name"`
	} `json:"places"`
	Middleware []struct {
		Name string `json:"name"`
	} `json:"middleware"`
}

const (
	maxComponentChecks = 5
	maxComponentPlaces = 5
)

// componentOut is a component as the model reads it.
type componentOut struct {
	Name        string          `json:"name"`
	Liveness    string          `json:"liveness"`
	Reason      string          `json:"reason,omitempty"`
	Evidence    []string        `json:"evidence"`
	Environment string          `json:"environment,omitempty"`
	Runtime     string          `json:"runtime,omitempty"`
	Role        string          `json:"role"`
	Places      []string        `json:"places,omitempty"`
	Middleware  []string        `json:"middleware,omitempty"`
	Checks      []overviewCheck `json:"checks,omitempty"`
}

func newComponentOut(c overviewComponent) componentOut {
	checks := c.Checks
	sort.SliceStable(checks, func(i, j int) bool { return checks[i].State == "fail" && checks[j].State != "fail" })
	if len(checks) > maxComponentChecks {
		checks = checks[:maxComponentChecks]
	}
	out := componentOut{Name: c.Name, Liveness: c.Liveness, Reason: telemetry.ReasonText(c.ReasonCode, c.ReasonParams),
		Evidence: c.Evidence, Environment: c.Environment, Runtime: c.Runtime, Role: c.Role, Checks: checks}
	for i, p := range c.Places {
		if i == maxComponentPlaces {
			out.Places = append(out.Places, fmt.Sprintf("等共 %d 处", len(c.Places)))
			break
		}
		out.Places = append(out.Places, p.Name)
	}
	for _, mw := range c.Middleware {
		out.Middleware = append(out.Middleware, mw.Name)
	}
	return out
}

// componentsOut tells the model about the components: counts, and only the ones it must look at.
type componentsOut struct {
	Total          int            `json:"total"`
	LivenessCounts map[string]int `json:"liveness_counts"`
	RoleCounts     map[string]int `json:"role_counts"`
	// Listed are the components whose liveness failed, or the one asked for by name.
	Listed []componentOut `json:"listed"`
	Note   string         `json:"note,omitempty"`
}

// ServiceErrorRanking is the current inbound error-rate ranking shared with the UI.
type ServiceErrorRanking struct {
	Window        windowOut         `json:"window"`
	RateWindowSec int               `json:"rate_window_seconds"`
	TraceMetrics  map[string]string `json:"trace_metrics,omitempty"`
	Total         int               `json:"total"`
	TopErrorRate  int               `json:"top_error_rate"`
	Services      []RankedService   `json:"services"`
	Warnings      []string          `json:"warnings,omitempty"`
	Note          string            `json:"note,omitempty"`
}

// RankedService preserves the source precision and the full service identity.
type RankedService struct {
	TraceMetrics map[string]string `json:"trace_metrics,omitempty"`
	ServiceLabel string            `json:"service_label"`
	Name         string            `json:"name"`
	Namespace    string            `json:"namespace"`
	Environment  string            `json:"environment"`
	Status       string            `json:"status"`
	RPS          float64           `json:"rps"`
	ErrorRate    float64           `json:"error_rate"`
}

type serviceOverviewResponse struct {
	Total int `json:"total"`
	Items []struct {
		Name         string               `json:"name"`
		TraceMetrics map[string]string    `json:"trace_metrics"`
		Namespace    string               `json:"namespace"`
		Environment  string               `json:"environment"`
		Status       string               `json:"status"`
		ReasonCode   string               `json:"reason_code"`
		ReasonParams map[string]any       `json:"reason_params"`
		RPS          *float64             `json:"rps"`
		ErrorRate    *float64             `json:"error_rate"`
		P99Seconds   *float64             `json:"p99_seconds"`
		Instances    *int                 `json:"instances"`
		Dependencies []overviewDependency `json:"dependencies"`
	} `json:"items"`
	Components    []overviewComponent `json:"components"`
	WindowSeconds int                 `json:"window_seconds"`
	TraceMetrics  map[string]string   `json:"trace_metrics"`
	Warnings      []struct {
		Code   string         `json:"code"`
		Params map[string]any `json:"params"`
	} `json:"warnings"`
}

type overviewDependency struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

type overviewService struct {
	Name         string               `json:"name"`
	TraceMetrics map[string]string    `json:"trace_metrics,omitempty"`
	Status       string               `json:"status"`
	Reason       string               `json:"reason,omitempty"`
	RPS          any                  `json:"rps"`
	ErrorRate    any                  `json:"error_rate"`
	P99Seconds   any                  `json:"p99_seconds"`
	Instances    *int                 `json:"instances"`
	Namespace    string               `json:"namespace,omitempty"`
	Environment  string               `json:"environment,omitempty"`
	Dependencies []overviewDependency `json:"dependencies,omitempty"`
}

type serviceOverviewOutput struct {
	Window        windowOut         `json:"window"`
	RateWindowSec int               `json:"rate_window_seconds"`
	TraceMetrics  map[string]string `json:"trace_metrics,omitempty"`
	Total         int               `json:"total"`
	StatusCounts  map[string]int    `json:"status_counts"`
	Services      []overviewService `json:"services"`
	Components    componentsOut     `json:"components"`
	Warnings      []string          `json:"warnings,omitempty"`
	Note          string            `json:"note,omitempty"`
}

func (t *toolset) runServiceOverview(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		LookbackMinutes *int   `json:"lookback_minutes"`
		Service         string `json:"service"`
		TopErrorRate    *int   `json:"top_error_rate"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	win, err := t.resolveWindow(timeArgs{LookbackMinutes: a.LookbackMinutes}, defaultLookbackM)
	if err != nil {
		return agent.ToolResult{}, err
	}
	q := url.Values{}
	win.values(q)
	want := strings.TrimSpace(a.Service)
	if n := a.TopErrorRate; n != nil {
		if *n < 1 || *n > 20 || want != "" {
			return agent.ToolResult{}, userError("top_error_rate 需要是 1 到 20 的整数，不能与 service 同时使用")
		}
		// The service page sorts the full snapshot before slicing, with missing rates last.
		q.Set("page", "1")
		q.Set("page_size", strconv.Itoa(*n))
		q.Set("sort", "error_rate")
		q.Set("order", "desc")
	}
	var resp serviceOverviewResponse
	if err := t.get(ctx, user, "/api/v1/telemetry/services", q, &resp); err != nil {
		return agent.ToolResult{}, err
	}
	var warnings []string
	var probeWarning string
	for _, warning := range resp.Warnings {
		message := telemetry.ReasonText(warning.Code, warning.Params)
		warnings = append(warnings, message)
		if warning.Code == "trace_probe_unavailable" {
			probeWarning = message
		}
	}
	// The requested lookback discovers services. Health observations only cover the rate window.
	observed := window{start: win.end.Add(-time.Duration(resp.WindowSeconds) * time.Second), end: win.end}
	if n := a.TopErrorRate; n != nil {
		return resp.errorRanking(observed, *n, warnings, probeWarning)
	}

	out, names, targets := resp.overview(win, want)
	out.Warnings = warnings
	if probeWarning != "" {
		return partialServiceOverview(observed, targets, out, probeWarning)
	}
	if want != "" && out.Total == 0 && out.Components.Total == 0 {
		if len(names) == 0 {
			return agent.ToolResult{}, userError("没有找到服务「%s」：当前没有发现任何服务", want)
		}
		const listed = 30
		shown := names
		if len(shown) > listed {
			shown = shown[:listed]
		}
		return agent.ToolResult{}, userError("没有找到服务「%s」，当前发现的服务和组件有：%s%s", want, strings.Join(shown, "、"), moreSuffix(len(names), listed))
	}
	if out.Total == 0 && out.Components.Total == 0 {
		out.Note = "没有发现任何服务：还没有服务上报调用链或日志，或数据源没有数据。"
		if t.verdicts.Off {
			return win.withSpan(result(out, summaryNoServices))
		}
		return win.withSpan(concluded(out, summaryNoServices, noDataConclusion("get_service_overview", "全部服务", t.span(win), "服务监控",
			"没有发现任何服务", "可能是还没有服务上报调用链或日志，或数据源没有数据。", out.Warnings...)))
	}

	summary := out.summary(want)
	finish := observed.withTargets(targets)
	if verdict := t.serviceOverviewVerdict(&out, want, observed); verdict != "" {
		return finish(concluded(out, summary, verdict))
	}
	return finish(result(out, summary))
}

func partialServiceOverview(win window, targets []agent.Target, value any, warning string) (agent.ToolResult, error) {
	res, err := result(value, warning)
	res.Observation = agent.ObservationPartialScan
	return win.withTargets(targets)(res, err)
}

func (resp *serviceOverviewResponse) errorRanking(win window, n int, warnings []string, probeWarning string) (agent.ToolResult, error) {
	ranking := ServiceErrorRanking{
		Window: win.out(), RateWindowSec: resp.WindowSeconds, TraceMetrics: resp.TraceMetrics,
		Total: resp.Total, TopErrorRate: n, Services: []RankedService{}, Warnings: warnings,
	}
	var targets []agent.Target
	// Escape only delimiters, keeping non-ASCII labels readable.
	escape := strings.NewReplacer("%", "%25", "/", "%2F")
	for _, item := range resp.Items {
		if item.RPS == nil || *item.RPS <= 0 || item.ErrorRate == nil {
			continue
		}
		label := escape.Replace(item.Name)
		if item.Namespace != "" || item.Environment != "" {
			label = escape.Replace(item.Namespace) + "/" + escape.Replace(item.Environment) + "/" + label
		}
		ranking.Services = append(ranking.Services, RankedService{
			TraceMetrics: item.TraceMetrics,
			ServiceLabel: label, Name: item.Name, Namespace: item.Namespace, Environment: item.Environment,
			Status: item.Status, RPS: *item.RPS, ErrorRate: *item.ErrorRate,
		})
		targets = appendTarget(targets, map[string]string{
			"service_name": item.Name, "service_namespace": item.Namespace, "deployment_environment": item.Environment,
		})
	}
	if probeWarning != "" {
		return partialServiceOverview(win, targets, ranking, probeWarning)
	}
	if len(ranking.Services) == 0 {
		ranking.Note = "没有同时具备入站请求和可用错误率的服务。"
		return win.withSpan(result(ranking, summaryNoData))
	}
	return win.withTargets(targets)(result(ranking, fmt.Sprintf("近 %d 秒服务入站错误率前 %d 名", resp.WindowSeconds, len(ranking.Services))))
}

func (resp *serviceOverviewResponse) overview(win window, want string) (serviceOverviewOutput, []string, []agent.Target) {
	out := serviceOverviewOutput{
		Window: win.out(), RateWindowSec: resp.WindowSeconds, TraceMetrics: resp.TraceMetrics, StatusCounts: map[string]int{}, Services: []overviewService{},
		Components: componentsOut{
			LivenessCounts: map[string]int{}, Listed: []componentOut{},
			RoleCounts: map[string]int{"application": 0, "middleware": 0, "observability": 0, "system": 0},
		},
	}
	var targets []agent.Target
	var names []string
	for _, item := range resp.Items {
		names = append(names, item.Name)
		if want != "" && !strings.EqualFold(item.Name, want) {
			continue
		}
		targets = appendTarget(targets, map[string]string{
			"service_name": item.Name, "service_namespace": item.Namespace, "deployment_environment": item.Environment,
		})
		s := overviewService{
			TraceMetrics: item.TraceMetrics,
			Name:         item.Name, Status: item.Status, Reason: telemetry.ReasonText(item.ReasonCode, item.ReasonParams),
			RPS: numberPtr(item.RPS), ErrorRate: numberPtr(item.ErrorRate),
			P99Seconds: numberPtr(item.P99Seconds), Instances: item.Instances, Namespace: item.Namespace, Environment: item.Environment,
			Dependencies: item.Dependencies,
		}
		out.Services = append(out.Services, s)
		status := item.Status
		if telemetry.IsTrafficUnknown(item.ReasonCode) || (status == "idle" && item.RPS == nil) {
			status = "traffic_unknown"
		}
		out.StatusCounts[status]++
	}
	out.Total = len(out.Services)
	if out.Total == 1 && out.Services[0].TraceMetrics != nil {
		out.TraceMetrics = out.Services[0].TraceMetrics
		out.Services[0].TraceMetrics = nil
	}

	comps := &out.Components
	for _, c := range resp.Components {
		names = append(names, c.Name)
		if want != "" && !strings.EqualFold(c.Name, want) {
			continue
		}
		comps.Total++
		comps.LivenessCounts[c.Liveness]++
		comps.RoleCounts[c.Role]++
		// Normal and unjudgeable ones are only counted: the model gets the conclusion, not the list.
		if want != "" || c.Liveness == "down" || c.Liveness == "partial" {
			comps.Listed = append(comps.Listed, newComponentOut(c))
		}
	}
	if rest := comps.Total - len(comps.Listed); rest > 0 {
		comps.Note = fmt.Sprintf("其余 %d 个组件的存活检查通过或结果未知，详情可按名称用 service 参数查询。", rest)
	}
	return out, names, targets
}

func (out *serviceOverviewOutput) summary(want string) string {
	comps := &out.Components
	var summary string
	if out.Total > 0 || want == "" {
		summary = fmt.Sprintf("%d 个服务", out.Total)
		var parts []string
		for _, entry := range []struct{ status, label string }{
			{"down", "down"}, {"degraded", "degraded"}, {"unknown", "unknown"}, {"ok", "ok"},
			{"idle", "确认零请求"}, {"traffic_unknown", "流量未知"},
		} {
			if n := out.StatusCounts[entry.status]; n > 0 {
				parts = append(parts, fmt.Sprintf("%s %d", entry.label, n))
			}
		}
		if len(parts) > 0 {
			summary += "：" + strings.Join(parts, "、")
		}
	}
	if comps.Total > 0 {
		part := fmt.Sprintf("%d 个组件", comps.Total)
		if want != "" && out.Total == 0 {
			part = "组件 " + comps.Listed[0].Name
			if comps.Listed[0].Role == "application" {
				part += "，待接入调用链"
			}
		} else if pending := comps.RoleCounts["application"]; pending > 0 {
			part += fmt.Sprintf("，其中 %d 个业务应用待接入调用链", pending)
		}
		var parts []string
		for _, liveness := range []string{"down", "partial", "up", "unknown"} {
			if n := comps.LivenessCounts[liveness]; n > 0 {
				parts = append(parts, fmt.Sprintf("%s %d", liveness, n))
			}
		}
		if len(parts) > 0 {
			part += "（liveness " + strings.Join(parts, "、") + "）"
		}
		if summary == "" {
			summary = part
		} else {
			summary += "；另有 " + part
		}
	}
	return summary
}

func (t *toolset) serviceOverviewVerdict(out *serviceOverviewOutput, want string, win window) string {
	comps := &out.Components
	// Nothing wrong: every traced service and each of its dependencies ok (idle is not: a service that
	// stops being called may be the fault), no component failing its liveness, no warning of missing data.
	// A component is listed when its liveness failed, or when it is the one asked for.
	askedComponent := want != "" && out.Total == 0 && len(comps.Listed) == 1
	componentsFine := len(comps.Listed) == 0 || askedComponent && comps.Listed[0].Liveness == "up"
	if t.verdicts.Off || len(out.Warnings) > 0 || !componentsFine {
		return ""
	}
	healthy, deps := true, 0
	names := make([]string, 0, len(out.Services))
	for _, s := range out.Services {
		healthy = healthy && s.Status == "ok"
		for _, d := range s.Dependencies {
			healthy = healthy && d.Status == "ok"
			deps++
		}
		names = append(names, s.Name)
	}
	if !healthy {
		return ""
	}
	const listed = 30
	var found string
	subject := "全部服务"
	switch {
	case askedComponent:
		subject, found = "组件 "+comps.Listed[0].Name, "存活检查为 up"
		if comps.Listed[0].Role == "application" {
			found += "，待接入调用链"
		}
	case want != "":
		subject, found = "服务 "+names[0], "状态为 ok"
	case len(names) == 0:
		found = "没有接入调用链的服务"
	default:
		found = fmt.Sprintf("%d 个服务（%s%s）状态均为 ok", len(names), strings.Join(names[:min(len(names), listed)], "、"), moreSuffix(len(names), listed))
	}
	if deps > 0 {
		found += fmt.Sprintf("，它们的 %d 个下游依赖也都是 ok", deps)
	}
	var blind []string
	if want == "" && comps.Total > 0 {
		found += fmt.Sprintf("；%d 个组件的存活检查通过或结果未知", comps.Total)
		if pending := comps.RoleCounts["application"]; pending > 0 {
			blind = append(blind, fmt.Sprintf("%d 个业务应用待接入调用链", pending))
		}
		if n := comps.LivenessCounts["unknown"]; n > 0 {
			blind = append(blind, fmt.Sprintf("%d 个组件的存活判断不了", n))
		}
	}
	// Status reflects the rate window. Discovery scans at least the minimum lookback.
	now := "当前状态（最近的统计窗口"
	if out.RateWindowSec > 0 {
		now = fmt.Sprintf("当前状态（最近 %d 秒统计", out.RateWindowSec)
	}
	now += "，截至 " + win.end.In(t.location()).Format("2006-01-02 15:04:05 -07:00") + "）"
	blind = append(blind, "只反映当前状态，服务发现至少回看 24 小时")
	return normalConclusion("get_service_overview", subject, now, "服务监控", found, blind...)
}

func moreSuffix(total, shown int) string {
	if total <= shown {
		return ""
	}
	return fmt.Sprintf(" 等共 %d 个", total)
}
