# 单版本预览与恢复

本机演练使用固定 Compose 项目 `picus-preview`。平台、数据库、回放服务和采集器各有一个实例。使用 `fixtures` 配置时增加一个仅在演练网络内提供示例提交的只读 Git 服务。平台默认从 http://127.0.0.1:15718 访问，回放查询端口为 19112。

## 结算链路演练

在仓库根目录运行 `python tools/lab-checkout.py`，可生成结算、支付、账本三个模拟服务的依赖关系和十条通知。脚本只输出 JSON，不读取凭据、不发送通知。依赖关系是演练设定，不能据此认定故障根因。

仅在关闭外部通知的隔离副本中按顺序回放 `steps[].payload`。先核对三条告警，再核对结算告警重复投递没有新增事件。首次恢复后，结算告警再次触发，应沿用原事件并进入新一轮。随后到达的上轮恢复通知不能结束本轮，最后一条恢复通知才应结束告警。可在两轮之间保存复盘草稿，检查重新打开后能否辨认上一轮的记录。

## 准备条件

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
