---
name: db-connections
description: "连接数触顶或应用池取连接超时时，按占用、上限、排队和拒绝定位应用池、PgBouncer、ProxySQL 或数据库限制，核对占用来源。查 Too many connections、max_connections、remaining connection slots are reserved、too many clients already、max number of clients reached。MySQL 实例的 InnoDB 资源异常选 mysql-troubleshooting。"
metadata:
  picus-alerts: "MysqlConnectionsHigh, PostgresConnectionsHigh, RedisRejectingConnections, *ConnectionPoolExhausted"
  category: "数据库"
  description.en: "Locate the connection limit and holders across app pools, PgBouncer, ProxySQL, and databases on pool exhaustion, Too many connections, reserved slots, or maxclients errors. Use mysql-troubleshooting for MySQL instance resource pressure."
  description.zh-TW: "連線數達上限或應用程式連線池取得連線逾時時，依占用、上限、排隊和拒絕定位限制在應用程式連線池、PgBouncer、ProxySQL 或資料庫，核對占用來源。查 Too many connections、max_connections、remaining connection slots are reserved、too many clients already、max number of clients reached。MySQL 執行個體的 InnoDB 資源異常用 mysql-troubleshooting。"
  picus-tools: "query_promql log_overview log_samples query_logql query_traces get_trace query_devices search_knowledge"
  title: "数据库连接数打满"
  title.en: "Database connection exhaustion"
  title.zh-TW: "資料庫連線數達上限"
---
## 适用场景

先用 `get_service_overview` 咨询 `trace_metrics`，将下面的指标名、服务标签和匹配器占位符替换为它返回的字段。直方图的 `duration_unit=ms` 时，把分位数除以 1000 再报秒数。
MySQL 报 `Too many connections`，PostgreSQL 报 `remaining connection slots are reserved` 或 `sorry, too many clients already`，Redis 报 `max number of clients reached`，或应用连接超时、连接数持续接近上限。

## 步骤
1. 用 `log_overview` 查连接报错的新模板和突增模板。已知报错服务时传 `service`（会扩展依赖），否则用 `all=true`。用 `start`、`end`、`baseline_start`、`baseline_end` 给出异常前后等长且有界的 RFC3339 窗口。用 `log_samples(ref=<sample_ref>)` 取原文，或用 `query_logql` 在明确的 `start`、`end` 内查 `{<Loki 服务标签>=~".+"} |~ "(?i)too many connections|remaining connection slots are reserved|too many clients already|max number of clients reached|pool|connection refused"`。
2. 用 `query_promql` 按现场标签对齐同一实例、同一时间窗的已用、上限、活跃和被拒证据。
   - MySQL：`mysql_global_status_threads_connected`、`mysql_global_variables_max_connections`、`mysql_global_status_threads_running`、`rate(mysql_global_status_aborted_connects[5m])`。最后一项包括其他连接失败，结合报错确认拒绝原因。
   - PostgreSQL：用 `pg_stat_database_numbackends` 核对各库占用，用 `pg_stat_activity_count` 拆状态与来源（collector 排除自身），分别看 `active`（含等待会话）和 `idle in transaction`。用 `pg_settings_max_connections` 按版本及连接角色扣除适用的 `pg_settings_superuser_reserved_connections` 和 `pg_settings_reserved_connections`（有则用）。被拒以第 1 步日志为准，曲线未贴顶时仍可能在采样间隙突发耗尽。
   - Redis：`redis_connected_clients` 看普通客户端，复制连接（`redis_connected_slaves`）也占 `maxclients`。用 `redis_config_maxclients`（或 `redis_max_clients`）看上限，`redis_active_clients` 看活跃，缺该指标时写明活跃数未知。用 `redis_blocked_clients` 单列等待阻塞命令的客户端，用 `rate(redis_rejected_connections_total[5m])` 看被拒。
   - 经 PgBouncer、ProxySQL 等连接池中间件时，客户端面对的连接上限在中间件一侧。用中间件自身的占用、排队、拒绝和容量指标核对，缺项由人确认。
3. 日志有 `trace_id` 时用 `get_trace(trace_id=<ID>)`。否则在故障窗口用 `query_traces` 按 `service`、`start`、`end` 和 `min_duration_ms` 抽样，再用返回的 ID 取链路详情。长时间的数据库调用可以支持慢查询或等待的线索，连接池占用需要日志、指标或人确认。
4. 用 `query_promql` 查看流量变化，按同一 `service_label`、`service_namespace`、`deployment_environment` 筛选 `<inbound_matcher>` 的 `<span_requests>`，用 `sum(rate(...[5m]))` 得到入口请求每秒。发布时间由变更记录或人确认。
5. 已知数据库运行主机时，用 `query_devices` 查最近一次资源快照和上报时间。用 `search_knowledge` 查连接池配置规范。

## 判断依据
- 连接数随流量上涨时，核对数据库容量与客户端的连接池配置。
- 连接数缓慢爬升不回落时，优先核实空闲占用或连接泄漏；连接突满且伴随慢查询时，核实长时间占用或等待。
- PostgreSQL 中 `idle in transaction` 占多数时，按「PostgreSQL 故障排查」的长事务方向查；Redis 阻塞客户端升高时，按「Redis 故障排查」查阻塞来源。
- 只有日志或链路样本时，引用现有证据，把连接的具体持有方或配置列为需要人确认。
- 连接有余量、拒绝计数未增加且相应日志有覆盖时，只记录该连接层在窗口内未见耗尽。

## 需要人来做的后续
调整实例或连接池的连接容量、改连接池参数、重启应用、终止空闲连接都会改动环境，只作建议，需走审批或工单。
