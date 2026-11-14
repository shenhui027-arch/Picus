# Framework research: vector/hybrid retrieval practices (ideas only, nothing copied)

Note: pages were read via a fetch tool that summarizes pages; items it could not confirm are marked "not found". Inferences are marked (INFERENCE).

## 1. LlamaIndex IngestionPipeline
Sources: docs https://developers.llamaindex.ai/python/framework/module_guides/loading/ingestion_pipeline/ ; source https://github.com/run-llama/llama_index/blob/main/llama-index-core/llama_index/core/ingestion/pipeline.py
- Attaching a docstore enables document management; docstore stores map doc_id -> document_hash. Key is document.doc_id or node.ref_doc_id (docs).
- Change detection: stored hash for doc_id vs incoming hash. With vector store attached: same id + changed hash -> reprocess + upsert; same hash -> skip. Without vector store only duplicate inputs can be detected/removed (docs).
- DocstoreStrategy (source): UPSERTS = compare hash per ref_doc_id, update changed, skip unchanged. DUPLICATES_ONLY = compare node hashes only, ignore doc ids. UPSERTS_AND_DELETE = UPSERTS plus remove docs no longer in input. If a docstore is set but no vector store, run falls back to DUPLICATES_ONLY with a warning.
- Upsert mechanics (source `_handle_upserts`): doc id = node.ref_doc_id else node.id_; if hash differs -> docstore.delete_ref_doc + vector_store.delete(ref_doc_id), then queue node. UPSERTS_AND_DELETE: stored ids minus seen ids -> deleted from docstore and vector store.
- Caveat (source): deletions happen during dedup, BEFORE transformations run; if the pipeline fails later the stores can be partially updated. Docstore hashes are written for deduped input nodes, vectors added from transformed outputs.
- Caching (source `get_transformation_hash`): SHA-256 over (content of all input nodes rendered with MetadataMode.ALL) + stringified transformation.to_dict() (memory-address reprs stripped). Hit -> reuse cached output nodes (so cached embeddings are reused only if input text and embedding-config are identical). Persist: pipeline.persist/load, or Redis/Mongo/Firestore caches; caches grow, clear manually (docs).
- Embedding must be a pipeline stage if a vector store is attached (docs).
- Model change/re-index: official guidance NOT FOUND. (Because the transformation config is in the cache key, a different embedding model gives a new cache key - INFERENCE from source.) Third-party only (not authoritative): rebuild index; dual index and switch.
- Hybrid fusion / rerank / filters / eval: not covered on these pages.

## 2. LangChain indexing API (RecordManager)
Sources: source https://github.com/langchain-ai/langchain/blob/master/libs/core/langchain_core/indexing/api.py ; reference https://reference.langchain.com/python/langchain-core/indexing/api/index ; blog https://www.langchain.com/blog/syncing-data-sources-to-vector-stores
- RecordManager stores per doc: hash, write time, source id (blog). Docs are identified by hash; users cannot specify the uid (docstring).
- Hash (source `_get_document_with_hash`): content_hash = hash(page_content); metadata_hash = hash(json.dumps(metadata, sort_keys=True)); id = hash(content_hash + metadata_hash). Default key_encoder "sha1" (uuid5 with NAMESPACE_UUID) with a one-time warning that sha1 is not collision-resistant; recommends blake2b/sha256/sha512 or custom. Changing key_encoder requires changing the index too. Hash does NOT include embedding model or vectors.
- Unchanged skip: record_manager.exists(hash) and not force_update -> no re-embed/re-write, only timestamp refreshed (update with time_at_least=index_start_dt). force_update=True re-writes: "Useful if you are re-indexing with updated embeddings."
- Changed doc = new hash = new doc; old version removed only by cleanup.
- Cleanup modes: None = never delete. incremental = after each batch, list_keys(group_ids=batch source ids, before=index_start_dt, limit=cleanup_batch_size) and delete from vector store then record manager; continuous, minimizes duplicates window. full = after all batches delete every key older than index_start_dt regardless of source; loader must return the entire dataset; duplicates visible during indexing. scoped_full (langchain-core 0.3.25+) = like full but only for source ids seen in this run; keeps source ids in memory.
- incremental and scoped_full REQUIRE source_id_key (string metadata key or callable), else ValueError. Warning: if one source id spans batches, redundant work; use big batch_size.
- Defaults: batch_size=100, cleanup_batch_size=1000.
- Vector store must support delete. Works on post-chunking documents (blog).
- Model change: no official guidance found; docstring points to force_update. Third-party blog (not official) advises storing model name in metadata and full rebuild.
- Hybrid/rerank/filters/eval: n/a.

