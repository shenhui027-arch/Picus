---
name: redis-troubleshooting
description: "Redis 或 Valkey 出现 OOM command not allowed、evicted_keys 增长、SLOWLOG 出现慢命令、复制断开或 RDB／AOF 失败时，查 maxmemory、淘汰、blocked_clients、复制位点和 fork，核对实例及异常时间。maxclients 拒绝或应用连接池耗尽时，选 db-connections 确认限制层。"
compatibility: "redis >=5.0"
metadata:
  category: "数据库"
  description.en: "For Redis or Valkey OOM command not allowed, evicted_keys, SLOWLOG, replica disconnects or RDB/AOF failures, compare maxmemory, blocking, replica offsets and fork timing. Use db-connections to locate maxclients rejection or pool exhaustion."
  description.zh-TW: "Redis 或 Valkey 出現 OOM command not allowed、evicted_keys 增加、SLOWLOG 顯示指令變慢、複寫中斷或 RDB／AOF 失敗時，查 maxmemory、淘汰、blocked_clients、複寫位點與 fork，核對執行個體和異常時間。maxclients 拒絕或應用程式連線池耗盡時，用 db-connections 確認限制層級。"
  picus-tools: "get_metric_capabilities query_promql log_overview log_samples query_logql get_restarts query_kube query_devices get_topology search_knowledge"
  title: "Redis 故障排查"
  title.en: "Redis troubleshooting"
  title.zh-TW: "Redis 故障排查"
---
## 适用场景

适用于 Redis 5.0 及以上和 Valkey 7.2 及以上。Valkey 以 valkey_version 判断可用操作。
Redis 响应变慢，应用读写报错，或内存、复制、连接数、持久化告警。

## 步骤
1. 用 `get_metric_capabilities` 看主机、容器、Pod、进程的采集口径，再用 `query_promql(instant=true)` 发现 Redis 指标。先分组查，结果截断时缩小指标名范围。
   - 内存与实例 `count by (__name__) ({__name__=~"redis_(instance_info|up|uptime_in_seconds|memory_(used|used_rss|max)_bytes|mem_not_counted_for_eviction_bytes|mem_fragmentation_ratio|allocator_frag_ratio|db_keys(_expiring)?|(evicted|expired)_keys_total|keyspace_(hits|misses)_total|errors_total)"})`。
   - 复制 `count by (__name__) ({__name__=~"redis_(master_(link_up|last_io_seconds_ago|repl_offset|sync_in_progress)|connected_slaves|connected_slave_(lag_seconds|offset_bytes)|replica_resyncs_full)"})`。
   - 慢命令、连接与持久化 `count by (__name__) ({__name__=~"redis_(slowlog_(length|last_id)|last_slow_execution_duration_seconds|commands_(total|duration_seconds_total|rejected_calls_total)|blocked_clients|net_output_bytes_total|client_recent_max_output_buffer_bytes|connected_clients|config_maxclients|max_clients|rejected_connections_total|rdb_.*|aof_.*|latest_fork_usec)"})`。
2. 查 `redis_instance_info` 的 `redis.role`、`tcp_port`、`maxmemory_policy`（有则用），查看序列的 `instance`、`job`、主机和环境标签。用 `get_topology(node=<已知服务、实例或主机>)` 对齐 Redis 地址、调用方、主从节点和运行形态。`instance` 可能是 exporter 地址。下文给出裸查询，执行时给每个选择器加现场标签，在起点前后用 `lookback_minutes` 或 `start`、`end` 查趋势。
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

### 用操作核对

- **内存与淘汰**。used_memory 与 maxmemory 对照；evicted_keys 增长才证明淘汰，RSS 高同时核对分配器碎片。用 `redis.info`、`redis.memory_stats`、`redis.settings` 核对。
- **慢命令和疑似大键阻塞**。看 duration_us、cmd 和事件/分位数；慢日志不含排队和网络时间，工具无法确认具体大键。用 `redis.slowlog`、`redis.latency` 核对。Redis 7.0 及以上或 Valkey 再查 `redis.command_latency`。
- **连接与输出缓冲**。connected_clients、rejected_connections 和 omem/oll 共同判断。blocked_clients 可来自正常的阻塞消费。用 `redis.info`、`redis.client_list`、`redis.settings` 核对。
- **复制**。核对 role、链路状态、偏移与全量同步；差的是字节，与写入速率一起解释。用 `redis.role`、`redis.info` 核对。
- **持久化**。对照 rdb_last_bgsave_status、aof_last_bgrewrite_status、aof_last_write_status 与 latest_fork_usec；正在 fork 后后台保存并不代表失败。用 `redis.info`、`redis.settings` 核对。
- **槽位与节点状态**。先看 cluster_enabled，再看 cluster_state、槽位 fail 和节点 flags/link；ASK 可能是正常迁移。用 `redis.cluster_mode`、`redis.cluster_health`、`redis.cluster_nodes` 核对。
- **关键配置**。核对逐项内存策略、连接限制、输出缓冲、慢日志/延迟阈值和 RDB/AOF。用 `redis.settings` 核对。

大键只能根据慢命令和延迟推断，现有操作不会扫描键。慢日志耗时是服务端命令执行时间。

## 自带工具

