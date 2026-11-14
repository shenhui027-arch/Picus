package llmtest

import (
	"encoding/json"
	"hash/fnv"
	"math"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"unicode"
)

// FakeVector is a deterministic stand-in for an embedding: the text's character n-grams (each CJK
// character and each pair of neighbours; three-letter pieces of each Latin word) hashed into dims
// buckets with a sign, then L2-normalized. seed picks "another model": the same text gets an
// unrelated vector under another seed.
//
// It only knows letters, not meaning: two texts are close when they share pieces of text. It proves
// that vectors are stored, kept current, fused and reported correctly; it says nothing about how
// well a real model finds what was meant. tools/fakeembed serves the same function over HTTP for
// the full stack.
func FakeVector(text string, dims int, seed uint32) []float32 {
	v := make([]float32, dims)
	add := func(piece string) {
		h := fnv.New32a()
		var s [4]byte
		s[0], s[1], s[2], s[3] = byte(seed), byte(seed>>8), byte(seed>>16), byte(seed>>24)
		h.Write(s[:])
		h.Write([]byte(piece))
		sum := h.Sum32()
		sign := float32(1)
		if sum&1 == 1 {
			sign = -1
		}
		v[(sum>>1)%uint32(dims)] += sign
	}
	var cjk []rune
	flushCJK := func() {
		for i, r := range cjk {
			add(string(r))
			if i+1 < len(cjk) {
				add(string(cjk[i : i+2]))
			}
		}
		cjk = cjk[:0]
	}
	for _, word := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		var latin []rune
		flushLatin := func() {
			w := "^" + string(latin) + "$"
			rs := []rune(w)
			for i := 0; i+3 <= len(rs); i++ {
				add(string(rs[i : i+3]))
			}
			latin = latin[:0]
		}
		for _, r := range word {
			if unicode.Is(unicode.Han, r) {
				if len(latin) > 0 {
					flushLatin()
				}
				cjk = append(cjk, r)
				continue
			}
			flushCJK()
			latin = append(latin, r)
		}
		if len(latin) > 0 {
			flushLatin()
		}
		flushCJK()
	}
	var norm float64
	for _, x := range v {
		norm += float64(x) * float64(x)
	}
	if norm == 0 {
		v[0], norm = 1, 1
	}
	scale := float32(1 / math.Sqrt(norm))
	for i := range v {
		v[i] *= scale
	}
	return v
}

// FakeEmbeddings is an OpenAI-compatible embeddings service for tests: POST /v1/embeddings answers
// FakeVector of each input (seed 2 for a model whose name ends in "-b", else 1), GET /v1/models
// lists two models. It counts requests and inputs, and Fail can make it answer an error instead.
type FakeEmbeddings struct {
	Server *httptest.Server
	Dims   int
	// Seed, when not 0, replaces the seed taken from the model name: a service that answers the
	// same model name with a different model.
	Seed uint32

	mu       sync.Mutex
	requests int
	reranks  int
	auths    []string
	inputs   []string
	// Fail, when set, is asked before each request; a status other than 0 is answered instead,
	// with Retry-After when retryAfter is not empty. A status of -1 closes the connection unanswered.
	Fail func(model string, texts []string) (status int, retryAfter string)
}

// NewFakeEmbeddings starts the service; it stops with the test.
func NewFakeEmbeddings(t testing.TB, dims int) *FakeEmbeddings {
	f := &FakeEmbeddings{Dims: dims}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Server.Close)
	return f
}

// BaseURL is the address to configure a provider with.
func (f *FakeEmbeddings) BaseURL() string { return f.Server.URL + "/v1" }

// Requests is the number of embeddings requests answered or failed so far.
func (f *FakeEmbeddings) Requests() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests
}

// Inputs are all texts received so far, in order.
func (f *FakeEmbeddings) Inputs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.inputs...)
}

// Reset forgets the counts.
func (f *FakeEmbeddings) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests, f.inputs = 0, nil
}

func (f *FakeEmbeddings) serve(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/models"):
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"id": "fake-embed"}, {"id": "fake-embed-b"}}})
		return
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/rerank"):
		f.rerank(w, r)
		return
	case r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/embeddings"):
		http.NotFound(w, r)
		return
	}
	var body struct {
		Model string   `json:"model"`
		Input []string `json:"input"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, `{"error":{"message":"bad request"}}`, http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.requests++
	f.auths = append(f.auths, r.Header.Get("Authorization"))
	f.inputs = append(f.inputs, body.Input...)
	fail := f.Fail
	f.mu.Unlock()
	if fail != nil {
		if status, retryAfter := fail(body.Model, body.Input); status != 0 {
			if status == -1 {
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						conn.Close()
						return
					}
				}
			}
			if retryAfter != "" {
				w.Header().Set("Retry-After", retryAfter)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":{"message":"injected failure"}}`))
			return
		}
	}
	seed := uint32(1)
	if strings.HasSuffix(body.Model, "-b") {
		seed = 2
	}
	if f.Seed != 0 {
		seed = f.Seed
	}
	type item struct {
		Object    string    `json:"object"`
		Index     int       `json:"index"`
		Embedding []float32 `json:"embedding"`
	}
	data := make([]item, len(body.Input))
	tokens := 0
	for i, text := range body.Input {
		data[i] = item{"embedding", i, FakeVector(text, f.Dims, seed)}
		tokens += len([]rune(text))
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data, "model": body.Model,
		"usage": map[string]int{"prompt_tokens": tokens, "total_tokens": tokens}})
}

// FakeRelevance is the stand-in reranker's score: the share of the query's pieces (as FakeVector
// cuts them) that the document also has. Like FakeVector it knows letters, not meaning.
func FakeRelevance(query, document string) float64 {
	q, d := FakeVector(query, 1024, 7), FakeVector(document, 1024, 7)
	var shared, total float64
	for i := range q {
		if q[i] != 0 {
			total++
			if d[i] != 0 {
				shared++
			}
		}
	}
	if total == 0 {
		return 0
	}
	return shared / total
}

// rerank answers POST /v1/rerank in the Jina / Cohere shape ({"model","query","documents","top_n"}
// → {"results":[{"index","relevance_score"}]}, best first). It counts as a request and obeys Fail.
func (f *FakeEmbeddings) rerank(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Model     string   `json:"model"`
		Query     string   `json:"query"`
		Documents []string `json:"documents"`
		TopN      int      `json:"top_n"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, `{"error":{"message":"bad request"}}`, http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.requests++
	f.reranks++
	fail := f.Fail
	f.mu.Unlock()
	if fail != nil {
		if status, retryAfter := fail(body.Model, body.Documents); status != 0 {
			if retryAfter != "" {
				w.Header().Set("Retry-After", retryAfter)
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":{"message":"injected failure"}}`))
			return
		}
	}
	type result struct {
		Index          int     `json:"index"`
		RelevanceScore float64 `json:"relevance_score"`
	}
	results := make([]result, len(body.Documents))
	for i, d := range body.Documents {
		results[i] = result{i, FakeRelevance(body.Query, d)}
	}
	sort.SliceStable(results, func(i, j int) bool { return results[i].RelevanceScore > results[j].RelevanceScore })
	if body.TopN > 0 && body.TopN < len(results) {
		results = results[:body.TopN]
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"model": body.Model, "results": results})
}

// Auths are the Authorization headers of the embeddings requests so far.
func (f *FakeEmbeddings) Auths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.auths...)
}

// Reranks is the number of rerank requests so far.
func (f *FakeEmbeddings) Reranks() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reranks
}
