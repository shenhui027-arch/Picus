# 四个开源 RAG 产品的检索设计调研（只读源码，仅取思路）

方法说明：WebFetch 对 github.com blob 与 ragflow.io docs 全部返回 404，改为浅克隆各仓库只读阅读。**未读取**官网文档站与维护者博客（见文末"未找到/未覆盖"）。标注 [推断] 表示由代码推出而非原文明示。

版本锚点（所有链接均指向该 ref）：
- RAGFlow：`v0.27.3`（Python 版）。仓库当前 `v1.0.0` 已重写为 Go（`internal/`），Python 的 `rag/` 目录不存在，故以 v0.27.3 为准。 https://github.com/infiniflow/ragflow/tree/v0.27.3
- Dify：`main` @ `5199e1cb`。 https://github.com/langgenius/dify/tree/5199e1cb
- Onyx：`main` @ `82c169c`（后端已从 Vespa 换成 OpenSearch）。 https://github.com/onyx-dot-app/onyx/tree/82c169c
- Open WebUI：`v0.13.3`（b0e6098）。 https://github.com/open-webui/open-webui/tree/v0.13.3

记号：R=RAGFlow，D=Dify，O=Onyx，W=Open WebUI。路径均相对各仓库根。

---

## Q1 切分与上下文

**R**
- 默认 naive 方法：`chunk_token_num` 默认 512，delimiter 默认 `\n`，auto_keywords=0，auto_questions=0。`api/utils/api_utils.py` L360-372。 https://github.com/infiniflow/ragflow/blob/v0.27.3/api/utils/api_utils.py
- 重叠：配置项 `overlapped_percent`（UI "Overlapped percent (%)"）；`naive_merge(... overlapped_percent=0 ...)` 函数默认 0 [默认值以代码签名为准]。 https://github.com/infiniflow/ragflow/blob/v0.27.3/rag/nlp/__init__.py （`naive_merge` L1630，`_merge_paragraph_groups` L1434，阈值=`token_size*(100-overlap)/100`）
- 自定义 delimiter（反引号包裹）时忽略 chunk_token_num，每段独立成块（同文件 `naive_merge_with_images`）。
- 结构感知：多种模板（General/Table/Q&A/Manual/Paper/Book/Laws/One 等）；PDF 默认 DeepDoc（OCR+表格结构识别+版面分析）；`tree_merge`（按标题层级合并，L1271）；Parent-child（"Child chunk are used for retrieval"）。 https://github.com/infiniflow/ragflow/blob/v0.27.3/docs/guides/dataset/configuration.md
- 表格：Table 方法每行一块；列角色可设 Indexing/Metadata/Both，默认 Auto=全列入块文本并存为元数据；Excel 可转 HTML；图/表有"上下文窗口"设置。同上 configuration.md L90-177。
- 上下文增强：auto-keyword、auto-question（LLM 生成，存入 `important_kwd`/`question_kwd`）、TOC 增强（`retrieval_by_toc`，search.py L1034）、RAPTOR。**不把标题路径拼进块文本做 contextual header**；标题只存为 `docnm_kwd/title_tks` 字段 [推断，未见拼接代码]。

**D**
- 默认规则：`DocumentService.DEFAULT_RULES`：delimiter `\n`、`max_tokens` 1024、`chunk_overlap` 50；automatic 模式 500/50；后端硬上限 `INDEXING_MAX_SEGMENTATION_TOKENS_LENGTH=4000`。 https://github.com/langgenius/dify/blob/5199e1cb/api/services/knowledge/dataset_service.py L1423-1445 ； https://github.com/langgenius/dify/blob/5199e1cb/api/models/dataset.py L326 ； https://github.com/langgenius/dify/blob/5199e1cb/api/configs/feature/__init__.py L1457
- 递归切分器分隔符 `["\n\n","\n","。",". "," ",""]`（含中文句号）。 https://github.com/langgenius/dify/blob/5199e1cb/api/core/rag/splitter/fixed_text_splitter.py L38
- 三种索引处理器：paragraph / parent_child（父子块，小块检索大块返回）/ qa（问答对）。 https://github.com/langgenius/dify/tree/5199e1cb/api/core/rag/index_processor/processor
- 另有"summary index"（LLM 摘要向量，`generate_summary_index_task`、`regenerate_summary_index_task`）。未见 contextual-retrieval 式前缀；标题路径拼接：not found。

