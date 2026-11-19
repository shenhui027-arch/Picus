---
name: host-load-memory
description: "主机负载高、变卡或内存告警时，判断是 CPU、内存还是磁盘 IO 造成，并找出时间线索。"
metadata:
  category: "主机"
  description.en: "Investigate CPU, memory, and disk I/O when a host slows down, runs under high load, or raises a memory alert."
  description.zh-TW: "主機負載過高、反應變慢或出現記憶體告警時，調查 CPU、記憶體及磁碟 I/O。"
  picus-tools: "query_devices get_metric_capabilities query_promql query_logql query_incidents search_knowledge"
  title: "主机负载与内存压力"
  title.en: "Host load and memory pressure"
  title.zh-TW: "主機負載與記憶體壓力"
---
## 适用场景
主机 CPU 负载、内存使用率告警，或上面的服务整体变慢、出现 OOM。

## 步骤
1. 用 `query_devices` 按 `id` 或 `name` 取 `hostname`、`cpu_cores`、`memory_gb` 和 `latest_metrics`。
2. 用 `get_metric_capabilities(device="<设备 ID>")` 看主机指标的口径（node_exporter 还是 OTel hostmetrics）和这台设备的主机选择器（工具结果的 `selector`，下面记作 `<选择器>`，如 `instance="10.0.0.5:9100"`）。主机类指标不存在、或对不上这台设备时，照工具的结论如实写明，只能用心跳快照，并注明快照时间和在线状态。
3. CPU 构成：node_exporter 用 `sum by (mode) (rate(node_cpu_seconds_total{<选择器>}[5m]))`，OTel 用 `sum by (state) (rate(system_cpu_time_seconds_total{<选择器>}[5m]))`。结合 `idle`、`user`、`system`、`iowait` 与负载走势判断；负载看 `node_load5` 或 `system_cpu_load_average_5m`，和核数一起看。
4. 内存：node_exporter 用 `100 * (1 - node_memory_MemAvailable_bytes{<选择器>} / node_memory_MemTotal_bytes{<选择器>})`，换页看 `rate(node_vmstat_pswpin[5m])`、`rate(node_vmstat_pswpout[5m])`，内核 OOM 杀进程看 `increase(node_vmstat_oom_kill{<选择器>}[1h])`；OTel 用 `100 * sum(system_memory_usage_bytes{<选择器>,state="used"}) / sum(system_memory_usage_bytes{<选择器>,state=~"used|free|buffered|cached"})`，这一口径没有换页和 OOM 计数，要写明。
5. 磁盘读写：node_exporter 用 `rate(node_disk_io_time_seconds_total{<选择器>}[5m])`（接近 1 表示设备忙满）与 `rate(node_disk_read_bytes_total[5m])`、`rate(node_disk_written_bytes_total[5m])`；OTel 用 `sum by (device, direction) (rate(system_disk_io_bytes_total{<选择器>}[5m]))`。吞吐高本身不足以确认磁盘饱和，要结合 `iowait`。
6. 想知道是哪个进程占用：工具结果的 `binding.process` 给出了这台主机的进程选择器（`{label, value}`，写成 `<label>="<value>"`，下面记作 `<进程选择器>`）时，用 `topk(5, rate(namedprocess_namegroup_cpu_seconds_total{<进程选择器>}[5m]))` 与 `topk(5, namedprocess_namegroup_memory_bytes{<进程选择器>,memtype="resident"})` 找占用大的进程组。没有进程选择器时说明这台主机没有进程类指标。容器跑在这台主机上时转「容器资源与 OOM」技能。
7. 若已采集内核或应用日志，用 `query_logql` 加主机或服务选择器和 `|~ "(?i)out of memory|oom-kill"`，比较异常前后等长的 `start`、`end`。
8. 用 `query_incidents` 核对同期告警，用 `search_knowledge` 查已知问题。

## 判断依据
- `iowait` 高且磁盘忙碌度或读写变化与故障吻合，优先核实 I/O 瓶颈。
- 可用内存持续下降并伴随换页，或 `node_vmstat_oom_kill` 增加，说明内存不足；再用进程或容器的内存序列找占用方。
- 数据源里没有主机指标、或对不上这台设备时，按工具给出的原因写明，不推测资源走势。

## 需要人来做的后续
重启进程、调整限额、扩容、迁移负载都会改动环境，只作建议，需走审批或工单。
