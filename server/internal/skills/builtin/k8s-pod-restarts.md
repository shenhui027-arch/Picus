---
name: Kubernetes Pod 反复重启
description: "Pod 反复重启或处于 CrashLoopBackOff 时，查清重启次数、容器上次终止的原因和退出码、崩溃前的日志与相关事件。"
category: Kubernetes
tools: [query_kube, query_promql, log_overview, log_samples, query_logql, query_incidents, query_devices, get_topology, search_knowledge]
---
## 适用场景
收到容器重启、CrashLoopBackOff、OOMKilled 相关告警，Pod 的重启次数持续增加，或某个服务的实例数忽高忽低。

## 步骤
1. 用 `query_kube` 找到重启的 Pod：`action=list, resource=pods, health=unhealthy`（已知命名空间时加 `namespace`），按重启次数和状态挑出目标；集群不止一个时先用 `action=clusters` 确认集群名，并留意连接状态是否正常。
2. 看容器状态：`action=get, resource=pod, namespace, name`，重点看每个容器的 state、reason、exit_code、restarts，以及 last_termination 里上一次终止的原因、退出码和时间；同时看 Pod 所在节点与所属工作负载。
3. 看崩溃前的日志：`action=logs, previous=true`（多个容器时给 `container`），当前这次运行往往还没有输出；需要对照时再读一次不带 previous 的日志。
4. 看事件：`get pod` 返回的事件，必要时用 `action=list, resource=events, type=Warning, q=<Pod 名>`，找探针失败（Liveness/Readiness probe failed）、OOM、镜像拉取失败（Failed/BackOff pulling image）、调度失败（FailedScheduling）、节点压力等。
5. 若是 OOMKilled 或怀疑资源触顶，用 `query_promql` 对比内存与 CPU 用量和上限：`container_memory_working_set_bytes{namespace="<命名空间>",pod=~"<Pod 名前缀>.*"}`、`kube_pod_container_resource_limits{resource="memory",namespace="<命名空间>"}`；没有这些指标时如实说明。
6. 多个 Pod 在同一个节点上一起重启时，用 `get node` 看节点的压力状态和事件。
7. 用 `get_topology` 看它依赖的下游（数据库、缓存、其他服务）是否同时异常；也可用 `log_overview` 按服务看报错日志里新出现和突增的模板（原文用 `log_samples`，按关键字查用 `query_logql`），`query_incidents` 看相关告警。

## 判断依据
- last_termination 原因是 OOMKilled、退出码 137：内存上限偏小或内存泄漏，对照用量是否贴近上限。
- 退出码 1 或其他非零，且日志里有同一个异常：应用自身故障；日志里是连接被拒绝、超时：启动依赖（数据库、配置中心、其他服务）不可用。
- 事件里反复出现 Liveness probe failed，而容器本身没有报错：探针配置不合理（路径、端口、超时、启动慢于 initialDelay）。
- 日志一启动就报配置缺失、参数错误或文件找不到：配置错误，常见于刚发布或改过配置之后。
- 状态是 ImagePullBackOff / ErrImagePull：镜像名、标签或仓库凭据有问题，这时不会有崩溃日志。
- 同一节点上的多个 Pod 一起重启，或节点有 MemoryPressure、DiskPressure：节点问题。

## 需要人来做的后续
`query_kube` 只读，不返回 Secret 与环境变量。调大资源上限、修改探针或配置、回滚版本、删除或重建 Pod 都会改动集群，只作建议，由人确认并走审批或工单；结论里要引用上面查到的状态、退出码、日志行和事件，查不到的部分如实说明。