**O**
- 块 = 512 token（`DOC_EMBEDDING_CONTEXT_SIZE = 512`），**overlap=0**（注释"不支持 overlap，不清楚是否有益"）；用 chonkie `SentenceChunker` 做句子感知切分；表格有 `tabular_section_chunker`；可选 multipass（额外 4 个 150 token mini-chunk，`MINI_CHUNK_SIZE=150`）与 large chunk（`LARGE_CHUNK_RATIO=4`）。 https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/onyx/indexing/chunker.py L20-72 ； https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/onyx/configs/app_configs.py L1566-1583 ； https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/shared_configs/configs.py L43
- 上下文：每块前拼 `title_prefix`（标题+分隔符）、后拼 metadata suffix；标题+元数据占用不得超过块的 25%（`MAX_METADATA_PERCENTAGE=0.25`），超限则丢掉元数据；可选 Contextual RAG（`ENABLE_CONTEXTUAL_RAG`，默认关）：块首加 doc_summary、块尾加 chunk_context（LLM 生成），为其预留 token；整篇能装进单块则跳过；剩余正文 ≤256 token（`CHUNK_MIN_CONTENT`）则放弃 contextual。 https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/onyx/indexing/chunker.py L224-262
- 标题路径（heading path）：not found，只有文档标题。

**W**
- 默认：`CHUNK_SIZE=1024`（**字符**，注释"约 MiniLM 256 token"）、`CHUNK_OVERLAP=100`、`CHUNK_MIN_SIZE_TARGET=0`；`RAG_TEXT_SPLITTER` 默认空=RecursiveCharacterTextSplitter，可选 `token`（tiktoken cl100k_base）/`token_transformers`。 https://github.com/open-webui/open-webui/blob/v0.13.3/backend/open_webui/config.py L1064-1078
- 默认先按 Markdown 标题（# 到 ######）切（`ENABLE_MARKDOWN_HEADER_TEXT_SPLITTER` 默认 True，`strip_headers=False` 标题留在正文），再按字符/token 切；块元数据里有 `headings` 列表。 https://github.com/open-webui/open-webui/blob/v0.13.3/backend/open_webui/routers/retrieval.py L1446-1507
- 表格特殊处理：not found。contextual 前缀：不进向量文本（见 Q2）。

---

## Q2 嵌入输入的确切文本

**R**：`rag/svr/task_executor.py::embedding`（L751-800）。
- 文档向量 = `0.1 * title_vec + 0.9 * content_vec`（`filename_embd_weight` 默认 0.1）；**标题单独嵌入一次，与每块向量按权重混合，不是文本前缀**；并且只取 `tts[0:1]`（同一批文档共用第一个标题向量）。
- content 文本：若该块有 `question_kwd`（auto-question），**只嵌入问题（换行拼接）**，不嵌入正文；否则 `content_with_weight`，且先去掉 `<table><td>…` 等标签。空串替换为 "None"。截断到 `max_length-10`。
- 查询侧：不加 instruction 前缀 [未见]。 https://github.com/infiniflow/ragflow/blob/v0.27.3/rag/svr/task_executor.py

**D**：嵌入 `page_content`（Q&A 模式嵌入问题）；`CacheEmbedding` 按文本 hash+模型缓存（见 Q3）。未见标题/元数据前缀、未见 query instruction 前缀：not found。 https://github.com/langgenius/dify/blob/5199e1cb/api/core/rag/embedding/cached_embedding.py

**O**：`generate_enriched_content_for_chunk_embedding(chunk)` = `title_prefix + doc_summary + content + chunk_context + metadata_suffix_semantic`；关键词索引文本则用 `metadata_suffix_keyword`（只有元数据值，空格拼接）；语义后缀形如 `Metadata:\n\tkey - value`。 https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/onyx/document_index/chunk_content_enrichment.py L1-14 ； https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/onyx/indexing/embedder.py L123-170
- 查询/文档前缀：SearchSettings 有 `query_prefix`/`passage_prefix`（嵌入器 `EmbedTextType.QUERY/PASSAGE`），默认由模型规格给出，兜底 `"search_query: "`/`"search_document: "`（nomic 风格）。 https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/onyx/configs/model_configs.py L58-76
- 默认自托管嵌入模型：`ibm-granite/granite-embedding-97m-multilingual-r2`（多语言）；旧默认 nomic-embed-text-v1。 https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/shared_configs/configs.py L38-39

