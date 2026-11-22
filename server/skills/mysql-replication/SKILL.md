---
name: mysql-replication
description: "MySQL 复制线程停止或复制延迟时，确定受影响的实例和通道、状态起止以及可能的停止原因。"
compatibility: "mysql >=5.7"
metadata:
  category: "数据库"
  description.en: "Investigate stopped replication threads or replication lag to identify the affected instance and channel, the timing, and the likely cause."
  description.zh-TW: "MySQL 複寫執行緒停止或複寫延遲時，確認受影響的執行個體與通道、狀態起訖及可能的停止原因。"
  picus-tools: "query_promql query_logql"
  title: "MySQL 复制排查"
  title.en: "MySQL replication troubleshooting"
  title.zh-TW: "MySQL 複寫排查"
---
## 适用场景
告警或用户反馈 MySQL 复制 IO 线程或 SQL 线程停止，或复制延迟升高。

## 步骤
1. 用 `query_promql` 在故障时间窗内发现实际指标名，例如 `count by (__name__) ({__name__=~"mysql_slave_status_.*"})`。`mysql_slave_status_` 前缀下可能出现新旧命名，包括 `slave_io_running` / `replica_io_running`、`slave_sql_running` / `replica_sql_running` 和 `seconds_behind_master` / `seconds_behind_source`。结果截断时，按线程状态、错误号或延迟缩小指标名匹配范围。查看原始序列的实际标签，按同一实例、同一复制通道做范围查询，直接查线程状态、`mysql_slave_status_last_io_errno`、`mysql_slave_status_last_sql_errno` 和复制延迟。用同一时间窗核对实例在线状态和运行时长或启动时间。
2. 用 `changes` 中 `1→0` 和 `0→1` 的相邻样本分别界定线程何时不再运行、何时重新运行，复制延迟也按相邻样本界定何时开始或结束异常。只收到结论时，按结果中的引用用 `read_result` 取回明细。精度取决于采集间隔和查询步长。遇到 `null` 就分段，若边界落在缺测区间或查询开始前，写明无法确认的时间。遇到省略标记就缩小时间窗重查。线程状态的最后样本仍为 `0` 时，写「截至最后样本仍未运行，恢复未确认」。
3. 缺少状态、错误号、延迟或在线证据时，写明缺哪项。可用已有授权的只读复制状态查询（如 `SHOW REPLICA STATUS`）补查，或用 `query_logql` 查同一实例的错误日志。用状态查询确认当前值，历史起止以当时的样本和日志为准。

## 自带工具
指标和日志仍是首选。下面几种情况指标答不了，用 `run_skill_tool` 调本技能的操作，`host` 填从库所在的主机，一台主机上有多个实例时用 `connection` 指定，不要给 `container`：
- 复制断了或延迟高，要知道断在 IO 线程还是 SQL 线程、报的什么错、停在哪个位点：`replica_status`（按版本自动用 `SHOW REPLICA STATUS` 或 `SHOW SLAVE STATUS`）。
- SQL 线程在跑但延迟不降，要看它卡在哪条语句、有没有长事务挡着：`processlist`，有锁等待时再看 `lock_waits`。
- 要核对某个状态计数此刻的值（如 `Threads_running`）：`global_status`。

工具结果的开头写着组件和版本，固定操作会按版本自动选写法。操作失败时结果里有组件的原始报错：按那个版本号，用 `mysql_sql` 自己写等价的只读查询再试（一条 SELECT、SHOW 或 EXPLAIN，只能查系统库）；同一个连接上诊断查询连续失败 3 次后会被拦下，那时把这一项写进缺口。工具返回「不适用」「主机未授权」「主机上没有登记 mysql 连接」时，写明这一项需人工确认，不要重试。跳过事务、重建复制等处置交给人。

### 版本差异
只列影响排查判断的差异；写法上的差异由操作按版本自动处理。

| 版本 | 差异 |
|---|---|
| 8.0.22 | 用 `SHOW REPLICA STATUS`，字段改名为 `Source_*`、`Replica_*`（如 `Seconds_Behind_Source`、`Replica_SQL_Running`）；之前是 `SHOW SLAVE STATUS` 和 `Master_*`、`Slave_*` |
| 8.4 | 去掉了 `SLAVE`、`MASTER` 的旧写法，`SHOW SLAVE STATUS` 直接报语法错误 |
| MariaDB 10.5 | 支持 `SHOW REPLICA STATUS`，字段名仍是 `Master_*`、`Slave_*`；多源复制用 `SHOW ALL REPLICAS STATUS` |
| 5.7 起 | 多源复制按通道（channel）各有一行状态，要逐个通道判断 |

## 判断依据
- IO 线程由运行转为不运行、整段时间 `Last_IO_Errno=0`，且实例持续在线、未重启时，判定为人工停止（如 `STOP REPLICA`），发起方以操作记录为准，没有就写发起方未知。连接中断时 IO 线程会处于重连状态并留下非零错误号（exporter 把重连也记为 `0`，靠错误号区分）；日志或复制状态显示在重连、或错误号非零时，按下一条判断。
- IO 或 SQL 线程出现非零错误号时，按对应线程的错误号、错误发生时间和实例日志，判断连接、认证或其他复制错误。核对错误时间是否落在本轮故障窗内。

## 需要人来做的后续
以下都会改动环境，只作建议，需走审批或工单：重新启动复制线程（`START REPLICA`）、调整复制配置或账号权限、修复主从数据不一致。
