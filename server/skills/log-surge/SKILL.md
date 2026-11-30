---
name: log-surge
description: "日志行数、ERROR 或 WARN 模板突然增长，或日志存储膨胀时，比较等长的异常和基线窗口，按服务、级别和模板定位突增起点，抽样原文并对照请求量和错误率，区分重复打印、重试与请求失败。请求错误率告警选 service-error-rate，Loki 写入或索引故障选 loki-troubleshooting。"
metadata:
  picus-alerts: "*LogRateHigh, *LogVolumeHigh, *LogRateBreach"
  category: "日志"
  description.en: "For a surge in log lines or ERROR/WARN templates, compare equal windows by service, level and template. Sample lines and check traffic and errors for repeated logs or retries. Use service-error-rate for request failures and loki-troubleshooting for ingestion."
  description.zh-TW: "日誌行數、ERROR 或 WARN 範本突然增加，或日誌儲存量膨脹時，比較等長的異常和基準時段，依服務、層級和範本定位開始時間，抽樣原文並對照請求量和錯誤率，區分重複記錄、重試與請求失敗。請求錯誤率告警用 service-error-rate，Loki 寫入或索引故障用 loki-troubleshooting。"
  picus-tools: "log_stats log_overview log_samples get_service_overview query_promql query_traces get_trace query_incidents search_knowledge"
  title: "日志突增分析"
  title.en: "Log volume surge"
  title.zh-TW: "日誌量突增分析"
---
## 适用场景

先用 `get_service_overview` 咨询 `trace_metrics`，将下面的指标名、服务标签和匹配器占位符替换为它返回的字段。直方图的 `duration_unit=ms` 时，把分位数除以 1000 再报秒数。
日志存储增长异常、错误日志告警，或发现某段时间日志量明显高于平时。

## 步骤
1. 用 `log_stats(all=true)` 和明确的 RFC3339 `start`、`end` 看各服务、各级别的行数和走势，找出突增的服务和起点。
2. 以起点为界取前后等长的窗口（例如各 30 分钟，结束时间不超过现在），对目标服务分别传 `start`、`end` 给 `log_stats`，看增的是错误还是普通日志。同名服务有多个部署时，按已确认的流标签用 `selector` 缩小范围。
3. 用 `log_overview` 传故障窗口的 `start`、`end` 和同样长的 `baseline_start`、`baseline_end`，比较模板。`service` 会扩展上下游；只比较同一流时沿用 `selector`。同时看突增前新出现的 warn 及以上模板，用 `log_samples(ref=<sample_ref>)` 核实原文。
4. 用 `get_service_overview(service=<服务>)` 确认 `namespace`、`environment`，再用 `query_promql` 对照历史。总请求每秒 T 为 `sum(rate(<span_requests>{<service_label>="<服务>",service_namespace="<命名空间>",deployment_environment="<环境>",<inbound_matcher>}[5m]))`。分子 E 在同一查询加 `<error_matcher>`，是错误每秒。未设置的命名空间或环境用空值。T 有正值时用 E/T，没有 E 序列按零错误处理。T 为 0 是无流量，T 无有效样本是无数据，均不判断错误率。
5. 日志有 `trace_id` 优先用 `get_trace(trace_id=<ID>)`。否则用 `query_traces` 按 `service`、`start`、`end` 小量抽样，再用返回的 ID 查详情。
6. 用 `query_incidents` 的近期列表核对同期告警，用 `search_knowledge` 查错误信息。变更时间由变更记录或人确认。

## 判断依据
- 错误日志和入口请求错误率同升时，继续排查受影响的请求与依赖。
- 只有日志量涨且错误率平稳时，核对日志级别、重复模板与重试。没有可比指标时，业务影响需要人确认。
- 同一流的行数、错误比例和模板分布均在可比基线内时，只记录该范围未见异常突增。

## 需要人来做的后续
调整日志级别、限流日志、清理存储都会改动环境，只作建议，需走审批或工单。
