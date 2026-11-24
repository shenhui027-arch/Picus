# AIOps 开源项目对标与 MLOps 评估（Picus）

决定：只做评测回归、提示词与模型版本留痕、线上采纳率与 token 指标；不做微调、特征库、实验追踪平台、模型注册中心、漂移检测。

调研日期 2026-11-25。Picus 侧依据：仓库 master 的 README、`docs/设计/排障算法.md`、`docs/验收/排障算法/README.md` 与 `server/internal/` 下 investigate、rca、rcaeval、investeval、logpattern、logeval、feedback、knowledge、incidents 的代码。外部项目依据官方仓库首页与文档，部分细节只有搜索摘要，已在表中标「未核实」。SkyWalking 已有专文，不重复。

## 一、一页结论

1. **Picus 的核心链路已经比对标项目更重**：日志模板（Drain 思路并加了两窗对比与统计检验）、指标起点检测（MAD + Wilson + 间歇/反复发作）、调用链终止错误与自耗时、候选排序与排除规则、报告校验、推翻尝试，这些在 HolmesGPT、K8sGPT、Robusta 里基本是「让模型自己查」，没有算法层。不需要引入 Merlion、Prophet、Drain3 本体。
2. **最值得借鉴的是评测工程，不是算法**。HolmesGPT 的评测套路（分层标签、真实/夹具两类、二元正确性 + LLM 判分、跨模型对比、每次提交跑回归）正好补 Picus 评测里的缺口：investeval 没有同题重复跑（模型有随机性，单次结果不可信）、没有记录提示词版本、没有「模型/提示词变更前后」的固定对比报告。
3. **其次是知识的组织方式**：HolmesGPT 的 runbook 按告警类型挂接、openEuler witty 的「案例库 + 技能」、Hermes 的「会话后沉淀技能/记忆」。Picus 已有案例库、反馈回流、技能目录，缺的是「沉淀的触发与审核闭环的度量」，只需打磨，不用新建。
4. **Keep / Robusta / StackStorm** 的价值在告警去重指纹可配置、事件驱动规则与审批；Picus 已有故障组、触发次数、工作流、审批单，只有少量细节可借。
5. **MLOps 建议**：做「评测驱动 + 提示词/模型版本留痕 + 回归门禁」这一轻量形态（约 5 个工作日量级）；**不做**训练/微调、特征库、实验追踪平台、模型注册中心、在线漂移监控。理由是没有标注数据、模型是外部 API、向量模型已定稿、单机离线资源有限。
6. 许可证：本次涉及的借鉴点都只借思路；若将来想引入库，Drain3(MIT)、Prophet(MIT)、Merlion(BSD-3，但仓库 2026-03 已归档)可用，Keep 的 `ee/` 目录、openEuler witty（Mulan PSL v2，不在 Picus 允许清单里）不可直接引入。

## 二、逐项目对照表

