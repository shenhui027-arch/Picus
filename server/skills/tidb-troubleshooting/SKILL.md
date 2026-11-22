---
name: tidb-troubleshooting
description: "TiDB 查询变慢、报错或节点告警时，按 TiDB 节点、TiKV 存储节点、PD 与 Region 调度、锁冲突与长事务、DDL 卡住五个方向取证，确定是哪一类、哪个节点、从何时开始。"
compatibility: "tidb >=6.5; tidb-pd >=6.5"
metadata:
  category: "数据库"
  description.en: "Investigate TiDB slowdowns, errors, or node alerts across TiDB servers, TiKV stores, PD and Region scheduling, lock contention and long transactions, and stuck DDL. Identify the failure type, affected node, and onset."
  description.zh-TW: "TiDB 查詢變慢、報錯或節點告警時，從 TiDB 節點、TiKV 儲存節點、PD 與 Region 排程、鎖衝突與長交易、DDL 卡住五個方向蒐證，確認故障類型、節點與開始時間。"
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

## 自带工具
指标和日志仍是首选。下面几种情况指标答不了，用 `run_skill_tool` 调本技能的操作，不要给 `container`。SQL 类操作的 `host` 填登记了 tidb 连接的主机，`pd_` 开头的操作填登记了 `tidb-pd` 连接的主机；一台主机上登记了多个同类连接时用 `connection` 指定：
- 集群由哪些 TiDB、TiKV、PD 实例组成，各自版本和已运行多久：`cluster_info`。
- 每个 TiKV store 的状态（Up、Disconnected、Offline、Tombstone）、可用空间、leader 和 Region 数、最近心跳：`store_status`；从 PD 看用 `pd_stores`。
- 查询变慢或连接数上升，此刻每台 TiDB 上在跑哪些语句、跑了多久：`processlist`。
- 锁冲突上升，哪个事务在等哪个事务：`lock_waits`，再用 `processlist` 看持有方。
- 怀疑 DDL 卡住或加索引拖慢写入：`ddl_jobs`。
- PD 是否健康、谁是 leader：`pd_health`、`pd_members`；读写热点落在哪些 Region 和 store：`pd_hotspot`；缺副本、副本下线等异常 Region：`pd_region_check`，`state` 传 `miss-peer`、`down-peer` 等。

工具结果的开头写着组件和版本（TiDB 自己的版本号，不是它报的 MySQL 兼容版本），固定操作会按版本自动选写法。操作失败时结果里有组件的原始报错：按那个版本号，用 `tidb_sql`（一条 SELECT、列出的 SHOW 或 EXPLAIN，只能查 information_schema、performance_schema、metrics_schema）或 `tidb_pd_get`（PD 的 `/pd/api/v1/` 下的只读路径）自己写等价的只读查询再试；同一个连接上诊断查询连续失败 3 次后会被拦下，那时把这一项写进缺口。工具返回「不适用」「主机未授权」「主机上没有登记 tidb 连接」时，写明这一项需人工确认，不要重试。语句文本里可能带业务数据，报告里只引用定位问题需要的部分。

### 版本差异
只列影响排查判断的差异；写法上的差异由操作按版本自动处理。

| 版本 | 差异 |
|---|---|
| 7.0 起 | 悲观事务默认开启公平锁（`tidb_pessimistic_txn_fair_locking`），同一个 key 上的等待者排队，`lock_waits` 里可能有多个等待者对应一个持有者 |
| 7.1 起 | 资源管控（resource group）可能限流查询，变慢时也要看 `information_schema.resource_groups` 和对应的 RU 指标 |
| 7.1 起 | 打开 `tidb_enable_dist_task` 后加索引由分布式执行框架跑在多台 TiDB 上，`ddl_jobs` 的进度要结合各节点日志看，不只看 DDL owner |

## 判断依据
- 单台 TiDB 延迟或错误突增、其他实例正常时，先看该实例的内存、连接和日志，再看它的流量是否单独增加；所有 TiDB 同时变慢时，从 TiKV 与 PD 找共同原因。
- `backoff` 以 `regionMiss` 为主、同期 PD 有调度或 store 状态变化时，指向 Region 迁移或 leader 切换；以 `tikvRPC` 为主、某个 store 断连或 `up=0` 时，指向该 TiKV 节点。用 `store_status` 或 `pd_stores` 确认此刻状态，用重启记录和日志界定起止。
- 写入卡顿与 `Write stall`、可用空间低出现在同一个 store 时，记为该 store 的存储压力；只有指标没有日志时写明待确认。
- 锁等待与长事务同时上升时，用 `lock_waits` 找到持有方，报告持有方的会话与语句，不推断业务原因。
- 异常 Region 计数上升时，按 `pd_region_check` 的类型和涉及的 store 归到具体节点；缺 PD 指标和工具结果时写明副本状态未知。

## 需要人来做的后续
经授权可只读确认热点表、长事务的发起方、DDL 的预期耗时。结束会话、取消 DDL、调整调度参数、扩缩容或下线节点、重启，均由人确认并走审批或工单。