**W**：嵌入文本 = 块 `page_content`（换行替换为空格），可配 `RAG_EMBEDDING_CONTENT_PREFIX`、`RAG_EMBEDDING_QUERY_PREFIX`（默认 None）；**元数据/标题不进向量文本**（`enable_enriched_texts` 只影响 BM25 文本：拼 Filename×2、Title、`Section: h1 > h2`、Source，见 Q5）。 https://github.com/open-webui/open-webui/blob/v0.13.3/backend/open_webui/routers/retrieval.py L1511-1590 ； https://github.com/open-webui/open-webui/blob/v0.13.3/backend/open_webui/retrieval/utils.py L362-393

---

## Q3 增量更新、删除同步、失败重试、任务队列

**R**
- 块 ID = `xxh64(content + doc_id)`，同内容幂等覆盖（task_executor L439、L739、L927）。
- 重新解析：`new_task` 计算任务 digest，可复用上次任务的块（`reuse_prev_task_chunks`），其余旧块 `docStoreConn.delete({"id": pre_chunk_ids})` 清理；任务记录 `chunk_ids` 以便取消/回滚。 https://github.com/infiniflow/ragflow/blob/v0.27.3/api/db/services/task_service.py L469-620
- 数据源同步：`poll_range_start` 时间窗口增量（`reindex=="1"` 则全量），部分连接器支持 `fingerprint`/`content_hash`，指纹相同则跳过拉取与嵌入（"unchanged blobs aren't re-embedded"）；`sync_deleted_files` 开启后跑 PRUNE 任务，用轻量快照对比清理失效文档。 https://github.com/infiniflow/ragflow/blob/v0.27.3/rag/svr/sync_data_source.py L181、L464-520、L238、L358-385
- 重试：任务 `retry_count>=3` 即放弃并标 FAIL；嵌入分批（`EMBEDDING_BATCH_SIZE`）+ 限流 + 60s 超时。队列：Redis Stream 消费组（`REDIS_CONN.queue_consumer`，未 ack 迭代器恢复），多 task_executor 心跳。 task_service.py L225-245；task_executor.py L254-259、L1884-1946

**D**
- Celery 任务体系：`document_indexing_task`、`document_indexing_update_task`（先 `index_processor.clean` 再重建）、`clean_document_task`、`retry_document_indexing_task`、`remove_document_from_index_task` 等。 https://github.com/langgenius/dify/tree/5199e1cb/api/tasks
- 块级 hash：`doc_hash = generate_text_hash(content)` 存入 segment（`index_node_hash`）。
- **嵌入缓存**：`CacheEmbedding.embed_documents` 以（模型, 文本 hash）查 `Embedding` 表，命中不重复调用；查询向量另有 Redis 缓存（TTL）。 cached_embedding.py L27-130
- Notion 同步以 `last_edited_time` 判变（`document_indexing_sync_task.py` L53-68）。重试：用户点击重试 + Redis 标记键，非自动退避 [推断]。

**O**
- 两道闸（`indexing_pipeline.py` L418-450）：Gate1 连接器给的 `doc_updated_at` 未前进则跳过；Gate2 `DocumentBase.content_hash()` 与库中比较，相同则跳过；`doc_updated_at` 前进则以其为准不看 hash；**权限变化绕过两道闸**；hash 在向量库写入成功后才落库。 https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/onyx/indexing/indexing_pipeline.py
- 连接器 checkpoint + docfetching/docprocessing 两级 Celery（队列表见 `backend/onyx/background/README.md`）；删除靠 pruning（对比连接器当前文档清单与已索引清单）与 connector_deletion 任务。 https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/onyx/background/README.md ； https://github.com/onyx-dot-app/onyx/tree/82c169c/backend/onyx/background/celery/tasks/pruning
- 失败：嵌入先整批，失败则逐文档重试（`embedder.py` L222-274），限流超时则整批失败；docprocessing 记录 `retry_after`；成本类错误（计费上限）停止重试防烧钱（docprocessing/tasks.py L830、L1319）。

