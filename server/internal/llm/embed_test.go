package llm

import (
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

// embedService answers /v1/embeddings with vectors that depend on the text and seed (a different
// seed is a different model under the same name) and /v1/rerank with 1 for documents holding the
// query, else 0. It records the Authorization header of every request. It counts one token per
// character and, like Ollama, keeps only the first limit of an input when limit is set.
type embedService struct {
	*httptest.Server
	seed   uint32
	limit  int // keeps only the first limit tokens of an input, as Ollama does past its context
	reject int // refuses an input longer than this with a 400, as llama.cpp does past its context
	mu     sync.Mutex
	auths  []string
}

func newEmbedService(t *testing.T, seed uint32) *embedService {
	s := &embedService{seed: seed}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.auths = append(s.auths, r.Header.Get("Authorization"))
		limit, reject := s.limit, s.reject
		s.mu.Unlock()
		var body struct {
			Input     []string `json:"input"`
			Query     string   `json:"query"`
			Documents []string `json:"documents"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/rerank") {
			type result struct {
				Index int     `json:"index"`
				Score float64 `json:"relevance_score"`
			}
			results := []result{}
			for i, d := range body.Documents {
				score := 0.0
				if strings.Contains(d, body.Query) {
					score = 1
				}
				results = append(results, result{i, score})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"results": results})
			return
		}
		data := []map[string]any{}
		tokens := 0
		for _, text := range body.Input {
			if reject > 0 && utf8.RuneCountInString(text) > reject {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": "input is too large to process"}})
				return
			}
		}
		for i, text := range body.Input {
			if runes := []rune(text); limit > 0 && len(runes) > limit {
				text = string(runes[:limit])
			}
			tokens += utf8.RuneCountInString(text)
			v := make([]float32, 8)
			for k := range v {
				h := fnv.New32a()
				fmt.Fprintf(h, "%d/%d/%s", s.seed, k, text)
				v[k] = float32(h.Sum32()%1000) + 1
			}
			data = append(data, map[string]any{"index": i, "embedding": v})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data, "usage": map[string]int{"prompt_tokens": tokens}})
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *embedService) setLimit(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.limit = n
}

func (s *embedService) setReject(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reject = n
}

// host is the origin the admin confirms: scheme, host and port.
func (s *embedService) host() string {
	u, _ := url.Parse(s.URL)
	return u.Scheme + "://" + u.Host
}

func (s *embedService) sawKey(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.auths {
		if a == "Bearer "+key {
			return true
		}
	}
	return false
}

// Knowledge is sent only to a host the admin confirmed: moving the provider elsewhere stops the
// sending (and the key stays behind), a batch address must give the same vectors, chat purposes
// refuse embedding models, and a reranker is configured the same way.
func TestEmbeddingAndRerankSettings(t *testing.T) {
	setup(t)
	a := newEmbedService(t, 1)
	p := newProvider(t, &fakeProvider{Server: a.Server}, map[string]any{"api_key": "sk-first-host"})
	model := newModel(t, p, map[string]any{"model": "bge-m3", "capability": "embedding"})
	put := func(body map[string]any) (int, []byte) { return api(t, "admin", "PUT", "/api/v1/llm/embedding", body) }

	status, raw := put(map[string]any{"model_id": model.ID, "confirm_host": "elsewhere:1"})
	if status != http.StatusBadRequest || !strings.Contains(string(raw), "llm.embedding_confirm_host") {
		t.Fatalf("unconfirmed host: %d %s", status, raw)
	}
	// The scheme is part of what is confirmed: the same host and port over another scheme is not.
	bare, _ := url.Parse(a.URL)
	status, raw = put(map[string]any{"model_id": model.ID, "confirm_host": "https://" + bare.Host})
	if status != http.StatusBadRequest || !strings.Contains(string(raw), "llm.embedding_confirm_host") {
		t.Fatalf("host confirmed over another scheme: %d %s", status, raw)
	}
	// A service that silently keeps only the start of a long input (as Ollama does past its context)
	// is measured when the model is set, and refused when a whole chunk would not fit.
	a.setLimit(1000)
	status, raw = put(map[string]any{"model_id": model.ID, "confirm_host": a.host()})
	if status != http.StatusBadRequest || !strings.Contains(string(raw), "llm.embedding_input_too_small") || !strings.Contains(string(raw), `"kind":"service"`) {
		t.Fatalf("service keeping 1000 tokens: %d %s", status, raw)
	}
	// A model that only ever takes 512 tokens cannot hold a chunk: the admin needs another model.
	a.setLimit(512)
	status, raw = put(map[string]any{"model_id": model.ID, "confirm_host": a.host()})
	if status != http.StatusBadRequest || !strings.Contains(string(raw), `"kind":"model"`) {
		t.Fatalf("model keeping 512 tokens: %d %s", status, raw)
	}
	// A service that refuses long inputs (rather than cutting them) is probed with shorter ones; it
	// is usable when a chunk fits, and refused when none of the probes does. What was accepted is a
	// lower bound of its limit, not a measurement, and is kept as such.
	a.setLimit(0)
	a.setReject(5000) // the probes are 13588, 9164, 6952 and 4740 characters: the last one fits
	status, raw = put(map[string]any{"model_id": model.ID, "confirm_host": a.host()})
	mustStatus(t, http.StatusOK, status, raw)
	if got := decode[map[string]any](t, raw); got["input_limit_source"] != "lower_bound" || got["measured_input_tokens"].(float64) < 1800 {
		t.Fatalf("service refusing over 5000 tokens: %s", raw)
	}
	if status, raw = api(t, "admin", "GET", "/api/v1/llm/embedding", nil); !strings.Contains(string(raw), `"input_limit_source":"lower_bound"`) {
		t.Fatalf("the limit's source was not kept: %d %s", status, raw)
	}
	a.setReject(1000)
	status, raw = put(map[string]any{"model_id": model.ID, "confirm_host": a.host()})
	if status != http.StatusBadRequest || !strings.Contains(string(raw), "llm.embedding_input_too_small") ||
		!strings.Contains(string(raw), `"rejected_above"`) || strings.Contains(string(raw), `"measured"`) {
		t.Fatalf("service refusing every probe: %d %s", status, raw)
	}
	a.setReject(0)
	a.setLimit(2047) // Ollama's bge-m3: 2045 tokens of text and 2 special tokens
	status, raw = put(map[string]any{"model_id": model.ID, "confirm_host": a.host()})
	mustStatus(t, http.StatusOK, status, raw)
	if got := decode[map[string]any](t, raw); got["detected_dimensions"] != float64(8) || got["measured_input_tokens"] != float64(2045) ||
		got["input_limit_source"] != "measured" || !a.sawKey("sk-first-host") {
		t.Fatalf("set: %s", raw)
	}
	if _, err := testService.Embedding(t.Context()); err != nil {
		t.Fatal(err)
	}
	status, raw = setDefaults(t, model.ID, nil)
	if status != http.StatusBadRequest || !strings.Contains(string(raw), "llm.model_not_chat") {
		t.Fatalf("embedding model as chat default: %d %s", status, raw)
	}

	// The provider moves to another host: nothing is sent until the admin confirms it, and the key
	// given for the first host never reaches the second.
	b := newEmbedService(t, 1)
	status, raw = api(t, "admin", "PUT", fmt.Sprintf("/api/v1/llm/providers/%d", p.ID), map[string]any{"kind": "openai", "name": p.Name, "base_url": b.URL + "/v1"})
	mustStatus(t, http.StatusOK, status, raw)
	if _, err := testService.Embedding(t.Context()); !errors.Is(err, ErrHostNotConfirmed) {
		t.Fatalf("after the move: %v", err)
	}
	status, raw = put(map[string]any{"model_id": model.ID, "confirm_host": b.host()})
	mustStatus(t, http.StatusOK, status, raw)
	if b.sawKey("sk-first-host") {
		t.Fatal("the key of the first host was sent to the second")
	}

	// A batch address must be the same model: same name, same vectors.
	other := newEmbedService(t, 2)
	pOther := newProvider(t, &fakeProvider{Server: other.Server}, nil)
	sameName := newModel(t, pOther, map[string]any{"model": "bge-m3", "capability": "embedding"})
	status, raw = put(map[string]any{"model_id": model.ID, "confirm_host": b.host(), "batch_model_id": sameName.ID, "batch_confirm_host": other.host()})
	if status != http.StatusBadRequest || !strings.Contains(string(raw), "llm.embedding_batch_mismatch") {
		t.Fatalf("different vectors under the same name: %d %s", status, raw)
	}
	gpu := newEmbedService(t, 1)
	pGPU := newProvider(t, &fakeProvider{Server: gpu.Server}, nil)
	batch := newModel(t, pGPU, map[string]any{"model": "bge-m3:latest", "capability": "embedding"}) // Ollama's alias of the same name
	status, raw = put(map[string]any{"model_id": model.ID, "confirm_host": b.host(), "batch_model_id": batch.ID, "batch_confirm_host": gpu.host()})
	mustStatus(t, http.StatusOK, status, raw)
	if cfg, err := testService.Embedding(t.Context()); err != nil || cfg.BatchEmbedder == nil || cfg.BatchHost != gpu.host() {
		t.Fatalf("batch address: %+v %v", cfg, err)
	}

	// Reranking is set up the same way and scores documents.
	reranker := newModel(t, p, map[string]any{"model": "bge-reranker-v2-m3", "capability": "rerank"})
	status, raw = api(t, "admin", "PUT", "/api/v1/llm/rerank", map[string]any{"model_id": reranker.ID, "confirm_host": b.host()})
	mustStatus(t, http.StatusOK, status, raw)
	cfg, err := testService.Rerank(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	scores, err := cfg.Reranker.Rerank(t.Context(), "磁盘", []string{"内存告警", "磁盘写满"})
	if err != nil || len(scores) != 2 || scores[1] <= scores[0] {
		t.Fatalf("rerank: %v %v", scores, err)
	}
	if n := countAudit(t, "llm.embedding.set") + countAudit(t, "llm.rerank.set"); n != 5 {
		t.Fatalf("%d audit rows for the settings", n)
	}
}

func countAudit(t *testing.T, action string) int {
	t.Helper()
	var n int
	if err := testPool.QueryRow(t.Context(), `SELECT count(*) FROM audit_log WHERE action = $1`, action).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A confirmed host is compared as the browser shows it: an internationalized name in its ASCII
// (punycode) form, default ports dropped. ASCII names stay as written, underscores included.
func TestHostOfMatchesTheBrowser(t *testing.T) {
	for in, want := range map[string]string{
		"https://嵌入.例子.中国:443/v1":      "https://xn--y5qy30a.xn--fsqu00a.xn--fiqs8s",
		"http://Embed.Example:8080/v1": "http://embed.example:8080",
		"http://[::1]:80/v1":           "http://[::1]",
		"http://ollama_gpu:11434/v1":   "http://ollama_gpu:11434",
	} {
		if got := hostOf(in); got != want {
			t.Errorf("hostOf(%q) = %q, want %q", in, got, want)
		}
	}
}
