---
name: disk-growth
description: "磁盘使用率告警或空间不断减少时，算出还能撑多久、是缓慢增长还是突然增长，并找线索。"
metadata:
  category: "主机"
  description.en: "Estimate when a filesystem might fill up and investigate when and why disk use started growing."
  description.zh-TW: "磁碟使用率告警或可用空間持續減少時，估算剩餘時間並找出成長的起點與可能原因。"
  picus-tools: "query_devices get_metric_capabilities query_promql log_stats log_overview query_incidents search_knowledge"
  title: "磁盘空间增长分析"
  title.en: "Disk space growth"
  title.zh-TW: "磁碟空間成長分析"
---
## 适用场景
主机磁盘使用率告警、可用空间或 inode 持续下降，或容器可写层在长大，需要判断多久会写满、增长从何时开始。

## 步骤
1. 用 `query_devices` 按 `id` 或 `name` 查设备，取 `hostname`、`disks` 与 `latest_metrics`。先按告警挂载点核对字节余量、inode 和只读状态。容器或 Pod 先确认告警是否来自可写层或实际挂载的卷。
2. 用 `get_metric_capabilities(device="<设备 ID>")` 拿主机指标的口径和这台设备的主机选择器（工具结果的 `selector`，下面记作 `<选择器>`）。主机类指标不存在、或对不上这台设备时，照工具的结论写明，只用心跳快照并注明时间，不估算写满时间。
3. 各挂载点使用率：node_exporter 用 `100 * (1 - node_filesystem_avail_bytes{<选择器>,fstype!~"tmpfs|overlay|squashfs"} / node_filesystem_size_bytes{<选择器>,fstype!~"tmpfs|overlay|squashfs"})`；OTel 用 `100 * sum by (mountpoint) (system_filesystem_usage_bytes{<选择器>,state="used"}) / sum by (mountpoint) (system_filesystem_usage_bytes{<选择器>,state=~"used|free"})`。
4. 目标挂载点的剩余空间历史（node_exporter 的 `node_filesystem_avail_bytes`，OTel 的 `system_filesystem_usage_bytes{state="free"}`）。样本够且趋势稳定时用 `predict_linear(<剩余空间序列>[6h], 86400)` 估算，负值表示按该趋势 24 小时内写满；用 `lookback_minutes=10080` 看一周内是缓慢增长还是突增。
5. 事件调查提供文件占用工具时，按已确认的设备与告警挂载点读取占用最大的目录和文件，记录路径、已分配字节及采集时间。扫描不完整时注明范围。用故障窗的日志或指标核对占用来源及增长时间。
6. inode：node_exporter 看 `node_filesystem_files_free / node_filesystem_files`，OTel 看 `system_filesystem_inodes_usage`（`state` 分 used、free）。文件系统变成只读看 `node_filesystem_readonly == 1`。
7. 容器可写层在长：工具结果的 `binding.container` 给出这台主机的容器选择器（写成 `<label>="<value>"`）且容器类有 `container_fs_usage_bytes` 时，用 `topk(5, deriv(container_fs_usage_bytes{<容器选择器>,container!="",container!="POD"}[1h]))`（独立部署的 cAdvisor 把容器名放在 `name`，改用 `name!=""`）找增长最快的容器，再看它的日志量。
8. 以陡增时刻为界，对前后各同样长的有界区间用 `log_stats`，传 RFC3339 的 `start`、`end`；用 `log_overview` 的 `start`、`end`、`baseline_start`、`baseline_end` 比较突增的模板。无法把服务日志归到主机时注明。
9. 用 `query_incidents` 核对同期告警，用 `search_knowledge` 查日志轮转与清理规范。

## 判断依据
- 平稳增长时可估算剩余时间。陡增与日志、备份或导出时间吻合时，增长来源仍需核对文件占用。
- 剩余空间还多但 inode 用尽，通常是大量小文件。
- 数据源里没有这类指标、或对不上这台设备时，按工具给出的原因写明，不估算写满时间。
- 同一挂载点的可用字节和 inode 余量稳定时，只记录该挂载点在已采样窗口内未见持续增长风险。

## 需要人来做的后续
清理日志与临时文件、调整日志轮转、扩容磁盘都会改动环境，只作建议，需走审批或工单。