**W**
- 写入前用 `metadata.hash` 查重（`has_duplicate_content`，同 file_id 允许重加，不同 file_id 判重复拒绝）；块级无 hash 增量；文件删除用 `delete(collection, filter={'file_id':...})`，另按 `hash` 兜底。 retrieval.py L1389-1445；knowledge.py L1635、L1726-1728
- 目录同步有 diff（新增/删除文件列表，knowledge.py L1923-2014）。嵌入有超时（`RAG_EMBEDDING_TIMEOUT`）与批缓冲；失败即异常，无后台重试队列：not found。任务队列：无（FastAPI 内同步/协程执行）。

---

## Q4 更换嵌入模型

**R**：数据集可改 `embd_id`（`dataset_api_service.py` L382-392 仅校验模型可用，不做强制重建）；文档说"已解析后更改通常影响索引，需谨慎"；ES 向量列名带维度 `q_<dim>_vec`（所以不同维度能共存于索引 [推断]）；实际操作是重新解析文档。无并行双索引、无一键切回：not found。 https://github.com/infiniflow/ragflow/blob/v0.27.3/docs/guides/dataset/configuration.md L21

**D**：改嵌入模型后触发 `deal_dataset_vector_index_task(action="update")`：把已完成文档标记 `indexing`，**先清空整个数据集向量索引**，再逐文档用已存 segment 重新嵌入（无需重新解析源文件），并另起任务重生成 summary 向量。是就地重建，期间检索不可用，无并行索引。 https://github.com/langgenius/dify/blob/5199e1cb/api/services/knowledge/dataset_service.py L721-760 ； https://github.com/langgenius/dify/blob/5199e1cb/api/tasks/deal_dataset_vector_index_task.py L101-145

**O（已验证存在"后台重建再切换"）**：SearchSettings 有 `PAST/PRESENT/FUTURE` 三态；改模型创建 FUTURE（二级索引），后台重建，`check_and_perform_index_swap` 按 `SwitchoverType`（`REINDEX` 等所有 cc-pair 都成功索引后切换 / `ACTIVE_ONLY` 只等未暂停的 / `INSTANT` 立即切换）切换，旧的转 PAST；重建期间默认暂停对主索引的更新（`DISABLE_INDEX_UPDATE_ON_SWAP`）；FUTURE 构建时忽略 PRESENT 的 hash 闸以免互相抑制。新增 **port 流**：直接取 PRESENT 里已存块重新嵌入（`port_reembed.py`，MODEL_ONLY 与 AUGMENTATION 两策略），不再重拉源文档。**取消**：未切换前可取消，FUTURE 置 PAST 并回收其索引；INSTANT 切换后不可回退（代码里明确报错）。 https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/onyx/db/swap_index.py L506-620 ； https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/onyx/indexing/port_reembed.py ； https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/onyx/server/manage/search_settings.py L735-793 ； https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/onyx/configs/app_configs.py L1560-1565

**W**：改嵌入配置只是写配置（`update_embedding_config`，retrieval.py L513）并卸载模型；**不自动重建**；需管理员手动调 `POST /knowledge/reindex`（逐知识库删集合再重嵌，knowledge.py L366-470）；每块元数据里存 `embedding_config{engine,model}` 以便识别 [retrieval.py L1517]。无并行索引。

---

## Q5 混合检索与融合

**R**（v0.27.3）
- 默认向量权重 `vector_similarity_weight=0.3`（词项 0.7），`similarity_threshold=0.2`，`top_n=6`，`top_k=1024`，`rerank_candidates_count=64`，`knn_top_k=1024`，`knn_num_candidates=2048`。 https://github.com/infiniflow/ragflow/blob/v0.27.3/api/db/db_models.py L1479-1485 ； https://github.com/infiniflow/ragflow/blob/v0.27.3/rag/nlp/search.py L255-270、L717-770
- 融合是**加权线性和，非 RRF**：Infinity 引擎在库内 `weighted_sum`（文本 0.7/向量 0.3，各路先归一化）；Elasticsearch 路径库内只把关键词 query 与 knn 做布尔/得分相加（keyword `bool.boost=1-vector_weight`），最终排序在 Python 端 `rerank()`：`sim = 0.7*token_sim(+同义词/权重) + 0.3*cosine`（`hybrid_similarity`，query.py L170-178），再加 PageRank/标签特征分。 es_conn.py L252-296 ； search.py L640-672
- `min_match`：关键词路径要求 30% 词命中（`minimum_should_match=0.3`），无结果则降到 0.1；`vector_similarity_weight>=0.8` 时不要求（`min_match = weight<0.8`）。纯向量空结果时回退把相似度阈值降到 0.17。 search.py L312、L348-373、L782
- 字段加权：`title_tks^10, title_sm_tks^5, important_kwd^30, important_tks^20, question_tks^20, content_ltks^2, content_sm_ltks`（query.py L32-40）；重排时 token 集合 = 内容 + 标题×2 + 关键词×5 + 问题×6。
- 注意：文档页写"向量权重 0.3，则另一部分 0.7"，与代码一致。

