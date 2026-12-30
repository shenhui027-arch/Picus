package llm

// Embedding models: one OpenAI-compatible POST {base_url}/embeddings client, and the embedding
// default as the knowledge base reads it. Existing spaces keep using the host confirmed when their
// model became the default until the new space is ready. Disable the original model to immediately
// stop sending knowledge to its host.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/net/idna"
)

const (
	CapabilityChat      = "chat"
	CapabilityEmbedding = "embedding"
	CapabilityRerank    = "rerank"

	// PurposeEmbedding is the default model the knowledge base embeds with.
	PurposeEmbedding = "embedding"
	PurposeRerank    = "rerank"

	// DefaultMaxInputTokens is assumed for an embedding model whose input limit is not known.
	DefaultMaxInputTokens = 8192
	// MinEmbeddingInputTokens is what a service must take whole: the largest chunk of ordinary
	// content the chunkers make (1500 Chinese characters, or one 2000-character code line at 0.85
	// token per ASCII character) with a usual title and heading path, about 1700 tokens by the
	// knowledge package's upper bound. A heavier chunk (all emoji, a very long heading path) is
	// refused on its own with the reason, never cut; sizing the floor for such content would turn
	// away Ollama's default context (2045 tokens) for every library.
	MinEmbeddingInputTokens = 1800
	// MaxEmbeddingDimensions is the largest vector the HNSW index takes (halfvec).
	MaxEmbeddingDimensions = 4000
	// SameModelMinCosine is how close a service's vectors must stay to be filed in the same space.
	// Measured on the development corpus with bge-m3 (docs/设计/向量检索与RAG升级方案/评测.md, section 5):
	// CPU against GPU, and Ollama against llama.cpp, at least 0.99992; F16 against Q8_0 at least
	// 0.9975; F16 against Q4_K_M 0.944-0.979; another 1024-dimension model (mxbai-embed-large)
	// -0.11-0.06. Q4 and below therefore count as another model: the space is flagged, and the
	// admin goes back to Q8 or full precision, rebuilds, or knowingly accepts the mix. A looser
	// bound would also let through what lies between, untested (fine-tunes of the same base model).
	SameModelMinCosine = 0.99

	// maxEmbedResponseBytes bounds one /embeddings answer.
	maxEmbedResponseBytes = 64 << 20
)

// ErrHostNotConfirmed prevents knowledge from being sent to a host the admin has not confirmed.
var ErrHostNotConfirmed = errors.New("model host not confirmed")

// EmbedErrorKind sorts a failed embeddings call by whose trouble it is: the service's (unreachable,
// busy, failing) or one input's (rejected, malformed answer).
type EmbedErrorKind int

const (
	EmbedUnreachable EmbedErrorKind = iota + 1 // connection, DNS or TLS failed: no answer at all
	EmbedTimeout                               // the call ran out of time
	EmbedServer                                // 5xx
	EmbedRateLimited                           // 429; RetryAfter says how long to wait when the service said
	EmbedRejected                              // another 4xx: most often one input the service will not take
	EmbedMalformed                             // 2xx, but not one vector of the expected size per input
)

// EmbedError is a failed embeddings call. Detail is the service's own message (shortened, the key
// replaced, see providerMessage) or what was wrong with the answer; never the texts sent.
type EmbedError struct {
	Kind       EmbedErrorKind
	Status     int
	RetryAfter time.Duration
	Detail     string
}

func (e *EmbedError) Error() string {
	message := "embedding " + e.Kind.String()
	if e.Status != 0 {
		message += fmt.Sprintf(" (%d)", e.Status)
	}
	if e.Detail != "" {
		message += ": " + e.Detail
	}
	return message
}

func (k EmbedErrorKind) String() string {
	switch k {
	case EmbedUnreachable:
		return "unreachable"
	case EmbedTimeout:
		return "timeout"
	case EmbedServer:
		return "server"
	case EmbedRateLimited:
		return "rate_limited"
	case EmbedRejected:
		return "rejected"
	case EmbedMalformed:
		return "malformed"
	default:
		return "failed"
	}
}

// Embedder computes vectors.
type Embedder interface {
	// Embed returns one vector per text, in the order of texts, as the service sent it (not
	// normalized), and the tokens the service counted (0 when it does not say). Any failure is an
	// *EmbedError, except context.Canceled when the caller cancels the request.
	Embed(ctx context.Context, texts []string) (vectors [][]float32, tokens int, err error)
}

