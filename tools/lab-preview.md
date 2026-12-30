# 单版本预览与恢复

本机演练使用固定 Compose 项目 `picus-preview`。平台、数据库、回放服务和采集器各有一个实例。使用 `fixtures` 配置时增加一个仅在演练网络内提供示例提交的只读 Git 服务。平台默认从 http://127.0.0.1:15718 访问，回放查询端口为 19112。

## 结算链路演练

在仓库根目录运行 `python tools/lab-checkout.py`，可生成结算、支付、账本三个模拟服务的依赖关系和十条通知。脚本只输出 JSON，不读取凭据、不发送通知。依赖关系是演练设定，不能据此认定故障根因。

仅在关闭外部通知的隔离副本中按顺序回放 `steps[].payload`。先核对三条告警，再核对结算告警重复投递没有新增事件。首次恢复后，结算告警再次触发，应沿用原事件并进入新一轮。随后到达的上轮恢复通知不能结束本轮，最后一条恢复通知才应结束告警。可在两轮之间保存复盘草稿，检查重新打开后能否辨认上一轮的记录。

## 准备条件

预览按需启动。Docker 重启后需要手动启动这套预览。五个服务的内存上限共 1528 MiB，均禁用额外交换空间，日志每个文件上限 10 MB，每个服务最多保留 3 个文件。向量模型不随预览启动。

在 Windows 上执行 `python tools/lab-preflight.py --budget-mib 1528`。可用内存需同时满足 3072 MiB 下限和新增预算之外预留 1536 MiB 的要求。交换空间已启用时，至少保留 1024 MiB，容量不足 1024 MiB 时要求完全空闲。预检失败时先释放资源。

隔离故障脚本可用 `python tools/lab-run.py --budget-mib 640 --timeout 1800 python <演练脚本>` 启动。预算用于准入判断，脚本仍须给容器设置内存和 CPU 上限。临时容器和网络同时使用环境变量 `PICUS_LAB_RUN_ID` 构造标签 `picus.lab.run=<编号>` 和名称前缀 `picus-lab-<编号>-`。仅限无持久数据的临时资源，不可标记共享资源。正常退出、异常和超时后，启动器按完整 ID 清理本次容器及匿名卷，再清理网络。Docker 管理接口不可用或启动器被强制终止时，恢复后按运行编号核对残留，不做全局清理。

这份配置用于恢复已准备好的演练环境。初次安装 Picus 请用 [部署文档](../docs/部署.md)。不可使用生产数据或真实被管机器进行演练。

- 本地 Docker Desktop 使用 Linux 容器。运行 `python tools/lab-preflight.py --inventory` 查看内存、交换空间、版本数量和配套资源。不要同时启动 VMware 虚拟机。
- `tools/lab-preview.env` 只保存非敏感的镜像名、端口、版本和共享网络名。Compose 只使用本机已有镜像。需要示例仓库时在仓库根目录执行 `docker build -t picus-lab/repository:fixture-v1 - < tools/lab-repository.Dockerfile`（Bash）。示例仓库仅由构建时生成的两个提交组成，不挂载用户仓库。
- 共享网络须已存在。演练专用的 Loki 与 Tempo 通过该网络访问。平台与数据库共用网络命名空间，数据库只监听回环地址。Prometheus 地址用 `http://prom:9090`。回放样本准备方法见 [性能验收](web-perf.md)。
- 六个外部卷由本机演练管理员准备并核对归属。卷缺失时 Compose 会报错。不得为了通过检查而用空卷代替已保存的数据。

| 私有卷 | 内容 |
| --- | --- |
| picus-preview-postgres | PostgreSQL 17 数据目录，演练库名 picus_qa3 |
| picus-preview-db-config | 仅数据库账户可读的 pgpw 文件 |
| picus-preview-app-config | 仅平台账户可读的 application.yaml |
| picus-preview-state | 与数据库配套的应用数据和主密钥 |
| picus-preview-rules | 演练规则 |
| picus-preview-history | prom.yml 与 data 目录，包含回放时序数据 |

数据库、应用配置和主密钥必须成套恢复，不要把它们写进版本库、命令行参数或验收日志。卷能保留容器重建前的数据，不能代替独立备份。

## 版本切换

先用独立验收环境确认新镜像和回滚方案。保留上一个可用镜像，按授权备份演练库和配套状态。更新环境文件中的版本、镜像及必要端口，避免为每一轮另建长期运行的项目。首次导入或迁移数据库时先只启动数据库，核对数据库内容后再启动平台。

以下命令从仓库根目录执行，适用于已有六个卷并准备了示例仓库的本机。未使用示例仓库时去掉 `--profile fixtures`。

```sh
docker compose -f tools/lab-preview.compose.yaml --env-file tools/lab-preview.env --profile fixtures config -q
docker compose -f tools/lab-preview.compose.yaml --env-file tools/lab-preview.env --profile fixtures up -d --wait
python tools/lab-preflight.py --inventory
```

