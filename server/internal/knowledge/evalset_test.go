package knowledge

// Retrieval metrics on a set built outside the repository: the held-out set of
// docs/设计/向量检索与RAG升级方案/留出集 (other people's documents and other people's queries).
// Runs only when RAGEVAL_SET names the set's directory (corpus/ and queries.jsonl), through
// tools/rageval.sh:
//
//	RAGEVAL_SPLIT=dev     the visible 10% (the held-out set's development subset; "smoke" in the
//	                      data): per-query ranks are written (by id) to check the pipeline
//	RAGEVAL_SPLIT=sealed  the other 90%: totals per source, subset and language only; no query text
//	                      is ever logged or written, and a failure names no query
//
// The set must be the one recorded in the repository (留出集/snapshot.json): results are only
// comparable on the same queries and corpus.
//
// Embeddings are configured as for TestRetrievalEval (RAGEVAL_EMBED_*); RAGEVAL_BATCH_URL, when set,
// embeds the documents (the same model on a GPU, as the batch address does in production) while
// queries go to RAGEVAL_EMBED_URL.

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"picus/internal/llm"
	"picus/internal/llm/llmtest"
)

type setQuery struct {
	ID      string   `json:"id"`
	Source  string   `json:"source"`
	Subset  string   `json:"subset"`
	Lang    string   `json:"lang"`
	Text    string   `json:"q"`
	Answers []string `json:"answers"`
	Overlap bool     `json:"overlap_topic"`
	Exact   bool     `json:"exact"`
	Scored  bool     `json:"scored"`
	Smoke   bool     `json:"smoke"`
}

type setTotals struct {
	Queries, Top1, Top5, Top10, Zero int
	MRR, NDCG                        float64
}

func (s *setTotals) add(rank, results int, ndcg float64) {
	s.Queries++
	if rank == 1 {
		s.Top1++
	}
	if rank >= 1 && rank <= 5 {
		s.Top5++
	}
	if rank >= 1 && rank <= 10 {
		s.Top10++
	}
	if rank > 0 {
		s.MRR += 1 / float64(rank)
	}
	if results == 0 {
		s.Zero++
	}
	s.NDCG += ndcg
}

func (s *setTotals) finish() {
	if s.Queries > 0 {
		s.MRR = math.Round(s.MRR/float64(s.Queries)*1000) / 1000
		s.NDCG = math.Round(s.NDCG/float64(s.Queries)*1000) / 1000
	}
}

