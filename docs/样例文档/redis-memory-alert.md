---
type: Runbook
owner: 数据库组
updated: 2026-07-15
---

# Redis 内存告警处理

适用于 Redis 6.x / 7.x 的主从与哨兵部署。当告警 `redis_memory_used_bytes / redis_memory_max_bytes > 0.85`，或应用报 `OOM command not allowed when used memory > 'maxmemory'` 时，按本文处理。

## 1. 现象与影响

- 内存使用率持续上升并接近 `maxmemory`。
- 写命令返回 `OOM command not allowed when used memory > 'maxmemory'`（策略为 `noeviction` 时）。
- 命中率下降、响应变慢（正在大量淘汰 key，或发生了 swap）。
- 主机层面可能触发系统 OOM killer，导致 Redis 进程被杀。

> 注意：不要在生产实例上执行 `KEYS *`、`FLUSHALL`、`FLUSHDB`。`KEYS` 会阻塞单线程，`FLUSH*` 会清空全部数据。排查一律使用 `SCAN` 类命令。

## 2. 先看内存全貌：INFO memory

```bash
redis-cli -h 10.20.3.11 -p 6379 --no-auth-warning INFO memory
```

关键字段：

| 字段 | 含义 | 关注点 |
| --- | --- | --- |
| `used_memory` | Redis 分配器已分配的字节数 | 与 `maxmemory` 比较 |
| `used_memory_rss` | 操作系统看到的常驻内存 | 远大于 `used_memory` 说明碎片多 |
| `maxmemory` | 内存上限，0 表示无限制 | 无限制是风险项，应设置为机器内存的 60% 至 75% |
| `maxmemory_policy` | 超限时的策略 | 见第 3 节 |
| `mem_fragmentation_ratio` | `used_memory_rss / used_memory` | 见第 5 节 |
| `used_memory_dataset` | 数据本身占用 | 与总量比较判断开销 |
| `mem_clients_normal` | 客户端缓冲区占用 | 异常大说明有慢消费者或大查询 |

补充命令：

```bash
redis-cli INFO stats | grep -E 'evicted_keys|expired_keys|keyspace_hits|keyspace_misses'
redis-cli INFO keyspace
redis-cli CONFIG GET maxmemory
redis-cli CONFIG GET maxmemory-policy
```

## 3. 淘汰策略 maxmemory-policy

| 策略 | 行为 | 适用 |
| --- | --- | --- |
| `noeviction` | 不淘汰，写入报错 | 数据不可丢（如作为存储使用） |
| `allkeys-lru` | 对所有 key 做 LRU 淘汰 | 纯缓存场景，推荐 |
| `allkeys-lfu` | 对所有 key 做 LFU 淘汰 | 热点明显的缓存 |
| `volatile-lru` | 只淘汰设了过期时间的 key | 缓存与持久数据混用 |
| `volatile-ttl` | 优先淘汰剩余时间短的 key | 需要按过期时间排序 |

在线修改：

```bash
redis-cli CONFIG SET maxmemory-policy allkeys-lru
redis-cli CONFIG REWRITE
```

> 注意：把 `noeviction` 改成 `allkeys-lru` 前，必须确认该实例上没有不能丢的数据（如分布式锁、会话、计数器）。混用实例切换策略可能造成数据丢失，需业务方书面确认。

## 4. 排查大 key 与内存分布

### 4.1 redis-cli --bigkeys

```bash
redis-cli -h 10.20.3.11 --bigkeys -i 0.1
```

`-i 0.1` 表示每扫描 100 个 key 休眠 0.1 秒，减少对线上的影响。建议在从库上执行。Redis 6.0+ 还可使用 `--memkeys` 按内存统计。

### 4.2 MEMORY USAGE

```bash
redis-cli MEMORY USAGE user:session:100086 SAMPLES 5
redis-cli TYPE user:session:100086
redis-cli OBJECT ENCODING user:session:100086
redis-cli HLEN big:hash:example
redis-cli XLEN stream:events
```

