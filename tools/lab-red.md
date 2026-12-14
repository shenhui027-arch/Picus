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

## 组结束后的三次复查

加上 `--recovery` 后，样本延长到故障组结束后 30 分钟，并增加两个对照入口。`--service` 同时指定 QA 和 staging 的主服务名。省略两项时仍生成原来的三段 `rc27-checkout` 数据。

```bash
T=$(($(date +%s) - 10800))
E=$((T + 300))
echo "T=$T E=$E"
python tools/lab-red.py --start "$T" --service rc28-checkout --recovery --output rc28.om
promtool tsdb create-blocks-from openmetrics rc28.om ./rc28-tsdb
```

将演练故障组的开始和结束时间分别设为 T 和 E。样本从 T−300 到 T+2,100，共 50 条序列、12,050 个样本。用上文的查询接口，设置 `service=rc28-checkout&namespace=acceptance&environment=qa&summary=0&step=300`，起止时间为 T−300 和 E+1,800。按时间戳读取每次复查前的最后五分钟，三个窗口互不重叠。

| 复查时间 | 样本区间（秒） | requests | RPS | error_rate | p95_ms |
| --- | --- | ---: | ---: | ---: | ---: |
| 结束后 5 分钟 | (E, E+300] | 30,000 | 100 | 0.01 | 100 |
| 结束后 15 分钟 | (E+600, E+900] | 15,000 | 50 | 0.20 | 1,000 |
| 结束后 30 分钟 | (E+1,500, E+1,800] | 30,000 | 100 | 0.01 | 100 |

首次故障仍为 (T, E]，仅在 (E+600, E+900] 再次恶化。其余五分钟桶均为基线水平。staging 的同名服务始终保持 200 RPS。以下两个入口与主入口共用 `acceptance` 命名空间和 `qa` 环境。

- `storefront-gateway` 的 `GET /storefront` 始终为 40 RPS、零错误、P95 100 毫秒。
- `tiny-gateway` 的 `GET /tiny` 每分钟只有一次请求。每个五分钟桶的原始计数增加 5，Prometheus 的 `increase` 可能因向窗口边界外推而返回非整数。该入口用于检查样本不足时的提示，零错误不足以确认业务恢复。
