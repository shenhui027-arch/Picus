---
name: tidb-troubleshooting
description: "TiDB 查询耗时或 backoff 升高、TiKV Write stall、PD Region 热点或副本异常时，核对 regionMiss、tikvRPC、txnLock 与各组件指标，定位 SQL 层、存储节点或调度。锁冲突、长事务、DDL 卡住或 RU 限流时，按事务、DDL job、MDL 阻塞和资源组取证。"
compatibility: "tidb >=6.5; tidb-pd >=6.5"
metadata:
  category: "数据库"
  description.en: "For TiDB backoff, TiKV Write stall or PD Region hotspot or replica alerts, compare regionMiss, tikvRPC and txnLock to locate the layer. For blocked transactions, stuck DDL or RU throttling, check transactions, DDL jobs, MDL blockers and resource groups."
  description.zh-TW: "TiDB 查詢耗時或 backoff 上升、TiKV 出現 Write stall、PD Region 熱點或複本異常時，核對 regionMiss、tikvRPC、txnLock 和各元件指標，定位 SQL 層、儲存節點或排程。鎖定衝突、長交易、DDL 卡住或 RU 限流時，依交易、DDL job、MDL 阻塞和資源群組蒐集證據。"
  picus-tools: "get_metric_capabilities query_promql log_overview log_samples query_logql get_restarts query_kube query_devices get_topology search_knowledge"
  title: "TiDB 故障排查"
  title.en: "TiDB troubleshooting"
  title.zh-TW: "TiDB 故障排查"
---
## 适用场景
TiDB 查询变慢或报错、连接数异常，TiDB、TiKV、PD 节点告警。证据以 Prometheus 抓取的 TiDB、TiKV、PD 原生指标及已有日志、链路为准，自带工具补充指标给不了的此刻状态。

## 步骤
1. 发现指标与标签：每个方向先用 `query_promql`（`instant=true`）跑发现查询，看实际的 `job`、`instance` 和环境标签，再用这些标签限定范围。发现结果截断时，缩小实例或指标名范围。
2. 确认对象：用 `get_topology(node=<服务或实例>)` 核对调用方与节点，用 `query_devices(name=<主机>)` 核实主机身份，确认各组件是裸进程、容器还是 Pod。用 `log_overview` 按服务和等长的故障、基线窗口对比，用 `log_samples(ref=<sample_ref>)` 取原文，按发现的 Loki 流标签用 `query_logql` 带 `start`、`end` 查下列关键字。用 `search_knowledge(query=<报错或现象>)` 找参考线索。
3. TiDB 节点。发现：`count by (__name__) ({__name__=~"up|tidb_server_(query_total|handle_query_duration_seconds_bucket|connections|execute_error_total|panic_total)|tidb_tikvclient_backoff_seconds_count|process_resident_memory_bytes"})`。
   - 按实例查 `rate(tidb_server_query_total[5m])`、`histogram_quantile(0.99, sum by (le, instance) (rate(tidb_server_handle_query_duration_seconds_bucket[5m])))`、`tidb_server_connections` 和 `rate(tidb_server_execute_error_total[5m])` 按 `type`。
   - 查 `rate(tidb_tikvclient_backoff_seconds_count[5m])` 按 `type`：`regionMiss`、`tikvRPC`、`txnLock` 分别指向 Region 变动、TiKV 不可达和锁冲突。日志搜 `slow query`、`backoff`、`out of memory`、`panic`。
4. TiKV 存储节点。发现：`count by (__name__) ({__name__=~"up|tikv_store_size_bytes|tikv_raftstore_region_count|tikv_scheduler_.*|tikv_thread_cpu_seconds_total|tikv_engine_write_stall"})`。
   - 查各 store 的 `up`、`tikv_store_size_bytes{type="available"}` 与 `type="capacity"` 的比值、`tikv_raftstore_region_count{type="leader"}` 的分布、`tikv_engine_write_stall`。日志搜 `Write stall`、`server is busy`、`disconnected`。
5. PD 与 Region 调度。发现：`count by (__name__) ({__name__=~"up|pd_regions_status|pd_scheduler_.*|pd_cluster_status|pd_hotspot_.*"})`。
   - 查 `pd_regions_status` 按 `type`（`miss-peer-region-count`、`down-peer-region-count`、`pending-peer-region-count`），`pd_cluster_status` 按 `type` 看 store 的上线、断连、下线数。
6. 锁冲突与长事务：对照 `rate(tidb_tikvclient_backoff_seconds_count{type="txnLock"}[5m])`、`tidb_session_transaction_duration_seconds` 分位与日志里的 `Write conflict`、`TxnLockNotFound`、`lock wait timeout`。
7. DDL：日志搜 `ddl`、`job`、`add index`，对照 DDL 开始时间与慢查询、写入延迟的变化。

### 用操作核对

