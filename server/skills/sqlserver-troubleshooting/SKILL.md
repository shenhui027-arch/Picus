---
name: sqlserver-troubleshooting
description: "SQL Server 请求被阻塞、响应变慢、连接拒绝、tempdb 或事务日志空间告警时，按实例查 DMV 中的 head blocker、长事务、wait stats、memory grants、日志复用和文件 I/O 延迟。Always On 可用性组同步异常查 HADR 副本状态，备份告警查 SQL Server Agent 作业。"
compatibility: "sqlserver >=15.0"
metadata:
  category: "数据库"
  description.en: "For SQL Server blocking, slowness, connection refusals, or tempdb or log pressure, check DMV blockers, transactions, waits, memory grants, log reuse and file I/O. Check HADR replicas for Always On lag, and SQL Server Agent jobs for failed backups."
  description.zh-TW: "SQL Server 請求受阻、回應變慢、連線遭拒、tempdb 或交易日誌空間告警時，依執行個體查 DMV 中的 head blocker、長交易、wait stats、memory grants、日誌重複使用與檔案 I/O 延遲。Always On 可用性群組同步異常時查 HADR 複本狀態，備份告警時查 SQL Server Agent 作業。"
  picus-tools: "get_topology get_metric_capabilities query_promql log_overview log_samples query_logql"
  title: "SQL Server 排查"
  title.zh-TW: "SQL Server 故障診斷"
  title.en: "SQL Server troubleshooting"
---

## 适用场景

SQL Server 连接被拒绝、请求变慢或出现存储、高可用告警时，按实际服务实例排查。

## 步骤

先定位到应用实际使用的实例。SQL Server 2019 用 15.x 变体，2022 用 16.x 变体。2019 与 2022 的 DMV 授权不同。报 300、297、229 或 916 时记录权限缺口和实例版本。

### 连接、阻塞和长事务

用 `sqlserver.version`、`sqlserver.connection_count` 和 `sqlserver.sessions_by_client` 核对启动时间、连接数及来源。大量 sleeping 会话可能来自正常连接池，只有未提交事务和阻塞链同时出现才支持忘记提交。用 `sqlserver.blocked_requests` 与 `sqlserver.head_blockers` 配对，负数阻塞 ID 属特殊状态。用 `sqlserver.lock_waits`、`sqlserver.waiting_tasks` 与 `sqlserver.long_transactions` 对齐等待持续时长。`sqlserver.deadlocks` 与 `sqlserver.lock_counters` 比较两次增量并排除重启。

### 性能与资源

用 `sqlserver.wait_stats` 区分资源等待与 CPU 排队，再核对 `sqlserver.schedulers`、`sqlserver.running_requests` 和 `sqlserver.top_cpu_statements`。环形缓冲区 `sqlserver.cpu_ring_buffer` 只作辅助，虚拟化环境的零值可能失真。用 `sqlserver.memory`、`sqlserver.memory_counters`、`sqlserver.memory_grants_waiting` 和 `sqlserver.settings` 核对内存授予压力。容器限额与宿主总内存口径可能不同。

### 存储、备份和作业

用 `sqlserver.tempdb_space`、`sqlserver.tempdb_sessions`、`sqlserver.tempdb_snapshot_txns` 和 `sqlserver.tempdb_files` 区分版本存储、排序和临时对象。用 `sqlserver.log_reuse`、`sqlserver.log_usage`、`sqlserver.log_files_limited`、`sqlserver.transaction_log_bytes` 交叉核对日志压力。空闲实例的复用状态可能仍是 NOTHING。用 `sqlserver.io_stats` 采两次区分数据读和日志写延迟，对照 `sqlserver.database_sizes`、`sqlserver.volume_space` 及主机文件系统余量。用 `sqlserver.backups` 查看成功备份，失败对照 `sqlserver.agent_failed_jobs`、`sqlserver.agent_job_runs` 和 `sqlserver.agent_jobs_disabled`。历史为空时先确认 Agent 和保留策略。

### 数据库和高可用状态

先用 `sqlserver.hadr_enabled` 确认实例启用了 HADR，再用 `sqlserver.ag_replicas`、`sqlserver.ag_databases` 检查各副本的同步状态，数据移动挂起时 lag 可能仍为零。镜像用 `sqlserver.mirroring`。用 `sqlserver.database_state` 和 `sqlserver.suspect_pages` 核对恢复、离线和受损页，结合实例错误日志确认时间。

固定操作失败时，用 `run_skill_tool` 调 `sqlserver_sql`，按 `load_skill` 给出的参数选择模板、缩小行数。核对返回的报错和版本。`sqlserver.statement_text` 和 `sqlserver.blocked_statement_text` 需要显式启用，只交付会话、哈希、统计与遮蔽标记。

## 判断依据

用阻塞链、事务状态和等待持续时长定位持锁会话。判断性能瓶颈时，将同一实例的等待增量与 CPU、内存授予或文件 I/O 的同期变化对齐。

- 故障窗内无新增拒绝或死锁、目标存储有余量，且已启用的副本保持同步时，只记录已查方向未见异常。

## 需要人来做的后续

由 DBA 核对 DMV 授权缺口及实例错误日志。终止会话、修改作业或切换副本须经审批。
