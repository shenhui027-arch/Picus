---
name: post-release-check
description: "服务刚发布、升级或改配置，且变更时间已确认，需要判断是否引入回退时，按同一部署比较前后等长窗口的 RPS、错误率、P99 和新增或突增日志模板，用 trace 抽样核对受影响接口或实例。单独追查错误率或延迟告警时选 service-error-rate 或 service-latency。"
metadata:
  category: "发布"
  description.en: "After a confirmed release, upgrade or config change, compare equal windows for the same deployment's RPS, error rate, P99, and new or surging log templates. Sample traces. Use service-error-rate or service-latency to investigate the individual symptoms."
  description.zh-TW: "服務剛發布、升級或變更設定，且變更時間已確認，需要判斷是否造成退化時，按同一部署比較前後等長時段的 RPS、錯誤率、P99 和新增或驟增的日誌範本，用 trace 抽樣核對受影響的端點或執行個體。單獨追查錯誤率或延遲告警時用 service-error-rate 或 service-latency。"
  picus-tools: "get_service_overview query_promql log_overview log_samples query_traces get_trace query_incidents search_knowledge"
  title: "发布后健康检查"
  title.en: "Post-release health check"
  title.zh-TW: "發布後健康檢查"
---
## 适用场景

先用 `get_service_overview` 咨询 `trace_metrics`，将下面的指标名、服务标签和匹配器占位符替换为它返回的字段。直方图的 `duration_unit=ms` 时，把分位数除以 1000 再报秒数。
服务刚发布、升级或改过配置，需要检查是否引入错误率、延迟或新报错的回退。服务、环境和发布时间由变更记录或人确认。时间不明确时只看现状，发布前后差异需要人确认。

## 步骤
1. 用 `get_service_overview(service=<服务>)` 查当前 `rps`、`error_rate`、`p99_seconds`、`instances`，同名服务用 `namespace`、`environment` 确认部署。
2. 用 `query_promql` 传 RFC3339 的 `start`、`end` 比对发布前后等长的窗口（如各 30 分钟，结束时间不超过现在）。总请求每秒 T 用 `sum(rate(<span_requests>{<service_label>="<服务>",service_namespace="<命名空间>",deployment_environment="<环境>",<inbound_matcher>}[5m]))`。错误每秒 E 加 `<error_matcher>`，其余筛选和窗口相同。未设置的命名空间或环境用空值。用 `((E or (0 * T)) / T) and (T > 0)` 算错误率（将 E、T 换成实际表达式），保证基线有请求而无错误序列时记为零错误。T 为 0 是无流量，T 无有效样本是无数据。这两种情况的错误率都不可比较。发布后的前 5 分钟可能混入发布前样本，单独标注。
3. 同口径比对 P99 秒数：`histogram_quantile(0.99, sum by (le) (rate(<span_duration>{<service_label>="<服务>",service_namespace="<命名空间>",deployment_environment="<环境>",<inbound_matcher>}[5m])))`。无请求或直方图缺失时，P99 需要人确认。
4. 用 `log_overview` 的 `start`、`end` 指定发布后窗口，`baseline_start`、`baseline_end` 指定等长的发布前窗口。只看目标部署时用已核实的 `selector`；`service` 会扩展依赖。查基线未见的 `new` 和突增的 `surge` 模板，用 `log_samples(ref=<sample_ref>)` 核实。没有基线覆盖时，不能认定模板是发布后新增。
5. 有日志 `trace_id` 时用 `get_trace(trace_id=<ID>)`；否则用 `query_traces` 在发布后 `start`、`end` 按 `service` 抽样。查错误可加 `status=error`，入口成功、下游失败时可改查下游或不加 `status`。查慢链用 `min_duration_ms` 设阈值，再取详情核实耗时或报错位置。
6. 用 `query_incidents` 的近期列表核对该服务及依赖的同期告警。用 `search_knowledge` 查发布说明或回滚手册，实际变更时间仍以变更记录或人工确认为准。

## 判断依据
- 错误率或 P99 在发布时刻前后明显抬升并持续：发布有回退风险。
- 异常集中于少数接口或新实例时，先核对发布范围、启动状态和配置。
- 前后数据不足时，列出缺失的时间段和指标，并写明发布影响需要人确认。
- 前后窗口均有可比流量，错误率和 P99 未上升且没有新增异常模板时，只记录此次发布在观察窗口内未见回退。

## 需要人来做的后续
回滚、扩容、调整配置都会改动环境，只作建议，需走审批或工单。
