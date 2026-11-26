---
name: rocketmq-troubleshooting
description: "RocketMQ topic 路由缺失、发送失败、消费积压或主从同步异常时，分别查 NameServer 的 topic route、队列权限和 Broker 注册，以及 Broker 运行和磁盘水位。按 consumer group 对比 queue offset、积压量和最长等待，并核对订阅、在线成员及相应版本的 HA 状态。"
compatibility: "rocketmq >=4.9.7 <5 || >=5.3.1 <6"
metadata:
  category: "消息队列"
  description.en: "For RocketMQ missing topic routes, send failures, backlog or replica lag, check NameServer routes and Broker registration, availability and disk. Compare group queue offsets, backlog, oldest wait, subscribers and supported HA status."
  description.zh-TW: "RocketMQ topic 路由遺失、傳送失敗、消費積壓或主從同步異常時，分別查 NameServer 的 topic route、佇列權限和 Broker 註冊，以及 Broker 執行狀態和磁碟水位。依 consumer group 比對 queue offset、積壓量和最長等待，並核對訂閱、線上成員及對應版本的 HA 狀態。"
  picus-tools: "get_topology get_metric_capabilities query_promql log_overview log_samples query_logql"
  title: "RocketMQ 排查"
  title.zh-TW: "RocketMQ 故障診斷"
  title.en: "RocketMQ troubleshooting"
---

## 适用场景

RocketMQ 路由缺失、发送失败、消费积压或主从同步异常时，分别查看 NameServer 与 Broker 的状态。

## 步骤

NameServer 和 Broker 分开登记。用 `run_skill_tool` 按 `load_skill` 返回的调用名和参数选择目标连接，记录服务端版本。

### 路由、拓扑与发送

NameServer 用 `rocketmq.cluster_info`、`rocketmq.topic_route`、`rocketmq.topic_list_cluster` 和 `rocketmq.topic_list_system` 核对 broker、队列数及读写权限。NameServer 的成员表会短时保留失联节点，换已登记 Broker 连接用 `rocketmq.broker_runtime` 验证可达性。用 `rocketmq.broker_config`、`rocketmq.namesrv_config`、`rocketmq.stats_data` 区分配置、磁盘水位和吞吐异常。客户端来源用 `rocketmq.producer_connections` 与 `rocketmq.producers_all`，心跳可能短时陈旧。

### 消费与堆积

先用 `rocketmq.consume_stats_broker` 找积压最大的组，再用 `rocketmq.consume_stats`、`rocketmq.consume_time_span` 检查该组的积压数量与最长等待。用 `rocketmq.consumer_connections`、`rocketmq.consumer_list`、`rocketmq.topic_consumers` 核对在线与注册状态。`rocketmq.consumer_offset`、`rocketmq.queue_offsets` 和 `rocketmq.offset_by_time` 可交叉核对指定队列。4.9 的零位点也可能表示还没有位点。`rocketmq.consumer_running_info` 需明确启用，仅在消费者在线时使用。

### 配置、订阅和主从

5.3.1 及以上的 5.x 可用 `rocketmq.topic_config`、`rocketmq.group_config`、`rocketmq.group_topics` 和 `rocketmq.group_subscription` 查看目标主题与组。4.9 先查路由和主题水位，必要时明确启用 `rocketmq.group_config_all`。5.3.1 及以上的 5.x 检查主从同步时，分别用 NameServer 的 `rocketmq.broker_member_group` 和 Broker 的 `rocketmq.ha_status`；单主的空从节点列表符合部署预期。工具结果保留订阅类型，原始表达式和消息内容由应用方按授权核对。

固定操作失败时用 `rocketmq_request` 按目录改请求码或扩展字段，结合响应码、原始报错和版本判断。

## 判断依据

路由异常结合队列权限、Broker 可达性和 NameServer 登记状态判断。消费积压同时看位点差和最长等待时间，并核对目标组的客户端是否在线。

- 目标路由可达，且目标消费组位点在推进、积压未持续增长时，只记录对应主题和组在窗口内未见异常。

## 需要人来做的后续

由应用方按授权核对原始订阅表达式及客户端日志。重置消费位点、调整队列配置或切换主从须经审批。
