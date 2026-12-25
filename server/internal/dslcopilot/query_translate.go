package dslcopilot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"time"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/llm"
)

const (
	maxQueryInputLen  = 8 << 10
	groundingTimeout  = 3 * time.Second
	maxGroundedLabels = 60
)

// TranslateQueryRequest describes a bidirectional observability query translation request.
type TranslateQueryRequest struct {
	Dialect   string `json:"dialect"`   // "promql" | "logql" | "traceql"
	Direction string `json:"direction"` // "nl_to_query" | "query_to_nl"
	Input     string `json:"input"`
	Language  string `json:"language,omitempty"`
}

// TranslateQueryResponse returns the translated query or natural-language explanation along with
// syntax verification, clause breakdown, and static cardinality/scan risk analysis.
type TranslateQueryResponse struct {
	Dialect          string        `json:"dialect"`
	Direction        string        `json:"direction"`
	Query            string        `json:"query"`
	Explanation      string        `json:"explanation"`
	Clauses          []QueryClause `json:"clauses"`
	RiskWarnings     []string      `json:"risk_warnings"`
	OptimizationTips []string      `json:"optimization_tips"`
	Valid            bool          `json:"valid"`
	SyntaxError      string        `json:"syntax_error,omitempty"`
	MetricsUsed      []string      `json:"metrics_used"`
}

type llmQueryTranslation struct {
	Query            string        `json:"query"`
	Explanation      string        `json:"explanation"`
	Clauses          []QueryClause `json:"clauses"`
	OptimizationTips []string      `json:"optimization_tips"`
}

// TranslateQuery translates between natural language and PromQL / LogQL / TraceQL.
// For nl_to_query, live telemetry metadata is grounded when available and 1 auto-repair pass runs on syntax errors.
// For query_to_nl, deterministic AST/clause analysis always runs and serves as a clean fallback when no LLM is configured.
func (s *Service) TranslateQuery(ctx context.Context, user auth.User, req TranslateQueryRequest) (TranslateQueryResponse, error) {
	dialect := strings.ToLower(strings.TrimSpace(req.Dialect))
	switch dialect {
	case "promql", "logql", "traceql":
	default:
		return TranslateQueryResponse{}, invalidInput("dslcopilot.invalid_dialect", "dialect 必须是 promql、logql 或 traceql")
	}
	direction := strings.ToLower(strings.TrimSpace(req.Direction))
	switch direction {
	case "nl_to_query", "query_to_nl":
	default:
		return TranslateQueryResponse{}, invalidInput("dslcopilot.invalid_direction", "direction 必须是 nl_to_query 或 query_to_nl")
	}
	input := strings.TrimSpace(req.Input)
	if input == "" {
		return TranslateQueryResponse{}, invalidInput("dslcopilot.input_required", "input 不能为空")
	}
	if len(input) > maxQueryInputLen {
		return TranslateQueryResponse{}, invalidInput("dslcopilot.input_too_large", "input 长度不能超过 8 KiB")
	}
	lang := normalizeLanguage(req.Language)

	if direction == "query_to_nl" {
		return s.translateQueryToNL(ctx, dialect, input, lang), nil
	}
	return s.translateNLToQuery(ctx, user, dialect, input, lang)
}

