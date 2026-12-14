# 三台 Linux 主机的持续采集核验

在获准的维护窗口内，在平台机上按实际 PostgreSQL 容器名和 Edge 版本执行。以下示例观察约一小时。

```sh
sh tools/lab-linux-check.sh soak postgres 0.1.4-rc.26 81
```

末项为总轮数，接受 2 至 1921 的十进制整数，不加前导零。首轮立即执行，每轮查询结束后等待 45 秒再取下一轮。81 轮包含 80 次等待，1921 轮包含 24 小时等待，实际用时还需加上查询耗时。每轮开启独立的只读事务，等待期间不占用数据库连接。

每轮输出 `round=当前轮/总轮数` 和三台主机的摘要。请保留完整输出和最终退出码。单轮出现 `all_fresh=t` 后还会比对身份，只有全部轮次结束并返回 0 才通过。参数错误返回 2，状态异常或身份变化返回 1，查询失败也会立即停止并返回非零。

- hadoop101、hadoop102、hadoop103 各有一条设备记录和一个主机版 Edge。设备和采集器 ID 必须与首轮一致，两个版本均须精确匹配预期值。
- 按数据库时间，设备心跳、主机版 Edge 心跳和指标采样时间都须在最近 45 秒内。恰好过期 45 秒或超前均不通过。
- CPU、内存、磁盘使用率都须为 0 到 100 之间的 JSON 数值，含两个端点。字符串和缺失值均不通过。相同的指标检查也适用于 `collection` 和 `recovery` 的正常采集阶段。

检查仅能证明各观察窗口都有有效上报。窗口内的短时中断和历史数据是否完整，仍需结合控制台时间线核查。脚本不制造故障，不执行恢复操作。

## 离线回归

从仓库根目录执行 `python tools/test_lab_linux_check.py -v`。默认用 shell 函数替代 Docker 和等待，验证轮次、身份变化、提前退出和既有命令。要同时验证查询，在有 Node.js 和隔离安装的 `@electric-sql/pglite` 的目录上设置 `PICUS_PGLITE_DIR`。以下为可复现的本地测试命令。

```sh
npm install --prefix .evaltmp/soak --ignore-scripts --no-audit --no-fund @electric-sql/pglite@0.6.3
PICUS_PGLITE_DIR=.evaltmp/soak python tools/test_lab_linux_check.py -v
```

SQL 测试用内存 PostgreSQL 和合成行执行脚本中的查询，未覆盖容器连接、psql 元命令或真实的 45 秒等待。
