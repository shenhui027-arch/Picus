# fakellm：验收用的假模型服务

**这不是模型**，按固定规则应答，只用于验收和演示「对话 → 流式回复 → 工具调用 → 带依据的结论」这条链路。
只用 Go 标准库，实现 OpenAI 兼容的 `GET /v1/models` 与 `POST /v1/chat/completions`（流式与非流式，认不认 `Authorization` 头都行）。
它不进产品镜像，也不属于 `server/` 模块。

运行：`go run . -listen :8089`（或环境变量 `FAKELLM_LISTEN`）。在 Picus 的模型配置里添加 OpenAI 兼容模型，
Base URL 填 `http://<主机>:8089/v1`，密钥随便填，模型名填下面的剧本名。

剧本（请求里的 `model`）：
- `picus-fake`：默认。对话里按关键词查服务状态、错误率、日志、事件、设备、知识库、拓扑、Kubernetes（问题里有 Pod、重启、k8s 等字样时，先列异常 Pod，再看第一个的详情），或委派专家；调查模式下查完后提交带真实引用号的报告。
- `picus-fake-noreport`：调查时查完数据却不提交报告，演示「未能得出结论」。
- `picus-fake-badref`：报告里引用不存在的 `E99`，被打回后仍然带着，演示校验。
- `picus-fake-loop`：每一轮都调 `query_promql`，演示步数上限。
- `picus-fake-error`：直接返回 HTTP 500，演示模型失败。
- `picus-fake-slow`：文字每片之间停 400 毫秒，演示「停止」。

调查开场若预取了成功的 `get_rca_candidates` 且返回了候选，假模型先调用一次 `trace_error_summary`，服务取告警服务，时间窗沿用预取结果；
再对首位候选证据中的第一个 `trace_id` 调用 `get_trace`，对第一个 `template_id` 调用 `log_samples`，然后提交报告。请求没有提供的工具照旧跳过。
这是固定的推翻尝试剧本，不会自行重新排序：报告选择首位候选，`candidate` 写它的编号，`object` 使用它的对象，根因描述取自它的变化与首个失败调用；
`refutation` 列出补查步骤的引用号并说明现有结果没有推翻该候选，未取得补查结果时如实说明。其余候选最多五条进入 `ruled_out`，
理由取各自第一条反证，没有反证则写「名次靠后，证据弱于所选候选」。`service_anomalies`、`trace_error_summary` 和 `get_rca_candidates`
的报告依据只摘录各自结果；候选编号只出现在引用候选结果的依据里，模板编号只引用实际含有它的步骤。
候选结果的 `verdict` 为 `no_anomaly` 时提交 `inconclusive`，在缺口里说明系统没有发现显著异常，并照录前三条 `blind_spots`。

没有候选结果时保留原有调查计划。对话和日志专家优先调用 `log_overview`，未提供该工具时仍调用 `query_logql`。提供 `log_overview` 时，调查先查服务概览，
再查错误率与日志概览；若最后一条用户消息已经附有成功的 `log_overview` 结果，则直接查询所选模板的 `log_samples`，
否则在新查到概览后补查模板原文。模板优先选新出现或突增的 error/fatal，其次选新出现或突增的模板，最后选首个模板；没有模板就不查原文。
预取结果保留原引用号，不占调用轮次；概览回答最多列三个模板，每个都带引用。
调查未提供 `log_overview` 时保留原有的错误率与 `query_logql` 查询。

回答里的数值和日志都摘自工具结果的真实内容；取不到就如实写取不到。
