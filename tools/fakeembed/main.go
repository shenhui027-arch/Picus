// Command fakeembed is a deterministic stand-in for an OpenAI-compatible embeddings service. It is
// NOT a model: vectors are hashed character n-grams, so it only knows which texts share letters.
// It exists to exercise the Picus vector pipeline end to end without a real model.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"hash/fnv"
	"log"
	"math"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

func main() {
	addr := flag.String("listen", envOr("FAKEEMBED_LISTEN", ":8090"), "listen address")
	dims := flag.Int("dims", 256, "vector size")
	flag.Parse()
	s := &server{dims: *dims}
	log.Printf("fakeembed (hashed n-grams, not a model) listening on %s, %d dimensions", *addr, *dims)
	srv := &http.Server{Addr: *addr, Handler: s.handler(), ReadHeaderTimeout: 10 * time.Second}
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// server answers /v1/embeddings and /v1/models. POST /control {"fail": status, "retry_after": "s"}
// makes every later embeddings request fail that way (status 0 turns it off); "slow_match" and
// "slow_ms" hold back a request with an input containing that text (a service too slow for one
// passage); "keep_tokens" counts each input as at most that many tokens (a service that keeps only
// the start, as Ollama does past its context). GET /stats tells how many requests and inputs
// arrived, which shows that unchanged content is not sent again.
type server struct {
	dims int

	mu         sync.Mutex
	fail       int
	retryAfter string
	slowMatch  string
	slowMS     int
	keepTokens int
	requests   int
	inputs     int
}

func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"object": "list", "data": []map[string]string{{"id": "fake-embed", "object": "model"}, {"id": "fake-embed-b", "object": "model"}, {"id": "fake-rerank", "object": "model"}}})
	})
	mux.HandleFunc("POST /v1/embeddings", s.embeddings)
	mux.HandleFunc("POST /v1/rerank", s.rerank)
	mux.HandleFunc("POST /control", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Fail       int    `json:"fail"`
			RetryAfter string `json:"retry_after"`
			SlowMatch  string `json:"slow_match"`
			SlowMS     int    `json:"slow_ms"`
			KeepTokens int    `json:"keep_tokens"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			http.Error(w, "bad control body", http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		s.fail, s.retryAfter = body.Fail, body.RetryAfter
		s.slowMatch, s.slowMS, s.keepTokens = body.SlowMatch, body.SlowMS, body.KeepTokens
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /stats", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		writeJSON(w, map[string]int{"requests": s.requests, "inputs": s.inputs})
	})
	return mux
}

func (s *server) embeddings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Model string          `json:"model"`
		Input json.RawMessage `json:"input"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		http.Error(w, `{"error":{"message":"invalid JSON"}}`, http.StatusBadRequest)
		return
	}
	var texts []string
	if json.Unmarshal(body.Input, &texts) != nil {
		var one string
		if json.Unmarshal(body.Input, &one) != nil {
			http.Error(w, `{"error":{"message":"input must be a string or a list of strings"}}`, http.StatusBadRequest)
			return
		}
		texts = []string{one}
	}
	s.mu.Lock()
	s.requests++
	s.inputs += len(texts)
	fail, retryAfter, slowMatch, slowMS, keep := s.fail, s.retryAfter, s.slowMatch, s.slowMS, s.keepTokens
	s.mu.Unlock()
	if fail != 0 {
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(fail)
		_, _ = w.Write([]byte(`{"error":{"message":"fakeembed: failure injected by /control"}}`))
		return
	}
	for _, t := range texts {
		if slowMatch != "" && strings.Contains(t, slowMatch) {
			select {
			case <-time.After(time.Duration(slowMS) * time.Millisecond):
			case <-r.Context().Done():
				return
			}
			break
		}
	}
	seed := uint32(1)
	if strings.HasSuffix(body.Model, "-b") {
		seed = 2 // "another model": unrelated vectors for the same text
	}
	data := make([]map[string]any, len(texts))
	tokens := 0
	for i, t := range texts {
		data[i] = map[string]any{"object": "embedding", "index": i, "embedding": vector(t, s.dims, seed)}
		n := len([]rune(t))
		if keep > 0 {
			n = min(n, keep)
		}
		tokens += n
	}
	writeJSON(w, map[string]any{"object": "list", "model": body.Model, "data": data,
		"usage": map[string]int{"prompt_tokens": tokens, "total_tokens": tokens}})
}

// vector hashes the text's pieces (each CJK character and neighbouring pair, three-letter pieces of
// Latin words) into dims signed buckets and L2-normalizes the result. The same function lives in
// server/internal/llm/llmtest for the server's tests; the two modules cannot share code.
func vector(text string, dims int, seed uint32) []float32 {
	v := make([]float32, dims)
	add := func(piece string) {
		h := fnv.New32a()
		h.Write([]byte{byte(seed), byte(seed >> 8), byte(seed >> 16), byte(seed >> 24)})
		h.Write([]byte(piece))
		sum := h.Sum32()
		sign := float32(1)
		if sum&1 == 1 {
			sign = -1
		}
		v[(sum>>1)%uint32(dims)] += sign
	}
	for _, word := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		var cjk, latin []rune
		flushCJK := func() {
			for i, r := range cjk {
				add(string(r))
				if i+1 < len(cjk) {
					add(string(cjk[i : i+2]))
				}
			}
			cjk = cjk[:0]
		}
		flushLatin := func() {
			rs := []rune("^" + string(latin) + "$")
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

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// rerank answers POST /v1/rerank in the Jina / Cohere shape. The score is the share of the query's
// pieces the document also has: letters, not meaning, like the vectors.
func (s *server) rerank(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Model     string   `json:"model"`
		Query     string   `json:"query"`
		Documents []string `json:"documents"`
		TopN      int      `json:"top_n"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		http.Error(w, `{"error":{"message":"invalid JSON"}}`, http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	s.requests++
	fail, retryAfter := s.fail, s.retryAfter
	s.mu.Unlock()
	if fail != 0 {
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.WriteHeader(fail)
		return
	}
	q := vector(body.Query, 1024, 7)
	type result struct {
		Index          int     `json:"index"`
		RelevanceScore float64 `json:"relevance_score"`
	}
	results := make([]result, len(body.Documents))
	for i, d := range body.Documents {
		dv := vector(d, 1024, 7)
		var shared, total float64
		for k := range q {
			if q[k] != 0 {
				total++
				if dv[k] != 0 {
					shared++
				}
			}
		}
		if total > 0 {
			results[i] = result{i, shared / total}
		} else {
			results[i] = result{i, 0}
		}
	}
	sort.SliceStable(results, func(a, b int) bool { return results[a].RelevanceScore > results[b].RelevanceScore })
	if body.TopN > 0 && body.TopN < len(results) {
		results = results[:body.TopN]
	}
	writeJSON(w, map[string]any{"model": body.Model, "results": results})
}
