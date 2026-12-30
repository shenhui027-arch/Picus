package knowledge

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"picus/internal/auth"
	"picus/internal/llm"
)

// Exercise both real HTTP clients without a database. The index is ready and
// both models are configured, so only the request restricts what may leave.
func TestSearchModelRequests(t *testing.T) {
	const query = "磁盘"
	var embeddings, reranks atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.RawQuery != "" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		}
		body := json.NewDecoder(r.Body)
		body.DisallowUnknownFields()
		switch r.URL.Path {
		case "/embeddings":
			embeddings.Add(1)
			var req struct {
				Model    string   `json:"model"`
				Input    []string `json:"input"`
				Encoding string   `json:"encoding_format"`
			}
			if err := body.Decode(&req); err != nil || req.Model != "vector" || req.Encoding != "float" || !slices.Equal(req.Input, []string{"find " + query}) {
				t.Errorf("unexpected vector request: %+v, %v", req, err)
			}
			fmt.Fprint(w, `{"data":[{"index":0,"embedding":[1,0]}]}`)
		case "/rerank":
			reranks.Add(1)
			var req struct {
				Model     string   `json:"model"`
				Query     string   `json:"query"`
				Documents []string `json:"documents"`
				TopN      int      `json:"top_n"`
			}
			if err := body.Decode(&req); err != nil || req.Model != "rank" || req.Query != query || req.TopN != 10 || len(req.Documents) != 10 {
				t.Errorf("unexpected rerank request: %+v, %v", req, err)
			}
			var results []map[string]int
			for i, text := range req.Documents {
				prefix := fmt.Sprintf("手册%d › 排查\n\n", i+1)
				if !strings.HasPrefix(text, prefix) || strings.Trim(strings.TrimPrefix(text, prefix), "字") != "" || len(text) == len(prefix) || estimateTokens(text) > rerankPassageTokens(query) {
					t.Errorf("unexpected candidate %d: %q", i, text)
				}
				results = append(results, map[string]int{"index": i, "relevance_score": i})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"results": results})
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	cfg := llm.EmbeddingConfig{ModelID: 1, Model: "vector", Host: server.URL, QueryPrefix: "find ", Embedder: llm.NewOpenAIEmbedder(server.URL, "vector", "", 0)}
	models := &fakeModels{cfg: cfg, rerank: &llm.RerankConfig{Reranker: llm.NewJinaReranker(server.URL, "rank", "")}}
	space := embeddingSpace{ID: 1, ModelID: &cfg.ModelID, Model: cfg.Model, Host: cfg.Host, State: "active", Dimensions: 2, InputVersion: inputVersion, QueryPrefix: cfg.QueryPrefix}
	status := indexStatus{State: "ready", Spaces: []indexSpace{{embeddingSpace: space}}}
	chunks := map[int64]hitChunk{}
	for id := int64(1); id <= 11; id++ {
		chunks[id] = hitChunk{
			document:    Document{ID: id, Title: fmt.Sprintf("手册%d", id), Owner: "private-owner", Path: "private/path", Service: "private-service"},
			headingPath: "排查", content: strings.Repeat("字", 900) + "private-tail",
		}
	}
	for _, tc := range []struct {
		name                     string
		semantic, rerank         bool
		offset                   int
		wantVectors, wantReranks int32
	}{
		{"local", false, false, 0, 0, 0},
		{"keyword with reranking", false, true, 0, 0, 1},
		{"vectors only", true, false, 0, 1, 0},
		{"both", true, true, 0, 1, 1},
		{"past the reranked prefix", false, true, 10, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &Module{models: models, now: time.Now, log: discardLog()}
			if tc.semantic || tc.rerank {
				m.searchStatus.Store(&cachedIndexStatus{status: status, until: time.Now().Add(time.Minute)})
			}
			embeddings.Store(0)
			reranks.Store(0)
			plan, err := m.planSearch(t.Context(), tc.semantic, tc.rerank, tc.offset)
			if err != nil {
				t.Fatal(err)
			}
			if plan.index != nil {
				active, cfg := m.semanticEmbedding(t.Context(), *plan.index, &plan.info)
				if active == nil {
					t.Fatalf("missing active index: %+v", plan.info)
				}
				if _, err := m.queryVector(t.Context(), *active, cfg, query); err != nil {
					t.Fatal(err)
				}
			}
			if plan.reranker != nil {
				order := []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}
				ok, why := m.rerankOrder(t.Context(), plan.reranker, query, order, chunks)
				if !ok || order[0] != 10 || order[10] != 11 {
					t.Fatalf("rerank: %v, %s", order, why)
				}
			}
			if embeddings.Load() != tc.wantVectors || reranks.Load() != tc.wantReranks {
				t.Fatalf("model requests: vectors=%d, reranks=%d", embeddings.Load(), reranks.Load())
			}
			if (!tc.semantic && plan.info.Reason != "disabled_by_request") || (!tc.rerank && plan.info.RerankReason != "disabled_by_request") {
				t.Fatalf("missing opt-out reason: %+v", plan.info)
			}
		})
	}
}

func TestSearchRejectsAmbiguousModelChoices(t *testing.T) {
	for _, params := range []string{"rerank=maybe", "rerank=true&rerank=false", "semantic=true&semantic=false"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/knowledge/search?q=database&"+params, nil)
		(&Module{}).searchDocuments(rec, req, auth.User{})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d", params, rec.Code)
		}
	}
}

func TestSearchModelChoicesHTTP(t *testing.T) {
	e := newVectorEnv(t)
	e.upload("operator", []testFile{{"runbook.md", "# 手册\n\n## 磁盘\n\n磁盘 告警\n\n## 日志\n\n磁盘 治理\n"}}, nil)
	e.indexAll()
	e.models.rerank = &llm.RerankConfig{Reranker: llm.NewJinaReranker(e.fake.BaseURL(), "rank", "")}
	for _, tc := range []struct {
		query, params  string
		vector, rerank bool
	}{
		{"磁盘", "&semantic=false&rerank=false", false, false},
		{"磁盘", "&semantic=false", false, true}, // legacy keyword-only retrieval
		{"告警", "&rerank=false", true, false},
		{"治理", "", true, true},
	} {
		before, beforeRank := e.fake.Requests(), e.fake.Reranks()
		r := e.hybrid(q(tc.query) + tc.params + "&alternates=2&neighbors=true")
		ranks := e.fake.Reranks() - beforeRank
		vectors := e.fake.Requests() - before - ranks
		if r.Total == 0 || r.Semantic.Used != tc.vector || r.Semantic.Reranked != tc.rerank ||
			(vectors == 1) != tc.vector || (ranks == 1) != tc.rerank || vectors > 1 || ranks > 1 {
			t.Fatalf("%q: vectors=%d, reranks=%d, search=%+v", tc.params, vectors, ranks, r)
		}
	}
}
