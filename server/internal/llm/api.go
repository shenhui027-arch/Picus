package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/llm/catalog"
)

const (
	maxNameLength  = 100
	maxURLLength   = 2048
	maxModelLength = 200
	maxKeyLength   = 4096
	maxContext     = 100_000_000 // tokens; far past any real window, only a guard against typos
	probeTokens    = 1024        // the connection test's answer cap: room to think briefly and say ok
	maxBatch       = 200
)

// Register adds the routes: everybody can read what choosing a model needs, only admins change.
func (s *Service) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/llm/presets", "viewer", s.listPresets)
	r.Handle("GET /api/v1/llm/models", "viewer", s.listChoices)
	r.Handle("GET /api/v1/llm/usage", "viewer", s.getUsageHandler)
	r.Handle("GET /api/v1/llm/usage/dashboard", "viewer", s.getUsageDashboardHandler)
	r.Handle("GET /api/v1/llm/usage/heatmap", "viewer", s.getUsageHeatmapHandler)
	r.Handle("GET /api/v1/llm/usage/runs", "viewer", s.getUsageRunsHandler)
	r.Handle("GET /api/v1/llm/providers", "admin", s.listProviders)
	r.Handle("GET /api/v1/llm/known-model", "admin", s.knownModel)
	r.Handle("POST /api/v1/llm/providers", "admin", s.createProviderHandler)
	r.Handle("PUT /api/v1/llm/providers/{id}", "admin", s.updateProviderHandler)
	r.Handle("DELETE /api/v1/llm/providers/{id}", "admin", s.deleteProviderHandler)
	r.Handle("POST /api/v1/llm/providers/{id}/test", "admin", s.testProvider)
	r.Handle("POST /api/v1/llm/providers/{id}/discover", "admin", s.discover)
	r.Handle("POST /api/v1/llm/providers/{id}/models", "admin", s.createModelsHandler)
	r.Handle("PUT /api/v1/llm/models/{id}", "admin", s.updateModelHandler)
	r.Handle("DELETE /api/v1/llm/models/{id}", "admin", s.deleteModelHandler)
	r.Handle("PUT /api/v1/llm/defaults", "admin", s.setDefaultsHandler)
	r.Handle("GET /api/v1/llm/embedding", "admin", s.getEmbeddingHandler)
	r.Handle("PUT /api/v1/llm/embedding", "admin", s.setEmbeddingHandler)
	r.Handle("GET /api/v1/llm/rerank", "admin", s.getRerankHandler)
	r.Handle("PUT /api/v1/llm/rerank", "admin", s.setRerankHandler)
}

func (s *Service) listPresets(w http.ResponseWriter, r *http.Request, user auth.User) {
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": Presets, "total": len(Presets)})
}

// listChoices is what the chat box needs to offer a model: the usable ones, no address, no key.
func (s *Service) listChoices(w http.ResponseWriter, r *http.Request, user auth.User) {
	models, err := s.Models(r.Context())
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	providers, err := s.endpoints(r.Context())
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	type choice struct {
		ID            int64  `json:"id"`
		Name          string `json:"name"`
		Enabled       bool   `json:"enabled"`
		ContextWindow int    `json:"context_window"`
		Reasoning     bool   `json:"reasoning"`
		Provider      string `json:"provider"`
		// The efforts offered for the model, and the one it uses by default ("" when not stated).
		ReasoningLevels  []string `json:"reasoning_levels"`
		ReasoningDefault string   `json:"reasoning_default"`
	}
	items := []choice{}
	for _, m := range models {
		e := providers[m.ProviderID]
		if m.Enabled && e.enabled && m.Capability == CapabilityChat {
			levels, def := []string{}, ""
			if m.Reasoning {
				p := catalog.Resolve(e.kind, e.baseURL, m.ModelID, overridesOf(m))
				levels, def = offeredLevels(p), string(p.Thinking.Default)
			}
			items = append(items, choice{m.ID, m.Name, m.Enabled, m.ContextWindow, m.Reasoning, m.Provider, levels, def})
		}
	}
	defaults, err := s.defaults(r.Context())
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items), "defaults": defaults})
}

func (s *Service) listProviders(w http.ResponseWriter, r *http.Request, user auth.User) {
	items, err := s.providers(r.Context(), 0)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	defaults, err := s.defaults(r.Context())
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items), "defaults": defaults})
}

type providerRequest struct {
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	BaseURL  string `json:"base_url"`
	APIKey   string `json:"api_key"`
	ClearKey bool   `json:"clear_key"`
	Enabled  *bool  `json:"enabled"`
}

