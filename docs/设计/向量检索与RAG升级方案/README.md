# 向量检索与 RAG 升级方案：实测材料

正文见 [../向量检索与RAG升级方案.md](../向量检索与RAG升级方案.md) 第一部分。这一层是关键词检索的基线实测；对标修订加了三样：

- [对标.md](./对标.md)：逐项对照成熟开源方案的结论和据此做的改动；[对标/](./对标/) 是四份带出处链接的调研笔记。
- [实测/](./实测/)：用本机 bge-m3 在同一开发集上跑的真实向量对照实验（关键词、向量、RRF、加权和、门槛扫描）。

| 文件 | 内容 |
|---|---|
| `rageval_test.go.txt` | 一次性评测：导入语料、跑 56 条查询（53 条有答案、3 条负例）、统计片段。扩展名是 `.txt`，不参与编译 |
| `run.sh` | 拿 Docker 锁、起一个临时的 `pgvector/pgvector:pg17`、把评测放进 `server/internal/knowledge/` 跑完再删掉 |
| `summarize.js` | 把结果 JSON 汇总成逐条结果和分类统计：`node summarize.js [结果文件]` |
| `rageval-关键词基线.json` | 2026-11-14 在 `v2` 的 `5cb96599` 上跑出的结果（关键词修补之前） |

语料：`docs/样例文档/` 9 篇、知识库测试里的 4 篇（`http_test.go` 的 `sampleDocs`）、`server/internal/knowledge/testdata` 的 docx 和 4 个 PDF，
加上 `docs/` 下其余的 Markdown 作干扰项（本方案自己的文档除外）。干扰项随仓库文档变化，重跑的数字会有小幅出入。

重跑（在仓库根目录，需要 Docker 和 node）：

```bash
bash "docs/设计/向量检索与RAG升级方案/run.sh"
node "docs/设计/向量检索与RAG升级方案/summarize.js" "docs/设计/向量检索与RAG升级方案/rageval-out.json"
```

这组查询是本文作者写的，写之前看过样例文档的标题目录、没有读正文；相关性按主题判定，不按字面。它的用途是开发集（调参、找问题），
不能当最终的验收集，原因见正文 2.7 节。
