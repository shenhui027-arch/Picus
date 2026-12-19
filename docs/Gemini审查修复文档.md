# Gemini 独立审查与全站修复验收文档

## 1. 交接基线与约束边界

| 项目 | 状态 |
| --- | --- |
| 起始基线 | `master` 分支 `d78be4d7`（`0.1.4-rc.39.5`，PR `#807`） |
| 交付分支 | `fix/gemini-audit-polish`（本文档提交前共 **13** 个提交，**421** 个文件变更，`+17953 / -2762`） |
| 远程状态 | 尚未 `git push`，等待交叉验收后合并 |
| 正式只读环境 | `http://192.168.10.101:5280`（三台虚拟机 `hadoop101` / `hadoop102` / `hadoop103` 全程仅只读 GET，未变更环境、未重启 5280、未启停 Docker/WSL） |
| 保留红线 | 未改动、未暂存 `AGENTS.md`；保留 `/skills` 原布局与胶囊分类；保留 `web/src/ui/chart/exportTheme.ts`；未虚构数据或 LLM `$` 费用；未将 `null` 强转为 `0` |

### 冻结设计规范
- **浅色模式**：冷白底、银灰分割、钴蓝主色（`#EBECEE` / `#BCBBBF` / `#2457D6`）。
- **深色模式**：炭黑底、石墨灰卡片、酸黄绿主色（`#101112` / `#1B1D1F` / `#CEFA46`）。
- **统一交互**：渐入渐出与 View Transition 切换动效、独立滚动区域、响应式紧凑布局、图表拖拽框选/点选追问（「问 Picus」）。

---

## 2. 独立审计覆盖范围

本轮通过多视角蜂群审查覆盖以下五大维度：
1. **UI / UX 与设计系统**：双主题 token 统一、圆角与信息密度收敛、下拉框与控件对比度、页面切换过渡动效、拖拽框选实时响应、空态与错误态分级。
2. **前端页面与组件复用**：总览页（`/observe`、`/assets`、`/automation`）、资产中心融合（`/devices` 合并入资产中心并折叠虚拟网卡）、知识中心趋势可视化、全站图表组件库抽象与交互能力复用。
3. **数据语义一致性**：拓扑、服务监控与 AI 调查间对齐无流量 / 无观测数据 / 真实故障语义（统一 `telemetry.IsTrafficUnknown`），杜绝以缺数据冒充健康或用 `0` 替代 `null`。
4. **后端可靠性、事务、安全与 AI / MCP**：数据库索引与事务边界、安全传输层收敛（`safetransport`）、审计脱敏、零迁移聚合时间桶（统一由 Go 计算显式 `timestamptz` 边界配合 `unnest($1::int[], $2::timestamptz[], $3::timestamptz[])`，禁用 Postgres `AT TIME ZONE 'Local'`）。
5. **仓库卫生与工程门禁**：清理追踪杂物、收窄密钥扫描豁免、加固门禁与部署配置、全量多语言与单测对齐。

---

## 3. 分阶段提交清单

以下按时间倒序列出 `d78be4d7..841da564` 全部 13 个代码提交（本文档本身为随后单独提交）：

| 提交 SHA | 文件变更 | 主要内容 |
| --- | --- | --- |
| `841da564` | 2 files (+5 / -3) | 修复总览 KPI 卡片 `StackBar`（`role="group"`）挤压单位文本换行问题（`/observe` `13 个服务`、`/assets` `28 项资产`、`23 项待处理风险`），收紧为单行与 `<=100px` 内联条。 |
| `8906150a` | 5 files (+68 / -31) | 修复 `/observe` 通栏流量图右侧拉伸导致的超大空白与 `/automation` `排查技能库` 被 `scrollHeight="lg"` 截断留白的问题；`OverviewPanel` 新增 `scrollHeight={false}` 选项；`observe` 改用 `align-items: start` + `.overview-stack` 平衡双列，`服务健康` 上限 `680px` 内部滚动；微调 `/assets` 资源分布柱状图高度至 `112px`。 |
| `10df2308` | 27 files (+2489 / -1) | 平台设置域：`llm/usage.go`（零虚构 `$` 费用，仅返回真实 token / cache / 延迟 / 重试）、`accounts/audit_summary.go`、`mcp/stats.go`（`matched_by: "name_prefix"`）；接入 `/settings/models`、`UsagePanel`、`/settings/audit` `AuditCharts`、`/mcp` `McpStatsPanel`。 |
| `bfd69c81` | 43 files (+2643 / -71) | 安全与自动化域：`hostsec/stats.go`、`workflows/stats.go`、`inspections/stats.go`、`actions/stats.go`（严格 `managed` 管理员鉴权）；接入 `/security`、`/workflows` & `RunView`、`/inspections` & `ReportDrawer`（`StatusHeatmapChart`）、`/approvals`、`/automation`、`/change-skills/runs`。 |
| `4bc92307` | 41 files (+2379 / -55) | 事件与协作域：`incidents/summary.go`、`home/changes_summary.go`、`notify/summary.go`（零迁移 `unnest` 时间桶）；接入 `/incidents/:id`（RED 恢复趋势、`EntryEndpoints`、`InvestigationProcess` 与告警时间线瀑布图）、`/incidents`、`/` & `/?view=watch`、`/incidents?view=channels`。 |
| `31c1e50c` | 35 files (+1935 / -161) | 观测与资产域：`assets/http.go` 中间件 `summary`、`kube/resources.go` 事件 `summary`；接入 `/devices/middleware` & 详情、`/devices` 资源分桶与 `HostHistory`/`HostLogs`/`ContainersPanel`、`/observe`、`/assets`、`/services` & 详情（散点、实例中位数、依赖桑基图）、`/explore?tab=logs` 刷选与 `/logs/stats`、`/kube/:cluster/{overview,events}`。 |
| `a287bbb6` | 8 files (+1478 / -238) | 组件库可交互图表套件：修复 `web/src/ui/chart/EChart.tsx` 在 ECharts 6 下动态切换图表类型（如 `line` → `bar`）不重绘的根因（追踪 `loadedModsRef` 与 `chartGen` 重建实例）；在 `web/src/ui/chart/SummaryCharts.tsx` 内置 7 个复用组件（`InteractiveChartFrame`、`TrendComboChart`、`HorizontalBarChart`、`BubbleScatterChart`、`StatusHeatmapChart`、`TimelineWaterfallChart`、`SankeyFlowChart`），统一支持双主题响应式刷新、实时框选追问「问 Picus」、下钻/多选与 **图表 ↔ 数据表切换**。 |
| `e9a0a31c` | 34 files (+1685 / -381) | 收尾第二阶段：`safetransport` 整合、`telemetryModule.UseAudit`、View Transition 双重动画修复；`/devices` 虚拟网卡折叠与详情双栏均衡布局；修复 `devices.json` 重复 `summary` 键；新增零迁移 `GET /api/v1/knowledge/stats?days=14\|30\|90` 与知识中心趋势/RAG 健康/覆盖率可视化；修复 `web/src/ui/Time.tsx` SSR `getServerSnapshot` 缺失。 |
| `8be22a53` | 20 files (+302 / -114) | 清理追踪杂物、收窄密钥豁免并加固门禁、部署配置与文档对齐。 |
| `af673520` | 85 files (+1183 / -166) | 拓扑与调查语义对齐（无流量/未知/故障语义）、AI 与 MCP 安全与稳定性加固及死代码清理。 |
| `dad33f76` | 47 files (+2015 / -393) | 后端可靠性、数据库索引、事务解耦、`safetransport` 安全传输与审计脱敏修复。 |
| `06fac9f3` | 101 files (+1431 / -1423) | 前端业务页面视觉布局、交互无障碍、i18n 与架构缺陷修复，并融合资产中心工作台。 |
| `3986e7c4` | 35 files (+813 / -198) | 收敛设计 token、圆角与紧凑密度，修复下拉框与壳层控件及路由切换过渡动效。 |

