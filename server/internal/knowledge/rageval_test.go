package knowledge

// The retrieval evaluation on the development set: 56 queries (53 with an answer, 3 that the
// knowledge base cannot answer) over the sample runbooks, the test documents and the product docs
// as distractors. It runs only when RAGEVAL_DOCS points at the repository root (tools/rageval.sh).
//
// Embeddings come from the deterministic stand-in unless RAGEVAL_EMBED_URL names an
// OpenAI-compatible service (RAGEVAL_EMBED_MODEL, optional RAGEVAL_EMBED_KEY); a reranker is used
// when RAGEVAL_RERANK_URL is set (RAGEVAL_RERANK_MODEL). The stand-in proves the pipeline only:
// its numbers are no evidence of retrieval quality. These queries were written by someone who saw
// the results, so they are a development set, not a report of quality either (评测.md 1).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"picus/internal/llm"
	"picus/internal/llm/llmtest"
)

func TestVectorOnlyRelevanceOffline(t *testing.T) {
	// These scores straddle the test floor by construction. Model quality and
	// calibration are measured separately by the real embedding evaluation.
	const floor float32 = 0.5
	keyword := []docHit{{documentID: 1, docType: "manual"}, {documentID: 2, docType: "manual"}}
	vectors := []vectorHit{
		{documentID: 3, docType: "case", similarity: floor},
		{documentID: 4, docType: "case", similarity: floor / 2},
		{documentID: 2, docType: "manual", similarity: -floor},
		{documentID: 5, docType: "case", similarity: -floor},
	}
	if total, _ := fusedCounts(fuse(keyword, vectors, 0), nil); total != 5 {
		t.Fatalf("disabled floor returned %d hits, want 5 including the negative cosine scores", total)
	}
	hits := fuse(keyword, vectors, floor)
	total, facets := fusedCounts(hits, hits)
	if total != 3 || facets["manual"] != 2 || facets["case"] != 1 {
		t.Fatalf("total = %d, facets = %v, hits = %+v", total, facets, hits)
	}
	want := map[int64][2]int{1: {1, 0}, 2: {2, 3}, 3: {0, 1}}
	for _, hit := range hits {
		if ranks, ok := want[hit.documentID]; !ok || ranks != [2]int{hit.keywordRank, hit.vectorRank} {
			t.Errorf("unexpected document or route ranks: %+v", hit)
		}
	}
}

func TestVectorCalibrationOfflineWithoutActiveSpace(t *testing.T) {
	m := &Module{now: time.Now}
	m.searchStatus.Store(&cachedIndexStatus{
		status: indexStatus{
			State:   "unavailable",
			Reason:  "model_unreachable",
			Pending: &indexPending{Error: "embedding timeout"},
		},
		until: time.Now().Add(time.Minute),
	})
	e := &vectorEnv{testEnv: &testEnv{t: t, module: m}}
	e.logVectorCalibration()
}

func TestSemanticEmbeddingOfflineUsesTheActiveSpaceModel(t *testing.T) {
	previous := llm.EmbeddingConfig{ModelID: 1, Model: "previous", Host: "previous.invalid"}
	current := llm.EmbeddingConfig{ModelID: 2, Model: "current", Host: "current.invalid"}
	m := &Module{models: &fakeModels{cfg: current, old: map[int64]llm.EmbeddingConfig{previous.ModelID: previous}}}
	status := indexStatus{State: "building", Spaces: []indexSpace{
		{embeddingSpace: embeddingSpace{ID: 8, State: "building", ModelID: &current.ModelID, Model: current.Model, Host: current.Host}},
		{embeddingSpace: embeddingSpace{ID: 7, State: "active", ModelID: &previous.ModelID, Model: previous.Model, Host: previous.Host}},
	}}
	info := semanticStatus(status)
	space, cfg := m.semanticEmbedding(t.Context(), status, &info)
	if space == nil || space.ID != 7 || cfg.ModelID != previous.ModelID {
		t.Fatalf("selected space %+v and model %d, want active space 7 and model %d", space, cfg.ModelID, previous.ModelID)
	}
}

type devQuery struct {
	Cat   string `json:"cat"`
	Q     string `json:"q"`
	Topic string `json:"topic"` // "" = nothing in the knowledge base answers it
}

