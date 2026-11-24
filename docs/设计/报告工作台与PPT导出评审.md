# Picus Artifacts、指标面板与 PPT 级报告导出 —— UI/UX 深度评审与改进方案

> **评审范围**：仓库 `E:\Dev\Repos\Active\Picus`（`docs/设计/`、`web/src/pages/reports/`、`web/src/pages/assistant/`、`server/internal/pages/`、`server/internal/assistant/`、`server/internal/agenttools/`），9 张现状截图（`b3-shots4/`、`b5-shots/`）及导出文件 `b5-shots/report.html`。
> **开源对标**：仅借鉴布局、信息架构与交互设计（不拷贝代码，尤其 Grafana / Ongrid 为 AGPL）。涉及前端新增依赖严格限定 MIT / BSD / ISC / Apache-2.0。

---

## 一、现状评审（按严重度排序，逐张截图覆盖）

下表先按 8 个专业工作台维度给出总评，随后按 **P0（阻断/失真）→ P1（专业度短板）→ P2（细节与一致性）** 逐张拆解全部 9 张截图的缺陷、代码根因及开源对标。

| 评估维度 | 当前水平 | 核心差距 |
|---|---|---|
| **信息层级** | 较弱 | 顶部工具栏塞满 8 个操作并混入 IM 警告；结论无结构化要点；导出/打印泄露交互按钮与内部引用 ID |
| **栅格与密度** | 中等 | 报表内容区虽有 12 列栅格，但 KPI 卡右侧大面积留白、图库封面硬缩整页导致微缩乱码、Diff 嵌套 4 层边框 |
| **数字排版** | 较弱 | 数字与 `%` 之间多出空格；`0.01 s` 未归一为 `10 ms`；同列精度混用（`0%` / `0.5%` / `0.99%`）；Diff 差值缺 `pp` 单位 |
| **图表规范** | 较弱 | 离线 HTML 退化为手绘 SVG 导致双轴基线失真；占比柱状图自动截断轴（23% 看似 92% 满）；缺峰值标注与统计图例 |
| **配色与语义** | 较弱 | `error` 用蓝、`info` 用绿且增长标黄；所有 Evidence 行默认亮黄灯；打印态 ECharts 网格线仍固化深色 hex |
| **标题与结论** | 较弱 | 标题多为描述性名词而非结论；240 字符硬截断把句子砍半；健康简报缺自动汇总摘要 |
| **依据呈现** | 较弱 | 中文正则匹配状态导致英文/常规 PromQL 全标 `Unknown` 黄灯；打印版保留无用链接和 `[E5]` 内部编号 |
| **空状态** | 较弱 | 全 0 折线图画空坐标系、无说明；全 0 KPI 像未初始化；调查缩略图大块「无观测数据」灰框 |

---

### P0 — 阻断性缺陷与数据失真（直接不可交付）

