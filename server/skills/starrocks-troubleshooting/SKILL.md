---
name: starrocks-troubleshooting
description: "StarRocks 查询排队、FE 切主、BE／CN 下线或导入报 too many versions、-235 时，按部署形态核对 FE 角色、节点心跳、存算一体的 Tablet 副本、运行查询与 Load 作业。对照 starrocks_fe_routine_load_max_lag_of_partition、Compaction Score、rowset 版本数和合并吞吐，区分导入压力与磁盘或内存瓶颈。"
compatibility: "starrocks >=2.5"
metadata:
  category: "数据库"
  description.en: "For StarRocks query queues, FE failover, BE/CN loss or load errors like too many versions, check roles, heartbeats, tablet replicas, live queries and Load jobs. Compare Routine Load lag, Compaction Score, rowset counts and throughput with disk and memory."
  description.zh-TW: "StarRocks 查詢排隊、FE 主節點切換、BE／CN 離線或匯入出現 too many versions、-235 時，依部署型態核對 FE 角色、節點心跳、存算一體的 Tablet 複本、執行中的查詢與 Load 作業。對照 starrocks_fe_routine_load_max_lag_of_partition、Compaction Score、rowset 版本數和合併吞吐量，區分匯入壓力與磁碟或記憶體瓶頸。"
  picus-tools: "get_metric_capabilities query_promql log_overview log_samples query_logql get_restarts query_kube query_devices get_topology search_knowledge"
  title: "StarRocks 故障排查"
  title.en: "StarRocks troubleshooting"
  title.zh-TW: "StarRocks 故障排查"
---
## 适用场景
StarRocks 查询失败或变慢、导入失败或积压、FE 或 BE 告警。证据以 Prometheus 抓取的 FE、BE 原生指标及已有日志、链路为准。

## 步骤
1. 发现指标与标签：每个方向先用 `query_promql`（`instant=true`）跑发现查询。看原始序列的实际 `job`、`instance` 和环境标签，再用这些标签限定范围查询。发现结果截断时，缩小实例或指标名范围。
2. 确认对象：用 `get_topology(node=<服务或实例>)` 核对调用方与节点，用 `query_devices(name=<主机>)` 核实主机身份，确认 FE、BE 是裸进程、容器还是 Pod。用 `log_overview` 按服务和等长的故障、基线窗口对比，用 `log_samples(ref=<sample_ref>)` 取原文；按发现的 Loki 流标签用 `query_logql` 带 `start`、`end` 查下列关键字。用 `search_knowledge(query=<报错或现象>)` 找参考线索。
3. FE 失联与主节点切换。发现：`count by (__name__) ({__name__=~"up|node_info|jvm_.*|starrocks_fe_.*(node|leader|master).*"})`。
   - 查 FE 的 `up`、`node_info{type="fe_node_num"}` 按 `state` 看总数与存活数，查 `node_info{type="is_master"}` 确认哪台报主身份；未返回主身份序列的实例按缺失处理。
   - 查 `jvm_heap_size_bytes` 的 used/max 和 `jvm_old_gc` 的次数、耗时增量。根据 GC 类型确认是否为 Full GC；日志搜 `transfer from`、`MASTER`、`UNKNOWN`、`lost connection`、`bdbje`，核对选举及投票节点。
4. BE 下线。发现：`count by (__name__) ({__name__=~"up|node_info|starrocks_fe_.*(backend|heartbeat|node).*"})`。
   - 查各 BE 的 `up` 和主 FE 的 `node_info{type="be_node_num"}`，按 `state` 对照总数、存活数与下线状态。FE 日志搜 `heartbeat`、`is not alive`，按 BE ID 或地址对齐。
   - 按 `get_restarts(host=<主机>, name=<进程或容器>)` 核对起止、退出原因和记录覆盖；Pod 用 `query_kube(action=get, resource=pod, namespace=<命名空间>, name=<Pod>)` 查终止原因。用同期 BE 或内核日志核对 `OOMKilled`、`oom-kill`、`Killed process` 或崩溃和停止记录。
5. 查询失败与延迟。发现：`count by (__name__) ({__name__=~"starrocks_fe_(query_.*|connection_.*)"})`。
   - 查 `rate(starrocks_fe_query_total[5m])`，失败和超时分别查 `rate(starrocks_fe_query_err[5m]) / (rate(starrocks_fe_query_total[5m]) > 0)`、`rate(starrocks_fe_query_timeout[5m]) / (rate(starrocks_fe_query_total[5m]) > 0)`；按同一 FE 的总量口径配对，分别看两种比例。
   - 查 `starrocks_fe_query_latency_ms{quantile="0.99"}` 与 `starrocks_fe_connection_total`，连接总数和按用户的序列分别看。按 FE 看分位数，不跨 FE 相加。对齐 BE 下线时间，日志搜 `Memory limit exceeded`、`Mem usage has exceed the limit`。
