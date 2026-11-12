package llm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

const (
	maxNameLength  = 100
	maxURLLength   = 2048
	maxModelLength = 200
	maxKeyLength   = 4096
)

// Register adds the model routes: everybody can read, only admins change.
func (s *Service) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/llm/models", "viewer", s.listModels)
	r.Handle("POST /api/v1/llm/models", "admin", s.createModelHandler)
	r.Handle("PUT /api/v1/llm/models/{id}", "admin", s.updateModelHandler)
	r.Handle("DELETE /api/v1/llm/models/{id}", "admin", s.deleteModelHandler)
	r.Handle("POST /api/v1/llm/models/{id}/test", "admin", s.testModel)
	r.Handle("PUT /api/v1/llm/defaults", "admin", s.setDefaultsHandler)
}

// listModels gives admins the whole configuration and everyone else only what choosing a model
// needs: id, name and whether it is enabled.
func (s *Service) listModels(w http.ResponseWriter, r *http.Request, user auth.User) {
	items, err := s.Models(r.Context())
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	defaults, err := s.defaults(r.Context())
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	out := map[string]any{"items": items, "total": len(items), "defaults": defaults}
	if !user.Can("admin") {
		brief := make([]struct {
			ID      int64  `json:"id"`
			Name    string `json:"name"`
			Enabled bool   `json:"enabled"`
		}, len(items))
		for i, item := range items {
			brief[i].ID = item.ID
			brief[i].Name = item.Name
			brief[i].Enabled = item.Enabled
		}
		out["items"] = brief
	}
	httpapi.WriteJSON(w, http.StatusOK, out)
}

type modelRequest struct {
	Name     string `json:"name"`
	Provider string `json:"provider"`
	BaseURL  string `json:"base_url"`
	Model    string `json:"model"`
	APIKey   string `json:"api_key"`
	ClearKey bool   `json:"clear_key"`
	Enabled  *bool  `json:"enabled"`
}

// input checks a request once, here; everything behind it trusts the result.
func (b modelRequest) input(w http.ResponseWriter) (modelInput, bool) {
	in := modelInput{
		Name: strings.TrimSpace(b.Name), Provider: b.Provider, BaseURL: strings.TrimSpace(b.BaseURL),
		ModelID: strings.TrimSpace(b.Model), APIKey: strings.TrimSpace(b.APIKey), ClearKey: b.ClearKey, Enabled: b.Enabled,
	}
	bad := func(code, message string) (modelInput, bool) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "llm."+code, message)
		return in, false
	}
	switch {
	case in.Name == "" || utf8.RuneCountInString(in.Name) > maxNameLength:
		return bad("name_invalid", fmt.Sprintf("名称不能为空，且不超过 %d 个字", maxNameLength))
	case in.Provider != ProviderAnthropic && in.Provider != ProviderOpenAI:
		return bad("provider_invalid", "提供方必须是 anthropic 或 openai（OpenAI 兼容）")
	case in.ModelID == "" || utf8.RuneCountInString(in.ModelID) > maxModelLength:
		return bad("model_invalid", fmt.Sprintf("请填写模型名，且不超过 %d 个字", maxModelLength))
	case in.Provider == ProviderOpenAI && in.BaseURL == "":
		return bad("base_url_required", "OpenAI 兼容的模型必须填写接口地址，例如 https://api.deepseek.com/v1")
	case len(in.APIKey) > maxKeyLength:
		return bad("key_too_long", "API 密钥过长")
	}
	if in.BaseURL != "" {
		u, err := url.Parse(in.BaseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len(in.BaseURL) > maxURLLength {
			return bad("base_url_invalid", "接口地址必须是 http 或 https 的完整地址")
		}
		if u.User != nil {
			return bad("base_url_credentials", "接口地址里不能带用户名或密码，请用 API 密钥")
		}
	}
	return in, true
}

func (s *Service) createModelHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	var body modelRequest
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	in, ok := body.input(w)
	if !ok {
		return
	}
	id, err := s.createModel(r.Context(), user.Username, in)
	if s.failed(w, r, err) {
		return
	}
	s.writeModel(w, r, http.StatusCreated, id)
}

