---
type: 产品手册
owner: 数据库组
updated: 2026-10-08
---

# MySQL 8.0 常用参数速查手册

本手册汇总 MySQL 8.0（8.0.30 及以上）运维中常用的服务器参数，给出含义、默认值、建议值与是否可在线修改。"建议值"针对 16 核 64 GB 内存的 OLTP 主库，其他规格需按比例调整。

## 1. 使用说明

- "在线修改"列：`是` 表示可通过 `SET GLOBAL` 立即生效；`否` 表示需要修改配置文件并重启；`部分` 表示有条件。
- 查看当前值：

```sql
SHOW GLOBAL VARIABLES LIKE 'max_connections';
SELECT @@GLOBAL.innodb_buffer_pool_size / 1024 / 1024 / 1024 AS bp_gb;
```

- 查看参数来源与是否持久化：

```sql
SELECT variable_name, variable_source, variable_path
FROM performance_schema.variable_info
WHERE variable_name IN ('max_connections', 'wait_timeout');
```

> 注意：任何生产参数修改都必须有变更单，并记录旧值、新值、修改人和回滚方式。

## 2. 连接相关

| 参数 | 含义 | 默认值 | 建议值 | 在线修改 | 注意事项 |
| --- | --- | --- | --- | --- | --- |
| `max_connections` | 允许的最大并发连接数 | 151 | 1000 至 2000 | 是 | 每个连接占内存；需与应用连接池总量匹配，并保留 20 个以上给运维 |
| `max_user_connections` | 单个账号的最大连接数 | 0（不限制） | 对报表、第三方账号设置 | 是 | 用于隔离，防止单个账号耗尽连接 |
| `wait_timeout` | 非交互连接空闲多久被关闭（秒） | 28800 | 600 至 3600 | 是 | 只对新连接生效；连接池 `maxLifetime` 要更小 |
| `interactive_timeout` | 交互式连接（如 mysql 客户端）空闲超时 | 28800 | 3600 | 是 | 与 `wait_timeout` 保持同一数量级 |
| `max_connect_errors` | 同一主机连续失败连接次数上限 | 100 | 100000 | 是 | 超过会被封禁，用 `TRUNCATE TABLE performance_schema.host_cache` 解除（`FLUSH HOSTS` 自 8.0.23 起已弃用） |
| `connect_timeout` | 握手阶段超时（秒） | 10 | 10 | 是 | 网络差时可调大 |
| `back_log` | 连接请求队列长度 | -1（自动） | 1024 | 否 | 突发连接较多时调大 |
| `thread_cache_size` | 线程缓存数量 | -1（自动） | 64 | 是 | 看 `Threads_created` 增长是否过快 |
| `max_allowed_packet` | 单个包最大大小 | 64M | 64M 至 256M | 是 | 大字段、批量插入需要调大；客户端也要设置 |

## 3. InnoDB 内存与日志

| 参数 | 含义 | 默认值 | 建议值 | 在线修改 | 注意事项 |
| --- | --- | --- | --- | --- | --- |
| `innodb_buffer_pool_size` | InnoDB 缓冲池大小 | 128M | 物理内存的 50% 至 70%（64 GB 机器约 40G） | 是（8.0 支持在线调整） | 调整过程会分块进行，业务高峰期避免调整；单位为字节，必须是 `innodb_buffer_pool_chunk_size × innodb_buffer_pool_instances` 的整数倍 |
| `innodb_buffer_pool_instances` | 缓冲池实例数 | 8（缓冲池 >= 1G 时） | 8 | 否 | 缓冲池较小时设为 1 |
| `innodb_log_file_size` | 单个 redo log 文件大小（8.0.30 之前） | 48M | 1G 至 2G | 否（8.0.30 以前） | 8.0.30 起被 `innodb_redo_log_capacity` 取代 |
| `innodb_log_files_in_group` | redo log 文件个数（8.0.30 之前） | 2 | 2 至 4 | 否 | 总容量 = 单个大小 × 个数 |
| `innodb_redo_log_capacity` | redo log 总容量（8.0.30 及以上） | 100M | 4G 至 8G | 是 | 在线调整；容量太小会引起频繁刷脏页和写停顿 |
| `innodb_log_buffer_size` | redo log 缓冲区 | 16M | 64M | 是 | 有大事务时调大 |
| `innodb_flush_log_at_trx_commit` | 事务提交时 redo log 的刷盘策略 | 1 | 1 | 是 | 见第 4 节 |
| `innodb_flush_method` | 数据文件刷盘方式 | `fsync` | `O_DIRECT` | 否 | 避免双重缓存 |
| `innodb_io_capacity` | 后台刷脏页的 IOPS 预算 | 200 | SSD 设为 2000 至 10000 | 是 | 默认值对 SSD 偏小 |
| `innodb_io_capacity_max` | 刷脏页 IOPS 上限 | 2000 | 为 `innodb_io_capacity` 的 2 倍 | 是 | 与磁盘实际能力匹配 |

