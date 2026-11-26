---
name: oracle-troubleshooting
description: "Oracle 报 ORA-00020、ORA-00060、ORA-01653、ORA-00257 或 ORA-16853，或出现连接拒绝、锁等待及慢 SQL 时，按实例和 PDB 核对 processes、sessions、阻塞会话、tablespace、ASM、FRA 与 Data Guard。对照 SQL_ID 与等待事件区分 SQL 耗时、资源耗尽和归档或备库延迟。"
compatibility: "oracle >=21 <22 || >=23 <24"
metadata:
  category: "数据库"
  description.en: "For Oracle ORA-00020, ORA-00060, ORA-01653, ORA-00257, ORA-16853 or slow SQL, check processes, sessions, blockers, tablespaces, ASM, FRA and Data Guard at instance or PDB scope. Compare SQL_ID and wait events to isolate resource, archive or standby pressure."
  description.zh-TW: "Oracle 出現 ORA-00020、ORA-00060、ORA-01653、ORA-00257 或 ORA-16853，或發生連線遭拒、鎖定等待及慢速 SQL 時，依執行個體和 PDB 核對 processes、sessions、阻塞工作階段、tablespace、ASM、FRA 與 Data Guard。對照 SQL_ID 及等待事件，區分 SQL 耗時、資源耗盡和歸檔或備庫延遲。"
  picus-tools: "get_metric_capabilities query_promql log_overview log_samples query_logql query_traces get_trace get_restarts query_kube query_devices get_topology search_knowledge"
  title: "Oracle 故障排查"
  title.en: "Oracle troubleshooting"
  title.zh-TW: "Oracle 故障診斷"
---
## 适用场景
Oracle 响应变慢、拒绝连接、写入失败，或触发空间、归档、备库告警。调用方先报警时，沿调用关系找到实际报错的数据库。

## 原生只读取证

- 先用 `oracle.instance_info` 与 `oracle.pdb_status` 确认版本、服务和容器。按实际目标登记根容器或 PDB 的服务名。目录覆盖 21.x 和 23.x。根容器用 `oracle.resource_limits`，PDB 用 `oracle.resource_limits_pdb`。PDB 里的会话数只代表本 PDB，不能直接作为全实例余量。
- 连接与锁争用用 `oracle.session_summary`、`oracle.session_origin`、`oracle.active_waits`、`oracle.blocking_sessions` 和 `oracle.long_transactions`。用 `oracle.lock_waiters` 或 `oracle.dba_waiters` 核对等待者与持有者，用 `oracle.locked_objects` 确认对象。连接池的 INACTIVE 会话需要结合未提交事务与阻塞证据判断。
- 空间告警用 `oracle.tablespace_usage` 与 `oracle.datafile_autoextend` 对照，自动扩展会改变占用百分比的分母。用 `oracle.datafile_status`、`oracle.recover_and_corruption` 核对恢复异常，用 `oracle.temp_usage`、`oracle.temp_consumers` 和 `oracle.undo_usage` 区分短时落盘与持续的空间压力。
- 归档和备库先查 `oracle.fra_usage`、`oracle.fra_breakdown`、`oracle.archive_dest` 与 `oracle.redo_groups`，再用 `oracle.redo_switch_rate` 及 `oracle.dataguard_stats` 核对变化。备库延迟在主库上可能没有行；ASM 和 RMAN 部署分别用 `oracle.asm_diskgroups`、`oracle.rman_backups`，空结果结合实际组件和授权判断。
- 性能与故障时点用 `oracle.system_events_top`、`oracle.sysstat_key` 对比两次增量，结合 `oracle.memory_pga`、`oracle.sga_info`、`oracle.process_memory`、`oracle.library_cache`、`oracle.cursor_usage` 与 `oracle.parameters` 查资源。PDB 的 PGA 目标可能显示为零，核对参数。需要高耗语句归因时，用具备可选视图授权的 `oracle.top_sql` 查 SQL ID 和摘要；用 `oracle.session_longops` 核对进度，空行仅表示没看到长操作。
- 调度与登录报错用 `oracle.scheduler_failures`、`oracle.scheduler_jobs_state`、`oracle.invalid_objects`、`oracle.user_accounts` 和 `oracle.alert_log_errors` 对齐时间。固定操作失败时，可用 `run_skill_tool` 调 `oracle_sql`，按 `load_skill` 给出的参数选择模板和行数。将 ORA 原始报错和已识别版本列为证据，继续用可用操作核对。

