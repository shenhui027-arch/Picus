---
type: Runbook
owner: 账务组
updated: 2026-09-25
service: billing
environment: 生产
---

# 账单消费组积压处理

适用于账务服务的消费组 `billing-invoice`（主题 `billing.events`，8 个分区）。当告警 `kafka_consumer_lag{group="billing-invoice"} > 10000` 持续 10 分钟时，按本文处理。

## 1. 影响

账单生成延迟。账单是按天出的，积压在当天 23 点前消化完就不影响用户。

## 2. 处理

1. 看消费实例数：正常是 4 个。
2. 积压来自月初的批量出账时属于正常现象，不用处理，通常两小时内消化完。
3. 非月初的积压：看是否有单条消息反复失败。账单消息允许跳过：把失败的消息转入死信主题 `billing.events.dlq`，命令是 `billingctl dlq move --group billing-invoice --offset <n>`，之后由账务组人工补单。
4. 需要时可以把消费位点重置到最新，再用补单任务重算当天的账单。

## 3. 恢复后

在账务组的周报里记录转入死信的消息数和补单结果。
