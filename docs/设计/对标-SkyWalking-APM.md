# 对标 Apache SkyWalking：APM 能力差距

调研日期 2026-11-24。只借鉴思路，不拷贝代码；Picus 保持自研，定位是复用用户已有的 Prometheus、Loki、Tempo，不做自有探针，eBPF 只接入用户已部署的 OBI / Beyla。

SkyWalking 最新稳定版：OAP 11.1.0（2026-11-06）、Java Agent 9.8.0、Rover 0.7.0（[下载页](https://skywalking.apache.org/downloads/)）。只看 APM 这条线，不展开它的其它模块。

## 1. SkyWalking APM 能力摘要（来源均为官方文档）

| 方面 | SkyWalking 做法 | 来源 |
|---|---|---|
| 接入 | 自有语言 Agent（Java、Go、Python、Node.js、PHP、C# 等）、Service Mesh 探针、Zipkin v1/v2、OTLP（gRPC 11800、HTTP 12800）、eBPF Rover | [概览](https://skywalking.apache.org/docs/main/latest/en/concepts-and-designs/overview/)、[探针](https://skywalking.apache.org/docs/main/latest/en/concepts-and-designs/probe-introduction/)、[OTLP](https://skywalking.apache.org/docs/main/latest/en/setup/backend/otlp-trace/) |
| 链路与采样 | OAP 端按 1/10000 精度按比例采样；错误段强制保留（`forceSampleErrorSegment`）；慢段按阈值保留；OTLP 另有头部采样与每秒 span 上限；BanyanDB 支持存储后尾部采样 | [采样](https://skywalking.apache.org/docs/main/latest/en/setup/backend/trace-sampling/) |
| 传播 | 自有 sw8 头，另支持 W3C；异步与 MQ 由 Agent 插件透传上下文（此点官方文档页未展开，按其 Agent 文档的通行说明） | 同上 |
| 拓扑 | 服务、实例、端点三级依赖图，另有进程拓扑；数据库、MQ 作为虚拟服务（VIRTUAL_DATABASE、VIRTUAL_MQ）；服务层级（Service Hierarchy）把同一逻辑服务在 K8s、Mesh、通用层之间对应起来 | [查询协议](https://skywalking.apache.org/docs/main/latest/en/api/query-protocol/)、[服务层级](https://skywalking.apache.org/docs/main/latest/en/concepts-and-designs/service-hierarchy/) |
| 指标 | OAL 内置：服务 / 实例 / 端点三级的 `resp_time`、`cpm`、`apdex`、`percentile`（P50 到 P99）、`heatmap`、`sla`（成功率）、`calls`、`abnormal` 等；MQE 做查询、排序和 TopN | [OAL](https://skywalking.apache.org/docs/main/latest/en/concepts-and-designs/oal/) |
| 性能剖析 | Trace Profiling（针对慢端点，周期抓线程栈，按代码行归因）；eBPF On-CPU / Off-CPU / 网络剖析；Java async-profiler（CPU、ALLOC、LOCK、WALL）；Go pprof；持续剖析（仅 eBPF，需 Rover） | [Trace Profiling](https://skywalking.apache.org/docs/main/latest/en/setup/backend/backend-trace-profiling/)、[eBPF Profiling](https://skywalking.apache.org/docs/main/latest/en/setup/backend/backend-ebpf-profiling/)、[Horizon UI 剖析](https://skywalking.apache.org/docs/skywalking-horizon-ui/latest/operate/profiling/) |
| eBPF | Rover：K8s 网络访问日志、TCP / HTTP 指标、网络剖析、On/Off-CPU 火焰图 | [Rover](https://skywalking.apache.org/docs/skywalking-rover/latest/readme/) |
| 告警 | 规则用 MQE 表达式，覆盖服务、实例、端点及三种关系；周期内累计条件（如 10 分钟内 3 分钟满足）；静默期、恢复观察期；状态机 NORMAL、FIRING、SILENCED_FIRING、OBSERVING_RECOVERY、RECOVERED；10.2 起可与历史预测基线比较；Webhook、Slack、钉钉、飞书、企微、PagerDuty 等 | [告警](https://skywalking.apache.org/docs/main/latest/en/setup/backend/backend-alarm/) |
| 分析语言 | OAL（指标）、MAL（meter 指标）、LAL（日志解析、抽取 trace_id、采样、由日志生成指标）、TAL（OTLP span 分析） | [LAL](https://skywalking.apache.org/docs/main/latest/en/concepts-and-designs/lal/) |
| 日志关联 | Agent 自动把日志绑到 trace 上下文；LAL 可从文本抽取 trace_id；界面可从链路跳日志 | 概览、LAL |
| 存储与规模 | Elasticsearch / OpenSearch（官方称大规模生产推荐）、BanyanDB（新用户默认方向）、MySQL / TiDB；H2 已在 2025 年移除 | [存储公告](https://skywalking.apache.org/events/remove-jdbc-as-storage/)、[ES 存储](https://skywalking.apache.org/docs/main/v11.0.0/en/setup/backend/storages/elasticsearch/) |

## 2. Picus 现状依据

- 服务监控：`server/internal/telemetry/services.go` 用 Tempo metrics-generator 的 `traces_spanmetrics_calls_total`、`traces_spanmetrics_latency_bucket` 与服务图指标，取每个服务的请求量、错误率、P99、趋势、实例数、上下游依赖。页面 `web/src/pages/telemetry/ServicesPage.tsx`、服务详情见 `docs/使用手册.md` 的「服务监控」一节。
- 调用链：`server/internal/telemetry/tempo.go` 的 `buildTraceQL`、`traceSearch`、`traceByID`；搜索条件只有服务、状态、最小耗时；前端 `TracesPage.tsx`、`TraceWaterfall.tsx`、`TraceDetail.tsx`（瀑布、跳日志、跳 Grafana）。
- 拓扑：调用链服务图、Edge、SNMP、Kubernetes 四类来源，调用链视图与部署视图，影响面（`docs/蓝图.md` 第 5、8 节，`web/src/pages/topology`，`server/internal/topology/tracejoin.go`）。
- 日志：Loki 日志里带 `trace_id` 标签（`server/internal/telemetry/logs_traces_test.go`）。
- eBPF：仓库里没有 OBI / Beyla 的专门代码，只靠 Tempo 里有无数据间接体现。
- 不做项：`docs/蓝图.md` 第 8 节「不做」（不做采集套件、不做 Edge 转发指标）。

## 3. 能力对照表

标记：已有 / 部分 / 缺失 / 不打算做。

| # | 能力 | SkyWalking | Picus 状态 | 依据与说明 |
|---|---|---|---|---|
| 1 | 自有语言 Agent | 有 | 不打算做 | 定位是复用用户已有采集；用户用 OTel SDK 或自动探针即可，手册「接入调用链」给了环境变量 |
| 2 | OTLP 接入 | 有，OAP 直收 | 已有 | 部署带 OTLP 入口，落到 Tempo（`docs/使用手册.md` 接入调用链、`docs/部署.md`） |
| 3 | Zipkin 接入 | 有 | 缺失 | 若 Tempo 配了 Zipkin receiver 则自然能查，Picus 没专门处理；优先级低 |
| 4 | eBPF 接入（Rover / OBI / Beyla） | Rover 自有 | 部分 | 只能间接消费 OBI 写进 Tempo 的 span；没有识别 OBI 来源、没有提示「该服务由 eBPF 生成、无业务 span」 |
| 5 | 采样策略 | OAP 采样，错误和慢必留 | 缺失 | Picus 不控制采样，采样由 Tempo 前的 Collector 决定；没有向用户提示采样会让 RED 偏小、调用链不全 |
| 6 | 跨进程传播 | sw8、W3C | 已有（继承 OTel） | W3C traceparent 由 SDK 完成，Picus 只读 |
| 7 | 异步与 MQ 链路 | Agent 插件透传 | 部分 | 取决于 SDK；瀑布能按 parent 排序，但没有对 producer / consumer span 的专门呈现和链接（span links） |
| 8 | 链路搜索 | 按服务、实例、端点、状态、耗时、标签、traceId | 部分 | `buildTraceQL` 只支持服务、状态、最小耗时；缺端点、实例、任意属性、最大耗时 |
| 9 | 链路瀑布与详情 | 有，含 span 标签、日志、组件 | 已有 | `TraceWaterfall.tsx`、`TraceDetail.tsx`；缺关键路径高亮、按服务着色图例的程度需另核 |
| 10 | 链路到日志 | 有 | 已有 | `TraceDetail.tsx` 的「查看日志」跳 Loki |
| 11 | 日志到链路 | 有 | 部分 | 日志行带 `trace_id` 标签，但是否一键跳转链路详情需核（`LogsPage.tsx`、`links.ts`） |
| 12 | 服务级 RED | 有 | 已有 | `services.go`：请求量、错误率、P99 |
| 13 | 百分位 P50 / P75 / P90 / P95 / P99 | 有 | 部分 | 只取 P99；没有 P50、P95、均值、分布 |
| 14 | 延迟热力图（heatmap） | 有 | 缺失 | `traces_spanmetrics_latency_bucket` 已有分桶，可直接做 |
| 15 | Apdex | 有 | 缺失 | 可由 `latency_bucket` 与阈值算出 |
| 16 | SLA（成功率） | 有 | 已有（以错误率表示） | 错误率的补数，需要时可展示为成功率 |
| 17 | 端点级指标与端点列表 | 有，含慢端点排序 | 缺失 | 没有端点（span_name）维度的请求量、错误率、P99；是最大差距 |
| 18 | 实例级指标 | 有 | 部分 | 只有实例数，没有逐实例的 RED 对比 |
| 19 | 服务拓扑（调用依赖） | 有 | 已有 | 服务图指标与 `tracejoin.go`，拓扑页「调用链」视图 |
| 20 | 拓扑边上的指标 | 有（调用量、延迟、错误率） | 部分 | 边上有「最近有流量」，服务详情有上下游的失败比例；没有边的延迟与吞吐 |
| 21 | 实例拓扑 | 有 | 缺失 | 无实例间调用图 |
| 22 | 端点拓扑 / 端点依赖 | 有 | 缺失 | 无 |
| 23 | 数据库、MQ 虚拟节点 | 有 | 已有 | 调用链识别 `db.system`、`peer.service` 形成中间件实例（`使用手册.md`「数据库与中间件」） |
| 24 | 慢 SQL / 慢缓存命令 | 有 | 缺失 | Tempo 里的 DB span 可聚合，见 §4 |
| 25 | 服务层级（跨层对应） | 有 | 已有（思路不同） | Picus 以统一拓扑节点融合调用链、Edge、K8s，更直接 |
| 26 | Trace Profiling（线程栈采样） | 有 | 不打算做 | 依赖自有 Agent |
| 27 | eBPF On/Off-CPU 火焰图 | Rover 有 | 缺失 | 若用户有 Pyroscope / Parca 才能接；见 §4 第 7 项 |
| 28 | async-profiler、pprof | 有 | 不打算做 | 依赖自有 Agent 或应用内接口 |
| 29 | 持续剖析 | 有 | 缺失 | 同第 27 项 |
| 30 | 告警规则 | MQE，多级别、多实体 | 部分 | 有告警规则、Alertmanager 接入（M5）；没有按端点、实例的预置 APM 规则模板 |
| 31 | 静默与恢复观察 | 有 | 已有 | `server/internal/silences`，恢复由 Alertmanager 与事件归并处理 |
| 32 | 基线预测告警 | 10.2 起有 | 缺失 | 见 §4 第 6 项 |
| 33 | OAL / MAL / LAL | 有 | 不打算做 | 查询语言已有 PromQL、LogQL、TraceQL；知识走 catalog 目录 |
| 34 | 事件与变更叠加到指标 | Events | 已有 | 「最近变更」与拓扑时间线 |
| 35 | 存储与规模 | ES、BanyanDB 自管 | 不打算做 | 存储是用户的 Prometheus、Loki、Tempo；规模由它们承担 |
| 36 | AI 归因 | 无（有 AI Assistant 界面辅助） | 已有，是优势 | 调查、根因候选、调用链错误摘要 |

## 4. 最值得补的 7 项差距

工作量记法：S 为 1～3 天，M 为 1～2 周，L 为 2 周以上。

### 1. 端点级指标与慢端点榜（用户价值最高）

- 用户价值：定位「哪个接口慢、哪个接口在报错」是 APM 最日常的动作。Picus 只到服务粒度，值班工程师要再去 Tempo 手搜。
- 做法：Tempo metrics-generator 的 `traces_spanmetrics_*` 本来带 `span_name`、`span_kind`，用 `sum by (span_name)(rate(...))` 取入口 span（`span_kind="SERVER"`）的请求量、错误率、P95 / P99。服务详情页新增「端点」页签：排序（按请求量、错误率、P99、总耗时占比）、点击进入该端点的趋势与链路。注意高基数：URL 带 ID 的端点要靠 SDK 的 `http.route` 归一，页面对 span_name 数量设上限并提示。
- 只用 Prometheus 里的 Tempo 衍生指标，不改采集。
- 工作量：M。

### 2. 百分位与延迟分布（P50 / P95 / P99、热力图、Apdex）

- 用户价值：只看 P99 容易漏掉整体变慢，也看不出双峰；SkyWalking 的 percentile 与 heatmap 是常用判断面。
- 做法：直接用 `traces_spanmetrics_latency_bucket` 做 `histogram_quantile` 多分位曲线，热力图用桶增量；Apdex 取用户配置的阈值（服务级默认 500ms）从桶累计。放在服务详情和端点详情，图表库沿用 `docs/设计/图表库选型.md` 的选择。
- 工作量：S 到 M。

### 3. 链路搜索增强与链路比较

- 用户价值：现在只能按服务、状态、最小耗时搜；缺端点、任意属性（如用户 ID、订单号）、最大耗时、按 span 名称。排障时靠属性定位单条请求是常态。
- 做法：`buildTraceQL` 增加端点、`resource` 与 `span` 属性过滤（Tempo 的 `/api/search/tags`、`/api/search/tag/<name>/values` 做补全）、耗时区间、`rootName`。再做「慢链路与正常链路对比」：选两条同端点链路，并排看各 span 耗时差，这是 SkyWalking 没有、AI 调查可复用的点。
- 工作量：M。

### 4. 拓扑边指标与实例、端点两级下钻

- 用户价值：拓扑上目前只能看到「有没有流量」，看不出哪条边慢、哪条边错。SkyWalking 的拓扑边直接给调用量、延迟、成功率，边变红就是线索。
- 做法：Tempo 的 `traces_service_graph_request_total`、`..._failed_total`、`..._server_seconds_bucket` 已有（`services.go` 已读取其中两项），在拓扑「调用链」视图的边上补请求量、错误率、P95，并按错误率着色；点边出右侧面板趋势。实例级用 `service_instance_id` 标签做逐实例对比，只做列表对比不做实例拓扑。端点级依赖（某端点调用了哪些下游）用 TraceQL 聚合近 N 条链路统计即可，不进拓扑主图。
- 工作量：M。

### 5. 日志与链路双向打通、采样与来源提示

- 用户价值：从日志行一键到该链路，是排障闭环；而用户的采样配置会让 RED 与链路不全，不提示会误导。
- 做法：日志页识别 `trace_id`（或 Loki derived field 对应的字段）显示为可点击链接，跳到链路详情，同时在链路详情带出同一时段该服务的错误日志数。服务页展示 Tempo 搜索命中数和是否达到搜索上限。缺少可信的采集配置或元数据时显示「采样情况未知」，RED 只代表 Prometheus span 指标中已观测的 span。识别 OBI / Beyla 产生的 span（如 `telemetry.sdk.name`、`otel.library.name` 带 obi 或 beyla）并在服务行标注 eBPF 来源。
- 工作量：S。

### 6. APM 告警模板与基线

- 用户价值：用户不会手写 PromQL，也不会想到给端点配告警。SkyWalking 自带响应时间、成功率、百分位、实例、端点告警，开箱可用。
- 做法：告警规则页提供「服务」「端点」两组预置模板：请求错误率、P95 变慢、请求量突降；变量只需选服务和端点。基线告警先做简单形式（与过去 7 天同一时段对比，用 PromQL `offset` 或 `avg_over_time`），不引入训练模型。
- 工作量：M。

### 7. 剖析入口（接入已有剖析数据，不自研剖析器）

- 用户价值：定位到慢服务后，下一步是「时间花在哪段代码」。SkyWalking 用火焰图给答案。
- 做法：Picus 不抓栈。若用户已部署 Pyroscope、Parca，或 Grafana 里已有 Profiles 数据源，则在服务详情增加「剖析」入口：按 `service.name` 跳转或用其 API 取火焰图渲染；没有此类数据源时不显示。OBI 目前不产生 CPU 剖析，因此不假装有。先做跳转，渲染火焰图作为后续。
- 工作量：S（跳转）到 L（内嵌火焰图，需新增数据源类型）。

## 5. 不建议做的部分

| 项 | 理由 |
|---|---|
| 自研语言探针（Java、Go 等） | 与「复用已有采集」定位冲突，维护面巨大；OTel 自动探针已覆盖，OBI / Beyla 覆盖无法改代码的场景 |
| 自研链路与指标存储 | Tempo、Prometheus 已是用户在用的存储；SkyWalking 的存储层（ES、BanyanDB）是它为自有数据模型做的，Picus 不需要 |
| OAL、MAL、LAL、TAL 语言 | 用户已熟悉 PromQL、LogQL、TraceQL，再造一套 DSL 增加学习成本；知识类规则已走 catalog YAML。LAL 里「从日志抽 trace_id」「日志转指标」可在 Loki 侧用 LogQL 与 recording rule 完成 |
| Trace Profiling、async-profiler、pprof 任务下发 | 需要应用内 Agent 接收任务并抓栈，违背不做探针；只能用第 4 节第 7 项接已有剖析数据 |
| 自有 eBPF Rover | 蓝图已定 eBPF 只做接入。在老内核仍走 Edge 的 `/proc` |
| 端点拓扑主图与实例拓扑主图 | 节点数量爆炸，值班场景用不上；列表加下钻即可 |
| Service Mesh 探针 | 用户若用 Istio，自有指标已在 Prometheus，可按「复用已有监控」读取，不专门做 |
| Zipkin 协议直收 | 若有需求让 Tempo 开 Zipkin receiver，不在 Picus 内处理 |

## 6. 值得借鉴的界面

- 服务仪表盘：一页同时放响应时间曲线、多分位线、请求量、成功率、Apdex，下方是「慢端点 Top N」「错误端点 Top N」。Picus 服务详情目前是数字加状态，可以补成这个布局，且 Top N 点击直达端点详情。
- 端点列表：表格每行带迷你趋势、请求量、错误率、P99，默认按 P99 或总耗时降序，列头可排序，与服务页同一视觉语言。
- 拓扑：边上直接标调用量与延迟，错误率高的边变色，节点大小或边粗细映射请求量；选中节点只高亮其上下游，其余变淡。Picus 现有的「出现过流量才连」生命周期规则不变，在此基础上加指标。
- 链路瀑布：左列是服务加 span 名称，右列是时间条；按服务着色，顶部有总耗时、span 数、服务数；提供「按耗时排序的 span 列表」「关键路径高亮」视图切换；错误 span 红色且可直接展开异常信息。
- 链路与日志：span 展开后的「日志」区块列出该 span 时段的日志，而不是整条链路只给一个跳转按钮。
- 剖析火焰图：与树形视图可切换，工具栏有「折叠框架（隐藏运行时帧）」「查找帧」「弹出为大图」，点击帧放大聚焦；在 Picus 里只在有剖析数据源时出现。
- 任务式页签：仅当后端报告该服务支持某功能才显示页签，避免出现点开才报「不支持」的死入口；Picus 在 OBI 来源与普通 SDK 来源之间也可以这样区别展示。

## 7. 建议顺序

1. 第 4 节第 1、2 项一起做（同一份 `traces_spanmetrics_*`，同一个服务详情页改版）。
2. 第 5 项（小改动，价值直接）。
3. 第 4 项拓扑边指标。
4. 第 3 项链路搜索与对比。
5. 第 6 项告警模板。
6. 第 7 项剖析入口，等用户确有 Pyroscope、Parca 再排。

## 8. 调研的局限

- 只读了 SkyWalking 文档与官网页面的摘要，没有安装或运行它；sw8 头、异步与 MQ 链路的实现细节未在所取文档页中展开，表中相应处已标注。
- Picus 一侧只读了代码与手册，没有运行；表中「需核」的几处（日志到链路是否一键跳转、瀑布是否有关键路径）以实际界面为准。
- Tempo metrics-generator 的标签（`span_name`、`service_instance_id` 等）取决于用户的 generator 配置，实现第 4 节各项前需先用指标能力探测（`server/internal/telemetry/capabilities.go`）确认可用。

## 排期决定（2026-11-24）

第 4 节七项全部纳入 v0.1.1「批次 6：APM 补强」。数据来自用户已有的 Prometheus、Tempo、Loki 和可选剖析服务，OBI 与 Beyla 来源从已写入 Tempo 的 span 识别。第 5 节的产品边界继续适用。

## 接口（批次 6）

以下均为 viewer 可用的 GET，路径以 `/api/v1/telemetry` 为前缀。查询参数 `start`、`end` 是 Unix 秒，缺省为最近一小时。响应的 `window` 为 `[start_ms, end_ms]`，趋势点为 `[unix_ms, value]`。集合响应的 `total` 是这次返回的条数。上游故障继续使用现有的 `{"error":"…","code":"…","params":{…}}` 格式。数组为空或数值为 `null` 表示当前口径下没有观测值。

### 能力、端点、实例与调用边

| 路径 | 参数 | 响应 |
|---|---|---|
| `/apm/capabilities` | 可选 `service,start,end` | `{metrics_status, metrics?, source?, warnings?, tempo_configured, loki_configured, profiling, apdex_threshold_ms, window}` |
| `/apm/endpoints` | `service`，可选 `namespace,environment,endpoint,instance,start,end,sort,limit` | 通用指标列表，行的 `labels.span_name` 为端点名 |
| `/apm/instances` | `service`，可选 `namespace,environment,endpoint,instance,start,end,sort,limit` | 通用指标列表，行的 `labels.service_instance_id` 为实例 ID |
| `/apm/edges` | 可选边选择器、`start,end,sort,limit` | 通用指标列表，`labels` 为调用边的 Prometheus 标签 |

能力探测基于所选窗口的指标和标签。`metrics_status` 为 `ok`、`partial` 或 `unconfigured`，`metrics` 的键为 `requests,errors,endpoints,instances,latency,edges,edge_errors,edge_latency`，值为布尔值。`profiling` 为 `""`、`"pyroscope"` 或 `"parca"`，表示剖析源的配置状态。

通用指标列表为 `{items,total,matched,truncated,sort,window,source,warnings}`。`matched` 是截断前的行数，`limit` 默认 30，上限 100。`sort` 支持 `requests, error_rate, p50, p95, p99`，按降序排列，缺值排在最后。端点榜默认按 P99 排序，实例与调用边默认按请求量排序。

```json
{
  "labels": {"span_name": "GET /orders/{id}"},
  "requests": 120,
  "rps": 2,
  "error_rate": 0.02,
  "p50_ms": 22,
  "p95_ms": 95,
  "p99_ms": 180
}
```

请求量来自 `increase()`，可能带小数。错误率为 0 到 1 的比例。端点、实例与服务聚合使用入口 SERVER span。错误依赖 `status_code`，延迟和分布依赖 classic `traces_spanmetrics_latency_bucket`。实例需要生成器有 `service_instance_id` 维度。调用边依赖 `traces_service_graph_request_total`、`traces_service_graph_request_failed_total` 与 `traces_service_graph_request_server_seconds_bucket`。

边选择器使用 `client,server,client_service_namespace,server_service_namespace,client_deployment_environment,server_deployment_environment,connection_type,virtual_node,client_db_system,client_server_address,client_server_port`。显式空值匹配标签为空或缺失，省略才表示不限。拓扑 `GET /api/v1/topology/graph` 的 trace 边在下一轮发现后增加 `apm_selectors?: Array<Record<string,string>>`，每个对象可直接用作指标查询参数。折叠边可以对应多条选择器，分别下钻以保留各调用关系的分位数。

### 延迟、热力图和 Apdex

`GET /apm/latency` 接受服务筛选 `service[,namespace,environment,endpoint,instance]`，也可用 `client,server` 和其余边标签改查一条调用边。可选 `start,end,step,summary`。`step` 单位为秒，实际步长由窗口长度、最多约 240 点和 60 秒的最小步长共同决定。`summary=1` 汇总整个窗口。

```json
{
  "source": "Prometheus",
  "window": [1795485600000, 1795485660000],
  "step": 60,
  "apdex_threshold_ms": 500,
  "series": {
    "requests": [[1795485660000, 120]],
    "error_rate": [[1795485660000, 0.02]],
    "p50_ms": [[1795485660000, 22]],
    "p95_ms": [[1795485660000, 95]],
    "p99_ms": [[1795485660000, 180]],
    "apdex": [[1795485660000, 0.95]]
  },
  "heatmap": [
    {"upper_ms": 100, "points": [[1795485660000, 115]]},
    {"upper_ms": null, "points": [[1795485660000, 5]]}
  ],
  "warnings": []
}
```

以 `end` 对齐完整步窗，最前面的不足一步区间省略。热力图点是各桶独立的估计增量，`upper_ms: null` 代表开放上界。Apdex 按延迟分桶计算 `(满意数 + 可容忍数 / 2) / 总数`，阈值 `T` 和 `4T` 落在有限桶内时做线性插值。桶缺失、无流量或开放桶无法插值时返回 `null`。在通用 `application.yaml` 的 `apm.apdex_threshold` 设置 `T`，默认 `500ms`，范围 `1ms` 到 `1h`。

### 链路搜索、比较和相关日志

| 路径 | 参数 | 响应 |
|---|---|---|
| `/traces/search` | `service,endpoint,root_name,instance,namespace,environment,status,min_duration_ms,max_duration_ms,duration_scope,tag,start,end,limit` | 仍为 `{items,total,source,query}`，每行含 `trace_id,root_service,root_name,start,duration_ms,span_count,error_count,services` |
| `/traces/tags` | 可选 `service,start,end,limit` | `{items: string[],total,truncated,source,window}` |
| `/traces/tag-values` | `name`，可选 `service,start,end,limit` | `{items: [{type,value}],total,truncated,source,window}` |
| `/traces/compare` | `service,endpoint,slow_trace_id,normal_trace_id`，可选 `namespace,environment,limit` | `{items,total,matched,truncated,source,service,endpoint,slow_trace_id,normal_trace_id,partial}` |
| `/traces/{id}/logs` | 可选 `service,span_id,limit` | `{items,total,source,window,trace_id,service,service_error_log_count,instrumentation,partial,truncated}` |
| `/apm/coverage` | `service`，可选 `endpoint,instance,namespace,environment,start,end` | 下方所述的链路覆盖与来源对象 |

`endpoint` 匹配入口 SERVER span 的名称，`root_name` 匹配根 span。耗时范围默认按命中的 span，`duration_scope=trace` 改用全链路耗时，正数下限为开区间，上限为闭区间。`status=error` 匹配筛选范围内的出错 span，`status=ok` 根据 Tempo 返回的 span 错误计数排除已知出错链路。`tag` 可重复，最多 10 条，例如 `tag=resource.k8s.namespace.name=shop`、`tag=span.http.response.status_code:int=500`。等号前可附加 `:string`、`:int`、`:float` 或 `:bool`，默认字符串。原始 `q` 查询可独立使用。标签补全默认返回 50 项，上限 100。

比较使用两条调用链中所选部署的同名入口 span，有多个时用最早的匹配项。只比较该入口及其子树，并在匹配父 span 下按服务、名称、类型和开始顺序配对。第一行是入口，其余按耗时差绝对值排序，缺单侧时按剩余 span 的耗时排序。响应行是 `{service,name,kind,slow,normal,delta_ms}`，`slow` 或 `normal` 缺失时为 `null`，`delta_ms` 也为 `null`。span 对象沿用详情的 ID、父 ID、服务、名称、开始时刻、耗时和状态。比较默认 60 行，上限 200，`matched` 包含单侧行。

`/logs/query` 的日志行增加可选 `trace_id`，取自 Loki 标签、结构化元数据或日志行中常见的 `trace_id` 字段，前端可用其请求 `/traces/{id}`。反向关联在链路或指定 span 的时间窗查同 ID 日志，`items` 同日志查询，默认 30 行，上限 100。指定服务或 span 时，`service_error_log_count` 是该服务同窗口内 Loki 已归类的 error/fatal 日志计数，包含其它 trace 的日志。该名称须由 Loki 存为 `service_name`。`/traces/{id}` 增加 `instrumentation: string[]`，各 span 可带 `instrumentation`，可见值为 `obi`、`beyla` 或 `other`。

`/apm/coverage` 返回 `{source,window,traces_found,search_limit_reached,sampling,instrumentation,traces_inspected,traces_unavailable,matched_traces,error_traces,partial_traces,downstream,downstream_truncated,paths,paths_incomplete}`。Tempo 搜索上限为 100 条，命中数按 trace ID 去重，抽取最多 5 条详情补充来源。采集策略缺少可信证据时，`sampling` 为 `unknown`。指定端点时，`downstream` 返回抽样子树中直接调用的 `[{service,connection_type,traces}]`，按观测到该依赖的链路数排序，最多 30 行。

`matched_traces` 和 `error_traces` 分别统计样本中匹配入口和入口报错的链路数。指定 `endpoint` 时，`paths` 返回最多 30 条样本路径，每条为 `{trace_id,hops,inferred?}`，可用 `trace_id` 回查原始链路。每个 `hop` 为 `{service,namespace?,environment?,failed?}`。

- 从窗口内符合筛选条件的入口出发，沿同一条链路的父子 span 追踪。连续同服务、同命名空间、同环境的 span 折叠为一跳，跨服务由服务端或消费者 span 确认。同一条链路中的相同路径去重，不按共享服务名拼接分支。
- `inferred=true` 只表示末跳来自客户端或生产者属性，目标的环境和命名空间未知。此前各跳仍有父子 span 佐证。仅当该跳有实际错误 span 时才标记 `failed=true`。调用方向和错误标记均不能证明故障传播方向或根因。
- 每条链路最多遍历 2,000 个 span，每条路径最多 8 跳（含入口）。样本不可用、链路残缺、父子关系有歧义或达到上限导致省略时，`paths_incomplete=true`。缺少能还原的下游路径或未指定端点时返回空数组，不能据此判断没有下游调用。

### 告警与剖析

- `GET /apm/alert-templates` 接受 `service` 及可选 `endpoint,namespace,environment,instance`。返回 `{scope,labels,items,total}`，每个模板为 `{id,name,expr,for,unit,threshold}`。三种模板为较高错误率、P95 过高、较七天前同一时段流量下降。前端可把 `expr`、`for` 和建议 `labels` 填入现有告警规则编辑页，由其权限和发布流程处理。检测由 Prometheus 执行，Alertmanager 处理路由、分组与静默。
- `GET /apm/baseline` 接受与延迟接口相同的服务或边选择器，窗口最多 24 小时。返回 `{items,total,source,warnings,window}`，每行为 `{metric,current,baseline,change_ratio,history,samples}`。指标是 `rps`、`error_rate` 和 `p95_ms`。`history` 从前 1 天到前 7 天排列，缺值为 `null`，`baseline` 是有效样本均值，`change_ratio` 在历史均值为正且有当前值时计算。
- `GET /apm/profiles` 接受 `service` 和可选 `profile_type,start,end,summary,limit`。未配置时仅返回 `{"configured":false}`，前端也可读 `/config` 的 `profiling` 字段决定入口是否显示。配置后响应为 `{configured,provider,service,profile_type,unit,window,has_data,total,flamegraph,hotspots}`。`flamegraph` 为对应后端的原生图对象，`summary=1` 返回按自耗指标排序的 `hotspots: [{name,self}]` 而省略图数据。管理员在 `apm.profiles` 设置 `provider`、`url`，可覆盖 `service_label`（默认 `service_name`）和 `profile_type`（默认 `process_cpu:cpu:nanoseconds:cpu:nanoseconds`）。Pyroscope 使用合并查询，Parca 使用 HTTP gateway。 [Pyroscope HTTP API](https://grafana.com/docs/pyroscope/latest/reference-server-api/) · [Parca Query API](https://github.com/parca-dev/parca/blob/main/proto/parca/query/v1alpha1/query.proto)

调查中用 `query_traces` 搜索增强后的链路，用 `query_apm` 选择 `capabilities`、`endpoints`、`instances`、`edges`、`latency`、`coverage`、`baseline`、`alert-templates`、`profiles`、`compare` 或 `trace-logs`。这两种工具走同一组授权接口。剖析和分布默认给调查模型摘要。
