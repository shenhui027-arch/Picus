---
type: Runbook
owner: 平台组
updated: 2026-09-03
---

# Linux 磁盘写满的排查与清理

适用于 CentOS / Rocky / Ubuntu 物理机与虚拟机。当监控告警 `disk_used_percent > 85%`、应用报 `No space left on device`，或写日志、写临时文件失败时，按本文处置。

## 1. 现象与影响

常见现象：

- 应用或数据库日志出现 `No space left on device`（errno 28）。
- `touch /tmp/x` 失败，或 `systemctl restart` 因无法写 PID 文件而失败。
- MySQL 报 `Error writing file ... (Errcode: 28)`，Redis 持久化失败并拒绝写入（`MISCONF`）。
- 注意：`df -h` 显示还有空间，但仍报同样错误，通常是 inode 耗尽（见第 3 节）。

影响：根分区写满会使 sshd、cron、journald 异常，严重时无法登录；数据分区写满会直接导致业务写入失败。

> 注意：清理的第一原则是"先确认再删除"。不要在不清楚文件用途时直接 `rm -rf`，尤其不要动 `/var/lib/mysql`、`/var/lib/docker/overlay2`、`/data` 下的数据目录。

## 2. 第一步：确认哪个分区满了

```bash
df -h
df -hT | grep -v tmpfs
```

输出示例：

```text
Filesystem      Size  Used Avail Use% Mounted on
/dev/vda1        50G   49G  1.0G  98% /
/dev/vdb1       500G  210G  290G  42% /data
```

要点：

1. 关注 `Use%` 最高的挂载点，后续只在这个挂载点内排查。
2. `Avail` 可能小于 `Size - Used`，因为 ext4 默认为 root 预留 5% 空间（见第 8 节）。
3. 同时看 `df -i`（第 3 节），两者都要看。

## 3. inode 耗尽

`Use%` 不高却写不进去，检查 inode：

```bash
df -i
```

如果 `IUse%` 达到 100%，说明小文件过多（常见于 session 文件、邮件队列、`/tmp`、监控 agent 的缓存目录）。定位文件数最多的目录：

```bash
for d in /var/* /tmp /home/*; do
  echo "$(find "$d" -xdev 2>/dev/null | wc -l) $d"
done | sort -rn | head
```

处置：对确认无用的小文件目录按时间清理，避免一次性 `rm -rf *` 触发参数过长：

```bash
find /var/spool/example-queue -type f -mtime +7 -delete
```

## 4. 用 du 定位大文件与大目录

只统计当前分区（`-x` 不跨文件系统），逐层向下：

```bash
du -xh --max-depth=1 / 2>/dev/null | sort -rh | head -15
du -xh --max-depth=1 /var 2>/dev/null | sort -rh | head -15
```

直接找大文件：

```bash
find / -xdev -type f -size +500M -printf '%s\t%p\n' 2>/dev/null | sort -rn | head -20
```

常见的"占空间大户"：

| 路径 | 典型原因 | 处置方向 |
| --- | --- | --- |
| `/var/log` | 日志未轮转或某服务刷日志 | 第 6 节 logrotate |
| `/var/log/journal` | systemd journal 无上限 | `journalctl --vacuum-size` |
| `/var/lib/docker` | 无用镜像、停止的容器、容器日志 | 第 7 节 |
| `/tmp`、`/var/tmp` | 临时文件未清理 | 按时间清理 |
| `/home/*/` | core dump、临时导出文件 | 联系文件属主确认 |

## 5. 已删除但仍被占用的文件（lsof +L1）

现象：`rm` 了大日志，`df -h` 的 `Used` 却没有下降，而 `du` 统计的总量远小于 `df`。原因是进程仍持有该文件的句柄，空间要到进程关闭文件才会释放。

```bash
lsof +L1 | grep -i deleted
lsof -nP +L1 | awk '$7 > 100000000 {print $1, $2, $7, $9}'
```

