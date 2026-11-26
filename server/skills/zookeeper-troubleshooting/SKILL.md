---
name: zookeeper-troubleshooting
description: "ZooKeeper 节点下线、丢失 quorum、leader 反复切换，或 Kafka 等依赖同时报 session expired 时，逐节点对照 srvr、mntr、synced_followers 和时序。请求积压或连接、watch、znode 增长时查 outstanding_requests、fsynctime 和 JVM 停顿。Kafka KRaft 仲裁和单独的消费积压选 kafka-troubleshooting。"
compatibility: "zookeeper >=3.5; zookeeper-admin >=3.5"
metadata:
  category: "协调服务"
  description.en: "For ZooKeeper quorum loss, elections or dependent session expiry, compare srvr, mntr and synced_followers per node. Check outstanding_requests, fsynctime, watches and znodes for stalls or growth. Use kafka-troubleshooting for KRaft or consumer lag alone."
  description.zh-TW: "ZooKeeper 節點離線、失去 quorum、leader 反覆切換，或 Kafka 等相依服務同時出現 session expired 時，逐一對照節點的 srvr、mntr、synced_followers 和時序。請求積壓或連線、watch、znode 增加時查 outstanding_requests、fsynctime 和 JVM 停頓。Kafka KRaft 仲裁與單獨的消費積壓用 kafka-troubleshooting。"
  picus-tools: "query_promql get_metric_capabilities get_restarts log_overview log_samples query_logql get_topology query_incidents"
  title: "ZooKeeper 排查"
  title.en: "ZooKeeper troubleshooting"
  title.zh-TW: "ZooKeeper 排查"
---
## 适用场景
告警或用户反馈 ZooKeeper 节点不可达、集群失去多数或发生选举、请求延迟升高、未完成请求堆积、连接数或 watch 数或 znode 数异常增长，或者 Kafka、HDFS、YARN、HBase 等依赖它的组件同时报会话超时。

证据先取 Prometheus 里已有的指标和 Loki 里已有的日志；没有指标或要看某个节点自己的视图时，用本技能的自带工具（见「自带工具」）。指标来自 ZooKeeper 自带的 Prometheus 指标输出（3.6 及以上，需在配置里开启），指标名没有统一前缀，例如 `outstanding_requests`、`znode_count`、`updatelatency`。也有现场用独立的 exporter，指标名带 `zk_` 或 `zookeeper_` 前缀。先发现再查。

## 步骤
1. 先确认现场有哪些 ZooKeeper 指标和抓取目标。用 `query_promql` 查 `up{job=~".*zookeeper.*|.*zk.*"}` 找到抓取任务和各节点的实例标签，再用 `count by (__name__) ({job="<任务名>"})` 列出指标名；结果截断时加 `__name__=~".*latency.*|.*outstanding.*|.*fsync.*"` 这类条件缩小。下面某一步要用的指标不存在时，跳过那一步并在报告里写「缺少该指标，需人工确认」。
2. 节点下线：各节点的 `up` 用相邻样本界定何时变为 0、何时恢复。进程是被停止还是异常退出，用 `get_restarts` 按主机或名称查同一时间窗的重启记录。`uptime` 归零重计说明进程重启过。
3. 是否失去多数、是否发生选举：
   - leader 是谁：只有 leader 才输出 `leader_uptime`、`synced_followers`、`learners` 这些序列，看它们落在哪个实例上。实例发生变化就是 leader 换了。
   - 失去多数的判据：所有实例都没有 `leader_uptime` / `synced_followers` 序列，且 `looking_count` 在持续增加，说明集群没有 leader、停止服务。剩下的节点进程还在、`up` 仍为 1，也不能处理请求；网络分区时所有节点都可能 `up` 为 1，所以不能只按 `up` 计数判断，`up` 只用来找哪个节点不可达。
   - `synced_followers` 是 leader 看到的已同步 follower 数，加上 leader 自己不超过 `quorum_size`（投票成员数，不含 observer）的一半时，多数已经不成立。
   - 选举次数和耗时查 `election_time_count` 的增量和 `election_time_sum`；节点是否停留在选举状态可查 `looking_count` 的增量。
   - 多个节点先后下线时，逐个列出下线时间，指出是哪一个下线使在线的投票成员跌破多数。
