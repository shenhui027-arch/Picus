---
name: service-latency
description: "服务响应变慢或延迟告警时，区分发送前等待、传输和下游执行。"
metadata:
  category: "服务"
  description.en: "Investigate slow endpoints, dependencies, or instances, and distinguish pre-send waiting, transport, and server execution when latency increases by a fixed amount."
  description.zh-TW: "排查端點、下游或執行個體延遲，區分固定額外延遲來自傳送前等待、傳輸或下游執行。"
  picus-tools: "get_service_overview get_metric_capabilities query_promql log_overview log_samples query_logql query_traces get_trace query_devices get_topology"
  title: "接口延迟升高排查"
  title.en: "Rising endpoint latency"
  title.zh-TW: "端點延遲升高排查"
---
## 适用场景
服务 P99 或平均延迟升高、用户感觉变慢，但不一定伴随报错。

## 步骤
1. 用 `get_service_overview(service=<服务>)` 取 `p99_seconds`、`rps`、`error_rate` 和 `instances`。同名服务按 `namespace`、`environment` 选定部署。
2. 用 `query_promql` 看 P99 秒数：`histogram_quantile(0.99, sum by (le) (rate(traces_spanmetrics_latency_bucket{service="<服务>",service_namespace="<命名空间>",deployment_environment="<环境>",span_kind=~"SPAN_KIND_SERVER|SPAN_KIND_CONSUMER"}[5m])))`。未设置的命名空间或环境用空值。需要按接口比较时，把 `sum by (le)` 改为 `sum by (le, span_name)`。
3. 用相同标签和窗口对 `traces_spanmetrics_calls_total` 做 `sum(rate(...[5m]))` 得到请求每秒 T；加 `status_code="STATUS_CODE_ERROR"` 得到错误每秒 E。T 有正值时错误率为 E/T，E 无序列时按零错误处理。T 为 0 是无流量，T 无有效样本是无数据。无流量或缺直方图时不判断 P99，低流量时列出样本限制。
4. 用 `log_overview` 的 `start`、`end`、`baseline_start`、`baseline_end` 比较异常前后等长、有界的窗口，核对超时、重试和连接池模板。`service` 会扩展依赖，只看目标流时用已核实的 `selector`。用 `log_samples(ref=<sample_ref>)` 或 `query_logql` 取原文，关键字查询也传明确的 `start`、`end`。
5. 有日志 `trace_id` 时用 `get_trace(trace_id=<ID>)`。否则用 `query_traces` 按 `service`、故障窗口的 `start`、`end` 和 `min_duration_ms` 抽样。结果是命中阈值的近期样本，不能代表最慢的一批。按返回 ID 用 `get_trace` 核对父子 span、耗时和服务。链路详情的环境取自根 span，跨环境调用时不能据此认定慢的是哪个部署或实例；要定位实例，在已选定的命名空间和环境下按 `service_instance_id` 分组看第 2 步的 P99，该标签缺失时需要人确认。
6. 同一下游的多种请求比基线固定多一段耗时，或增量随往返次数成倍增长时，先核对下游已测执行时间，再取能区分发送前等待和传输的证据。
   - 故障仍在时，先确定调用进程的网络命名空间，用 `get_tcp_info(host=<调用端>, remote=<实际远端 IP:端口>)` 取样。`matched=0`、调用端是 Edge 看不到的容器或 Pod，或远端是 VIP、代理、NAT 前地址时，沿已核实的映射找代理各段和实际服务端，用 `get_tcp_info(host=<该段服务端>, local_port=<实际监听端口>)` 取样。代理入口与代理到后端是两条连接，要分别核对。用双方地址和端口核对 `same_remote_port_candidates` 和 `rtt_outlier`，能对齐实际连接才归因，无法对齐则保留为线索。比较同窗 RTT 与该连接的最小 RTT 或历史基线，注明对照口径；主机总重传或其他远端只能作旁证。恢复后的快照只说明采样当时。
   - 用同一故障窗的 `query_traces` 找慢样本，再用 `get_trace` 对齐同一调用的父子 span，先看获取连接、排队、限流等区间是否在发送之前，以及等待量级能否解释增量。可用同端点的实际池等待时长作旁证。链路只有总耗时，或跨端打点和时钟不足以拆分传输时，保留缺口。已有分段证据能解释增量时，可直接引用它结案。
7. 用 `get_topology(node=<服务>)` 核对依赖和运行对象。已确认运行主机时，用 `get_metric_capabilities(device=<设备 ID>)` 拿主机口径与选择器，看 CPU 与内存；服务跑在容器或 Pod 里时，按「容器资源与 OOM」技能看 CPU 限流与内存上限。工具说明没有这类指标、或服务对不上主机时，照它的结论写明。

## 判断依据
- 下游 span 耗时占比较大时，先核对其延迟、网络或重试。请求量与 P99 同升时，再检查实例容量和限额。
- 只有个别实例慢时，核对该实例的资源与配置。未采集的证据注明需要人确认。
- 同窗同端点的 RTT 增量、独立探测或可隔离的传输区间支持网络归因时，`object` 写「调用方→下游」，引用对应观测。发送前等待能解释增量时，`object` 写调用方，引用等待区间；未核实的池容量、占用来源与传输状态写进 `gaps`。只确认下游执行以外存在增量时，用 `inconclusive` 并指出缺少哪个区间的证据。
- 增量随语句、数据量或并发变化，或下游内部指标同步变差时，不是固定附加延迟，按下游自身的问题查。
- 目标部署有足够样本且同口径 P99 处于基线时，只记录该部署在已覆盖窗口内未见延迟升高。

## 需要人来做的后续
扩容、重启、调整超时与连接池、回滚都会改动环境，只作建议，需走审批或工单。
