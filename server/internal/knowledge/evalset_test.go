package knowledge

// Retrieval metrics on a set built outside the repository: the held-out set of
// docs/设计/向量检索与RAG升级方案/留出集 (other people's documents and other people's queries).
// Runs only when RAGEVAL_SET names the set's directory (corpus/ and queries.jsonl), through
// tools/rageval.sh:
//
//	RAGEVAL_SPLIT=smoke   the visible 10%: per-query ranks are written (by id) to check the pipeline
//	RAGEVAL_SPLIT=sealed  the other 90%: totals per source, subset and language only; no query text
//	                      is ever logged or written, and a failure names no query
//
// Embeddings are configured as for TestRetrievalEval (RAGEVAL_EMBED_*); RAGEVAL_BATCH_URL, when set,
// embeds the documents (the same model on a GPU, as the batch address does in production) while
// queries go to RAGEVAL_EMBED_URL.

import (
	"bufio"
	"encoding/json"
	"io/fs"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	if split != "smoke" && split != "sealed" {
		t.Fatal("RAGEVAL_SPLIT must be smoke or sealed")
	}
	e := newVectorEnv(t)
	label := "stand-in (hashed n-grams, not a model)"
	if base := os.Getenv("RAGEVAL_EMBED_URL"); base != "" {
		model := os.Getenv("RAGEVAL_EMBED_MODEL")
		u, _ := url.Parse(base)
		cfg := llm.EmbeddingConfig{ModelID: 1, Model: model, Host: u.Host, MaxInputTokens: llm.DefaultMaxInputTokens,
			Embedder: llm.NewOpenAIEmbedder(base, model, os.Getenv("RAGEVAL_EMBED_KEY"), 0)}
		label = model + " @ " + u.Host
		if batch := os.Getenv("RAGEVAL_BATCH_URL"); batch != "" {
			b, _ := url.Parse(batch)
			cfg.BatchEmbedder, cfg.BatchHost = llm.NewOpenAIEmbedder(batch, model, os.Getenv("RAGEVAL_EMBED_KEY"), 0), b.Host
			label += "（文档由 " + b.Host + " 计算）"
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
	indexSeconds := time.Since(started).Seconds()

	var queries []setQuery
	f, err := os.Open(filepath.Join(dir, "queries.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 1<<20), 1<<20)
	for scanner.Scan() {
		var q setQuery
		if json.Unmarshal(scanner.Bytes(), &q) == nil && q.Smoke == (split == "smoke") {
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
	perQuery := map[string]map[string]int{}      // smoke only: query id -> run -> rank
	for _, spec := range specs {
		name := spec.name
		if strings.HasSuffix(name, "+rerank") {
			model := os.Getenv("RAGEVAL_RERANK_MODEL")
			e.models.mu.Lock()
			e.models.rerank = &llm.RerankConfig{ModelID: 2, Model: model, Reranker: llm.NewJinaReranker(rerankBase, model, os.Getenv("RAGEVAL_RERANK_KEY"))}
			e.models.mu.Unlock()
		}
		totals[name] = map[string]*setTotals{}
		for _, query := range queries {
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
				groups = append(groups, "全部（计分）", query.Lang+"（计分）")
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
			if split == "smoke" {
				if perQuery[query.ID] == nil {
					perQuery[query.ID] = map[string]int{}
				}
				perQuery[query.ID][name] = rank
			}
		}
		for _, s := range totals[name] {
			s.finish()
		}
	}

	result := map[string]any{"split": split, "embedding": label, "documents": len(files), "queries": len(queries),
		"index_seconds": math.Round(indexSeconds), "totals": totals}
	if split == "smoke" {
		result["per_query_ranks"] = perQuery
	}
	raw, _ := json.MarshalIndent(result, "", " ")
	if out := os.Getenv("RAGEVAL_OUT"); out != "" {
		if err := os.WriteFile(out+"-"+split+".json", raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("%s", raw) // totals only for the sealed split; ids and ranks for the smoke split
}