func (s *Service) translateNLToQuery(ctx context.Context, user auth.User, dialect, nl, lang string) (TranslateQueryResponse, error) {
	grounding := s.groundMetadata(ctx, user, dialect, nl)
	systemPrompt := buildNLToQuerySystemPrompt(dialect, lang)
	userPrompt := fmt.Sprintf("Dialect: %s\nUser request: %s\n\nLive observability metadata (use ONLY real metrics/labels listed below when applicable):\n%s",
		dialect, nl, grounding)

	messages := []llm.Message{{Role: llm.RoleUser, Text: userPrompt}}
	rawText, err := s.callModel(ctx, systemPrompt, messages, 1400)
	if err != nil {
		return TranslateQueryResponse{}, err
	}

	parsed, parseErr := parseQueryTranslation(rawText)
	var analysis queryAnalysis
	var repairReason string

	if parseErr != nil {
		repairReason = parseErr.Error()
	} else {
		analysis = analyzeQuery(dialect, parsed.Query, lang)
		if !analysis.valid {
			repairReason = analysis.syntaxError
		}
	}

	// One targeted auto-repair pass on invalid syntax or malformed JSON.
	if repairReason != "" {
		repairMsg := fmt.Sprintf(
			"The generated %s query failed validation:\n%s\n\nPlease fix the syntax and return ONLY a single valid JSON object {\"query\",\"explanation\",\"clauses\",\"optimization_tips\"}.",
			dialect, repairReason,
		)
		messages = append(messages,
			llm.Message{Role: llm.RoleAssistant, Text: rawText},
			llm.Message{Role: llm.RoleUser, Text: repairMsg},
		)
		if repairedText, repairErr := s.callModel(ctx, systemPrompt, messages, 1400); repairErr == nil {
			if repaired, pErr := parseQueryTranslation(repairedText); pErr == nil {
				parsed = repaired
				parseErr = nil
				analysis = analyzeQuery(dialect, parsed.Query, lang)
			} else {
				parseErr = pErr
			}
		}
	}

	if parseErr != nil {
		return TranslateQueryResponse{
			Dialect:          dialect,
			Direction:        "nl_to_query",
			Clauses:          []QueryClause{},
			RiskWarnings:     []string{},
			OptimizationTips: []string{},
			Valid:            false,
			SyntaxError:      parseErr.Error(),
			MetricsUsed:      []string{},
		}, nil
	}

	clauses := parsed.Clauses
	if len(clauses) == 0 {
		clauses = analysis.clauses
	}
	tips := slices.Clone(analysis.optimizationTips)
	for _, tip := range parsed.OptimizationTips {
		tips = appendUnique(tips, strings.TrimSpace(tip))
	}
	explanation := strings.TrimSpace(parsed.Explanation)
	if explanation == "" {
		explanation = analysis.fallbackExplain
	}

	return TranslateQueryResponse{
		Dialect:          dialect,
		Direction:        "nl_to_query",
		Query:            strings.TrimSpace(parsed.Query),
		Explanation:      explanation,
		Clauses:          nonNilClauses(clauses),
		RiskWarnings:     nonNilStrings(analysis.riskWarnings),
		OptimizationTips: nonNilStrings(tips),
		Valid:            analysis.valid,
		SyntaxError:      analysis.syntaxError,
		MetricsUsed:      nonNilStrings(analysis.metricsUsed),
	}, nil
}

func (s *Service) translateQueryToNL(ctx context.Context, dialect, query, lang string) TranslateQueryResponse {
	analysis := analyzeQuery(dialect, query, lang)
	res := TranslateQueryResponse{
		Dialect:          dialect,
		Direction:        "query_to_nl",
		Query:            query,
		Explanation:      analysis.fallbackExplain,
		Clauses:          nonNilClauses(analysis.clauses),
		RiskWarnings:     nonNilStrings(analysis.riskWarnings),
		OptimizationTips: nonNilStrings(analysis.optimizationTips),
		Valid:            analysis.valid,
		SyntaxError:      analysis.syntaxError,
		MetricsUsed:      nonNilStrings(analysis.metricsUsed),
	}
	if !analysis.valid {
		if res.Explanation == "" {
			res.Explanation = analysis.syntaxError
		}
		return res
	}

	// Enhance explanation with LLM when configured; silently fall back to deterministic analysis when unavailable.
	systemPrompt := buildQueryToNLSystemPrompt(dialect, lang)
	userPrompt := fmt.Sprintf("Dialect: %s\nQuery:\n%s\n\nStatic risk warnings already detected: %v",
		dialect, query, analysis.riskWarnings)
	rawText, err := s.callModel(ctx, systemPrompt, []llm.Message{{Role: llm.RoleUser, Text: userPrompt}}, 1200)
	if err != nil {
		if !errors.Is(err, llm.ErrNoModel) {
			s.log.Debug("query_to_nl llm fallback", "dialect", dialect, "error", err)
		}
		return res
	}
	parsed, err := parseQueryTranslation(rawText)
	if err != nil {
		return res
	}
	if strings.TrimSpace(parsed.Explanation) != "" {
		res.Explanation = strings.TrimSpace(parsed.Explanation)
	}
	if len(parsed.Clauses) > 0 {
		res.Clauses = nonNilClauses(parsed.Clauses)
	}
	for _, tip := range parsed.OptimizationTips {
		res.OptimizationTips = appendUnique(res.OptimizationTips, strings.TrimSpace(tip))
	}
	return res
}

