---
name: nacos-troubleshooting
description: "Nacos 注册失败、服务发现缺实例、客户端频繁重连或集群反复选主时，按 namespace、group、service 核对实例的 healthy、enabled 和保护阈值，并检查模块就绪、Raft leader、term、gRPC 连接与订阅。Eureka 租约续约和自我保护选 eureka-troubleshooting。"
compatibility: "nacos >=1.4 <1.5 || >=2.4 <2.5 || >=3.0 <3.1"
metadata:
  category: "中间件"
  description.en: "When Nacos registrations fail, discovery misses instances, clients reconnect repeatedly, or Raft leader elections flap, inspect instance healthy, enabled, and protection thresholds by namespace/group/service alongside module readiness, Raft leader/term, gRPC connections, and subscriptions. Use eureka-troubleshooting for Eureka."
  description.zh-TW: "Nacos 註冊失敗、服務發現缺執行個體、用戶端頻繁重連或叢集反覆選主時，按 namespace、group、service 核對執行個體的 healthy、enabled 和保護門檻，並檢查模組就緒、Raft leader、term、gRPC 連線與訂閱。Eureka 租約續約和自我保護選 eureka-troubleshooting。"
  title: "Nacos 故障排查"
  title.zh-TW: "Nacos 故障排查"
  title.en: "Nacos troubleshooting"
  picus-tools: "get_metric_capabilities query_promql log_overview log_samples get_topology query_devices get_restarts"
---

## 适用场景

服务发现缺实例、注册异常或客户端频繁重连时，先确认命名空间、服务和受影响的 Nacos 节点。

## 步骤

1. 用 `nacos.server_state` 核对版本和模式。实例整体不可用时查 `nacos.liveness` 和 `nacos.readiness`。服务发现异常时先核对目标命名空间和分组，用 `nacos.namespaces`、`nacos.services` 确认对象。
2. 用 `nacos.instances` 核对健康、启用、权重与地址。旧版实例多时用 `nacos.catalog_instances` 分页。用 `nacos.service_detail` 和 `nacos.switches` 核对保护阈值、健康检查类型和开关。
3. 用 `nacos.cluster_nodes` 对比节点失败次数与 Raft leader、term，用 `nacos.naming_metrics` 看注册规模。2.4 和 3.0 的连接异常用 `nacos.connections`、`nacos.clients` 和 `nacos.subscribers` 核对 gRPC 连接与订阅。1.4 查客户端和服务端日志。

## 自带工具

用 `run_skill_tool` 执行操作，用已确认的服务名、分组和命名空间核对实例。同类连接有多个时指定 `connection`。用 `nacos_get` 查询白名单里的路径和参数。开启认证时由 Edge 发送预先登记的 `accessToken` 请求头。

## 版本差异

- 1.4、2.4 多用 `/nacos/v1`，2.4 的本节点与 gRPC 诊断部分使用 `/nacos/v2`。3.0 改用 `/nacos/v3/admin`，旧管理路径可能返回 410。
- 公共命名空间旧版 ID 为空，3.0 为 `public`。不存在的服务旧版可能返回空 `hosts`，3.0 的实例接口返回 404。
- `nacos.naming_metrics` 固定带 `onlyStatus=false`。3.0 的实测响应没有 CPU、load 和内存字段。3.0 用 `nacos.readiness` 核对就绪。`nacos.actuator_health` 覆盖 1.4、2.4，`nacos.node_health` 仅覆盖 2.4。

## 判断依据

- `enabled=false` 表示实例已停用，用变更记录核实原因。健康比例低于保护阈值时，客户端仍可能收到不健康实例。订阅数为零时先确认客户端实际订阅方式。
- 节点短暂 `SUSPICIOUS` 时结合失败次数、心跳和任期变化判断。403 时核对令牌有效期和 naming 读权限。HTTP 存活正常时，仍需核对模块就绪与实例状态。
- 目标服务在所查节点均有符合预期的健康实例，客户端未见续订或重连异常时，只记录该命名空间和服务未见注册故障。

## 需要人来做的后续

由人更新过期令牌、核对租户读权限和健康检查配置。重平衡、变更实例状态或调整保护阈值前走审批。

## 参考

- [Nacos 管理 API](https://nacos.io/en/docs/latest/manual/admin/ops-api/)
