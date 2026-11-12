---
type: Runbook
owner: 数据库组
updated: 2026-10-20
---

# MySQL 连接数打满的排查与处置

本文适用于 MySQL 5.7 / 8.0 主从架构。当应用报 `Too many connections`（错误码 1040），或监控告警 `mysql_threads_connected / max_connections > 85%` 时，按本文执行。

## 1. 现象与影响

典型现象：

- 应用日志出现 `ERROR 1040 (08004): Too many connections` 或连接池报 `Timeout waiting for connection from pool`。
- 监控面板中 `Threads_connected` 曲线贴近 `max_connections` 的水平线。
- 登录数据库本身变慢，普通账号无法登录，只有拥有 `CONNECTION_ADMIN`（8.0）或 `SUPER`（5.7）权限的账号还能多占用一个保留连接。

影响：新请求无法获得连接，上游接口超时，若是主库则写入中断。处置目标是先恢复可用，再找根因。

> 注意：不要第一时间重启数据库。重启会丢失 buffer pool 热数据、中断所有事务，且根因（慢查询或连接泄漏）仍在，重启后几分钟内会再次打满。

## 2. 先确认连接数与上限

使用保留连接登录（运维账号应具备该权限）：

```bash
mysql -h 10.20.1.11 -P 3306 -u ops_admin -p --connect-timeout=5
```

```sql
SHOW GLOBAL VARIABLES LIKE 'max_connections';
SHOW GLOBAL STATUS LIKE 'Threads_connected';
SHOW GLOBAL STATUS LIKE 'Threads_running';
SHOW GLOBAL STATUS LIKE 'Max_used_connections';
SHOW GLOBAL STATUS LIKE 'Aborted_connects';
```

判断要点：

| 指标 | 含义 | 判断 |
| --- | --- | --- |
| `Threads_connected` | 当前已建立的连接数 | 接近 `max_connections` 即为打满 |
| `Threads_running` | 正在执行语句的线程数 | 持续大于 CPU 核数 2 倍，说明有查询堆积 |
| `Max_used_connections` | 启动以来的峰值 | 与 `max_connections` 相等说明至少触顶过一次 |
| `Aborted_connects` | 失败的连接尝试 | 快速增长可能是认证失败或网络问题 |

关键分辨：`Threads_running` 高说明是**查询慢导致堆积**；`Threads_running` 很低而 `Threads_connected` 很高，说明大量连接空闲，是**应用连接泄漏或连接池配置过大**。

## 3. 找出是谁占住了连接

### 3.1 按来源和状态聚合

```sql
SELECT user, SUBSTRING_INDEX(host, ':', 1) AS client_ip, command, COUNT(*) AS cnt
FROM information_schema.processlist
GROUP BY user, client_ip, command
ORDER BY cnt DESC
LIMIT 20;
```

如果某个 `client_ip` 的 `Sleep` 连接数占绝大多数，指向该应用实例连接泄漏，转到第 5 节。

### 3.2 找慢查询堆积

```sql
SHOW FULL PROCESSLIST;
```

或者用更便于过滤的方式：

```sql
SELECT id, user, host, db, time, state, LEFT(info, 120) AS sql_text
FROM information_schema.processlist
WHERE command <> 'Sleep' AND time > 10
ORDER BY time DESC
LIMIT 30;
```

重点关注：

1. `time` 很大（超过 60 秒）的语句。
2. `state` 为 `Waiting for table metadata lock` 的线程：说明前面有未提交的长事务或 DDL 在持有元数据锁。
3. `state` 为 `Sending data` / `Copying to tmp table` 且 `info` 相同的重复语句：典型的缺索引全表扫描。

查看是否有长事务阻塞：

```sql
SELECT trx_id, trx_state, trx_started, trx_mysql_thread_id,
       TIMESTAMPDIFF(SECOND, trx_started, NOW()) AS trx_age_s
FROM information_schema.innodb_trx
ORDER BY trx_started
LIMIT 10;
```

## 4. 安全地 KILL

`KILL` 不是越多越好，需遵守以下原则：

1. 只杀你确认过来源和语句的线程；先把 `SHOW PROCESSLIST` 的结果保存为证据（粘贴到工单）。
2. 优先使用 `KILL QUERY <id>` 终止当前语句，保留连接；仅在连接本身有问题时用 `KILL CONNECTION <id>`。
3. 不要杀 `system user`、复制线程（`Binlog Dump`、`Slave_IO`、`Slave_SQL`）和备份账号的线程。
4. 被杀的如果是大事务，回滚本身会耗时，回滚期间线程状态显示 `Rolling back`，此时不要重复 KILL 或重启，否则恢复时间更长。

