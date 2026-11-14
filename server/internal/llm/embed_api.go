package llm

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

type embeddingView struct {
	ModelID            *int64 `json:"model_id"`
	Model              string `json:"model"`
	ModelName          string `json:"model_name"`
	ProviderID         int64  `json:"provider_id"`
	Provider           string `json:"provider"`
	Host               string `json:"host"`
	ConfirmedHost      string `json:"confirmed_host"`
	NeedsConfirm       bool   `json:"needs_confirm"`
	Enabled            bool   `json:"enabled"`
	Dimensions         int    `json:"dimensions"`
	MaxInputTokens     int    `json:"max_input_tokens"`
	QueryPrefix        string `json:"query_prefix"`
	DocumentPrefix     string `json:"document_prefix"`
	BatchModelID       *int64 `json:"batch_model_id"`
	BatchHost          string `json:"batch_host"`
	BatchConfirmedHost string `json:"batch_confirmed_host"`
	BatchNeedsConfirm  bool   `json:"batch_needs_confirm"`
}

func (s *Service) embeddingSettings(ctx context.Context) (embeddingView, error) {
	var view embeddingView
	var baseURL, batchURL string
	err := s.pool.QueryRow(ctx, `
		SELECT m.id, m.name, m.model, p.id, p.name, p.base_url, d.confirmed_host,
		       m.enabled AND p.enabled, m.dimensions, m.max_input_tokens, m.query_prefix, m.document_prefix,
		       d.batch_model_id, COALESCE(bp.base_url, ''), d.batch_confirmed_host
		  FROM llm_defaults d JOIN llm_models m ON m.id = d.model_id
		  JOIN llm_providers p ON p.id = m.provider_id
		  LEFT JOIN llm_models bm ON bm.id = d.batch_model_id
		  LEFT JOIN llm_providers bp ON bp.id = bm.provider_id WHERE d.purpose = 'embedding'`).
		Scan(&view.ModelID, &view.Model, &view.ModelName, &view.ProviderID, &view.Provider, &baseURL,
			&view.ConfirmedHost, &view.Enabled, &view.Dimensions, &view.MaxInputTokens, &view.QueryPrefix,
			&view.DocumentPrefix, &view.BatchModelID, &batchURL, &view.BatchConfirmedHost)
	if errors.Is(err, pgx.ErrNoRows) {
		return embeddingView{}, nil
	}
	if err != nil {
		return embeddingView{}, fmt.Errorf("read embedding settings: %w", err)
	}
	view.Host = hostOf(baseURL)
	view.NeedsConfirm = view.Host != view.ConfirmedHost
	view.BatchHost = hostOf(batchURL)
	view.BatchNeedsConfirm = view.BatchModelID != nil && view.BatchHost != view.BatchConfirmedHost
	return view, nil
}

func (s *Service) getEmbeddingHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	view, err := s.embeddingSettings(r.Context())
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, view)
}

type embeddingRequest struct {
	ModelID          *int64 `json:"model_id"`
	ConfirmHost      string `json:"confirm_host"`
	Dimensions       int    `json:"dimensions"`
	MaxInputTokens   int    `json:"max_input_tokens"`
	QueryPrefix      string `json:"query_prefix"`
	DocumentPrefix   string `json:"document_prefix"`
	BatchModelID     *int64 `json:"batch_model_id"`
	BatchConfirmHost string `json:"batch_confirm_host"`
}

