package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Reranker scores documents against a query; scores are aligned with documents, higher is more relevant.
type Reranker interface {
	Rerank(ctx context.Context, query string, documents []string) ([]float64, error)
}

type jinaReranker struct {
	baseURL, model, key string
}

func NewJinaReranker(baseURL, model, key string) Reranker {
	return &jinaReranker{baseURL: baseURL, model: model, key: key}
}

func (r *jinaReranker) Rerank(ctx context.Context, query string, documents []string) ([]float64, error) {
	if len(documents) == 0 {
		return []float64{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	body, err := json.Marshal(struct {
		Model     string   `json:"model"`
		Query     string   `json:"query"`
		Documents []string `json:"documents"`
		TopN      int      `json:"top_n"`
	}{r.model, query, documents, len(documents)})
	if err != nil {
		return nil, &EmbedError{Kind: EmbedRejected, Detail: "request could not be encoded"}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(r.baseURL, "/")+"/rerank", bytes.NewReader(body))
	if err != nil {
		return nil, &EmbedError{Kind: EmbedUnreachable, Detail: "invalid rerank endpoint"}
	}
	req.Header.Set("Content-Type", "application/json")
	if r.key != "" {
		req.Header.Set("Authorization", "Bearer "+r.key)
	}
	client := newHTTPClient()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return nil, embedFailure(ctx, err, EmbedUnreachable)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, embedFailure(ctx, err, EmbedMalformed)
	}
	tooLarge := len(raw) > maxResponseBytes
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		texts := append([]string{query}, documents...)
		return nil, embedHTTPFailure(resp, raw, tooLarge, r.key, texts...)
	}
	malformed := func(detail string) ([]float64, error) {
		return nil, &EmbedError{Kind: EmbedMalformed, Status: resp.StatusCode, Detail: detail}
	}
	if tooLarge {
		return malformed("response exceeded the size limit")
	}
	var answer struct {
		Results []struct {
			Index          *int     `json:"index"`
			RelevanceScore *float64 `json:"relevance_score"`
		} `json:"results"`
	}
	if json.Unmarshal(raw, &answer) != nil {
		return malformed("invalid JSON response")
	}
	if len(answer.Results) != len(documents) {
		return malformed("score count does not match document count")
	}
	scores := make([]float64, len(documents))
	seen := make([]bool, len(documents))
	for _, item := range answer.Results {
		if item.Index == nil || *item.Index < 0 || *item.Index >= len(scores) || seen[*item.Index] || item.RelevanceScore == nil {
			return malformed("invalid or repeated score index, or missing score")
		}
		seen[*item.Index] = true
		scores[*item.Index] = *item.RelevanceScore
	}
	return scores, nil
}

type RerankConfig struct {
	ModelID     int64
	Model, Host string
	Reranker    Reranker
}

// Rerank resolves the optional reranking default without sending any knowledge.
func (s *Service) Rerank(ctx context.Context) (RerankConfig, error) {
	var cfg RerankConfig
	var baseURL, confirmedHost string
	var sealed []byte
	err := s.pool.QueryRow(ctx, `
		SELECT m.id, m.model, p.base_url, p.api_key, d.confirmed_host
		  FROM llm_defaults d JOIN llm_models m ON m.id = d.model_id
		  JOIN llm_providers p ON p.id = m.provider_id
		 WHERE d.purpose = 'rerank' AND m.capability = 'rerank' AND m.enabled AND p.enabled AND p.kind = 'openai'`).
		Scan(&cfg.ModelID, &cfg.Model, &baseURL, &sealed, &confirmedHost)
	if errors.Is(err, pgx.ErrNoRows) {
		return RerankConfig{}, ErrNoModel
	}
	if err != nil {
		return RerankConfig{}, fmt.Errorf("load rerank model: %w", err)
	}
	cfg.Host = hostOf(baseURL)
	if cfg.Host != confirmedHost {
		return RerankConfig{}, ErrHostNotConfirmed
	}
	key, err := s.openKey(sealed)
	if err != nil {
		return RerankConfig{}, err
	}
	cfg.Reranker = NewJinaReranker(baseURL, cfg.Model, key)
	return cfg, nil
}