// input checks a request once, here; everything behind it trusts the result.
func (b providerRequest) input(w http.ResponseWriter) (providerInput, bool) {
	in := providerInput{
		Kind: b.Kind, Name: strings.TrimSpace(b.Name), BaseURL: strings.TrimSpace(b.BaseURL),
		APIKey: strings.TrimSpace(b.APIKey), ClearKey: b.ClearKey, Enabled: b.Enabled,
	}
	bad := func(code, message string) (providerInput, bool) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "llm."+code, message)
		return in, false
	}
	switch {
	case in.Name == "" || utf8.RuneCountInString(in.Name) > maxNameLength:
		return bad("name_invalid", fmt.Sprintf("名称不能为空，且不超过 %d 个字", maxNameLength))
	case in.Kind != KindAnthropic && in.Kind != KindOpenAI:
		return bad("kind_invalid", "类型必须是 anthropic 或 openai（OpenAI 兼容）")
	case in.Kind == KindOpenAI && in.BaseURL == "":
		return bad("base_url_required", "OpenAI 兼容的服务必须填写接口地址，例如 https://api.deepseek.com/v1")
	case len(in.APIKey) > maxKeyLength:
		return bad("key_too_long", "API 密钥过长")
	}
	if in.BaseURL != "" {
		u, err := url.Parse(in.BaseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || hostOf(in.BaseURL) == "" || len(in.BaseURL) > maxURLLength {
			return bad("base_url_invalid", "接口地址必须是 http 或 https 的完整地址")
		}
		if u.User != nil {
			return bad("base_url_credentials", "接口地址里不能带用户名或密码，请用 API 密钥")
		}
	}
	return in, true
}

func (s *Service) createProviderHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	var body providerRequest
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	in, ok := body.input(w)
	if !ok {
		return
	}
	id, err := s.createProvider(r.Context(), user.Username, in)
	if s.failed(w, r, err) {
		return
	}
	s.writeProvider(w, r, http.StatusCreated, id)
}

func (s *Service) updateProviderHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body providerRequest
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	in, ok := body.input(w)
	if !ok {
		return
	}
	if s.failed(w, r, s.updateProvider(r.Context(), user.Username, id, in)) {
		return
	}
	s.writeProvider(w, r, http.StatusOK, id)
}

func (s *Service) deleteProviderHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if s.failed(w, r, s.deleteProvider(r.Context(), user.Username, id)) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// testProvider checks that the provider can be reached with its key and stores what came of it. It
// calls the first enabled model with a tiny request; a provider without one is checked by fetching
// its model list. A failed connection is a normal answer (200 with test_ok false); only a missing
// provider or an internal error is not.
func (s *Service) testProvider(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	conn, err := s.connect(r.Context(), id)
	var passed bool
	var detail string
	var reason Reason
	switch {
	case errors.Is(err, ErrKeyLost):
		detail, reason = "保存的密钥无法用当前主密钥解开，请重新填写 API 密钥", Reason{Code: "key_lost"}
	case err != nil:
		s.failed(w, r, err)
		return
	case conn.model != "":
		// The catalog's profile without the administrator's values: the test checks the service
		// and the key, and a wrong window or cap set by hand must not make it fail.
		profile := catalog.Resolve(conn.kind, conn.baseURL, conn.model, catalog.Overrides{})
		passed, detail, reason = s.probe(r.Context(), newClient(conn.kind, conn.baseURL, conn.model, conn.key, profile, s.log))
	default:
		passed, detail, reason = s.probeList(r.Context(), conn)
	}
	if s.failed(w, r, s.recordTest(r.Context(), user.Username, id, passed, detail, reason)) {
		return
	}
	s.writeProvider(w, r, http.StatusOK, id)
}

// probe asks the model for a one-word answer and says in Chinese how it went. A model that thinks
// first may spend a small cap on thinking alone: the cap leaves it room, and an answer of thinking
// only still shows the model is there.
func (s *Service) probe(ctx context.Context, client Client) (bool, string, Reason) {
	ctx, cancel := context.WithTimeout(ctx, testTimeout)
	defer cancel()
	resp, err := client.Chat(ctx, Request{
		Messages:  []Message{{Role: RoleUser, Text: "请只回复 ok"}},
		MaxTokens: probeTokens,
	}, nil)
	if err != nil {
		s.log.Info("model connection test failed", "error", err)
		reason, text := Explain(err)
		return false, text, reason
	}
	if resp.Text == "" && len(resp.ToolCalls) == 0 && resp.Reasoning == nil {
		return false, "连接成功，但模型没有返回内容，请确认模型名是否正确", Reason{Code: "empty_reply"}
	}
	return true, "连接正常", Reason{Code: "ok"}
}