| 项目 | 擅长点 | Picus 对应现状 | 可借鉴的打磨项 | 代价 | 许可证 |
|---|---|---|---|---|---|
| **HolmesGPT**（CNCF Sandbox） | 代理循环 + 任务清单式拆解；工具集可用 YAML 扩展；runbook 按告警类型挂接（也可用资源注解挂接）；大结果处理（服务端过滤、JSON 树遍历、输出预算、落盘）；只读 + 尊重 RBAC；150+ 条评测（easy 回归到难的多步调查），正确性二元分 + LLM 判分，夹具模拟工具输出，可按提交跑回归、跨模型比较 | 有算法预取 + 代理循环；大结果有 16 KiB 截断 + `read_result` 分页；评测有 `rcaeval`（30 类场景、种子 1–3）与 `investeval`（含规则基线、LLM 判分、与基线对比报告）；技能/目录知识已有 | ①评测：给 `investeval` 加「同题重复 N 次取通过率」与分层标签（回归/基准/难题）；②告警类型到技能/目录的挂接是否可由用户在界面直接标注（Holmes 的 runbook 注解思路）；③大结果「先给形状再给明细」的转换器思路核对现有 `read_result` | ①②代价低（评测代码内改动，不碰产品链路）；③中 | Apache-2.0 |
| **Keep** | 告警去重：partial（按指纹字段合并并更新）与 full（全字段相同才丢弃，可忽略字段）；拓扑关联（每 10 秒处理一次、回看 15 分钟、同应用多服务告警生成「应用事件」，默认关闭，只做应用级、一应用一个活动事件）；YAML 工作流（trigger/steps/actions、`if`/`foreach`） | 告警融合成故障组（按拓扑、调用依赖、同主机）；告警卡有触发次数；工作流已有；指纹用 Alertmanager 的 fingerprint | ①给融合加「为何归为一组」的可见理由（Keep 拓扑事件命名与关联来源可追溯）；②按供应商/规则配置指纹字段的能力（Picus 已有 `fusioncatalog` 目录，核对是否覆盖「忽略字段」语义） | 低；只是展示与目录字段 | MIT，但 `ee/` 目录另有许可证（`ee/LICENSE`），不可引入；AI 关联等企业功能未核实 |
| **Robusta**（Classic） | Prometheus 告警富化（附日志、图、Pod 信息）；Slack 线程折叠降噪；自愈规则；AI 分析交给 HolmesGPT | 告警卡自带调查报告；通知去噪已有「一告警一卡 + 次数 + 恢复整卡标已修复」；处置走审批 | 通知消息里直接带「图 + 关键日志模板 + 根因一句话」的富化程度可对标（IM 机器人 `imbot`、`notify` 模块）；自愈规则 Picus 刻意不做自动，保持人工审批 | 低 | MIT（Classic 仓库）；托管版为商业产品，未核实其许可证 |
| **K8sGPT** | 分析器先行：规则发现问题，`--explain` 才调模型；`--anonymize` 脱敏后再发给模型、回包还原；可插拔自定义分析器（protobuf 协议）；缓存分析结果；支持本地模型 | `kube` 模块 + Edge 只读诊断 + `redact`（脱敏）；先算法后模型的路线一致；有目录化的组件规则 | ①对照其「脱敏映射可还原」做法，核对 `redact` 是否对事件消息（K8sGPT 自己承认 Events 未脱敏）也覆盖；②分析结果缓存：同一故障组短时间重复调查可复用预取结果（Picus 已有「一组只调查一次」，价值有限） | ①低；②低收益，不建议 | Apache-2.0 |
| **Drain3** | 在线日志模板提取；`depth`、`sim_th`(默认 0.4)、`max_children`、`max_clusters`(LRU 淘汰)、`extra_delimiters`、可配置掩码；模板状态持久化与快照；`extract_parameters` 取回变量值；推理模式 `match()` 无匹配返回 None | `logpattern` 自研（代码注释明确遵循 Drain 思路）：相似度只数常量词（0.6）、分级别分桶、掩码保留状态码/退出码、中文按 2 字切、一次性模板与两窗对比、编号稳定哈希 | ①**参数提取**：模板里的变量值（如 IP、耗时）分布可给根因叙述加证据（Drain3 有现成思路），先看 `log_samples` 是否已够用；②**模板跨调查持久化**：Drain3 的快照思路对应「同服务历史模板集合」，Picus 基线窗是现取现算，若基线窗常被刷屏污染，可考虑把「该服务近 24 小时的常见模板签名」缓存进 PostgreSQL，减少基线读日志量；③`max_clusters` + LRU：核对 `logpattern` 对超大量模板有无上限（代码有 Limits，核对即可） | ①低；②中（缓存失效与一致性）；③低 | MIT |
| **Merlion**（Salesforce） | 统一接口的异常检测/预测/变点；集成（ensemble）；后处理规则降低误报；评测指标含 Precision/Recall/F1 与平均检测延迟（MTTD）；DefaultDetector | `rca/onset.go`：MAD 尺度 + 3.5 倍阈值 + 持续 2 分钟 + Wilson 下界 + 间歇/反复发作识别 + 起点定位；评测靠 30 类模拟场景 | **只借评测口径**：在 `rcaeval` 报告里加「检测延迟」（从真实起点到系统判出异常的时间）和误报率分开统计，现在只有排进前 3 的通过/不通过；不引入库（Python 栈，且 2026-03 已归档只读） | 低 | BSD-3-Clause；仓库已归档（2026-03-11） |
| **Prophet** | 趋势 + 周/日季节性 + 节假日的可加模型，对缺失和趋势突变稳健；已进入维护模式（1.4.0 起只修缺陷） | 基线取故障窗前 60 分钟 + 离群剔除；周期抖动由 c29 场景测试（判 no_anomaly 或带 recurring） | **不引入**：Picus 判的是「故障窗相对邻近基线的偏离」，不是预测；季节性基线需要数周历史，与「默认单机、数据短」冲突。只在文档里保留「周期性负载导致误报」为已知限制，现有 c29 已覆盖 | — | MIT；维护模式 |
| **Hermes Agent**（Nous Research） | 常驻代理：定期提醒自己存记忆、完成复杂任务后自动生成技能（agentskills.io 格式）、技能在使用中改进；FTS5 会话检索 + 摘要；内置定时任务把结果推到 IM | 技能为标准目录（`skills`、`skilltool`、`skillops`）；案例库与反馈回流；简报/工作流可定时；会话检索走知识库 | ①**技能沉淀建议**：调查结束后由模型提出「可沉淀的做法」草案，人工审核后进技能/案例（Picus 已有 `postmortem` 草稿与 `casedoc`，核对是否覆盖「做法」而非只有「结论」）；②自动生成的内容**必须人工确认**，Hermes 的全自动自我改进不符合 Picus「结论人工确认」原则，不照搬 | 中（涉及审核流程） | MIT |
| **openEuler 智能诊断 Agent**（witty-diagnosis-agent / witty-ops-cases） | 多代理流水线：控制、检索历史案例、规划、编排、执行、根因分析、自愈；诊断只读，修复阶段才按需授权且需用户确认；诊断技能库（OOM、死锁等），日志/指标/调用链分析技能；案例库归档真实故障 | Picus 单代理循环 + 算法预取；`similar_incidents` 工具取相似历史案例；Edge 只读诊断；审批单 | ①**先检索历史案例再规划**：Picus 目前是模型自己决定何时调 `similar_incidents`，可核对开场预取里是否值得也预取相似案例（受 token 经济原则约束，需用评测证明收益）；②案例库格式规范：对照其 ops-cases 的分类（社区测试、AI 算力、通用计算）做内置案例种子，用于冷启动 | ①中（要评测证明）；②低 | Mulan PSL v2（不在 Picus 许可证允许清单内，只借思路，不拷贝）；案例库许可证未核实 |
| **StackStorm** | 事件驱动：sensor→trigger→rule→action/workflow，规则匹配条件可传参；packs 打包共享；ChatOps | `workflows`、`actions/actioncatalog`、审批终端；告警→调查→人工审批处置 | 规则触发的「可预览/可演练（dry-run）」：对工作流加试跑结果的展示；目录化的动作打包已有 | 低；Picus 不做自动执行，不借自动修复 | Apache-2.0 |
| **Ollama + Prometheus + Alertmanager 自建** | Alertmanager webhook 接收→Ollama 本地模型→可选白名单处置；数据不出内网；实践者提醒：小模型（如 8B CPU）易张冠李戴，只适合简单分诊；建议作为辅助而非替代检测 | 同样走 Alertmanager；LLM 可配本地/远程；强算法预取降低对模型能力的依赖 | 验证 `rules` 基线（investeval 的规则模型）在「小模型」配置下的表现：用小模型跑同一评测，给出「最小可用模型」的评测依据写进部署文档（对离线站点很实用） | 中（需要一台跑小模型的机器，只在评测时用） | 各组件：Ollama MIT，Prometheus/Alertmanager Apache-2.0 |
| **OpenTelemetry** | 统一遥测标准；GenAI 语义约定（代理 span、事件）仍处 Development 状态，已拆到独立仓库（第三方文章称 2026-06 拆出，未对官方核实） | 数据接入已按 OTel 语义（span 指标、`service.name`、`peer.service` 等）；`ambiguous_scope` 已处理 service namespace | ①把 Picus 自己的调查运行（模型调用、工具调用）按 GenAI 语义约定输出 trace，可用用户自己的 Tempo 观测 Picus 本身（观感上很对口，但约定未稳定，**暂缓**）；②核对对 `service.namespace`、`deployment.environment.name` 的识别 | ①暂缓；②低 | Apache-2.0 |

