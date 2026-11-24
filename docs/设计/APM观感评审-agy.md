# Picus vs Apache SkyWalking：APM 体验与拓扑观感深度评审报告

> **评审口径说明**：只读审查，基于联网检索的 Apache SkyWalking 官方文档 / 仓库资料，以及 Picus 仓库内的真实截图（[docs/images/](docs/images/topology.png)、`en/`、`zh-TW/`）、前端源码（[web/src/pages/topology/](web/src/pages/topology/TopologyPage.tsx)、[web/src/pages/telemetry/](web/src/pages/telemetry/ServicesPage.tsx)、[ServiceDetail.tsx](web/src/pages/devices/ServiceDetail.tsx)）与能力对标文档（[对标-SkyWalking-APM.md](docs/设计/对标-SkyWalking-APM.md)）。
>
> **版本纠偏**：Apache SkyWalking OAP 11.x（最新 11.1.0）已正式将旧版 Vue 3 **Booster UI** 退居历史，切换为新一代暗色高密度控制台 **Horizon UI**（`skywalking-horizon-ui`）。如果只拿 Picus 的现代暗色界面去比旧版 Booster UI 的浅色扁平与力导向老毛病，会得出过于乐观的误判；因此下文**同时对照 Booster UI 与 OAP 11.x Horizon UI**。

---

## 一、直白总评（不客套）

1. **核心问题直答：Picus 的拓扑比 SkyWalking 更合理、更美观、观感更好吗？**
   - **和旧版 Booster UI 比**：Picus 的设计理念（多源融合、主机分层、Dagre 左→右排布、断开状态机）和暗色基础视觉语言**更现代、更合理**。
   - **和生产实用性及 OAP 11.x Horizon UI 比**：**没有赢，甚至在核心 APM 排障场景明显更弱。** 打开真实截图 [topology.png](docs/images/topology.png)，第一眼看到的不是一张「能一眼定位故障的 APM 拓扑」，而是一张**布满灰虚线蜘蛛网、中间件名称大面积截断到无法辨认、边和节点上完全没有延迟/错误率/QPS、甚至把同一台 `node-02` 重复画出两个框**的高压工程图。
   - 一句话定性：**Picus 的拓扑是一张做得很用心的「资产发现与存活关系图」，但还不是一张合格的「APM 实时流量健康图」。**

2. **APM 整体体验差距**：
   - Picus 的强项在 **AI 根因调查、主机运维（[host.png](docs/images/host.png) 的完成度远高于 APM 页面）、多源资产融合、未插桩组件存活兜底**。
   - Picus 在 **APM 专项体验**上明显像「刚把数据接通的 MVP」：**服务详情页连一张时序图都没有**；端点级指标、慢端点榜、多分位曲线、热力图、Apdex 全部为零；调用链瀑布存在**肉眼可见的文字与色条高度错位渲染 Bug**；日志与链路虽已互通但上下文割裂、入口藏太深。

---

## 二、SkyWalking（Booster UI / OAP 11.x Horizon UI）逐页版式、交互与观感拆解

