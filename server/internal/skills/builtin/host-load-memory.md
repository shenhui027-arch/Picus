---
name: 主机负载与内存压力
description: "主机负载高、变卡或内存告警时，判断是 CPU、内存还是磁盘 IO 造成，并找出时间线索。"
category: 主机
tools: [query_devices, query_promql, query_logql, query_incidents, search_knowledge]
i18n:
  zh-TW: {name: 主機負載與記憶體壓力, description: "主機負載過高、反應變慢或出現記憶體告警時，調查 CPU、記憶體及磁碟 I/O。"}
  en: {name: Host load and memory pressure, description: "Investigate CPU, memory, and disk I/O when a host slows down, runs under high load, or raises a memory alert."}
---
## 适用场景
主机 CPU 负载、内存使用率告警，或上面的服务整体变慢、出现 OOM。

## 步骤
1. 用 `query_devices` 按 `id` 或 `name` 取 `hostname`、`cpu_cores`、`memory_gb` 和 `latest_metrics`，核对自带 OTel 指标中对应的 `host_name`。只有心跳快照时注明时间和在线状态。
2. 用 `query_promql` 查 `system_cpu_load_average_1m{host_name="<主机名>"}`，与该主机核数一起看。负载持续高表示有任务排队或等待 I/O 的线索。
3. 用 `sum by (state) (rate(system_cpu_time_seconds_total{host_name="<主机名>"}[5m]))` 看 CPU 时间构成。结合 `idle`、`user`、`system`、`iowait` 与负载走势判断。
4. 按主机面板口径看内存：`100 * sum(system_memory_usage_bytes{host_name="<主机名>",state="used"}) / sum(system_memory_usage_bytes{host_name="<主机名>",state=~"used|free|buffered|cached"})`。换页需要人确认。现场若已有 node_exporter，并确认对应的 `instance`，可补查 `node_memory_MemAvailable_bytes` 和 `rate(node_vmstat_pswpin[5m])`、`rate(node_vmstat_pswpout[5m])`，所有序列加同一实例过滤。
5. 用 `sum by (device, direction) (rate(system_disk_io_bytes_total{host_name="<主机名>"}[5m]))` 看磁盘读写吞吐。结合 `iowait`，吞吐高本身不足以确认磁盘饱和。
6. 若已采集目标主机的内核或应用日志，用 `query_logql` 加确认过的主机或服务选择器和 `|~ "(?i)out of memory|oom-kill"`。比较异常前后时，传等长的两组 RFC3339 `start`、`end`。未采集内核日志时，OOM 需要人确认。
7. 用 `query_incidents` 的近期记录核对同期告警，发布和备份时间由变更记录或人确认。用 `search_knowledge` 查已知问题。

## 判断依据
- `iowait` 高且磁盘读写变化与故障吻合，优先核实 I/O 瓶颈。
- 内存使用率持续抬升或有换页时，需进一步核对进程占用。日志有明确的 OOM 记录时，核对受影响的进程或容器。
- 找不到目标主机的历史序列时，写明资源走势需要人确认。快照仅反映最近一次上报。

## 需要人来做的后续
重启进程、调整限额、扩容、迁移负载都会改动环境，只作建议，需走审批或工单。
