---
name: mongodb-troubleshooting
description: "MongoDB 副本集成员掉线、复制落后、连接余量低或操作变慢时，用 hello、replica status 的 term、心跳和 optimeDate 核对角色与位点，再查 current ops、锁和连接创建速率。WiredTiger 缓存或存储告警时，对照 eviction、脏页、cgroup 限额和数据及索引占用。"
compatibility: "mongodb >=4.4 <9"
metadata:
  category: "数据库"
  description.en: "For MongoDB member loss, replica lag, low connection headroom or slow ops, compare hello, replica status, term, heartbeats and optimeDate. Check current ops, locks and connection churn, or WiredTiger eviction, dirty data, cgroup limits and disk use."
  description.zh-TW: "MongoDB 複本集成員離線、複寫落後、連線餘裕低或操作變慢時，用 hello、replica status 的 term、心跳和 optimeDate 核對角色與位點，再查 current ops、鎖與連線建立速率。WiredTiger 快取或儲存告警時，對照 eviction、髒頁、cgroup 限額和資料及索引占用。"
  picus-tools: "get_topology get_metric_capabilities query_promql log_overview log_samples query_logql"
  title: "MongoDB 排查"
  title.zh-TW: "MongoDB 故障診斷"
  title.en: "MongoDB troubleshooting"
---

## 适用场景

MongoDB 连接数接近上限、操作延迟升高、副本集成员落后或存储告警时，先确定受影响的节点和数据库。

## 步骤

### 实例角色、副本集与复制

用 `mongodb.hello`、`mongodb.build_info` 核对实例角色和版本。仅在副本集成员上用 `mongodb.replica_status` 比较同一时间段的 term、成员健康、心跳和 optimeDate；相同的 optimeDate 也可能是主库一段时间没有写入。复制落后时用 `mongodb.repl` 核对副本集配置与上报的复制位点，再对照 `mongodb.flow_control`、磁盘和网络指标。未初始化与已经失去多数需要分别记录。

### 连接与慢操作

用 `mongodb.connections` 查看 current、available 和 totalCreated 的增量。totalCreated 高可能是频繁重连，连接计数也包含内部连接。用 `mongodb.current_ops` 核对等待锁或持续运行的操作，并查看 `mongodb.locks`、`mongodb.workload` 的计数增量。一次快照的空结果表示该次采样没有命中筛选条件。直连 mongod 时，可用 `mongodb.top` 比较两次采样之间各集合操作次数和耗时的增量。

### 缓存与存储

用 `mongodb.wiredtiger_cache` 核对缓存上限、脏数据和应用线程参与驱逐的变化；常驻内存高时结合 cgroup 限额与驱逐。用 `mongodb.db_stats` 查登记库的存储及索引字节，结合文件系统使用量。异常关闭后大小和计数可能暂时失准。

### 启动与权限

用 `mongodb.startup_options` 查监听、缓存和副本集配置摘要，用 `mongodb.parameters` 核对 FCV 等参数。用 `mongodb.connection_status` 确认诊断账号实际权限。用 `mongodb.get_log` 按级别、组件和事件编号定位启动警告或近期事件。用 `run_skill_tool` 按 `load_skill` 返回的目录操作名调用，多连接时指定 `connection`；固定操作失败时用 `mongodb_command` 改选白名单命令、章节或参数名。oplog 窗口和分片配置需要另取证据。

## 判断依据

连接余量持续偏低且长操作或锁等待增加时，核对两者的时间关系。复制延迟结合主从位点差、心跳新鲜度和成员状态判断。缓存压力结合驱逐增量与内存限额判断。

- 目标副本集成员健康、位点差未扩大时，只记录该副本集在已采样窗口内未见复制异常。无写入的窗口注明写入量。

## 需要人来做的后续

由 DBA 补查 oplog 窗口、分片配置或诊断账号授权。调整副本集和终止操作须经审批。
