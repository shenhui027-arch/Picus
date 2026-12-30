// Package dslcopilot provides read-only / dry-run AI compilation, simulation, testing, and
// translation for Picus operational DSLs:
//   - Alertmanager notification policies, inhibit rules, silences, and mute/active time intervals
//   - Go RE2 redaction patterns with positive/negative sample regression checks
//   - Observability query bidirectional translation (PromQL / LogQL / TraceQL <-> NL)
//
// Every HTTP endpoint and MCP tool in this package is strictly read-only / candidate-generation
// and never mutates live Alertmanager, Redaction, Prometheus, or database state.
package dslcopilot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"time"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/llm"
	"picus/internal/notify"
	"picus/internal/telemetry"
)

const (
	apiPrefix  = "/api/v1/dsl"
	llmTimeout = 45 * time.Second
)

// Models resolves the default LLM client for a purpose (satisfied directly by *llm.Service).
type Models interface {
	Default(ctx context.Context, purpose string) (llm.Client, llm.Model, error)
}

// TelemetryReader is the minimal read-only interface satisfied directly by *telemetry.Module.
type TelemetryReader interface {
	Capabilities(ctx context.Context) telemetry.Capabilities
	Register(r *httpapi.Router)
}

// PolicyHistory streams historical evidence without exposing incident storage.
type PolicyHistory interface {
	PolicyHistory(ctx context.Context, start, end time.Time, limit int, includeSources bool, visit func(incidents.PolicyAlert, bool)) (int, error)
}

type PolicyNotifications interface {
	PolicyChannels(ctx context.Context) (notify.PolicyChannels, error)
}

// Deps bundles external dependencies injected by cmd/picus/main.go.
type Deps struct {
	History       PolicyHistory
	Notifications PolicyNotifications
	Models        Models
	Telemetry     TelemetryReader
	CatalogDir    string
}

// Service implements the unified DSL Copilot HTTP module and MCP tools provider.
type Service struct {
	deps    Deps
	log     *slog.Logger
	now     func() time.Time
	readAPI http.Handler
}

// New constructs a read-only DSL Copilot service.
func New(deps Deps, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	if isNilInterface(deps.Models) {
		deps.Models = nil
	}
	if isNilInterface(deps.Telemetry) {
		deps.Telemetry = nil
	}
	if isNilInterface(deps.History) {
		deps.History = nil
	}
	if isNilInterface(deps.Notifications) {
		deps.Notifications = nil
	}
	s := &Service{
		deps: deps,
		log:  log,
		now:  time.Now,
	}
	if deps.Telemetry != nil {
		s.readAPI = httpapi.ReadOnly(deps.Telemetry)
	}
	return s
}

func isNilInterface(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Ptr, reflect.Interface, reflect.Slice, reflect.Map, reflect.Func:
		return rv.IsNil()
	default:
		return false
	}
}

// Register wires all read-only / candidate-generation DSL Copilot HTTP routes.
func (s *Service) Register(r *httpapi.Router) {
	r.Handle("POST "+apiPrefix+"/alert-policy/simulate", "viewer", s.handleSimulatePolicy)
	r.Handle("POST "+apiPrefix+"/alert-policy/ai-draft", "operator", s.handleDraftPolicy)
	r.Handle("POST "+apiPrefix+"/redaction/test", "viewer", s.handleTestRedaction)
	r.Handle("POST "+apiPrefix+"/redaction/ai-draft", "operator", s.handleDraftRedaction)
	r.Handle("POST "+apiPrefix+"/query/translate", "viewer", s.handleTranslateQuery)
}

func (s *Service) handleSimulatePolicy(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var req SimulatePolicyRequest
	if !httpapi.ReadJSON(w, r, &req) {
		return
	}
	res, err := s.SimulatePolicy(r.Context(), req)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, res)
}

func (s *Service) handleDraftPolicy(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var req DraftPolicyRequest
	if !httpapi.ReadJSON(w, r, &req) {
		return
	}
	res, err := s.DraftPolicy(r.Context(), req)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, res)
}

