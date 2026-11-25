# Picus v0.1.1 UI/UX 全站评审与打磨方案

> **评审基线**：rc.3 全站真实数据截图（44 张，`1440×900` 视口，见 [index.md](file:///C:/Users/shenhui/AppData/Local/Temp/claude/fa60840e364b798b/b502dc62-b7a6-4c4f-93cb-3049332af580/scratchpad/rc3-shots/index.md)）及 `master` 源码（`web/src`、`server/internal`、[开发约定.md](file:///E:/Dev/Repos/Active/Picus/docs/开发约定.md)）。  
> **范围约束**：v0.1.1 打磨期，**不扩新功能**，只修复数据口径不一致、阻断性渲染/布局缺陷、跨页视觉与交互割裂。

---

## 一、逐页评审（每页 ≤ 3 条核心问题）

### 1. 首页（`home.jpg`、`home-en.jpg`）
1. **「待我处理 1」与审批中心口径冲突**（数据一致性）：顶栏 KPI 卡与中栏均显示 `待我处理 1`，但内部条目是用户自己昨日发起的「收集诊断信息 hadoop103（无人审批，已过期）」；点击进入审批中心默认页签「待我审批」为空。根因在 [todo.go](file:///E:/Dev/Repos/Active/Picus/server/internal/home/todo.go#L135-L210) 将 `requests`（近 3 天已拒绝/已过期的个人申请）与真正需操作的审批/事件混算进 `Tiles` 总数（[Tiles.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/home/Tiles.tsx#L121)）。
2. **资产健康区卡片密度失衡与服务口径矛盾**（信息层级 & 数据一致性）：5 张活跃卡片按 3 列排列，第二行右下角空出整块；单 K8s 集群失联时，「Kubernetes 集群 / 节点 / Pod」3 张卡同时全红且后两张缺失进度条占位导致视觉参差；`home.jpg` 中「服务」卡显示 `9 / 104 · 未知 8 (8%)`，但下方摘要却写 `accounting, ad 无数据，另 1 个`（与 8 个未知、104 总数均对不上）。
3. **英文界面混入中文调查结论**（三语）：`home-en.jpg` 的 `Current issues` 出现 `Needs confirmation · No fault - 本次告警属于误报…`，因 `server.report_language` 固定为 `zh-CN` 且界面未标注内容语言来源。

### 2. 告警与事件列表（`incidents.jpg`）
1. **默认状态筛选与侧栏徽标预期不一致**（信息层级）：侧栏 `告警与事件` 标红数字 `4`（活跃事件），点进页面却默认 `状态 = 全部`，首屏大半被绿色「已恢复」行占据，值班排障需二次点选「进行中」。
2. **缺少根因调查状态列/微标**（密度与信息层级）：首页「当前问题」能直接看到 `· 调查中` / `· 待确认`，但事件列表作为主工作台反而没有展示调查进度，必须逐条点进详情才能知道哪些已有根因待确认。
3. **缺少关键词搜索与快速重置**（交互）：当前仅有「状态」「级别」两个下拉，无法按主机名/服务名/事件号快速过滤。

### 3. 事件详情（`incident-detail.jpg`、`incident-detail-en.jpg`）
1. **原始指纹串撑爆元数据行**（密度与对齐）：[IncidentDetailPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/incidents/IncidentDetailPage.tsx#L544-L548) 直接平铺 `restarts:loop:container/2/9c402325cca5806ccf3f1a6e2ccdd5bc11810845bcf1192e78a251ae168d05d4:68`，占掉近 70% 行宽，将服务名、持续时间、告警数挤到最右。
2. **故障组文案自相矛盾 & 统计口径与报告页不一致**（数据一致性）：`故障组 #21 · 3 个事件` 底部却写「主事件依据：组内唯一事件」（`incident-detail-en.jpg` 为 `Primary because: Only incident in the group`，因 [group.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/incidents/group.tsx#L192) 取 `group.log.find(...)` 命中了首条历史记录）；同时同份调查 `report:29` 在本页显示 `缺口 6`，在报告页（`investigation-report.jpg`）显示 `缺口 7`。
3. **英文界面重启摘要仍为中文硬编码**（三语）：`incident-detail-en.jpg` 标题已译为 `kafka is in a crash loop (hadoop102)`，但紧贴其下的摘要行仍是 `挂掉时间 / 拉起时间`（来自后端重启事件描述），与英文 UI 割裂。

### 4. 报告画廊（`reports-gallery.jpg`）
1. **违反「去说明文字」约定且页头缺主次层级**（文案 & 页头）：[ReportsGalleryPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/ReportsGalleryPage.tsx#L387) 在标题下保留了一整行副标题「统一浏览根因调查、定时巡检…」，而同仓其它页面（事件、工作流、主机安全等）均已按 [开发约定.md](file:///E:/Dev/Repos/Active/Picus/docs/开发约定.md#L84) 去除。
2. **卡片操作区存在明显冗余**（信息层级）：整张缩略图与标题均可点击跳转，但每张卡片底部仍重复放置一个独立的「打开」按钮，拉高卡片高度且与侧栏「报告 19」和页内「全部 22」计数出现细微不同步观感（已删除/权限过滤口径不透明）。
3. **英文/中文报告标题混排且长标题无副摘要区分**（密度与三语）：两张同名 `ZooKeeper hadoop101 10 分钟内发生了…` 卡片仅靠 `3 分钟前 / 48 分钟前` 区分，难以一眼辨别结论差异。

### 5. 报告详情、调查报告与打印视图（`investigation-report.jpg`、`investigation-report-en.jpg`、`report-old.jpg`、`slides-p1.jpg`）
1. **空/少内容面板被强行拉伸形成大片黑洞**（密度与对齐）：[PageView.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/blocks/PageView.tsx#L365) 对所有卡片施加 `h-full`，导致 `investigation-report.jpg` 中仅 2 行的「属性概览」被左侧 13 行「时间线」拉长出 ~75% 空白；右上「排序与候选」仅一句「未发现显著异常」却占满 8 列；`report-old.jpg` 中单张 `frontend · 错误率` 卡滞留在 50% 宽度，右侧整块留空，且 4 张 KPI 卡标题全是无意义的「观测值」。
2. **顶栏动作过载且全局展示「未绑定 IM」警告**（页头动作区 & 文案）：[ReportDetailPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/ReportDetailPage.tsx#L289-L458) 单行堆放 7 个操作控件（版本、版本对比、订阅、导出、前往原对象、另存为模板、分享、删除），且未订阅任何推送的普通查看态也在元数据行常驻黄色 `⚠ 未绑定 IM（去个人设置绑定）`，严重干扰阅读聚焦。
3. **16:9 浅色打印视图峰值标签左端被裁切**（浅色主题与图表）：`slides-p1.jpg` 右侧趋势图峰值在首个采样点（x=0），[buildOption.ts](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/blocks/chart/buildOption.ts#L276) 固定 `position: 'top'` 居中对齐，导致 `5.21% @ 01:32:45` 左半边被 SVG 裁切为 `1% @ 01:32:45`；同时 X 轴仅 3 个刻度，时间密度偏稀。

### 6. AI 助手（`assistant-report-failed.jpg`、`assistant-chat.jpg`）
1. **工具校验失败后回答区完全白屏，且误显反馈与转报告按钮**（空状态/失败态，**严重阻塞**）：`assistant-report-failed.jpg` 中模型 3 次调用 `publish_page` 校验失败后，返回 `status='complete'` 但 `content=''`、`pages=[]`。界面只剩一行折叠的 `已思考 51 秒 · 调用 20 个工具 · 4 个失败`，下方全空无任何原因说明或重试入口，却依然渲染「转成报告」和 👍👎（[MessageList.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/assistant/MessageList.tsx#L146-L194)）。
2. **顶部与消息底部「转成报告」重复**（页头动作区）：`assistant-chat.jpg` 顶栏右上与回复底部同时出现同名「转成报告」，用户不知二者是「整段对话」还是「单轮回复」的区别。
3. **回复内键值表格两列间距失衡**（密度与对齐）：`assistant-chat.jpg` 顶部表格 2 列铺满 800px 宽，左侧键名与右侧数值/引用角标之间隔出巨大空白沟，视线扫读吃力。

### 7. 拓扑（`topo-layers.jpg`、`topo-layers-select.jpg`、`topo-flow.jpg`）
1. **页头异常摘要缺失数字导致标点错乱**（文案/Bug）：`topo-layers.jpg` 横幅显示 `4 条活跃事件 · ，影响 accounting、flagd-ui 链路`。根因在 [TopologyPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/topology/TopologyPage.tsx#L559-L571)：当 `unhealthyNodes.length === 0` 时 `issueText` 为空，而 [topology.json](file:///E:/Dev/Repos/Active/Picus/web/src/locales/zh-CN/topology.json#L181) 的 `summaryBar.impacting` 自带前导逗号 `，影响 {{chains}} 链路`，拼接出 `· ，`。
2. **首屏自适应缩放截断画布、调用链非高亮态过暗、边标签压框**（布局与可读性）：[Canvas.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/topology/Canvas.tsx#L631-L674) 强行下限 `minFitZoomInfra=0.62` / `minFitZoomFlow=0.68`，导致 `topo-layers.jpg` 右侧 `hadoop103` 和底部 `hadoop101`、`topo-flow.jpg` 左右 `load-generator`/`flagd` 均被裁出画布；`topo-flow.jpg` 非高亮链路暗到近乎纯黑不可辨，且 `0.0/s · 95ms · 4.5%` 胶囊直接压进 `haproxy :3307` 左边框。
3. **头部三层叠压挤压画布 + 详情抽屉文本碰撞**（密度与对齐）：页头标题行 + 筛选芯片行 + 告警横幅 + 画布内搜索框四层叠加吃掉近 1/4 屏高；`topo-layers-select.jpg` 右侧抽屉「未识别的监听进程」第 4 行端口号直接撞上右侧 `+ 新建规则` 按钮，底部「影响面」无渐隐或折叠滚动提示。

### 8. 服务监控列表 & 服务详情（`services.jpg`、`service-detail.jpg`）
1. **每行高频重复「采样情况未知」与命中数灰徽标造成严重视觉噪声**（徽标与信息层级）：`services.jpg` 中 [ServicesPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/telemetry/ServicesPage.tsx#L117-L136) 给前 12 行（且仅前 12 行！）无条件附加 `采样情况未知` + `搜索命中 N 条调用链` 两个灰标签，淹没了服务名主干，且第 13 行起突然消失导致视觉不一致。
2. **置灰的「在 Grafana 打开」占位干扰主操作，且排序栏单独占满一行**（页头动作区 & 密度）：`services.jpg` 未配置 Grafana 外链时仍展示大号置灰按钮；`排序：按状态` 下拉被拉伸成 100% 整行宽条（与上方搜索框换行割裂），浪费纵向空间。
3. **服务详情空数据窗口与「实例：缺失」缺少原因承接**（空状态与文案）：`service-detail.jpg` 顶部「实例」卡仅孤立写两个字「缺失」无解释提示（InfoTip），页头单行堆放 6 个跳转按钮（时间、告警模板、指标、日志、调用链、在拓扑中查看、静默），次级排障动作可收拢。

### 9. 数据探索·指标 / 日志 / 调用链（`explore-metrics.jpg`、`explore-logs.jpg`、`explore-traces.jpg`）
1. **调用链默认选中 0ms 单 Span 链路，缺少排序切换**（信息层级）：`explore-traces.jpg` 中 [TracesPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/telemetry/TracesPage.tsx#L169) 默认选中时间最新的一条 `image-provider (0毫秒 · 1个跨度)`，右侧整块瀑布图空荡；列表没有「按耗时/错误优先/最新」排序开关。
2. **指标面板原始 PromQL 副标题过长截断 & 磁盘图例拥挤**（密度与文案）：`explore-metrics.jpg` 每张卡片标题下直接展示超长 PromQL 截断文本，普通值班人员无需常驻看公式（适合收进标题右侧 InfoTip/查看查询）；磁盘使用率 6 条挂载点图例挤成两行。
3. **日志页左侧筛选栏与行内 `unknown` 级别噪点过重**（信息层级）：`explore-logs.jpg` 几乎每行都挂一个突兀的 `unknown` 灰胶囊（Loki 未提取 level 时的缺省值），与真正需要关注的 `warn`/`error` 相比占用了过多视觉重心；页头置灰「在 Grafana 打开」同样占用了主操作位。

### 10. 设备与中间件（`devices.jpg`）
1. **标签栏右侧出现原生垂直滚动条残影**（样式 Bug）：`devices.jpg` 中「主机 4 / 数据库与中间件 43」栏最右侧出现极小 `▲■▼` 竖向滚动条。根因是 [ResourcesHeader.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/devices/ResourcesHeader.tsx#L14-L34) 在 `overflow-x-auto` 容器内使用了子项 `-mb-px`，在 Windows Chromium 下触发 1px 纵向溢出。
2. **同名主机行内缺少设备 ID / Edge 版本等消歧字段**（信息层级）：两台 `hadoop102` 虽能靠副标题「主机版 Edge」与「Edge 运行形态未知」隐约区分，但缺少 `#ID` 与版本号，用户无法迅速确认哪条是已停用的 k3s 残留节点。
3. **侧栏计数（52）与页内页签之和（4 + 43 = 47）观感不一致**（数据一致性）：侧栏 `设备与中间件 52` 与页签 `主机 4 + 数据库与中间件 43` 差 5 个（含未纳管/其它类型），界面未做区分或对齐，容易引起核数疑惑。

### 11. Kubernetes（`kube.jpg`）
1. **顶栏集群芯片绿点与正文红字「连不上 API 地址」同屏自相矛盾**（数据一致性，**高优**）：`kube.jpg` 右上角显示绿色 `● k3s-lab`（取自数据库旧 `status='ok'`），正下方却显示红色 `● 连不上 API 地址`。
2. **集群不可达时故障页过于单薄且 6 个页签仍可点入重复报错**（空状态与交互）：整页只剩顶部一块孤立红框，下方 ~70% 黑屏；缺少直达「设置 · Kubernetes 集群」检查/测试连接的次按钮，且顶部 `节点/工作负载/Pod/服务与入口/事件` 均未呈现不可达态提示。
3. **刷新按钮缺乏上次成功同步时间提示**（反馈）：仅有一个无文字图标按钮，集群断连后用户不知道当前展示的是缓存还是实时探测失败。

### 12. 主机安全（`security.jpg`）
1. **筛选区四层叠压，首屏列表空间受压缩**（密度与对齐）：页头 → 统计横条 → 主页签（隐患/规则/扫描任务）→ 状态胶囊行（待处理/已确认…）→ 分类+三个下拉筛选行，共 5 层头部占满半屏高度。
2. **右侧图标列无表头语义且隐患行缺乏一键定位/处理预览**（表格对齐）：`最近发现` 右侧孤立出现一个紫色小图标（事件关联），列宽与对齐不够明确，且部分列左对齐与时间列间距偏宽。
3. **侧栏红标 `1` 与页内「隐患 34」口径说明不直观**（数据一致性认知）：侧栏红标实际是 `高危 1`（[AppShell.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/app/AppShell.tsx#L97-L99)），但页面首行「待处理 34」视觉权重高于「高危 1」，建议在统计条中把高危/严重视觉权重更清晰对齐侧栏。

### 13. 远程终端（`terminal.jpg`）
1. **短列表强行撑满整屏形成巨大空黑框**（密度与对齐）：[SessionsPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/terminal/SessionsPage.tsx#L188) 使用 `PinnedPage scroll="card" fill`，仅 2 条历史记录却把卡片边框强拉到底部，留下大片无内容黑框。
2. **行首展开箭头过小且缺少页头主操作引导**（交互与页头）：`>` 图标视觉偏弱；列表上方无「申请终端（去设备页）」快捷入口，用户打开本页后不知如何发起新终端。
3. **时间列重复年份日期且右侧留白较多**（表格密度）：`11月23日 23:31 – 11月23日 23:44` 同日重复写两次日期，缩短为 `11-23 23:31–23:44` 更利扫读。

### 14. 工作流（`workflows.jpg`）
1. **同名工作流混淆且预设区「已创建」仍保留亮紫色主按钮「一键启用」**（信息层级 & 按钮层级）：上方存在两个同名 `每日健康简报 v1`（3 步旧版与 4 步新版），下方预设区 `每日健康简报` 既标着 `已创建`，右下角却依然挂着与另外两张未创建预设一模一样的实心紫色 `▷ 一键启用`——整屏同时出现 **4 个实心紫色主按钮**（页头 1 个 + 预设 3 个），违反 [开发约定.md](file:///E:/Dev/Repos/Active/Picus/docs/开发约定.md#L131)「一屏一个实心主按钮」。
2. **预设卡片上的示例缩略图偏小且与上方已有工作流视觉竞争**（信息层级）：用户已有运行中的工作流时，下方预设区默认全展开且带三张高对比度图表截图，视觉权重反压过上方真正活跃的工作流。
3. **手动触发工作流卡片右上角无启用开关导致行首对齐不一致**（对齐）：前两张卡右上只有垃圾桶，第 3 张多了蓝色 Switch，视觉节奏略跳。

### 15. 巡检任务（`inspections.jpg`）
1. **「新建巡检」按钮在页头和空状态卡片里重复出现**（按钮重复）：右上角紫色主按钮 `新建巡检` 与下方框内次按钮 `新建巡检` 完全同功能同文案（[InspectionsPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/inspections/InspectionsPage.tsx#L116-L125)）。
2. **空状态视觉重心失衡、全页大片黑空**（空状态）：左上角一个扁平小框仅 2 行字（无图标、无一句话价值说明），下方 ~80% 视口纯黑。
3. **缺少默认内置巡检项/作用域的轻量说明**（首次使用引导）：首次进入的用户不清楚「巡检」与「工作流·定时简报」的区别，空状态需补一句极简边界说明（按约定仅 1 句）。

### 16. 审批中心（`approvals.jpg`）
1. **与首页「待我处理 1」数据割裂**（数据一致性）：默认「待我审批」为空，且 4 个页签都没有数字徽标（仅在 >0 时显示），用户从首页看到「待我处理 1」点过来看到空页，无法得知过期单其实藏在「我发起的」里。
2. **空状态卡片被 `fill` 强拉成满屏空黑框**（空状态）：[ApprovalsPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/actions/ApprovalsPage.tsx#L114) 用了 `fill`，导致两行左对齐空提示孤零零挂在 800px 高的大黑盒左上角。
3. **标题文案与侧栏不一致**（文案）：侧栏叫 `审批中心`，页面 H1 却只叫 `审批`（`approvals.jpg`），而同级页面「巡检任务」「远程终端」「主机安全」均与侧栏保持一致。

### 17. 技能（`skills.jpg`）
1. **顶部标签栏折成两行且缺少「常用/已启用」快速筛选**（密度与对齐）：14 个分类胶囊折成两行，与搜索框混排，右侧孤立一个小排序图标；大量内置技能「用过 0 次」平铺无主次。
2. **卡片底部工具芯片固定展示 2 个 + `+N` 且 `get_metric_capabilities` 等底层工具名偏技术化**（信息层级）：用户扫读时最关心的是「何时触发/适用组件」，底层工具名可进一步弱化对比度或移入详情抽屉。
3. **卡片描述 2 行截断后无悬停全览**（交互）：部分技能说明在第 2 行末尾被截断，需点进才能看全。

### 18. MCP（`mcp.jpg`）
1. **「添加 MCP 服务」按钮在页头和空状态重复**（按钮重复）：[McpPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/mcp/McpPage.tsx#L133-L152) 右上紫色主按钮与空状态框内按钮完全重复。
2. **空状态扁平贴顶、大片空白**（空状态）：与巡检任务同病，空状态框仅占 90px 高，下方全黑；页头还有 `本平台的 MCP 地址` 按钮，未说明「接入外部 MCP」与「对外暴露本平台 MCP」的双向关系。
3. **页面直接手写 `<header>` 未复用 `PageHeader`**（组件一致性）：[McpPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/mcp/McpPage.tsx#L127-L134) 为塞进 `InfoTip` 绕开了共享 `PageHeader`。

### 19. 知识中心（`knowledge.jpg`）
1. **样例文档卡片时间（9 月/6 月）与顶部「最近导入 2026年11月23日」冲突**（数据一致性认知）：[KnowledgeListPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/knowledge/KnowledgeListPage.tsx#L257) 卡片底部展示的是文档内容自带的 `updated_at`（9月18日），顶部统计展示的是 `last_imported_at`（11月23日），无「更新于」前缀，用户易误判导入时间出错。
2. **头部信息条过多导致首屏文档卡偏下**（密度）：页头 → 页签 → 统计条 → 向量检索提示条 → 筛选栏，5 层叠加；「关键词检索（基础模式）· 配置向量模型」可合入统计条右侧或收纳为轻量徽标。
3. **卡片高度参差**（对齐）：第一张卡片标题折 2 行且带 2 个标签，第二张无标签，视觉重心不够整齐（建议给标签槽留统一最小高度或紧凑收底）。

### 20. 设置各子页（`settings-*.jpg` 共 14 张）
1. **数据陈旧与缺失值问题**（数据一致性，**高优**）：
   - `settings-kubernetes.jpg`：`k3s-lab` 显示绿点 `连接正常（11月23日 20:36）`，而实时 Kubernetes 页已断连——后端仅手动点击测试才回写 `kube_clusters.status`（[clusters.go](file:///E:/Dev/Repos/Active/Picus/server/internal/kube/clusters.go#L284-L299)），实时读库/概览失败未同步状态。
   - `settings-about.jpg`：「站点」一行值为空白（[AboutSection.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/settings/AboutSection.tsx#L20) 未对空字符串兜底 `—` 或隐藏该行）。
   - `settings-edge.jpg`：「共 4 台，在线 4 台」未提示存在同名残留设备，与设备页一致需消歧。
2. **表单容器宽度各写各的，大片右侧空白**（密度与对齐）：[SettingsPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/settings/SettingsPage.tsx#L51) 右栏无统一表单阅读宽度规范，导致 `settings-investigation.jpg`、`settings-site-notes.jpg`、`settings-imbot.jpg` 面板撑满 1100px 宽，内部控件（`w-24` 数字框或窄标签）孤立缩在最左；`settings-investigation.jpg` 中「每小时最多自动调查」输入框旁的蓝色进度条外观极像滑块（实为 `本小时已用 2/10` 进度条），且未展示当前生效的 `report_language`（导致英文界面用户完全不知道为何报告是中文）；`settings-discovery.jpg` 中「新建 SNMP 配置」页头与空状态按钮再次重复，下方 27 条厂商档案无折叠/分页提示。
3. **审计日志目标列不友好 & 设置侧栏存在硬编码颜色**（可读性 & 主题规范）：`settings-audit.jpg` 的「目标」列直接显示 `assistant_conversation:11`、`page:22`、`topology_node/67751`（分隔符还不统一，且不可点击直达对应对象）；`settings-redaction.jpg` 脱敏示例文字偏小且缺对比度；`settings-users.jpg` 列表列宽过松；[SettingsPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/settings/SettingsPage.tsx#L43) 选中态硬编码 `text-white` 而非 `text-fg`。

---

## 二、跨页一致性问题

| 维度 | 现状问题（证据） | 统一规范建议 |
|---|---|---|
| **1. 空状态（EmptyState）** | [EmptyState](file:///E:/Dev/Repos/Active/Picus/web/src/ui/index.tsx#L120-L128) 左对齐贴顶、无图标、padding 仅 `py-6`；配合 `PinnedPage fill`（`approvals.jpg`、`terminal.jpg`）变成左上角 2 行字 + 800px 黑箱；无 `fill`（`inspections.jpg`、`mcp.jpg`）变成顶上一条窄盒 + 满屏黑空；且 `inspections`、`mcp`、`settings-discovery` 出现**页头 + 空状态双按钮重复**（而 `devices`、`settings-kubernetes` 已隐藏页头按钮）。 | 升级共享 `EmptyState`：居中布局（`min-h-[320px] items-center justify-center text-center`）、支持可选 `icon`、限制文案最大宽度 `max-w-sm`。**硬规则**：列表为空时隐藏页头主创建按钮，把唯一的实心主按钮收敛到 `EmptyState` 内（参考 Linear / Grafana 空工作区）。 |
| **2. 页头动作区（PageHeader）** | 主按钮数量失控：`workflows.jpg` 一屏 4 个实心紫按钮；`investigation-report.jpg` 顶栏塞 7 个动作；`services.jpg`/`explore-logs.jpg` 未配置 Grafana 时仍占大号置灰按钮；`McpPage`、`HomePage`、`ReportDetailPage`、`IncidentDetailPage` 各自手写 `<header>` 未复用 `PageHeader`；`approvals.jpg` 标题（审批）与侧栏（审批中心）不一致。 | 严守「一屏最多 1 个实心主按钮」；页头操作超过 4 个时，低频项（如另存为模板、对比、删除）收进 `··· 更多` 下拉（参考 Linear / GitHub / Grafana）；外部链接（Grafana）未配置时隐藏或收进次级菜单，不占主位；所有页面标题与侧栏 `nav.ts` 保持一致。 |
| **3. 间距与容器宽度** | 设置页 13 个子页各自指定宽度：`AboutSection` `560px`、`ClustersSection`/`AuditSection` `1120px`、`AutoSection`/`SiteNotesSection`/`BotsSection` 无上限撑满整屏；`PinnedPage` 的 `fill` 在短列表页（`terminal.jpg`）造成冗余底部空框；`security.jpg`、`knowledge.jpg`、`topo-layers.jpg` 顶部工具栏 4–5 层堆叠。 | 建立两档内容容器宽度：表单/设置类统一 `max-w-[720px]`，表格/双栏配置类统一 `max-w-[1120px]`；列表页短数据不强制 `fill` 撑高空卡片（仅空状态需要居中视口高度）；工具栏合并同类筛选，头部控制在 ≤ 3 行。 |
| **4. 表格（Table）** | 排序交互不统一：`services.jpg` 同时存在顶部整行宽「排序」下拉与表头可点排序；`devices.jpg`、`incidents.jpg`、`settings-users.jpg` 列宽分配偏松；`settings-audit.jpg` 目标列直接暴露原始内部 ID 且无跳转；`devices.jpg` 标签栏因 `overflow-x-auto` + `-mb-px` 在 Windows 出现原生竖向滚动条。 | 统一修复所有水平 Tab 容器（`ResourcesHeader`、`KubePage`、`ReportsGalleryPage`）去除 `-mb-px` 引发的纵向滚动条（改用 `overflow-y-hidden` 或内阴影下划线）；有表头排序的表格移除冗余全宽排序下拉；内部对象标识统一做「可读类型 + 链接」格式化。 |
| **5. 徽标与状态点（Badge / StatusPill）** | 存在至少 4 套状态表达：`StatusPill`（软底圆角胶囊）、`Dot + 文字`（`settings-kubernetes.jpg`、`kube.jpg`）、裸灰 `Badge` 堆砌（`services.jpg` 每行 2 个）、原生圆点（`security.jpg`、`services.jpg` 统计条）。K8s 状态在首页、K8s 页、设置页三处红绿不一。 | 收口为 2 套语义：状态结果统一用 `StatusPill`（或统一带点 `StatusPill`），元数据标签（如传输方式、类型）用中性低对比 `Badge`；去掉全表重复的恒定噪声标签（如全员「采样情况未知」）。 |
| **6. 主题 Token 与三语一致性** | 控制台当前为纯深色体系（浅色仅存在于报告打印/HTML 导出），[SettingsPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/settings/SettingsPage.tsx#L43) 仍有 `text-white` 硬编码；打印浅色模式下图表峰值标签裁切（`slides-p1.jpg`）。三语方面：UI 壳层翻译完整度高，但存在两类断裂——① AI 报告正文随 `server.report_language` 固定中文却无任何语言标注或设置页入口；② 重启类事件描述（`挂掉时间/拉起时间`）硬编码中文，在 `incident-detail-en.jpg` 直接破窗。 | 清除源码中剩余颜色字面量；打印视图图表边界防裁切；在报告头与设置·自动调查中明确暴露/提示报告生成语言（不扩复杂翻译功能）；后端重启事件描述改为结构化参数由前端按 UI 语言渲染。 |

---

## 三、落地清单（v0.1.1 打磨期）

> **优先级策略**：**P0 控制在一轮可做完**（前端 6 项 + 后端 4 项），优先消除数据矛盾、白屏/截断缺陷和最刺眼的空状态/页头问题；P1 为高频工作台质感与对齐打磨；P2 为细节润色。所有参考开源项目**仅借鉴布局与交互思路，代码完全自研**。

### A. 前端（agy）

#### P0（本轮必做，一轮收完）

| # | 事项 | 涉及文件 | 借鉴参考（只借思路） | 验收标准 |
|---|---|---|---|---|
| F-P0-1 | **修复拓扑页头摘要缺字与画布截断/暗化/边标签压框** | [TopologyPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/topology/TopologyPage.tsx#L556-L575)、[topology.json](file:///E:/Dev/Repos/Active/Picus/web/src/locales/zh-CN/topology.json#L177-L186)、[en/topology.json](file:///E:/Dev/Repos/Active/Picus/web/src/locales/en/topology.json)、[Canvas.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/topology/Canvas.tsx#L589-L676)、`web/src/pages/topology/topology.css` | **Kiali** Service Graph（异常摘要拼接、焦点高亮保留 ~0.35 背景可读性、自适应完整 fitView） | 1) `unhealthyNodes=0` 时横幅显示 `4 条活跃事件 · 影响 accounting、flagd-ui 链路`，无多余 `· ，`；2) 默认 `1440×900` 视口下分层视图与调用链视图首屏完整显示所有主机与节点，左右不被截断；3) 调用链非高亮节点保持可读（opacity ≥ 0.35），边指标胶囊不压盖目标节点边框。 |
| F-P0-2 | **升级共享 `EmptyState` 并消除双按钮重复与黑箱留白** | [ui/index.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/ui/index.tsx#L120-L128)、[InspectionsPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/inspections/InspectionsPage.tsx)、[ApprovalsPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/actions/ApprovalsPage.tsx)、[McpPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/mcp/McpPage.tsx)、[DiscoverySection.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/topology/DiscoverySection.tsx) | **Linear / Plane** 空状态（居中图标 + 单句说明 + 唯一实心主 CTA，避免页头与正文按钮重复） | 1) `inspections`、`mcp`、`approvals`、`settings-discovery` 空状态均视觉居中、带轻图标与 1 句说明，无左上角缩成一团的大片黑空；2) 空列表时页头隐藏重复主按钮，全屏仅保留空状态内 1 个主 CTA；3) `ApprovalsPage` H1 文案与侧栏统一为「审批中心」。 |
| F-P0-3 | **修复 AI 助手报告发布失败白屏** | [MessageList.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/assistant/MessageList.tsx#L140-L195)、[Chat.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/assistant/Chat.tsx#L296-L298)、[assistant.json](file:///E:/Dev/Repos/Active/Picus/web/src/locales/zh-CN/assistant.json) | **Open WebUI / LobeChat** 工具执行失败兜底卡片（明确失败原因 + 一键重试，隐藏无效评价栏） | 当助手消息已结束但 `content` 为空且 `pages` 为空时：自动渲染失败提示条（提取最近失败工具原因，如 `publish_page` 校验未通过）+「重试」按钮；隐藏该条无内容消息的「转成报告」和 👍👎。 |
| F-P0-4 | **修复设备页 Tab 栏 Windows 原生竖向滚动条残影 & 清除 `text-white` 硬编码** | [ResourcesHeader.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/devices/ResourcesHeader.tsx#L8-L38)、[KubePage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/kube/KubePage.tsx#L128)、[ReportsGalleryPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/ReportsGalleryPage.tsx#L418)、[SettingsPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/settings/SettingsPage.tsx#L43) | **Grafana / Backstage** Tab 导航条（`overflow-y-hidden` + 内部底边指示条避免负 margin 溢出） | 1) Windows Chromium `1440×900` 下 `devices`、`kube`、`reports` 页签右侧均无竖向滚动条残影；2) `SettingsPage` 选中态改为 `text-fg`。 |
| F-P0-5 | **修复打印视图峰值标签左端裁切 & 关于页空字段兜底** | [buildOption.ts](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/blocks/chart/buildOption.ts#L267-L297)、[AboutSection.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/settings/AboutSection.tsx#L17-L24) | **Apache Superset / ECharts** 边界自适应标注（左 20% 右对齐、右 20% 左对齐） | 1) `slides-p1` 峰值位于 x=0 时完整显示 `5.21% @ 01:32:45`，不被左边界裁切；2) 设置·关于页 `site.name` 为空时显示 `—`（或隐藏空行），不出现空白键值行。 |
| F-P0-6 | **修复事件详情长指纹撑行 & K8s 页断连状态一致性展示** | [IncidentDetailPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/incidents/IncidentDetailPage.tsx#L538-L563)、[KubePage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/kube/KubePage.tsx#L152-L164)、[OverviewTab.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/kube/OverviewTab.tsx#L22-L24) | **Grafana OnCall** 事件元信息标签折叠 + **Lens / Headlamp** 集群断连恢复引导 | 1) 事件详情 `group_key` 截断为 `max-w-[260px] truncate`（悬浮/点击可复制完整串），不再挤占整行；2) K8s 页当 overview 报 `kube.unavailable` 时，顶栏集群状态点同步变红，错误卡增加居中样式与「前往集群设置检查」次按钮（管理员可见）。 |

#### P1（下一轮重点质感与密度打磨）

| # | 事项 | 涉及文件 | 借鉴参考（只借思路） | 验收标准 |
|---|---|---|---|---|
| F-P1-1 | **收口首页待办与资产健康视觉层级** | [Tiles.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/home/Tiles.tsx)、[TodoPanel.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/home/TodoPanel.tsx)、[AssetsPanel.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/home/AssetsPanel.tsx) | **Grafana Home / Backstage Overview**（异常聚合 + 均匀栅格，避免孤立错位卡片） | 1) 配合后端 B-P0-2，首页「待我处理」KPI 与「待我审批」口径清晰对应（个人已过期申请归入弱提示子区，不抬高待处理红/主数字）；2) 当全部 K8s 集群不可达时，节点/Pod 不再各自占满红卡，改为附在集群卡内或统一等高占位；3) 5 卡栅格在宽屏采用 3+2 自适应填满（或 `flex` 均分）不留右下空洞。 |
| F-P1-2 | **报告详情布局防留白 & 顶栏动作收拢** | [PageView.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/blocks/PageView.tsx#L360-L368)、[ReportDetailPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/ReportDetailPage.tsx#L289-L485)、`web/src/pages/reports/SubscriptionControl.tsx` | **Metabase / Superset** 看板自适应行高 + **Linear** 顶栏主次分离（主按钮 + `···` 菜单） | 1) 网格行改为 `items-start`（仅同类并排图表等高），消除 `属性概览` 与 `排序与候选` 大片拉伸黑空；单张半宽 `topStats` 卡自动跨全宽；2) 顶栏保留「版本、导出、分享」+「··· 更多」（收拢版本对比、另存为模板、前往原对象、删除）；3) 「未绑定 IM」仅在点击订阅弹窗内提示，不在每份报告元数据栏常驻告警。 |
| F-P1-3 | **服务监控去噪 & 清理冗余排序条** | [ServicesPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/telemetry/ServicesPage.tsx#L117-L136)、[ServicesPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/telemetry/ServicesPage.tsx#L310-L389) | **SigNoz Services**（简洁 RED 指标表，采样/覆盖率收进详情页与悬停提示） | 1) 移除服务名旁恒定出现的 `采样情况未知` 灰胶囊，将覆盖命中数改为轻量悬停 InfoTip 或移入服务详情页；2) 移除独立占满整行的「排序」下拉（保留表头点击排序）；3) 未配置 Grafana 外链时隐藏置灰按钮。 |
| F-P1-4 | **数据探索·调用链默认排序与精选首条** | [TracesPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/telemetry/TracesPage.tsx#L168-L172)、[TracesPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/telemetry/TracesPage.tsx#L370-L374) | **Jaeger / Grafana Tempo Explore**（列表头部提供「最慢 / 错误优先 / 最新」切换） | 1) 调用链列表头部新增紧凑排序切换（默认「错误优先 → 耗时降序」或有错误/多 Span 优先选中），首次打开不再落到 0ms 单 Span 空瀑布；2) 日志页（[LogsPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/telemetry/LogsPage.tsx)）将 `unknown` 级别弱化为浅灰纯文本 `—`，突出 `warn`/`error` 胶囊。 |
| F-P1-5 | **统一设置页表单宽度、语言提示与审计目标可读性** | [AutoSection.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/investigate/AutoSection.tsx)、[SiteNotesSection.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/investigate/SiteNotesSection.tsx)、`web/src/pages/account/AccountSection.tsx`、`web/src/pages/imbot/BotsSection.tsx`、[AuditSection.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/settings/AuditSection.tsx#L77) | **Grafana / Gitea / Linear Settings**（`max-w-[720px]` 表单阅读列 + 可点击审计对象链接） | 1) 表单类设置页统一 `max-w-[720px]`，消除右侧大片空白；2) `AutoSection` 将「每小时限额」与「本小时已用」进度条视觉拆行/清晰标注（不再像滑块），并显示当前 `report_language` 只读提示（或与后端联动可配）；3) `AuditSection` 目标列将 `page:22`、`assistant_conversation:11`、`topology_node/67751` 格式化为可读标签并支持点击跳转。 |
| F-P1-6 | **工作流去重主按钮 & 终端短列表取消强撑高度** | [ListPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/workflows/ListPage.tsx#L292-L315)、`web/src/pages/workflows/templates.tsx`、[SessionsPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/terminal/SessionsPage.tsx#L186-L199) | **n8n Workflows**（已有工作流优先，预设卡片降级次按钮；已创建预设改为「查看工作流」） | 1) 工作流预设卡「一键启用」改为 `secondary` 样式，且「已创建」的预设改为跳转已有工作流，全屏保持 1 个实心紫按钮；2) 远程终端 `PinnedPage` 在非空短列表时不强行 `fill` 空黑框，页头增加「从设备发起」次引导；时间范围同日合并显示。 |

#### P2（细节润色）

| # | 事项 | 涉及文件 | 借鉴参考（只借思路） | 验收标准 |
|---|---|---|---|---|
| F-P2-1 | **事件列表默认「进行中」并补充根因状态微标** | `web/src/pages/incidents/IncidentListPage.tsx` | **Grafana OnCall / PagerDuty** 活跃事件队列 | 首次进入默认筛选「进行中」（无活跃时自动切「全部」或给快捷切换），每行附带调查状态微标（调查中/待确认/已确认）。 |
| F-P2-2 | **报告画廊去副标题、去重复「打开」按钮；英文报告加语言微标** | [ReportsGalleryPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/ReportsGalleryPage.tsx#L165-L173)、[ReportDetailPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/ReportDetailPage.tsx#L465-L485)、[ReportPanel.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/investigate/ReportPanel.tsx) | **Metabase Collections** 极简卡片 + **GitHub** 生成内容语言标牌 | 1) 画廊移除标题下副标题及卡片左下冗余「打开」按钮（整卡可点，底部仅留时间/来源与分享删除）；2) 当报告语言与当前 UI 语言不同时，在标题元数据旁显示轻量 `ZH` / `EN` 徽标及悬停说明（由 `report_language` 决定）。 |
| F-P2-3 | **主机列表展示 `#ID` 消歧、知识库标明「更新于」、拓扑抽屉防重叠** | [DevicesPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/devices/DevicesPage.tsx#L221-L228)、[KnowledgeListPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/knowledge/KnowledgeListPage.tsx#L256-L258)、`web/src/pages/topology/NodePanel.tsx`、[SecurityPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/security/SecurityPage.tsx) | **NetBox Devices**（同名主机显式 ID 徽标）+ **Outline** 文档时间语义 | 1) 同名主机副标题附带 `#ID` 与 Edge 版本；2) 知识卡片日期写明「内容更新于 9月18日」，消除与「最近导入」的误会；3) 拓扑右侧抽屉「未识别的监听进程」端口号截断不与 `+ 新建规则` 碰撞；4) 主机安全头部统计条与筛选条合并瘦身。 |

---

### B. 后端（Codex）

#### P0（本轮必做，解决核心数据一致性与阻塞）

| # | 事项 | 涉及文件 | 借鉴参考（只借思路） | 验收标准 |
|---|---|---|---|---|
| B-P0-1 | **同步 Kubernetes 实时探测状态，消除设置页/集群页/首页状态漂移** | [clusters.go](file:///E:/Dev/Repos/Active/Picus/server/internal/kube/clusters.go#L130-L143)、[resources.go](file:///E:/Dev/Repos/Active/Picus/server/internal/kube/resources.go#L417-L420)、`server/internal/kube/summary.go` | **Rancher / Argo CD** 集群运行时健康叠加（List API 叠加最近一次实时读/探测结果，而非仅依赖手动测试缓存） | 当 `overview`/资源读取或 `Summaries` 探测到集群不可达（或恢复可达）时，更新内存健康快照并异步节流写回 `kube_clusters.status` / `checked_at`；`GET /api/v1/kube/clusters` 返回最新一致状态，设置页、K8s 顶栏芯片与首页 3 处状态完全一致。 |
| B-P0-2 | **分离首页「待我处理」可操作项与「已过期/已驳回申请通知」** | [todo.go](file:///E:/Dev/Repos/Active/Picus/server/internal/home/todo.go#L134-L212) | **GitHub Notifications / Linear Inbox**（Actionable Queue 与 FYI 通知分开计数） | `GET /api/v1/home/todo` 将 `requests`（个人已过期/已驳回申请）明确标记为非阻塞通知（或排除在 `todo` 待处理总计之外，仅在 `approvals`/`incidents`/`terminal`/`inspections` 计入待办总数），确保无待审单、无未认领 P1/P2 时首页「待我处理」为 `0`，与审批中心「待我审批」一致。 |
| B-P0-3 | **修复 AI 助手 `publish_page` 连续校验失败后落库空白 `complete` 消息** | `server/internal/assistant/`（回复结束与 `publish_page` 失败兜底逻辑）、`server/internal/pages/`（检查 `error-latency-dual-axis` 模板校验失败原因） | **OpenAI Assistants / Dify Agent**（工具全失败且无文本输出时自动生成可诊断的 `page_fallback` 或转为可重试失败态） | 当 `publish_page` 连续校验失败且最终无正文输出时，服务端必须写入结构化 `page_fallback`（含校验失败字段与原因）或将消息标为 `failed` + 明确错误码，禁止落库 `status="complete"` 且 `content=""`、`pages=[]` 的空白消息；同时核查 `error-latency-dual-axis` 模板 schema 与提示词对齐，恢复 rc.2 同问法正常出图。 |
| B-P0-4 | **修复故障组主事件依据滞后 & 调查报告「缺口」计数双口径不一致** | `server/internal/incidents/`（故障组成员增补时的 `primary` 决策记录）、`server/internal/pages/` 与 `server/internal/investigate/`（报告快照 `gaps` 计数生成） | **Grafana Incident / PagerDuty** 单一事实源（Detail 与 Report 共用同一计数口径） | 1) 多事件故障组（`member_count > 1`）中 `group.log` 最新 `primary` 依据不再残留 `only_member`（「组内唯一事件」）；2) 同一份调查报告在事件详情面板与报告详情页的 `缺口` 数完全一致（统一包含或明确区分 `gaps + system_gaps`）。 |

#### P1（下一轮一致性与国际化补齐）

| # | 事项 | 涉及文件 | 借鉴参考（只借思路） | 验收标准 |
|---|---|---|---|---|
| B-P1-1 | **重启类事件描述支持结构化多语言，修复英文界面出现「挂掉时间/拉起时间」** | `server/internal/restarts/`（生成事件 description 处）、`server/internal/incidents/` | **Kubernetes Events / Grafana Alerting**（结构化字段下发，前端按 locale 渲染） | 重启类事件的起止时间/退出码以结构化字段或 i18n key 下发（与现有 `TitleTranslation` 同模式），`en` 界面下事件详情页摘要与时间线不再出现硬编码中文「挂掉时间 / 拉起时间」。 |
| B-P1-2 | **首页「服务」资产健康计数口径统一** | [assets.go](file:///E:/Dev/Repos/Active/Picus/server/internal/home/assets.go#L177-L203)、`server/internal/telemetry/` | **SigNoz / Datadog Service Catalog**（服务总数与状态分桶严格守恒） | 核查 `home.jpg` 中服务卡 `9 / 104`、`未知 8` 与 `services.jpg` 的 `17 个服务` 差异根因（排除把无调用组件/瞬态指标混入 `total` 却未纳入 `issues` 的情况），保证 `Total = OK + Warn + Bad + Unknown + Idle`，且 `Issues` 摘要与 `Unknown`/`Warn`/`Bad` 数量自洽。 |
| B-P1-3 | **暴露 `report_language` 只读信息供设置页与报告页展示** | `server/internal/investigate/`（设置接口返回当前生效 `report_language`）与 `server/internal/pages/`（快照元信息带 `language` 字段） | **GitLab / Grafana** 系统级配置回显 | 前端能在「设置 · 自动调查」读取当前 `report_language`，并在报告详情页准确判断报告语言是否与当前 UI 语言一致（无需猜测）。 |

#### P2（细节优化）

| # | 事项 | 涉及文件 | 借鉴参考（只借思路） | 验收标准 |
|---|---|---|---|---|
| B-P2-1 | **规范审计日志 `target` 格式** | `server/internal/topology/`、`server/internal/auth/`（审计 target 统一使用 `<kind>:<id>`） | **Kubernetes Audit / Gitea Audit** 统一资源 URI 格式 | 将 `topology_node/67751` 统一为 `topology_node:67751`，便于前端审计页统一解析为可读名称与直达链接。 |

---

> **建议执行顺序**：先由后端（Codex）并发完成 **B-P0-1 ~ B-P0-4**，同时前端（agy）并发完成 **F-P0-1 ~ F-P0-6**；一轮合并后在 rc 虚拟机真环境重截受影响页面（重点复测 `topo-layers`、`topo-flow`、`home`、`kube`、`settings-kubernetes`、`assistant`、`inspections`、`approvals`、`mcp`、`devices`、`slides-p1`、`incident-detail-en`），确认 P0 全绿后再进 P1。

---

## 四、rc.4 复查

对照 rc.4 全站 44 张实机截图（`rc4-shots/`）完成逐页复检：前两轮 P0 全部及 P1 主体已明显改观（首页 3+2 栅格、K8s 断连引导、空状态居中单主按钮、报告瀑布去留白、调用链优先错误与慢链排序、审计目标可点击链接、工作流单主按钮均已生效）。本轮补齐剩余遗留问题、清单 `F-P2-1 ~ F-P2-3` 与 P1 遗留项，并挑出截图中的可读性/一致性细节收尾。

### 1. rc.4 遗留问题与 P1/P2 收尾

| 类别 | 改动项 | 涉及文件 | 借鉴思路 | 改后效果 |
|---|---|---|---|---|
| rc.4 遗留 | **设备页同名主机 `#ID` + Edge 形态与版本** | `DevicesPage.tsx`、`devices.json` | **NetBox Devices** | 当主机列表出现同名主机（如两台 `hadoop102`）时，行内 `#ID` 以高对比胶囊标出（其余行弱化呈现 `#ID`），副标题拼接 `主机版 Edge / Kubernetes Edge + edge_version`，搜索框支持按 `#ID` 或数字 ID 过滤。 |
| rc.4 遗留 | **拓扑调用流非高亮节点提亮与画布边距** | `Canvas.tsx` | **Kiali Service Graph** | 活跃事件被动高亮时，背景节点/边对比度由 `--topo-dim:.4 / edge opacity:.26` 提高到 `.68 / .45`（主动选中与悬停调至 `.56 / .36`），保住红/黄故障链路焦点的同时让所有非高亮服务名可辨认；`fitPadding` 拓宽至 `{ top: 56, bottom: 64, left: 36, right: 36 }`，避免左端节点贴边。 |
| rc.4 遗留 | **远程终端短列表去大片空白** | `SessionsPage.tsx`、`terminal.json` | **Teleport / HashiCorp Boundary** | 当列表 ≤ 3 条时默认自动展开最新一条时间窗以直接呈现终端会话与回放入口（仍可点击收起）；无行内操作时隐藏右侧空置 `操作` 列；收紧 `设备` 列宽并在未分页时于卡片底部增加条数与展开提示条。 |
| rc.4 遗留 | **设置·关于空字段兜底** | `AboutSection.tsx`、`session.ts`、`settings.json` | **Grafana Settings** | `site.name` 与 `site.timezone` 为空时由浅灰 `—` 改为明确可读的 `未设置 / Not set`；`version` 缺省显示 `未知`；若接口携带 `build` 字段（哪怕为空）渲染 `构建` 行并兜底 `未记录`，待后端补齐构建信息后自动显示。 |
| P1 遗留 | **服务监控与详情补齐命中数 InfoTip** | `ServicesPage.tsx`、`ServiceDetail.tsx`、`ServiceApmPanels.tsx` | **SigNoz Services** | 延续 P1 去噪结论（去掉恒定出现的 `采样情况未知` 灰胶囊），将 `traces_found / search_limit_reached` 与采样/RED 说明收进服务名旁的轻量 `InfoTip`；服务详情页同步收口并移除重复 `采样情况未知` 胶囊。 |
| F-P2-1 | **事件列表默认「进行中」+ 根因调查状态微标** | `IncidentListPage.tsx`、`investigate/api.ts`、`incidents/parts.tsx`、`zh-CN/incidents.json` | **Grafana OnCall / PagerDuty** | 保持默认 `status=active`；在不改后端列表接口的前提下，用 `useQueries` 复用 `['investigate', 'incident', id]` 查询缓存为当前页每条主事件附带调查状态微标（排队中/调查中/待确认/已确认/已否定/未能得出结论/失败）；顺带把 `parts.tsx` P1 徽标硬编码 `text-white` 改为 `text-on-accent`，修复 `zh-CN/incidents.json` 中 `KafkaUnderReplicatedPartitions` 的 `????` 乱码占位。 |
| F-P2-2 | **报告画廊瘦身 + 跨语言报告 `ZH/EN` 微标** | `ReportLanguageBadge.tsx`、`ReportsGalleryPage.tsx`、`ReportDetailPage.tsx`、`ReportPanel.tsx`、`reports.json` | **Metabase Collections + GitHub** | 画廊去掉页头副标题与每张卡片左下角冗余「打开」按钮（整图与标题直达报告），并将类型、版本、时间与分享/删除合并为单行页脚；当报告 `language` 与当前 UI 语言不同时，在画廊卡片、报告详情页、事件根因报告头显示轻量 `ZH / EN` 徽标与悬停说明。 |
| F-P2-3 | **知识「内容更新于」、拓扑端口防撞、安全筛选收敛** | `KnowledgeListPage.tsx`、`VectorIndexPanel.tsx`、`knowledge.json`、`NodePanel.tsx`、`SecurityPage.tsx`、`FindingsTab.tsx`、`security.json` | **Outline + GitHub Security** | 知识卡片日期改为「内容更新于 {{date}}」以区分顶部「最近导入」；拓扑右侧抽屉 `UnrecognizedListeners` 限制端口宽度 `max-w-[110px] truncate`（带完整 `title`）防止挤压 `+ 新建规则`；安全页将与主 Tab 重叠的第二行分类下划线 Tab 收拢为 `类别` 下拉筛选与一键重置，并将末尾事件链接列表头文字由 `sr-only` 改为可见 `事件`。 |

### 2. rc.4 截图自查新发现（每页 ≤ 2 条，均已修复）

| 截图 / 页面 | 发现的问题 | 本轮改动 | 借鉴思路 |
|---|---|---|---|
| `explore-metrics.jpg`（数据探索·指标） | 每张 2×2 卡片标题下方常驻截断的原始 PromQL，视觉噪且挤占绘图高度 | 仅临时 `?query=` 卡片保留行内表达式；常规面板将 PromQL 收进标题旁 `InfoTip` | **Grafana Explore Panel** |
| `service-detail.jpg`（服务详情） | 头栏常驻 `采样情况未知` 灰胶囊且顶部核心卡 `实例` 显示「缺失」无解释 | 头栏采样与命中数并入 `InfoTip`；`实例` 缺失卡片补 `telemetry:services.instancesHint` 提示 | **SigNoz Service Detail** |
| `knowledge.jpg`（知识中心） | 顶部存在 5 层堆叠，无向量配置时的提示单独占一整行 | 将 `VectorIndexPanel` 的未配置提示（`关键词检索（基础模式）` + 去配置）内联并入统计条右侧 | **Outline Workspace** |
| `skills.jpg`（技能目录） | 14 个分类标签换两行后，右侧「按使用次数排序」按钮孤立悬在第二行尾；卡片 2 行描述无悬停全文 | 工具栏拆为「搜索 + 来源 + 排序」首行与「分类标签」次行；描述段补全 `title` 属性 | **Linear / Raycast** |
| `settings-audit.jpg`（审计日志） | `incident:ir:group:26->24` 这类复合 target 仍套用 `/incidents/:id` 路由生成死链 | `formatAuditTarget` 仅对纯数字 ID 资源生成站内直达链接，复合 ID 保留友好前缀与原始串 Tooltip | **Gitea Audit Log** |
| `assistant-chat.jpg`（智能助手） | 报告结果卡标题未加 `min-w-0`，超长标题可能挤压右侧 `v1` 版本徽标 | 标题链接加 `min-w-0 truncate`，版本 `Badge` 外层加 `shrink-0` 防止压缩 | **Open WebUI** |
| `home.jpg` / `incidents.jpg` / `kube.jpg` / `approvals.jpg` / `inspections.jpg` / `mcp.jpg` / `workflows.jpg` / `explore-traces.jpg` / `explore-logs.jpg` / 其余设置子页 | 整体布局、状态对比、空状态及三语对齐均达可用标准，无新增前端阻断项（`home.jpg` 未知服务数与 `incidents.jpg` 英文重启详情受后端 B-P1-1/B-P1-2 控制，不在前端越界处理） | 保持现状不冗余重构 | — |

---

## 五、卡片等高与内部滚动

### 1. 问题背景

基于用户反馈（`rc8-shots/user-assets-overview.png`，资产与安全总览页）及 `rc8-shots/` 全站截图排查，发现多处「多卡并排」页面因列表数据量差异造成一长一短：例如「资产与安全」总览页左列「待处理安全发现」展示约 6 条双行列表，而右列「主机状态」只有 3 台主机时卡片偏矮，右侧下方露出大片空白；同类问题也出现在首页三栏工作台、观测总览、自动化总览、Kubernetes 集群概览、服务详情、数据源指标能力网格以及知识库/模板库/工作流卡片网格。

### 2. 共享组件与样式模式

1. **细滚动条 `.ui-scroll`**（`web/src/styles.css`）：基于 `styles.css` 设计 token（`--color-line-strong`、`--color-dim`）定义 `5px` / `thin` 细滚动条，默认半透明，悬停或聚焦时加深；不设置 `overscroll-contain`，滚到卡片底部后滚轮可自然衔接整页滚动。
2. **共享溢出容器 `ScrollFade`**（`web/src/ui/ScrollFade.tsx`）：封装 `.ui-scroll` 滚动区与 `ResizeObserver + onScroll` 动态底部渐隐遮罩（4px 容差判定下方仍有内容时显示，触底后平滑淡出），支持 `panel` / `sidebar` / `bg` 三种表面渐变底色。
3. **共享容器变体 `Panel` / `HomePanel`**（`web/src/ui/index.tsx`、`web/src/pages/home/parts.tsx`）：新增向后兼容的可选属性 `scrollHeight?: PanelHeight`（`xs` / `sm` / `md` / `lg`）、`scrollAt?: PanelHeightBreak`（含响应式断点与容器查询断点 `cq-md` / `cq-lg` / `max`）及固定贴底 `footer` 槽位。
4. **稀疏态/截断态底部摘要 `CardSummary`**（`web/src/pages/home/parts.tsx`）：放在 `ScrollFade` 内通过 `mt-auto` 贴底，用于数据条数较少或达到展示上限时提供真实聚合摘要（严禁捏造假数据）。

### 3. 固定高度取值依据

四档高度全部对齐 8px 空间栅格，并刻意保留「半行露头」与底部渐隐，提示用户下方还有可滚动内容：

| 档位 | 高度 | 适用场景与行高推算 |
|---|---|---|
| `xs` | `240px` | 紧凑型多行元数据/标签网格卡（如设置·数据源指标能力卡：40px 标题 + 26px 底部计数 + 约 3–4 行指标标签）。 |
| `sm` | `288px` | 约 5 行紧凑列表或 Top 5 接口榜（46px 页头 + 5×42px 行高 + 留白 ≈ 288px，如 K8s 上排工作负载健康/异常卡、服务详情 Top 5 慢/错接口、观测动态）。 |
| `md` | `360px` | 标准总览内容卡，等价约 7 行单行列表或 5.5 行双行列表（46px 页头 + 7×42px ≈ 340px，取 360px 使第 6/7 行自然半露并触发底部渐隐，如资产与安全总览、自动化总览、K8s 下排重启 Pod/警告事件、服务上下游依赖）。 |
| `lg` | `416px` | 首页与观测主工作台三栏/双栏高密度卡片（46px 页头 + 多组列表/迷你拓扑图 + 固定 `footer`，如首页当前问题/待我处理/最近变更、观测总览服务健康/拓扑概览）。 |

对于单独跨满整行（或窄屏单列退化）的场景，采用 `scrollAt="max"`（仅设置 `max-h-[…]`，不强制固定高度），避免单卡因行少而产生无意义空框；对于独立卡片网格（知识库、报告模板、工作流、少服务态卡片），采用统一 `min-h` 与固定槽位（标题 `line-clamp`、标签槽 `min-h-[22px]`）保证同行卡片基线整齐。

### 4. 全站排查与改动范围

| 页面 / 模块 | 涉及文件 | 改造方式 | 稀疏态 / 溢出处理 |
|---|---|---|---|
| **资产与安全总览** | `web/src/pages/overview/AssetsDashboard.tsx` | 去掉 `xl:items-start`，双列并排卡片统一 `scrollHeight="md" scrollAt="xl"`（360px）；单卡跨行用 `scrollAt="max"`；上限提高至主机 30 / 安全发现 20 / 中间件 30 / 变更 20 | 主机少于等于 5 条显示在线数与均值 CPU/内存/磁盘；安全发现/中间件/变更显示真实计数与高危/状态分布；超上限提示前 N 项 |
| **观测总览** | `web/src/pages/overview/ObserveDashboard.tsx` | 上排「服务健康 + 拓扑概览」等高 `scrollHeight="lg" scrollAt="xl"`（416px），底部「关联进行中事件/近期变更」全宽 `scrollHeight="sm" scrollAt="max"`；单列/缺卡组合自动配对等高 | 服务列表上限提至 30；少于等于 5 条显示健康分布；拓扑 SVG 居中、图例贴底 |
| **自动化总览** | `web/src/pages/overview/AutomationDashboard.tsx` | 「待审批操作 + 运行与巡检时间线」双列等高 `scrollHeight="md" scrollAt="xl"`（360px），上限均提至 20；技能卡 `min-h-[116px]` + 描述 `min-h-8` | 审批/时间线稀疏态底部展示真实总量摘要 |
| **首页三栏工作台** | `HomePage.tsx`、`CurrentPanel.tsx`、`TodoPanel.tsx`、`ChangesPanel.tsx` | `CurrentPanel`、`TodoPanel` 用 `scrollHeight="lg" scrollAt="cq-md"`；`ChangesPanel` 用 `scrollHeight="lg" scrollAt="cq-lg"`（三栏桌面端 416px 等高，中屏两列时不强撑） | `CurrentPanel` 近期已恢复与 `TodoPanel` 个人申请 FYI 贴底锚定；溢出「查看全部」固定进 `footer`；`ChangesPanel` 在详情页侧栏仍保留原 `limit` 折叠行为 |
| **Kubernetes 集群概览** | `web/src/pages/kube/OverviewTab.tsx` | 复用共享 `HomePanel`（删除本地重复 `Panel`）；上排 2 卡 `scrollHeight="sm" scrollAt="xl"`，下排 2 卡去掉 `items-start` 改为 `scrollHeight="md" scrollAt="xl"` | 截断提示放入固定 `footer`；空状态 `Quiet` 垂直居中 |
| **服务详情 & 服务监控** | `ServiceApmPanels.tsx`、`ServicesPage.tsx` | Top 5 慢/错接口 `scrollHeight="sm" scrollAt="lg"`；上下游依赖 `scrollHeight="md" scrollAt="lg"`；空图表区保持 `chartHeight + 48` 最小高度；少服务卡片 `min-h-[216px]` | 空态 `Missing` 垂直居中；大于等于 6 个服务的长表格维持按页滚动 |
| **设置 · 数据源（指标能力）** | `web/src/pages/settings/CapabilitiesPanel.tsx` | `ObjectCard` 使用 `panelHeightClass('xs', 'sm')`（240px）+ `ScrollFade(surface="bg")` | 标题栏固定顶部，「另有 N 项没有」统计固定贴底 |
| **知识中心 / 报告模板 / 工作流 / 指标探索** | `KnowledgeListPage.tsx`、`TemplateLibrary.tsx`、`ListPage.tsx`、`MetricsPage.tsx` | 知识卡 `min-h-[176px]` 与固定标签槽；模板卡标题 `line-clamp-1` 与底部徽标槽 `min-h-[22px]`；工作流卡 `min-h-[188px]`；空指标卡补齐最小高度 | 仅对齐网格高度与空态占位，不改变列表/分页滚动方式 |
| **侧栏抽屉细滚动条** | `NodePanel.tsx`、`ConversationPane.tsx`、`TracesPage.tsx`、`LogsPage.tsx` | 拓扑详情侧栏与 AI 会话列表接入 `ScrollFade(surface="sidebar")`；调用链列表与日志筛选栏应用 `.ui-scroll` | — |

**明确保持按页滚动 / 不强塞固定高度的页面**：事件列表（`IncidentListPage`）、设备与中间件列表（`DevicesPage`、`MiddlewareList`）、服务监控长表（`ServicesPage` ≥ 6 项）、主机安全（`SecurityPage`）、远程终端（`SessionsPage`）、日志表格主体（`LogsPage`）、报告画廊（`ReportsGalleryPage`，自身已使用 16:9 统一封面比例）、报告详情异构块与打印视图（`PageView` 仅同类并排图表等高）、主机/中间件/事件详情左右主从结构（`HostPage`、`MiddlewareDetail`、`IncidentDetailPage`）。

### 5. 参考开源项目（只借思路，代码完全自研）

- **Grafana**（Dashboard Grid & Panel）：面板按统一网格行高对齐、内容超出时面板内部独立纵向滚动，固定页头/页脚不随正文滚走。
- **Backstage**（Entity Overview Card Grid）：总览页成组卡片等高对齐、卡片内限制预览高度、页头固定保留「View all / 全部…」全量列表入口。
- **Linear / Raycast**（细滚动条与溢出渐隐）：低对比度细滚动条配合仅在可继续向下滚动时显现的底部渐隐提示，兼顾暗色界面整洁度与可发现性。