var devTopics = map[string][]string{
	"mysqlconn":       {"samples/mysql-connections-exhausted.md", "runbooks/mysql-connections-exhausted.md"},
	"mysqlparam":      {"samples/mysql-parameter-handbook.md"},
	"disk":            {"samples/linux-disk-full.md", "sop/linux-disk-full.md"},
	"redis":           {"samples/redis-memory-alert.md", "cases/2026-08-redis-memory.md"},
	"k8s":             {"samples/k8s-node-notready.md", "k8s-handbook.md"},
	"tls":             {"samples/tls-cert-renewal.md"},
	"kafka":           {"samples/kafka-consumer-lag.md", "samples/kafka-lag-orders.md", "samples/kafka-lag-billing.md"},
	"case":            {"samples/case-20260817-order-db-slow-query.md"},
	"dbchange":        {"samples/db-change-checklist.md"},
	"mysqlconn+case":  {"samples/mysql-connections-exhausted.md", "runbooks/mysql-connections-exhausted.md", "samples/case-20260817-order-db-slow-query.md"},
	"mysqlconn+param": {"samples/mysql-connections-exhausted.md", "runbooks/mysql-connections-exhausted.md", "samples/mysql-parameter-handbook.md"},
	"k8s+redis":       {"samples/k8s-node-notready.md", "k8s-handbook.md", "samples/redis-memory-alert.md", "cases/2026-08-redis-memory.md"},
}

// filteredQueries name a condition (an environment, a service) that two documents on the same
// subject differ by. Each is run without the filter and with it: the first tells how often the
// condition in the words alone finds the right one, the second what the filter adds.
type filteredQuery struct {
	Q, Attr, Value, Want string
}

var filteredQueries = []filteredQuery{
	{"网关 504 上游超时怎么处理", "environment", "生产", "samples/gateway-upstream-timeout-prod.md"},
	{"网关 504 上游超时怎么处理", "environment", "测试", "samples/gateway-upstream-timeout-test.md"},
	{"联调时接口返回 504", "environment", "测试", "samples/gateway-upstream-timeout-test.md"},
	{"ES 磁盘水位告警 索引只读", "environment", "生产", "samples/es-disk-watermark-prod.md"},
	{"ES 磁盘水位告警 索引只读", "environment", "预发", "samples/es-disk-watermark-staging.md"},
	{"日志索引可以直接删吗", "environment", "预发", "samples/es-disk-watermark-staging.md"},
	{"消费组积压怎么处理", "service", "orders", "samples/kafka-lag-orders.md"},
	{"消费组积压怎么处理", "service", "billing", "samples/kafka-lag-billing.md"},
	{"积压的消息能不能跳过", "service", "billing", "samples/kafka-lag-billing.md"},
	{"积压的消息能不能跳过", "service", "orders", "samples/kafka-lag-orders.md"},
}

// linkedQueries are worded like one document while the answer is in another that it links to, or
// that links to it.
type linkedQuery struct {
	Q, Want string
}

var linkedQueries = []linkedQuery{
	{"下单超时 数据库这一层怎么处理", "samples/hikari-pool-exhaustion.md"},
	{"提交订单一直转圈 该调哪个参数", "samples/hikari-pool-exhaustion.md"},
	{"冻结期内必须上线的修复怎么走", "samples/emergency-change-approval.md"},
	{"大促前不能发布 但有安全漏洞要修", "samples/emergency-change-approval.md"},
	{"告警升到致命之后怎么组织", "samples/major-incident-coordination.md"},
	{"核心功能不可用时谁来指挥", "samples/major-incident-coordination.md"},
	{"数据盘超过 85% 要不要申请扩盘", "samples/capacity-review-2026q3.md"},
	{"证书快到期 值班交接时要做什么", "samples/oncall-handover-checklist.md"},
}

