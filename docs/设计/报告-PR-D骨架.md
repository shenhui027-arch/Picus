# 报告 PR-D 骨架：16:9 演示版重做

依据[报告体系重设计](报告体系重设计.md) §3.6（slide-16x9 图表主题）、§6.3（16:9 演示版）、§8.1 PR-D、§8.3 截图清单 13–16。输入是 PR-C 的文档模型 `ReportDoc`（`reportDoc.ts`），不再从快照积木直接装箱。

## 骨架（签名与导出类型不改）

- `web/src/pages/reports/reportDeck.ts`：`Deck`、`DeckPage`、`buildDeck`、常量。
- `web/src/pages/reports/ReportDeckView.tsx`：1280×720 固定页渲染。

## 本 PR 只做

1. 实现 `buildDeck`：封面 / 摘要 / 议程（≥8 页时）/ 图文 / 表格 / 附录六种版式；逐章节出页，一页一个论点，内容块 ≤ 2；页标题取章节断言或图的 takeaway；表格 ≤ 8 行，其余注明「完整列表见附录」。
2. 实现 `ReportDeckView`，打印每页一张（`@page` 横向 16:9）；`ReportExportDocument.tsx` 与 `exportHtml.tsx` 的演示分支改用它。
3. 删除 `paginateSlides.ts` 的按宽度装箱逻辑、`SlideCoverPreview`、`coverPreviewChartSize`、`coverPreviewKey`、`slideChartSize` 及其引用与测试。
4. 页脚只留报告编号、页码、未确认时的「AI 生成，待人工确认」；来源写在每张图下。
5. 文案只改 zh-CN、en。

## 明确不做

- 不改 A4 文档版与看板；不改后端；不加依赖；不做 Word（PR-G）。

## 验收

单测：每页内容块 ≤ 2；无拼接式页标题；表格页 ≤ 8 行且不拆页；≥ 8 页插议程；封面不含 KPI 与结论卡。截图清单 13–16 在测试环境验收。
