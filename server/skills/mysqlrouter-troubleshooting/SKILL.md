---
name: mysqlrouter-troubleshooting
description: "MySQL Router 某监听端口间歇拒绝、路由没有可用后端或切主后仍连旧主时，通过 REST 按端口和协议查 route health、destinations 与 metadata cache，核对 isAlive、refreshFailed、连接上限和 blockedHosts。MySQL 自动切换的检测与恢复记录选 orchestrator-troubleshooting。"
compatibility: "mysqlrouter >=8.0 <10"
metadata:
  category: "数据库"
  description.en: "When a MySQL Router listener port intermittently refuses connections, routes lack healthy backends, or traffic hits an old primary after failover, query route health, destinations, and metadata cache via REST for isAlive, refreshFailed, connection limits, and blockedHosts. Use orchestrator-troubleshooting for failover logs."
  description.zh-TW: "MySQL Router 某監聽連接埠間歇拒絕、路由沒有可用後端或切主後仍連舊主時，透過 REST 按連接埠和協定查 route health、destinations 與 metadata cache，核對 isAlive、refreshFailed、連線上限和 blockedHosts。MySQL 自動切換的偵測與復原記錄選 orchestrator-troubleshooting。"
  title: "MySQL Router 排查"
  title.zh-TW: "MySQL Router 排查"
  title.en: "MySQL Router troubleshooting"
  picus-tools: "get_topology query_promql"
---

## 适用场景

应用无法连接 Router、部分端口间歇失败或切换后仍看到旧主库时，核对登记的 Router REST 地址。

## 步骤

1. 用 `get_topology` 找到受影响的 Router，查 `mysqlrouter.status` 记录版本和启动时间。用 `mysqlrouter.routes` 取路由名，按 `mysqlrouter.route_config` 的监听端口和协议对应应用入口。
2. 用 `mysqlrouter.route_health` 和 `mysqlrouter.route_destinations` 查路由可用性。缓存路由目标为空时，用 `mysqlrouter.metadata_list` 取缓存名，再查 `mysqlrouter.metadata_status` 和 `mysqlrouter.metadata_config`。
3. 用 `mysqlrouter.route_status` 和 `mysqlrouter.routing_status` 核对路由和全局连接上限。有活动连接时，用 `mysqlrouter.route_connections` 看客户端 IP、目标、流量和最近活动。有封禁时查 `mysqlrouter.route_blocked_hosts`。
4. 确认实例暴露连接池 REST 接口后，用 `mysqlrouter.pool_list`、`mysqlrouter.pool_status` 和 `mysqlrouter.pool_config` 核对空闲和暂存连接。9.x 怀疑匹配规则时查 `mysqlrouter.guidelines`。

## 诊断查询与版本差异

- 优先用目录操作。用 `run_skill_tool` 时选择登记的连接，操作名按 `load_skill` 的返回填写。用 `mysqlrouter_get` 补查白名单内的 `/api/20190715/` 路径。封禁清单路径末尾是 blockedHosts，缓存名按元数据清单返回填写。
- 8.0.32 引导时没有读写拆分路由。8.4.10 和 9.5.0 有该路由，池状态增加 stashedServerConnections。
- 8.4.10 和 9.5.0 的 clusterName 可为空。比对 nodes 与路由目标，9.5.0 的成员还带角色和 ClusterSet 字段。路由指南从 9.x 查询。

## 判断依据

- HTTP 500 加 isAlive:false 表示当前没有可用目标。静态路由的目标列表仍可能包含不可达节点。
- refreshFailed 增长且最近失败晚于成功时，核对后端可达性、元数据账号和刷新间隔。REST 可用时也可能有路由故障。
- 活动连接接近路由或全局上限时，核对拒绝时段和客户端来源。连接明细可能被截断，实际连接总数看路由计数。
- 封禁数量升高时，核对握手失败、错误协议的探测和负载均衡器健康检查。一个健康检查源 IP 被封可能影响多条连接。
- 目标路由有健康后端，元数据持续刷新，连接未触顶且无新增拒绝时，只记录该路由在窗口内未见异常。

## 需要人来做的后续

由运维核对客户端账号、健康检查协议、Router 引导和配置。调整路由、清除封禁或重启需经审批。

## 参考

- [MySQL Router REST API](https://dev.mysql.com/doc/mysql-router/8.4/en/mysql-router-rest-api.html)
- [MySQL Router 配置项](https://dev.mysql.com/doc/mysql-router/8.4/en/mysql-router-conf-options.html)
