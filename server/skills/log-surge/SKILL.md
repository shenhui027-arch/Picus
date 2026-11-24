---
name: log-surge
description: "日志量或错误日志突然增多时，找出是哪个服务、哪类信息，以及它从什么时候开始。"
metadata:
  category: "日志"
  description.en: "Find the services, message types, and onset time behind a jump in log volume or error logs."
  description.zh-TW: "日誌量或錯誤日誌突然增加時，找出涉及的服務、訊息類型和開始時間。"
  picus-tools: "log_stats log_overview log_samples get_service_overview query_promql query_traces get_trace query_incidents search_knowledge"
  title: "日志突增分析"
  title.en: "Log volume surge"
  title.zh-TW: "日誌量突增分析"
---
## 适用场景
日志存储增长异常、错误日志告警，或发现某段时间日志量明显高于平时。

## 步骤
1. 用 `log_stats(selector={service_name=~".+"})` 和明确的 RFC3339 `start`、`end` 看各服务、各级别的行数和走势，找出突增的服务和起点。
2. 以起点为界取前后等长的窗口（例如各 30 分钟，结束时间不超过现在），对目标服务分别传 `start`、`end` 给 `log_stats`，看增的是错误还是普通日志。同名服务有多个部署时，按已确认的流标签用 `selector` 缩小范围。
3. 用 `log_overview` 传故障窗口的 `start`、`end` 和同样长的 `baseline_start`、`baseline_end`，比较模板。`service` 会扩展上下游；只比较同一流时沿用 `selector`。同时看突增前新出现的 warn 及以上模板，用 `log_samples(ref=<sample_ref>)` 核实原文。
4. 用 `get_service_overview(service=<服务>)` 确认 `namespace`、`environment`，再用 `query_promql` 对照历史。总请求每秒 T 为 `sum(rate(traces_spanmetrics_calls_total{service="<服务>",service_namespace="<命名空间>",deployment_environment="<环境>",span_kind=~"SPAN_KIND_SERVER|SPAN_KIND_CONSUMER"}[5m]))`。分子 E 在同一查询加 `status_code="STATUS_CODE_ERROR"`，是错误每秒。未设置的命名空间或环境用空值。T 有正值时用 E/T，没有 E 序列按零错误处理。T 为 0 是无流量，T 无有效样本是无数据，均不判断错误率。
5. 日志有 `trace_id` 优先用 `get_trace(trace_id=<ID>)`。否则用 `query_traces` 按 `service`、`start`、`end` 小量抽样，再用返回的 ID 查详情。
6. 用 `query_incidents` 的近期列表核对同期告警，用 `search_knowledge` 查错误信息。变更时间由变更记录或人确认。

## 判断依据
- 错误日志和入口请求错误率同升时，继续排查受影响的请求与依赖。
- 只有日志量涨且错误率平稳时，核对日志级别、重复模板与重试。没有可比指标时，业务影响需要人确认。
- 同一流的行数、错误比例和模板分布均在可比基线内时，只记录该范围未见异常突增。

## 需要人来做的后续
调整日志级别、限流日志、清理存储都会改动环境，只作建议，需走审批或工单。
