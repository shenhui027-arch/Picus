---
name: eureka-troubleshooting
description: "Eureka 注册表缺实例、客户端拿到已下线实例、租约续约超时或不同 peer 结果不一致时，按应用和 VIP 比较注册记录、delta、最后续约时间和 peer 复制。核对续约阈值、上一分钟续约数和租约剔除开关，识别 self-preservation。Nacos 命名空间或订阅异常选 nacos-troubleshooting。"
compatibility: "eureka >=1.10 <1.11 || >=2.0 <2.1"
metadata:
  category: "中间件"
  description.en: "When Eureka misses instances, serves stale deregistered endpoints, times out lease renewals, or disagrees across peers, compare registry apps/VIP, deltas, last renewals, peer replication, renewal thresholds, and self-preservation state. Use nacos-troubleshooting for Nacos issues."
  description.zh-TW: "Eureka 註冊表缺執行個體、用戶端拿到已下線執行個體、租約續約逾時或不同 peer 結果不一致時，按應用和 VIP 比較註冊記錄、delta、最後續約時間和 peer 複寫。核對續約門檻、上一分鐘續約數和租約剔除開關，識別 self-preservation。Nacos 命名空間或訂閱異常選 nacos-troubleshooting。"
  title: "Eureka 故障排查"
  title.zh-TW: "Eureka 故障排查"
  title.en: "Eureka troubleshooting"
  picus-tools: "get_metric_capabilities query_promql log_overview log_samples get_topology query_devices get_restarts"
---

## 适用场景

服务发现找不到后端、实例续约超时或 peer 数据不一致时，先确认注册节点、应用、VIP 和故障时间。

## 步骤

1. 用 `eureka.health` 看 Spring 应用状态，用 `eureka.status` 核对运行时长及 peer。注册表较大时首选 `eureka.app`，填大写应用名。看全局分布时用 `eureka.apps` 的 `apps__hashcode`。
2. 用 `eureka.instance` 对照最后续约时间与租约时长，用 `eureka.delta` 查近期变更。客户端按 VIP 路由时，用 `eureka.vip` 填小写名称，安全 VIP 选 `kind=svips`。
3. 用 `eureka.dashboard` 查租约剔除开关、续约阈值和上一分钟续约数。部署暴露 actuator 指标时，用 `eureka.metrics` 查 JVM、CPU 和 HTTP 指标。接口未暴露时用已有指标和日志补证。

## 自带工具

用 `run_skill_tool` 在登记连接执行操作，查询目标应用时，将实际注册名转成大写。用 `eureka_get` 查询白名单内的路径。路由 `/` 只返回仪表盘的三个租约字段。

## 版本差异

- 注册表请求使用 JSON。1.10 的 `/eureka/status` 使用 JSON，2.0 请求 JSON 会返回 500，Edge 改用 XML 并提取诊断字段。探测只识别版本线。
- 应用不存在时，1.10 可能是空 404，2.0 可能有 Spring 错误正文。actuator 字段取决于部署的暴露和授权配置。

## 判断依据

- 上一分钟续约数持续低于阈值、租约剔除关闭且超过启动预热期时，考虑自我保护。列表里的实例也要对照最后续约时间。
- `OUT_OF_SERVICE` 常是人工摘流。`DOWN` 要核对客户端健康检查。delta 只覆盖约三分钟，空结果也可能是变更已过窗口。
- peer 断线后可用列表会滞后。比对各节点的应用和实例，再核对复制错误。
- 各注册节点的目标应用视图一致且租约在持续续约时，只记录已查节点在窗口内未见注册分歧。

## 需要人来做的后续

由人核对客户端续约、peer 复制和缓存刷新。修改自我保护、摘除实例或改变注册配置前走审批。

## 参考

- [Eureka 自我保护模式](https://github.com/Netflix/eureka/wiki/Server-Self-Preservation-Mode)
