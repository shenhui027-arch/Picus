---
name: postgres-troubleshooting
description: "PostgreSQL 变慢、报错或告警时，按锁等待与死锁、连接耗尽、复制延迟或断开、慢查询与长事务、膨胀与 vacuum 五个方向取证，确定是哪一类、哪个实例或会话来源、从何时开始。"
compatibility: "postgres >=9.6"
metadata:
  category: "数据库"
  description.en: "When PostgreSQL slows down, returns errors, or fires an alert, investigate lock waits and deadlocks, connection exhaustion, replication lag or disconnection, slow queries and long transactions, and bloat and vacuum. Identify the issue, affected instance or session source, and onset."
  description.zh-TW: "PostgreSQL 變慢、出錯或告警時，依鎖等待與死結、連線耗盡、複寫延遲或中斷、慢查詢與長交易、膨脹與 vacuum 五個方向查證，確認問題類型、執行個體或工作階段來源，以及開始時間。"
  picus-tools: "get_metric_capabilities query_promql log_overview log_samples query_logql query_traces get_trace get_restarts query_kube query_devices get_topology search_knowledge"
  title: "PostgreSQL 故障排查"
  title.en: "PostgreSQL troubleshooting"
  title.zh-TW: "PostgreSQL 故障排查"
---
## 适用场景
PostgreSQL 变慢、客户端报错或收到告警，需要把实例异常、会话阻塞及受影响的调用方联系起来。

## 步骤
1. 用 `get_metric_capabilities` 了解采集覆盖。用 `query_promql` 即时查询 `count by (__name__) ({__name__=~"pg_(stat_activity|locks|settings|stat_database|up|postmaster).*"})` 和 `count by (__name__) ({__name__=~"pg_(stat_)?replication.*"})`，先看实际指标名，再查原始序列核对标签。缺少可选采集项时，转查日志或写明缺项。
2. 用 exporter 的 `instance`、`job` 和现场已有的主机、环境及服务标签缩小范围。用 `get_topology(node=<实例或服务>)` 的普通子图核对主从关系。`impact=true` 只用于查受影响的上游。下列 PromQL 在同一故障窗按实例筛选，库、会话和表标签以实际序列为准。
   - 裸进程或容器用 `query_devices(name=<主机>)` 核对运行主机，用 `get_restarts(host=<主机>, name=<观测到的对象名>)` 核对重启及观测覆盖。Pod 用 `query_kube(action=get, resource=pod, namespace=<命名空间>, name=<Pod>)` 看状态和上次终止，多集群时带 `cluster`。内存上限和 CPU 限流参照「容器资源与 OOM」。
   - 查 `pg_up` 和现场的启动时间指标（如 `pg_postmaster_start_time_seconds`），核对故障前后可达性及启动时间是否变化。
3. 按故障时间窗和等长基线用 `log_overview`（`service`、`start`、`end`、`baseline_start`、`baseline_end`）找新模板及突增，用 `log_samples(ref=<sample_ref>)` 取原文。用 `query_logql` 指定 `start`、`end`，按各场景的关键字查数据库和客户端日志。事务起点早于查询窗口时，往前扩窗查持锁 PID 的语句与客户端身份。
4. **锁等待与死锁**
   - 查 `pg_locks_count` 按 `mode` 看走势。标准 collector 仅统计库内的锁，事务号上的等待用会话或日志核对。查 `pg_stat_activity_count` 按 `state` 看会话，有 `wait_event_type` 标签时查 `pg_stat_activity_count{wait_event_type="Lock"}`。某组缺样时，先确认同一时刻 `pg_up` 为 1、同实例其他 activity 序列有样本，且查询范围和标签正确，再判断当时未观测到这类会话。
   - 查 `pg_stat_activity_max_tx_duration`（从 `xact_start` 起算），按 `state`、`application_name`、`usename` 找先增长的事务。查 `rate(pg_stat_database_deadlocks[5m])` 核对死锁。用 `still waiting for`、`Process holding the lock`、`deadlock detected`、`canceling statement due to lock timeout` 找等待方、持锁 PID 和相关语句。
5. **连接耗尽**
   - 用 `pg_stat_database_numbackends` 核对同一实例各库占用，用 `pg_stat_activity_count` 拆状态和来源（collector 排除自身）。用 `pg_settings_max_connections` 按版本及连接角色扣除适用的 `pg_settings_superuser_reserved_connections` 和 `pg_settings_reserved_connections`（有则用），按「数据库连接数打满」核对实际限制层。
   - 查 `remaining connection slots are reserved`、`too many clients already`，区分数据库拒绝和客户端连接池等待。
6. **复制延迟或断开**
   - 按发现结果查 `pg_replication_lag_seconds`（旧版自定义查询名为 `pg_replication_lag`）和 `pg_replication_is_replica`。接收与回放 LSN 相等时 `pg_replication_lag_seconds` 为 0，停止接收后也可能为 0。在主库查 `pg_stat_replication_pg_wal_lsn_diff`，按复制连接标签对齐从库，结合连接序列、LSN 差与断流日志判断。
   - 查 `pg_replication_slots_active` 和 `pg_replication_slots_pg_wal_lsn_diff`，按槽看是否活跃及保留的 WAL 字节，旧前缀以发现结果为准。查 `terminating walreceiver`、`requested WAL segment` 与 `has already been removed`、`could not receive data from WAL stream`。