可在获准的演练维护窗口对同一组服务使用 `up -d --force-recreate --wait` 检查恢复。随后核验平台构建提交、登录、报告和事件数量、历史覆盖率、指标与详情页。只有全部通过才能清理旧环境。失败时先保留现场。若已迁移数据库，恢复原版匹配的数据库、配置与主密钥后再切回原镜像。共享演练服务和其他项目不参与清理。

## Linux 真机只读检查

只在获准的真机维护窗口执行。先确认本机 Docker Desktop 和 WSL 已暂停，再启动虚拟机。各台 Linux 的站内 Docker 服务按部署方式保持运行。以下命令无需把账号、令牌或数据库密码写到命令行。

在 hadoop101 的平台目录外也可执行，请按实际映射替换本机 HTTP 端口和数据库容器名。使用待验版本随包附带的脚本。自 v0.1.7 起，`platform` 同时检查 `/healthz` 和 `/readyz`，会单列可选源降级。回滚到 v0.1.6 等旧版本后，改用原包的脚本检查存活，并另行核验业务库。候选版缺少就绪接口时验收失败。

```sh
sh lab-linux-check.sh platform 5280
sh lab-linux-check.sh heartbeats postgres
sh lab-linux-check.sh continuity postgres 0.1.4-rc.33
sh lab-linux-check.sh collection postgres 0.1.4-rc.33
```

第一条只访问回环地址，逐项输出健康检查、公开配置和首页的状态码与请求秒数。第二条在平台自带 PostgreSQL 容器内开启只读事务，按库时间检查 hadoop101、hadoop102、hadoop103 的记录数和最后心跳。每台必须恰有一条记录，心跳在过去 45 秒内且时间没有超前。静态快照应判为过期。后两条请填写实际预期的 Edge 版本。脚本间隔 45 秒读取两次，要求每台主机 ID 保持一致、版本精确匹配且两次心跳分别落在不重叠的新鲜度窗口内。两次采样之间不持有数据库事务。第四条还检查每台机器仅有一个主机版 Edge，采集器 ID 跨窗口一致，版本匹配、采样时间和心跳均在窗口内，CPU、内存和磁盘用量均有数值。零值有效。Kubernetes 采集器不能代替主机采集器。缺少任一数值需检查采集权限或设备情况。这些检查只能确认两个时点的状态，不能排除中间有短时中断。

```sh
sh lab-linux-check.sh edge
```

主机版 Edge 使用 systemd，输出主进程 PID、运行时间、常驻内存（KiB）和进程名。各项退出码为 0 才通过，参数错误返回 2。服务进程与心跳均正常后，仍需在控制台检查三台主机最近采样时间、指标缺口和日志时间范围。该脚本不启动机器、不升级服务、不发起远程命令。

### 已有心跳中断后的恢复核验

仅当目标主机和主机版 Edge 的心跳均已过期至少 45 秒、另外两台仍正常时，在平台机运行 `sh lab-linux-check.sh recovery postgres 0.1.4-rc.33 hadoop102`，按实际主机和版本替换参数。脚本只观测，不主动断网或重启。第一轮核对过期状态，若目标原本在线则不能证明发生过恢复。随后间隔 45 秒检查两次，三台均须恢复有效采集，设备和采集器 ID 跨三次采样不变。若第二轮仍未恢复，检查连接和采集状态。心跳过期本身不能证明网络故障。

### 跨主机结算演练

运行 `python tools/lab-checkout.py --with-hosts` 生成 12 条模拟通知。结算、支付、账本分别位于 hadoop101、hadoop102 和 hadoop103，模拟 Redis 与账本同机。依赖顺序为结算 → 支付 → 账本 → Redis。脚本只生成本地样本，不连接这些主机。前四条应产生四个独立事件，重复投递不增加事件。Redis 恢复不应关闭其余告警。最后三条验证结算复发、上一轮迟到恢复和本轮恢复。扩展场景使用独立命名空间和指纹，避免把两套模拟告警合并为同一事件。

运行 `python tools/lab-checkout.py --shared-cache` 生成独立的共享依赖场景。库存服务与支付服务同在 hadoop102，库存与账本都依赖 Redis。前五条通知应建立五个独立事件，第六条为重复通知。库存、Redis、账本依次恢复，其他事件仍需独立确认。结算再次告警时 Redis 没有再次告警，上一轮结算恢复通知不得关闭新一轮。共 14 条通知，使用独立的命名空间、事件键和指纹。依赖关系与先后顺序仅用于核查假设。

### 持续采集核验

在平台机上执行 `sh lab-linux-check.sh soak postgres 0.1.4-rc.33 81`，按实际容器名和 Edge 版本替换参数。连续观察约一小时，任一轮心跳过期、采集器身份变化或指标越界都会停止。详见 [持续采集核验](lab-linux-soak.md)。
