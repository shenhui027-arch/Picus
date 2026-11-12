---
type: SOP
owner: 运维部
updated: 2026-06-24
---

# 数据库变更上线检查单

本 SOP 适用于生产 MySQL 的结构变更（DDL）与数据变更（DML）。所有生产库变更必须走变更单，并按本检查单逐项确认。违反本流程的变更视为未授权变更。

## 1. 变更分级与适用范围

| 级别 | 示例 | 审批要求 | 窗口 |
| --- | --- | --- | --- |
| 低 | 新增小表、新增注释、`INSERT` 少量配置数据 | 组长评审 | 工作时间 |
| 中 | 小表（< 100 万行）加列、加索引，影响行数 < 1 万的 `UPDATE` | 数据库组评审 + 业务负责人 | 低峰期 |
| 高 | 大表（>= 100 万行或 >= 5 GB）DDL、批量数据订正、改字符集、改主键 | 数据库组负责人 + 运维部经理 | 夜间变更窗口 |

> 注意：变更前不确定表大小时，一律按高级别处理。用下面语句确认：

```sql
SELECT table_name, table_rows, ROUND((data_length + index_length)/1024/1024) AS size_mb
FROM information_schema.tables
WHERE table_schema = 'order_db' AND table_name = 't_order';
```

## 2. 变更前：评审

评审内容：

1. SQL 脚本已入库版本管理，评审人至少一名数据库组成员。
2. 脚本中无 `SELECT *`、无不带 `WHERE` 的 `UPDATE` / `DELETE`。
3. 新增索引已用 `EXPLAIN` 验证被使用，且评估了写入放大。
4. 明确是否影响复制：大事务会造成从库延迟，批量 DML 必须分批（每批 1000 至 5000 行，批间隔 100 毫秒）。
5. 业务方确认应用代码兼容新旧两种结构（先扩展后收缩原则：先加列、再发版、最后删旧列）。

## 3. 变更前：备份与恢复验证

只有"验证过能恢复"的备份才算备份。

```bash
# 逻辑备份受影响的表
mysqldump -h 10.20.1.11 -u backup_ro -p --single-transaction --set-gtid-purged=OFF \
  --routines --triggers order_db t_order > /backup/order_db.t_order.$(date +%Y%m%d%H%M).sql

# 检查备份文件完整性
tail -n 3 /backup/order_db.t_order.*.sql   # 末尾应有 "Dump completed"
```

恢复验证：

1. 在隔离的测试实例上导入备份：`mysql -h 10.20.9.21 -u restore_test -p order_db < t_order.sql`。
2. 对比行数与校验和：`SELECT COUNT(*) FROM t_order;`、`CHECKSUM TABLE t_order;`。
3. 记录恢复耗时，作为回滚时间预估的依据。

大库推荐使用物理备份（`xtrabackup`）并确认最近一次全量备份不超过 24 小时。

## 4. 变更前：大表 DDL 与锁等待评估

### 4.1 选择工具

| 场景 | 方式 | 说明 |
| --- | --- | --- |
| 小表，且 8.0 支持 `ALGORITHM=INSTANT` | 原生 DDL | 加列（末尾）可瞬时完成 |
| 大表加索引、改列类型 | `gh-ost` 或 `pt-online-schema-change` | 影子表迁移，不长时间锁表 |
| 无法在线完成的操作 | 停机窗口 | 需业务公告 |

gh-ost 示例（先 `--dry-run`，确认后换成 `--execute`）：

```bash
gh-ost \
  --host=10.20.1.12 --port=3306 --user=ghost_ops --ask-pass \
  --database=order_db --table=t_order \
  --alter="ADD COLUMN remark VARCHAR(255) NOT NULL DEFAULT ''" \
  --max-load=Threads_running=25 --critical-load=Threads_running=100 \
  --chunk-size=1000 --max-lag-millis=1500 \
  --verbose --dry-run
```

pt-online-schema-change 示例：

```bash
pt-online-schema-change --alter "ADD INDEX idx_user_created (user_id, created_at)" \
  D=order_db,t=t_order,h=10.20.1.11 --user=pt_ops --ask-pass \
  --max-load Threads_running=25 --critical-load Threads_running=100 \
  --chunk-size 1000 --dry-run
```

### 4.2 锁等待评估

DDL 开始和结束时都需要短暂获取元数据锁（MDL）。如果表上有长事务，DDL 会排队，并阻塞之后所有对该表的查询。

```sql
SELECT trx_id, trx_started, TIMESTAMPDIFF(SECOND, trx_started, NOW()) AS age_s, trx_mysql_thread_id
FROM information_schema.innodb_trx ORDER BY trx_started LIMIT 5;

SET SESSION lock_wait_timeout = 5;   -- DDL 会话中设置，拿不到锁就放弃
```

