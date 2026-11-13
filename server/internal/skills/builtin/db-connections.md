---
name: 数据库连接数打满
description: "出现 Too many connections 或连接池耗尽时，找出谁占满了连接、为什么没有释放。"
category: 数据库
tools: [query_promql, log_overview, log_samples, query_logql, query_traces, get_trace, query_devices, search_knowledge]
---
## 适用场景
应用报「Too many connections」、连接超时，或数据库连接数接近上限并持续不降。

## 步骤
1. 若接入了 mysqld_exporter，用 `query_promql` 看 `mysql_global_status_threads_connected` 与 `mysql_global_variables_max_connections` 的比值，再看 `mysql_global_status_threads_running`：连接多而运行少，是空闲连接占着不放。
2. 看拒绝次数：`rate(mysql_global_status_aborted_connects[5m])` 和 `rate(mysql_global_status_connection_errors_total[5m])`。没有这些指标时，直接做第 3 步。
3. 用 `log_overview` 看哪些服务新出现或突增了连接相关的报错：已知报错的服务时填 `service`（会连同它的上下游一起看），不知道时 `selector` 填 `{service_name=~".+"}`；按模板的 `service` 和行数看谁最多、谁最先出现，再用 `log_samples` 取原文。只想按关键字找时用 `query_logql`：`{service_name=~".+"} |~ "(?i)too many connections|pool|connection refused"`。
4. 用 `query_traces` 找该服务耗时长的调用链，用 `get_trace` 看数据库 span：个别慢查询长时间持有连接，会连带拖垮整个连接池。
5. 对比连接数上升与发布、流量上涨的时间，用 `query_promql` 查该服务的 `rate(traces_spanmetrics_calls_total{service="<服务>"}[5m])`。
6. 用 `query_devices` 查数据库主机，确认资源是否饱和；用 `search_knowledge` 查连接池配置规范。

## 判断依据
- 连接数随流量同步上涨：容量不足或连接池配置过大。
- 连接数缓慢爬升不回落：连接泄漏，某服务没有归还连接。
- 突然打满且伴随慢查询：慢语句占住连接。
- 无任何数据库指标：只能依据日志与调用链，结论要写明依据有限。

## 需要人来做的后续
调大 `max_connections`、改连接池参数、重启应用、终止空闲连接都会改动环境，只作建议，需走审批或工单。