// openAIEmbedder calls POST {baseURL}/embeddings with {"model", "input": texts,
// "encoding_format": "float"} plus "dimensions" when not 0, and the key as a Bearer token when set.
// It uses newHTTPClient, which never follows a redirect, so the key and the texts stay with the
// configured host. The answer's data[i].index orders the vectors; usage.prompt_tokens (or
// total_tokens) is the token count.
type openAIEmbedder struct {
	baseURL, model, key string
	dimensions          int
}

// NewOpenAIEmbedder also lets fixed fingerprint probes use the same transport as indexing.
func NewOpenAIEmbedder(baseURL, model, key string, dimensions int) Embedder {
	return &openAIEmbedder{baseURL: baseURL, model: model, key: key, dimensions: dimensions}
}

func (e *openAIEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, int, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	body, _ := json.Marshal(struct {
		Model          string   `json:"model"`
		Input          []string `json:"input"`
		EncodingFormat string   `json:"encoding_format"`
		Dimensions     int      `json:"dimensions,omitempty"`
	}{e.model, texts, "float", e.dimensions})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(e.baseURL, "/")+"/embeddings", bytes.NewReader(body))
	if err != nil {
		return nil, 0, &EmbedError{Kind: EmbedUnreachable, Detail: "invalid embedding endpoint"}
	}
	req.Header.Set("Content-Type", "application/json")
	if e.key != "" {
		req.Header.Set("Authorization", "Bearer "+e.key)
	}
	client := newHTTPClient()
	// Keeping the redirect response lets its status be classified without forwarding any input.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, embedFailure(ctx, err, EmbedUnreachable)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxEmbedResponseBytes+1))
	if err != nil {
		return nil, 0, embedFailure(ctx, err, EmbedMalformed)
	}
	tooLarge := len(raw) > maxEmbedResponseBytes
	if tooLarge && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil, 0, &EmbedError{Kind: EmbedMalformed, Status: resp.StatusCode, Detail: "response exceeded the size limit"}
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, 0, embedHTTPFailure(resp, raw, tooLarge, e.key, texts...)
	}
	var answer struct {
		Data []struct {
			Index     *int      `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
		Usage struct {
			PromptTokens int `json:"prompt_tokens"`
			TotalTokens  int `json:"total_tokens"`
		} `json:"usage"`
	}
	malformed := func(detail string) ([][]float32, int, error) {
		return nil, 0, &EmbedError{Kind: EmbedMalformed, Status: resp.StatusCode, Detail: detail}
	}
	if json.Unmarshal(raw, &answer) != nil {
		return malformed("invalid JSON response")
	}
	if len(answer.Data) != len(texts) {
		return malformed("vector count does not match input count")
	}
	vectors := make([][]float32, len(texts))
	dimensions := 0
	for _, item := range answer.Data {
		if item.Index == nil || *item.Index < 0 || *item.Index >= len(vectors) || vectors[*item.Index] != nil {
			return malformed("invalid or repeated vector index")
		}
		if len(item.Embedding) == 0 || (dimensions != 0 && len(item.Embedding) != dimensions) {
			return malformed("empty vector or inconsistent dimensions")
		}
		dimensions = len(item.Embedding)
		vectors[*item.Index] = item.Embedding
	}
	tokens := answer.Usage.PromptTokens
	if tokens == 0 {
		tokens = answer.Usage.TotalTokens
	}
	return vectors, tokens, nil
}

func embedHTTPFailure(resp *http.Response, raw []byte, tooLarge bool, key string, texts ...string) *EmbedError {
	detail := "response exceeded the size limit"
	if !tooLarge {
		// A short configured credential still needs to be masked in diagnostics.
		if key != "" && len(key) < minMaskedKey {
			texts = append([]string{key}, texts...)
		}
		detail = providerMessage(string(raw), key, texts...)
	}
	failure := &EmbedError{Kind: EmbedRejected, Status: resp.StatusCode, Detail: detail}
	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		failure.Kind = EmbedRateLimited
		value := strings.TrimSpace(resp.Header.Get("Retry-After"))
		if seconds, err := strconv.ParseInt(value, 10, 32); err == nil && seconds > 0 {
			failure.RetryAfter = time.Duration(seconds) * time.Second
		} else if at, err := http.ParseTime(value); err == nil && time.Until(at) > 0 {
			failure.RetryAfter = time.Until(at)
		}
	case resp.StatusCode >= 500:
		failure.Kind = EmbedServer
	}
	return failure
}

func embedFailure(ctx context.Context, err error, fallback EmbedErrorKind) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		return ctx.Err()
	}
	var netErr net.Error
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) || errors.As(err, &netErr) && netErr.Timeout() {
		return &EmbedError{Kind: EmbedTimeout}
	}
	// Transport errors may carry the URL; only the classification crosses this boundary.
	return &EmbedError{Kind: fallback}
}

// EmbeddingConfig is the embedding default, ready to use.
type EmbeddingConfig struct {
	ModelID int64
	Model   string // the name sent to the service
	// Host is the provider's current host. Existing spaces compare it with the host confirmed
	// when their model became the default.
	Host string
	// RequestDimensions is sent as "dimensions" when not 0.
	RequestDimensions int
	MaxInputTokens    int // DefaultMaxInputTokens when the model's is not known
	InputLimitSource  string
	QueryPrefix       string
	DocumentPrefix    string
	Embedder          Embedder
	BatchEmbedder     Embedder
	BatchHost         string
}

// Embedding returns the embedding default. ErrNoModel when none is set or the model or its provider
// is disabled; ErrHostNotConfirmed when the provider's host is not the confirmed one;
// ErrKeyLost when the key cannot be opened. It sends nothing.
func (s *Service) Embedding(ctx context.Context) (EmbeddingConfig, error) {
	return s.EmbeddingIn(ctx, s.pool, 0, nil)
}

// EmbeddingHost reads the default embedding provider's current host without opening its key or
// requiring confirmation, so the console can show the address that needs to be confirmed.
func (s *Service) EmbeddingHost(ctx context.Context) (string, error) {
	var baseURL string
	err := s.pool.QueryRow(ctx, `
		SELECT p.base_url FROM llm_defaults d
		  JOIN llm_models m ON m.id = d.model_id JOIN llm_providers p ON p.id = m.provider_id
		 WHERE d.purpose = 'embedding' AND m.capability = 'embedding'
		   AND m.enabled AND p.enabled AND p.kind = 'openai'`).Scan(&baseURL)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNoModel
	}
	if err != nil {
		return "", fmt.Errorf("load embedding host: %w", err)
	}
	return hostOf(baseURL), nil
}

// EmbeddingModel loads the model of an existing space for indexing, retrieval and fingerprint
// probes. Callers must match its host and model to that space; the host was confirmed when its
// model became the default. Disabling that model stops knowledge from being sent to its host.
func (s *Service) EmbeddingModel(ctx context.Context, id int64, dimensions int) (EmbeddingConfig, error) {
	return s.EmbeddingIn(ctx, s.pool, id, &dimensions)
}

// EmbeddingIn loads the default (id 0, nil dimensions) or an existing space's model
// on the caller's database session, including the optional batch provider.
func (s *Service) EmbeddingIn(ctx context.Context, db Querier, id int64, dimensions *int) (EmbeddingConfig, error) {
	var cfg EmbeddingConfig
	var baseURL, confirmedHost string
	var sealed []byte
	var providerID int64
	var batchID *int64
	var batchConfirmedHost string
	err := db.QueryRow(ctx, `
		SELECT m.id, m.model, p.base_url, m.dimensions, m.max_input_tokens, m.input_limit_source, p.api_key, COALESCE(d.confirmed_host, ''),
		       m.query_prefix, m.document_prefix, m.provider_id, d.batch_model_id, COALESCE(d.batch_confirmed_host, '')
		  FROM llm_models m JOIN llm_providers p ON p.id = m.provider_id
		  LEFT JOIN llm_defaults d ON d.model_id = m.id AND d.purpose = 'embedding'
		 WHERE (m.id = $1 OR ($1 = 0 AND d.model_id IS NOT NULL))
		   AND m.capability = 'embedding' AND m.enabled AND p.enabled AND p.kind = 'openai'`, id).
		Scan(&cfg.ModelID, &cfg.Model, &baseURL, &cfg.RequestDimensions, &cfg.MaxInputTokens, &cfg.InputLimitSource, &sealed, &confirmedHost,
			&cfg.QueryPrefix, &cfg.DocumentPrefix, &providerID, &batchID, &batchConfirmedHost)
	if errors.Is(err, pgx.ErrNoRows) {
		return EmbeddingConfig{}, ErrNoModel
	}
	if err != nil {
		return EmbeddingConfig{}, fmt.Errorf("load embedding model: %w", err)
	}
	cfg.Host = hostOf(baseURL)
	if cfg.Host == "" || dimensions == nil && cfg.Host != confirmedHost {
		return EmbeddingConfig{}, ErrHostNotConfirmed
	}
	if dimensions != nil {
		cfg.RequestDimensions = *dimensions
	}
	if cfg.MaxInputTokens == 0 {
		cfg.MaxInputTokens = DefaultMaxInputTokens
	}
	key, err := s.openKey(sealed)
	if err != nil {
		return EmbeddingConfig{}, err
	}
	cfg.Embedder = NewOpenAIEmbedder(baseURL, cfg.Model, key, cfg.RequestDimensions)
	if dimensions == nil && batchID != nil {
		var batchURL, batchModel string
		var batchSealed []byte
		err := db.QueryRow(ctx, `
			SELECT p.base_url, p.api_key, m.model FROM llm_models m JOIN llm_providers p ON p.id = m.provider_id
			 WHERE m.id = $1 AND m.provider_id <> $2 AND m.capability = 'embedding'
			   AND m.enabled AND p.enabled AND p.kind = 'openai'`, *batchID, providerID).
			Scan(&batchURL, &batchSealed, &batchModel)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return EmbeddingConfig{}, fmt.Errorf("load batch embedding model: %w", err)
		}
		batchHost := hostOf(batchURL)
		if err == nil && ModelNameKey(batchModel) == ModelNameKey(cfg.Model) && batchHost != "" && batchHost == batchConfirmedHost {
			// The query model remains usable when only the optional batch key was lost.
			if batchKey, err := s.openKey(batchSealed); err == nil {
				cfg.BatchHost = batchHost
				cfg.BatchEmbedder = NewOpenAIEmbedder(batchURL, batchModel, batchKey, cfg.RequestDimensions)
			}
		}
	}
	return cfg, nil
}

// ModelNameKey treats Ollama's omitted latest tag as equivalent without conflating model origins.
func ModelNameKey(name string) string {
	return strings.TrimSuffix(strings.TrimSpace(name), ":latest")
}

// hostOf includes the scheme so switching to plaintext requires fresh confirmation. Default
// ports are omitted because spelling out the same endpoint must not require another confirmation.
func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func hostOf(baseURL string) string {
	u, err := url.Parse(baseURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	scheme, host, port := strings.ToLower(u.Scheme), strings.ToLower(u.Hostname()), u.Port()
	if !isASCII(host) {
		// Confirmation must compare the same ASCII host that browsers display for an IDN. ASCII
		// names are left as they are: the lookup profile refuses underscores, which Docker service
		// names (ollama_gpu) use and browsers accept.
		host, err = idna.Lookup.ToASCII(host)
		if err != nil || host == "" {
			return ""
		}
	}
	if scheme == "http" && port == "80" || scheme == "https" && port == "443" {
		port = ""
	}
	if port != "" {
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return scheme + "://" + host
}

// EmbeddingGuard reports, before an embedding default is set, whether vectors can be stored at all
// (the database may lack pgvector). The knowledge module provides it; nil allows everything.
type EmbeddingGuard func(ctx context.Context) error

// SetEmbeddingHooks connects the knowledge module: guard is asked before an embedding default is
// set, changed is called after it was set or cleared, so indexing starts without waiting.
func (s *Service) SetEmbeddingHooks(guard EmbeddingGuard, changed func()) {
	s.embeddingGuard, s.embeddingChanged = guard, changed
}

// probeTexts are embedded when an embedding default is set, to learn the dimensions and check the
// model answers; the knowledge base keeps their vectors as the fingerprint of a space.
var ProbeTexts = []string{
	"磁盘写满导致服务写入失败，需要清理日志并扩容。",
	"MySQL Too many connections: max_connections reached, kill idle sessions.",
	"Kubernetes 节点 NotReady，kubelet 无法上报心跳。",
	"Redis 内存使用率超过 maxmemory，触发淘汰策略。",
	"TLS 证书即将过期，使用 certbot renew 续期后 reload nginx。",
	"Kafka consumer lag keeps growing after a rebalance.",
	"order-api 下单接口响应时间升高，慢查询占满连接池。",
	"交换机端口 down 导致链路中断。",
}