## 4. 持久性与二进制日志

| 参数 | 含义 | 默认值 | 建议值 | 在线修改 | 注意事项 |
| --- | --- | --- | --- | --- | --- |
| `innodb_flush_log_at_trx_commit` | 1 为每次提交都刷盘；2 为写 OS 缓存每秒刷盘；0 为每秒写并刷 | 1 | 1（交易库） | 是 | 设为 2 或 0 可能在宕机时丢失最近约 1 秒事务 |
| `sync_binlog` | 每多少次提交同步一次 binlog 到磁盘 | 1 | 1（交易库） | 是 | 与上一项一起设为 1 是"双一"强持久配置 |
| `binlog_format` | binlog 格式 | `ROW` | `ROW` | 是 | 不建议改成 `STATEMENT` |
| `binlog_expire_logs_seconds` | binlog 保留时间 | 2592000（30 天） | 604800（7 天）至 1209600 | 是 | 要覆盖备份周期和从库最大延迟；磁盘紧张时可缩短 |
| `gtid_mode` | 是否启用 GTID | `OFF` | `ON` | 部分 | 需分步骤在线开启，见官方流程 |
| `enforce_gtid_consistency` | 强制 GTID 一致性 | `OFF` | `ON` | 是 | 开启 GTID 的前置条件 |
| `log_replica_updates` | 从库把复制的变更写入自己的 binlog | `ON` | `ON` | 否 | 级联复制和备份需要 |
| `innodb_doublewrite` | 双写缓冲 | `ON` | `ON` | 部分 | 不要关闭，防止页损坏 |

## 5. 慢查询与日志

| 参数 | 含义 | 默认值 | 建议值 | 在线修改 | 注意事项 |
| --- | --- | --- | --- | --- | --- |
| `slow_query_log` | 是否开启慢查询日志 | `OFF` | `ON` | 是 | 生产必须开启 |
| `slow_query_log_file` | 慢日志路径 | 数据目录下 `主机名-slow.log` | `/data/mysql/log/slow.log` | 是 | 注意日志轮转与磁盘空间 |
| `long_query_time` | 慢查询阈值（秒） | 10 | 1（交易库可设 0.5） | 是 | 仅对新会话生效；已存在会话需重连 |
| `log_queries_not_using_indexes` | 记录未使用索引的查询 | `OFF` | `OFF`，排查时临时 `ON` | 是 | 开启后日志量可能暴增 |
| `log_throttle_queries_not_using_indexes` | 每分钟最多记录的未用索引查询数 | 0 | 60 | 是 | 与上一项配合限流 |
| `min_examined_row_limit` | 扫描行数低于该值的不记录 | 0 | 100 | 是 | 过滤极短的噪音 |
| `log_error_verbosity` | 错误日志详细程度 | 2 | 3 | 是 | 3 会记录更多提示信息 |
| `general_log` | 通用查询日志 | `OFF` | `OFF` | 是 | 对性能影响大，只可临时开启 |
| `max_execution_time` | `SELECT` 最大执行时间（毫秒） | 0 | 报表账号设 60000 | 是 | 只对只读 `SELECT` 生效 |

用 `pt-query-digest` 分析慢日志：

```bash
pt-query-digest /data/mysql/log/slow.log --since '2026-10-01 00:00:00' | head -80
```

## 6. 表与文件相关

