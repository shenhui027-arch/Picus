# Picus

自托管、内网可用的智能运维平台。接入 Prometheus、Loki、Tempo、Alertmanager、Grafana 这套可观测组件，
把主机、容器、Kubernetes、网络设备、数据库与中间件、服务放进一张拓扑；告警来了由 AI 沿拓扑取证、给出带证据的根因候选，
结论由人确认；写操作和远程命令一律经人审批。

## 能做什么

- **总览**：资产健康、进行中的事件、最近变更、待我处理。
- **可观测**：服务监控（含未接入调用链的服务的存活判断）、指标、日志、调用链查询；告警规则查看与管理。
- **事件**：Alertmanager 告警归并为事件；AI 自动调查并给出根因候选；复盘、AI 起草、存为知识库案例。
- **资源与拓扑**：Edge 接入主机（systemd）或 Kubernetes 节点（DaemonSet），安装时选授权范围；主机详情（含 Edge 上下线与授权范围变化）、服务详情、容器、数据库与中间件实例、Kubernetes 集群；
  拓扑自动识别（调用链、Edge、SNMP / LLDP / ARP、Kubernetes）与影响面。
- **AI**：对话式助手，任意页面可唤起并带上正在看的对象；技能；接入外部 MCP 服务（写工具每次调用都要审批），本平台的只读工具也以 MCP 对外提供。
- **知识**：导入 Markdown、纯文本、Word、PDF，离线关键词检索；可选接入向量模型做语义检索（推荐有 GPU 时启用，不配置时照常用关键词检索）；历史案例；代码仓库作为只读来源，建代码图谱，可查定义、查引用，并按版本实时读取源码。
- **自动化**：巡检、工作流、审批中心、远程终端（审批后的时间窗、录制与回放）。
- **IM**：钉钉、飞书、企业微信机器人。

界面有简体中文、繁體中文、English 三种语言。各模块的现状（已完成 / 未实现 / 不做）见 [docs/蓝图.md](docs/蓝图.md) 第 8 节。

## 启动

部署到服务器：用发布包里的 `install.sh` 安装，步骤见 [docs/部署.md](docs/部署.md)。

```bash
sudo sh install.sh install
```

从源码起（开发）：

```bash
docker compose -f deploy/compose.yaml --env-file deploy/config/dev/compose.env up -d --build
```

控制台在 5280 端口（http://127.0.0.1:5280 ）。加 `--profile demo` 会多起演示负载和模拟交换机；演示 Edge 要先在控制台生成注册令牌，按 `deploy/compose.yaml` 里 edge-demo 的说明带上 `EDGE_DEMO_TOKEN` 启动。开发栈的设置在 `deploy/config/dev/application.yaml`；正式安装的配置文件见 [docs/部署.md](docs/部署.md) 第 16 节。

## 初始账号

第一次启动、用户表为空时，平台创建管理员 `admin`：

- `application.yaml` 里的 `security.initial_admin_password` 留空：初始密码是产品默认值 `123456`。登录后先看到「修改初始密码」页（可以跳过），没改之前每页顶部都有提醒。
- 设了 `security.initial_admin_password`：按所设密码创建，不提示修改。之后再改这一项不起作用。

**控制台端口默认对局域网开放，用默认初始密码时请起来后马上登录改掉。** 只要还有账号在用初始密码，服务端每次启动都会打一条 WARN 日志。
管理员新建用户或在「设置 → 用户与权限」重置密码后，那个账号同样算作初始密码，登录时会提示修改。

## 文档

| 文档 | 给谁看 |
|---|---|
| [docs/使用手册.md](docs/使用手册.md) | 使用者：按角色和页面说明在哪里、能做什么、要什么权限 |
| [docs/部署.md](docs/部署.md) | 实施与运维：安装、升级、备份、配置项、Edge 安装参数、告警规则、TLS |
| [docs/Edge-Kubernetes.md](docs/Edge-Kubernetes.md) | 在 Kubernetes 里以 DaemonSet 部署 Edge |
| [docs/蓝图.md](docs/蓝图.md) | 产品定位、架构、里程碑与现状 |
| [docs/验证清单.md](docs/验证清单.md) | 验证者：还没在真实环境验证过的声明，逐条的步骤与判据；文末是已知限制 |
| [docs/原型/](docs/原型/) | 界面原型 |
| [AGENTS.md](AGENTS.md)、[docs/开发约定.md](docs/开发约定.md) | 开发者 |