- **组成、版本和存储节点**。逐组件核对版本与在线状态，比较 available、Region/Leader 数和心跳；单个 store 的采样不代表全局。用 `tidb.cluster_info`、`tidb.store_status`、`tidb-pd.pd_stores` 核对。
- **慢查询和正在执行的会话**。先核对日志和延迟，短时间窗内分解 query_time、wait_time、backoff_time；慢查询为空时，先确认目标节点慢日志启用、阈值吻合且故障时间段仍有覆盖。用 `tidb.slow_queries`、`tidb.processlist` 核对。
- **锁冲突与死锁**。用 trx_id、current_holding_trx_id 对照阻塞；死锁按 deadlock_id/occur_time 归组，不按记录行数计次数。用 `tidb.lock_waits`、`tidb.deadlocks` 核对。
- **DDL**。用 job_id 和 schema_state 按时间对照 owner 日志；阶段不动还需确认实际回填进度。用 `tidb.ddl_jobs` 核对。
- **热点、Region 健康与 PD 调度**。对照 Leader、热点 store、缺失/待同步副本和调度上限。热点与缺副本可同时存在，短时 pending 可能来自迁移。用 `tidb-pd.pd_health`、`tidb-pd.pd_members`、`tidb-pd.pd_hotspot`、`tidb-pd.pd_region_check`、`tidb-pd.pd_schedule`、`tidb-pd.pd_schedulers` 核对。
- **资源管控**。核对 ru_per_sec、burstable 和 RU 等待，区分限流与存储执行变慢。用 `tidb.resource_groups` 核对。

PD 类操作使用登记的 tidb-pd 连接。根据已观测到的热点或副本异常选择一个类型，较大集群优先用监控。跨节点锁等待要考虑节点采样时刻。

## 自带工具

- 长事务与 GC 用 `tidb.long_transactions` 和 `tidb-pd.pd_gc_safepoint`；DDL 等待用 `tidb.mdl_blockers` 对照 `tidb.ddl_jobs`。
- 慢查询按指纹对照 `tidb.statements_summary` 的统计窗口和 `tidb.slow_queries` 的时间窗口。

用 `run_skill_tool` 按 `load_skill` 返回的工具名调用，多连接时指定 `connection`。结果带组件和版本。失败时按目标版本用 `tidb_sql` 或 `tidb_pd_get` 改写只读诊断。诊断持续失败时，记录版本、错误和缺少的证据。

### 版本差异

| 版本 | 差异 |
|---|---|
| 6.5 | 使用基础 SQL 元数据和 PD 状态；没有本目录的资源组操作。 |
| 7.1–8.x | 资源管控限流可能延长响应时间，结合 RU 等待与配额判断。公平锁开启时，同一持有者可挡住多个等待方。 |
| 7.x–8.x | 启用分布式 DDL 调度后，回填可能跨 TiDB 节点执行，需汇集各节点日志。 |
| 8.5 | 沿用集群死锁和事务视图。8.5.7 起部分热点读结果包含 flow_cpu，需结合字节与 CPU 判断。 |

## 判断依据
- 单台 TiDB 延迟或错误突增、其他实例正常时，先看该实例的内存、连接和日志，再看它的流量是否单独增加；所有 TiDB 同时变慢时，从 TiKV 与 PD 找共同原因。
- `backoff` 以 `regionMiss` 为主、同期 PD 有调度或 store 状态变化时，指向 Region 迁移或 leader 切换；以 `tikvRPC` 为主、某个 store 断连或 `up=0` 时，指向该 TiKV 节点。用 `tidb.store_status` 或 `tidb-pd.pd_stores` 确认此刻状态，用重启记录和日志界定起止。
- 写入卡顿与 `Write stall`、可用空间低出现在同一个 store 时，记为该 store 的存储压力；只有指标没有日志时写明待确认。
- 锁等待与长事务同时上升时，用 `tidb.lock_waits` 找到持有方，记录可确认的事务或会话号，业务原因由应用侧核实。
- 异常 Region 计数上升时，按 `tidb-pd.pd_region_check` 的类型和涉及的 store 归到具体节点；缺 PD 指标和工具结果时写明副本状态未知。

- 用 instance 和 deadlock_id 归并同一死锁。先查历史容量与可重试死锁是否收集，空历史需用日志补证。
- 长事务、残留 CDC 服务位点都会拖住 GC。核对限制位点是否持续停滞，再定位事务和服务。Region 检查先看指标，再按一种副本状态取样。
- 目标 TiDB 的延迟和错误处于基线，TiKV 与 PD 未见持续掉线或副本异常时，只记录所查实例及 Region 范围未见异常。

## 需要人来做的后续
经授权可只读确认热点表、长事务的发起方、DDL 的预期耗时。结束会话、取消 DDL、调整调度参数、扩缩容或下线节点、重启，均由人确认并走审批或工单。

## 参考

- [排障图](https://docs.pingcap.com/tidb/stable/tidb-troubleshooting-map)
- [死锁历史](https://docs.pingcap.com/tidb/stable/information-schema-deadlocks)
- [元数据锁](https://docs.pingcap.com/tidb/stable/metadata-lock)
- [GC](https://docs.pingcap.com/tidb/stable/garbage-collection-overview)
- [PD 路由](https://raw.githubusercontent.com/tikv/pd/master/server/api/router.go)
