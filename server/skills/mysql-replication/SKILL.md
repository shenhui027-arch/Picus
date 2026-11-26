---
name: mysql-replication
description: "MySQL 或 MariaDB 异步、半同步复制延迟，或 IO／SQL 线程停止时，按实例和通道对照 Seconds_Behind_Source／Seconds_Behind_Master、位点、心跳、Last_IO_Errno 和 Last_SQL_Errno，用历史采样与日志界定中断和恢复。Galera、Group Replication 仲裁或流控选 mysql-cluster-troubleshooting。"
compatibility: "mysql >=5.7"
metadata:
  category: "数据库"
  description.en: "For MySQL or MariaDB async or semisync lag or stopped IO/SQL threads, check each channel's positions, heartbeat, Seconds_Behind_Source and thread errors. Use mysql-cluster-troubleshooting for Galera or Group Replication quorum and flow control."
  description.zh-TW: "MySQL 或 MariaDB 非同步、半同步複寫延遲，或 IO／SQL 執行緒停止時，依執行個體和通道對照 Seconds_Behind_Source／Seconds_Behind_Master、位點、心跳、Last_IO_Errno 和 Last_SQL_Errno，用歷史樣本與日誌界定中斷及恢復時間。Galera、Group Replication 仲裁或流量控制用 mysql-cluster-troubleshooting。"
  picus-tools: "query_promql query_logql"
  title: "MySQL 复制排查"
  title.en: "MySQL replication troubleshooting"
  title.zh-TW: "MySQL 複寫排查"
---
## 适用场景
适用于 MySQL 或 MariaDB 的异步、半同步复制。Galera、Group Replication 和 ProxySQL 用「MySQL 集群排查」。

## 步骤
1. 用 `query_promql` 在故障时间窗内发现实际指标名，例如 `count by (__name__) ({__name__=~"mysql_slave_status_.*"})`。`mysql_slave_status_` 前缀下可能出现新旧命名，包括 `slave_io_running` / `replica_io_running`、`slave_sql_running` / `replica_sql_running` 和 `seconds_behind_master` / `seconds_behind_source`。结果截断时，按线程状态、错误号或延迟缩小指标名匹配范围。查看原始序列的实际标签，按同一实例、同一复制通道做范围查询，直接查线程状态、`mysql_slave_status_last_io_errno`、`mysql_slave_status_last_sql_errno` 和复制延迟。用同一时间窗核对实例在线状态和运行时长或启动时间。
2. 用 `changes` 中 `1→0` 和 `0→1` 的相邻样本分别界定线程何时不再运行、何时重新运行，复制延迟也按相邻样本界定何时开始或结束异常。只收到结论时，按结果中的引用用 `read_result` 取回明细。精度取决于采集间隔和查询步长。遇到 `null` 就分段，若边界落在缺测区间或查询开始前，写明无法确认的时间。遇到省略标记就缩小时间窗重查。线程状态的最后样本仍为 `0` 时，写「截至最后样本仍未运行，恢复未确认」。
3. 缺少状态、错误号、延迟或在线证据时，写明缺哪项。当前异常先用 `mysql.replica_status` 补查，或用 `query_logql` 查同一实例的错误日志。用状态查询确认当前值，历史起止以当时的样本和日志为准。

### 用操作核对

- **连接打满或拒绝**。看 Threads_connected、Threads_running、Max_used_connections、max_connections 和 Connection_errors_max_connections 增量。Aborted_connects 也含认证、握手失败。用 `mysql.global_status`、`mysql.settings` 核对。
- **锁等待与死锁**。看 waiting_pid、blocking_pid 和 wait_seconds。死锁计数增量证明区间内发生过，具体时刻看日志。用 `mysql.lock_waits`、`mysql.deadlocks` 核对。
- **复制中断或延迟**。分开核对接收、回放线程、错误号、延迟和通道。延迟为 0 或 NULL 时结合接收状态和时间序列。用 `mysql.replica_status` 核对。

复制工具保留线程状态、通道、延迟和错误号。用已有错误日志核对错误的具体原因。MariaDB 多源按 Connection_name 逐路核对，默认连接只能代表一路。

## 自带工具

- MySQL 及 Percona 用 `mysql.replication_connection` 核对源心跳，用 `mysql.replication_workers` 核对回放错误。每个 worker 的最后应用时间以变体返回列为准。MariaDB 用复制通道状态和日志。

用 `run_skill_tool` 按 `load_skill` 返回的工具名调用，多连接时指定 `connection`。结果带组件和版本。失败时按目标版本用 `mysql_sql` 改写只读诊断。诊断持续失败时，记录版本、错误和缺少的证据。

### 版本差异

| 版本 | 差异 |
|---|---|
| MySQL 5.7／8.0.0–8.0.21 | 字段名称保留 Slave 和 Master，逐通道看状态。 |
| MySQL 8.0.22–8.0.x | 支持 REPLICA 语法，字段改为 Replica 和 Source。 |
| MySQL 8.4、9.7 LTS | 复制用 `SHOW REPLICA STATUS`，8.4 起删除旧写法。 |
| MySQL 26.x | 沿用 REPLICA 语法。按探测到的版本和返回列解释状态。 |
| MariaDB 10.5.1+ | 多源用 `SHOW ALL REPLICAS STATUS`，输出仍为 Slave 和 Master 字段。 |

MySQL 5.7 已于 2023-10 停止上游支持，8.0 已于 2026-04-30 停止上游支持。MariaDB 10.5 已于 2025-06 停止上游支持，10.6 已于 2026-07-06 停止上游支持。

## 判断依据
- IO 线程由运行转为不运行、整段时间 `Last_IO_Errno=0`，且实例持续在线、未重启时，查操作记录确认是否人为停止以及发起方。连接中断时 IO 线程会处于重连状态并留下非零错误号（exporter 把重连也记为 `0`，靠错误号区分）；日志或复制状态显示在重连、或错误号非零时，按下一条判断。
- IO 或 SQL 线程出现非零错误号时，按对应线程的错误号、错误发生时间和实例日志，判断连接、认证或其他复制错误。核对错误时间是否落在本轮故障窗内。

- 空闲或链路变慢时 `Seconds_Behind_Source` 仍可能是 0。按同一通道对照读取及执行位点、最近心跳和 worker 原始提交与应用完成时间。MariaDB 并行复制的延迟也需要位点互证。
- 目标通道的接收、回放持续运行，心跳新鲜且位点差未扩大时，只记录该通道在窗口内未见复制中断或积压。

## 需要人来做的后续
以下都会改动环境，只作建议，需走审批或工单：重新启动复制线程（`START REPLICA`）、调整复制配置或账号权限、修复主从数据不一致。

## 参考

- [MySQL 复制状态](https://dev.mysql.com/doc/refman/8.4/en/show-replica-status.html)
- [MySQL 8.4 移除项](https://dev.mysql.com/doc/refman/8.4/en/mysql-nutshell.html)
- [MySQL 26.7 发布说明](https://dev.mysql.com/doc/relnotes/mysql/26.10/en/news-26-7-0.html)
- [MySQL 死锁与锁等待](https://dev.mysql.com/doc/refman/8.4/en/innodb-deadlocks.html)
- [MariaDB 多源复制](https://mariadb.com/kb/en/show-replica-status/)
- [MariaDB Performance Schema](https://mariadb.com/kb/en/performance-schema-overview/)