输出中的 `SIZE/OFF` 列即占用大小，`PID` 为持有进程。

处置选项，按风险从低到高：

1. 优先让应用自己重新打开日志：`kill -HUP <pid>`（Nginx 用 `nginx -s reopen`）。
2. 不能重新打开时，通过 `/proc` 直接清空被删除的文件，不需要重启进程：

```bash
# 其中 <pid> 和 <fd> 来自 lsof 输出
: > /proc/<pid>/fd/<fd>
```

3. 以上均不可行时，才在业务低峰期重启对应进程。

> 注意：以后清理日志不要用 `rm`，而应使用 `truncate -s 0 /var/log/app/app.log`，这样不会产生"已删除仍占用"的问题。

## 6. 日志轮转 logrotate

检查是否已配置，并手动验证：

```bash
ls /etc/logrotate.d/
logrotate -d /etc/logrotate.d/app-example     # 仅演练，不执行
logrotate -f /etc/logrotate.d/app-example     # 强制执行一次
```

推荐配置示例：

```text
/var/log/app-example/*.log {
    daily
    rotate 14
    maxsize 500M
    compress
    delaycompress
    missingok
    notifempty
    copytruncate
}
```

说明：`copytruncate` 适合无法响应 `HUP` 信号的应用，代价是轮转瞬间可能丢极少量日志。logrotate 由 `/etc/cron.daily/logrotate` 或 systemd timer 触发，若日志增长极快，需要把 `daily` 换成 `hourly` 并放入 `/etc/cron.hourly`。

systemd journal 的清理：

```bash
journalctl --disk-usage
journalctl --vacuum-size=500M
journalctl --vacuum-time=14d
```

要永久限制，在 `/etc/systemd/journald.conf` 设置 `SystemMaxUse=500M` 后执行 `systemctl restart systemd-journald`。

## 7. Docker 镜像与容器清理

先看占用情况：

```bash
docker system df
docker ps -a --filter status=exited
```

安全的清理顺序：

```bash
docker container prune -f          # 删除已停止容器
docker image prune -f              # 仅删除 dangling 镜像
docker image prune -a --filter "until=720h" -f   # 删除 30 天前且未被使用的镜像
docker builder prune --filter "until=168h" -f
```

> 注意：不要在生产节点上执行 `docker system prune -a --volumes`，它会删除未被容器引用的数据卷，可能造成数据丢失。

容器日志过大时，检查 `/etc/docker/daemon.json` 是否限制了日志大小：

```json
{
  "log-driver": "json-file",
  "log-opts": { "max-size": "100m", "max-file": "5" }
}
```

修改后仅对新建容器生效，需重建容器。

## 8. 预留空间与告警阈值

- ext4 默认预留 5%。大容量数据盘（如 2TB）可降到 1%：`tune2fs -m 1 /dev/vdb1`。根分区不建议低于 3%。
- 建议告警阈值：

| 级别 | 空间使用率 | inode 使用率 | 响应要求 |
| --- | --- | --- | --- |
| 提示 | 75% | 75% | 工作时间内处理 |
| 警告 | 85% | 85% | 30 分钟内响应 |
| 紧急 | 95% | 95% | 立即响应，必要时升级至平台组值班 |

- 增长预测：监控使用 `predict_linear(node_filesystem_avail_bytes[6h], 24*3600) < 0` 提前预警。
- 扩容路径：云盘在线扩容后执行 `growpart /dev/vda 1` 与 `resize2fs /dev/vda1`（XFS 用 `xfs_growfs /`）。

## 9. 升级与记录

- 15 分钟内无法腾出至少 10% 空间，升级给平台组值班工程师。
- 如涉及数据库数据目录，同时通知数据库组，禁止自行删除 binlog 或数据文件；清理 binlog 必须用 `PURGE BINARY LOGS`。
- 在工单中记录：告警时间、分区、清理对象与大小、操作人、根因与后续改进项（轮转、限额、扩容）。
