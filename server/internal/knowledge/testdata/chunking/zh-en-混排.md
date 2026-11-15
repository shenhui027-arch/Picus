# MySQL 与 Kubernetes 混合环境运维笔记

## InnoDB 缓冲池调整

在 MySQL 8.0.36 上，`innodb_buffer_pool_size` 通常设置为物理内存的 60% 到 75%，e.g. 一台 64GB 内存的 10.20.3.11 数据库节点可以先设为 40G。该参数自 5.7 起支持在线调整，但调整过程会按 `innodb_buffer_pool_chunk_size` 乘以 `innodb_buffer_pool_instances` 的整数倍对齐，i.e. 设置值会被向上取整，所以实际值可能比你输入的略大。调整期间请观察 `Innodb_buffer_pool_resize_status`，确认状态变为 Completed resizing 之后再做下一步。如果发现 `Innodb_buffer_pool_reads` 的增长速率远高于 `Innodb_buffer_pool_read_requests` 的百分之一，说明命中率偏低，应当考虑继续增大缓冲池，或者检查是否存在全表扫描的慢查询。

## 连接数排查

当应用报错 Too many connections 时，先登录 10.20.3.11 执行 `SHOW GLOBAL STATUS LIKE 'Threads_connected'`，再对比 `max_connections` 的当前值，默认值 151 对生产环境来说通常偏小。需要注意，调大 `max_connections` 会增加每个线程占用的内存，因此要同时评估 `thread_stack`、`sort_buffer_size` 和 `join_buffer_size` 的取值。排查步骤如下：

1. 使用 `SHOW PROCESSLIST` 或者 `performance_schema.threads` 查看当前连接的来源主机和状态。
2. 按来源 IP 聚合连接数，找出占用最多的应用，例如 10.20.8.34 上的订单服务。
3. 检查该应用的连接池配置，确认 `maxPoolSize` 乘以实例数不超过数据库上限的百分之八十。
4. 如果存在大量处于 Sleep 状态且时间很长的连接，核对 `wait_timeout` 与 `interactive_timeout` 是否被合理设置。
5. 对确认泄漏的连接，使用 `KILL <thread_id>` 逐个清理，禁止一次性批量终止全部连接。
6. 临时调整 `SET GLOBAL max_connections = 600`，并在配置文件 /etc/mysql/conf.d/server.cnf 中同步修改，防止重启后失效。
7. 通知应用负责人修复连接池泄漏，并在事件单中登记根因。

## 数据目录迁移

当 /var/lib/mysql 所在磁盘空间不足时，可以把数据目录迁移到新挂载的 /data/mysql。迁移前必须先确认 `datadir` 与 AppArmor 或 SELinux 的策略保持一致，否则服务会因为权限问题无法启动。下面的步骤适用于单实例、非复制场景，e.g. 测试库或者只读报表库：

1. 执行 `systemctl stop mysqld`，确认进程已经完全退出，可用 `pgrep -a mysqld` 验证。
2. 使用 `rsync -aHAX --progress /var/lib/mysql/ /data/mysql/` 完整复制数据，保留属主、硬链接和扩展属性。
3. 修改 /etc/my.cnf 中的 `datadir=/data/mysql` 和 `socket=/data/mysql/mysql.sock`。
4. 如启用了 SELinux，运行 `semanage fcontext -a -t mysqld_db_t "/data/mysql(/.*)?"`，再执行 `restorecon -Rv /data/mysql`。
5. 启动服务 `systemctl start mysqld`，并查看 /var/log/mysqld.log 中是否有 ibdata1 相关错误。
6. 登录数据库，用 `SELECT @@datadir;` 核对新路径，抽查几张核心表的行数。
7. 观察一天，确认没有异常后，再把旧目录重命名为 mysql.bak.old，保留一周后删除。

## 集群升级前检查

把集群从 v1.28.9 升级到 v1.29.4 之前，建议先在预发布集群完整演练一遍，并确认所有插件版本兼容，如 CNI、CSI 以及 Ingress 控制器。升级前请核对以下事项：

