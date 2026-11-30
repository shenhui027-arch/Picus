---
name: service-error-rate
description: "服务请求错误率上升、接口报错或 5xx 增多时，按部署和 span_name 比较 STATUS_CODE_ERROR、错误每秒与 RPS，找到起点及受影响接口。用新错误模板和 trace 核对最先报错的下游。主要异常是 P99 或平均耗时升高时，选 service-latency。"
metadata:
  picus-alerts: "ServiceHighErrorRate, ServiceErrorRateHigh, *ApiErrorRateHigh, *HighRequestErrorRate, *RequestErrorRateHigh, *High5xxRate, *5xxRateHigh"
  category: "服务"
  description.en: "For rising request error rates or 5xx, compare STATUS_CODE_ERROR, errors per second and RPS by deployment and span_name. Use log templates and traces to find affected routes and the first failing dependency. Use service-latency for higher P99 or mean latency."
  description.zh-TW: "服務請求錯誤率上升、端點出錯或 5xx 增加時，依部署和 span_name 比較 STATUS_CODE_ERROR、每秒錯誤數與 RPS，找出起點及受影響的端點。用新的錯誤範本與 trace 核對最先出錯的下游。主要異常是 P99 或平均耗時上升時，用 service-latency。"
  picus-tools: "get_service_overview query_promql log_overview log_samples query_traces get_trace query_incidents get_topology search_knowledge"
  title: "服务错误率升高排查"
  title.en: "Rising service error rate"
  title.zh-TW: "服務錯誤率升高排查"
---
## 适用场景

先用 `get_service_overview` 咨询 `trace_metrics`，将下面的指标名、服务标签和匹配器占位符替换为它返回的字段。直方图的 `duration_unit=ms` 时，把分位数除以 1000 再报秒数。
服务的错误率告警，或用户反馈接口报错增多。先确认服务名和错误开始的大致时间。

## 步骤
1. 用 `get_service_overview(service=<服务>)` 看最近 5 分钟的 `rps`、`error_rate`、`p99_seconds` 和 `instances`。同名服务按 `namespace`、`environment` 选定部署。
2. 用 `query_promql` 查趋势。总请求每秒 T 用 `sum(rate(<span_requests>{<service_label>="<服务>",service_namespace="<命名空间>",deployment_environment="<环境>",<inbound_matcher>}[5m]))`。错误每秒 E 用同一查询加 `<error_matcher>`。未设置的命名空间或环境用空值；不确定时先按这两个标签分组确认。按接口比较时，两边都用 `sum by (span_name)`。
3. 错误率是 E/T，可用 `((E or (0 * T)) / T) and (T > 0)`（将 E、T 换成实际表达式）。同一时间点 T 有正值而 E 无序列时按零错误处理。T 有样本且为 0 是无流量，T 缺失或不可用是无数据，两者都不给错误率。先用错误率找起点，再结合错误每秒和请求量判断影响。
4. 用 `log_overview` 对比起点前后等长的窗口，传 RFC3339 的 `start`、`end`、`baseline_start`、`baseline_end`，结束时间不超过现在。`service` 会扩展上下游；只看目标流时用已核实的 `selector`。查看先出现的模板和突增模板，用 `log_samples(ref=<sample_ref>)` 取原文。
5. 日志有 `trace_id` 时用 `get_trace(trace_id=<ID>)` 查链路。否则在故障窗口用 `query_traces` 按 `service` 抽样，可加 `status=error`；服务与错误条件同落一个 span，入口成功而下游失败的链路可能漏掉，必要时去掉 `status` 或改查已知下游。结合链路顺序与 `get_topology(node=<服务>)` 核实影响范围。
6. 用 `query_incidents` 的近期列表核对同期告警。发布时间由变更记录或人确认；用 `search_knowledge` 查已知处理办法。

## 判断依据
- 错误集中在一个接口：多半是那条路径的代码、数据或依赖问题。
- 下游 span 的错误早于上游报错时，把下游列为优先核实的候选。
- 起点与已确认的变更时间吻合时，核对变更涉及的实例和接口。
- 错误信息或调用链取不到时，写明缺失和需要人确认的内容。
- 有可比流量且错误率、错误每秒都处于基线时，只记录该部署在已覆盖窗口内未见错误升高。

## 需要人来做的后续
回滚、限流、重启实例、扩容都会改动环境，只作建议，需走审批或工单。
