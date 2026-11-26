---
name: postgres-troubleshooting
description: "PostgreSQL 报 deadlock detected，出现 idle in transaction、WAL 回放延迟或 autovacuum 停滞时，查 pg_stat_activity、阻塞 PID、复制槽与 LSN、死元组和旧快照。慢 SQL 对照 pg_stat_statements 与慢日志，检查点和归档异常查 WAL 指标。连接耗尽需定位限制层时选 db-connections。"
compatibility: "postgres >=9.6"
metadata:
  category: "数据库"
  description.en: "For PostgreSQL deadlocks, idle in transaction, WAL lag or stalled autovacuum, check pg_stat_activity, blocker PIDs, slots, LSNs and old snapshots. Use pg_stat_statements for slow SQL and db-connections to locate connection exhaustion."
  description.zh-TW: "PostgreSQL 出現 deadlock detected、idle in transaction、WAL 回放延遲或 autovacuum 停滯時，查 pg_stat_activity、阻塞 PID、複寫槽與 LSN、死元組和舊快照。慢速 SQL 對照 pg_stat_statements 和慢查詢日誌，檢查點和歸檔異常查 WAL 指標。連線耗盡需定位限制層級時用 db-connections。"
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
   - 已有 `Process holding the lock` 时，先按同实例、同一轮事务的 PID 找持锁语句和 `application_name`、连接来源。持锁事务已映射到客户端时，将该客户端服务或任务填入 `object`，在正文交代数据库实例和等待方。缺会话指标时可用能串起同一 PID 的日志取证。
   - 查 `pg_locks_count` 按 `mode` 看走势。标准 collector 仅统计库内的锁，事务号上的等待用会话或日志核对。查 `pg_stat_activity_count` 按 `state` 看会话，有 `wait_event_type` 标签时查 `pg_stat_activity_count{wait_event_type="Lock"}`。某组缺样时，先确认同一时刻 `pg_up` 为 1、同实例其他 activity 序列有样本，且查询范围和标签正确，再判断当时未观测到这类会话。
   - 查 `pg_stat_activity_max_tx_duration`（从 `xact_start` 起算），按 `state`、`application_name`、`usename` 找先增长的事务。查 `rate(pg_stat_database_deadlocks[5m])`，结合 `deadlock detected` 与 `canceling statement due to lock timeout` 区分死锁和等锁超时。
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

### 用操作核对

- **连接耗尽**。核对 connections、active、max_connections 和保留连接，拒绝以日志为准；连接池积压可能在数据库外。用 `postgres.connections`、`postgres.settings` 核对。
- **长事务、事务中空闲与锁等待**。比较 xact_age、query_age 及 idle in transaction；按 PID 和 blocked_by 找阻塞链。语句年龄是等待的上界。用 `postgres.activity`、`postgres.lock_waits` 核对。
- **慢语句**。核对当前库已安装的 schema，用诊断看 queryid、calls 和耗时。累计值需按时间做差。用 `postgres.statement_extension` 核对。
- **复制链路、复制槽积压**。比对 state、sync_state、replay_lag_bytes；看 restart_lsn 和 retained_wal_bytes 的连续变化。用 `postgres.replication`、`postgres.replication_slots` 核对。
- **清理与膨胀**。看 n_dead_tup、清理时间及 phase、扫描页。估计死元组数仅指示风险，未直接测量膨胀。用 `postgres.vacuum_stats`、`postgres.vacuum_progress` 核对。
- **检查点、WAL 与归档**。比对 requested、write_ms、sync_ms 增量；先用 `postgres.checkpoints`、`postgres.wal_archive`、`postgres.settings` 核对。14 起用 `postgres.wal_generation` 比较 WAL 生成量。
- **关键配置**。根据 unit、source 解释当前值，核对连接、内存、超时与 WAL。用 `postgres.settings` 核对。

当前库未安装或未预加载 pg_stat_statements 时转看已有慢日志。可用时按扩展实际 schema 查询 queryid、calls 与对应版本的耗时列，避免取 query。

## 自带工具

- 在 PostgreSQL 13 及以上的备库用 `postgres.wal_receiver` 核对接收器和最近消息时间。主库用 `postgres.replication` 看下游。
- 清理受阻时依次用 `postgres.xmin_holders`、`postgres.slot_xmin_holders`、`postgres.prepared_xacts` 排查旧快照。
- 比较 `postgres.database_stats` 临时文件、会话和冲突计数，再用 `postgres.bgwriter` 和 PostgreSQL 16 及以上的 `postgres.io` 区分后端写入和刷盘。`postgres.wal_generation` 从 14 起可用。