- 认证和权限拒绝分开核对。Redis 6.0 起可查 `redis.acl_log`，6.2 起可比较 `redis.error_stats` 的增量。Valkey 也可用这两项。Redis 8 可用 `redis.key_sizes`、`redis.io_threads`。Valkey 8.1 起可用 `redis.commandlog` 看大请求和大响应。
- 用 `redis.latency_history` 对照 fork、fsync、过期等事件，用 `redis.client_list_by_type` 缩小连接范围。Redis 7.0 及以上或 Valkey 的集群节点可用 `redis.cluster_shards`、`redis.cluster_links`。

用 `run_skill_tool` 按 `load_skill` 返回的工具名调用，多连接时指定 `connection`。结果带组件和版本。失败时按目标版本用 `redis_command` 改写只读诊断。诊断持续失败时，记录版本、错误和缺少的证据。

### 版本差异

| 版本 | 差异 |
|---|---|
| 5.x | 连接认证使用实例口令。延迟事件需预先配置阈值。 |
| 6.x | 具备 ACL，连接明细可结合支持的用户字段核对。 |
| 7.x | 新增按命令延迟分位，AOF 改为目录内多文件。持续看子进程和写入结果。 |
| Redis 7.4 | 补充 watch、Pub/Sub 客户端和哈希表开销统计，按实例版本核对字段。 |
| Redis 8.x | 增加线程和键大小分布。慢日志解析兼容末尾新增字段。 |
| Valkey 7.2、8.x、9.x | 从 Redis 7.2 分叉。8.0 支持 primary 连接类型，8.1 增加 COMMANDLOG。9.x 的复制和连接字段继续演进。 |

## 判断依据
- 用量接近 `maxmemory` 是线索。有 `redis_mem_not_counted_for_eviction_bytes` 时，从 `redis_memory_used_bytes` 扣除这部分再比上限。用客户端 `OOM command not allowed` 原文确认拒写。淘汰速率为零时，查 `redis_instance_info` 的 `maxmemory_policy`，区分 `noeviction` 与 `volatile-*` 下缺少可淘汰的 TTL 键。缺标签时写明策略待确认。`volatile-*` 下仍有 TTL 键时，写明具体淘汰条件待确认。
- 贴顶且淘汰增多、命中率下降时，结合调用方回源增加判断淘汰引发的缓存未命中。RSS 显著高于已用内存提示碎片或其他 RSS 开销，结合分配器碎片率验证。
- 从库链路转为断开时查重连日志。链路正常但 I/O 间隔、秒级 lag 或字节差持续扩大时查复制延迟。用同一进程生命周期内全量同步次数的样本差与同步日志核对是否反复全量同步。
- 慢日志条数可能达到容量后不再增长，用末条 ID 判断新增慢命令。阈值为负、保留条数为零或无法读配置时，慢日志缺项。少数命令耗时、出流量或输出缓冲同升时排查大 key。阻塞客户端还可能是阻塞式命令的正常等待，需核对命令。默认指标无法指出具体键名。
- 连接数接近上限是线索，用拒绝计数增长和 `max number of clients reached` 原文确认是否因连接打满而拒绝。连接池耗尽先核对调用方。仅有 `connection refused` 时，结合在线指标、运行时长和重启记录判断实例是否掉线。
- 延迟尖峰与 fork、RDB 保存或 AOF 重写发生时刻重合时，再看持续时间与失败日志。旧的成功快照不能解释后来的尖峰。fork 失败后核对当时的主机内存和 overcommit 设置。
- 缺日志原文、运行形态、策略、复制状态或采样覆盖时，写明缺哪项、还能确认什么。无数据不当成零。
- 客户端看到的每次调用都固定多出同一段时间、而实例自身的执行时间、等待和资源都正常时，不是实例内部的问题，按「接口延迟升高排查」技能里固定附加延迟的判断，指向客户端到实例之间的网络或代理路径。

- 碎片率在负载降下来以后容易偏高，结合 allocator 指标与历史峰值。淘汰看 evicted_keys 的增量，持久化看 fork 和 fsync 事件是否与延迟同窗。
- latency-monitor-threshold 为零时没有历史事件可取，latency-tracking 关闭时没有命令分位。错误洪水后 errorstats 也可能停采。用键大小分布判断尺寸范围，用命令资源日志区分慢执行与大请求、响应。
- 目标实例在窗口内无新增拒绝、淘汰和持久化失败，所查复制链路状态稳定时，只记录各已覆盖方向未见异常。

## 需要人来做的后续
可由有授权的人只读补查 `INFO`、`CONFIG GET maxmemory-policy`、`SLOWLOG GET`、有限范围的 `SCAN` 与 `MEMORY USAGE`，确认策略、慢命令、具体大 key 和 TTL 分布，并核实主机的内存与 `vm.overcommit_memory`。
调整 `maxmemory`、淘汰策略、TTL、连接池或持久化配置，以及清理键、切换主从、重启实例，均需人工确认并走审批或工单。

## 参考

- [Redis INFO](https://redis.io/docs/latest/commands/info/)
- [延迟监控](https://redis.io/docs/latest/operate/oss_and_stack/management/optimization/latency-monitor/)
- [Valkey INFO](https://valkey.io/commands/info/)
- [COMMANDLOG](https://valkey.io/commands/commandlog-get/)