func parseQueryTranslation(raw string) (llmQueryTranslation, error) {
	body, err := extractJSONObject(raw)
	if err != nil {
		return llmQueryTranslation{}, err
	}
	var out llmQueryTranslation
	if err := json.Unmarshal(body, &out); err != nil {
		return llmQueryTranslation{}, fmt.Errorf("JSON 解码失败：%w", err)
	}
	out.Query = strings.TrimSpace(out.Query)
	return out, nil
}

func (s *Service) groundMetadata(ctx context.Context, user auth.User, dialect, nl string) string {
	if s.deps.Telemetry == nil {
		return "(no live telemetry data source attached)"
	}
	gCtx, cancel := context.WithTimeout(ctx, groundingTimeout)
	defer cancel()
	if user.Role == "" {
		user = auth.User{Username: "dslcopilot", Role: "viewer"}
	}

	var b strings.Builder
	switch dialect {
	case "promql":
		caps := s.deps.Telemetry.Capabilities(gCtx)
		var present []string
		for _, obj := range caps.Objects {
			if obj.Status != "available" {
				continue
			}
			for _, ser := range obj.Series {
				if !ser.Present || ser.Name == "" {
					continue
				}
				entry := ser.Name
				if len(ser.Labels) > 0 {
					entry += " labels=[" + strings.Join(ser.Labels, ",") + "]"
				}
				present = appendUnique(present, entry)
			}
		}
		if liveNames := s.fetchReadAPIStringItems(gCtx, user, "/api/v1/telemetry/metrics/label-values?label=__name__"); len(liveNames) > 0 {
			filtered := rankRelevantNames(liveNames, nl, maxGroundedLabels)
			fmt.Fprintf(&b, "- Live Prometheus metrics (matched subset): %s\n", strings.Join(filtered, ", "))
		}
		if len(present) > 0 {
			if len(present) > 30 {
				present = present[:30]
			}
			fmt.Fprintf(&b, "- Probed object metrics & labels:\n  %s\n", strings.Join(present, "\n  "))
		}
	case "logql":
		var svcResp struct {
			Label string `json:"loki_service_label"`
		}
		if s.fetchReadAPIJSON(gCtx, user, "/api/v1/telemetry/logs/service-label", &svcResp) && svcResp.Label != "" {
			fmt.Fprintf(&b, "- Loki service label: %s\n", svcResp.Label)
		}
		var lblResp struct {
			Items []struct {
				Name   string   `json:"name"`
				Values []string `json:"values"`
			} `json:"items"`
		}
		if s.fetchReadAPIJSON(gCtx, user, "/api/v1/telemetry/logs/labels", &lblResp) {
			for _, item := range lblResp.Items {
				vals := item.Values
				if len(vals) > 25 {
					vals = vals[:25]
				}
				fmt.Fprintf(&b, "- Loki label %s values: %s\n", item.Name, strings.Join(vals, ", "))
			}
		}
	case "traceql":
		if svcs := s.fetchReadAPIStringItems(gCtx, user, "/api/v1/telemetry/traces/services"); len(svcs) > 0 {
			if len(svcs) > 30 {
				svcs = svcs[:30]
			}
			fmt.Fprintf(&b, "- Tempo services (resource.service.name): %s\n", strings.Join(svcs, ", "))
		}
		if tags := s.fetchReadAPIStringItems(gCtx, user, "/api/v1/telemetry/traces/tags?limit=50"); len(tags) > 0 {
			fmt.Fprintf(&b, "- Tempo span/resource attributes: %s\n", strings.Join(tags, ", "))
		}
	}
	if b.Len() == 0 {
		return "(live telemetry configured, but no metadata returned in 3s)"
	}
	return b.String()
}

func (s *Service) fetchReadAPIStringItems(ctx context.Context, user auth.User, path string) []string {
	var envelope struct {
		Items []string `json:"items"`
	}
	if !s.fetchReadAPIJSON(ctx, user, path, &envelope) {
		return nil
	}
	return envelope.Items
}

func (s *Service) fetchReadAPIJSON(ctx context.Context, user auth.User, path string, out any) bool {
	if s.readAPI == nil {
		return false
	}
	req, err := http.NewRequestWithContext(httpapi.WithUser(ctx, user), http.MethodGet, path, nil)
	if err != nil {
		return false
	}
	rec := httptest.NewRecorder()
	s.readAPI.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		return false
	}
	return json.Unmarshal(rec.Body.Bytes(), out) == nil
}

