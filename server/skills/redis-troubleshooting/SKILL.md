---
name: redis-troubleshooting
description: "Redis 变慢、报错或告警时，按内存与淘汰、主从复制、慢命令与大 key 阻塞、连接数、持久化 fork 五个方向取证，确定是哪一类、哪个实例、从何时开始。"
compatibility: "redis >=5.0"
metadata:
  category: "数据库"
  description.en: "Investigate Redis slowdowns, errors, or alerts across memory and eviction, replication, slow commands and large keys, connections, and persistence forks to determine the cause, affected instance, and onset."
  description.zh-TW: "Redis 變慢、報錯或告警時，從記憶體與淘汰、主從複寫、慢指令與大 key 阻塞、連線數、持久化 fork 五個方向取證，確認故障類型、受影響的執行個體及開始時間。"
  picus-tools: "get_metric_capabilities query_promql log_overview log_samples query_logql get_restarts query_kube query_devices get_topology search_knowledge"
  title: "Redis 故障排查"
  title.en: "Redis troubleshooting"
  title.zh-TW: "Redis 故障排查"
---
## 适用场景
Redis 响应变慢，应用读写报错，或内存、复制、连接数、持久化告警。

## 步骤
1. 用 `get_metric_capabilities` 看主机、容器、Pod、进程的采集口径，再用 `query_promql(instant=true)` 发现 Redis 指标。先分组查，结果截断时缩小指标名范围。
   - 内存与实例 `count by (__name__) ({__name__=~"redis_(instance_info|up|uptime_in_seconds|memory_(used|used_rss|max)_bytes|mem_not_counted_for_eviction_bytes|mem_fragmentation_ratio|allocator_frag_ratio|db_keys(_expiring)?|(evicted|expired)_keys_total|keyspace_(hits|misses)_total|errors_total)"})`。
   - 复制 `count by (__name__) ({__name__=~"redis_(master_(link_up|last_io_seconds_ago|repl_offset|sync_in_progress)|connected_slaves|connected_slave_(lag_seconds|offset_bytes)|replica_resyncs_full)"})`。
   - 慢命令、连接与持久化 `count by (__name__) ({__name__=~"redis_(slowlog_(length|last_id)|last_slow_execution_duration_seconds|commands_(total|duration_seconds_total|rejected_calls_total)|blocked_clients|net_output_bytes_total|client_recent_max_output_buffer_bytes|connected_clients|config_maxclients|max_clients|rejected_connections_total|rdb_.*|aof_.*|latest_fork_usec)"})`。
2. 查 `redis_instance_info` 的 `role`、`tcp_port`、`maxmemory_policy`（有则用），查看序列的 `instance`、`job`、主机和环境标签。用 `get_topology(node=<已知服务、实例或主机>)` 对齐 Redis 地址、调用方、主从节点和运行形态。`instance` 可能是 exporter 地址。下文给出裸查询，执行时给每个选择器加现场标签，在起点前后用 `lookback_minutes` 或 `start`、`end` 查趋势。
   - 查 `redis_up`、`redis_uptime_in_seconds`。裸进程和容器用 `get_restarts(host=<主机>, name=<进程或容器名>, lookback_minutes=<分钟>)`，看覆盖状态和 `through`。Pod 用 `query_kube(action=get, resource=pod, namespace, name)` 核对终止状态。容器或 Pod 的内存上限、CPU 限流按「容器资源与 OOM」排查。
