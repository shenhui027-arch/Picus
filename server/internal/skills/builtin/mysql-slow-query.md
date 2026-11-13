---
name: MySQL 慢查询排查
description: "数据库变慢、接口因数据库超时时，判断是不是慢查询、集中在哪类语句、影响哪些服务。"
category: 数据库
tools: [query_promql, log_overview, log_samples, query_logql, query_traces, get_trace, query_devices, search_knowledge]
---
## 适用场景
告警或用户反馈数据库响应变慢、接口超时，怀疑是 MySQL 慢查询，或慢查询计数在持续上升。

## 步骤
1. 用 `query_promql` 看慢查询是否在增加：`rate(mysql_global_status_slow_queries[5m])`，并看 `mysql_global_status_threads_running`。这些指标只有接入了 mysqld_exporter 才有；查不到就如实记下，直接做第 3 步。
2. 用 `query_promql` 看查询量：`rate(mysql_global_status_questions[5m])`。查询量没变而运行线程变多，是单条语句变慢；查询量暴涨，是流量或新调用方。
3. 对受影响的服务用 `log_overview` 看新出现和突增的报错模板（超时、死锁、锁等待），用 `log_samples` 取原文看具体语句；慢日志按关键字找用 `query_logql`：`{service_name="mysql"} |~ "(?i)slow|Query_time"`。记下重复出现的语句、表名和开始时间。
4. 用 `query_traces` 找受影响服务里耗时最长的调用链，用 `get_trace` 看数据库 span 里是哪条 SQL 占了大头，是一个接口还是全部接口。
5. 用 `query_devices` 查数据库主机，再用 `query_promql` 看 `node_load5` 和 `rate(node_disk_io_time_seconds_total[5m])`，排除机器本身的资源瓶颈。
6. 用 `search_knowledge` 搜「慢查询」「索引」，看是否出现过同样的语句。

## 判断依据
- 慢查询速率与接口延迟在同一时刻上升，且集中在少数语句：多为缺索引或执行计划变化。
- 查询量暴涨而语句不变：流量或调用方变化。
- 磁盘 IO 持续繁忙：冷数据读取，或备份、统计任务抢占。
- 指标和日志都取不到：说明数据缺失，不要凭空推测语句。

## 需要人来做的后续
以下都会改动环境，只作建议，需走审批或工单：补索引、改写语句、调整 `long_query_time` 或连接池参数、终止占用过大的会话。
