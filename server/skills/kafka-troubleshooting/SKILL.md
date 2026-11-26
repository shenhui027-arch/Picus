---
name: kafka-troubleshooting
description: "Kafka 离线分区、副本不足、ISR 收缩或 consumer lag 增长时，按 broker、topic、partition 和消费组查分区状态、位点、成员以及生产和消费速率，区分生产突增、消费变慢与 broker 瓶颈。也查 KRaft 仲裁、Produce 或 Fetch 耗时与 log dirs。ZooKeeper 模式多 broker 同报会话过期时，先选 zookeeper-troubleshooting。"
compatibility: "kafka >=2.8"
metadata:
  category: "消息队列"
  description.en: "Check Kafka offline partitions, ISR shrinkage or consumer lag by broker, topic, partition and group. Compare produce and consume rates, offsets, KRaft quorum, request latency and log dirs. Use zookeeper-troubleshooting for widespread ZooKeeper session expiry."
  description.zh-TW: "Kafka 出現離線分割區、副本不足、ISR 收縮或 consumer lag 上升時，依 broker、topic、partition 和消費者群組查分割區、位點、成員及生產和消費速率，區分生產突增、消費變慢及 broker 瓶頸。也查 KRaft 仲裁、Produce 或 Fetch 耗時及 log dirs。ZooKeeper 模式有多個 broker 同時回報工作階段過期時，先用 zookeeper-troubleshooting。"
  picus-tools: "query_promql get_metric_capabilities get_restarts log_overview log_samples query_logql get_topology query_incidents"
  title: "Kafka 排查"
  title.en: "Kafka troubleshooting"
  title.zh-TW: "Kafka 排查"
---
## 适用场景
告警或用户反馈 Kafka broker 数量减少、controller 切换、出现离线分区或副本不足、消费组积压、生产或消费请求变慢、数据盘空间不足。

证据先取 Prometheus 里已有的指标和 Loki 里已有的日志；指标答不了的，用本技能的自带工具到 broker 上查（见「自带工具」）。常见来源有两类，指标名随版本和采集配置不同，先发现再查：
- kafka_exporter（集群外看到的视图）：`kafka_brokers`、`kafka_topic_partition_*`、`kafka_consumergroup_*`。
- broker 上的 JMX exporter（broker 自己的视图）：`kafka_controller_*`、`kafka_server_*`、`kafka_network_*`、`kafka_log_*`。名字由 exporter 的规则配置决定，常见规则会去掉 `PerSec` 并把计数器写成 `_total`、把 `Percent` 写成 `_percent`，下文只写最常见的一种。

## 步骤
1. 先确认现场有哪些 Kafka 指标。用 `query_promql` 查 `count by (__name__, job) ({__name__=~"kafka_.*"})`，结果截断时按前缀缩小，例如 `kafka_consumergroup_.*`、`kafka_server_replicamanager_.*`。指标缺失时，用对应目录操作确认实时状态。故障时段缺样时，记录历史证据缺口。
2. broker 下线与 controller 切换：
   - 在线 broker 数查 `kafka_brokers`，哪一个 broker 不在了查 `kafka_broker_info` 或各 broker 抓取目标的 `up`；JMX exporter 以独立进程运行时 broker 挂了 `up` 仍可能是 1，要同时看 `jmx_scrape_error`。用相邻样本界定何时减少、何时恢复。
   - ZooKeeper 模式下 controller 查 `kafka_controller_kafkacontroller_activecontrollercount`：正常时全集群之和为 1。和为 0 是没有 controller，大于 1 是出现双 controller；值为 1 的实例发生变化就是 controller 切换，记下切换前后的实例和时间。
   - broker 进程是被停止还是异常退出，用 `get_restarts` 按主机或名称查同一时间窗的重启记录。
3. 离线分区、副本不足、ISR 收缩：
   - Kafka 3.0 及以上的 KRaft 用 `kafka.quorum_status` 的 LeaderId、LeaderEpoch、高水位及 voter 追赶情况判断选举。broker 列表里的 controller ID 无法代表当前仲裁 leader。
   - 离线分区查 `kafka_controller_kafkacontroller_offlinepartitionscount`，没有 JMX 指标时找有 `kafka_topic_partition_replicas` 序列、却没有 `kafka_topic_partition_leader` 序列的分区（取不到 leader 时 kafka_exporter 不输出这条序列）。
   - 副本不足查 `kafka_server_replicamanager_underreplicatedpartitions`，或 `sum by (topic) (kafka_topic_partition_under_replicated_partition)`；低于最小同步副本数查 `kafka_server_replicamanager_underminisrpartitioncount`。
   - 每个分区缺几个副本，对比同一分区的 `kafka_topic_partition_replicas` 和 `kafka_topic_partition_in_sync_replica`；这两个都是数量，缺的是哪个 broker 要和第 2 步下线的 broker 对齐推断，对不上时需人工确认。
   - ISR 收缩和扩张的频率查 `rate(kafka_server_replicamanager_isrshrinks_total[5m])`、`rate(kafka_server_replicamanager_isrexpands_total[5m])`（有的规则写成 `..._isrshrinkspersec` 形式的速率）；副本落后多少条查 `kafka_server_replicafetchermanager_maxlag`。
   - 把副本不足的开始时间和第 2 步 broker 下线的时间对齐。