**D**
- 检索方式：semantic / full_text / keyword（jieba 关键词表）/ hybrid。hybrid = 并行跑向量与全文，按（provider, doc_id）去重，再进 `DataPostProcessor`。 https://github.com/langgenius/dify/blob/5199e1cb/api/core/rag/datasource/retrieval_service.py L792-927
- 融合两种：**WEIGHTED_SCORE**（`vector_weight*cosine + keyword_weight*score`，UI 默认 semantic 0.7 / keyword 0.3；纯向量=1/0，纯全文=0/1）或 **RERANKING_MODEL**。加权重排里的"关键词分"是对候选集做的 TF-IDF+jieba 余弦（注释称 BM25）。 https://github.com/langgenius/dify/blob/5199e1cb/api/core/rag/rerank/weight_rerank.py L26-160 ； https://github.com/langgenius/dify/blob/5199e1cb/web/models/datasets.ts L293-305
- 无 RRF。hybrid 时向量路阈值强制为 0，阈值在融合后统一应用。默认 `top_k=4`；后端 `score_threshold_enabled` 默认 False；UI 开启时默认值 0.8（`DATASET_DEFAULT`）。 retrieval_service.py L328；dataset_retrieval.py L101-108；web/config/index.ts L142-145

**O**
- OpenSearch 原生 hybrid：两个子查询——内容向量 kNN + "标题/内容合并关键词"查询；**归一化 min_max（默认）或 z_score（环境变量 `HYBRID_SEARCH_NORMALIZATION_PIPELINE`=2），组合 arithmetic_mean，权重固定 0.5/0.5**；子查询候选数 `DEFAULT_NUM_HYBRID_SUBQUERY_CANDIDATES=500`；HNSW `M=32, ef_construction=256, ef_search=500`。无 RRF。 https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/onyx/document_index/opensearch/search.py L76-152、L925-985 ； https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/onyx/document_index/opensearch/constants.py L20-56、L137-156
- 关键词子查询：`match(title,or,boost 0.1)` + `match_phrase(title,slop1,0.2)` + `match(content,or,1.0)` + `match_phrase(content,slop1,1.5)`；明确拒绝 minimum_should_match 与 fuzziness（"实测召回略降"）。search.py L1020-1075
- 文档自述缺点：缺失一路得 0 分，归一化后"相对抬高"（README 与 search.py 注释）。 https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/onyx/document_index/opensearch/README.md
- `HYBRID_ALPHA` 默认 0.5，**当前只用来决定 query_type（≤0.2 视为 KEYWORD）**，不再作为融合权重；`NUM_RETURNED_HITS=50`。 https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/onyx/context/search/retrieval/search_runner.py L55-75 ； https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/onyx/configs/chat_configs.py L6、L86

