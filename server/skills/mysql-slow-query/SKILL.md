---
name: mysql-slow-query
description: "数据库变慢、接口因数据库超时时，判断是不是慢查询、集中在哪类语句、影响哪些服务；每条语句都固定变慢而数据库内部正常时，转向应用到数据库之间的网络路径。"
compatibility: "mysql >=5.7"
metadata:
  category: "数据库"
  description.en: "Investigate slow queries, affected statements, and impacted services when the database slows down or requests time out, and turn to the network path between application and database when every statement is slower by the same amount while the database itself looks normal."
  description.zh-TW: "資料庫變慢或端點逾時時，調查慢查詢、涉及的語句與受影響的服務；每條語句都固定變慢而資料庫內部正常時，轉向應用程式到資料庫之間的網路路徑。"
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

## 自带工具
指标和日志仍是首选。下面几种情况指标答不了，用 `run_skill_tool` 调本技能的操作，`host` 填实例所在的主机，一台主机上有多个实例时用 `connection` 指定，不要给 `container`：
- 慢查询或活跃线程数正在上升，要知道此刻是哪些语句在跑、卡在什么状态：`processlist`。
- 行锁等待上升，要知道是谁挡住了谁：`lock_waits`（按版本自动选锁视图），再用 `processlist` 看持锁的会话在做什么。
- 要核对某个状态计数此刻的值（如 `Innodb_row_lock_current_waits`）：`global_status`。

工具结果的开头写着组件和版本，固定操作会按版本自动选写法。操作失败时结果里有组件的原始报错：按那个版本号，用 `mysql_sql` 自己写等价的只读查询再试（一条 SELECT、SHOW 或 EXPLAIN，只能查系统库）；同一个连接上诊断查询连续失败 3 次后会被拦下，那时把这一项写进缺口。工具返回「不适用」「主机未授权」「主机上没有登记 mysql 连接」时，写明这一项需人工确认，不要重试。结束会话、加索引等处置交给人；语句文本里可能带业务数据，报告里只引用定位问题需要的部分。

### 版本差异
只列影响排查判断的差异；写法上的差异由操作按版本自动处理。

| 版本 | 差异 |
|---|---|
| 8.0 | 锁信息在 `performance_schema.data_locks`、`data_lock_waits`；5.7 是 `information_schema.innodb_locks`、`innodb_lock_waits`（8.0 已删除） |
| 8.0 | 查询缓存已删除，`Qcache_*` 状态和相关判断不再适用 |
| 5.7 | `max_execution_time` 只对 SELECT 生效；MariaDB 用 `max_statement_time`（秒） |
| MariaDB | 没有 `performance_schema.data_lock_waits`，锁等待在 `information_schema` 的 InnoDB 视图里 |

## 判断依据
- 延迟与慢查询速率同升且集中在少数已核实的语句时，优先检查索引、锁等待和执行计划。
- 查询量或磁盘读写突增时，与调用方及已确认的任务时间核对。缺少慢日志时，根据链路样本说明观察到的时延和需要人确认的内容。
- 链路里每条 SQL 都固定多出同一段时间（不随语句变化，或按往返次数成整数倍），而慢查询、锁等待、活跃线程和数据库主机资源都正常时，不是数据库内部变慢：延迟加在应用到数据库之间的网络或代理路径上。按「接口延迟升高排查」技能里固定附加延迟的判断写根因和缺口，并查两端主机的重传与丢包；没有网络数据时按推断写出，不要因此提交 inconclusive。

## 需要人来做的后续
以下都会改动环境，只作建议，需走审批或工单：补索引、改写语句、调整 `long_query_time` 或连接池参数、终止占用过大的会话。
