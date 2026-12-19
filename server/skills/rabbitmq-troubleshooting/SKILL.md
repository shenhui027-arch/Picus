---
name: rabbitmq-troubleshooting
description: "RabbitMQ 发布阻塞、队列 ready 或 unacknowledged 积压、确认延迟或消息无路由时，按节点、vhost 和队列查资源水位、消费者、prefetch、ack 速率及 exchange bindings。监听失败、quorum queue 成员异常或 Shovel、Federation 链路异常时，查管理 API 对应状态。"
compatibility: "rabbitmq >=3.8 <3.9 || >=3.12 <3.13 || >=4.1 <4.2"
metadata:
  category: "数据服务"
  description.en: "When RabbitMQ blocks publishers, queues build ready or unacknowledged backlogs, ack latency rises, or messages become unroutable, inspect resource alarms, consumers, prefetch, ack rates, exchange bindings, listeners, quorum queues, Shovel, and Federation via the management API."
  description.zh-TW: "RabbitMQ 發布阻塞、佇列 ready 或 unacknowledged 積壓、確認延遲或訊息無路由時，按節點、vhost 和佇列查資源水位、消費者、prefetch、ack 速率及 exchange bindings。監聽失敗、quorum queue 成員異常或 Shovel、Federation 鏈路異常時，查管理 API 對應狀態。"
  title: "RabbitMQ 故障排查"
  title.zh-TW: "RabbitMQ 故障排查"
  title.en: "RabbitMQ troubleshooting"
  picus-tools: "get_metric_capabilities query_promql log_overview log_samples get_topology query_devices get_restarts"
---

## 适用场景

先核对告警的节点、虚拟主机和时间窗。登记 RabbitMQ 管理插件的 HTTP(S) 地址，通常是 15672 或 15671，使用 Basic 认证。账号用 `monitoring` 标签，相关 vhost 授予 read，configure 与 write 设为 `^$`。用 `run_skill_tool` 调用目录操作，必要时指定 `connection`。先用 `rabbitmq.overview` 或 `rabbitmq.cluster_name` 核对版本和集群。

| 症状 | 首选操作和判断 |
|---|---|
| 发布被阻塞、节点告警 | `rabbitmq.nodes` 看 running、partitions、内存和磁盘水位、fd 与 socket。用 `rabbitmq.health_alarms` 查集群，用 `rabbitmq.health_local_alarms` 查当前节点。503 的正文是结果，读 `alarms` 中的节点与资源。内存水位表示发布阻塞阈值，容器磁盘统计看数据目录所在文件系统。用 `rabbitmq.node_memory` 按节点单次核对占用构成。 |
| 连接失败 | `rabbitmq.health_port_listener` 和 `rabbitmq.health_protocol_listener` 确认监听。503 查看 `missing`。用 `rabbitmq.health_virtual_hosts`、`rabbitmq.vhosts` 核对进程状态。证书检查在无 TLS 监听时也会返回 ok。 |
| 队列堆积、消费不前 | `rabbitmq.queues` 默认按消息数倒序，已知 vhost 时改用 `rabbitmq.queues_vhost`。ready 高且无消费者，查连接与绑定；unacknowledged 高，结合 `rabbitmq.queue_detail`、`rabbitmq.consumers`、`rabbitmq.channels` 核对 prefetch 和确认方式。ready 高也可能是批处理等待。 |
| 路由或消息保留异常 | 对照 `rabbitmq.exchanges` 的进出消息统计、`rabbitmq.queue_bindings` 的路由键与 `rabbitmq.overview` 的无路由计数。用 `rabbitmq.policies` 确认限长、TTL 和死信。无路由计数用两次采样差值。 |
| 滚动升级与复制 | `rabbitmq.health_mirror_sync` 检查 3.8、3.12 的经典镜像，`rabbitmq.health_quorum_critical` 检查仲裁队列停节点风险。先看其他节点是否可用，并对照队列的 leader、members、online。单节点返回 ok 只说明该检查在单节点的结果。4.1 的 `rabbitmq.feature_flags` 可查升级所需开关。 |
| 跨节点或集群搬运 | `rabbitmq.shovels` 看状态，4.1 用 `rabbitmq.federation_links` 看链路和错误。404 时核对管理插件是否启用及版本。 |

## 步骤

1. 用 `rabbitmq.overview` 和 `rabbitmq.nodes` 核对版本、资源与节点状态。
2. 用健康检查区分告警和监听故障，再用队列、消费者和连接统计定位积压。
3. 跨集群链路异常时检查版本支持的 Shovel 或 Federation 状态。

## 诊断入口和版本差异

`rabbitmq_get` 只发 GET。队列、连接、通道、交换机列表必须带 `page`、`page_size`（最多 200）和白名单 `columns`，队列另需 `sort`。例如 `/api/queues/@default` 可填 `page=1&page_size=50&columns=name,messages,consumers&sort=messages&sort_reverse=true`。名称过滤使用 `use_regex=false`。消费者和策略等接口不分页，必要时限定 vhost。消息正文、定义导出、用户和权限、运行参数与 aliveness-test 均在白名单外。

- 版本来自 overview 的 `rabbitmq_version`。3.x 的协议检查返回 `protocol`，4.1 的 `protocols` 为数组，缺失协议也要兼容字符串和数组。4.1 不提供经典镜像检查，`rabbitmq.vhosts` 的列由 Edge 复投影。
- 3.8 经典队列可能显示 `backing_queue_status`，4.1 增加 `storage_version`。3.8 的 `idle_since` 没有 ISO8601 时区，3.12 和 4.1 带时区。字段缺失时结合版本和统计配置判断。
- 401 时核对账号与 `monitoring` 标签。分页错误按原响应检查页码和页大小。管理 API 大集群慎用无分页查询，历史与高基数指标用 Prometheus。

目录调用里的 `vhost` 省略时使用默认虚拟主机 `/`，也可显式填 `@default`。诊断路径用 `@default`，由 Edge 编码。节点名照 `rabbitmq.nodes` 返回值填写，例如 `rabbit@host`。队列名可用字母、数字及 `_.:-`，最多 255 字符。带斜杠的监听协议填枚举别名，例如 `amqp-ssl` 或 `https-prometheus`。

## 判断依据

- ready 持续增长时对照发布、交付、确认速率。unacked 偏高并持续不回落时再核对确认延迟、预取和消费端处理时间。
- 健康检查的 503 包含故障信息。单节点无法证明仲裁风险，结合在线成员判断。
- 目标节点无资源告警、队列积压能回落且确认持续推进时，只记录所查虚拟主机和队列在窗口内未见积压异常。

## 需要人来做的后续

由人核实受影响的队列、消费应用与链路凭据。清队列、重启和修改策略前走审批。

## 参考

- [管理 API 与监控](https://www.rabbitmq.com/docs/management)、[健康检查](https://www.rabbitmq.com/docs/monitoring#health-checks)、[资源告警](https://www.rabbitmq.com/docs/alarms)、[仲裁队列](https://www.rabbitmq.com/docs/quorum-queues)、[Federation](https://www.rabbitmq.com/docs/federation)。