6. 导入失败或积压。发现：`count by (__name__) ({__name__=~"starrocks_fe_(txn_.*|routine_load_.*)|starrocks_be_.*stream.*load.*"})`。
   - 查主 FE 的 `rate(starrocks_fe_txn_begin[5m])`、`rate(starrocks_fe_txn_success[5m])`、`rate(starrocks_fe_txn_failed[5m])`、`rate(starrocks_fe_txn_reject[5m])`。Routine Load 查 `rate(starrocks_fe_routine_load_error_rows[5m])` 与 `starrocks_fe_routine_load_max_lag_of_partition`。StarRocks 3.5 按 `job_name` 给出每个作业内最落后分区的 offset 差，无分区标签，是否上报受开关与阈值控制。Stream Load 查 `rate(starrocks_be_streaming_load_requests_total[5m])`。
   - 查导入方和 FE、BE 日志中的 `too many versions`、`Too many tablet versions`、`-235`、`publish timeout`、`exceed memory limit`，用日志中的任务、表或 tablet 标识对齐。
7. Compaction 积压。发现：`count by (__name__) ({__name__=~"starrocks_fe_.*compaction.*|starrocks_be_.*(compaction|rowset|tablet.*version|disk.*io).*"})`。
   - 查主 FE 的 `starrocks_fe_max_tablet_compaction_score` 和各 BE 的 `starrocks_be_max_tablet_rowset_num`。后者用于定位压力所在节点，具体 tablet 与阈值看日志。
   - 查 `rate(starrocks_be_compaction_bytes_total[5m])`、`rate(starrocks_be_compaction_deltas_total[5m])`，按 `type` 看合并的输入字节和 rowset 数速率。对齐导入事务速率、`starrocks_be_max_disk_io_util_percent`、BE 内存与 Compaction 日志。
8. BE 磁盘与内存。发现：`count by (__name__) ({__name__=~"starrocks_be_(disks_.*|.*mem.*)"})`。
   - 按 `path` 查 `starrocks_be_disks_avail_capacity`、`starrocks_be_disks_total_capacity`、`starrocks_be_disks_state`；同一实例、同一路径计算剩余比例 `starrocks_be_disks_avail_capacity / (starrocks_be_disks_total_capacity > 0)`。
   - 查 `starrocks_be_process_mem_bytes`，对照发现结果里进程口径的内存上限或已记录的上限，上限缺失则人工核实。主机资源口径用 `get_metric_capabilities(device="<设备 ID>")` 确认可用性。容器或 Pod 参照「容器资源与 OOM」用已有日志和终止记录核对限制与退出原因，原生 BE 进程内存与容器内存分别报告。

### 用操作核对

- **FE 角色与选举**。对照 Role（LEADER、FOLLOWER、OBSERVER）、Alive、ReplayedJournalId 与选举日志，看投票成员能否形成多数。用 `starrocks.frontends` 核对。
- **BE/CN 存活与磁盘**。心跳、Alive、MaxDiskUsedPct 与每盘可用空间互证；CN 不按 BE 副本口径判断。用 `starrocks.backends`、`starrocks.compute_nodes` 核对。
- **Tablet 副本健康**。存算一体按库看 Tablet、异常和副本总数，修复中与卡住用连续样本区分。用 `starrocks.tablet_health` 核对。
- **查询排队与运行**。先用 `starrocks.processlist` 查单 FE 会话。3.1.4 起可用 `starrocks.running_queries` 区分排队和运行。空闲连接池也会占会话。
- **导入失败、积压**。3.1 起看作业状态、进度和创建时间，再按导入类型对齐日志。进度停在 100% 仍需确认发布或可见状态。用 `starrocks.load_jobs` 核对。
- **Compaction**。跟踪最大 Compaction Score、版本数、合并吞吐和磁盘 IO。单次高分无法断定积压。

以 FE 上的查询 ID 和状态对齐资源组及日志，导入靠作业 ID 或已有日志。Compaction 用已有统计指标和日志。

## 自带工具

- 3.4 起用 `starrocks.global_queries` 核对所有 FE 的运行查询及资源消耗，3.1.4 起用 `starrocks.running_queries` 区分排队和执行。
- 3.4 起可用存算一体的 `starrocks.be_compactions`、`starrocks.tablet_schedules`。存算分离用 `starrocks.compute_nodes` 看计算节点，3.3 起用 `starrocks.compactions`，3.4 起用 `starrocks.partition_compaction_score`。
- 3.4 起可用 `starrocks.routine_load_jobs` 核对持续导入，按作业状态对照 Kafka 端积压和 FE 日志。