func (s *Service) probeList(ctx context.Context, conn connection) (bool, string, Reason) {
	ctx, cancel := context.WithTimeout(ctx, testTimeout)
	defer cancel()
	if _, err := listModels(ctx, conn.kind, conn.baseURL, conn.key); err != nil {
		s.log.Info("model list test failed", "error", err)
		reason, text := Explain(err)
		return false, text, reason
	}
	return true, "连接正常", Reason{Code: "ok"}
}

// discover asks the provider which models it serves and marks the ones already added. Nothing is saved.
func (s *Service) discover(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	conn, err := s.connect(r.Context(), id)
	switch {
	case errors.Is(err, ErrKeyLost):
		discoverFailed(w, Reason{Code: "key_lost"}, "保存的密钥无法用当前主密钥解开，请重新填写 API 密钥")
		return
	case err != nil:
		s.failed(w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), testTimeout)
	defer cancel()
	found, err := listModels(ctx, conn.kind, conn.baseURL, conn.key)
	if err != nil {
		s.log.Info("model list failed", "error", err)
		reason, text := Explain(err)
		discoverFailed(w, reason, text)
		return
	}
	type item struct {
		Model               string `json:"model"`
		Known               bool   `json:"known"` // already added
		ContextWindow       int    `json:"context_window"`
		Reasoning           bool   `json:"reasoning"`
		Described           bool   `json:"described"` // false: context window and reasoning are not known
		MaxOutput           int    `json:"max_output"`
		SuggestedCapability string `json:"suggested_capability"`
	}
	items := make([]item, len(found))
	for i, m := range found {
		capability := CapabilityChat
		name := strings.ToLower(m.Model)
		if strings.Contains(name, "rerank") {
			capability = CapabilityRerank
		} else {
			for _, hint := range []string{"embed", "bge", "e5", "gte", "m3e", "text2vec", "nomic"} {
				if strings.Contains(name, hint) {
					capability = CapabilityEmbedding
					break
				}
			}
		}
		items[i] = item{m.Model, conn.added[m.Model], m.ContextWindow, m.Reasoning, m.Described, m.MaxOutput, capability}
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

// discoverFailed answers that the model list could not be fetched; params carry the reason's code
// (as "reason") and its values, so the console words it like a connection test.
func discoverFailed(w http.ResponseWriter, reason Reason, text string) {
	params := map[string]any{"reason": reason.Code}
	for k, v := range reason.Params {
		params[k] = v
	}
	httpapi.WriteErrorParams(w, http.StatusBadGateway, "llm.discover_failed", "拉取模型列表失败："+text, params)
}

// knownModel answers what the model catalog says of ?model=, for a model typed by hand: the console
// shows it before the model is added. described false means the catalog has nothing. ?kind= and
// ?base_url= (optional) name the service; without a kind the model is looked up among
// OpenAI-compatible services first, then Anthropic.
func (s *Service) knownModel(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := r.URL.Query()
	kinds := []string{KindOpenAI, KindAnthropic}
	if kind := q.Get("kind"); kind == KindOpenAI || kind == KindAnthropic {
		kinds = []string{kind}
	}
	var p catalog.Profile
	for _, kind := range kinds {
		if p = catalog.Resolve(kind, q.Get("base_url"), q.Get("model"), catalog.Overrides{}); p.Known {
			break
		}
	}
	if !p.Known {
		p = catalog.Profile{}
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"context_window": p.ContextWindow, "reasoning": hasThinking(p), "max_output": p.MaxOutput, "described": p.Known})
}

// modelBody is a model to add. A context window, cap or reasoning left out is filled from the model
// catalog; the name defaults to the model name.
type modelBody struct {
	Model         string `json:"model"`
	Name          string `json:"name"`
	Enabled       *bool  `json:"enabled"`
	ContextWindow *int   `json:"context_window"`
	Reasoning     *bool  `json:"reasoning"`
	MaxOutput     *int   `json:"max_output"`
	Capability    string `json:"capability"`
}

// input checks the body; e is the provider the model is added to, whose kind and address pick the
// catalog entry.
func (b modelBody) input(w http.ResponseWriter, e endpoint) (modelInput, bool) {
	in := modelInput{Model: strings.TrimSpace(b.Model), Name: strings.TrimSpace(b.Name), Enabled: b.Enabled == nil || *b.Enabled, Capability: b.Capability}
	bad := func(code, message string) (modelInput, bool) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "llm."+code, message)
		return in, false
	}
	if in.Capability == "" {
		in.Capability = CapabilityChat
	}
	if in.Capability != CapabilityChat && in.Capability != CapabilityEmbedding && in.Capability != CapabilityRerank {
		return bad("capability_invalid", "模型能力必须是 chat、embedding 或 rerank")
	}
	if in.Model == "" || utf8.RuneCountInString(in.Model) > maxModelLength {
		return bad("model_invalid", fmt.Sprintf("请填写模型名，且不超过 %d 个字", maxModelLength))
	}
	if in.Name == "" {
		in.Name = in.Model
	}
	if utf8.RuneCountInString(in.Name) > maxNameLength {
		return bad("display_name_invalid", fmt.Sprintf("显示名不超过 %d 个字", maxNameLength))
	}
	if p := catalog.Resolve(e.kind, e.baseURL, in.Model, catalog.Overrides{}); p.Known {
		in.ContextWindow, in.Reasoning, in.MaxOutput = p.ContextWindow, hasThinking(p), p.MaxOutput
	}
	if b.ContextWindow != nil {
		if !validContext(*b.ContextWindow) {
			return bad("context_invalid", errContext)
		}
		in.ContextWindow = *b.ContextWindow
	}
	if b.Reasoning != nil {
		in.Reasoning = *b.Reasoning
	}
	if b.MaxOutput != nil {
		if !validContext(*b.MaxOutput) {
			return bad("max_output_invalid", errMaxOutput)
		}
		in.MaxOutput = *b.MaxOutput
	}
	return in, true
}

