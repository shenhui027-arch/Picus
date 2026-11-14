# PR #163 的真实模型评测

PR #163 描述里评测表的每个数字都能从这里的结果文件复算。开发集、语料、名次的定义与 `server/internal/knowledge/rageval_test.go` 相同：56 条查询（53 条有答案、3 条负例），名次 = 第一个答案文档在前 10 名里的位置，0 表示不在前 10 名。

| 文件 | 内容 |
|---|---|
| `rageval-out.json` | 评测输出：每种做法（只关键词、混合、混合 + 重排、只关键词 + 重排）每条查询的名次、结果数、nDCG、前 10 名文档、耗时；重排的两种做法还记了**送去重排的片段原文**（`passages`，按内容哈希去重）和模型给每段的分数（`rerank`） |
| `rageval-out.md` | 同一次运行由测试打印的表格和逐条名次 |
| `rageval-sum.mjs` | 从 `rageval-out.json` 复算表格（与测试的定义一致）；加一条查询作参数时，列出它送去重排的片段和分数 |
| `rerank-negation-probe.mjs`、`rerank-negation.json` | 重排的反义探针：6 对只差一个否定词的句子（禁止 / 允许、关闭 / 开启……），看重排是否把对的一句排前面。是为这个 PR 写的探针，不是评测集。向量和关键词在同类探针上的结果见上一级目录的 `negation-probe.json`（#156） |

```bash
node rageval-sum.mjs rageval-out.json                              # 表格和各做法名次不同的查询
node rageval-sum.mjs rageval-out.json "Kubernetes" hybrid+rerank   # 这条查询送去重排的片段与分数
```

重跑评测（仓库根目录，需要 Docker、一个 OpenAI 兼容的嵌入服务和一个 Jina / Cohere 风格的重排服务）：

```bash
RAGEVAL_EMBED_URL=http://host.docker.internal:11434/v1 RAGEVAL_EMBED_MODEL=bge-m3 \
RAGEVAL_RERANK_URL=http://host.docker.internal:11435/v1 RAGEVAL_RERANK_MODEL=bge-reranker-v2-m3 bash tools/rageval.sh
```

这次运行：bge-m3 跑在本机 Ollama（CPU），bge-reranker-v2-m3 跑在本机 llama.cpp（CPU，单槽位，批大小 8192）。这是开发集上的结果，不是效果报告。
