---
name: nginx-troubleshooting
description: "nginx 连接资源不足、请求积压或长连接复用异常时，查看 stub_status 的连接与请求计数，核对实例与时间窗。"
compatibility: "nginx >=1.20 <2"
metadata:
  category: "网络"
  title: "nginx 故障排查"
  title.zh-TW: "nginx 故障排查"
  title.en: "nginx troubleshooting"
  picus-tools: "get_metric_capabilities query_promql log_overview log_samples get_topology query_devices get_restarts"
---

## 适用场景

先确认上游告警对应的 nginx 实例与时间窗。用 `run_skill_tool` 在登记了该实例的 Edge 上调用 `stub_status`。同类连接有多个时指定 `connection`。诊断可用 `nginx_get`，`path` 写 `/nginx_status`，Edge 读取登记的 location。

- `Active connections` 是当前连接数，`Reading`、`Writing`、`Waiting` 是状态分布。读状态页本身至少占一个 Writing。Waiting 多可由正常的 keepalive 空闲连接造成。
- `accepts` 大于 `handled` 时核对 worker_connections 与 fd 限制，并找错误日志里资源不足的记录。二者相等时还要结合上游超时、日志和历史采样。
- `accepts`、`handled`、`requests` 自启动累计。算速率或平均每连接请求数时，用两个采样间的增量。增长为负时核对是否发生进程重启。

## 步骤

1. 确认故障节点和状态页登记路径，用 `nginx.stub_status` 看当前连接。
2. 在故障窗口间隔采样，对比 accepts、handled、requests 的增量。

## 版本差异与失败判断

1.20 与 1.28 的 stub_status 格式相同。版本来自同一次响应的 Server 头。配置 `server_tokens off` 时仍可用状态结果，版本留空。

404 时核对 stub_status 是否启用或登记路径是否准确。403 时核对来源与 allow/deny。401 时核对连接登记的 Basic 认证。配置语法、上游健康与进程 fd 另用运维证据。

## 判断依据

- accepts 与 handled 的增量差持续扩大时，结合错误日志和连接限额判断。
- Waiting 高可能只是长连接空闲。stub_status 没有上游延迟或错误码，需要相应指标或日志佐证。

## 需要人来做的后续

由人核对状态页的访问控制、代理配置和连接限额。改配置或 reload 前走审批。

## 参考

- [nginx stub_status](https://nginx.org/en/docs/http/ngx_http_stub_status_module.html)与[server_tokens](https://nginx.org/en/docs/http/ngx_http_core_module.html#server_tokens)。