7. **慢查询与长事务**
   - 查 `pg_stat_activity_max_tx_duration`、`rate(pg_stat_database_xact_commit[5m])`、`rate(pg_stat_database_temp_bytes[5m])`（字节每秒）和 `rate(pg_stat_database_blks_read[5m])`（块每秒）。用 `count by (__name__) ({__name__=~"pg_stat_statements_.*"})` 发现语句指标。求平均耗时时，将 `rate(pg_stat_statements_seconds_total[5m])` 与 `rate(pg_stat_statements_calls_total[5m])` 按同一 `instance`、`datname`、`user`、`queryid` 匹配后相除，只计算调用速率大于 0 的组。
   - 日志查 `duration:`（取决于 `log_min_duration_statement` 的设置）和 `temporary file`。用 `query_traces(service=<调用方>, start=<起点>, end=<终点>, min_duration_ms=<毫秒>)` 抽样并用 `get_trace(trace_id=<ID>)` 看数据库 span。用 `search_knowledge` 查已知语句或故障模式。
8. **膨胀与 vacuum**
   - 查 `pg_stat_user_tables_n_dead_tup` 对照 `pg_stat_user_tables_n_live_tup`，按表看 `pg_stat_user_tables_last_autovacuum`、`pg_stat_user_tables_autovacuum_count`，对照 `pg_database_size_bytes` 的走势及长事务。
   - 用 `count by (__name__) ({__name__=~"pg_database_wraparound_.*"})` 发现事务号年龄指标，如 `pg_database_wraparound_age_datfrozenxid`。旧名带 `_seconds` 时仍按事务号个数解读。日志查 `automatic vacuum of table`、`oldest xmin is far in the past`、`must be vacuumed within`。

## 自带工具
指标和日志仍是首选。下面几种情况指标答不了，用 `run_skill_tool` 调本技能的操作，`host` 填实例所在的主机，一台主机上有多个实例时用 `connection` 指定，不要给 `container`：
- 连接数或活跃会话数上升，要知道此刻是哪些语句在跑、有没有 idle in transaction 的长事务：`activity`。
- 锁等待或死锁上升，要知道是谁挡住了谁：`lock_waits`，再用 `activity` 看挡路的会话。
- 复制延迟升高，要知道是哪个备库落后、慢在写入、刷盘还是回放：在主库上用 `replication`。
- 要核对某个参数此刻的值：`settings`。

工具结果的开头写着组件和版本，固定操作会按版本自动选写法。操作失败时结果里有组件的原始报错：按那个版本号，用 `postgres_sql` 自己写等价的只读查询再试（一条 SELECT、SHOW 或不带 ANALYZE 的 EXPLAIN，只能查 pg_catalog、pg_stat_* 和 information_schema）；同一个连接上诊断查询连续失败 3 次后会被拦下，那时把这一项写进缺口。工具返回「不适用」「主机未授权」「主机上没有登记 postgres 连接」时，写明这一项需人工确认，不要重试。结束会话等处置交给人；语句文本里可能带业务数据，报告里只引用定位问题需要的部分。

### 版本差异
只列影响排查判断的差异；写法上的差异由操作按版本自动处理。

| 版本 | 差异 |
|---|---|
| 9.6 | `pg_stat_activity` 用 `wait_event_type`、`wait_event` 取代 `waiting`，并有 `pg_blocking_pids()` |
| 10 | `xlog` 全部改名为 `wal`（`pg_current_wal_lsn`、`replay_lsn`），`pg_stat_replication` 增加 `write_lag`、`flush_lag`、`replay_lag` |
| 13 | `pg_stat_statements` 的 `total_time` 拆成 `total_plan_time`、`total_exec_time` |
| 17 | 检查点统计从 `pg_stat_bgwriter` 移到 `pg_stat_checkpointer` |

## 判断依据
- 等锁会话增加，且一个 `idle in transaction` 或长时间 `active` 的事务在等锁开始前已持续增长时，用持锁 PID、`application_name`、`usename` 和拓扑定位客户端。证据吻合时，报告的根因对象只写持锁事务的来源服务或任务的名称（不带数据库实例、会话号），数据库实例写在根因描述里作为受影响位置。缺持锁 PID 或客户端映射时，写明缺项，归因待确认。
- 死锁计数上升且出现 `deadlock detected` 时，按日志里的语句对定位死锁；只有锁超时或缺死锁证据时，记录已证实的等待及缺少的计数或日志。
- 用拒绝日志确认连接耗尽并注明限制层。曲线未贴顶时仍可能在采样间隙突发耗尽。缺上限或拒绝证据时，说明已知占用和待确认项。
- LSN 差持续扩大支持复制积压，接收端错误和流状态突变支持复制断开。缺对应的 LSN、流状态或错误日志时，写明能确认到哪一步。
- 少数 `queryid` 的单次耗时升高且慢日志或 span 对得上时，定位到对应语句；长事务结合会话状态区分执行慢和空闲未提交。缺语句原文、调用数或计划时，单列待确认项。
- 死元组与库体积持续增长、清理长期未推进时，排查膨胀与 vacuum。旧快照可能阻止清理，需用会话或日志确认；缺表级趋势、事务号年龄或旧快照证据时，写明待确认项。
- 客户端看到的每次调用都固定多出同一段时间、而实例自身的执行时间、等待和资源都正常时，不是实例内部的问题，按「接口延迟升高排查」技能里固定附加延迟的判断，指向客户端到实例之间的网络或代理路径。

## 需要人来做的后续
可由有授权的人只读补查 `pg_stat_activity`、`pg_blocking_pids`、复制槽状态、语句统计或执行计划。终止会话、改连接上限或日志配置、调整复制、执行 vacuum 都会改动环境，只作建议，需走审批或工单。
