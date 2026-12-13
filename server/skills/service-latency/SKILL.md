---
name: service-latency
description: "接口 P99 或平均延迟升高，尤其是每次调用固定多耗一段时间时，按接口、部署和实例比较延迟，核对父子 span、连接池等待、RTT 和重传，区分发送前等待、网络传输和下游执行。请求失败比例升高选 service-error-rate，异常集中在 MySQL 慢 SQL 或锁等待时选 mysql-slow-query。"
metadata:
  picus-alerts: "ServiceHighLatency, ServiceLatencyHigh, *HighRequestLatency, *RequestLatencyHigh, Dependency*HighLatency, Dependency*LatencyHigh"
  category: "服务"
  description.en: "For higher P99 or a fixed delay on each call, compare endpoints and instances. Use spans, pool waits, RTT and retransmits to separate pre-send, transport and execution. Use service-error-rate for more failures or mysql-slow-query for slow SQL or lock waits."
  description.zh-TW: "端點 P99 或平均延遲上升，尤其是每次呼叫固定多出一段時間時，依端點、部署及執行個體比較延遲，核對父子 span、連線池等待、RTT 和重傳，區分傳送前等待、網路傳輸和下游執行。請求失敗比率上升用 service-error-rate，異常集中在 MySQL 慢速 SQL 或鎖定等待時用 mysql-slow-query。"
  picus-tools: "get_service_overview get_metric_capabilities query_promql log_overview log_samples query_logql query_traces get_trace query_devices get_topology"
  title: "接口延迟升高排查"
  title.en: "Rising endpoint latency"
  title.zh-TW: "端點延遲升高排查"
---
## 适用场景

服务 P99 或平均延迟升高、用户感觉变慢，但不一定伴随报错。根据现场可用数据选择下面的步骤。

## 先选能区分假设的证据

- 先核对已有结果和站点说明。已有明确的指标、标签和单位时，优先用一次范围查询对齐调用方和相关依赖，覆盖异常前、本轮起点和最近采样。只有需要确定缺失的字段或部署时再发现指标。
- 有固定耗时差时，优先定位一条慢请求，比对父子跨度、连接池等待和下游执行。若能区分等待发生的位置，用另一类独立信号验证，不用相同口径反复查询。
- 复用已返回的数据及引用。若结果被截断，只读取未见的关键部分。站点明确未采集的数据源无需轮询。失败后只在能够修正参数、处理暂时异常或取得独立反证时重试。对新窗口、新实例或矛盾信号保留必要的补查。
- 提交前检查本轮时间、支持与反对证据、引用和仍缺少的验证。若剩余假设只能靠未采集的数据区分，说明具体缺口和下一项核查，停止扩展无关查询。

## 先划分故障轮次

以本轮告警开始时间为界，分别列出异常、恢复和再次异常的时间。上轮的异常先后顺序只能提出假设，不能替本轮确认根因。核对共同依赖的各调用方是否独立恢复、本轮慢请求是否实际经过该依赖、耗时是否落在对应调用区间。

逐条核对序列的实际采样时间。查询窗口覆盖本轮，不代表每条序列都有本轮样本。若最后一次采样早于复发，明确写出缺口，不能用最后一个值判断当前健康状况。若依赖的首个异常样本晚于调用方异常，先检查采样粒度和时钟偏差，再核对同一请求的分段耗时。区分故障起因与后续放大因素，不能仅凭后来的峰值解释更早的异常。

若本轮只有调用方复发，下游观测正常或缺失，把与上轮不一致的信号列为反证，区分“采样正常”和“没有采样”。缺少本轮请求级证据或独立验证时，提交 `inconclusive`，说明还需要哪段链路或哪项分解。即使能解释上轮，也不能用上轮的根因替代本轮结论。

## 依赖峰值晚于调用方时

先用已有引用对齐调用方起点、依赖最后一个正常样本、首个异常样本和采样间隔。若两段时间在采样误差内重叠，保留先后未定。若依赖在调用方异常后仍有正常采样，后来的峰值只能作为可能的放大因素。没有采样时保留缺口。

