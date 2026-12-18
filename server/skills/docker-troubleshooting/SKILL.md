---
name: docker-troubleshooting
description: "Docker Engine socket 不可用、容器 restarting 或 unhealthy、镜像或卷占用告警时，用本机 Engine 查询核对 healthcheck、inspect、events、退出日志及镜像、卷、可写层占用，按 oom、die、restart 事件还原先后。Kubernetes Pod 重启选 k8s-pod-restarts，持续限流或工作集贴近限额选 container-resources。"
compatibility: "docker >=20.10"
metadata:
  category: "容器"
  description.en: "When Docker Engine socket fails, containers keep restarting or turn unhealthy, or image/volume usage alerts fire, check healthcheck, inspect, events, exit logs, and disk usage by oom, die, and restart timeline. Use k8s-pod-restarts for Kubernetes pods or container-resources for throttling."
  description.zh-TW: "Docker Engine socket 不可用、容器 restarting 或 unhealthy、映像或磁碟區占用告警時，用本機 Engine 查詢核對 healthcheck、inspect、events、退出日誌及映像、磁碟區、可寫層占用，按 oom、die、restart 事件還原先後。Kubernetes Pod 重啟選 k8s-pod-restarts，持續限流或工作集貼近限額選 container-resources。"
  title: "Docker Engine 故障排查"
  title.zh-TW: "Docker Engine 故障排查"
  title.en: "Docker Engine troubleshooting"
  picus-tools: "get_metric_capabilities query_promql log_overview log_samples get_topology query_devices get_restarts"
---

## 适用场景

容器循环重启、健康检查失败、资源限制或磁盘空间告警时，先确认故障实例和时间窗，再用自带工具核对容器状态、重启事件、资源限制或镜像卷占用。

## 步骤

1. 选实际运行容器的 Edge，用 `docker.ping`、`docker.version`、`docker.info` 核对本机引擎。
2. 用 `docker.containers` 筛选 restarting 或 unhealthy，选中容器后对照 `docker.container_inspect`、`docker.events` 和 `docker.container_logs`。
3. 按现象查 `docker.container_stats`、`docker.container_top`、`docker.container_changes` 或空间清单。

## 用操作核对

- `docker.ping`。检查本机 Docker socket 是否可访问，结合权限或引擎状态解释失败。
- `docker.version`。核对 Docker Engine 和 API 版本，用于解释资源统计字段差异。
- `docker.info`。核对存储、日志和 cgroup 驱动、Swarm 状态和警告。
- `docker.containers`（`all=true, status=<可选值>, health=<可选值>`）。按运行和健康状态筛选容器，定位重启或不健康的容器。
- `docker.container_inspect`（`id=<容器名或 ID>`）。查看容器状态、重启次数、资源限制、挂载目标和网络摘要。
- `docker.container_stats`（`id=<容器名或 ID>`）。取一次 CPU、内存及 IO 计数；判断趋势需要等间隔再采样。
- `docker.container_top`（`id=<容器名或 ID>`）。查看容器内进程和遮蔽后的命令行，核对常驻进程是否存在。
- `docker.container_logs`（`id=<容器名或 ID>, tail=50, stream=all, since=<可选值>`）。查看指定 stdout/stderr 的有限日志尾部，结合容器状态和事件定位失败。
- `docker.container_changes`（`id=<容器名或 ID>`）。查看容器可写层新增、改写、删除的路径类型，核对空间增长范围。
- `docker.events`（`since_seconds=900`）。回看固定窗口内的 Docker 事件，核对 oom、die、restart 的先后关系。
- `docker.disk_usage`。核对镜像、容器写层和卷的空间占用；大主机先确认查询负载。
- `docker.images`。核对镜像标识、标签、大小及创建时间，用于判断镜像积累。
- `docker.volumes`。核对卷名称、驱动和作用域，卷内容和装载路径由人工确认。
- `docker.networks`。核对网络名称、驱动、作用域和网络隔离状态。

## 自带工具

用 `run_skill_tool` 选择能访问 Docker Engine socket 的 Linux Edge。省略 `connection` 和 `container`，目标容器传给操作的 `id` 参数。用 `load_skill` 返回的调用名填写 `tool`。
遇到端点或版本差异时用 `docker_get` 选择白名单内的只读请求，按结果中的版本和错误记录证据缺口。

## 版本差异

| 版本 | 差异 |
|---|---|
| 20.10 | Engine API 约为 1.41，cgroup v1 的缓存扣减用 total_inactive_file 或旧 cache 字段。 |
| 23–27 及之后 | 核对 `/info` 的 CgroupVersion。cgroup v2 看 inactive_file，部分峰值和失败计数可能缺失。 |

## 判断依据

- `State.OOMKilled` 与 `oom` 事件、限制及日志一起解释；ExitCode 137 也可能由其他 SIGKILL 导致。
- 重启次数与事件窗口互证。资源快照看连续变化，优先使用宿主机指标评估趋势。
- 磁盘总量与镜像、容器写层和卷对照，共享层影响简单求和。
- 目标容器在窗口内持续运行且无退出或 OOM 事件时，只记录该容器未见重启异常。事件保留窗口不足时注明缺口。

## 需要人来做的后续

有权限的人核对容器配置和日志采集，清理镜像卷或修改重启策略需要审批。

## 参考

- [Docker Engine 官方资料](https://docs.docker.com/reference/api/engine/)
