---
name: 磁盘空间增长分析
description: "磁盘使用率告警或空间不断减少时，算出还能撑多久、是缓慢增长还是突然增长，并找线索。"
category: 主机
tools: [query_devices, query_promql, log_stats, log_overview, query_incidents, search_knowledge]
i18n:
  zh-TW: {name: 磁碟空間成長分析, description: "磁碟使用率告警或可用空間持續減少時，估算剩餘時間並找出成長的起點與可能原因。"}
  en: {name: Disk space growth, description: "Estimate when a filesystem might fill up and investigate when and why disk use started growing."}
---
## 适用场景
主机磁盘使用率告警，或观察到可用空间持续下降，需要判断多久会写满、增长从何时开始。

## 步骤
1. 用 `query_devices` 按 `id` 或 `name` 查设备，取 `hostname`、`disks` 与 `latest_metrics`。自带 OTel 主机指标用 `host_name`，先核对该标签对应这台主机。只有心跳快照时，说明快照的时间、挂载点和在线状态。
2. 用 `query_promql` 看各挂载点的使用率：`100 * sum by (host_name, mountpoint) (system_filesystem_usage_bytes{host_name="<主机名>",state="used"}) / sum by (host_name, mountpoint) (system_filesystem_usage_bytes{host_name="<主机名>"})`。
3. 找到目标挂载点后，查 `system_filesystem_usage_bytes{host_name="<主机名>",mountpoint="<挂载点>",state="free"}` 的历史。至少有足够样本且趋势稳定时，用 `predict_linear(system_filesystem_usage_bytes{host_name="<主机名>",mountpoint="<挂载点>",state="free"}[6h], 86400)` 估算，负值表示按该趋势 24 小时内可能写满。用 `lookback_minutes=10080` 看一周内是缓慢增长还是突增。
4. 自带采集未提供 inode 用量，这项需要人确认。现场若已接入 node_exporter 且确认 `instance` 对应目标主机，可看 `node_filesystem_avail_bytes`、`node_filesystem_size_bytes` 和 `node_filesystem_files_free`，都按同一 `instance` 和 `mountpoint` 对齐。
5. 以陡增时刻为界，对前后各同样长的有界区间用 `log_stats`，每次传 RFC3339 的 `start`、`end`。优先查确认在该主机上的服务或已知的主机日志标签。用 `log_overview` 的 `start`、`end`、`baseline_start`、`baseline_end` 比较突增的模板。无法把服务日志归到主机时，注明关联需要人确认。
6. 用 `query_incidents` 查看近期列表并按事件时间核对同期告警。发布、备份或导出时间由变更记录或人确认。用 `search_knowledge` 查日志轮转与清理规范。

## 判断依据
- 平稳增长时可估算剩余时间。陡增与日志、备份或导出时间吻合时，增长来源仍需核对文件占用。
- 查不到目标挂载点的历史指标，或只有心跳快照时，写明增长趋势需要人确认，不估算写满时间。

## 需要人来做的后续
清理日志与临时文件、调整日志轮转、扩容磁盘都会改动环境，只作建议，需走审批或工单。