---

## 4. 数据语义与安全红线核查

- **只读与审批安全**：全部新增统计接口均为只读 `GET`，未引入写操作或越权旁路；`actions/stats.go` 等严格遵守 `managed` 权限边界。
- **真实数据口径**：
  - LLM 用量统计（`llm/usage.go`）只返回真实 token、缓存命中、延迟与重试计数，不包含虚构的 `$` 费用字段。
  - 无流量 / 无观测数据服务显式区分（`telemetry.IsTrafficUnknown`），空采样区间保留断线/空值语义，不将 `null` 强转为 `0`。
  - 旧版后端缺少新汇总接口时，前端均平稳降级展示空态或基于已加载数据的说明文案，不伪造成功图表，也不弹出红色误报条。
- **零数据库迁移**：所有新增时间桶汇总接口均通过 Go 显式计算 `timestamptz` 边界配合 `unnest` 执行查询，无新增 SQL 迁移，无 `AT TIME ZONE 'Local'`。
- **受保护资产**：`/skills` 布局与胶囊筛选保留原样；`web/src/ui/chart/exportTheme.ts` 保留完好。

---

## 5. 真实三台虚拟机环境只读验收结果

验收环境：本地 Vite 预览 `http://127.0.0.1:5290` 代理只读连接 `http://192.168.10.101:5280`（三台虚拟机 `hadoop101`、`hadoop102`、`hadoop103` 在线）。

### 5.1 交互能力专项验证
- **`/knowledge` 图表 ↔ 数据表切换**：点击切换按钮可将 ECharts SVG 替换为 30 行可滚动数据表（表头 `#` / `文档` / `RAG 片段`，末行 `12-18: 3 / 9`、`12-19: 4 / 12`），再次点击无损恢复图表。
- **`/knowledge` 拖拽框选追问**：在趋势图上横向拖拽后即时渲染酸黄绿选区与浮动 `[data-chart-actions]` 工具栏（`知识入库与 RAG 增长趋势 · 12-07–12-18` + `问 Picus` + 关闭按钮），按 `Escape` 可干净清除。

### 5.2 深色模式（`1440×900`）全站 17 路由巡检
- 覆盖路由：`/observe`、`/services`、`/devices`、`/devices/middleware`、`/explore?tab=logs`、`/incidents`、`/incidents/23`、`/security`、`/workflows`、`/inspections`、`/approvals`、`/automation`、`/settings/audit`、`/settings/models`、`/mcp`、`/assets`、`/skills`。
- **结果**：全部路由 `0` 横向溢出、`0` 应用控制台错误、`0` 红色报错条。
- **总览页专项复核（`8906150a` + `841da564`）**：
  - `/observe`：`全局服务流量` 通栏 `1144px` 无留白；下方左列 `服务健康`（`628.88×680px` 内部滚动）与右列 `关联进行中事件`（`224.09px`）+ `拓扑概览`（`315.28px`）自然齐平；KPI `13 个服务` 单行（`36×18px`），内联 `StackBar` 为 `100×5px`。
  - `/automation`：`排查技能库`（`1146×787.09px`）完整渲染全部 **8** 张技能卡（4 行 × 2 列），无截断与底部留白。
  - `/assets`：2×2 卡片严格齐平（`573.5×290.66px`）；KPI `28 项资产`（`36×18px`）、`23 项待处理风险`（`72×18px`）均单行，内联 `StackBar` 为 `88.73×5px`。

### 5.3 浅色模式（`1440×900`）抽检
- 通过侧栏账户菜单纯客户端切换至浅色模式（`data-theme="light"`，冷白/银灰/钴蓝），巡检 `/observe`、`/assets`、`/automation`、`/knowledge`、`/services`、`/incidents`、`/skills`。
- **结果**：7 个路由图表坐标轴、阈值虚线、序列配色、状态徽章、下拉控件与文字均对比清晰，无白底白字或黑底黑字冲突，`0` 控制台错误、`0` 横向溢出。

### 5.4 窄屏模式（`390×844`，深色）抽检
- 巡检 `/observe` 与 `/automation`：均实现干净的单列堆叠，内联 `StackBar` 按响应式规则隐藏，`0` 横向溢出。

### 5.5 如实记录的非阻断现象与环境差异
1. **旧版后端尚未部署 7 个新增汇总接口**：`192.168.10.101:5280` 仍运行交接基线版本，请求以下只读汇总端点时返回 `404`，前端均已平稳降级、无报错弹窗：
   - `GET /api/v1/incidents/summary?days=14`
   - `GET /api/v1/host-security/stats?days=14`
   - `GET /api/v1/workflows/stats?days=14`
   - `GET /api/v1/approvals/stats?days=14`
   - `GET /api/v1/audit/summary?range=7d`
   - `GET /api/v1/llm/usage?days=14`
   - `GET /api/v1/mcp/stats?days=14`
   - *(部署本分支服务端二进制后上述接口将自动返回真实聚合数据。)*
2. **浏览器快速缩放视口时的 ECharts 动画提示**：从 `1440×900` 直接缩至 `390×844` 时，`/observe` 控制台记录 1 条无害的 `ResizeObserver loop completed with undelivered notifications.` 提示，`/automation` 横向柱状图在动画未结束时右端数字标签短暂贴边；桌面与常规加载不受影响。
3. **浅色模式硬刷新行为**：纯客户端 SPA 跳转保持浅色模式，浏览器整页硬刷新后回落至默认深色模式（可在交叉验收阶段确认是否需要增加本地持久化策略）。

---

## 6. 自动化验证记录

### 前端（在 `841da564` 完成后全量实跑）
- `pnpm build`（含 `node scripts/i18n-zh-tw.mjs --check && tsc --noEmit && vite build`）：**通过**（`built in ~2s`）。
- `pnpm test`：**`161 passed (161)` 个测试文件 / `896 passed (896)` 个用例全部通过**（`exit 0`）。
- 多语言 JSON 重复键检查：三批图表合并后检查 **144** 个文件，`Total duplicate keys: 0`（此后仅修改 TS/CSS，未新增 locale 文件）。

