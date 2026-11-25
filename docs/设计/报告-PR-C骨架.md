# 报告 PR-C 骨架：报告文档模型与 A4 文档版

依据[报告体系重设计](报告体系重设计.md) §1.6（标准报告 14 项）、§4（报告结构标准）、§6（A4 版式）、§8.1 PR-C、§8.3 清单 7–12。后端字段已由 PR-B 提供（来源元数据、摘要与封面字段、图题、调查口径）。

## 骨架（签名与类型不改）

- `web/src/pages/reports/reportDoc.ts`：`ReportDoc` 及各部分类型、`TEMPLATE_SECTIONS`（章节映射常量，待填）、`buildReportDoc`。
- `web/src/pages/reports/ReportDocumentView.tsx`：A4 文档渲染。

## 本 PR 只做

1. 实现 `buildReportDoc` 与全部预设模板的章节映射（按读者问题排序：现象 → 影响 → 原因与证据 → 已排除 → 建议）；图、表全文连续编号与题注、来源行；附录 A 数据来源与口径（用 `sources[].meta`，查询原样展示已遮蔽内容）、B 证据清单、C 局限与未确认项、D 调查过程。
2. 实现 `ReportDocumentView`；`ReportExportDocument.tsx` 的文档分支改为渲染它，不再套 `PageView`；`print.css` 重写 A4 部分（`@page` 页边框页眉页脚与「第 X / Y 页」，具名封面页，图不跨页、表头逐页重复，无边框版式），旧内核用 position: fixed 兜底无页码。
3. 离线 HTML 改用同一视图，删除暗色离线版；导出菜单改为四项（A4 文档 PDF/打印、16:9 演示、离线 HTML、Word 预留为禁用项或隐藏）；文件名规则 `报告类型-对象-日期`。
4. 导出物中不得出现相对时间、交互按钮、原始枚举值、原始模板键。
5. 文案只改 zh-CN、en。

## 明确不做

- 16:9 演示重做（PR-D）、Word（PR-G）、看板卡片与模板重组（PR-E）、事件复盘（PR-F）。
- 不改后端，不加依赖，不打包字体文件。

## 验收

`buildReportDoc` 单测：章节编号、图表编号连续、附录 A 条目与来源一一对应、无原始枚举与模板键；A4 渲染单测（封面、摘要、页眉页脚类名存在）。截图清单 7–12 待 rc 环境验收。
