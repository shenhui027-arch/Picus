---
name: clickhouse-troubleshooting
description: "ClickHouse 写入报 Too many parts、复制表只读、分发或 DDL 积压时，查系统表里的 parts、merges、mutations、replication_queue 和 distribution_queue，区分合并压力、Keeper 会话异常和目标节点发送失败。查询变慢或报 Code 159、241 时核对当前查询与慢查记录，磁盘告警时核对磁盘余量和表占用。"
compatibility: "clickhouse >=22.8"
metadata:
  category: "数据库"
  description.en: "When ClickHouse writes hit Too many parts, read-only replicas, or distribution and DDL backlogs, inspect parts, merges, mutations, replication_queue, and distribution_queue to separate merge pressure, Keeper issues, and peer send failures. Check slow queries for Code 159/241 and disk usage."
  description.zh-TW: "ClickHouse 寫入報 Too many parts、複寫表唯讀、分發或 DDL 積壓時，查系統表裡的 parts、merges、mutations、replication_queue 和 distribution_queue，區分合併壓力、Keeper 工作階段異常和目標節點發送失敗。查詢變慢或報 Code 159、241 時核對目前查詢與慢查記錄，磁碟告警時核對磁碟餘裕和表占用。"
  title: "ClickHouse 故障排查"
  title.zh-TW: "ClickHouse 故障排查"
  title.en: "ClickHouse troubleshooting"
  picus-tools: "get_metric_capabilities query_promql log_overview log_samples get_topology query_devices get_restarts"
---

## 适用场景

查询、写入或复制变慢，出现合并、分发或 DDL 积压，或磁盘空间不足时排查 ClickHouse。

## 步骤

用 `run_skill_tool` 查询已登记的实例，多连接时指定 `connection`。用 `clickhouse.version` 核对版本、启动时长和查询可用性。`clickhouse.ping` 只确认 HTTP 可达。按症状选择下面的检查。

- 当前查询变慢时用 `clickhouse.processes` 查看 elapsed、读取量和内存，再查 `clickhouse.slow_queries` 和 `clickhouse.failed_queries`。日志默认 30 分钟，可把 `minutes` 改为 10、60 或 180。活动查询可能含本次采样自身。重点关注超时 159、内存超限 241。
- 写入变慢或 Too many parts 时先看 `clickhouse.parts_summary`、`clickhouse.metrics`、`clickhouse.async_metrics` 和 `clickhouse.events`，再查 `clickhouse.merges`、`clickhouse.mutations`、`clickhouse.part_failures`、`clickhouse.detached_parts`。同一失败可能每次重试都进入 part 日志。累计计数取两次采样的差值。
- 复制表异常先用 `clickhouse.replicas_status` 看绝对延迟，再用 `clickhouse.replicas` 看只读、会话过期和活跃副本数。用 `clickhouse.replication_queue` 查反复失败的任务，`clickhouse.replicated_fetches` 查拉取进度。只有表头表示本次未看到相应任务。
- 分发或 DDL 堆积看 `clickhouse.distribution_queue`、`clickhouse.clusters` 和 `clickhouse.ddl_queue`。同时看待发文件、错误计数和目标节点。破损文件与待发送文件分别判断。
- 容量看 `clickhouse.disks` 和 `clickhouse.tables_top`。配置或字典异常时查 `clickhouse.settings_changed`、`clickhouse.dictionaries`、`clickhouse.errors` 和 `clickhouse.warnings`。25.8 起可用 `clickhouse.server_settings`。会话的 changed 项包括 Picus 设置的限额。字典 `NOT_LOADED` 可能只是尚未访问。

## 诊断查询

固定操作没有合适投影时用 `clickhouse_sql`。例如 `SELECT name, free_space, total_space FROM system.disks ORDER BY free_space LIMIT 20`。每条只查一张白名单系统表并写 LIMIT。检查日志须同时写日期分区和最多 180 分钟的时间下界。文本字段按目录示例用 `left(列, 200) AS 列`，查询文本中的带引号字面量会被遮蔽。

遇到错误保留版本和错误码。Code 47 用共有列重试，Code 60 核对版本或日志配置，Code 159 缩小窗口。会话特征 `session_readonly=1` 时 Edge 只指定输出格式，调用仍受本地超时及输出限制。

## 版本差异与常见误判

| 版本 | 写法与判断 |
|---|---|
| 22.8 至 25.8 之前 | 使用共有列。Keeper 连通用 `clickhouse.keeper_nodes`，服务端设置和 Keeper 会话操作从 25.8 起可用。 |
| 25.8 及之后 | 可用 `clickhouse.server_settings` 和 `clickhouse.keeper_connection`，Keeper 会话关注 `is_expired`。未知表 60 的文字可能与旧版不同。 |

副本延迟端点的 HTTP 503 带延迟正文，应结合其他副本证据。日志为空时核对数据源和时间窗。空的合并、拉取或失败队列只说明采样当下没有对应条目。

## 判断依据

- 对同一节点、同一时间窗比较事件差值。累计错误本身不能说明故障仍在发生。
- 复制队列和合并队列的瞬时空列表可能正常，结合副本延迟与写入时段判断。
- 查询延迟和错误回到基线、相关队列未持续增长时，只记录该节点在窗口内未见新的执行或积压异常。日志未启用或未刷出时记为缺证。

## 需要人来做的后续

由人核实复制账号、Keeper 地址和磁盘容量。修改 profile、重新同步副本或清理分区前走审批。

## 参考

- [ClickHouse HTTP 接口](https://clickhouse.com/docs/interfaces/http)与[系统表](https://clickhouse.com/docs/operations/system-tables)。