### 后端（三批图表合并后实跑；`8906150a` 与 `841da564` 仅修改前端 `web/src/pages/overview/`，未重跑 Go 测试）
- `gofmt -l`：全部 13 个改动包格式干净。
- `GOOS=linux GOARCH=amd64 go vet -tags "$tags" ./...`：**通过**。
- `GOOS=linux GOARCH=amd64 go build -tags "$tags" ./cmd/picus ./cmd/picus-edge ./cmd/picus-demo`：**通过**。
- `GOOS=linux go test -tags "$tags" -c ./internal/mcp`：**通过**。
- `go test -p 1 -count=1 -tags "$tags"`：12 个改动包（`assets`、`kube`、`incidents`、`home`、`notify`、`hostsec`、`workflows`、`inspections`、`actions`、`llm`、`accounts`、`knowledge`）**通过**。
- **本机环境限制如实说明**：
  - 未设置 `PICUS_TEST_DATABASE_URL`，需真实 PostgreSQL 的集成测试在本地自动跳过。
  - Windows 宿主机下 `internal/mcp/mcp_test.go:641` 存在 `undefined: syscall.Kill`，`internal/gitfetch` 存在 Windows temp-pack 文件锁限制；相关代码已通过 `GOOS=linux` 交叉编译与 vet 验证，建议合并前在 Linux 容器中跑一次 `tools/gate.sh` 与真实库集成测试。

---

## 7. 交接与交叉验收建议

本分支 `fix/gemini-audit-polish` 已保持工作区干净（仅保留原有的未暂存 `AGENTS.md`），尚未推送至远端，便于进行最终三维度交叉验收：
1. **架构合理性**：抽查 `web/src/ui/chart/SummaryCharts.tsx`、`EChart.tsx` 动态模块切换逻辑，以及后端 7 个新增汇总接口的 `unnest` 查询与权限边界。
2. **数据准确性**：使用本分支服务端重新部署到测试/正式环境后，核对 7 个新增汇总接口（原 404）返回曲线与底层记录条数、`null` 缺口语义及三台虚拟机实时指标完全一致。
3. **生产交付质量**：在 Linux 容器环境运行完整 `tools/gate.sh` 与带 `PICUS_TEST_DATABASE_URL` 的集成测试；同时评估是否需处理上述浅色模式硬刷新持久化与窄屏快速缩放下的柱状图动画防抖细节。

---

## 8. 第二轮：商业级 UI/UX、图表丰富度升级与 `/usage` 中心

在第一轮修复提交（`10e2e11e`）基础上，继续围绕冻结色板（浅色 `#EBECEE / #BCBBBF / #2457D6`、深色 `#101112 / #1B1D1F / #CEFA46`）开展了第二轮商业级审计与整改：先经 6 路只读审计蜂群收敛改造方案，再以 Wave 1（壳层与图表底座）→ Wave 2（4 个零重叠业务域并行）→ 实机联调微调完成落地。本文档提交前，`fix/gemini-audit-polish` 相对 `d78be4d7` 累计 **24** 个提交、**474** 个文件变更（`+31619 / -3563`）。

### 8.1 第二轮提交清单（`10e2e11e..b28d2e3f`）

| 提交 SHA | 文件变更 | 主要内容 |
| --- | --- | --- |
| `b28d2e3f` | 2 files (+5 / -1) | 为 `/assets` 4 张卡片与 `/observe` `服务健康` 卡片显式恢复 `scrollHeight="lg"`，消除 `OverviewPanel` 默认值改为 `false` 后的长列表溢出重叠。 |
| `c4fd369a` | 2 files (+28 / -17) | 将 `.dashboard-kpi-scroll` 移出 `@layer components` 修复 `/` 桌面端重复 KPI 条；收紧 `/assets` 第二行留白及 `/automation` `390px` 窄屏「去创建」折行。 |
| `3bcbea58` | 1 file (+15 / -13) | 在 `HScrollStrip` 内保留 `HeroSummaryStrip` 语义化 `<dl>/<dt>/<dd>` 结构（`<dl className="contents">`）。 |
| `caf10d57` | 54 files (+2443 / -600) | 自动化与事件域：`incidents/summary.go`（`funnel`、`storm_heatmap` 7×24、`flapping_rules`、`shadow_rules`）、`actions/stats.go`（`funnel`、`risk_source_matrix`）、`auth/auditlog.go` 与 `accounts/audit_summary.go`（`pgx.RepeatableRead` 直聚取消 50k 上限 + 两类热力图）；升级 `/incidents`、`/approvals`、`/inspections`、`/automation`、`/workflows`、`/changes`、`/knowledge`、`/mcp`、`/settings/audit`、`SettingsPage`。 |
| `279a2167` | 34 files (+5784 / -278) | 新增合并页 `/usage`（Token 用量与计费 + AI 调查效能双 Tab）；新增迁移 `20261219120000_llm_pricing_and_usage_indexes.sql`（`llm_models` 5 个可空单价列、`model_id`、`error_code` 与 6 个索引）；实现 `llm/usage_dashboard.go` 与 `investigate/analytics.go`；`UsagePanel` 精简为入口条。 |
| `6b06eb9f` | 22 files (+1409 / -404) | 观测与首页域：修复 `Traffic.tsx` 双轴比例失真（同轴堆叠正常区 + 底部细红失败带，消除整片红墙）；重塑 `/` SRE 指挥台（4+1 `KpiSparkCard`、闭环胶囊、变更/故障/重启标注）；升级 `/observe`、`/services`、`/services/:id`、`/explore`。 |
| `18124198` | 27 files (+1487 / -394) | 资产与安全域：`hostsec/stats.go` 新增 `host_category_matrix` 与未扫描 `score: null` 的 `compliance`；修复 `/devices` `100cqh` 溢出、`/devices/middleware` 滚动容器内图表、`/security` 固定页头挤压；升级 `/assets`（异常主机置顶 + 低饱和单切片环图）、主机详情、容器 Treemap 与 `/kube` 7×24 Warning 热力图。 |
| `5140785a` | 4 files (+37 / -26) | 统一 `web/src/ui/index.tsx` 导出 `HScrollStrip` 与 ECharts 6 扩展图表套件，删除旧 `web/src/ui/ChartSkeleton.tsx` 并切换 2 处 `a2ui` 导入。 |
| `db2d77ad` | 18 files (+3429 / -407) | ECharts 6 图表底座升级：扩展 `theme.ts`、拆分按需 chunk（`echartsVisualMapContinuous`、`echartsRadar`、`echartsTreemap`、`echartsFunnel`、`echartsSync`）、`EChart.tsx` rAF `ResizeObserver` 去重与 `syncGroup` 联动；升级/新增 `TrendComboChart`、`HorizontalBarChart`、`QuadrantScatterChart`、`MatrixHeatmapChart`、`KpiSparkCard`、`MetricGauge`、`FunnelChart`、`RadarCompareChart`、`HierarchyTreemapChart`、`ChartSkeleton`、`SankeyFlowChart`。 |
| `0d494b5e` | 12 files (+320 / -79) | 壳层与主题原语：`--radius-panel: 8px`、轻量化 `.ui-panel` 层次与顶边内高光、侧栏手风琴默认仅展开当前组、仅保留可处理徽章、统一双主题激活态、初始密码横幅可关闭（`sessionStorage`）、共享 `useColorMode()` + `storage` 同步与 `prefers-color-scheme: light` 回退、新增 `HScrollStrip`、修复 `server/internal/httpapi/server.go:329` `lang="zh-CN"`。 |

### 8.2 关键能力与红线核查

