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

const keyLostMessage = "保存的密钥无法用当前主密钥解开，请重新填写 API 密钥"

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
	InputLimitSource   string `json:"input_limit_source"`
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
		       m.enabled AND p.enabled, m.dimensions, m.max_input_tokens, m.input_limit_source, m.query_prefix, m.document_prefix,
		       d.batch_model_id, COALESCE(bp.base_url, ''), d.batch_confirmed_host
		  FROM llm_defaults d JOIN llm_models m ON m.id = d.model_id
		  JOIN llm_providers p ON p.id = m.provider_id
		  LEFT JOIN llm_models bm ON bm.id = d.batch_model_id
		  LEFT JOIN llm_providers bp ON bp.id = bm.provider_id WHERE d.purpose = 'embedding'`).
		Scan(&view.ModelID, &view.ModelName, &view.Model, &view.ProviderID, &view.Provider, &baseURL,
			&view.ConfirmedHost, &view.Enabled, &view.Dimensions, &view.MaxInputTokens, &view.InputLimitSource, &view.QueryPrefix,
			&view.DocumentPrefix, &view.BatchModelID, &batchURL, &view.BatchConfirmedHost)
	if errors.Is(err, pgx.ErrNoRows) {
		return embeddingView{}, nil
	}
	if err != nil {
		return embeddingView{}, fmt.Errorf("read embedding settings: %w", err)
	}
	view.Host = hostOf(baseURL)
	view.NeedsConfirm = view.Host == "" || view.Host != view.ConfirmedHost
	view.BatchHost = hostOf(batchURL)
	view.BatchNeedsConfirm = view.BatchModelID != nil && (view.BatchHost == "" || view.BatchHost != view.BatchConfirmedHost)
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
	inputLimitSource string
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
	if host == "" {
		bad("base_url_invalid", "接口地址必须是 http 或 https 的完整地址")
		return
	}
	if body.ConfirmHost != host {
		httpapi.WriteErrorParams(w, http.StatusBadRequest, "llm.embedding_confirm_host", "请确认知识内容会发送到 "+host, map[string]any{"host": host})
		return
	}
	if body.Dimensions < 0 || body.Dimensions > MaxEmbeddingDimensions || body.MaxInputTokens < 0 || body.MaxInputTokens > 1_000_000 ||
		utf8.RuneCountInString(body.QueryPrefix) > 200 || utf8.RuneCountInString(body.DocumentPrefix) > 200 {
		bad("embedding_invalid", "维度必须在 0 到 4000 之间，输入上限必须在 0 到 1000000 之间，查询和文档前缀各不超过 200 个字")
		return
	}
	var batchURL, batchKey, batchModel string
	if body.BatchModelID != nil {
		var batchCapability, batchKind string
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
		case batchCapability != CapabilityEmbedding || ModelNameKey(batchModel) != ModelNameKey(model) || batchProviderID == providerID:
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
		if batchHost == "" {
			bad("base_url_invalid", "接口地址必须是 http 或 https 的完整地址")
			return
		}
		if body.BatchConfirmHost != batchHost {
			httpapi.WriteErrorParams(w, http.StatusBadRequest, "llm.embedding_confirm_host", "请确认知识内容会发送到 "+batchHost, map[string]any{"host": batchHost})
			return
		}
		batchKey, err = s.openKey(batchSealed)
		if err != nil {
			httpapi.WriteErrorCode(w, http.StatusConflict, "llm.key_lost", keyLostMessage)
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
		httpapi.WriteErrorCode(w, http.StatusConflict, "llm.key_lost", keyLostMessage)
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
		probeFailed(w, err, "向量模型", "llm.embedding_probe_failed")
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
		batchEmbedder = NewOpenAIEmbedder(batchURL, batchModel, batchKey, body.Dimensions)
		batchVectors, _, err := batchEmbedder.Embed(ctx, probes)
		if err != nil {
			probeFailed(w, err, "向量模型", "llm.embedding_probe_failed")
			return
		}
		minCosine := 1.0
		for i := range vectors {
			minCosine = math.Min(minCosine, embeddingCosine(vectors[i], batchVectors[i]))
		}
		if minCosine < SameModelMinCosine {
			httpapi.WriteErrorParams(w, http.StatusBadRequest, "llm.embedding_batch_mismatch", "批量服务与查询服务返回的向量不一致，请确认模型、参数和量化相同（Q8 与 F16 视为相同，Q4 及以下不同）", map[string]any{"min_cosine": minCosine})
			return
		}
	}
	limit := body.MaxInputTokens
	if limit == 0 {
		limit = DefaultMaxInputTokens
	}
	maxInputTokens, measured, source, err := embeddingInputLimit(ctx, embedder, limit)
	if err != nil {
		probeFailed(w, err, "向量模型", "llm.embedding_probe_failed")
		return
	}
	body.MaxInputTokens = maxInputTokens
	modelTooSmall := maxInputTokens <= 600 && source == "measured"
	if batchEmbedder != nil {
		batchLimit, batchMeasured, batchSource, err := embeddingInputLimit(ctx, batchEmbedder, limit)
		if err != nil {
			probeFailed(w, err, "向量模型", "llm.embedding_probe_failed")
			return
		}
		if batchLimit < body.MaxInputTokens {
			modelTooSmall = batchLimit <= 600 && batchSource == "measured"
		} else if batchLimit == body.MaxInputTokens {
			modelTooSmall = modelTooSmall || batchLimit <= 600 && batchSource == "measured"
		}
		if source == "assumed" || batchSource == "assumed" {
			source = "assumed"
		} else if batchLimit < body.MaxInputTokens || batchLimit == body.MaxInputTokens && batchSource == "measured" {
			source = batchSource
		}
		body.MaxInputTokens = min(body.MaxInputTokens, batchLimit)
		measured = min(measured, batchMeasured)
	}
	if body.MaxInputTokens < MinEmbeddingInputTokens {
		kind := "service"
		message := fmt.Sprintf("当前输入上限为 %d 个 token，知识片段连同标题最长约 %d 个；请调大服务的上下文长度（Ollama：设置 OLLAMA_CONTEXT_LENGTH 或模型的 num_ctx；llama.cpp：-c）", body.MaxInputTokens, MinEmbeddingInputTokens)
		params := map[string]any{"measured": body.MaxInputTokens, "required": MinEmbeddingInputTokens}
		if body.MaxInputTokens == 0 {
			// Rejection bounds the probes, not the unknown capacity of the service.
			const rejectedAbove = 14 * 140
			params = map[string]any{"rejected_above": rejectedAbove, "required": MinEmbeddingInputTokens}
			message = fmt.Sprintf("服务拒绝了约 %d token 及以上的输入，无法确认它能完整接收约 %d token 的知识片段；请调大服务的上下文长度（Ollama：设置 OLLAMA_CONTEXT_LENGTH 或模型的 num_ctx；llama.cpp：-c）", rejectedAbove, MinEmbeddingInputTokens)
		} else if modelTooSmall {
			kind = "model"
			message = fmt.Sprintf("这个模型的输入上限约为 %d 个 token，装不下一个约 %d token 的知识片段；请换用支持更长输入的模型", body.MaxInputTokens, MinEmbeddingInputTokens)
		}
		params["kind"] = kind
		httpapi.WriteErrorParams(w, http.StatusBadRequest, "llm.embedding_input_too_small",
			message, params)
		return
	}
	body.inputLimitSource = source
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

// embeddingInputLimit tries shorter texts after HTTP rejection because a service that rejects
// oversized inputs can still hold whole chunks. Equal usage on accepted lengths reveals truncation.
func embeddingInputLimit(ctx context.Context, embedder Embedder, fallback int) (limit, measured int, source string, err error) {
	text := strings.Join(ProbeTexts, "\n") + "\n"
	firstUsage := 0
	longerRejected := false
	// Repeating the fixed ~140-token block makes the 6000/4000/3000/1960-token probes comparable.
	// The shortest just clears the 1800-token floor, so a service run with a 2048 context
	// (llama.cpp -c 2048) is measured rather than refused.
	for _, repetitions := range []int{43, 29, 22, 14} {
		var usage int
		_, usage, err = embedder.Embed(ctx, []string{strings.Repeat(text, repetitions)})
		if err != nil {
			var failure *EmbedError
			if errors.As(err, &failure) && failure.Status >= 400 && failure.Status < 600 {
				longerRejected = longerRejected || firstUsage == 0
				continue
			}
			return 0, 0, "", err
		}
		if usage <= 0 {
			return fallback, 0, "assumed", nil
		}
		if firstUsage == 0 {
			firstUsage = usage
			// Two special tokens belong to the request, not to the chunk's input allowance.
			limit = max(0, usage-2)
			measured, source = limit, "lower_bound"
			if longerRejected {
				return limit, measured, source, nil
			}
			continue
		}
		if usage == firstUsage {
			source = "measured"
		}
		return limit, measured, source, nil
	}
	// No accepted length leaves the capacity unknown; zero makes the caller reject that setup.
	return limit, measured, source, nil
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

// probeFailed answers 502 for a probe of the model noun names ("向量模型", "重排模型") that failed, under code.
func probeFailed(w http.ResponseWriter, err error, noun, code string) {
	failure := &EmbedError{Kind: EmbedMalformed}
	if !errors.As(err, &failure) {
		failure = &EmbedError{Kind: EmbedTimeout}
	}
	message := noun + "返回的数据格式不正确"
	switch failure.Kind {
	case EmbedUnreachable:
		message = "连接" + noun + "服务异常，请检查地址和网络"
	case EmbedTimeout:
		message = noun + "试算超时，请稍后重试"
	case EmbedServer:
		message = noun + "服务出错，请稍后重试"
	case EmbedRateLimited:
		message = noun + "服务限流，请稍后重试"
	case EmbedRejected:
		message = noun + "服务拒绝了试算请求，请检查模型名和参数"
	}
	params := map[string]any{"reason": failure.Kind.String(), "status": failure.Status}
	if failure.Detail != "" {
		message += "：" + failure.Detail
		if failure.Status != 0 {
			params["detail"] = failure.Detail
		}
	}
	httpapi.WriteErrorParams(w, http.StatusBadGateway, code, message, params)
}