func rankRelevantNames(names []string, nl string, limit int) []string {
	if len(names) <= limit {
		return names
	}
	tokens := extractSearchTokens(nl)
	type scored struct {
		name  string
		score int
	}
	var matched []scored
	for _, n := range names {
		lower := strings.ToLower(n)
		score := 0
		for _, tok := range tokens {
			if strings.Contains(lower, tok) {
				score++
			}
		}
		if score > 0 {
			matched = append(matched, scored{name: n, score: score})
		}
	}
	slices.SortStableFunc(matched, func(a, b scored) int {
		if a.score != b.score {
			return b.score - a.score
		}
		return strings.Compare(a.name, b.name)
	})
	out := make([]string, 0, limit)
	for _, m := range matched {
		if len(out) >= limit {
			break
		}
		out = append(out, m.name)
	}
	for _, n := range names {
		if len(out) >= limit {
			break
		}
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

func extractSearchTokens(nl string) []string {
	lower := strings.ToLower(nl)
	// Map common Chinese observability words to English metric keywords for better grounding.
	cnMap := map[string][]string{
		"错误": {"error", "5xx", "fail", "status"},
		"延迟": {"duration", "latency", "seconds", "bucket"},
		"耗时": {"duration", "latency", "seconds"},
		"内存": {"memory", "mem", "rss", "oom"},
		"磁盘": {"disk", "fs", "filesystem", "io"},
		"网络": {"network", "net", "tcp", "bytes"},
		"请求": {"http", "request", "requests", "rpc", "grpc"},
		"流量": {"bytes", "requests", "traffic"},
		"连接": {"conn", "connection", "pool"},
		"队列": {"queue", "lag", "pending"},
		"重启": {"restart", "restarts"},
	}
	var tokens []string
	for cn, kws := range cnMap {
		if strings.Contains(nl, cn) {
			for _, kw := range kws {
				tokens = appendUnique(tokens, kw)
			}
		}
	}
	for _, part := range strings.FieldsFunc(lower, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_')
	}) {
		if len(part) >= 2 {
			tokens = appendUnique(tokens, part)
		}
	}
	return tokens
}

func buildNLToQuerySystemPrompt(dialect, lang string) string {
	langNote := "Write explanation, clause meanings, and optimization_tips in Simplified Chinese (zh-CN)."
	if lang == "en" {
		langNote = "Write explanation, clause meanings, and optimization_tips in English."
	} else if lang == "zh-TW" {
		langNote = "Write explanation, clause meanings, and optimization_tips in Traditional Chinese (zh-TW)."
	}
	return strings.Join([]string{
		fmt.Sprintf("You are Picus %s Query Compiler. Return ONLY a single valid JSON object.", strings.ToUpper(dialect)),
		langNote,
		`Output schema: {"query":"...","explanation":"...","clauses":[{"expr":"...","meaning":"..."}],"optimization_tips":["..."]}`,
		"Rules:",
		"- Prefer real metric/label/service names from the provided live metadata; do NOT invent fake metrics when matching live metrics exist.",
		"- Always include scoping selectors (service/app/namespace/job/resource.service.name) and avoid unbounded regex =~ \".*\".",
		"- Output syntactically valid " + dialect + " that passes strict parsing.",
	}, "\n")
}

func buildQueryToNLSystemPrompt(dialect, lang string) string {
	langNote := "Write explanation, clause meanings, and optimization_tips in Simplified Chinese (zh-CN)."
	if lang == "en" {
		langNote = "Write explanation, clause meanings, and optimization_tips in English."
	} else if lang == "zh-TW" {
		langNote = "Write explanation, clause meanings, and optimization_tips in Traditional Chinese (zh-TW)."
	}
	return strings.Join([]string{
		fmt.Sprintf("You are Picus %s Query Explainer. Return ONLY a single valid JSON object.", strings.ToUpper(dialect)),
		langNote,
		`Output schema: {"query":"<original>","explanation":"concise human summary","clauses":[{"expr":"sub-expression","meaning":"what it does"}],"optimization_tips":["optional tip"]}`,
	}, "\n")
}

func nonNilClauses(c []QueryClause) []QueryClause {
	if c == nil {
		return []QueryClause{}
	}
	return c
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
