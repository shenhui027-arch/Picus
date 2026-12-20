---
name: service-latency
description: "接口 P99 或平均延迟升高，尤其是每次调用固定多耗一段时间时，按接口、部署和实例比较延迟，核对父子 span、连接池等待、RTT 和重传，区分发送前等待、网络传输和下游执行。请求失败比例升高选 service-error-rate，异常集中在 MySQL 慢 SQL 或锁等待时选 mysql-slow-query。"
metadata:
  picus-alerts: "ServiceHighLatency, ServiceLatencyHigh, *HighRequestLatency, *RequestLatencyHigh, Dependency*HighLatency, Dependency*LatencyHigh"
  category: "服务"
  description.en: "For higher P99 or a fixed delay on each call, compare endpoints and instances. Use spans, pool waits, RTT and retransmits to separate pre-send, transport and execution. Use service-error-rate for more failures or mysql-slow-query for slow SQL or lock waits."
  description.zh-TW: "端點 P99 或平均延遲上升，尤其是每次呼叫固定多出一段時間時，依端點、部署及執行個體比較延遲，核對父子 span、連線池等待、RTT 和重傳，區分傳送前等待、網路傳輸和下游執行。請求失敗比率上升用 service-error-rate，異常集中在 MySQL 慢速 SQL 或鎖定等待時用 mysql-slow-query。"
  picus-tools: "get_service_overview get_metric_capabilities query_promql log_overview log_samples query_logql query_traces get_trace query_devices get_topology get_tcp_info"
  title: "接口延迟升高排查"
  title.en: "Rising endpoint latency"
  title.zh-TW: "端點延遲升高排查"
---
## 适用场景

服务 P99 或平均延迟升高、用户感觉变慢，但不一定伴随报错。根据现场可用数据选择下面的步骤。

## 先定位耗时，再决定是否补查

- 已知指标、标签和单位时，先查原始序列。用一次有界范围查询覆盖基线、本轮起点和最近采样，保留调用方和相关依赖的标签。仅在口径或部署不明时再发现指标。不要对已给出的耗时值猜测计数器后缀或套用直方图公式。
- 先读已有结果。仅在关键部分截断时用 `read_result` 补读。已有时段和粒度足以判断时，复用原引用，换起止时间写法、扩大回看范围或再查瞬时值不能提供独立验证。
- 固定附加延迟优先比对同一慢请求的发送前等待、收发区间和下游执行，再用独立的调用端与服务端指标核对增量。等待区间能解释增量且无矛盾时，区分已证实的等待位置和未证实的池耗尽原因，无需猜测一批池指标或遍查网络。
- 只补查能改变判断的证据。已知未采集的数据源不轮询。参数可修正、故障暂时性或出现新窗口、新实例、独立反证时，才有理由重查。

## 复发和共享依赖

按实际采样时间划分异常、恢复、复发。核对各调用方能否独立恢复，以及本轮慢请求是否经过共同依赖、耗时是否落在对应区间。上轮的先后顺序只能提出假设。

对齐本轮调用方起点、依赖最后正常样本、首个异常样本和采样间隔。末次采样早于复发是缺测，不能判断当前健康。先后差异在采样或时钟误差内时保留未定。若调用方异常后依赖仍有正常样本，后来的峰值只能作为可能的放大因素。

优先补查起点附近同一请求的父子耗时。若仍缺少区分假设所需的本轮请求级证据或独立验证，且没有其他异常线索，提交 `inconclusive`，写明与上轮不一致的信号、缺失的对象和时段。不要为补齐报告遍查其他数据源。

## 提交前

仅引用本次成功调用中支持判断的证据。失败调用即使有编号，也只在 `gaps` 描述缺口，不引用其编号。`refutation` 用一段字符串说明核查和反证，多项也不写成数组。若仅引用或字段类型被退回，按提示修正草稿，沿用已有观测。

## 步骤

按尚未解决的问题选用查询。

