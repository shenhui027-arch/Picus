---
name: loki-troubleshooting
description: "Loki 日志写入被拒、按租户或标签查不到日志、查询变慢或模块未就绪时，核对 distributor、ingester、ring 心跳、索引标签与 index_stats，结合拒写计数、对象存储和模块日志确定故障环节。应用本身打印量激增时选 log-surge。"
compatibility: "loki >=2.9 <4"
metadata:
  category: "可观测性"
  description.en: "When Loki rejects log writes, misses logs by tenant or label, slows down queries, or reports unready components, check distributor, ingester, ring heartbeats, index labels, index_stats, rejected counts, object storage, and component logs. Use log-surge for app log spikes."
  description.zh-TW: "Loki 日誌寫入遭拒、按租戶或標籤查不到日誌、查詢變慢或模組未就緒時，核對 distributor、ingester、ring 心跳、索引標籤與 index_stats，結合拒寫計數、物件儲存和模組日誌確定故障環節。應用本身印出量激增時選 log-surge。"
  title: "Loki 故障排查"
  title.zh-TW: "Loki 故障排查"
  title.en: "Loki troubleshooting"
  picus-tools: "get_metric_capabilities query_promql log_overview log_samples get_topology query_devices get_restarts"
---

## 适用场景

日志索引异常、模块不可用、环成员异常或查询请求延迟升高时，先确认故障实例和时间窗，再用自带工具核对模块、环成员、索引或对象存储。

## 步骤

1. 确认部署了哪个模块和登记地址，用 `loki.buildinfo` 和 `loki.services` 核对版本及模块状态。
2. 用 `loki.ready` 和对应模块的 `loki.ring` 核对节点状态、心跳和启动阶段。
3. 写入缺失先查目标租户的拒写计数及 distributor、ingester 日志。查询为空时，用 `loki.labels` 核对租户和流标签，再用 `loki.index_stats` 查看有限时间窗的索引估算。Loki 3.x 可用 `loki.index_volume` 查流量分布。

## 用操作核对

- `loki.ready`。核对 Loki 是否已就绪；ingester 启动后短时 503 需要结合启动窗口。
- `loki.buildinfo`。查看版本和构建信息，核对索引与环的接口差异。
- `loki.services`。核对当前实例实际启动的模块，Failed 时查对应模块日志。
- `loki.config`。查看遮蔽后的存储、模块和限额配置，用于核对启动参数。
- `loki.ring`（`ring=ingester`）。ingester 使用 `/ring`。其他环按部署角色提供，单体实例可能没有 ruler 或 indexgateway 的环。对应路由返回 404 时，先确认本进程是否提供该角色的环。
- ruler 返回 `Ruler running with shards disabled` 时，表示 ruler 在运行且未启用分片，因此没有成员环可看。
- `loki.labels`。核对可发现的索引标签名称；先确认租户和索引时间范围。
- `loki.index_stats`（`query=<流选择器>, start=900, end=0`）。用流选择器和固定相对窗口估算流、块、条目和字节量；未落盘数据可能不在统计中。
- `loki.index_volume`（`query=<流选择器>, start=900, end=0, limit=50`）。按标签组合估算指定流选择器的索引字节，定位高流量的日志流。
- `loki.rules`。核对规则组是否已加载。404 时核对 ruler 和规则 API 是否启用。400 且提示无法读取规则目录时，检查本地存储的租户目录是否存在并可读。

## 自带工具

使用 `run_skill_tool` 选择有登记地址的 Edge。同类连接有多个时指定 `connection`。用 `load_skill` 返回的调用名填写 `tool`。
遇到端点或版本差异时用 `loki_get` 选择白名单内的只读请求，按结果中的版本和错误记录证据缺口。

## 版本差异

| 版本 | 差异 |
|---|---|
| 2.9 | 索引流量接口不在目录覆盖范围，用 `loki.index_stats` 核对流、块和字节。积压在 ingester 的未落盘数据不在估算内。 |
| 3.x | 用 `/config` 读取设置，`mode=diff` 在 3.4.2 可返回 500。索引流量接口取决于存储和功能设置。 |

## 判断依据

- 模块 Failed 与同一实例的失败日志对应后，再归因于启动依赖。ingester 刚启动的短时 503 结合就绪延迟理解。
- 在实际承载该模块的实例看环。暂时缺席或不同实例看到不同成员时核对心跳和复制状态。
- 索引统计近似且有时间范围。多租户响应缺少 `X-Scope-OrgID` 时，先记录证据缺口。
- 所查写入或查询模块就绪、目标租户在窗口内的请求和错误指标稳定时，只记录对应路径未见异常。

## 需要人来做的后续

由人核对租户头、对象存储权限和索引配置。遗忘成员、flush、shutdown 或删除日志需审批。

## 参考

- [Loki 官方资料](https://grafana.com/docs/loki/latest/reference/loki-http-api/)