#### 1. `b5-shots/export-menu.png`：导出下拉菜单文字严重重叠截断
- **现状问题**：`Export PDF (Print view)` 与 `Download offline HTML` 两项主标题和副标题（`Save as PDF`、`Script-free single file with...`）纵向互相重叠挤压，完全无法正常阅读。
- **代码根因**：[DropdownMenu.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/ui/DropdownMenu.tsx#L10) 在 `itemBase` 硬编码固定高度 `h-8`（32px）；[ReportDetailPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/ReportDetailPage.tsx#L352-L366) 通过无冲突合并能力的 `cx()` 追加 `h-auto min-h-8 py-2`，Tailwind CSS 生成顺序导致 `h-8` 胜出，两行内容溢出菜单项高度。
- **开源借鉴**：**Grafana Panel Header Menu / Metabase Export Popover** —— 多行描述型菜单项一律不设固定高度，采用 `min-h-10 py-2 items-start` + 左侧 16px 图标 + 右侧主副两行栈（主标题 13px `font-medium`，副标题 11px `text-dim`）。

#### 2. `b5-shots/offline-html.png` 与 `b5-shots/report.html`：图表失真、深色背景、样式冗余，完全无法贴进 PPT
- **现状问题**：
  1. **图表降级导致数据失真**：离线 HTML 渲染时走手绘 [PreviewChartSvg.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/blocks/chart/PreviewChartSvg.tsx#L50-L57) 而非 ECharts，其 `niceRange()` 让右轴从 `254 ms` 起步而非 `0 ms`，使低延迟段直接压扁贴在左轴 0% 线上；固定 `0.33 / 0.67` 三等分产出反人类刻度（`0.83%`、`0.56%`、`0.27%`、`973 ms`、`735 ms`、`491 ms`、`254 ms`）；`viewBox="0 0 520 196"` 被等比拉宽到 ~900px 后，字号放大变形且单位 `ms` 压盖在 `973 ms` 上。
  2. **深色页面无法贴 PPT**：[exportHtml.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/exportHtml.tsx#L70-L138) 强制导出 `#0b0b0f` 黑底，截图贴到常规浅色汇报 PPT 极突兀。
  3. **3,081 行冗余 CSS & 语言错位**：[exportHtml.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/exportHtml.tsx#L29-L43) 的 `collectStylesheetCss()` 把整个控制台（含登录页动效、侧栏布局等）全部塞进单页 HTML；`<html lang="en">` 与中文正文冲突。
- **代码根因**：[VisualBlocks.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/blocks/VisualBlocks.tsx#L932) 写死 `if (preview || staticMode) return <PreviewChartSvg ... />`；`exportHtml.tsx` 使用同步 `flushSync`，未利用 ECharts 6 内置 SSR SVG 渲染能力。
- **开源借鉴**：**Apache ECharts SSR (`SVGRenderer` + `renderToSVGString`)** + **Evidence.dev 静态报告页** —— 离线导出直接用同一套 ECharts 编排器在无 DOM 模式下输出矢量 SVG（与在线图表刻度/配色/双轴完全一致），并默认提供「浅色汇报主题」。

#### 3. `b5-shots/print.png`：打印态泄露交互控件、网格线固化深色、缺少 16:9 演示版式
- **现状问题**：
  1. **纸面泄露动态交互与相对时间**：页头印出 `Private (owner & admins) · 5 min. ago`（离线文件里出现「5 分钟前」毫无意义）；结论里印出内部引用编号 `[E5] [E6]`；图表右上角残留不可点击的表格切换按钮 `⊞`；依据表印出无效紫色 `Details` 链接与可展开胶囊 `Verification notices · 1 >`；缺少「版本 / 观测窗 / 导出时间 / 时区」正式页脚。
  2. **白纸上出现粗黑虚线网格**：图表横网格线呈刺眼的深黑虚线，压过数据线本身。
  3. **瀑布流单列排版**：[print.css](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/print.css#L84-L86) 强行把栅格打平为 `display: block !important`，无法按主题分页，也不能一键得到 16:9 PPT 页或单张高清图。
- **代码根因**：[buildOption.ts](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/blocks/chart/buildOption.ts#L231) 在 JS 渲染时通过 `readChartTheme()` 把深色变量 `--color-panel-2`（`#1c1c24`）硬编码写进 SVG `<path stroke="#1c1c24">` 内联属性，导致 [print.css](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/print.css#L21-L60) 的 `@media print :root` 变量覆盖**对 ECharts 完全失效**；[ChartBlock.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/blocks/chart/ChartBlock.tsx#L90-L98) 工具按钮漏加 `print:hidden` / `data-export-hide`。
- **开源借鉴**：**Metabase v53+ PDF Export**（图表级分页保护与静态化清洗）+ **Marp / reveal.js `?print-pdf`**（独立浅色打印主题渲染 + 精确 `@page` 16:9 尺寸映射）。

#### 4. `b3-shots4/report-trend.png`：结论在半句话被腰斩、中英严重割裂、指标语义倒置
- **现状问题**：
  1. **标题与结论**：结论在 `"...28 in the last one, current error rate"` 处无省略号生硬截断；标题 `checkout-web / order-api error-rate & latency trend` 仅为描述性名词，未给出结论。
  2. **内容与模板错配**：标题说「错误率与延迟」，实际却回退到了 `General analysis`，画的是日志条数（`error: 28`、`info: 1,413`、`warn: 3`），KPI 与 Y 轴均无单位（缺 `条` / `logs`）。
  3. **配色与趋势语义倒置**：`error` 线用蓝色（`series-1`）、`info` 线用绿色（`series-2`）；正常日志 `info` 上升（`↗ +263`）反被标成琥珀色告警，因为 [CoreBlocks.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/blocks/CoreBlocks.tsx#L77) 写死 `value > 0 ? 'text-warn' : 'text-info'`，无视指标极性（higher_better / neutral / lower_better）。
  4. **中英混拼**：英文界面与英文标题下，KPI 标签和块标题仍是中文 `峰值`、`平均值`、`指标趋势`、`依据`、`共 7847 行...`。
- **代码根因**：[document.go](file:///E:/Dev/Repos/Active/Picus/server/internal/pages/document.go#L22) 定义 `headerSummaryLimit = 240`，[draft.go](file:///E:/Dev/Repos/Active/Picus/server/internal/pages/draft.go#L111-L132) 的 `clipDraftText()` 按 rune 硬切不找句末；[visuals.go](file:///E:/Dev/Repos/Active/Picus/server/internal/pages/visuals.go) 派生文案未全部走 `label_key` 国际化。
- **开源借鉴**：**Evidence.dev `big_value` (`downIsGood` 极性属性)** + **Grafana Color Overrides**（按系列语义 `error`/`5xx` 映射告警红、`warn` 映射琥珀、`info` 映射中性蓝/灰）。

---

### P1 — 专业工作台与指标面板的核心差距

#### 5. `b5-shots/brief.png`：工具栏过载、比例尺误导、空状态生硬、缺少全局摘要
- **现状问题**：
  1. **信息层级与顶部拥挤**：页头右侧横排 8 个控件（`v1 (latest)`、灰置 `Compare`、`Compare with previous issue`、`Subscribe •`、`Export ⌄`、`Save as template`、`Share`、`🗑`），同时在报告眉标中硬塞 `⚠ IM unbound (bind in settings)`（[SubscriptionControl.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/SubscriptionControl.tsx#L155-L185)），严重干扰内容阅读。
  2. **缺少管理层摘要**：底部 `Service health breakdown` 明确标出 `report-job` 处于 `Degraded`（P99 高达 `16.4 s`），但顶部完全没有结论 Callout，读者看到顶部三个 `0`（Alerts/Incidents/Approvals）极易误以为「全站一切正常」。
  3. **柱状图比例尺严重误导**：`Host disk top usage` 只有 1 条 ~23% 的柱子，但 X 轴自动缩放到 `0%–25%`，视觉上柱子几乎顶满整条宽度，**一眼看成磁盘 92% 告警**！且柱尾无数值标注。
  4. **空状态与全 0 表达僵硬**：`Recent incidents` 全 0 时画出空荡荡的 `0`–`1` 坐标系；顶部 3 张 KPI 卡右侧 85% 面积纯黑留白，无健康绿状态指示，也无较昨日对比（`较昨日 +0`）。
  5. **数字排版不统一**：`Service health breakdown` 表格内同列混用 `0%`、`0.5%`、`0.99%`；极小延迟显示 `0.01 s` 而非 `10 ms`；异常值 `16.4 s` 未加粗或着色高亮。
- **开源借鉴**：
  - **Grafana Stat Panel & Bar Gauge**：占比型（`%` / `0..1`）水平柱状图强制 `min: 0, max: 100` 并配 `80% / 90%` 阈值参考线与柱尾精确数值（或 **Tremor `BarList`** 带满槽轨道背景，避免 23% 像 92%）；
  - **SigNoz / Ongrid Dashboard Header**：主操作只留 `版本选择` + `Export`（主按钮）+ `Share`，将 `Compare`、`Subscribe`、`Save as template`、`Delete` 收进 `⋯` 更多菜单，IM 未绑定仅在点开 Subscribe 浮层时提示；
  - **Tremor KPI Card / Evidence `big_value`**：KPI 卡内增加健康态色条/图标与同比/环比 Badge，无异常时给出明确的「过去 7 天无新增事件」温和空状态而非空坐标系。

#### 6. `b3-shots4/report-dual.png`：图表信息密度不足、KPI 视觉单薄、依据区全亮黄灯
- **现状问题**：
  1. **控件截断**：版本下拉框裁切成 `v1 (lat...`（`w-max` 宽度估算偏窄）。
  2. **数字排版**：`2.28 %`、`11.0 %` 中间因 [CoreBlocks.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/blocks/CoreBlocks.tsx#L135) 的 `gap-1` 出现明显空隙（英文/中文排版中 `%` 必须紧贴数字，仅字母单位如 `ms`、`req/s` 留细空格 `gap-0.5`）。
  3. **KPI 卡与图表未达专业监控面板水准**：Hero KPI 卡中右侧大片空洞，缺少迷你趋势线（Sparkline）；双轴折线图缺少峰值标注点（如 `峰值 11.0% @ 19:52:50`）、缺少可读轴标题（仅浮着孤零零的 `%` 和 `s`）、底部图例只有 `Last` 一个数，缺少 **Grafana Table-mode Legend** 的 `Last / Max / Avg` 三列统计。
  4. **依据表假告警噪音**：`Evidence` 列表每行前都亮着琥珀色警告圆点（`bg-warn`），但这两条 PromQL 查询全部正常返回了数据！
- **代码根因**：[page_refs.go](file:///E:/Dev/Repos/Active/Picus/server/internal/assistant/page_refs.go#L153-L160) 默认给来源赋 `State = "unknown"`，仅匹配中文前缀 `）无异常：` 才置 `normal`；前端 [CoreBlocks.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/blocks/CoreBlocks.tsx#L731) 把 `unknown` 映射为黄色 `bg-warn`。
- **开源借鉴**：
  - **Grafana Time Series（Table Legend + Thresholds）& Apache Superset Big Number with Trendline**：KPI 卡右下嵌入半高 Sparkline（复用已有 `Sparkline` 数据），主图底部可选展示 `Series | Last | Max | Avg` 紧凑表格图例；
  - **Apache ECharts `markPoint` + Perses `TimeSeriesChart`**：自动在双轴/折线图主峰打上 `Max` 气泡标注，Y 轴顶部显示完整 `错误率 (%)` / `P99 延迟 (s)`。

#### 7. `b3-shots4/gallery.png` 与 `b3-shots4/chat-card.png`：微缩封面不可读、对话卡暴露内部实现细节
- **现状问题**：
  1. **微缩封面失效**：[Thumbnails.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/blocks/Thumbnails.tsx#L8-L9) 的 `CoverPreview` 把 `960×540` 整页按 `~0.32` 比例硬缩到小卡片里，文字缩小到 4–5px 变成噪点；调查报告缩略图里大片 `No observation data` 空框、`Truncated` 红字标和文字压叠，拉低整个 `/reports` 工作台质感。
  2. **对话卡片暴露“后台排错信息”与重复操作**：`chat-card.png` 底部直接显示 `• 4 notices or omitted blocks >` 给终端用户看；且消息本身已经生成了 Artifact 报告卡，底部还挂着一个醒目的 `Convert to report` 按钮（语义混淆：Artifact 到底是不是报告？）。
  3. **图库卡片操作噪声**：每张卡右下角都放一个高视觉权重的 `Open` 实框按钮，反而缺「对象标签」「状态语义灯」和「1 行核心结论」。
- **开源借鉴**：
  - **Ongrid `ReportCards.tsx` & Lightdash / Metabase Dashboard Gallery**：封面不做全页等比硬缩，改用**专用封面合成组件（Cover Card）**——上半区仅渲染 1 个主视觉（高清迷你趋势曲线 + 2 个大号核心指标数字），下半区展示状态徽章、标题、1 行结论摘要、对象 Tag 与相对时间；整卡可点击，去掉重复的 `Open` 按钮；
  - **Chat Artifact Card**：把 `notices / omitted blocks` 收进详情页右上角「数据完整性」小图标或折叠信息条，不在对话卡片主视觉上暴露“缺了 4 块”；`Convert to report` 更名为清晰的 `固化为报告 / Save to Reports`（或在已固化后变为 `查看报告 →`）。

---

### P2 — 细节打磨与一致性

#### 8. `b5-shots/diff.png`：内部字段泄露、四层嵌套边框、差值单位错误
- **现状问题**：
  1. **泄露内部技术符号**：差异块标题直接印出原始类型标签 `stats` 和内部节点 ID `#signals-metrics-1`（[ReportDiffPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/ReportDiffPage.tsx#L294-L299)）。
  2. **四层套娃边框**：左右对比区域出现 `外层section > 对比grid > 浅紫底框 > PageBlockCard > StatsBlock > 指标子卡` 多层圆角边框叠加，视觉沉重。
  3. **差值格式化有 Bug**：`Change from first point` 项显示 `0.72% → 0.68%`（丢失正负号且把百分点误标为 `%`），原因是 [diffMetrics.ts](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/diffMetrics.ts#L91-L135) 直接拿原单位 `ratio` 格式化差值而非 `pp`；顶部 `Target` 下拉框也截断为 `v2 (lat...`。
- **开源借鉴**：**Grafana Version Diff / GitHub Split View** —— 块头只显示人类可读的块标题与「变化摘要徽章（如 `峰值 +1.2 pp`）」，去冗余嵌套容器（Diff 容器内 `PageBlockCard` 传 `borderless`），百分率差值统一格式化为 `+0.72 pp` / `-0.04 pp`。

---

## 二、「能直接贴进 PPT」的导出标准与工程方案

核心目标：**用户点一下，就能把单张图直接粘贴进 PowerPoint / Keynote / 飞书文档，或一键导出 16:9 多页演示 PDF / 离线汇报页，无需再手动 PS、裁切、换底色、补标题和单位。**

### 2.1 PPT 级视觉与排版规范（硬性标准）

借鉴 **Marp（`1280×720` 标准画布）、Slidev（16:9 版式网格）、Quarto/reveal.js（打印分页）** 与 **Apache ECharts / Evidence.dev 浅色出版规范**：

| 维度 | 硬性标准 | 说明 |
|---|---|---|
| **画布比例与分辨率** | **16:9**，逻辑画布 `1280 × 720 px`<br>PNG 输出 **2x（`2560×1440`）** 默认，可选 **3x（`3840×2160` 4K 投影）**<br>单面板固定标准导出宽 `960 px`（2x = `1920 px`，3x = `2880 px`） | 放进 16:9 PPT 全页或半页缩放 100% 锐利无锯齿 |
| **字号下限（基于 1280×720）** | 幻灯片主标题（Action Title）：**24–26 px** Bold<br>副标题 / 核心结论（Takeaway）：**15–16 px** Medium<br>Hero KPI 数值：**32–36 px** Mono Semibold `tabular-nums`<br>图表标题 / 要点正文：**14–15 px**<br>坐标轴刻度 / 图例 / 表格正文：**12–13 px**（严禁 `< 11px`）<br>页脚来源与元信息：**11 px** | 保证在会议室 1080p 投影仪后排依然清晰可读（对标 Marp 默认排版阶梯） |
| **留白与密度下限** | 整页四边外边距：**`44px 52px 36px`**<br>标题区与内容区间距：**`24px`**；面板间距：**`20px`**<br>每页严格 **1 个主题**：最多 1 张主图 + 1 组 3–4 枚 KPI，或 2 张并列对照图；**严禁塞满滚屏内容** | 每张 16:9 页留白率 ≥ 25%，直接作为一页 PPT 使用 |
| **浅色投影主题 (`exportLightTheme`)** | 背景纯白 `#FFFFFF`；次级卡片底 `#F8FAFC`；细分割线 `#E2E8F0`；图表网格线 `#E2E8F0`（1px 实线，非深黑虚线）<br>主墨色 `#0F172A`（对比度 > 15:1）；次级文字 `#475569`（> 7:1）；弱文字 `#64748B`（≥ 4.6:1，满足 WCAG AA）<br>高区分度投影色板（含色盲安全区分）：主蓝 `#2563EB`、告警红 `#DC2626`、紫 `#7C3AED`、绿 `#059669`、琥珀 `#D97706`、青 `#0891B2` | 彻底解决深色控制台在白底 PPT / 投影仪上发糊发黑的问题 |
| **图例、单位与标注** | 1. 坐标轴必须带明确中文/英文轴标题+单位（如 `错误率 (%)`、`P99 延迟 (ms)`），禁止裸符号浮在刻度上<br>2. 折线/双轴图底部必须带**静态紧凑图例**（色标 + 线型 + 系列名 + `当前 / 峰值 / 均值`）<br>3. 主异常峰值必须自动标注 `markPoint`（数值 + 时间点）；占比图固定 `0–100%` 并画阈值 `markLine` | 让单张导出的图表“脱离上下文也能自解释” |
| **来源脚注（Attribution Footer）** | 每张导出的单面板底部 & 每页 16:9 底部固定 1 行脚注：<br>`Picus · <对象> · 观测窗 <起止时间> (<时区>) · v<N> · 导出于 <YYYY-MM-DD HH:mm> · 来源: <数据源摘要>` | 贴进周报/复盘 PPT 后可追溯版本、口径与时间窗，杜绝 `5 min. ago` |
| **静态清洗规则** | 导出前强制剥离：相对时间、交互按钮（表格切换/折叠/对比）、空链接 `Details`、内部引用标签 `[E5]`、编辑态提示 `Verification notices`、`IM unbound` | 纸面和幻灯片上零“网页残留物” |

---

### 2.2 基于现有代码的工程架构方案（轻依赖、零重复造轮子）

#### 方案 A：单面板导出 PNG（2x/3x）& SVG（核心高价值能力）

在每个 `PageBlockCard` 悬停/右上角加一个轻量的导出菜单（借鉴 **Apache Superset 图表 `⋯ → Download PNG/SVG` & Grafana Panel Menu → Share/Export**）：`复制图片到剪贴板 (PNG 2x)`、`下载 PNG (2x / 3x)`、`下载矢量 SVG`（图表类）。

1. **所有 ECharts 图表面板 —— 零新增依赖，100% 矢量保真**：
   - 复用现有 [echartsCore.ts](file:///E:/Dev/Repos/Active/Picus/web/src/ui/chart/echartsCore.ts) 与 [buildOption.ts](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/blocks/chart/buildOption.ts)。
   - 新增 [exportTheme.ts](file:///E:/Dev/Repos/Active/Picus/web/src/ui/chart/exportTheme.ts) 导出 `PRESENTATION_LIGHT_THEME: ChartTheme`（白底浅灰网格、高对比度墨色、12–13px 字号、`animation: false`）。
   - 导出时调用 `init(null, null, { renderer: 'svg', ssr: true, width: 920, height: 420 })` → `setOption(compileChartOption(data, PRESENTATION_LIGHT_THEME, { ..., exportMode: true }))` → `chart.renderToSVGString()` → `chart.dispose()`。
   - **组装完整“PPT 图卡”SVG**：用 60 行纯字符串模板把顶部 `标题 + 副标题（结论/峰值）`、中部 ECharts SVG `<g transform>`、底部 `静态统计图例（系列 / 当前 / 峰值 / 均值）` 和 `来源脚注` 合成一张标准 `960 × 540`（16:9）的独立 SVG。
   - **零依赖转 2x / 3x PNG**：将合成后的 SVG 转为 Blob URL → 加载到 `Image` → 绘制到 `width * scale`、`height * scale`（`scale = 2 | 3`）的离屏 `<canvas>`（白底填充）→ `canvas.toBlob('image/png')`（支持直接 `navigator.clipboard.write([new ClipboardItem({'image/png': blob})])` 一键粘贴进 PPT，或触发下载）。

2. **非图表 DOM 面板（KPI 条、评分卡、对照卡、拓扑、表格、火焰/瀑布图）**：
   - 推荐引入 **`modern-screenshot`**（**MIT 协议，~5.1 KB gzip**，按需 `import()` 懒加载，不影响首屏），对离屏挂载的 `.report-presentation-light` 卡片调用 `domToPng(node, { scale: 2 | 3, backgroundColor: '#ffffff' })` / `domToSvg(node)`。
   - **零依赖替代方案**：若希望完全零依赖，可用原生 SVG `<foreignObject>` + 内联计算样式绘制到 `<canvas>`；但 `<foreignObject>` 在跨浏览器字体度量与 Safari 污点画布上坑较多，`modern-screenshot` 仅 5.1 KB gzip 且纯 MIT，性价比极高。

#### 方案 B：整页导出 16:9 多页演示版（PDF / 离线 HTML）

在现有 [ReportExportDocument.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/ReportExportDocument.tsx)、[exportHtml.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/exportHtml.tsx) 和 [print.css](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/print.css) 上直接演进，**不引入重型服务端 headless 浏览器**：

1. **自动分页编排器 `paginateSlides(snapshot, meta)`**（借鉴 **Marp / Slidev 的「一页一主题」模型**）：
   - **第 1 页（封面与核心结论页）**：顶部品牌与状态徽章 + **Action Title 主标题** + **一句话结论 + 最多 3 条结构化要点** + 首组 Hero KPI 条（`stats`/`scorecard`/`comparison`）+ 页脚。
   - **第 2 ~ N-1 页（专题图表/分析页）**：每个主图（`chart`/`topology`/`waterfall`）独占 1 页（标题取该块标题或副标题，上方显示一句话摘要/峰值 highlight，主体大图占 65% 高度）；相邻的两个 `span: 6` 半宽块自动拼成 1 页左右双栏；超过 8 行的 `table`/`ranking` 自动按每页 8 行拆页并重复表头。
   - **末页（依据与验证附录）**：紧凑排版 `evidence` 数据源表与时间窗/版本声明，过滤掉无效交互链接。
2. **16:9 幻灯片 PDF 导出（0 KB 新依赖）**：
   - 在 [ReportPrintView.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/ReportPrintView.tsx) 中增加布局切换：**「16:9 演示版（推荐贴 PPT）」** / **「A4 纵向文档版」**。
   - 16:9 模式下，通过动态 `<style>` 注入 `@page { size: 1280px 720px; margin: 0; }`，每张 `<section class="ppt-slide">` 严格固定 `width: 1280px; height: 720px; break-after: page; overflow: hidden;`（Marp / reveal.js 同款机制），且所有图表使用 `PRESENTATION_LIGHT_THEME` 的 ECharts SSR SVG 渲染，彻底根除深色网格线残留！
3. **离线单文件 HTML 升级（修复 `report.html`）**：
   - 彻底废弃离线 HTML 里的 `PreviewChartSvg` 降级，改为同步/预渲染真实的 ECharts `renderToSVGString()`（支持在导出菜单选「浅色汇报主题（默认）」或「深色主题」）。
   - 用精简专用样式表 `exportStyles.css`（~12 KB）替换 `collectStylesheetCss()`（减少文件体积 85%+），修正 `<html lang>` 与报告内容语言一致，保留 `CSP: script-src 'none'` 安全约束。
4. **（P2 选配）直接导出可编辑 `.pptx` 文件**：
   - 如后续用户不仅要“贴图/导 PDF”，还希望导出后直接在 PowerPoint 里改标题文字，可按需懒加载 **`pptxgenjs`**（**MIT 协议，~120 KB gzip**，仅点「导出 PPTX」时动态下载 chunk）：用 `paginateSlides()` 的同一份分页结构，把每页标题/要点/KPI/表格写成原生可编辑 PPT 元素，把每张图以方案 A 的 3x PNG 无损嵌进对应坐标框。

---

## 三、智能体能力、结论写法与模板库完善

当前后端和前端已经搭起了很好的「强契约骨架（模板 + 槽位 + 确定性派生 + 插值校验）」，但代码审查发现 **4 处结构性短板** 直接导致 AI 产出的页面看起来不专业、经常退化为平庸的 `general-analysis`。

### 3.1 模板选择与槽位绑定的 4 个根因问题

1. **13 个领域模板中有 8 个对智能体「实质不可用」**
   - [templates.go](file:///E:/Dev/Repos/Active/Picus/server/internal/pages/templates.go#L231-L472) 中，`service-error-spike`、`latency-degradation`、`pod-oom-restart`、`log-surge-analysis`、`k8s-cluster-audit`、`post-release-verify`、`middleware-health`、`cert-and-dep-expiry` 全部把 `platform("scope"|"identity"|"points"|"events"|"metrics")` 标为 `required`。但对话智能体工具链里没有任何工具产出 `kind: "platform"` 来源！
   - 更致命的是，[draft.go](file:///E:/Dev/Repos/Active/Picus/server/internal/pages/draft.go#L347) 在 `bindUnambiguousRefs` 里直接跳过非 `ObservationLayout` 模板的 `query_promql` 自动绑定（`if s.Kind == "query_promql" { continue }`），导致 AI 就算选对了领域模板，也会因为缺必填槽位被降级回 `general-analysis`。
   - **修复方案**：
     - 区分「系统内置定时/调查模板（`rca-investigation`、`daily-health-brief`、`scheduled-inspection`、`security-posture`、`capacity-forecast` 等平台数据驱动）」与「对话可发布模板（`assistant_eligible: true`）」；[DraftTemplateCatalog()](file:///E:/Dev/Repos/Active/Picus/server/internal/pages/draft.go#L555-L565)、[TemplatePicker.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/assistant/TemplatePicker.tsx) 和 [ConvertReportDialog.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/assistant/ConvertReportDialog.tsx) **仅向对话与智能体暴露可绑定的模板**，不再展示注定失败的模板。
     - 将上述 8 个高频运维领域模板（尤其是 `service-error-spike`、`latency-degradation`、`pod-oom-restart`、`log-surge-analysis`、`post-release-verify`）的必填槽位改为真实智能体工具来源（`query_promql`、`log_stats`、`get_service_overview`、`get_trace`、`get_restarts`、`get_topology`），将 `platform("identity"|"scope")` 改为可选元数据或由当前对话上下文自动注入。

2. **前端选模板未走结构化字段，丢失技能/槽位引导**
   - [Chat.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/assistant/Chat.tsx#L382-L389) 目前只是在用户消息前拼了一段纯文本 `[使用报告模板：...]`，并未像 [页面产物.md](file:///E:/Dev/Repos/Active/Picus/docs/设计/页面产物.md) 设计的把 `template_key` 结构化传给后端注入该模板的 `skills`、`slots` 和 `notes`。
   - **修复方案**：在发送消息请求体增加可选 `template_key`；后端 [assistant.go](file:///E:/Dev/Repos/Active/Picus/server/internal/assistant/assistant.go) 检测到 `template_key` 时，把目标模板的必填槽位清单、需要采集的指标类型和推荐工具直接注入本轮 system hint，使智能体按图索骥查数、一次命中。

3. **PromQL 指标识别过于死板，频繁丢图退化**
   - [artifact_templates.go](file:///E:/Dev/Repos/Active/Picus/server/internal/pages/artifact_templates.go#L298-L390) 的 `errorRatioUnit()` 只认写死的 `traces_spanmetrics_calls_total{status_code="STATUS_CODE_ERROR"}` 精确 AST 除法！只要智能体写的是标准 HTTP 5xx 查询（`http_requests_total{status=~"5.."}`、`or vector(0)`、`clamp_min`）或自定义业务错误率指标，就被判“非比率”并导致 `error-rate-latency` 双轴图组装失败、退化为 `general-analysis`（正是 `report-trend.png` 错配的直接诱因）。
   - **修复方案**：扩展 `inferPromQLSemantics()`：除精确 spanmetrics 外，支持识别 `status=~"5.."` / `code=~"5.."` / `error` 比值表达式、`* 100` 百分比形式、常见延迟函数（`histogram_quantile`、`_duration_seconds`、`_latency_ms`），并允许智能体在 `publish_page` 的 `bindings` 里显式传入轻量元数据 `{ slot, ref, label, unit, polarity }`（其中 `unit` 和 `polarity` 仍经白名单校验）。

4. **依据来源状态判断硬编码中文，导致全员黄灯**
   - [page_refs.go](file:///E:/Dev/Repos/Active/Picus/server/internal/assistant/page_refs.go#L153-L160) 只靠匹配 `）无异常：` 判定 `normal`，其余一律落成 `unknown`。
   - **修复方案**：来源状态按真实工具执行结果区分：`ok`（查询成功有数据，渲染柔和绿/中性蓝点）、`empty`（查询成功无数据，渲染灰点）、`abnormal`（检测到告警/异常事件，渲染琥珀/红点）、`error`（查询报错/超时，渲染红点），彻底消除“查询成功却全亮黄灯”的误导。

---

### 3.2 结论文字规范：从「一段被砍半的流水账」升级为「麦肯锡/PPT 级金字塔结构」

借鉴 **Marp 演示写作规范（Action Title）**、**Evidence.dev 顶部执行摘要** 与 **Ongrid 调查结论结构**：

1. **结构化 Draft 契约升级**（[draft.go](file:///E:/Dev/Repos/Active/Picus/server/internal/pages/draft.go#L15-L22)、[publish_page.go](file:///E:/Dev/Repos/Active/Picus/server/internal/agenttools/publish_page.go#L34)）：
   - **`title`（标题即结论 / Action Title，≤ 36 汉字或 72 英文字符）**：禁止写「`order-api 延迟趋势`」这种纯名词短语，必须写结论型标题，例如「`order-api 19:52 发生 3 分钟错误率尖峰（峰值 11.0%），目前已恢复`」。
   - **`conclusion`（一句话执行摘要，≤ 120 汉字 / 220 字符）**：讲清楚「影响范围 + 峰值幅度 + 当前是否恢复」，关键数字走 `{{ref:pick}}` 插值。
   - **`points`（新增 `[]string`，最多 3 条要点，每条 ≤ 80 汉字）**：采用「**现象 / 根因线索 / 下一步建议**」三段式，允许每条携带插值，渲染为清晰的项目符号列表（取代当前挤成一大坨的 240 字整段）。
   - **`tone`（新增枚举 `ok | warn | bad | info`）**：由智能体声明、经服务端校验（若含确认故障/超阈值不可强标 `ok`），驱动顶部执行摘要卡的语义色条。
2. **禁止粗暴腰斩句子**：
   - 修复 [draft.go](file:///E:/Dev/Repos/Active/Picus/server/internal/pages/draft.go#L111-L132) 的 `clipDraftText()`：优先在最后一个中文句号 `。` / 英文 `. ` / 分号处截断；实在无句末标点时截断并补 `…`；超限过多时直接返回工具校验错误让智能体压缩重写，绝不产出 `"current error rate"` 这种残句。
3. **语言一致性强制约束**：
   - 在 [publish_page.go](file:///E:/Dev/Repos/Active/Picus/server/internal/agenttools/publish_page.go) 中明确要求 `title / conclusion / points / binding labels` 必须与用户提问语言一致；后端自动派生的 KPI 标签与区块标题统一走 `label_key`（如 `metrics.peak`、`metrics.avg`、`blocks.metricTrend`），彻底消除 `report-trend.png` 中英混拼。

---

### 3.3 现有模板库的覆盖缺口（不扩新域，补齐现有模板质量）

| 现有模板 | 当前缺口 | 完善方案（零新增功能域） |
|---|---|---|
| **`daily-health-brief`**<br>**`capacity-forecast`**<br>**`security-posture`** | 无顶部执行摘要，读表才能发现异常（如 `brief.png` 里的 `report-job Degraded 16.4s`） | 后端在快照组装期增加**纯规则零 LLM 自动摘要 Callout**（例如：`发现 1 个服务降级（report-job P99 16.4 s）；活跃告警 0、待审批 0；最高磁盘水位 23%（edge-demo-01）`），自动计算 `tone` |
| **`before-after`** | [artifact_templates.go](file:///E:/Dev/Repos/Active/Picus/server/internal/pages/artifact_templates.go#L226-L230) 仅支持 1 组指标，且标签写死 `"Observed value"`、方向写死 `neutral` | 支持 **1–5 组**前后对比指标（如变更前后错误率、P99、QPS、CPU 同屏对比），读取真实指标名与极性（`lower_better` / `higher_better`），自动给出变好绿/变差红判定 |
| **`general-analysis`** | 仅 1 个标量指标时因 `len(b.Items) >= 2` 吞掉整个 KPI 条；系列语义颜色不分 `error/warn/info` | 允许 1 枚单指标渲染 Hero 卡；为日志级别和常见指标名建立确定性语义色映射（`error/5xx → bad`、`warn/4xx → warn`、`info/2xx → info/neutral`）与极性标注 |
| **`capacity-forecast`**<br>及 `daily-health-brief` 磁盘图 | 百分比横柱图轴自动缩放到 `0–25%` 造成视觉误导；英文文案 `en/reports.json` 写 `7d forecast`，后端 [templates.go](file:///E:/Dev/Repos/Active/Picus/server/internal/pages/templates.go#L408) 写 `14 日后预计水位` | 为占比/利用率柱图增加 `scale: "percent_fixed"`（固定 `0–100%` + `80%/90%` 阈值线 + 柱尾数值）；统一前后端 `14d` 预测周期文案 |
| **`error-rate-latency`** | 双轴图缺峰值标注与统计图例；PromQL 识别过窄 | 放宽错误率/延迟识别；在图表数据中自动注入 `peak_marker` 与 `baseline/threshold` |

---

## 四、可执行落地清单（前后端分组，按优先级排序）

> **迭代控制原则**：**P0 严格控制在一轮可完整交付验收的范围内**（解决全部阻断 Bug + 跑通「单面板 2x/3x PNG/SVG + 16:9 演示版 PDF + 高保真浅色离线 HTML」+ 修复智能体模板选择/结论截断/依据黄灯），P1 专注工作台质感升级，P2 扩展 `.pptx` 原生导出。

---

### A. 前端清单（agy 负责）

#### P0（本轮必做，直接解锁专业导出与消除硬伤）

| 编号 | 任务 | 改动文件 | 验收标准 |
|---|---|---|---|
| **FE-P0-1** | **修复导出菜单重叠 & 下拉宽度截断**<br>1. `DropdownMenu` 支持多行项（去掉 `itemBase` 强制 `h-8`，改为 `min-h-8`）；<br>2. 修复详情页/Diff 页版本选择框 `v1 (lat...` 截断；<br>3. 给 `ChartBlock` 工具按钮、`Verification notices` 胶囊、依据 `Details` 链接加上 `data-export-hide` 与 `print:hidden` | [DropdownMenu.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/ui/DropdownMenu.tsx)<br>[ReportDetailPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/ReportDetailPage.tsx)<br>[ReportDiffPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/ReportDiffPage.tsx)<br>[ChartBlock.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/blocks/chart/ChartBlock.tsx)<br>[CoreBlocks.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/blocks/CoreBlocks.tsx) | 1. 导出下拉菜单 4 项（16:9 PPT PDF / 文档 PDF / 浅色离线 HTML / 单图导出提示）主副两行清晰无重叠；<br>2. 版本选择器完整显示 `v1 (latest)` 不截断；<br>3. 打印/导出页中无任何按钮、`Details` 空链接、`5 min. ago` 或内部 `[E5]` 编号 |
| **FE-P0-2** | **建立浅色汇报主题 & ECharts SSR 矢量渲染管线**<br>1. 新增 `exportTheme.ts` 定义 `PRESENTATION_LIGHT_THEME`（白底、浅灰实线网格、高对比色板、≥12px 字号）；<br>2. 注册 `MarkPointComponent` 并为折线/双轴图增加自动峰值气泡标注；<br>3. `exportHtml.tsx` 废弃 `PreviewChartSvg` 降级，改为用 ECharts `ssr: true` `renderToSVGString()` 同步产出与在线一致的高清 SVG；<br>4. 剥离全站 CSS，改用精简 `exportStyles.css`；修正 `<html lang>` | [echartsCore.ts](file:///E:/Dev/Repos/Active/Picus/web/src/ui/chart/echartsCore.ts)<br>`web/src/ui/chart/exportTheme.ts`（新）<br>[buildOption.ts](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/blocks/chart/buildOption.ts)<br>[VisualBlocks.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/blocks/VisualBlocks.tsx)<br>[exportHtml.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/exportHtml.tsx)<br>`web/src/pages/reports/exportStyles.css`（新） | 1. 离线 HTML 默认浅色白底（可选深色），文件大小相比原 3,081 行缩减 > 70%，依然保持 `CSP: script-src 'none'`；<br>2. 双轴图左右轴刻度圆整且从 0 起步，单位不压字，网格线为浅灰 `#E2E8F0`；<br>3. 峰值点自动出现清晰标注 |
| **FE-P0-3** | **单面板一键导出 PNG（2x/3x）与 SVG（贴 PPT 核心）**<br>1. 新增 `exportPanel.ts`：图表类用 ECharts SSR SVG 合成带「标题 + 结论副标 + 静态统计图例 + 来源脚注」的 16:9 白底卡片并零依赖转 2x/3x PNG & 剪贴板复制；非图表类按需懒加载 `modern-screenshot`（MIT，~5.1 KB gzip）截图；<br>2. 在 `PageBlockCard` 右上角提供简洁的复制图片 / 下载 PNG (2x/3x) / 下载 SVG 菜单 | `web/package.json`（新增 `modern-screenshot`）<br>`web/src/pages/reports/exportPanel.ts`（新）<br>[PageView.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/blocks/PageView.tsx) | 1. 任意图表/KPI/表格面板可一键「复制为图片」并直接 Ctrl+V 粘贴进 PPT，2x 宽度 ≥ 1920px 锐利无锯齿；<br>2. 导出图片自带白底、清晰坐标轴单位、静态图例（含 Last/Max/Avg）和底部来源脚注（版本+观测窗+时区）；<br>3. 首屏 bundle 体积无明显增长（懒加载） |
| **FE-P0-4** | **整页 16:9 多页幻灯片导出模式**<br>1. 新增 `paginateSlides.ts` 将 `PageSnapshot` 拆为「第 1 页结论+KPI / 中间每页 1 主题主图或双半宽卡 / 末页依据附录」；<br>2. `ReportPrintView.tsx` 与 `print.css` 支持「16:9 演示版（`@page { size: 1280px 720px; margin: 0; }`）」与「A4 文档版」切换；<br>3. 渲染新版结构化结论（Action Title + 一句话结论 + 3 条要点列表 + 语义色条） | `web/src/pages/reports/paginateSlides.ts`（新）<br>[ReportExportDocument.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/ReportExportDocument.tsx)<br>[ReportPrintView.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/ReportPrintView.tsx)<br>[print.css](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/print.css)<br>[CoreBlocks.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/blocks/CoreBlocks.tsx) | 1. 浏览器打印另存 PDF 产出严格 16:9 横版多页，每页无跨页截断、无深色网格线、底部均含统一来源脚注与页码（`1 / 4`）；<br>2. 字号满足规范下限（正文 ≥ 12px，主标题 ≥ 24px），留白充足；<br>3. 新旧版本快照（有无 `points[]`）均可正常渲染 |
| **FE-P0-5** | **修复数字排版、极性着色、占比柱状图比例尺与结构化模板传参**<br>1. `CoreBlocks.tsx` 去掉数字与 `%` 间空格；按后端 `polarity` 字段着涨跌色而非硬编码 `value > 0` 标黄；<br>2. `format.ts` 统一毫秒/秒自适应（`< 1s` 显示 `10 ms`）与同列对齐小数位；<br>3. `buildOption.ts` 对百分比/利用率横柱图锁定 `0–100%` 范围、添加 80%/90% 阈值线与柱尾数值标签；<br>4. `Chat.tsx` 选择模板时传结构化 `template_key`；修复 `en/reports.json` `7d`→`14d` 错译 | [CoreBlocks.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/blocks/CoreBlocks.tsx)<br>[format.ts](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/format.ts)<br>[buildOption.ts](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/blocks/chart/buildOption.ts)<br>[Chat.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/assistant/Chat.tsx)<br>[en/reports.json](file:///E:/Dev/Repos/Active/Picus/web/src/locales/en/reports.json) | 1. `2.28%` 无多余空格；`0.01 s` 规范显示为 `10 ms`；`info` 日志增长不再误标黄；<br>2. `brief.png` 23% 磁盘柱图占满槽的 23% 并在柱尾标 `23.1%`，不再像 92% 满；<br>3. 对话选模板通过接口字段传递，中英文文案完整一致 |

#### P1（下一轮工作台质感与交互打磨）

| 编号 | 任务 | 改动文件 | 验收标准 |
|---|---|---|---|
| **FE-P1-1** | **指标面板质感升级（KPI Sparkline + Grafana 风格 Table Legend）**<br>1. Hero KPI 卡支持内嵌底部/右侧轻量 Sparkline 与健康态指示；<br>2. 折线/双轴图底部图例支持 `Last / Max / Avg` 紧凑对齐数值列（窄屏自动折叠为单行 `Last`）；<br>3. 全 0 图表渲染清晰的温和空态说明（而非空 `0–1` 坐标轴） | [CoreBlocks.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/blocks/CoreBlocks.tsx)<br>[ChartBlock.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/blocks/chart/ChartBlock.tsx)<br>[buildOption.ts](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/blocks/chart/buildOption.ts) | 亮/暗及 390/768/1280/1920px 下 KPI 卡无大片死黑留白；图例数字 `tabular-nums` 竖向对齐；`Recent incidents` 全 0 时显示明确健康提示 |
| **FE-P1-2** | **详情页顶栏减负 & 图库/对话封面重构**<br>1. `ReportDetailPage.tsx` 顶栏精简为 `版本 + 导出 + 分享 + ⋯ 更多`，将 `IM unbound` 移入订阅 Popover 内；<br>2. 重写 `Thumbnails.tsx` 为专用「摘要封面组件」（主视觉迷你曲线 + 2 个大数字 + 状态/对象 Tag），淘汰 `scale(0.32)` 整页微缩；<br>3. `PageCard.tsx` 隐藏 `notices or omitted blocks` 内部排错条，理顺 `固化为报告` / `查看报告` 动作 | [ReportDetailPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/ReportDetailPage.tsx)<br>[SubscriptionControl.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/SubscriptionControl.tsx)<br>[Thumbnails.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/blocks/Thumbnails.tsx)<br>[ReportsGalleryPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/ReportsGalleryPage.tsx)<br>[PageCard.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/assistant/PageCard.tsx) | 详情页顶栏 1280px 下单行清爽无折行；图库卡片在 100% 缩放下数字与结论一眼可读、无 4px 噪点；对话页卡片不暴露内部块诊断信息 |
| **FE-P1-3** | **版本对比（Diff）去重与格式化修复**<br>1. 隐藏原始 `stats` / `#signals-metrics-1` 内部 ID，改为人类可读块标题 + 变化徽章；<br>2. 给 `PageBlockCard` 增加 `variant="plain"` 消除 4 层套娃边框；<br>3. `diffMetrics.ts` 将比率差值格式化为带符号 `pp`（`+0.72 pp`） | [ReportDiffPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/ReportDiffPage.tsx)<br>[diffMetrics.ts](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/diffMetrics.ts)<br>[PageView.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/blocks/PageView.tsx) | Diff 页面最多 2 层视觉边界；不再暴露内部 `#` 锚点 ID；比率变化全部准确带 `+ / -` 与 `pp` 单位 |

#### P2（按需扩展）

| 编号 | 任务 | 改动文件 | 验收标准 |
|---|---|---|---|
| **FE-P2-1** | **原生可编辑 `.pptx` 一键导出**<br>懒加载 `pptxgenjs`（MIT，~120 KB gzip），复用 `paginateSlides.ts` + `exportPanel.ts` 的 3x PNG 图表，将标题/要点/KPI/表格写入原生可编辑 PowerPoint 幻灯片 | `web/package.json`<br>`web/src/pages/reports/exportPptx.ts`（新）<br>[ReportDetailPage.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/ReportDetailPage.tsx) | 下载的 `.pptx` 在 PowerPoint / Keynote / WPS 打开版式完整，文字可直接修改，图表高清不失真；未点击导出时不加载 chunk |

---

### B. 后端与智能体清单（Codex 负责，由主会话先定框架与接口契约）

#### P0（本轮必做，解决智能体选错模板、结论被腰斩、依据全黄灯）

| 编号 | 任务 | 改动文件 | 验收标准 |
|---|---|---|---|
| **BE-P0-1** | **结构化结论 Schema + 句末安全截断 + 语言一致引导**<br>1. `Draft`、`PageHeader` 和 `DraftSchema()` 新增 `points []string`（最多 3 条）和 `tone string`（`ok\|warn\|bad\|info`），兼容历史快照；<br>2. 改造 `clipDraftText()` 按中英文句末标点边界截断并补 `…`，超长优先返回可纠正校验提示；<br>3. 更新 `publish_page.go` 工具描述与 `prompts.go`：要求 **Action Title（标题即结论）+ 1 句核心结论 + 最多 3 条带 `{{ref:pick}}` 插值的要点**，且强制与用户语言一致 | [draft.go](file:///E:/Dev/Repos/Active/Picus/server/internal/pages/draft.go)<br>[document.go](file:///E:/Dev/Repos/Active/Picus/server/internal/pages/document.go)<br>[publish_page.go](file:///E:/Dev/Repos/Active/Picus/server/internal/agenttools/publish_page.go)<br>[prompts.go](file:///E:/Dev/Repos/Active/Picus/server/internal/agent/prompts.go) | 1. 单元测试覆盖中英文长文本截断，绝不出现半句切断无省略号；<br>2. `publish_page` 接受并校验 `points`（每条插值合法）与 `tone`；<br>3. 真实对话生成报告标题呈结论句式、正文分 1 句摘要 + 3 要点、语言与提问一致 |
| **BE-P0-2** | **修复依据来源状态误标 `unknown`（全黄灯问题）**<br>改造 `page_refs.go`：基于工具实际执行结果（成功有数→`ok`、成功空结果→`empty`、异常/告警→`abnormal`、报错→`error`）设置 `Source.State`，废除依赖中文正则 `）无异常：` 的脆弱逻辑 | [page_refs.go](file:///E:/Dev/Repos/Active/Picus/server/internal/assistant/page_refs.go) | PromQL/日志/链路查询正常返回数据时，`evidence` 块状态为 `ok`（不再全部显示 `Unknown` 黄灯），中英文场景一致通过单测 |
| **BE-P0-3** | **修复智能体模板目录过滤、PromQL 语义识别与 `template_key` 注入**<br>1. 模板定义增加 `AssistantEligible bool`，`DraftTemplateCatalog()` 及相关接口仅向对话暴露智能体可实际绑定的模板；<br>2. 将高频运维模板（`service-error-spike`、`latency-degradation`、`pod-oom-restart`、`log-surge-analysis`、`post-release-verify`）的必填槽位改为真实智能体工具来源，`platform` 元数据槽改可选；<br>3. 扩展 `artifact_templates.go` 的 `errorRatioUnit()` / `inferPromQLSemantics()`，支持常规 HTTP 5xx / `histogram_quantile` / 延迟指标，并放开 `draft.go` 中合理槽位的 `query_promql` 匹配；<br>4. `assistant.go` 接收前端传入的结构化 `template_key`，向本轮上下文注入模板的 `slots / skills / notes` | [templates.go](file:///E:/Dev/Repos/Active/Picus/server/internal/pages/templates.go)<br>[artifact_templates.go](file:///E:/Dev/Repos/Active/Picus/server/internal/pages/artifact_templates.go)<br>[draft.go](file:///E:/Dev/Repos/Active/Picus/server/internal/pages/draft.go)<br>[assistant.go](file:///E:/Dev/Repos/Active/Picus/server/internal/assistant/assistant.go)<br>[pages.go](file:///E:/Dev/Repos/Active/Picus/server/internal/assistant/pages.go) | 1. 对话模板选择器不再出现无法填充的纯系统定时模板；<br>2. 标准 HTTP 5xx PromQL + P99 延迟查询稳定命中 `error-rate-latency` 双轴图而非退化 `general-analysis`；<br>3. 指定 `template_key` 发起对话时，智能体按模板槽位查数并成功发布对应模板 |
| **BE-P0-4** | **统一派生文案国际化键 & 指标极性/语义色元数据**<br>1. `visuals.go` 与自动派生 KPI/区块标题全面输出 `label_key`（如 `metrics.peak`、`metrics.avg`、`blocks.metricTrend`），不再硬编码中文覆盖英文界面；<br>2. KPI 项增加 `polarity`（`lower_better \| higher_better \| neutral`），图表面板对 `error/warn/info` 系列附带语义色提示、对占比柱图附带 `scale: "percent_fixed"` 与阈值线 | [visuals.go](file:///E:/Dev/Repos/Active/Picus/server/internal/pages/visuals.go)<br>[document.go](file:///E:/Dev/Repos/Active/Picus/server/internal/pages/document.go)<br>[numbers.go](file:///E:/Dev/Repos/Active/Picus/server/internal/pages/numbers.go) | 1. 英文界面下 `report-trend` 等报告无任何残留中文硬编码标签；<br>2. 后端快照正确输出 `polarity`、`scale` 与语义系列提示，与前端展示一一对应 |

#### P1（下一轮完善既有模板覆盖）

| 编号 | 任务 | 改动文件 | 验收标准 |
|---|---|---|---|
| **BE-P1-1** | **为系统定时模板补齐零 LLM 规则执行摘要 Callout**<br>为 `daily-health-brief`、`capacity-forecast`、`security-posture` 在快照构建阶段生成确定性摘要 Callout（自动汇总降级服务、高水位节点、风险项及 `tone`），无需调用大模型 | [templates.go](file:///E:/Dev/Repos/Active/Picus/server/internal/pages/templates.go)<br>[resolve.go](file:///E:/Dev/Repos/Active/Picus/server/internal/pages/resolve.go) | 当存在降级服务（如 `report-job 16.4s`）时，`daily-health-brief` 首屏自动出现琥珀/红色摘要 Callout 点名异常；全健康时呈现绿色摘要 |
| **BE-P1-2** | **升级 `before-after` 多指标对比 & `general-analysis` 单标量保留**<br>1. `before-after` 支持 1–5 组指标对比并携带真实指标名与 `polarity`；<br>2. `general-analysis` 允许仅 1 枚标量指标时保留 Hero KPI 卡；<br>3. 为 KPI 派生项附带轻量 `sparkline` 点序列供前端渲染 | [artifact_templates.go](file:///E:/Dev/Repos/Active/Picus/server/internal/pages/artifact_templates.go)<br>[visuals.go](file:///E:/Dev/Repos/Active/Picus/server/internal/pages/visuals.go) | 变更前后对比模板可同时展示错误率/延迟/吞吐多指标变好或变差；单指标趋势页不再丢失顶部 KPI 卡 |

---

### 开源借鉴与依赖许可证速查

| 借鉴来源 | 借鉴的具体设计/组件 | 本仓库代码复用策略 |
|---|---|---|
| **Grafana** *(AGPL，仅看设计)* | Stat Panel 迷你曲线与阈值、Time Series Table-mode Legend（Last/Max/Avg）、占比 Bar Gauge 固定 `0–100%` 范围、Panel 右上角导出菜单 | 完全自研实现 |
| **Perses / SigNoz / HyperDX** *(Apache-2.0 / MIT)* | `softMin/softMax` 范围约束、仪表盘工具栏减负与收敛、统一指标/日志/链路槽位视图 | 完全自研实现 |
| **Apache Superset / Metabase / Lightdash** *(Apache-2.0 / AGPL / MIT)* | Big Number with Trendline 卡片、单图 `⋯` 下载 PNG/SVG、图表级打印分页保护、封面摘要卡片 | 完全自研实现 |
| **Evidence.dev** *(MIT)* | `big_value` 极性属性（`downIsGood`）与执行摘要排版、基于 ECharts 的静态数据报告页 | 完全自研实现 |
| **Apache ECharts** *(Apache-2.0，已引入)* | `SVGRenderer` + `ssr: true` `renderToSVGString()`、`MarkPointComponent` 峰值自动标注、浅色演示主题 | 复用仓库已有 `echarts 6.1.0` |
| **Tremor** *(Apache-2.0)* | KPI 卡状态指示与环比徽章、`BarList` 满槽背景轨道比例尺 | 完全自研实现 |
| **Marp / Slidev / Quarto / reveal.js** *(MIT / GPL)* | `1280×720` 16:9 画布与 `@page` 精确打印分页、一页一主题、Action Title 结论式标题与页脚规范 | 完全自研 CSS + 分页器（零依赖） |
| **Ongrid** *(AGPL，仅看设计)* | Artifacts 列表 `ReportCards` 摘要封面布局、调查证据状态与简洁顶栏层级 | 完全自研实现 |
| **`modern-screenshot`** *(MIT，拟新增)* | 非图表 DOM 块（KPI/表格/拓扑）高分 PNG/SVG 导出 | **~5.1 KB gzip**，按需懒加载；零依赖替代为原生 SVG `foreignObject`→Canvas |
| **`pptxgenjs`** *(MIT，P2 可选)* | 原生可编辑 `.pptx` 导出 | **~120 KB gzip**，独立动态 chunk 懒加载；P0/P1 不引入 |
补充 3 个后端精确文件路径勘误/细化（供 Codex 按落地清单实施时直接定位）：

- **BE-P0-4 / BE-P1-2（KPI 自动派生、`label_key` 国际化、极性与 Sparkline 序列）**：核心派生逻辑位于 [report_charts.go](file:///E:/Dev/Repos/Active/Picus/server/internal/pages/report_charts.go)（`chartMetricBlocks`、`reportUnit`、`reportLineGroup`、`promChartIdentity`），而不仅是 `visuals.go`。其中 `reportLineGroup` 目前派生 4 项 KPI（`latest`/`peak`/`average`/`change`），可直接在此附带 `polarity`、统一 `label_key` 以及轻量 `sparkline` 点序列；`promChartIdentity` 可与 [artifact_templates.go](file:///E:/Dev/Repos/Active/Picus/server/internal/pages/artifact_templates.go) 共享放宽后的 PromQL 语义识别（HTTP 5xx、`histogram_quantile`、自定义错误率）。
- **FE-P1-2 配套（封面摘要数据）**：图库封面块裁切与降采样在后端 [access.go](file:///E:/Dev/Repos/Active/Picus/server/internal/pages/access.go) 的 `makeCover` / `visibleCover` 中完成（目前折线已降采样为 5 个极值点并限制单块 1000B），前端重构 [Thumbnails.tsx](file:///E:/Dev/Repos/Active/Picus/web/src/pages/reports/blocks/Thumbnails.tsx) 为专用「摘要封面组件」时可直接消费现有 `cover` 载荷，无需改动列表接口协议。
- **FE-P0-1 / FE-P0-4 配套（静态导出数据清洗）**：离线/打印快照生成在 [versions.go](file:///E:/Dev/Repos/Active/Picus/server/internal/pages/versions.go) 的 `makeVersionExport`，后续如需把「观测起止时间窗」作为固定元信息写入每页 PPT 脚注，可在此结构中一并透出 `window_start` / `window_end`（来自快照关联来源的实际观测窗）。