### 4.3 按前缀统计（SCAN）

```bash
redis-cli --scan --pattern 'cache:order:*' -i 0.01 | head -100000 | wc -l
```

### 4.4 处置大 key

1. 禁止直接 `DEL` 大 key（会阻塞），改用 `UNLINK` 异步删除：`redis-cli UNLINK big:hash:example`。
2. 大 Hash / 大 List 分批删除：循环 `HSCAN` + `HDEL`（每批 500 个）。
3. 通知业务拆分大 key，例如按用户 ID 取模拆成多个小 Hash。
4. 阈值建议：String 超过 10 KB、集合类元素超过 5000 个即视为大 key。

## 5. 内存碎片：mem_fragmentation_ratio

| 比值 | 含义 | 处理 |
| --- | --- | --- |
| < 1.0 | 发生了 swap，内存不足 | 紧急：扩容或释放内存，检查 `vm.swappiness` |
| 1.0 至 1.5 | 正常 | 无需处理 |
| > 1.5 | 碎片较多 | 开启 `activedefrag` 或重启从库后切换 |

开启在线碎片整理（需要 jemalloc 编译的 Redis）：

```bash
redis-cli CONFIG SET activedefrag yes
redis-cli CONFIG SET active-defrag-ignore-bytes 100mb
redis-cli CONFIG SET active-defrag-threshold-lower 10
redis-cli CONFIG SET active-defrag-cycle-max 25
```

`active-defrag-cycle-max 25` 限制整理最多占用 25% 的 CPU。观察 `INFO memory` 中 `mem_fragmentation_ratio` 缓慢下降。若整理无效，采用"重启从库、主从切换、再重启原主库"的方式，不要直接重启主库。

## 6. 过期策略检查

Redis 采用惰性删除加定期删除。大量 key 同时过期时，会出现内存下降滞后。

```bash
redis-cli INFO keyspace
redis-cli INFO stats | grep -E 'expired_keys|expired_stale_perc'
redis-cli TTL cache:order:10001
```

检查项：

1. `INFO keyspace` 中 `keys` 远大于 `expires`，说明大量 key 没有设置过期时间，是内存只增不减的常见原因。
2. 要求业务写缓存必须带 TTL，并加上随机抖动（例如基础 TTL 加 0 至 300 秒），避免同时过期引起的缓存雪崩。
3. 临时回收：对确认可删除的前缀，用 `SCAN` 配合 `UNLINK` 小批量清理，并记录删除范围。

## 7. 扩容与降压

按代价从低到高：

1. 调整策略与清理：设置 `maxmemory-policy`、清理大 key、补齐 TTL。
2. 垂直扩容：提升 `maxmemory`。需先确认主机物理内存，且 `maxmemory` 不超过机器内存的 75%（留出 fork 做 RDB / AOF 重写的写时复制空间）。

```bash
redis-cli CONFIG SET maxmemory 12gb
redis-cli CONFIG REWRITE
```

3. 水平扩容：Redis Cluster 增加分片，使用 `redis-cli --cluster add-node` 与 `--cluster rebalance`，迁移期间需限速并避开业务高峰。
4. 读写分离：将读流量切到从库，缓解主库压力，但不会降低内存占用。

> 注意：提高 `maxmemory` 后若同机还有其他进程，要重新评估 OOM killer 风险。扩容变更需在工单中记录旧值与新值。

## 8. 验证与升级

验证项：

- `used_memory / maxmemory` 回落到 70% 以下。
- `evicted_keys` 增长速率平稳，业务命中率恢复。
- 主从复制 `master_link_status:up`，`INFO replication` 中 `master_repl_offset` 差距收敛。
- 应用错误日志中不再出现 `OOM command not allowed`。

升级：30 分钟内无法让使用率低于 90%，或出现 swap（`mem_fragmentation_ratio < 1`），升级给数据库组值班工程师；涉及切换主从的操作需数据库组负责人批准。