| 页面 / 能力 | Booster UI（9.x / 10.x 经典形态） | Horizon UI（OAP 11.x 现行官方控制台） | 核心观感与交互特征 |
|---|---|---|---|
| **服务 / 实例 / 端点拓扑** | 浅色系为主，D3 力导向 / 环形 / 层次布局。节点为圆形/六边形带组件图标，按健康阈值环绕红/黄/绿；调用边带方向、粒子动画与粗细映射；底部或侧边浮层看节点/边的 CPM、SLA、Latency；支持设置跳转深度（Depth 1～5）与下钻实例拓扑、端点依赖图。 | **暗色高密度（Dark-First, Dense）**。拓扑改走明确的**左→右按跳数分列**布局：入口/User 锚定最左，每跳向右一列，同列内**按流量从上到下排序**，主干高流量通道自然对齐拉直。选节点/边出独立检视面板，带模板化指标与下钻；支持 **Smartscape 跨层对应**（点选逻辑服务可跨 GENERAL / MESH / K8S 层穿透）及 WebGL 3D 基础设施视图。 | **核心优势**：边和节点天然是「活的遥测载体」，红边、粗边、慢边一眼即见。<br>**固有短板**：Booster UI 力导向在节点 >30 时极易变成「毛线球」且标签重叠；不区分「刚下线待确认」与「采集源断联」，无流量即消失。 |
| **服务与端点指标面板** | 顶栏层级切换（Layer → Service / Instance / Endpoint）+ 全局时间窗；内部以网格化 Widget 拼装：Overview / Instance / Endpoint / Topology / Trace / Log 多页签。一屏同时摆开 CPM、平均耗时、SLA、Apdex、P50/P75/P90/P95/P99 多分位曲线、Top N 慢端点、慢实例。 | 左侧动态 Estate 边栏按 OAP 上报的活跃层自动生成，不出现空入口；标准化的 `MetricWidget`、`TimeChart`、`TopList` 暗色紧凑网格；多图支持**跨图表同步十字准星（Synchronized Crosshair）**，鼠标扫过时间线所有图表同步对齐读数。 | **信息密度极高，一屏决策**：从服务概览点击任意慢端点行，直接下钻到该端点的专属指标与依赖页，形成「服务 → 慢端点 → 异常链路」的零跳转闭环。 |
| **慢端点与热力图** | 端点页签支持按响应时间、CPM、SLA 排序；内置 **Response Time Heatmap**（X 轴时间，Y 轴延迟分桶，色深表示请求密度），可直接看出双峰分布与长尾毛刺。 | 沿用 MQE 驱动的 TopList 与 Heatmap 能力，支持在热力图异常色块处联动筛选同时间段的链路与日志。 | 相比单一 P99 数字，**热力图 + 多分位 + 慢端点 Top N** 是区分「整体劣化」与「局部抖动/特定接口拖垮」的标配武器。 |
| **链路追踪列表与瀑布** | 顶部多条件筛选（服务、实例、端点、TraceId、状态、最小/最大耗时、Tag 键值对）；**左右分栏**——左窄栏是链路列表（带耗时条与错误色标），右宽栏是瀑布详情，顶部提供 **Tree / List / Table / Statistics** 四视图切换；点 Span 弹右侧抽屉看 Tags 与 Span Logs。 | 保持左右大空间占比与暗色高密度，支持 Native / Zipkin / OTLP 多链路存储，大链路采用懒渲染优化防卡顿；内置 AI Assistant 可直接拉取链路片段做辅助诊断。 | **空间利用率极高**，且 Table（按耗时排 Span）、Statistics（按服务/组件算总耗时占比）能 3 秒回答「这条 2 秒的请求到底慢在 MySQL 还是业务代码」。 |
| **日志与链路关联** | Agent 自动向日志注入 TraceId（MDC），LAL 可从文本提取 TraceId；在 Trace 瀑布或单个 Span 里有专门的关联日志入口，原地过滤该 Trace / 实例 / 时段的日志；日志页中 `TraceId` 列直接可点击回跳瀑布。 | 除持久化日志（支持直接粘贴/关联 TraceId 过滤）外，对 K8S / MESH 层额外提供 **Pod Logs 实时流页签**，无需落盘即可在上下文内看容器实时日志。 | **双向原地闭环**：查 Trace 不必跳出页面丢掉瀑布，看日志也不用点开折叠行才能找到 Trace 链接。 |

---

## 三、Picus 现状实查（截图 + 源码双重核验）