func (s *Service) handleTestRedaction(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var req TestRedactionRequest
	if !httpapi.ReadJSON(w, r, &req) {
		return
	}
	res, err := s.TestRedaction(r.Context(), req)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, res)
}

func (s *Service) handleDraftRedaction(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var req DraftRedactionRequest
	if !httpapi.ReadJSON(w, r, &req) {
		return
	}
	res, err := s.DraftRedaction(r.Context(), req)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, res)
}

func (s *Service) handleTranslateQuery(w http.ResponseWriter, r *http.Request, user auth.User) {
	var req TranslateQueryRequest
	if !httpapi.ReadJSON(w, r, &req) {
		return
	}
	res, err := s.TranslateQuery(r.Context(), user, req)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, res)
}

type badInputError struct {
	code    string
	message string
	status  int
}

func (e *badInputError) Error() string { return e.message }

func invalidInput(code, message string) error {
	return &badInputError{code: code, message: message, status: http.StatusBadRequest}
}

func (s *Service) writeServiceError(w http.ResponseWriter, r *http.Request, err error) {
	var bie *badInputError
	if errors.As(err, &bie) {
		httpapi.WriteErrorCode(w, bie.status, bie.code, bie.message)
		return
	}
	if errors.Is(err, llm.ErrNoModel) {
		httpapi.WriteErrorCode(w, http.StatusServiceUnavailable, "dslcopilot.no_model", "未配置可用的默认大模型，请先在「设置 → 模型」配置")
		return
	}
	httpapi.Fail(s.log, w, r, err)
}

// resolveModel returns the configured chat/fast LLM client, falling back from PurposeFast to PurposeChat.
func (s *Service) resolveModel(ctx context.Context) (llm.Client, llm.Model, error) {
	if s.deps.Models == nil {
		return nil, llm.Model{}, llm.ErrNoModel
	}
	client, m, err := s.deps.Models.Default(ctx, llm.PurposeFast)
	if errors.Is(err, llm.ErrNoModel) {
		client, m, err = s.deps.Models.Default(ctx, llm.PurposeChat)
	}
	if err != nil {
		return nil, llm.Model{}, err
	}
	if isNilInterface(client) {
		return nil, llm.Model{}, llm.ErrNoModel
	}
	return client, m, nil
}

// callModel sends a single-turn or multi-turn prompt to the default model with a bounded timeout.
func (s *Service) callModel(ctx context.Context, system string, messages []llm.Message, maxTokens int) (string, error) {
	client, _, err := s.resolveModel(ctx)
	if err != nil {
		return "", err
	}
	callCtx, cancel := context.WithTimeout(ctx, llmTimeout)
	defer cancel()
	resp, err := client.Chat(callCtx, llm.Request{
		System:     system,
		Messages:   messages,
		MaxTokens:  maxTokens,
		ToolChoice: llm.ToolChoiceNone,
	}, nil)
	if err != nil {
		return "", fmt.Errorf("llm chat: %w", err)
	}
	return strings.TrimSpace(resp.Text), nil
}

// extractJSONObject strips optional markdown code fences and locates the outermost JSON object.
func extractJSONObject(raw string) ([]byte, error) {
	text := strings.TrimSpace(raw)
	if strings.HasPrefix(text, "```") {
		if nl := strings.IndexByte(text, '\n'); nl >= 0 {
			text = text[nl+1:]
		}
		if end := strings.LastIndex(text, "```"); end >= 0 {
			text = text[:end]
		}
		text = strings.TrimSpace(text)
	}
	start := strings.IndexByte(text, '{')
	end := strings.LastIndexByte(text, '}')
	if start < 0 || end <= start {
		return nil, errors.New("模型未返回合法 JSON 对象")
	}
	candidate := []byte(text[start : end+1])
	if !json.Valid(candidate) {
		return nil, errors.New("模型返回的 JSON 语法不完整")
	}
	return candidate, nil
}

func normalizeLanguage(lang string) string {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "en", "en-us", "en-gb", "english":
		return "en"
	case "zh-tw", "zh-hk", "zh-hant":
		return "zh-TW"
	default:
		return "zh-CN"
	}
}
