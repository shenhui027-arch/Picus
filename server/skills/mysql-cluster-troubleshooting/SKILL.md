---
name: mysql-cluster-troubleshooting
description: "排查 MariaDB Galera、Percona XtraDB Cluster、MySQL Group Replication 与 ProxySQL 的仲裁、节点状态、流控和连接池问题。"
compatibility: "mysql >=5.7; proxysql >=2.0"
metadata:
  category: "数据库"
  description.en: "Investigate Galera, Group Replication and ProxySQL quorum, member health, flow control and backend pools."
  description.zh-TW: "排查 Galera、Group Replication 與 ProxySQL 的仲裁、成員狀態、流量控制與後端連線池。"
  picus-tools: "query_promql query_logql get_topology"
  title: "MySQL 集群排查"
  title.en: "MySQL cluster troubleshooting"
  title.zh-TW: "MySQL 叢集排查"
---

## 取证顺序

1. 用拓扑和连接确认节点、期望成员数、入口代理，以及单主或多主。按相同的故障窗对照节点指标与选举、重连日志。异步或半同步通道转「MySQL 复制排查」。
2. Galera 逐节点查 `galera_status`。用 wsrep_cluster_status、wsrep_cluster_size、wsrep_connected 和 wsrep_ready 核对仲裁及服务能力。Joiner、Donor/Desynced 结合状态传输进度判断，Synced 表示已同步。两个同权节点分区时两边都可能失去多数。
3. 流控先看暂停时间占比，再比较 sent、recv 增量。持续增加的 sent 帮助找到发起流控的节点。接收队列持续增长时查回放压力，发送队列持续增长时查网络与对端。暂停比例的采样口径按发行版核对。wsrep_cert_deps_distance 衡量并行潜力，冲突看 cert_failures、bf_aborts 的增量。
4. Group Replication 用 `group_members` 比较各成员视角，结合 `group_member_stats` 看认证队列和回放队列。RECOVERING 看追赶是否推进，ERROR 对照错误日志。UNREACHABLE 先互证，多数派丢失时组可能阻塞。冲突与本地回滚同时增长时核对多主写入是否撞到同一批行。
5. 用 `settings` 核对单主设置和流控阈值，用 `replication_connection` 核对通道心跳。MySQL 26.7 起组复制默认通信栈改为 MYSQL，升级后核对实际设置。
6. ProxySQL 用登记的 stats 连接查 `connection_pool`、`global`、`query_digest`、`commands`。分别比较连接占用、失败增量与命令耗时分布。Latency_us 是后端探测延迟，查询耗时看摘要。空摘要时核对采集开关与实际流量；hostgroup=-1 表示缓存命中。

切换主节点、改组成员、重新引导 Galera、清零统计或修改代理路由都需要授权，由运维执行。

## 参考

- [Galera 状态变量](https://mariadb.com/docs/galera-cluster/reference/galera-cluster-status-variables/)
- [PXC 监控](https://docs.percona.com/percona-xtradb-cluster/5.7/manual/monitoring.html)
- [GR 成员状态](https://dev.mysql.com/doc/refman/8.4/en/performance-schema-replication-group-members-table.html)
- [GR 流控](https://dev.mysql.com/doc/refman/8.4/en/group-replication-flow-control.html)
- [ProxySQL 统计表](https://proxysql.com/documentation/the-admin-schemas/stats/stats-mysql)
