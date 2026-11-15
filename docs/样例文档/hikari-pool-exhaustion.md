---
type: Runbook
owner: 数据库组
updated: 2026-09-03
---

# HikariCP 连接池耗尽处置

应用日志里出现 `Connection is not available, request timed out after 30000ms`，或指标 `hikaricp_connections_pending > 0` 持续不降时，按本文处理。

## 1. 确认

看 `hikaricp_connections_active` 是否顶到 `maximumPoolSize`。顶到了而数据库的活跃会话数不高，说明连接被应用占着没有归还。

## 2. 处理步骤

1. 打开泄漏检测：`leakDetectionThreshold=20000`，日志会打印占用连接超过 20 秒的调用栈。
2. 临时把 `maximumPoolSize` 从 20 调到 40，同时确认数据库的 `max_connections` 留有余量。
3. 找到占着连接的调用后，优先回滚引入它的那次发布，不要靠继续调大池子顶着。

## 3. 恢复后

把 `maximumPoolSize` 调回原值，保留泄漏检测一周。
