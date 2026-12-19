<div align="center">

<img src="web/public/favicon.svg" alt="" width="72" height="72">

# Picus

[English](README.en.md) | 简体中文 | [繁體中文](README.zh-TW.md)

**告警一响，AI 沿着拓扑取证，把「根因、证据、还缺什么」摆到你面前。结论人工确认，操作人工审批。**

[![version](https://img.shields.io/badge/version-v0.1.3-2EA44F?style=flat)](https://github.com/shenhui027-arch/Picus/releases/tag/v0.1.3)
[![server](https://img.shields.io/badge/server-Go%201.27-00ADD8?style=flat&logo=go&logoColor=white)](server/go.mod)
[![web](https://img.shields.io/badge/web-React%2019%20%C2%B7%20TypeScript-2F74C0?style=flat&logo=react&logoColor=white)](web/package.json)
[![database](https://img.shields.io/badge/database-PostgreSQL-4169E1?style=flat&logo=postgresql&logoColor=white)](docs/蓝图.md)
[![observability](https://img.shields.io/badge/observability-Prometheus%20%C2%B7%20Loki%20%C2%B7%20Tempo-E6522C?style=flat&logo=prometheus&logoColor=white)](docs/部署.md)
[![edge](https://img.shields.io/badge/edge-systemd%20%C2%B7%20Kubernetes-326CE5?style=flat&logo=kubernetes&logoColor=white)](docs/Edge-Kubernetes.md)
[![deploy](https://img.shields.io/badge/deploy-Docker%20Compose%20%C2%B7%20offline-2496ED?style=flat&logo=docker&logoColor=white)](docs/部署.md)
[![i18n](https://img.shields.io/badge/UI-%E7%AE%80%E4%BD%93%20%C2%B7%20%E7%B9%81%E9%AB%94%20%C2%B7%20English-8A63D2?style=flat)](docs/界面导览.md)

[从告警到处置](#从告警到处置) · [为什么选 Picus](#为什么选-picus) · [特色能力](#特色能力) · [截图](#截图) · [支持的组件与版本](#支持的组件与版本) · [快速开始](#快速开始) · [架构](#架构) · [已知限制](#已知限制) · [文档](#文档) · [路线图](#路线图) · [更新日志](CHANGELOG.md)

</div>

Picus（啄木鸟）是自托管、纯内网可用的智能运维平台。它接入你已有的 Prometheus、Loki、Tempo、Alertmanager、Grafana，把主机、容器、Kubernetes、网络设备、数据库与中间件、服务**自动连成一张实时拓扑**；告警来了，AI 沿着拓扑和证据一路查下去，给出**带引用号的根因报告**；证据不够时，它直接写出「还缺什么」，而不是编一个答案。

![事件详情：根因报告、根因候选、推翻尝试与带引用号的证据，右上角标明用时、工具调用次数与 token](docs/images/incident.png)

> [!NOTE]
> Picus 当前最新正式发布为 **v0.1.3**（平台与 Edge 同为 `0.1.3`，主分支正持续推进 `0.1.4-rc` 迭代）：真实模型 17 题回放通过率已升至 **95.8%**（根因命中 42/42），支持调查中实时并入新事件与模型不可用时的「仅算法」报告；拓扑提供架构（含编辑模式）、链路、部署三类视图；Edge 按机器自动合并并支持容器内 RTT 取样；新增变更沉淀成技能、周期基线与缓慢增长异常规则包、调用链火焰图与跨主机终端工作台（60 秒断线续连、广播输入）。变更见[更新日志](CHANGELOG.md)，安装包见 [Releases](https://github.com/shenhui027-arch/Picus/releases/tag/v0.1.3)。界面提供简体中文、繁體中文与 English 三种语言。

## 从告警到处置

Picus 把一次故障处理拆成四段，每一段都有据可查。

| 发现 | 关联 | 调查 | 处置 |
|---|---|---|---|
| **拓扑自动生成**<br>调用链、Edge、SNMP / LLDP / ARP、Kubernetes 四类来源融合成一张图；服务下线立刻显示「断开」，影响面一眼可见。不用手工画图，也不用维护 CMDB。 | **一个故障只查一次**<br>相关告警按拓扑、调用依赖、同主机等关系**融合成故障组**，一组只调查一次；报告给出根因对象、候选排序，并交代同期告警的关系。 | **有证据才下结论**<br>每条依据带引用号，可展开原始结果；AI 先尝试**推翻**排第一的候选，证据不足就写「无法确定」并列出缺口。 | **改动全部人工审批**<br>清理文件、重启服务、远程终端都是审批单；终端按时间窗开出，**全程录制、可回放**，申请 root 的终端不能自批。 |

## 为什么选 Picus

| 你今天的处境 | 常见做法 | Picus 的做法 |
|---|---|---|
| 一个故障同时炸出十几条告警，各发各的 | 人工看群里的刷屏，靠经验猜哪条是起因 | 告警按拓扑与依赖**融合成故障组**，标出主事件，一组只调查一次 |
| 拓扑图靠人画、靠 CMDB，永远落后一步 | 手工维护，或只看单一来源的调用链 | 调用链、Edge、SNMP / LLDP / ARP、Kubernetes **多源自动发现**，每条连线记录来源与最后发现时间 |
| AI 给了个结论，却没人敢信 | 一段不带出处的自然语言 | 依据逐条带引用号；**推翻尝试**、盲区、缺口都写在报告里；知识库只当参考，要拿这次的指标、日志、调用链核对 |
| 想让 AI 查 MySQL、Redis、Kafka，主机上没装客户端 | 让运维手动装 CLI，或给模型一个能乱写的 shell | **Edge 内置原生协议客户端**，33 个组件目录、510 项只读操作，按版本自动选写法，边界由框架强制 |
| 排障要进服务器敲命令，事后没人说得清敲了什么 | 共享堡垒机账号，录屏靠另一套系统 | 终端按**审批时间窗**开出，全程录制可回放；等同 root 的账号有明确提醒 |
| 内网环境装不了、升级不了 | 依赖公网镜像与云服务 | 平台与 Edge 都能**纯内网离线安装**，K8s 版 Edge 镜像随发布包提供 |

## 特色能力

### 拓扑：自动识别，断开即显示

![拓扑调用流视图：沿调用方向从左到右排布，连线上的数字是承载的调用数，红色高亮是影响链路，虚线表示已断开](docs/images/topology.png)

![拓扑分层视图：按主机分组的服务、中间件与工作负载，应用分组框内的组件按层摆放](docs/images/topology-layers.png)

- **四类来源，自动融合**：调用链服务图、Edge 上报（进程、监听端口、连接、LLDP、ARP、容器）、SNMP、Kubernetes。同一个中间件被调用链和 Edge 同时看到，会合并成一个节点。
- **断开即显示**：超过来源新鲜度窗口没再被看到的连线立刻变成灰色虚线并标「下线」；来源本身看不了（Edge 离线、查询失败）时标「无法确认」，而不是误报断开。
- **影响面**：从任意节点查看上下游，节点面板直达指标、日志与调用链；承载流量的连线会显示「最后一次流量」。
- **多种视图，同一份数据**：提供架构视图（支持拖拽布局、改名、隐藏、合并与归入应用的编辑模式）、链路视图与部署视图，健康分正常、异常、无法确认三档，没有调用关系的孤立组件可折叠收起；不同视图的影响链路来自同一份计算，切换视图不会得出两种结论。
- **厂商档案**：SNMP / LLDP 识别的设备按内置厂商档案归类，现场可用 `catalog.d/snmp-profiles/` 补充。

### AI 调查：告警融合 + RCA 算法 + 多专家取证

![另一起事件的根因报告：定位到被拒绝的 webhook 通知，并逐条列出带引用号的依据](docs/images/incident-2.png)

- **先算法、后模型**：告警进来先不调模型，系统把日志、指标、调用链提炼成证据，用 RCA 算法排出**根因候选**（含异常起点、调用链错误摘要），模型在候选上解释、取舍、补查，最后由系统**校验**模型提交的报告。
- **故障组**：同一对象、拓扑相邻、调用依赖、同一主机、网络相连、标签与时间接近，各有分数，够了并入同组；自动调查以组为单位，并先等相关告警到齐再开始。报告里的「同期告警」写明它们与这次故障的关系：起因、同一根因的表现、无关、判断不了。
- **多专家取证**：协调者加 SRE、网络、数据库三个专家智能体，调用的每个工具都留痕。
- **不确定就说不确定**：基线不足、证据冲突或算法候选没命中时，报告写「根因不在算法候选中」或「无法确定」，并给出缺口，人工决定下一步。
- **结论人工确认**：报告标「待确认」，点「确认根因」「不是这个原因」或「重新分析」；确认后的报告还能存为知识库案例。
- **可回归**：`picus eval` 用内置的 12 道仿真题与导出的真实调查回放，改了提示词或换了模型之后可以回归调查质量。
- **延迟类故障取传输层证据**：延迟类告警进来，系统自动运行「接口延迟升高排查」技能自带的只读脚本，在调用端、接收端或代理段取 TCP RTT；Edge 每分钟记录各链路的 RTT，调查拿故障前同一链路的逐分钟历史，按「持续偏离」判定，而不是看一眼就下结论；跨对端、端口聚合的数据只当旁证。调用端在容器里看不到时，改在接收端取样；主备代理取同一实例。验收中 F-07（MySQL 网络延迟 300ms）根因判对。
- **取证交给脚本，不靠提示词叮嘱**：模型容易漏做的诊断动作，改成技能脚本加「按条件自动运行」；Edge 内置的技能脚本按 SHA-256 白名单默认放行，只运行哈希一致的内置只读脚本，自定义脚本仍要显式开启 `--allow-skill-scripts`。
- **质量有数**：真实模型 17 题回放通过率由 84.3% 升至 95.8%，根因命中 42/42；工具通过 `search_tools` 按需加载。时序证据会标出数据缺口并禁止跨缺口推断；调查进行中新并入故障组的告警会实时送进正在跑的调查，模型不可用时仍会给出「仅算法」报告。

### 页面产物：报告就是页面，导出即可贴 PPT

![报告看板：标题即结论，下面是依据、缺口、核验数，以及排序、时间线与属性面板](docs/images/report.png)

| | |
|---|---|
| ![报告画廊：调查报告、简报、对话生成的看板集中在一处，每张卡片是页面缩略图](docs/images/reports.png) | ![16:9 导出视图：一页一个结论，浅色主题，可下载离线 HTML 或另存为 PDF](docs/images/report-slides.png) |

- **痛点**：调查结论散在聊天记录和长文里，写周报要重新整理，贴进 PPT 还得手工截图。
- **做法**：调查报告、简报和对话里生成的看板，都做成由积木块拼成的结构化页面；标题就是结论，依据带真实查询结果。页面进画廊，可对比版本差异、订阅、存成个人模板。
- **导出**：单个面板可导出 2x PNG 或 SVG；整份可导出 16:9 多页 HTML 或 PDF，浅色主题，直接贴进 PPT。
- **差异**：页面由工作流的「生成页面」步骤与简报预设按计划产出，不用人手排版；内容来自查询结果，不是模型自由发挥的文字。

### 有迹可循：每个说法都能追到出处

![AI 助手：只读技能工具查询 MySQL，回答里的每个数字都带 [E4] 这样的引用号，并单列「未能确认的部分」](docs/images/assistant.png)

| | |
|---|---|
| ![文档检索：关键词命中 Runbook，右侧读出整节](docs/images/docsearch.png) | ![知识库问答：回答按 Runbook 步骤列出，事实带 [E1] 引用号，并要求补充应用名与时间窗](docs/images/assistant-kb.png) |

- **引用号**：调查报告与对话回答里，事实后面跟 `[E4]` 这样的证据号，对应本次取回的原始工具结果，可展开核对。
- **知识库只作参考**：Runbook、SOP、历史案例可检索，命中后读出整节；AI 被要求拿这次的指标、日志、调用链去核对，与证据冲突时以证据为准。支持 Markdown、纯文本、Word、PDF，离线关键词检索，可选向量语义检索。
- **代码图谱与版本追溯**：代码仓库作为只读来源，建 Go、Python、JavaScript、TypeScript、Java 的代码图谱，可查定义、查引用，按版本实时读取源码，做版本比较与引入、修复追溯；报告按提交、文件和行号链接回出处。
- **复盘沉淀**：事件恢复后可写复盘，AI 起草、人确认，再存为知识库案例，下一次调查会检索到相似历史。

### 终端申请、审批与录屏回放

![远程终端：每个申请显示设备、申请人、审批人、登录用户（root 有醒目标记）、时间窗与会话数](docs/images/terminal.png)

| | |
|---|---|
| ![审批中心：目录动作与终端申请在同一处审批，状态一目了然](docs/images/approvals.png) | ![录屏回放：按时间轴重放会话里敲过的命令与输出](docs/images/terminal-replay.png) |

- **申请 → 审批 → 时间窗**：在已开启终端的 Edge 主机上申请一个时间窗，审批通过后才开出交互 shell；可按 Edge 的设置允许上传、下载。
- **全程录制、可回放**：每个会话都被录制，可回放，管理员也可强制结束会话。
- **root 有专门的把关**：登录用户是 root、或属于 docker、wheel 这类等同 root 的组时，必须显式勾选「允许 root」，列表上以 root 标记显示；默认禁止自批，申请 root 的终端即使开启自批也不能自己批。
- **审批中心统一管理**：目录动作（重启服务、清理旧文件、收集诊断信息）、终端申请、外部 MCP 写工具调用，都在同一处审批，24 小时未处理自动过期，并记入审计。

### Edge 原生只读技能工具：不装客户端，按版本自适应

![技能：43 个内置技能，每张卡片列出它会用到的工具与启用状态](docs/images/skills.png)

- **不用在主机上装 mysql、redis-cli、kafka 命令行**：Edge 进程内置 Redis、MySQL 协议、PostgreSQL、Kafka、ZooKeeper 与 HTTP 的原生客户端。组件跑在容器里、主机很精简，也能连。
- **按版本区间维护**：操作是「组件 → 操作 → 变体」，变体带版本区间与特征（如 MySQL / MariaDB / Galera、Redis / Valkey、Kafka KRaft / ZooKeeper）；Edge 取一次版本后选变体，结果头写明组件、版本与所选变体。
- **模型可以自己写查询，但边界由框架守**：每个组件有诊断查询入口；SQL 只放行 SELECT、列出的 SHOW 与不带 ANALYZE 的 EXPLAIN；HTTP 只放行登记的只读路径；不读业务数据，口令与令牌被遮蔽；连续失败 3 次后直接「写进缺口」，不死循环。
- **只连登记过的地址**：地址比对在 DNS 解析之前进行，平台下发的工具只能说组件和连接名，给不了地址。
- **43 个内置技能**，按 Agent Skills 规范以目录加载，可上传自建技能包。

### 主机安全与巡检：只检测、不处置

![主机安全：按级别与类别列出隐患，点开看证据、基线与关联拓扑](docs/images/security.png)

- Edge 按规则只读地扫描主机，分安全、故障、异常、恶意程序四类，覆盖 OOM 杀进程、敏感端口对外监听、操作系统已停止维护、SSH 允许 root 直接登录等；每条隐患带证据与基线，可「确认为正常」「忽略」或复查。
- 上报门槛与定级可在界面调整，也可写进 `catalog.d/host-checks/`。
- 定时巡检与报告、工作流（手动 / 事件 / 定时触发，动作走审批）、IM 机器人（钉钉、飞书、企业微信）、MCP（接入外部服务，本平台的只读工具也以 MCP 对外提供）。

![工作流运行：手动触发，并行查设备与事件，再由 AI 汇总成简报；每个节点显示执行状态](docs/images/workflow-run.png)

### 不挑环境

- **纯内网离线安装**：平台与 Edge 都有离线包；K8s 版 Edge 镜像（amd64 与 arm64）随发布包提供。
- **Edge 兼容多种 Linux**：主机版支持 CentOS 7 等老系统，也支持新系统；按能力探测，不依赖某个发行版的特性。
- **复用你已有的监控**：专业指标取自你的 Prometheus 与 Grafana，Picus 不打包也不重写采集套件。
- **三语界面**：简体中文、繁體中文、English。

## 截图

| 首页 | 拓扑 |
|---|---|
| ![首页：进行中的事件、活跃告警、资产健康与最近变更](docs/images/home.png) | ![拓扑：多源融合的服务、中间件与连线](docs/images/topology.png) |
| **事件与调查报告** | **AI 助手** |
| ![事件详情中的根因报告](docs/images/incident.png) | ![对话回答带引用号与缺口](docs/images/assistant.png) |
| **主机详情** | **服务监控** |
| ![主机详情：指标趋势、事件、重启记录、主机安全与最近变更](docs/images/host.png) | ![服务监控：请求量、错误率、P99 延迟与未接入调用链的组件存活判断](docs/images/services.png) |
| **Kubernetes** | **远程终端** |
| ![Kubernetes 概览：节点就绪、Pod、工作负载健康与近期警告事件](docs/images/kube.png) | ![远程终端：审批时间窗与 root 标记](docs/images/terminal.png) |
| **技能** | **主机安全** |
| ![43 个内置技能](docs/images/skills.png) | ![主机安全隐患列表](docs/images/security.png) |
| **调用链** | **登录页** |
| ![调用链：按服务、状态、耗时筛选，下方展示跨度瀑布](docs/images/traces.png) | ![登录页](docs/images/login.png) |
| **知识库** | **文档检索** |
| ![知识库：导入的 Runbook 与 SOP，显示类型、维护人与索引状态](docs/images/knowledge.png) | ![文档检索：关键词命中，右侧读出整节](docs/images/docsearch.png) |
| **审批中心** | **工作流运行** |
| ![审批中心：待审、已完成与已过期的动作和终端申请](docs/images/approvals.png) | ![工作流：手动触发、并行取数、AI 汇总，节点显示执行状态](docs/images/workflow-run.png) |
| **终端会话** | **录屏回放** |
| ![终端会话：申请、审批、登录用户与终端在线状态](docs/images/terminal-session.png) | ![录屏回放：按时间轴重放会话](docs/images/terminal-replay.png) |
| **报告画廊** | **报告看板** |
| ![报告画廊：调查报告、简报与对话看板的缩略图](docs/images/reports.png) | ![报告看板：结论、依据、缺口、排序与时间线](docs/images/report.png) |
| **16:9 导出视图** | **服务 APM** |
| ![16:9 导出视图：一页一个结论，可下载离线 HTML 或另存为 PDF](docs/images/report-slides.png) | ![服务 APM：请求、错误率、P95 延迟、Apdex、延迟热力图与端点排行](docs/images/apm.png) |
| **观测总览** | **拓扑分层视图** |
| ![观测总览：拓扑、服务健康与数据源的概况](docs/images/overview.png) | ![拓扑分层视图：按主机与层分带的服务、中间件与工作负载](docs/images/topology-layers.png) |

每个主要页面的说明见[界面导览](docs/界面导览.md)。截图取自一套真实的验收环境，主机名与 IP 已做替换；控制台界面目前只有深色主题，报告导出为浅色主题。

## 支持的组件与版本

Edge 原生只读技能工具覆盖 **33 个组件目录、510 项只读操作**（含 MariaDB、Percona、Valkey、OpenSearch 等衍生版本）。下表的版本是在容器中**逐个变体实跑通过**的版本，没有实测的组件和版本不在表中；已纳入目录但尚未补齐容器实测的 SQL Server、Oracle、MongoDB、etcd、RocketMQ 暂未列入下表。完整清单与每个组件的操作数见[支持的组件与版本](docs/支持的组件.md)。

| 类别 | 组件 | 实测版本 |
|---|---|---|
| 数据库 | MySQL | 5.7、8.0、8.4、9.7、26.7 |
| | MariaDB / PXC（Galera） | MariaDB 10.6、11.4，PXC 8.0 |
| | PostgreSQL | 13、16、17、18（含 16 级联备库） |
| | TiDB + PD | 7.5、8.5 |
| | StarRocks | 3.3、4.0 |
| | ClickHouse | 22.8、25.8 |
| | ProxySQL / MySQL Router / Orchestrator | ProxySQL 2.7；Router 8.0.32、8.4.10、9.5.0；Orchestrator 3.1.4、3.2.4 |
| 缓存与消息 | Redis / Valkey | Redis 6、7、8（含集群）；Valkey 8.1、9.0 |
| | Kafka | 3.7（ZooKeeper 模式）、3.9（KRaft）、4.1 |
| | RabbitMQ | 3.8、3.12、4.1 |
| | ZooKeeper（含 AdminServer） | 3.9 |
| 搜索 | Elasticsearch / OpenSearch | ES 7.17、8.19；OpenSearch 1.3、2.19 |
| 网关与注册 | nginx | 1.20、1.28 |
| | HAProxy | 2.2、3.0、3.1 |
| | Nacos | 1.4.7、2.4.3、3.0.3 |
| | Eureka | eureka-core 1.10（Boot 2.7）、2.0（Boot 3.3） |
| | keepalived | 1.3.9、2.2.8 |
| 调度 | DolphinScheduler | 3.1.9、3.2.2、3.3.2 |
| 可观测 | Prometheus | 2.45、3.5 |
| | Alertmanager | 0.25、0.28 |
| | Grafana | 9.5、11.0 |
| | Loki | 2.9、3.4 |
| | Tempo | 2.3、2.7 |
| | OpenTelemetry Collector | 0.96、0.158 |
| 运行时 | Docker | 20.10、27.5 |

Doris 目前**没有**原生只读操作；SQL Server、Oracle、MongoDB、etcd、RocketMQ 的容器实测版本待补，见[路线图](#路线图)与[支持的组件与版本](docs/支持的组件.md)。

## 快速开始

前置条件：Linux（x86_64 或 aarch64）、Docker Engine 20.10+ 与 compose 插件 2.24+；内存 4 GB（不装自带可观测栈时 2 GB），数据盘可用 20 GB。被管机器不需要开任何入站端口，只需能连到控制台地址。

从 [Releases](https://github.com/shenhui027-arch/Picus/releases/tag/v0.1.3) 下载 `picus-0.1.3-linux-amd64.tar.gz`，用附件里的 `.sha256` 核对，然后：

```bash
tar xzf picus-0.1.3-linux-amd64.tar.gz && cd picus-0.1.3-linux-amd64
sudo sh install.sh install
```

**纯内网离线**：把 `picus-0.1.3-linux-amd64.tar.gz`、`picus-0.1.3-images-amd64.tar.gz` 及它们的 `.sha256` 拷进内网，执行：

```bash
sudo sh install.sh install --bundle picus-0.1.3-images-amd64.tar.gz
```

装好后，浏览器打开 `http://<服务器地址>:5280`，用 `admin` 登录。`application.yaml` 里的 `security.initial_admin_password` 留空时，初始密码是产品默认值 `123456`，**请登录后立刻修改**。接着在「设置 → Edge 代理」生成一次性令牌，在被管机器上执行页面给出的安装命令；在「设置 → 模型」配置大模型，调查与对话才会启用。

Kubernetes 节点可用 DaemonSet 部署 Edge，离线镜像为 `picus-edge-0.1.3-oci.tar`，步骤见 [docs/Edge-Kubernetes.md](docs/Edge-Kubernetes.md)。同一节点可同时装主机版和 DaemonSet 版，平台归成一台设备并自动分工，见[同一节点装两种 Edge](docs/部署.md#同一节点装两种-edge)。端口、数据目录、备份与恢复、升级、卸载、TLS、Edge 安装参数见 [docs/部署.md](docs/部署.md)。

从源码起开发栈：

```bash
docker compose -f deploy/compose.yaml --env-file deploy/config/dev/compose.env --profile demo up -d --build
```

控制台在 `http://127.0.0.1:5280`；`--profile demo` 会多起演示负载与模拟交换机。

## 架构

```mermaid
flowchart LR
  subgraph Managed[被管环境]
    EH[Edge 主机版<br/>systemd]
    EK[Edge Kubernetes 版<br/>DaemonSet]
    SW[网络设备<br/>SNMP / LLDP]
    APP[业务服务<br/>OTLP]
  end
  subgraph Picus[Picus 平台 · Docker Compose]
    PS[picus<br/>API · 调查 · 融合 · 拓扑 · 控制台]
    PG[(PostgreSQL)]
    OBS[Prometheus · Alertmanager<br/>Loki · Tempo · Grafana]
    OC[OTel Collector]
  end
  EH -->|出站连接 · 上报与任务| PS
  EK -->|出站连接 · 上报与任务| PS
  EH -.->|只读采集| SW
  APP --> OC --> OBS
  OBS -->|告警 webhook| PS
  PS --> PG
  PS -->|查询| OBS
  PS -->|对话与调查| LLM[[大模型服务]]
  PS --> IM[钉钉 · 飞书 · 企业微信]
  User[浏览器 / MCP 客户端] --> PS
```

- **平台**：Go 服务，内嵌构建好的 React 控制台，默认一个端口（5280）；元数据、记忆、案例都存 PostgreSQL。
- **Edge**：被管机器主动向平台发起出站连接，不需要入站端口；平台经 Edge 下发只读技能工具、动作与终端。
- **可观测栈**：自带 Prometheus、Alertmanager、Loki、Tempo、Grafana 与 OTel Collector；也可以不装，接入你已有的（`--no-observability`）。
- 详见 [docs/蓝图.md](docs/蓝图.md) 与 [docs/设计/](docs/设计/)。

## 配置要点

所有通用配置都在一个 `application.yaml` 里（安装目录下，权限 600），改完执行 `sudo sh /opt/picus/install.sh apply` 生效；规则类的现场补充放 `catalog.d/` 目录，不进 compose 与 `.env`。

| 想做的事 | 在哪里 |
|---|---|
| 换端口、绑定地址、数据目录、内网镜像仓库 | `install.sh install` 的 `--port`、`--data-dir`、`--registry` 等选项，详见 [docs/部署.md](docs/部署.md) 第 3 节 |
| 初始管理员密码、告警 webhook 令牌 | `security.initial_admin_password`、`security.alert_webhook_token` |
| 告警融合的打分与阈值 | `fusion` 一节；现场覆盖放 `catalog.d/fusion/` |
| 自动调查的级别、等待时间 | 「设置 → 自动调查」与 `investigation` 一节 |
| 是否允许自批 | `approval.allow_self_approval`（默认关闭） |
| 主机安全的总开关、事件级别、保留天数 | `host_security` 一节 |
| 补充 SNMP 厂商档案、主机检查、组件识别、技能操作 | `catalog.d/snmp-profiles/`、`host-checks/`、`components/`、`skill-ops/` |
| 模型 | 「设置 → 模型」 |

完整配置项见 [docs/部署.md](docs/部署.md) 第 16、18 节。

## 已知限制

以下是当前版本（0.1.3+ / 0.1.4-rc 基线）已知的限制：

- 链路 RTT 的「持续升高」判定依赖故障前至少 30 分钟的同链路历史；短连接链路历史稀疏时判为基线不足，此时依靠现场取样与模型推理。
- 工具已改为按需加载并将单次调查平均输入压缩到约 32 万 token（含缓存），但仍高于 25 万以下的目标；个别调查首轮会在 token 预算内得不出结论，由补充调查补上；`v0.1.3` 在首轮前按模型上下文进一步裁剪预取内容，继续优化中。
- 异常规则需要至少半天的历史数据才开始判定；新接入的服务在此之前只有静态告警。
- 内置规则包的名称与注解只有简体中文。
- 在未关联事件的对话里提出的处置不会出现在该事件的复盘里。
- 磁盘写满时，`HostDiskSpaceCritical` 触发偏晚（验收中 10 分钟内只触发了 `HostDiskSpaceLow`）；调查的根因缺少文件级明细。
- 同一台主机上并发的技能工具调用会被拒绝，模型会自行重试。
- P4 级别事件（例如 Pod 持续重启）默认不触发自动调查。
- 主机检查产生的事件标题目前只有中文。
- Kubernetes 里 Deployment 的 Pod 重建后，拓扑中出现新节点，旧节点显示下线，前后的历史不连在一起。
- 没有实测的组件与版本不提供原生只读操作，超出已核实范围时退回诊断查询；Doris 因测试宿主不满足条件暂未覆盖。
- 控制台界面目前只有深色主题（报告导出为浅色主题）。
- 文档目前只有简体中文，界面与本页提供三语。
- 平台不做值班排班、不打包被管主机的指标采集套件，详见 [docs/蓝图.md](docs/蓝图.md) 第 8 节。

## 文档

| 文档 | 给谁看 |
|---|---|
| [界面导览](docs/界面导览.md) | 想先看看长什么样：每个主要页面的截图与说明 |
| [支持的组件与版本](docs/支持的组件.md) | 技能工具覆盖哪些组件、哪些版本、各有多少操作 |
| [使用手册](docs/使用手册.md) | 使用者：按角色和页面说明在哪里、能做什么、要什么权限 |
| [部署](docs/部署.md) | 实施与运维：安装、离线安装、升级、备份、配置项、Edge 安装参数、告警规则、TLS |
| [Edge on Kubernetes](docs/Edge-Kubernetes.md) | 在 Kubernetes 里以 DaemonSet 部署 Edge |
| [蓝图](docs/蓝图.md) | 产品定位、架构、里程碑与现状 |
| [技能编写](docs/技能编写.md) | 编写自己的技能包 |
| [技能工具边界](docs/设计/技能工具边界.md) | 技能工具覆盖清单与只读边界设计 |
| [排障算法](docs/设计/排障算法.md) | 从证据到根因候选再到报告校验的完整链路 |
| [验证清单](docs/验证清单.md) | 需要真实环境才能确认的条目与验证步骤 |
| [更新日志](CHANGELOG.md) | 每个版本的变化 |

## 路线图

`v0.1.2` 与 `v0.1.3` 已落地变更沉淀成技能、按需工具加载、Edge 按机合并与容器内 RTT 取样、周期基线与缓慢增长异常规则包、调用链火焰图、跨主机终端工作台及自动化数据保留。下一阶段（`0.1.4` 方向，只列方向，不承诺日期）：

- **继续压缩调查成本**：进一步收紧上下文与工具结果，目标是将单次调查平均输入降至 25 万 token 以下，并减少首轮预算耗尽情况。
- **规则包多语言**：为内置异常规则包的名称与注解补充繁體中文与英文文案。
- **补齐组件容器实测**：完成 SQL Server、Oracle、MongoDB、etcd、RocketMQ（及 Doris 准入核实）的容器变体实测并纳入支持表。
- **生态与记录完善**：补充「最近变更」对 Kubernetes 工作负载版本变化的记录，并支持在审批门控制下于工作流与事件调查中调用外部 MCP 写工具。
