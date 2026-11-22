---
name: mysql-troubleshooting
description: "MySQL 或 MariaDB 连接打满、被拒、缓冲池或刷盘变慢、表空间增长时，定位实例、时间和资源瓶颈；也可从这里转至复制或慢查询专项。"
compatibility: "mysql >=5.7"
metadata:
  category: "数据库"
  description.en: "Investigate MySQL or MariaDB connection saturation, refused connections, buffer pool pressure, flushing stalls and storage growth. Route replication and slow-query incidents to the specialist skills."
  description.zh-TW: "排查 MySQL 或 MariaDB 連線用盡、連線遭拒、緩衝池壓力、刷盤延遲與儲存空間成長，並導向複寫和慢查詢專項。"
  picus-tools: "get_metric_capabilities query_promql log_overview log_samples query_logql get_restarts get_topology"
  title: "MySQL 实例排查"
  title.en: "MySQL instance troubleshooting"
  title.zh-TW: "MySQL 執行個體排查"
---
## 适用场景

MySQL 或 MariaDB 连接被拒、磁盘空间告警、刷盘慢、活跃线程积压，或需要定位实例错误日志。

## 步骤

1. 用拓扑和采集标签确认目标实例，按故障前后相同时间窗对比。先发现 `mysql_global_status_*` 与 `mysql_global_variables_*`；按实际标签限定实例。用日志找 `Too many connections`、`Aborted connection`、`No space left on device`、`deadlock` 与 InnoDB 写入告警。
2. 连接看 `mysql_global_status_threads_connected`、`mysql_global_status_threads_running`、`mysql_global_variables_max_connections`，拒绝看 `increase(mysql_global_status_connection_errors_max_connections[5m])`。线程数长期接近上限时看连接池和空闲连接占比，活跃线程上涨时转慢查询专项。
3. 缓冲池看 `rate(mysql_global_status_innodb_buffer_pool_reads[5m])` 和 `rate(mysql_global_status_innodb_buffer_pool_read_requests[5m])`，并核对 `mysql_global_status_innodb_buffer_pool_pages_dirty`、`rate(mysql_global_status_innodb_buffer_pool_wait_free[5m])`。按宿主卷对齐磁盘延迟和待刷量。只有物理读比例升高时也可能是重启后的预热。
4. 磁盘看 `node_filesystem_avail_bytes / node_filesystem_size_bytes` 与增长速率，先确认 datadir 所在的挂载点。空间下降时区分数据文件、日志和其它共享卷写入。出现错误时用日志采集核对相对路径或 stderr。
5. 告警指向慢查询或锁等待时进入 MySQL 慢查询排查，复制线程或延迟异常时进入 MySQL 复制排查。

- **连接打满或拒绝**。看 Threads_connected、Threads_running、Max_used_connections、max_connections 和 Connection_errors_max_connections 增量。Aborted_connects 也含认证、握手失败。 用 `mysql.global_status`、`mysql.settings` 核对。
- **缓冲池与刷盘**。比较物理读与逻辑读增量、脏页和 wait_free；待刷数量上升需与磁盘延迟对齐。 用 `mysql.buffer_pool` 核对。
- **表空间与磁盘占用**。看文件或数据与索引字节汇总；稀疏文件和预分配会造成差异，用文件系统余量确认风险。 用 `mysql.tablespace_summary`、`mysql.mariadb_tablespaces` 核对。
- **关键参数与错误日志位置**。核对连接、缓冲池、慢日志设置及 log_error；相对路径和容器 stderr 结合实际采集目标。 用 `mysql.settings` 核对。

## 自带工具

- 连接打满或拒绝用 `global_status`、`settings`。
- 缓冲池与刷盘用 `buffer_pool`。
- 表空间与磁盘占用用 `tablespace_summary`、`mariadb_tablespaces`。
- 关键参数与错误日志位置用 `settings`。

使用 `run_skill_tool`，选择登记对应连接的主机，多实例时指定 `connection`。结果带组件和版本。失败时按目标版本用 `mysql_sql` 改写只读诊断。同一连接连续失败 3 次，把缺少的证据记进缺口。

### 版本差异

| 版本 | 差异 |
|---|---|
| MySQL 5.7 | 表空间文件与分配字节在旧 InnoDB 表空间系统视图。 |
| MySQL 8.0／8.4 | 使用新 InnoDB 表空间视图，仍要用卷指标确认可用量。 |
| MariaDB 10.5+ | 按 InnoDB 表空间汇总文件与分配字节，以卷指标确认余量。 |

| MySQL 8.4、9.7 LTS | 复制用 `SHOW REPLICA STATUS`，8.4 起删除旧写法。 |
| MySQL 26.x | 9.7 后改用日历版本。26.7 改过指纹计算，升级前后分别比较。 |
| MariaDB 10.5.1+ | 多源用 `SHOW ALL REPLICAS STATUS`，输出仍为 Slave 和 Master 字段。 |

MySQL 5.7 已于 2023-10 停止上游支持，8.0 已于 2026-04-30 停止上游支持。MariaDB 10.5 已于 2025-06 停止上游支持，10.6 已于 2026-07-06 停止上游支持。

## 判断依据

- 容量拒绝计数在增长，且并发接近配置上限或日志报 Too many connections，才归为连接打满。仅 Aborted_connects 增长时核对握手、网络和认证。
- 脏页、wait_free 与磁盘延迟同时升高时，检查刷盘压力。只有逻辑读取增长时先核对负载变化。
- 表空间字节是数据文件或估计占用。容量告警以实际挂载点可用空间为准。

- 容量拒绝看 Connection_errors_max_connections 的增量。Aborted_connects 也包含握手或认证失败。缓冲池命中率较高时仍要对照物理读增量、磁盘延迟及脏页等待。

## 需要人来做的后续

核对连接池配置、磁盘挂载与错误日志接管方式。调整连接上限和缓冲池、变更存储、终止连接等处置走审批或工单。

## 参考

- [MySQL 复制状态](https://dev.mysql.com/doc/refman/8.4/en/show-replica-status.html)
- [MySQL 8.4 移除项](https://dev.mysql.com/doc/refman/8.4/en/mysql-nutshell.html)
- [MySQL 26.7 发布说明](https://dev.mysql.com/doc/relnotes/mysql/26.10/en/news-26-7-0.html)
- [MySQL 死锁与锁等待](https://dev.mysql.com/doc/refman/8.4/en/innodb-deadlocks.html)
- [MariaDB 多源复制](https://mariadb.com/kb/en/show-replica-status/)
- [MariaDB Performance Schema](https://mariadb.com/kb/en/performance-schema-overview/)
- [MariaDB 表空间](https://mariadb.com/docs/server/reference/system-tables/information-schema/information-schema-tables/information-schema-innodb-tables/information-schema-innodb_sys_tablespaces-table)