4. 请求延迟与未完成请求积压：
   - 延迟看时间窗内的变化：写延迟用 `updatelatency`、读延迟用 `readlatency`，按 `quantile` 看高分位数，或用 `rate(updatelatency_sum[5m]) / rate(updatelatency_count[5m])` 算平均值。`avg_latency`、`max_latency` 是进程启动（或统计重置）以来的累计值，`max_latency` 不会回落，只能作参考，不能用来界定这次异常的起止。
   - 未完成请求：各节点的 `outstanding_requests`，与延迟放在同一时间窗比较，看是全部节点都升高还是只有一个节点。
   - 写入要多数节点各自把事务日志刷盘后确认才算提交。查每个节点的刷盘耗时 `fsynctime`（按 `quantile` 看，或用 `rate(fsynctime_sum[5m]) / rate(fsynctime_count[5m])` 算平均值）和快照耗时 `snapshottime`，比较是哪几个节点偏高。
   - 读请求在客户端连着的节点本地处理。只有写慢而读正常，指向刷盘或多数确认；读写都慢，指向这台节点的 CPU、GC 或请求量。
   - 请求量是否突增：`rate(packets_received[5m])`、`rate(commit_count[5m])`。
   - JVM 停顿：`rate(jvm_gc_collection_seconds_sum[5m])`、`jvm_pause_time_ms` 相关序列。
   - 刷盘慢时，用 node_exporter 指标核对 leader 所在主机的磁盘：`rate(node_disk_io_time_seconds_total[5m])` 接近 1 表示磁盘已打满，再看 `rate(node_disk_written_bytes_total[5m])` 核对该设备写入量。需要进程级指标或已有日志才能归因到占用者。容器或 Pod 形态下事务日志落在哪块盘、Pod 在哪台主机，拓扑和标签里没有时也需人工确认。
5. 连接数、watch 数、znode 数异常增长：
   - `num_alive_connections`、`watch_count`、`znode_count`、`ephemerals_count`、`approximate_data_size`，各自与故障前同一节点的水平比较，找到开始增长的时间。
   - 连接被拒绝或被断开：`connection_rejected`、`connection_drop_count` 的增量。
   - 文件句柄：`open_file_descriptor_count / max_file_descriptor_count`。
   - 是哪个客户端建了这些连接、watch 或 znode，指标里没有，需人工确认。可以把开始增长的时间与依赖方的发布、重启记录对齐作为线索。
6. 依赖方受到的影响：
   - 用 `get_topology` 查依赖 ZooKeeper 的组件，用 `query_incidents` 查同一时间窗这些组件的告警。
   - Kafka（ZooKeeper 模式）：controller 是否切换查 `kafka_controller_kafkacontroller_activecontrollercount`，ZooKeeper 会话是否断开或过期查 `rate(kafka_server_sessionexpirelistener_zookeeperdisconnects_total[5m])`、`rate(kafka_server_sessionexpirelistener_zookeeperexpires_total[5m])`（JMX exporter 的规则不同，也可能写成 `..._zookeeperdisconnectspersec`，先发现指标名），ZooKeeper 请求耗时查 `kafka_server_zookeeperclientmetrics_zookeeperrequestlatencyms`。
   - Hadoop 系（HDFS 的主备切换、YARN ResourceManager、HBase）没有通用的指标名，按现场已有的指标或它们的日志核对；用 `query_logql` 在依赖方日志里搜 `(?i)session expired|session timed out|ConnectionLoss`。
   - 把依赖方出现异常的时间与 ZooKeeper 异常的时间对齐，ZooKeeper 在前、依赖方在后才能写成因果。

### 用操作核对

- **角色、选举与服务可用性**。用 srvr/stat 核对 Mode、Zxid，先确定 leader，再用其 mntr 看 zk_synced_followers 与 zk_pending_syncs；ruok 仅确认进程应答，isro 区分 ro/rw。用 `zookeeper.four_letter` 核对。
- **请求延迟与待处理请求**。mntr 的 zk_avg_latency、zk_outstanding_requests 对照 fsync 和 GC；历史最大值无法界定本次起点。用 `zookeeper.four_letter` 核对。
- **连接与客户端**。mntr 看当前连接数，cons 按连接看队列、包数和地址；瞬时样本不能证明客户端频繁重连。用 `zookeeper.four_letter` 核对。
- **Watch、znode 与数据量**。mntr 的 watch/znode/approximate_data_size 与 wchs 汇总看增量。数量增长同时核对会话和短期批量操作。用 `zookeeper.four_letter` 核对。
- **四字命令白名单**。conf 查看实际运行参数；被白名单拒绝需人工核实配置，拒绝不代表服务下线。用 `zookeeper.four_letter` 核对。

