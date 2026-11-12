---
type: Runbook
owner: 平台组
updated: 2026-05-27
---

# Kafka 消费积压排查

适用于 Kafka 2.8 及以上集群。当告警 `kafka_consumergroup_lag > 100000` 持续 5 分钟，或业务反馈消息处理延迟（如订单状态更新慢）时，按本文排查。

## 1. 现象与影响

- 某个 consumer group 的 `LAG` 持续增长或居高不下。
- 业务侧表现为消息处理延迟、状态不同步、通知迟到。
- 若积压时间超过 topic 的 `retention.ms`，未消费的消息会被删除，造成数据丢失。

先估算风险窗口：

```text
剩余安全时间 = retention.ms 对应时长 - 当前最老未消费消息的年龄
```

> 注意：积压不一定是故障。促销、批量导入期间 LAG 短时升高属于正常，关键看 LAG 是否在回落，以及消费速率是否大于生产速率。

## 2. 查看 LAG

```bash
kafka-consumer-groups.sh --bootstrap-server 10.40.1.11:9092 --list
kafka-consumer-groups.sh --bootstrap-server 10.40.1.11:9092 --describe --group order-sync
```

输出示例：

```text
GROUP       TOPIC         PARTITION  CURRENT-OFFSET  LOG-END-OFFSET  LAG     CONSUMER-ID       HOST          CLIENT-ID
order-sync  order-events  0          1200300         1250300         50000   consumer-1-abc    /10.40.5.21   consumer-1
order-sync  order-events  1          1198000         1198010         10      consumer-2-def    /10.40.5.22   consumer-2
order-sync  order-events  2          900000          1250000         350000  -                 -             -
```

解读：

| 现象 | 含义 | 方向 |
| --- | --- | --- |
| 所有分区 LAG 都高 | 整体消费能力不足或下游慢 | 第 5、6 节 |
| 个别分区 LAG 高 | 数据倾斜（热点 key）或该分区的消费者异常 | 检查分区键分布 |
| `CONSUMER-ID` 为 `-` | 该分区没有被分配消费者 | 消费者数量不足或正在 rebalance |
| `CURRENT-OFFSET` 不再增长 | 消费者卡住 | 查线程栈与下游 |

查看消费组状态：

```bash
kafka-consumer-groups.sh --bootstrap-server 10.40.1.11:9092 --describe --group order-sync --state
kafka-consumer-groups.sh --bootstrap-server 10.40.1.11:9092 --describe --group order-sync --members --verbose
```

状态 `Stable` 为正常；`PreparingRebalance` / `CompletingRebalance` 反复出现说明在频繁 rebalance；`Empty` 表示没有存活消费者。

## 3. 分区数与消费者数

一个分区在同一消费组内同时只会被一个消费者消费。

```bash
kafka-topics.sh --bootstrap-server 10.40.1.11:9092 --describe --topic order-events
```

判断规则：

1. 消费者数量 > 分区数：多余的消费者空闲，加实例没有任何效果。
2. 消费者数量 < 分区数：一个消费者负责多个分区，可以通过增加实例提速，上限为分区数。
3. 需要更高并行度时，先扩分区：

```bash
kafka-topics.sh --bootstrap-server 10.40.1.11:9092 --alter --topic order-events --partitions 24
```

> 注意：分区数只能增加不能减少。增加分区会改变 key 到分区的映射，破坏同一 key 的顺序性。对有顺序要求的 topic，必须先和业务方确认。

## 4. rebalance 频繁

现象：消费者日志出现 `Attempt to heartbeat failed since group is rebalancing`、`Member ... sending LeaveGroup request`，或 `CommitFailedException`。

常见原因与参数：

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `max.poll.interval.ms` | 300000 | 两次 `poll()` 之间的最大间隔，超过则被踢出组并触发 rebalance |
| `max.poll.records` | 500 | 单次 `poll()` 返回的最大消息数 |
| `session.timeout.ms` | 45000（3.0+） | 心跳超时时间 |
| `heartbeat.interval.ms` | 3000 | 心跳间隔，建议为 `session.timeout.ms` 的 1/3 以内 |