var devQueries = []devQuery{
	// A 原词
	{"A原词", "Too many connections", "mysqlconn"},
	{"A原词", "max_connections", "mysqlconn+param"},
	{"A原词", "innodb_buffer_pool_size", "mysqlparam"},
	{"A原词", "lsof +L1", "disk"},
	{"A原词", "mem_fragmentation_ratio", "redis"},
	{"A原词", "NotReady kubelet", "k8s"},
	{"A原词", "certbot renew", "tls"},
	{"A原词", "1040", "mysqlconn"},
	{"A原词", "LAG rebalance", "kafka"},
	{"A原词", "10.20.1.11", "mysqlconn"},
	{"A原词", "SET PERSIST", "mysqlparam"},
	// B 口语整句
	{"B口语整句", "数据库连接满了怎么办", "mysqlconn"},
	{"B口语整句", "磁盘满了", "disk"},
	{"B口语整句", "redis 内存快满了", "redis"},
	{"B口语整句", "证书快过期了怎么换", "tls"},
	{"B口语整句", "节点挂了", "k8s"},
	{"B口语整句", "消息堆积消费不过来", "kafka"},
	{"B口语整句", "下单接口超时", "case"},
	{"B口语整句", "删了文件空间没释放", "disk"},
	{"B口语整句", "pod 一直被驱逐", "k8s"},
	// C 同义改写
	{"C同义", "MySQL 连接耗尽", "mysqlconn"},
	{"C同义", "硬盘空间不足", "disk"},
	{"C同义", "缓存内存超限", "redis"},
	{"C同义", "SSL 证书更新", "tls"},
	{"C同义", "Kafka 消费延迟", "kafka"},
	{"C同义", "数据库上线变更流程", "dbchange"},
	// D 缩写与全称
	{"D缩写", "k8s 节点不可用", "k8s"},
	{"D缩写", "OOM", "k8s+redis"},
	{"D缩写", "DDL", "dbchange"},
	{"D缩写", "Kubernetes", "k8s"},
	// E 中英混用
	{"E中英混用", "redis 大key 怎么查", "redis"},
	{"E中英混用", "kafka rebalance 频繁", "kafka"},
	{"E中英混用", "mysql 慢查询 kill", "mysqlconn+case"},
	{"E中英混用", "nginx reload 证书", "tls"},
	// F 错别字
	{"F错别字", "msyql 连接数", "mysqlconn"},
	{"F错别字", "kubelte 重启", "k8s"},
	{"F错别字", "磁盘写慢", "disk"},
	{"F错别字", "证书续其", "tls"},
	{"F错别字", "redis 内纯", "redis"},
	// G 跨语言（英文问中文文档）
	{"G跨语言", "disk full", "disk"},
	{"G跨语言", "certificate renewal", "tls"},
	{"G跨语言", "consumer lag", "kafka"},
	{"G跨语言", "node not ready", "k8s"},
	{"G跨语言", "database connection pool exhausted", "mysqlconn+case"},
	// H 独立来源：告警规则 summary 原文（deploy/config/rules），变量已代入
	{"H告警原文", "主机 10.0.3.7 磁盘 /data 空间不足", "disk"},
	{"H告警原文", "主机 10.0.3.7 的 /data inode 不足", "disk"},
	{"H告警原文", "主机 10.0.3.7 磁盘 /var 即将写满", "disk"},
	{"H告警原文", "服务 order-api 延迟升高", "case"},
	{"H告警原文", "服务 order-api 错误率升高", "case"},
	// H' 智能体式关键词（照工具说明「空格分隔原词」）
	{"I智能体关键词", "mysql 连接数 打满", "mysqlconn"},
	{"I智能体关键词", "磁盘 inode", "disk"},
	{"I智能体关键词", "redis 内存 淘汰", "redis"},
	{"I智能体关键词", "order-api 超时 慢查询", "case"},
	// J 负例：知识库里没有
	{"J负例", "交换机端口 down", ""},
	{"J负例", "elasticsearch 集群变红", ""},
	{"J负例", "主机 10.0.3.7 内存使用率过高", ""},
}

type evalRun struct {
	Ranks   map[string]int      `json:"ranks"`  // query -> rank of the first answer in the top 10, 0 = none
	Counts  map[string]int      `json:"counts"` // query -> number of results
	NDCG    map[string]float64  `json:"ndcg"`
	Top10   map[string][]string `json:"top10"` // query -> document paths, in result order
	Latency []int64             `json:"latency_ms"`
	// Reranked counts the queries the reranker actually reordered (it may time out or refuse).
	Reranked int `json:"reranked"`
	// WithoutVectors counts the queries of a hybrid run whose vector side was not used (the query
	// vector timed out, say): they came back as keyword results, and the run is not a fair one.
	WithoutVectors int `json:"without_vectors"`
	// Rerank is what the reranker was sent for each query and what it answered.
	Rerank map[string]rerankCall `json:"rerank,omitempty"`
}