用 `run_skill_tool` 按 `load_skill` 返回的工具名调用，多连接时指定 `connection`。结果带组件和版本。失败时按目标版本用 `starrocks_sql` 改写只读诊断。诊断持续失败时，记录版本、错误和缺少的证据。

### 版本差异

| 版本 | 差异 |
|---|---|
| 2.5／3.0 | 按 FE 和 BE 检查角色和副本，查询排队和导入优先取指标和日志。 |
| 3.x 存算分离 | CN 健康独立判断，Tablet 本地副本和 BE 容量的口径不能套到 CN。 |
| 3.1+ | loads 提供聚合的作业状态。3.1.4 起用 `SHOW RUNNING QUERIES` 区分运行和排队。 |
| 3.4 | SHUTDOWN 可能是节点正在优雅退出。3.4.5 起 loads 包含部分子任务行，按 type 对照。 |
| 4.0／4.1 | Tablet 调度视图改名部分列。4.1 起默认开启 Query Queue v2，Slots 表示估算的资源槽。 |

## 判断依据
- 单台 Follower 失联、主身份稳定且投票节点仍过半时，记录失联节点；主身份转到另一台且选举日志吻合时，记录主节点切换。投票节点失去多数需有成员和不可达证据，或选举日志明确报多数不足。缺这些证据就写选举状态待确认。
- BE 抓取失败与 FE 的存活数下降、同一 BE 心跳失败对齐时，记为 BE 下线。用退出原因与同期日志区分 OOM、人工停止和崩溃。只有 `up=0` 时只确认抓取失败。
- 查询量稳定而失败率或分位延迟突增时，按时间和错误原文区分 BE 下线、查询内存超限及其他查询异常。多个信号同时异常时，按最早异常和调用方向核对先后。
- 导入失败或拒绝速率升高时，用原文区分版本过多、发布超时和内存超限。消费滞后或提交进度落后时，写明是哪一段积压；缺相关序列或日志时写明未知。
- FE 事务速率是集群级，BE 合并速率是节点级，主 FE 的最大 Compaction Score 是全局最大值。这些指标只用来确认时间顺序和压力。用日志里的导入 `label`、表名、tablet ID 和客户端把故障归到具体对象。
- Score 持续上涨、版本数堆积且导入报版本过多时，确认合并追不上新增版本。导入事务频率先升高、合并吞吐升至平台而资源未见同步受限，且批量调整有日志支撑时，指向小批高频导入：报告的根因对象写发起导入的服务或任务，集群只写作受影响位置。没有查到事务速率与合并速率之前，不要只凭版本过多的报错下结论。导入频率平稳而合并吞吐下跌，且磁盘繁忙或内存压力同步上升时，核对资源瓶颈。缺事务速率、合并速率、磁盘 IO 或批量证据时，写明缺哪项。
- 磁盘可用空间低与磁盘状态异常分别报告。进程内存接近已核实的同口径上限可确认压力；OOM 需终止记录或内核日志。缺上限、状态样本或日志时写明缺项，状态起止按相邻样本与日志界定，缺测区间保留不确定性。

- 单次 Compaction Score 偏高时追踪分区分数、合并进度、写入批次与磁盘吞吐。存算分离的 CN 与存算一体的 BE 用各自的容量指标。
- FE 角色以 Role 为准。短暂 Join 或心跳波动应与选举日志、回放位点的趋势一起核对。
- 预期 FE、BE 或 CN 均在线，受影响查询或导入回到基线且合并队列未持续增长时，只记录该集群在已覆盖窗口内未见积压异常。

## 需要人来做的后续
经授权可只读确认 FE 投票成员、热点表或 tablet、导入批量及内存上限。调整导入频率、合并参数、资源上限、节点或副本，以及重启，均由人确认并走审批或工单。

## 参考

- [FE 状态](https://docs.starrocks.io/docs/sql-reference/sql-statements/cluster-management/nodes_processes/SHOW_FRONTENDS/)
- [计算节点](https://docs.starrocks.io/docs/sql-reference/sql-statements/cluster-management/nodes_processes/SHOW_COMPUTE_NODES/)
- [Compaction](https://docs.starrocks.io/docs/administration/management/compaction/)
- [运行查询](https://docs.starrocks.io/docs/using_starrocks/running_queries/)
- [Query Queue](https://docs.starrocks.io/docs/administration/management/resource_management/query_queues/)
- [4.0 发行说明](https://raw.githubusercontent.com/StarRocks/starrocks/main/docs/en/release_notes/release-4.0.md)
