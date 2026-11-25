# 报告 PR-B 骨架：快照元数据与调查口径

依据[报告体系重设计](报告体系重设计.md) §8.1 PR-B、§8.2 中标「B」的字段、§7（事件报告口径）。编排者已在 `server/internal/pages` 加好类型与字段（`report_meta.go`，以及 `resolve.go` 的 `Source.Meta`、`ResolvedHeader` 摘要与封面字段、`ResolvedBlock.Takeaway/Subject`，`draft.go` 的 `Impact/Recommendations/Takeaways`，`from_report.go` 的 `ReportPage` 事件口径字段）。实现者只填逻辑。

## 本 PR 只做

1. 解析时填 `Source.Meta`（数据源、查询、时间窗、步长、样本数、取数时间）；查询与正文同样遮蔽；无权看某块的人在附录里也拿不到它的查询（按现有 min_role 过滤）。
2. 图表数据带 `window`（`ChartWindow`）、`series[].step_ms`、`series[].role`、`annotations[]`（来自事件时间线与重启记录）。数据结构在现有图表 data 上新增可选字段。
3. `ResolvedHeader` 的 `impact`、`recommendations`、`period`、`report_no`、`generated_by`、`confirmed_by/at`、`classification`；`ResolvedBlock.takeaway`（模型写的优先，缺省按规则生成一句断言式图题）与 `subject`。
4. 发布工具 `Draft` 接收 `impact`、`recommendations`、`takeaways`；`points` 每条限 80 字。工具说明与校验同步。
5. `FromReport` 改口径：标题用 `Headline`（不再是告警规则名）；KPI 换事件口径（时长、峰值与阈值、受影响服务数）；新增 `actions` 块（建议操作）与 `process` 块（依据、缺口、核验、用时）；保持既有块键 `conclusion / metrics / candidates / timeline / topology / verification / evidence / gaps` 稳定；去掉结论 196 字截断。调查侧把现有数据（建议操作、时间窗、确认人）填进 `ReportPage`。
6. `table.values.awaiting_review` 等状态值三语文案（前端 locales，只补键）。

## 明确不做

- 不改调查提交协议与提示词（那是 PR-F），不跑调查评测。
- 不改前端渲染（PR-C/D/E）；不改模板结构；不加迁移、不加依赖。
- 旧快照必须照常渲染：所有新字段可选。

## 必测

旧快照反序列化与渲染不变；`Source.Meta` 遮蔽与权限过滤；调查报告标题为结论、KPI 为事件口径、有 actions 与 process 块、结论不截断；`takeaway` 缺省规则；`templates_test.go`、`document_test.go` 更新。依赖数据库的用例缺 `PICUS_TEST_DATABASE_URL` 时跳过并说明。

## 体量参考

生产代码约 500 行以内。超出先停下说明。