const (
	errContext   = "上下文窗口必须是 0（未知）到 100M 之间的 token 数"
	errMaxOutput = "最大输出必须是 0（未知）到 100M 之间的 token 数"
)

func validContext(n int) bool { return n >= 0 && n <= maxContext }

// createModelsHandler adds one model ({model, ...}) or several ({"models": [...]}), all or none.
// It answers with the added models.
func (s *Service) createModelsHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	providerID, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		modelBody
		Models []modelBody `json:"models"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	bodies := body.Models
	if len(bodies) == 0 {
		bodies = []modelBody{body.modelBody}
	}
	if len(bodies) > maxBatch {
		httpapi.WriteErrorParams(w, http.StatusBadRequest, "llm.too_many_models", fmt.Sprintf("一次最多添加 %d 个模型", maxBatch), map[string]any{"max": maxBatch})
		return
	}
	// A missing provider is left to the insert, which reports it as before; its models then match no
	// catalog entry.
	e, err := s.endpointOf(r.Context(), providerID)
	if err != nil && !errors.Is(err, errNotFound) {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	inputs := make([]modelInput, len(bodies))
	for i, b := range bodies {
		if inputs[i], ok = b.input(w, e); !ok {
			return
		}
	}
	ids, err := s.createModels(r.Context(), user.Username, providerID, inputs)
	if s.failed(w, r, err) {
		return
	}
	models, err := s.Models(r.Context())
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	added := map[int64]bool{}
	for _, id := range ids {
		added[id] = true
	}
	items := []Model{}
	for _, m := range models {
		if added[m.ID] {
			items = append(items, m)
		}
	}
	httpapi.WriteJSON(w, http.StatusCreated, map[string]any{"items": items})
}

func (f *nullableField[T]) UnmarshalJSON(data []byte) error {
	f.Set = true
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		f.Value = nil
		return nil
	}
	var v T
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return err
	}
	f.Value = &v
	return nil
}

const maxPricePerM = 999_999.999999

func validPrice(p nullableField[float64]) bool {
	if !p.Set || p.Value == nil {
		return true
	}
	v := *p.Value
	// Reject precision loss before numeric(12,6) can round a positive rate to zero.
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v <= maxPricePerM && math.Round(v*1e6)/1e6 == v
}

func validCurrency(c string) bool {
	return c == "CNY" || c == "USD" || c == "EUR"
}

// updateModelHandler changes the fields that are sent and leaves the rest.
func (s *Service) updateModelHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		Name                *string                `json:"name"`
		Enabled             *bool                  `json:"enabled"`
		ContextWindow       *int                   `json:"context_window"`
		Reasoning           *bool                  `json:"reasoning"`
		MaxOutput           *int                   `json:"max_output"`
		PrefixCheck         *string                `json:"prefix_check"` // "catalog", "on" or "off"
		InputPricePerM      nullableField[float64] `json:"input_price_per_m"`
		OutputPricePerM     nullableField[float64] `json:"output_price_per_m"`
		CacheReadPricePerM  nullableField[float64] `json:"cache_read_price_per_m"`
		CacheWritePricePerM nullableField[float64] `json:"cache_write_price_per_m"`
		PriceCurrency       nullableField[string]  `json:"price_currency"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	if body.PriceCurrency.Set && body.PriceCurrency.Value != nil {
		cur := strings.ToUpper(strings.TrimSpace(*body.PriceCurrency.Value))
		if cur == "" {
			body.PriceCurrency.Value = nil
		} else if !validCurrency(cur) {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "llm.price_currency_invalid", "币种只能是 CNY、USD 或 EUR")
			return
		} else {
			body.PriceCurrency.Value = &cur
		}
	}
	if !validPrice(body.InputPricePerM) || !validPrice(body.OutputPricePerM) || !validPrice(body.CacheReadPricePerM) || !validPrice(body.CacheWritePricePerM) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "llm.price_invalid", "单价须在 0 至 999999.999999 之间，最多保留 6 位小数")
		return
	}
	patch := modelPatch{
		Enabled: body.Enabled, ContextWindow: body.ContextWindow, Reasoning: body.Reasoning,
		MaxOutput: body.MaxOutput, PrefixCheck: body.PrefixCheck,
		InputPricePerM: body.InputPricePerM, OutputPricePerM: body.OutputPricePerM,
		CacheReadPricePerM: body.CacheReadPricePerM, CacheWritePricePerM: body.CacheWritePricePerM,
		PriceCurrency: body.PriceCurrency,
	}
	if p := body.PrefixCheck; p != nil && *p != "catalog" && *p != "on" && *p != "off" {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "llm.prefix_check_invalid", "prefix_check 只能是 catalog、on 或 off")
		return
	}
	if body.MaxOutput != nil && !validContext(*body.MaxOutput) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "llm.max_output_invalid", errMaxOutput)
		return
	}
	if body.Name != nil {
		name := strings.TrimSpace(*body.Name)
		if name == "" || utf8.RuneCountInString(name) > maxNameLength {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "llm.display_name_invalid", fmt.Sprintf("显示名不能为空，且不超过 %d 个字", maxNameLength))
			return
		}
		patch.Name = &name
	}
	if body.ContextWindow != nil && !validContext(*body.ContextWindow) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "llm.context_invalid", errContext)
		return
	}
	err := s.updateModel(r.Context(), user.Username, id, patch)
	if errors.Is(err, errCurrencyRequired) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "llm.price_currency_required", "设置任一单价时必须选择币种（CNY、USD 或 EUR）")
		return
	}
	if s.failed(w, r, err) {
		return
	}
	models, err := s.Models(r.Context())
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	for _, m := range models {
		if m.ID == id {
			httpapi.WriteJSON(w, http.StatusOK, m)
			return
		}
	}
	httpapi.Fail(s.log, w, r, fmt.Errorf("reload model %d", id))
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