## 3. Haystack 2.x
- DocumentSplitter (source https://github.com/deepset-ai/haystack/blob/main/haystack/components/preprocessors/document_splitter.py ; docs https://docs.haystack.deepset.ai/docs/documentsplitter): defaults split_by="word", split_length=200, split_overlap=0, split_threshold=0, respect_sentence_boundary=False, language="en". Options: word, sentence, passage, page, line, period, token, function. Metadata: source_id, page_number, split_id, split_idx_start, _split_overlap. Chinese handling: NOT found in this page (word split uses spaces; a ChineseDocumentSplitter and RecursiveDocumentSplitter are listed in the sidebar but not read).
- DocumentWriter (https://docs.haystack.deepset.ai/docs/documentwriter): DuplicatePolicy NONE (default, defers to store) / OVERWRITE / SKIP / FAIL. ID generation not described on page.
- DocumentJoiner (docs https://docs.haystack.deepset.ai/docs/documentjoiner ; source https://github.com/deepset-ai/haystack/blob/main/haystack/components/joiners/document_joiner.py):
  - modes: concatenate (default), merge_embeddings, merge, reciprocal_rank_fusion, distribution_based_rank_fusion. top_k default None; sort_by_score default True; weights default None (normalized to sum 1; ignored by concatenate/DBSF).
  - merge: score = sum(score*weight), default weight 1/N; None score = 0. Raw scores not normalized across retrievers (BM25 vs cosine scales differ - INFERENCE: weighted merge is hazardous without normalization; Haystack blog says merge "is not useful for hybrid retrieval").
  - RRF (source https://github.com/deepset-ai/haystack/blob/main/haystack/utils/misc.py): k = 61 (60 from paper + 1 for 0-based rank). Per list contribution (w_i*N)/(k+rank), then divided by N/k, so effective score = sum w_i * k/(k+rank_i); default w_i = 1/N. Result scores are rescaled so a rank-0 hit in all lists is about 1.
  - DBSF: per list, min=mean-3sigma, max=mean+3sigma, score=(s-min)/(max-min); then concatenate keeps highest per id.
- Hybrid blog https://haystack.deepset.ai/blog/hybrid-retrieval : concat for order-insensitive; RRF when order matters or only subset forwarded; merge "not useful for hybrid"; ranker after join gives best results at latency cost; no k/weights tuning advice, no BEIR numbers on page.
- Hybrid tutorial https://haystack.deepset.ai/tutorials/33_hybrid_retrieval : BM25 + embedding retrievers feed directly into SentenceTransformersSimilarityRanker with BAAI/bge-reranker-base; embed BAAI/bge-small-en-v1.5; split 512 words overlap 32; top_k not specified. Note: DocumentJoiner not used in this tutorial.
- Rankers: SentenceTransformersSimilarityRanker docs https://docs.haystack.deepset.ai/docs/sentencetransformerssimilarityranker : default model cross-encoder/ms-marco-MiniLM-L-6-v2; backends torch/onnx/openvino. top_k default not confirmed for this class (search snippets show top_k=10 for TransformersSimilarityRanker; scale_score default True = sigmoid of logits, calibration_factor 1.0 - from deepset docs via search, not verified in source). bge-reranker not mentioned on that page except in tutorial.
- Model change handling in Haystack: NOT found.

## 4. Anthropic Contextual Retrieval
Source: https://www.anthropic.com/news/contextual-retrieval
- Metric: failure rate = 1 - recall@20; baseline 5.7%.
- Contextual Embeddings: 3.7% (-35%). + Contextual BM25: 2.9% (-49%). + reranking: 1.9% (-67%).
- Method: for each chunk, give Claude 3 Haiku the whole document in <document> and the chunk in <chunk>, ask for short succinct context situating the chunk, "Answer only with the succinct context". Context (usually 50-100 tokens) prepended to chunk before embedding AND before BM25 index.
- Cost: one-time $1.02 per million document tokens with prompt caching (assumes 800-token chunks, 8k-token docs, 50-token instruction, 100 tokens context).
- Retrieval: BM25 + embeddings combined and deduped via "rank fusion techniques" (method unnamed). Passing 20 chunks beat 10 and 5. Rerank: retrieve top 150, rerank (Cohere tested), keep top 20; adds some latency.
- KB < 200k tokens (~500 pages): skip RAG, put whole thing in prompt with prompt caching.
- Embedding models: Gemini text-004 and Voyage best of those tested.
- Simpler alternative (prepend title/section headers) is NOT discussed in the Anthropic post. Cookbook numbers: not found (fetch failed).
- "Contextual chunk headers": only found in a non-authoritative blog https://dev.to/kartikeyraj/free-contextual-chunk-headers-heading-aware-chunking-for-hybrid-retrieval-560 : prepend heading breadcrumb to chunk text (so both embedding and tsvector see it), subtract header tokens from chunk budget, pgvector + RRF; no measurements of its own, no independent validation. Treat as plausible, unquantified.

## 5. BGE-M3 / rerankers / ollama
- BGE-M3 model card https://huggingface.co/BAAI/bge-m3 : dense + sparse (lexical weights) + multi-vector (ColBERT); 8192 tokens max; 100+ languages; MIT; "no longer requires adding instructions to the queries"; example hybrid weights [0.4, 0.2, 0.4] (dense, sparse, colbert); recommends hybrid retrieval + re-ranking with bge-reranker / v2.
- Paper https://arxiv.org/abs/2402.03216 (HTML v5 https://arxiv.org/html/2402.03216v5): s_rank = w1*s_dense + w2*s_lex + w3*s_mul. MIRACL: dense+sparse w=(1,0.3,0); all=(1,0.3,1). MLDR (long docs): dense+sparse (0.2,0.8,0); all (0.15,0.5,0.35); MKQA reuses MIRACL. Weights "depend on downstream scenario." Candidate generation: dense top-1000 (Faiss), sparse top-1000 (Lucene), multivec reranks top-200 dense; dense+sparse reranks union. MIRACL nDCG@10 avg: dense 69.2, sparse 53.9, multi-vec 70.5, dense+sparse 70.4, all 71.5. MLDR nDCG@10 avg: dense 52.5, sparse 62.2, multi 57.6, dense+sparse 64.8, all 65.0. (Last 10k chars of HTML unread.)
- Ollama: /api/embed (https://github.com/ollama/ollama/blob/main/docs/api.md) params model, input, truncate (default true), dimensions, keep_alive (5m); returns `embeddings` float arrays; no mention of sparse or bge-m3 sparse/ColBERT outputs. /v1/embeddings (https://docs.ollama.com/api/openai-compatibility): supports model, input (string or array of strings), encoding_format, dimensions; not token arrays, not user. Ollama bge-m3 page https://ollama.com/library/bge-m3: 567M params, 1.2GB, 8K ctx, mentions sparse in description only. Conclusion (INFERENCE from API shape): only a single dense vector is returned; no sparse/colbert output. Normalization: not stated. Default `truncate=true` silently truncates - set false to detect overlong inputs.
- bge-reranker-v2-m3 https://huggingface.co/BAAI/bge-reranker-v2-m3 : Apache-2.0; ~0.6B params; multilingual; example truncates query+passage to max_length=512 (no stated hard limit); raw logit scores, normalize=True gives sigmoid to [0,1]; evaluated reranking top-100 from embedding models; older bge-reranker-base/large are zh/en only.
- bge-large-zh-v1.5 https://huggingface.co/BAAI/bge-large-zh-v1.5 : query instruction `为这个句子生成表示以用于检索相关文章：` recommended only for short query -> long passage retrieval; "in other cases, no instruction is needed"; no-instruction gives only "slight degradation"; passages never get the instruction; similarity scores cluster 0.6-1 (use relative order / tuned threshold, e.g. 0.8-0.9); MIT; max length not stated on card (512 is the BERT-style limit - INFERENCE).

## 6. Not found / gaps
- Official re-index-on-model-change guidance: not found for LlamaIndex, LangChain, Haystack (LangChain only exposes force_update; LlamaIndex cache key includes transformation config).
- Haystack default top_k for SentenceTransformersSimilarityRanker; Haystack ChineseDocumentSplitter details; RecursiveDocumentSplitter details.
- Anthropic cookbook numbers/rank fusion weights (fetch failed).
- Anthropic evaluation guidance beyond recall@20 metric and top-20 finding.
- Framework-provided evaluation guidance: not found on these pages.