## 三、按优先级的打磨清单

只含对现有功能的改进，不引入新功能域。

**P1 评测可信度（最高收益，纯评测侧改动）**

1. **同题重复运行**。模块 `server/internal/investeval`（`run.go`、`summary.go`）。每个场景重复 N 次（默认 3，参数可调），报告给出通过率与方差，而不是单次对错。验收：同一场景在同一模型下重复 3 次，汇总表有「通过率」列；两个版本对比时，通过率下降超过设定幅度标红。
2. **提示词与工具定义的版本留痕**。模块 `investigate`（`prompt.go`、`record.go`、`store.go`；现状：报告表只记 `model_name`，没有提示词版本字段）。给提示词模板与工具定义算一个内容哈希，写进调查记录与评测输出。验收：任一历史报告能说出当时的模型与提示词哈希；评测报告并排列出两次运行的哈希差异。
3. **检测延迟与误报率分开统计**。模块 `rcaeval`、`agenttools/rcaeval_test.go`。报告新增：从真实起点到判出异常的延迟；无故障场景（c26、c29）的误报单列。验收：`RCAEVAL_REPORT` 的表里有这两列，门禁里设「误报场景必须零候选」已有，保持。
4. **评测分层标签**。借 HolmesGPT 的 regression/benchmark 分层：`rcaeval` 场景打标签，日常只跑回归层，发版前跑全量。验收：`go test` 可按标签选跑，回归层耗时 < 全量的一半（与现有「验收分三层」原则一致）。