用 `postgres.statement_digests` 查指纹。扩展装在其他 schema 时，用 `postgres.statement_extension` 找位置，再用 `postgres_sql` 查。

用 `run_skill_tool` 按 `load_skill` 返回的工具名调用，多连接时指定 `connection`。结果带组件和版本。失败时按目标版本用 `postgres_sql` 改写只读诊断。诊断持续失败时，记录版本、错误和缺少的证据。

### 版本差异

| 版本 | 差异 |
|---|---|
| 9.6 | 锁等待由 wait_event_type 和 wait_event 表示；复制位置仍使用 XLOG 名称。 |
| 10–12 | 复制视图区分写入、刷盘与回放延迟。扩展旧版使用 total_time。 |
| 13–16 | 扩展新版区分 total_exec_time 和 total_plan_time，规划统计需开启；14 起另有 WAL 生成统计。 |
| 17 | 检查点列移到 pg_stat_checkpointer，不再从 pg_stat_bgwriter 取。 |
| 18 | timed/requested 包含跳过的检查点，done 才是完成数。WAL 写入与同步统计用 `postgres.io`。复制槽可配置闲置失效。 |
| 19（2026-11-19 发布） | log_lock_waits 默认开启，锁等待日志的数量应按新基线比较。 |

PostgreSQL 14 已于 2026-11-12 停止上游支持。

## 判断依据
- 等锁会话增加，且一个 `idle in transaction` 或长时间 `active` 的事务在等锁开始前已持续增长时，用持锁 PID、`application_name`、`usename` 和拓扑定位客户端。证据吻合时，报告的根因对象只写持锁事务的来源服务或任务的名称（不带数据库实例、会话号），数据库实例写在根因描述里作为受影响位置。缺持锁 PID 或客户端映射时，写明缺项，归因待确认。
- 死锁计数上升且出现 `deadlock detected` 时，按日志里的语句对定位死锁；只有锁超时或缺死锁证据时，记录已证实的等待及缺少的计数或日志。
- 用拒绝日志确认连接耗尽并注明限制层。曲线未贴顶时仍可能在采样间隙突发耗尽。缺上限或拒绝证据时，说明已知占用和待确认项。
- LSN 差持续扩大支持复制积压，接收端错误和流状态突变支持复制断开。缺对应的 LSN、流状态或错误日志时，写明能确认到哪一步。
- 少数 `queryid` 的单次耗时升高且慢日志或 span 对得上时，定位到对应语句；长事务结合会话状态区分执行慢和空闲未提交。缺语句原文、调用数或计划时，单列待确认项。
- 死元组与库体积持续增长、清理长期未推进时，排查膨胀与 vacuum。旧快照可能阻止清理，需用会话或日志确认；缺表级趋势、事务号年龄或旧快照证据时，写明待确认项。
- 客户端看到的每次调用都固定多出同一段时间、而实例自身的执行时间、等待和资源都正常时，不是实例内部的问题，按「接口延迟升高排查」技能里固定附加延迟的判断，指向客户端到实例之间的网络或代理路径。

- 备库比较接收与回放的 WAL 位点。主库的 write_lag、flush_lag、replay_lag 在长时间无 WAL 活动时可为 NULL。复制槽同时看 wal_status、safe_wal_size 和失效原因（按版本提供）。
- 空闲未提交的 READ COMMITTED 会话可能依旧持锁。只有看到旧 backend_xmin 才把该会话记为清理阻塞候选；也检查复制槽及遗留两阶段事务。
- 语句指纹在大版本之间可能变化。规划统计和 I/O 计时依赖独立开关，计时为零时先核对配置。
- 目标实例连接仍有余量、阻塞链为空且相关计数未增长时，只记录已覆盖范围未见连接耗尽或阻塞。

## 需要人来做的后续
可由有授权的人只读补查 `pg_stat_activity`、`pg_blocking_pids`、复制槽状态、语句统计或执行计划。终止会话、改连接上限或日志配置、调整复制、执行 vacuum 都会改动环境，只作建议，需走审批或工单。

## 参考

- [PostgreSQL 17 发布说明](https://www.postgresql.org/docs/release/17.0/)
- [PostgreSQL 18 发布说明](https://www.postgresql.org/docs/release/18.0/)
- [PostgreSQL 19 发布说明](https://www.postgresql.org/docs/release/19.0/)
- [语句统计扩展](https://www.postgresql.org/docs/13/pgstatstatements.html)
- [事务清理边界](https://pganalyze.com/docs/checks/vacuum/xmin_horizon)
