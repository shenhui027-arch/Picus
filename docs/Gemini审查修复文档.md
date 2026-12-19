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
