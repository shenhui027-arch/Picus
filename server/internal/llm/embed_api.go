package llm

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

type embeddingView struct {
	ModelID        *int64 `json:"model_id"`
	Model          string `json:"model"`
	ModelName      string `json:"model_name"`
	ProviderID     int64  `json:"provider_id"`
	Provider       string `json:"provider"`
	Host           string `json:"host"`
	ConfirmedHost  string `json:"confirmed_host"`
	NeedsConfirm   bool   `json:"needs_confirm"`
	Enabled        bool   `json:"enabled"`
	Dimensions     int    `json:"dimensions"`
	MaxInputTokens int    `json:"max_input_tokens"`
}

func (s *Service) embeddingSettings(ctx context.Context) (embeddingView, error) {
	var view embeddingView
	var baseURL string
	err := s.pool.QueryRow(ctx, `
		SELECT m.id, m.name, m.model, p.id, p.name, p.base_url, d.confirmed_host,
		       m.enabled AND p.enabled, m.dimensions, m.max_input_tokens
		  FROM llm_defaults d JOIN llm_models m ON m.id = d.model_id
		  JOIN llm_providers p ON p.id = m.provider_id WHERE d.purpose = 'embedding'`).
		Scan(&view.ModelID, &view.Model, &view.ModelName, &view.ProviderID, &view.Provider, &baseURL,
			&view.ConfirmedHost, &view.Enabled, &view.Dimensions, &view.MaxInputTokens)
	if errors.Is(err, pgx.ErrNoRows) {
		return embeddingView{}, nil
	}
	if err != nil {
		return embeddingView{}, fmt.Errorf("read embedding settings: %w", err)
	}
	view.Host = hostOf(baseURL)
	view.NeedsConfirm = view.Host != view.ConfirmedHost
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

func (s *Service) setEmbeddingHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	var body struct {
		ModelID        *int64 `json:"model_id"`
		ConfirmHost    string `json:"confirm_host"`
		Dimensions     int    `json:"dimensions"`
		MaxInputTokens int    `json:"max_input_tokens"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	if body.ModelID == nil {
		if s.failed(w, r, s.setEmbedding(r.Context(), user.Username, nil, "", 0, 0)) {
			return
		}
		s.getEmbeddingHandler(w, r, user)
		return
	}
	var capability, kind, baseURL, model string
	var enabled bool
	var sealed []byte
	err := s.pool.QueryRow(r.Context(), `
		SELECT m.capability, p.kind, p.base_url, m.model, m.enabled AND p.enabled, p.api_key
		  FROM llm_models m JOIN llm_providers p ON p.id = m.provider_id WHERE m.id = $1`, *body.ModelID).
		Scan(&capability, &kind, &baseURL, &model, &enabled, &sealed)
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
	if body.Dimensions < 0 || body.Dimensions > MaxEmbeddingDimensions || body.MaxInputTokens < 0 || body.MaxInputTokens > 1_000_000 {
		bad("embedding_invalid", "维度必须在 0 到 4000 之间，输入上限必须在 0 到 1000000 之间")
		return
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
	ctx, cancel := context.WithTimeout(r.Context(), testTimeout)
	defer cancel()
	vectors, _, err := NewOpenAIEmbedder(baseURL, model, key, body.Dimensions).Embed(ctx, ProbeTexts[:1])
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
	if s.failed(w, r, s.setEmbedding(r.Context(), user.Username, body.ModelID, host, body.Dimensions, body.MaxInputTokens)) {
		return
	}
	view, err := s.embeddingSettings(r.Context())
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, struct {
		embeddingView
		DetectedDimensions int `json:"detected_dimensions"`
	}{view, detected})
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
