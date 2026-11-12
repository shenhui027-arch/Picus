---
name: 主机负载与内存压力
description: "主机负载高、变卡或内存告警时，判断是 CPU、内存还是磁盘 IO 造成，并找出时间线索。"
category: 主机
tools: [query_devices, query_promql, query_logql, query_incidents, search_knowledge]
---
## 适用场景
主机 CPU 负载、内存使用率告警，或上面的服务整体变慢、出现 OOM。

## 步骤
1. 用 `query_devices` 确认主机、核数、内存大小和实例标签。
2. 用 `query_promql` 看负载与核数的关系：`node_load5{instance="<实例>"}`，并与核数比较，持续高于核数说明排队。
3. 看 CPU 构成：`sum by (mode) (rate(node_cpu_seconds_total{instance="<实例>",mode!="idle"}[5m]))`。`iowait` 高指向磁盘，`system` 高指向内核或网络，`user` 高指向应用。
4. 看内存：`1 - node_memory_MemAvailable_bytes{instance="<实例>"} / node_memory_MemTotal_bytes{instance="<实例>"}`，以及 `rate(node_vmstat_pgmajfault[5m])` 判断是否在换页。
5. 看磁盘 IO：`rate(node_disk_io_time_seconds_total{instance="<实例>"}[5m])`，接近 1 表示磁盘饱和。
6. 用 `query_logql` 查 OOM 和内核消息：`{service_name=~".+"} |~ "(?i)out of memory|oom-kill"`。
7. 用 `query_incidents` 看这个时间段的发布、备份等事件，并用 `search_knowledge` 查本机的已知问题。

## 判断依据
- `iowait` 高且磁盘繁忙：IO 瓶颈，而不是 CPU 不够。
- 可用内存持续下降且有换页：内存泄漏或容量不足。
- 日志出现 oom-kill：已有进程被杀，找出被杀的是谁。
- 指标缺失：主机未接入 node_exporter，如实说明。

## 需要人来做的后续
重启进程、调整限额、扩容、迁移负载都会改动环境，只作建议，需走审批或工单。
