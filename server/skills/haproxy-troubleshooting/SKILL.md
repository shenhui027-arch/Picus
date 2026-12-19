---
name: haproxy-troubleshooting
description: "HAProxy 后端 DOWN、探活失败、前端 503 或会话持续排队时，用 stats CSV 定位 frontend、backend 和 server，比较 check_status、qcur、scur、maxconn 及 5xx、econ、eresp 增量，区分后端失效、后端限额或进程连接上限。告警指向 VIP 漂移选 keepalived-troubleshooting。"
compatibility: "haproxy >=2.2 <2.3 || >=3.0 <3.2"
metadata:
  category: "网络"
  description.en: "When HAProxy backends go DOWN, health checks fail, frontends return 503, or sessions queue, locate frontends, backends, and servers in stats CSV and compare check_status, qcur, scur, maxconn, 5xx, econ, and eresp deltas. Use keepalived-troubleshooting for VIP failover."
  description.zh-TW: "HAProxy 後端 DOWN、探活失敗、前端 503 或工作階段持續排隊時，用 stats CSV 定位 frontend、backend 和 server，比較 check_status、qcur、scur、maxconn 及 5xx、econ、eresp 增量，區分後端失效、後端限額或處理程序連線上限。告警指向 VIP 漂移選 keepalived-troubleshooting。"
  title: "HAProxy 故障排查"
  title.zh-TW: "HAProxy 故障排查"
  title.en: "HAProxy troubleshooting"
  picus-tools: "get_metric_capabilities query_promql log_overview log_samples get_topology query_devices get_restarts"
---

## 适用场景

前端 5xx、后端不可达或连接排队时，选登记了 HAProxy stats 地址的 Edge，同类连接有多个时指定 `connection`。用 `haproxy.stats` 摸清受影响的 proxy，再用 `haproxy.stats_scope` 传具体 `scope`。只有表头时先核对 proxy 名和可见范围。

- 后端 DOWN 时查 `check_status`、`check_code`、`chkfail`、`chkdown` 与 `lastchg`。MAINT 表示处于维护，no check 只有流量计数等间接证据。后端行 DOWN 表示没有可用服务器。
- 排队时看 `qcur`、`scur` 和 `slim`。队列持续有积压且服务器会话接近上限时，结合前端拒绝和重试来定位压力。
- 5xx 和错误看两次采样增量，结合 `econ` 与 `eresp`。HAProxy 自己生成的 503 可计在前端。耗时字段是近期成功请求的均值，不能作为百分位。
- 进程重载、连接限额和资源问题看 `haproxy.process_info` 的 PID、nbthread、maxconn、current conns、conn rate 和 idle。容器里的 memmax 为 unlimited 时，继续核对 cgroup 限额。

## 步骤

1. 用 `haproxy.process_info` 核对版本、PID、连接数和上限。
2. 用 `haproxy.stats` 找异常代理，再用 `haproxy.stats_scope` 收窄到前端、后端与服务器。

## 诊断与版本差异

用 `run_skill_tool` 按 `load_skill` 返回的目录操作名调用；用 `haproxy_get` 的 `/stats/csv` 读取 CSV，可用 `query=scope=<实际代理名>` 聚焦。用 `/stats/process` 读 HTML 页头的进程字段。请求落在 Edge 登记的 stats URI。401 时核对 Basic 凭据。503 时核对端口和 URI，路径错误可能落到其他前端。

2.2 与 3.x 的 CSV 列数不同，目录按列名读取共有字段。版本从 HTML 页头获取。设置 `stats hide-version` 时版本留空，两种状态读取仍可用。空的 HTTP 计数列也可能只是该 proxy 使用 TCP 模式。

## 判断依据

- 后端 DOWN 时看 check_status、最近状态变化及同后端其他服务器。单台维护摘除和整组探活失败要分开核对。
- 持续排队且当前连接接近 maxconn 时，结合 idle、连接速率和后端连接限额判断瓶颈。
- 目标后端的预期节点可用、队列无持续增长且 5xx 速率在基线内时，只记录该代理在窗口内未见后端或排队异常。

## 需要人来做的后续

由人核对后端探活配置、连接限额和容器资源。摘挂服务器、重载和修改配置前走审批。

## 参考

- [HAProxy 管理手册](https://docs.haproxy.org/3.0/management.html#9.1)与[配置手册](https://docs.haproxy.org/3.0/configuration.html#9.1)。