4. 消费组积压，先分清是消费变慢还是生产突增，三条曲线放在同一时间窗比较：
   - 积压：`sum by (consumergroup, topic) (kafka_consumergroup_lag)`。
   - 生产速率：`sum by (topic) (rate(kafka_topic_partition_current_offset[5m]))`。
   - 消费速率：`sum by (consumergroup, topic) (rate(kafka_consumergroup_current_offset[5m]))`。
   - 消费组成员数：`kafka_consumergroup_members`。
   - 再按 `partition` 分开看积压，区分是所有分区都涨还是只有个别分区涨。
   - 消费侧有疑点时，用 `get_topology` 找到这个消费组所属的服务，用 `get_restarts` 查它在积压开始前后有没有重启或异常退出，用它的日志核对是否换了版本，用 `log_overview` 看它的日志有没有新报错。Kafka 自己的日志里搜消费组名，可以看到重平衡的时间和原因。
5. 请求延迟和请求队列积压：
   - 各类请求的耗时查 `kafka_network_requestmetrics_totaltimems`，按 `request` 标签区分 `Produce`、`FetchConsumer`、`FetchFollower`，看高分位数。Fetch 请求的耗时里包含长轮询等待（默认约 500ms），偏高是常态，主要看 `Produce` 和它的变化。同一前缀下的 `requestqueuetimems`、`localtimems`、`remotetimems`、`responsequeuetimems`、`responsesendtimems` 说明时间花在哪一段。
   - 请求队列长度查 `kafka_network_requestchannel_requestqueuesize`。
   - 处理线程是否打满查 `kafka_server_kafkarequesthandlerpool_requesthandleravgidle_percent` 和 `kafka_network_socketserver_networkprocessoravgidle_percent`（取值 0–1，有的规则不带下划线），接近 0 表示线程已无空闲。
   - 只有个别 broker 变慢时，用 node_exporter 指标核对那台主机的磁盘繁忙度（`rate(node_disk_io_time_seconds_total[5m])`）、CPU 和网络。容器或 Pod 形态下 broker 跑在哪台主机、数据卷在哪块盘，拓扑和标签里没有时需人工确认。
6. 磁盘与日志保留：
   - 数据盘剩余空间查 `node_filesystem_avail_bytes / node_filesystem_size_bytes`，按 broker 所在主机和数据目录的挂载点筛选；哪个挂载点是数据目录需人工确认。
   - 哪个主题占得多查 `sum by (topic) (kafka_log_log_size)`，增长速度用 `deriv` 或对比两个时间点。
   - 保留是否在清理：`kafka_topic_partition_oldest_offset` 长时间不前进，说明没有旧数据被删除。压缩主题（cleanup.policy=compact）和当前分段尚未滚动时也是这样，这两种要先排除，用主题有效配置核对。
   - 日志目录下线查 `kafka_log_logmanager_offlinelogdirectorycount`。
   - 主题保留时间和保留大小用主题有效配置核对。

### 用操作核对

- **Broker 下线、controller 切换**。比对注册节点与预期，KRaft 查 LeaderId、LeaderEpoch、HighWatermark；ZooKeeper 模式交 ZooKeeper 技能核对。用 `kafka.broker_list`、`kafka.quorum_status` 核对。
- **副本不足、离线、ISR 收缩**。比较 Replicas、Isr、Leader 和 min.insync.replicas；短时收缩先核对迁移或滚动重启。用 `kafka.under_replicated_partitions`、`kafka.offline_partitions`、`kafka.under_min_isr`、`kafka.topic_describe` 核对。
- **消费积压**。按组和分区看 LAG、提交位点、末端、成员和重平衡。生产突增也会推高 lag。用 `kafka.consumer_group_describe`、`kafka.consumer_group_state` 核对。
- **主题配置**。看 cleanup.policy、retention.ms、retention.bytes 和配置来源；保留策略的影响受分段滚动约束。用 `kafka.topic_configs` 核对。
- **日志目录与磁盘**。核对目录 error、size、分区占用和宿主文件系统余量；日志字节不能当磁盘余量。用 `kafka.log_dirs` 核对。

用 ZooKeeper 排查核对 ZooKeeper 模式的 controller。生产速率和消费速率对齐后再判断积压原因。

