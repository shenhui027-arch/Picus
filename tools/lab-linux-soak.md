# 三台 Linux 主机的持续采集核验

`endurance` 每轮在同一只读事务中采集当前数据库大小。末尾的 `database_summary` 按字节报告起始值、结束值、峰值和净变化。数据库大小不含独立的 WAL 目录，无法替代宿主文件系统可用空间。读数缺失或格式异常时以 `database_size` 阶段中止，不生成部分汇总。建议核对增长是否与写入量及保留期一致。

在获准的维护窗口内，在平台机上按实际 PostgreSQL 容器名和 Edge 版本执行。以下示例观察约一小时。

```sh
sh tools/lab-linux-check.sh soak postgres 0.1.4-rc.33 81
```

末项为总轮数，接受 2 至 1921 的十进制整数，不加前导零。首轮立即执行，每轮查询结束后等待 45 秒再取下一轮。81 轮包含 80 次等待，1921 轮包含 24 小时等待，实际用时还需加上查询耗时。每轮开启独立的只读事务，等待期间不占用数据库连接。

每轮输出 `round=当前轮/总轮数` 和三台主机的摘要。请保留完整输出和最终退出码。单轮出现 `all_fresh=t` 后还会比对身份，只有全部轮次结束并返回 0 才通过。参数错误返回 2，状态异常或身份变化返回 1，查询失败也会立即停止并返回非零。

- hadoop101、hadoop102、hadoop103 各有一条设备记录和一个主机版 Edge。设备和采集器 ID 必须与首轮一致，两个版本均须精确匹配预期值。
- 按数据库时间，设备心跳、主机版 Edge 心跳和指标采样时间都须在最近 45 秒内。恰好过期 45 秒或超前均不通过。
- CPU、内存、磁盘使用率都须为 0 到 100 之间的 JSON 数值，含两个端点。字符串和缺失值均不通过。相同的指标检查也适用于 `collection` 和 `recovery` 的正常采集阶段。

`soak`、`resources` 和 `endurance` 在观测中断时向标准错误输出当前进度，例如 `observation incomplete=yes round=3/81 completed=2 stage=query exit=17`。`completed` 只在整轮核验通过后更新。`stage` 可为容器检查 `containers`、查询 `query`、采集核验 `collection`、积压核验 `backlog`、容器统计 `stats`、磁盘 `disk`、身份比对 `identity`、轮间等待 `wait` 或汇总 `summary`。轮间等待时，`round` 指已结束的上一轮。

收到 `HUP`、`INT` 和 `TERM` 时，退出码分别为 129、130 和 143。若脚本正在等待前台命令，可能在该命令结束后才处理信号。`SIGKILL` 可能没有中断提示，需结合退出码、轮次和预期摘要判断是否完整。保留原始错误，恢复后重新开始观察。

检查仅能证明各观察窗口都有有效上报。窗口内的短时中断和历史数据是否完整，仍需结合控制台时间线核查。脚本不制造故障，不执行恢复操作。

## 同步观察平台容器和宿主机磁盘

在平台机上运行以下命令，可同步检查三台主机的采集状态和平台资源。示例使用默认容器名，末项换成需要观察的宿主机目录。版本按实际 Edge 版本填写。

```sh
sh tools/lab-linux-check.sh resources postgres 0.1.4-rc.33 81 picus /opt/picus
```

前 3 个参数与 `soak` 一致，随后依次指定平台容器和宿主机绝对路径。平台容器与数据库容器必须不同。建议先确认数据盘已挂载，再填写实际数据目录。若 Docker 数据和平台数据分盘，请分别观察对应的路径。

每轮保留原有的采集检查，并通过 `docker inspect` 核对两个容器的完整 ID、运行状态和启动时间。脚本用 `docker stats --no-stream` 读取平台容器资源，用 `df -Pk` 读取指定路径所在文件系统的可用容量。每轮输出一行 `resources`。最后一轮的全部检查通过后才输出 `resource_summary`。

| 字段 | 含义 |
|---|---|
| `cpu_pct` | 平台容器 CPU 使用率。多核并行时可超过 100%。 |
| `memory_mib` | Docker 报告的容器已用内存，统一换算为 MiB。 |
| `disk_available_kib` | 宿主机文件系统可用容量，单位 KiB。它包含同一文件系统上其他业务的影响。 |

摘要中 `_start`、`_end` 和 `_peak` 分别为首轮值、末轮值和所有采样点的最高值。磁盘另有 `_min`，代表观察到的最低可用容量。可用容量为 0 时应立即核实磁盘状态。脚本不设置资源告警阈值，退出码 0 只说明采集和观测数据通过检查。

