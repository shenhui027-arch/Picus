# 切片审计与 CPU / GPU 一致性实测

`../切片.md` 第 1 节、第 2.6 节的数字从这里来。语料与开发集评测相同（`docs/样例文档`、测试里的样例文档、`docs/` 下的产品文档、`server/internal/knowledge/testdata` 的 Word 和 PDF），代码部分用本仓库自己的 `server/`、`web/src`。都在 PR #163 的代码（`5f055b3b`）上跑。

| 文件 | 内容 |
|---|---|
| `chunkaudit_test.go.txt` | 审计代码：调用导入时的 `parseFile` 和仓库的 `splitText`，统计片段长度、过短片段、被切开的表格 / 列表 / 代码块、续片缺表头、引导句与它引出的列表分离、PDF 跨页断句、代码长单元的细分，以及嵌入与重排的输入长度。扩展名是 `.txt`，不参与编译 |
| `run-audit.sh.txt` | 拿 Docker 锁，把审计代码放进 `server/internal/knowledge/` 用 `go test -run TestChunkAudit` 跑，需要一个带 bge 分词器的 llama.cpp 服务（`/tokenize`）做真实 token 计数 |
| `chunkaudit.json` | 2026-11-14 的审计结果 |
| `ollama-context-probe.mjs` | 查 Ollama 的 `/v1/embeddings` 对超长输入是报错还是截断：逐步加长输入，看 `usage.prompt_tokens` 和相邻两次向量的余弦 |
| `cpugpu.mjs` | 同一个 bge-m3 在 CPU（`picus-embed`）和 GPU（`picus-embed-gpu`）上：每个片段两边向量的余弦，以及文档和查询分别在两边算时，精确近邻检索的前 10 名与全 CPU 是否一致 |
| `cpugpu.json` | 2026-11-14 的结果 |

审计输出的 token 数有两种：`estimateTokens`（代码里的估算）和 llama.cpp `/tokenize` 的真实值（bge-reranker-v2-m3 的分词器，与 bge-m3 相同，都是 XLM-RoBERTa 的 SentencePiece）。