**P2 知识与沉淀**

5. **沉淀「做法」而不只是「结论」**。模块 `postmortem`、`investigate/memory.go`、`knowledge/case.go`。核对案例是否保存了「有效的排查步骤与取证查询」，缺则补一个字段，仍走人工审核。验收：一个被采纳的报告生成的案例草稿里包含「关键取证步骤」，且 `similar_incidents` 返回的案例带这一段（长度仍受现有 600/300 字符上限）。
6. **相似案例是否预取**（受 token 经济约束，先评测）。模块 `investigate`（开场预取）、`agenttools/similar.go`。用 `investeval` 的 `WithHistory` 场景（已有「历史是正确的」上界）比较「预取」与「模型自己调用」两种方式的通过率与 token。验收：只有当通过率提升且平均 token 增幅 < 10% 才上线，否则维持现状。
7. **事件消息的脱敏覆盖**（K8sGPT 自陈 Events 未脱敏的坑）。模块 `redact`、`kube`。Kubernetes 事件文本与日志样本进入模型前共用脱敏规则，遮蔽令牌、口令、密钥及邮箱，保留用于根因分析的 IP 地址。验收时构造含 IPv4、IPv6、令牌和邮箱的事件，确认模型请求体保留两个地址，且令牌与邮箱均已遮蔽。

**P3 展示与目录**

8. **融合归组理由可见**。模块 `incidents/fusion.go`、`fusioncatalog`、前端故障组卡片。展示「按哪条规则/哪条边并入」。验收：每个并入的告警在详情里能看到一句来源规则。
9. **日志基线的刷屏污染**。模块 `telemetry/logoverview.go`、`logpattern`。借 Drain3 快照思路评估「近 24 小时常见模板签名缓存」，仅当 `logeval` 刷屏类场景暴露问题时才做。验收：在 `logeval` 刷屏场景里，基线读行量下降且根因模板仍进前 5。
10. **小模型可用性基线**。模块 `investeval`（`rules` 基线已有）。用一个小的本地模型跑 P1 的同一套评测，把结论写进 `docs/部署.md` 的离线章节（给出「最小可用模型」的依据）。验收：文档里有表，说明在哪个规模以上通过率达到可接受线。