- **零配色变更与受保护页面**：未修改冻结色板色值；未改动 `web/src/pages/skills/SkillListPage.tsx`（保留 `/skills` 原布局与胶囊）；保留 `web/src/ui/chart/exportTheme.ts`；未修改或暂存 `AGENTS.md`。
- **数据真实性与计费口径**：
  - `/usage` 支持按用户/模型/来源与多币种聚合真实 token、缓存命中（含 `cache_read_complete` 完整性标识）与 `assistant_compactions` 归因；`llm_models` 单价列全部可空（`NULL` 展示为「未配置单价」），不混币种、不虚构 `$` 费用；非管理员强制 `scope=self`。
  - `error_code` 结构化持久化，禁用中文报错正则匹配限流；所有时间桶采用 Go 显式计算 `timestamptz` 配合 `unnest`，禁用 `AT TIME ZONE 'Local'`。
  - `hostsec/stats.go` 未扫描时 `compliance.score` 保持 `null`；无流量服务与 `null` 缺口不强转为 `0`。
- **包体积控制**：Wave 1/2 完成后 `echarts-shared` 为 **`446,377 B`**（较改造前 `444,590 B` 仅 `+1,787 B / +0.4%`，Wave 2 业务域 `+0 B`）；扩展图表全部独立按需分包：`echartsHeatmap 6,454 B`、`echartsVisualMapContinuous 14,644 B`、`echartsFunnel 6,834 B`、`echartsRadar 11,508 B`、`echartsTreemap 37,255 B`、`echartsSync 470 B`，新增 `UsagePage` chunk `36.41 kB`（gzip `9.20 kB`）。

### 8.3 第二轮自动化验证记录

- **后端（合并后实跑）**：
  - `gofmt -l`：全部 10 个改动包格式干净。
  - `GOOS=linux GOARCH=amd64 go vet ./...`：**通过**。
  - `GOOS=linux GOARCH=amd64 go build ./cmd/picus ./cmd/picus-edge ./cmd/picus-demo`：**通过**。
  - `go test -p 1 -count=1`：10 个改动包（`httpapi`、`llm`、`agent`、`assistant`、`investigate`、`hostsec`、`incidents`、`actions`、`auth`、`accounts`）**全部通过**（`PICUS_TEST_DATABASE_URL` 未配置，真实数据库集成测试在本地跳过）。
- **前端**：
  - 多语言 JSON 重复键检查：**`149`** 个文件，**`0`** 重复键。
  - `pnpm build`（含 `i18n-zh-tw.mjs --check && tsc --noEmit && vite build`）：**通过**。
  - `pnpm test`：在 `3bcbea58` 后全量实跑 **`162 passed (162)` 个测试文件 / `908 passed (908)` 个用例通过**；在随后的 CSS/容器修正提交 `c4fd369a` 后定向复跑 `src/pages/home` + `src/pages/overview`（`3/3` 文件、`16/16` 用例）通过；在 `b28d2e3f` 后定向复跑 `GroupOverviewPage.test.tsx`（`6/6` 用例）通过。

### 8.4 多端双主题实机只读验收与预览说明

在本地 Vite 预览 `http://127.0.0.1:5290/`（代理只读连接 `http://192.168.10.101:5280`，`web/vite.config.ts` 保持临时未暂存修改且预览服务保持运行供随时查验）完成深/浅色 `1440×900`、矮桌面 `1280×720` 与移动端 `390×844` 巡检：

- **总体指标**：`0` JS 控制台错误、`0` `ResizeObserver loop` 警告、`0` 横向溢出、`0` 预期外非 `404` HTTP `>=400` 错误。
- **重点页面复核**：
  - `/`：桌面端仅保留单条 4+1 KPI 栏；`Traffic.tsx` 正常区与细红失败带同轴比例清晰，无整片红墙。
  - `/assets` 与 `/observe`：异常主机 `hadoop102` 首屏可见，环图单切片低饱和；`/assets` 四卡统一 `416px` 限高 `ScrollFade` 内滚、`/observe` `服务健康` 限高 `416px` 内滚，零溢出重叠。
  - `/devices`、`/security`、`/incidents`、`/automation`、`/usage`、`/skills`：`/devices` 拖拽分栏无 `100cqh` 溢出；`/security` `1280×720` 首屏清晰展示 6 行记录；`/incidents` 趋势条折叠为单行且移除研发向提示文案；`/automation` `390×844`「去创建」单行且横向柱标签不裁切；`/usage` 双 Tab 在旧后端缺少新接口时平稳降级；`/skills` 保持原样。
- **部署提示**：`192.168.10.101:5280` 仍运行旧版服务端，因此新增的 `/api/v1/llm/usage*`、`/api/v1/investigations/analytics`、`/api/v1/home/changes/summary` 及扩展汇总接口当前返回预期 `404` 并由前端平稳降级；部署本分支服务端二进制并执行迁移 **`20261219120000_llm_pricing_and_usage_indexes.sql`** 后即可呈现完整真实聚合数据与按单价计算的费用明细。

### 8.5 第三轮全站逐页复查与细节清零（提交 `5737cf75`）

对全站全部主路由、子视图、详情页（含 `/incidents/23`、`/reports/25`、`/assistant/4`、`/topology` 三视图、`/services/:id` 全 Tab、`/explore` 三 Tab 与 Trace 瀑布图、`/devices/hosts/:id`、`/devices/middleware/:id`、`/kube`、`/security` 全 Tab、`/terminal`、`/workflows` & `/workflows/new`、`/inspections`、`/approvals`、`/skills`、`/change-skills`、`/changes`、`/mcp`、`/knowledge` 全 Tab 与文档详情）以及全部 14 个 `/settings/*` 分区逐页开展了深/浅双主题只读复查，并同步扫描多语言键位与类型一致性。发现并一次性清零 8 处细节问题（`20 files, +175 / -86`）：

1. **`web/scripts/i18n-zh-tw.mjs` 数组误转对象修复**：`mapStrings` 补齐 `Array.isArray` 分支并重跑 `pnpm i18n:tw`，修复 `web/src/locales/zh-TW/kube.json` 中 `events.weekdays` 从对象转为标准数组 `["週一", ..., "週日"]`。
2. **`/reports/:id` 图表标注重叠与右缘裁切修复**（`buildOption.ts` + `buildOption.test.ts`）：按 `winStart..winEnd` 计算横向对齐（`ratio > 0.78` 右对齐）、过长标注截断与相邻簇垂直错位；将 `markArea`「故障时窗」置于顶网格线上方（`position: 'top'`），并将垂直 `xAxis` `markLine` 事件标注由实测同高的 `insideEndTop`（中心 `y=19`）调整为 `insideEndBottom`（中心 `y=37`），彻底消除深/浅双主题标注重叠与右缘裁切。
3. **`/security` `扫描覆盖` 环图文字裁切修复**（`FindingsTab.tsx`）：环图尺寸调整为 `46px`（内径 `36px`），中心文字展示紧凑整数百分比（如 `100%`）并通过 `title` 保留完整小数精度。
4. **移除剩余研发向回退文案**（`zh-CN`/`en`/`zh-TW` 的 `home.json` 与 `notify.json`）：将「后端暂不支持汇总接口」等措辞替换为面向用户的统计范围说明（「统计范围：当前已加载的变更/投递记录」）。
5. **精简 `/incidents?view=channels` 空投递图**（`DeliverySummaryCharts.tsx`）：`effective.total === 0` 时仅渲染单行居中的「统计窗口内暂无投递记录」，不再渲染空 `0..1` 坐标轴与 8 个图例。
6. **补齐 `/?view=watch` 懒加载骨架外框**（`HomePage.tsx`）：为 `TodoPanel` 与 `ChangesPanel` 的 `<Suspense>` fallback 增加面板边框与背景容器。
7. **`/usage` 双 Tab `404` 中性降级**（`TokenUsageTab.tsx`、`AiEfficacyTab.tsx`、`usage.json`、`usage.test.tsx`）：`404` 时展示中性「统计接口尚未启用」说明与重试按钮，消除旧后端返回「报告不存在」的红色误报卡片。
8. **修复 `/services` 状态条无障碍标签**（`ServicesPage.tsx`）：将 `subject="services:status"` / `"services:status-bar"` 替换为已翻译的 `t('services.stats.services')`。