## 步骤
1. 用 `get_metric_capabilities` 查看采集覆盖，再用 `query_promql` 以 `instant=true` 查 `count by (__name__) ({__name__=~"oracledb_.*"})`。必要时用 `end` 选故障时点。发现结果只列指标名和序列数，查原始序列确认标签。
2. 用 `get_topology(node=<告警或数据库节点>)` 和 `query_devices(name=<主机名>)` 对齐调用方、Oracle 实例和运行位置。区分 exporter 抓取地址与数据库监听地址。按现场标签收窄下列查询，有 `database`、`inst_id` 或 `con_id` 时按实际范围对齐，避免混算。
   - 查 `oracledb_up`、`oracledb_exporter_last_scrape_error`。`oracledb_up` 为 1 表示采集端能连接 Oracle。抓取报错时，该时段的指标可能缺失或不完整，先用日志和链路补证。
   - 主机上的裸进程或容器用 `get_restarts(host=<主机>, name=<已知进程或容器名>, lookback_minutes=60)` 核对重启与覆盖范围。Pod 用 `query_kube(action=get, resource=pod, namespace=<命名空间>, name=<Pod>)` 查终止原因和时间。内存上限与 CPU 限流按「容器资源与 OOM」技能另查。
   - 用有界的 `start`、`end` 和更早的等长 `baseline_start`、`baseline_end` 查 `log_overview(service=<报错服务>)`。用 `log_samples(ref=<sample_ref>)` 看原文。也可用 `query_logql` 对调用方和 Oracle 的 `service_name` 分别查下列关键字，用 `start`、`end` 限定时间。首次报错若早于告警，向前回查。
3. 会话与进程耗尽。按 `resource_name` 为 `processes`、`sessions` 分别对照 `oracledb_resource_current_utilization` 和 `oracledb_resource_limit_value`，只用正数上限计算余量，`-1` 表示无限制。
   - 查 `oracledb_sessions_value`，按 `status`、`type` 看活跃用户与后台会话，再查 `oracledb_process_count`。日志查 `ORA-00020`、`ORA-00018`、`ORA-12516`、`ORA-12520`。
4. 锁等待。先看发现后查到的原始序列标签或 exporter 自身的版本信息。Oracle 维护版 `oracle-db-appdev-monitoring` 的等待序列带 `inst_id`、`con_id`，来自 `GV$SYSTEM_WAIT_CLASS`，是累计秒数，查 `rate(oracledb_wait_time_application[5m])`、`rate(oracledb_wait_time_concurrency[5m])`。iamseth `oracledb_exporter` 0.6.x 的同名指标来自 `V$WAITCLASSMETRIC`，已是窗口内等待速率，直接查 `oracledb_wait_time_application`、`oracledb_wait_time_concurrency`。
   - 无法判定来源时，把等待口径列为待确认，只看原始序列的变化方向。
   - 行锁等待归在 Application 类。核对 `oracledb_sessions_value{status="ACTIVE"}` 是否同步上升，日志查 `ORA-00060`（死锁）、`ORA-30006`、`ORA-00054`。持锁会话由授权人员只读补查。
5. 表空间与 ASM。按 `tablespace`、`type` 对齐。Oracle 维护版和 iamseth 的新口径用 `oracledb_tablespace_used_percent`，以 `oracledb_tablespace_bytes`（已用字节）对照 `oracledb_tablespace_max_bytes`（有效容量）。按发现结果查 `oracledb_tablespace_free` 或 `oracledb_tablespace_free_bytes` 看余量，比较前后已用字节看增速。TEMP 的 `used_percent` 在 Oracle 维护版为 0～1，在 iamseth 0.6.x 为 0～100。
   - iamseth 的 legacy 配置没有 `oracledb_tablespace_used_percent`。`oracledb_tablespace_bytes` 是已分配字节，`oracledb_tablespace_free_bytes` 是已分配空间内的空闲字节。两者相减得到已用字节，再比较增长；单看已分配字节只能看数据文件扩展。
   - 对照同名磁盘组的 `oracledb_asm_diskgroup_free` 与 `oracledb_asm_diskgroup_total`。日志查 `ORA-01653`（表）、`ORA-01654`（索引）、`ORA-01652`（常见于临时段）、`ORA-30036`（UNDO）、`ORA-15041`（ASM）。例如 `{service_name="<Oracle 日志服务>"} |~ "ORA-0?165[234]|ORA-30036|ORA-15041|unable to extend"`，可同时命中 alert 日志的 `ORA-1653`。
