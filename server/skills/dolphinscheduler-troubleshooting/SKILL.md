---
name: dolphinscheduler-troubleshooting
description: "DolphinScheduler 工作流失败、任务迟迟不派发、Worker 失联或告警不发送时，按项目和 Worker Group 核对 Master、Worker 心跳及过载状态，对照 queue count、任务与命令状态、Hikari pending 和元数据库健康。调度正常但告警滞留时查待发告警及 Alert Server 注册。"
compatibility: "dolphinscheduler >=3.1 <3.4"
metadata:
  category: "中间件"
  description.en: "When DolphinScheduler workflows fail, tasks wait undispatched, Workers go offline, or alerts fail to send, inspect Master/Worker heartbeats and overload by project and Worker Group alongside queue counts, task/command state, Hikari pending, metadata DB health, and pending alert records."
  description.zh-TW: "DolphinScheduler 工作流失敗、任務遲遲不派發、Worker 失聯或告警不發送時，按專案和 Worker Group 核對 Master、Worker 心跳及過載狀態，對照 queue count、任務與指令狀態、Hikari pending 和元資料庫健康。排程正常但告警滯留時查待發告警及 Alert Server 註冊。"
  title: "DolphinScheduler 故障排查"
  title.zh-TW: "DolphinScheduler 故障排查"
  title.en: "DolphinScheduler troubleshooting"
  picus-tools: "get_metric_capabilities query_promql log_overview log_samples get_topology query_devices get_restarts"
---

## 适用场景

任务排队、工作流失败、节点失联或告警发送异常时，先确认 API 节点、可见项目、Worker 分组和故障时间。

## 步骤

1. 实例不可用时先用 `dolphinscheduler.health`、`dolphinscheduler.monitor_databases` 查元数据库与调度组件。排队时先看第 2 步，再用 `dolphinscheduler.monitor_masters`、`dolphinscheduler.monitor_workers` 查目标节点的心跳、负载和过载状态。
2. 用 `dolphinscheduler.worker_groups` 核对目标分组地址，用 `dolphinscheduler.queue_count`、`dolphinscheduler.command_state_count` 查排队和命令错误，再用 `dolphinscheduler.task_state_count`、`dolphinscheduler.workflow_state_count` 查看故障时间内的状态分布。
3. 用 `dolphinscheduler.metric` 或 `dolphinscheduler.prometheus_subset` 查连接池、调度过载和待发告警。告警异常时在 3.2、3.3 用 `dolphinscheduler.monitor_alert_servers` 查告警服务注册。

## 自带工具

用 `run_skill_tool` 选择操作，存在多条同类连接时指定 `connection`。用 `dolphinscheduler_get` 调白名单接口。登记普通用户访问令牌，Edge 使用 `token` 请求头。

## 版本差异

- 3.1 使用 `/monitor/masters`、`/monitor/workers`，心跳在 `resInfo`。3.2 起节点类型大写。3.3 改为 `heartBeatInfo` 和 `workflow-state-count`。
- 版本根据健康和分析接口的形状判断。HTTP 200 中的业务错误按失败处理。API 返回前端 HTML 时，核对路径、版本与部署前缀。
- 指标可能在首次事件发生后才注册。任务运行数缺失时，用队列和状态计数核对，缺失的指标记为未知。

## 判断依据

- 分组无地址或心跳过期时，用排队增量确认是否无法分配。空闲 Worker 可能属于其他分组。
- Hikari 的 pending 持续大于零且 active 接近 max，支持连接池耗尽判断。H2 的 maxConnections 为 0 时无法用它估算连接余量。
- 状态统计限当前用户可见项目与所选时间窗。日期使用服务端本地时间。API 健康与调度积压可同时存在。
- 目标 Worker 分组有新鲜心跳、队列能消化且可见项目无新增失败时，只记录当前可见范围未见调度积压。

## 需要人来做的后续

由人核对租户授权、分组绑定、任务日志和告警通道。补数、重跑、重启或更改调度配置前走审批。

## 参考

- [DolphinScheduler 监控](https://dolphinscheduler.apache.org/en-us/docs/latest/user_doc/guide/monitor.html)