## 自带工具

- Kafka 4.x 的 KRaft 用 `kafka.group_list` 看组类型，用 `kafka.finalized_features` 确认协议和 ELR 实际生效级别，用 `kafka.topic_elr` 看可选 leader 副本。

用 `run_skill_tool` 按 `load_skill` 返回的工具名调用，多连接时指定 `connection`。结果带组件和版本。失败时按目标版本用 `kafka_admin` 改写只读诊断。诊断持续失败时，记录版本、错误和缺少的证据。

### 版本差异

| 版本 | 差异 |
|---|---|
| 2.8–3.x ZooKeeper | controller 选举和会话变化由 ZooKeeper 技能核实。 |
| 3.x KRaft（3.3 起用于生产） | controller 为元数据仲裁 leader，查 voter、epoch 和高水位。 |
| 4.0 | 仅 KRaft；新消费组协议下另有 Assigning、Reconciling 等状态。 |
| 3.9 | 最后一个支持 ZooKeeper 的大版本。动态 quorum 核对 kraft.version 和期望 voter 集合。 |
| 4.1 | 新集群默认启用 ELR，升级集群先核已定稿特性。 |

## 判断依据
- broker 数减少、同一时间副本不足的分区数上升、controller 未变或随即切换到别的 broker：根因是那一个 broker 不可用，副本不足和 ISR 收缩是结果。被停止还是异常退出以重启记录为准。
- broker 都在线而 ISR 反复收缩和扩张：是副本同步跟不上，核对 `kafka_server_replicafetchermanager_maxlag` 和落后副本所在主机的磁盘、网络。
- 离线分区大于 0：这些分区已不可读写，是最高优先级。先看它们的全部副本所在的 broker 是否同时不在。
- 积压上涨、生产速率平稳、消费速率下降：问题在消费侧。成员数减少说明消费者实例退出或被踢出消费组；成员数不变而速率下降说明单条处理变慢。根因对象是消费这个消费组的服务，不是 Kafka。
- 积压上涨、消费速率平稳或略升、生产速率明显高于此前：是生产突增，根因对象是生产方。消费侧已到处理上限。
- 积压只在个别分区上涨：核对这些分区的 leader 是否在同一个 broker，或消息键分布不均；后者需人工确认。
- 生产和消费速率同时下降，并伴随请求耗时上升或线程空闲率接近 0：问题在 broker，按第 5 步定位到具体 broker 和具体阶段。
- 只有一个 broker 变慢，且它所在主机的磁盘、CPU 或网络同时打满：根因是这台主机的资源。报告的根因对象写这台主机的名字（能确认占用资源的进程时写该进程），不写这台主机上的 broker 实例：broker 是受影响方。
- 耗时主要在 `remotetimems`：`Produce` 请求是在等副本确认，回到第 3 步查副本。主要在 `localtimems` 时，进一步核对本地磁盘和处理线程。主要在 `requestqueuetimems` 时，对照队列长度和线程空闲率。
- 磁盘使用率持续上升而最早偏移量不前进，且主题不是压缩主题：保留没有生效或保留期内写入量超过容量。
- 依赖 ZooKeeper 的集群出现 controller 反复切换、全部 broker 同时报会话超时：先用「ZooKeeper 排查」确认 ZooKeeper 是否正常。

- classic 组看 PreparingRebalance、CompletingRebalance；consumer 类型看 Assigning、Reconciling。Empty 组的位点可能过期，分区没有提交时无 lag 基线。
- 分区重分配期间 ISR 和副本列表可能暂时不齐。对照迁移计划及连续样本后判断。日志目录有 total_bytes/usable_bytes 时核对文件系统余量，旧版本转查宿主指标。
- Kafka 4.0 移除部分老协议版本。仅旧客户端连接失败时，先核对客户端与 broker 的协议版本。
- 预期 broker 在线、离线分区为零且目标消费组的积压未持续增长时，只记录对应检查范围内未见异常，并注明采样区间。

## 需要人来做的后续
以下都会改动环境，只作建议，需走审批或工单：重启 broker、重新分配分区或触发首选 leader 选举、调整主题的保留或副本配置、扩容消费者或回滚消费方的发布、重置消费位点、清理或扩容磁盘。

## 参考

- [Kafka 4.0 升级说明](https://kafka.apache.org/40/getting-started/upgrade/)
- [消费组协议](https://cwiki.apache.org/confluence/display/KAFKA/KIP-848%3A+The+Next+Generation+of+the+Consumer+Rebalance+Protocol)
- [动态仲裁](https://cwiki.apache.org/confluence/display/KAFKA/KIP-853%3A+KRaft+Controller+Membership+Changes)
- [ELR](https://kafka.apache.org/40/operations/eligible-leader-replicas/)
