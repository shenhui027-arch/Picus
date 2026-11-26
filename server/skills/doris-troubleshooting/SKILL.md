---
name: doris-troubleshooting
description: "Apache Doris 导入报 too many versions、-235 或 publish timeout，或查询变慢、FE 切主、BE 下线时，按 doris_fe_、doris_be_ 指标和日志核对 Routine Load、Stream Load、Compaction Score、tablet 版本与 BE 磁盘内存。对齐导入频率和合并吞吐，区分小批高频与资源压力。缺明细时由运维人员补查只读 SHOW。"
metadata:
  category: "数据库"
  description.en: "On Doris too many versions, -235, publish timeout, query regressions or FE/BE alerts, compare doris_fe_ and doris_be_ metrics and logs for load rate, Compaction Score, tablet versions, disk and memory. Ask an operator for read-only SHOW if details are missing."
  description.zh-TW: "Apache Doris 匯入出現 too many versions、-235 或 publish timeout，或查詢變慢、FE 主節點切換、BE 離線時，依 doris_fe_、doris_be_ 指標和日誌核對 Routine Load、Stream Load、Compaction Score、tablet 版本與 BE 磁碟和記憶體。對照匯入頻率與合併吞吐量，區分小批高頻及資源壓力。缺少明細時由維運人員補查唯讀 SHOW。"
  picus-tools: "get_metric_capabilities query_promql log_overview log_samples query_logql"
  title: "Doris 故障排查"
  title.en: "Doris troubleshooting"
  title.zh-TW: "Doris 故障排查"
---
## 适用场景
适用于 Apache Doris 1.2 及以上版本，覆盖查询失败或变慢、导入失败或积压、FE 或 BE 告警。使用已有的 FE、BE 指标和日志取证，缺少节点或作业明细时请运维人员执行对应的只读 SHOW。

## 步骤
1. 先按报错选分支。日志已报版本数超限时，优先走导入和 Compaction 两步。指标名未知时用 `query_promql`（`instant=true`）发现，已有指标名时可直接查原序列并核对标签。发现结果截断时，缩小实例或指标名范围。
2. 按实际指标和日志标签确认 FE、BE 及其所属集群。用 `log_overview` 对比同一服务在等长故障窗口和基线窗口中的日志，用 `log_samples(ref=<sample_ref>)` 取原文。按已有的 Loki 流标签用 `query_logql` 带 `start`、`end` 查下列关键字。
3. FE 失联与主节点切换。发现：`count by (__name__) ({__name__=~"up|node_info|jvm_.*|doris_fe_.*(node|leader|master).*"})`。
   - 查 FE 的 `up`、`node_info{type="fe_node_num"}` 按 `state` 看总数和现场有的存活数，只有 total 时用 FE 日志核实存活，查 `node_info{type="is_master"}` 确认哪台报主身份；未返回主身份序列的实例按缺失处理。
   - 查 `jvm_heap_size_bytes` 的 used/max 和 `jvm_gc` 按收集器的次数、耗时增量。根据 GC 类型确认是否为 Full GC；日志搜 `transfer from`、`InsufficientReplicasException`、`MASTER`、`UNKNOWN`、`lost connection`、`bdbje`，核对选举及投票节点。
4. BE 下线。发现：`count by (__name__) ({__name__=~"up|node_info|doris_fe_.*(backend|heartbeat|node).*"})`。
   - 查各 BE 的 `up` 和主 FE 的 `node_info{type="be_node_num"}`，按 `state` 对照总数、存活数与下线状态。FE 日志搜 `heartbeat`、`backend is not alive`，按 BE ID 或地址对齐。
   - 裸进程和主机容器先定位重启对象，Pod 先核对容器上次终止和节点事件。用同期 BE、容器或内核日志中的 `OOMKilled`、`oom-kill`、`Killed process`、崩溃和停止记录核对退出原因。