## 四、MLOps 评估与建议

### 4.1 这里的 MLOps 指什么

拆成六个环节分别判断：①模型训练/微调；②特征与数据集管理；③实验追踪；④模型注册与版本；⑤部署与监控（含漂移）；⑥评测回归。对 LLM 应用，还要加上「提示词、工具定义、检索配置」这类非权重的「应用侧版本」，业界常称 LLMOps/评测驱动开发。

### 4.2 Picus 的实际情况

- 推理用外部 LLM（默认 deepseek-flash）；向量模型 bge-m3、阈值 0.99、重排默认关，已定稿。
- 判断靠规则 + RCA 算法，模型在候选上解释、取舍、补查；报告有校验。
- 已有离线评测：`rcaeval`（30 类机理模拟场景）、`logeval`（18 个标注场景）、`investeval`（规则基线、LLM 判分、与基线对比、可注入历史案例）。
- 已有反馈：报告与回复的「有用/无用」加更正，更正转成「被否结论」案例，回流 `similar_incidents`。
- 单机离线，无大规模标注数据；现场数据不出内网。

### 4.3 逐环节结论

| 环节 | 结论 | 理由 |
|---|---|---|
| ①训练/微调 | **不做** | 没有标注数据；基座是外部 API 无法微调；离线单机无训练资源；算法层已覆盖「判异常」；微调带来的版本与评测负担大于收益。若将来换成本地开源模型，也应先用评测证明提示词与算法不够再谈 |
| ②特征/数据集管理 | **不做特征库；做「评测数据集」管理** | 没有可复用的特征流水线。但评测场景与种子、历史案例本身就是数据集，应保持版本化（放在仓库内，已基本如此），并让「用户的更正」有条件地沉淀为新的评测题（见最小形态第 4 条） |
| ③实验追踪 | **不引入平台；用评测报告文件 + 数据库表代替** | MLflow/W&B 类系统是重依赖，离线和单机成本高。只需要「每次评测运行：模型、提示词哈希、场景集版本、结果、token」落一张表或一个归档文件，PostgreSQL 现成 |
| ④模型注册与版本 | **做到「留痕」，不做注册中心** | 模型是外部 API，版本由供应商决定，模型名会静默漂移。需要的是调查记录里写明模型名与提示词哈希（见 P1-2），不是注册中心 |
| ⑤部署与监控/漂移 | **做业务指标监控，不做统计漂移检测** | 可用现有数据：报告的采纳/否决率、被否原因分布、模型重试率、token 与耗时、「与算法第一候选一致率」。这些都在 `feedback` 与 `investeval/summary` 的口径里，放进现有简报即可。统计意义上的分布漂移需要大样本，单站点达不到 |
| ⑥评测回归 | **现在就有必要，重点做** | 提示词、工具定义、模型换代、算法阈值任何一项变化都可能悄悄劣化结果；Picus 已有评测基础，只缺重复运行、版本留痕、对比门禁 |

### 4.4 最小可行形态（建议做）

名称：**评测驱动的变更门禁**。

1. 评测运行记录表（或归档文件）：运行时间、模型名、提示词/工具定义哈希、场景集版本、通过率、平均 token、平均耗时。
2. 重复运行取通过率（默认 3 次），报告方差。
3. 变更前后对比：改提示词、换模型、调算法阈值，必须附一份与上一版的对比表；通过率下降超过阈值（建议 5 个百分点，样本小时看趋势而非单点）则不合并。放进现有「栈顶跑一次」的门禁里，不做每个小 PR 都跑。
4. 反馈到评测题：被用户更正的真实报告，脱敏后由人工审核转成一个新的回放场景（沿用 `investeval` 的 replay），只在人工确认后入库。
5. 后续再做线上指标：采纳率、被否率、一致率、token 与耗时，进简报，不做自动告警。

### 4.5 需要的数据与资源

