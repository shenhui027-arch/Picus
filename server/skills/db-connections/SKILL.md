---
name: db-connections
description: "出现 Too many connections 或连接池耗尽时，找出谁占满了连接、为什么没有释放。"
metadata:
  category: "数据库"
  description.en: "Investigate which clients hold connections and why when the database or connection pool runs out of capacity."
  description.zh-TW: "出現 Too many connections 或連線池耗盡時，調查哪些用戶端持有連線及可能原因。"
  picus-tools: "query_promql log_overview log_samples query_logql query_traces get_trace query_devices search_knowledge"
  title: "数据库连接数打满"
  title.en: "Database connection exhaustion"
  title.zh-TW: "資料庫連線數達上限"
---
## 适用场景
应用报「Too many connections」、连接超时，或数据库连接数接近上限并持续不降。

## 步骤
1. 用 `log_overview` 查连接报错的新模板和突增模板。已知报错服务时传 `service`（会扩展依赖），否则用 `selector={service_name=~".+"}`。用 `start`、`end`、`baseline_start`、`baseline_end` 给出异常前后等长且有界的 RFC3339 窗口。找到模板后用 `log_samples(ref=<sample_ref>)` 取原文，或用 `query_logql` 在明确的 `start`、`end` 内查 `{service_name=~".+"} |~ "(?i)too many connections|pool|connection refused"`。
2. 若现场有数据库或连接池指标，用 `query_promql` 对齐同一实例的已用连接、容量上限和正在执行的连接。现场已接入 mysqld_exporter 时，例如可查 `mysql_global_status_threads_connected`、`mysql_global_variables_max_connections`、`mysql_global_status_threads_running` 和 `rate(mysql_global_status_aborted_connects[5m])`。这些指标缺失时，连接数、容量和具体持有方需要人确认。
3. 日志有 `trace_id` 时用 `get_trace(trace_id=<ID>)`。否则在故障窗口用 `query_traces` 按 `service`、`start`、`end` 和 `min_duration_ms` 抽样，再用返回的 ID 取链路详情。长时间的数据库调用可以支持慢查询或等待的线索，连接池占用需要日志、指标或人确认。
4. 用 `query_promql` 查看流量变化，按同一 `service`、`service_namespace`、`deployment_environment` 筛选 `span_kind=~"SPAN_KIND_SERVER|SPAN_KIND_CONSUMER"` 的 `traces_spanmetrics_calls_total`，用 `sum(rate(...[5m]))` 得到入口请求每秒。发布时间由变更记录或人确认。
5. 已知数据库运行主机时，用 `query_devices` 查最近一次资源快照和上报时间。用 `search_knowledge` 查连接池配置规范。

## 判断依据
- 连接数随流量上涨时，核对数据库容量与客户端的连接池配置。
- 连接数缓慢爬升不回落时，优先核实空闲占用或连接泄漏；连接突满且伴随慢查询时，核实长时间占用或等待。
- 只有日志或链路样本时，引用现有证据，把连接的具体持有方或配置列为需要人确认。

## 需要人来做的后续
调大 `max_connections`、改连接池参数、重启应用、终止空闲连接都会改动环境，只作建议，需走审批或工单。