1. 需要服务概况时用 `get_service_overview(service=<服务>)` 取 `p99_seconds`、`rps`、`error_rate` 和 `instances`。按 `trace_metrics` 替换下面的字段与匹配器。同名服务按 `namespace`、`environment` 选定部署。直方图的 `duration_unit=ms` 时，把分位数除以 1000 再报秒数。
2. 用 `query_promql` 看 P99 秒数：`histogram_quantile(0.99, sum by (le) (rate(<span_duration>{<service_label>="<服务>",service_namespace="<命名空间>",deployment_environment="<环境>",<inbound_matcher>}[5m])))`。未设置的命名空间或环境用空值。需要按接口比较时，把 `sum by (le)` 改为 `sum by (le, span_name)`。
3. 用相同标签和窗口对 `<span_requests>` 做 `sum(rate(...[5m]))` 得到请求每秒 T；加 `<error_matcher>` 得到错误每秒 E。T 有正值时错误率为 E/T，E 无序列时按零错误处理。T 为 0 是无流量，T 无有效样本是无数据。无流量或缺直方图时不判断 P99，低流量时列出样本限制。
4. 用 `log_overview` 的 `start`、`end`、`baseline_start`、`baseline_end` 比较异常前后等长、有界的窗口，核对超时、重试和连接池模板。`service` 会扩展依赖，只看目标流时用已核实的 `selector`。用 `log_samples(ref=<sample_ref>)` 或 `query_logql` 取原文，关键字查询也传明确的 `start`、`end`。
5. 有日志 `trace_id` 时用 `get_trace(trace_id=<ID>)`。否则用 `query_traces` 按 `service`、故障窗口的 `start`、`end` 和 `min_duration_ms` 抽样。结果是命中阈值的近期样本，不能代表最慢的一批。按返回 ID 用 `get_trace` 核对父子 span、耗时和服务。链路详情的环境取自根 span，跨环境调用时不能据此认定慢的是哪个部署或实例；要定位实例，在已选定的命名空间和环境下按 `service_instance_id` 分组看第 2 步的 P99，该标签缺失时需要人确认。
6. 怀疑传输延迟时，先看预取的 `transport_check`，对比同端点故障前和故障期 RTT。缺少预取或脚本失败，且现场取样能区分假设时，可用 `get_tcp_info` 在已确认的调用端按 `remote` 或服务端按 `local_port` 查连接。当前快照不能替代故障期历史，未命中不能排除网络问题。
7. 用 `get_topology(node=<服务>)` 核对依赖和运行对象。已确认运行主机时，用 `get_metric_capabilities(device=<设备 ID>)` 拿主机口径与选择器，看 CPU 与内存；服务跑在容器或 Pod 里时，按「容器资源与 OOM」技能看 CPU 限流与内存上限。工具说明没有这类指标、或服务对不上主机时，照它的结论写明。

## 判断依据
- 下游 span 耗时占比较大时，先核对其延迟、网络或重试。请求量与 P99 同升时，再检查实例容量和限额。
- 只有个别实例慢时，核对该实例的资源与配置。未采集的证据注明需要人确认。
- 同窗同端点的 RTT 增量、独立探测或可隔离的传输区间支持网络归因时，`object` 写「调用方→下游」，引用对应观测。发送前等待能解释增量时，`object` 写调用方，引用等待区间；未核实的池容量、占用来源与传输状态写进 `gaps`。只确认下游执行以外存在增量时，用 `inconclusive` 并指出缺少哪个区间的证据。
- 增量随语句、数据量或并发变化，或下游内部指标同步变差时，不是固定附加延迟，按下游自身的问题查。
- 目标部署有足够样本且同口径 P99 处于基线时，只记录该部署在已覆盖窗口内未见延迟升高。

## 需要人来做的后续
扩容、重启、调整超时与连接池、回滚都会改动环境，只作建议，需走审批或工单。