存在超过 60 秒的事务时，不要开始 DDL，先联系事务所属业务处理。

## 5. 变更前检查单

| 序号 | 检查项 | 通过标准 | 执行人确认 | 复核人确认 |
| --- | --- | --- | --- | --- |
| 1 | 变更单已审批 | 审批状态为通过 | 是 / 否 | 是 / 否 |
| 2 | SQL 脚本已评审 | 评审记录存在 | 是 / 否 | 是 / 否 |
| 3 | 备份完成 | 备份文件时间在变更前 24 小时内 | 是 / 否 | 是 / 否 |
| 4 | 恢复验证完成 | 测试实例恢复成功并记录耗时 | 是 / 否 | 是 / 否 |
| 5 | 大表 DDL 工具已演练 | `--dry-run` 通过 | 是 / 否 | 是 / 否 |
| 6 | 无长事务 | `innodb_trx` 无超 60 秒事务 | 是 / 否 | 是 / 否 |
| 7 | 复制延迟正常 | `Seconds_Behind_Source` 小于 1 | 是 / 否 | 是 / 否 |
| 8 | 磁盘余量充足 | 剩余空间大于表大小的 2.5 倍 | 是 / 否 | 是 / 否 |
| 9 | 回滚脚本就绪 | 回滚 SQL 已评审 | 是 / 否 | 是 / 否 |
| 10 | 业务方在线待命 | 已确认联系人 | 是 / 否 | 是 / 否 |

## 6. 变更中：执行与观察

1. 在变更窗口内开始，先通知业务群"变更开始"。
2. 记录基线值（变更前 30 分钟的均值）：`Threads_connected`、每分钟慢查询数（`Slow_queries` 增量）、复制延迟（`Seconds_Behind_Source`）、CPU、`Threads_running`。
3. 执行变更，每一步保存输出。
4. 每 2 分钟观察一次关键指标。出现以下情况立即暂停（gh-ost 可通过 socket 发送 `throttle`）：
   - `Threads_running` 连续 3 次超过 25；
   - 复制延迟超过 10 秒；
   - 应用错误率高于 1%。

```bash
echo throttle | nc -U /tmp/gh-ost.order_db.t_order.sock
echo no-throttle | nc -U /tmp/gh-ost.order_db.t_order.sock
```

## 7. 上线后 15 分钟观察与回滚阈值

变更完成后必须连续观察 15 分钟，每分钟采样。观察对象为 MySQL 的三项指标，并与变更前基线比较：

| 指标 | 采集方式 | 回滚阈值 |
| --- | --- | --- |
| 连接数 | `SHOW GLOBAL STATUS LIKE 'Threads_connected'` | 超过基线 2 倍 |
| 慢查询数 | `Slow_queries` 每分钟增量 | 超过基线 2 倍 |
| 复制延迟 | `SHOW REPLICA STATUS` 的 `Seconds_Behind_Source` | 超过基线 2 倍 |

> 注意：规则是"任一项超过基线两倍即回滚"，不需要等多项同时超标。基线值在变更前记录在变更单中；若基线为 0，则以绝对值（连接数增加 100、慢查询每分钟 20 条、延迟 5 秒）作为触发线。

同时检查应用侧：接口错误率、P99 延迟、订单量等业务指标。

## 8. 回滚预案

| 变更类型 | 回滚方式 | 预计耗时 |
| --- | --- | --- |
| gh-ost 迁移未切换 | 终止进程并清理 `_t_order_gho`、`_t_order_ghc` 影子表 | 1 分钟 |
| gh-ost 已切换 | 反向执行 alter，或用 `--cut-over` 前保留的 `_t_order_del` 旧表改名换回 | 10 分钟 |
| 加列 / 加索引 | `ALTER TABLE ... DROP COLUMN / DROP INDEX` | 取决于表大小 |
| 数据订正 | 执行预先生成的反向 SQL，或从备份恢复受影响行 | 视行数 |
| 无法回滚 | 从备份恢复，需业务停写 | 参考恢复验证耗时 |

回滚决策人：变更执行人提议，数据库组值班工程师批准。回滚后保留现场信息（`SHOW PROCESSLIST` 输出、慢日志片段）用于复盘。

## 9. 变更完成与复盘

1. 通知业务群"变更完成"，在变更单中记录结束时间、实际耗时、观察结果。
2. 清理影子表和临时备份，保留正式备份至少 7 天。
3. 变更失败或回滚的，3 个工作日内提交复盘，内容包括直接原因、检查单遗漏点、改进措施。