// rerankCall is one request to the reranker: the passages in the order sent (ids into the report's
// passages) and the score of each.
type rerankCall struct {
	Passages []string  `json:"passages"`
	Scores   []float64 `json:"scores"`
}

// recordingReranker keeps what the reranker was asked and answered, so the report can show why it
// ordered results the way it did.
type recordingReranker struct {
	inner    llm.Reranker
	mu       sync.Mutex
	calls    map[string]rerankCall
	passages map[string]string // id (first 12 hex digits of the text's SHA-256) -> text
}

func (r *recordingReranker) Rerank(ctx context.Context, query string, documents []string) ([]float64, error) {
	scores, err := r.inner.Rerank(ctx, query, documents)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	call := rerankCall{Scores: scores}
	for _, doc := range documents {
		sum := sha256.Sum256([]byte(doc))
		id := hex.EncodeToString(sum[:6])
		r.passages[id] = doc
		call.Passages = append(call.Passages, id)
	}
	r.calls[query] = call
	return scores, nil
}

func TestRetrievalEval(t *testing.T) {
	root := os.Getenv("RAGEVAL_DOCS")
	if root == "" {
		t.Skip("RAGEVAL_DOCS not set")
	}
	e := newVectorEnv(t)
	label := "stand-in (hashed n-grams, not a model)"
	embedURL := os.Getenv("RAGEVAL_EMBED_URL")
	if base := embedURL; base != "" {
		model := os.Getenv("RAGEVAL_EMBED_MODEL")
		u, _ := url.Parse(base)
		e.models.mu.Lock()
		e.models.cfg = llm.EmbeddingConfig{ModelID: 1, Model: model, Host: u.Host, MaxInputTokens: llm.DefaultMaxInputTokens,
			Embedder: llm.NewOpenAIEmbedder(base, model, os.Getenv("RAGEVAL_EMBED_KEY"), 0)}
		e.models.old = map[int64]llm.EmbeddingConfig{1: e.models.cfg}
		e.models.mu.Unlock()
		label = model + " @ " + u.Host
	} else {
		e.fake = llmtest.NewFakeEmbeddings(t, 256)
		e.models.use(e.fake, 1, "fake-embed")
	}
	e.module.indexConfig.Batch = 16

	files := devCorpus(root)
	for i := 0; i < len(files); i += 10 {
		e.upload("operator", files[i:min(i+10, len(files))], map[string]string{"type": "manual"})
	}
	started := time.Now()
	e.indexAll()
	indexSeconds := time.Since(started).Seconds()
	chunks := e.count(`SELECT count(DISTINCT embed_key) FROM knowledge_chunks WHERE embed_key IS NOT NULL`)

	var recorder *recordingReranker
	run := func(params string) evalRun {
		r := evalRun{Ranks: map[string]int{}, Counts: map[string]int{}, NDCG: map[string]float64{}, Top10: map[string][]string{}}
		if recorder != nil {
			recorder.mu.Lock()
			recorder.calls = map[string]rerankCall{}
			recorder.mu.Unlock()
		}
		for _, dq := range devQueries {
			gold := map[string]bool{}
			for _, p := range devTopics[dq.Topic] {
				gold[p] = true
			}
			start := time.Now()
			resp := e.hybrid(q(dq.Q) + "&page_size=10&wait_ms=5000" + params)
			r.Latency = append(r.Latency, time.Since(start).Milliseconds())
			r.Counts[dq.Q] = resp.Total
			if resp.Semantic.Reranked {
				r.Reranked++
			}
			if !strings.Contains(params, "semantic=false") && !resp.Semantic.Used {
				r.WithoutVectors++
			}
			dcg, idcg := 0.0, 0.0
			for i, item := range resp.Items {
				r.Top10[dq.Q] = append(r.Top10[dq.Q], item.Document.Path)
				if gold[item.Document.Path] {
					if r.Ranks[dq.Q] == 0 {
						r.Ranks[dq.Q] = i + 1
					}
					dcg += 1 / math.Log2(float64(i+2))
				}
			}
			for i := range min(len(gold), 10) {
				idcg += 1 / math.Log2(float64(i+2))
			}
			if idcg > 0 {
				r.NDCG[dq.Q] = dcg / idcg
			}
		}
		if recorder != nil {
			recorder.mu.Lock()
			r.Rerank = recorder.calls
			recorder.mu.Unlock()
		}
		return r
	}
	runs := map[string]evalRun{"keyword": run("&semantic=false"), "hybrid": run("")}
	if base := os.Getenv("RAGEVAL_RERANK_URL"); base != "" {
		model := os.Getenv("RAGEVAL_RERANK_MODEL")
		recorder = &recordingReranker{inner: llm.NewJinaReranker(base, model, os.Getenv("RAGEVAL_RERANK_KEY")), passages: map[string]string{}}
		e.models.mu.Lock()
		e.models.rerank = &llm.RerankConfig{ModelID: 2, Model: model, Reranker: recorder}
		e.models.mu.Unlock()
		runs["hybrid+rerank"] = run("")
		runs["keyword+rerank"] = run("&semantic=false")
	}

	var report strings.Builder
	fmt.Fprintf(&report, "嵌入：%s；%d 个片段建索引用了 %.0f 秒（每秒 %.1f 条）\n\n", label, chunks, indexSeconds, float64(chunks)/indexSeconds)
	fmt.Fprintln(&report, "| 方法 | 第 1 名（53） | 前 5 名（53） | MRR@10 | nDCG@10 | 零结果 | 负例返回空（3） | 丢掉关键词前 5 的命中 | 原词 / 智能体查询名次变差 | 查询中位耗时 | 实际重排的查询 | 没用上向量的查询 |")
	fmt.Fprintln(&report, "|---|---|---|---|---|---|---|---|---|---|---|---|")
	names := make([]string, 0, len(runs))
	for name := range runs {
		names = append(names, name)
	}
	sort.Strings(names)
	keyword := runs["keyword"]
	for _, name := range names {
		r := runs[name]
		top1, top5, zero, empty, lost, worse, top1AI, baseTop1AI := 0, 0, 0, 0, 0, 0, 0, 0
		mrr, ndcg := 0.0, 0.0
		for _, dq := range devQueries {
			rank, base := r.Ranks[dq.Q], keyword.Ranks[dq.Q]
			if dq.Topic == "" {
				if r.Counts[dq.Q] == 0 {
					empty++
				}
				continue
			}
			if rank == 1 {
				top1++
			}
			if rank >= 1 && rank <= 5 {
				top5++
			}
			if rank > 0 {
				mrr += 1 / float64(rank)
			}
			ndcg += r.NDCG[dq.Q]
			if r.Counts[dq.Q] == 0 {
				zero++
			}
			if base >= 1 && base <= 5 && (rank == 0 || rank > 5) {
				lost++
			}
			if strings.HasPrefix(dq.Cat, "A") || strings.HasPrefix(dq.Cat, "I") {
				if base > 0 && (rank == 0 || rank > base) {
					worse++
				}
				if rank == 1 {
					top1AI++
				}
				if base == 1 {
					baseTop1AI++
				}
			}
		}
		lat := append([]int64(nil), r.Latency...)
		sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
		fmt.Fprintf(&report, "| %s | %d | %d | %.3f | %.3f | %d | %d | %d | %d | %d ms | %d | %d |\n", name, top1, top5, mrr/53, ndcg/53, zero, empty, lost, worse, lat[len(lat)/2], r.Reranked, r.WithoutVectors)
		// The bar: nothing the keyword search had in its top 5 drops out, and original-term queries
		// keep at least as many first places. A rank that slips within the top 5 is reported above.
		if name != "keyword" && (lost > 0 || top1AI < baseTop1AI) {
			t.Errorf("%s drops %d keyword top-5 hits, original-term first places %d < %d", name, lost, top1AI, baseTop1AI)
		}
	}
	fmt.Fprintln(&report, "\n逐条名次（0 = 前 10 名里没有答案）：")
	for _, dq := range devQueries {
		fmt.Fprintf(&report, "- %s `%s`:", dq.Cat, dq.Q)
		for _, name := range names {
			fmt.Fprintf(&report, " %s=%d", name, runs[name].Ranks[dq.Q])
		}
		fmt.Fprintln(&report)
	}
	// Conditions: the answer's rank among the first 10 documents (0 = not there), hybrid.
	fmt.Fprintln(&report, "\n带限定条件的查询（hybrid；答案文档的名次，0 = 前 10 名里没有）：")
	firstPlain, firstFiltered := 0, 0
	for _, fq := range filteredQueries {
		rank := func(params string) int {
			for i, item := range e.hybrid(q(fq.Q) + "&page_size=10&wait_ms=5000" + params).Items {
				if item.Document.Path == fq.Want {
					return i + 1
				}
			}
			return 0
		}
		plain, filtered := rank(""), rank("&"+fq.Attr+"="+url.QueryEscape(fq.Value))
		if plain == 1 {
			firstPlain++
		}
		if filtered == 1 {
			firstFiltered++
		}
		fmt.Fprintf(&report, "- `%s`（%s = %s）: 不过滤=%d 过滤=%d\n", fq.Q, fq.Attr, fq.Value, plain, filtered)
	}
	fmt.Fprintf(&report, "\n答案排第 1 名：不过滤 %d / %d，带过滤 %d / %d\n", firstPlain, len(filteredQueries), firstFiltered, len(filteredQueries))
	// Links: is the answer among the first 5 documents, and is it there once the documents those
	// link to or are linked from are added (neighbors=true)?
	fmt.Fprintln(&report, "\n跨文档关联的查询（hybrid；答案在前 5 篇里的名次，0 = 没有；邻居 = 答案是否在带出的相邻文档里）：")
	inTop5, withNeighbors := 0, 0
	for _, lq := range linkedQueries {
		rec := e.do("viewer", http.MethodGet, "/api/v1/knowledge/search?"+q(lq.Q)+"&page_size=5&wait_ms=5000&neighbors=true", nil, "")
		var resp struct {
			Items, Neighbors []struct {
				Document struct {
					Path string `json:"path"`
				} `json:"document"`
			}
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		rank, neighbor := 0, false
		for i, item := range resp.Items {
			if item.Document.Path == lq.Want {
				rank = i + 1
			}
		}
		for _, item := range resp.Neighbors {
			neighbor = neighbor || item.Document.Path == lq.Want
		}
		if rank > 0 {
			inTop5++
		}
		if rank > 0 || neighbor {
			withNeighbors++
		}
		fmt.Fprintf(&report, "- `%s`: 名次=%d 邻居=%v\n", lq.Q, rank, neighbor)
	}
	fmt.Fprintf(&report, "\n答案在前 5 篇里：%d / %d；加上相邻文档：%d / %d\n", inTop5, len(linkedQueries), withNeighbors, len(linkedQueries))
	t.Log("\n" + report.String())
	if out := os.Getenv("RAGEVAL_OUT"); out != "" {
		result := map[string]any{"embedding": label, "chunks": chunks, "index_seconds": indexSeconds, "queries": devQueries, "topics": devTopics, "runs": runs}
		if recorder != nil {
			result["passages"] = recorder.passages
		}
		raw, _ := json.MarshalIndent(result, "", " ")
		if err := os.WriteFile(out+".json", raw, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(out+".md", []byte(report.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if embedURL != "" {
		// The runner prints the tail of the test log. Keep these diagnostics visible.
		e.logVectorCalibration()
	}
}

// logVectorCalibration uses the real model's score for the best vector-only candidate and for
// every labeled answer, including answers that did not enter the nearest-neighbor shortlist.
func (e *vectorEnv) logVectorCalibration() {
	e.t.Helper()
	ctx, m := e.t.Context(), e.module
	statusCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	status, err := m.cachedStatus(statusCtx)
	if err != nil {
		e.t.Logf("向量校准跳过，索引状态读取失败 %v", err)
		return
	}
	info := semanticStatus(status)
	space, cfg := m.semanticEmbedding(statusCtx, status, &info)
	cancel()
	if space == nil {
		probeError := ""
		if status.Pending != nil {
			probeError = status.Pending.Error
		}
		e.t.Logf("向量校准跳过，当前无可查询的 active 空间（state=%s reason=%s probe_error=%q）",
			info.State, info.Reason, probeError)
		return
	}
	e.t.Logf("向量校准使用检索空间 %d（model=%s dimensions=%d）", space.ID, space.Model, space.Dimensions)
	for _, dq := range devQueries {
		queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		best, answers, err := e.vectorCalibrationScores(queryCtx, dq, *space, cfg)
		cancel()
		if err != nil {
			e.t.Logf("向量校准跳过查询 %q，%v", dq.Q, err)
			continue
		}
		e.t.Logf("%s %q | 仅向量命中最高分 %s | 答案文档向量分 %s", dq.Cat, dq.Q, best, answers)
	}
}

func (e *vectorEnv) vectorCalibrationScores(ctx context.Context, dq devQuery, space embeddingSpace, cfg llm.EmbeddingConfig) (string, string, error) {
	m := e.module
	scope := sourceScope{}
	query, ok := parseQuery(dq.Q)
	if !ok {
		return "", "", fmt.Errorf("invalid evaluation query")
	}
	km, err := m.keywordMatch(ctx, query, "", scope)
	if err != nil {
		return "", "", err
	}
	page, err := m.store.rankDocuments(ctx, km, "", scope, nil, 0)
	if err != nil {
		return "", "", err
	}
	keywordIDs := make(map[int64]bool, len(page.hits))
	for _, h := range page.hits {
		keywordIDs[h.documentID] = true
	}
	qvec, err := m.queryVector(ctx, space, cfg, dq.Q)
	if err != nil {
		return "", "", err
	}
	vectors, err := m.vectorCandidates(ctx, space, qvec, scope, "")
	if err != nil {
		return "", "", err
	}
	best := "无候选"
	for _, v := range vectors {
		if !keywordIDs[v.documentID] {
			best = fmt.Sprintf("%.6f (%s)", v.similarity, v.chunk.document.Path)
			break
		}
	}
	answers, err := e.answerVectorScores(ctx, dq, space, qvec)
	return best, answers, err
}

func (e *vectorEnv) answerVectorScores(ctx context.Context, dq devQuery, space embeddingSpace, qvec []float32) (string, error) {
	paths := devTopics[dq.Topic]
	if len(paths) == 0 {
		return "无标注答案", nil
	}
	rows, err := e.pool.Query(ctx, `
		SELECT d.path, max(1 - (`+cosineDistanceSQL(space.Dimensions)+`))
		FROM knowledge_documents d JOIN knowledge_chunks c ON c.document_id = d.id
		JOIN knowledge_embeddings e ON e.embed_key = c.embed_key AND e.space_id = $3
		WHERE d.path = ANY($2::text[])
		GROUP BY d.path`, vectorLiteral(qvec), paths, space.ID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	scores := make(map[string]float64, len(paths))
	for rows.Next() {
		var path string
		var score float64
		if err := rows.Scan(&path, &score); err != nil {
			return "", err
		}
		scores[path] = score
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	answers := make([]string, 0, len(paths))
	for _, path := range paths {
		if score, ok := scores[path]; ok {
			answers = append(answers, fmt.Sprintf("%s=%.6f", path, score))
		} else {
			answers = append(answers, path+"=无向量")
		}
	}
	return strings.Join(answers, "、"), nil
}

// devCorpus is the development corpus: docs/样例文档, the test sample documents, the other Markdown
// under docs/ as distractors (this plan's own documents excluded) and the Word and PDF test files.
func devCorpus(root string) []testFile {
	var files []testFile
	samples, _ := filepath.Glob(filepath.Join(root, "docs", "样例文档", "*.md"))
	for _, f := range samples {
		b, _ := os.ReadFile(f)
		files = append(files, testFile{"samples/" + filepath.Base(f), string(b)})
	}
	files = append(files, sampleDocs...)
	_ = filepath.WalkDir(filepath.Join(root, "docs"), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".md") || strings.Contains(p, "样例文档") ||
			// Evaluation write-ups quote every query word for word: in the corpus they would top every
			// query and push the answers out (they did, after #172 added one).
			strings.Contains(p, "向量检索与RAG升级方案") || strings.Contains(p, "检索评测") || strings.Contains(p, "rageval") {
			return nil
		}
		b, _ := os.ReadFile(p)
		if len(b) > 900_000 {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		files = append(files, testFile{"product/" + filepath.ToSlash(rel), string(b)})
		return nil
	})
	for _, f := range []string{"sample.docx", "word-zh.pdf", "edge-zh.pdf", "edge-pandoc-zh.pdf", "word-wrap-zh.pdf"} {
		if b, err := os.ReadFile(filepath.Join("testdata", f)); err == nil {
			files = append(files, testFile{"testdata/" + f, string(b)})
		}
	}
	return files
}