**W**
- 默认**关闭**混合（`ENABLE_RAG_HYBRID_SEARCH` 默认 false）；`RAG_HYBRID_BM25_WEIGHT=0.5`、`RAG_TOP_K=10`、`RAG_TOP_K_RERANKER=10`、`RAG_RELEVANCE_THRESHOLD=0.0`。 https://github.com/open-webui/open-webui/blob/v0.13.3/backend/open_webui/config.py L957-965
- 两条实现：(a) **原生**（向量库 `hybrid_search`：milvus、pgvector 有）；pgvector 版 = 向量 top-k + `ts_rank_cd(to_tsvector('simple',text))` top-k，**加权 RRF，`rank_constant=60`，score=w/(60+rank)**，w=bm25_weight 或 1-bm25_weight，按 id 累加。 https://github.com/open-webui/open-webui/blob/v0.13.3/backend/open_webui/retrieval/vector/dbs/pgvector.py L579-642 ； https://github.com/open-webui/open-webui/blob/v0.13.3/backend/open_webui/retrieval/vector/utils.py L91-148 （注意 pgvector 原生路径遇到 `filter` 参数就返回 None 回退，L588）(b) **回退**：内存 `rank_bm25.BM25Okapi` + 向量，用 LangChain `EnsembleRetriever`（加权 RRF，其常数默认 60 [推断，未读库源码]），以块内容 SHA-256 做 id 去重。 retrieval/utils.py L483-606
- 融合之后**分数被重算**：`RerankCompressor`——有 reranker 用 reranker 分，否则**重新嵌入 query 与候选文本算余弦**，再按 `RAG_RELEVANCE_THRESHOLD` 过滤、取 `top_k_reranker`。即最终显示/阈值用的分数不是 RRF 分。 retrieval/utils.py L1820-1880

---

## Q6 重排

**R**：可选；默认不选 reranker 时用上面"0.7 token + 0.3 cosine"本地重排；选了则 `0.7*token_sim + 0.3*rerank_score`，其中 rerank 分被**统一 min-max 归一到 [0,1]**（`RerankModel.Base.similarity`）。候选数 `rerank_candidates_count=64`，输出 `top_n`（默认 6）；开 rerank 时不支持翻页（page 必须为 1）。支持 Jina、Cohere、Voyage、SiliconFlow、通义、NVIDIA、vLLM/xinference/LocalAI/GPUStack/HuggingFace TEI、OpenAI 兼容 API、Bedrock 等（`rag/llm/rerank_model.py` 类列表）；喂给 reranker 的是自然文本而非分词后文本。 https://github.com/infiniflow/ragflow/blob/v0.27.3/rag/llm/rerank_model.py ； search.py L673-712、L717-760

**D**：可选；默认 `reranking_enable=False`。模型型 rerank 由 provider 抽象（`rerank_model.py` 的 `fetch_text_rerank`，另有多模态）；另有 `weight_rerank`。`top_n=top_k`（默认 4），`score_threshold` 传给 runner。具体模型清单：not found（走 provider 插件）。 https://github.com/langgenius/dify/blob/5199e1cb/api/core/rag/rerank/rerank_model.py ； https://github.com/langgenius/dify/blob/5199e1cb/api/core/rag/retrieval/dataset_retrieval.py L101-108

**O**：当前快照里**交叉编码器重排不在主检索路径**：`search_pipeline` 没有 rerank 步骤，`warm_up_cross_encoder` 标注 "No longer used"；仍保留 Cohere、Bedrock(Cohere)、LiteLLM 与本地 model_server 的 `RerankingModel`。取而代之的是 LLM 打分（`decision_rerank_expansion.py`：把全部候选放进一次请求让决策模型逐段打 yes/no/score，因不同请求的概率不可比）。 https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/onyx/context/search/pipeline.py L242-330 ； https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/onyx/natural_language_processing/search_nlp_models.py L1083-1160、L1649-1760、L1822 ； https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/onyx/secondary_llm_flows/decision_rerank_expansion.py

**W**：可选，默认 `RAG_RERANKING_MODEL=''`（不启用）；engine 空=本地 sentence-transformers CrossEncoder（`predict([(query, doc)...])`，batch 32），`external`=HTTP `POST /v1/rerank`，payload 含 `model/query/documents/top_n`（Jina/Cohere 风格）；另有 ColBERT。top-k 前后：`RAG_TOP_K=10` → `RAG_TOP_K_RERANKER=10`。 https://github.com/open-webui/open-webui/blob/v0.13.3/backend/open_webui/retrieval/models/external.py ； retrieval/utils.py L1252-1281

---

## Q7 中文关键词检索

