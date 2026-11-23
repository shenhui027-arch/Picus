---
name: clickhouse-troubleshooting
description: "ClickHouse 查询变慢、写入被拒、复制积压或磁盘告警时，核对实例、系统表和近期异常，定位查询、parts、Keeper 或分发问题。"
compatibility: "clickhouse >=22.8"
metadata:
  category: "数据库"
  title: "ClickHouse 故障排查"
  title.zh-TW: "ClickHouse 故障排查"
  title.en: "ClickHouse troubleshooting"
  picus-tools: "get_metric_capabilities query_promql log_overview log_samples get_topology query_devices get_restarts"
---

## 适用场景

使用登记了 ClickHouse HTTP(S) 地址的 Edge。同类连接有多个时指定 `connection`。先用 `version` 核对版本、启动时长和查询可用性。`ping` 只能确认 HTTP 有应答。

- 当前查询变慢时用 `processes` 查看 elapsed、读取量和内存，再查 `slow_queries` 和 `failed_queries`。日志默认 30 分钟，可把 `minutes` 改为 10、60 或 180。活动查询可能含本次采样自身。重点关注超时 159、内存超限 241。
- 写入变慢或 Too many parts 时先看 `parts_summary`、`metrics`、`async_metrics` 和 `events`，再查 `merges`、`mutations`、`part_failures`、`detached_parts`。同一失败可能每次重试都进入 part 日志。累计计数取两次采样的差值。
- 复制异常先用 `replicas_status` 看绝对延迟，再用 `replicas` 看只读、会话过期和活跃副本数。用 `replication_queue` 查反复失败的任务，`replicated_fetches` 查拉取进度。只有表头表示本次未看到相应任务。
- 分发或 DDL 堆积看 `distribution_queue`、`clusters` 和 `ddl_queue`。同时看待发文件、错误计数和目标节点。破损文件与待发送文件分别判断。
- 容量看 `disks` 和 `tables_top`。问题与配置或字典有关时看 `settings_changed`、`server_settings`、`dictionaries`、`errors` 和 `warnings`。会话的 changed 项包括 Picus 设置的限额。字典 `NOT_LOADED` 可能只是尚未访问。

## 步骤

1. 用 `clickhouse.version`、`clickhouse.ping` 核对版本、连接和只读档位。
2. 用进程、事件和查询日志定位慢查询或失败，再按现象检查合并、磁盘、Keeper 或复制队列。

## 诊断查询

固定操作没有合适投影时用 `clickhouse_sql`。例如 `SELECT name, free_space, total_space FROM system.disks ORDER BY free_space LIMIT 20`。每条只查一张白名单系统表并写 LIMIT。检查日志须同时写日期分区和最多 180 分钟的时间下界。文本字段按目录示例用 `left(列, 200) AS 列`，查询文本中的带引号字面量会被遮蔽。

遇到错误保留版本和错误码。Code 47 用共有列重试，Code 60 核对版本或日志配置，Code 159 缩小窗口。会话特征 `session_readonly=1` 时 Edge 只指定输出格式，调用仍受本地超时及输出限制。

## 版本差异与常见误判

| 版本 | 写法与判断 |
|---|---|
| 22.8 | 使用共有列。Keeper 连通用 `keeper_nodes`，盘类型可能是小写 `local`。没有服务端设置与 Keeper 会话视图。 |
| 25.8 | 可用 `server_settings` 和 `keeper_connection`，Keeper 会话关注 `is_expired`。未知表 60 的文字可能与旧版不同。 |

副本延迟端点的 HTTP 503 带延迟正文，应结合其他副本证据。日志为空时核对数据源和时间窗。空的合并、拉取或失败队列只说明采样当下没有对应条目。

## 判断依据

- 对同一节点、同一时间窗比较事件差值。累计错误本身不能说明故障仍在发生。
- 复制队列和合并队列的瞬时空列表可能正常，结合副本延迟与写入时段判断。

## 需要人来做的后续

由人核实复制账号、Keeper 地址和磁盘容量。修改 profile、重新同步副本或清理分区前走审批。

## 参考

- [ClickHouse HTTP 接口](https://clickhouse.com/docs/interfaces/http)与[系统表](https://clickhouse.com/docs/operations/system-tables)。
