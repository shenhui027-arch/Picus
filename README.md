# Picus

基于运维的智能管理平台：集成 Prometheus / Loki / Tempo / Grafana，监控服务与设备，自动识别网络拓扑，
告警来了由 AI 自动调查并给出根因；内置知识库和离线文档检索。

部署到服务器：用发布包里的 `install.sh` 一条命令安装，步骤见 [docs/部署.md](docs/部署.md)。

```bash
sudo sh install.sh install
```

从源码起（开发）：

```bash
cp deploy/.env.example deploy/.env      # 填两个密码
docker compose -f deploy/compose.yaml --env-file deploy/.env up -d --build
```

控制台在本机的 5280 端口（http://127.0.0.1:5280 ）。**这个端口对局域网开放**，而初始账号是 admin、初始密码 123456：
起来之后请马上登录并修改密码（首次登录会提示），或者事先在 `.env` 里用 `PICUS_ADMIN_PASSWORD` 指定别的初始密码。
只要还有账号在用初始密码，服务端启动时会打一条 WARN 日志。

从更早的版本升级上来的安装不受影响：管理员密码还是当时自动生成的那个，仍在数据卷的 `/data/admin_password` 里。

当前进度：M1 骨架（登录、控制台框架、一键栈）。蓝图与里程碑见 [docs/蓝图.md](docs/蓝图.md)，
界面原型见 [docs/原型/](docs/原型/)，开发约定见 [AGENTS.md](AGENTS.md)。

## 告警规则

平台自带的规则在 `deploy/config/rules/`，控制台里只读；在控制台新建的规则由 picus 写成一份规则文件
`picus-custom.yml`，放进 picus 与 Prometheus 共享的具名卷 `prometheus-rules`（picus 挂在 `/rules` 读写，Prometheus 挂在
`/etc/prometheus/rules-custom` 只读），再请 Prometheus 重载；重载失败时文件退回上一份、改动不保存。这需要两项配置和一个启动参数，
一键栈里都已配好：

| 配置 | 作用 |
|---|---|
| `PICUS_RULES_DIR` | picus 写规则文件的目录（一键栈里是 `/rules`） |
| `PICUS_PROMETHEUS_RELOAD_URL` | Prometheus 的重载地址，如 `http://prometheus:9090/-/reload`；Prometheus 要带 `--web.enable-lifecycle` 启动 |

两项都配了、并且「设置 → 数据源」里 Prometheus 的地址与重载地址是同一个主机时，规则才可编辑。没配齐，或者数据源改指向你自己的
Prometheus，规则就只读：控制台照常列出那边加载的规则和状态，但不写文件、不重载；要在自己的 Prometheus 上加规则，请在它那边管理。

用自己的 `prometheus.yml` 时，`rule_files` 里要包含 `/etc/prometheus/rules-custom/*.yml`；没有的话 picus 在保存时会发现规则没被加载，
拒绝保存并说明原因。

**`--web.enable-lifecycle` 的暴露面：** 这个参数同时打开了 `POST /-/reload` 和 `POST /-/quit`，Prometheus 本身不对它们做认证。
一键栈里 Prometheus 的端口不映射到宿主机，只有 compose 网络里的容器够得着——也就是说，这个网络里的任何一个容器都能让 Prometheus
重载或退出（退出后会被 `restart: unless-stopped` 拉起）。不要把 Prometheus 的 9090 端口映射出去；要把它暴露给别的网络时，请在前面加带认证的反向代理。

## 被管机器上开启动作

Edge 默认只读：不重启服务、不删文件，证书检查只拨本机回环地址。平台上经人审批的动作能做到哪一步，由机器的主人在 Edge 上决定，
安装时用这四个参数（都可以不给，清单用逗号分隔）：

| 参数 | 作用 |
|---|---|
| `--allow-actions` | 总开关；不给时 Edge 拒绝一切动作（`actions_disabled`） |
| `--action-units nginx,app-*` | 允许重启的服务，结尾 `*` 按前缀通配；`systemd-*`、`dbus*`、`getty@*`、`picus-edge*`、`emergency`、`rescue` 无论怎么写都不允许 |
| `--action-clean-dirs /var/log/app,/srv/cache` | 允许清理旧文件的目录（含子目录）；只删普通文件，不跟随符号链接、不跨文件系统 |
| `--inspect-cert-targets gw.example.com:443` | 证书检查允许拨的 `host:port`；回环地址总是允许 |

```bash
curl -fsSL <平台地址>/api/v1/devices/edge/install.sh | sudo sh -s -- --server <平台地址> --token <一次性令牌> \
  --allow-actions --action-units nginx --action-clean-dirs /var/log/app
```

安装脚本按最小授权配置这台机器：

- 给了服务清单：写 `/etc/polkit-1/rules.d/50-picus-edge.rules`，只允许用户 `picus-edge` 对清单内的服务做 `restart`（需要 polkit）；不给则删除这个文件。
- 给了清理目录：用 `setfacl` 给 `picus-edge` 这些目录的读写权限（需要 acl 软件包），把它们加进服务的 `ReadWritePaths` 并关掉 `PrivateTmp`；
  清单里有带粘滞位的目录（如 `/tmp`）时才给服务 `CAP_FOWNER`。
- 什么都不给时生成的服务与只读安装完全相同。

平台从 Edge 上报的信息里读到这份范围，发起动作时先预检，Edge 执行前再自己检查一遍。
