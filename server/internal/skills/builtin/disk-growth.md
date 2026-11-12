---
name: 磁盘空间增长分析
description: "磁盘使用率告警或空间不断减少时，算出还能撑多久、是缓慢增长还是突然增长，并找线索。"
category: 主机
tools: [query_devices, query_promql, query_logql, query_incidents, search_knowledge]
---
## 适用场景
主机磁盘使用率告警，或观察到可用空间持续下降，需要判断多久会写满、增长从何时开始。

## 步骤
1. 用 `query_devices` 确认主机和它的实例标签，后面的查询都用这个实例。
2. 用 `query_promql` 看现状：`node_filesystem_avail_bytes{instance="<实例>",fstype!~"tmpfs|overlay"} / node_filesystem_size_bytes{instance="<实例>",fstype!~"tmpfs|overlay"}`，找出最紧的挂载点。
3. 看趋势：对该挂载点用 `predict_linear(node_filesystem_avail_bytes{instance="<实例>",mountpoint="<挂载点>"}[6h], 86400)`，小于 0 表示按当前速度 24 小时内写满。再把时间窗拉到 7 天，看是缓慢爬升还是某一刻陡增。
4. 检查 inode：`node_filesystem_files_free{instance="<实例>",mountpoint="<挂载点>"}`，空间够但 inode 耗尽同样写不进。
5. 对陡增的时刻，用 `query_logql` 看哪个服务的日志量暴涨：`sum by (service_name) (rate({service_name=~".+"}[5m]))`，再看它的 `| detected_level="error"` 日志是否在刷屏。
6. 用 `query_incidents` 看同一时段有没有应用报错、发布或备份相关的事件。
7. 用 `search_knowledge` 搜本机的日志轮转与清理规范。

## 判断依据
- 平稳线性增长：数据量自然增加，需要扩容或归档。
- 某一刻陡增并伴随日志量暴涨：错误刷屏或调试日志未关。
- 陡增与备份、导出任务时间吻合：临时文件未清理。
- 查不到文件系统指标：主机未接入 node_exporter，如实说明，不要估算。

## 需要人来做的后续
清理日志与临时文件、调整日志轮转、扩容磁盘都会改动环境，只作建议，需走审批或工单。