#### 第三轮验证结果
- **多语言与构建**：`147` 个语言文件（`zh-CN` / `en` / `zh-TW` 各 49 个）**`0` 重复键、`0` 缺失或类型不一致**；`pnpm build`（含 `i18n-zh-tw.mjs --check && tsc --noEmit && vite build`）**通过**（`1.54s`）。
- **单测**：全量 `pnpm test` 在 `insideEndBottom` 调整前通过 **`162/162` 个文件 / `910/910` 个用例**（含新增 `buildOption` 标注防重叠回归与 `usage` 404 降级测试）；调整为 `insideEndBottom` 后定向复跑 `buildOption.test.ts` **`21/21` 通过**。
- **实机双主题只读复核**（`http://127.0.0.1:5290/`）：全部路由 `0` JS 控制台错误、`0` `ResizeObserver loop` 警告、`0` 横向溢出、`0` 预期外非 `404` 请求错误；已截图肉眼核验 `/reports/25` 深/浅色（「故障时窗」与「2 个事件」上下清晰分离、无重叠无裁切）、`/security` 浅色（`100%` 居中留白充足）、`/?view=watch` 浅色、`/incidents?view=channels` 深色、`/usage` 与 `/usage?tab=ai` 深/浅色、`/incidents/23` 深色、`/assistant/4` 真实会话消息与 `/services` 无障碍属性（`[aria-label*="services:status"]` 计数为 `0`）。

---

## 9. 第四轮：全站丝滑加载性能优化、后端压缩缓存与深度安全可靠性加固

针对「每个页面加载速度要丝滑、开更多蜂群全面审查」要求，先派出 **6 路只读深度审计蜂群**（包体积、Query 缓存、渲染动效、后端 API/SQL、并发安全与权限、UX/CLS/死代码）并完成实机基准采集，随后通过 **4 个零重叠共享工作树工兵**（`opt-shell`、`opt-charts`、`opt-pages`、`opt-be`）并行落地高收益改造并合并验证。

### 9.1 第四轮提交清单（`f41a7c49..f5fc5776`）

| 提交 SHA | 文件变更 | 主要内容 |
| --- | --- | --- |
| `f5fc5776` | 3 files (+6 / -9) | 修复 `web/package.json` `sideEffects` 白名单以保留 `src/ui/chart/echarts*.ts` 副作用注册模块（杜绝生产构建误裁成 `0 B`）、对齐 `GroupOverviewPage.test.tsx` 30s 桶测试时间戳，并清理 `usage/api.ts` 临时 `SignalApiInit` 断言。 |
| `7fb60806` | 30 files (+2449 / -1221) | **后端压缩缓存、SQL 与安全加固**：根部 `sync.Pool` `gzipMiddleware`（`gzip.BestSpeed`、`>1KB`、透传 Flusher/Hijacker 跳过 SSE/WS）；`console_gzip.go` 锁外压缩 + `index.html` 多语言变体 SHA256 `ETag`/`304`；下游 HTTP 连接池扩容至 `32/64`；`/system/components` 8s 缓存 + `singleflight` + 排空非 200 body；`/nav/counts` 5s 缓存 + `singleflight`（键含 `ID:Role:Username`）；`telemetry/params.go` live `end` 对齐 10s 桶并统一 `services.go`/`export.go` 走缓存；`home/assets.go` 移除持锁网络调用；`topology` 复用 5s 快照并发拉取并消除折叠态重复构图；`knowledge` 混合检索并发与 `readSection` 去 N+1；`auth/api_tokens.go` `last_used_at` 60s 节流；`mcp/session.go` 防子进程泄漏；**P0 修复 `llm/usage.go` 非 admin 越权泄露全站用量**；**P1 修复 `llm/usage_dashboard.go` LATERAL 伪造 `$0.00`、DST `buildHourBuckets`、跨用户私密对话标题泄露、`^[0-9]{1,18}$` 溢出、`ByKind` `FULL OUTER JOIN`、单边单价与多币种诚实口径**；`investigate/analytics.go` JSONB 防溢出；`changes_summary.go`/`incidents/summary.go`/`hostsec/stats.go` 单遍 `GROUP BY` 替换相关子查询；新增合并索引迁移 **`20261219180000_perf_indexes.sql`**（18 条索引）。 |
| `2f183218` | 69 files (+1108 / -777) | **业务页面重包拆分与缺陷清零**：`ArchView` 懒加载 `ArchExportDialog` 并按需动态导入 `archExport`（`react-dom/server`）；`WorkspacePage` 懒加载 `Workspace`、`addon-webgl` 与 `addon-search`；修 `AiEfficacyTab` 100× 进度条 Bug 与散点重复 `key`；修 `TokenUsageTab` 零用量误标与 `runsOffset` 卡死；合并 `/` 与 `/usage` 双份 KPI 容器；修 `ServiceTrend` Rules-of-Hooks 崩溃；修 `LatencyHeatmap` hover 每像素重建 Canvas；修 `DevicesPage` `lostpointercapture`；修 `Thumbnails.tsx` `null` 评分伪造正值；修 `IncidentListPage` `update` 误删参数与 `ReportsGalleryPage`/`MiddlewareList` `isPlaceholderData` 闪回；`AuditCharts` 默认折叠（消除首屏 ~900px CLS）；对齐 `HostLogs`/`LogsPage` 查询键；合并 `ServiceDetail` 重复 `apm/latency` 与 `ObserveDashboard` `servicePageQuery`；按状态/场景降频或门控轮询；清理 `llm.json` 36 个孤儿 `usage.*` 键并润色研发向文案（保留全部 `404` 降级分支）。 |
| `b390d084` | 11 files (+944 / -232) | **ECharts 渲染引擎与图表交互优化**：`chartPalette.ts` 补 `okSoft` 去硬编码；`readChartTheme` 与动效时长缓存；`useColorMode` 精确 `attributeFilter: ['data-theme']`；导出 `preloadEChartsBase()`；浏览器交互式 `EChart` 默认切 **`CanvasRenderer`**（保留 `SVGRenderer` 供 SSR/导出）；接入 `IntersectionObserver`（`240px`）懒挂载 + 每帧最多 2 图 rAF 分片队列；`ResizeObserver` 复用 `contentRect` + 100ms 防抖 + `64px` 容器宽度桶量化；`onMark` 透传 `event.data` 修复 `HierarchyTreemapChart` 点击错位；`timeSelection` ref 化防轮询打断刷选与除零/cleanup 防护；`contrastInk()` 修复热力图/树图/漏斗图双主题低对比度；稳定 `QuadrantScatterChart`/`TrendComboChart`/`HorizontalBarChart` 内联引用；`InteractiveChartFrame` 支持惰性 `renderTable`；`KpiSparkCard` 加载态保留等高 `.ui-skeleton`（去 `animate-pulse`）。 |
| `ccadd0b4` | 25 files (+1100 / -678) | **壳层入口瘦身、Query 缓存与丝滑切页动效**：`QueryClient` 默认 `staleTime: 15_000`、`gcTime: 10*60_000`、`refetchOnWindowFocus: false`、跳过 4xx（除 408/429）与 501 重试；`lib/api.ts` 透传 `AbortSignal`；`formatAgo`/`formatDuration` 防 `NaN` `RangeError`；相对时间窗 `useTimeRange` 对齐 30s 桶、`galleryQuery` 对齐 1m 桶；`i18n.ts` 初始化补 `'ui'` ns 消登录后闪白；拆 `paneFold.ts`/`conversationsQuery.ts`/`title.ts`/懒加载 `CommandPaletteDialog.tsx` 与 `IncidentsPage`；补全 `routePreloads` 与 `onPointerDown` + 80ms hover-intent `prefetchRouteData` + `requestIdleCallback` 空闲预热；修复 View Transition 与 `.page-enter`/`.cascade` 双动画冲突、`routeKey` 改为顶层模块段、`SidebarContent` `React.memo` 化；修复亮色 `.ui-skeleton` 隐形并清理死 CSS；优化 `Time.tsx`/`motion.ts`/`ScrollFade.tsx`。 |

