---
name: alertmanager-troubleshooting
description: "Alertmanager 已收到告警但通知未送达、接收器不符，或告警被静默、抑制时，查 alert groups、receiver、silence matcher 和通知失败计数 alertmanager_notifications_failed_total，核对路由与集群成员配置。规则未触发或 Prometheus 未发现接收端时，选 prometheus-troubleshooting。"
compatibility: "alertmanager >=0.25 <1"
metadata:
  category: "可观测性"
  description.en: "When Alertmanager receives alerts without delivering notifications, routes to the wrong receiver, or silences or inhibits alerts, inspect alert groups, receivers, silence matchers, alertmanager_notifications_failed_total, and cluster peers. Use prometheus-troubleshooting if rules do not fire."
  description.zh-TW: "Alertmanager 已收到告警但通知未送達、接收器不符，或告警被靜默、抑制時，查 alert groups、receiver、silence matcher 和通知失敗計數 alertmanager_notifications_failed_total，核對路由與叢集成員設定。規則未觸發或 Prometheus 未發現接收端時，選 prometheus-troubleshooting。"
  title: "Alertmanager 故障排查"
  title.zh-TW: "Alertmanager 故障排查"
  title.en: "Alertmanager troubleshooting"
  picus-tools: "get_metric_capabilities query_promql log_overview log_samples get_topology query_devices get_restarts"
---

## 适用场景

通知发送失败、告警被静默或抑制、集群成员与配置不一致时，先确认故障实例和时间窗，再用自带工具核对集群成员、路由、静默或外部投递。

## 步骤

1. 确认 Prometheus 可见的 Alertmanager 和故障实例。
2. 用 `alertmanager.ready`、`alertmanager.status` 核对就绪、成员和生效配置。
3. 漏通知先用 `alertmanager.alerts` 和 `alertmanager.alert_groups` 核对状态和接收器。被静默时查 `alertmanager.silences`。已匹配路由但未送达时，用通知失败计数增量和接收端日志核对。

## 用操作核对

- `alertmanager.status`。查看对等节点和遮蔽后的生效配置，核对成员不一致或重载失败。
- `alertmanager.receivers`。确认接收器名称是否存在，投递成败需结合通知计数和日志。
- `alertmanager.alerts`（`active=<可选值>, silenced=<可选值>, inhibited=<可选值>`）。按 active、silenced、inhibited 切换读取范围，核对告警为何没有进入通知。
- `alertmanager.alert_groups`。核对实际分组、接收器和通知路由；部分告警可被静默或抑制。
- `alertmanager.silences`（`state=<可选值>`）。按需筛选 active、pending、expired，结合匹配器和时间核对静默原因。
- `alertmanager.ready`。核对实例是否可对外服务，结合集群成员状态判断影响范围。
- `alertmanager.healthy`。核对进程健康端点；成功后仍需核对路由和投递结果。

## 自带工具

使用 `run_skill_tool` 选择有登记地址的 Edge。同类连接有多个时指定 `connection`。用 `load_skill` 返回的调用名填写 `tool`。
遇到端点或版本差异时用 `alertmanager_get` 选择白名单内的只读请求，按结果中的版本和错误记录证据缺口。

## 版本差异

| 版本 | 差异 |
|---|---|
| 0.25–0.26 | 优先使用 API v2。静默状态由 Edge 在结果中筛选。 |
| 0.27 及之后 | API v1 已移除。Prometheus 3 使用 API v2。 |

## 判断依据

- 成员数量和配置差异在多个节点重复出现时，再判断集群范围。
- 接收器出现在清单只能证明名称存在。发送失败要看 `alertmanager_notifications_failed_total` 的增量和相同时间段的日志。
- 先核对静默有效期以及 matcher 是否覆盖当前告警，再区分静默和抑制规则。
- 就绪且目标告警未被静默或抑制，通知失败计数在窗口内未增加时，只记录该实例和接收器在窗口内未见投递失败。

## 需要人来做的后续

由人核实接收端故障、告警路由和静默归属。新增、删除静默或重载配置由人审批。

## 参考

- [Alertmanager 官方资料](https://prometheus.io/docs/alerting/latest/management_api/)