最常见的根因是：单批处理时间超过 `max.poll.interval.ms`。优化方向：

1. 调小 `max.poll.records`（例如 500 改 100），让每批处理更快。
2. 调大 `max.poll.interval.ms`（例如 600000），但不要无限放大，否则真正宕机的消费者要很久才能被剔除。
3. 把耗时处理放到业务线程池，`poll()` 线程保持轻量并及时提交位移。
4. 启用静态成员 `group.instance.id`，滚动发布时避免不必要的 rebalance。
5. 使用 `CooperativeStickyAssignor` 分配策略，降低 rebalance 的"停止世界"影响。

查看 broker 侧的日志：

```bash
grep -E 'Preparing to rebalance|Stabilized group' /var/log/kafka/server.log | tail -30
```

## 5. 下游慢

消费者本身 CPU 空闲但处理慢，通常卡在下游依赖：数据库、第三方接口、Redis。

排查步骤：

1. 查看消费者应用的处理耗时指标（每条消息平均耗时、P99）。
2. 抓线程栈确认阻塞点：`jstack <pid> | grep -A 15 "consumer"`。
3. 检查下游：MySQL 慢查询与连接数（见《MySQL 连接数打满的排查与处置》）、HTTP 超时设置、重试风暴。
4. 检查消费者是否对失败消息无限重试，阻塞了后续消息。应使用有限重试加死信 topic。

```bash
# 查看死信 topic 的堆积
kafka-run-class.sh kafka.tools.GetOffsetShell --bootstrap-server 10.40.1.11:9092 --topic order-events-dlq --time -1
```

## 6. 临时扩容消费者

在分区数允许的前提下：

```bash
kubectl -n prod scale deployment/order-sync --replicas=8
kubectl -n prod rollout status deployment/order-sync
kubectl -n prod logs deploy/order-sync --tail=50 | grep -iE 'assigned|rebalance'
```

注意事项：

- 副本数不要超过分区数。
- 扩容会触发一次 rebalance，期间消费短暂停顿，应在业务可接受时进行。
- 若下游是瓶颈（如数据库），扩容消费者会加重下游压力，应先限流或先修复下游。
- 积压消除后及时缩回副本，并在工单中记录。

## 7. 跳过消息的风险

在极端情况下（毒丸消息反复失败、积压已无业务价值）可能需要重置位移。

```bash
# 第一步：先停止消费组的所有消费者，再演练（--dry-run 只打印将要重置到的位移，不做任何修改）
kafka-consumer-groups.sh --bootstrap-server 10.40.1.11:9092 --group order-sync \
  --topic order-events --reset-offsets --to-datetime 2026-05-27T10:00:00.000 --dry-run
```

演练输出中每个分区的新位移都必须逐一核对，确认无误并得到负责人同意后，才执行下面的第二个代码块。

```bash
# 第二步：确认演练结果并取得负责人同意后，才执行（会真正重置位移）
kafka-consumer-groups.sh --bootstrap-server 10.40.1.11:9092 --group order-sync \
  --topic order-events --reset-offsets --to-datetime 2026-05-27T10:00:00.000 --execute
```

> 注意：`--to-latest` 会永久跳过未消费的消息，这些消息对应的业务（如订单支付通知）将不会被处理。执行前必须取得业务负责人书面确认，评估能否补偿（对账、重放），并先导出被跳过范围的起止位移记录在工单中。

安全替代方案：只跳过单条毒丸消息，使用 `--shift-by 1` 针对具体分区，或把失败消息转存到死信 topic 后再继续。

## 8. 验证与升级

验证项：

1. `--describe` 显示总 LAG 单调下降，估算清零时间：`LAG / (消费速率 - 生产速率)`。
2. 消费组状态为 `Stable`，且 10 分钟内无新增 rebalance。
3. 下游错误率、延迟恢复正常。
4. 死信 topic 中的消息已有人跟进处理。

升级：LAG 清零预计超过 `retention.ms` 的一半、或需要重置位移时，升级给平台组值班工程师，并通知相关业务值班负责人。
