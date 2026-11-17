package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"picus/internal/agent"
	"picus/internal/auth"
)

const serviceOverviewSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "lookback_minutes": {"type": "integer", "minimum": 1, "maximum": 44640, "description": "发现服务时往前看多少分钟，默认 60。请求量、错误率、延迟始终是最近 5 分钟的值。"},
    "service": {"type": "string", "description": "只看这一个服务或组件（按名称精确匹配，不区分大小写）；不填则列出全部服务和异常的组件。"}
  }
}`

func (t *toolset) getServiceOverview() agent.Tool {
	return tool("get_service_overview",
		brief("要看各服务现在是否健康时用：返回健康状态、请求量、错误率、P99 和下游依赖的状态。", agent.RoleAssistant, agent.RoleInvestigation),
		"服务监控概览。services 是接入了调用链的服务：健康状态（ok 正常、degraded 降级、down 故障、idle 最近没有请求、unknown 指标已停止更新）及原因，"+
			"最近 5 分钟的请求量（rps，次/秒）、错误率（error_rate，0 到 1 的比例）、P99 延迟（p99_seconds，秒）、实例数，以及它调用的下游依赖和各自状态。"+
			"没有请求时错误率和延迟为 null（未定义），不是 0。"+
			"components 是没有调用链、只有日志或 Prometheus 抓取的组件：只给数量、按存活（liveness：up 存活、partial 部分异常、down 无响应、unknown 判断不了）的计数，"+
			"和存活检查失败（down、partial）的那些（listed，含 checks 判断依据、所在主机、对应的中间件实例）；其余的不逐个列出，要看某一个用 service 参数。"+
			"何时用：调查开始时先看哪些服务异常、故障可能从哪个下游传来。参数：service 可选，只看一个服务或组件；lookback_minutes 可选，默认 60。"+
			"指标数据缺失时 warnings 会说明（例如 Tempo 的指标生成器没有写入），此时状态是 unknown 而不是正常。",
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
	Name        string          `json:"name"`
	Environment string          `json:"environment"`
	Evidence    []string        `json:"evidence"`
	Liveness    string          `json:"liveness"`
	Checks      []overviewCheck `json:"checks"`
	Reason      string          `json:"reason"`
	Runtime     string          `json:"runtime"`
	HostSystem  bool            `json:"host_system"`
	Places      []struct {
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
	HostSystem  bool            `json:"host_system,omitempty"`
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
	out := componentOut{Name: c.Name, Liveness: c.Liveness, Reason: c.Reason, Evidence: c.Evidence, Environment: c.Environment,
		Runtime: c.Runtime, HostSystem: c.HostSystem, Checks: checks}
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
	HostSystem     int            `json:"host_system,omitempty"`
	// Listed are the components whose liveness failed, or the one asked for by name.
	Listed []componentOut `json:"listed"`
	Note   string         `json:"note,omitempty"`
}

func (t *toolset) runServiceOverview(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		LookbackMinutes *int   `json:"lookback_minutes"`
		Service         string `json:"service"`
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
	var resp struct {
		Items []struct {
			Name         string   `json:"name"`
			Namespace    string   `json:"namespace"`
			Environment  string   `json:"environment"`
			Status       string   `json:"status"`
			Reason       string   `json:"reason"`
			RPS          *float64 `json:"rps"`
			ErrorRate    *float64 `json:"error_rate"`
			P99Seconds   *float64 `json:"p99_seconds"`
			Instances    *int     `json:"instances"`
			Dependencies []struct {
				Name   string `json:"name"`
				Status string `json:"status"`
			} `json:"dependencies"`
		} `json:"items"`
		Components    []overviewComponent `json:"components"`
		WindowSeconds int                 `json:"window_seconds"`
		Warnings      []string            `json:"warnings"`
	}
	if err := t.get(ctx, user, "/api/v1/telemetry/services", q, &resp); err != nil {
		return agent.ToolResult{}, err
	}

	type dependency struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	}
	type service struct {
		Name         string       `json:"name"`
		Status       string       `json:"status"`
		Reason       string       `json:"reason,omitempty"`
		RPS          any          `json:"rps"`
		ErrorRate    any          `json:"error_rate"`
		P99Seconds   any          `json:"p99_seconds"`
		Instances    *int         `json:"instances"`
		Namespace    string       `json:"namespace,omitempty"`
		Environment  string       `json:"environment,omitempty"`
		Dependencies []dependency `json:"dependencies,omitempty"`
	}
	out := struct {
		Window        windowOut      `json:"window"`
		RateWindowSec int            `json:"rate_window_seconds"`
		Total         int            `json:"total"`
		StatusCounts  map[string]int `json:"status_counts"`
		Services      []service      `json:"services"`
		Components    componentsOut  `json:"components"`
		Warnings      []string       `json:"warnings,omitempty"`
		Note          string         `json:"note,omitempty"`
	}{
		Window: win.out(), RateWindowSec: resp.WindowSeconds, StatusCounts: map[string]int{}, Services: []service{}, Warnings: resp.Warnings,
		Components: componentsOut{LivenessCounts: map[string]int{}, Listed: []componentOut{}},
	}

	want := strings.TrimSpace(a.Service)
	var names []string
	for _, item := range resp.Items {
		names = append(names, item.Name)
		if want != "" && !strings.EqualFold(item.Name, want) {
			continue
		}
		s := service{
			Name: item.Name, Status: item.Status, Reason: item.Reason, RPS: numberPtr(item.RPS), ErrorRate: numberPtr(item.ErrorRate),
			P99Seconds: numberPtr(item.P99Seconds), Instances: item.Instances, Namespace: item.Namespace, Environment: item.Environment,
		}
		for _, d := range item.Dependencies {
			s.Dependencies = append(s.Dependencies, dependency{d.Name, d.Status})
		}
		out.Services = append(out.Services, s)
		out.StatusCounts[item.Status]++
	}
	out.Total = len(out.Services)

	comps := &out.Components
	for _, c := range resp.Components {
		names = append(names, c.Name)
		if want != "" && !strings.EqualFold(c.Name, want) {
			continue
		}
		comps.Total++
		comps.LivenessCounts[c.Liveness]++
		if c.HostSystem {
			comps.HostSystem++
		}
		// Normal and unjudgeable ones are only counted: the model gets the conclusion, not the list.
		if want != "" || c.Liveness == "down" || c.Liveness == "partial" {
			comps.Listed = append(comps.Listed, newComponentOut(c))
		}
	}
	if rest := comps.Total - len(comps.Listed); rest > 0 {
		comps.Note = fmt.Sprintf("其余 %d 个组件只有日志或 Prometheus 抓取、没有调用链，存活或判断不了，未逐个列出；要看某一个用 service 参数。", rest)
	}

	if want != "" && out.Total == 0 && comps.Total == 0 {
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
	if out.Total == 0 && comps.Total == 0 {
		out.Note = "没有发现任何服务：还没有服务上报调用链或日志，或数据源没有数据。"
		if t.verdicts.Off {
			return result(out, summaryNoServices)
		}
		return concluded(out, summaryNoServices, noDataConclusion("get_service_overview", "全部服务", t.span(win), "服务监控",
			"没有发现任何服务", "可能是还没有服务上报调用链或日志，或数据源没有数据。", resp.Warnings...))
	}

	var summary string
	if out.Total > 0 || want == "" {
		summary = fmt.Sprintf("%d 个服务", out.Total)
		var parts []string
		for _, status := range []string{"down", "degraded", "unknown", "ok", "idle"} {
			if n := out.StatusCounts[status]; n > 0 {
				parts = append(parts, fmt.Sprintf("%s %d", status, n))
			}
		}
		if len(parts) > 0 {
			summary += "：" + strings.Join(parts, "、")
		}
	}
	if comps.Total > 0 {
		part := fmt.Sprintf("%d 个未接入调用链的组件", comps.Total)
		if want != "" && out.Total == 0 {
			part = fmt.Sprintf("组件 %s：未接入调用链", comps.Listed[0].Name)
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
	// Nothing wrong: every traced service and each of its dependencies ok (idle is not: a service that
	// stops being called may be the fault), no component failing its liveness, no warning of missing data.
	// A component is listed when its liveness failed, or when it is the one asked for.
	askedComponent := want != "" && out.Total == 0 && len(comps.Listed) == 1
	componentsFine := len(comps.Listed) == 0 || askedComponent && comps.Listed[0].Liveness == "up"
	if !t.verdicts.Off && len(resp.Warnings) == 0 && componentsFine {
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
		if healthy {
			const listed = 30
			var found string
			subject := "全部服务"
			switch {
			case askedComponent:
				subject, found = "组件 "+comps.Listed[0].Name, "未接入调用链，存活检查为 up"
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
				found += fmt.Sprintf("；%d 个未接入调用链的组件没有存活检查失败的", comps.Total)
				if n := comps.LivenessCounts["unknown"]; n > 0 {
					blind = append(blind, fmt.Sprintf("%d 个组件的存活判断不了", n))
				}
			}
			// The status is that of now, over the last rate window, not of the lookback: services are only
			// found over that, and a fault that came and went within it does not show here.
			now := "当前状态（最近的统计窗口"
			if resp.WindowSeconds > 0 {
				now = fmt.Sprintf("当前状态（最近 %d 秒统计", resp.WindowSeconds)
			}
			now += "，截至 " + win.end.In(t.location()).Format("2006-01-02 15:04:05 -07:00") + "）"
			blind = append(blind, fmt.Sprintf("只反映当前状态，不说明 %s 这段时间里一直正常；这段时间只用来发现服务", t.span(win)))
			return concluded(out, summary, normalConclusion("get_service_overview", subject, now, "服务监控", found, blind...))
		}
	}
	return result(out, summary)
}

func moreSuffix(total, shown int) string {
	if total <= shown {
		return ""
	}
	return fmt.Sprintf(" 等共 %d 个", total)
}
