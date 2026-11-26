---
name: mysql-slow-query
description: "MySQL 或 MariaDB 慢查询计数、SQL 耗时或锁等待上升时，比对 Slow_queries、慢日志 Query_time、Performance Schema 语句指纹、活跃会话和阻塞 PID，定位拖慢接口的语句、长查询或死锁。连接池耗尽选 db-connections。若每次调用固定多出一段时间且库内指标正常，选 service-latency 核对连接取得和传输。"
compatibility: "mysql >=5.7"
metadata:
  category: "数据库"
  description.en: "For MySQL or MariaDB slow queries, lock waits or deadlocks, compare Slow_queries, Query_time, statement digests and blocker PIDs. Use db-connections for pool exhaustion and service-latency for fixed added delay with normal database execution."
  description.zh-TW: "MySQL 或 MariaDB 慢查詢計數、SQL 耗時或鎖定等待增加時，比對 Slow_queries、慢查詢日誌的 Query_time、Performance Schema 語句指紋、作用中工作階段和阻塞 PID，定位拖慢端點的語句、長查詢或死結。連線池耗盡用 db-connections。若每次呼叫固定多出一段時間且資料庫內部指標正常，用 service-latency 核對取得連線與傳輸的耗時。"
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

### 用操作核对

- **慢查询、正在运行的长查询**。先定位慢日志和指纹；比较 calls 和 total_us 增量，按 elapsed_seconds 找当前会话。累计排名易受历史高峰影响。用 `mysql.statement_digests`、`mysql.processlist`、`mysql.global_status` 核对。
- **锁等待与死锁**。看 waiting_pid、blocking_pid 和 wait_seconds。死锁计数增量证明区间内发生过，具体时刻看日志。用 `mysql.lock_waits`、`mysql.deadlocks` 核对。

用时间窗内的指纹增量对照慢日志与活跃会话。没有指纹时先确认 Performance Schema 及对应消费者是否启用。

## 自带工具

用 `run_skill_tool` 按 `load_skill` 返回的工具名调用，多连接时指定 `connection`。结果带组件和版本。失败时按目标版本用 `mysql_sql` 改写只读诊断。诊断持续失败时，记录版本、错误和缺少的证据。

### 版本差异

| 版本 | 差异 |
|---|---|
| MySQL 5.7 / MariaDB 10.5+ | 锁等待使用 InnoDB 信息视图。 |
| MySQL 8.0+ | 锁等待改用 Performance Schema 锁视图；查询缓存已移除。 |
| MySQL / MariaDB | max_execution_time 以毫秒计，MariaDB 的 max_statement_time 以秒计。 |
| MySQL 26.x | 9.7 后改用日历版本。26.7 改过指纹计算，升级前后分别比较。 |

MySQL 5.7 已于 2023-10 停止上游支持，8.0 已于 2026-04-30 停止上游支持。MariaDB 10.5 已于 2025-06 停止上游支持，10.6 已于 2026-07-06 停止上游支持。

## 判断依据
- 延迟与慢查询速率同升且集中在少数已核实的语句时，优先检查索引、锁等待和执行计划。
- 查询量或磁盘读写突增时，与调用方及已确认的任务时间核对。缺少慢日志时，根据链路样本说明观察到的时延和需要人确认的内容。
- 链路里每条 SQL 都固定多出同一段时间（不随语句变化，或按往返次数成整数倍），而慢查询、锁等待、活跃线程和数据库主机资源都正常时，不是数据库内部变慢：延迟加在应用到数据库之间的网络或代理路径上。按「接口延迟升高排查」核对两端重传、丢包以及客户端连接取得时间。证据仅支持路径层推断时，列出待区分的环节。

- MariaDB 默认关闭 Performance Schema。先看采集状态，用慢日志补证。阻塞方空闲时仍可能持锁，按阻塞 PID 找事务起点。用死锁计数和错误日志区分死锁与等待超时。
- 目标实例慢查询速率和同口径耗时处于基线，且故障窗内无阻塞证据时，只记录已覆盖范围未见库内慢查询或锁等待异常。

## 需要人来做的后续
以下都会改动环境，只作建议，需走审批或工单：补索引、改写语句、调整 `long_query_time` 或连接池参数、终止占用过大的会话。

## 参考

- [MySQL 复制状态](https://dev.mysql.com/doc/refman/8.4/en/show-replica-status.html)
- [MySQL 8.4 移除项](https://dev.mysql.com/doc/refman/8.4/en/mysql-nutshell.html)
- [MySQL 26.7 发布说明](https://dev.mysql.com/doc/relnotes/mysql/26.10/en/news-26-7-0.html)
- [MySQL 死锁与锁等待](https://dev.mysql.com/doc/refman/8.4/en/innodb-deadlocks.html)
- [MariaDB 多源复制](https://mariadb.com/kb/en/show-replica-status/)
- [MariaDB Performance Schema](https://mariadb.com/kb/en/performance-schema-overview/)
