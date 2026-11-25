# 拓扑组件图 PR-B 骨架

依据[拓扑三视图重设计](拓扑三视图重设计.md) §1.4（B3 单元、B4 系统推导、B5 角色、B6 边语义、B9 层级进目录）、§5.3 接口与 §6.2 PR-B 验收标准。编排者已写好类型、常量、路由与函数签名，实现者只填 `TODO(codex)`。

## 本 PR 只做

1. `server/internal/topology/topomap.go`：填 `mapHandler`、`buildMap`（按注释的 6 步拆成独立函数并各自有测试）。
2. `server/internal/topology/units.go`：填 `buildUnits`，只用目录 `cluster` 声明的硬证据（replication / membership / peer_port；vip 本 PR 不做）。
3. 组件目录：为 `catalog/components/*/component.yaml` 补 `tier`、`abbr`、`cluster`（只写确有把握的族；数据库类 tier: data，代理 access，监控与采集 observability，其余 middleware；ClickHouse、StarRocks、Doris 等分析库归 data）。`catalog.go` 的 `Merge` 处理三个新字段（现场覆盖规则与 `icon` 一致）。目录说明文档同步。
4. 节点输出补 `role`（`http.go` 的 `nodeView`：entry 来自 `AttrEntry`，gateway 来自代理族）。

## 明确不做

- 不删 `/topology/architecture`（PR-D 与前端重写一起删）。
- 不改前端；不改布局；不做中间件健康（PR-F）、VIP（B12）、业务路径（B13）。
- 不落库：系统改名的写接口放 PR-C。
- 不加依赖；不改迁移。

## 必测（§6.2 PR-B）

两套互不相连的 PostgreSQL 是两个单元；Redis 主从加哨兵是一个单元且 topology 为 primary_replica；没有应用节点时推导出两个系统（入口不同的两条调用链），被两个系统共用的中间件 system_ids 为空、role 为 shared；入口 role；消息边方向（生产者 → 主题 → 消费者的数据流）；有环时 depth 稳定；exporter 进程 tier 为 observability；输出顺序确定（同一输入同一输出）。依赖数据库的用例在缺 `PICUS_TEST_DATABASE_URL` 时跳过并说明。

## 体量参考

生产代码约 600 行以内（不含目录 yaml 与测试）。超出先停下说明。