- 控制面节点 10.20.1.5、10.20.1.6、10.20.1.7 的 etcd 健康状态正常，且最近一次快照不超过 24 小时。
- 业务命名空间中所有 Deployment 的 `replicas` 不少于 2，并配置了 PodDisruptionBudget。
- 没有使用已经被移除的 API，可以用 `kubectl get --raw /metrics` 查看 `apiserver_requested_deprecated_apis` 指标。
- 节点内核与容器运行时版本满足 kubelet v1.29.4 的最低要求，例如 containerd 1.7.x。
- 变更窗口内没有其他高风险发布，并且值班人员已经提前确认待命。

以上任何一项不满足，都应当先修复再继续，不要抱着先升级再说的心态，因为控制面一旦升级，回退的代价远高于预先检查。

## kubectl 日常诊断

排查 Pod 异常时，推荐的第一条命令是 `kubectl get pods -n shop -o wide --field-selector=status.phase!=Running`，它能快速筛出非运行状态的 Pod 并显示所在节点。接着用 `kubectl describe pod <name> -n shop` 查看 Events，重点关注 `FailedScheduling`、`ImagePullBackOff` 与 `OOMKilled` 三类原因。查看日志时加上 `--previous` 可以读取上一次崩溃容器的输出，再配合 `--since=30m --timestamps` 缩小时间范围。需要进入容器排查网络时，使用 `kubectl exec -it <name> -n shop -c app -- sh`，如果镜像里没有 curl，可以改用 `kubectl debug -it <name> --image=busybox:1.36 --target=app` 附加一个临时容器。最后别忘了用 `kubectl top pod --containers` 看资源占用，i.e. 判断是否由 limits 设置过低导致频繁被杀。

## 慢查询治理

慢查询日志默认关闭，生产环境建议开启：把 `slow_query_log` 设为 ON，`long_query_time` 设为 0.5，并将 `log_queries_not_using_indexes` 谨慎地开启，因为它在某些读多的库上会产生大量噪声。日志文件通常位于 /var/lib/mysql/slow.log，建议配合 pt-query-digest 3.5.7 做聚合分析，按总耗时排序后优先处理前十条。处理思路一般有三种：补充缺失的联合索引、改写查询避免函数作用于索引列、或者在业务侧加缓存。每一次索引变更都应当先在从库 10.20.3.12 上用 `EXPLAIN ANALYZE` 验证效果，再通过 online DDL 方式在主库执行，并留意 `ALGORITHM=INPLACE` 与 `LOCK=NONE` 是否被支持，否则大表上的变更可能阻塞写入。

## 复制延迟处理

主从复制延迟升高时，先在从库执行 `SHOW REPLICA STATUS\G`，关注 `Seconds_Behind_Source`、`Replica_IO_Running` 和 `Replica_SQL_Running` 三个字段。若 SQL 线程是瓶颈，可以把 `replica_parallel_workers` 调到 8 或 16，并设置 `replica_parallel_type=LOGICAL_CLOCK`，同时确认主库的 `binlog_transaction_dependency_tracking` 为 WRITESET，这样并行度才能真正提升。如果延迟集中在某一个大事务上，e.g. 一次性删除千万行数据，那么单靠调参帮助有限，应当推动业务把大事务拆分为每批 5000 行的小事务。另外，从库所在节点 10.20.3.12 的磁盘 IOPS 也值得检查，使用 `iostat -x 1 5` 观察 `%util` 是否长期接近 100。

## 配置文件管理

我们把所有数据库参数放在 Git 仓库 config.example.com/dba/mysql-conf 中管理，节点上只保留 /etc/mysql/conf.d/ 下由发布工具生成的文件，禁止直接手改。参数分三层：global 层放通用默认值，role 层区分 primary 与 replica，host 层只允许覆盖少数与硬件相关的项，如 `innodb_buffer_pool_size` 和 `innodb_io_capacity`。每次合并请求都会触发 lint，检查是否出现重复键、不支持的参数以及危险组合，e.g. `sync_binlog=0` 配合 `innodb_flush_log_at_trx_commit=2`。变更通过后由发布工具滚动下发，先从库后主库，每个节点之间间隔五分钟，期间如果监控出现异常，流水线会自动暂停并通知值班人员。
