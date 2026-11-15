---
type: Runbook
owner: 搜索组
updated: 2026-07-30
service: elasticsearch
environment: 预发
---

# Elasticsearch 磁盘水位告警处理（预发环境）

适用于预发环境的日志检索集群（7.17，3 个数据节点）。预发的磁盘小，水位告警很常见，处理比生产简单。

## 1. 处理步骤

1. 预发环境的日志索引只保留 3 天。直接删除三天前的索引：`DELETE logs-*`，按日期筛选后执行，不需要报备。
2. 仍然超过 85%：预发的索引可以全部删掉重建，压测数据不需要保留。
3. 解除只读：`PUT _all/_settings {"index.blocks.read_only_allow_delete": null}`。

## 2. 注意

预发环境没有副本（`number_of_replicas` 是 0），删掉的索引无法恢复。压测开始前先清一次索引，避免压测中途磁盘写满。预发不扩容。