5. 查询失败与延迟。发现：`count by (__name__) ({__name__=~"doris_fe_(query_.*|connection_.*)"})`。
   - 查 `rate(doris_fe_query_total[5m])`，失败和超时分别除以同一 FE 的查询速率。失败率用 `rate(doris_fe_query_err[5m]) / (rate(doris_fe_query_total[5m]) > 0)`，超时按发现结果里含 `timeout` 的查询计数核实；缺少独立计数时用超时日志取证。
   - 查 `doris_fe_query_latency_ms{quantile="0.99"}` 与 `doris_fe_connection_total`，连接总数和按用户的序列分别看。按 FE 看分位数，不跨 FE 相加。对齐 BE 下线时间，日志搜 `Memory limit exceeded`、`Mem usage has exceed the limit`、`MEM_LIMIT_EXCEEDED`。
6. 导入失败或积压。发现：`count by (__name__) ({__name__=~"doris_fe_(txn_.*|routine_load_.*)|doris_be_.*stream.*load.*"})`。
   - 查主 FE 的 `rate(doris_fe_txn_counter[5m])`，按 `type` 区分 `begin`、`success`、`failed`、`reject`。Routine Load 查 `rate(doris_fe_routine_load_error_rows[5m])` 与 `doris_fe_routine_load_lag`。Doris 3.0 的 lag 是所有作业的 offset 差之和，无作业或分区标签。Stream Load 查 `rate(doris_be_stream_load_txn_request[5m])`，按 `type` 查看，并用日志区分 Stream Load 与 Routine Load。
   - 查导入方和 FE、BE 日志中的 `too many versions`、`Too many tablet versions`、`-235`、`publish timeout`、`exceed memory limit`，用导入标签、表或 tablet 对齐。已确认客户端时，向前查该端的批量、提交频率和配置变更，看它们是否先于版本数上升。缺合并速率或变更记录时，仍可报告已证实的超限与受影响表，缺口写清。
7. Compaction 积压。发现：`count by (__name__) ({__name__=~"doris_fe_.*compaction.*|doris_be_.*(compaction|rowset|tablet.*version|disk.*io).*"})`。
   - 查主 FE 的 `doris_fe_max_tablet_compaction_score`；BE 按发现结果里含 `rowset` 或 `version` 的 tablet 最大值或版本数分布指标核对。分布只能界定范围，具体 tablet、版本数与阈值看日志。
   - 查 `rate(doris_be_compaction_bytes_total[5m])`、`rate(doris_be_compaction_deltas_total[5m])`，按 `type` 看合并的输入字节和 rowset 数速率。对齐导入事务速率、`rate(doris_be_disk_io_time_ms[5m]) / 1000`（按设备，结果为占比）、BE 内存与 Compaction 日志。
8. BE 磁盘与内存。发现：`count by (__name__) ({__name__=~"doris_be_(disks_.*|.*mem.*)"})`。
   - 按 `path` 查 `doris_be_disks_avail_capacity`、`doris_be_disks_total_capacity`、`doris_be_disks_state`；同一实例、同一路径计算剩余比例 `doris_be_disks_avail_capacity / (doris_be_disks_total_capacity > 0)`。
   - 查 `doris_be_memory_allocated_bytes`，对照发现结果里进程口径的内存上限或已记录的上限，上限缺失则人工核实。主机资源口径用 `get_metric_capabilities(device="<设备 ID>")` 确认可用性。容器或 Pod 的内存上限和退出原因用已有日志核对，原生 BE 进程内存与容器内存分别报告。

### 人工 SHOW 查询

指标和日志缺少明细时，由有权限的运维人员使用目标版本支持的只读查询，把结果与故障窗口内的已有证据对齐。

