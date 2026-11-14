# 真实嵌入模型的开发集实验

`../对标.md` 第 10 节的数据从这里来。和关键词基线（上一级目录的 `rageval_test.go.txt`）用同一份语料、同一批 55 条查询。

| 文件 | 内容 |
|---|---|
| `zz_vectoreval_test.go.txt` | 实验代码：关键词一路调检索接口，向量一路调 OpenAI 兼容的 `/v1/embeddings`，比较只关键词、只向量（两种嵌入输入）、RRF、三档加权和、相似度门槛扫描。扩展名是 `.txt`，不参与编译 |
| `vecrun.sh` | 拿 Docker 锁、起临时 PostgreSQL、把实验和基线评测放进 `server/internal/knowledge/` 跑完再删掉 |
| `vecsum.js` | 汇总：`node vecsum.js vec-bge-m3.json [方法名正则] [逐条对比的方法]` |
| `vec-bge-m3.json` | 2026-11-14 在 PR #152 的代码上、本机 Ollama 的 bge-m3（CPU）跑出的结果 |
| `rageval-关键词修补后.json` | 同一天 PR #152 的关键词基线（附件评测的输出） |

重跑（仓库根目录，需要 Docker、node 和一个嵌入服务）：

```bash
VEC_URL=http://host.docker.internal:11434/v1 VEC_MODEL=bge-m3 bash "docs/设计/向量检索与RAG升级方案/实测/vecrun.sh" "$PWD" "$PWD/vec-out.json"
node "docs/设计/向量检索与RAG升级方案/实测/vecsum.js" vec-out.json
```

嵌入结果按（模型, 文本）缓存在输出目录的 `vec-cache.json`，换方法重跑不再请求嵌入服务。这是开发集实验，不是效果报告，原因见 `../对标.md` 第 10 节和方案 2.7 节。
