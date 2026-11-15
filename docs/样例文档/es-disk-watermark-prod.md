---
type: Runbook
owner: 搜索组
updated: 2026-09-18
service: elasticsearch
environment: 生产
verified: 2026-11-03
---

# Elasticsearch 磁盘水位告警处理（生产环境）

适用于生产环境的日志检索集群（7.17，12 个数据节点）。当告警 `es_disk_used_percent > 85` 或索引变成只读（`index.blocks.read_only_allow_delete`）时，按本文处理。

## 1. 现象

磁盘使用率超过 85% 时不再往该节点分配新分片；超过 90% 开始把分片迁走；超过 95% 时节点上的索引被置为只读，写入报 `cluster_block_exception`。

## 2. 处理步骤

1. 确认是哪些节点：`GET _cat/allocation?v&s=disk.percent:desc`。
2. 生产环境的日志索引保留 14 天。先删除超过保留期的索引：`DELETE logs-2026.10.*`，删除前在变更群里报备。
3. 仍然超过 85%：把最老的三天索引的副本数从 1 降到 0，`PUT logs-<date>/_settings {"number_of_replicas": 0}`，待扩容后恢复。
4. 解除只读：`PUT _all/_settings {"index.blocks.read_only_allow_delete": null}`。磁盘降到 90% 以下后集群不会自动解除，必须手动执行。

## 3. 扩容

连续三天峰值超过 80% 时提扩容申请，每次加 2 个数据节点。生产环境的节点加入后要等分片再平衡完成（通常 4 到 6 小时），期间不要再删索引。