- **FE 角色与选举**。用 `SHOW FRONTENDS` 核对 Role、IsMaster、Alive，再与选举日志对照。
- **BE/CN 存活与磁盘**。存算一体用 `SHOW BACKENDS` 核对节点状态、心跳和磁盘用量，存算分离可用 `SHOW COMPUTE GROUPS` 确认可用计算组。
- **Tablet 副本健康**。存算一体用 `SHOW PROC '/statistic'` 查看按库汇总的 Tablet、异常和副本数，连续采样区分正在修复与修复停滞。
- **查询排队与运行**。用 `SHOW PROCESSLIST` 查看当前 FE 的会话状态和持续时间，排队与资源限制结合 FE 日志和已有指标判断。
- **导入失败或积压**。持续导入在目标库用 `SHOW ROUTINE LOAD` 查看作业状态，批量导入用 `SHOW LOAD FROM <库>` 查看进度。用作业 ID 或标签与 FE 日志、失败速率和积压指标对齐。

## 判断依据
- 单台 Follower 失联、主身份稳定且投票节点仍过半时，记录失联节点；主身份转到另一台且选举日志吻合时，记录主节点切换。投票节点失去多数需有成员和不可达证据，或选举日志明确报多数不足。缺这些证据就写选举状态待确认。
- BE 抓取失败与 FE 的存活数下降、同一 BE 心跳失败对齐时，记为 BE 下线。用退出原因与同期日志区分 OOM、人工停止和崩溃。只有 `up=0` 时只确认抓取失败。
- 查询量稳定而失败率或分位延迟突增时，按时间和错误原文区分 BE 下线、查询内存超限及其他查询异常。多个信号同时异常时，按最早异常和调用方向核对先后。
- 导入失败或拒绝速率升高时，用原文区分版本过多、发布超时和内存超限。`-235` 也可能是 rowset 元数据大小超限，确认版本数超限要看错误原文中的 `version count` 和 `limit`。消费滞后或提交进度落后时，写明是哪一段积压；缺相关序列或日志时写明未知。
- FE 事务速率是集群级，BE 合并速率是节点级，主 FE 的最大 Compaction Score 是全局最大值。这些指标只用来确认时间顺序和压力。用日志里的导入 `label`、表名、tablet ID 和客户端把故障归到具体对象。
- Score 持续上涨、版本数堆积且导入报版本过多时，确认合并追不上新增版本。导入事务频率先升高、合并吞吐升至平台而资源未见同步受限，且批量调整有日志支撑时，指向小批高频导入：报告的根因对象写发起导入的服务或任务，集群只写作受影响位置。没有查到事务速率与合并速率之前，不要只凭版本过多的报错下结论。导入频率平稳而合并吞吐下跌，且磁盘繁忙或内存压力同步上升时，核对资源瓶颈。缺事务速率、合并速率、磁盘 IO 或批量证据时，写明缺哪项。
- 磁盘可用空间低与磁盘状态异常分别报告。进程内存接近已核实的同口径上限可确认压力；OOM 需终止记录或内核日志。缺上限、状态样本或日志时写明缺项，状态起止按相邻样本与日志界定，缺测区间保留不确定性。

- 系统正在下线 BE 时用 SystemDecommissioned 与心跳区分故障。多次采样后再判断下线时点。
- 工作负载组队列上限为零时，超过并发会直接被拒。PAUSED 用状态和已采集日志分辨可恢复错误、手工暂停和数据质量问题。
- 导入小批次过多会让合并落后。把版本数和合并吞吐与写入频率对齐，再核对是否集中在少数节点。
- 预期 FE、BE 状态正常且查询、导入指标处于基线时，只记录已覆盖节点和时段未见异常。

## 需要人来做的后续
经授权可只读确认 FE 投票成员、热点表或 tablet、导入批量及内存上限。调整导入频率、合并参数、资源上限、节点或副本，以及重启，均由人确认并走审批或工单。

## 参考

- [计算组](https://doris.apache.org/docs/3.x/compute-storage-decoupled/managing-compute-cluster/)
- [Workload group](https://doris.apache.org/docs/3.x/admin-manual/workload-management/workload-group/)
- [Routine Load](https://doris.apache.org/docs/3.x/data-operate/import/import-way/routine-load-manual/)
- [Compaction](https://doris.apache.org/docs/4.x/admin-manual/trouble-shooting/compaction-principles/)