### 9.2 构建分包体积对比（`BEFORE → AFTER`）

| 指标 | 优化前 | 优化后 | 变化 |
| --- | ---: | ---: | ---: |
| `index-*.js`（入口主包） | `479,441 B` (`468.2 kB`) | `460,007 B` (`449.2 kB`) | **`-19.4 kB` (`-4.0%`)** |
| 首屏静态 JS 合计 | `834,996 B` (`815.4 kB`) | `815,499 B` (`796.4 kB`) | **`-19.5 kB`** |
| `index-*.css` | `290,733 B` (`283.9 kB`) | `289,412 B` (`282.6 kB`) | **`-1.3 kB`** |
| **`ArchView-*.js`**（架构拓扑） | `288,940 B` (`282.2 kB`) | **`36,648 B` (`35.8 kB`)** | **`-252.3 kB` (`-87.3%`)** |
| **`WorkspacePage-*.js`**（终端首包） | `230,611 B` (`225.2 kB`) | **`8,298 B` (`8.1 kB`)** | **`-222.3 kB` (`-96.4%`)** |
| `xterm-*.js` | `373,283 B` (`364.5 kB`) | `341,200 B` (`333.2 kB`) | **`-32.1 kB` (`-8.6%`)** |
| `echarts-shared-*.js` | `446,377 B` (`435.9 kB`) | `446,662 B` (`436.2 kB`) | `+0.3 kB`（含 `CanvasRenderer`） |
| ECharts 分包完整性 | 16 个分包 | 16 个分包 | **`Empty: 0`**（已修复 `sideEffects`） |

### 9.3 实机只读切页基准对比（`http://127.0.0.1:5290/`，深色 `1440×900`）

| 路由 | 优化前 Settled (`ms`) | 优化后 Settled (`ms`) | 请求数变化 | 说明 |
| --- | ---: | ---: | --- | --- |
| `/observe`（冷进） | `2,489` | **`1,377`**（`-44.7%`） | `10 → 3`（`-70%`） | 复用 `servicePageQuery` + 30s 桶 |
| `/observe`（热回访） | `1,312` | **`770`**（`-41.3%`） | `11 → 4`（`-64%`） | 缓存命中明显 |
| `/services`（冷进） | `2,157` | **`1,468`**（`-31.9%`） | `3 → 2` | `CanvasRenderer` + 缓存共享 |
| `/services`（热回访） | `1,796` | **`1,351`**（`-24.8%`） | `1 → 1` | 保持稳定 |
| `/settings/audit` | `1,336` | **`683`**（`-48.9%`） | `2 → 2` | `AuditCharts` 默认折叠消除 ~900px CLS |
| `/usage` | `2,720` | **`1,269`**（`-53.3%`） | 旧后端 expected 404 | 中性降级卡片 |
| `/reports`（挂载） | `1,240` | **`415`**（`-66.5%`） | `3 → 3` | 预加载 + 分包生效 |

### 9.4 自动化验证与双主题/移动端视觉核验

- **后端（`7fb60806`）**：`gofmt` 干净；`GOOS=linux GOARCH=amd64 go vet ./...` 与 3 个二进制（`picus` / `picus-edge` / `picus-demo`）编译通过；`GOOS=linux go test -c ./internal/mcp` 编译通过；`go test -p 1 -count=1` **10/10 改动包通过**（`httpapi`、`telemetry`、`home`、`topology`、`knowledge`、`auth`、`llm`、`investigate`、`incidents`、`hostsec`；`PICUS_TEST_DATABASE_URL` 未设，真实库集成测试按约定跳过）。
- **前端（集成后 + `f5fc5776`）**：`147` 个语言文件 **`0` 重复键、`0` 缺失或类型差异**；`pnpm build` 通过（`1.63s`）；`pnpm test` 集成首轮 `161/162`（`914/915`）通过，仅 `GroupOverviewPage.test.tsx:102` 为 30s 桶测试种子对齐，修正后复跑 `GroupOverviewPage.test.tsx` + `usage.test.tsx` **`12/12` 通过**；生产构建检出 **16 个 ECharts 分包全部非空**。
- **实机视觉与 Canvas QA（`1440×900` 深/浅色 + `390×844` 移动端）**：全部验证页 **`0` JS 控制台错误、`0` `ResizeObserver loop` 警告、`0` 横向溢出、`0` 预期外非 `404` 请求错误、`0` 「加载中」闪烁**；肉眼核验 `/`（深/浅/移动）、`/observe`、`/services`（深/浅）、`/settings/audit`（浅色默认折叠）、`/topology?view=arch`（浅色）、`/automation`（`390×844`）Canvas 图表清晰锐利、布局完整。

### 9.5 后续可选演进项（非阻断）
1. **进一步削减 `index-*.js`（当前 Vite 构建仍输出 2 条 `[INEFFECTIVE_DYNAMIC_IMPORT]` 提示）**：将 `EmptyState`/`Panel`/`WarningBanner` 拆出 `ui/index.tsx`（及调整 `ChartWorkspace.tsx:8`），并将 `ServiceRangeEnd` Context 独立出 `servicesApi.ts`，可进一步将 `SummaryCharts`/`EChart`/`devices/api.ts` 完全移出入口包。
2. **部署新后端与索引迁移**：当前 `192.168.10.101:5280` 仍运行旧版二进制，部署本分支服务端并执行迁移 **`20261219120000_llm_pricing_and_usage_indexes.sql`** 与 **`20261219180000_perf_indexes.sql`** 后，全局 gzip、`ETag`/304、`/nav/counts` 与 `/system/components` 缓存、`llm/usage` 越权修复及所有新分析看板将全面生效。
3. **小细节观测**：悬停触发 `prefetchRouteData` 时对旧后端返回 `404` 的接口（`llm/usage/*`、`host-security/stats`）不会写入 React Query 成功缓存，因此部署前切换 `/usage` 等页仍会重复请求 `404`；`/services` 浅色散点图中 `1%` 虚线阈值文字与「慢响应」角标略贴近，可后续微调 `offset`。

