---
name: prometheus-troubleshooting
description: "Prometheus 抓取失败、目标消失、规则评估报错或 TSDB、WAL 异常时，查 targets、scrape pool、lastError、rules、活跃时序和 walreplay。告警未生成或 Prometheus 未发现接收端时查 firing 与 activeAlertmanagers。Alertmanager 已收到告警但未送达接收器时，选 alertmanager-troubleshooting。"
compatibility: "prometheus >=2.45 <4"
metadata:
  category: "可观测性"
  description.en: "When Prometheus scrape jobs fail, targets vanish, rules fail to evaluate, or TSDB/WAL degrades, inspect targets, scrape pools, lastError, rules, active series, walreplay, firing alerts, and activeAlertmanagers. Use alertmanager-troubleshooting when Alertmanager received alerts without delivering notifications."
  description.zh-TW: "Prometheus 抓取失敗、目標消失、規則評估報錯或 TSDB、WAL 異常時，查 targets、scrape pool、lastError、rules、活躍時序和 walreplay。告警未產生或 Prometheus 未發現接收端時查 firing 與 activeAlertmanagers。Alertmanager 已收到告警但未送達接收器時，選 alertmanager-troubleshooting。"
  title: "Prometheus 故障排查"
  title.zh-TW: "Prometheus 故障排查"
  title.en: "Prometheus troubleshooting"
  picus-tools: "get_metric_capabilities query_promql log_overview log_samples get_topology query_devices get_restarts"
---

## 适用场景

抓取失败、告警未投递、规则计算失败、TSDB 或 WAL 异常时，先确认故障实例和时间窗，再用自带工具核对抓取目标、规则评估、通知投递或本地存储。

## 步骤

1. 先用 `get_topology` 和 `query_devices` 确认实例、定时采样窗口和登记连接。
2. 抓取、规则、通知或存储异常分别先查 `prometheus.targets`、`prometheus.rules`、`prometheus.alertmanagers` 或 `prometheus.tsdb_status`。
3. 怀疑重载或升级时，再用 `prometheus.runtime_info`、`prometheus.build_info` 和 `prometheus.flags` 对照生效配置、版本和日志。

## 用操作核对

- `prometheus.targets`（`state=active, scrape_pool=<可选抓取池>`）。比较 health、lastError 和 lastScrapeDuration，定位抓取失败或变慢的目标；dropped 受保留设置限制。
- `prometheus.rules`（`type=<可选值>`）。按告警或记录规则查 health、lastError 和 evaluationTime；单次执行慢要与后续采样比较。
- `prometheus.alerts`。核对告警当前处于 pending 或 firing；空列表无法说明历史上没有触发。
- `prometheus.alertmanagers`。检查 activeAlertmanagers 与发现结果；活跃目标为空时核对服务发现和连接。
- `prometheus.runtime_info`。核对启动时间、最近配置加载状态和协程数量，结合重启及加载日志判断。
- `prometheus.build_info`。返回二进制版本及构建信息，用于解释字段和 PromQL 语义差异。
- `prometheus.flags`。核对保留期、查询和抓取相关启动参数，区分配置文件和启动参数的作用。
- `prometheus.config`。查看遮蔽后的生效配置，核对抓取配置及目标发现；与期望配置结合确认重载。
- `prometheus.tsdb_status`。核对头块样本范围、活跃时序与标签基数，判断是否存在高基数压力。
- `prometheus.walreplay`。核对启动时 WAL 重放所处阶段及段号进度；阶段推进时暂时未就绪属于预期。
- `prometheus.scrape_pools`。Prometheus 3.x 可列出已启用的抓取池，结合 targets 区分池缺失和有池无目标。
- `prometheus.query`（`query=<PromQL>, limit=50`）。执行限定 5 秒和结果条数的即时表达式；用已发现的实例和指标缩小范围。

## 自带工具

使用 `run_skill_tool` 选择有登记地址的 Edge。同类连接有多个时指定 `connection`。用 `load_skill` 返回的调用名填写 `tool`。
遇到端点或版本差异时用 `prometheus_get` 选择白名单内的只读请求，按结果中的版本和错误记录证据缺口。

## 版本差异

| 版本 | 差异 |
|---|---|
| 2.45–2.x | 规则查询使用 type，WAL 还在重放时组件可能尚未就绪。 |
| 3.x | 严格校验抓取内容类型，且不补默认端口。直方图 le 和摘要 quantile 数值标签规范化，区间选择器左开右闭；旧标签查不到时先核对写法。 |

## 判断依据

- 抓取异常看同一目标的 lastError、health 和 lastScrapeDuration，再对比目标发现和抓取池。
- 配置加载失败或计算错误需要与最近加载和评估日志对应。通知缺失时先核对 activeAlertmanagers 和发送指标。
- `/-/healthy` 只反映进程存活，就绪用 `/-/ready` 核对。空即时结果还需核对标签和查询时间。
- 目标抓取持续成功、规则评估正常且所查通知链无新增失败时，只记录对应抓取、规则或通知范围未见异常。

## 需要人来做的后续

核对目标响应类型、抓取协议与端口，检查存储告警和压缩失败日志。配置重载、退出、数据删除和写入由人确认并走审批。

## 参考

- [Prometheus 官方资料](https://prometheus.io/docs/prometheus/latest/querying/api/)