3. 用 `log_overview` 按 Redis 和调用方服务查新模板或突增模板，传 `services` 和两段等长 RFC3339 窗口 `start`、`end`、`baseline_start`、`baseline_end`。用 `log_samples(ref=<sample_ref>)` 看原文，或用 `query_logql` 在同一窗口查 `{service_name="<现场日志服务>"} |= "<下列原文关键字>"`。服务标签以现场为准。
4. 内存与淘汰：查 `redis_memory_used_bytes`、`redis_memory_max_bytes`（为 `0` 时未设 Redis 上限），有 `redis_mem_not_counted_for_eviction_bytes` 时也查。再查 `rate(redis_evicted_keys_total[5m])`、`rate(redis_expired_keys_total[5m])`。同一 `db` 对照 `redis_db_keys` 与 `redis_db_keys_expiring`，看不带 TTL 的键是否增加。
   - 对照 `redis_memory_used_rss_bytes`、`redis_mem_fragmentation_ratio`、`redis_allocator_frag_ratio`。用 `rate(redis_keyspace_hits_total[5m]) / ((rate(redis_keyspace_hits_total[5m]) + rate(redis_keyspace_misses_total[5m])) > 0)` 查命中率。
   - 客户端查 `OOM command not allowed when used memory > 'maxmemory'`。查 `rate(redis_commands_total[5m])` 的读写命令，有对应序列时查 `rate(redis_commands_rejected_calls_total[5m])`、`rate(redis_errors_total{err="OOM"}[5m])`。
5. 主从复制：从库查 `redis_master_link_up`、`redis_master_last_io_seconds_ago`、`redis_master_sync_in_progress`，主库查 `redis_connected_slaves`、`redis_connected_slave_lag_seconds`。
   - 在同一主库计算 `redis_master_repl_offset - on (job, instance) group_right redis_connected_slave_offset_bytes`，按 `slave_ip`、`slave_port` 看各从库的字节差。用现场唯一主库标签约束两侧，按实际标签调整 `on`。`redis_replica_resyncs_full` 是 gauge，用 `redis_uptime_in_seconds` 确认同一进程生命周期后比较原始样本差，再用同步日志核对。查 `Connection with master lost`、`MASTER <-> REPLICA sync`、`Partial resynchronization not possible`。
6. 慢命令与大 key：对照 `redis_slowlog_length`、`redis_slowlog_last_id`、`redis_last_slow_execution_duration_seconds`，用 `rate(redis_commands_duration_seconds_total[5m]) / (rate(redis_commands_total[5m]) > 0)` 查各 `cmd` 的平均执行耗时。
   - 同时查 `redis_blocked_clients`、`rate(redis_net_output_bytes_total[5m])`、`redis_client_recent_max_output_buffer_bytes`。应用或已转发的慢日志查 `SLOWLOG`、`slow command`、`command timed out`，核对变慢时的操作。
7. 连接数：同一实例将 `redis_connected_clients` 与 `redis_connected_slaves` 相加，对照 `redis_config_maxclients`（也可能采为 `redis_max_clients`，以发现结果为准）。集群总线连接计入上限，未采到时写明缺口。查 `rate(redis_rejected_connections_total[5m])`、`max number of clients reached`、客户端的 `connection pool exhausted`、`connection refused`。
8. 持久化：查 `redis_rdb_bgsave_in_progress`、`redis_rdb_last_bgsave_status`、`redis_rdb_last_bgsave_duration_sec`、`redis_rdb_last_save_timestamp_seconds`、`redis_rdb_changes_since_last_save`。再查 `redis_aof_enabled`、`redis_aof_rewrite_in_progress`、`redis_aof_last_rewrite_duration_sec`、`redis_aof_last_bgrewrite_status`。
   - 查 `redis_latest_fork_usec`（微秒）。日志查 `Background saving started`、`Can't save in background: fork`、`Asynchronous AOF fsync is taking too long`。已确认主机时用 `query_devices(name=<主机>)` 看内存快照和采样时间。
9. 用 `search_knowledge(query=<现象或原文错误>)` 找已知案例。对齐每个实例的状态变化、日志首现及调用方影响，按相邻样本界定起点。状态样本有缺口时写明时间精度和覆盖范围。

## 自带工具
指标和日志仍是首选。下面几种情况指标答不了，用 `run_skill_tool` 调本技能的操作，`host` 填实例所在的主机，一台主机上有多个实例时用 `connection` 指定，不要给 `container`：
- 慢命令增多，要知道是哪条命令、哪个客户端：`slowlog`。
- 连接数打满或输出缓冲占内存，要找出是哪个客户端：`client_list`。
- 核对实例此刻的主从角色、复制偏移：`role`；内存、持久化、命中率等各段：`info`（`section` 传 `replication`、`persistence`、`memory` 等）；内存构成和碎片：`memory_stats`。
- 命令延迟上升，要看哪类命令慢：`latency`。

