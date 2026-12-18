---
name: tempo-troubleshooting
description: "Tempo 2.x 查不到 trace、搜索端点不可用、租户写入被限或 ingester ring 异常时，核对读写模块、echo、search_tags、租户 overrides 和对象存储日志，区分查询范围、采样丢弃、写入限额与存储读取。Collector 的接收或发送队列告警选 otel-collector-troubleshooting。"
compatibility: "tempo >=2.3 <3"
metadata:
  category: "可观测性"
  description.en: "When Tempo 2.x cannot find traces, search endpoints fail, tenant writes are throttled, or the ingester ring degrades, inspect read/write components, echo, search_tags, tenant overrides, and object storage logs to distinguish query window, sampling drops, ingestion limits, and storage reads. Use otel-collector-troubleshooting for Collector queues."
  description.zh-TW: "Tempo 2.x 查不到 trace、搜尋端點不可用、租戶寫入被限或 ingester ring 異常時，核對讀寫模組、echo、search_tags、租戶 overrides 和物件儲存日誌，區分查詢範圍、取樣丟棄、寫入限額與儲存讀取。Collector 的接收或發送佇列告警選 otel-collector-troubleshooting。"
  title: "Tempo 故障排查"
  title.zh-TW: "Tempo 故障排查"
  title.en: "Tempo troubleshooting"
  picus-tools: "get_metric_capabilities query_promql log_overview log_samples get_topology query_devices get_restarts"
---

## 适用场景

Tempo 查询不可用、模块启动失败、成员环异常或租户写入到限时，先确认故障实例和时间窗，再用自带工具核对读写模块、环成员、对象存储或租户覆盖。

## 步骤

1. 用 `tempo.buildinfo` 和 `tempo.ready` 确认版本及就绪。
2. 对各实例用 `tempo.services` 和 `tempo.endpoints` 核对角色，再选择相关 `tempo.ring`。
3. 用 `tempo.config` 核对存储，2.7 起可结合 `tempo.overrides` 检查租户限额。查不到链路时，用 `tempo.echo` 区分查询端点不可达，再用 `tempo.search_tags` 核对租户和标签范围。对照接收端丢弃、采样策略和对象存储读取日志判断缺在哪一段。

## 用操作核对

- `tempo.ready`。核对 Tempo 实例是否已就绪，结合模块状态定位阻塞。
- `tempo.buildinfo`。查看 Tempo 的版本与启动构建信息，核对环与搜索元数据的兼容范围。
- `tempo.services`。查看已加载模块及其状态，Failed 时对照启动或运行日志。
- `tempo.endpoints`。确认当前进程注册的接口，用于定位查询组件和数据写入组件。
- `tempo.config`。查看遮蔽后的存储、接收和组件配置，定位启动及连接配置偏差。
- `tempo.overrides`。2.7 起可查看生效的租户覆盖与限额，结合拒写和队列等指标判断。
- `tempo.ring`（`ring=ingester`）。按组件核对节点状态与心跳。单体实例可能未启用 metrics-generator 等角色，对应路由返回 404 时先核对模块列表。
- `tempo.echo`。确认查询服务可达；成功只证明 echo 路由可用。
- `tempo.search_tags`。检查可见的标签名称与作用域，用于核对元数据索引和查询范围。

## 自带工具

使用 `run_skill_tool` 选择有登记地址的 Edge。同类连接有多个时指定 `connection`。用 `load_skill` 返回的调用名填写 `tool`。
遇到端点或版本差异时用 `tempo_get` 选择白名单内的只读请求，按结果中的版本和错误记录证据缺口。

## 版本差异

| 版本 | 差异 |
|---|---|
| 2.3–2.6 | 目录不调用 `/status/overrides`，2.3.1 实测关闭连接并返回 EOF。用生效配置和拒写指标核对限额。 |
| 2.7–2.x | 构建信息用 JSON version 字段。模块分配仍取决于部署方式。 |
| 3.x | live-store 与分区环超出本技能覆盖。 |

## 判断依据

- 模块 Failed 是当前实例的直接证据，相关组件缺失时先确认此实例所属角色。
- 查不到标签名称还需核对索引、租户和范围。echo 成功只证实查询端点可达。
- 持续 compaction 失败或块清单增长要结合对象存储错误和对应实例模块状态。
- 目标读写模块就绪，租户请求有覆盖且未见新增错误或拒写时，只记录对应读写路径在窗口内未见异常。

## 需要人来做的后续

由人核对租户权限、对象存储以及块列表日志。关闭或刷新组件和查询业务 trace 走原有审批。

## 参考

- [Tempo 官方资料](https://grafana.com/docs/tempo/latest/api_docs/)