---

## 10. 部署验收与细节瑕疵清零（`0.1.4-rc.39.6` → `0.1.4-rc.39.7`）

### 10.1 真实环境升级与工作流网格修复（`a9fb93fa` / `0.1.4-rc.39.6`）
- **升级落地**：通过官方 `install.sh upgrade` 将 `192.168.10.101:5280` 从 `0.1.4-rc.39.5` 升级至 `0.1.4-rc.39.6`（全量备份与 `rollback-check` 通过，保留三台虚拟机 `node-exporter` 抓取配置与 `EDGE_VERSION=0.1.4-rc.39.5`）；3 条迁移 `20261218230000` / `20261219120000` / `20261219180000` 全部应用，3 台 Edge 自动重连，43 项技能加载完成。
- **接口全面生效**：`/usage` 双 Tab（`/api/v1/llm/usage/{dashboard,heatmap,runs}`、`/api/v1/investigations/analytics`）、`/?view=watch`（`home/changes/summary`）、`/incidents`（`incidents/summary`）、`/security`（`host-security/stats`）、`/approvals`（`approvals/stats`）均返回 `200 OK` 并展示真实历史数据。
- **工作流模板卡片对齐**：`web/src/pages/workflows/templates.tsx` 与 `ListPage.tsx` 统一上下两组卡片为 `grid-cols-1 sm:grid-cols-2 xl:grid-cols-4`，骨架占位统一 `h-[200px]`，补齐「从示例开始」分组标题，消除原 2 列与 5 列自动填充导致的尺寸反差与右侧留白（实景 `1440×900` 两组各 4 卡等宽对齐 `281px`）。

### 10.2 全量小瑕疵清零与分包警告消除（`82bc9f13`）
1. **`/usage` 底部 `7×24 活跃热力图` 拉高留白**：将 `Token 流向` 桑基图（`height={260}` + `formatValue={formatCompactTokens}`）与 `7×24 活跃热力图`（`height={260}`）并排等高展示，并将 `Top 运行明细` 拆为通栏表格（`max-h-[440px]`、目标列 `max-w-[320px]`）。
2. **`KpiSparkCard` 紧凑度与表盘精度**：百分比数值与 `%` 间距收紧为 `gap-0.5`；`label` 补齐 `title` 悬停提示；表盘 `max=100` 取整显示百分比（如 `90.78` → `91%`）。
3. **`QuadrantScatterChart` / `BubbleScatterChart` 刻度与标注重叠**：新增 `niceAxisCeiling` 规整线性与对数轴边界，支持 `yMax={100}` 封顶；纵阈值线标签强制 `rotate: 0`（修复 `8` 横躺成 `∞`），为横/纵阈值线与象限角标留出 `distance` / `padding`（修复 `/services` `1%` 与「慢响应」贴边）；默认阈值文案复用 `xFormat` / `yFormat`（`41.2` → `41.2s`）。
4. **`SankeyFlowChart` 标签防重叠与紧凑数值**：新增 `formatValue`，调整 `right`、`nodeGap: 14`、`layoutIterations: 32` 与 `labelLayout: { moveOverlap: 'shiftY' }`。
5. **`/usage` 第二 Tab 细节**：`ai.kpi.rcaTopRate` 精简为「根因一致率」（`zh-CN`/`zh-TW`）与 `RCA top rate`（`en`），消除 `1440px` 截断；散点阈值保留 1 位小数；`每日平均上下文构成` 自动按 `B` / `KB` / `MB` 缩放，消除 `29.3 KB` 等零碎刻度；`RCA 算法一致度分布` 环图在同行卡片内垂直居中。
6. **`EChart` 滚动容器预渲染**：`findScrollRoot` 识别 `PinnedPage` 内部滚动容器并执行初始视口相交检测，避免滚动到位前仍停留在骨架屏。
7. **消除 2 条 Vite `[INEFFECTIVE_DYNAMIC_IMPORT]` 警告**：拆分 `web/src/ui/Surface.tsx`（`Panel` / `EmptyState` / `WarningBanner`）与 `web/src/pages/telemetry/serviceRangeEnd.ts`，并调整入口 5 处直接导入；`index-*.js` 从 **`460.00 kB`**（gzip `142.21 kB`）降至 **`289.50 kB`**（gzip **`93.75 kB`**，**`-37.1%`**），`Empty ECharts chunks: 0`。

### 10.3 验证记录
- `pnpm build`（含 `i18n-zh-tw.mjs --check`、`tsc --noEmit`、`vite build`）：**通过**（`1.83s`，**0 条分包警告**）。
- `pnpm test`：**`162 passed (162)` 个测试文件 / `915 passed (915)` 个用例全部通过**。
- 随后打包升级 `192.168.10.101:5280` 至 `0.1.4-rc.39.7` 并进行实景双主题视觉核验。

---

## 11. 全站下滑排版与卡片信息密度深度整改（`0.1.4-rc.39.8`）

基于 6 路蜂群只读审计与实机 `1440×900` 滚动截图测量，派发 5 路文件零重叠的并行蜂群完成全站 123 个文件的下滑排版整改（`+4212 / -3187` 行，零冲突合入 `fix/gemini-audit-polish`，未触碰 `AGENTS.md`、`SkillListPage.tsx`、`exportTheme.ts`、`vite.config.ts` 及共享 locale 文件）。

### 11.1 五大系统性根因与分域修复提交

1. **服务详情、可观测与拓扑域（`1fc1ede6`，18 文件）**
   - `/services/:id`：移除底部独立 `RunsOn` 孤立卡，将「运行位置」（`0` 静音提示 / `1–2` 可点状态芯片 / `3+` 优先异常与 `+{N}` Popover 搜索列表）与「所属应用」并入顶部 `AssetHeader.metadata`；精简 `ServiceMetadata` 去重并重排双列为 `items-start`（左列 `RelatedIncidents` + `Changes(scrollHeight="md" scrollAt="max")`，右列 `ServiceMetadata` + `RestartsPanel`）；`ResourceTrends` 移至 `ServiceLatencyGrid` 之后，按 `1024` 幂次缩放内存 Y 轴消除 `29/57/86 MB` 怪刻度并在无采集时收敛为单行静音提示。
   - 依赖与 APM：`ServiceDependenciesTab` 双卡改 `scrollAt="max"` + `items-start`；`ServiceLatencyGrid` 改容器查询 `@[760px]:grid-cols-2 items-start`；`endpoints`/`instances` 表格限高 `560px` + sticky 表头；`FlamegraphPanel` 移除嵌套 `<Panel>` 并限高；`TimeSeriesChart` 移除未悬停空行占位。
   - 可观测、探索与拓扑：`/observe` 无活跃事件但有变更时收为单行提示，无流量 `FleetTrafficPanel` 收为单行条，散点 `<3` 点默认折叠；`/services` 摘要网格 `items-start`、`ServiceComponents` 改 `gap-px bg-line`、表头 sticky；`/explore` 日志展开分析区限高并放开外层滚动避免裁切 `LogTable` 与 `Pager`，追踪 `failures` 上移至顶部并加 sticky 工具栏/标尺、取消短 Trace 强制拉伸、Span 属性与日志限高；指标网格 `items-start`、`DialectsView` sticky 侧栏限高；拓扑 `NodePanel` 跳转链接上移为快捷栏、`Relations` 限高 `320px`，`<lg` 检查器 `65vh`、`DeployView` 取消绝对定位锁高。

