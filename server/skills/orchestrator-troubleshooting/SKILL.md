---
name: orchestrator-troubleshooting
description: "Orchestrator 报 DeadMaster 或 UnreachableMaster、MySQL 切主失败、自动恢复停滞或 Raft 失去多数派时，查探测拓扑、analysis、故障检测与 recovery audit，核对恢复开关、过滤、维护和后继实例。单个 IO／SQL 复制通道异常选 mysql-replication，切换后 Router 仍指向旧主选 mysqlrouter-troubleshooting。"
compatibility: "orchestrator >=3.1 <4"
metadata:
  category: "数据库"
  description.en: "When Orchestrator raises DeadMaster or UnreachableMaster, MySQL failover stalls, recovery stops, or Raft loses quorum, inspect discovered topology, analysis, failure detection, recovery audit, recovery switches, filters, maintenance, and successors. Use mysql-replication for single channel faults or mysqlrouter-troubleshooting for stale routing."
  description.zh-TW: "Orchestrator 報 DeadMaster 或 UnreachableMaster、MySQL 切主失敗、自動復原停滯或 Raft 失去多數派時，查探測拓撲、analysis、故障偵測與 recovery audit，核對復原開關、過濾、維護和後繼執行個體。單個 IO／SQL 複寫通道異常選 mysql-replication，切換後 Router 仍指向舊主選 mysqlrouter-troubleshooting。"
  title: "Orchestrator 排查"
  title.zh-TW: "Orchestrator 排查"
  title.en: "Orchestrator troubleshooting"
  picus-tools: "get_topology query_promql"
---

## 适用场景

复制线程停止、主库不可达、发生主从切换、自动恢复停滞，或 Orchestrator 节点失去多数派时，核对登记实例和故障时间窗。

## 步骤

1. 用 `orchestrator.node_health` 和 `orchestrator.leader_check` 核对探测进程和后端库。Raft 环境在 3.2 优先查 `orchestrator.raft_status`，3.1 分开查 `orchestrator.raft_state`、`orchestrator.raft_health`、`orchestrator.raft_leader` 和 `orchestrator.raft_peers`。
2. 用 `orchestrator.clusters_info` 取集群名和恢复范围，再用 `orchestrator.topology` 和 `orchestrator.problems` 找异常分支。用 `orchestrator.search` 定位实例，再用 `orchestrator.instance`、`orchestrator.instance_replicas` 和 `orchestrator.replication_analysis_instance` 查单实例及直接下游。
3. 结合 `orchestrator.replication_analysis_changelog` 和 `orchestrator.audit_failure_detection` 还原事件顺序。查 `orchestrator.audit_recovery` 和 `orchestrator.recent_recovery` 核对后继实例和切换结果。3.2 可按 UID 查 `orchestrator.audit_recovery_steps`。
4. 没有恢复记录时，用 `orchestrator.global_recovery_state`、`orchestrator.recovery_filters`、`orchestrator.blocked_recoveries`、`orchestrator.maintenance` 和 `orchestrator.downtimed` 核对开关、范围和抑制原因。有进行中的记录时用 `orchestrator.active_recovery` 核对，记录字段以实际返回为准。
5. 探测普遍过慢时，从 60 秒窗口起查，用 `orchestrator.discovery_metrics`、`orchestrator.discovery_queue_metrics`、`orchestrator.backend_query_metrics` 和 `orchestrator.write_buffer_metrics` 比较探测、队列和后端积压。

## 诊断查询与版本差异

- 优先使用目录操作。用 `run_skill_tool` 时填写 `load_skill` 返回的调用名。用 `orchestrator_get` 补查时，按返回版本和白名单选路径。实例名和端口来自 Orchestrator 的发现记录。HTTP 500 的业务错误会保留状态及消息。
- 3.1 使用 DeadMasterWithoutSlaves、AllMasterSlavesNotReplicating、DeadIntermediateMasterWithSingleSlave。3.2 对应 DeadMasterWithoutReplicas、AllMasterReplicasNotReplicating、DeadIntermediateMasterWithSingleReplica。两代的 DeadMaster、UnreachableMaster、NoProblem 和 ErrantGTIDStructureWarning 含义一致。
- 3.2 的 ASCII 拓扑可标出 errant GTID，3.1 查实例的 Problems 或结构警告。跨版本以 Slave_IO_Running、Slave_SQL_Running 和 SecondsBehindMaster 读取复制状态。旧版未报告本节点版本时，结果中的版本可为空。

## 判断依据

- UnreachableMaster 时若从库仍在复制，优先核对 Orchestrator 到主库的链路。所有从库同时中断时查看源库连通性、复制账号和错误号。
- SecondsBehindMaster 的 Valid=false 代表未知。配置了 SQLDelay 时，观察值包含主动延迟。结构警告和 errant GTID 要结合写入与切换历史解释。
- 有故障检测但无恢复时，核对全局开关、集群过滤、维护、停机和前次恢复是否确认。结合 IsSuccessful、SuccessorKey 与非空 AllErrors 项判断恢复结果。
- 节点 health 反映 Orchestrator 自身。Raft 长期处于 Candidate 或 3.2 的 IsPartOfQuorum=false 时，再核对成员和节点间连通性。未启用 Raft 的部署缺少这些结果属于正常。
- 探测覆盖符合预期，所查集群无问题实例和新增恢复记录时，只记录该范围在窗口内未见恢复异常。

## 需要人来做的后续

由运维核对 MySQL 当前复制状态与 Orchestrator 的探测记录。发现实例、改维护标记、变更复制关系或发起切换需要审批。

## 参考

- [Orchestrator 文档](https://github.com/openark/orchestrator/tree/master/docs)
- [故障检测](https://github.com/openark/orchestrator/blob/master/docs/failure-detection.md)
- [拓扑恢复](https://github.com/openark/orchestrator/blob/master/docs/topology-recovery.md)