**R**：自研分词器 `rag_tokenizer`（来自 `infinity-sdk==0.7.4` 的 `infinity.rag_tokenizer`，**源码不在 RAGFlow 仓库内**，我没读到词典/算法细节）。入库把内容预分词为空格分隔的 `content_ltks`（粗粒度）与 `content_sm_ltks`（细粒度），ES 侧这些字段用 `whitespace` 分析器（`conf/mapping.json` L77-87）。查询侧：全角转半角、繁转简（`tradi2simp`、`strQ2B`）、中英文间加空格、去疑问词（`rmWWW`）、术语权重（`term_weight`）、同义词（`synonym`，英文用 WordNet）、长中文词做细粒度再切、相邻词加短语项。 https://github.com/infiniflow/ragflow/blob/v0.27.3/rag/nlp/query.py L42-231 ； https://github.com/infiniflow/ragflow/blob/v0.27.3/rag/nlp/rag_tokenizer.py ； https://github.com/infiniflow/ragflow/blob/v0.27.3/conf/mapping.json

**D**：keyword 索引用 jieba TF-IDF（带停用词）。向量库侧全文：pgvector 适配器默认 `to_tsvector(coalesce(text,''))`/`plainto_tsquery`（**使用 PG 默认文本搜索配置，无中文分词**）；可选 `PGVECTOR_PG_BIGM=true`（默认 False）改用 **pg_bigm 二元组 GIN 索引**（`gin_bigm_ops`）+ `bigm_similarity`，适合中日韩。 https://github.com/langgenius/dify/blob/5199e1cb/api/providers/vdb/vdb-pgvector/src/dify_vdb_pgvector/pgvector.py L69-74、L211-240 ； https://github.com/langgenius/dify/blob/5199e1cb/api/configs/middleware/vdb/pgvector_config.py L45-48 ； https://github.com/langgenius/dify/blob/5199e1cb/api/core/rag/datasource/keyword/jieba/jieba_keyword_table_handler.py

**O**：OpenSearch 文本字段分析器 `OPENSEARCH_TEXT_ANALYZER`，**默认 `english`**（英文词干），可用环境变量换；改后需重建索引；没有内置中文分词；`strip_stopwords` 也是英文。**未针对中文做优化**。 https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/onyx/configs/app_configs.py L547 ； https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/onyx/document_index/opensearch/schema.py L478-505

**W**：pgvector 原生路径 `to_tsvector('simple', text)`（GIN 索引 `idx_document_chunk_text_search`），`simple` 配置按空白/标点切，**连续汉字会成为一个整词，中文关键词几乎无效**；回退路径 `text.split()` 同样无中文分词。 https://github.com/open-webui/open-webui/blob/v0.13.3/backend/open_webui/retrieval/vector/dbs/pgvector.py L281-286、L604-620 ； retrieval/utils.py L541-566（`BM25Okapi([text.split() ...])`）。

---

## Q8 过滤与权限

**R**：检索请求携带 `kb_ids`、`doc_ids`、`available_int`、`must_not` 等过滤；Elasticsearch 下 filter 同时放入 knn 的 `filter=`（**向量搜索内前置过滤**），元数据过滤在 chat 配置里有（metadata filter）。权限为数据集/团队级，无文档级 ACL：not found。 https://github.com/infiniflow/ragflow/blob/v0.27.3/rag/nlp/search.py L242-253 ； https://github.com/infiniflow/ragflow/blob/v0.27.3/rag/utils/es_conn.py L282-288

**D**：数据集级权限（`only_me/all_team/partial_members` 为数据集属性 [推断，仅见调用约定]）；检索时元数据过滤 → `document_ids_filter`（`metadata_filtering_mode`：disabled/automatic(LLM)/manual）。pgvector 实现是 `WHERE meta->>'document_id' IN (...) ORDER BY distance LIMIT k`，即**SQL 的 WHERE+ORDER BY**，HNSW 近似下是否漏召回取决于 pgvector 版本迭代扫描 [推断]。 https://github.com/langgenius/dify/blob/5199e1cb/api/core/rag/retrieval/dataset_retrieval.py L168-190 ； pgvector.py L177-210

**O（最完整）**：每块带 `access_control_list`、`cc_pair_access`、source_type/tags/document_set/时间范围/project/persona 等过滤，**全部作为 kNN 的 `filter` 与 bool filter 子句下推**（前置过滤）；权限变化绕过增量闸立即重写；检索后还有 `censor_chunks_for_user` 兜底。语义文档：`document_index/FILTER_SEMANTICS.md`。 https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/onyx/document_index/opensearch/search.py L205-233、L1010-1019 ； https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/onyx/context/search/pipeline.py L242-330 ； https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/onyx/document_index/FILTER_SEMANTICS.md

