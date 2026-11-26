---
name: host-load-memory
description: "整台主机 CPU 饱和、负载高、服务普遍变慢或发生内核 OOM 时，按 CPU 模式、node_load5、MemAvailable、swap、iowait 和磁盘忙碌度区分算力、内存与 I/O 压力，用进程或容器指标核对占用者。单容器限额选 container-resources，挂载点剩余空间下降选 disk-growth。"
metadata:
  picus-alerts: "HostHighCpu*, HostHighLoad, HostHighMemoryUsage, HostMemoryGrowingSteadily, HostOutOfMemory, HostMemoryUnderMemoryPressure, HostOomKillDetected"
  category: "主机"
  description.en: "Investigate host-wide CPU saturation, high load, memory pressure or kernel OOM. Compare CPU modes, load, MemAvailable, swap and iowait with process or container use. Use container-resources for per-container limits and disk-growth for shrinking mount space."
  description.zh-TW: "整台主機 CPU 滿載、負載高、服務普遍變慢或發生核心 OOM 時，依 CPU 模式、node_load5、MemAvailable、swap、iowait 和磁碟忙碌度區分運算、記憶體與 I/O 壓力，用行程或容器指標核對資源占用者。單一容器的限額用 container-resources，掛載點剩餘空間下降用 disk-growth。"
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
6. 找占用者（CPU 或内存打满时必做）。优先找进程或容器级的实际资源观测：
   - 进程：工具结果的 `binding.process` 给出了这台主机的进程选择器（`{label, value}`，写成 `<label>="<value>"`，下面记作 `<进程选择器>`）时，用 `topk(5, rate(namedprocess_namegroup_cpu_seconds_total{<进程选择器>}[5m]))` 与 `topk(5, namedprocess_namegroup_memory_bytes{<进程选择器>,memtype="resident"})` 找占用大的进程组。
   - 容器：`binding.container` 给出了这台主机的容器选择器时，用 `topk(5, sum by (<容器名标签>) (rate(container_cpu_usage_seconds_total{<容器选择器>}[5m])))` 和 `container_memory_working_set_bytes` 找占用大的容器（容器名标签见工具结果，常是 `name` 或 `container`）；Pod、限流和内存上限按「容器资源与 OOM」技能查。
   - 取异常起点前后各一段看：占用者要在主机 CPU 突升的同一时刻一起上升，而且量级能解释主机的增量。
   - 两类指标都缺时，用户态 CPU 持续打满可建议按审批运行诊断采集（diag.collect），用进程排行定位待核对的 PID。排行的 CPU% 是进程生命周期平均值。由有权限的人在故障持续时做短间隔按 PID 的 CPU 采样，核对同一 PID 的启动时间和 cgroup，映射到进程、容器或 Pod，比较其占用与主机增量。已恢复时找故障窗内保存的进程采样或可归因的运行时日志。拓扑里的 runs_on 可缩小排查范围。
7. 对照基线核对嫌疑：怀疑某个负载（压测、批处理、备份、某个服务的请求量）时，找它在故障前也在跑的一段时间，用同一个表达式看那时主机有没有同样打满。
8. 若已采集内核或应用日志，用 `query_logql` 加主机或服务选择器和 `|~ "(?i)out of memory|oom-kill"`，比较异常前后等长的 `start`、`end`。
9. 用 `query_incidents` 核对同期告警，用 `search_knowledge` 查已知问题。

## 判断依据
- `iowait` 高且磁盘忙碌度或读写变化与故障吻合，优先核实 I/O 瓶颈。
- 可用内存持续下降并伴随换页，或 `node_vmstat_oom_kill` 增加，说明内存不足；再用进程或容器的内存序列找占用方。
- 进程或容器的故障窗观测与主机异常在时间和量级上对齐时，根因对象写占用者。资源已经打满但占用者未证实时，`object` 写主机，`gaps` 写待核实的负载和缺失的进程或容器观测。先用同强度的历史负载核对 CPU，再判断压测、发布或请求量变化与本次异常的关系。
- 依据和结论冲突时降级：对照基线里同样的负载、任务或请求量并没有造成同样的打满，它就解释不了这次，只能写成候选或缺口，不能写成根因。请求量与基线相当时，打满不是流量变大造成的，要找这段时间里哪个负载自身的行为变了（版本、配置、开关、任务内容）。
- 数据源里没有主机指标、或对不上这台设备时，按工具给出的原因写明，不推测资源走势。
- 观测窗口内 CPU 有余量且可用内存稳定、无新增 OOM 时，只记录已覆盖主机未见 CPU 或内存压力。

## 需要人来做的后续
重启进程、调整限额、扩容、迁移负载都会改动环境，只作建议，需走审批或工单。
