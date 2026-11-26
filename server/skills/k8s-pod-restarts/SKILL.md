---
name: k8s-pod-restarts
description: "Kubernetes Pod 出现 CrashLoopBackOff、重启次数上涨或实例数反复波动时，按集群、命名空间、Pod 和容器核对 last_termination、退出码、previous 日志及 Warning 事件，区分应用启动、探针、镜像或节点压力。检查 OOM、CPU 限流和限额证据时加载 container-resources。"
metadata:
  picus-alerts: "PodRestartingRepeatedly, PodNotRunning, KubePodCrashLooping, KubePodNotReady"
  category: "Kubernetes"
  description.en: "For CrashLoopBackOff or rising Kubernetes Pod restarts, check last_termination, exit codes, previous logs and Warning events for app startup, probes, image pulls and node pressure. Use container-resources for OOM and CPU or memory limit evidence."
  description.zh-TW: "Kubernetes Pod 出現 CrashLoopBackOff、重新啟動次數上升或執行個體數反覆波動時，依叢集、命名空間、Pod 和容器核對 last_termination、結束代碼、previous 日誌和 Warning 事件，區分應用程式啟動、探查、映像或節點壓力。核對 OOM、CPU 限流及限額時載入 container-resources。"
  picus-tools: "get_restarts query_kube get_metric_capabilities query_promql log_overview log_samples query_logql query_incidents get_topology"
  title: "Kubernetes Pod 反复重启"
  title.en: "Kubernetes Pod restarts"
  title.zh-TW: "Kubernetes Pod 反覆重新啟動"
---
## 适用场景
收到容器重启、CrashLoopBackOff、OOMKilled 相关告警，Pod 的重启次数持续增加，或某个服务的实例数忽高忽低。

## 步骤
1. 用 `get_restarts` 按 `name` 和故障窗口的 `start`、`end` 查重启记录，查看 `items` 中 Pod 容器的记录和 `coverage`。也可用 `query_kube(action=overview)` 的 `restarting` 定位，包括已重新就绪的 Pod。集群不明时用 `query_kube(action=clusters)` 确认名称和连接状态。覆盖不足或 Pod 已删除时，写明哪些信息需要人确认。
2. 用 `query_kube(action=get, resource=pod, namespace, name)` 查状态。需要时加 `cluster`。核对每个容器的 `state`、`reason`、`exit_code`、`restarts` 和 `last_termination` 的原因、退出码及时间，同看节点与所属工作负载。
3. 先看 Pod 详情里的事件，必要时用 `query_kube(action=list, resource=events, namespace, type=Warning, q=<Pod 名>)` 查探针、镜像拉取、调度和节点压力记录。
4. 有权限时用 `query_kube(action=logs, namespace, name, container, previous=true, tail=100)` 读上次运行的日志尾部。viewer 改用上一步的容器状态、上次终止原因和事件。日志缺失时注明需要人确认，也可核对已经送入 Loki 的日志。
5. 用 `get_metric_capabilities` 看 Pod 与容器类指标在不在。在的话按「容器资源与 OOM」技能取证：`increase(container_oom_events_total{namespace="<命名空间>",pod="<Pod>"}[1h])` 与 `kube_pod_container_status_last_terminated_reason{namespace="<命名空间>",pod="<Pod>",reason="OOMKilled"}`（再用上一步 `last_termination` 的时间确认这次 OOM 落在故障窗口内）确认 OOM，`container_memory_working_set_bytes` 对 `kube_pod_container_resource_limits{resource="memory"}` 看离上限多远，CPU 限流看 `container_cpu_cfs_throttled_periods_total` 对 `container_cpu_cfs_periods_total`；都按相同的 `namespace`、`pod`、`container` 配对，多集群时加上 `cluster`。工具说明没有这类指标时如实写明，只用上面的状态和事件判断。
6. 同一节点的多个 Pod 一起重启时，用 `query_kube(action=get, resource=node, name=<节点名>)` 看节点压力和事件。
7. 已知具体服务时，用 `get_topology(node=<服务>)` 查依赖。用 `log_overview` 比较异常前后等长且有界的 `start`、`end`、`baseline_start`、`baseline_end`，用 `log_samples(ref=<sample_ref>)` 或 `query_logql` 查原文。按关键字查也传明确的 `start`、`end`。用 `query_incidents` 核对同期告警。

## 判断依据
- `last_termination.reason=OOMKilled` 或明确的 `oom-kill` 记录可以支持 OOM。只有退出码 137 时，可能是 OOM，原因待核实，结合事件和内存用量判断。
- 退出码 1 或其他非零，且日志里有同一个异常：应用自身故障；日志里是连接被拒绝、超时：启动依赖（数据库、配置中心、其他服务）不可用。
- 反复出现 Liveness 或 Startup probe failed，且随后有 Killing 事件时，可确认探针触发重启。再区分探针设置与应用无响应。Readiness 失败影响就绪状态。
- 日志一启动就报配置缺失、参数错误或文件找不到：配置错误，常见于刚发布或改过配置之后。
- ImagePullBackOff 或 ErrImagePull 时，用拉取事件区分镜像名、标签、仓库凭据和网络问题。
- 同一节点上的多个 Pod 一起重启，或节点有 MemoryPressure、DiskPressure：节点问题。
- 状态和事件覆盖故障窗，目标容器无新增重启且持续就绪时，只记录该 Pod 在窗口内未见重启异常。

## 需要人来做的后续
`query_kube` 只读，不返回 Secret 与环境变量。调大资源上限、修改探针或配置、回滚版本、删除或重建 Pod 都会改动集群，只作建议，由人确认并走审批或工单；结论里要引用上面查到的状态、退出码、日志行和事件，查不到的部分如实说明。