> **注：截图与最新代码的差异校准**
> 仓库 `docs/images/` 截图取自 v0.1.0 验收环境，部分页面在当前最新前端源码中已有优化，评审已逐一核对，避免误伤已修问题：
> - **拓扑顶栏**：[topology.png](docs/images/topology.png) 顶部占了 3 行（4 个开关独占一行），但 [TopologyPage.tsx](web/src/pages/topology/TopologyPage.tsx#L418-L454) 已将开关收纳为「显示选项」Popover，压回 2 行。
> - **服务页概览与小规模视图**：[services.png](docs/images/services.png) 顶部是 4 张大 KPI 卡 + 2 行表格，但 [ServicesPage.tsx](web/src/pages/telemetry/ServicesPage.tsx#L218-L246) 已压缩为单行状态条，且 `< 6` 个服务时自动切为 3 列卡片（[L323-L392](web/src/pages/telemetry/ServicesPage.tsx#L323-L392)）。
> - **英文与繁体截图**（[en/topology.png](docs/images/en/topology.png)、[zh-TW/topology.png](docs/images/zh-TW/topology.png)、[en/services.png](docs/images/en/services.png)、[zh-TW/services.png](docs/images/zh-TW/services.png)、[en/traces.png](docs/images/en/traces.png)、[zh-TW/traces.png](docs/images/zh-TW/traces.png)、[en/host.png](docs/images/en/host.png)、[zh-TW/host.png](docs/images/zh-TW/host.png)）：三语结构完整，但也顺带暴露了 `en/host.png` 事件标题混入中文、`zh-TW/traces.png` 0ms 刻度全重复、`zh-TW/services.png` 将「实例」译作「例項」等细节毛刺。

---

## 四、重点评审：Picus 拓扑生成深度解剖（对比 SkyWalking）

我们按用户最关心的 7 个子维度逐一解剖（基于 [topology.png](docs/images/topology.png)、[en/topology.png](docs/images/en/topology.png) 与 [layout.ts](web/src/pages/topology/layout.ts)、[hosts.ts](web/src/pages/topology/hosts.ts)、[Canvas.tsx](web/src/pages/topology/Canvas.tsx)、[topology.css](web/src/pages/topology/topology.css)）：

### 1. 分层与视图模型：**设计思路领先 Booster UI，但默认落点选错**
- **Picus 优势**：同时提供 `infra`（按主机分框 + 框内按 `application → service → workload → middleware → device → network` 分带）与 `flow`（纯调用链视图），比 Booster UI 仅按单一逻辑层看图更贴合运维排障（知道服务跑在哪台机上）；支持单机聚焦（`hostScope`）把周边主机折叠为顶部 `peer` 芯片，控制局部复杂度。
- **Picus 劣势**：
  - 打开拓扑**默认进入 `infra`（主机部署视图）**，而不是 `flow`（调用链视图）。当一个 18 个微服务跑在 `node-01` 里时，整块画布变成一张拥挤的部署清单，APM 用户最想看的「请求怎么流转」被降级到次要切换项。
  - **缺乏按焦点服务的跳数（Depth）下钻**：SkyWalking 允许围绕单一服务只看 1 跳或 2 跳上下游，并下钻到实例/端点依赖；Picus 选中节点虽能高亮影响面（[Canvas.tsx L888-L915](web/src/pages/topology/Canvas.tsx#L888-L915)），但画布仍强迫你先吞下全量 73 个节点。

### 2. 布局算法：**`flow` 视图扎实优秀，`infra` 视图在高密度下失控**
- **`flow` 视图（[layoutFlow](web/src/pages/topology/layout.ts#L885-L1078)）是亮点**：用 Tarjan 强连通分量拆环、按最长路径定列、纯叶子依赖（DB/MQ/外部系统）统一对齐到最右列、交给 Dagre 降交叉、多连通分量分别排布、孤立节点下沉到底部网格、端点扇出（`spreadPorts`）。这套算法比 Booster UI 的 D3 力导向好得多，和 Horizon UI 的左→右列式布局在同一水平线上。但少了一个关键细节：**Horizon UI 同列按流量从高到低排，让核心链路自然成一条直线；Picus 按类型和字母序排，核心业务主干容易被冷门服务挤歪。**
- **`infra` 视图（[layoutHosts](web/src/pages/topology/layout.ts#L417-L789)）观感问题集中爆发**：
  - 框内服务带把调用链纵向压在 `MAX_DEPTH = 5` 行内（[layout.ts L105](web/src/pages/topology/layout.ts#L105)），超过就硬拼同一行。看 [topology.png](docs/images/topology.png) 左下 `node-01` 的 18 个服务：4 行卡片密密麻麻排开，完全看不出清晰的调用层级。
  - 按 `splitRows` 把主机框折成两行后，第二行右边的 `node-02` 直接被截断在视口右侧以外，还触发了非相邻主机走底部走廊通道的折线路由。

### 3. 连线路由与边信息：**Picus 当前最大的软肋**
- **致命缺失——边上没有 APM 指标**：[RouteEdge](web/src/pages/topology/Canvas.tsx#L334-L369) 和 [TopoEdge](web/src/pages/topology/api.ts#L71-L90) 里**没有任何请求量、延迟、错误率字段**。连线宽度仅靠 `Math.log2(count)`（合并的关系条数），气泡里的数字 `8`、`10`、`12`、`16`、`19` 只是「关系数量」。你悬浮在边上（[HoverLayer](web/src/pages/topology/Canvas.tsx#L1256-L1292)）只能看到「谁调用谁」的文字清单，**点边甚至打不开侧栏**！对比 SkyWalking 边直接标 CPM/ms、高错误率边直接变红、点边出双端指标趋势，Picus 在「一眼定位慢边/错边」上完败。
- **路由穿框与「被卡片咬断」的观感硬伤**：
  - 看 [topology.png](docs/images/topology.png)，多条跨行/跨框虚线从上方主机出发后，**垂直向下直接劈穿 `node-01` 主机框和里面的服务带**（因为 `below` 通道只避开了本行高度，对跨两行或连接共享区节点的竖向引线没有避障，见 [layout.ts L723-L742](web/src/pages/topology/layout.ts#L723-L742)）。
  - 框内调用线（`#5d7898`，1.4px）落在深色层带（`#15151c`）上对比度偏弱，且多跳曲线跨行时直接穿过中间卡片底部——由于每个节点垫了不透明 `Underlay`（[Canvas.tsx L76-L78](web/src/pages/topology/Canvas.tsx#L76-L78)），视觉上连线被中间卡片「截成碎片」，肉眼极难追踪 `checkout` 究竟连向哪几个下游。
  - 连线样式过多且易混淆：图例里足足有 **12 种线型**（[Canvas.tsx L1406](web/src/pages/topology/Canvas.tsx#L1406)：`flow / bundle / manual / pending / impact / fault / dormant / offline / unknown / deploy / link / watch`），大量靠不同步长的灰虚线/点线区分，普通值班人员根本记不住。

### 4. 断开与生命周期表现：**概念完胜 SkyWalking，但默认视觉噪音过重**
- **概念大胜**：区分 `disconnected`（待确认下线）、`known_offline`（已知离线）、`pending`（端恢复等待流量，黄虚线）、`dormant`（长期无流量）、`unknown`（Edge/数据源不可达，点线不误报），还配有 [OfflinePanel.tsx](web/src/pages/topology/OfflinePanel.tsx) 批量确认「移除/保留」。这解决了 SkyWalking「没流量就静默消失、看不出是不是挂了」的老大难问题。
- **呈现翻车**：因为默认 `hideOffline = false`（[TopologyPage.tsx L142](web/src/pages/topology/TopologyPage.tsx#L142)），一旦环境里有 20 个已断开对象（正如 [topology.png](docs/images/topology.png) 顶部 `20 个已断开，待确认`），画布上立刻多出几十条半透明灰虚线与灰色卡片，把本就拥挤的画布搅成「蜘蛛网」。**更合理的默认值应是默认隐藏已断开连线与节点（或折叠为顶栏告警徽标），只在用户点击「20 个已断开，待确认」或手动开启时高亮浮现。**

### 5. 多源融合的视觉落地：**后端野心很大，前端展示露馅**
- 看 [topology.png](docs/images/topology.png) 和 [en/topology.png](docs/images/en/topology.png)：
  - **同一台主机出现两个同名框**：左上角是 `node-02 · 12 个节点`，右下角又是 `node-02 · 12 个节点`！代码里后来加了 `duplicateHostNames` 拼 `#id`（[Canvas.tsx L281](web/src/pages/topology/Canvas.tsx#L281)），但这只是给「重复节点」贴序号，并没有在视觉上解释为什么有两个 `node-02`（比如区分 IP/来源/已离线旧主机）。
  - **同类中间件跨主机重复且身份不明**：`kafka@kafka:9...`、`redis@redis:6379`、`redis-sentinel@...` 同时出现在 `node-01`、`node-02`、`node-03` 三个框里，甚至 `node-01` 框内并排出现两个 `postgresql@po...`——如果这是容器/集群多实例，卡片上完全看不出实例区别；如果这是多源未合并的重复实体，就是严重污染拓扑可信度的硬伤。

### 6. 可读性与美观度：**精致的零件，嘈杂的整体**
- **做得好的细节**：设计 token 克制（[styles.css](web/src/styles.css#L72-L112)），左侧 3px 层色条 + 半透明角标图标 + 语义缩放（`zoom < 0.75` 自动藏副标题保主标题字号，对比 [topology.png](docs/images/topology.png) 与 [en/topology.png](docs/images/en/topology.png) 效果明显）、微缩图（MiniMap）配色干净、纯 CSS 变量高亮不卡顿。
- **毁掉整体观感的 3 个硬伤**：
  1. **全图省略号灾难**：`NODE_W = 184`（[layout.ts L5](web/src/pages/topology/layout.ts#L5)）对长实例名太窄。`frameLabels()`（[Canvas.tsx L545-L564](web/src/pages/topology/Canvas.tsx#L545-L564)）只会剥掉精确等于宿主机名/IP 的 `@host`，遇到容器 ID 前缀（`nginx@c82833f...`、`mysql@b856bf...`）或内部服务域名（`redis@redis:6379`、`valkey@valkey-...`）统统剥不掉，导致中间件区几乎**100% 截断**，变成毫无辨识度的代码碎片。
  2. **无红绿健康信号，整张图灰暗平淡**：正常服务、未插桩服务（`Service · Not traced`）、无流量中间件（`MySQL · No recent calls`）几乎长一个样，一眼扫过去找不到视觉焦点（没有谁在忙、谁在慢、谁最核心的层级感）。
  3. **初始视口裁切**：`minFitZoom = 0.55`（[Canvas.tsx L381](web/src/pages/topology/Canvas.tsx#L381)）强行锁定最小缩放，结果 [topology.png](docs/images/topology.png) 刚打开时右下角整个 `node-02` 框和黄色边 `16` 被生硬切在屏外，第一印象显得布局失衡。

---

## 五、全能力点逐项对比：谁更好、好在哪、弱在哪

| 能力点 | 胜出方 | 胜出方好在哪 | Picus 弱在哪（附代码/截图依据） |
|---|---|---|---|
| **1. 服务/实例/端点拓扑** | **SkyWalking 胜**（APM 排障）；Picus 仅在「多源资产 + 断开状态机」思路占优 | 边/节点自带 RED 健康信号（红边、流速、延迟）；Horizon UI 左→右分列 + 高流量置顶清晰拉直主干；支持 Depth 跳数聚焦与实例/端点下钻。 | ① 边/节点完全无 QPS、延迟、错误率；② 默认进主机框图且默认画出已断开虚线，满屏穿框蜘蛛网（[topology.png](docs/images/topology.png)）；③ 184px 窄卡导致中间件名全截断；④ 无边点击面板、无焦点跳数剪枝、无实例/端点依赖视图。 |
| **2. 服务列表与服务指标面板** | **SkyWalking 完胜** | 列表支持按 RPM / 错误率 / 延迟 / Apdex 排序；服务详情一屏配齐四黄金信号时序图、多分位曲线、热力图、Top N 慢端点、实例对比，并支持多图同步十字准星。 | ① [ServiceDetail.tsx](web/src/pages/devices/ServiceDetail.tsx#L75-L116) **一张图表都没有**，只有 4 个静态数字卡 + 键值对 + 上下游文本，本质是 CMDB 详情页而非 APM 面板；② 列表（[ServicesPage.tsx](web/src/pages/telemetry/ServicesPage.tsx#L395-L447)）不能按列排序，Sparkline 仅画错误率且无悬浮数值、无延迟/QPS 曲线；③ 无实例级 RED 对比（只给一个总数，且在 [services.png](docs/images/services.png) 中为 `—`）。<br>*（唯一亮点：未插桩组件存活检查 + 一键复制 OTel 环境变量很务实）* |
| **3. 端点指标、慢端点与热力图** | **SkyWalking 压倒性完胜** | 端点级 RED、慢端点 Top N、高错误端点 Top N、P50～P99 多分位线、Response Time Heatmap、Apdex 全部开箱即用，且点击慢端点直达端点面板与对应 Trace。 | **Picus 为零。** 只有服务级 P99 单点值，完全看不到「服务里哪个接口慢」「延迟是不是双峰抖动」。明明 `traces_spanmetrics_latency_bucket` 已有数据（见 [对标-SkyWalking-APM.md](docs/设计/对标-SkyWalking-APM.md#L50-L54)），前端完全未利用。 |
| **4. 链路追踪列表与瀑布** | **SkyWalking 完胜** | 左右分栏大空间展示瀑布；多维搜索（端点/实例/TraceId/最大耗时/任意 Tag）；Tree / List / Table / Statistics 四视图切换；点 Span 出右侧面板不挤压瀑布。 | ① **渲染 Bug**：[TraceWaterfall.tsx L105 & L233-L244](web/src/pages/telemetry/TraceWaterfall.tsx#L230-L245) 把 16px 暗色文字叠在 10px 细蓝条上，在 [traces.png](docs/images/traces.png) 里 `1毫秒`、`0.93毫秒` 上下截断糊成一团；<br>② **0ms 刻度退化**：[zh-TW/traces.png](docs/images/zh-TW/traces.png) 五个时间刻度全显示 `0.00 毫秒`；<br>③ **上下分栏局促**：[TracesPage.tsx L130](web/src/pages/telemetry/TracesPage.tsx#L130) 列表固定占走 370px，瀑布只剩 5 行可视，展开 Span 还把下面行全顶飞；<br>④ 仅 4 个基础筛选项，无法搜端点/TraceId/Tag；缺服务色标图例、缺关键路径、缺按耗时排 Span（Table）与按服务占比统计（Statistics）、缺子 Span 折叠。<br>*（亮点：[TraceDetail.tsx L13-L19](web/src/pages/telemetry/TraceDetail.tsx#L13-L19) 自动定位最深层报错根因 span，思路很好）* |
| **5. 日志与链路关联** | **SkyWalking 胜** | 链路/Span 内原地看关联日志（不离开瀑布页）；日志列表行直接裸露可点击 `TraceId`；Horizon UI 还支持 K8s Pod 实时日志流。 | ① 链路→日志：只有整条 Trace 右上角一个跳转按钮（[TraceDetail.tsx L90-L95](web/src/pages/telemetry/TraceDetail.tsx#L90-L95)），一跳就离开瀑布上下文；单个 Span 展开后无关联日志块；<br>② 日志→链路：[LogsPage.tsx L259-L263](web/src/pages/telemetry/LogsPage.tsx#L259-L263) 虽已做跳转，但**藏在展开整行后的属性表最底端**，列表行本身完全看不出哪条日志有 `trace_id`。<br>*（亮点：日志页左侧 Facets + 顶部堆叠柱状量图 + 查询栈回退体验本身做得不错）* |
| **6. 通用图表与全局质感** | **Horizon UI 略胜** | 多图联动十字准星、紧凑暗色网格；支持亮/暗适应（视版本）与统一时间线缩放。 | ① [TimeSeriesChart.tsx](web/src/pages/telemetry/TimeSeriesChart.tsx#L69-L97) 关闭了拖拽缩放（`drag: { x: false, y: false }`）且**无多图联动十字准星**；② 容器多序列时图例区溢出遮挡（见 [host.png](docs/images/host.png) 底部）；③ 全站仅支持深色主题，无亮色模式；④ `en/host.png` 存在中英文混排残留。 |

---

## 六、具体改进方案（按收益排序）

结合 [对标-SkyWalking-APM.md](docs/设计/对标-SkyWalking-APM.md#L160-L163) 已排入 v0.1.1「批次 6：APM 补强」的后端数据计划，以下给出直接落到版式、交互、视觉、信息密度的改造清单：

### P0（收益最高，直接决定 APM 能不能打、观感能不能翻身）

#### 1. 彻底重做「服务详情页」：从资产卡片升级为真正的一屏 APM 面板
- **现状痛点**：[ServiceDetail.tsx](web/src/pages/devices/ServiceDetail.tsx) 无任何图表、无端点、无分位。
- **版式与信息密度改造**：
  - 顶部保留面包屑、服务名、健康胶囊、**时间范围选择器**（服务详情当前甚至没有时间选择器！）与快捷跳转（日志/链路/拓扑/静默）。
  - 主区改为**页签化工作台**（`概览` / `端点` / `实例` / `依赖`），参考 [host.png](docs/images/host.png) 成熟的左右双栏比例，但以**时序可视化为绝对主角**：
    - **概览页签**：顶部单行 5 指标摘要条（QPS、错误率、P50/P95/P99、Apdex、实例数）→ 下方 2×2 `uPlot` 联动图表网格：**① 请求量（成功/错误堆叠）**、**② 多分位延迟曲线（P50/P95/P99）**、**③ 延迟分布热力图（Canvas 渲染，X=时间、Y=桶、色深=频次）**、**④ 错误率与 Apdex 趋势** → 图表下方直接放 **Top 5 慢端点 & Top 5 错误端点** 迷你榜单，点一行直接切进端点详情/筛选链路。
    - **端点页签**：可排序表格（`端点名 | 请求量 | 错误率 | P50 | P95 | P99 | 耗时占比条 | 迷你趋势`），默认按「总耗时占比（QPS × 平均延迟）」或 P99 降序，点击行展开或下钻该端点的趋势图 + 关联慢链路。
    - **实例页签**：逐实例 RED 对比表，异常实例自动置顶，替代目前光秃秃的「实例数」。
  - **视觉/交互细节**：给 [TimeSeriesChart.tsx](web/src/pages/telemetry/TimeSeriesChart.tsx) 接入 uPlot 原生的 `uPlot.sync` 实现同页多图**同步十字准星**，并打开 X 轴框选时间放大（brush zoom）。

#### 2. 拓扑「减噪 + 注入活体 APM 指标」，把蜘蛛网变成排障雷达
- **现状痛点**：[topology.png](docs/images/topology.png) 默认满屏断开虚线、无边指标、名称截断、穿框严重。
- **四刀立竿见影的改造**：
  1. **给边和节点注入真实流量健康态**：
     - 后端把 Tempo `traces_service_graph_*` 的 `rps`、`error_rate`、`p95_ms` 挂到 `TopoEdge`，把 RED 挂到 `TopoNode`；
     - **边视觉映射**：错误率 >1% 变黄、>5% 变红并加粗；边宽映射请求量（替代现在的「关系条数」）；在 `flow` 视图的边中点胶囊直接显示 `120/s · 45ms`（有错时加红字 `3.2%`），点击任意边打开**右侧边详情面板**（展示上下游双端指标趋势 + 一键查看该调用对的慢/错链路）。
     - **节点视觉映射**：节点右侧增加紧凑健康数值行（如 `12/s · P99 42ms`），异常节点红色边框+微光，正常低流量节点视觉退后，让视线 1 秒锁死在出事的节点和边上。
  2. **清理视觉噪音（最立竿见影的观感提升）**：
     - **默认隐藏「已断开」连线与节点**（`hideOffline` 默认为 `true`），保留顶部醒目的琥珀色胶囊 `20 个已断开，待确认` 作为唯一入口，点击后打开抽屉或临时切换「离线审核模式」高亮显示。仅此一项，画布瞬间清爽 50%。
     - **大幅精简线型**：12 种线型收束为 4 类核心语义（实线=活跃流量、虚线=非活跃/部署、红/黄=异常与故障路径、图钉=手工），去掉肉眼难以区分的多种微差虚线。
     - **修复跨框穿行路由**：在 `infra` 视图中，禁止跨行连线垂直穿透下方主机框内部，改为沿主机框外侧间隙/外围走廊绕行；对 `node-01` 这类单机高密度服务带，取消 `MAX_DEPTH=5` 的硬换行压扁，允许框内调用子图走紧凑 Dagre 或默认将同主机 10+ 服务折叠为「服务组」按需展开。
  3. **终结「全图省略号」与重复主机框迷惑**：
     - 放宽卡片宽度或改为**自适应宽度（184px～240px）**，重构 `frameLabels()`（[Canvas.tsx L545](web/src/pages/topology/Canvas.tsx#L545)）：对 `nginx@c82833f...`、`mysql@b856bf...`、`kafka@kafka:9092` 拆出干净的主标题（`nginx`、`mysql`、`kafka`），把容器短 ID / 端口 / 实例标识放到**第二行等宽副标题**；同一主机内同名多实例展示端口号或副本角标（如 `postgresql :5432`），避免两个一模一样的 `postgresql@po...`。
     - 对重复同名主机（如两个 `node-02`），在框标题默认露出 IP 与在线状态标签，并在未纳管/离线旧框上弱化边框或提示合并。
  4. **调整默认入口与焦点探索**：
     - 存在调用链数据时，提供一键直达或记住用户上次视图，并在 `flow` 视图同列内**按 QPS 从高到低排序**（借鉴 Horizon UI，把核心业务主干拉直置顶）。
     - 在右侧 [NodePanel.tsx](web/src/pages/topology/NodePanel.tsx) 增加**「仅看此节点 ±1 / ±2 跳」**焦点按钮，替代全图 73 节点干瞪眼。

#### 3. 立即修复「调用链瀑布」的渲染 Bug 并重构为左右分栏专业工作台
- **现状痛点**：[traces.png](docs/images/traces.png) 耗时文字截断糊成一团、0ms 刻度全重复、上下分栏只能看 5 行 Span、视角单一。
- **具体改造**：
  1. **立刻修两个低级视觉 Bug**：
     - [TraceWaterfall.tsx L104-L108 & L230-L245](web/src/pages/telemetry/TraceWaterfall.tsx#L230-L245)：把时间条高度从 `h-2.5`（10px）加高到 `h-[18px]`（18px，圆角 4px），或彻底放弃「文字塞进细条里」，统一把耗时数值放在条右侧（靠右边缘时放条左侧），彻底消除 16px 暗字盖 10px 细条的截断感。
     - 当 `totalDurationMs < 0.01` 时改用微秒（`µs`）格式化，或仅在首尾显示 `0` 与 `< 0.01ms`，避免 [zh-TW/traces.png](docs/images/zh-TW/traces.png) 出现 5 个一模一样的 `0.00 毫秒`。
  2. **版式从「上下分栏」改为「左列表（320～360px 可折叠）+ 右全高瀑布 + 点 Span 出右侧/底部抽屉」**：
     - 宽屏（≥1280px）下，右侧瀑布能一次展示 20～30 个 Span，不再在 370px 列表底下的窄缝里憋屈滚动；左侧列表每行做成紧凑两行卡（第 1 行：入口操作名 + 状态点 + 耗时胶囊；第 2 行：时间 + 跨度数 + 微型相对耗时进度条，方便一眼挑出最慢的 Trace）。
  3. **补齐 APM 核心分析视图与信息密度**：
     - 瀑布顶部加**服务色标图例条**（点击某服务可高亮其全部 Span）；
     - 增加视图切换：**瀑布树（Tree） | 耗时排行表（Table，可按自身耗时/总耗时降序） | 服务/组件耗时占比（Statistics）**；
     - 增加**关键路径高亮开关**（仅高亮阻塞总耗时的关键 Span，其余降不透明度）与**父节点折叠/展开箭头**；
     - 筛选栏补齐：**端点名（Root/Span Name）**、**Trace ID 直达框**、**耗时区间（最小～最大）**、**Tag 键值过滤**。

---

### P1（中高收益，打通排障最后一公里，成本低）

#### 4. 打通「日志 ↔ 链路」原地闭环（不跳页、不藏入口）
- **链路内原地看日志**：在 [TraceDetail.tsx](web/src/pages/telemetry/TraceDetail.tsx) 的右侧/下方增加「关联日志」页签（带条数角标，如 `关联日志 (12)`），并在单个 Span 详情抽屉内列出该 Span 时间窗口 + 同 `trace_id` 的日志行，保留「在日志页打开」作为放大逃生舱，不再强迫用户跳离瀑布。
- **日志列表行直接露出 Trace 入口**：在 [LogsPage.tsx](web/src/pages/telemetry/LogsPage.tsx#L232-L246) 的列表行（无需展开！）为含 `trace_id` 的日志直接挂一个紧凑图标徽标（如 `Trace 5c3bedc…`），点击可**右侧抽屉原地预览瀑布**或直达调用链页。

#### 5. 升级「服务列表页」的信息密度与排障效率
- 在 [ServicesPage.tsx](web/src/pages/telemetry/ServicesPage.tsx) 表格增加**列头排序**（默认异常优先，支持按请求量、错误率、P99、Apdex 一键降序）。
- 把当前单调的「错误率趋势」绿线升级为**双指标微图或可切换微图（延迟 + 错误率）**，支持鼠标悬浮显示峰值与时间点。
- 为 eBPF（OBI/Beyla）来源服务与存在采样的服务增加清晰徽标提示（呼应 [对标-SkyWalking-APM.md](docs/设计/对标-SkyWalking-APM.md#L104-L108) 第 5 项），避免用户误判数据缺失。

---

### P2（锦上添花的观感与专业度打磨）

#### 6. 图表体验、多语言细节与主题补齐
- **多序列图例优化**（[TimeSeriesChart.tsx L126-L137](web/src/pages/telemetry/TimeSeriesChart.tsx#L126-L137)）：像 [host.png](docs/images/host.png) 容器指标有 15+ 序列时，底部横向折行图例会裁切且难对照，建议改为可点击单选高亮（Solo）的紧凑图例，悬浮时用跟随鼠标的浮动 Tooltip 按值降序展示 Top 8 序列。
- **补齐亮色主题**：深色模式平时很酷，但在投屏汇报、白板复盘、强光值班室下可读性明显吃亏（特别是拓扑细线与低对比灰字），基于现有全站唯一 `@theme` token（[styles.css](web/src/styles.css)）扩展一套亮色 token 成本可控。
- **清理 i18n 细节瑕疵**：修复英文环境下主机安全/事件标题残留中文（[en/host.png](docs/images/en/host.png)），并将繁体中文中的「例項」校准为业界通用的「實例」。

---

## 七、总结一句话给决策参考

Picus 目前的 UI **工程底子很干净、暗色质感在线、AI 调查与主机运维页面完成度很高**，但在 **APM 这条垂直赛道**上，还停留在「把 Prometheus / Tempo / Loki 接进来并画出一张资产连接图」的阶段。要真正让用户觉得「Picus 的 APM 和拓扑比 SkyWalking 更顺手、更好看」，最关键的不是炫技，而是做好三件事：
1. **让拓扑活起来**：把默认断开蜘蛛网收起来，把 QPS / 延迟 / 错误率红线画到边上，把 184px 全截断的卡片名字理顺；
2. **让服务详情页名副其实**：把多分位曲线、延迟热力图、慢端点 Top N 和实例对比真正画出来；
3. **让调用链瀑布好用起来**：先修掉文字压细条的视觉 Bug，再改成左右大空间分栏 + 多视图统计 + 原地关联日志。