逐节点查询。角色看 srvr，进程应答看 ruok，有请求积压看 mntr，连接归因用 cons，watch 汇总用 wchs，实际运行参数用 conf。四字命令默认只开 srvr。其他命令需由运维配置 4lw.commands.whitelist。被拒时用同一节点登记的 zookeeper-admin 连接，拒绝表示该命令不可用。

## 自带工具

- TCP 命令被挡时，调用 `zookeeper-admin.admin_command` 的 server_stats、monitor、watch_summary 等只读项。
- 3.9.2 及以上用 `zookeeper.dirs` 或 `zookeeper-admin.dirs` 查事务日志与快照体积，再按数据目录实际挂载点核对余量。AdminServer 连接没有版本探测，先用同一节点的 srvr 或部署记录确认版本。

用 `run_skill_tool` 按 `load_skill` 返回的工具名调用，多连接时指定 `connection`。结果带组件和版本。四字命令用 `zookeeper_four_letter` 补查。AdminServer 用 `zookeeper_admin_get` 补查白名单接口。诊断持续失败时，记录版本、错误和缺少的证据。

### 版本差异

| 版本 | 差异 |
|---|---|
| 3.5.3+ | 四字命令使用 4lw.commands.whitelist，通常仅默认启用 srvr。 |
| 3.6–3.9 | 可配置内置 Prometheus provider；现场确认实际配置和指标名。 |
| 3.5+ | AdminServer 提供 HTTP JSON 命令，通常使用 8080。 |
| 3.9.2+ | 修复 dirs 目录体积查询。 |

## 判断依据
- 所有实例都没有 leader 序列、`looking_count` 持续增加，或在线的投票成员不超过半数：根因是 ZooKeeper 集群失去多数，报告对象写集群而不是某一个节点，并写明是哪几个节点先后下线、哪一个下线后跌破多数。
- 只有一个节点下线、投票成员仍过半：集群仍可服务。下线的是 leader 时会重新选举，选举期间整个集群不可读写，所有客户端断开重连；是 follower 时只是连到它的客户端改连别的节点。
- 各节点写延迟同时升高、读延迟正常，只有 leader 一台的 `fsynctime` 偏高，且 leader 所在主机磁盘繁忙：根因是 leader 所在主机的磁盘。报告的根因对象写这台主机的名字（能确认占用磁盘的进程时写该进程），不写这台主机上的 ZooKeeper 实例：实例本身没有故障，主机的磁盘恢复后它就恢复。这台主机上的 ZooKeeper 实例和 follower 上的高写延迟都是结果。各节点的 `fsynctime` 都偏高时，查它们是否共用存储；只有一个 follower 偏高时，集群写入通常不受影响，只影响这个节点同步。
- 只有一个节点延迟高，刷盘正常，GC 时间升高：是这个节点的 JVM 停顿。
- 延迟升高与请求量、连接数或 watch 数突增同时开始：是客户端行为变化，根因对象在客户端一侧，具体是哪个客户端需人工确认。
- znode 数或数据量持续上涨不回落：有客户端在不断创建节点而不清理，快照变大也会拖慢 `snapshottime` 和重启后的恢复。
- 依赖方的影响按因果写清：ZooKeeper 失去多数或延迟超过会话超时，Kafka broker 会断开与 ZooKeeper 的连接，消息读写通常照常，但 controller 选举、ISR 与元数据变更会受阻；会话超过超时时间才会过期，之后可能出现 controller 重新选举和分区 leader 切换。同样会使 HDFS 的自动主备切换失效或误切换，使 YARN ResourceManager、HBase Master 丢失 leader 身份。依赖方的告警是受影响方，不是根因。反过来，依赖方异常而 ZooKeeper 的在线数、延迟、未完成请求都正常时，不要归因到 ZooKeeper。
- 投票成员能形成多数、leader 稳定且延迟与待处理请求处于基线时，只记录已采集窗口内未见仲裁或请求积压异常。

## 需要人来做的后续
以下都会改动环境，只作建议，需走审批或工单：重启 ZooKeeper 节点、迁移事务日志目录到独立磁盘、停止占用磁盘的任务、调整会话超时或连接上限、清理无用的 znode、扩容节点。

## 参考

- [ZooKeeper 管理手册](https://zookeeper.apache.org/doc/r3.9.1/zookeeperAdmin.html)
- [目录大小修复](https://issues.apache.org/jira/browse/ZOOKEEPER-4730)
