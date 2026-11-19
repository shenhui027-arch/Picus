---
name: mysql-slow-query
description: "数据库变慢、接口因数据库超时时，判断是不是慢查询、集中在哪类语句、影响哪些服务。"
metadata:
  category: "数据库"
  description.en: "Investigate slow queries, affected statements, and impacted services when the database slows down or requests time out."
  description.zh-TW: "資料庫變慢或端點逾時時，調查慢查詢、涉及的語句與受影響的服務。"
  picus-tools: "get_metric_capabilities query_promql log_overview log_samples query_logql query_traces get_trace query_devices search_knowledge"
  title: "MySQL 慢查询排查"
  title.en: "MySQL slow queries"
  title.zh-TW: "MySQL 慢查詢排查"
---
## 适用场景
告警或用户反馈数据库响应变慢、接口超时，怀疑是 MySQL 慢查询，或慢查询计数在持续上升。

## 步骤
1. 用 `log_overview` 对比受影响服务的超时、死锁和锁等待模板。以故障起点为界，用 `start`、`end`、`baseline_start`、`baseline_end` 给出等长且有界的 RFC3339 窗口。用 `log_samples(ref=<sample_ref>)` 核实原文。若数据库已把慢日志送入 Loki，用 `query_logql` 在明确的 `start`、`end` 内查询，如 `{service_name="<慢日志上报服务>"} |~ "(?i)slow|Query_time"`，服务标签以现场为准。
2. 日志有 `trace_id` 时用 `get_trace(trace_id=<ID>)` 核对应用与数据库的调用关系。否则用 `query_traces` 按受影响的 `service`、`start`、`end` 和 `min_duration_ms` 抽样，再用 `get_trace` 查看数据库 span 的操作和耗时。SQL 以慢日志或工具实际返回为准，成功 span 不返回 SQL 属性。缺少原文、锁等待详情或执行计划时，需要人确认。
3. 若现场接入了 mysqld_exporter，用 `query_promql` 查 `rate(mysql_global_status_slow_queries[5m])`、`mysql_global_status_threads_running` 和 `rate(mysql_global_status_questions[5m])`，加上已确认的同一数据库实例标签。没有这些序列时，慢查询计数和线程数需要人确认。
4. 已确认数据库运行主机时，用 `get_metric_capabilities(device=<设备 ID>)` 拿主机口径与选择器，查负载（`node_load5` 或 `system_cpu_load_average_5m`）和磁盘读写（`rate(node_disk_io_time_seconds_total[5m])` 或 `rate(system_disk_io_bytes_total[5m])`）。数据库跑在容器或 Pod 里时，按「容器资源与 OOM」技能看内存上限与 CPU 限流；工具说明没有这类指标时如实写明。备份或变更时间由记录或人确认。
5. 用 `search_knowledge` 搜慢查询和索引相关的已知案例，有 SQL 证据时再按语句查。

## 判断依据
- 延迟与慢查询速率同升且集中在少数已核实的语句时，优先检查索引、锁等待和执行计划。
- 查询量或磁盘读写突增时，与调用方及已确认的任务时间核对。缺少慢日志时，根据链路样本说明观察到的时延和需要人确认的内容。

## 需要人来做的后续
以下都会改动环境，只作建议，需走审批或工单：补索引、改写语句、调整 `long_query_time` 或连接池参数、终止占用过大的会话。
