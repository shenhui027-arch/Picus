---
name: keepalived-troubleshooting
description: "Keepalived 的 VIP 丢失、双端同时持有或反复漂移时，从两端核对接口实际地址、VRRP 优先级、进程与状态日志，对齐 MASTER、BACKUP、健康检查失败和重启时间，确认 VIP 归属。HAProxy 后端 DOWN 或排队选 haproxy-troubleshooting，nginx 上游 5xx 选 nginx-troubleshooting。"
compatibility: "keepalived >=1.3 <3"
metadata:
  category: "网络"
  description.en: "When Keepalived loses a VIP, split-brains across peers, or flaps repeatedly, inspect interface addresses, VRRP priority, processes, and state logs on both nodes around MASTER/BACKUP transitions and health check failures. Use haproxy-troubleshooting or nginx-troubleshooting for upstream proxies."
  description.zh-TW: "Keepalived 的 VIP 遺失、雙端同時持有或反覆漂移時，從兩端核對介面實際位址、VRRP 優先權、處理程序與狀態日誌，對齊 MASTER、BACKUP、健康檢查失敗和重啟時間，確認 VIP 歸屬。HAProxy 後端 DOWN 或排隊選 haproxy-troubleshooting，nginx 上游 5xx 選 nginx-troubleshooting。"
  title: "Keepalived 故障排查"
  title.zh-TW: "Keepalived 故障排查"
  title.en: "Keepalived troubleshooting"
  picus-tools: "get_metric_capabilities query_promql log_overview log_samples get_topology query_devices get_restarts"
---

## 适用场景

VRRP 丢失或重复持有 VIP、状态反复变动、进程重启或健康检查失败时，先确认故障实例和时间窗，再用自带工具核对VRRP 实例、地址所有权、进程与状态日志。

## 步骤

1. 选能看到 Keepalived 进程和网络命名空间的 Linux Edge。VIP 告警在两端用 `keepalived.vip` 核对接口实际地址。进程告警用 `keepalived.process` 核对进程树、启动时间和 PID 文件。
2. VIP 归属异常时，用 `keepalived.config` 核对实例优先级、接口和跟踪定义。
3. 用 `keepalived.log` 的 state 或 errors 筛选对照时间，在对端重复采样以判断双主或漂移。

## 用操作核对

- `keepalived.process`。核对主进程、子进程、启动时间、启动参数，以及 PID 文件是否与本机进程匹配。
- `keepalived.vip`。按 VRRP 实例核对配置的 VIP、接口和本机实际地址，定位漂移异常。
- `keepalived.config`。读取配置与 include 并遮蔽口令和命令参数，核对 VRRP、通知及健康检查定义。
- `keepalived.log`（`lines=50, filter=all`）。专属日志保留无进程名前缀的记录。共享系统日志按进程名、VRRP 或配置中的实例名归属后，再按状态变迁或错误筛选。结果会遮蔽凭据。

## 自带工具

使用 `run_skill_tool` 选择实际运行组件的 Linux Edge。省略 `connection` 和 `container`。用 `load_skill` 返回的调用名填写 `tool`。
遇到端点或版本差异时用 `keepalived_read` 选择白名单内的只读请求，按结果中的版本和错误记录证据缺口。

## 版本差异

| 版本 | 差异 |
|---|---|
| 1.3–1.x | 旧版默认 PID 文件可能位于 /var/run，advert 日志措辞和新版有差异。 |
| 2.x | 默认 PID 文件通常位于 /run。`use_vmac` 时 VIP 可能位于虚拟接口。 |

## 判断依据

- 配置 state 表示启动意图。结合实际接口上的 VIP、状态变迁和对端记录判断当前角色。
- 若 PID 文件残留而 PID 不在当前进程清单里，核对启动方式、命名空间和重启记录。
- 未查到普通日志文件时检查日志接收方式。单机只能说明本机是否持有 VIP。
- 同一 VRRP 实例的对端视图显示预期 VIP 恰由一端持有，且故障窗内角色稳定时，只记录该 VIP 未见漂移或双主。

## 需要人来做的后续

由人核实对端优先级、网络可达性与日志采集方式。发送信号、修改配置和手工切换 VIP 均需审批。

## 参考

- [Keepalived 官方资料](https://keepalived.readthedocs.io/)