**W**：权限是**集合（collection）粒度**：每个知识库/文件一个 collection，查询前 `has_access_to_collection` / `filter_accessible_collections` 先过滤集合再检索；集合内无文档级 ACL。 https://github.com/open-webui/open-webui/blob/v0.13.3/backend/open_webui/retrieval/utils.py L1300-1368 。pgvector 原生 hybrid 带元数据 filter 时回退。

---

## Q9 评测

- **R**：`rag/benchmark.py`（使用 `ranx`，指标 ndcg@10、map@5、mrr@10，并按查询输出最差的 ndcg 用例）；官方 UI 有 Retrieval testing（相似度阈值/权重/rerank 可调，显示每块相似度）。 https://github.com/infiniflow/ragflow/blob/v0.27.3/rag/benchmark.py L205-259 ； https://github.com/infiniflow/ragflow/blob/v0.27.3/docs/guides/dataset/retrieval_testing.md
- **D**：未找到内置检索评测框架；有"召回测试"UI（回查）[未读文档站]。
- **O**：`backend/onyx/evals/`：基于 Braintrust 的对话/检索评测 CLI（`eval_cli.py`，本地 JSON 数据集或远端数据集）；另有 OpenSearch 量化基准 `QUANTIZATION_BENCHMARK.md`（500 题比较 float32/7-bit/1-bit）。 https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/onyx/evals/README.md ； https://github.com/onyx-dot-app/onyx/blob/82c169c/backend/onyx/document_index/opensearch/QUANTIZATION_BENCHMARK.md
- **W**：RAG 评测：not found（仓库内的 Evaluations 指聊天模型 arena，未读）。

---

## 附：相似度阈值 / "无答案"处理 与 命中路径展示

- **R**：`similarity_threshold` 默认 0.2（融合后分数 >= 阈值才保留；向量权重=0 时阈值失效，search.py L859-860）；chat 可配 **Empty response**——检索无可用内容时返回预设话术，否则（有任一结果）继续生成；不配置则模型可用自身知识回答。命中路径：返回每块 `similarity / vector_similarity / term_similarity`，并有高亮与 keywords。 https://github.com/infiniflow/ragflow/blob/v0.27.3/docs/guides/chat/chat_configuration.md L63-87
- **D**：阈值默认关；开启则对向量分（1-cosine 距离）或 rerank 后分过滤；无"空回复"概念于检索层（应用层处理）[推断]。每块 metadata 含 `score`；retrieve 记录 hit count。
- **O**：无相似度阈值开关，靠 top-N（50）与后续 LLM 相关性筛选（`document_filter.select_chunks_for_relevance`）；存在显示用的 `SIM_SCORE_RANGE_*` 但标注 "Currently unused"。 model_configs.py L58-61
- **W**：`RAG_RELEVANCE_THRESHOLD` 默认 0.0（不过滤）；分数为 reranker 或重新嵌入余弦；命中路径（向量/BM25）不展示 [未见]。系统提示模板说明"未找到则明确告知"（`DEFAULT_RAG_TEMPLATE`）。

---

## 未找到 / 未覆盖

1. 官网文档站与维护者博客（ragflow.io docs/blog、docs.dify.ai、docs.onyx.app、docs.openwebui.com）：WebFetch 的 GitHub blob 与 ragflow.io 页面均 404，本报告只读了仓库内文件（含 RAGFlow 仓库自带 docs/）。
2. RAGFlow `rag_tokenizer` 内部算法与词典：在 `infinity-sdk` 包中，未获取。
3. RAGFlow 的 `overlapped_percent` 在 UI/DB 的默认值：代码仅见函数默认 0。
4. LangChain `EnsembleRetriever` 的 RRF 常数（Open WebUI 回退路径）：未读 LangChain 源码，仅标 [推断]=60。
5. Dify 的 rerank 模型清单、Dify 评测、Dify 文档级 ACL、Dify 标题路径前缀：均 not found。
6. Open WebUI 的块级增量/重试队列、RAG 评测：not found。
7. Onyx 的 Chinese 专用分析器配置、heading-path 前缀、相似度阈值：not found。
8. 四者均未见 RRF 作为默认（仅 Open WebUI 使用加权 RRF，k=60）。
9. 已发布基准数据（除 Onyx 的量化基准文件外）：未检索。