type defaultsRequest map[string]*int64

func (s *Service) setDefaultsHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	var body defaultsRequest
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	_, chatPresent := body[PurposeChat]
	_, investigationPresent := body[PurposeInvestigation]
	validKeys := true
	for k := range body {
		if k != PurposeChat && k != PurposeInvestigation && k != PurposeFast {
			validKeys = false
			break
		}
	}
	if !validKeys || !chatPresent || !investigationPresent {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "llm.defaults_incomplete", "请同时给出 chat 和 investigation 两个用途（可选 fast），不指定的用 null")
		return
	}
	err := s.setDefaults(r.Context(), user.Username, body)
	switch {
	case errors.Is(err, errNotChat):
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "llm.model_not_chat", "所选模型不能用于对话或调查")
		return
	case errors.Is(err, errDisabled):
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "llm.model_disabled", "这个模型或它的提供方已停用，请先启用再设为默认")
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
		httpapi.WriteErrorCode(w, http.StatusConflict, "llm.name_taken", "已有同名的提供方，请换一个名称")
	case errors.Is(err, errModelExists):
		httpapi.WriteErrorCode(w, http.StatusConflict, "llm.model_exists", "这个提供方下已添加过这个模型")
	case errors.Is(err, errNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "llm.not_found", "提供方或模型不存在")
	default:
		httpapi.Fail(s.log, w, r, err)
	}
	return true
}

func (s *Service) writeProvider(w http.ResponseWriter, r *http.Request, status int, id int64) {
	items, err := s.providers(r.Context(), id)
	if err != nil || len(items) == 0 {
		httpapi.Fail(s.log, w, r, fmt.Errorf("reload provider %d: %v", id, err))
		return
	}
	httpapi.WriteJSON(w, status, items[0])
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	return httpapi.PathID(w, r, "id", "llm.not_found", "提供方或模型不存在")
}
