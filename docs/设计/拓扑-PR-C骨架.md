# 拓扑 PR-C 骨架：视觉语言与链路视图

依据[拓扑三视图重设计](拓扑三视图重设计.md) §4（统一视觉语言）、§5.1–5.2（总体决定、稳定性）、§5.4（链路视图）、§6.2 PR-C 验收。数据来自已合并的 `GET /api/v1/topology/map`（PR-B）。

## 骨架（编排者已写，签名与类型不改）

- `web/src/pages/topology/map/api.ts`：组件图类型与 `useTopologyMap`。
- `web/src/pages/topology/map/layoutLayered.ts`：分层布局内核（链路与架构共用）。
- `web/src/pages/topology/map/pathMode.ts`：路径模式的选择与路径条。
- `web/src/pages/topology/map/FlowView.tsx`：链路视图入口。

## 本 PR 只做

1. 视觉语言（§4）：在 `topology.css` / `styles.css` 增删 token（删层色 token 与层带色；颜色只给状态与选中；类型用 24px 两字母徽标 `abbr`；三种连线：实线调用、长划线异步、点线仅连接证据；无数据用空心环）。新增卡片与连线基元组件放在 `map/` 下。
2. `layoutLayered`、`selectPath`、`pathCrumbs` 的实现与单测（无重叠、层序正确、同一输入同一输出、增加一个节点时其余节点层内相对顺序不变、路径模式上下游集合正确）。
3. 链路视图 `FlowView`：泳道（每个系统一条）、「用户」起点、入口角标、共享中间件栏、枢纽进线收成角标、未接入托盘（按原因分组）、路径模式与路径条、悬停高亮直接上下游；首屏缩放 0.85～1。`TopologyPage.tsx` 在 `?view=flow`（默认）时渲染它；删除按边数与 localStorage 猜默认视图的逻辑，默认固定为链路，只记住用户手动选的页签。
4. 删除 `ZoomScale` 的反向放大。
5. 文案只改 zh-CN、en。

## 明确不做

- 架构视图重写与导出（PR-D）；部署视图改名与瀑布流（PR-E）；系统地图与蜂窝格（PR-G）；业务路径接真实 Trace（PR-H）。
- 不改后端，不加依赖（dagre 已有），不引入 elkjs。
- 不改分层（部署）视图与架构视图的现有代码，除非为共用基元做最小接线。

## 验收（§6.2 PR-C）

单测见上。截图（1440×900 与 1920×1080，深色）：默认首屏两条泳道完整、每段都连着、缩放不小于 0.85、名称不折行；悬停 checkout；单击 accounting 出路径条；flagd 进线收成角标；未接入托盘按原因分组；无数据与正常可分；刷新 3 轮位置不动；减少动态效果时无位移动画。
