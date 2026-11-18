# Edge 改造：CentOS 7.9 真机验证清单

对象：内核 3.10、systemd 219、cgroup v1、SELinux enforcing 的主机，每台已用改造前的发布包装好 Edge（以下称旧 Edge）。平台用本轮改造后的发布包。每项写明怎么做和看什么，结果记在本文件末尾的表里。

## 一、平台升级不触碰 Edge

1. 记下每台主机：`/usr/local/bin/picus-edge version`、`sha256sum /usr/local/bin/picus-edge /var/lib/picus-edge/credential.json`、`systemctl cat picus-edge`。
2. 用新发布包 `install.sh upgrade` 升级平台。
3. 看：
   - [ ] 三台主机上述三项输出与升级前逐字相同；`systemctl status picus-edge` 未重启（Active since 不变）。
   - [ ] 设备页三台都在线，版本是旧 Edge 的版本，「协议 1」，不出现「需要升级 Edge」。
   - [ ] 设备页出现「可升级到 1.0.x」（推荐版本比旧版本新时）；旧 Edge 不上报能力，「能力」「主机」两行不出现，其他行与升级前一致。
   - [ ] 拓扑、巡检、重启记录、终端照常可用（旧 Edge 不认识的新方法会显示「Edge 版本过旧」，而不是报错或超时）。

## 二、单独升级 Edge

1. 在一台主机上运行设备页「接入 → 主机升级」页签给出的命令（`--upgrade`，不带令牌）。
2. 看：
   - [ ] 输出新旧版本并成功；`/usr/local/bin/picus-edge.previous` 存在；`ls -Z /usr/local/bin/picus-edge` 标签与升级前相同（bin_t），`journalctl -u picus-edge` 无 AVC 拒绝。
   - [ ] `credential.json` 摘要不变；`systemctl cat picus-edge` 不变；`/var/lib/picus-edge/status.json` 显示新版本、`status: ok`。
   - [ ] 设备页该主机版本变新、「可升级」提示消失、出现「主机：systemd 219 · cgroup v1 · SELinux enforcing」与「能力」行。
3. 回滚：在另一台仍是旧版的主机上运行同一命令，看到下载校验通过后，立即用防火墙临时阻断这台主机到平台的出站连接。
   - [ ] 新版 60 秒内等不到握手，脚本恢复旧二进制并重启；再等至多 60 秒，仍被阻断，脚本报「已回滚到 <旧版本>」且「重连未确认」（旧版不写 `status.json` 时同样如此），以非零退出。
   - [ ] 解除阻断后，设备页显示旧版本重新在线；`sha256sum /usr/local/bin/picus-edge` 与升级前一致；`ls -Z` 标签与升级前一致。
4. 再对另外两台执行升级，确认可以逐台（或用自己的批量工具同时）进行。

## 三、能力与不可用原因如实显示

- [ ] 未开终端的主机：「能力」行不出现终端（由授权行显示「未开启」）。
- [ ] 开了终端、服务私有 /dev 打不开伪终端的主机：显示「终端 · 权限不足」，悬停是具体错误；打开终端时得到同样的原因。
- [ ] `picus-edge` 不在 systemd-journal 组、journal 不可读的主机：「服务重启记录 · 权限不足」，重启记录仍按单元属性轮询工作。
- [ ] 没装 lldpd 的主机：「LLDP 邻居 · 缺依赖」。
- [ ] `runuser -u picus-edge -- /usr/local/bin/picus-edge probe` 输出的 systemd 版本、cgroup、SELinux 与设备页一致；journal 以服务写出的 `/var/lib/picus-edge/journal.json` 为准（附加组只在服务单元里生效）。

## 四、回归

- [ ] 终端：打开、输入、调整大小、关闭；会话录像可回放。
- [ ] 文件传输：上传、下载、中文与非 UTF-8 文件名、超过单文件上限被拒。
- [ ] 动作：重启一个授权单元成功；未授权单元被拒，审批详情显示原因且不显示「已执行」。
- [ ] 重启观察：`kill -9` 一个授权服务的主进程，时间线出现挂掉与恢复；`systemctl restart picus-edge` 不产生误报。
- [ ] 重新运行安装命令（不带 `--token`）改一项授权：凭据保留、单元按新授权渲染，`journalctl -u picus-edge` 无 `Unknown lvalue`。

## 结果

| 项 | 主机 1 | 主机 2 | 主机 3 | 备注 |
|---|---|---|---|---|
| 一 | | | | |
| 二 | | | | |
| 三 | | | | |
| 四 | | | | |
