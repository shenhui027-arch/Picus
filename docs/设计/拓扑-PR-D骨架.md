# 拓扑 PR-D 骨架：架构视图重写与导出

依据[拓扑三视图重设计](拓扑三视图重设计.md) §4（视觉语言）、§5.5（架构）、§6.2 PR-D 验收。数据只读 `/topology/map`（PR-B），布局复用 `map/layoutLayered.ts`（PR-C），视觉基元复用 `ComponentBadge`、`visual.ts`。

## 骨架（签名与导出类型不改）

- `web/src/pages/topology/map/archModel.ts`：`ArchModel`、`buildArchModel`、`rowOf`、`layoutArch`。
- `web/src/pages/topology/map/ArchView.tsx`：`ArchSvg`（屏幕与导出共用的唯一渲染器）、`ArchView`。
- `web/src/pages/topology/map/archExport.ts`：`archToSvg`、`archToPng`、`archToDrawio`、`archExportPages`。

## 本 PR 只做

1. 填实现：应用层按系统成框折叠为成员芯片，对外线从框边出发、按目标聚合；中间件与数据按逻辑单元；可观测与基础设施为底部窄带不连线；TB 方向固定层序；交叉最小化使相关块上下对齐；圆角正交走线、不穿卡片；内容居中，层带只铺到内容宽度。
2. 交互：悬停芯片或单元高亮相关对外线（只改不透明度）、悬停主机带高亮其承载组件、单击选中走现有节点面板、双击系统框展开/折叠、状态开关、导出按钮打开导出面板。
3. 导出面板：格式 SVG / PNG / draw.io，主题浅/深，比例 16:9 / 4:3 / 按内容，是否带状态、展开成员、协议标签；成品带标题、范围、图例、数据时间、来源。
4. `TopologyPage.tsx` 的架构视图改用 `ArchView`；删除旧 `web/src/pages/topology/arch/` 目录及其引用。
5. 文案只改 zh-CN、en。

## 明确不做

- 不改后端（删除 `/topology/architecture` 接口由校验阶段另行处理）；不改链路、部署视图；不加依赖（PNG 用浏览器 canvas）。

## 验收

§6.2 PR-D：屏幕与导出同一布局对象；SVG 无外部引用、文字是文字；draw.io 是合法 XML、父子与端点正确；折叠时聚合数正确。截图 1–6 在测试环境验收。
