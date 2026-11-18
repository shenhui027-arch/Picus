---
name: MySQL 复制排查
description: "MySQL 复制线程停止或复制延迟时，确定受影响的实例和通道、状态起止以及可能的停止原因。"
category: 数据库
tools: [get_metric_capabilities, query_promql, query_logql]
i18n:
  zh-TW: {name: MySQL 複寫排查, description: "MySQL 複寫執行緒停止或複寫延遲時，確認受影響的執行個體與通道、狀態起訖及可能的停止原因。"}
  en: {name: MySQL replication troubleshooting, description: "Investigate stopped replication threads or replication lag to identify the affected instance and channel, the timing, and the likely cause."}
---
## 适用场景
告警或用户反馈 MySQL 复制 IO 线程或 SQL 线程停止，或复制延迟升高。

## 步骤
1. 用 `get_metric_capabilities` 确认可用指标和标签。用 `query_promql` 对同一实例、同一复制通道做范围查询，直接查 `mysql_slave_status_slave_io_running`、`mysql_slave_status_slave_sql_running`、`mysql_slave_status_last_io_errno`、`mysql_slave_status_last_sql_errno` 和复制延迟指标（如 `mysql_slave_status_seconds_behind_master`）。用同一时间窗核对实例在线状态和运行时长或启动时间。
2. 用 `changes` 中 `1→0` 和 `0→1` 的相邻样本分别界定停止和恢复，复制延迟也按相邻样本界定何时开始或结束异常。只收到结论时，按结果中的引用用 `read_result` 取回明细。精度取决于采集间隔和查询步长。遇到 `null` 就分段，若边界落在缺测区间或查询开始前，写明无法确认的时间。窗尾最后样本仍为停止时，写「截至最后样本仍停止，恢复未确认」。
3. 缺少状态、错误号、延迟或在线证据时，写明缺哪项。可用已有授权的只读复制状态查询（如 `SHOW REPLICA STATUS`）补查，或用 `query_logql` 查同一实例的错误日志。用状态查询确认当前值，历史起止以当时的样本和日志为准。

## 判断依据
- IO 线程由运行转为停止、同期 `Last_IO_Errno=0`，且实例持续在线、未重启时，优先判断为外部指令停止（如 `STOP REPLICA`），发起方待确认。
- IO 或 SQL 线程出现非零错误号时，按对应线程的错误号、错误发生时间和实例日志，判断连接、认证或其他复制错误。核对错误时间是否落在本轮故障窗内。

## 需要人来做的后续
以下都会改动环境，只作建议，需走审批或工单：重新启动复制线程（`START REPLICA`）、调整复制配置或账号权限、修复主从数据不一致。