- 数据：现有 30 + 18 个场景已足够做回归；新增评测题靠真实更正，预计每月十来条，不需要大规模标注。
- 模型调用成本：以「真实模型验收」为主的评测才花钱，规则基线与回放不花钱。重复 3 次通过率评测，按 30 场景、单场景 20–30 万 token 估算（需用实测 token 校准），一次全量约 2000–3000 万 token，应只在发版前或改动提示词/模型时跑，日常只跑回归层。
- 存储：每次运行几 MB 的 JSON 与一行汇总，PostgreSQL 或归档目录均可，设保留上限。
- 人力：约 5 个工作日（P1 的 1、2、4 加汇总表）；反馈转评测题再加约 3 天。

### 4.6 风险

- 评测与产品一起漂：评测场景是自己造的模拟，会高估真实效果，须与真机验收对照，不拿评测通过率当质量承诺。
- LLM 判分偏差：判分模型和被测模型同族时偏袒；判分提示词也需要版本留痕。
- 过拟合评测：为了通过某个场景去调规则，违反「规则要通用」原则。回归门禁看的是通过率下降，而不是追求满分。
- 成本：重复运行乘以场景数，容易放大 token 开销，需限定触发时机。
- 反馈转评测题涉及现场数据，必须经脱敏与人工审核，数据不得出内网，也不得进 GitHub 仓库。

### 4.7 明确建议

- **做**：评测回归 + 提示词/模型版本留痕 + 线上业务指标（上述最小形态）。
- **不做**：训练/微调、特征库、实验追踪平台、模型注册中心、统计漂移检测。
- **条件触发再议**：若用户将来改用本地开源模型，再评估是否需要量化评测与 LoRA 类微调；届时前提是已有 ≥ 数百条经人工确认的真实更正样本。

## 五、来源

- HolmesGPT 仓库（Apache-2.0，CNCF Sandbox）：https://github.com/HolmesGPT/holmesgpt
- HolmesGPT 评测文档（搜索摘要，镜像页，未核实原文）：https://robusta-dev.github.io/holmesgpt/development/evals
- HolmesGPT 介绍（CNCF）：https://www.cncf.io/blog/2026/01/07/holmesgpt-agentic-troubleshooting-built-for-the-cloud-native-era/
- HolmesGPT runbook 与知识集成（DeepWiki，第三方，抓取遇限流，仅引用搜索摘要）：https://deepwiki.com/HolmesGPT/holmesgpt/5.4-runbooks-and-knowledge-integration
- Keep 仓库：https://github.com/keephq/keep；许可证文件：https://raw.githubusercontent.com/keephq/keep/main/LICENSE
- Keep 去重：https://docs.keephq.dev/overview/deduplication；拓扑关联：https://docs.keephq.dev/overview/correlation-topology
- Robusta Classic：https://github.com/robusta-dev/robusta
- K8sGPT：https://github.com/k8sgpt-ai/k8sgpt
- Drain3：https://github.com/logpai/Drain3；许可证：https://raw.githubusercontent.com/logpai/Drain3/master/LICENSE.txt
- Merlion：https://github.com/salesforce/Merlion
- Prophet：https://github.com/facebook/prophet
- Hermes Agent：https://github.com/NousResearch/hermes-agent
- openEuler 诊断 Agent：https://gitcode.com/openeuler/witty-diagnosis-agent；案例库：https://gitcode.com/openeuler/witty-ops-cases/blob/master/README.md
- StackStorm：https://github.com/StackStorm/st2
- Ollama 自建 AIOps 实践（第三方）：https://www.virtua.cloud/learn/en/tutorials/self-healing-vps-prometheus-ollama
- OpenTelemetry GenAI 约定：https://opentelemetry.io/docs/specs/semconv/gen-ai/gen-ai-agent-spans/

## 六、调研局限

- DeepWiki 与 HolmesGPT 文档镜像多次 404 或 429，评测细节（重复运行次数、回归阈值）只取到搜索摘要，没有读到原文。
- Keep 的企业版功能范围、Robusta 托管版许可证、openEuler 案例库许可证未核实。
- 许可证以仓库页面或 LICENSE 文件抓取结果为准，引入任何依赖前仍需按 Picus 的 MIT/BSD/ISC/Apache-2.0 清单复核。
- token 估算为数量级假设，需用 `investeval` 实测校准。