批量生成 KILL 语句（先人工审核，再执行）：

```sql
SELECT CONCAT('KILL QUERY ', id, ';') AS stmt
FROM information_schema.processlist
WHERE user = 'report_ro' AND command = 'Query' AND time > 60;
```

> 注意：不要把上面的结果直接 `source` 执行。务必逐条看过用户、来源 IP 和语句内容后再执行。

## 5. 应用侧连接泄漏（大量 Sleep）

特征：`Threads_running` 很低，`Sleep` 连接数多，且 `time` 值很大。

```sql
SELECT SUBSTRING_INDEX(host, ':', 1) AS client_ip, COUNT(*) AS sleep_cnt, MAX(time) AS max_idle_s
FROM information_schema.processlist
WHERE command = 'Sleep'
GROUP BY client_ip
ORDER BY sleep_cnt DESC;
```

处置步骤：

1. 联系对应应用负责人，确认连接池配置（如 HikariCP 的 `maximumPoolSize`、`maxLifetime`，Druid 的 `removeAbandoned`）。
2. 估算总量：`实例数 × 每实例最大连接数` 必须小于 `max_connections` 的 80%，并为运维、监控、复制预留 20 个以上。
3. 对泄漏实例做滚动重启（一次一个实例），而不是重启数据库。
4. 检查 `wait_timeout`（默认 28800 秒，即 8 小时）。可把该值调小为 600 秒（仅对新连接生效），让空闲泄漏连接被服务端回收：

```sql
SET GLOBAL wait_timeout = 600;
SET GLOBAL interactive_timeout = 600;
```

> 注意：调小 `wait_timeout` 后，连接池中的空闲连接会被服务端关闭，应用必须开启连接校验（`testOnBorrow` 或 `validationQuery`），且连接池的 `maxLifetime` 要小于 `wait_timeout`，否则会出现 `Communications link failure`。

## 6. 临时调高 max_connections

在已经确认根因正在处理、但需要先让业务喘口气时，可临时调高：

```sql
SET GLOBAL max_connections = 1500;
```

利弊对比：

| 方面 | 利 | 弊 |
| --- | --- | --- |
| 可用性 | 立即缓解 1040 报错 | 掩盖根因，问题可能在稍后更严重地复现 |
| 内存 | 无需重启 | 每个连接有线程栈和排序、连接缓冲区，连接过多会引发 OOM；估算公式：`每连接内存 ≈ thread_stack + sort_buffer_size + join_buffer_size + read_buffer_size + ...` |
| 调度 | 在线生效 | `Threads_running` 过高时 CPU 上下文切换加剧，反而更慢 |

记录要求：

1. 在工单中写明调整时间、调整人、旧值、新值、原因。
2. 设定回收时间点（通常不超过 24 小时），到期改回原值或经评审后写入配置。
3. `SET GLOBAL` 在重启后失效，若要持久化，需评审后使用 `SET PERSIST`（见《MySQL 8.0 常用参数速查手册》）。
4. 不要超过 `ulimit -n` 与 `open_files_limit` 的承载能力，调整前执行 `SHOW VARIABLES LIKE 'open_files_limit';`。

## 7. 为什么不要直接重启

- 重启后 `innodb_buffer_pool_size` 内的热数据丢失，预热期间查询变慢，更容易再次堆积。
- 所有进行中的事务被回滚，可能引起数据不一致的业务感知。
- 主库重启会触发主从切换或复制中断，增加故障面。
- 重启后应用连接池同时重连，瞬间形成连接风暴。
- 只有在数据库已完全无响应（保留连接也无法登录）且已征得值班负责人同意时，才考虑重启，并先尝试 `mysqladmin -u ops_admin -p shutdown` 的优雅关闭。

## 8. 事后复盘项

恢复后 24 小时内完成：

1. 导出故障时段的慢日志（`slow_query_log` 与 `long_query_time`），用 `pt-query-digest` 归纳 Top 5 语句。
2. 确认是否有变更（发版、定时任务、报表）与故障时间重合。
3. 检查连接池配置与 `max_connections` 的比例是否合规。
4. 补充或调整告警：`Threads_connected` 超过 70% 预警、85% 紧急；`Threads_running` 超过核数 2 倍预警。
5. 升级与联系：一线值班无法在 15 分钟内恢复，升级给数据库组值班工程师；涉及资金交易的库，同步通知业务值班负责人。