func TestRetrievalEvalSet(t *testing.T) {
	dir := os.Getenv("RAGEVAL_SET")
	if dir == "" {
		t.Skip("RAGEVAL_SET not set")
	}
	split := os.Getenv("RAGEVAL_SPLIT")
	if split != "dev" && split != "sealed" {
		t.Fatal("RAGEVAL_SPLIT must be dev or sealed")
	}
	snapshot := checkSetSnapshot(t, dir)
	e := newVectorEnv(t)
	label := "stand-in (hashed n-grams, not a model)"
	var resume *evalResume
	var cache *cachedEmbedder
	if base := os.Getenv("RAGEVAL_EMBED_URL"); base != "" {
		model := os.Getenv("RAGEVAL_EMBED_MODEL")
		u, _ := url.Parse(base)
		cfg := llm.EmbeddingConfig{ModelID: 1, Model: model, Host: u.Host, MaxInputTokens: llm.DefaultMaxInputTokens,
			Embedder: llm.NewOpenAIEmbedder(base, model, os.Getenv("RAGEVAL_EMBED_KEY"), 0)}
		label = model + " @ " + u.Host
		docsLabel := label
		if batch := os.Getenv("RAGEVAL_BATCH_URL"); batch != "" {
			b, _ := url.Parse(batch)
			cfg.BatchEmbedder, cfg.BatchHost = llm.NewOpenAIEmbedder(batch, model, os.Getenv("RAGEVAL_EMBED_KEY"), 0), b.Host
			label += "（文档由 " + b.Host + " 计算）"
			docsLabel = model + " @ " + b.Host
		}
		if resume = openEvalResume(t, os.Getenv("RAGEVAL_RUN")+" "+split+" "+label+" "+snapshot); resume != nil {
			if split != "sealed" {
				t.Fatal("RAGEVAL_RESUME is for the sealed split: the dev split writes per-query ranks, which a resumed run would not have")
			}
			// Documents only: with a batch address queries never pass the cache, without one it is
			// switched off before searching.
			if cfg.BatchEmbedder != nil {
				cache = newCachedEmbedder(t, resume.dir, docsLabel, cfg.BatchEmbedder)
				cfg.BatchEmbedder = cache
			} else {
				cache = newCachedEmbedder(t, resume.dir, docsLabel, cfg.Embedder)
				cfg.Embedder = cache
			}
		}
		e.models.mu.Lock()
		e.models.cfg, e.models.old = cfg, map[int64]llm.EmbeddingConfig{1: cfg}
		e.models.mu.Unlock()
	} else {
		e.fake = llmtest.NewFakeEmbeddings(t, 256)
		e.models.use(e.fake, 1, "fake-embed")
	}
	e.module.indexConfig.Batch = 16
	e.module.adaptiveBatch.Store(16)

	// The corpus, imported as the documents' own paths so that answers name them.
	var files []testFile
	corpus := filepath.Join(dir, "corpus")
	_ = filepath.WalkDir(corpus, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".md") {
			return nil
		}
		rel, _ := filepath.Rel(corpus, p)
		b, _ := os.ReadFile(p)
		files = append(files, testFile{filepath.ToSlash(rel), string(b)})
		return nil
	})
	for i := 0; i < len(files); i += 20 {
		e.upload("operator", files[i:min(i+20, len(files))], map[string]string{"type": "manual"})
	}
	started := time.Now()
	for {
		more, err := e.module.indexRound(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !more {
			break
		}
	}
	indexSeconds := math.Round(time.Since(started).Seconds())
	cachedVectors := 0
	if cache != nil {
		cachedVectors = cache.stopCaching()
	}
	if resume != nil {
		// The indexing time is the service's only when this attempt asked it for every vector.
		if resume.progress.Indexed == 0 && cachedVectors == 0 {
			resume.progress.Indexed = indexSeconds
			resume.save(t)
		}
		indexSeconds = resume.progress.Indexed
	}
	// Answers in long documents are where chunking shows in a document ranking (most of S4's are
	// a few lines, so the totals alone barely move with the chunker). Long is fixed by the answer
	// document itself, over longAnswerRunes, not by how a chunker cut it: two chunkers are compared
	// on the same queries. The corpus is checked against snapshot.json, so the list is fixed too.
	const longAnswerRunes = 1500
	long := map[string]bool{}
	for _, f := range files {
		long[f.path] = utf8.RuneCountInString(f.data) > longAnswerRunes
	}

	var queries []setQuery
	f, err := os.Open(filepath.Join(dir, "queries.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 1<<20), 1<<20)
	for scanner.Scan() {
		var q setQuery
		if json.Unmarshal(scanner.Bytes(), &q) == nil && q.Smoke == (split == "dev") {
			queries = append(queries, q)
		}
	}
	f.Close()

	// search never names the query when it fails: sealed queries must not reach a log.
	search := func(text, params string) hybridResponse {
		e.module.searchStatus.Store(nil)
		rec := e.do("viewer", http.MethodGet, "/api/v1/knowledge/search?"+q(text)+"&page_size=10&wait_ms=5000"+params, nil, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("search failed: %d", rec.Code)
		}
		var out hybridResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("search answer: %v", err)
		}
		return out
	}
	// Without a reranker first; the reranker, when given, is switched on for the last two runs.
	type evalRunSpec struct{ name, params string }
	specs := []evalRunSpec{{"keyword", "&semantic=false"}, {"hybrid", ""}}
	rerankBase := os.Getenv("RAGEVAL_RERANK_URL")
	if rerankBase != "" {
		specs = append(specs, evalRunSpec{"hybrid+rerank", ""}, evalRunSpec{"keyword+rerank", "&semantic=false"})
	}
	totals := map[string]map[string]*setTotals{} // run -> group -> totals
	perQuery := map[string]map[string]int{}      // dev only: query id -> run -> rank
	for _, spec := range specs {
		name := spec.name
		if strings.HasSuffix(name, "+rerank") {
			model := os.Getenv("RAGEVAL_RERANK_MODEL")
			e.models.mu.Lock()
			e.models.rerank = &llm.RerankConfig{ModelID: 2, Model: model, Reranker: llm.NewJinaReranker(rerankBase, model, os.Getenv("RAGEVAL_RERANK_KEY"))}
			e.models.mu.Unlock()
		}
		totals[name] = map[string]*setTotals{}
		start := 0
		if resume != nil {
			if resume.progress.Totals[name] == nil {
				resume.progress.Totals[name] = totals[name]
			}
			totals[name], start = resume.progress.Totals[name], resume.progress.Done[name]
		}
		for i, query := range queries {
			if i < start {
				continue
			}
			if resume != nil && i > start && i%evalSaveEvery == 0 {
				resume.progress.Done[name] = i
				resume.save(t)
			}
			resp := search(query.Text, spec.params)
			gold := map[string]bool{}
			for _, a := range query.Answers {
				gold[a] = true
			}
			rank, dcg := 0, 0.0
			for i, item := range resp.Items {
				if gold[item.Document.Path] {
					if rank == 0 {
						rank = i + 1
					}
					dcg += 1 / math.Log2(float64(i+2))
				}
			}
			idcg := 0.0
			for i := range min(len(gold), 10) {
				idcg += 1 / math.Log2(float64(i+2))
			}
			ndcg := 0.0
			if idcg > 0 {
				ndcg = dcg / idcg
			}
			groups := []string{query.Source + "/" + query.Subset + "/" + query.Lang}
			if query.Scored {
				groups = append(groups, "全部（计分）", query.Lang+"（计分）", query.Source+"（计分）")
				for _, a := range query.Answers {
					if long[a] {
						groups = append(groups, "答案文档超过 1500 字（计分）")
						break
					}
				}
				if query.Exact {
					groups = append(groups, "报错原文型")
				}
				if query.Overlap {
					groups = append(groups, "与开发集同主题")
				} else {
					groups = append(groups, "与开发集不同主题")
				}
			}
			for _, g := range groups {
				if totals[name][g] == nil {
					totals[name][g] = &setTotals{}
				}
				totals[name][g].add(rank, resp.Total, ndcg)
			}
			if split == "dev" {
				if perQuery[query.ID] == nil {
					perQuery[query.ID] = map[string]int{}
				}
				perQuery[query.ID][name] = rank
			}
		}
		if resume != nil {
			resume.progress.Done[name] = len(queries)
			resume.save(t)
		}
	}
	// Averages only now: progress.json keeps the sums.
	for _, run := range totals {
		for _, s := range run {
			s.finish()
		}
	}

	result := map[string]any{"split": split, "embedding": label, "documents": len(files), "queries": len(queries),
		"index_seconds": indexSeconds, "totals": totals}
	if resume != nil {
		result["attempts"], result["cached_document_vectors"] = resume.progress.Attempts, cachedVectors
	}
	if split == "dev" {
		result["per_query_ranks"] = perQuery
	}
	raw, _ := json.MarshalIndent(result, "", " ")
	if out := os.Getenv("RAGEVAL_OUT"); out != "" {
		if err := os.WriteFile(out+"-"+split+".json", raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("%s", raw) // totals only for the sealed split; ids and ranks for the dev split
}

// checkSetSnapshot refuses a set whose queries or corpus differ from the snapshot the build recorded
// in the repository, hashed the way build/main.go hashes them, and returns the two hashes.
func checkSetSnapshot(t *testing.T, dir string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(os.Getenv("RAGEVAL_DOCS"), "docs", "设计", "向量检索与RAG升级方案", "留出集", "snapshot.json"))
	if err != nil {
		t.Fatalf("snapshot.json: %v", err)
	}
	var snap struct {
		Queries string `json:"queries_sha256"`
		Corpus  string `json:"corpus_sha256"`
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatal(err)
	}
	sum := func(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
	queries, err := os.ReadFile(filepath.Join(dir, "queries.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	corpus := filepath.Join(dir, "corpus")
	_ = filepath.WalkDir(corpus, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(corpus, p)
		b, _ := os.ReadFile(p)
		lines = append(lines, filepath.ToSlash(rel)+"\t"+sum(b))
		return nil
	})
	sort.Strings(lines)
	if sum(queries) != snap.Queries || sum([]byte(strings.Join(lines, "\n"))) != snap.Corpus {
		t.Fatal("the set differs from 留出集/snapshot.json: rebuild it with fetch.sh and build.sh")
	}
	return snap.Queries[:12] + "/" + snap.Corpus[:12]
}
