---
name: mysql-cluster-troubleshooting
description: "Galera、Percona XtraDB Cluster 或 MySQL Group Replication 成员失联、失去仲裁或流控积压时，查 wsrep 状态、集群成员视图、认证和回放队列。ProxySQL 后端报错时查 hostgroup 连接池占用、失败增量和查询摘要。异步或半同步通道延迟选 mysql-replication。"
compatibility: "mysql >=5.7; proxysql >=2.0"
metadata:
  category: "数据库"
  description.en: "Check Galera, Percona XtraDB Cluster or MySQL Group Replication quorum, membership and flow control using wsrep and queue stats. For ProxySQL errors, check hostgroup pools and query digests. Use mysql-replication for async or semisync channel lag."
  description.zh-TW: "Galera、Percona XtraDB Cluster 或 MySQL Group Replication 成員失聯、失去仲裁或流量控制造成積壓時，查 wsrep 狀態、叢集成員檢視、認證及回放佇列。ProxySQL 後端出錯時查 hostgroup 連線池占用、失敗增量及查詢摘要。非同步或半同步通道延遲用 mysql-replication。"
  picus-tools: "query_promql query_logql get_topology"
  title: "MySQL 集群排查"
  title.en: "MySQL cluster troubleshooting"
  title.zh-TW: "MySQL 叢集排查"
---

## 适用场景

适用于 MariaDB Galera、Percona XtraDB Cluster、MySQL Group Replication 的成员、仲裁和流控异常，以及 ProxySQL 后端连接池问题。异步或半同步复制通道转「MySQL 复制排查」。

## 步骤

1. 用 `get_topology` 和登记的连接确认节点、期望成员数、入口代理，以及单主或多主。用 `query_promql` 和 `query_logql` 在同一故障窗内对照节点指标与选举、重连日志。
2. Galera 逐节点查 `mysql.galera_status` 核对仲裁和服务能力，支持成员视图的版本再用 `mysql.galera_cluster` 比较本地与集群 UUID、成员地址和 EVS 状态。PXC 8.0 可用 `mysql.pxc_cluster_view` 集中查看成员和同步状态。
3. 排查流控时先看暂停时间占比，在支持补充操作的版本再用 `mysql.galera_replication` 对照队列极值、复制字节和冲突重放。排查人为脱同步或参数差异时查 `mysql.galera_settings` 和 `mysql.galera_provider_tuning`。
4. Group Replication 用 `mysql.group_members` 比较各成员视角，结合 `mysql.group_member_stats` 查看认证队列和回放队列。
5. 用 `mysql.settings` 核对单主设置和流控阈值，用 `mysql.replication_connection` 核对通道心跳。MySQL 26.7 起组复制默认通信栈改为 MYSQL，升级后核对实际设置。
6. ProxySQL 用 `run_skill_tool` 选择登记的 stats 连接，查 `proxysql.connection_pool`、`proxysql.global`、`proxysql.query_digest`和 `proxysql.commands`。分别比较连接占用、失败增量与命令耗时分布。

## Galera 版本差异与诊断查询

- Galera 的成员、复制和调优补充操作覆盖 MariaDB 10.6.x、11.4.x 和 PXC 8.0.x。其他版本先用 `mysql.galera_status` 和已有日志。MariaDB 读 Information Schema，名称可能大写，成员端口可能显示 0。PXC 从 Performance Schema 读成员与状态，需确认已启用。
- MariaDB 用 wsrep_flow_control_active，PXC 对照 wsrep_flow_control_status。两次采样比较复制字节和重放计数的增量。
- 目录操作由 `run_skill_tool` 按 `load_skill` 返回的调用名执行。MySQL 用 `mysql_sql` 补查白名单系统视图和显式变量，ProxySQL 用 `proxysql_sql` 补查只读 stats 视图。provider 调优只返回缓存、流控、超时、仲裁和 SSL 开关的固定列。

## 判断依据

- Galera 的 Joiner、Donor/Desynced 结合状态传输进度判断，Synced 表示已同步。两个同权节点分区时，两边都可能失去多数。UUID 分歧要查成员视图，EVS 延迟和驱逐字段非空时对照网络日志。
- 配置为 gcomm:// 空成员列表可能导致重启后自成集群，当前成员以 incoming addresses 为准。gcache 较小会缩短可走 IST 的时间窗，忽略仲裁会增加脑裂风险。
- sent 持续增加有助于定位发起流控的节点。接收队列持续增长时查回放压力，发送队列持续增长时查网络与对端。wsrep_cert_deps_distance 衡量并行潜力，冲突看 cert_failures、bf_aborts 的增量。
- Group Replication 的 RECOVERING 要看追赶是否推进，ERROR 要对照错误日志，UNREACHABLE 要用多个成员视角互证。多数派丢失时组可能阻塞。冲突与本地回滚同时增长时，核对多主写入是否涉及同一批行。
- ProxySQL 的 Latency_us 是后端探测延迟，查询耗时看摘要。摘要为空时核对采集开关与实际流量。hostgroup=-1 表示缓存命中。
- 预期成员齐全并已同步，流控和复制队列无持续增长，且所查代理后端无新增失败时，只记录对应分支在窗口内未见异常。

## 需要人来做的后续

切换主节点、改组成员、重新引导 Galera、清零统计或修改代理路由都需要授权，由运维执行。

## 参考

- [Galera 状态变量](https://mariadb.com/docs/galera-cluster/reference/galera-cluster-status-variables/)
- [PXC 监控](https://docs.percona.com/percona-xtradb-cluster/5.7/manual/monitoring.html)
- [GR 成员状态](https://dev.mysql.com/doc/refman/8.4/en/performance-schema-replication-group-members-table.html)
- [GR 流控](https://dev.mysql.com/doc/refman/8.4/en/group-replication-flow-control.html)
- [ProxySQL 统计表](https://proxysql.com/documentation/the-admin-schemas/stats/stats-mysql)