工具结果的开头写着组件和版本，固定操作会按版本自动选写法。操作失败时结果里有组件的原始报错：按那个版本号，用 `redis_command` 自己写等价的只读命令再试（只能用 INFO、SLOWLOG、CLIENT LIST、LATENCY、MEMORY STATS、CONFIG GET 等诊断命令，读业务键的命令会被拒绝）；同一个连接上诊断查询连续失败 3 次后会被拦下，那时把这一项写进缺口。工具返回「不适用」「主机未授权」「主机上没有登记 redis 连接」时，写明这一项需人工确认，不要重试。慢日志和连接列表里可能带业务键名，报告里只引用定位问题需要的部分。

### 版本差异
只列影响排查判断的差异；写法上的差异由操作按版本自动处理。

| 版本 | 差异 |
|---|---|
| 7.0 | `INFO latencystats` 给出每类命令的延迟分位数（`latency` 自动用它）；6.x 只有 `LATENCY LATEST` 的事件峰值，而且要事先设了 `latency-monitor-threshold` 才有数据 |
| 7.0 | AOF 改为多文件（`appenddirname` 目录加清单），持久化报错的原文和文件位置与 6.x 不同 |
| 6.0 | 引入 ACL，账号可以只给只读权限；6.0 以前只有 `requirepass` |
| 6.2 | `CLIENT LIST` 增加 `user`、`resp` 等字段，按用户定位连接要 6.2 及以上 |

## 判断依据
- 用量接近 `maxmemory` 是线索。有 `redis_mem_not_counted_for_eviction_bytes` 时，从 `redis_memory_used_bytes` 扣除这部分再比上限。用客户端 `OOM command not allowed` 原文确认拒写。淘汰速率为零时，查 `redis_instance_info` 的 `maxmemory_policy`，区分 `noeviction` 与 `volatile-*` 下缺少可淘汰的 TTL 键。缺标签时写明策略待确认。`volatile-*` 下仍有 TTL 键时，写明具体淘汰条件待确认。
- 贴顶且淘汰增多、命中率下降时，结合调用方回源增加判断淘汰引发的缓存未命中。RSS 显著高于已用内存提示碎片或其他 RSS 开销，结合分配器碎片率验证。
- 从库链路转为断开时查重连日志。链路正常但 I/O 间隔、秒级 lag 或字节差持续扩大时查复制延迟。用同一进程生命周期内全量同步次数的样本差与同步日志核对是否反复全量同步。
- 慢日志条数可能达到容量后不再增长，用末条 ID 判断新增慢命令。少数命令耗时、出流量或输出缓冲同升时排查大 key。阻塞客户端还可能是阻塞式命令的正常等待，需核对命令。默认指标无法指出具体键名。
- 连接数接近上限是线索，用拒绝计数增长和 `max number of clients reached` 原文确认是否因连接打满而拒绝。连接池耗尽先核对调用方。仅有 `connection refused` 时，结合在线指标、运行时长和重启记录判断实例是否掉线。
- 延迟尖峰与 fork、RDB 保存或 AOF 重写发生时刻重合时，再看持续时间与失败日志。旧的成功快照不能解释后来的尖峰。fork 失败后核对当时的主机内存和 overcommit 设置。
- 缺日志原文、运行形态、策略、复制状态或采样覆盖时，写明缺哪项、还能确认什么。无数据不当成零。
- 客户端看到的每次调用都固定多出同一段时间、而实例自身的执行时间、等待和资源都正常时，不是实例内部的问题，按「接口延迟升高排查」技能里固定附加延迟的判断，指向客户端到实例之间的网络或代理路径。

## 需要人来做的后续
可由有授权的人只读补查 `INFO`、`CONFIG GET maxmemory-policy`、`SLOWLOG GET`、有限范围的 `SCAN` 与 `MEMORY USAGE`，确认策略、慢命令、具体大 key 和 TTL 分布，并核实主机的内存与 `vm.overcommit_memory`。
调整 `maxmemory`、淘汰策略、TTL、连接池或持久化配置，以及清理键、切换主从、重启实例，均需人确认并走审批或工单。
