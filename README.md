<div align="center">

<img src="web/public/favicon.svg" alt="" width="72" height="72">

# Picus

[English](README.en.md) | 简体中文 | [繁體中文](README.zh-TW.md)

**从一次告警，查到一条慢请求。沿着拓扑核对指标、日志和调用链，逐条验证 AI 的判断。**

[![Picus 0.1.7](https://img.shields.io/badge/Picus-0.1.7-2EA44F?style=flat)](https://github.com/shenhui027-arch/Picus/releases/tag/v0.1.7)
[![server](https://img.shields.io/badge/server-Go%201.27-00ADD8?style=flat&logo=go&logoColor=white)](server/go.mod)
[![web](https://img.shields.io/badge/web-React%2019%20%C2%B7%20TypeScript-2F74C0?style=flat&logo=react&logoColor=white)](web/package.json)
[![database](https://img.shields.io/badge/database-PostgreSQL-4169E1?style=flat&logo=postgresql&logoColor=white)](docs/蓝图.md)
[![observability](https://img.shields.io/badge/observability-Prometheus%20%C2%B7%20Loki%20%C2%B7%20Tempo-E6522C?style=flat&logo=prometheus&logoColor=white)](docs/部署.md)
[![edge](https://img.shields.io/badge/edge-systemd%20%C2%B7%20Kubernetes-326CE5?style=flat&logo=kubernetes&logoColor=white)](docs/Edge-Kubernetes.md)
[![deploy](https://img.shields.io/badge/deploy-Docker%20Compose%20%C2%B7%20offline-2496ED?style=flat&logo=docker&logoColor=white)](docs/部署.md)
[![i18n](https://img.shields.io/badge/UI-%E7%AE%80%E4%BD%93%20%C2%B7%20%E7%B9%81%E9%AB%94%20%C2%B7%20English-8A63D2?style=flat)](docs/界面导览.md)

**[下载 v0.1.7](https://github.com/shenhui027-arch/Picus/releases/tag/v0.1.7)** · [从告警到处置](#从告警到处置) · [为什么选 Picus](#为什么选-picus) · [特色能力](#特色能力) · [交互式图表](#框选曲线带上慢请求一起追问) · [截图](#截图) · [支持的组件与版本](#支持的组件与版本) · [快速开始](#快速开始) · [架构](#架构) · [已知限制](#已知限制) · [文档](#文档) · [路线图](#路线图) · [更新日志](CHANGELOG.md)

</div>

Picus（啄木鸟）是一套可在内网自托管的智能运维平台。接入已有的监控和日志系统后，Picus 会把主机、容器、服务和依赖关系连成一张实时拓扑。告警触发时，AI 顺着依赖关系取证，在报告中列出可能的根因、证据和仍待核实的问题。你可以打开原始记录、框选异常时段继续追问，再决定是否确认结论或批准变更。

[![Picus 实时生成并使用 Intelligent UI 实录：从零提问、DeepSeek 流式出图、ViewSwitch 切换对比、拖动 What-If 滑块与现场生成 VisualCanvas 切换正常/阻塞态](docs/images/picus-v0.1.5-preview.gif)](https://github.com/shenhui027-arch/Picus/raw/refs/heads/master/docs/images/picus-v0.1.5-deepseek.mp4)

`order-api` 为什么突然变慢？这段实录从提问开始，依次展示实时生成的指标卡和趋势图、网关与数据库对比、调整连接池参数后的推演，以及选中数据后的追问。

[下载 36 秒实录 · MP4 · 60 帧/秒](https://github.com/shenhui027-arch/Picus/raw/refs/heads/master/docs/images/picus-v0.1.5-deepseek.mp4) · DeepSeek Flash 真实对话实时生成，使用合成数据。

## v0.1.7 更新

| 排障时要做什么 | 在 Picus 里怎么做 |
| --- | --- |
| 确认平台能否接流量 | 用 `/readyz` 检查数据库、迁移和恢复状态。返回 `degraded` 时，核心服务可用，但有可选数据源不可用。 |
| 判断故障是否真的恢复 | 分开查看故障前基线和故障期间的调用链。趋势图在缺测处断开，分组柱图区分缺失和零值。 |
| 决定是否重发通知 | 在「最近发送」查看每次尝试的回执。遇到「送达未确认」，先核对接收端，避免重复通知。 |
| 在站内查敏感问题 | 文档检索时选择「仅本地」，本次只查关键词，不把查询或候选片段发给向量和重排服务。 |

## 从告警到处置

Picus 把一次故障处理拆成四段，每一段都有据可查。

| 发现 | 关联 | 调查 | 处置 |
|---|---|---|---|
| **拓扑自动生成**<br>调用链、Edge、SNMP / LLDP / ARP、Kubernetes 四类来源融合成一张图，可查看依赖状态和影响面。不用手工画图，也不用维护 CMDB。 | **一个故障只查一次**<br>相关告警按拓扑、调用依赖、同主机等关系**融合成故障组**，一组只调查一次；报告给出根因对象、候选排序，并交代同期告警的关系。 | **有证据才下结论**<br>每条依据带引用号，可展开原始结果；AI 先尝试**推翻**排第一的候选，证据不足就写「无法确定」并列出缺口。 | **改动全部人工审批**<br>清理文件、重启服务、远程终端都是审批单；终端按时间窗开出，**全程录制、可回放**，申请 root 的终端不能自批。 |

![事件与 AI 调查](docs/images/incident.png)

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

### 拓扑自动发现与连接状态

![调用拓扑与右侧服务详情，展示请求速率、CPU 和内存趋势](docs/images/topology.png)

- **四类来源，自动融合**：调用链服务图、Edge 上报（进程、监听端口、连接、LLDP、ARP、容器）、SNMP、Kubernetes。同一个中间件被调用链和 Edge 同时看到，会合并成一个节点。
- **断开与无法确认**。超过来源的有效期且采集结果能确认连线消失时，连线变成灰色虚线并标「下线」。Edge 离线、查询失败或相关清单不完整时，缺少记录不能证明已断开。
- **影响面**：从任意节点查看上下游，节点面板直达指标、日志与调用链；承载流量的连线会显示「最后一次流量」。
- **多种视图，同一份数据**：提供架构视图（支持拖拽布局、改名、隐藏、合并与归入应用的编辑模式）、链路视图与部署视图，健康分正常、异常、无法确认三档，没有调用关系的孤立组件可折叠收起；不同视图的影响链路来自同一份计算，切换视图不会得出两种结论。
- **厂商档案**：SNMP / LLDP 识别的设备按内置厂商档案归类，现场可用 `catalog.d/snmp-profiles/` 补充。

### AI 调查：告警融合 + RCA 算法 + 多专家取证

![告警与事件](docs/images/events.png)

- **先算法、后模型**：告警进来先不调模型，系统把日志、指标、调用链提炼成证据，用 RCA 算法排出**根因候选**（含异常起点、调用链错误摘要），模型在候选上解释、取舍、补查，最后由系统**校验**模型提交的报告。
- **故障组**：同一对象、拓扑相邻、调用依赖、同一主机、网络相连、标签与时间接近，各有分数，够了并入同组；自动调查以组为单位，并先等相关告警到齐再开始。报告里的「同期告警」写明它们与这次故障的关系：起因、同一根因的表现、无关、判断不了。
- **多专家取证**：协调者加 SRE、网络、数据库三个专家智能体，调用的每个工具都留痕。
- **不确定就说不确定**：基线不足、证据冲突或算法候选没命中时，报告写「根因不在算法候选中」或「无法确定」，并给出缺口，人工决定下一步。
- **结论人工确认**：报告标「待确认」，点「确认根因」「不是这个原因」或「重新分析」；确认后的报告还能存为知识库案例。
- **调查回归**。用 `picus eval` 运行内置演练题或回放导出的调查，比较更换模型、调整提示词前后的结果。
- **延迟类故障取传输层证据**：延迟类告警进来，系统自动运行「接口延迟升高排查」技能自带的只读脚本，在调用端、接收端或代理段取 TCP RTT；Edge 每分钟记录各链路的 RTT，调查拿故障前同一链路的逐分钟历史，按「持续偏离」判定，而不是看一眼就下结论；跨对端、端口聚合的数据只当旁证。调用端在容器里看不到时，改在接收端取样；主备代理取同一实例。验收中 F-07（MySQL 网络延迟 300ms）根因判对。
- **取证交给脚本，不靠提示词叮嘱**：模型容易漏做的诊断动作，改成技能脚本加「按条件自动运行」；Edge 内置的技能脚本按 SHA-256 白名单默认放行，只运行哈希一致的内置只读脚本，自定义脚本仍要显式开启 `--allow-skill-scripts`。
- **补查证据**。调查引擎根据已收集的证据检查关键缺口，在预算允许时补查。模型不可用时保留算法报告，时序缺口会明确标注。

### 框选曲线，带上慢请求一起追问

在 P99 曲线上拖出一个时间段，再按住 Shift 选中表格里的两次慢请求。输入框会同时引用这 20 个采样点和两条请求记录。可以单独移除引用，或清空后重选，点击发送才会提交追问。

![Picus 中的 DeepSeek 回答，已框选延迟峰值和两行请求，等待发送追问](docs/images/interactive-ui.png)

*本地演示使用合成延迟数据，图表和表格由 Picus 根据 DeepSeek Flash 的实际返回渲染。*

### 页面产物：报告就是页面，导出即可贴 PPT

![调查报告与指标趋势](docs/images/report.png)

[查看 16:9 幻灯片预览](docs/images/slides.png)

| | |
|---|---|
| ![报告画廊](docs/images/reports.png) | ![调用链瀑布图](docs/images/traces.png) |

- **痛点**：调查结论散在聊天记录和长文里，写周报要重新整理，贴进 PPT 还得手工截图。
- **做法**：调查报告、简报和对话里生成的看板，都做成由积木块拼成的结构化页面；标题就是结论，依据带真实查询结果。页面进画廊，可对比版本差异、订阅、存成个人模板。
- **导出**：单个面板可导出 2x PNG 或 SVG；整份可导出 16:9 多页 HTML 或 PDF，浅色主题，直接贴进 PPT。
- **差异**：页面由工作流的「生成页面」步骤与简报预设按计划产出，不用人手排版；内容来自查询结果，不是模型自由发挥的文字。

### 有迹可循：每个说法都能追到出处

| | |
|---|---|
| ![知识中心](docs/images/knowledge.png) | ![服务 APM](docs/images/service.png) |

- **引用号**：调查报告与对话回答里，事实后面跟 `[E4]` 这样的证据号，对应本次取回的原始工具结果，可展开核对。
- **知识库只作参考**：Runbook、SOP、历史案例可检索，命中后读出整节；AI 被要求拿这次的指标、日志、调用链去核对，与证据冲突时以证据为准。支持 Markdown、纯文本、Word、PDF，离线关键词检索，可选向量语义检索。
- **代码图谱与版本追溯**：代码仓库作为只读来源，建 Go、Python、JavaScript、TypeScript、Java 的代码图谱，可查定义、查引用，按版本实时读取源码，做版本比较与引入、修复追溯；报告按提交、文件和行号链接回出处。
- **复盘沉淀**：事件恢复后可写复盘，AI 起草、人确认，再存为知识库案例，下一次调查会检索到相似历史。

### 终端申请、审批与录屏回放

![远程终端](docs/images/terminal.png)

- **申请 → 审批 → 时间窗**：在已开启终端的 Edge 主机上申请一个时间窗，审批通过后才开出交互 shell；可按 Edge 的设置允许上传、下载。
- **全程录制、可回放**：每个会话都被录制，可回放，管理员也可强制结束会话。
- **root 有专门的把关**：登录用户是 root、或属于 docker、wheel 这类等同 root 的组时，必须显式勾选「允许 root」，列表上以 root 标记显示；默认禁止自批，申请 root 的终端即使开启自批也不能自己批。
- **审批中心统一管理**：目录动作（重启服务、清理旧文件、收集诊断信息）、终端申请、外部 MCP 写工具调用，都在同一处审批，24 小时未处理自动过期，并记入审计。

### Edge 原生只读技能工具：不装客户端，按版本自适应

![排查技能](docs/images/skills.png)

- **不用在主机上装 mysql、redis-cli、kafka 命令行**：Edge 进程内置 Redis、MySQL 协议、PostgreSQL、Kafka、ZooKeeper 与 HTTP 的原生客户端。组件跑在容器里、主机很精简，也能连。
- **按版本区间维护**：操作是「组件 → 操作 → 变体」，变体带版本区间与特征（如 MySQL / MariaDB / Galera、Redis / Valkey、Kafka KRaft / ZooKeeper）；Edge 取一次版本后选变体，结果头写明组件、版本与所选变体。
- **模型可以自己写查询，但边界由框架守**：每个组件有诊断查询入口；SQL 只放行 SELECT、列出的 SHOW 与不带 ANALYZE 的 EXPLAIN；HTTP 只放行登记的只读路径；不读业务数据，口令与令牌被遮蔽；连续失败 3 次后直接「写进缺口」，不死循环。
- **只连登记过的地址**：地址比对在 DNS 解析之前进行，平台下发的工具只能说组件和连接名，给不了地址。
- **43 个内置技能**，按 Agent Skills 规范以目录加载，可上传自建技能包。

### 主机安全与巡检：只检测、不处置

![主机安全](docs/images/security.png)

- Edge 按规则只读地扫描主机，分安全、故障、异常、恶意程序四类，覆盖 OOM 杀进程、敏感端口对外监听、操作系统已停止维护、SSH 允许 root 直接登录等；每条隐患带证据与基线，可「确认为正常」「忽略」或复查。
- 上报门槛与定级可在界面调整，也可写进 `catalog.d/host-checks/`。
- 定时巡检与报告、工作流（手动 / 事件 / 定时触发，动作走审批）、IM 机器人（钉钉、飞书、企业微信）。

![工作流](docs/images/workflows.png)

### 配置提案、权限与回退

- **外部 MCP 写工具（开发版）**。对话助手和预先配置了提案步骤的工作流可以提交调用申请。事件调查须同时获准使用 MCP 和提出动作候选。每次调用都要在审批中心获批后才执行。管理员和运维（`operator`）可核对参数与理由，只读账号（`viewer`）不可见。请勿在工作流触发输入中填写口令、令牌或密钥。
- **[入站 MCP 令牌](docs/使用手册.md#入站令牌)** 默认只有 `read_only`，升级前的令牌也保持只读。admin 生成令牌时可加授 `propose_rules`，客户端只能提交待审批的配置提案。撤权时删除该令牌，仍需查询时另发只读令牌。
- **[配置提案](docs/使用手册.md#配置提案)** 在「告警规则 → 待审批提案」人工审核。`approved` 表示已批准，看到 `applied` 才能确认已应用。`failed` 时查看原因，版本冲突需与最新配置对比后重新提交审批。`uncertain` 时按执行编号核对实际结果，避免重复执行。
- **[噪声治理](docs/使用手册.md#噪声治理)** 默认由 Picus 统计。主动选择「AI 解读」（`use_ai=true`）才会向默认对话模型发送临时序号、触发次数、平均时长、调查及无故障次数和噪声分。控制台最多 20 项，接口可指定最多 50 项。规则名、表达式、补丁和原始记录不会发给模型。
- **[回退检查](docs/部署.md#升级回退检查)** 只要数据源使用 `api_key` 或 `extra` 非空，Elasticsearch / OpenSearch 迁移的 `Down` 就会中止。Compose 站点按升级前快照回退，先另存升级后的写入。

### 不挑环境

- **纯内网离线安装**。Kubernetes 版 Edge 随包提供 amd64 与 arm64 镜像。平台离线安装前需自行打包第三方镜像。
- **Edge 兼容多种 Linux**：主机版支持 CentOS 7 等老系统，也支持新系统；按能力探测，不依赖某个发行版的特性。
- **复用你已有的监控**：专业指标取自你的 Prometheus 与 Grafana，Picus 不打包也不重写采集套件。
- **三语界面**：简体中文、繁體中文、English。

## 截图

| 值班总览（深色） | 值班总览（浅色） |
|---|---|
| ![值班总览（深色）](docs/images/overview.png) | ![值班总览（浅色）](docs/images/overview-light.png) |
| **主机与资源用量** | **服务监控** |
| ![主机与资源用量](docs/images/devices.png) | ![服务监控](docs/images/services.png) |

[界面导览](docs/界面导览.md) · 截图来自 `v0.1.5` 控制台，支持深浅两种主题。演练数据已脱敏，敏感场景使用合成示例。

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

**Compose 安装条件** · Linux（x86_64 或 aarch64）、Docker Engine 20.10+ 与 compose 插件 2.24+。内存 4 GB（不装自带可观测栈时 2 GB），数据盘可用 20 GB。被管机器不需要开任何入站端口，只需能连到控制台地址。

从 [v0.1.7 发布页](https://github.com/shenhui027-arch/Picus/releases/tag/v0.1.7) 下载 Linux amd64 平台包及配套的 `.sha256`。arm64 平台包需[自行构建](docs/部署.md#2-拿到发布包)。在线安装会拉取第三方镜像。

```bash
sha256sum -c picus-0.1.7-linux-amd64.tar.gz.sha256
tar xzf picus-0.1.7-linux-amd64.tar.gz && cd picus-0.1.7-linux-amd64
sudo sh install.sh install
```

**离线安装**。GitHub 不提供包含第三方数据库和观测栈的 `images` 包。在与目标机同架构的联网机器上校验并解压平台包，跳过在线安装命令，在解压目录执行以下命令。

```bash
sh install.sh bundle --output ../picus-0.1.7-images-amd64.tar.gz
```

将平台包、生成的 `images` 包和两份 `.sha256` 文件复制到内网同一目录，再执行以下命令。

```bash
sha256sum -c picus-0.1.7-linux-amd64.tar.gz.sha256
sha256sum -c picus-0.1.7-images-amd64.tar.gz.sha256
tar xzf picus-0.1.7-linux-amd64.tar.gz && cd picus-0.1.7-linux-amd64
sudo sh install.sh install --bundle ../picus-0.1.7-images-amd64.tar.gz
```

装好后，浏览器打开 `http://<服务器地址>:5280`，用 `admin` 登录。`application.yaml` 里的 `security.initial_admin_password` 留空时，初始密码是产品默认值 `123456`，**请登录后立刻修改**。接着在「设置 → Edge 代理」生成一次性令牌，在被管机器上执行页面给出的安装命令；在「设置 → 模型」配置大模型，调查与对话才会启用。

Kubernetes 节点可用 DaemonSet 部署 Edge，离线镜像为 `picus-edge-0.1.7-oci.tar`，步骤见 [docs/Edge-Kubernetes.md](docs/Edge-Kubernetes.md)。同一节点可同时装主机版和 DaemonSet 版，平台归成一台设备并自动分工，见[同一节点装两种 Edge](docs/部署.md#同一节点装两种-edge)。端口、数据目录、备份与恢复、升级、卸载、TLS、Edge 安装参数见 [docs/部署.md](docs/部署.md)。

**升级到 v0.1.7 与原生安装**

从 v0.1.6 升级 Compose 站点前，保留旧镜像、配置和可恢复的备份。在解压后的 v0.1.7 平台包目录运行 `sudo sh install.sh upgrade-check --dir /opt/picus`。预检只读文件和磁盘空间，离线升级须同时指定 `--bundle`。请按[升级与回滚说明](docs/部署.md#9-升级)执行升级，再用 [`sudo /opt/picus/bin/picus doctor`](docs/部署.md#7-日常运维) 和 `/readyz` 检查站点。回滚会丢失升级后的写入。外置数据库需单独备份和恢复。

[Linux 原生包](docs/部署.md#原生部署)仅支持全新安装。运行时需要 systemd 和独立的 PostgreSQL 14 或更高版本，向量检索另需兼容的 pgvector 0.8.0 或更高版本。原生包不含数据库和观测栈，也不支持 Compose 的备份、升级与回滚命令。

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

Compose 站点的通用配置都在一个 `application.yaml` 里（安装目录下，权限 600），改完执行 `sudo sh /opt/picus/install.sh apply` 生效。规则类的现场补充放 `catalog.d/` 目录，不进 compose 与 `.env`。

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

以下限制适用于 **0.1.7**。

- 链路 RTT 的「持续升高」判定依赖故障前至少 30 分钟的同链路历史；短连接链路历史稀疏时判为基线不足，此时依靠现场取样与模型推理。
- 工具按需加载。若调查耗尽预算后仍缺少关键证据，报告会保留缺口，可能无法给出根因。
- 异常规则需要至少半天的历史数据才开始判定；新接入的服务在此之前只有静态告警。
- 内置规则名称和注解支持三语，现场改写的内容保留原文。
- 在未关联事件的对话里提出的处置不会出现在该事件的复盘里。
- 磁盘写满时，`HostDiskSpaceCritical` 触发偏晚（验收中 10 分钟内只触发了 `HostDiskSpaceLow`）；调查的根因缺少文件级明细。
- 同一台主机上并发的技能工具调用会被拒绝，模型会自行重试。
- P4 级别事件（例如 Pod 持续重启）默认不触发自动调查。
- 主机检查产生的事件标题目前只有中文。
- Kubernetes 重建 Pod 后，拓扑可根据归属将新旧 Pod 关联到同一工作负载。查看单个 Pod 的历史时仍需区分新旧实例。
- 没有实测的组件与版本不提供原生只读操作，超出已核实范围时退回诊断查询；Doris 因测试宿主不满足条件暂未覆盖。
- 文档目前只有简体中文，界面与本页提供三语。
- 平台不做值班排班、不打包被管主机的指标采集套件，详见 [docs/蓝图.md](docs/蓝图.md)。

## 文档

| 文档 | 给谁看 |
|---|---|
| [界面导览](docs/界面导览.md) | 想先看看长什么样：每个主要页面的截图与说明 |
| [支持的组件与版本](docs/支持的组件.md) | 技能工具覆盖哪些组件、哪些版本、各有多少操作 |
| [使用手册](docs/使用手册.md) | 使用者：按角色和页面说明在哪里、能做什么、要什么权限 |
| [部署](docs/部署.md) | 实施与运维：安装、离线安装、升级、备份、配置项、Edge 安装参数、告警规则、TLS |
| [Edge on Kubernetes](docs/Edge-Kubernetes.md) | 在 Kubernetes 里以 DaemonSet 部署 Edge |
| [蓝图](docs/蓝图.md) | 系统架构、调查流程与使用边界 |
| [技能编写](docs/技能编写.md) | 编写自己的技能包 |
| [技能工具边界](docs/设计/技能工具边界.md) | 技能工具覆盖清单与只读边界设计 |
| [排障算法](docs/设计/排障算法.md) | 从证据到根因候选再到报告校验的完整链路 |
| [验证清单](docs/验证清单.md) | 需要真实环境才能确认的条目与验证步骤 |
| [更新日志](CHANGELOG.md) | 每个版本的变化 |

## 路线图

后续工作按以下方向推进，版本与日期待定。

- **降低调查成本**。减少重复上下文和冗余工具结果，让调查预算优先用于关键证据。
- **补齐组件容器实测**：完成 SQL Server、Oracle、MongoDB、etcd、RocketMQ（及 Doris 准入核实）的容器变体实测并纳入支持表。
- **首页最近变更**。补充 Kubernetes 工作负载的版本变化记录。

## 许可证

[Apache-2.0](LICENSE)
