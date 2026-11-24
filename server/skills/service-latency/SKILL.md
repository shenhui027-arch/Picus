---
name: service-latency
description: "服务响应变慢时，找出是哪个接口、哪个下游或哪台实例拖慢了延迟；调用某个下游的每次请求都固定多出同一段时间时，判断是不是客户端到下游之间的网络或代理路径。"
metadata:
  category: "服务"
  description.en: "Find the endpoints, downstream dependencies, or instances contributing to slower service responses, and tell when a fixed delay added to every call to one downstream points at the network or proxy path between them."
  description.zh-TW: "服務回應變慢時，找出涉及的端點、下游服務或執行個體；呼叫某個下游的每次請求都固定多出同一段時間時，判斷是否為用戶端到下游之間的網路或代理路徑。"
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
6. 看下游调用的耗时形态：在 `get_trace` 里比较同一下游（数据库、缓存、消息队列、HTTP 服务）的客户端 span。每次调用都比平时多出几乎相同的一段时间（不随语句、数据量变化，或按往返次数成整数倍，例如要两次往返的写操作约是读操作的两倍），就是「固定附加延迟」。这时查下游自身：执行时间、慢查询、锁等待、活跃线程、所在主机资源，按对应组件的技能查。再查两端主机的网络：node_exporter 有 `rate(node_netstat_Tcp_RetransSegs{<选择器>}[5m])`、`rate(node_network_receive_errs_total{<选择器>}[5m])`、`rate(node_network_receive_drop_total{<选择器>}[5m])` 与收发字节；选择器用 `get_metric_capabilities(device=<设备 ID>)` 给出的。
7. 用 `get_topology(node=<服务>)` 核对依赖和运行对象。已确认运行主机时，用 `get_metric_capabilities(device=<设备 ID>)` 拿主机口径与选择器，看 CPU 与内存；服务跑在容器或 Pod 里时，按「容器资源与 OOM」技能看 CPU 限流与内存上限。工具说明没有这类指标、或服务对不上主机时，照它的结论写明。

## 判断依据
- 下游 span 耗时占比较大时，先核对其延迟、网络或重试。请求量与 P99 同升时，再检查实例容量和限额。
- 只有个别实例慢时，核对该实例的资源与配置。未采集的证据注明需要人确认。
- 固定附加延迟加上下游内部正常（执行时间、锁、慢查询、资源都没变）时，延迟加在客户端到下游之间的路径上：网络延迟或丢包重传、限速、代理或负载均衡、连接池中间件、DNS 解析。根因写这条路径（客户端→下游），依据写两条：每次调用的固定增量（链路的引用号）和下游内部正常（指标的引用号）。重传、丢包或错误计数同时上升时一起写进依据；网络指标查不到时，按「固定附加延迟加下游内部正常」推断，在根因里写明是推断，在 gaps 里写缺少往返时延或网络数据。客户端连接取得、重试及 DNS 也可增加固定耗时。缺少分段耗时或网络证据时，只归到调用路径，具体环节待确认。
- 增量随语句、数据量或并发变化，或下游内部指标同步变差时，不是固定附加延迟，按下游自身的问题查。
- 目标部署有足够样本且同口径 P99 处于基线时，只记录该部署在已覆盖窗口内未见延迟升高。

## 需要人来做的后续
扩容、重启、调整超时与连接池、回滚都会改动环境，只作建议，需走审批或工单。
