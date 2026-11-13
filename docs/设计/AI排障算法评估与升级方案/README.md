# 实验材料

配套文档：[../AI排障算法评估与升级方案.md](../AI排障算法评估与升级方案.md)。这里的代码是实验脚本和方案原型，不是产品实现。

## 文件

| 文件 | 作用 |
|---|---|
| `rcaexp.py` | 公共库：访问 Loki；按 `agenttools/logs.go` 和 `agent/engine.go` 重放现有 `query_logql` 的输出与 16 KiB 截断；模板提取原型（变量遮蔽、分桶合并、两窗对比打分） |
| `gen_logs.py` | 往 Loki 推带标注的合成故障日志：`s2` 延迟升高、`s3` 依赖故障、`s4` 日志突增、`scale*` 只有基线 |
| `measure.py` | 对一个场景量化「现状的 6 次日志查询」和「日志概览原型」 |
| `scale.py` | 日志量变大后各种取数方式的耗时 |
| `数据/truth-*.json` | 每个场景的标注：根因服务、根因日志的特征、故障开始时间 |
| `数据/result-*.json` | 每个场景的量化结果（每次查询的明细、原型的排名） |
| `数据/overview-*.json` | 原型给模型的概览原文 |
| `数据/scale-*.json` | 每分钟 1 万行、10 万行两档的耗时 |
| `数据/run-calibration.json` | 用 fakellm 跑一次真实调查读到的上下文构成（每轮固定开销） |

## 调研原稿

`调研/` 下是四份公开资料调研的原稿（日志模式、确定性根因定位、智能体工具设计、异常起点），带来源链接。它们是子代理写的初稿，里面标了哪些核实过、哪些是凭已有知识写的。主文档 3.4 节是复核后的版本，两者不一致时以主文档为准。抽查 12 处关键来源后发现的出入：

- `异常起点.md` 里把 BARO 论文的 25%、33%、62% 说成「异常时刻不准对排序的影响」。实际这三个数是换用不同异常检测器时的性能波动。
- OpenRCA 的 335 个故障、11.34% 这些数字，抽查时项目页抓不到正文，没能确认。
- Coroot「每次发给模型约 10–20k token」在它的文档页上查不到，出处是它的博客，没有复核。

## 重跑

需要 Docker。不连真实模型，不用任何密钥。

```bash
# 1. 起自己的环境（项目名 picus-rca，端口自己定，别用 5280）
cat > /tmp/rca.env <<'EOF'
PICUS_DB_PASSWORD=rca-local-db-pw
GRAFANA_ADMIN_PASSWORD=rca-local-grafana-pw
PICUS_ALERT_WEBHOOK_TOKEN=rca-local-webhook-token
PICUS_PORT=5440
GRAFANA_PORT=5441
OTLP_GRPC_PORT=4447
OTLP_HTTP_PORT=4448
EOF
docker compose -p picus-rca -f deploy/compose.yaml --env-file /tmp/rca.env --profile demo \
  up -d --build picus postgres prometheus loki tempo otel-collector picus-demo alertmanager

# 2. 在本目录里，用同一个网络跑脚本
cd docs/设计/AI排障算法评估与升级方案
run() { docker run --rm --network picus-rca_default -v "$PWD:/exp" -w /exp -e PYTHONIOENCODING=utf-8 python:3.12-alpine python "$@"; }

run gen_logs.py s2 2000 30 10      # 场景、每分钟基线行数、总分钟数、故障分钟数
run gen_logs.py s3 2000 30 10
run gen_logs.py s4 2000 30 10
run measure.py s1                  # s1 用演示负载，等它跑过至少一轮故障（每 10 分钟的前 3 分钟）
run measure.py s2; run measure.py s3; run measure.py s4

run gen_logs.py scale10k 10000 12 0 && run scale.py scale10k
run gen_logs.py scale100k 100000 10 0 && run scale.py scale100k

# 3. 清理
docker compose -p picus-rca -f deploy/compose.yaml --env-file /tmp/rca.env --profile demo down -v
```

Windows 的 Git Bash 下挂载路径要写成 `$(pwd -W)` 并加 `MSYS_NO_PATHCONV=1`。

## 读结果时要知道的

- 「现状」不是真实模型的行为，是按模型常见做法定的 6 次查询：告警服务的错误日志 50 行、错误加警告 200 行、全部级别 100 行、三个依赖各 100 行错误。
- token 一律按 3 字节 1 个估，和 `server/internal/agent/context.go` 的 `BytesPerToken` 一致；对英文和 JSON 偏大。
- 合成负载的随机数种子取自场景名，每次重跑的时间戳不同，行数和排名会有小的出入。
- 单机 Loki、镜像默认配置。`scale.py` 的耗时只说明量级。
- 原型里已知的不准：排除刷屏模板时只用了一个常量词做行过滤，两个模板共用一个类名时加权后的行数会偏（`result-s4.json` 里「下单失败」是 1846 行，实际 3000 行）。排名不受影响。

## 第一期落地后：评测与对比

第一期（日志概览）的验收不再用上面的 Python 脚本，改成产品仓库里可重复跑的评测：

- 场景和 Loki 替身在 `server/internal/logeval`：十七个带标注的场景（s1–s4 是上面四个场景的移植，s5–s10 是多行堆栈、纯中文、没有级别、变长 SQL、行首是变量、每行都不一样，s11–s17 是复核时补的反例：跨服务同短语、长尾 info、无级别 access 日志、Serilog 风格 JSON、杂乱 error 流里的新根因、延迟调查、退出码），按固定种子生成，每行带它出自哪个模板的标注。
- 评测是一个 Go 测试，走真实的 telemetry 接口和工具，规则式打分，不需要起环境也不需要模型，随 `tools/gate.sh` 一起跑：

  ```bash
  # 在 server/ 下（本机没有 Go 时放进 golang:1.24-alpine 容器里跑）
  go test ./internal/agenttools -run TestLogOverviewEval -v
  LOGEVAL_REPORT=eval.md go test ./internal/agenttools -run TestLogOverviewEval      # 另存一份 Markdown 表
  LOGEVAL_LOKI_URL=http://loki:3100 go test ./internal/agenttools -run TestLogOverviewEval -v   # 把场景推进真实 Loki 再评，用来核对替身
  ```

  用真实 Loki 核对时要用一套单独的 Loki：场景里的服务名（如 `order-api`）和演示负载重名，推进同一套环境会污染那里按服务名查的日志。
- 夹具没有用「录下来的 Loki 响应」：录制的响应和具体的查询语句绑定，取数策略一改就全部失效。替身实现的是 telemetry 用到的那几种查询，并在真实 Loki 3.4.2 上用同一套场景核对过（排名、查询次数、读取行数一致）。
- 真实模型的升级前后对比用 `tools/rca-compare.sh`（用法在脚本开头）。它没有连过真实模型，数字要由配好模型的人来跑。