func (s *Service) setEmbeddingHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	var body embeddingRequest
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	if body.ModelID == nil {
		if s.failed(w, r, s.setEmbedding(r.Context(), user.Username, body)) {
			return
		}
		s.getEmbeddingHandler(w, r, user)
		return
	}
	var capability, kind, baseURL, model string
	var enabled bool
	var providerID int64
	var sealed []byte
	err := s.pool.QueryRow(r.Context(), `
		SELECT m.capability, p.kind, p.base_url, m.model, m.enabled AND p.enabled, p.api_key, m.provider_id
		  FROM llm_models m JOIN llm_providers p ON p.id = m.provider_id WHERE m.id = $1`, *body.ModelID).
		Scan(&capability, &kind, &baseURL, &model, &enabled, &sealed, &providerID)
	bad := func(code, message string) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "llm."+code, message)
	}
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		bad("default_model_not_found", "所选模型不存在")
		return
	case err != nil:
		httpapi.Fail(s.log, w, r, err)
		return
	case capability != CapabilityEmbedding:
		bad("model_not_embedding", "所选模型不是向量模型")
		return
	case kind != KindOpenAI:
		bad("embedding_kind", "向量模型只支持 OpenAI 兼容的 /embeddings 接口")
		return
	case !enabled:
		bad("model_disabled", "这个模型或它的提供方已停用，请先启用再设为默认")
		return
	}
	host := hostOf(baseURL)
	if body.ConfirmHost != host {
		httpapi.WriteErrorParams(w, http.StatusBadRequest, "llm.embedding_confirm_host", "请确认知识内容会发送到 "+host, map[string]any{"host": host})
		return
	}
	if body.Dimensions < 0 || body.Dimensions > MaxEmbeddingDimensions || body.MaxInputTokens < 0 || body.MaxInputTokens > 1_000_000 ||
		utf8.RuneCountInString(body.QueryPrefix) > 200 || utf8.RuneCountInString(body.DocumentPrefix) > 200 {
		bad("embedding_invalid", "维度必须在 0 到 4000 之间，输入上限必须在 0 到 1000000 之间，查询和文档前缀各不超过 200 个字")
		return
	}
	var batchURL, batchKey string
	if body.BatchModelID != nil {
		var batchCapability, batchKind, batchModel string
		var batchProviderID int64
		var batchEnabled bool
		var batchSealed []byte
		err := s.pool.QueryRow(r.Context(), `
			SELECT m.capability, p.kind, p.base_url, m.model, m.enabled AND p.enabled, p.api_key, m.provider_id
			  FROM llm_models m JOIN llm_providers p ON p.id = m.provider_id WHERE m.id = $1`, *body.BatchModelID).
			Scan(&batchCapability, &batchKind, &batchURL, &batchModel, &batchEnabled, &batchSealed, &batchProviderID)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			bad("embedding_batch_model", "批量模型必须是另一个提供方下模型名相同的向量模型")
			return
		case err != nil:
			httpapi.Fail(s.log, w, r, err)
			return
		case batchCapability != CapabilityEmbedding || batchModel != model || batchProviderID == providerID:
			bad("embedding_batch_model", "批量模型必须是另一个提供方下模型名相同的向量模型")
			return
		case batchKind != KindOpenAI:
			bad("embedding_kind", "向量模型只支持 OpenAI 兼容的 /embeddings 接口")
			return
		case !batchEnabled:
			bad("model_disabled", "这个模型或它的提供方已停用，请先启用再设为默认")
			return
		}
		batchHost := hostOf(batchURL)
		if body.BatchConfirmHost != batchHost {
			httpapi.WriteErrorParams(w, http.StatusBadRequest, "llm.embedding_confirm_host", "请确认知识内容会发送到 "+batchHost, map[string]any{"host": batchHost})
			return
		}
		batchKey, err = s.openKey(batchSealed)
		if err != nil {
			httpapi.Fail(s.log, w, r, err)
			return
		}
	} else {
		body.BatchConfirmHost = ""
	}
	if s.embeddingGuard != nil {
		if err := s.embeddingGuard(r.Context()); err != nil {
			httpapi.WriteErrorCode(w, http.StatusConflict, "llm.embedding_unavailable", err.Error())
			return
		}
	}
	key, err := s.openKey(sealed)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	probes := ProbeTexts[:1]
	if body.BatchModelID != nil {
		probes = ProbeTexts
	}
	embedder := NewOpenAIEmbedder(baseURL, model, key, body.Dimensions)
	vectors, _, err := embedder.Embed(ctx, probes)
	if err != nil {
		embeddingProbeFailed(w, err)
		return
	}
	detected := len(vectors[0])
	if detected > MaxEmbeddingDimensions {
		httpapi.WriteErrorParams(w, http.StatusBadRequest, "llm.embedding_too_large", "模型返回的向量超过 4000 维，请填写较小的维度", map[string]any{"dimensions": detected})
		return
	}
	if body.Dimensions != 0 && detected != body.Dimensions {
		httpapi.WriteErrorParams(w, http.StatusBadRequest, "llm.embedding_dimensions_ignored", "模型返回的维度与要求不同，请确认服务支持缩短维度", map[string]any{"requested": body.Dimensions, "got": detected})
		return
	}
	var batchEmbedder Embedder
	if body.BatchModelID != nil {
		batchEmbedder = NewOpenAIEmbedder(batchURL, model, batchKey, body.Dimensions)
		batchVectors, _, err := batchEmbedder.Embed(ctx, probes)
		if err != nil {
			embeddingProbeFailed(w, err)
			return
		}
		minCosine := 1.0
		for i := range vectors {
			minCosine = math.Min(minCosine, embeddingCosine(vectors[i], batchVectors[i]))
		}
		if minCosine < SameModelMinCosine {
			httpapi.WriteErrorParams(w, http.StatusBadRequest, "llm.embedding_batch_mismatch", "批量服务与查询服务返回的向量不一致，请确认模型及参数相同", map[string]any{"min_cosine": minCosine})
			return
		}
	}
	limit := body.MaxInputTokens
	if limit == 0 {
		limit = DefaultMaxInputTokens
	}
	maxInputTokens, measured, err := embeddingInputLimit(ctx, embedder, limit)
	if err != nil {
		embeddingProbeFailed(w, err)
		return
	}
	body.MaxInputTokens = maxInputTokens
	if batchEmbedder != nil {
		batchLimit, batchMeasured, err := embeddingInputLimit(ctx, batchEmbedder, limit)
		if err != nil {
			embeddingProbeFailed(w, err)
			return
		}
		body.MaxInputTokens = min(body.MaxInputTokens, batchLimit)
		measured = min(measured, batchMeasured)
	}
	if body.MaxInputTokens < MinEmbeddingInputTokens {
		httpapi.WriteErrorParams(w, http.StatusBadRequest, "llm.embedding_input_too_small",
			fmt.Sprintf("这个服务实际只接受 %d 个 token，知识片段连同标题最长约 %d 个；请调大服务的上下文长度（Ollama：设置 OLLAMA_CONTEXT_LENGTH 或模型的 num_ctx）", body.MaxInputTokens, MinEmbeddingInputTokens),
			map[string]any{"measured": body.MaxInputTokens, "required": MinEmbeddingInputTokens})
		return
	}
	if s.failed(w, r, s.setEmbedding(r.Context(), user.Username, body)) {
		return
	}
	view, err := s.embeddingSettings(r.Context())
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, struct {
		embeddingView
		DetectedDimensions  int `json:"detected_dimensions"`
		MeasuredInputTokens int `json:"measured_input_tokens"`
	}{view, detected, measured})
}