接下来只补能改变判断的证据。优先查看起点附近同一请求的父子耗时，已有结果能回答时直接引用。若缺少该时段的链路或实例分解，且没有独立信号指向其他原因，提交 `inconclusive`，给出需补采的对象和时段。不要为填满报告依次遍历所有数据源。出现独立的部署、重启、资源或链路异常证据时，再沿对应方向核实。

## 步骤
1. 需要服务概况时用 `get_service_overview(service=<服务>)` 取 `p99_seconds`、`rps`、`error_rate` 和 `instances`。按 `trace_metrics` 替换下面的字段与匹配器。同名服务按 `namespace`、`environment` 选定部署。直方图的 `duration_unit=ms` 时，把分位数除以 1000 再报秒数。
2. 用 `query_promql` 看 P99 秒数：`histogram_quantile(0.99, sum by (le) (rate(<span_duration>{<service_label>="<服务>",service_namespace="<命名空间>",deployment_environment="<环境>",<inbound_matcher>}[5m])))`。未设置的命名空间或环境用空值。需要按接口比较时，把 `sum by (le)` 改为 `sum by (le, span_name)`。
3. 用相同标签和窗口对 `<span_requests>` 做 `sum(rate(...[5m]))` 得到请求每秒 T；加 `<error_matcher>` 得到错误每秒 E。T 有正值时错误率为 E/T，E 无序列时按零错误处理。T 为 0 是无流量，T 无有效样本是无数据。无流量或缺直方图时不判断 P99，低流量时列出样本限制。
4. 用 `log_overview` 的 `start`、`end`、`baseline_start`、`baseline_end` 比较异常前后等长、有界的窗口，核对超时、重试和连接池模板。`service` 会扩展依赖，只看目标流时用已核实的 `selector`。用 `log_samples(ref=<sample_ref>)` 或 `query_logql` 取原文，关键字查询也传明确的 `start`、`end`。
5. 有日志 `trace_id` 时用 `get_trace(trace_id=<ID>)`。否则用 `query_traces` 按 `service`、故障窗口的 `start`、`end` 和 `min_duration_ms` 抽样。结果是命中阈值的近期样本，不能代表最慢的一批。按返回 ID 用 `get_trace` 核对父子 span、耗时和服务。链路详情的环境取自根 span，跨环境调用时不能据此认定慢的是哪个部署或实例；要定位实例，在已选定的命名空间和环境下按 `service_instance_id` 分组看第 2 步的 P99，该标签缺失时需要人确认。
6. 查看调查开场自动预取的传输检查结论，核对目标端点的故障前基线、故障期 RTT、偏离时长及数据缺口。技能自带的 `transport_check` 提供当场 RTT、连接最小 RTT、重传增量和同机其他连接旁证。
7. 用 `get_topology(node=<服务>)` 核对依赖和运行对象。已确认运行主机时，用 `get_metric_capabilities(device=<设备 ID>)` 拿主机口径与选择器，看 CPU 与内存；服务跑在容器或 Pod 里时，按「容器资源与 OOM」技能看 CPU 限流与内存上限。工具说明没有这类指标、或服务对不上主机时，照它的结论写明。

## 判断依据
- 下游 span 耗时占比较大时，先核对其延迟、网络或重试。请求量与 P99 同升时，再检查实例容量和限额。
- 只有个别实例慢时，核对该实例的资源与配置。未采集的证据注明需要人确认。
- 同窗同端点的 RTT 增量、独立探测或可隔离的传输区间支持网络归因时，`object` 写「调用方→下游」，引用对应观测。发送前等待能解释增量时，`object` 写调用方，引用等待区间；未核实的池容量、占用来源与传输状态写进 `gaps`。只确认下游执行以外存在增量时，用 `inconclusive` 并指出缺少哪个区间的证据。
- 增量随语句、数据量或并发变化，或下游内部指标同步变差时，不是固定附加延迟，按下游自身的问题查。
- 目标部署有足够样本且同口径 P99 处于基线时，只记录该部署在已覆盖窗口内未见延迟升高。

## 需要人来做的后续
扩容、重启、调整超时与连接池、回滚都会改动环境，只作建议，需走审批或工单。
