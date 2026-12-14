# 事件影响 RED 演练

用合成的 Tempo span metrics 验证 Picus 的请求速率、错误率、P95 延迟和环境筛选。脚本仅生成 OpenMetrics 历史文件，无需第三方 Python 包。它不创建事件或拓扑关系，样本不能证明真实流量、业务损失或实际恢复。

## 生成与导入

在仓库根目录运行以下 Bash 命令。每次使用独立的新目录和与演练 Prometheus 同版本的 promtool。不要导入在用的 TSDB。示例将事件开始时间 T 定在 3 小时前，确保包括恢复期在内的所有样本均早于当前可写时间段。

```bash
T=$(($(date +%s) - 10800))
echo "$T"
python tools/lab-red.py --start "$T" --output rc27.om
promtool tsdb create-blocks-from openmetrics rc27.om ./rc27-tsdb
```

使用 `--storage.tsdb.path=./rc27-tsdb` 启动独立演练 Prometheus，让隔离 Picus 使用该实例。保留 T 供事件时间和查询复用。`--start` 接受 Unix 秒，省略 `--output` 时写标准输出，指定文件时只新建。相同 T 可复现相同序列。每 10 秒采样一次，覆盖 T−300 到 T+600，共 30 条序列、2,730 个样本。单测命令为 `python tools/test_lab_red.py`。

## 查询与预期

在已登录的演练站点查询 `GET /api/v1/telemetry/apm/latency`，参数使用 `service=rc27-checkout&namespace=acceptance&environment=qa&summary=0&step=300`，再加上 `start` 和 `end`，分别填入 T−300 与 T+600 的实际秒值。将 `series` 中各指标按返回的 Unix 毫秒时间戳对齐。请求数除以 300 得到每秒请求数。缺失点应保持未知。

| 窗口结束 | requests | RPS | error_rate | p95_ms |
| --- | ---: | ---: | ---: | ---: |
| T | 30,000 | 100 | 0.01 | 100 |
| T+300 | 15,000 | 50 | 0.20 | 1,000 |
| T+600 | 30,000 | 100 | 0.01 | 100 |

延迟桶单位为秒。每个窗口恰好 95% 的请求落在对应 P95 上界内。浮点结果允许舍入误差。事件页使用故障组开始时间 T，仅对比前两段，恢复段可通过上述查询核对。

- 添加 `endpoint=POST%20%2Fcheckout`，故障窗口应为 9,000 次请求，其中 3,000 次错误。添加 `endpoint=GET%20%2Fcart`，三个窗口均为 6,000 次请求、零错误。
- 改成 `environment=staging`，同服务、同命名空间、同名结算接口始终为 200 RPS、零错误。省略环境筛选时故障窗口会混入干扰流量，得到 250 RPS 和 4% 错误率。
