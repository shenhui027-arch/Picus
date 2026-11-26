---
name: container-resources
description: "容器或 Pod 出现 OOMKilled、退出码 137、CPU 限流，或内存逼近 cgroup 上限时，定位容器和异常时间，对照 container_oom_events_total、working set 与 CFS throttling 指标，核对限额、可写层和文件描述符。整机压力选 host-load-memory，判断挂载点多久写满选 disk-growth。"
metadata:
  picus-alerts: "ContainerCpuThrottled, ContainerMemoryNearLimit, ContainerOomKilled, PodLastTerminatedOomKilled, CPUThrottlingHigh, KubeContainerOOMKilled"
  category: "容器"
  description.en: "Check container or Pod OOMKilled, exit 137, CPU throttling, or cgroup memory pressure against OOM events, working set, CFS and limits. Check writable layers and file descriptors. Use host-load-memory for host pressure and disk-growth for filesystem forecasts."
  description.zh-TW: "容器或 Pod 出現 OOMKilled、結束代碼 137、CPU 限流，或記憶體逼近 cgroup 上限時，定位容器和異常時間，對照 container_oom_events_total、working set 與 CFS throttling 指標，核對限額、可寫層及檔案描述符。整台主機的壓力用 host-load-memory，預估掛載點何時寫滿用 disk-growth。"
  picus-tools: "get_metric_capabilities query_promql query_kube get_restarts query_devices log_overview query_incidents search_knowledge"
  title: "容器资源与 OOM"
  title.en: "Container resources and OOM"
  title.zh-TW: "容器資源與 OOM"
---
## 适用场景
容器或 Pod 退出码 137、OOMKilled、反复重启，服务变慢怀疑 CPU 被限流，或容器内存、可写层、文件描述符持续上涨。

## 步骤
1. 用 `get_metric_capabilities` 看容器、Pod、进程三类的状态和标签：容器名在 `labels.container`（cAdvisor 直接部署时常是 `name`，kubelet 时是 `container`），Pod 有 `namespace`、`pod`。给 `device` 参数时还会返回这台主机上容器的选择器。容器类为「没有」时，照工具结论写明「该环境的指标数据源里没有容器指标」，容器用 `get_restarts` 核对退出记录，Pod 用 `query_kube` 查容器终止状态和事件。
2. 定位对象：主机上的容器用 `get_metric_capabilities(device="<设备 ID>")` 结果里 `binding.container` 的选择器（写成 `<label>="<value>"`）加 `<容器名标签>="<容器名>"`；Pod 用 `namespace="<命名空间>",pod="<Pod>"`，再加 `container="<容器名>"` 和 `container!="POD"`，多集群且有 `cluster` 标签时一并加上。下面记作 `<对象>`。下面每条查询都带上 `<对象>` 并限定在故障窗口内，不要查全局。
3. OOM：`increase(container_oom_events_total{<对象>}[1h])` 大于 0 即确有 OOM；Pod 另看 `kube_pod_container_status_last_terminated_reason{namespace="<命名空间>",pod="<Pod>",container="<容器名>",reason="OOMKilled"}`，它只说明上一次终止的原因，要用 `query_kube` 里 `last_termination` 的时间核对是否落在本次窗口。`container_memory_failcnt` 上涨表示多次撞到内存上限。
4. 内存离上限多远：`container_memory_working_set_bytes{<对象>} / (container_spec_memory_limit_bytes{<对象>} > 0)`；Pod 也可除以 `kube_pod_container_resource_limits{resource="memory"}`（按 `namespace`、`pod`、`container` 配对）。上限为 0 表示未设上限，此时对照主机内存。
5. CPU 限流：`rate(container_cpu_cfs_throttled_periods_total{<对象>}[5m]) / rate(container_cpu_cfs_periods_total{<对象>}[5m])` 是被限流的周期占比，`rate(container_cpu_cfs_throttled_seconds_total{<对象>}[5m])` 是被限流的时长；与 `rate(container_cpu_usage_seconds_total{<对象>}[5m])` 和 CPU 上限对照。只有设了 CPU 上限、且采集开了这组指标的容器才有这组序列；查不到时写明「限流情况未知」，不要推断为没有限流。
6. 可写层：`container_fs_usage_bytes{<对象>}` 的走势，`deriv(...[1h])` 看增速；写入量看 `rate(container_fs_writes_bytes_total{<对象>}[5m])`。持久卷按实际挂载点核对余量，可写层指标只覆盖其报告的文件系统。
7. 文件描述符与进程数：`container_file_descriptors`、`container_processes`（cAdvisor 开启了相应采集时才有）；进程组层面看 `namedprocess_namegroup_worst_fd_ratio`（接近 1 即将耗尽）。
8. 把指标的时间点与 `get_restarts`、`query_kube(action=get, resource=pod, namespace, name)` 的终止原因、事件，以及 `log_overview` 的模板变化对齐；用 `query_incidents` 核对同期告警，用 `search_knowledge` 查已知问题。

## 判断依据
- `container_oom_events_total` 增加、或终止原因是 OOMKilled，即可确认 OOM；只有退出码 137 而没有这两项时，写明 OOM 待核实。
- 工作集长期贴近上限且 `failcnt` 上涨：上限偏小或内存泄漏，结合发布时间与工作集走势区分。
- 限流占比持续高于约 25% 且延迟同步上升：CPU 上限偏小或突发负载。
- 指标数据源里有容器指标但查不到这个容器时，说明是对象没有数据（可能已删除、名字不同或不在这台主机），不要说成环境没有采集。
- 已覆盖的目标容器在故障窗无 OOM 事件，且内存余量和限流正常时，只记录该容器未见资源限制异常。

## 需要人来做的后续
调整资源上限、修改副本数、重启或重建容器都会改动环境，只作建议，由人确认并走审批或工单。