6. 归档与 Data Guard。查 `ORA-00257`、`ORA-19809`、`ORA-19815`，对齐归档失败、恢复区告警和写入挂起的时间。备库日志查 `ORA-16853`（应用滞后）、`ORA-16855`（传输滞后）。
   - Data Guard 延迟、归档目的地状态和恢复区用量需现场配置自定义指标。先用第 1 步的发现查询确认实际序列和标签，仅在确认已配置且查得到时查询，缺项列为需人工确认。
7. 慢 SQL 与等待事件。按第 4 步判定等待口径。Oracle 维护版查 `rate(oracledb_wait_time_user_io[5m])`、`rate(oracledb_wait_time_system_io[5m])`、`rate(oracledb_wait_time_commit[5m])`、`rate(oracledb_wait_time_configuration[5m])`、`rate(oracledb_wait_time_network[5m])`、`rate(oracledb_wait_time_other[5m])`。iamseth 0.6.x 直接查这些指标的原值。
   - 确认口径后，按同一实例将各等待类速率除以已采集的非空闲等待类速率之和。遇到累计值重置，先核对重启再比较异常前后。
   - 查 `rate(oracledb_activity_execute_count[5m])`、`rate(oracledb_activity_parse_count_total[5m])`、`rate(oracledb_activity_user_commits[5m])`、`rate(oracledb_activity_user_rollbacks[5m])`。`oracledb_top_sql_elapsed` 是 Oracle 维护版默认指标，取自 `GV$SQLSTATS` 的累计 elapsed 秒数，iamseth 默认配置没有这项。发现该指标时按 `sql_id` 看故障前后的变化，单次耗时以日志或数据库 span 为准。
   - 日志查 `SQL_ID`、`ORA-01013`、`ORA-03156`。有 `trace_id` 时用 `get_trace(trace_id=<ID>)`，否则用 `query_traces` 的 `service`、`start`、`end`、`min_duration_ms` 抽样，再用 `get_trace` 对齐数据库 span 的操作、耗时与错误。可用 `search_knowledge(query=<报错或症状>)` 找现场说明，结论引用本次证据。

## 判断依据
- 会话或进程逼近有限上限且出现对应拒绝，才支持耗尽。只有监听器错误时，写明已确认的拒绝现象和缺失的容量证据。
- Application 等待与活跃会话同涨，再有等锁日志，支持阻塞。`ORA-00060` 可直接确认死锁。只有等待类升高时，写明阻塞原因和持锁会话待确认。
- 同一表空间已用贴近有效上限、剩余接近零且有扩展失败，支持表空间空间不足。按报错区分业务表、索引、临时段和 UNDO。ASM 枯竭需对应磁盘组容量和报错。`max_bytes` 也可能受底层存储或 PDB 配额限制，数据文件的具体扩展上限需人工确认。
- 实例仍在线也可能因归档失败而挂起写入。`ORA-00257` 说明归档失败，恢复区是否已满看同期日志。Data Guard 日志能说明滞后或中断，延迟量和目的地状态缺证据时写待确认。
- 等待占比与数据库 span 延迟同升时，写明主导等待类和受影响操作。提交下降、回滚上升可用于界定写入影响。缺少 SQL 原文、`sql_id` 或 span 时，写明具体缺项。
- 把变化前后的相邻有效样本与首次报错对齐，写清实例、影响起点及采样精度。缺测、抓取失败或观察范围不足时，写出仍待确认的时段与证据。
- 目标实例和 PDB 状态符合预期、故障窗内无新增阻塞或归档失败且相关空间有余量时，只记录已检查的方向未见异常。

## 需要人来做的后续
授权人员可只读补查持锁会话、数据文件 `AUTOEXTEND` 和 `MAXSIZE`、归档目的地、备库延迟和 SQL 执行计划。终止会话、调整上限或 SQL、扩容、清理归档、切换主备均需审批或工单。
