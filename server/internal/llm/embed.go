package llm

// Embedding models: one OpenAI-compatible POST {base_url}/embeddings client, and the embedding
// default as the knowledge base reads it. Sending knowledge to an embedding service sends it out of
// the platform, so the default carries the host the admin confirmed sending it to (see Embedding).

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"
)

const (
	CapabilityChat      = "chat"
	CapabilityEmbedding = "embedding"

	// PurposeEmbedding is the default model the knowledge base embeds with.
	PurposeEmbedding = "embedding"

	// DefaultMaxInputTokens is assumed for an embedding model whose input limit is not known.
	DefaultMaxInputTokens = 8192
	// MaxEmbeddingDimensions is the largest vector the HNSW index takes (halfvec).
	MaxEmbeddingDimensions = 4000

	// maxEmbedResponseBytes bounds one /embeddings answer.
	maxEmbedResponseBytes = 64 << 20
)

// ErrEmbeddingNotConfirmed means an embedding default is set but its provider now points at a
// host other than the one the admin confirmed sending knowledge to.
var ErrEmbeddingNotConfirmed = errors.New("embedding host not confirmed")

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
	// TODO(codex): a short English message naming the kind, the status when there is one, and Detail.
	return fmt.Sprintf("embedding failed (%d): %s", e.Kind, e.Detail)
}

// Embedder computes vectors.
type Embedder interface {
	// Embed returns one vector per text, in the order of texts, as the service sent it (not
	// normalized), and the tokens the service counted (0 when it does not say). Any failure is an
	// *EmbedError, except ctx's own error when ctx ended first.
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

func newOpenAIEmbedder(baseURL, model, key string, dimensions int) Embedder {
	return &openAIEmbedder{baseURL: baseURL, model: model, key: key, dimensions: dimensions}
}

func (e *openAIEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, int, error) {
	// TODO(codex): implement as described on the type. Classify failures into *EmbedError:
	//   - no response (dial, DNS, TLS, connection refused/reset before an answer): EmbedUnreachable;
	//   - ctx deadline or client timeout: EmbedTimeout, unless ctx itself was cancelled (return ctx.Err());
	//   - status 429: EmbedRateLimited, RetryAfter from the Retry-After header (seconds or HTTP date), 0 if absent;
	//   - other 4xx (a redirect is refused by the client and lands here as its 3xx status too): EmbedRejected;
	//   - 5xx: EmbedServer;
	//   - 2xx with bad JSON, a vector count other than len(texts), an index out of range or repeated,
	//     vectors of differing length, or an empty vector: EmbedMalformed.
	// Detail from providerMessage(body, key) for error statuses. Read at most maxEmbedResponseBytes.
	panic("TODO")
}

// EmbeddingConfig is the embedding default, ready to use.
type EmbeddingConfig struct {
	ModelID int64
	Model   string // the name sent to the service
	// Host is the host of the provider's address, which is also the host the admin confirmed.
	Host string
	// RequestDimensions is sent as "dimensions" when not 0.
	RequestDimensions int
	MaxInputTokens    int // DefaultMaxInputTokens when the model's is not known
	Embedder          Embedder
}

// Embedding returns the embedding default. ErrNoModel when none is set or the model or its provider
// is disabled; ErrEmbeddingNotConfirmed when the provider's host is not the confirmed one;
// errKeyLost when the key cannot be opened. It sends nothing.
func (s *Service) Embedding(ctx context.Context) (EmbeddingConfig, error) {
	// TODO(codex): one query joining llm_defaults (purpose 'embedding'), llm_models (capability
	// 'embedding', enabled) and llm_providers (enabled, kind openai); compare hostOf(base_url) with
	// llm_defaults.confirmed_host; open the key; build newOpenAIEmbedder(base_url, model, key, dimensions).
	panic("TODO")
}

// hostOf is the host (with port when the address has one) of a provider address, as shown to the
// admin and compared with the confirmed host. The address was checked when saved.
func hostOf(baseURL string) string {
	u, err := url.Parse(baseURL)
	if err != nil {
		return ""
	}
	return u.Host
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
