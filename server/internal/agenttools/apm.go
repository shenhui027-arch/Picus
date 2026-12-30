package agenttools

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/telemetry"
)

const apmSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["view"],
  "properties": {
    "view": {"type":"string","enum":["capabilities","endpoints","instances","edges","latency","coverage","baseline","alert-templates","profiles","compare","trace-logs"]},
    "service": {"type":"string","description":"服务名。edges 传 service 查询该服务的入边和出边，指定方向时改用 client 或 server，不混用。端点、实例、调用覆盖、基线、模板和剖析查询均需服务名。"},
    "endpoint": {"type":"string","description":"入口 span_name。compare 必填。"},
    "instance": {"type":"string","description":"service_instance_id。"},
    "namespace": {"type":"string"},
    "environment": {"type":"string"},
    "client": {"type":"string","description":"调用边的客户端服务。与 server 一起给 latency 或 baseline 查看边指标。"},
    "server": {"type":"string","description":"调用边的服务端服务。"},
    "client_service_namespace": {"type":"string"},
    "server_service_namespace": {"type":"string"},
    "client_deployment_environment": {"type":"string"},
    "server_deployment_environment": {"type":"string"},
    "connection_type": {"type":"string"},
    "virtual_node": {"type":"string"},
    "client_db_system": {"type":"string"},
    "client_server_address": {"type":"string"},
    "client_server_port": {"type":"string"},
    "sort": {"type":"string","enum":["requests","error_rate","p50","p95","p99"],"description":"端点、实例、调用边的排序方式。端点默认 P99。"},
    "trace_id": {"type":"string","description":"trace-logs 必填。"},
    "span_id": {"type":"string","description":"trace-logs 可用来缩小到单个 span 时段。"},
    "slow_trace_id": {"type":"string","description":"compare 的慢链路 ID。"},
    "normal_trace_id": {"type":"string","description":"compare 的正常链路 ID。"},
    "profile_type": {"type":"string","description":"剖析类型 ID，缺省用站点配置。"},
    "limit": {"type":"integer","minimum":1,"maximum":30,"description":"列表最多返回多少行，默认 10。"},
    "lookback_minutes": {"type":"integer","minimum":1,"maximum":44640},
    "start": {"type":"string","description":"开始时刻，RFC3339，与 lookback_minutes 二选一。"},
    "end": {"type":"string","description":"结束时刻，RFC3339。"}
  }
}`

type apmArgs struct {
	timeArgs
	View              string  `json:"view"`
	Service           string  `json:"service"`
	Endpoint          string  `json:"endpoint"`
	Instance          string  `json:"instance"`
	Namespace         *string `json:"namespace"`
	Environment       *string `json:"environment"`
	Client            string  `json:"client"`
	Server            string  `json:"server"`
	ClientNamespace   *string `json:"client_service_namespace"`
	ServerNamespace   *string `json:"server_service_namespace"`
	ClientEnvironment *string `json:"client_deployment_environment"`
	ServerEnvironment *string `json:"server_deployment_environment"`
	ConnectionType    *string `json:"connection_type"`
	VirtualNode       *string `json:"virtual_node"`
	DBSystem          *string `json:"client_db_system"`
	ServerAddress     *string `json:"client_server_address"`
	ServerPort        *string `json:"client_server_port"`
	Sort              string  `json:"sort"`
	TraceID           string  `json:"trace_id"`
	SpanID            string  `json:"span_id"`
	SlowTraceID       string  `json:"slow_trace_id"`
	NormalTraceID     string  `json:"normal_trace_id"`
	ProfileType       string  `json:"profile_type"`
	Limit             *int    `json:"limit"`
}

func (t *toolset) queryAPM() agent.Tool {
	return tool("query_apm", "应用性能", []string{"APM", "慢端点", "延迟分布", "profiling", "数据库调用"},
		brief("下钻 APM 证据：慢端点榜、实例、调用边、延迟分布与 Apdex、链路对比、关联日志、采样线索、基线与剖析。"),
		"选择 view：capabilities 看可用指标和剖析源，endpoints 看慢端点，instances 比较实例，edges 看上下游边的调用量、错误率与延迟，"+
			"latency 看 P50/P95/P99、Apdex 和各延迟桶计数（整个窗口汇总），coverage 看 Tempo 搜索覆盖、端点下游和 OBI/Beyla 来源线索。"+
			"用 query_traces 找到两条同端点请求后，compare 看两条链路的入口及子 span 耗时差异；trace-logs 用 trace_id 关联日志。"+
			"baseline 比较前 7 天同一时段，alert-templates 查看推荐给 Prometheus 的规则表达式，profiles 查看已有剖析中自耗时最高的函数。"+
			"来源缺失、搜索到达上限或存在警告时，应保留该证据的限制。链路搜索覆盖比值不能确定采样率。",
		apmSchema, t.runAPM)
}

func (t *toolset) runAPM(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a apmArgs
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	const prefix = "/api/v1/telemetry"
	path := prefix + "/apm/" + a.View
	switch a.View {
	case "capabilities", "endpoints", "instances", "edges", "latency", "coverage", "baseline", "alert-templates", "profiles":
	case "compare":
		path = prefix + "/traces/compare"
	case "trace-logs":
		traceID := strings.TrimSpace(a.TraceID)
		if traceID == "" {
			return agent.ToolResult{}, userError("view=trace-logs 时必须填写 trace_id")
		}
		path = prefix + "/traces/" + url.PathEscape(traceID) + "/logs"
	default:
		return agent.ToolResult{}, userError("请指定支持的 APM 查询 view")
	}
	q := url.Values{}
	if a.View != "compare" && a.View != "trace-logs" && a.View != "alert-templates" {
		win, err := t.resolveWindow(a.timeArgs, defaultLookbackM)
		if err != nil {
			return agent.ToolResult{}, err
		}
		win.values(q)
	}
	limit := 10
	if a.Limit != nil {
		limit = *a.Limit
	}
	q.Set("limit", strconv.Itoa(min(limit, 30)))
	for k, v := range map[string]string{
		"service": a.Service, "endpoint": a.Endpoint, "instance": a.Instance,
		"client": a.Client, "server": a.Server, "sort": a.Sort,
		"span_id": a.SpanID, "slow_trace_id": a.SlowTraceID, "normal_trace_id": a.NormalTraceID, "profile_type": a.ProfileType,
	} {
		if v != "" {
			q.Set(k, v)
		}
	}
	for k, v := range map[string]*string{
		"namespace": a.Namespace, "environment": a.Environment,
		"client_service_namespace": a.ClientNamespace, "server_service_namespace": a.ServerNamespace,
		"client_deployment_environment": a.ClientEnvironment, "server_deployment_environment": a.ServerEnvironment,
		"connection_type": a.ConnectionType, "virtual_node": a.VirtualNode,
		"client_db_system": a.DBSystem, "client_server_address": a.ServerAddress, "client_server_port": a.ServerPort,
	} {
		if v != nil {
			q.Set(k, *v)
		}
	}
	if a.View == "latency" || a.View == "profiles" {
		q.Set("summary", "1")
	}
	var out map[string]json.RawMessage
	if err := t.get(ctx, user, path, q, &out); err != nil {
		return agent.ToolResult{}, err
	}
	if a.View == "trace-logs" {
		if err := telemetry.NormalizeTraceLogEvidence(out); err != nil {
			return agent.ToolResult{}, err
		}
		var logs []struct {
			Time    float64 `json:"time"`
			Line    string  `json:"line"`
			Service string  `json:"service"`
			Level   string  `json:"level"`
			TraceID string  `json:"trace_id"`
		}
		if err := json.Unmarshal(out["items"], &logs); err != nil {
			return agent.ToolResult{}, err
		}
		for i := range logs {
			logs[i].Line = clip(singleLine(logs[i].Line), 400)
		}
		out["items"], _ = json.Marshal(logs)
	}
	out["view"], _ = json.Marshal(a.View)
	res, err := result(out, "APM "+a.View+" 查询")
	if err != nil {
		return res, err
	}
	var ms []int64
	if json.Unmarshal(out["window"], &ms) == nil && len(ms) == 2 {
		res.Span = &agent.Span{Start: time.UnixMilli(ms[0]), End: time.UnixMilli(ms[1])}
	}
	noData := string(out["configured"]) == "false" || string(out["has_data"]) == "false" || string(out["total"]) == "0"
	switch a.View {
	case "latency":
		var series map[string][][2]*float64
		if json.Unmarshal(out["series"], &series) == nil {
			noData = true
			for _, points := range series {
				for _, point := range points {
					noData = noData && point[1] == nil
				}
			}
		}
	case "baseline":
		var rows []struct {
			Current  *float64 `json:"current"`
			Baseline *float64 `json:"baseline"`
		}
		if json.Unmarshal(out["items"], &rows) == nil {
			noData = true
			for _, row := range rows {
				noData = noData && row.Current == nil && row.Baseline == nil
			}
		}
	}
	switch {
	case string(out["metrics_status"]) == `"partial"`, string(out["truncated"]) == "true", string(out["partial"]) == "true", string(out["search_limit_reached"]) == "true":
		res.Observation = agent.ObservationPartialScan
	case noData:
		res.Observation = agent.ObservationNoData
		return res, nil
	}
	res.Targets = a.targets(out)
	return res, nil
}

func (a apmArgs) targets(out map[string]json.RawMessage) []agent.Target {
	var targets []agent.Target
	add := func(service string, namespace, environment *string) {
		if strings.TrimSpace(service) == "" {
			return
		}
		// Metric selectors distinguish an omitted dimension from an equality
		// with "", which selects only series without that label.
		labels := map[string]string{"service_name": service}
		if namespace != nil {
			labels["service_namespace"] = *namespace
		}
		if environment != nil {
			labels["deployment_environment"] = *environment
		}
		targets = append(targets, agent.Target{Labels: labels})
	}
	switch a.View {
	case "edges", "latency", "baseline":
		if a.Client != "" || a.Server != "" {
			add(a.Client, a.ClientNamespace, a.ClientEnvironment)
			add(a.Server, a.ServerNamespace, a.ServerEnvironment)
			return targets
		}
	case "coverage", "compare":
		// These trace filters only constrain nonempty values.
		if a.Namespace != nil && *a.Namespace == "" {
			a.Namespace = nil
		}
		if a.Environment != nil && *a.Environment == "" {
			a.Environment = nil
		}
	case "trace-logs":
		a.Namespace, a.Environment = nil, nil
	case "profiles":
		// A profile source can lack one or both requested identity labels.
		scope := string(out["aggregation_scope"])
		if scope != `"identity"` && scope != `"namespace"` {
			a.Namespace = nil
		}
		if scope != `"identity"` && scope != `"environment"` {
			a.Environment = nil
		}
	}
	add(a.Service, a.Namespace, a.Environment)
	// Only these service selectors apply the OTel instance filter. Other
	// views may accept the argument without narrowing the returned data.
	switch a.View {
	case "endpoints", "instances", "latency", "baseline", "coverage", "alert-templates":
		if a.Instance != "" && len(targets) != 0 {
			targets[0].Labels["service_instance_id"] = a.Instance
		}
	}
	return targets
}
