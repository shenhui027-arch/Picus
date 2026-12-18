---
name: nginx-troubleshooting
description: "nginx 出现连接拒绝、连接数异常、502／503／504 或上游超时时，用 stub_status 的 Active、Reading、Writing、Waiting 及 accepts、handled 的增量差核对连接资源与 worker_connections。用错误日志和上游耗时区分连接失败、限流排队或响应超时。HAProxy 的后端探活与队列用 haproxy-troubleshooting。"
compatibility: "nginx >=1.20 <2"
metadata:
  category: "网络"
  description.en: "When nginx refuses connections, reports abnormal connection counts, returns 502/503/504, or hits upstream timeouts, inspect stub_status Active, Reading, Writing, Waiting, accepts, and handled deltas alongside worker_connections, error logs, and upstream latency. Use haproxy-troubleshooting for HAProxy."
  description.zh-TW: "nginx 出現連線拒絕、連線數異常、502／503／504 或上游逾時時，用 stub_status 的 Active、Reading、Writing、Waiting 及 accepts、handled 的增量差核對連線資源與 worker_connections。用錯誤日誌和上游耗時區分連線失敗、限流排隊或回應逾時。HAProxy 的後端探活與佇列用 haproxy-troubleshooting。"
  title: "nginx 故障排查"
  title.zh-TW: "nginx 故障排查"
  title.en: "nginx troubleshooting"
  picus-tools: "get_metric_capabilities query_promql log_overview log_samples get_topology query_devices get_restarts"
---

## 适用场景

连接数异常、请求 5xx 或上游超时时，先确认 nginx 实例与故障时间窗。用 `run_skill_tool` 在登记了该实例的 Edge 上调用 `nginx.stub_status`。同类连接有多个时指定 `connection`。诊断可用 `nginx_get`，`path` 写 `/nginx_status`，Edge 读取登记的 location。

- `Active connections` 是当前连接数，`Reading`、`Writing`、`Waiting` 是状态分布。读状态页本身至少占一个 Writing。Waiting 多可由正常的 keepalive 空闲连接造成。
- `accepts` 的增量超过 `handled` 时核对 worker_connections 与 fd 限制，并找错误日志里资源不足的记录。二者相等时还要结合上游超时、日志和历史采样。
- `accepts`、`handled`、`requests` 自启动累计。算速率或平均每连接请求数时，用两个采样间的增量。增长为负时核对是否发生进程重启。

## 步骤

1. 先确认故障节点和时间窗。连接告警用 `nginx.stub_status` 读已登记的状态页。
2. 连接拒绝或资源告警时，按同一实例和进程生命周期对比 accepts、handled、requests 增量。
3. 5xx 或上游超时先用 `log_overview`、`log_samples` 查故障窗内的错误原文。按上游和状态码核对 502、503、504，用已有请求延迟和上游日志区分连接失败、限流或排队和响应超时。

## 版本差异与失败判断

1.20 与 1.28 的 stub_status 格式相同。版本来自同一次响应的 Server 头。配置 `server_tokens off` 时仍可用状态结果，版本留空。

404 时核对 stub_status 是否启用或登记路径是否准确。403 时核对来源与 allow/deny。401 时核对连接登记的 Basic 认证。配置语法、上游健康与进程 fd 另用运维证据。

## 判断依据

- accepts 与 handled 的增量差持续扩大时，结合错误日志和连接限额判断。
- Waiting 高可能只是长连接空闲。stub_status 没有上游延迟或错误码，需要相应指标或日志佐证。
- accepts 和 handled 的增量一致，且故障窗的请求错误和上游耗时处于基线时，只记录对应实例未见连接拒绝或上游异常。

## 需要人来做的后续

由人核对状态页的访问控制、代理配置和连接限额。改配置或 reload 前走审批。

## 参考

- [nginx stub_status](https://nginx.org/en/docs/http/ngx_http_stub_status_module.html)与[server_tokens](https://nginx.org/en/docs/http/ngx_http_core_module.html#server_tokens)。
