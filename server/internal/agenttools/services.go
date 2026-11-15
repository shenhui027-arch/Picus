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
    "service": {"type": "string", "description": "只看这一个服务（按名称精确匹配，不区分大小写）；不填则列出全部。"}
  }
}`

func (t *toolset) getServiceOverview() agent.Tool {
	return tool("get_service_overview",
		brief("要看各服务现在是否健康时用：返回健康状态、请求量、错误率、P99 和下游依赖的状态。", agent.RoleAssistant, agent.RoleInvestigation),
		"服务监控概览：每个服务的健康状态（ok 正常、degraded 降级、down 故障、idle 最近没有请求、unknown 指标已停止更新、untraced 只有日志或主机指标、没有调用链）及原因，"+
			"最近 5 分钟的请求量（rps，次/秒）、错误率（error_rate，0 到 1 的比例）、P99 延迟（p99_seconds，秒）、实例数，以及它调用的下游依赖和各自状态。"+
			"未接入调用链的服务另有 liveness：up 存活、partial 部分异常、down 无响应、unknown 判断不了；partial 和 unknown 都不是正常，checks 列出判断依据。"+
			"没有请求时错误率和延迟为 null（未定义），不是 0。"+
			"何时用：调查开始时先看哪些服务异常、故障可能从哪个下游传来。参数：service 可选，只看一个服务；lookback_minutes 可选，默认 60。"+
			"指标数据缺失时 warnings 会说明（例如 Tempo 的指标生成器没有写入），此时状态是 unknown 而不是正常。",
		serviceOverviewSchema, t.runServiceOverview)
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
	type check struct {
		Kind     string `json:"kind"`
		State    string `json:"state"`
		Instance string `json:"instance,omitempty"`
		Host     string `json:"host,omitempty"`
		Port     int    `json:"port,omitempty"`
		Process  string `json:"process,omitempty"`
		Reason   string `json:"reason,omitempty"`
	}
	var resp struct {
		Items []struct {
			Name         string   `json:"name"`
			Namespace    string   `json:"namespace"`
			Environment  string   `json:"environment"`
			Source       string   `json:"source"`
			Status       string   `json:"status"`
			Reason       string   `json:"reason"`
			RPS          *float64 `json:"rps"`
			ErrorRate    *float64 `json:"error_rate"`
			P99Seconds   *float64 `json:"p99_seconds"`
			Instances    *int     `json:"instances"`
			Liveness     string   `json:"liveness"`
			Checks       []check  `json:"checks"`
			Dependencies []struct {
				Name   string `json:"name"`
				Status string `json:"status"`
			} `json:"dependencies"`
		} `json:"items"`
		WindowSeconds int      `json:"window_seconds"`
		Warnings      []string `json:"warnings"`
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
		Source       string       `json:"source,omitempty"`
		Liveness     string       `json:"liveness,omitempty"`
		Checks       []check      `json:"checks,omitempty"`
		Dependencies []dependency `json:"dependencies,omitempty"`
	}
	out := struct {
		Window         windowOut      `json:"window"`
		RateWindowSec  int            `json:"rate_window_seconds"`
		Total          int            `json:"total"`
		StatusCounts   map[string]int `json:"status_counts"`
		LivenessCounts map[string]int `json:"liveness_counts"`
		Services       []service      `json:"services"`
		Warnings       []string       `json:"warnings,omitempty"`
		Note           string         `json:"note,omitempty"`
	}{
		Window: win.out(), RateWindowSec: resp.WindowSeconds, StatusCounts: map[string]int{},
		LivenessCounts: map[string]int{"down": 0, "partial": 0}, Services: []service{}, Warnings: resp.Warnings,
	}

	want := strings.TrimSpace(a.Service)
	var names []string
	for _, item := range resp.Items {
		names = append(names, item.Name)
		if want != "" && !strings.EqualFold(item.Name, want) {
			continue
		}
		sort.SliceStable(item.Checks, func(i, j int) bool {
			return item.Checks[i].State == "fail" && item.Checks[j].State != "fail"
		})
		if len(item.Checks) > 5 {
			item.Checks = item.Checks[:5]
		}
		s := service{
			Name: item.Name, Status: item.Status, Reason: item.Reason, RPS: numberPtr(item.RPS), ErrorRate: numberPtr(item.ErrorRate),
			P99Seconds: numberPtr(item.P99Seconds), Instances: item.Instances, Namespace: item.Namespace,
			Environment: item.Environment, Source: item.Source, Liveness: item.Liveness, Checks: item.Checks,
		}
		for _, d := range item.Dependencies {
			s.Dependencies = append(s.Dependencies, dependency{d.Name, d.Status})
		}
		out.Services = append(out.Services, s)
		out.StatusCounts[item.Status]++
		if item.Liveness == "down" || item.Liveness == "partial" {
			out.LivenessCounts[item.Liveness]++
		}
	}
	out.Total = len(out.Services)
	if want != "" && out.Total == 0 {
		if len(names) == 0 {
			return agent.ToolResult{}, userError("没有找到服务「%s」：当前没有发现任何服务", want)
		}
		const listed = 30
		shown := names
		if len(shown) > listed {
			shown = shown[:listed]
		}
		return agent.ToolResult{}, userError("没有找到服务「%s」，当前发现的服务有：%s%s", want, strings.Join(shown, "、"), moreSuffix(len(names), listed))
	}
	if out.Total == 0 {
		out.Note = "没有发现任何服务：还没有服务上报调用链或日志，或数据源没有数据。"
		return result(out, "没有发现服务")
	}
	summary := fmt.Sprintf("%d 个服务", out.Total)
	var parts []string
	for _, status := range []string{"down", "degraded", "unknown", "ok", "idle", "untraced"} {
		if n := out.StatusCounts[status]; n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", status, n))
		}
	}
	for _, liveness := range []string{"down", "partial"} {
		if n := out.LivenessCounts[liveness]; n > 0 {
			parts = append(parts, fmt.Sprintf("liveness %s %d", liveness, n))
		}
	}
	if len(parts) > 0 {
		summary += "：" + strings.Join(parts, "、")
	}
	return result(out, summary)
}

func moreSuffix(total, shown int) string {
	if total <= shown {
		return ""
	}
	return fmt.Sprintf(" 等共 %d 个", total)
}