func (s *Service) updateModelHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body modelRequest
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	in, ok := body.input(w)
	if !ok {
		return
	}
	if s.failed(w, r, s.updateModel(r.Context(), user.Username, id, in)) {
		return
	}
	s.writeModel(w, r, http.StatusOK, id)
}

func (s *Service) deleteModelHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if s.failed(w, r, s.deleteModel(r.Context(), user.Username, id)) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// testModel sends one tiny request and stores what came of it. A failed connection is a normal
// answer (200 with test_ok false); only a missing model or an internal error is not.
func (s *Service) testModel(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	client, _, err := s.load(r.Context(), id, true)
	var passed bool
	var detail string
	var reason Reason
	switch {
	case errors.Is(err, ErrNoModel):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "llm.not_found", "模型不存在")
		return
	case errors.Is(err, errKeyLost):
		detail, reason = "保存的密钥无法用当前主密钥解开，请重新填写 API 密钥", Reason{Code: "key_lost"}
	case err != nil:
		httpapi.Fail(s.log, w, r, err)
		return
	default:
		passed, detail, reason = s.probe(r.Context(), client)
	}
	if s.failed(w, r, s.recordTest(r.Context(), user.Username, id, passed, detail, reason)) {
		return
	}
	s.writeModel(w, r, http.StatusOK, id)
}

// probe asks the model for a one-word answer and says in Chinese how it went.
func (s *Service) probe(ctx context.Context, client Client) (bool, string, Reason) {
	ctx, cancel := context.WithTimeout(ctx, testTimeout)
	defer cancel()
	resp, err := client.Chat(ctx, Request{
		Messages:  []Message{{Role: RoleUser, Text: "请只回复 ok"}},
		MaxTokens: 16,
	}, nil)
	if err != nil {
		s.log.Info("model connection test failed", "error", err)
		reason, text := explain(err)
		return false, text, reason
	}
	if resp.Text == "" && len(resp.ToolCalls) == 0 {
		return false, "连接成功，但模型没有返回内容，请确认模型名是否正确", Reason{Code: "empty_reply"}
	}
	return true, "连接正常", Reason{Code: "ok"}
}

type defaultsRequest map[string]*int64

func (s *Service) setDefaultsHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	var body defaultsRequest
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	_, chatPresent := body[PurposeChat]
	_, investigationPresent := body[PurposeInvestigation]
	if len(body) != 2 || !chatPresent || !investigationPresent {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "llm.defaults_incomplete", "请同时给出 chat 和 investigation 两个用途，不指定的用 null")
		return
	}
	err := s.setDefaults(r.Context(), user.Username, body)
	switch {
	case errors.Is(err, errDisabled):
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "llm.model_disabled", "这个模型已停用，请先启用它再设为默认")
		return
	case errors.Is(err, errNotFound):
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "llm.default_model_not_found", "所选模型不存在")
		return
	case err != nil:
		httpapi.Fail(s.log, w, r, err)
		return
	}
	defaults, err := s.defaults(r.Context())
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"defaults": defaults})
}

// failed answers for err and reports whether there was one.
func (s *Service) failed(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, errNameTaken):
		httpapi.WriteErrorCode(w, http.StatusConflict, "llm.name_taken", "已有同名的模型，请换一个名称")
	case errors.Is(err, errNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "llm.not_found", "模型不存在")
	default:
		httpapi.Fail(s.log, w, r, err)
	}
	return true
}

func (s *Service) writeModel(w http.ResponseWriter, r *http.Request, status int, id int64) {
	items, err := s.models(r.Context(), s.pool, id)
	if err != nil || len(items) == 0 {
		httpapi.Fail(s.log, w, r, fmt.Errorf("reload model %d: %v", id, err))
		return
	}
	httpapi.WriteJSON(w, status, items[0])
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "llm.not_found", "模型不存在")
		return 0, false
	}
	return id, true
}