// embeddingInputLimit compares two long requests because a successful answer can still silently
// truncate its input. The fixed texts are repeated to about 3000 and 6000 estimated tokens.
func embeddingInputLimit(ctx context.Context, embedder Embedder, fallback int) (limit, measured int, err error) {
	text := strings.Join(ProbeTexts, "\n") + "\n"
	var counts [2]int
	for i := range counts {
		_, counts[i], err = embedder.Embed(ctx, []string{strings.Repeat(text, 20*(i+1))})
		if err != nil {
			return 0, 0, err
		}
	}
	if counts[0] <= 0 || counts[1] <= 0 {
		return fallback, 0, nil
	}
	if counts[0] == counts[1] {
		// Two special tokens belong to the request, not to the chunk's input allowance.
		limit = max(0, counts[0]-2)
		return limit, limit, nil
	}
	if counts[1] > counts[0] {
		// Growth establishes a measured lower bound, not the service's maximum capacity.
		return fallback, max(0, counts[1]-2), nil
	}
	return fallback, 0, nil
}

func embeddingCosine(a, b []float32) float64 {
	if len(a) != len(b) {
		return 0
	}
	var dot, normA, normB float64
	for i, value := range a {
		x, y := float64(value), float64(b[i])
		dot += x * y
		normA += x * x
		normB += y * y
	}
	if normA == 0 || normB == 0 {
		return 0
	}
	return dot / math.Sqrt(normA*normB)
}

func embeddingProbeFailed(w http.ResponseWriter, err error) {
	failure := &EmbedError{Kind: EmbedMalformed}
	if !errors.As(err, &failure) {
		failure = &EmbedError{Kind: EmbedTimeout}
	}
	message := "向量模型返回的数据格式不正确"
	switch failure.Kind {
	case EmbedUnreachable:
		message = "连不上向量模型服务，请检查地址和网络"
	case EmbedTimeout:
		message = "向量模型试算超时，请稍后重试"
	case EmbedServer:
		message = "向量模型服务出错，请稍后重试"
	case EmbedRateLimited:
		message = "向量模型服务限流，请稍后重试"
	case EmbedRejected:
		message = "向量模型服务拒绝了试算请求，请检查模型名和参数"
	}
	if failure.Detail != "" {
		message += "：" + failure.Detail
	}
	httpapi.WriteErrorParams(w, http.StatusBadGateway, "llm.embedding_probe_failed", message,
		map[string]any{"reason": failure.Kind.String(), "status": failure.Status})
}
