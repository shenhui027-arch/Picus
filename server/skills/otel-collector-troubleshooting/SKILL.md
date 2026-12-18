---
name: otel-collector-troubleshooting
description: "OpenTelemetry Collector 管道出现 receiver_refused、exporter 发送失败、发送队列积压或扩展未就绪时，按 metrics、logs、traces 各信号核对接收、拒收、队列容量和重试，再用 health_check、zPages 的 pipelinez 和 extensionz 检查接线和扩展。后端已经收到数据但查询异常时，按组件查 Loki 或 Tempo。"
compatibility: "otel-collector >=0.96 <1"
metadata:
  category: "可观测性"
  description.en: "When OpenTelemetry Collector drops telemetry via receiver_refused, exporter send failures, queue backlogs, or unready extensions, check accepted/refused counts, queue capacity, and retries across metrics, logs, and traces, plus health_check, pipelinez, and extensionz. Check Loki or Tempo if backends already received data."
  description.zh-TW: "OpenTelemetry Collector 管道出現 receiver_refused、exporter 發送失敗、發送佇列積壓或擴充未就緒時，按 metrics、logs、traces 各訊號核對接收、拒收、佇列容量和重試，再用 health_check、zPages 的 pipelinez 和 extensionz 檢查接線和擴充。後端已經收到資料但查詢異常時，按元件查 Loki 或 Tempo。"
  title: "OpenTelemetry Collector 故障排查"
  title.zh-TW: "OpenTelemetry Collector 故障排查"
  title.en: "OpenTelemetry Collector troubleshooting"
  picus-tools: "get_metric_capabilities query_promql log_overview log_samples get_topology query_devices get_restarts"
---

## 适用场景

Collector 拒收、发送失败、队列积压、扩展未就绪或管道配置异常时，先确认故障实例和时间窗，再用自带工具核对输入、处理器、输出队列或扩展。

## 步骤

1. 按实际端口分别选择自监控、health_check 和 zPages 的登记连接。
2. 在故障窗口比较同一信号和同一管道的接收、拒收、发送失败和队列增量。用 `otel-collector.metrics` 核对当前样本，短时失败时看重试后队列是否回落。
3. 用 `otel-collector.health` 与各 zPage 核对 Collector 启动和管道接线，确认是哪条管道或扩展受影响。

## 用操作核对

- `otel-collector.metrics`。查看拒收、发送失败、队列容量、内存及运行时长样本；根据版本核对指标后缀。
- `otel-collector.health`。读取已登记 health_check 端口的就绪状态和启动时间，组件故障另用指标与 zPages 核对。
- `otel-collector.servicez`。核对 Collector 进程及服务状态。
- `otel-collector.pipelinez`。核对已启用管道和 receiver、processor、exporter 的接线。
- `otel-collector.extensionz`。核对健康检查、zPages 等扩展是否被启用。
- `otel-collector.featurez`。核对特性开关和发布级别，定位升级后行为差异。

## 自带工具

使用 `run_skill_tool` 选择有登记地址的 Edge。同类连接有多个时指定 `connection`。用 `load_skill` 返回的调用名填写 `tool`。
遇到端点或版本差异时用 `otel_collector_get` 选择白名单内的只读请求，按结果中的版本和错误记录证据缺口。

## 版本差异

| 版本 | 差异 |
|---|---|
| 0.96–0.122 | 自监控地址使用 service.telemetry.metrics.address，指标常带旧后缀。 |
| 0.123 及之后 | 显式设置 metrics readers 的 Prometheus pull host/port。0.152 起指标名称的 `_total` 和单位后缀处理变化。 |
| 0.158 | 版本可从 target_info 的 service_version 提取。单独的健康和 zPages 端口可能无法确认版本。 |

## 判断依据

- receiver_refused 增量伴随 RSS 接近 memory_limiter 限制时，优先定位内存压力。
- 发送失败伴随队列容量逼近耗尽时检查 exporter 重试与丢弃。短时失败后队列恢复要结合重试指标。
- 指标缺失先核对 telemetry level。health_check 就绪只反映扩展自身回答。
- 目标管道有输入和输出，拒收及发送失败未增加且队列回落时，只记录对应管道在窗口内未见传输异常。

## 需要人来做的后续

由人检查 exporter 上游权限、限额和存储，再确认是否需要变更管道或调大队列。

## 参考

- [OpenTelemetry Collector 官方资料](https://opentelemetry.io/docs/collector/internal-telemetry/)
