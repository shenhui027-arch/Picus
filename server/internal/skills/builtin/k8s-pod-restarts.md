---
name: Kubernetes Pod 反复重启
description: "Pod 反复重启或处于 CrashLoopBackOff 时，查清重启次数、上次终止原因和崩溃前的日志。"
category: Kubernetes
tools: [query_promql, query_logql, query_devices, query_incidents, get_topology, search_knowledge]
---
## 适用场景
收到容器重启、CrashLoopBackOff 或 OOMKilled 相关告警，或某个服务的实例数忽高忽低。

## 步骤
1. 若接入了 kube-state-metrics，用 `query_promql` 看重启：`increase(kube_pod_container_status_restarts_total{namespace="<命名空间>"}[1h]) > 0`，找出重启最多的 Pod 与容器。
2. 看上次终止原因：`kube_pod_container_status_last_terminated_reason{namespace="<命名空间>",pod=~"<Pod 名前缀>.*"} == 1`，原因会是 OOMKilled、Error 等。
3. 若是 OOMKilled，对比用量与上限：`container_memory_working_set_bytes{namespace="<命名空间>",pod=~"<Pod 名前缀>.*"}` 和 `kube_pod_container_resource_limits{resource="memory",namespace="<命名空间>"}`。
4. 用 `query_logql` 看崩溃前的日志：`{service_name="<服务>"} | detected_level="error"`，关注最后几条错误和启动时的报错。
5. 没有 kube-state-metrics 时退而求其次：用 `count_over_time({service_name="<服务>"} |= "starting" [1h])` 数启动日志出现了几次，并用 `query_incidents` 看相关告警。
6. 用 `query_devices` 看所在节点，必要时查 `kube_node_status_condition{condition="MemoryPressure",status="true"}`。
7. 如果可用，用 `get_topology` 看它依赖的下游是否同时异常。

## 判断依据
- 终止原因 OOMKilled 且用量贴近上限：内存上限偏小或内存泄漏。
- 原因 Error 且日志有同一个异常：应用自身故障或依赖连不上。
- 多个 Pod 同时重启且在同一节点：节点问题。

## 需要人来做的后续
调大资源上限、回滚版本、驱逐或重建 Pod 都会改动环境，只作建议，需走审批或工单。