若容器停止、重启或替换，文件系统来源变化，资源缺失、格式异常或命令失败，脚本会返回非零且不会输出最终摘要。请保留失败前的输出，排除异常后重新开始一轮完整观察。采样点之间的瞬时峰值可能漏过，实际用时还包括每次容器统计和数据库查询的耗时。

## 判断资源趋势

完整观察后，`resource_summary` 下一行的 `resource_trend` 给出有效样本数和各项变化。差值一律用末轮减首轮。至少三轮且每一对相邻样本都严格朝指定方向变化时，相应标记才为 `yes`。出现一次持平或反向变化即为 `no`。只有两轮时仍提供差值，三个方向均为 `unknown`。

| 变化量 | 趋势标记 | 若持续变化，下一步核对 |
|---|---|---|
| `cpu_delta_pp`，CPU 使用率变化，单位为百分点 | `cpu_rising` | 对照同一时段的请求量、任务积压及请求耗时，观察流量回落后 CPU 是否下降。 |
| `memory_delta_mib`，已用内存变化，单位为 MiB | `memory_rising` | 比较同等负载、缓存预热后的多个窗口，核查空闲期内存是否回落。仅凭增长不能认定泄漏。 |
| `disk_available_delta_kib`，可用空间变化，单位为 KiB | `disk_falling` | 负数表示可用空间减少。核实挂载点、日志增量、备份占用和同盘其他进程，再判断是否有足够的升级与回退空间。 |

单次回落会使持续增长标记为 `no`，仍需检查净变化、峰值和磁盘最低值。`resources` 和 `endurance` 中断时，标准错误仍会输出 `resource_trend incomplete=yes round=3/81` 这样的标记。已有完整轮次时，`last_resources` 给出最后一个完整轮次的 `cpu_pct`、`memory_mib` 和 `disk_available_kib`。缺失数据应保留为缺失，中断后用新一轮完整观察判断趋势。

## 三机长测、积压与日志轮转

在部署了平台和 PostgreSQL 的主机执行。仓库内使用以下路径，离线包解压后将脚本路径改为 `./lab-linux-check.sh`。示例观察至少 24 小时，首次验证可用 3 轮。先核对三个主机名、版本、容器名和数据盘。

```sh
sh tools/lab-linux-check.sh endurance postgres 0.1.4-rc.33 1921 picus /opt/picus
```

`endurance` 延续 `resources` 的身份、采集新鲜度、磁盘和资源趋势核对，每轮在同一只读事务内查询平台通知和告警结算情况，不读取消息内容。记录首轮和末轮的实际时间、全部标准输出、标准错误和退出码。采样期间如遇中断，按失败阶段和轮次排查。涉及采集时，查看三台主机的 `last_seen` 和 `collected`，对照采集器日志与监控时间线确认缺口。已有完整轮次时，标准错误还会输出 `last_backlog`，包含最后一个完整轮次的 `notifications`、`oldest_seconds` 和 `overdue_cycles`。

| 观察项 | 解释和处置 |
|---|---|
| `backlog pending`、`retrying`、`oldest_seconds` | 待发送和重试中的通知数，以及最早一条自创建以来的秒数。两类均为空时年龄为 0。若条数和年龄连续增长，核对投递历史、通道状态与平台错误日志。已暂缓、静默或最终失败的通知不计入，单独核对失败记录。 |
| `overdue_cycles` | 已到观察期限但仍处于恢复观察中的周期数。后台约每 15 秒结算一次，单轮非零可能与结算错开。多轮持续非零时核对数据库可用性、结算错误和观察期限。 |
| `backlog_summary` | 通知总数（`pending` 加 `retrying`）的 `notifications_start`、`notifications_end`、`notifications_peak`，最早通知年龄的 `oldest_seconds_start`、`oldest_seconds_end`、`oldest_seconds_peak`，以及到期周期的 `overdue_cycles_start`、`overdue_cycles_end`、`overdue_cycles_peak`。仅统计平台业务表，不代表 Edge 本地缓冲或监控后端写入队列。 |
| `backlog_trend` | `samples` 为有效轮数。`notifications_delta`、`oldest_seconds_delta`、`overdue_cycles_delta` 均用末轮减首轮。至少三轮且每一步严格增长时，对应的 `notifications_rising`、`oldest_rising`、`overdue_cycles_rising` 才为 `yes`。持平或回落为 `no`，只有两轮时三个标记均为 `unknown`。 |
| `log_rotation` | 首轮只核对平台与数据库实际容器的日志驱动和显式容量、份数。默认部署使用 `json-file`，`max-size=50m`、`max-file=3`。若现场策略不同，按运行配置评估保留量和可用空间。 |

