---
name: etcd-troubleshooting
description: "etcd 出现 NOSPACE、CORRUPT、leader 丢失、频繁选举或读写延迟时，逐成员核对 Raft term、投票状态、提交与应用索引、失败提案和配额。对比 WAL fsync、后端提交延迟和 peer RTT，定位仲裁、磁盘或成员通信异常。Kubernetes 告警涉及 etcd 时也用此技能核对存储层。"
compatibility: "etcd >=3.4 <3.8"
metadata:
  category: "协调服务"
  description.en: "On etcd NOSPACE, CORRUPT, leader loss, elections or slow reads and writes, check voter health, Raft term, commit and apply indexes, quotas and failed proposals per member. Compare WAL fsync, backend commit latency and peer RTT, including for Kubernetes etcd."
  description.zh-TW: "etcd 出現 NOSPACE、CORRUPT、leader 遺失、頻繁選舉或讀寫延遲時，逐一核對成員的 Raft term、投票狀態、提交與套用索引、失敗提案及配額。比較 WAL fsync、後端提交延遲與 peer RTT，定位仲裁、磁碟或成員通訊異常。Kubernetes 告警涉及 etcd 時也用此技能核對儲存層。"
  picus-tools: "get_topology get_metric_capabilities query_promql log_overview log_samples query_logql"
  title: "etcd 排查"
  title.zh-TW: "etcd 故障診斷"
  title.en: "etcd troubleshooting"
---

## 适用场景

etcd 健康检查失败、选举频繁、读写延迟升高或触发 NOSPACE、CORRUPT 告警时，逐成员排查。

## 步骤

### 成员、选举和提案

用 `run_skill_tool` 选成员直连和 `load_skill` 返回的调用名。用 `etcd.health` 查看健康和 HTTP 状态。从 3.5.12 起可用 `etcd.livez` 检查本地进程存活，用 `etcd.readyz` 检查成员是否可接收流量。用 `etcd.members`、`etcd.status` 比较 leader、term、提交和应用索引。learner 不计入投票多数；负载均衡地址可能令相邻快照命中不同节点。用 `etcd.elections` 对比 leader 变化、失败提案与待提交量，两次采样之间若有重启则重新取基线。

### 配额、告警与一致性

用 `etcd.db_size`、`etcd.status` 比较已分配大小、实际使用量与配额。用 `etcd.alarms` 从成员 ID 定位 NOSPACE 或 CORRUPT。单次大小偏高可以来自空闲页，结合配额及告警判断。索引差和 CORRUPT 可提示一致性风险，无法替代指定 revision 的数据一致性验证。

### 延迟与版本

用 `etcd.latency` 查 WAL fsync、后端提交和对端 RTT 的直方图，间隔取两次样本后以桶增量判断。少量索引差可能来自采样时差。用 `etcd.version` 逐节点核对服务端与集群版本；升级过程中两者可暂时不同。版本缺少可选字段时记录缺失。固定操作失败时用 `etcd_request` 选择其他只读路径，检查请求方法和告警体。

## 判断依据

依据有投票权成员的健康状态判断是否满足多数。把选举计数增量与各成员的磁盘延迟和对端 RTT 对齐，并按触发告警的成员 ID 核对配额或损坏证据。

- 预期投票成员可达、同报一个 leader、任期稳定且没有告警时，只记录本次采样未见仲裁或配额异常。历史故障以窗口内证据为准。

## 需要人来做的后续

由运维人员核对异常成员的日志、磁盘和网络。需要指定 revision 的一致性验证时另行安排。成员变更、压缩和碎片整理须经审批。
