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

type rerankView struct {
	ModelID       *int64 `json:"model_id"`
	Model         string `json:"model"`
	ModelName     string `json:"model_name"`
	ProviderID    int64  `json:"provider_id"`
	Provider      string `json:"provider"`
	Host          string `json:"host"`
	ConfirmedHost string `json:"confirmed_host"`
	NeedsConfirm  bool   `json:"needs_confirm"`
	Enabled       bool   `json:"enabled"`
}

func (s *Service) rerankSettings(ctx context.Context) (rerankView, error) {
	var view rerankView
	var baseURL string
	err := s.pool.QueryRow(ctx, `
		SELECT m.id, m.name, m.model, p.id, p.name, p.base_url, d.confirmed_host, m.enabled AND p.enabled
		  FROM llm_defaults d JOIN llm_models m ON m.id = d.model_id
		  JOIN llm_providers p ON p.id = m.provider_id WHERE d.purpose = 'rerank'`).
		Scan(&view.ModelID, &view.ModelName, &view.Model, &view.ProviderID, &view.Provider, &baseURL,
			&view.ConfirmedHost, &view.Enabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return rerankView{}, nil
	}
	if err != nil {
		return rerankView{}, fmt.Errorf("read rerank settings: %w", err)
	}
	view.Host = hostOf(baseURL)
	view.NeedsConfirm = view.Host == "" || view.Host != view.ConfirmedHost
	return view, nil
}

func (s *Service) getRerankHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	view, err := s.rerankSettings(r.Context())
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, view)
}

func (s *Service) setRerankHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	var body struct {
		ModelID     *int64 `json:"model_id"`
		ConfirmHost string `json:"confirm_host"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	if body.ModelID == nil {
		if s.failed(w, r, s.setRerank(r.Context(), user.Username, nil, "")) {
			return
		}
		s.getRerankHandler(w, r, user)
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
	case capability != CapabilityRerank:
		bad("model_not_rerank", "所选模型不是重排模型")
		return
	case kind != KindOpenAI:
		bad("rerank_kind", "重排模型只支持兼容 Jina / Cohere 的 /rerank 接口")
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
	key, err := s.openKey(sealed)
	if err != nil {
		httpapi.WriteErrorCode(w, http.StatusConflict, "llm.key_lost", keyLostMessage)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), testTimeout)
	defer cancel()
	_, err = NewJinaReranker(baseURL, model, key).Rerank(ctx, "磁盘写满导致服务写入失败", []string{ProbeTexts[0], ProbeTexts[1]})
	if err != nil {
		rerankProbeFailed(w, err)
		return
	}
	if s.failed(w, r, s.setRerank(r.Context(), user.Username, body.ModelID, host)) {
		return
	}
	s.getRerankHandler(w, r, user)
}

func rerankProbeFailed(w http.ResponseWriter, err error) {
	failure := &EmbedError{Kind: EmbedMalformed}
	if !errors.As(err, &failure) {
		failure = &EmbedError{Kind: EmbedTimeout}
	}
	message := "重排模型返回的数据格式不正确"
	switch failure.Kind {
	case EmbedUnreachable:
		message = "连不上重排模型服务，请检查地址和网络"
	case EmbedTimeout:
		message = "重排模型试算超时，请稍后重试"
	case EmbedServer:
		message = "重排模型服务出错，请稍后重试"
	case EmbedRateLimited:
		message = "重排模型服务限流，请稍后重试"
	case EmbedRejected:
		message = "重排模型服务拒绝了试算请求，请检查模型名和参数"
	}
	params := map[string]any{"reason": failure.Kind.String(), "status": failure.Status}
	if failure.Detail != "" {
		message += "：" + failure.Detail
		if failure.Status != 0 {
			params["detail"] = failure.Detail
		}
	}
	httpapi.WriteErrorParams(w, http.StatusBadGateway, "llm.rerank_probe_failed", message, params)
}