积压清空时最早通知年龄回到 0，年龄回落也可能发生在仍有较新通知待发送时。结合首末值和峰值核实积压是否消退。通知数或年龄持续增长时核对投递历史和通道，到期周期长期未清时核对结算日志，并对照同轮的 CPU、内存和磁盘变化。退出成功表示完成有效观测，仍需结合这些数据判断积压是否异常。

脚本只核对 `json-file` 和 `local` 的显式轮转配置。缺少参数、驱动不同或无法读取时输出 `log_rotation verified=no`，继续采样，其他测项均完成后退出码为 3。此时仍需核对宿主机日志策略。采集中断或数据库查询失败优先返回相应错误，缺少最终摘要不能视作完成。

轮转配置不能证明实际发生过轮转。维护窗口内可在平台机对照 Docker 日志管理记录和磁盘占用，确认达到容量时保留文件数量、历史时间边界和最新日志连续性。在三台主机分别查看 `journalctl --disk-usage` 和 `journalctl --list-boots` 对应的系统日志留存情况，并用 `journalctl -u picus-edge` 核对服务日志时间边界。系统日志占用是全机口径，未触发轮转或无读取权限时标记为待核实。只记录时间、数量和容量，避免归档原始日志、凭据或完整容器配置。脚本不主动增写日志、触发轮转或清除历史。

## 隔离演练验收顺序

仅在获准的隔离副本中制造中断。先核对容器、数据卷和端口均属于演练副本，保留可恢复的原库、配置、密钥和匹配镜像。记录故障前后的时间、容器启动时间、设备与 Edge ID、历史事件和报告数量，证据中不要包含凭据。以下检查脚本均为只读。离线包使用解压目录中的 `lab-linux-check.sh`，按现场替换端口、容器名、目录和版本。

1. **平台重启**。先运行 `resources`，隔离平台重启后应能检测到容器中断或启动时间变化。重启后执行 `sh tools/lab-linux-check.sh platform 5280`，再检查登录后的事件和报告。核对已到期观察记录的首次读取结果，确认没有重复事件或重复通知。重新开始完整采样。
2. **数据库短时不可用**。在采样跨越中断时确认请求失败被记录，检查依赖数据库的业务接口是否明确报告异常。数据库恢复后重新读取原有事件及复盘，核对关联和数量；仅健康页可访问不足以确认恢复。
3. **Edge 重连**。目标主机和主机版 Edge 心跳均过期至少 45 秒且另两台正常后，执行 `sh tools/lab-linux-check.sh recovery postgres 0.1.4-rc.33 hadoop102`。看到 `stale_baseline=t` 后恢复该隔离节点的连接。随后两轮均须采集有效且身份不变。若实际缺少三台在线主机，记录单节点重连结果，三机检查单列为待验。
4. **升级中断**。先确认仍有无损恢复路径。中断后保留升级日志、恢复锁、进度记录、`previous/` 和对应备份，核对数据库切换阶段。若记录未完成，停止后续写入并按安装器提示核查原库、临时库和正式库，禁止手动绕过检查。使用发布包内的 `sh install.sh rollback-check --dir /opt/picus` 核对回退点。预检通过后，仍需在隔离副本实际恢复原库和匹配版本，核对历史业务数据，再完成一次升级。外置数据库需另行验证备份及恢复。

## 离线回归

从仓库根目录执行 `python tools/test_lab_linux_check.py -v`。默认用 shell 函数替代 Docker、磁盘查询和等待，验证轮次、容器变化、资源单位换算、峰值、趋势及中断标记、提前退出和既有命令。要同时验证查询，在有 Node.js 和隔离安装的 `@electric-sql/pglite` 的目录上设置 `PICUS_PGLITE_DIR`。以下为可复现的本地测试命令。

```sh
npm install --prefix .evaltmp/soak --ignore-scripts --no-audit --no-fund @electric-sql/pglite@0.6.3
PICUS_PGLITE_DIR=.evaltmp/soak python tools/test_lab_linux_check.py -v
```

SQL 测试用内存 PostgreSQL 和合成行执行脚本中的查询，未覆盖容器连接、psql 元命令或真实的 45 秒等待。