2. **自动化、工作流、巡检、审批、变更技能、MCP 与终端域（`3222fc93`，19 文件）**
   - `/automation`：`AutomationActivityPanel` 与 `SkillsShowcasePanel` 移出 `.overview-grid`（仪表与趋势并排、去除重复分类条图），仅待审批与时间线参与双列并传 `scrollHeight="md"`，消除奇偶错位造成的 `44%×1100px` 右侧空洞。
   - `/mcp`、`/workflows`、`/inspections`、`/approvals`：无服务或 `0` 调用隐藏 `McpStatsPanel`，有数据时默认折叠并在标题栏呈 KPI 摘要，表格补 `overflow-x-auto`；工作流与巡检/审批统计默认折叠、按有效图数动态设 1/2 列、去除重复指标与 `0` 样本空徽标；`ReportDrawer` 稀疏样本隐藏热力图/趋势图。
   - `/change-skills`、`/changes/:id`、`/terminal`：运行列表空态取消强制 `fill`，统计区移出滚卡外并默认折叠；详情元信息与 `archive_note`/`record.note` 合并入页头，`PlanTab` 合并为紧凑概览卡，`EvidenceCompareTab` 双列独立滚动与 sticky 联动条；`/changes/:id` 单窗口收进页头、多窗口左栏 sticky；`/change-skills/runs/:id` `precheck_failed` 时预检前置；`ReplayPage` 单终端无传输无变更默认收起 320px 侧栏；`SessionsPage` 无传输单列并移除底部冗余汇总条。

3. **共享 `OverviewPanel`/`RestartsPanel`、资产、主机、中间件、K8s 与安全域（`da9e2aad`，25 文件）**
   - 共享基础：`OverviewPanel` 新增可选 `scrollAt` 并默认映射为 `max`（取消固定 `lg:h-[416px]` 下限）；`overview.css` 移除 `.overview-automation > section` 对 `max-height` 的覆盖并适配 `.overview-observe-services` `620px` 滚窗；`RestartsPanel` 列表外包 `<ScrollFade className="max-h-[320px]">` 并取消 0 重启自动 `open`。
   - `/assets`、主机与中间件：将底部 1 行 `HostResourcesPanel` 合并入 `HostsOverviewPanel` 副栏；`/devices/hosts/:id` 概览无容器时不再渲染底部全宽孤卡，有容器默认折叠图表且表限高 `420px`，`activity` Tab 改 `5fr:7fr` 且 `ChangesPanel` 限高，`DisksSection` 默认 6 行折叠；`MiddlewareDetail` 上移元信息入页头、去双重 `<Panel>` 包裹、`Dependents` 限高/收敛。
   - K8s 与安全：`kube/OverviewTab` 4 卡改 `scrollAt="max"`、去重复柱图并将 `RestartingPods + Warnings` 上移；`kube/EventsTab` 统计默认折叠；`kube/NetworkTab` 增加 `Segmented` 切换；`KubeDrawer` 双列 `DetailGrid`、`Events` 前置、`PodRows` 10 行限高；`/security` 合规分与趋势开关并入顶栏去重，主表 `md:min-h-[320px]` 防止被折叠/展开区压至 `0px`，抽屉证据与基线限高 `280px`。

4. **用量与效能、知识中心、AI 助手与全部设置 14 子页（`89e6e3e8`，40 文件）**
   - `/usage`：`QuadrantScatterChart` 增加窄带保护（`< 22%` 隐藏上方挤压象限角标并将阈值线标签翻至 `insideEndBottom`）与单点 X 轴对称留白，消除单模型 `90.8%` 角标与虚线碰撞；左排行卡改卡片头 `Segmented`「图表/明细」切换，与右象限卡天然等高；`Top Runs` 去除 `max-h-[440px]` 嵌套滚动；全零态收敛为单张空态卡。
   - `/knowledge`：去除 RAG 卡 `justify-between`（消除 `125px` 中部空洞）并加 `lg:items-start`，`recentCount` 收敛至 `6`；删除桑基图/树图重复标题，`links.length < 2` 桑基图退化为单行摘要；列表剥离 1 行统计条边框、`VectorIndexPanel` ready 态默认折叠；`DocumentLinks` 并入正文卡底部；`CaseComparison` sticky；仓库表补非管理员信息并收拢管理员操作；`SymbolsPane` 无图谱时隐藏。
   - `/assistant` 与全部 14 设置子页：`MarkdownBlocks`/`PageCard` 改容器查询 `@min-[30rem]`/`@min-[34rem]`；设置页全部 7 项 P0（`CapabilitiesPanel` `max`+`items-start`、`AuditSection`/`AuditCharts` 开关移入标题栏与 `Segmented` 热力图、`ModelsSection` 合并默认/检索并压单行用量条去 `min-h-[480px]`、`BotsSection` 改单卡顶部 3-Tab 去 `min-h-[480px]`、`DiscoverySection` 发现状态前置且厂商表 `scrollHeight="md"`、`EdgeSection` 移除底部 1 行机器数孤卡、`AccountSection` 语言合并入账号卡）及 6 项 P1（`About`/`APITokens`/`Auto`/`SiteNotes`/`Redaction`/`Clusters`）全部收口。

5. **首页、监控模式、事件详情、复盘、告警规则与报告域（`0dcf98d7`，21 文件）**
   - 首页与监控：`Dashboard` 锁定第 3/4 行高度上界切断 `fr` 级联放大，`PulseFallbackChart` 自适应高度；`Watch` 改自然流式下滑、窄列 `ChangesPanel` 默认折叠趋势、`ComponentsStrip` 改紧凑芯片条。
   - 事件与复盘：无影响面时 `GroupImpact` 收为单行弱提示，`HistoryDisclosure` 仅在有历史时渲染，右栏去除嵌套 `max-h` 双滚动并收紧空告警与摘要/标签；复盘空处置隐藏，右栏 `lg:sticky lg:top-4`；事件/告警摘要图与行动项按可见数动态设列。
   - 规则与报告：`ReportPanel` 未调查/`skipped` 收为单行横幅、次级非降级图双列；`RuleDetail` 隐藏空段合并元信息；`dashLayout.ts` 图表流与行平衡校验接入 `metrics.measured` 防止 `48px` 降级图与常规图同行拉伸；`ReportDiffPage` 纯增/删改单列全宽；`gallery.css` 收窄预览列并在全无图页收起该列。

### 11.2 验证记录
- `pnpm build`（含 `i18n-zh-tw.mjs --check`、`tsc --noEmit`、`vite build`）：**通过**（`1.77s`，**0 条动态导入警告**，`index-q5jPB4-t.js` 保持 `289.50 kB`，`Empty ECharts chunks: 0`）。
- `pnpm test`：**`162 passed (162)` 个测试文件 / `916 passed (916)` 个用例全部通过**（`31.83s`）。
- 新增行色彩扫描：全 5 路提交无硬编码 `#hex` / `rgb()` / `hsl()`。
- 下一步：打包升级 `192.168.10.101:5280` 至 `0.1.4-rc.39.8` 并完成真机浏览器下滑截图复验。