| 参数 | 含义 | 默认值 | 建议值 | 在线修改 | 注意事项 |
| --- | --- | --- | --- | --- | --- |
| `table_open_cache` | 表缓存数量 | 4000 | 4000 至 8000 | 是 | 看 `Opened_tables` 增长；需与 `open_files_limit` 协调 |
| `table_definition_cache` | 表定义缓存 | -1（自动） | 2000 | 是 | 表数量很多时调大 |
| `open_files_limit` | 进程可打开文件数 | 5000（受系统限制） | 65535 | 否 | 同时要修改 systemd 的 `LimitNOFILE` |
| `innodb_open_files` | InnoDB 可同时打开的文件数 | -1（自动） | 4000 | 否 | 不应小于表数量 |
| `innodb_file_per_table` | 每表一个表空间文件 | `ON` | `ON` | 是 | 不要关闭 |
| `tmp_table_size` | 内存临时表上限 | 16M | 64M | 是 | 与 `max_heap_table_size` 取小者生效 |
| `sort_buffer_size` | 每个排序线程缓冲区 | 256K | 256K 至 1M | 是 | 每连接分配，不要盲目调大 |
| `join_buffer_size` | 无索引连接缓冲区 | 256K | 256K 至 1M | 是 | 出现该缓冲区被大量使用时应先加索引 |
| `lock_wait_timeout` | 元数据锁等待超时（秒） | 31536000 | DDL 会话设 5 至 60 | 是 | DDL 前设为小值，拿不到锁就放弃 |
| `innodb_lock_wait_timeout` | 行锁等待超时（秒） | 50 | 10 至 50 | 是 | 业务容忍度决定 |

## 7. 参数持久化：SET GLOBAL 与 SET PERSIST

`SET GLOBAL` 只在内存中生效，重启后丢失。MySQL 8.0 提供 `SET PERSIST` 写入数据目录下的 `mysqld-auto.cnf`。

```sql
-- 仅当前运行期生效
SET GLOBAL max_connections = 1500;

-- 立即生效，且重启后保留
SET PERSIST max_connections = 1500;

-- 在线调整 redo log 容量为 8 GiB，且重启后保留（8 GiB = 8 × 1024³ = 8589934592 字节，单位是字节）
SET PERSIST innodb_redo_log_capacity = 8589934592;

-- 只写入文件，下次重启才生效（用于只读参数，如缓冲池实例数）
SET PERSIST_ONLY innodb_buffer_pool_instances = 8;

-- 查看已持久化的参数
SELECT * FROM performance_schema.persisted_variables;

-- 移除持久化项
RESET PERSIST max_connections;
RESET PERSIST;   -- 移除全部，慎用
```

要点：

1. `SET PERSIST_ONLY` 用于不能在线修改的参数，需重启才生效。
2. `mysqld-auto.cnf` 的优先级高于 `my.cnf`，排查"配置文件里明明写了，值却不对"时，先查 `persisted_variables`。
3. 不要手动编辑 `mysqld-auto.cnf`，应使用 `SET PERSIST` / `RESET PERSIST`。
4. 配置管理平台是唯一的"期望值"来源，`SET PERSIST` 后需把变化回写到配置管理平台，避免下次发布被覆盖。

## 8. 常见修改的回滚办法

| 场景 | 回滚命令 |
| --- | --- |
| 临时调高 `max_connections` | `SET GLOBAL max_connections = <旧值>;` 并 `RESET PERSIST max_connections;` |
| 调整 `long_query_time` 排查慢查询 | `SET GLOBAL long_query_time = 1;` 并关闭 `log_queries_not_using_indexes` |
| 调整 `innodb_buffer_pool_size` | `SET GLOBAL innodb_buffer_pool_size = <旧值>;`，观察 `Innodb_buffer_pool_resize_status` |
| 误改 `innodb_flush_log_at_trx_commit` | `SET GLOBAL innodb_flush_log_at_trx_commit = 1;` |

查看缓冲池调整进度：

```sql
SHOW STATUS LIKE 'Innodb_buffer_pool_resize_status';
```

> 注意：把 `innodb_flush_log_at_trx_commit` 或 `sync_binlog` 从 1 改为其他值只用于导入大量数据等特殊场景，且必须在完成后立即改回，并记录在变更单中。
