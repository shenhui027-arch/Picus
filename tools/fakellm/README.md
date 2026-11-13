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

对话和日志专家优先调用 `log_overview`，未提供该工具时仍调用 `query_logql`。提供 `log_overview` 时，调查先查服务概览，
再查错误率与日志概览；若最后一条用户消息已经附有成功的 `log_overview` 结果，则直接查询所选模板的 `log_samples`，
否则在新查到概览后补查模板原文。模板优先选新出现或突增的 error/fatal，其次选新出现或突增的模板，最后选首个模板；没有模板就不查原文。
预取结果保留原引用号，不占调用轮次；概览回答最多列三个模板，每个都带引用。
调查未提供 `log_overview` 时保留原有的错误率与 `query_logql` 查询。
调查的最后一轮用 `search_knowledge` 找同类历史案例（`type=case`）：有命中时依据里写案例标题和事件号，建议里追加「参考历史案例」；没有命中时如实写没有。

复盘起草：请求带有 `submit_postmortem_draft` 工具时，直接调用它，摘要、根因、经验都摘自材料（没有调查结论时写「材料里没有调查结论，需人工补充」）。

回答里的数值和日志都摘自工具结果的真实内容；取不到就如实写取不到。
